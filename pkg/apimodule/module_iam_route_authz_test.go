//go:build rest

package apimodule

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/jeremyhahn/go-qrdb/pkg/auth/middleware"
	"github.com/jeremyhahn/go-qrdb/pkg/auth/rbac"
	"github.com/jeremyhahn/go-qrdb/pkg/permission"
	"github.com/jeremyhahn/go-qrdb/pkg/user"
	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	restapi "github.com/jeremyhahn/go-quicbaas/pkg/api/rest"
	"github.com/jeremyhahn/go-quicbaas/pkg/authzmap"
	"github.com/jeremyhahn/go-quicbaas/pkg/testutil"
)

const iamRouteTenantPrefix = "/api/v1/tenants/{tenant_id}/"

// iamRouteGroups are the first path segments under iamRouteTenantPrefix
// that name an in-tenant IAM resource.
var iamRouteGroups = []string{"users", "roles", "apps", "policies", "providers"}

func isInTenantIAMRoute(pattern string) bool {
	if !strings.HasPrefix(pattern, iamRouteTenantPrefix) {
		return false
	}
	first := strings.SplitN(strings.TrimPrefix(pattern, iamRouteTenantPrefix), "/", 2)[0]
	for _, g := range iamRouteGroups {
		if first == g {
			return true
		}
	}
	return false
}

// iamRouteChain is the module's REST surface behind go-qrdb's real
// authorization pipeline: every route the module's RegisterHTTP registers
// is put in a RESTRouteRegistry with the permission it registered, with the
// module as its auth fallback, and mounted on a chi router; the go-qrdb
// AuthMiddleware with the RBAC authorizer fronts the router, as
// pkg/api/rest/server.go wires a module.
type iamRouteChain struct {
	handler http.Handler
	svc     *testutil.MockQuicBaaS
	perms   map[string]string // "METHOD pattern" -> registered permission

	mu      sync.Mutex
	reached map[string]bool
}

func (c *iamRouteChain) reachedHandler(key string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.reached[key]
}

func newIAMRouteChain(t *testing.T, rolePerms []permission.Permission) *iamRouteChain {
	t.Helper()
	svc := testutil.NewMockQuicBaaS()
	restSrv, err := restapi.NewServer(svc, restapi.DefaultConfig(), newTestLogger(t))
	require.NoError(t, err)
	restSrv.SetModuleTokenAuthorizer(&fakeTokenAuthorizer{tokens: map[string]fakeToken{
		// no scp: the member's permissions resolve through its role
		"member-token": {subject: "member", tenant: "acme"},
	}})
	m := newHTTPModule(t, func() *restapi.Server { return restSrv })

	c := &iamRouteChain{svc: svc, perms: map[string]string{}, reached: map[string]bool{}}
	router := chi.NewRouter()
	routes := middleware.NewRESTRouteRegistry()
	m.RegisterHTTP(qrdbsdk.NewModuleHTTPRegistrar(chi.NewRouter(),
		func(method, pattern string, perm qrdbsdk.Permission, h http.HandlerFunc) {
			key := method + " " + pattern
			c.perms[key] = string(perm)
			routes.Register(method, pattern, permission.Permission(perm))
			routes.SetFallback(method, pattern, m)
			router.MethodFunc(method, pattern, func(w http.ResponseWriter, r *http.Request) {
				c.mu.Lock()
				c.reached[key] = true
				c.mu.Unlock()
				// An admitted request may reach a service method the mock
				// does not stub; that still proves the route admitted it.
				defer func() {
					if recover() != nil {
						w.WriteHeader(http.StatusInternalServerError)
					}
				}()
				h(w, r)
			})
		},
		func(method, pattern string, h http.HandlerFunc) {
			routes.RegisterPublic(method, pattern)
			router.MethodFunc(method, pattern, h)
		}))

	roles := &fakeRoleServicer{perms: map[string][]permission.Permission{"member": rolePerms}}
	users := &fakeUserServicer{users: map[string]*user.User{
		"acme/member": {Username: "member", TenantID: "acme", RoleIDs: []string{"member"}, Lifecycle: user.LifecycleActive},
	}}
	am := middleware.New(rbac.New(roles),
		middleware.WithAuthenticator(neverAuthenticates{}),
		middleware.WithUserService(users),
	)
	c.handler = am.RESTMiddleware(routes, router)
	return c
}

func (c *iamRouteChain) serve(spec restapi.RouteSpec) *httptest.ResponseRecorder {
	path := strings.ReplaceAll(spec.Pattern, "{tenant_id}", "acme")
	for strings.Contains(path, "{") {
		open := strings.Index(path, "{")
		end := strings.Index(path[open:], "}")
		path = path[:open] + "x1" + path[open+end+1:]
	}
	req := httptest.NewRequest(spec.Method, path, strings.NewReader("{}"))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer member-token")
	w := httptest.NewRecorder()
	c.handler.ServeHTTP(w, req)
	return w
}

// TestInTenantIAMRoutes_RouteChainEnforcesRoutePermission drives every
// in-tenant IAM route through the module's registration and go-qrdb's
// AuthMiddleware: a member of the tenant holding every shared and
// tenant-level permission except the route's own is refused 403 and the
// request reaches neither the handler nor the backing service; the same
// member holding only the route's permission is not refused.
func TestInTenantIAMRoutes_RouteChainEnforcesRoutePermission(t *testing.T) {
	every := map[string]bool{
		"tenants:create": true, "tenants:read": true, "tenants:list": true, "tenants:delete": true,
	}
	for _, p := range authzmap.Permissions() {
		every[p.String()] = true
	}

	var specs []restapi.RouteSpec
	for _, spec := range restapi.Routes() {
		if !isInTenantIAMRoute(spec.Pattern) {
			continue
		}
		// Main's tenant-admin routes (#3130: account-link create, GDPR
		// export, backup-code regeneration) keep their tenants:* grant in
		// REST's own table and are not in pkg/authzmap; a tenants:* grant
		// is cross-scope, so no tenant member holds it. REST's
		// TestInTenantIAMRoutes_PermissionFromAuthzmap pins those grants.
		if _, inTable := authzmap.RESTOperation(spec.Method + " " + spec.Pattern); !inTable {
			continue
		}
		specs = append(specs, spec)
	}
	require.NotEmpty(t, specs, "no in-tenant IAM routes in Routes()")

	for _, spec := range specs {
		key := spec.Method + " " + spec.Pattern
		perm := spec.Resource + ":" + spec.Action
		t.Run(key, func(t *testing.T) {
			var without []permission.Permission
			for p := range every {
				if p != perm {
					without = append(without, permission.Permission(p))
				}
			}
			denied := newIAMRouteChain(t, without)
			registered, ok := denied.perms[key]
			require.True(t, ok, "the module does not register %s", key)
			require.Equal(t, perm, registered, "%s is registered with a permission other than Routes() names", key)

			before := len(denied.svc.Calls)
			w := denied.serve(spec)
			assert.Equal(t, http.StatusForbidden, w.Code, "member without %s: body %s", perm, w.Body.String())
			assert.False(t, denied.reachedHandler(key), "a refused request must not reach the handler")
			assert.Len(t, denied.svc.Calls, before, "a refused request must not reach the backing service")

			granted := newIAMRouteChain(t, []permission.Permission{permission.Permission(perm)})
			w = granted.serve(spec)
			assert.NotEqual(t, http.StatusForbidden, w.Code, "member holding %s: body %s", perm, w.Body.String())
			assert.True(t, granted.reachedHandler(key), "a member holding %s reaches the handler", perm)
		})
	}
}
