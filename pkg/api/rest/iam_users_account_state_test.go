//go:build rest

package rest

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
)

// TestIAMHandler_UpdateUserAccountStateRequiresItsPermission pins that an
// update setting enabled or lifecycle needs the permission of the dedicated
// approve (users:enable) or reject (users:disable) route, not users:update
// alone: a delegated caller holding only users:update cannot activate a
// pending account or disable an active one through the update route.
func TestIAMHandler_UpdateUserAccountStateRequiresItsPermission(t *testing.T) {
	const email = "pending@example.com"

	setup := func(t *testing.T, lifecycle iam.Lifecycle) (*Server, *iam.MemoryStorage, *IAMHandler, uint64) {
		t.Helper()
		server, _, memStorage, handler, cleanup := setupIAMTestServer(t)
		t.Cleanup(cleanup)
		ctx := context.Background()
		_ = memStorage.CreateTenant(ctx, &iam.Tenant{ID: "tenant1", Name: "Tenant 1"})
		// User create refuses a user without a role, and naming one needs
		// roles:assign.
		require.NoError(t, memStorage.CreateRole(ctx, &iam.Role{ID: "role-auditor", TenantID: "tenant1", Name: "auditor"}))

		server.SetBarrierScopeAuthorizer(&grantSetAuthorizer{tenant: "tenant1", granted: map[string]bool{"users:create": true, "roles:assign": true}})
		w := httptest.NewRecorder()
		handler.CreateUser(w, roleAssignCreateRequest(`{"email": "`+email+`", "username": "pending", "roles": ["role-auditor"]}`))
		require.Equal(t, http.StatusCreated, w.Code, "body: %s", w.Body.String())
		stored, err := memStorage.GetUserByEmail(ctx, "tenant1", email)
		require.NoError(t, err)
		stored.Lifecycle = lifecycle
		require.NoError(t, memStorage.UpdateUser(ctx, stored))
		return server, memStorage, handler, stored.ID
	}
	lifecycleOf := func(t *testing.T, memStorage *iam.MemoryStorage) iam.Lifecycle {
		t.Helper()
		stored, err := memStorage.GetUserByEmail(context.Background(), "tenant1", email)
		require.NoError(t, err)
		return stored.Lifecycle
	}

	refused := []struct {
		name    string
		from    iam.Lifecycle
		body    string
		missing scopeDecision
	}{
		{"enabled true approves a pending account", iam.LifecyclePending, `{"enabled": true}`,
			scopeDecision{tenant: "tenant1", resource: "users", action: "enable"}},
		{"lifecycle active approves a pending account", iam.LifecyclePending, `{"lifecycle": "active"}`,
			scopeDecision{tenant: "tenant1", resource: "users", action: "enable"}},
		{"enabled false disables an active account", iam.LifecycleActive, `{"name": "Renamed", "enabled": false}`,
			scopeDecision{tenant: "tenant1", resource: "users", action: "disable"}},
		{"lifecycle disabled disables an active account", iam.LifecycleActive, `{"lifecycle": "disabled"}`,
			scopeDecision{tenant: "tenant1", resource: "users", action: "disable"}},
	}
	for _, tc := range refused {
		t.Run("users:update alone: "+tc.name+" is refused", func(t *testing.T) {
			server, memStorage, handler, userID := setup(t, tc.from)
			authz := &grantSetAuthorizer{tenant: "tenant1", granted: map[string]bool{"users:update": true}}
			server.SetBarrierScopeAuthorizer(authz)
			w := httptest.NewRecorder()

			handler.UpdateUser(w, roleAssignUserUpdateRequest(userID, tc.body))

			assert.Equal(t, http.StatusForbidden, w.Code, "body: %s", w.Body.String())
			assert.Equal(t, tc.from, lifecycleOf(t, memStorage), "a refused update leaves the account state as it was")
			stored, err := memStorage.GetUserByEmail(context.Background(), "tenant1", email)
			require.NoError(t, err)
			assert.NotEqual(t, "Renamed", stored.Name, "a refused update writes nothing")
			assert.Contains(t, authz.decisions(), tc.missing)
		})
	}

	t.Run("users:enable activates a pending account", func(t *testing.T) {
		server, memStorage, handler, userID := setup(t, iam.LifecyclePending)
		server.SetBarrierScopeAuthorizer(&grantSetAuthorizer{tenant: "tenant1",
			granted: map[string]bool{"users:update": true, "users:enable": true}})
		w := httptest.NewRecorder()

		handler.UpdateUser(w, roleAssignUserUpdateRequest(userID, `{"lifecycle": "active"}`))

		require.Equal(t, http.StatusOK, w.Code, "body: %s", w.Body.String())
		assert.Equal(t, iam.LifecycleActive, lifecycleOf(t, memStorage))
	})

	t.Run("users:disable disables an active account", func(t *testing.T) {
		server, memStorage, handler, userID := setup(t, iam.LifecycleActive)
		server.SetBarrierScopeAuthorizer(&grantSetAuthorizer{tenant: "tenant1",
			granted: map[string]bool{"users:update": true, "users:disable": true}})
		w := httptest.NewRecorder()

		handler.UpdateUser(w, roleAssignUserUpdateRequest(userID, `{"enabled": false}`))

		require.Equal(t, http.StatusOK, w.Code, "body: %s", w.Body.String())
		assert.NotEqual(t, iam.LifecycleActive, lifecycleOf(t, memStorage))
	})

	t.Run("an update setting no account state asks neither permission", func(t *testing.T) {
		server, _, handler, userID := setup(t, iam.LifecycleActive)
		authz := &grantSetAuthorizer{tenant: "tenant1", granted: map[string]bool{"users:update": true}}
		server.SetBarrierScopeAuthorizer(authz)
		w := httptest.NewRecorder()

		handler.UpdateUser(w, roleAssignUserUpdateRequest(userID, `{"name": "Renamed"}`))

		require.Equal(t, http.StatusOK, w.Code, "body: %s", w.Body.String())
		for _, d := range authz.decisions() {
			assert.False(t, d.resource == "users" && (d.action == "enable" || d.action == "disable"),
				"an update setting no account state must not ask %s:%s", d.resource, d.action)
		}
	})
}

func TestAccountStateActions(t *testing.T) {
	yes, no := true, false
	active, disabled, pending := iam.LifecycleActive, iam.LifecycleDisabled, iam.LifecyclePending
	cases := []struct {
		enabled   *bool
		lifecycle *iam.Lifecycle
		want      []string
	}{
		{nil, nil, nil},
		{&yes, nil, []string{"enable"}},
		{&no, nil, []string{"disable"}},
		{nil, &active, []string{"enable"}},
		{nil, &disabled, []string{"disable"}},
		{nil, &pending, []string{"disable"}},
		{&yes, &disabled, []string{"enable", "disable"}},
	}
	for _, tc := range cases {
		assert.Equal(t, tc.want, accountStateActions(tc.enabled, tc.lifecycle))
	}
}
