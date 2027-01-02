// Copyright (c) 2025 Jeremy Hahn
// Copyright (c) 2025 Automate The Things, LLC
//
// This file is part of go-quicbaas.

package main

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/iam"
)

// withRoleFlagState saves and restores the shared role flag variables.
func withRoleFlagState(t *testing.T) {
	t.Helper()
	origName, origDescription, origPermissions := iamRoleName, iamRoleDescription, iamRolePermissions
	t.Cleanup(func() {
		iamRoleName, iamRoleDescription, iamRolePermissions = origName, origDescription, origPermissions
	})
}

// refuseIAMClient makes any client creation fail the test.
func refuseIAMClient(t *testing.T) {
	t.Helper()
	iamClientFactory = func() (iam.Client, error) {
		t.Fatal("no IAM client may be made")
		return nil, nil
	}
}

func TestRunIAMRoleGet_ByNameCallsGetByName(t *testing.T) {
	withRoleReconcileState(t)
	withRoleFlagState(t)
	mock, cleanup := setupIAMMock(t)
	defer cleanup()
	var gotTenant, gotName string
	mock.roleClient.GetByNameFunc = func(_ context.Context, tenantID, name string) (*iam.Role, error) {
		gotTenant, gotName = tenantID, name
		return &iam.Role{ID: "role_1", Name: name, TenantID: tenantID, Permissions: []string{"users:read"}}, nil
	}
	mock.roleClient.GetFunc = func(context.Context, string, string) (*iam.Role, error) {
		t.Fatal("get by name must not call Get")
		return nil, nil
	}

	cmd := newIAMRoleGetCommand()
	require.NoError(t, cmd.Flags().Set("name", "auditor"))
	globalTenantID = "acme"

	output, err := captureRoleStdout(t, func() error { return runIAMRoleGetCommand(cmd, nil) })
	require.NoError(t, err)
	assert.Equal(t, "acme", gotTenant)
	assert.Equal(t, "auditor", gotName)
	assert.Contains(t, output, "  ID: role_1\n")
	assert.Contains(t, output, "  Permissions: users:read\n")
}

func TestRunIAMRoleGet_ByIDCallsGetWhenNameIsLeftSet(t *testing.T) {
	withRoleReconcileState(t)
	withRoleFlagState(t)
	mock, cleanup := setupIAMMock(t)
	defer cleanup()
	var gotID string
	mock.roleClient.GetFunc = func(_ context.Context, tenantID, roleID string) (*iam.Role, error) {
		gotID = roleID
		return &iam.Role{ID: roleID, Name: roleID, TenantID: tenantID}, nil
	}
	mock.roleClient.GetByNameFunc = func(context.Context, string, string) (*iam.Role, error) {
		t.Fatal("get by ID must not call GetByName")
		return nil, nil
	}

	cmd := newIAMRoleGetCommand()
	iamRoleName = "left-by-another-command"
	globalTenantID = "acme"

	_, err := captureRoleStdout(t, func() error { return runIAMRoleGetCommand(cmd, []string{"admin"}) })
	require.NoError(t, err)
	assert.Equal(t, "admin", gotID)
}

func TestRunIAMRoleGet_NeedsExactlyOneOfIDAndName(t *testing.T) {
	cases := []struct {
		name    string
		args    []string
		setName *string
		want    string
	}{
		{name: "neither", want: "a role ID or --name is required"},
		{name: "empty name", setName: new(string), want: "--name must not be empty"},
		{name: "both", args: []string{"admin"}, setName: func() *string { v := "auditor"; return &v }(), want: "give a role ID or --name, not both"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			withRoleReconcileState(t)
			withRoleFlagState(t)
			refuseIAMClient(t)
			cmd := newIAMRoleGetCommand()
			if tc.setName != nil {
				require.NoError(t, cmd.Flags().Set("name", *tc.setName))
			}
			globalTenantID = "acme"

			err := runIAMRoleGetCommand(cmd, tc.args)
			require.Error(t, err)
			var qe *errors.QBError
			require.ErrorAs(t, err, &qe)
			assert.Equal(t, errors.ErrInvalidInput, qe.Code)
			assert.Contains(t, err.Error(), tc.want)
		})
	}
}

func TestRunIAMRoleCreate_SendsPermissions(t *testing.T) {
	withRoleReconcileState(t)
	withRoleFlagState(t)
	mock, cleanup := setupIAMMock(t)
	defer cleanup()
	var got *iam.CreateRoleRequest
	mock.roleClient.CreateFunc = func(_ context.Context, tenantID string, req *iam.CreateRoleRequest) (*iam.Role, error) {
		got = req
		return &iam.Role{ID: req.ID, Name: req.Name, TenantID: tenantID, Permissions: req.Permissions}, nil
	}

	cmd := newIAMRoleCreateCommand()
	require.NoError(t, cmd.Flags().Set("name", "Auditor"))
	require.NoError(t, cmd.Flags().Set("permissions", "users:read,roles:read"))
	globalTenantID = "acme"

	output, err := captureRoleStdout(t, func() error { return runIAMRoleCreateCommand(cmd, []string{"auditor"}) })
	require.NoError(t, err)
	require.NotNil(t, got)
	assert.Equal(t, []string{"users:read", "roles:read"}, got.Permissions)
	// The stored role has no display name, so the output shows its name.
	assert.Contains(t, output, "  Name: auditor\n")
}

