//go:build rest

package rest

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// TestSecretsRoutes_NamedTenant checks every tenant-scoped secrets route, as
// the route table mounts it, answers 403 for a foreign X-Tenant-ID before the
// secrets service is reached, so a caller naming another tenant never reads,
// writes or deletes its own same-named secret, and runs a request naming the
// caller's own tenant or none.
func TestSecretsRoutes_NamedTenant(t *testing.T) {
	routes := map[string]bool{
		"GET /api/v1/secrets/":           false,
		"GET /api/v1/secrets/*":          false,
		"POST /api/v1/secrets/*":         false,
		"PUT /api/v1/secrets/*":          false,
		"DELETE /api/v1/secrets/*":       false,
		"GET /api/v1/secrets-prefix/*":   false,
		"GET /api/v1/secrets-versions/*": false,
		"GET /api/v1/secrets-watch/*":    false,
	}
	cases := []struct {
		name    string
		named   string
		refused bool
	}{
		{name: "another tenant", named: "tenant-a", refused: true},
		{name: "system tenant", named: tenantctx.SystemTenantID, refused: true},
		{name: "own tenant", named: "tenant-b"},
		{name: "no tenant named", named: ""},
	}

	server, mockService, cleanup := setupMockServerWithFuncMock(t)
	defer cleanup()
	reached := 0
	mockService.SecretsServiceFunc = func() service.SecretsService {
		reached++
		return nil
	}

	for _, spec := range Routes() {
		key := spec.Method + " " + spec.Pattern
		if _, ok := routes[key]; !ok {
			continue
		}
		routes[key] = true
		for _, tc := range cases {
			t.Run(key+"/"+tc.name, func(t *testing.T) {
				reached = 0
				rctx := chi.NewRouteContext()
				rctx.URLParams.Add("*", "app/key")
				req := httptest.NewRequest(spec.Method, "/api/v1/secrets/app/key", strings.NewReader(`{"data":"dmFsdWU="}`))
				ctx := tenantctx.WithTenant(req.Context(), "tenant-b")
				req = req.WithContext(context.WithValue(ctx, chi.RouteCtxKey, rctx))
				if tc.named != "" {
					req.Header.Set("X-Tenant-ID", tc.named)
				}
				w := httptest.NewRecorder()
				spec.Handler(server).ServeHTTP(w, req)

				if tc.refused {
					assert.Equal(t, http.StatusForbidden, w.Code, "body: %s", w.Body.String())
					assert.Contains(t, w.Body.String(), `"code":"forbidden"`)
					assert.Zero(t, reached, "the secrets service is not reached")
					return
				}
				assert.NotEqual(t, http.StatusForbidden, w.Code, "body: %s", w.Body.String())
			})
		}
	}
	for key, seen := range routes {
		require.True(t, seen, "route %s vanished from the table", key)
	}
}
