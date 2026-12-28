//go:build !integration

// Copyright (c) 2026 Jeremy Hahn
// Copyright (c) 2026 Automate The Things, LLC
//
// This file is part of go-quicbaas.

package server

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/jeremyhahn/go-qrdb/pkg/server/lifecycle"
	qrdbtenant "github.com/jeremyhahn/go-qrdb/pkg/tenant"
	"github.com/jeremyhahn/go-qrdb/pkg/volume"
	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/auth"
	"github.com/jeremyhahn/go-quicbaas/pkg/config"
)

// startSealEnabledServer starts a whole server on cfg whose system barrier the
// data directory seals, and stops it when the test ends.
func startSealEnabledServer(t *testing.T, cfg *config.Config) *Server {
	t.Helper()
	cfg.Server.Embedded = true // Start returns once the server is up
	cfg.Seal.Enabled = true
	cfg.Seal.Strategy = "passphrase"
	srv, err := NewServer(cfg, WithSealPassphrase([]byte("volume-pool-passphrase")))
	require.NoError(t, err)
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		assert.NoError(t, srv.Shutdown(ctx))
	})
	require.NoError(t, srv.Start())
	return srv
}

// TestDefaultVolumePool_FreshDataDirectoryRegistersATenantBarrier proves a
// server started on a data directory that did not exist makes its default
// volume pool, closed to other users, and registers a tenant barrier on it.
func TestDefaultVolumePool_FreshDataDirectoryRegistersATenantBarrier(t *testing.T) {
	srv := startSealEnabledServer(t, createTestConfig(t))
	ctx := context.Background()

	info, err := os.Stat(filepath.Join(srv.config.Storage.DataDir, "tenant-pools", "default"))
	if assert.NoError(t, err, "the default volume pool has a directory") {
		assert.True(t, info.IsDir())
		assert.Equal(t, fs.FileMode(0o700), info.Mode().Perm())
	}

	_, err = srv.rawQRDBTenantServicer().CreateTenant(ctx, "acme", "acme", qrdbtenant.IsolationPrefix)
	require.NoError(t, err)
	// The barrier service reads the subject the transport verified, and
	// go-qrdb reads its own identity: the authentication middleware sets both.
	identity := &qrdbsdk.Identity{Subject: "acme-admin", TenantID: "acme", Roles: []string{"admin"}}
	owner := auth.ContextWithIdentitySubject(qrdbsdk.WithIdentity(ctx, identity))
	barriers := srv.buildTenantBarrierService()
	require.NotNil(t, barriers)
	_, err = barriers.TenantBarrierInit(owner, "acme", []byte("acme-barrier-passphrase"), 0, 0, "passphrase")
	require.NoError(t, err, "a tenant barrier registers on the default volume pool")
}

// TestDefaultVolumePool_UnmakeableDirectoryFailsTheNode proves the node does
// not start without its default volume pool: a pool directory that cannot be
// made is an error that names the step.
func TestDefaultVolumePool_UnmakeableDirectoryFailsTheNode(t *testing.T) {
	srv := withTempServer(t)
	dataDir := srv.config.Storage.DataDir
	require.NoError(t, os.MkdirAll(dataDir, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(dataDir, "tenant-pools"), nil, 0o600))
	t.Cleanup(func() { assert.NoError(t, srv.stopQRDBNode()) })

	err := srv.initStandaloneQRDBNode()
	var nodeErr *QRDBNodeError
	require.ErrorAs(t, err, &nodeErr)
	assert.Equal(t, "make default volume pool directory", nodeErr.Stage)
}

// defaultPoolCatalog opens the volume pool catalog of the server's node.
func defaultPoolCatalog(t *testing.T, srv *Server) *volume.Catalog {
	t.Helper()
	svcs := srv.getQRDBNode().Services()
	require.NotNil(t, svcs)
	registry, err := lifecycle.NewVolumeRegistry()
	require.NoError(t, err)
	catalog, err := volume.NewCatalog(lifecycle.NewVolumeCatalogKVServicer(svcs.KV), svcs.Transaction, registry)
	require.NoError(t, err)
	return catalog
}

// defaultPoolRecord reads the catalog record of the default volume pool.
func defaultPoolRecord(t *testing.T, srv *Server) volume.Pool {
	t.Helper()
	detail, err := defaultPoolCatalog(t, srv).GetPool(context.Background(), defaultVolumePoolName)
	require.NoError(t, err)
	return detail.Pool
}

