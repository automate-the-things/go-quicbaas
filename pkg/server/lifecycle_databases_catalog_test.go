//go:build !integration

// Copyright (c) 2026 Jeremy Hahn
// Copyright (c) 2026 Automate The Things, LLC
//
// This file is part of go-quicbaas.
//
// go-quicbaas is dual-licensed:
//
// 1. GNU Affero General Public License v3.0 (AGPL-3.0)
//   See LICENSE file or visit https://www.gnu.org/licenses/agpl-3.0.html
//
// 2. Commercial License
//   Contact licensing@automatethethings.com for commercial licensing options.

package server

import (
	"context"
	"log/slog"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	qrdbdatabase "github.com/jeremyhahn/go-qrdb/pkg/database"
	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/config"
	"github.com/jeremyhahn/go-quicbaas/pkg/testutil"
)

// newDatabasesServer boots a standalone node and the database subsystem over
// it, as Start does.
func newDatabasesServer(t *testing.T) *Server {
	t.Helper()
	saveAndRestoreLifecycleSeams(t)

	cfg := createTestConfig(t)
	t.Cleanup(func() { cleanupTestData(t, cfg) })
	cfg.Server.Mode = config.ServerModeStandalone
	cfg.Storage.Backend = config.StorageBackendMemory
	cfg.Databases.Enabled = true
	cfg.Databases.DataDir = filepath.Join(t.TempDir(), "databases")

	stubIAMSeam()

	srv, err := NewServer(cfg)
	require.NoError(t, err)
	require.NoError(t, srv.initStandaloneQRDBNode(), "qrdb node init must succeed")
	t.Cleanup(func() { _ = srv.stopQRDBNode() })
	require.NoError(t, srv.startService())
	require.NoError(t, srv.startDatabases())
	require.NotNil(t, srv.databaseManager)
	t.Cleanup(func() { _ = srv.databaseManager.Close() })
	return srv
}

// A database the subsystem creates is recorded in the catalog over the
// embedded node's system store, in this server's own namespace there, and a
// manager built afresh over that catalog opens it: what a restart finds.
func TestStartDatabases_RecordsDatabasesInTheNodeCatalog(t *testing.T) {
	srv := newDatabasesServer(t)
	ctx := context.Background()

	_, err := srv.databaseManager.Create(qrdbsdk.DatabaseConfig{
		Name:    "catalogued",
		Backend: qrdbsdk.BackendMemory,
	})
	require.NoError(t, err, "creating a database needs the catalog attached")

	catalog, err := srv.newDatabaseCatalog(ctx)
	require.NoError(t, err)
	metas, err := catalog.List(ctx)
	require.NoError(t, err)
	require.Len(t, metas, 1)
	assert.Equal(t, "catalogued", metas[0].Name)

	// The record sits in the node's system store under this server's
	// namespace, apart from the node's own database manager's records.
	system, err := srv.getQRDBNode().Services().StoreResolver.Resolve(ctx, qrdbsdk.SystemTenantID)
	require.NoError(t, err)
	key := qrdbdatabase.CatalogKey(metas[0].TenantID, metas[0].Name)
	inNamespace, err := system.Exists(ctx, databaseCatalogNamespace+key)
	require.NoError(t, err)
	assert.True(t, inNamespace, "the record is kept under %q", databaseCatalogNamespace)
	bare, err := system.Exists(ctx, key)
	require.NoError(t, err)
	assert.False(t, bare, "the record is not kept under the node manager's own key")

	again := qrdbsdk.NewManager(slog.Default(), t.TempDir())
	again.SetCatalog(catalog)
	t.Cleanup(func() { _ = again.Close() })
	require.NoError(t, again.OpenAll(ctx))
	var names []string
	for _, info := range again.List() {
		names = append(names, info.Name)
	}
	assert.Contains(t, names, "catalogued", "a manager over the same catalog opens the recorded database")
}

// A second database of the same name is refused by the catalog's guarded
// create.
func TestStartDatabases_CatalogRefusesADuplicateName(t *testing.T) {
	srv := newDatabasesServer(t)

	_, err := srv.databaseManager.Create(qrdbsdk.DatabaseConfig{Name: "twice", Backend: qrdbsdk.BackendMemory})
	require.NoError(t, err)
	_, err = srv.databaseManager.Create(qrdbsdk.DatabaseConfig{Name: "twice", Backend: qrdbsdk.BackendMemory})
	var exists *qrdbdatabase.AlreadyExistsError
	assert.ErrorAs(t, err, &exists)
}

// With no embedded node there is no store to keep the catalog in: the
// subsystem still starts, and creating a database is refused for want of
// the catalog.
func TestStartDatabases_NoNodeAttachesNoCatalog(t *testing.T) {
	srv := withTempServer(t)
	srv.config.Databases.Enabled = true
	srv.config.Databases.DataDir = filepath.Join(t.TempDir(), "databases")
	srv.quicBaaSService = testutil.NewMockQuicBaaS()

	require.NoError(t, srv.startDatabases())
	t.Cleanup(func() { _ = srv.databaseManager.Close() })

	_, err := srv.databaseManager.Create(qrdbsdk.DatabaseConfig{Name: "nowhere", Backend: qrdbsdk.BackendMemory})
	var required *qrdbdatabase.CatalogRequiredError
	assert.ErrorAs(t, err, &required)
}
