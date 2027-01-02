// Copyright (c) 2025 Jeremy Hahn
// Copyright (c) 2025 Automate The Things, LLC
//
// This file is part of go-quicbaas.

package main

import (
	"context"
	"encoding/json"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/iam"
)

// userUpdateFake is a user whose name and roles the mock client changes. It
// records every call in order.
type userUpdateFake struct {
	name  string
	roles []string
	calls []string
}

func (f *userUpdateFake) user(tenantID, userID string) *iam.User {
	return &iam.User{
		ID:          userID,
		Email:       "alice@example.com",
		DisplayName: f.name,
		TenantID:    tenantID,
		Roles:       slices.Clone(f.roles),
	}
}

// changes returns the recorded calls without the reads.
func (f *userUpdateFake) changes() []string {
	return slices.DeleteFunc(slices.Clone(f.calls), func(call string) bool { return call == "get" })
}

// newUserUpdateFake installs a mock IAM client backed by a user with roles.
func newUserUpdateFake(t *testing.T, roles ...string) (*userUpdateFake, *testMockUserClient) {
	t.Helper()
	cleanupLog := testInitLogger(t)
	mock, cleanupMock := setupIAMMock(t)
	origTenant, origName, origRoles, origFormat := globalTenantID, iamUserName, iamUserRoles, iamOutputFormat
	t.Cleanup(func() {
		globalTenantID, iamUserName, iamUserRoles, iamOutputFormat = origTenant, origName, origRoles, origFormat
		cleanupMock()
		cleanupLog()
	})
	globalTenantID, iamOutputFormat = "tenant_test", "table"

	fake := &userUpdateFake{name: "Alice", roles: roles}
	users := mock.userClient
	users.GetFunc = func(_ context.Context, tenantID, userID string) (*iam.User, error) {
		fake.calls = append(fake.calls, "get")
		return fake.user(tenantID, userID), nil
	}
	users.UpdateFunc = func(_ context.Context, tenantID, userID string, req *iam.UpdateUserRequest) (*iam.User, error) {
		fake.calls = append(fake.calls, "update "+req.DisplayName)
		fake.name = req.DisplayName
		return fake.user(tenantID, userID), nil
	}
	users.AssignRoleFunc = func(_ context.Context, _, _, roleID string) error {
		fake.calls = append(fake.calls, "assign "+roleID)
		fake.roles = append(fake.roles, roleID)
		return nil
	}
	users.RevokeRoleFunc = func(_ context.Context, _, _, roleID string) error {
		fake.calls = append(fake.calls, "revoke "+roleID)
		fake.roles = slices.DeleteFunc(fake.roles, func(role string) bool { return role == roleID })
		return nil
	}
	return fake, users
}

// runUserUpdate runs iam user update with flags given as name, value pairs.
func runUserUpdate(t *testing.T, flags ...string) (string, error) {
	t.Helper()
	cmd := newIAMUserUpdateCommand()
	for i := 0; i < len(flags); i += 2 {
		require.NoError(t, cmd.Flags().Set(flags[i], flags[i+1]))
	}
	return captureRoleStdout(t, func() error {
		return runIAMUserUpdateCommand(cmd, []string{"user_001"})
	})
}

func TestIAMUserUpdateRoles_ReplacesRoles(t *testing.T) {
	fake, _ := newUserUpdateFake(t, "viewer", "admin")

	out, err := runUserUpdate(t, "roles", "admin,developer")

	require.NoError(t, err)
	assert.Equal(t, []string{"assign developer", "revoke viewer"}, fake.changes())
	assert.Contains(t, out, "User updated successfully")
	assert.Contains(t, out, "Roles: admin, developer\n")
}

func TestIAMUserUpdateRoles_WithName(t *testing.T) {
	fake, _ := newUserUpdateFake(t, "viewer")

	out, err := runUserUpdate(t, "name", "Alice Johnson", "roles", "admin")

	require.NoError(t, err)
	assert.Equal(t, []string{"update Alice Johnson", "assign admin", "revoke viewer"}, fake.changes())
	assert.Contains(t, out, "Name: Alice Johnson\n")
	assert.Contains(t, out, "Roles: admin\n")
}

func TestIAMUserUpdateRoles_NameAloneLeavesRoles(t *testing.T) {
	fake, _ := newUserUpdateFake(t, "viewer")

	out, err := runUserUpdate(t, "name", "Alice Johnson")

	require.NoError(t, err)
	assert.Equal(t, []string{"update Alice Johnson"}, fake.calls)
	assert.Contains(t, out, "Roles: viewer\n")
}

