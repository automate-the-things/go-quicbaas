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

//go:build !integration

package server

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	qrdbdatabase "github.com/jeremyhahn/go-qrdb/pkg/database"
	qrdbkvstore "github.com/jeremyhahn/go-qrdb/pkg/kvstore"
	"github.com/jeremyhahn/go-qrdb/pkg/server/lifecycle"
	qrdbtenant "github.com/jeremyhahn/go-qrdb/pkg/tenant"
	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/config"
	pkgerrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
)

// databaseHomes is a node's tenant store resolver over one isolated tenant,
// whose home is a store of its own.
type databaseHomes struct {
	isolated string
	home     qrdbkvstore.KVStore
}

func (h databaseHomes) InHome(_ context.Context, tenantID string) (bool, error) {
	return tenantID == h.isolated, nil
}

func (h databaseHomes) Resolve(context.Context, string) (qrdbsdk.KVStore, error) {
	return h.home, nil
}

// startDatabaseServer boots a standalone server on cfg as far as its database
// subsystem. stop releases everything, as a shutdown does; the test's cleanup
// calls it again, which is a no-op.
func startDatabaseServer(t *testing.T, cfg *config.Config) (srv *Server, stop func()) {
	t.Helper()
	srv, err := NewServer(cfg)
	require.NoError(t, err)
	stopped := false
	stop = func() {
		if stopped {
			return
		}
		stopped = true
		require.NoError(t, srv.Shutdown(context.Background()))
	}
	t.Cleanup(stop)
	require.NoError(t, srv.initStandaloneQRDBNode())
	require.NoError(t, srv.startService())
	require.NoError(t, srv.startDatabases())
	return srv, stop
}

func databaseServerConfig(t *testing.T) *config.Config {
	t.Helper()
	saveAndRestoreLifecycleSeams(t)
	stubIAMSeam()
	cfg := createTestConfig(t)
	t.Cleanup(func() { cleanupTestData(t, cfg) })
	cfg.Server.Mode = config.ServerModeStandalone
	cfg.Storage.Backend = config.StorageBackendPebble
	cfg.Storage.DataDir = t.TempDir()
	cfg.Databases.Enabled = true
	cfg.Databases.DataDir = filepath.Join(t.TempDir(), "databases")
	return cfg
}

// A tenant's database is recorded in the node's replicated store: a restarted
// server finds it again, for that tenant only, and a dropped one stays gone.
func TestStartDatabases_TenantDatabaseSurvivesARestart(t *testing.T) {
	cfg := databaseServerConfig(t)
	acme := qrdbtenant.WithTenantID(context.Background(), "acme")
	other := qrdbtenant.WithTenantID(context.Background(), "other")

	srv, stop := startDatabaseServer(t, cfg)
	for _, id := range []string{"acme", "other"} {
		_, err := srv.qrdbNodeServices().Tenant.CreateTenant(context.Background(), id, id, qrdbtenant.IsolationPrefix)
		require.NoError(t, err)
	}
	databases := srv.Service().Database()
	for _, name := range []string{"orders", "scratch"} {
		_, err := databases.CreateDatabase(acme, &service.CreateDatabaseRequest{Name: name, Backend: string(qrdbdatabase.BackendPebble)})
		require.NoError(t, err)
	}
	require.NoError(t, databases.DropDatabase(acme, "scratch"))
	stop()

	restarted, _ := startDatabaseServer(t, cfg)
	databases = restarted.Service().Database()
	found, err := databases.GetDatabase(acme, "orders")
	require.NoError(t, err)
	require.Equal(t, "acme", found.TenantID)
	require.Equal(t, string(qrdbdatabase.StatusOpen), found.Status)

	owned, err := databases.ListDatabases(acme)
	require.NoError(t, err)
	require.Len(t, owned, 1, "the dropped database must not come back")

	_, err = databases.GetDatabase(other, "orders")
	require.Error(t, err, "another tenant must not see the database")
	foreign, err := databases.ListDatabases(other)
	require.NoError(t, err)
	require.Empty(t, foreign)
}

