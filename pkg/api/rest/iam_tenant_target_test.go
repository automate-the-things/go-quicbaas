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

// callerRouteContext attaches rctx to ctx and binds the tenant its tenant_id
// parameter names as the caller's own tenant, so a handler test exercises the
// handler rather than the cross-tenant refusal urlTenant applies.
func callerRouteContext(ctx context.Context, rctx *chi.Context) context.Context {
	if tenantID := rctx.URLParam("tenant_id"); tenantID != "" {
		ctx = tenantctx.WithTenant(ctx, tenantID)
	}
	return context.WithValue(ctx, chi.RouteCtxKey, rctx)
}

// tenantTargetRefusals are the callers that must not reach another tenant's
// IAM data by naming it in the URL (go-quicbaas#1150): a tenant naming a
// different tenant, the system tenant (which gets no cross-tenant lift), and a
// request with no tenant bound at all.
// The system tenant is not among them: the system admin acts in the tenant
// the URL names (go-quicbaas#2212).
var tenantTargetRefusals = []struct {
	name   string
	caller func(context.Context) context.Context
}{
	{"other tenant", func(ctx context.Context) context.Context { return tenantctx.WithTenant(ctx, "tenant-a") }},
	{"no tenant", func(ctx context.Context) context.Context { return ctx }},
}

// iamTenantScopedHandlers lists every IAM handler that reads the tenant from
// its tenant_id URL parameter.
func iamTenantScopedHandlers(h *IAMHandler) map[string]http.HandlerFunc {
	return map[string]http.HandlerFunc{
		"ListApps": h.ListApps, "RegisterApp": h.RegisterApp, "GetApp": h.GetApp,
		"UpdateApp": h.UpdateApp, "DeleteApp": h.DeleteApp, "RotateSecret": h.RotateSecret,

		"RegisterProvider": h.RegisterProvider, "ListProviders": h.ListProviders,
		"GetProvider": h.GetProvider, "UpdateProvider": h.UpdateProvider,
		"DeleteProvider": h.DeleteProvider, "LinkAccount": h.LinkAccount,
		"UnlinkAccount": h.UnlinkAccount, "GetUserLinks": h.GetUserLinks,

		"GrantConsent": h.GrantConsent, "ListUserConsents": h.ListUserConsents,
		"GetConsent": h.GetConsent, "WithdrawConsent": h.WithdrawConsent,
		"RequestDataExport": h.RequestDataExport, "GetExportStatus": h.GetExportStatus,
		"DownloadExport": h.DownloadExport, "RequestDeletion": h.RequestDeletion,
		"GetDeletionStatus": h.GetDeletionStatus, "CancelDeletion": h.CancelDeletion,

		"BeginMFAEnrollment": h.BeginMFAEnrollment, "CompleteMFAEnrollment": h.CompleteMFAEnrollment,
		"CancelMFAEnrollment": h.CancelMFAEnrollment, "GetMFAStatus": h.GetMFAStatus,
		"DisableMFA": h.DisableMFA, "BeginMFAChallenge": h.BeginMFAChallenge,
		"VerifyMFAChallenge": h.VerifyMFAChallenge, "GenerateBackupCodes": h.GenerateBackupCodes,
		"GetBackupCodeStatus": h.GetBackupCodeStatus,

		"ListPolicies": h.ListPolicies, "CreatePolicy": h.CreatePolicy, "GetPolicy": h.GetPolicy,
		"UpdatePolicy": h.UpdatePolicy, "DeletePolicy": h.DeletePolicy,
		"ValidatePolicy": h.ValidatePolicy, "TestPolicy": h.TestPolicy,
		"SimulatePolicy": h.SimulatePolicy, "GetEffectivePermissions": h.GetEffectivePermissions,

		"ListRoles": h.ListRoles, "CreateRole": h.CreateRole, "GetRole": h.GetRole,
		"UpdateRole": h.UpdateRole, "DeleteRole": h.DeleteRole, "ReconcileRoles": h.ReconcileRoles,

		"CreateSession": h.CreateSession, "ListUserSessions": h.ListUserSessions,
		"RevokeAllUserSessions": h.RevokeAllUserSessions,

		"ListUsers": h.ListUsers, "CreateUser": h.CreateUser, "GetUser": h.GetUser,
		"UpdateUser": h.UpdateUser, "DeleteUser": h.DeleteUser,
		"AssignRole": h.AssignRole, "RevokeRole": h.RevokeRole,
	}
}

