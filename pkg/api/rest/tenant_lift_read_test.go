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
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// systemReadRequest is a system admin's request with method for a route of
// liftTenant, carrying what the unified server gives it: the authenticated
// identity and the route's permission.
func systemReadRequest(t *testing.T, method string) *http.Request {
	t.Helper()
	rctx := chi.NewRouteContext()
	rctx.URLParams.Add("tenant_id", liftTenant)
	req := httptest.NewRequest(method, "/api/v1/tenants/"+liftTenant+"/users/", nil)
	req = req.WithContext(context.WithValue(tenantctx.WithSystem(req.Context()), chi.RouteCtxKey, rctx))
	return systemAdminLiftRequest(t, req, "tenants", "read")
}

// TestURLTenant_SystemCallerIsRefusedTenantDataReads pins that the system
// principal holds no read of another tenant's data: every non-write method is
// refused 403 before any authorizer is asked, even one that allows
// everything, and the request keeps its unresolved caller.
func TestURLTenant_SystemCallerIsRefusedTenantDataReads(t *testing.T) {
	for _, method := range []string{http.MethodGet, http.MethodHead, http.MethodOptions, "PROPFIND"} {
		t.Run(method, func(t *testing.T) {
			var s Server
			authz := &scopeAuthorizerStub{}
			s.SetBarrierScopeAuthorizer(authz)
			req := systemReadRequest(t, method)
			w := httptest.NewRecorder()

			resolved, tenantID, ok := s.urlTenant(w, req, "rest.IAM", "tenant_id")

			require.False(t, ok)
			assert.Nil(t, resolved)
			assert.Empty(t, tenantID)
			assert.Equal(t, http.StatusForbidden, w.Code, "body: %s", w.Body.String())
			assert.Empty(t, authz.made(), "a refused read must not reach the authorizer")
			bound, err := tenantctx.FromContext(req.Context(), "rest.IAM")
			require.NoError(t, err)
			assert.Equal(t, systemTenantID(t), bound, "a refused request must keep its unresolved caller")
		})
	}
}

// TestURLTenant_TenantCallerReadsItsOwnTenant proves the refusal is the
// system principal's alone: a tenant caller reading its own tenant gets no
// refusal and no second decision.
func TestURLTenant_TenantCallerReadsItsOwnTenant(t *testing.T) {
	var s Server
	authz := &scopeAuthorizerStub{}
	s.SetBarrierScopeAuthorizer(authz)
	rctx := chi.NewRouteContext()
	rctx.URLParams.Add("tenant_id", liftTenant)
	req := httptest.NewRequest(http.MethodGet, "/api/v1/tenants/"+liftTenant+"/users/", nil)
	req = req.WithContext(context.WithValue(tenantctx.WithTenant(req.Context(), liftTenant), chi.RouteCtxKey, rctx))
	w := httptest.NewRecorder()

	_, tenantID, ok := s.urlTenant(w, req, "rest.IAM", "tenant_id")

	require.True(t, ok, "body: %s", w.Body.String())
	assert.Equal(t, liftTenant, tenantID)
	assert.Empty(t, authz.made())
}

// tenantDataReadHandlers are the tenant-scoped IAM handlers registered on
// GET routes: each answers with the named tenant's data.
var tenantDataReadHandlers = []string{
	"ListUsers", "GetUser", "ListRoles", "GetRole", "ListPolicies", "GetPolicy",
	"ListApps", "GetApp", "ListProviders", "GetProvider", "GetUserLinks",
	"ListUserConsents", "GetConsent", "GetExportStatus", "DownloadExport",
	"GetDeletionStatus", "GetMFAStatus", "GetBackupCodeStatus", "ListUserSessions",
}

// TestIAMHandlers_SystemCallerIsRefusedTenantDataReads drives every GET
// handler of a tenant's IAM data as the system admin naming another tenant,
// over an authorizer that allows everything: each is refused 403 and none
// reaches the authorizer or the tenant's records.
func TestIAMHandlers_SystemCallerIsRefusedTenantDataReads(t *testing.T) {
	handler, server, cleanup := setupIAMHandler(t)
	defer cleanup()
	authz := &scopeAuthorizerStub{}
	server.SetBarrierScopeAuthorizer(authz)
	handlers := iamTenantScopedHandlers(handler)

	for _, name := range tenantDataReadHandlers {
		serve, ok := handlers[name]
		require.True(t, ok, "%s is not a tenant-scoped IAM handler", name)
		t.Run(name, func(t *testing.T) {
			rctx := chi.NewRouteContext()
			rctx.URLParams.Add("tenant_id", liftTenant)
			for _, param := range []string{"user_id", "client_id", "provider_id", "role_id", "policy_name",
				"purpose", "export_id", "deletion_id"} {
				rctx.URLParams.Add(param, "1")
			}
			req := httptest.NewRequest(http.MethodGet, "/api/v1/tenants/"+liftTenant+"/x", nil)
			req = req.WithContext(context.WithValue(tenantctx.WithSystem(req.Context()), chi.RouteCtxKey, rctx))
			req = systemAdminLiftRequest(t, req, "tenants", "read")
			w := httptest.NewRecorder()

			serve(w, req)

			assert.Equal(t, http.StatusForbidden, w.Code, "body: %s", w.Body.String())
		})
	}
	assert.Empty(t, authz.made(), "a refused read must not reach the authorizer")
}

