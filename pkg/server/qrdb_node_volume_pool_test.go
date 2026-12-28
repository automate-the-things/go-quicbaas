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

	qrdbtenant "github.com/jeremyhahn/go-qrdb/pkg/tenant"
	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/auth"
)

// startSealEnabledServer starts a whole server whose system barrier the given
// data directory seals, and stops it when the test ends.
func startSealEnabledServer(t *testing.T) *Server {
	t.Helper()
	cfg := createTestConfig(t)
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
	srv := startSealEnabledServer(t)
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