// TestIAMHandlers_RefuseANamedTenantThatIsNotTheCaller pins go-quicbaas#1150
// for every tenant-scoped IAM handler: naming tenant-b is a 403 unless the
// caller is tenant-b.
func TestIAMHandlers_RefuseANamedTenantThatIsNotTheCaller(t *testing.T) {
	handler, _, cleanup := setupIAMHandler(t)
	defer cleanup()

	for name, serve := range iamTenantScopedHandlers(handler) {
		for _, refusal := range tenantTargetRefusals {
			t.Run(name+"/"+refusal.name, func(t *testing.T) {
				rctx := chi.NewRouteContext()
				for _, param := range []string{"user_id", "app_id", "provider_id", "role_id",
					"policy_id", "consent_id", "export_id", "request_id", "method", "challenge_id", "enrollment_id"} {
					rctx.URLParams.Add(param, "x-1")
				}
				rctx.URLParams.Add("tenant_id", "tenant-b")
				req := httptest.NewRequest(http.MethodPost, "/api/v1/tenants/tenant-b/x", nil)
				ctx := context.WithValue(refusal.caller(req.Context()), chi.RouteCtxKey, rctx)
				w := httptest.NewRecorder()

				serve(w, req.WithContext(ctx))

				assert.Equal(t, http.StatusForbidden, w.Code, "body: %s", w.Body.String())
			})
		}
	}
}

// TestIAMHandlers_CallerNamingItsOwnTenantSucceeds is the positive half: the
// check must not refuse the caller the tenant it is bound to.
func TestIAMHandlers_CallerNamingItsOwnTenantSucceeds(t *testing.T) {
	_, _, memStorage, handler, cleanup := setupIAMTestServer(t)
	defer cleanup()
	require.NoError(t, memStorage.CreateTenant(context.Background(), &iam.Tenant{ID: "tenant-b", Name: "B"}))

	rctx := chi.NewRouteContext()
	rctx.URLParams.Add("tenant_id", "tenant-b")
	req := httptest.NewRequest(http.MethodGet, "/api/v1/tenants/tenant-b/roles", nil)
	req = req.WithContext(context.WithValue(tenantctx.WithTenant(req.Context(), "tenant-b"), chi.RouteCtxKey, rctx))
	w := httptest.NewRecorder()

	handler.ListRoles(w, req)

	assert.Equal(t, http.StatusOK, w.Code, "body: %s", w.Body.String())
}

// TestURLTenant_SystemCallerActsInTheNamedTenant: a system admin's first
// owner invite acts in the tenant the URL names (go-quicbaas#2212).
func TestURLTenant_SystemCallerActsInTheNamedTenant(t *testing.T) {
	rctx := chi.NewRouteContext()
	rctx.URLParams.Add("tenant_id", "acme")
	rctx.RoutePatterns = []string{"/api/v1/tenants/{tenant_id}/users/"}
	req := httptest.NewRequest(http.MethodPost, "/api/v1/tenants/acme/users", nil)
	req = req.WithContext(context.WithValue(tenantctx.WithSystem(req.Context()), chi.RouteCtxKey, rctx))
	req = systemAdminLiftRequest(t, req, "tenants", "create")
	w := httptest.NewRecorder()

	// The first owner invite into a tenant with no owner yet is the one
	// request a system caller makes inside another tenant.
	s := ownerlessServer()
	s.SetBarrierScopeAuthorizer(&scopeAuthorizerStub{})
	ctx, tenantID, ok := s.urlTenant(w, req, "rest.IAM", "tenant_id")
	require.True(t, ok, "body: %s", w.Body.String())
	assert.Equal(t, "acme", tenantID)
	resolved, err := tenantctx.FromContext(ctx, "rest.IAM")
	require.NoError(t, err)
	assert.Equal(t, "acme", resolved, "urlTenant did not return the URL's tenant in its context")
	bound, err := tenantctx.FromContext(req.Context(), "rest.IAM")
	require.NoError(t, err)
	assert.Equal(t, "acme", bound, "urlTenant did not bind the URL's tenant into the request")
}