// TestIAMRoutes_SystemCallerIsRefusedPolicyEvaluations covers the POST routes
// that answer with a decision computed from the tenant's stored policies:
// they read tenant data and are refused like a GET, while a write on a record
// whose name matches an evaluation route, and a document-only validation,
// still take the administering path and its decision in the named tenant.
// productionRouter mounts every route of the production table the way the
// server does, so the refusals below run on the real patterns and bindings.
func productionRouter(t *testing.T) (http.Handler, *Server, map[string]RouteSpec) {
	t.Helper()

	server, _, _, _, cleanup := setupIAMTestServer(t)
	t.Cleanup(cleanup)

	r := chi.NewRouter()
	specs := map[string]RouteSpec{}
	for _, spec := range Routes() {
		r.Method(spec.Method, spec.Pattern, server.BindRoute(spec))
		specs[spec.Method+" "+spec.Pattern] = spec
	}
	return r, server, specs
}

func serveAsSystemAdmin(t *testing.T, router http.Handler, method, path string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(`{}`))
	req = req.WithContext(qrdbsdk.WithIdentity(tenantctx.WithSystem(req.Context()), systemAdminIdentity(t)))
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	return rec
}

// TestReadsTenantData_SystemCallerIsRefusedOnProductionRoutes: a system
// caller naming another tenant is refused every route that answers with that
// tenant's data, before any authorization decision is made in it.
func TestReadsTenantData_SystemCallerIsRefusedOnProductionRoutes(t *testing.T) {
	router, server, _ := productionRouter(t)
	base := "/api/v1/tenants/" + liftTenant

	for _, tc := range []struct {
		name   string
		method string
		path   string
	}{
		{"a read", http.MethodGet, base + "/users"},
		{"a policy evaluation", http.MethodPost, base + "/policies/test"},
		{"MFA enrollment", http.MethodPost, base + "/users/u-1/mfa/enroll"},
		{"an unknown route", http.MethodPost, base + "/no-such-route"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			authz := &scopeAuthorizerStub{}
			server.SetBarrierScopeAuthorizer(authz)

			rec := serveAsSystemAdmin(t, router, tc.method, tc.path)

			assert.Contains(t, []int{http.StatusForbidden, http.StatusNotFound, http.StatusMethodNotAllowed}, rec.Code,
				"body: %s", rec.Body.String())
			assert.Empty(t, authz.made(), "a refused request must not reach the authorizer")
		})
	}
}

