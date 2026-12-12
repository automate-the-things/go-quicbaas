// Copyright (c) 2025 Jeremy Hahn
// Copyright (c) 2025 Automate The Things, LLC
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

package embedded

import (
	"context"
	"errors"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
	iamsdk "github.com/jeremyhahn/go-quicbaas/sdk/go/client/iam"
)

// roleBindingTestRequest carries the fields the role-binding handlers read,
// so a handler can be driven directly with values the SDK client refuses.
type roleBindingTestRequest struct {
	TenantID        string
	UserID          string
	RoleID          string
	BindingTenantID string
}

func newRoleBindingClient(t *testing.T) (iamsdk.UserRoleBindingClient, *iam.IdentityStore, service.QuicBaaS) {
	t.Helper()
	svc, store := newIAMTestService()
	tr, err := New(svc)
	require.NoError(t, err)
	return iamsdk.NewUserRoleBindingClient(tr), store, svc
}

func TestEmbeddedIAMUserRoleBinding_VerbsRegistered(t *testing.T) {
	for _, method := range []string{"ListRoleBindings", "AddRoleBinding", "RemoveRoleBinding"} {
		_, ok := iamUnaryHandlers["quicbaas.IAM.User/"+method]
		assert.True(t, ok, "quicbaas.IAM.User/%s must be routed", method)
	}
}

func TestEmbeddedIAMUserRoleBinding_AddListRemove(t *testing.T) {
	client, store, _ := newRoleBindingClient(t)
	ctx := context.Background()
	userID := createTestUser(t, store, iam.LifecycleActive)
	id, err := strconv.ParseUint(userID, 10, 64)
	require.NoError(t, err)
	role, err := store.CreateRole(ctx, "t-1", iam.CreateRoleOptions{Name: "auditor"})
	require.NoError(t, err)
	rolesBefore, err := store.GetUserRoles(ctx, "t-1", id)
	require.NoError(t, err)

	bindings, err := client.List(ctx, "t-1", userID)
	require.NoError(t, err)
	assert.Empty(t, bindings)

	require.NoError(t, client.Add(ctx, "t-1", userID, iamsdk.RoleBinding{RoleID: role.ID}))
	bindings, err = client.List(ctx, "t-1", userID)
	require.NoError(t, err)
	require.Len(t, bindings, 1)
	assert.Equal(t, role.ID, bindings[0].RoleID)
	assert.Equal(t, "t-1", bindings[0].TenantID)

	err = client.Add(ctx, "t-1", userID, iamsdk.RoleBinding{RoleID: role.ID, TenantID: "t-1"})
	assert.True(t, errors.Is(err, iam.ErrRoleBindingAlreadyBound), "a duplicate binding must be refused, got %v", err)

	rolesMid, err := store.GetUserRoles(ctx, "t-1", id)
	require.NoError(t, err)
	assert.Equal(t, rolesBefore, rolesMid, "adding a binding must not change the user's roles")

	require.NoError(t, client.Remove(ctx, "t-1", userID, iamsdk.RoleBinding{RoleID: role.ID}))
	bindings, err = client.List(ctx, "t-1", userID)
	require.NoError(t, err)
	assert.NotNil(t, bindings)
	assert.Empty(t, bindings)

	err = client.Remove(ctx, "t-1", userID, iamsdk.RoleBinding{RoleID: role.ID})
	assert.True(t, errors.Is(err, iam.ErrRoleBindingNotBound), "removing an absent binding must be refused, got %v", err)

	rolesAfter, err := store.GetUserRoles(ctx, "t-1", id)
	require.NoError(t, err)
	assert.Equal(t, rolesBefore, rolesAfter, "removing a binding must not change the user's roles")
}

func TestEmbeddedIAMUserRoleBinding_ListReplyIsNonNil(t *testing.T) {
	_, store, svc := newRoleBindingClient(t)
	userID := createTestUser(t, store, iam.LifecycleActive)
	resp, err := handleIAMUserListRoleBindings(context.Background(), svc,
		&roleBindingTestRequest{TenantID: "t-1", UserID: userID})
	require.NoError(t, err)
	reply, ok := resp.(map[string]interface{})
	require.True(t, ok, "list must reply with a map, got %T", resp)
	assert.NotNil(t, reply["role_bindings"])
}

func TestEmbeddedIAMUserRoleBinding_UnknownRole(t *testing.T) {
	client, store, _ := newRoleBindingClient(t)
	ctx := context.Background()
	userID := createTestUser(t, store, iam.LifecycleActive)

	require.Error(t, client.Add(ctx, "t-1", userID, iamsdk.RoleBinding{RoleID: "no-such-role"}))
	bindings, err := client.List(ctx, "t-1", userID)
	require.NoError(t, err)
	assert.Empty(t, bindings)
}

