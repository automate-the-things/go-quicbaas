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

//go:build integration

package cli

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/test/integration/helpers"
)

// roleBindingRoleName names the fixture role after its unique ID. Every
// transport subtest of one test shares a tenant (SharedTenantKey), and a role
// name is unique within its tenant, so a fixed name would refuse the role
// create of every transport after the first.
func roleBindingRoleName(roleID string) string {
	return "Role binding test role " + roleID
}

func roleBindingRoleCreateCommand(tenantID, roleID string) CommandDef {
	return CommandDef{
		Name:           "iam role create " + roleID,
		Args:           []string{"iam", "role", "create", roleID, "--tenant", tenantID, "--name", roleBindingRoleName(roleID), "--output", "json"},
		ExpectSuccess:  true,
		Timeout:        15 * time.Second,
		SkipTransports: iamTransportsToSkip,
	}
}

func roleBindingListCommand(tenantID, userID string) CommandDef {
	return CommandDef{
		Name:           "iam user role-binding list " + userID,
		Args:           []string{"iam", "user", "role-binding", "list", userID, "--tenant", tenantID, "--output", "json"},
		ExpectSuccess:  true,
		Timeout:        15 * time.Second,
		SkipTransports: iamTransportsToSkip,
	}
}

func roleBindingAddCommand(tenantID, userID, roleID, bindingTenantID string, expectSuccess bool) CommandDef {
	args := []string{"iam", "user", "role-binding", "add", userID, "--tenant", tenantID, "--role", roleID}
	if bindingTenantID != "" {
		args = append(args, "--binding-tenant", bindingTenantID)
	}
	return CommandDef{
		Name:           "iam user role-binding add " + userID + " " + roleID,
		Args:           args,
		ExpectSuccess:  expectSuccess,
		Timeout:        15 * time.Second,
		SkipTransports: iamTransportsToSkip,
	}
}

func roleBindingRemoveCommand(tenantID, userID, roleID string, expectSuccess bool) CommandDef {
	return CommandDef{
		Name:           "iam user role-binding remove " + userID + " " + roleID,
		Args:           []string{"iam", "user", "role-binding", "remove", userID, "--tenant", tenantID, "--role", roleID},
		ExpectSuccess:  expectSuccess,
		Timeout:        15 * time.Second,
		SkipTransports: iamTransportsToSkip,
	}
}

// listRoleBindings runs the list command and returns the bindings it printed.
func listRoleBindings(t *testing.T, runner *TestRunner, tenantID, userID string) []map[string]interface{} {
	t.Helper()
	stdout, stderr, err := runner.Run(roleBindingListCommand(tenantID, userID))
	require.NoError(t, err, "[%s] role-binding list should succeed: stdout=%s stderr=%s", runner.transport, stdout, stderr)
	var bindings []map[string]interface{}
	require.NoError(t, json.Unmarshal([]byte(stdout), &bindings),
		"[%s] role-binding list JSON output should parse: stdout=%s stderr=%s", runner.transport, stdout, stderr)
	return bindings
}

// countRoleBindings counts the listed bindings to roleID; a non-empty
// tenantID also requires the binding's tenant to match.
func countRoleBindings(bindings []map[string]interface{}, roleID, tenantID string) int {
	n := 0
	for _, b := range bindings {
		if b["roleID"] != roleID {
			continue
		}
		if tenantID != "" {
			if got, _ := b["tenantID"].(string); !strings.EqualFold(got, tenantID) {
				continue
			}
		}
		n++
	}
	return n
}

