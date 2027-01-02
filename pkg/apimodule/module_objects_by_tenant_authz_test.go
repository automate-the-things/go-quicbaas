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

package apimodule

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-qrdb/pkg/auth/middleware"
	"github.com/jeremyhahn/go-qrdb/pkg/auth/rbac"
	"github.com/jeremyhahn/go-qrdb/pkg/permission"
	"github.com/jeremyhahn/go-qrdb/pkg/user"

	restapi "github.com/jeremyhahn/go-quicbaas/pkg/api/rest"
	"github.com/jeremyhahn/go-quicbaas/pkg/testutil"
)

const objectsByTenantPattern = "/api/v1/objects/by-tenant/{tenant}"

// objectsByTenantHandler serves the tenant object listing through the
// module's own registration and qrdb's REST middleware, with one bearer token
// holding objstore:get alone and another holding objstore:list alone.
func objectsByTenantHandler(t *testing.T) http.Handler {
	t.Helper()

	restSrv, err := restapi.NewServer(testutil.NewMockQuicBaaS(), restapi.DefaultConfig(), newTestLogger(t))
	require.NoError(t, err)
	restSrv.SetModuleTokenAuthorizer(&fakeTokenAuthorizer{tokens: map[string]fakeToken{
		"get-token":  {subject: "svc-app", tenant: "tenant-a", scopes: []string{"objstore:get"}},
		"list-token": {subject: "svc-app", tenant: "tenant-a", scopes: []string{"objstore:list"}},
	}})
	m := newHTTPModule(t, func() *restapi.Server { return restSrv })

	registrar, recs := newCaptureRegistrar()
	m.RegisterHTTP(registrar)
	var route *captured
	for i := range *recs {
		rec := &(*recs)[i]
		if rec.method == http.MethodGet && rec.pattern == objectsByTenantPattern {
			route = rec
		}
	}
	require.NotNil(t, route, "the module does not register %s", objectsByTenantPattern)
	require.Equal(t, "objstore:list", string(route.perm))

	am := middleware.New(rbac.New(&fakeRoleServicer{}),
		middleware.WithAuthenticator(neverAuthenticates{}),
		middleware.WithUserService(&fakeUserServicer{users: map[string]*user.User{}}),
	)
	routes := middleware.NewRESTRouteRegistry()
	routes.Register(http.MethodGet, objectsByTenantPattern, permission.Permission(route.perm))
	routes.SetFallback(http.MethodGet, objectsByTenantPattern, m)
	return am.RESTMiddleware(routes, route.handler)
}

// TestObjectsByTenant_RequiresObjstoreList: the tenant listing enumerates
// keys and metadata, so on REST (and QUIC, which serves the same route table)
// it takes objstore:list as on gRPC and MCP; objstore:get alone is refused.
// The mock service has no object storage, so a request let through is
// answered by the handler itself, never with 401 or 403.
func TestObjectsByTenant_RequiresObjstoreList(t *testing.T) {
	handler := objectsByTenantHandler(t)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/objects/by-tenant/tenant-a", nil)
	req.Header.Set("Authorization", "Bearer get-token")
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, req)
	assert.Equal(t, http.StatusForbidden, w.Code, "objstore:get alone must be refused; body: %s", w.Body.String())

	req = httptest.NewRequest(http.MethodGet, "/api/v1/objects/by-tenant/tenant-a", nil)
	req.Header.Set("Authorization", "Bearer list-token")
	w = httptest.NewRecorder()
	handler.ServeHTTP(w, req)
	assert.NotEqual(t, http.StatusForbidden, w.Code, "objstore:list must be let through; body: %s", w.Body.String())
	assert.NotEqual(t, http.StatusUnauthorized, w.Code, "objstore:list must be let through; body: %s", w.Body.String())
}
