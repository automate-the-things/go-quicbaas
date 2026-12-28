package main

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/iam"
)

// withIAMUserRoleBindingTestState saves and restores the globals the
// role-binding run-funcs read, on top of withIAMUserTestState.
func withIAMUserRoleBindingTestState(t *testing.T) {
	t.Helper()
	withIAMUserTestState(t)
	originalRole := iamRoleBindingRole
	originalBindingTenant := iamRoleBindingTenant
	originalOutput := iamOutputFormat
	t.Cleanup(func() {
		iamRoleBindingRole = originalRole
		iamRoleBindingTenant = originalBindingTenant
		iamOutputFormat = originalOutput
	})
}

func TestRunIAMUserRoleBindingListCommand_RequiresTenant(t *testing.T) {
	withIAMUserRoleBindingTestState(t)
	globalTenantID = ""

	err := runIAMUserRoleBindingListCommand(newIAMUserRoleBindingListCommand(), []string{"42"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "--tenant")
}

func TestRunIAMUserRoleBindingListCommand_Success(t *testing.T) {
	for _, output := range []string{"", "json"} {
		t.Run("output="+output, func(t *testing.T) {
			withIAMUserRoleBindingTestState(t)
			globalTenantID = "acme"
			iamOutputFormat = output

			var gotTenant, gotUser string
			mockClient := newTestMockIAMClient()
			mockClient.userRoleBindingClient.ListFunc = func(_ context.Context, tenantID, userID string) ([]iam.RoleBinding, error) {
				gotTenant, gotUser = tenantID, userID
				return []iam.RoleBinding{{RoleID: "auditor", TenantID: "acme"}}, nil
			}
			iamClientFactory = func() (iam.Client, error) { return mockClient, nil }

			err := runIAMUserRoleBindingListCommand(newIAMUserRoleBindingListCommand(), []string{"42"})
			require.NoError(t, err)
			assert.Equal(t, "acme", gotTenant)
			assert.Equal(t, "42", gotUser)
		})
	}
}

func TestRunIAMUserRoleBindingListCommand_Empty(t *testing.T) {
	withIAMUserRoleBindingTestState(t)
	globalTenantID = "acme"

	mockClient := newTestMockIAMClient()
	iamClientFactory = func() (iam.Client, error) { return mockClient, nil }

	err := runIAMUserRoleBindingListCommand(newIAMUserRoleBindingListCommand(), []string{"42"})
	require.NoError(t, err)
}

func TestRunIAMUserRoleBindingListCommand_SDKError(t *testing.T) {
	withIAMUserRoleBindingTestState(t)
	globalTenantID = "acme"

	mockClient := newTestMockIAMClient()
	mockClient.userRoleBindingClient.ListFunc = func(_ context.Context, _, _ string) ([]iam.RoleBinding, error) {
		return nil, errors.Newf(errors.ErrNotFound, "iam", "no such user")
	}
	iamClientFactory = func() (iam.Client, error) { return mockClient, nil }

	err := runIAMUserRoleBindingListCommand(newIAMUserRoleBindingListCommand(), []string{"missing"})
	require.Error(t, err)
}

func TestRunIAMUserRoleBindingAddCommand_RequiresTenant(t *testing.T) {
	withIAMUserRoleBindingTestState(t)
	globalTenantID = ""

	err := runIAMUserRoleBindingAddCommand(newIAMUserRoleBindingAddCommand(), []string{"42"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "--tenant")
}

func TestRunIAMUserRoleBindingAddCommand_Success(t *testing.T) {
	withIAMUserRoleBindingTestState(t)
	globalTenantID = "acme"

	var gotTenant, gotUser string
	var gotBinding iam.RoleBinding
	mockClient := newTestMockIAMClient()
	mockClient.userRoleBindingClient.AddFunc = func(_ context.Context, tenantID, userID string, b iam.RoleBinding) error {
		gotTenant, gotUser, gotBinding = tenantID, userID, b
		return nil
	}
	iamClientFactory = func() (iam.Client, error) { return mockClient, nil }

	// The constructor binds the flags to the globals, resetting them to "".
	// Set them after construction to mirror flag parsing.
	cmd := newIAMUserRoleBindingAddCommand()
	iamRoleBindingRole = "auditor"
	iamRoleBindingTenant = "acme-eu"

	err := runIAMUserRoleBindingAddCommand(cmd, []string{"42"})
	require.NoError(t, err)
	assert.Equal(t, "acme", gotTenant)
	assert.Equal(t, "42", gotUser)
	assert.Equal(t, iam.RoleBinding{RoleID: "auditor", TenantID: "acme-eu"}, gotBinding)
}

func TestRunIAMUserRoleBindingAddCommand_SDKError(t *testing.T) {
	withIAMUserRoleBindingTestState(t)
	globalTenantID = "acme"

	mockClient := newTestMockIAMClient()
	mockClient.userRoleBindingClient.AddFunc = func(_ context.Context, _, _ string, _ iam.RoleBinding) error {
		return errors.Newf(errors.ErrAlreadyExists, "iam", "role binding already bound")
	}
	iamClientFactory = func() (iam.Client, error) { return mockClient, nil }

	cmd := newIAMUserRoleBindingAddCommand()
	iamRoleBindingRole = "auditor"

	err := runIAMUserRoleBindingAddCommand(cmd, []string{"42"})
	require.Error(t, err)
}

func TestRunIAMUserRoleBindingRemoveCommand_RequiresTenant(t *testing.T) {
	withIAMUserRoleBindingTestState(t)
	globalTenantID = ""

	err := runIAMUserRoleBindingRemoveCommand(newIAMUserRoleBindingRemoveCommand(), []string{"42"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "--tenant")
}

func TestRunIAMUserRoleBindingRemoveCommand_Success(t *testing.T) {
	withIAMUserRoleBindingTestState(t)
	globalTenantID = "acme"

	var gotTenant, gotUser string
	var gotBinding iam.RoleBinding
	mockClient := newTestMockIAMClient()
	mockClient.userRoleBindingClient.RemoveFunc = func(_ context.Context, tenantID, userID string, b iam.RoleBinding) error {
		gotTenant, gotUser, gotBinding = tenantID, userID, b
		return nil
	}
	iamClientFactory = func() (iam.Client, error) { return mockClient, nil }

	cmd := newIAMUserRoleBindingRemoveCommand()
	iamRoleBindingRole = "auditor"
	iamRoleBindingTenant = "acme-eu"

	err := runIAMUserRoleBindingRemoveCommand(cmd, []string{"42"})
	require.NoError(t, err)
	assert.Equal(t, "acme", gotTenant)
	assert.Equal(t, "42", gotUser)
	assert.Equal(t, iam.RoleBinding{RoleID: "auditor", TenantID: "acme-eu"}, gotBinding)
}

func TestRunIAMUserRoleBindingRemoveCommand_SDKError(t *testing.T) {
	withIAMUserRoleBindingTestState(t)
	globalTenantID = "acme"

	mockClient := newTestMockIAMClient()
	mockClient.userRoleBindingClient.RemoveFunc = func(_ context.Context, _, _ string, _ iam.RoleBinding) error {
		return errors.Newf(errors.ErrNotFound, "iam", "role binding not bound")
	}
	iamClientFactory = func() (iam.Client, error) { return mockClient, nil }

	cmd := newIAMUserRoleBindingRemoveCommand()
	iamRoleBindingRole = "auditor"

	err := runIAMUserRoleBindingRemoveCommand(cmd, []string{"42"})
	require.Error(t, err)
}
