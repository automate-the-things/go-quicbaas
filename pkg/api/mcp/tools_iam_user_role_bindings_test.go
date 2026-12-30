//go:build mcp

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

package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/logger"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
	mcptransport "github.com/jeremyhahn/go-quicbaas/sdk/go/transport/mcp"
)

// roleBindingTestService is the IAM test wrapper plus the identity-store
// accessor the role-binding tools reach the store through.
type roleBindingTestService struct {
	*iamQuicBaaSWrapper
	store *iam.IdentityStore
}

func (s *roleBindingTestService) GetIdentityStore(context.Context) (*iam.IdentityStore, error) {
	return s.store, nil
}

const (
	rbToolList   = "quicbaas_iam_user_list_role_bindings"
	rbToolAdd    = "quicbaas_iam_user_add_role_binding"
	rbToolRemove = "quicbaas_iam_user_remove_role_binding"
)

func newRoleBindingToolFixture(t *testing.T) (*ToolRegistry, *iam.IdentityStore, context.Context, string) {
	t.Helper()
	mem := iam.NewMemoryStorage()
	store := iam.NewIdentityStore(iam.IdentityStoreOptions{UserStorage: mem, RoleStorage: mem})
	ctx := context.Background()
	for _, r := range []*iam.Role{
		{ID: "viewer", Name: "viewer", TenantID: "acme"},
		{ID: "editor", Name: "editor", TenantID: "acme"},
		{ID: "auditor", Name: "auditor", TenantID: "other"},
	} {
		require.NoError(t, mem.CreateRole(ctx, r))
	}
	user, err := store.CreateUser(ctx, "acme", iam.CreateUserOptions{
		Email:     "rb@example.com",
		Username:  "rbuser",
		Lifecycle: iam.LifecycleActive,
	})
	require.NoError(t, err)

	log, _ := logger.New(logger.LogConfig{Level: "error", Output: "stdout"})
	svc := &roleBindingTestService{
		iamQuicBaaSWrapper: &iamQuicBaaSWrapper{MockQuicBaaS: &MockQuicBaaS{}},
		store:              store,
	}
	reg := NewToolRegistry(svc, log)
	reg.SetRoleAssignmentAuthorizer(resolveTo(&rolesAssignAuthorizer{allow: true}))
	return reg, store, withCaller(tenantctx.WithTenant(ctx, "acme")), fmt.Sprintf("%d", user.ID)
}

func rbListJSON(t *testing.T, reg *ToolRegistry, ctx context.Context, userID string) string {
	t.Helper()
	out, err := reg.ExecuteTool(ctx, rbToolList, map[string]interface{}{"tenant_id": "acme", "user_id": userID})
	require.NoError(t, err)
	b, err := json.Marshal(out)
	require.NoError(t, err)
	return string(b)
}

func TestMCPRoleBinding_AddListRemove(t *testing.T) {
	reg, _, ctx, userID := newRoleBindingToolFixture(t)

	assert.JSONEq(t, `{"role_bindings":[]}`, rbListJSON(t, reg, ctx, userID))

	out, err := reg.ExecuteTool(ctx, rbToolAdd, map[string]interface{}{
		"tenant_id": "acme", "user_id": userID, "role_id": "viewer",
	})
	require.NoError(t, err)
	m, ok := out.(map[string]interface{})
	require.True(t, ok, "add reply is %T", out)
	assert.Equal(t, true, m["success"])
	assert.Equal(t, "acme", m["binding_tenant_id"])

	assert.JSONEq(t, `{"role_bindings":[{"roleID":"viewer","tenantID":"acme"}]}`, rbListJSON(t, reg, ctx, userID))

	_, err = reg.ExecuteTool(ctx, rbToolAdd, map[string]interface{}{
		"tenant_id": "acme", "user_id": userID, "role_id": "viewer", "binding_tenant_id": "acme",
	})
	require.Error(t, err)
	assert.True(t, errors.Is(err, iam.ErrRoleBindingAlreadyBound), "got %v", err)

	out, err = reg.ExecuteTool(ctx, rbToolRemove, map[string]interface{}{
		"tenant_id": "acme", "user_id": userID, "role_id": "viewer",
	})
	require.NoError(t, err)
	assert.Equal(t, true, out.(map[string]interface{})["success"])
	assert.JSONEq(t, `{"role_bindings":[]}`, rbListJSON(t, reg, ctx, userID))

	_, err = reg.ExecuteTool(ctx, rbToolRemove, map[string]interface{}{
		"tenant_id": "acme", "user_id": userID, "role_id": "viewer",
	})
	require.Error(t, err)
	assert.True(t, errors.Is(err, iam.ErrRoleBindingNotBound), "got %v", err)
}

