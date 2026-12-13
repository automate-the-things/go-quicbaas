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

	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/test/integration/helpers"
)

func roleBindingRoleCreateCommand(tenantID, roleID string) CommandDef {
	return CommandDef{
		Name:           "iam role create " + roleID,
		Args:           []string{"iam", "role", "create", roleID, "--tenant", tenantID, "--name", "Role binding test role", "--output", "json"},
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

// TestIAMUserRoleBindingLifecycle lists, adds, removes and re-lists a user's
// role bindings through the CLI on every IAM transport, with the
// already-bound, unknown-role, other-tenant and not-bound refusals. gRPC and
// Unix leave add and remove unmapped, so there the test asserts the refusal
// of add and ends.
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

		// gRPC and unix map no grant for CreateRole, AddUserRoleBinding or
		// RemoveUserRoleBinding (pkg/api/grpc/authz_mapping.go): there the
		// role create and the binding writes are refused for having no
		// permission mapping, and the list, which is mapped, is served.
		if runner.transport == TransportGRPC || runner.transport == TransportUnix {
			roleID := UniqueKey("rb-role")
			expectGRPCUnmappedRefusal(t, runner, roleBindingRoleCreateCommand(tenantID, roleID))
			bindings := listRoleBindings(t, runner, tenantID, userID)
			require.Zero(t, countRoleBindings(bindings, roleID, ""),
				"[%s] a new user should hold no binding to %s: %v", runner.transport, roleID, bindings)
			expectGRPCUnmappedRefusal(t, runner, roleBindingAddCommand(tenantID, userID, roleID, "", false))
			expectGRPCUnmappedRefusal(t, runner, roleBindingRemoveCommand(tenantID, userID, roleID, false))
			return
		}

		var roleID string
		if runner.transport == TransportMCP {
			// MCP's IAM tools confine tenant_id to the caller's own tenant,
			// so the system admin cannot create a role in the test tenant
			// over MCP. The fixture role is created through REST; every
			// role-binding verb below still runs over MCP as the tenant admin.
			roleID = UniqueKey("rb-role")
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			baseURL := helpers.GetRESTEndpoints()[0]
			bearer, err := helpers.AuthSystemAdminContext(ctx, baseURL)
			require.NoError(t, err, "[%s] system admin login should succeed", runner.transport)
			require.NoError(t, helpers.CreateTenantRole(ctx, baseURL, tenantID, roleID, "Role binding test role", bearer),
				"[%s] fixture role create through REST should succeed", runner.transport)
		} else {
			stdout, stderr, err := runner.Run(roleBindingRoleCreateCommand(tenantID, UniqueKey("rb-role")))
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

		otherTenant := UniqueKey("rb-other")
		stdout, stderr, err = runner.Run(roleBindingAddCommand(tenantID, userID, roleID, otherTenant, false))
		require.Error(t, err, "[%s] adding a binding in another tenant should fail: stdout=%s stderr=%s", runner.transport, stdout, stderr)

		bindings = listRoleBindings(t, runner, tenantID, userID)
		require.Equal(t, 1, countRoleBindings(bindings, roleID, ""),
			"[%s] the user should still hold exactly one binding to %s: %v", runner.transport, roleID, bindings)
		require.Zero(t, countRoleBindings(bindings, missingRole, ""),
			"[%s] the refused unknown role should not be bound: %v", runner.transport, bindings)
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
