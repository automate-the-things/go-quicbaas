// Copyright (c) 2026 Jeremy Hahn
// Copyright (c) 2026 Automate The Things, LLC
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

package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The object gRPC client takes its TLS from the same rule as every other
// verb (buildTLSConfig): the data directory's CA is trusted when --tls-ca is
// not given, --tls alone configures nothing, and with no CA and no client
// pair the connection is refused before dialing.
func TestCreateObjectStorageGRPCClient_UsesRootTLSRule(t *testing.T) {
	withClientTLSGlobals(t)
	origAddr, origTLS, origTimeout := address, tlsEnabled, globalTimeout
	t.Cleanup(func() { address, tlsEnabled, globalTimeout = origAddr, origTLS, origTimeout })
	address, globalTimeout = "127.0.0.1:1", time.Second

	t.Run("data-dir CA is trusted", func(t *testing.T) {
		dir := t.TempDir()
		dataDir = dir
		t.Cleanup(func() { dataDir = "" })
		require.NoError(t, os.MkdirAll(filepath.Join(dir, "certs"), 0o700))
		writeSelfSignedCertPEM(t, filepath.Join(dir, "certs", "ca-chain.crt"))

		client, err := createObjectStorageGRPCClient()
		require.NoError(t, err)
		require.NotNil(t, client)
		assert.NoError(t, client.Close())
	})

	t.Run("--tls alone is refused", func(t *testing.T) {
		tlsEnabled = true
		t.Cleanup(func() { tlsEnabled = false })

		client, err := createObjectStorageGRPCClient()
		require.Error(t, err)
		assert.Nil(t, client)
		assert.Contains(t, err.Error(), "TLS is required for gRPC connections")
	})

	t.Run("unparsable data-dir CA is a configuration error", func(t *testing.T) {
		dir := t.TempDir()
		dataDir = dir
		t.Cleanup(func() { dataDir = "" })
		require.NoError(t, os.MkdirAll(filepath.Join(dir, "certs"), 0o700))
		require.NoError(t, os.WriteFile(filepath.Join(dir, "certs", "ca-chain.crt"), []byte("not a pem"), 0o600))

		client, err := createObjectStorageGRPCClient()
		require.Error(t, err)
		assert.Nil(t, client)
		assert.Contains(t, err.Error(), "failed to parse CA certificate")
	})
}