// outageGrantAuthorizer is grantAuthorizer except that it cannot decide the
// permissions in fail: it answers them with an error that is not a denial.
type outageGrantAuthorizer struct {
	*grantAuthorizer
	fail map[string]bool
}

func (a *outageGrantAuthorizer) Authorize(ctx context.Context, identity *qrdbsdk.Identity, resource, action string) error {
	if a.fail[resource+":"+action] {
		return errors.New("stored-user lookup failed")
	}
	return a.grantAuthorizer.Authorize(ctx, identity, resource, action)
}

// Findings 1 and 8 (#2963 review): binding a role is bounded by the role
// ceiling like assigning it; a refusal is permission denied, an authorizer
// that cannot decide is unavailable, and neither writes a binding.
func TestMCPRoleBinding_AddBoundedByRoleCeiling(t *testing.T) {
	reg, store, ctx, userID := newRoleBindingToolFixture(t)
	_, err := store.CreateRole(context.Background(), "acme", iam.CreateRoleOptions{Name: "deleter", Permissions: []string{"users:delete"}})
	require.NoError(t, err)
	deleter, err := store.GetRoleByName(context.Background(), "acme", "deleter")
	require.NoError(t, err)
	add := map[string]interface{}{"tenant_id": "acme", "user_id": userID, "role_id": deleter.ID}

	authz := ceilingGrants("kv:get")
	reg.SetRoleAssignmentAuthorizer(resolveTo(authz))
	_, err = reg.ExecuteTool(ctx, rbToolAdd, add)
	var refused *iam.RoleCeilingError
	require.ErrorAs(t, err, &refused)
	var denied *RoleCeilingDeniedError
	require.ErrorAs(t, err, &denied)
	assert.Equal(t, mcptransport.MCPPermissionDenied, toolErrorCode(err))
	assert.NotContains(t, err.Error(), "delete", "the refusal must name no permission")
	assert.Contains(t, authz.asked, "users:delete", "the ceiling must be asked")
	assert.JSONEq(t, `{"role_bindings":[]}`, rbListJSON(t, reg, ctx, userID))

	reg.SetRoleAssignmentAuthorizer(resolveTo(&outageGrantAuthorizer{
		grantAuthorizer: ceilingGrants("users:delete"), fail: map[string]bool{"users:delete": true},
	}))
	_, err = reg.ExecuteTool(ctx, rbToolAdd, add)
	require.ErrorAs(t, err, &denied)
	assert.Equal(t, mcptransport.MCPServiceUnavailable, toolErrorCode(err))
	assert.JSONEq(t, `{"role_bindings":[]}`, rbListJSON(t, reg, ctx, userID))

	reg.SetRoleAssignmentAuthorizer(resolveTo(ceilingGrants("users:delete")))
	_, err = reg.ExecuteTool(ctx, rbToolAdd, add)
	require.NoError(t, err)
}

func TestMCPRoleBinding_AddUnknownRoleRefused(t *testing.T) {
	reg, _, ctx, userID := newRoleBindingToolFixture(t)
	_, err := reg.ExecuteTool(ctx, rbToolAdd, map[string]interface{}{
		"tenant_id": "acme", "user_id": userID, "role_id": "nosuchrole",
	})
	require.Error(t, err)
	assert.JSONEq(t, `{"role_bindings":[]}`, rbListJSON(t, reg, ctx, userID))
}

func TestMCPRoleBinding_CrossTenantRefused(t *testing.T) {
	reg, _, ctx, userID := newRoleBindingToolFixture(t)
	for _, tool := range []string{rbToolAdd, rbToolRemove, rbToolList} {
		_, err := reg.ExecuteTool(ctx, tool, map[string]interface{}{"tenant_id": "other", "user_id": userID, "role_id": "viewer"})
		require.Error(t, err, tool)
		var cross *tenantctx.CrossTenantError
		assert.True(t, errors.As(err, &cross), "%s: want *tenantctx.CrossTenantError, got %T: %v", tool, err, err)
	}
	assert.JSONEq(t, `{"role_bindings":[]}`, rbListJSON(t, reg, ctx, userID))
}