func TestRunIAMRoleUpdate_NameSendsNameAndPermissions(t *testing.T) {
	withRoleReconcileState(t)
	withRoleFlagState(t)
	mock, cleanup := setupIAMMock(t)
	defer cleanup()
	var got *iam.UpdateRoleRequest
	mock.roleClient.UpdateFunc = func(_ context.Context, tenantID, roleID string, req *iam.UpdateRoleRequest) (*iam.Role, error) {
		got = req
		return &iam.Role{ID: roleID, Name: req.Name, TenantID: tenantID, Permissions: req.Permissions}, nil
	}

	cmd := newIAMRoleUpdateCommand()
	require.NoError(t, cmd.Flags().Set("name", "senior-auditor"))
	require.NoError(t, cmd.Flags().Set("permissions", "roles:read"))
	globalTenantID = "acme"

	output, err := captureRoleStdout(t, func() error { return runIAMRoleUpdateCommand(cmd, []string{"auditor"}) })
	require.NoError(t, err)
	require.NotNil(t, got)
	assert.Equal(t, "senior-auditor", got.Name)
	assert.Empty(t, got.DisplayName)
	assert.Equal(t, []string{"roles:read"}, got.Permissions)
	assert.Contains(t, output, "  Name: senior-auditor\n")
}

func TestRunIAMRoleUpdate_WithoutPermissionsSendsNone(t *testing.T) {
	withRoleReconcileState(t)
	withRoleFlagState(t)
	mock, cleanup := setupIAMMock(t)
	defer cleanup()
	var got *iam.UpdateRoleRequest
	mock.roleClient.UpdateFunc = func(_ context.Context, tenantID, roleID string, req *iam.UpdateRoleRequest) (*iam.Role, error) {
		got = req
		return &iam.Role{ID: roleID, Name: roleID, TenantID: tenantID}, nil
	}

	cmd := newIAMRoleUpdateCommand()
	iamRolePermissions = []string{"left:set"}
	require.NoError(t, cmd.Flags().Set("description", "reads users"))
	globalTenantID = "acme"

	_, err := captureRoleStdout(t, func() error { return runIAMRoleUpdateCommand(cmd, []string{"auditor"}) })
	require.NoError(t, err)
	require.NotNil(t, got)
	assert.Nil(t, got.Permissions)
	assert.Empty(t, got.Name)
}

// An explicit empty --permissions is refused before a client is made: the
// field is omitted when empty, so the server would keep the permissions.
func TestRunIAMRoleUpdate_EmptyPermissionsRefused(t *testing.T) {
	for name, args := range map[string][]string{
		"alone":     {"--permissions="},
		"with name": {"--name", "senior-auditor", "--permissions", ""},
	} {
		t.Run(name, func(t *testing.T) {
			withRoleReconcileState(t)
			withRoleFlagState(t)
			refuseIAMClient(t)
			cmd := newIAMRoleUpdateCommand()
			require.NoError(t, cmd.ParseFlags(args))
			globalTenantID = "acme"

			err := runIAMRoleUpdateCommand(cmd, []string{"auditor"})
			require.Error(t, err)
			var qe *errors.QBError
			require.ErrorAs(t, err, &qe)
			assert.Equal(t, errors.ErrInvalidInput, qe.Code)
			assert.Contains(t, err.Error(), "permissions cannot be emptied with this flag")
		})
	}
}

func TestRunIAMRoleUpdate_NoFlagNamesAllThree(t *testing.T) {
	withRoleReconcileState(t)
	withRoleFlagState(t)
	refuseIAMClient(t)
	cmd := newIAMRoleUpdateCommand()
	globalTenantID = "acme"

	err := runIAMRoleUpdateCommand(cmd, []string{"auditor"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "at least one of --name, --description or --permissions must be specified")
}

func TestRunIAMRoleGet_TextShowsNameWhenNoDisplayName(t *testing.T) {
	withRoleReconcileState(t)
	withRoleFlagState(t)
	mock, cleanup := setupIAMMock(t)
	defer cleanup()
	mock.roleClient.GetFunc = func(_ context.Context, tenantID, roleID string) (*iam.Role, error) {
		return &iam.Role{ID: roleID, Name: "auditor", TenantID: tenantID}, nil
	}

	cmd := newIAMRoleGetCommand()
	globalTenantID = "acme"

	output, err := captureRoleStdout(t, func() error { return runIAMRoleGetCommand(cmd, []string{"role_1"}) })
	require.NoError(t, err)
	assert.Contains(t, output, "  Name: auditor\n")
	assert.NotContains(t, output, "Permissions:")
}
