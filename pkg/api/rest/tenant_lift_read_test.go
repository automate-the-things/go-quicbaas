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
func TestIAMRoutes_SystemCallerIsRefusedPolicyEvaluations(t *testing.T) {
	handler, server, cleanup := setupIAMHandler(t)
	defer cleanup()

	const base = "/api/v1/tenants/{tenant_id}/policies"
	router := chi.NewRouter()
	router.Post(base+"/test", handler.TestPolicy)
	router.Post(base+"/simulate", handler.SimulatePolicy)
	router.Post(base+"/effective-permissions", handler.GetEffectivePermissions)
	router.Post(base+"/validate", handler.ValidatePolicy)
	router.Put(base+"/{policy_name}", handler.UpdatePolicy)

	for _, tc := range []struct {
		method  string
		path    string
		refused bool
	}{
		{http.MethodPost, "/test", true},
		{http.MethodPost, "/simulate", true},
		{http.MethodPost, "/effective-permissions", true},
		{http.MethodPost, "/validate", false},
		{http.MethodPut, "/test", false},
	} {
		t.Run(tc.method+" "+tc.path, func(t *testing.T) {
			authz := &scopeAuthorizerStub{}
			server.SetBarrierScopeAuthorizer(authz)
			req := httptest.NewRequest(tc.method, "/api/v1/tenants/"+liftTenant+"/policies"+tc.path,
				strings.NewReader(`{}`))
			ctx := qrdbsdk.WithIdentity(tenantctx.WithSystem(req.Context()), systemAdminIdentity(t))
			req = req.WithContext(withRoutePermission(ctx, "tenants", "create"))
			w := httptest.NewRecorder()

			router.ServeHTTP(w, req)

			if tc.refused {
				assert.Equal(t, http.StatusForbidden, w.Code, "body: %s", w.Body.String())
				assert.Empty(t, authz.made(), "a refused evaluation must not reach the authorizer")
				return
			}
			assert.Equal(t, []scopeDecision{{tenant: liftTenant, resource: "tenants", action: "create"}}, authz.made(),
				"an administering request is decided in the named tenant")
		})
	}
}
