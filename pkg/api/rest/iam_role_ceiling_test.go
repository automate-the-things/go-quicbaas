//go:build rest

package rest

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// ceilingAuthorizer grants exactly the "resource:action" strings in held, plus
// roles:assign and roles:unassign (the route permissions a write naming roles
// asks; an update's roles list replaces the user's roles), and the
// strings in systemOnly only when the decision is bound to the system tenant.
// It records every decision with the tenant it was bound to, and the identity
// it was asked about in callers (parallel to decisions).
type ceilingAuthorizer struct {
	mu           sync.Mutex
	held         map[string]bool
	systemOnly   map[string]bool
	systemTenant string
	decisions    []roleAssignDecision
	callers      []qrdbsdk.Identity
}

func newCeilingAuthorizer(held ...string) *ceilingAuthorizer {
	a := &ceilingAuthorizer{
		held:         map[string]bool{"roles:assign": true, "roles:unassign": true},
		systemOnly:   map[string]bool{},
		systemTenant: tenantctx.SystemTenantID,
	}
	for _, h := range held {
		a.held[h] = true
	}
	return a
}

func (a *ceilingAuthorizer) Authorize(ctx context.Context, identity *qrdbsdk.Identity, resource, action string) error {
	tenant, _ := qrdbsdk.TenantFromContext(ctx)
	a.mu.Lock()
	defer a.mu.Unlock()
	a.decisions = append(a.decisions, roleAssignDecision{resource: resource, action: action, tenant: tenant})
	var caller qrdbsdk.Identity
	if identity != nil {
		caller = *identity
	}
	a.callers = append(a.callers, caller)
	perm := resource + ":" + action
	if a.held[perm] {
		return nil
	}
	if a.systemOnly[perm] && tenant == a.systemTenant {
		return nil
	}
	return &qrdbsdk.PermissionDeniedError{}
}

func (a *ceilingAuthorizer) callersMade() []qrdbsdk.Identity {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]qrdbsdk.Identity(nil), a.callers...)
}

// assertAllCallers asserts every decision authz recorded was asked about the
// identity with the wanted Subject and TenantID.
func assertAllCallers(t *testing.T, authz *ceilingAuthorizer, subject, tenantID string) {
	t.Helper()
	callers := authz.callersMade()
	require.NotEmpty(t, callers, "the authorizer must be asked")
	for i, c := range callers {
		assert.Equal(t, subject, c.Subject, "decision %d must be asked about the caller", i)
		assert.Equal(t, tenantID, c.TenantID, "decision %d must be asked about the caller's own tenant", i)
	}
}

func (a *ceilingAuthorizer) made() []roleAssignDecision {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]roleAssignDecision(nil), a.decisions...)
}

// ceilingDecisions returns every decision other than the roles:assign and
// roles:unassign route gates.
func (a *ceilingAuthorizer) ceilingDecisions() []roleAssignDecision {
	var out []roleAssignDecision
	for _, d := range a.made() {
		if d.resource == "roles" && (d.action == "assign" || d.action == "unassign") {
			continue
		}
		out = append(out, d)
	}
	return out
}

func ceilingRequest(method, path, body string, params map[string]string) *http.Request {
	req := httptest.NewRequest(method, path, bytes.NewReader([]byte(body)))
	req.Header.Set("Content-Type", "application/json")
	req = req.WithContext(qrdbsdk.WithIdentity(req.Context(),
		&qrdbsdk.Identity{Subject: "admin", TenantID: "tenant1"}))
	return withChiParams(req, params)
}

