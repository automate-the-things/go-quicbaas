//go:build rest

package rest

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
)

// roleAssignDecision is one decision the node authorizer was asked to make.
type roleAssignDecision struct {
	resource string
	action   string
	tenant   string
}

// roleAssignAuthorizer records every decision with the tenant bound to its
// context, and denies roles:assign unless grantRolesAssign is set. Any other
// permission is allowed.
type roleAssignAuthorizer struct {
	mu               sync.Mutex
	grantRolesAssign bool
	decisions        []roleAssignDecision
}

func (a *roleAssignAuthorizer) Authorize(ctx context.Context, _ *qrdbsdk.Identity, resource, action string) error {
	tenant, _ := qrdbsdk.TenantFromContext(ctx)
	a.mu.Lock()
	a.decisions = append(a.decisions, roleAssignDecision{resource: resource, action: action, tenant: tenant})
	a.mu.Unlock()
	if resource == "roles" && action == "assign" && !a.grantRolesAssign {
		return errors.New("roles:assign denied")
	}
	return nil
}

func (a *roleAssignAuthorizer) made() []roleAssignDecision {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]roleAssignDecision(nil), a.decisions...)
}

// roleAssignCreateRequest builds a tenant1 user create carrying body, made by
// an authenticated tenant1 caller.
func roleAssignCreateRequest(body string) *http.Request {
	req := httptest.NewRequest(http.MethodPost, "/api/v1/tenants/tenant1/users", bytes.NewReader([]byte(body)))
	req.Header.Set("Content-Type", "application/json")
	req = req.WithContext(qrdbsdk.WithIdentity(req.Context(),
		&qrdbsdk.Identity{Subject: "creator", TenantID: "tenant1"}))
	return withChiParams(req, map[string]string{"tenant_id": "tenant1"})
}

// TestIAMHandler_CreateUserWithRolesRequiresRolesAssign pins go-qrdb's native
// create rule (AuthorizeRoleAssignmentWriteOnCreate) on REST: a create that
// names roles also needs roles:assign in the tenant the user is created in,
// and a create with no roles asks for nothing more.
// withRoleAssignCaller gives a role-carrying create the production
// precondition of an authorized caller: server's node authorizer grants
// roles:assign, and req carries an authenticated tenant1 identity.
func withRoleAssignCaller(server *Server, req *http.Request) *http.Request {
	return withRoleAssignCallerIn(server, req, "tenant1")
}

// withRoleAssignCallerIn is withRoleAssignCaller for a caller in tenantID.
func withRoleAssignCallerIn(server *Server, req *http.Request, tenantID string) *http.Request {
	server.SetBarrierScopeAuthorizer(&roleAssignAuthorizer{grantRolesAssign: true})
	return req.WithContext(qrdbsdk.WithIdentity(req.Context(),
		&qrdbsdk.Identity{Subject: "creator", TenantID: tenantID}))
}

