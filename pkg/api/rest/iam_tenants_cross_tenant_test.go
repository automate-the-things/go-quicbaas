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

	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// tenantByIDRequest builds a request naming tenantID in its URL, made by the
// caller bind gives it.
func tenantByIDRequest(method, tenantID, body string, bind func(context.Context) context.Context) *http.Request {
	rctx := chi.NewRouteContext()
	rctx.URLParams.Add("tenant_id", tenantID)
	req := httptest.NewRequest(method, "/api/v1/tenants/"+tenantID, strings.NewReader(body))
	return req.WithContext(context.WithValue(bind(req.Context()), chi.RouteCtxKey, rctx))
}

func TestIAMTenantsCrossTenant_ByIDNamesOnlyTheCallersTenant(t *testing.T) {
	asTenantA := func(ctx context.Context) context.Context { return tenantctx.WithTenant(ctx, "tenant-a") }
	handlers := []struct {
		name   string
		method string
		body   string
		serve  func(h *IAMHandler) http.HandlerFunc
		ok     int
	}{
		{"get", http.MethodGet, "", func(h *IAMHandler) http.HandlerFunc { return h.GetTenant }, http.StatusOK},
		{"update", http.MethodPut, `{"name":"Renamed"}`, func(h *IAMHandler) http.HandlerFunc { return h.UpdateTenant }, http.StatusOK},
		{"delete", http.MethodDelete, "", func(h *IAMHandler) http.HandlerFunc { return h.DeleteTenant }, http.StatusNoContent},
	}
	for _, hc := range handlers {
		t.Run(hc.name+"/another tenant is refused", func(t *testing.T) {
			_, _, memStorage, handler, cleanup := setupIAMTestServer(t)
			defer cleanup()
			sys := tenantctx.WithSystem(context.Background())
			require.NoError(t, memStorage.CreateTenant(sys, &iam.Tenant{ID: "tenant-b", Name: "Tenant B"}))

			w := httptest.NewRecorder()
			hc.serve(handler)(w, tenantByIDRequest(hc.method, "tenant-b", hc.body, asTenantA))

			assert.Equal(t, http.StatusForbidden, w.Code, "body: %s", w.Body.String())
			got, err := memStorage.GetTenant(sys, "tenant-b")
			require.NoError(t, err, "the other tenant is not deleted")
			assert.Equal(t, "Tenant B", got.Name, "the other tenant is not updated")
		})

		t.Run(hc.name+"/the caller's own tenant passes", func(t *testing.T) {
			_, _, memStorage, handler, cleanup := setupIAMTestServer(t)
			defer cleanup()
			require.NoError(t, memStorage.CreateTenant(tenantctx.WithSystem(context.Background()),
				&iam.Tenant{ID: "tenant-a", Name: "Tenant A"}))

			w := httptest.NewRecorder()
			hc.serve(handler)(w, tenantByIDRequest(hc.method, "tenant-a", hc.body, asTenantA))

			assert.Equal(t, hc.ok, w.Code, "body: %s", w.Body.String())
		})

		t.Run(hc.name+"/a system caller names any tenant", func(t *testing.T) {
			_, _, memStorage, handler, cleanup := setupIAMTestServer(t)
			defer cleanup()
			require.NoError(t, memStorage.CreateTenant(tenantctx.WithSystem(context.Background()),
				&iam.Tenant{ID: "tenant-b", Name: "Tenant B"}))

			w := httptest.NewRecorder()
			hc.serve(handler)(w, tenantByIDRequest(hc.method, "tenant-b", hc.body, tenantctx.WithSystem))

			assert.Equal(t, hc.ok, w.Code, "body: %s", w.Body.String())
		})
	}
}