// TestURLTenantData_SystemCallerIsRefusedATenantsUsers proves the system
// principal, which manages the tenant a URL names, is refused a read of that
// tenant's users, while a write on the same routes (enrolling a user) still
// acts in the named tenant.
func TestURLTenantData_SystemCallerIsRefusedATenantsUsers(t *testing.T) {
	server, _, memStorage, handler, cleanup := setupIAMTestServer(t)
	defer cleanup()
	authz := &scopeAuthorizerStub{}
	server.SetBarrierScopeAuthorizer(authz)
	require.NoError(t, memStorage.CreateTenant(context.Background(), &iam.Tenant{ID: "acme", Name: "Acme"}))

	request := func(method string) *http.Request {
		rctx := chi.NewRouteContext()
		rctx.URLParams.Add("tenant_id", "acme")
		// The registered route, so a POST is the first-owner invite of
		// this ownerless tenant, the system write that still reaches it.
		rctx.RoutePatterns = []string{"/api/v1/tenants/{tenant_id}/users"}
		req := httptest.NewRequest(method, "/api/v1/tenants/acme/users", nil)
		req = req.WithContext(context.WithValue(tenantctx.WithSystem(req.Context()), chi.RouteCtxKey, rctx))
		return systemAdminLiftRequest(t, req, "tenants", "read")
	}

	for _, method := range []string{http.MethodGet, http.MethodHead} {
		w := httptest.NewRecorder()
		handler.ListUsers(w, request(method))
		assert.Equal(t, http.StatusForbidden, w.Code, "%s: body: %s", method, w.Body.String())
	}
	assert.Empty(t, authz.made(), "a refused data read renders no decision in the named tenant")

	w := httptest.NewRecorder()
	req := request(http.MethodPost)
	ctx, tenantID, ok := server.urlTenantData(w, req, "rest.IAM", "tenant_id")
	require.True(t, ok, "body: %s", w.Body.String())
	assert.Equal(t, "acme", tenantID)
	resolved, err := tenantctx.FromContext(ctx, "rest.IAM")
	require.NoError(t, err)
	assert.Equal(t, "acme", resolved, "a system write on a user route acts in the URL's tenant")
	assert.Len(t, authz.made(), 1, "the write is authorized in the named tenant")
}

func TestURLTenant_RefusesAnUnboundRequest(t *testing.T) {
	_, _, _, handler, cleanup := setupIAMTestServer(t)
	defer cleanup()

	rctx := chi.NewRouteContext()
	rctx.URLParams.Add("tenant_id", "acme")
	req := httptest.NewRequest(http.MethodGet, "/api/v1/tenants/acme/roles", nil)
	req = req.WithContext(context.WithValue(req.Context(), chi.RouteCtxKey, rctx))
	w := httptest.NewRecorder()

	handler.ListRoles(w, req)

	assert.Equal(t, http.StatusForbidden, w.Code, "body: %s", w.Body.String())
	assert.Contains(t, w.Body.String(), "no tenant is bound")
}