func TestIAMHandler_CreateUserWithRolesRequiresRolesAssign(t *testing.T) {
	const withRoles = `{"email": "assign@example.com", "username": "assign", "roles": ["role-auditor"]}`

	setup := func(t *testing.T) (*Server, *iam.MemoryStorage, *IAMHandler) {
		t.Helper()
		server, _, memStorage, handler, cleanup := setupIAMTestServer(t)
		t.Cleanup(cleanup)
		ctx := context.Background()
		_ = memStorage.CreateTenant(ctx, &iam.Tenant{ID: "tenant1", Name: "Tenant 1"})
		require.NoError(t, memStorage.CreateRole(ctx, &iam.Role{ID: "role-auditor", TenantID: "tenant1", Name: "auditor"}))
		return server, memStorage, handler
	}

	t.Run("roles:assign denied", func(t *testing.T) {
		server, memStorage, handler := setup(t)
		authz := &roleAssignAuthorizer{}
		server.SetBarrierScopeAuthorizer(authz)
		w := httptest.NewRecorder()

		handler.CreateUser(w, roleAssignCreateRequest(withRoles))

		assert.Equal(t, http.StatusForbidden, w.Code, "body: %s", w.Body.String())
		_, err := memStorage.GetUserByEmail(context.Background(), "tenant1", "assign@example.com")
		require.Error(t, err, "no user may be stored without roles:assign")
		assert.Contains(t, authz.made(), roleAssignDecision{resource: "roles", action: "assign", tenant: "tenant1"})
	})

	t.Run("roles:assign granted", func(t *testing.T) {
		server, memStorage, handler := setup(t)
		authz := &roleAssignAuthorizer{grantRolesAssign: true}
		server.SetBarrierScopeAuthorizer(authz)
		w := httptest.NewRecorder()

		handler.CreateUser(w, roleAssignCreateRequest(withRoles))

		require.Equal(t, http.StatusCreated, w.Code, "body: %s", w.Body.String())
		stored, err := memStorage.GetUserByEmail(context.Background(), "tenant1", "assign@example.com")
		require.NoError(t, err)
		assert.Equal(t, []string{"role-auditor"}, stored.Roles)
		assert.Contains(t, authz.made(), roleAssignDecision{resource: "roles", action: "assign", tenant: "tenant1"})
	})

	t.Run("no authorizer wired", func(t *testing.T) {
		_, memStorage, handler := setup(t)
		w := httptest.NewRecorder()

		handler.CreateUser(w, roleAssignCreateRequest(withRoles))

		assert.Equal(t, http.StatusServiceUnavailable, w.Code, "body: %s", w.Body.String())
		_, err := memStorage.GetUserByEmail(context.Background(), "tenant1", "assign@example.com")
		require.Error(t, err, "no user may be stored when roles:assign cannot be decided")
	})

	t.Run("no roles named", func(t *testing.T) {
		server, memStorage, handler := setup(t)
		authz := &roleAssignAuthorizer{}
		server.SetBarrierScopeAuthorizer(authz)
		w := httptest.NewRecorder()

		handler.CreateUser(w, roleAssignCreateRequest(`{"email": "plain@example.com", "username": "plain"}`))

		// A role is mandatory, so the create is refused before roles:assign.
		require.Equal(t, http.StatusBadRequest, w.Code, "body: %s", w.Body.String())
		_, err := memStorage.GetUserByEmail(context.Background(), "tenant1", "plain@example.com")
		require.Error(t, err, "a create naming no roles must write no user")
		for _, d := range authz.made() {
			assert.False(t, d.resource == "roles" && d.action == "assign",
				"a create naming no roles must not ask roles:assign")
		}
	})
}

// roleAssignUpdateRequest builds a tenant1 update of user 11 carrying body,
// made by a tenant1 identity.
func roleAssignUpdateRequest(body string) *http.Request {
	req := httptest.NewRequest(http.MethodPut, "/api/v1/tenants/tenant1/users/11", bytes.NewReader([]byte(body)))
	req.Header.Set("Content-Type", "application/json")
	req = req.WithContext(qrdbsdk.WithIdentity(req.Context(),
		&qrdbsdk.Identity{Subject: "updater", TenantID: "tenant1"}))
	return withChiParams(req, map[string]string{"tenant_id": "tenant1", "user_id": "11"})
}

