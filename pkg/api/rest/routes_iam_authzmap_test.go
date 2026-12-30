//go:build rest

package rest

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/go-chi/chi/v5"
	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/authzmap"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

const inTenantPrefix = "/api/v1/tenants/{tenant_id}/"

// inTenantIAMGroups are the first path segments under inTenantPrefix that
// name an in-tenant IAM resource.
var inTenantIAMGroups = []string{"users", "roles", "apps", "policies", "providers"}

// appRotateSecretRoute is the one in-tenant IAM route that keeps a
// tenant-level permission (tenants:update) rather than a pkg/authzmap one: a
// tenant-level grant is not in pkg/authzmap.
const appRotateSecretRoute = "POST /api/v1/tenants/{tenant_id}/apps/{client_id}/rotate-secret"

// tenantDataOutRoutes are the REST-only user routes whose answer carries the
// tenant's secrets or data out of it. gRPC and MCP leave the operations
// unmapped, so pkg/authzmap has no entry for them and REST pins the grant
// here (go-quicbaas#2945).
var tenantDataOutRoutes = map[string]string{
	"POST " + tenantUsersPrefix + "{user_id}/mfa/backup-codes": "users:update",
	"POST " + tenantUsersPrefix + "{user_id}/gdpr/export":      "users:read",
}

func isInTenantIAMPattern(pattern string) bool {
	if !strings.HasPrefix(pattern, inTenantPrefix) {
		return false
	}
	first := strings.SplitN(strings.TrimPrefix(pattern, inTenantPrefix), "/", 2)[0]
	for _, g := range inTenantIAMGroups {
		if first == g {
			return true
		}
	}
	return false
}

// inTenantIAMRoutes returns every route spec whose pattern is an in-tenant
// IAM route.
func inTenantIAMRoutes(t *testing.T) []RouteSpec {
	t.Helper()
	var out []RouteSpec
	for _, spec := range Routes() {
		if isInTenantIAMPattern(spec.Pattern) {
			out = append(out, spec)
		}
	}
	require.NotEmpty(t, out, "no in-tenant IAM routes in Routes()")
	return out
}

// TestInTenantIAMRoutes_PermissionFromAuthzmap walks every REST route under
// /api/v1/tenants/{tenant_id}/: an in-tenant IAM route takes exactly the
// permission pkg/authzmap names for its operation, which is the permission
// every gRPC twin of that operation takes; no in-tenant route outside the
// tenant lifecycle surface takes a tenant-level permission.
func TestInTenantIAMRoutes_PermissionFromAuthzmap(t *testing.T) {
	twins := map[authzmap.Operation][]string{}
	for method := range authzmap.GRPCMethods() {
		op, _ := authzmap.GRPCOperation(method)
		twins[op] = append(twins[op], method)
	}
	grpcPerms := authzmap.GRPCMethods()

	for _, spec := range Routes() {
		if !strings.HasPrefix(spec.Pattern, inTenantPrefix) {
			continue
		}
		key := spec.Method + " " + spec.Pattern
		if grant, pinned := tenantAdminUserRoutes[key]; pinned {
			// Main's tenant-admin routes (#3130) keep their tenant grant and
			// stay out of pkg/authzmap.
			_, inTable := authzmap.RESTOperation(key)
			assert.False(t, inTable, "tenant-admin route %s must not be in pkg/authzmap", key)
			assert.Equal(t, grant, spec.Resource+":"+spec.Action, key)
			continue
		}
		if grant, pinned := tenantDataOutRoutes[key]; pinned {
			_, inTable := authzmap.RESTOperation(key)
			assert.False(t, inTable, "REST-only route %s must not be in pkg/authzmap", key)
			assert.Equal(t, RouteAuthPermission, spec.Auth, key)
			assert.Equal(t, grant, spec.Resource+":"+spec.Action, key)
			continue
		}
		if key == appRotateSecretRoute {
			// App secret rotation takes tenants:update on every transport, the
			// self-scoped grant a tenant's Admin holds, and stays out of
			// pkg/authzmap, which holds no tenant-level grant.
			_, inTable := authzmap.RESTOperation(key)
			assert.False(t, inTable, "%s must not be in pkg/authzmap", key)
			assert.Equal(t, RouteAuthPermission, spec.Auth, key)
			assert.Equal(t, "tenants:update", spec.Resource+":"+spec.Action, key)
			continue
		}
		op, inTable := authzmap.RESTOperation(key)
		if isInTenantIAMPattern(spec.Pattern) {
			if !assert.True(t, inTable, "in-tenant IAM route %s has no pkg/authzmap entry", key) {
				continue
			}
			want, ok := authzmap.For(op)
			require.True(t, ok, "operation %s has no permission", op)
			assert.Equal(t, RouteAuthPermission, spec.Auth, key)
			assert.Equal(t, want.Resource+":"+want.Action, spec.Resource+":"+spec.Action,
				"%s must take its operation's permission", key)
			for _, method := range twins[op] {
				assert.Equal(t, grpcPerms[method].String(), spec.Resource+":"+spec.Action,
					"%s and its gRPC twin %s must require the same permission", key, method)
			}
		}
		if _, lifecycle := lifecycleRoutePermissions[key]; !lifecycle {
			assert.NotEqual(t, "tenants", spec.Resource,
				"in-tenant route %s is gated by a tenant-level permission", key)
		}
	}
}