// TestWebAuthnCredentials_RefuseANamedTenantThatIsNotTheCaller covers the
// credential routes, which resolve the tenant through their own subject helper.
func TestWebAuthnCredentials_RefuseANamedTenantThatIsNotTheCaller(t *testing.T) {
	store := &credentialStoreDouble{credentials: testCredentialIDs()}
	h := mountCredentialRoutes(t, store)

	for _, refusal := range tenantTargetRefusals {
		t.Run(refusal.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodDelete, credentialPath(""), nil)
			rec := httptest.NewRecorder()

			// credentialPath names tenant acme; tenant-a and tenantless
			// callers both differ from it.
			h.ServeHTTP(rec, req.WithContext(refusal.caller(req.Context())))

			assert.Equal(t, http.StatusForbidden, rec.Code, "body: %s", rec.Body.String())
			assert.Len(t, store.credentials, 2, "a refused request deleted credentials")
		})
	}
}

// ownerFollowingRoleStorage stands in for QRDBRoleStorage on the role update
// path: it ignores the tenantID argument and finds a role by its globally
// unique ID, then admits the read only when the context's tenant owns the role
// or is the system tenant, as go-qrdb's OwningTenant does. It records the
// tenant of every context it receives.
type ownerFollowingRoleStorage struct {
	*iam.MemoryStorage
	owners map[string]string
	seen   []string
}

func (s *ownerFollowingRoleStorage) contextTenant(ctx context.Context) string {
	tenantID, err := tenantctx.FromContext(ctx, "test")
	if err != nil {
		return ""
	}
	s.seen = append(s.seen, tenantID)
	return tenantID
}

func (s *ownerFollowingRoleStorage) GetRole(ctx context.Context, _, roleID string) (*iam.Role, error) {
	caller := s.contextTenant(ctx)
	owner, ok := s.owners[roleID]
	if !ok || (caller != owner && !tenantctx.IsSystem(caller)) {
		return nil, iam.ErrRoleNotFound
	}
	return s.MemoryStorage.GetRole(ctx, owner, roleID)
}

func (s *ownerFollowingRoleStorage) UpdateRole(ctx context.Context, role *iam.Role) error {
	s.contextTenant(ctx)
	return s.MemoryStorage.UpdateRole(ctx, role)
}

// TestUpdateRole_SystemAdminCannotReachAnotherTenantsRole: a system-admin PUT
// to /tenants/acme/roles/<id> is refused before it reaches the role store,
// whichever tenant owns the role, and no role changes.
func TestUpdateRole_SystemAdminCannotReachAnotherTenantsRole(t *testing.T) {
	server, mockService, memStorage, handler, cleanup := setupIAMTestServer(t)
	defer cleanup()
	server.SetBarrierScopeAuthorizer(&scopeAuthorizerStub{})
	ctx := context.Background()
	for _, tenant := range []*iam.Tenant{{ID: "acme", Name: "Acme"}, {ID: "globex", Name: "Globex"}} {
		require.NoError(t, memStorage.CreateTenant(ctx, tenant))
	}
	require.NoError(t, memStorage.CreateRole(ctx, &iam.Role{ID: "role-globex", Name: "globex-ops", TenantID: "globex"}))
	require.NoError(t, memStorage.CreateRole(ctx, &iam.Role{ID: "role-acme", Name: "acme-ops", TenantID: "acme"}))

	roles := &ownerFollowingRoleStorage{
		MemoryStorage: memStorage,
		owners:        map[string]string{"role-globex": "globex", "role-acme": "acme"},
	}
	mockService.identityStore = iam.NewIdentityStore(iam.IdentityStoreOptions{
		UserStorage: memStorage,
		RoleStorage: roles,
		Tenants:     mockService.tenantManager,
	})

	update := func(roleID string) *httptest.ResponseRecorder {
		rctx := chi.NewRouteContext()
		rctx.URLParams.Add("tenant_id", "acme")
		rctx.URLParams.Add("role_id", roleID)
		rctx.RoutePatterns = []string{"/api/v1/tenants/{tenant_id}/roles/{role_id}"}
		req := httptest.NewRequest(http.MethodPut, "/api/v1/tenants/acme/roles/"+roleID,
			strings.NewReader(`{"name":"renamed"}`))
		req = req.WithContext(context.WithValue(tenantctx.WithSystem(req.Context()), chi.RouteCtxKey, rctx))
		req = systemAdminLiftRequest(t, req, "tenants", "create")
		w := httptest.NewRecorder()
		handler.UpdateRole(w, req)
		return w
	}

	for _, roleID := range []string{"role-globex", "role-acme"} {
		t.Run(roleID+" is refused", func(t *testing.T) {
			roles.seen = nil
			w := update(roleID)

			assert.Equal(t, http.StatusForbidden, w.Code, "body: %s", w.Body.String())
			assert.Empty(t, roles.seen, "a refused system caller reached the role store")
		})
	}
	for tenantID, roleID := range map[string]string{"globex": "role-globex", "acme": "role-acme"} {
		role, err := memStorage.GetRole(ctx, tenantID, roleID)
		require.NoError(t, err)
		assert.NotEqual(t, "renamed", role.Name, "%s's role was modified", tenantID)
	}
}