func TestIAMHandler_UpdateUserRolesRequiresRolesAssign(t *testing.T) {
	const withRoles = `{"roles":["role-auditor"]}`

	setup := func(t *testing.T, roles []string) (*Server, *iam.MemoryStorage, *IAMHandler) {
		t.Helper()
		server, _, memStorage, handler, cleanup := setupIAMTestServer(t)
		t.Cleanup(cleanup)
		ctx := context.Background()
		_ = memStorage.CreateTenant(ctx, &iam.Tenant{ID: "tenant1", Name: "Tenant 1"})
		require.NoError(t, memStorage.CreateRole(ctx, &iam.Role{ID: "role-auditor", TenantID: "tenant1", Name: "auditor"}))
		require.NoError(t, memStorage.CreateUser(ctx, &iam.User{
			ID: 11, TenantID: "tenant1", Email: "user1@example.com",
			Username: "user1", Name: "User 1", Lifecycle: iam.LifecycleActive, Roles: roles,
		}))
		return server, memStorage, handler
	}
	storedRoles := func(t *testing.T, memStorage *iam.MemoryStorage) []string {
		t.Helper()
		u, err := memStorage.GetUser(context.Background(), "tenant1", 11)
		require.NoError(t, err)
		return u.Roles
	}
	rolesAssign := roleAssignDecision{resource: "roles", action: "assign", tenant: "tenant1"}

	t.Run("roles:assign denied", func(t *testing.T) {
		server, memStorage, handler := setup(t, nil)
		authz := &roleAssignAuthorizer{}
		server.SetBarrierScopeAuthorizer(authz)
		w := httptest.NewRecorder()

		handler.UpdateUser(w, roleAssignUpdateRequest(withRoles))

		assert.Equal(t, http.StatusForbidden, w.Code, "body: %s", w.Body.String())
		assert.Empty(t, storedRoles(t, memStorage), "no role may be set without roles:assign")
		assert.Contains(t, authz.made(), rolesAssign)
	})

	t.Run("roles cleared, roles:assign denied", func(t *testing.T) {
		server, memStorage, handler := setup(t, []string{"role-auditor"})
		authz := &roleAssignAuthorizer{}
		server.SetBarrierScopeAuthorizer(authz)
		w := httptest.NewRecorder()

		handler.UpdateUser(w, roleAssignUpdateRequest(`{"roles":[]}`))

		assert.Equal(t, http.StatusForbidden, w.Code, "body: %s", w.Body.String())
		assert.Equal(t, []string{"role-auditor"}, storedRoles(t, memStorage),
			"clearing roles is a roles change and needs roles:assign")
		assert.Contains(t, authz.made(), rolesAssign)
	})

	t.Run("roles:assign granted", func(t *testing.T) {
		server, memStorage, handler := setup(t, nil)
		authz := &roleAssignAuthorizer{grantRolesAssign: true}
		server.SetBarrierScopeAuthorizer(authz)
		w := httptest.NewRecorder()

		handler.UpdateUser(w, roleAssignUpdateRequest(withRoles))

		require.Equal(t, http.StatusOK, w.Code, "body: %s", w.Body.String())
		assert.Equal(t, []string{"role-auditor"}, storedRoles(t, memStorage))
		assert.Contains(t, authz.made(), rolesAssign)
	})

	t.Run("no authorizer wired", func(t *testing.T) {
		_, memStorage, handler := setup(t, nil)
		w := httptest.NewRecorder()

		handler.UpdateUser(w, roleAssignUpdateRequest(withRoles))

		assert.Equal(t, http.StatusServiceUnavailable, w.Code, "body: %s", w.Body.String())
		assert.Empty(t, storedRoles(t, memStorage), "no role may be set when roles:assign cannot be decided")
	})

	t.Run("no roles named", func(t *testing.T) {
		server, memStorage, handler := setup(t, nil)
		authz := &roleAssignAuthorizer{}
		server.SetBarrierScopeAuthorizer(authz)
		w := httptest.NewRecorder()

		handler.UpdateUser(w, roleAssignUpdateRequest(`{"name":"Renamed"}`))

		require.Equal(t, http.StatusOK, w.Code, "body: %s", w.Body.String())
		u, err := memStorage.GetUser(context.Background(), "tenant1", 11)
		require.NoError(t, err)
		assert.Equal(t, "Renamed", u.Name)
		for _, d := range authz.made() {
			assert.False(t, d.resource == "roles" && d.action == "assign",
				"an update naming no roles must not ask roles:assign")
		}
	})
}

// roleAssignUserUpdateRequest builds a tenant1 user update of userID carrying
// body, made by an authenticated tenant1 caller.
func roleAssignUserUpdateRequest(userID uint64, body string) *http.Request {
	id := strconv.FormatUint(userID, 10)
	req := httptest.NewRequest(http.MethodPut, "/api/v1/tenants/tenant1/users/"+id, bytes.NewReader([]byte(body)))
	req.Header.Set("Content-Type", "application/json")
	req = req.WithContext(qrdbsdk.WithIdentity(req.Context(),
		&qrdbsdk.Identity{Subject: "updater", TenantID: "tenant1"}))
	return withChiParams(req, map[string]string{"tenant_id": "tenant1", "user_id": id})
}