// TestMCPRoleBinding_BindingTenantPassedThrough proves the tool passes the
// binding tenant to the store as asked: whether the user may hold a binding
// in another tenant is go-qrdb's rule, so a stored cross-tenant binding can
// be listed and removed.
func TestMCPRoleBinding_CrossTenantBindingRefused(t *testing.T) {
	reg, _, ctx, userID := newRoleBindingToolFixture(t)
	// A caller holding roles:assign in acme cannot bind into another tenant,
	// whether or not the role exists there.
	for _, role := range []string{"auditor", "no-such-role"} {
		args := map[string]interface{}{"tenant_id": "acme", "user_id": userID, "role_id": role, "binding_tenant_id": "other"}
		_, err := reg.ExecuteTool(ctx, rbToolAdd, args)
		assert.ErrorIs(t, err, iam.ErrRoleBindingCrossTenant, "add %s", role)
		_, err = reg.ExecuteTool(ctx, rbToolRemove, args)
		assert.ErrorIs(t, err, iam.ErrRoleBindingCrossTenant, "remove %s", role)
	}
	assert.JSONEq(t, `{"role_bindings":[]}`, rbListJSON(t, reg, ctx, userID))
}

// TestMCPRoleBinding_WritesRecheckStoredGrant proves add and remove recheck
// the caller's stored roles:assign / roles:unassign grant in the user's
// tenant before the write: a token that still carries a revoked grant is
// refused and the bindings stay as stored.
func TestMCPRoleBinding_WritesRecheckStoredGrant(t *testing.T) {
	reg, _, ctx, userID := newRoleBindingToolFixture(t)
	_, err := reg.ExecuteTool(ctx, rbToolAdd, map[string]interface{}{"tenant_id": "acme", "user_id": userID, "role_id": "viewer"})
	require.NoError(t, err)

	revoked := &rolesAssignAuthorizer{}
	reg.SetRoleAssignmentAuthorizer(resolveTo(revoked))
	for _, tc := range []struct{ tool, role, perm string }{
		{rbToolAdd, "editor", "roles:assign"},
		{rbToolRemove, "viewer", "roles:unassign"},
	} {
		revoked.asked = nil
		_, err := reg.ExecuteTool(ctx, tc.tool, map[string]interface{}{"tenant_id": "acme", "user_id": userID, "role_id": tc.role})
		var denied *RoleAssignmentDeniedError
		require.ErrorAs(t, err, &denied, tc.tool)
		assert.Equal(t, []string{tc.perm}, revoked.asked)
		assert.Equal(t, "acme", revoked.tenant)
	}
	assert.JSONEq(t, `{"role_bindings":[{"roleID":"viewer","tenantID":"acme"}]}`, rbListJSON(t, reg, ctx, userID))
}

func TestMCPRoleBinding_NonNumericUserIDRefused(t *testing.T) {
	reg, _, ctx, _ := newRoleBindingToolFixture(t)
	for _, tool := range []string{rbToolList, rbToolAdd, rbToolRemove} {
		_, err := reg.ExecuteTool(ctx, tool, map[string]interface{}{
			"tenant_id": "acme", "user_id": "bob", "role_id": "viewer",
		})
		require.Error(t, err, tool)
		var uerr *UserIDArgError
		assert.True(t, errors.As(err, &uerr), "%s: want *UserIDArgError, got %T: %v", tool, err, err)
	}
}

func TestMCPRoleBinding_ServiceWithoutIdentityStoreRefused(t *testing.T) {
	reg := newIAMTestRegistry(&mockIAMService{})
	reg.SetRoleAssignmentAuthorizer(resolveTo(&rolesAssignAuthorizer{allow: true}))
	ctx := withCaller(tenantctx.WithTenant(context.Background(), "acme"))
	for _, tool := range []string{rbToolList, rbToolAdd, rbToolRemove} {
		_, err := reg.ExecuteTool(ctx, tool, map[string]interface{}{
			"tenant_id": "acme", "user_id": "30001", "role_id": "viewer",
		})
		require.Error(t, err, tool)
		var unavail *IdentityStoreUnavailableError
		assert.True(t, errors.As(err, &unavail), "%s: got %T: %v", tool, err, err)
	}
}

func TestMCPRoleBinding_ToolsRegisteredWithGrants(t *testing.T) {
	reg, _, _, _ := newRoleBindingToolFixture(t)
	names := map[string]bool{}
	for _, def := range reg.ListTools() {
		names[def.Name] = true
	}
	for tool, want := range map[string][2]string{
		rbToolList:   {"users", "read"},
		rbToolAdd:    {"roles", "assign"},
		rbToolRemove: {"roles", "unassign"},
	} {
		assert.True(t, names[tool], "%s not registered", tool)
		res, act, ok := getToolQRDBPermission(tool)
		require.True(t, ok, "%s has no grant", tool)
		assert.Equal(t, want, [2]string{res, act}, tool)
		_, scoped := iamTenantScopedTools[tool]
		assert.True(t, scoped, "%s is not tenant-scoped", tool)
	}
}