// TestRoleByID_SystemCallerOnItsOwnTenantGetsNotFoundForAForeignRole: the
// role store admits a system-tenant context to every tenant's role, so a
// system caller on the role-by-ID routes of its own tenant that names a role
// of another tenant is answered not found by GET, PUT and DELETE, and the
// stored role is unchanged.
func TestRoleByID_SystemCallerOnItsOwnTenantGetsNotFoundForAForeignRole(t *testing.T) {
	server, mockService, memStorage, handler, cleanup := setupIAMTestServer(t)
	defer cleanup()
	server.SetBarrierScopeAuthorizer(&scopeAuthorizerStub{})
	ctx := context.Background()
	require.NoError(t, memStorage.CreateTenant(ctx, &iam.Tenant{ID: "globex", Name: "Globex"}))
	require.NoError(t, memStorage.CreateRole(ctx, &iam.Role{ID: "role-globex", Name: "globex-ops",
		TenantID: "globex", Permissions: []string{"users:read"}}))

	roles := &ownerFollowingRoleStorage{
		MemoryStorage: memStorage,
		owners:        map[string]string{"role-globex": "globex"},
	}
	mockService.identityStore = iam.NewIdentityStore(iam.IdentityStoreOptions{
		UserStorage: memStorage,
		RoleStorage: roles,
		Tenants:     mockService.tenantManager,
	})

	system := tenantctx.SystemTenantID
	cases := []struct {
		method string
		action string
		body   string
		serve  http.HandlerFunc
	}{
		{http.MethodGet, "read", "", handler.GetRole},
		{http.MethodPut, "update", `{"name":"renamed","permissions":["users:delete"]}`, handler.UpdateRole},
		{http.MethodDelete, "delete", "", handler.DeleteRole},
	}
	for _, c := range cases {
		t.Run(c.method, func(t *testing.T) {
			rctx := chi.NewRouteContext()
			rctx.URLParams.Add("tenant_id", system)
			rctx.URLParams.Add("role_id", "role-globex")
			rctx.RoutePatterns = []string{"/api/v1/tenants/{tenant_id}/roles/{role_id}"}
			req := httptest.NewRequest(c.method, "/api/v1/tenants/"+system+"/roles/role-globex",
				strings.NewReader(c.body))
			req = req.WithContext(context.WithValue(tenantctx.WithSystem(req.Context()), chi.RouteCtxKey, rctx))
			req = systemAdminLiftRequest(t, req, "roles", c.action)
			roles.seen = nil
			w := httptest.NewRecorder()

			c.serve(w, req)

			assert.Equal(t, http.StatusNotFound, w.Code, "body: %s", w.Body.String())
			assert.NotContains(t, w.Body.String(), "globex-ops", "the foreign role was answered")
			assert.Contains(t, roles.seen, system, "the handler did not reach the role store")
		})
	}

	role, err := memStorage.GetRole(ctx, "globex", "role-globex")
	require.NoError(t, err, "the foreign role was deleted")
	assert.Equal(t, "globex-ops", role.Name, "the foreign role was renamed")
	assert.Equal(t, []string{"users:read"}, role.Permissions, "the foreign role's permissions changed")
}

