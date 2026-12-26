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
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// grantAuthorizer allows exactly the decisions in grants and records every
// decision it is asked for. unavailable names the decisions it cannot make.
type grantAuthorizer struct {
	grants      []scopeDecision
	unavailable []scopeDecision
	made        []scopeDecision
}

func (a *grantAuthorizer) Authorize(ctx context.Context, _ *qrdbsdk.Identity, resource, action string) error {
	tenant, _ := qrdbsdk.TenantFromContext(ctx)
	asked := scopeDecision{tenant: tenant, resource: resource, action: action}
	a.made = append(a.made, asked)
	for _, d := range a.unavailable {
		if d == asked {
			return &BarrierScopeAuthorizerUnavailableError{Reason: "not ready"}
		}
	}
	for _, d := range a.grants {
		if d == asked {
			return nil
		}
	}
	return errors.New("denied by the test's grants")
}

// crossGrants are the cross-tenant permissions a system administrator holds
// in the system tenant.
func crossGrants(t testing.TB) []scopeDecision {
	t.Helper()
	system := systemTenantID(t)
	return []scopeDecision{
		{tenant: system, resource: "tenants", action: "read:cross"},
		{tenant: system, resource: "tenants", action: "update:cross"},
		{tenant: system, resource: "tenants", action: "delete:cross"},
	}
}

// serveAsSystemAdmin sends the production route spec, bound as the unified
// server binds it, a system administrator's request that names liftTenant.
func serveAsSystemAdmin(t *testing.T, server *Server, spec RouteSpec, path string) *httptest.ResponseRecorder {
	t.Helper()
	router := chi.NewRouter()
	router.Method(spec.Method, spec.Pattern, server.BindRoute(spec))
	req := httptest.NewRequest(spec.Method, path, strings.NewReader("{}"))
	req = req.WithContext(qrdbsdk.WithIdentity(tenantctx.WithSystem(req.Context()), systemAdminIdentity(t)))
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	return rec
}

// tenantPath fills the URL parameters of a tenant route's pattern.
func tenantPath(pattern string) string {
	parts := strings.Split(pattern, "/")
	for i, part := range parts {
		switch {
		case part == "{tenant_id}":
			parts[i] = liftTenant
		case strings.HasPrefix(part, "{"):
			parts[i] = "someone"
		}
	}
	return strings.Join(parts, "/")
}

// tenantRoute returns the production route of method and pattern.
func tenantRoute(t *testing.T, method, pattern string) RouteSpec {
	t.Helper()
	for _, spec := range Routes() {
		if spec.Method == method && spec.Pattern == pattern {
			return spec
		}
	}
	require.FailNow(t, "no such production route", "%s %s", method, pattern)
	return RouteSpec{}
}

// TestTenantAdminLift_CrossPermissionIsDecidedInTheSystemTenant proves a
// system administrator reads and deletes an application of another tenant
// under tenants:read:cross and tenants:delete:cross, asked in the system
// tenant after the named tenant refused, and that no answer carries the
// application's client secret.
func TestTenantAdminLift_CrossPermissionIsDecidedInTheSystemTenant(t *testing.T) {
	const apps = "/api/v1/tenants/{tenant_id}/apps/"

	for _, tc := range []struct {
		name, method, pattern, action string
		wantStatus                    int
	}{
		{"list", http.MethodGet, apps, "read", http.StatusOK},
		{"get", http.MethodGet, apps + "{client_id}", "read", http.StatusOK},
		{"delete", http.MethodDelete, apps + "{client_id}", "delete", http.StatusNoContent},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, server, _, clientID, stored := mountAppDeleteRoute(t)
			authz := &grantAuthorizer{grants: crossGrants(t)}
			server.SetBarrierScopeAuthorizer(authz)
			path := strings.Replace(tenantPath(tc.pattern), "someone", clientID, 1)

			rec := serveAsSystemAdmin(t, server, tenantRoute(t, tc.method, tc.pattern), path)

			require.Equal(t, tc.wantStatus, rec.Code, "body: %s", rec.Body.String())
			assert.Equal(t, []scopeDecision{
				{tenant: liftTenant, resource: "tenants", action: tc.action},
				{tenant: systemTenantID(t), resource: "tenants", action: tc.action + ":cross"},
			}, authz.made)
			assert.NotContains(t, rec.Body.String(), `"client_secret":`)
			assert.Equal(t, tc.method != http.MethodDelete, stored(), "the stored application")
		})
	}
}

