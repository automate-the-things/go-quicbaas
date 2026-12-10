package main

import (
	"context"
	stderrors "errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/iam"
)

func TestRunIAMUserSuspendCommand_RequiresTenant(t *testing.T) {
	withIAMUserTestState(t)
	globalTenantID = ""

	err := runIAMUserSuspendCommand(newIAMUserSuspendCommand(), []string{"user_abc"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "--tenant")
}

func TestRunIAMUserSuspendCommand_FactoryError(t *testing.T) {
	withIAMUserTestState(t)
	globalTenantID = "acme"
	wantErr := errors.Newf(errors.ErrInternal, "iam", "factory boom")
	iamClientFactory = func() (iam.Client, error) { return nil, wantErr }

	err := runIAMUserSuspendCommand(newIAMUserSuspendCommand(), []string{"user_abc"})
	require.Error(t, err)
	assert.Equal(t, wantErr, err)
}

func TestRunIAMUserSuspendCommand_ReturnsUnsupported(t *testing.T) {
	withIAMUserTestState(t)
	globalTenantID = "acme"

	var gotTenant, gotUser string
	mockClient := newTestMockIAMClient()
	mockClient.userClient.SuspendFunc = func(_ context.Context, tenantID, userID string) error {
		gotTenant, gotUser = tenantID, userID
		return &iam.UserSuspensionUnsupportedError{Op: "iam.user.Suspend"}
	}
	iamClientFactory = func() (iam.Client, error) { return mockClient, nil }

	err := runIAMUserSuspendCommand(newIAMUserSuspendCommand(), []string{"user_abc"})
	require.Error(t, err)
	var unsupported *iam.UserSuspensionUnsupportedError
	require.True(t, stderrors.As(err, &unsupported), "want UserSuspensionUnsupportedError, got %T: %v", err, err)
	assert.Equal(t, "iam.user.Suspend", unsupported.Op)
	assert.Equal(t, "acme", gotTenant)
	assert.Equal(t, "user_abc", gotUser)
}

func TestRunIAMUserUnsuspendCommand_RequiresTenant(t *testing.T) {
	withIAMUserTestState(t)
	globalTenantID = ""

	err := runIAMUserUnsuspendCommand(newIAMUserUnsuspendCommand(), []string{"user_abc"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "--tenant")
}

func TestRunIAMUserUnsuspendCommand_FactoryError(t *testing.T) {
	withIAMUserTestState(t)
	globalTenantID = "acme"
	wantErr := errors.Newf(errors.ErrInternal, "iam", "factory boom")
	iamClientFactory = func() (iam.Client, error) { return nil, wantErr }

	err := runIAMUserUnsuspendCommand(newIAMUserUnsuspendCommand(), []string{"user_abc"})
	require.Error(t, err)
	assert.Equal(t, wantErr, err)
}

func TestRunIAMUserUnsuspendCommand_ReturnsUnsupported(t *testing.T) {
	withIAMUserTestState(t)
	globalTenantID = "acme"

	var gotTenant, gotUser string
	mockClient := newTestMockIAMClient()
	mockClient.userClient.UnsuspendFunc = func(_ context.Context, tenantID, userID string) error {
		gotTenant, gotUser = tenantID, userID
		return &iam.UserSuspensionUnsupportedError{Op: "iam.user.Unsuspend"}
	}
	iamClientFactory = func() (iam.Client, error) { return mockClient, nil }

	err := runIAMUserUnsuspendCommand(newIAMUserUnsuspendCommand(), []string{"user_abc"})
	require.Error(t, err)
	var unsupported *iam.UserSuspensionUnsupportedError
	require.True(t, stderrors.As(err, &unsupported), "want UserSuspensionUnsupportedError, got %T: %v", err, err)
	assert.Equal(t, "iam.user.Unsuspend", unsupported.Op)
	assert.Equal(t, "acme", gotTenant)
	assert.Equal(t, "user_abc", gotUser)
}