// crossTenantRoleFixture provisions a tenant other than the runner's, deleted
// when t ends, and creates a role in it through REST as that tenant's
// security officer, whom the tenant's admin enrols: role writes belong to the
// built-in security officer role. It returns the tenant and the role ID.
func crossTenantRoleFixture(t *testing.T, runner *TestRunner) (string, string) {
	t.Helper()
	baseURL := helpers.GetRESTEndpoints()[0]
	tenant := helpers.ProvisionTestTenant(t, baseURL, UniqueKey("rb-other"))
	otherTenant := tenant.TenantID
	otherRole := UniqueKey("rb-other-role")
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	adminBearer, err := helpers.NewTenantAdminSession(baseURL, tenant).Bearer(ctx)
	require.NoError(t, err, "[%s] the other tenant's admin login should succeed", runner.transport)
	officer, _, err := helpers.EnrollTenantUserIn(ctx, baseURL, otherTenant, "rb-so", adminBearer, qrdbsdk.RoleNameSO)
	require.NoError(t, err, "[%s] the other tenant's security officer enrolment should succeed", runner.transport)
	bearer, err := helpers.NewTenantAdminSession(baseURL, officer).Bearer(ctx)
	require.NoError(t, err, "[%s] the other tenant's security officer login should succeed", runner.transport)
	require.NoError(t, helpers.CreateTenantRole(ctx, baseURL, otherTenant, otherRole, roleBindingRoleName(otherRole), bearer),
		"[%s] the other tenant's role create through REST should succeed", runner.transport)
	return otherTenant, otherRole
}