// The record of a tenant isolated in a home is written to that home and never
// to the node's system store.
func TestLiveNodeDatabases_IsolatedTenantRecordStaysInItsHome(t *testing.T) {
	srv, _ := startDatabaseServer(t, databaseServerConfig(t))
	ctx := context.Background()
	home := qrdbkvstore.NewMemoryKVStore()
	node := &lifecycle.Node{
		KV:            srv.qrdbNodeServices().KV,
		StoreResolver: databaseHomes{isolated: "vault", home: home},
	}
	live := &liveNodeDatabases{services: func() *lifecycle.Node { return node }}

	require.NoError(t, live.Create(ctx, qrdbdatabase.DatabaseMeta{TenantID: "vault", Name: "ledger", Backend: qrdbdatabase.BackendPebble}))

	stored, err := home.Get(ctx, qrdbdatabase.CatalogKey("vault", "ledger"))
	require.NoError(t, err)
	require.NotEmpty(t, stored)
	systemRecords, err := live.List(ctx)
	require.NoError(t, err)
	require.Empty(t, systemRecords, "the system store must not name an isolated tenant's database")
	records, err := live.ListTenant(ctx, "vault")
	require.NoError(t, err)
	require.Len(t, records, 1)
}

// A database that cannot be recorded is not created: the caller is told that
// the node is unavailable, and nothing is left under the data directory.
func TestLiveNodeDatabases_CreateWithoutADataPlaneLeavesNothing(t *testing.T) {
	dataDir := t.TempDir()
	live := &liveNodeDatabases{services: func() *lifecycle.Node { return nil }}
	manager := qrdbsdk.NewManager(nil, dataDir)
	t.Cleanup(func() { require.NoError(t, manager.Close()) })
	manager.SetKeyspaceReclaimer(live)
	manager.SetCatalog(live)

	_, err := manager.CreateForTenant(qrdbtenant.WithTenantID(context.Background(), "acme"),
		qrdbsdk.DatabaseConfig{Name: "orders", Backend: qrdbsdk.BackendPebble})

	require.ErrorIs(t, err, ErrTenantStoreUnavailable)
	require.True(t, hasErrorCode(err, pkgerrors.ErrUnavailable), "got %v", err)
	require.Empty(t, manager.List())
	require.NoDirExists(t, filepath.Join(dataDir, "databases", "tenants.d", "acme", "orders"))
}

// Every call is refused as unavailable while the node serves no data plane,
// and while its resolver cannot tell an isolated tenant from a shared one.
func TestLiveNodeDatabases_RefusedWithoutADataPlane(t *testing.T) {
	srv, _ := startDatabaseServer(t, databaseServerConfig(t))
	ctx := context.Background()
	nodes := map[string]*lifecycle.Node{
		"no node":       nil,
		"no data plane": {},
		"no homes":      {KV: srv.qrdbNodeServices().KV, StoreResolver: fakeQRDBResolver{}},
	}
	for name, node := range nodes {
		t.Run(name, func(t *testing.T) {
			live := &liveNodeDatabases{services: func() *lifecycle.Node { return node }}
			_, getErr := live.Get(ctx, "acme", "orders")
			_, listErr := live.List(ctx)
			_, listTenantErr := live.ListTenant(ctx, "acme")
			for op, err := range map[string]error{
				"create":      live.Create(ctx, qrdbdatabase.DatabaseMeta{TenantID: "acme", Name: "orders"}),
				"update":      live.Update(ctx, "acme", "orders", "", func(*qrdbdatabase.DatabaseMeta) error { return nil }),
				"get":         getErr,
				"delete":      live.Delete(ctx, "acme", "orders", "", ""),
				"list":        listErr,
				"list tenant": listTenantErr,
				"reclaim":     live.ReclaimDatabaseKeyspace(ctx, "acme", "orders", "", ""),
				"fence":       live.FenceDatabaseKeyspace(ctx, "acme", "orders", "", ""),
				"unfence":     live.UnfenceDatabaseKeyspace(ctx, "acme", "orders", "", ""),
			} {
				require.ErrorIs(t, err, ErrTenantStoreUnavailable, op)
				require.True(t, hasErrorCode(err, pkgerrors.ErrUnavailable), "%s: got %v", op, err)
			}
		})
	}
}
