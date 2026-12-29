//go:build rest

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

package rest

import (
	"crypto/tls"
	"crypto/x509"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/logger"
	"github.com/jeremyhahn/go-quicbaas/pkg/testutil/tls12peer"
)

func TestWithTLS(t *testing.T) {
	log, err := logger.New(logger.LogConfig{
		Level:  "error",
		Format: "json",
		Output: "stdout",
	})
	require.NoError(t, err)

	t.Run("sets up TLS without certificates", func(t *testing.T) {
		peer := tls12peer.Start(t, &tls.Config{MaxVersion: tls.VersionTLS12})
		client, err := NewRESTClient(peer.URL, log, WithTLS("", "", ""))
		require.NoError(t, err)
		defer client.Close()
		peer.RequireClientRefuses(t, client.httpClient)
	})

	t.Run("returns error for non-existent cert file", func(t *testing.T) {
		_, err := NewRESTClient("http://localhost:8080", log, WithTLS("/nonexistent/cert.pem", "/nonexistent/key.pem", ""))
		require.Error(t, err)
		assert.Contains(t, err.Error(), "load client certificates failed")
	})

	t.Run("returns error for non-existent CA file", func(t *testing.T) {
		_, err := NewRESTClient("http://localhost:8080", log, WithTLS("", "", "/nonexistent/ca.pem"))
		require.Error(t, err)
		assert.Contains(t, err.Error(), "read CA certificate failed")
	})

	t.Run("returns error for invalid CA certificate", func(t *testing.T) {
		// Create a temp file with invalid certificate content
		tmpDir := t.TempDir()
		caFile := filepath.Join(tmpDir, "invalid_ca.pem")
		err := os.WriteFile(caFile, []byte("not a valid certificate"), 0600)
		require.NoError(t, err)

		_, err = NewRESTClient("http://localhost:8080", log, WithTLS("", "", caFile))
		require.Error(t, err)
		assert.Contains(t, err.Error(), "invalid CA certificate format")
	})
}

func TestWithTLSConfig(t *testing.T) {
	log, err := logger.New(logger.LogConfig{
		Level:  "error",
		Format: "json",
		Output: "stdout",
	})
	require.NoError(t, err)

	t.Run("returns error for nil config", func(t *testing.T) {
		_, err := NewRESTClient("http://localhost:8080", log, WithTLSConfig(nil))
		require.Error(t, err)
		assert.Contains(t, err.Error(), "tlsConfig cannot be nil")
	})

	t.Run("sets TLS config correctly", func(t *testing.T) {
		var version uint16
		srv := httptest.NewTLSServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
			version = r.TLS.Version
		}))
		defer srv.Close()
		roots := x509.NewCertPool()
		roots.AddCert(srv.Certificate())
		client, err := NewRESTClient(srv.URL, log, WithTLSConfig(&tls.Config{MinVersion: tls.VersionTLS13, RootCAs: roots}))
		require.NoError(t, err)
		defer client.Close()

		// The server's certificate verifies only against the caller's roots.
		resp, err := client.httpClient.Get(srv.URL)
		require.NoError(t, err)
		require.NoError(t, resp.Body.Close())
		assert.Equal(t, uint16(tls.VersionTLS13), version)
	})
}

func TestWithTimeout(t *testing.T) {
	log, err := logger.New(logger.LogConfig{
		Level:  "error",
		Format: "json",
		Output: "stdout",
	})
	require.NoError(t, err)

	t.Run("returns error for zero timeout", func(t *testing.T) {
		_, err := NewRESTClient("http://localhost:8080", log, WithTimeout(0))
		require.Error(t, err)
		assert.Contains(t, err.Error(), "timeout must be positive")
	})

	t.Run("returns error for negative timeout", func(t *testing.T) {
		_, err := NewRESTClient("http://localhost:8080", log, WithTimeout(-1))
		require.Error(t, err)
		assert.Contains(t, err.Error(), "timeout must be positive")
	})
}