// TestInTenantIAMRoutes_EveryTableEntryIsARoute keeps the shared table from
// naming a REST route that does not exist.
func TestInTenantIAMRoutes_EveryTableEntryIsARoute(t *testing.T) {
	routes := map[string]bool{}
	for _, spec := range Routes() {
		routes[spec.Method+" "+spec.Pattern] = true
	}
	for key := range authzmap.RESTRoutes() {
		assert.True(t, routes[key], "pkg/authzmap names REST route %s, which Routes() does not serve", key)
	}
}

// grantSetAuthorizer admits a decision only when its tenant is the one it
// serves and the permission is in its grant set, as the qrdb authorizer
// does for a member of that tenant.
type grantSetAuthorizer struct {
	tenant  string
	granted map[string]bool

	mu    sync.Mutex
	asked []scopeDecision
}

func (a *grantSetAuthorizer) Authorize(ctx context.Context, _ *qrdbsdk.Identity, resource, action string) error {
	tenant, _ := qrdbsdk.TenantFromContext(ctx)
	a.mu.Lock()
	a.asked = append(a.asked, scopeDecision{tenant: tenant, resource: resource, action: action})
	a.mu.Unlock()
	if tenant != a.tenant || !a.granted[resource+":"+action] {
		return errors.New("permission denied")
	}
	return nil
}

func (a *grantSetAuthorizer) decisions() []scopeDecision {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]scopeDecision(nil), a.asked...)
}

// routeRequest builds a request for spec in urlTenant, routed as chi routes
// it, carrying the route's permission and the caller's identity and tenant.
func routeRequest(spec RouteSpec, urlTenant string, caller *qrdbsdk.Identity) *http.Request {
	ctx := tenantctx.WithTenant(context.Background(), caller.TenantID)
	ctx = qrdbsdk.WithIdentity(ctx, caller)
	ctx = withRoutePermission(ctx, spec.Resource, spec.Action)
	rctx := chi.NewRouteContext()
	rctx.URLParams.Add("tenant_id", urlTenant)
	rctx.RoutePatterns = []string{spec.Pattern}
	path := strings.ReplaceAll(spec.Pattern, "{tenant_id}", urlTenant)
	req := httptest.NewRequest(spec.Method, path, nil)
	return req.WithContext(context.WithValue(ctx, chi.RouteCtxKey, rctx))
}

// allTenantLevelGrants is every tenant-level permission a tenant member
// might hold; none of them reaches an in-tenant IAM route.
var allTenantLevelGrants = map[string]bool{
	"tenants:create": true, "tenants:read": true, "tenants:list": true, "tenants:delete": true,
}

// TestInTenantIAMRoutes_MemberWithoutPermissionIsRefused: a member of the
// tenant holding every permission except the route's own, tenant-level
// ones included, is refused with 403 on every in-tenant IAM route; the
// same member holding the route's permission is admitted.
func TestInTenantIAMRoutes_MemberWithoutPermissionIsRefused(t *testing.T) {
	member := &qrdbsdk.Identity{Subject: "member", TenantID: "acme", Roles: []string{"viewer"}}
	everyShared := map[string]bool{}
	for _, p := range authzmap.Permissions() {
		everyShared[p.String()] = true
	}
	for k := range allTenantLevelGrants {
		everyShared[k] = true
	}

	for _, spec := range inTenantIAMRoutes(t) {
		key := spec.Method + " " + spec.Pattern
		perm := spec.Resource + ":" + spec.Action

		granted := map[string]bool{}
		for k := range everyShared {
			if k != perm {
				granted[k] = true
			}
		}
		var s Server
		authz := &grantSetAuthorizer{tenant: "acme", granted: granted}
		s.SetBarrierScopeAuthorizer(authz)
		w := httptest.NewRecorder()
		ok := s.authorizePermissionInTenant(w, routeRequest(spec, "acme", member), "acme", spec.Resource, spec.Action)
		assert.False(t, ok, "%s admitted a member without %s", key, perm)
		assert.Equal(t, http.StatusForbidden, w.Code, "%s: body %s", key, w.Body.String())
		assert.Equal(t, []scopeDecision{{tenant: "acme", resource: spec.Resource, action: spec.Action}},
			authz.decisions(), "%s must ask for exactly its permission in the member's tenant", key)

		var s2 Server
		s2.SetBarrierScopeAuthorizer(&grantSetAuthorizer{tenant: "acme", granted: map[string]bool{perm: true}})
		w2 := httptest.NewRecorder()
		assert.True(t, s2.authorizePermissionInTenant(w2, routeRequest(spec, "acme", member), "acme", spec.Resource, spec.Action),
			"%s refused a member holding %s: body %s", key, perm, w2.Body.String())
	}
}

