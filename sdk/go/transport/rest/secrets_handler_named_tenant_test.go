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

package rest

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	secretsclient "github.com/jeremyhahn/go-quicbaas/sdk/go/client/secrets"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport"
)

// secretsNamedTenantGetReq mirrors the internal Get/GetData/Delete request.
type secretsNamedTenantGetReq struct {
	Path    string
	Version int
}

// TestSecretsHandler_NamedTenant checks every secrets request names the
// context's tenant in X-Tenant-ID, so the server can refuse a foreign target
// before the secret is read or written, and sends no header when no tenant is
// bound.
func TestSecretsHandler_NamedTenant(t *testing.T) {
	requests := map[string]interface{}{
		"Store":        &secretsclient.StoreSecretRequest{Path: "app/key", Data: map[string]interface{}{"v": "x"}},
		"Ensure":       &secretsclient.EnsureSecretRequest{Path: "app/key", Length: 16, Encoding: "base64"},
		"Get":          &secretsNamedTenantGetReq{Path: "app/key"},
		"GetData":      &secretsNamedTenantGetReq{Path: "app/key"},
		"List":         &struct{ Prefix string }{Prefix: "app"},
		"Delete":       &secretsNamedTenantGetReq{Path: "app/key"},
		"ListVersions": &secretsListVersionsReq{SecretID: "app/key"},
		"Rotate":       &secretsclient.RotateSecretRequest{SecretID: "app/key", NewData: []byte(`{"v":1}`)},
		"Rollback":     &secretsclient.RollbackSecretRequest{SecretID: "app/key", TargetVersion: 1},
		"UpdateStatus": &secretsclient.UpdateSecretStatusRequest{SecretID: "app/key", Status: secretsclient.SecretStatusEnabled},
	}
	for method, req := range requests {
		for _, tenantID := range []string{"tenant-a", ""} {
			t.Run(method+"/"+tenantID, func(t *testing.T) {
				var got []string
				reached := false
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					reached = true
					got = r.Header.Values("X-Tenant-ID")
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(http.StatusForbidden)
					_, _ = w.Write([]byte(`{"error":"forbidden"}`))
				}))
				defer server.Close()

				handler := newSecretsRESTHandler(&Transport{
					baseURL: server.URL,
					client:  server.Client(),
					headers: map[string]string{},
				})
				ctx := context.Background()
				if tenantID != "" {
					ctx = transport.ContextWithTenant(ctx, tenantID)
				}
				_, err := handler.handleRequest(ctx, method, req)
				require.Error(t, err, "the refusal reaches the caller")
				require.True(t, reached, "request reached the server")

				if tenantID == "" {
					assert.Empty(t, got)
				} else {
					assert.Equal(t, []string{tenantID}, got)
				}
			})
		}
	}
}
