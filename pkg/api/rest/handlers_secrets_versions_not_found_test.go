//go:build rest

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
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/stretchr/testify/require"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	"github.com/jeremyhahn/go-quicbaas/pkg/secrets"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

type secretVersionsRaftNode struct{ interfaces.RaftNode }

// TestSecretVersionsREST_MissingSecretIsNotFound drives both routes that list
// a secret's versions over the real secrets service and manager.
func TestSecretVersionsREST_MissingSecretIsNotFound(t *testing.T) {
	manager, err := secrets.NewManager(&secrets.ManagerOptions{Backend: secrets.NewMemoryBackend(), AtRestEncrypted: true})
	require.NoError(t, err)
	store := qrdbsdk.NewMemoryKVStore()
	svc, err := service.NewServiceBuilder().
		WithConfig(&service.ServiceConfig{NodeID: 1, RequestTimeout: 5 * time.Second}).
		WithRaftNode(&secretVersionsRaftNode{}).
		WithSecretsManager(manager).
		WithKVStoreProvider(func(uint64) interface{} { return store }).
		Build()
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, svc.Close()) })
	_, err = svc.Secrets().StoreSecret(tenantctx.WithTenant(context.Background(), "acme"),
		&service.StoreSecretRequest{Name: "db-password", Data: []byte("v")})
	require.NoError(t, err)

	server, _, cleanup := setupMockServer(t)
	t.Cleanup(cleanup)
	server.service = svc
	router := chi.NewRouter()
	router.Get("/api/v1/secrets/*", server.HandleGetSecretOrVersions)
	router.Get("/api/v1/secrets-versions/*", server.HandleListSecretVersions)

	for _, route := range []struct{ name, prefix, query string }{
		{"versions query", "/api/v1/secrets/", "?versions=true"},
		{"versions route", "/api/v1/secrets-versions/", ""},
	} {
		t.Run(route.name, func(t *testing.T) {
			get := func(id string) *httptest.ResponseRecorder {
				req := httptest.NewRequest(http.MethodGet, route.prefix+id+route.query, nil)
				w := httptest.NewRecorder()
				router.ServeHTTP(w, req.WithContext(tenantctx.WithTenant(req.Context(), "acme")))
				return w
			}
			w := get("db-password")
			require.Equal(t, http.StatusOK, w.Code, w.Body.String())
			w = get("no-such-secret")
			require.Equal(t, http.StatusNotFound, w.Code, w.Body.String())
		})
	}
}