// setupCeiling seeds tenant1 with role "role-kv" (kv:get), role
// "role-deleter" (users:delete), role "role-kvall" (kv:*) and user 11 holding
// role-kv.
func setupCeiling(t *testing.T) (*Server, *iam.MemoryStorage, *IAMHandler) {
	t.Helper()
	server, _, memStorage, handler, cleanup := setupIAMTestServer(t)
	t.Cleanup(cleanup)
	ctx := context.Background()
	_ = memStorage.CreateTenant(ctx, &iam.Tenant{ID: "tenant1", Name: "Tenant 1"})
	require.NoError(t, memStorage.CreateRole(ctx, &iam.Role{ID: "role-kv", TenantID: "tenant1", Name: "kv", Permissions: []string{"kv:get"}}))
	require.NoError(t, memStorage.CreateRole(ctx, &iam.Role{ID: "role-deleter", TenantID: "tenant1", Name: "deleter", Permissions: []string{"users:delete"}}))
	require.NoError(t, memStorage.CreateRole(ctx, &iam.Role{ID: "role-kvall", TenantID: "tenant1", Name: "kvall", Permissions: []string{"kv:*"}}))
	require.NoError(t, memStorage.CreateUser(ctx, &iam.User{ID: 11, TenantID: "tenant1", Email: "user1@example.com", Name: "User 1", Roles: []string{"role-kv"}}))
	return server, memStorage, handler
}

func assertAllTenant1(t *testing.T, decisions []roleAssignDecision) {
	t.Helper()
	require.NotEmpty(t, decisions, "the ceiling must ask the authorizer")
	for _, d := range decisions {
		assert.Equal(t, "tenant1", d.tenant, "decision %v must be bound to the target tenant", d)
	}
}

func assertUserRoles(t *testing.T, memStorage *iam.MemoryStorage, want []string) {
	t.Helper()
	u, err := memStorage.GetUser(context.Background(), "tenant1", 11)
	require.NoError(t, err)
	assert.Equal(t, want, u.Roles)
}

var tenantParams = map[string]string{"tenant_id": "tenant1"}

// Case a.
func TestRoleCeiling_CreateRole(t *testing.T) {
	const body = `{"name":"writer","permissions":["kv:get","kv:put"]}`

	t.Run("above the caller's grants", func(t *testing.T) {
		server, memStorage, handler := setupCeiling(t)
		authz := newCeilingAuthorizer("kv:get")
		server.SetBarrierScopeAuthorizer(authz)
		w := httptest.NewRecorder()

		handler.CreateRole(w, ceilingRequest(http.MethodPost, "/api/v1/tenants/tenant1/roles", body, tenantParams))

		assert.Equal(t, http.StatusForbidden, w.Code, "body: %s", w.Body.String())
		assert.NotContains(t, w.Body.String(), "kv:put", "the refusal must not name the permission")
		_, err := memStorage.GetRoleByName(context.Background(), "tenant1", "writer")
		require.Error(t, err, "no role may be created above the caller's grants")
		assertAllTenant1(t, authz.ceilingDecisions())
	})

	t.Run("at the caller's grants", func(t *testing.T) {
		server, memStorage, handler := setupCeiling(t)
		authz := newCeilingAuthorizer("kv:get", "kv:put")
		server.SetBarrierScopeAuthorizer(authz)
		w := httptest.NewRecorder()

		handler.CreateRole(w, ceilingRequest(http.MethodPost, "/api/v1/tenants/tenant1/roles", body, tenantParams))

		require.Equal(t, http.StatusCreated, w.Code, "body: %s", w.Body.String())
		_, err := memStorage.GetRoleByName(context.Background(), "tenant1", "writer")
		require.NoError(t, err)
		assertAllTenant1(t, authz.ceilingDecisions())
	})
}