// TestDefaultVolumePool_RestartKeepsTheDirectoryAndTheRecord proves a node
// that starts on a data directory which has the pool directory and the catalog
// record starts without an error and changes neither.
func TestDefaultVolumePool_RestartKeepsTheDirectoryAndTheRecord(t *testing.T) {
	cfg := createTestConfig(t)
	cfg.Storage.Backend = config.StorageBackendPebble // the record must survive the restart
	path := defaultVolumePoolPath(cfg)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()

	first := startSealEnabledServer(t, cfg)
	recorded := defaultPoolRecord(t, first)
	require.NoError(t, first.Shutdown(ctx))
	// A mode the node itself never sets, and a file it did not make.
	require.NoError(t, os.Chmod(path, 0o750))
	kept := filepath.Join(path, "kept")
	require.NoError(t, os.WriteFile(kept, []byte("kept"), 0o600))
	before, err := os.Stat(path)
	require.NoError(t, err)

	second := startSealEnabledServer(t, cfg)
	after, err := os.Stat(path)
	require.NoError(t, err)
	assert.True(t, os.SameFile(before, after), "the restart made another directory")
	assert.Equal(t, fs.FileMode(0o750), after.Mode().Perm())
	content, err := os.ReadFile(kept)
	require.NoError(t, err)
	assert.Equal(t, "kept", string(content))
	assert.Equal(t, recorded, defaultPoolRecord(t, second))
}

// TestDefaultVolumePool_OneConditionForConfigurationDirectoryAndRecord proves
// the node's configuration, the directory and the catalog record follow one
// condition: a node with a data directory and no other pool provides the
// default pool, and a pool the operator names is left to the operator.
func TestDefaultVolumePool_OneConditionForConfigurationDirectoryAndRecord(t *testing.T) {
	own := func(cfg *config.Config) qrdbsdk.DaemonVolumePoolConfig {
		return qrdbsdk.DaemonVolumePoolConfig{Name: "default", Path: defaultVolumePoolPath(cfg)}
	}
	for name, tc := range map[string]struct {
		dataDir    bool
		configured func(cfg *config.Config) []qrdbsdk.DaemonVolumePoolConfig
		provides   bool
	}{
		"no pool configured": {true, func(*config.Config) []qrdbsdk.DaemonVolumePoolConfig { return nil }, true},
		"the node's own pool configured": {true, func(cfg *config.Config) []qrdbsdk.DaemonVolumePoolConfig {
			return []qrdbsdk.DaemonVolumePoolConfig{own(cfg)}
		}, true},
		"no data directory": {false, func(*config.Config) []qrdbsdk.DaemonVolumePoolConfig { return nil }, false},
		"another pool named by the operator": {true, func(*config.Config) []qrdbsdk.DaemonVolumePoolConfig {
			return []qrdbsdk.DaemonVolumePoolConfig{{Name: "fast", Path: "/srv/fast"}}
		}, false},
		"the operator's default on another path": {true, func(*config.Config) []qrdbsdk.DaemonVolumePoolConfig {
			return []qrdbsdk.DaemonVolumePoolConfig{{Name: "default", Path: "/srv/pool"}}
		}, false},
		"the operator's default with a provider": {true, func(cfg *config.Config) []qrdbsdk.DaemonVolumePoolConfig {
			pool := own(cfg)
			pool.Provider = "luks2"
			return []qrdbsdk.DaemonVolumePoolConfig{pool}
		}, false},
	} {
		t.Run(name, func(t *testing.T) {
			cfg := config.Default()
			cfg.Storage.DataDir = ""
			cfg.Seal.BarrierDir = ""
			if tc.dataDir {
				cfg.Storage.DataDir = t.TempDir()
			}
			configured := tc.configured(cfg)

			pool, provides := nodeDefaultVolumePool(cfg, configured)
			assert.Equal(t, tc.provides, provides)
			require.NoError(t, makeDefaultVolumePoolDir(cfg, configured))
			node := buildMemoryStandaloneNode(t)
			t.Cleanup(func() { assert.NoError(t, node.Close()) })
			srv := &Server{config: cfg, qrdbNode: node, nodeVolumePools: configured}
			require.NoError(t, srv.recordDefaultVolumePool(context.Background()))

			pools, err := defaultPoolCatalog(t, srv).ListPools(context.Background())
			require.NoError(t, err)
			if !tc.provides {
				assert.Empty(t, pool)
				assert.Empty(t, pools, "the node recorded a pool it does not provide")
				if tc.dataDir {
					assert.NoDirExists(t, defaultVolumePoolPath(cfg))
				}
				return
			}
			assert.Equal(t, own(cfg), pool)
			assert.DirExists(t, pool.Path)
			require.Len(t, pools, 1)
			assert.Equal(t, "default", pools[0].Name)
			qcfg, err := buildQRDBConfig(cfg, false)
			require.NoError(t, err)
			assert.Equal(t, []qrdbsdk.DaemonVolumePoolConfig{pool}, qcfg.Storage.VolumePools)
		})
	}
}
