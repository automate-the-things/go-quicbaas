// Copyright (c) 2025 Jeremy Hahn
// Copyright (c) 2025 Automate The Things, LLC
//
// This file is part of go-quicbaas.
//
// go-quicbaas is dual-licensed:
//
// 1. GNU Affero General Public License v3.0 (AGPL-3.0)
//    See LICENSE file or visit https://www.gnu.org/licenses/agpl-3.0.html
//
// 2. Commercial License
//    Contact licensing@automatethethings.com for commercial licensing options.

package server

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"

	"github.com/jeremyhahn/go-qrdb/pkg/database"
	"github.com/jeremyhahn/go-qrdb/pkg/kvstore"
	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/service"
)

// startDatabases initializes the database management subsystem.
//
// This creates a qrdb database.Manager for tenant database lifecycle
// management and wires it through the service layers:
//
//	qrdb database.Manager
//	  → qrdb service.DatabaseService (DatabaseServicer)
//	    → QuicBaaS service.DatabaseService
//	      → SDK embedded transport (database service)
//
// Database recovery of existing tenant databases occurs automatically
// via the qrdb Manager.OpenAll call during initialization.
func (s *Server) startDatabases() error {
	if !s.config.Databases.Enabled {
		s.logger.Info("Database management disabled")
		return nil
	}

	if s.quicBaaSService == nil {
		s.logger.Warn("Skipping database initialization: service not available")
		return nil
	}

	s.logger.Info("Initializing database management subsystem...")

	// Resolve the data directory for tenant databases.
	dataDir := s.config.Databases.DataDir
	if dataDir == "" {
		dataDir = filepath.Join(s.config.Storage.DataDir, "databases")
	}

	// Create the qrdb database.Manager that manages tenant database
	// lifecycle (create, open, drop, list). The Manager keeps every
	// database's record in the catalog attached below.
	dbManager := qrdbsdk.NewManager(
		slog.Default(),
		dataDir,
	)

	// OWNERSHIP IS TAKEN BEFORE THE FIRST DATABASE IS OPENED, not after this
	// function succeeds. OpenAll below opens every tenant database on disk,
	// and each one it opens is a handle that only Manager.Close releases --
	// so if the Server took ownership at the end, any return between here and
	// there (and any later startup step's failure, since Shutdown is what
	// reaches this) would strand a directory full of open databases with no
	// reference left to close them. Retaining first makes the window empty:
	// from the moment the manager can open anything, Shutdown can close it.
	s.databaseManager = dbManager

	// A database whose backend is not raft is held by the cluster member
	// that creates it: the catalog records this member's Raft address on it,
	// and only this member opens it. A standalone node records no owner.
	if s.isClusterMode() && s.config.Raft.RaftAddress != "" {
		dbManager.SetLocalNode(s.config.Raft.RaftAddress)
	}

	// The catalog every database record is kept in, replicated with the
	// embedded node. Without a node there is no store to keep it in, and
	// creating a database is refused.
	catalog, catalogErr := s.newDatabaseCatalog(context.Background())
	switch {
	case catalogErr == nil:
		dbManager.SetCatalog(catalog)
	case errors.Is(catalogErr, errNodeStoreResolverUnavailable):
		s.logger.Warn("No embedded qrdb node store: the database catalog is not attached and database creation is refused")
	default:
		return fmt.Errorf("database catalog: %w", catalogErr)
	}

	// Open every database the catalog records.
	if openErr := dbManager.OpenAll(context.Background()); openErr != nil {
		s.logger.WithError(openErr).Warn("Some databases failed to open during recovery")
		// Non-fatal: individual database failures should not prevent
		// the server from starting. Failed databases will be in
		// StatusClosed and can be recovered manually.
	}

	opened := dbManager.List()
	s.logger.Infof("Database recovery complete: %d databases opened", len(opened))

	// Create the qrdb DatabaseServicer that provides tenant-scoped
	// database CRUD operations.
	qrdbDBSvc := qrdbsdk.NewDatabaseService(dbManager)

	// Create the QuicBaaS DatabaseService that wraps qrdb's
	// DatabaseServicer with BaaS-level type conversions.
	dbSvc := service.NewDatabaseService(qrdbDBSvc)

	// Wire into the service facade.
	s.quicBaaSService.SetDatabaseService(dbSvc)
	s.logger.Info("DatabaseService attached to service facade")

	s.logger.Info("Database management subsystem initialized")
	return nil
}

// databaseCatalogNamespace confines this server's database catalog to a
// keyspace of its own in every store that holds it. The embedded node's own
// database manager keeps its catalog under the same record keys, so without
// it each manager would list, and open, the other's databases.
const databaseCatalogNamespace = "quicbaas/databases/"

// errDatabaseCatalogStoreNotAtomic reports a system store that cannot decide
// the create of a catalog record, so two members could both create one name.
var errDatabaseCatalogStoreNotAtomic = errors.New("database catalog: the system store cannot guard the create of a record")

// newDatabaseCatalog returns the catalog over the embedded node's system
// store, replicated with the node, as go-qrdb's own manager keeps its
// records. An isolated tenant's records are kept in its home store, resolved
// by the node's tenant store resolver. Records written before the catalog,
// in meta.json files, are not imported.
func (s *Server) newDatabaseCatalog(ctx context.Context) (database.Catalog, error) {
	node := s.getQRDBNode()
	if node == nil {
		return nil, errNodeStoreResolverUnavailable
	}
	svcs := node.Services()
	if svcs == nil || svcs.StoreResolver == nil {
		return nil, errNodeStoreResolverUnavailable
	}
	system, err := svcs.StoreResolver.Resolve(ctx, qrdbsdk.SystemTenantID)
	if err != nil {
		return nil, fmt.Errorf("resolve the system store: %w", err)
	}
	confined, err := kvstore.NewNamespacedKVStore(system, databaseCatalogNamespace)
	if err != nil {
		return nil, err
	}
	atomicSystem, ok := confined.(kvstore.AtomicKVStore)
	if !ok {
		return nil, errDatabaseCatalogStoreNotAtomic
	}
	var homes database.CatalogHomes
	if h, ok := svcs.StoreResolver.(database.CatalogHomes); ok {
		homes = namespacedCatalogHomes{CatalogHomes: h}
	}
	return database.NewKVCatalog(atomicSystem, homes)
}

// namespacedCatalogHomes locates an isolated tenant's home store through the
// node's tenant store resolver and confines it to the catalog's namespace.
type namespacedCatalogHomes struct {
	database.CatalogHomes
}

// Resolve implements tenant.StoreResolver.
func (h namespacedCatalogHomes) Resolve(ctx context.Context, tenantID string) (kvstore.KVStore, error) {
	home, err := h.CatalogHomes.Resolve(ctx, tenantID)
	if err != nil {
		return nil, err
	}
	return kvstore.NewNamespacedKVStore(home, databaseCatalogNamespace)
}