// TestInTenantIAMRoutes_OtherTenantPrincipalIsRefused: a principal of
// another tenant, holding the route's permission in its own tenant, is
// refused with 403 on every in-tenant IAM route naming a tenant not its
// own, and the authorizer is never asked to lift it.
func TestInTenantIAMRoutes_OtherTenantPrincipalIsRefused(t *testing.T) {
	outsider := &qrdbsdk.Identity{Subject: "operator", TenantID: "globex", Roles: []string{"admin"}}
	for _, spec := range inTenantIAMRoutes(t) {
		key := spec.Method + " " + spec.Pattern
		var s Server
		authz := &grantSetAuthorizer{tenant: "globex", granted: map[string]bool{spec.Resource + ":" + spec.Action: true}}
		s.SetBarrierScopeAuthorizer(authz)
		w := httptest.NewRecorder()

		_, _, ok := s.urlTenant(w, routeRequest(spec, "acme", outsider), "rest.IAM", "tenant_id")

		assert.False(t, ok, "%s admitted a principal of another tenant", key)
		assert.Equal(t, http.StatusForbidden, w.Code, "%s: body %s", key, w.Body.String())
		assert.Empty(t, authz.decisions(), "%s: a cross-tenant request must not reach the authorizer", key)
	}
}

// lifecycleRoutePermissions is every tenant lifecycle route and the
// permission it required before in-tenant IAM routes moved to pkg/authzmap.
// These routes keep exactly that permission.
var lifecycleRoutePermissions = map[string]string{
	"DELETE /api/v1/tenants/{tenant_id}":                         "permission tenants:delete",
	"GET /api/v1/tenants/":                                       "permission tenants:list",
	"GET /api/v1/tenants/{tenant_id}":                            "permission tenants:read",
	"GET /api/v1/tenants/{tenant_id}/barrier/status":             "permission tenant_barrier:status",
	"GET /api/v1/tenants/{tenant}/quotas":                        "permission tenants:read",
	"GET /api/v1/tenants/{tenant}/usage":                         "permission tenants:read",
	"PATCH /api/v1/tenants/{tenant_id}/entitlements":             "permission tenants:set_entitlements",
	"PATCH /api/v1/tenants/{tenant_id}/quotas":                   "permission tenants:set_quotas",
	"POST /api/v1/tenants/":                                      "permission tenants:create",
	"POST /api/v1/tenants/{tenant_id}/barrier/enable-encryption": "permission tenant_barrier:enable_encryption",
	"POST /api/v1/tenants/{tenant_id}/barrier/init":              "permission tenant_barrier:init",
	"POST /api/v1/tenants/{tenant_id}/barrier/seal":              "permission tenant_barrier:seal",
	"POST /api/v1/tenants/{tenant_id}/barrier/unseal":            "permission tenant_barrier:unseal",
	"POST /api/v1/tenants/{tenant_id}/barrier/unseal-share":      "permission tenant_barrier:unseal",
	"POST /api/v1/tenants/{tenant_id}/provision":                 "permission tenants:create",
	"PUT /api/v1/tenants/{tenant_id}":                            "permission tenants:create",
	"PUT /api/v1/tenants/{tenant}/quotas":                        "permission tenants:create",
}

// TestTenantLifecycleRoutes_KeepTheirPermission: every route under
// /api/v1/tenants that is not an in-tenant IAM route is a lifecycle route,
// pinned to the permission it had before.
func TestTenantLifecycleRoutes_KeepTheirPermission(t *testing.T) {
	seen := map[string]bool{}
	for _, spec := range Routes() {
		if !strings.HasPrefix(spec.Pattern, "/api/v1/tenants") || isInTenantIAMPattern(spec.Pattern) {
			continue
		}
		key := spec.Method + " " + spec.Pattern
		want, ok := lifecycleRoutePermissions[key]
		if !assert.True(t, ok, "route %s is neither an in-tenant IAM route nor a pinned lifecycle route", key) {
			continue
		}
		seen[key] = true
		assert.Equal(t, key+" "+want, formatRoutePermissionLine(spec), key)
	}
	for key := range lifecycleRoutePermissions {
		assert.True(t, seen[key], "lifecycle route %s is absent from Routes()", key)
	}
}
