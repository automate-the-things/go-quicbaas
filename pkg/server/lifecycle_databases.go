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
	"log/slog"
	"path/filepath"

	qrdbdatabase "github.com/jeremyhahn/go-qrdb/pkg/database"
	qrdbkvstore "github.com/jeremyhahn/go-qrdb/pkg/kvstore"
	"github.com/jeremyhahn/go-qrdb/pkg/server/lifecycle"
	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	dberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
)

// liveNodeDatabases gives the tenant database manager what it needs from the
// embedded qrdb node: the catalog that records every tenant database, and the
// reclaimer that deletes a dropped database's data from the shared store.
//
// It holds neither. Each call asks services for the node's present service
// graph, which the node replaces when the system barrier is unsealed and when
// its encryption is migrated (see currentStoreResolver). While there is no
// graph with a data plane, every call answers ErrTenantStoreUnavailable,
// classified ErrUnavailable.
type liveNodeDatabases struct {
	services func() *lifecycle.Node
}

var (
	_ qrdbdatabase.Catalog           = (*liveNodeDatabases)(nil)
	_ qrdbdatabase.KeyspaceReclaimer = (*liveNodeDatabases)(nil)
)

// catalog returns the catalog over the node's replicated system store. The
// node's own tenant store resolver locates the homes, so the records of a
// tenant isolated in a home are kept there and never in the system store; a
// node without such a resolver has no catalog.
func (d *liveNodeDatabases) catalog() (*qrdbdatabase.KVCatalog, error) {
	svcs := d.services()
	if svcs == nil || svcs.KV == nil {
		return nil, databasesUnavailable("database.catalog")
	}
	homes, ok := svcs.StoreResolver.(qrdbdatabase.CatalogHomes)
	if !ok {
		return nil, databasesUnavailable("database.catalog")
	}
	system, ok := lifecycle.NewKVStoreAdapter(svcs.KV).(qrdbkvstore.AtomicKVStore)
	if !ok {
		return nil, databasesUnavailable("database.catalog")
	}
	return qrdbdatabase.NewKVCatalog(system, homes)
}

// Create implements qrdbdatabase.Catalog.
func (d *liveNodeDatabases) Create(ctx context.Context, meta qrdbdatabase.DatabaseMeta) error {
	c, err := d.catalog()
	if err != nil {
		return err
	}
	return c.Create(ctx, meta)
}

// Update implements qrdbdatabase.Catalog.
func (d *liveNodeDatabases) Update(ctx context.Context, tenantID, name, incarnation string, mutate func(*qrdbdatabase.DatabaseMeta) error) error {
	c, err := d.catalog()
	if err != nil {
		return err
	}
	return c.Update(ctx, tenantID, name, incarnation, mutate)
}

// Get implements qrdbdatabase.Catalog.
func (d *liveNodeDatabases) Get(ctx context.Context, tenantID, name string) (qrdbdatabase.DatabaseMeta, error) {
	c, err := d.catalog()
	if err != nil {
		return qrdbdatabase.DatabaseMeta{}, err
	}
	return c.Get(ctx, tenantID, name)
}

// Delete implements qrdbdatabase.Catalog.
func (d *liveNodeDatabases) Delete(ctx context.Context, tenantID, name, incarnation, dropClaim string) error {
	c, err := d.catalog()
	if err != nil {
		return err
	}
	return c.Delete(ctx, tenantID, name, incarnation, dropClaim)
}

// List implements qrdbdatabase.Catalog.
func (d *liveNodeDatabases) List(ctx context.Context) ([]qrdbdatabase.DatabaseMeta, error) {
	c, err := d.catalog()
	if err != nil {
		return nil, err
	}
	return c.List(ctx)
}

// ListTenant implements qrdbdatabase.Catalog.
func (d *liveNodeDatabases) ListTenant(ctx context.Context, tenantID string) ([]qrdbdatabase.DatabaseMeta, error) {
	c, err := d.catalog()
	if err != nil {
		return nil, err
	}
	return c.ListTenant(ctx, tenantID)
}

// reclaimer returns the reclaimer of the node's present service graph.
func (d *liveNodeDatabases) reclaimer() (qrdbdatabase.KeyspaceReclaimer, error) {
	svcs := d.services()
	if svcs == nil || svcs.KeyspaceReclaim == nil {
		return nil, databasesUnavailable("database.reclaim")
	}
	return svcs.KeyspaceReclaim, nil
}

// ReclaimDatabaseKeyspace implements qrdbdatabase.KeyspaceReclaimer.
func (d *liveNodeDatabases) ReclaimDatabaseKeyspace(ctx context.Context, tenantID, database, incarnation, claim string) error {
	r, err := d.reclaimer()
	if err != nil {
		return err
	}
	return r.ReclaimDatabaseKeyspace(ctx, tenantID, database, incarnation, claim)
}

// FenceDatabaseKeyspace implements qrdbdatabase.KeyspaceReclaimer.
func (d *liveNodeDatabases) FenceDatabaseKeyspace(ctx context.Context, tenantID, database, incarnation, claim string) error {
	r, err := d.reclaimer()
	if err != nil {
		return err
	}
	return r.FenceDatabaseKeyspace(ctx, tenantID, database, incarnation, claim)
}

// UnfenceDatabaseKeyspace implements qrdbdatabase.KeyspaceReclaimer.
func (d *liveNodeDatabases) UnfenceDatabaseKeyspace(ctx context.Context, tenantID, database, incarnation, claim string) error {
	r, err := d.reclaimer()
	if err != nil {
		return err
	}
	return r.UnfenceDatabaseKeyspace(ctx, tenantID, database, incarnation, claim)
}

// databasesUnavailable is the refusal of op while the embedded node serves no
// data plane.
func databasesUnavailable(op string) error {
	return &dberrors.QBError{Code: dberrors.ErrUnavailable, Op: op, Err: ErrTenantStoreUnavailable}
}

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
// Every tenant database is recorded in the catalog in the embedded node's
// replicated store (see liveNodeDatabases). The qrdb Manager.OpenAll call
// during initialization opens the databases recorded in the system store; a
// database recorded in an isolated tenant's home opens at its first use.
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
	// lifecycle (create, open, drop, list). It keeps each database's store
	// under dataDir and its record in the catalog attached below.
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

	// A cluster member records its Raft address, the identity the embedded
	// node uses, on each database whose store only this node holds, so no
	// other member opens it. A standalone node is the only node and records
	// none.
	if s.isClusterMode() {
		dbManager.SetLocalNode(s.config.Raft.RaftAddress)
	}
	nodeDatabases := &liveNodeDatabases{services: s.qrdbNodeServices}
	dbManager.SetKeyspaceReclaimer(nodeDatabases)
	dbManager.SetCatalog(nodeDatabases)

	// Open the databases the catalog records. On a sealed node there is no
	// catalog to read yet: a database then opens at its first use after the
	// barrier is unsealed.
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
