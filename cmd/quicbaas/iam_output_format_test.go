// Copyright (c) 2025 Jeremy Hahn
// Copyright (c) 2025 Automate The Things, LLC
//
// This file is part of go-quicbaas.

package main

import (
	"context"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/iam"
)

// withIAMOutputState gives the test a mock IAM client, a tenant and an
// --output value, and restores every global the iam commands under test read.
func withIAMOutputState(t *testing.T, format string) *testMockIAMClient {
	t.Helper()
	cleanupLog := testInitLogger(t)
	mock, cleanupMock := setupIAMMock(t)

	origFormat, origTenant := iamOutputFormat, globalTenantID
	origUserName, origUserRole, origUserRoles := iamUserName, iamUserRole, iamUserRoles
	origName, origMaxUsers, origMFA := tenantName, tenantMaxUsers, tenantMFARequired
	origIsolation, origAdmin := tenantProvisionIsolationType, tenantProvisionAdminUsername
	origEnrollment, origCSR := tenantProvisionAdminEnrollment, tenantProvisionAdminCSRPath
	origCertOut, origExpiry := tenantProvisionAdminCertOut, tenantProvisionInviteExpiryHours
	t.Cleanup(func() {
		iamOutputFormat, globalTenantID = origFormat, origTenant
		iamUserName, iamUserRole, iamUserRoles = origUserName, origUserRole, origUserRoles
		tenantName, tenantMaxUsers, tenantMFARequired = origName, origMaxUsers, origMFA
		tenantProvisionIsolationType, tenantProvisionAdminUsername = origIsolation, origAdmin
		tenantProvisionAdminEnrollment, tenantProvisionAdminCSRPath = origEnrollment, origCSR
		tenantProvisionAdminCertOut, tenantProvisionInviteExpiryHours = origCertOut, origExpiry
		cleanupMock()
		cleanupLog()
	})

	iamOutputFormat, globalTenantID = format, "tenant_test"
	return mock
}

// runWithFlags sets flags on cmd and runs its RunE, returning what it printed.
func runWithFlags(t *testing.T, cmd *cobra.Command, flags map[string]string, args ...string) (string, error) {
	t.Helper()
	for name, value := range flags {
		require.NoError(t, cmd.Flags().Set(name, value))
	}
	return captureRoleStdout(t, func() error { return cmd.RunE(cmd, args) })
}

// An unknown --output must be refused before the write: a user created first
// would lose the invite the server returns only once.
func TestIAMOutputFormat_UnknownIsRefusedBeforeWrite(t *testing.T) {
	tests := []struct {
		name  string
		cmd   func() *cobra.Command
		flags map[string]string
		arg   string
	}{
		{"user create", newIAMUserCreateCommand, map[string]string{"name": "Alice"}, "alice@acme.test"},
		{"user update", newIAMUserUpdateCommand, map[string]string{"name": "Alice"}, "user_001"},
		{"tenant create", newIAMTenantCreateCommand, map[string]string{"name": "Acme"}, "acme"},
		{"tenant update", newIAMTenantUpdateCommand, map[string]string{"max-users": "5"}, "acme"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mock := withIAMOutputState(t, "xml")
			var calls []string
			mock.userClient.CreateFunc = func(context.Context, string, *iam.CreateUserRequest) (*iam.User, error) {
				calls = append(calls, "User.Create")
				return &iam.User{}, nil
			}
			mock.userClient.UpdateFunc = func(context.Context, string, string, *iam.UpdateUserRequest) (*iam.User, error) {
				calls = append(calls, "User.Update")
				return &iam.User{}, nil
			}
			mock.tenantClient.CreateFunc = func(context.Context, *iam.CreateTenantRequest) (*iam.Tenant, error) {
				calls = append(calls, "Tenant.Create")
				return &iam.Tenant{}, nil
			}
			mock.tenantClient.GetFunc = func(context.Context, string) (*iam.Tenant, error) {
				calls = append(calls, "Tenant.Get")
				return &iam.Tenant{}, nil
			}
			mock.tenantClient.UpdateFunc = func(context.Context, string, *iam.UpdateTenantRequest) (*iam.Tenant, error) {
				calls = append(calls, "Tenant.Update")
				return &iam.Tenant{}, nil
			}

			out, err := runWithFlags(t, tt.cmd(), tt.flags, tt.arg)

			assert.Empty(t, calls, "the server must not be called")
			assert.Error(t, err)
			assert.Empty(t, out)
		})
	}
}
