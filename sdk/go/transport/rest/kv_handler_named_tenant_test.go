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

	"github.com/jeremyhahn/go-quicbaas/sdk/go/service"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport"
)

// TestKVHandler_NamedTenant checks that KV put, get, delete and list name the context's
// tenant in X-Tenant-ID, and send no header when no tenant is bound.
func TestKVHandler_NamedTenant(t *testing.T) {
	requests := map[string]interface{}{
		"Put":    &service.PutRequest{EntityType: "users", ID: 7, Data: []byte(`{}`)},
		"Get":    &service.GetRequest{EntityType: "users", ID: 7},
		"Delete": &service.DeleteRequest{EntityType: "users", ID: 7},
		"List":   &service.ListRequest{EntityType: "users"},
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
					w.WriteHeader(http.StatusNotFound)
					_, _ = w.Write([]byte(`{"error":"not found"}`))
				}))
				defer server.Close()

				handler := newKVHandler(&Transport{
					baseURL: server.URL,
					client:  server.Client(),
					headers: map[string]string{},
				})
				ctx := context.Background()
				if tenantID != "" {
					ctx = transport.ContextWithTenant(ctx, tenantID)
				}
				// Put answers not-found with an error, Get with Found=false;
				// either way the request reached the server.
				_, _ = handler.handleRequest(ctx, method, req)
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