// TestSystemReach_ProductionRoutes drives the production route table as the
// system tenant. Before the tenant has an owner, its one user create is a
// pending invite bound to the tenant's administrator role; once an owner
// exists, user, role and session routes are refused 403, while the tenant's
// lifecycle routes (rename, quotas, delete) succeed.
func TestSystemReach_ProductionRoutes(t *testing.T) {
	server, mockService, memStorage, _, cleanup := setupIAMTestServer(t)
	t.Cleanup(cleanup)
	require.NoError(t, memStorage.CreateTenant(tenantctx.WithSystem(context.Background()),
		&iam.Tenant{ID: liftTenant, Name: "Acme"}))
	router := chi.NewRouter()
	specs := map[string]RouteSpec{}
	for _, spec := range Routes() {
		router.Method(spec.Method, spec.Pattern, server.BindRoute(spec))
		specs[spec.Method+" "+spec.Pattern] = spec
	}
	server.SetBarrierScopeAuthorizer(&scopeAuthorizerStub{})

	store := mockService.identityStore
	ctx := tenantctx.WithTenant(context.Background(), liftTenant)
	ownerRole, err := store.CreateRole(ctx, liftTenant, iam.CreateRoleOptions{Name: string(iam.AdminRoleTenantAdmin)})
	require.NoError(t, err)
	readerRole, err := store.CreateRole(ctx, liftTenant, iam.CreateRoleOptions{Name: "reader"})
	require.NoError(t, err)

	const prefix = "/api/v1/tenants/{tenant_id}"
	serve := func(t *testing.T, method, pattern, path, body string) *httptest.ResponseRecorder {
		t.Helper()
		_, ok := specs[method+" "+pattern]
		require.True(t, ok, "%s %s is missing from the production table", method, pattern)
		req := httptest.NewRequest(method, "/api/v1/tenants/"+liftTenant+path, strings.NewReader(body))
		req = req.WithContext(qrdbsdk.WithIdentity(tenantctx.WithSystem(req.Context()), systemAdminIdentity(t)))
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}
	invite := func(email string, roles ...string) string {
		quoted := make([]string, len(roles))
		for i, role := range roles {
			quoted[i] = `"` + role + `"`
		}
		return `{"email":"` + email + `","username":"` + strings.Split(email, "@")[0] + `","lifecycle":"pending","roles":[` + strings.Join(quoted, ",") + `]}`
	}

	t.Run("before an owner exists", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			body string
		}{
			{"an active user", `{"email":"active@acme.test","username":"active","lifecycle":"active","roles":["` + ownerRole.ID + `"]}`},
			{"a pending user without a role", `{"email":"bare@acme.test","username":"bare","lifecycle":"pending"}`},
			{"a pending user with another role", invite("reader@acme.test", readerRole.ID)},
			{"a pending owner with another role too", invite("mixed@acme.test", ownerRole.ID, readerRole.ID)},
		} {
			t.Run(tc.name+" is refused", func(t *testing.T) {
				rec := serve(t, http.MethodPost, prefix+"/users/", "/users/", tc.body)
				assert.Equal(t, http.StatusForbidden, rec.Code, "body: %s", rec.Body.String())
			})
		}
		has, err := store.HasActiveOwner(ctx, liftTenant)
		require.NoError(t, err)
		require.False(t, has, "a refused create wrote a user")

		rec := serve(t, http.MethodPost, prefix+"/users/", "/users/", invite("owner@acme.test", ownerRole.ID))
		require.Equal(t, http.StatusCreated, rec.Code, "the first owner invite: %s", rec.Body.String())
		assert.Contains(t, rec.Body.String(), "invite_token")
	})

	// The invitee accepts: the tenant now has an active owner.
	_, err = store.CreateUser(ctx, liftTenant, iam.CreateUserOptions{
		Email: "admin@acme.test", Username: "admin", Roles: []string{ownerRole.ID}, Lifecycle: iam.LifecycleActive,
	})
	require.NoError(t, err)

	t.Run("once an owner exists", func(t *testing.T) {
		for _, tc := range []struct {
			method, pattern, path, body string
		}{
			{http.MethodPost, prefix + "/users/", "/users/", invite("second@acme.test", ownerRole.ID)},
			{http.MethodGet, prefix + "/users/", "/users/", ""},
			{http.MethodDelete, prefix + "/users/{user_id}", "/users/1", ""},
			{http.MethodGet, prefix + "/roles/", "/roles/", ""},
			{http.MethodPost, prefix + "/roles/", "/roles/", `{"name":"ops"}`},
			{http.MethodPut, prefix + "/roles/{role_id}", "/roles/" + ownerRole.ID, `{"name":"renamed"}`},
			{http.MethodGet, prefix + "/users/{user_id}/sessions/", "/users/1/sessions/", ""},
			{http.MethodDelete, prefix + "/users/{user_id}/sessions/", "/users/1/sessions/", ""},
		} {
			t.Run(tc.method+" "+tc.pattern+" is refused", func(t *testing.T) {
				rec := serve(t, tc.method, tc.pattern, tc.path, tc.body)
				assert.Equal(t, http.StatusForbidden, rec.Code, "body: %s", rec.Body.String())
			})
		}
		// The lifecycle routes run in order: rename and quotas act on the
		// tenant, and delete removes it last.
		t.Run("rename succeeds", func(t *testing.T) {
			rec := serve(t, http.MethodPut, prefix, "", `{"name":"Acme Renamed"}`)
			require.Equal(t, http.StatusOK, rec.Code, "body: %s", rec.Body.String())
			tenant, err := memStorage.GetTenant(tenantctx.WithSystem(context.Background()), liftTenant)
			require.NoError(t, err)
			assert.Equal(t, "Acme Renamed", tenant.Name)
		})
		t.Run("quotas succeed", func(t *testing.T) {
			rec := serve(t, http.MethodPatch, prefix+"/quotas", "/quotas", `{}`)
			require.Equal(t, http.StatusNoContent, rec.Code, "body: %s", rec.Body.String())
		})
		t.Run("delete succeeds", func(t *testing.T) {
			rec := serve(t, http.MethodDelete, prefix, "", "")
			require.Equal(t, http.StatusNoContent, rec.Code, "body: %s", rec.Body.String())
			_, err := memStorage.GetTenant(tenantctx.WithSystem(context.Background()), liftTenant)
			assert.Error(t, err, "the deleted tenant is gone")
		})
	})
}
