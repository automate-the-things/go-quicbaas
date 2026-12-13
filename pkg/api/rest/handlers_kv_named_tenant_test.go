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

	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// TestHandleKV_NamedTenant checks KV put and get run in the caller's tenant
// when it names itself or nothing in X-Tenant-ID, and answer 403 for any other
// tenant before the service is reached.
func TestHandleKV_NamedTenant(t *testing.T) {
	cases := []struct {
		name    string
		caller  string
		named   string
		refused bool
	}{
		{name: "own tenant", caller: "tenant-a", named: "tenant-a"},
		{name: "no tenant named", caller: "tenant-a", named: ""},
		{name: "system names itself", caller: tenantctx.SystemTenantID, named: tenantctx.SystemTenantID},
		{name: "tenant names another", caller: "tenant-b", named: "tenant-a", refused: true},
		{name: "tenant names system", caller: "tenant-a", named: tenantctx.SystemTenantID, refused: true},
		{name: "system names a tenant", caller: tenantctx.SystemTenantID, named: "tenant-a", refused: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			server, mockService, cleanup := setupMockServerWithFuncMock(t)
			defer cleanup()
			var reached []string
			mockService.PutFunc = func(ctx context.Context, req *service.PutRequest) (*service.PutResponse, error) {
				tenantID, _ := tenantctx.Lookup(ctx)
				reached = append(reached, tenantID)
				return &service.PutResponse{ID: req.ID, Version: 1}, nil
			}
			mockService.GetFunc = func(ctx context.Context, req *service.GetRequest) (*service.GetResponse, error) {
				tenantID, _ := tenantctx.Lookup(ctx)
				reached = append(reached, tenantID)
				return &service.GetResponse{ID: req.ID, Found: true, Data: []byte(`{"key":"alice","value":"v"}`)}, nil
			}

			request := func(method, body string) *http.Request {
				rctx := chi.NewRouteContext()
				rctx.URLParams.Add("type", "users")
				rctx.URLParams.Add("key", "alice")
				req := httptest.NewRequest(method, "/api/v1/kv/users/alice", strings.NewReader(body))
				ctx := tenantctx.WithTenant(req.Context(), tc.caller)
				req = req.WithContext(context.WithValue(ctx, chi.RouteCtxKey, rctx))
				if tc.named != "" {
					req.Header.Set("X-Tenant-ID", tc.named)
				}
				return req
			}

			put := httptest.NewRecorder()
			server.HandleKVPut(put, request(http.MethodPut, `{"value":"v"}`))
			get := httptest.NewRecorder()
			server.HandleKVGet(get, request(http.MethodGet, ""))

			if tc.refused {
				assert.Equal(t, http.StatusForbidden, put.Code)
				assert.Equal(t, http.StatusForbidden, get.Code)
				assert.Contains(t, put.Body.String(), `"code":"forbidden"`)
				assert.Contains(t, get.Body.String(), `"code":"forbidden"`)
				assert.Empty(t, reached, "the service is not reached")
				return
			}
			assert.NotEqual(t, http.StatusForbidden, put.Code)
			assert.NotEqual(t, http.StatusForbidden, get.Code)
			assert.Equal(t, []string{tc.caller, tc.caller}, reached)
		})
	}
}