// TestTenantAdminLift_Decisions covers what urlTenantAdmin answers for each
// outcome of the two questions.
func TestTenantAdminLift_Decisions(t *testing.T) {
	system := systemTenantID(t)
	inTenant := func(action string) scopeDecision {
		return scopeDecision{tenant: liftTenant, resource: "tenants", action: action}
	}
	inSystem := func(action string) scopeDecision {
		return scopeDecision{tenant: system, resource: "tenants", action: action}
	}

	for _, tc := range []struct {
		name       string
		resource   string
		action     string
		authz      *grantAuthorizer
		noIdentity bool
		wantStatus int // 0 means allowed
		wantMade   []scopeDecision
	}{
		{
			name: "the named tenant allows", resource: "tenants", action: "read",
			authz:    &grantAuthorizer{grants: []scopeDecision{inTenant("read")}},
			wantMade: []scopeDecision{inTenant("read")},
		},
		{
			name: "read under the cross permission", resource: "tenants", action: "read",
			authz:    &grantAuthorizer{grants: crossGrants(t)},
			wantMade: []scopeDecision{inTenant("read"), inSystem("read:cross")},
		},
		{
			name: "update under the cross permission", resource: "tenants", action: "update",
			authz:    &grantAuthorizer{grants: crossGrants(t)},
			wantMade: []scopeDecision{inTenant("update"), inSystem("update:cross")},
		},
		{
			name: "delete under the cross permission", resource: "tenants", action: "delete",
			authz:    &grantAuthorizer{grants: crossGrants(t)},
			wantMade: []scopeDecision{inTenant("delete"), inSystem("delete:cross")},
		},
		{
			name: "no cross permission", resource: "tenants", action: "read",
			authz: &grantAuthorizer{}, wantStatus: http.StatusForbidden,
			wantMade: []scopeDecision{inTenant("read"), inSystem("read:cross")},
		},
		{
			name: "another action's cross permission", resource: "tenants", action: "delete",
			authz:      &grantAuthorizer{grants: []scopeDecision{inSystem("read:cross")}},
			wantStatus: http.StatusForbidden,
			wantMade:   []scopeDecision{inTenant("delete"), inSystem("delete:cross")},
		},
		{
			name: "create has no cross form", resource: "tenants", action: "create",
			authz: &grantAuthorizer{grants: crossGrants(t)}, wantStatus: http.StatusForbidden,
			wantMade: []scopeDecision{inTenant("create")},
		},
		{
			name: "users have no cross form", resource: "users", action: "read",
			authz: &grantAuthorizer{grants: crossGrants(t)}, wantStatus: http.StatusForbidden,
			wantMade: []scopeDecision{{tenant: liftTenant, resource: "users", action: "read"}},
		},
		{
			name: "the authorizer is unavailable", resource: "tenants", action: "read",
			authz:      &grantAuthorizer{grants: crossGrants(t), unavailable: []scopeDecision{inTenant("read")}},
			wantStatus: http.StatusServiceUnavailable,
			wantMade:   []scopeDecision{inTenant("read")},
		},
		{
			name: "the authorizer is unavailable for the second question", resource: "tenants", action: "read",
			authz:      &grantAuthorizer{unavailable: []scopeDecision{inSystem("read:cross")}},
			wantStatus: http.StatusServiceUnavailable,
			wantMade:   []scopeDecision{inTenant("read"), inSystem("read:cross")},
		},
		{
			name: "no authorizer wired", resource: "tenants", action: "read",
			wantStatus: http.StatusServiceUnavailable,
		},
		{
			name: "no identity", resource: "tenants", action: "read", noIdentity: true,
			authz: &grantAuthorizer{grants: crossGrants(t)}, wantStatus: http.StatusUnauthorized,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var s Server
			if tc.authz != nil {
				s.SetBarrierScopeAuthorizer(tc.authz)
			}
			ctx := tenantctx.WithSystem(context.Background())
			if !tc.noIdentity {
				ctx = qrdbsdk.WithIdentity(ctx, systemAdminIdentity(t))
			}
			req := urlTenantRequest(withRoutePermission(ctx, tc.resource, tc.action), liftTenant)
			w := httptest.NewRecorder()

			_, tenantID, ok := s.urlTenantAdmin(w, req, "rest.IAM", "tenant_id")

			require.Equal(t, tc.wantStatus == 0, ok, "body: %s", w.Body.String())
			if ok {
				assert.Equal(t, liftTenant, tenantID)
			} else {
				assert.Equal(t, tc.wantStatus, w.Code, "body: %s", w.Body.String())
			}
			if tc.wantStatus == http.StatusForbidden {
				assert.Contains(t, w.Body.String(),
					tc.resource+":"+tc.action+" is required in the requested tenant", "the first refusal is answered")
			}
			if tc.authz != nil {
				assert.Equal(t, tc.wantMade, tc.authz.made)
			}
		})
	}
}

