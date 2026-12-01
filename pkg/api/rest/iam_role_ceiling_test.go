//go:build rest

package rest

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
)

// ceilingAuthorizer grants exactly the "resource:action" strings in held, plus
// roles:assign (the route permission a create naming roles asks), and records
// every decision with the tenant it was bound to.
type ceilingAuthorizer struct {
	mu        sync.Mutex
	held      map[string]bool
	decisions []roleAssignDecision
}

func newCeilingAuthorizer(held ...string) *ceilingAuthorizer {
	a := &ceilingAuthorizer{held: map[string]bool{"roles:assign": true}}
	for _, h := range held {
		a.held[h] = true
	}
	return a
}

func (a *ceilingAuthorizer) Authorize(ctx context.Context, _ *qrdbsdk.Identity, resource, action string) error {
	tenant, _ := qrdbsdk.TenantFromContext(ctx)
	a.mu.Lock()
	defer a.mu.Unlock()
	a.decisions = append(a.decisions, roleAssignDecision{resource: resource, action: action, tenant: tenant})
	if a.held[resource+":"+action] {
		return nil
	}
	return errors.New("denied")
}

func (a *ceilingAuthorizer) made() []roleAssignDecision {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]roleAssignDecision(nil), a.decisions...)
}

// ceilingDecisions returns every decision other than the roles:assign route gate.
func (a *ceilingAuthorizer) ceilingDecisions() []roleAssignDecision {
	var out []roleAssignDecision
	for _, d := range a.made() {
		if d.resource == "roles" && d.action == "assign" {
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