// TestIAMHandler_UpdateUserWithRolesRequiresRolesAssign holds a user update to
// the create rule: an update that names roles also needs roles:assign in the
// user's tenant, so users:update alone cannot grant a role, the caller's own
// included. An update that names no roles asks for nothing more.
func TestIAMHandler_UpdateUserWithRolesRequiresRolesAssign(t *testing.T) {
	const email = "member@example.com"

	setup := func(t *testing.T) (*Server, *iam.MemoryStorage, *IAMHandler, uint64) {
		t.Helper()
		server, _, memStorage, handler, cleanup := setupIAMTestServer(t)
		t.Cleanup(cleanup)
		ctx := context.Background()
		_ = memStorage.CreateTenant(ctx, &iam.Tenant{ID: "tenant1", Name: "Tenant 1"})
		require.NoError(t, memStorage.CreateRole(ctx, &iam.Role{ID: "role-auditor", TenantID: "tenant1", Name: "auditor"}))
		require.NoError(t, memStorage.CreateRole(ctx, &iam.Role{ID: "role-admin", TenantID: "tenant1", Name: "admin"}))

		server.SetBarrierScopeAuthorizer(&roleAssignAuthorizer{grantRolesAssign: true})
		w := httptest.NewRecorder()
		handler.CreateUser(w, roleAssignCreateRequest(
			`{"email": "`+email+`", "username": "member", "roles": ["role-auditor"]}`))
		require.Equal(t, http.StatusCreated, w.Code, "body: %s", w.Body.String())
		stored, err := memStorage.GetUserByEmail(ctx, "tenant1", email)
		require.NoError(t, err)
		require.Equal(t, []string{"role-auditor"}, stored.Roles)
		return server, memStorage, handler, stored.ID
	}

	t.Run("users:update without roles:assign naming roles is refused", func(t *testing.T) {
		server, memStorage, handler, userID := setup(t)
		authz := &roleAssignAuthorizer{}
		server.SetBarrierScopeAuthorizer(authz)
		w := httptest.NewRecorder()

		handler.UpdateUser(w, roleAssignUserUpdateRequest(userID, `{"name": "Escalated", "roles": ["role-admin"]}`))

		assert.Equal(t, http.StatusForbidden, w.Code, "body: %s", w.Body.String())
		stored, err := memStorage.GetUserByEmail(context.Background(), "tenant1", email)
		require.NoError(t, err)
		assert.Equal(t, []string{"role-auditor"}, stored.Roles, "a refused update leaves the roles as they were")
		assert.NotEqual(t, "Escalated", stored.Name, "a refused update writes nothing")
		assert.Contains(t, authz.made(), roleAssignDecision{resource: "roles", action: "assign", tenant: "tenant1"})
	})

	t.Run("users:update without roles:assign naming no roles succeeds", func(t *testing.T) {
		server, memStorage, handler, userID := setup(t)
		authz := &roleAssignAuthorizer{}
		server.SetBarrierScopeAuthorizer(authz)
		w := httptest.NewRecorder()

		handler.UpdateUser(w, roleAssignUserUpdateRequest(userID, `{"name": "Renamed"}`))

		require.Equal(t, http.StatusOK, w.Code, "body: %s", w.Body.String())
		stored, err := memStorage.GetUserByEmail(context.Background(), "tenant1", email)
		require.NoError(t, err)
		assert.Equal(t, "Renamed", stored.Name)
		assert.Equal(t, []string{"role-auditor"}, stored.Roles)
		for _, d := range authz.made() {
			assert.False(t, d.resource == "roles" && d.action == "assign",
				"an update naming no roles must not ask roles:assign")
		}
	})

	t.Run("users:update and roles:assign naming roles succeeds", func(t *testing.T) {
		server, memStorage, handler, userID := setup(t)
		authz := &roleAssignAuthorizer{grantRolesAssign: true}
		server.SetBarrierScopeAuthorizer(authz)
		w := httptest.NewRecorder()

		handler.UpdateUser(w, roleAssignUserUpdateRequest(userID, `{"roles": ["role-admin"]}`))

		require.Equal(t, http.StatusOK, w.Code, "body: %s", w.Body.String())
		stored, err := memStorage.GetUserByEmail(context.Background(), "tenant1", email)
		require.NoError(t, err)
		assert.Equal(t, []string{"role-admin"}, stored.Roles)
		assert.Contains(t, authz.made(), roleAssignDecision{resource: "roles", action: "assign", tenant: "tenant1"})
	})
}