func TestEmbeddedIAMUserRoleBinding_CrossTenantRefused(t *testing.T) {
	client, store, svc := newRoleBindingClient(t)
	ctx := context.Background()
	userID := createTestUser(t, store, iam.LifecycleActive)
	role, err := store.CreateRole(ctx, "t-1", iam.CreateRoleOptions{Name: "auditor"})
	require.NoError(t, err)

	err = client.Add(ctx, "t-1", userID, iamsdk.RoleBinding{RoleID: role.ID, TenantID: "t-2"})
	var cross *tenantctx.CrossTenantError
	assert.True(t, errors.As(err, &cross), "a binding in another tenant must be refused, got %v", err)
	bindings, err := client.List(ctx, "t-1", userID)
	require.NoError(t, err)
	assert.Empty(t, bindings, "a refused binding must not be written")

	require.NoError(t, client.Add(ctx, "t-1", userID, iamsdk.RoleBinding{RoleID: role.ID}))
	err = client.Remove(ctx, "t-1", userID, iamsdk.RoleBinding{RoleID: role.ID, TenantID: "t-2"})
	cross = nil
	assert.True(t, errors.As(err, &cross), "removing a binding in another tenant must be refused, got %v", err)
	bindings, err = client.List(ctx, "t-1", userID)
	require.NoError(t, err)
	assert.Len(t, bindings, 1, "a refused remove must leave the binding")

	_, err = handleIAMUserAddRoleBinding(ctx, svc, &roleBindingTestRequest{
		TenantID: "t-1", UserID: userID, RoleID: role.ID, BindingTenantID: "t-2",
	})
	cross = nil
	assert.True(t, errors.As(err, &cross), "the handler must refuse another tenant, got %v", err)
}

func TestEmbeddedIAMUserRoleBinding_BadUserID(t *testing.T) {
	client, store, svc := newRoleBindingClient(t)
	ctx := context.Background()
	role, err := store.CreateRole(ctx, "t-1", iam.CreateRoleOptions{Name: "auditor"})
	require.NoError(t, err)

	_, err = client.List(ctx, "t-1", "not-a-number")
	assert.Error(t, err)
	assert.Error(t, client.Add(ctx, "t-1", "not-a-number", iamsdk.RoleBinding{RoleID: role.ID}))
	assert.Error(t, client.Remove(ctx, "t-1", "not-a-number", iamsdk.RoleBinding{RoleID: role.ID}))

	req := &roleBindingTestRequest{TenantID: "t-1", UserID: "not-a-number", RoleID: role.ID}
	handlers := map[string]handlerFunc{
		"ListRoleBindings":  handleIAMUserListRoleBindings,
		"AddRoleBinding":    handleIAMUserAddRoleBinding,
		"RemoveRoleBinding": handleIAMUserRemoveRoleBinding,
	}
	for method, handle := range handlers {
		_, err := handle(ctx, svc, req)
		assert.Error(t, err, "%s must refuse a non-numeric user ID", method)
	}
}

func TestEmbeddedIAMUserRoleBinding_NotConfigured(t *testing.T) {
	tr, err := New(&mockQuicBaaS{})
	require.NoError(t, err)
	client := iamsdk.NewUserRoleBindingClient(tr)
	ctx := context.Background()

	calls := map[string]func() error{
		"ListRoleBindings": func() error {
			_, err := client.List(ctx, "t-1", "1")
			return err
		},
		"AddRoleBinding":    func() error { return client.Add(ctx, "t-1", "1", iamsdk.RoleBinding{RoleID: "r"}) },
		"RemoveRoleBinding": func() error { return client.Remove(ctx, "t-1", "1", iamsdk.RoleBinding{RoleID: "r"}) },
	}
	for method, call := range calls {
		var notConfigured *ServiceNotConfiguredError
		assert.True(t, errors.As(call(), &notConfigured), "%s must report the identity store as not configured", method)
	}
}

func TestEmbeddedIAMUserRoleBinding_WrongRequestType(t *testing.T) {
	svc, _ := newIAMTestService()
	handlers := map[string]handlerFunc{
		"ListRoleBindings":  handleIAMUserListRoleBindings,
		"AddRoleBinding":    handleIAMUserAddRoleBinding,
		"RemoveRoleBinding": handleIAMUserRemoveRoleBinding,
	}
	for method, handle := range handlers {
		_, err := handle(context.Background(), svc, "not a request")
		var invalid *InvalidRequestTypeError
		assert.True(t, errors.As(err, &invalid), "%s must refuse a request without its fields, got %v", method, err)
	}
}