// Case b.
func TestRoleCeiling_UpdateRole(t *testing.T) {
	params := map[string]string{"tenant_id": "tenant1", "role_id": "role-kv"}

	t.Run("above the caller's grants", func(t *testing.T) {
		server, memStorage, handler := setupCeiling(t)
		authz := newCeilingAuthorizer("kv:get")
		server.SetBarrierScopeAuthorizer(authz)
		w := httptest.NewRecorder()

		handler.UpdateRole(w, ceilingRequest(http.MethodPut, "/api/v1/tenants/tenant1/roles/role-kv",
			`{"permissions":["kv:get","users:delete"]}`, params))

		assert.Equal(t, http.StatusForbidden, w.Code, "body: %s", w.Body.String())
		role, err := memStorage.GetRole(context.Background(), "tenant1", "role-kv")
		require.NoError(t, err)
		assert.Equal(t, []string{"kv:get"}, role.Permissions)
		assertAllTenant1(t, authz.ceilingDecisions())
	})

	t.Run("at the caller's grants", func(t *testing.T) {
		server, memStorage, handler := setupCeiling(t)
		authz := newCeilingAuthorizer("kv:get", "users:delete")
		server.SetBarrierScopeAuthorizer(authz)
		w := httptest.NewRecorder()

		handler.UpdateRole(w, ceilingRequest(http.MethodPut, "/api/v1/tenants/tenant1/roles/role-kv",
			`{"permissions":["kv:get","users:delete"]}`, params))

		require.Equal(t, http.StatusOK, w.Code, "body: %s", w.Body.String())
		role, err := memStorage.GetRole(context.Background(), "tenant1", "role-kv")
		require.NoError(t, err)
		assert.Equal(t, []string{"kv:get", "users:delete"}, role.Permissions)
		assertAllTenant1(t, authz.ceilingDecisions())
	})

	t.Run("no permissions field asks nothing", func(t *testing.T) {
		server, _, handler := setupCeiling(t)
		authz := newCeilingAuthorizer()
		server.SetBarrierScopeAuthorizer(authz)
		w := httptest.NewRecorder()

		handler.UpdateRole(w, ceilingRequest(http.MethodPut, "/api/v1/tenants/tenant1/roles/role-kv",
			`{"description":"renamed"}`, params))

		require.Equal(t, http.StatusOK, w.Code, "body: %s", w.Body.String())
		assert.Empty(t, authz.ceilingDecisions())
	})
}

// Case c.
func TestRoleCeiling_AssignRole(t *testing.T) {
	params := map[string]string{"tenant_id": "tenant1", "user_id": "11"}
	const body = `{"role_id":"role-deleter"}`

	t.Run("above the caller's grants", func(t *testing.T) {
		server, memStorage, handler := setupCeiling(t)
		authz := newCeilingAuthorizer("kv:get")
		server.SetBarrierScopeAuthorizer(authz)
		w := httptest.NewRecorder()

		handler.AssignRole(w, ceilingRequest(http.MethodPost, "/api/v1/tenants/tenant1/users/11/roles", body, params))

		assert.Equal(t, http.StatusForbidden, w.Code, "body: %s", w.Body.String())
		assertUserRoles(t, memStorage, []string{"role-kv"})
		assert.Contains(t, authz.made(), roleAssignDecision{resource: "users", action: "delete", tenant: "tenant1"})
		assertAllTenant1(t, authz.ceilingDecisions())
	})

	t.Run("at the caller's grants", func(t *testing.T) {
		server, memStorage, handler := setupCeiling(t)
		authz := newCeilingAuthorizer("users:delete")
		server.SetBarrierScopeAuthorizer(authz)
		w := httptest.NewRecorder()

		handler.AssignRole(w, ceilingRequest(http.MethodPost, "/api/v1/tenants/tenant1/users/11/roles", body, params))

		require.Equal(t, http.StatusNoContent, w.Code, "body: %s", w.Body.String())
		assertUserRoles(t, memStorage, []string{"role-kv", "role-deleter"})
		assertAllTenant1(t, authz.ceilingDecisions())
	})
}