// TestTenantAdminLift_AdministratorOfAnotherTenantIsRefused proves an
// administrator of a tenant other than the system tenant is refused before
// any question is asked.
func TestTenantAdminLift_AdministratorOfAnotherTenantIsRefused(t *testing.T) {
	var s Server
	authz := &grantAuthorizer{grants: crossGrants(t)}
	s.SetBarrierScopeAuthorizer(authz)
	ctx := qrdbsdk.WithIdentity(tenantctx.WithTenant(context.Background(), "globex"),
		&qrdbsdk.Identity{Subject: "operator", TenantID: "globex", Roles: []string{"admin"}})
	req := urlTenantRequest(withRoutePermission(ctx, "tenants", "read"), liftTenant)
	w := httptest.NewRecorder()

	_, _, ok := s.urlTenantAdmin(w, req, "rest.IAM", "tenant_id")

	require.False(t, ok)
	assert.Equal(t, http.StatusForbidden, w.Code, "body: %s", w.Body.String())
	assert.Empty(t, authz.made)
}

// TestTenantAdminLift_OpensNoOtherTenantRoute drives every production route
// below a tenant as a system administrator that holds the three cross-tenant
// permissions and nothing in the named tenant. Only the routes that read or
// delete an application, a policy or an identity provider ask a second
// question; every other one is refused: a tenant's users, their MFA,
// sessions, links and exports, its roles, and each create.
func TestTenantAdminLift_OpensNoOtherTenantRoute(t *testing.T) {
	const prefix = "/api/v1/tenants/{tenant_id}/"
	seen := map[string]int{}

	for _, spec := range Routes() {
		rest, ok := strings.CutPrefix(spec.Pattern, prefix)
		if !ok {
			continue
		}
		area, _, _ := strings.Cut(rest, "/")
		administration := area == "apps" || area == "policies" || area == "providers"
		if administration && (spec.Method == http.MethodGet || spec.Method == http.MethodDelete) {
			continue
		}
		if !administration && area != "users" && area != "roles" && area != "sessions" {
			continue
		}
		seen[area]++
		t.Run(spec.Method+" "+spec.Pattern, func(t *testing.T) {
			server, _, _, _, cleanup := setupIAMTestServer(t)
			t.Cleanup(cleanup)
			authz := &grantAuthorizer{grants: crossGrants(t)}
			server.SetBarrierScopeAuthorizer(authz)

			rec := serveAsSystemAdmin(t, server, spec, tenantPath(spec.Pattern))

			assert.Equal(t, http.StatusForbidden, rec.Code, "body: %s", rec.Body.String())
			for _, d := range authz.made {
				assert.NotContains(t, d.action, "cross", "no cross-tenant permission may be asked here")
			}
		})
	}
	for _, area := range []string{"apps", "policies", "providers", "users", "roles"} {
		assert.NotZero(t, seen[area], "no %s route was driven", area)
	}
}