func TestIAMUserUpdateRoles_SameRoles(t *testing.T) {
	fake, _ := newUserUpdateFake(t, "viewer", "admin")

	_, err := runUserUpdate(t, "roles", "admin,viewer")

	require.NoError(t, err)
	assert.Empty(t, fake.changes())
}

func TestIAMUserUpdateRoles_TrimsAndDropsDuplicates(t *testing.T) {
	fake, _ := newUserUpdateFake(t, "viewer")

	_, err := runUserUpdate(t, "roles", " admin , admin")

	require.NoError(t, err)
	assert.Equal(t, []string{"assign admin", "revoke viewer"}, fake.changes())
	assert.Equal(t, []string{"admin"}, fake.roles)
}

func TestIAMUserUpdateRoles_RefusesBlankRoles(t *testing.T) {
	for _, value := range []string{"", "admin,,viewer"} {
		t.Run("roles="+value, func(t *testing.T) {
			fake, _ := newUserUpdateFake(t, "viewer")

			_, err := runUserUpdate(t, "name", "Alice Johnson", "roles", value)

			require.Error(t, err)
			assert.Contains(t, err.Error(), "--roles needs at least one role")
			assert.Contains(t, err.Error(), "quicbaas iam user role revoke")
			assert.Empty(t, fake.calls)
		})
	}
}

func TestIAMUserUpdateRoles_AssignFails(t *testing.T) {
	fake, users := newUserUpdateFake(t, "viewer")
	cause := errors.New(errors.ErrNotFound, "test", "no such role")
	users.AssignRoleFunc = func(context.Context, string, string, string) error { return cause }

	out, err := runUserUpdate(t, "name", "Alice Johnson", "roles", "developer")

	require.ErrorIs(t, err, cause)
	assert.Contains(t, err.Error(), `failed to assign role "developer"`)
	assert.Contains(t, err.Error(), "earlier role changes stay in place")
	assert.Contains(t, err.Error(), "the name was changed")
	assert.Equal(t, []string{"update Alice Johnson"}, fake.changes())
	assert.NotContains(t, out, "User updated successfully")
}

func TestIAMUserUpdateRoles_RevokeFails(t *testing.T) {
	fake, users := newUserUpdateFake(t, "viewer")
	cause := errors.New(errors.ErrUnavailable, "test", "connection lost")
	users.RevokeRoleFunc = func(context.Context, string, string, string) error { return cause }

	out, err := runUserUpdate(t, "roles", "admin")

	require.ErrorIs(t, err, cause)
	assert.Contains(t, err.Error(), `failed to revoke role "viewer"`)
	assert.NotContains(t, err.Error(), "the name was changed")
	assert.Equal(t, []string{"assign admin"}, fake.changes())
	assert.NotContains(t, out, "User updated successfully")
}

func TestIAMUserUpdateRoles_RolesUnchangedByServer(t *testing.T) {
	_, users := newUserUpdateFake(t, "viewer")
	users.AssignRoleFunc = func(context.Context, string, string, string) error { return nil }

	out, err := runUserUpdate(t, "roles", "viewer,admin")

	require.Error(t, err)
	assert.Contains(t, err.Error(), "[viewer]")
	assert.Contains(t, err.Error(), "[viewer, admin]")
	assert.NotContains(t, out, "User updated successfully")
}

func TestIAMUserUpdateRoles_UnknownOutputIsRefusedFirst(t *testing.T) {
	fake, _ := newUserUpdateFake(t, "viewer")
	iamOutputFormat = "xml"

	out, err := runUserUpdate(t, "roles", "admin")

	assert.Error(t, err)
	assert.Empty(t, fake.calls, "the server must not be called")
	assert.Empty(t, out)
}

func TestIAMUserUpdateRoles_JSONOutput(t *testing.T) {
	fake, _ := newUserUpdateFake(t, "viewer")
	iamOutputFormat = "json"

	out, err := runUserUpdate(t, "roles", "admin,developer")

	require.NoError(t, err)
	assert.Equal(t, []string{"assign admin", "assign developer", "revoke viewer"}, fake.changes())
	var user iam.User
	require.NoError(t, json.Unmarshal([]byte(out), &user), "the output must be JSON alone")
	assert.Equal(t, "user_001", user.ID)
	assert.Equal(t, []string{"admin", "developer"}, user.Roles)
	assert.NotContains(t, out, "User updated successfully")
	assert.NotContains(t, out, "Roles: ")
}