// Case d.
// Finding 1 (#2963 review): binding a role is the same grant as assigning
// it, so it is bounded by the same ceiling and writes nothing when refused.
func TestRoleCeiling_AddUserRoleBinding(t *testing.T) {
	params := map[string]string{"tenant_id": "tenant1", "user_id": "11"}
	const body = `{"role_id":"role-deleter"}`
	path := "/api/v1/tenants/tenant1/users/11/role-bindings"

	t.Run("above the caller's grants", func(t *testing.T) {
		server, memStorage, handler := setupCeiling(t)
		authz := newCeilingAuthorizer("kv:get")
		server.SetBarrierScopeAuthorizer(authz)
		w := httptest.NewRecorder()

		handler.AddUserRoleBinding(w, ceilingRequest(http.MethodPost, path, body, params))

		assert.Equal(t, http.StatusForbidden, w.Code, "body: %s", w.Body.String())
		assert.NotContains(t, w.Body.String(), "users:delete", "the refusal must not name the permission")
		assert.Empty(t, storedRoleBindings(t, memStorage), "no binding may be written above the caller's grants")
		assert.Contains(t, authz.made(), roleAssignDecision{resource: "users", action: "delete", tenant: "tenant1"})
		assertAllTenant1(t, authz.ceilingDecisions())
	})

	t.Run("at the caller's grants", func(t *testing.T) {
		server, memStorage, handler := setupCeiling(t)
		authz := newCeilingAuthorizer("users:delete")
		server.SetBarrierScopeAuthorizer(authz)
		w := httptest.NewRecorder()

		handler.AddUserRoleBinding(w, ceilingRequest(http.MethodPost, path, body, params))

		require.Equal(t, http.StatusNoContent, w.Code, "body: %s", w.Body.String())
		assert.Equal(t, []qrdbsdk.RoleBinding{{RoleID: "role-deleter", TenantID: "tenant1"}}, storedRoleBindings(t, memStorage))
		assertAllTenant1(t, authz.ceilingDecisions())
	})

	t.Run("no authorizer wired", func(t *testing.T) {
		_, memStorage, handler := setupCeiling(t)
		w := httptest.NewRecorder()

		handler.AddUserRoleBinding(w, ceilingRequest(http.MethodPost, path, body, params))

		assert.Equal(t, http.StatusServiceUnavailable, w.Code, "body: %s", w.Body.String())
		assert.Empty(t, storedRoleBindings(t, memStorage))
	})
}

func TestRoleCeiling_CreateUser(t *testing.T) {
	const body = `{"email":"new@example.com","username":"new","roles":["role-deleter"]}`

	t.Run("above the caller's grants", func(t *testing.T) {
		server, memStorage, handler := setupCeiling(t)
		authz := newCeilingAuthorizer("kv:get")
		server.SetBarrierScopeAuthorizer(authz)
		w := httptest.NewRecorder()

		handler.CreateUser(w, ceilingRequest(http.MethodPost, "/api/v1/tenants/tenant1/users", body, tenantParams))

		assert.Equal(t, http.StatusForbidden, w.Code, "body: %s", w.Body.String())
		_, err := memStorage.GetUserByEmail(context.Background(), "tenant1", "new@example.com")
		require.Error(t, err, "no user may be created with a role above the caller's grants")
		assertAllTenant1(t, authz.ceilingDecisions())
	})

	t.Run("at the caller's grants", func(t *testing.T) {
		server, memStorage, handler := setupCeiling(t)
		authz := newCeilingAuthorizer("users:delete")
		server.SetBarrierScopeAuthorizer(authz)
		w := httptest.NewRecorder()

		handler.CreateUser(w, ceilingRequest(http.MethodPost, "/api/v1/tenants/tenant1/users", body, tenantParams))

		require.Equal(t, http.StatusCreated, w.Code, "body: %s", w.Body.String())
		_, err := memStorage.GetUserByEmail(context.Background(), "tenant1", "new@example.com")
		require.NoError(t, err)
		assertAllTenant1(t, authz.ceilingDecisions())
	})
}