// TestIAMRoleAssignment_StoredCallerRecheckDenies pins that assign and revoke
// recheck the caller's stored grants: a denial at the handler answers 403 and
// leaves the stored roles unchanged, whatever the route permission allowed.
func TestIAMRoleAssignment_StoredCallerRecheckDenies(t *testing.T) {
	setup := func(t *testing.T) (*iam.MemoryStorage, *IAMHandler, *scopeAuthorizerStub) {
		t.Helper()
		server, _, memStorage, handler, cleanup := setupIAMTestServer(t)
		t.Cleanup(cleanup)
		ctx := context.Background()
		_ = memStorage.CreateTenant(ctx, &iam.Tenant{ID: "tenant1", Name: "Tenant 1"})
		require.NoError(t, memStorage.CreateRole(ctx, &iam.Role{ID: "admin", TenantID: "tenant1", Name: "Admin"}))
		require.NoError(t, memStorage.CreateRole(ctx, &iam.Role{ID: "viewer", TenantID: "tenant1", Name: "Viewer"}))
		require.NoError(t, memStorage.CreateUser(ctx, &iam.User{ID: 11, TenantID: "tenant1", Email: "user1@example.com", Name: "User 1", Roles: []string{"viewer"}}))
		authz := &scopeAuthorizerStub{err: &ForbiddenError{Reason: "role grant revoked"}}
		server.SetBarrierScopeAuthorizer(authz)
		return memStorage, handler, authz
	}
	withCaller := func(req *http.Request) *http.Request {
		return req.WithContext(qrdbsdk.WithIdentity(req.Context(),
			&qrdbsdk.Identity{Subject: "creator", TenantID: "tenant1"}))
	}
	storedRoles := func(t *testing.T, memStorage *iam.MemoryStorage) []string {
		t.Helper()
		u, err := memStorage.GetUser(context.Background(), "tenant1", 11)
		require.NoError(t, err)
		return u.Roles
	}

	t.Run("assign", func(t *testing.T) {
		memStorage, handler, _ := setup(t)
		req := httptest.NewRequest(http.MethodPost, "/api/v1/tenants/tenant1/users/11/roles", bytes.NewReader([]byte(`{"role_id": "admin"}`)))
		req.Header.Set("Content-Type", "application/json")
		req = withCaller(withChiParams(req, map[string]string{"tenant_id": "tenant1", "user_id": "11"}))
		w := httptest.NewRecorder()

		handler.AssignRole(w, req)

		assert.Equal(t, http.StatusForbidden, w.Code, "body: %s", w.Body.String())
		assert.Equal(t, []string{"viewer"}, storedRoles(t, memStorage))
	})

	t.Run("revoke", func(t *testing.T) {
		memStorage, handler, _ := setup(t)
		req := httptest.NewRequest(http.MethodDelete, "/api/v1/tenants/tenant1/users/11/roles/viewer", nil)
		req = withCaller(withChiParams(req, map[string]string{"tenant_id": "tenant1", "user_id": "11", "role": "viewer"}))
		w := httptest.NewRecorder()

		handler.RevokeRole(w, req)

		assert.Equal(t, http.StatusForbidden, w.Code, "body: %s", w.Body.String())
		assert.Equal(t, []string{"viewer"}, storedRoles(t, memStorage))
	})
}