// systemOnlyTenantManager answers GetTenant the way production storage does:
// the tenant catalog lives in the system namespace, so a read under any other
// tenant binding misses.
type systemOnlyTenantManager struct {
	*testTenantManager
}

func (m *systemOnlyTenantManager) GetTenant(ctx context.Context, id string) (*iam.Tenant, error) {
	if tenantID, err := tenantctx.FromContext(ctx, "test"); err == nil && !tenantctx.IsSystem(tenantID) {
		return nil, iam.NewTenantNotFoundError(id)
	}
	return m.testTenantManager.GetTenant(ctx, id)
}

func TestIAMHandlers_TenantCatalogReadsUseTheSystemNamespace(t *testing.T) {
	server, mockService, memStorage, handler, cleanup := setupIAMTestServer(t)
	defer cleanup()
	server.SetBarrierScopeAuthorizer(&scopeAuthorizerStub{})
	require.NoError(t, memStorage.CreateTenant(tenantctx.WithSystem(context.Background()),
		&iam.Tenant{ID: "acme", Name: "Acme"}))
	mockService.identityStore = iam.NewIdentityStore(iam.IdentityStoreOptions{
		UserStorage: memStorage,
		RoleStorage: &reconcilingRoleStorage{MemoryStorage: memStorage, report: &iam.RoleReconcileReport{}},
		Tenants:     &systemOnlyTenantManager{testTenantManager: mockService.tenantManager},
	})

	handlers := []struct {
		name   string
		method string
		path   string
		serve  http.HandlerFunc
		// action is the route's registration-site action on tenants.
		action string
	}{
		{"ListRoles", http.MethodGet, "/api/v1/tenants/acme/roles", handler.ListRoles, "read"},
		{"ListUsers", http.MethodGet, "/api/v1/tenants/acme/users", handler.ListUsers, "read"},
		{"ReconcileRoles", http.MethodPost, "/api/v1/tenants/acme/roles/reconcile", handler.ReconcileRoles, "create"},
	}
	callers := []struct {
		name string
		bind func(context.Context) context.Context
		// system marks the caller that names another tenant: its request
		// carries what the unified server gives it (systemAdminLiftRequest).
		system bool
	}{
		{"system caller", tenantctx.WithSystem, true},
		{"acme caller", func(ctx context.Context) context.Context { return tenantctx.WithTenant(ctx, "acme") }, false},
	}
	for _, h := range handlers {
		for _, c := range callers {
			t.Run(h.name+"/"+c.name, func(t *testing.T) {
				rctx := chi.NewRouteContext()
				rctx.URLParams.Add("tenant_id", "acme")
				rctx.RoutePatterns = []string{strings.Replace(h.path, "/acme", "/{tenant_id}", 1)}
				req := httptest.NewRequest(h.method, h.path, nil)
				req = req.WithContext(context.WithValue(c.bind(req.Context()), chi.RouteCtxKey, rctx))
				if c.system {
					req = systemAdminLiftRequest(t, req, "tenants", h.action)
				}
				w := httptest.NewRecorder()
				h.serve(w, req)

				// The system caller has no reach into another tenant's data.
				want := http.StatusOK
				if c.system {
					want = http.StatusForbidden
				}
				assert.Equal(t, want, w.Code, "body: %s", w.Body.String())
			})
		}
	}
}