// Case e.
func TestRoleCeiling_UpdateUser(t *testing.T) {
	params := map[string]string{"tenant_id": "tenant1", "user_id": "11"}
	const body = `{"roles":["role-deleter"]}`

	t.Run("above the caller's grants", func(t *testing.T) {
		server, memStorage, handler := setupCeiling(t)
		authz := newCeilingAuthorizer("kv:get")
		server.SetBarrierScopeAuthorizer(authz)
		w := httptest.NewRecorder()

		handler.UpdateUser(w, ceilingRequest(http.MethodPut, "/api/v1/tenants/tenant1/users/11", body, params))

		assert.Equal(t, http.StatusForbidden, w.Code, "body: %s", w.Body.String())
		assertUserRoles(t, memStorage, []string{"role-kv"})
		assertAllTenant1(t, authz.ceilingDecisions())
	})

	t.Run("at the caller's grants", func(t *testing.T) {
		server, memStorage, handler := setupCeiling(t)
		authz := newCeilingAuthorizer("users:delete")
		server.SetBarrierScopeAuthorizer(authz)
		w := httptest.NewRecorder()

		handler.UpdateUser(w, ceilingRequest(http.MethodPut, "/api/v1/tenants/tenant1/users/11", body, params))

		require.Equal(t, http.StatusOK, w.Code, "body: %s", w.Body.String())
		assertUserRoles(t, memStorage, []string{"role-deleter"})
		assertAllTenant1(t, authz.ceilingDecisions())
	})
}

// Case f.
func TestRoleCeiling_WildcardNotHeldThroughSpecific(t *testing.T) {
	server, memStorage, handler := setupCeiling(t)
	authz := newCeilingAuthorizer("kv:get")
	server.SetBarrierScopeAuthorizer(authz)
	w := httptest.NewRecorder()

	handler.AssignRole(w, ceilingRequest(http.MethodPost, "/api/v1/tenants/tenant1/users/11/roles",
		`{"role_id":"role-kvall"}`, map[string]string{"tenant_id": "tenant1", "user_id": "11"}))

	assert.Equal(t, http.StatusForbidden, w.Code, "body: %s", w.Body.String())
	assertUserRoles(t, memStorage, []string{"role-kv"})
	assert.Contains(t, authz.made(), roleAssignDecision{resource: "kv", action: "*", tenant: "tenant1"})
}

// Case g.
func TestRoleCeiling_NoAuthorizerWired(t *testing.T) {
	_, memStorage, handler := setupCeiling(t)
	w := httptest.NewRecorder()

	handler.CreateRole(w, ceilingRequest(http.MethodPost, "/api/v1/tenants/tenant1/roles",
		`{"name":"writer","permissions":["kv:get"]}`, tenantParams))

	assert.Equal(t, http.StatusServiceUnavailable, w.Code, "body: %s", w.Body.String())
	_, err := memStorage.GetRoleByName(context.Background(), "tenant1", "writer")
	require.Error(t, err, "nothing may be written when the ceiling cannot be decided")

	w = httptest.NewRecorder()
	handler.AssignRole(w, ceilingRequest(http.MethodPost, "/api/v1/tenants/tenant1/users/11/roles",
		`{"role_id":"role-deleter"}`, map[string]string{"tenant_id": "tenant1", "user_id": "11"}))

	assert.Equal(t, http.StatusServiceUnavailable, w.Code, "body: %s", w.Body.String())
	assertUserRoles(t, memStorage, []string{"role-kv"})
}

// outageAuthorizer cannot decide: every decision fails with an operational
// error that is neither an RBAC nor an ABAC denial.
type outageAuthorizer struct{}

func (outageAuthorizer) Authorize(ctx context.Context, _ *qrdbsdk.Identity, _, _ string) error {
	return fmt.Errorf("stored-user lookup: %w", context.Canceled)
}