// TestIAMUserRoleBindingLifecycle lists, adds, removes and re-lists a user's
// role bindings through the CLI on every IAM transport, with the
// already-bound, unknown-role, other-tenant and not-bound refusals. The
// fixture role is created by a security officer of the tenant, whom the
// tenant admin enrols (role writes belong to the built-in security officer
// role); every role-binding verb runs as the tenant admin. On gRPC and Unix,
// which map no grant for role create, the test asserts that refusal and
// creates the fixture role through REST, as it does for MCP.
func TestIAMUserRoleBindingLifecycle(t *testing.T) {
	RunForTransportsAsTenantAdmin(t, "IAMUserRoleBindingLifecycle", "rb-tenant", iamTransportsToSkip, func(t *testing.T, runner *TestRunner) {
		if !runner.RequireIAMAvailable() {
			return
		}
		tenantID := runner.TenantAdminID()
		userID := createTenantUserID(t, runner, tenantID, "rb-user")
		if userID == "" {
			return
		}

		var roleID string
		if runner.transport == TransportMCP || runner.transport == TransportGRPC || runner.transport == TransportUnix {
			// gRPC and unix map no grant for IAMService CreateRole
			// (pkg/api/grpc/authz_mapping.go), so there role create is
			// refused for having no permission mapping. The fixture role is
			// created through REST by the tenant's security officer, as it
			// is for MCP; every role-binding verb below still runs over the
			// transport under test as the tenant admin (gRPC and unix map
			// add and remove to roles:assign and roles:unassign).
			expectGRPCUnmappedRefusal(t, runner, roleBindingRoleCreateCommand(tenantID, UniqueKey("rb-role")))
			so := runner.NewTenantSecurityOfficerSession("rb-so")
			roleID = UniqueKey("rb-role")
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			baseURL := helpers.GetRESTEndpoints()[0]
			bearer, err := so.admin.Bearer(ctx)
			require.NoError(t, err, "[%s] security officer login should succeed", runner.transport)
			require.NoError(t, helpers.CreateTenantRole(ctx, baseURL, tenantID, roleID, roleBindingRoleName(roleID), bearer),
				"[%s] fixture role create through REST should succeed", runner.transport)
		} else {
			// The role create is the tenant's security officer's; the
			// role-binding verbs below run as the tenant admin.
			so := runner.NewTenantSecurityOfficerSession("rb-so")
			var stdout, stderr string
			var err error
			runner.AsTenantOperator(so, func() {
				stdout, stderr, err = runner.Run(roleBindingRoleCreateCommand(tenantID, UniqueKey("rb-role")))
			})
			require.NoError(t, err, "[%s] role create should succeed: stdout=%s stderr=%s", runner.transport, stdout, stderr)
			var role map[string]interface{}
			require.NoError(t, json.Unmarshal([]byte(stdout), &role),
				"[%s] role create JSON output should parse: stdout=%s stderr=%s", runner.transport, stdout, stderr)
			roleID, _ = role["id"].(string)
			require.NotEmpty(t, roleID, "[%s] role create output should carry an id: %s", runner.transport, stdout)
		}

		bindings := listRoleBindings(t, runner, tenantID, userID)
		require.Zero(t, countRoleBindings(bindings, roleID, ""),
			"[%s] a new user should hold no binding to %s: %v", runner.transport, roleID, bindings)

		stdout, stderr, err := runner.Run(roleBindingAddCommand(tenantID, userID, roleID, "", true))
		require.NoError(t, err, "[%s] role-binding add should succeed: stdout=%s stderr=%s", runner.transport, stdout, stderr)

		bindings = listRoleBindings(t, runner, tenantID, userID)
		require.Equal(t, 1, countRoleBindings(bindings, roleID, tenantID),
			"[%s] the user should hold one binding to %s in %s: %v", runner.transport, roleID, tenantID, bindings)

		stdout, stderr, err = runner.Run(roleBindingAddCommand(tenantID, userID, roleID, "", false))
		require.Error(t, err, "[%s] adding a binding the user holds should fail: stdout=%s stderr=%s", runner.transport, stdout, stderr)

		missingRole := UniqueKey("rb-missing")
		stdout, stderr, err = runner.Run(roleBindingAddCommand(tenantID, userID, missingRole, "", false))
		require.Error(t, err, "[%s] adding a binding to an unknown role should fail: stdout=%s stderr=%s", runner.transport, stdout, stderr)

		// A binding into another tenant is refused even where the role
		// exists there: the tenant admin holds roles:assign in its own
		// tenant only. The other tenant and its role are real, so the
		// refusal is the cross-tenant rule, not a missing role.
		otherTenant, otherRole := crossTenantRoleFixture(t, runner)
		stdout, stderr, err = runner.Run(roleBindingAddCommand(tenantID, userID, otherRole, otherTenant, false))
		require.Error(t, err, "[%s] adding a binding to another tenant's existing role should fail: stdout=%s stderr=%s", runner.transport, stdout, stderr)

		bindings = listRoleBindings(t, runner, tenantID, userID)
		require.Equal(t, 1, countRoleBindings(bindings, roleID, ""),
			"[%s] the user should still hold exactly one binding to %s: %v", runner.transport, roleID, bindings)
		require.Zero(t, countRoleBindings(bindings, missingRole, ""),
			"[%s] the refused unknown role should not be bound: %v", runner.transport, bindings)
		require.Zero(t, countRoleBindings(bindings, otherRole, ""),
			"[%s] the refused other-tenant role should not be bound: %v", runner.transport, bindings)
		for _, b := range bindings {
			got, _ := b["tenantID"].(string)
			require.False(t, strings.EqualFold(got, otherTenant),
				"[%s] the refused other-tenant binding should not be stored: %v", runner.transport, bindings)
		}

		stdout, stderr, err = runner.Run(roleBindingRemoveCommand(tenantID, userID, roleID, true))
		require.NoError(t, err, "[%s] role-binding remove should succeed: stdout=%s stderr=%s", runner.transport, stdout, stderr)

		stdout, stderr, err = runner.Run(roleBindingRemoveCommand(tenantID, userID, roleID, false))
		require.Error(t, err, "[%s] removing a binding the user does not hold should fail: stdout=%s stderr=%s", runner.transport, stdout, stderr)

		bindings = listRoleBindings(t, runner, tenantID, userID)
		require.Zero(t, countRoleBindings(bindings, roleID, ""),
			"[%s] the removed binding to %s should be gone: %v", runner.transport, roleID, bindings)
	})
}
