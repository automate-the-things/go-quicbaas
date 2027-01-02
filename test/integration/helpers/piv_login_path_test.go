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

//go:build integration

package helpers

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

// newFakeComposedNode stands in for a composed node: the xkms module's PIV
// login mints a token quicbaas routes refuse, quicbaas's own PIV login mints
// one they accept.
func newFakeComposedNode(t *testing.T) (*http.Client, string, string) {
	t.Helper()
	writeJSON := func(w http.ResponseWriter, status int, v any) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(v)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v1/auth/login/piv", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{"access_token": "xkms-module-token", "expires_in": 900})
	})
	mux.HandleFunc(tenantCertLoginPath, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.TLS == nil || len(r.TLS.PeerCertificates) == 0 {
			writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "client certificate required"})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"access_token": "iam-token", "expires_in": 900})
	})
	mux.HandleFunc("/api/v1/tenants/acme/provision", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") == "Bearer iam-token" {
			writeJSON(w, http.StatusOK, map[string]any{"tenant_id": "acme"})
			return
		}
		writeJSON(w, http.StatusUnauthorized, map[string]any{
			"error": `platformtoken: signing key "xkms-jwt-signing" not found in issuer JWKS`,
		})
	})
	server, caPath := newLoginServer(t, mux)
	return server.Client(), server.URL, caPath
}

// provisionStatus posts a tenant provision with bearer and returns the status.
func provisionStatus(t *testing.T, client *http.Client, baseURL, bearer string) int {
	t.Helper()
	req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, baseURL+"/api/v1/tenants/acme/provision", nil)
	require.NoError(t, err)
	req.Header.Set("Authorization", "Bearer "+bearer)
	resp, err := client.Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	return resp.StatusCode
}

// TestAuthPIV_BearerIsAcceptedOnTenantProvision proves the system admin's PIV
// login helper logs in at quicbaas's PIV handler, whose tokens the node's
// routes verify, and not at the xkms module's login.
func TestAuthPIV_BearerIsAcceptedOnTenantProvision(t *testing.T) {
	client, baseURL, caPath := newFakeComposedNode(t)
	certPEM, keyPEM := newClientCertPair(t)
	dir := t.TempDir()
	certPath := filepath.Join(dir, "client.crt")
	keyPath := filepath.Join(dir, "client.key")
	require.NoError(t, os.WriteFile(certPath, certPEM, 0o600))
	require.NoError(t, os.WriteFile(keyPath, keyPEM, 0o600))
	t.Cleanup(func() {
		pivAuthCache.Lock()
		delete(pivAuthCache.tokens, baseURL+"|"+certPath+"|"+keyPath+"|"+caPath)
		pivAuthCache.Unlock()
	})

	bearer, _, err := authPIV(context.Background(), baseURL, certPath, keyPath, caPath)
	require.NoError(t, err)
	require.Equal(t, "iam-token", bearer, "the system admin logs in at quicbaas's PIV handler")

	// The fake node requires a client certificate on every request.
	pair, err := tls.X509KeyPair(certPEM, keyPEM)
	require.NoError(t, err)
	transport, ok := client.Transport.(*http.Transport)
	require.True(t, ok)
	transport = transport.Clone()
	transport.TLSClientConfig.Certificates = []tls.Certificate{pair}
	mtls := &http.Client{Transport: transport}
	require.Equal(t, http.StatusOK, provisionStatus(t, mtls, baseURL, bearer))
}