// #2963 review P1: an authorizer that could not decide answers a generic 503,
// never a 403, and writes nothing.
func TestRoleCeiling_UndecidedIsUnavailable(t *testing.T) {
	server, memStorage, handler := setupCeiling(t)
	server.SetBarrierScopeAuthorizer(outageAuthorizer{})

	w := httptest.NewRecorder()
	handler.CreateRole(w, ceilingRequest(http.MethodPost, "/api/v1/tenants/tenant1/roles",
		`{"name":"writer","permissions":["kv:get"]}`, tenantParams))
	assert.Equal(t, http.StatusServiceUnavailable, w.Code, "body: %s", w.Body.String())
	assert.NotContains(t, w.Body.String(), "kv:get", "the answer must not name the permission")
	_, err := memStorage.GetRoleByName(context.Background(), "tenant1", "writer")
	require.Error(t, err, "nothing may be written when the ceiling is undecided")

	w = httptest.NewRecorder()
	handler.UpdateRole(w, ceilingRequest(http.MethodPut, "/api/v1/tenants/tenant1/roles/role-kv",
		`{"permissions":["kv:get","users:delete"]}`, map[string]string{"tenant_id": "tenant1", "role_id": "role-kv"}))
	assert.Equal(t, http.StatusServiceUnavailable, w.Code, "body: %s", w.Body.String())
	role, err := memStorage.GetRole(context.Background(), "tenant1", "role-kv")
	require.NoError(t, err)
	assert.Equal(t, []string{"kv:get"}, role.Permissions, "nothing may be written when the ceiling is undecided")
}

// #2963 review P0 2: a role another tenant owns is not found through the URL
// tenant, even for a caller holding every permission it would grant, and is
// left as it was.
func TestRoleCeiling_UpdateRoleOfAnotherTenantIsNotFound(t *testing.T) {
	server, memStorage, handler := setupCeiling(t)
	ctx := context.Background()
	_ = memStorage.CreateTenant(ctx, &iam.Tenant{ID: "tenant2", Name: "Tenant 2"})
	require.NoError(t, memStorage.CreateRole(ctx, &iam.Role{ID: "role-t2", TenantID: "tenant2", Name: "t2", Permissions: []string{"kv:get"}}))
	server.SetBarrierScopeAuthorizer(newCeilingAuthorizer("kv:get", "users:delete"))

	w := httptest.NewRecorder()
	handler.UpdateRole(w, ceilingRequest(http.MethodPut, "/api/v1/tenants/tenant1/roles/role-t2",
		`{"permissions":["kv:get","users:delete"]}`, map[string]string{"tenant_id": "tenant1", "role_id": "role-t2"}))

	assert.Equal(t, http.StatusNotFound, w.Code, "body: %s", w.Body.String())
	role, err := memStorage.GetRole(ctx, "tenant2", "role-t2")
	require.NoError(t, err)
	assert.Equal(t, []string{"kv:get"}, role.Permissions)
}

// A role write that names a role that does not exist is refused as not found
// before the ceiling asks anything, and writes nothing.
func TestRoleCeiling_MissingRoleIsNotFound(t *testing.T) {
	userParams := map[string]string{"tenant_id": "tenant1", "user_id": "11"}

	t.Run("CreateUser", func(t *testing.T) {
		server, memStorage, handler := setupCeiling(t)
		authz := newCeilingAuthorizer("kv:get")
		server.SetBarrierScopeAuthorizer(authz)
		w := httptest.NewRecorder()

		handler.CreateUser(w, ceilingRequest(http.MethodPost, "/api/v1/tenants/tenant1/users",
			`{"email":"new@example.com","username":"new","roles":["role-kv","no-such-role"]}`, tenantParams))

		assert.Equal(t, http.StatusNotFound, w.Code, "body: %s", w.Body.String())
		assert.Empty(t, authz.ceilingDecisions(), "a missing role is refused before any ceiling decision")
		_, err := memStorage.GetUserByEmail(context.Background(), "tenant1", "new@example.com")
		require.Error(t, err, "no user may be created naming a missing role")
	})

	t.Run("UpdateUser", func(t *testing.T) {
		server, memStorage, handler := setupCeiling(t)
		authz := newCeilingAuthorizer("kv:get")
		server.SetBarrierScopeAuthorizer(authz)
		w := httptest.NewRecorder()

		handler.UpdateUser(w, ceilingRequest(http.MethodPut, "/api/v1/tenants/tenant1/users/11",
			`{"roles":["role-kv","no-such-role"]}`, userParams))

		assert.Equal(t, http.StatusNotFound, w.Code, "body: %s", w.Body.String())
		assert.Empty(t, authz.ceilingDecisions(), "a missing role is refused before any ceiling decision")
		assertUserRoles(t, memStorage, []string{"role-kv"})
	})

	t.Run("AssignRole", func(t *testing.T) {
		server, memStorage, handler := setupCeiling(t)
		authz := newCeilingAuthorizer("kv:get")
		server.SetBarrierScopeAuthorizer(authz)
		w := httptest.NewRecorder()

		handler.AssignRole(w, ceilingRequest(http.MethodPost, "/api/v1/tenants/tenant1/users/11/roles",
			`{"role_id":"no-such-role"}`, userParams))

		assert.Equal(t, http.StatusNotFound, w.Code, "body: %s", w.Body.String())
		assert.Empty(t, authz.ceilingDecisions(), "a missing role is refused before any ceiling decision")
		assertUserRoles(t, memStorage, []string{"role-kv"})
	})
}

