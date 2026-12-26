// Copyright (c) 2025 Jeremy Hahn
// Copyright (c) 2025 Automate The Things, LLC
//
// This file is part of go-quicbaas.

package main

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"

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

// iamOutputCase is one command that prints a server result in the --output
// format. idKeyJSON and idKeyYAML name the key that carries wantID.
type iamOutputCase struct {
	name      string
	cmd       func() *cobra.Command
	flags     map[string]string
	args      []string
	list      bool
	idKeyJSON string
	idKeyYAML string
	wantID    string
	heading   string
}

func iamOutputCases() []iamOutputCase {
	name := map[string]string{"name": "Acme"}
	invite := map[string]string{"admin-enrollment": "invite", "isolation-type": "prefix"}
	return []iamOutputCase{
		{"user create", newIAMUserCreateCommand, name, []string{"alice@acme.test"}, false, "id", "id", "user_new", "User created successfully:"},
		{"user get", newIAMUserGetCommand, nil, []string{"user_42"}, false, "id", "id", "user_42", "User Details:"},
		{"user update", newIAMUserUpdateCommand, name, []string{"user_42"}, false, "id", "id", "user_42", "User updated successfully:"},
		{"user list", newIAMUserListCommand, nil, nil, true, "id", "id", "user_001", "Total: 1 users"},
		{"tenant create", newIAMTenantCreateCommand, name, []string{"acme"}, false, "id", "id", "Acme", "Tenant created successfully:"},
		{"tenant get", newIAMTenantGetCommand, nil, []string{"acme"}, false, "id", "id", "acme", "Tenant Details:"},
		{"tenant update", newIAMTenantUpdateCommand, name, []string{"acme"}, false, "id", "id", "acme", "Tenant updated successfully:"},
		{"tenant list", newIAMTenantListCommand, nil, nil, true, "id", "id", "tenant_001", "Total: 1 tenants"},
		{"tenant provision", newIAMTenantProvisionCommand, invite, []string{"acme"}, false, "tenant_id", "tenantid", "acme", "Tenant provisioned successfully:"},
		{"session get", newIAMSessionGetCommand, nil, []string{"sess_42"}, false, "id", "id", "sess_42", "Session Details:"},
	}
}

func TestIAMOutputFormat_StructuredAndTable(t *testing.T) {
	structured := []struct {
		format    string
		unmarshal func([]byte, interface{}) error
		key       func(iamOutputCase) string
	}{
		{"yaml", yaml.Unmarshal, func(tt iamOutputCase) string { return tt.idKeyYAML }},
		{"json", json.Unmarshal, func(tt iamOutputCase) string { return tt.idKeyJSON }},
	}
	for _, tt := range iamOutputCases() {
		for _, f := range structured {
			t.Run(tt.name+"/"+f.format, func(t *testing.T) {
				withIAMOutputState(t, f.format)

				out, err := runWithFlags(t, tt.cmd(), tt.flags, tt.args...)

				require.NoError(t, err)
				assert.NotContains(t, out, tt.heading)
				var got map[string]interface{}
				if tt.list {
					var items []map[string]interface{}
					require.NoError(t, f.unmarshal([]byte(out), &items), out)
					require.Len(t, items, 1)
					got = items[0]
				} else {
					require.NoError(t, f.unmarshal([]byte(out), &got), out)
				}
				assert.Equal(t, tt.wantID, got[f.key(tt)])
			})
		}
		t.Run(tt.name+"/table", func(t *testing.T) {
			withIAMOutputState(t, "table")

			out, err := runWithFlags(t, tt.cmd(), tt.flags, tt.args...)

			require.NoError(t, err)
			assert.Contains(t, out, tt.heading)
			assert.Contains(t, out, tt.wantID)
		})
	}
}

func TestIAMTenantOutput_UserLimit(t *testing.T) {
	limits := []struct {
		name     string
		settings map[string]string
		quotas   *iam.TenantQuotas
		want     string
	}{
		{"no settings", nil, nil, "unlimited"},
		{"max_users 0", map[string]string{"max_users": "0"}, nil, "unlimited"},
		{"max_users 42", map[string]string{"max_users": "42"}, nil, "42"},
		{"quota 42", nil, &iam.TenantQuotas{MaxUsers: 42}, "42"},
	}
	commands := []struct {
		name   string
		cmd    func() *cobra.Command
		flags  map[string]string
		args   []string
		prefix string
	}{
		{"get", newIAMTenantGetCommand, nil, []string{"acme"}, "Max Users: "},
		{"update", newIAMTenantUpdateCommand, map[string]string{"name": "Acme"}, []string{"acme"}, "Max Users: "},
		{"list", newIAMTenantListCommand, nil, nil, ""},
	}
	for _, c := range commands {
		for _, l := range limits {
			t.Run(c.name+"/"+l.name, func(t *testing.T) {
				mock := withIAMOutputState(t, "table")
				tenant := iam.Tenant{ID: "acme", Name: "acme", Settings: l.settings, Quotas: l.quotas}
				mock.tenantClient.GetFunc = func(context.Context, string) (*iam.Tenant, error) {
					return &tenant, nil
				}
				mock.tenantClient.UpdateFunc = func(context.Context, string, *iam.UpdateTenantRequest) (*iam.Tenant, error) {
					return &tenant, nil
				}
				mock.tenantClient.ListFunc = func(context.Context, *iam.ListTenantsRequest) (*iam.ListTenantsResponse, error) {
					return &iam.ListTenantsResponse{Tenants: []iam.Tenant{tenant}}, nil
				}

				out, err := runWithFlags(t, c.cmd(), c.flags, c.args...)

				require.NoError(t, err)
				assert.Contains(t, out, c.prefix+l.want)
			})
		}
	}
}
