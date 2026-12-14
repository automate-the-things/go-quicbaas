//go:build rest

package rest

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
)

// roleAssignUpdateRequest builds a tenant1 update of user 21 carrying body,
// made by an authenticated tenant1 caller.
func roleAssignUpdateRequest(body string) *http.Request {
	req := httptest.NewRequest(http.MethodPut, "/api/v1/tenants/tenant1/users/21", bytes.NewReader([]byte(body)))
	req.Header.Set("Content-Type", "application/json")
	req = req.WithContext(qrdbsdk.WithIdentity(req.Context(),
		&qrdbsdk.Identity{Subject: "updater", TenantID: "tenant1"}))
	return withChiParams(req, map[string]string{"tenant_id": "tenant1", "user_id": "21"})
}

// TestIAMHandler_UpdateUserRolesRequiresRolesAssign pins #2745 on REST: an
// update that changes a user's roles needs roles:assign in the user's tenant,
// as a create that names roles does, so users:update alone cannot grant a
// role. An update that leaves roles alone asks for nothing more.
func TestIAMHandler_UpdateUserRolesRequiresRolesAssign(t *testing.T) {
	setup := func(t *testing.T) (*Server, *iam.MemoryStorage, *IAMHandler) {
		t.Helper()
		server, _, memStorage, handler, cleanup := setupIAMTestServer(t)
		t.Cleanup(cleanup)
		ctx := context.Background()
		require.NoError(t, memStorage.CreateTenant(ctx, &iam.Tenant{ID: "tenant1", Name: "Tenant 1"}))
		require.NoError(t, memStorage.CreateRole(ctx, &iam.Role{ID: "role-admin", TenantID: "tenant1", Name: "admin"}))
		require.NoError(t, memStorage.CreateUser(ctx, &iam.User{
			ID: 21, TenantID: "tenant1", Email: "u21@example.com",
			Username: "u21", Name: "User 21", Lifecycle: iam.LifecycleActive,
		}))
		return server, memStorage, handler
	}
	storedRoles := func(t *testing.T, memStorage *iam.MemoryStorage) []string {
		t.Helper()
		stored, err := memStorage.GetUser(context.Background(), "tenant1", 21)
		require.NoError(t, err)
		return stored.Roles
	}

	t.Run("roles:assign denied", func(t *testing.T) {
		server, memStorage, handler := setup(t)
		authz := &roleAssignAuthorizer{}
		server.SetBarrierScopeAuthorizer(authz)
		w := httptest.NewRecorder()

		handler.UpdateUser(w, roleAssignUpdateRequest(`{"roles": ["role-admin"]}`))

		assert.Equal(t, http.StatusForbidden, w.Code, "body: %s", w.Body.String())
		assert.Empty(t, storedRoles(t, memStorage), "no role may be granted without roles:assign")
		assert.Contains(t, authz.made(), roleAssignDecision{resource: "roles", action: "assign", tenant: "tenant1"})
	})

	t.Run("roles:assign denied for an empty roles list", func(t *testing.T) {
		server, _, handler := setup(t)
		server.SetBarrierScopeAuthorizer(&roleAssignAuthorizer{})
		w := httptest.NewRecorder()

		handler.UpdateUser(w, roleAssignUpdateRequest(`{"roles": []}`))

		assert.Equal(t, http.StatusForbidden, w.Code, "clearing roles is a roles change: %s", w.Body.String())
	})

	t.Run("no authorizer wired", func(t *testing.T) {
		_, memStorage, handler := setup(t)
		w := httptest.NewRecorder()

		handler.UpdateUser(w, roleAssignUpdateRequest(`{"roles": ["role-admin"]}`))

		assert.Equal(t, http.StatusServiceUnavailable, w.Code, "body: %s", w.Body.String())
		assert.Empty(t, storedRoles(t, memStorage), "no role may be granted when roles:assign cannot be decided")
	})

	t.Run("roles:assign granted", func(t *testing.T) {
		server, memStorage, handler := setup(t)
		authz := &roleAssignAuthorizer{grantRolesAssign: true}
		server.SetBarrierScopeAuthorizer(authz)
		w := httptest.NewRecorder()

		handler.UpdateUser(w, roleAssignUpdateRequest(`{"roles": ["role-admin"]}`))

		require.Equal(t, http.StatusOK, w.Code, "body: %s", w.Body.String())
		assert.Equal(t, []string{"role-admin"}, storedRoles(t, memStorage))
	})

	t.Run("no roles named", func(t *testing.T) {
		server, memStorage, handler := setup(t)
		authz := &roleAssignAuthorizer{}
		server.SetBarrierScopeAuthorizer(authz)
		w := httptest.NewRecorder()

		handler.UpdateUser(w, roleAssignUpdateRequest(`{"name": "Renamed"}`))

		require.Equal(t, http.StatusOK, w.Code, "body: %s", w.Body.String())
		stored, err := memStorage.GetUser(context.Background(), "tenant1", 21)
		require.NoError(t, err)
		assert.Equal(t, "Renamed", stored.Name)
		for _, d := range authz.made() {
			assert.False(t, d.resource == "roles" && d.action == "assign",
				"an update naming no roles must not ask roles:assign")
		}
	})
}