// systemAdminCeilingRequest is the system admin's request acting for tenant1,
// lifted through the tenants:create route permission.
func systemAdminCeilingRequest(t *testing.T, method, path, body string, params map[string]string) *http.Request {
	t.Helper()
	req := httptest.NewRequest(method, path, bytes.NewReader([]byte(body)))
	req.Header.Set("Content-Type", "application/json")
	req = withChiParams(req, params)
	return systemAdminLiftRequest(t, req, "tenants", "create")
}

// A system administrator acting for a tenant is bounded by its own grants in
// that tenant: a permission it holds only in the system tenant does not
// count, every decision is bound to the target tenant, and every decision is
// asked about the system administrator's own identity.
func TestRoleCeiling_SystemAdminActsForTenant(t *testing.T) {
	admin := systemAdminIdentity(t)
	userParams := map[string]string{"tenant_id": "tenant1", "user_id": "11"}
	roleParams := map[string]string{"tenant_id": "tenant1", "role_id": "role-kv"}

	type verb struct {
		name    string
		perms   []string
		call    func(h *IAMHandler, w http.ResponseWriter, r *http.Request)
		method  string
		path    string
		body    string
		params  map[string]string
		created int
		denied  func(t *testing.T, m *iam.MemoryStorage)
		written func(t *testing.T, m *iam.MemoryStorage)
	}
	noNewUser := func(t *testing.T, m *iam.MemoryStorage) {
		_, err := m.GetUserByEmail(context.Background(), "tenant1", "new@example.com")
		require.Error(t, err)
	}
	newUser := func(t *testing.T, m *iam.MemoryStorage) {
		_, err := m.GetUserByEmail(context.Background(), "tenant1", "new@example.com")
		require.NoError(t, err)
	}
	verbs := []verb{
		{
			name: "CreateRole", perms: []string{"kv:get", "kv:put"},
			call:   func(h *IAMHandler, w http.ResponseWriter, r *http.Request) { h.CreateRole(w, r) },
			method: http.MethodPost, path: "/api/v1/tenants/tenant1/roles",
			body: `{"name":"writer","permissions":["kv:get","kv:put"]}`, params: tenantParams, created: http.StatusCreated,
			denied: func(t *testing.T, m *iam.MemoryStorage) {
				_, err := m.GetRoleByName(context.Background(), "tenant1", "writer")
				require.Error(t, err)
			},
			written: func(t *testing.T, m *iam.MemoryStorage) {
				_, err := m.GetRoleByName(context.Background(), "tenant1", "writer")
				require.NoError(t, err)
			},
		},
		{
			name: "UpdateRole", perms: []string{"kv:get", "users:delete"},
			call:   func(h *IAMHandler, w http.ResponseWriter, r *http.Request) { h.UpdateRole(w, r) },
			method: http.MethodPut, path: "/api/v1/tenants/tenant1/roles/role-kv",
			body: `{"permissions":["kv:get","users:delete"]}`, params: roleParams, created: http.StatusOK,
			denied: func(t *testing.T, m *iam.MemoryStorage) {
				role, err := m.GetRole(context.Background(), "tenant1", "role-kv")
				require.NoError(t, err)
				assert.Equal(t, []string{"kv:get"}, role.Permissions)
			},
			written: func(t *testing.T, m *iam.MemoryStorage) {
				role, err := m.GetRole(context.Background(), "tenant1", "role-kv")
				require.NoError(t, err)
				assert.Equal(t, []string{"kv:get", "users:delete"}, role.Permissions)
			},
		},
		{
			name: "AssignRole", perms: []string{"users:delete"},
			call:   func(h *IAMHandler, w http.ResponseWriter, r *http.Request) { h.AssignRole(w, r) },
			method: http.MethodPost, path: "/api/v1/tenants/tenant1/users/11/roles",
			body: `{"role_id":"role-deleter"}`, params: userParams, created: http.StatusNoContent,
			denied:  func(t *testing.T, m *iam.MemoryStorage) { assertUserRoles(t, m, []string{"role-kv"}) },
			written: func(t *testing.T, m *iam.MemoryStorage) { assertUserRoles(t, m, []string{"role-kv", "role-deleter"}) },
		},
		{
			name: "CreateUser", perms: []string{"users:delete"},
			call:   func(h *IAMHandler, w http.ResponseWriter, r *http.Request) { h.CreateUser(w, r) },
			method: http.MethodPost, path: "/api/v1/tenants/tenant1/users",
			body: `{"email":"new@example.com","username":"new","roles":["role-deleter"]}`, params: tenantParams, created: http.StatusCreated,
			denied: noNewUser, written: newUser,
		},
		{
			name: "UpdateUser", perms: []string{"users:delete"},
			call:   func(h *IAMHandler, w http.ResponseWriter, r *http.Request) { h.UpdateUser(w, r) },
			method: http.MethodPut, path: "/api/v1/tenants/tenant1/users/11",
			body: `{"roles":["role-deleter"]}`, params: userParams, created: http.StatusOK,
			denied:  func(t *testing.T, m *iam.MemoryStorage) { assertUserRoles(t, m, []string{"role-kv"}) },
			written: func(t *testing.T, m *iam.MemoryStorage) { assertUserRoles(t, m, []string{"role-deleter"}) },
		},
	}

	for _, v := range verbs {
		t.Run(v.name, func(t *testing.T) {
			t.Run("denied in the target tenant", func(t *testing.T) {
				server, memStorage, handler := setupCeiling(t)
				authz := newCeilingAuthorizer("tenants:create", "roles:assign")
				for _, p := range v.perms {
					authz.systemOnly[p] = true
				}
				server.SetBarrierScopeAuthorizer(authz)
				w := httptest.NewRecorder()

				v.call(handler, w, systemAdminCeilingRequest(t, v.method, v.path, v.body, v.params))

				assert.Equal(t, http.StatusForbidden, w.Code, "body: %s", w.Body.String())
				v.denied(t, memStorage)
				assertAllTenant1(t, authz.made())
				assertAllCallers(t, authz, admin.Subject, admin.TenantID)
			})

			t.Run("held in the target tenant", func(t *testing.T) {
				server, memStorage, handler := setupCeiling(t)
				authz := newCeilingAuthorizer(append([]string{"tenants:create", "roles:assign"}, v.perms...)...)
				server.SetBarrierScopeAuthorizer(authz)
				w := httptest.NewRecorder()

				v.call(handler, w, systemAdminCeilingRequest(t, v.method, v.path, v.body, v.params))

				require.Equal(t, v.created, w.Code, "body: %s", w.Body.String())
				v.written(t, memStorage)
				assertAllTenant1(t, authz.made())
				assertAllCallers(t, authz, admin.Subject, admin.TenantID)
			})
		})
	}
}
