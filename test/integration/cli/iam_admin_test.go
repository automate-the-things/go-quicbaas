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
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// =============================================================================
// Helper Functions
// =============================================================================

// uniqueNumericUserIDSeq keeps two user IDs taken in the same nanosecond apart.
var uniqueNumericUserIDSeq atomic.Uint64

// uniqueNumericUserID returns a unique user ID in decimal form. Since #389 a
// user ID is a uint64 the API reads from a decimal string, so a prefixed text
// key is refused before the request does any work. The atomic sequence keeps
// two IDs taken in the same nanosecond apart.
func uniqueNumericUserID() string {
	return strconv.FormatUint(uint64(time.Now().UnixNano())+uniqueNumericUserIDSeq.Add(1), 10)
}

// createAssignmentJSON creates an admin assignment with --output json and returns
// the parsed JSON map. The caller is responsible for cleanup.
func createAssignmentJSON(t *testing.T, runner *TestRunner, userID, role, grantedBy string) map[string]interface{} {
	t.Helper()
	cmd := CommandDef{
		Name: fmt.Sprintf("iam admin assignment create %s %s json", userID, role),
		Args: []string{
			"iam", "admin", "assignment", "create",
			"--user", userID, "--role", role,
			"--granted-by", grantedBy, "--output", "json",
		},
		ExpectSuccess:  true,
		Timeout:        10 * time.Second,
		SkipTransports: iamTransportsToSkip,
	}
	stdout, stderr, err := runner.Run(cmd)
	require.NoError(t, err, "failed to create assignment: stdout=%s stderr=%s", stdout, stderr)

	var result map[string]interface{}
	require.NoError(t, json.Unmarshal([]byte(stdout), &result),
		"create assignment output should be valid JSON: %s", stdout)
	return result
}

// extractAssignmentID extracts the assignment ID from a JSON response map.
func extractAssignmentID(t *testing.T, result map[string]interface{}) string {
	t.Helper()
	id, ok := result["id"].(string)
	require.True(t, ok, "response should contain id as string, got: %v", result)
	require.NotEmpty(t, id, "assignment id should not be empty")
	return id
}

// deleteAssignment deletes an admin assignment (best-effort cleanup).
func deleteAssignment(t *testing.T, runner *TestRunner, assignmentID string) {
	t.Helper()
	cmd := IAMAdminAssignmentDeleteCommand(assignmentID)
	_, _, _ = runner.Run(cmd)
}

// impersonationStartCommand returns the command that starts an impersonation
// session of targetUserID in tenantID with --output json.
func impersonationStartCommand(targetUserID, tenantID, reason string) CommandDef {
	return CommandDef{
		Name: fmt.Sprintf("iam admin impersonate start as %s json", targetUserID),
		Args: []string{
			"iam", "admin", "impersonate", "start",
			"--target-user-id", targetUserID,
			"--tenant-id", tenantID, "--reason", reason, "--output", "json",
		},
		ExpectSuccess:  true,
		Timeout:        10 * time.Second,
		SkipTransports: iamTransportsToSkip,
	}
}

// startImpersonationJSON starts an impersonation session with --output json and
// returns the parsed JSON map. The caller is responsible for cleanup.
//
// There is deliberately NO admin_user_id argument: the acting admin is the
// AUTHENTICATED caller behind the runner's credential, resolved server-side
// (go-quicbaas#383). The runner authenticates as the integration cluster's
// firstboot super_admin (the admin.crt identity), which already holds
// user:impersonate, so no test-created assignment is needed — and none
// could name a different actor if it tried.
func startImpersonationJSON(t *testing.T, runner *TestRunner, targetUserID, tenantID, reason string) map[string]interface{} {
	t.Helper()
	cmd := impersonationStartCommand(targetUserID, tenantID, reason)
	stdout, stderr, err := runner.Run(cmd)
	require.NoError(t, err, "failed to start impersonation: stdout=%s stderr=%s", stdout, stderr)

	var result map[string]interface{}
	require.NoError(t, json.Unmarshal([]byte(stdout), &result),
		"impersonate start output should be valid JSON: %s", stdout)
	return result
}

// extractSessionID extracts the session ID from a JSON response map.
// The ImpersonationSession struct serializes the field as "id" (json:"id").
func extractSessionID(t *testing.T, result map[string]interface{}) string {
	t.Helper()
	id, ok := result["id"].(string)
	require.True(t, ok, "response should contain id as string, got: %v", result)
	require.NotEmpty(t, id, "id should not be empty")
	return id
}

// endImpersonation ends an impersonation session (best-effort cleanup).
func endImpersonation(t *testing.T, runner *TestRunner, sessionID string) {
	t.Helper()
	cmd := IAMAdminImpersonateEndCommand(sessionID)
	_, _, _ = runner.Run(cmd)
}

// =============================================================================
// Assignment Lifecycle Tests
// =============================================================================

// TestIAMAdminAssignmentLifecycle tests the full CRUD lifecycle for admin
// role assignments: create, get, update, list, and delete.
func TestIAMAdminAssignmentLifecycle(t *testing.T) {
	RunForTransports(t, "IAMAdminAssignmentLifecycle", iamTransportsToSkip, func(t *testing.T, runner *TestRunner) {
		if !runner.RequireIAMAvailable() {
			return
		}

		userID := uniqueNumericUserID()
		role := "tenant_admin"
		grantedBy := "admin"

		// gRPC refuses the unmapped assignment verbs; the lifecycle ends there.
		if expectGRPCUnmappedRefusal(t, runner, IAMAdminAssignmentCreateCommand(userID, role, grantedBy, nil)) {
			return
		}

		// Create assignment via JSON to capture ID
		result := createAssignmentJSON(t, runner, userID, role, grantedBy)
		assignmentID := extractAssignmentID(t, result)

		defer deleteAssignment(t, runner, assignmentID)

		// Get assignment and verify details
		getCmd := IAMAdminAssignmentGetCommand(assignmentID)
		stdout, _, err := runner.Run(getCmd)
		require.NoError(t, err, "get assignment should succeed")
		assert.Contains(t, stdout, assignmentID, "get output should contain assignment ID")
		assert.Contains(t, stdout, userID, "get output should contain user ID")

		// Update role
		updatedRole := "policy_admin"
		updateCmd := IAMAdminAssignmentUpdateCommand(assignmentID, updatedRole)
		stdout, _, err = runner.Run(updateCmd)
		require.NoError(t, err, "update assignment should succeed")
		assert.Contains(t, stdout, assignmentID, "update output should contain assignment ID")

		// List assignments and verify presence
		listCmd := IAMAdminAssignmentListCommand()
		stdout, _, err = runner.Run(listCmd)
		require.NoError(t, err, "list assignments should succeed")
		assert.Contains(t, stdout, assignmentID, "list output should contain assignment ID")

		// Delete assignment
		deleteCmd := IAMAdminAssignmentDeleteCommand(assignmentID)
		stdout, _, err = runner.Run(deleteCmd)
		require.NoError(t, err, "delete assignment should succeed")
		assert.Contains(t, stdout, assignmentID, "delete output should confirm assignment ID")

		// Verify get after delete fails
		getAfterDeleteCmd := CommandDef{
			Name:           fmt.Sprintf("iam admin assignment get %s after delete", assignmentID),
			Args:           []string{"iam", "admin", "assignment", "get", "--assignment-id", assignmentID},
			ExpectSuccess:  false,
			Timeout:        10 * time.Second,
			SkipTransports: iamTransportsToSkip,
		}
		_, _, err = runner.Run(getAfterDeleteCmd)
		assert.Error(t, err, "get after delete should fail")
	})
}

// TestIAMAdminAssignmentCreate tests creating a tenant_admin assignment
// and verifying the output contains expected fields.
func TestIAMAdminAssignmentCreate(t *testing.T) {
	RunForTransports(t, "IAMAdminAssignmentCreate", iamTransportsToSkip, func(t *testing.T, runner *TestRunner) {
		if !runner.RequireIAMAvailable() {
			return
		}

		userID := uniqueNumericUserID()
		role := "tenant_admin"
		grantedBy := "admin"

		createCmd := IAMAdminAssignmentCreateCommand(userID, role, grantedBy, nil)
		if expectGRPCUnmappedRefusal(t, runner, createCmd) {
			return
		}
		stdout, _, err := runner.Run(createCmd)
		require.NoError(t, err, "create assignment should succeed")
		assert.Contains(t, stdout, userID, "output should contain user ID")

		// Clean up: extract ID from JSON create for deletion
		result := createAssignmentJSON(t, runner, uniqueNumericUserID(), role, grantedBy)
		cleanupID := extractAssignmentID(t, result)
		defer deleteAssignment(t, runner, cleanupID)
	})
}

// TestIAMAdminAssignmentCreateJSON tests creating an assignment with --output json
// and verifying the response is valid JSON with an assignment ID.
func TestIAMAdminAssignmentCreateJSON(t *testing.T) {
	RunForTransports(t, "IAMAdminAssignmentCreateJSON", iamTransportsToSkip, func(t *testing.T, runner *TestRunner) {
		if !runner.RequireIAMAvailable() {
			return
		}

		userID := uniqueNumericUserID()
		role := "user_admin"
		grantedBy := "admin"

		if expectGRPCUnmappedRefusal(t, runner, IAMAdminAssignmentCreateCommand(userID, role, grantedBy, nil)) {
			return
		}
		result := createAssignmentJSON(t, runner, userID, role, grantedBy)
		assignmentID := extractAssignmentID(t, result)
		defer deleteAssignment(t, runner, assignmentID)

		// Verify JSON response contains expected fields
		assert.NotEmpty(t, result["id"], "JSON response should have id field")
		assert.Equal(t, userID, result["user_id"], "JSON response should have correct user_id")
	})
}

// TestIAMAdminAssignmentCreateWithPermissions tests creating an assignment
// with explicit permissions using the --permissions flag.
func TestIAMAdminAssignmentCreateWithPermissions(t *testing.T) {
	RunForTransports(t, "IAMAdminAssignmentCreateWithPermissions", iamTransportsToSkip, func(t *testing.T, runner *TestRunner) {
		if !runner.RequireIAMAvailable() {
			return
		}

		userID := uniqueNumericUserID()
		role := "tenant_admin"
		grantedBy := "admin"

		cmd := CommandDef{
			Name: "iam admin assignment create with permissions",
			Args: []string{
				"iam", "admin", "assignment", "create",
				"--user", userID, "--role", role,
				"--granted-by", grantedBy,
				"--permissions", "user:create,user:read",
				"--output", "json",
			},
			ExpectSuccess:  true,
			Timeout:        10 * time.Second,
			SkipTransports: iamTransportsToSkip,
		}
		if expectGRPCUnmappedRefusal(t, runner, cmd) {
			return
		}
		stdout, stderr, err := runner.Run(cmd)
		require.NoError(t, err, "create with permissions should succeed: stdout=%s stderr=%s", stdout, stderr)

		var result map[string]interface{}
		require.NoError(t, json.Unmarshal([]byte(stdout), &result),
			"output should be valid JSON: %s", stdout)

		assignmentID := extractAssignmentID(t, result)
		defer deleteAssignment(t, runner, assignmentID)

		assert.NotEmpty(t, assignmentID, "assignment should have an ID")
	})
}

// TestIAMAdminAssignmentGet tests creating an assignment and then retrieving it
// to verify all details are returned correctly.
func TestIAMAdminAssignmentGet(t *testing.T) {
	RunForTransports(t, "IAMAdminAssignmentGet", iamTransportsToSkip, func(t *testing.T, runner *TestRunner) {
		if !runner.RequireIAMAvailable() {
			return
		}

		userID := uniqueNumericUserID()
		role := "policy_admin"
		grantedBy := "admin"

		if expectGRPCUnmappedRefusal(t, runner, IAMAdminAssignmentCreateCommand(userID, role, grantedBy, nil)) {
			return
		}
		result := createAssignmentJSON(t, runner, userID, role, grantedBy)
		assignmentID := extractAssignmentID(t, result)
		defer deleteAssignment(t, runner, assignmentID)

		getCmd := IAMAdminAssignmentGetCommand(assignmentID)
		stdout, _, err := runner.Run(getCmd)
		require.NoError(t, err, "get assignment should succeed")
		assert.Contains(t, stdout, assignmentID, "get output should contain assignment ID")
		assert.Contains(t, stdout, userID, "get output should contain user ID")
	})
}

// TestIAMAdminAssignmentGetJSON tests retrieving an assignment with --output json
// and verifying the JSON structure.
func TestIAMAdminAssignmentGetJSON(t *testing.T) {
	RunForTransports(t, "IAMAdminAssignmentGetJSON", iamTransportsToSkip, func(t *testing.T, runner *TestRunner) {
		if !runner.RequireIAMAvailable() {
			return
		}

		userID := uniqueNumericUserID()
		role := "audit_admin"
		grantedBy := "admin"

		if expectGRPCUnmappedRefusal(t, runner, IAMAdminAssignmentCreateCommand(userID, role, grantedBy, nil)) {
			return
		}
		createResult := createAssignmentJSON(t, runner, userID, role, grantedBy)
		assignmentID := extractAssignmentID(t, createResult)
		defer deleteAssignment(t, runner, assignmentID)

		getCmd := CommandDef{
			Name:           fmt.Sprintf("iam admin assignment get %s json", assignmentID),
			Args:           []string{"iam", "admin", "assignment", "get", "--assignment-id", assignmentID, "--output", "json"},
			ExpectSuccess:  true,
			Timeout:        10 * time.Second,
			SkipTransports: iamTransportsToSkip,
		}
		stdout, _, err := runner.Run(getCmd)
		require.NoError(t, err, "get assignment JSON should succeed")

		var result map[string]interface{}
		require.NoError(t, json.Unmarshal([]byte(stdout), &result),
			"get output should be valid JSON: %s", stdout)
		assert.Equal(t, assignmentID, result["id"], "JSON id should match")
		assert.Equal(t, userID, result["user_id"], "JSON user_id should match")
	})
}

// TestIAMAdminAssignmentUpdate tests updating an assignment's role and verifying
// the change is reflected in subsequent get operations.
func TestIAMAdminAssignmentUpdate(t *testing.T) {
	RunForTransports(t, "IAMAdminAssignmentUpdate", iamTransportsToSkip, func(t *testing.T, runner *TestRunner) {
		if !runner.RequireIAMAvailable() {
			return
		}

		userID := uniqueNumericUserID()
		initialRole := "tenant_admin"
		updatedRole := "policy_admin"
		grantedBy := "admin"

		if expectGRPCUnmappedRefusal(t, runner, IAMAdminAssignmentCreateCommand(userID, initialRole, grantedBy, nil)) {
			return
		}
		result := createAssignmentJSON(t, runner, userID, initialRole, grantedBy)
		assignmentID := extractAssignmentID(t, result)
		defer deleteAssignment(t, runner, assignmentID)

		// Update role
		updateCmd := IAMAdminAssignmentUpdateCommand(assignmentID, updatedRole)
		stdout, _, err := runner.Run(updateCmd)
		require.NoError(t, err, "update assignment should succeed")
		assert.Contains(t, stdout, assignmentID, "update output should contain assignment ID")

		// Verify update via get
		getCmd := CommandDef{
			Name:           fmt.Sprintf("iam admin assignment get %s after update", assignmentID),
			Args:           []string{"iam", "admin", "assignment", "get", "--assignment-id", assignmentID, "--output", "json"},
			ExpectSuccess:  true,
			Timeout:        10 * time.Second,
			SkipTransports: iamTransportsToSkip,
		}
		stdout, _, err = runner.Run(getCmd)
		require.NoError(t, err, "get after update should succeed")

		var getResult map[string]interface{}
		require.NoError(t, json.Unmarshal([]byte(stdout), &getResult),
			"get output should be valid JSON: %s", stdout)
		assert.Equal(t, assignmentID, getResult["id"], "id should be unchanged after update")
	})
}

// TestIAMAdminAssignmentUpdateDeactivate tests deactivating an assignment
// by setting --active=false.
func TestIAMAdminAssignmentUpdateDeactivate(t *testing.T) {
	RunForTransports(t, "IAMAdminAssignmentUpdateDeactivate", iamTransportsToSkip, func(t *testing.T, runner *TestRunner) {
		if !runner.RequireIAMAvailable() {
			return
		}

		userID := uniqueNumericUserID()
		role := "tenant_admin"
		grantedBy := "admin"

		if expectGRPCUnmappedRefusal(t, runner, IAMAdminAssignmentCreateCommand(userID, role, grantedBy, nil)) {
			return
		}
		result := createAssignmentJSON(t, runner, userID, role, grantedBy)
		assignmentID := extractAssignmentID(t, result)
		defer deleteAssignment(t, runner, assignmentID)

		// Deactivate assignment
		deactivateCmd := CommandDef{
			Name: fmt.Sprintf("iam admin assignment update %s deactivate", assignmentID),
			Args: []string{
				"iam", "admin", "assignment", "update", "--assignment-id", assignmentID,
				"--active=false",
			},
			ExpectSuccess:  true,
			Timeout:        10 * time.Second,
			SkipTransports: iamTransportsToSkip,
		}
		stdout, _, err := runner.Run(deactivateCmd)
		require.NoError(t, err, "deactivate assignment should succeed")
		assert.Contains(t, stdout, assignmentID, "deactivate output should contain assignment ID")

		// Verify via get JSON
		getCmd := CommandDef{
			Name:           fmt.Sprintf("iam admin assignment get %s after deactivate", assignmentID),
			Args:           []string{"iam", "admin", "assignment", "get", "--assignment-id", assignmentID, "--output", "json"},
			ExpectSuccess:  true,
			Timeout:        10 * time.Second,
			SkipTransports: iamTransportsToSkip,
		}
		stdout, _, err = runner.Run(getCmd)
		require.NoError(t, err, "get after deactivate should succeed")

		var getResult map[string]interface{}
		require.NoError(t, json.Unmarshal([]byte(stdout), &getResult),
			"get output should be valid JSON: %s", stdout)
		assert.Equal(t, false, getResult["active"], "assignment should be inactive after deactivation")
	})
}

// TestIAMAdminAssignmentDelete tests creating and then deleting an assignment,
// verifying that a subsequent get fails.
func TestIAMAdminAssignmentDelete(t *testing.T) {
	RunForTransports(t, "IAMAdminAssignmentDelete", iamTransportsToSkip, func(t *testing.T, runner *TestRunner) {
		if !runner.RequireIAMAvailable() {
			return
		}

		userID := uniqueNumericUserID()
		role := "read_only"
		grantedBy := "admin"

		if expectGRPCUnmappedRefusal(t, runner, IAMAdminAssignmentCreateCommand(userID, role, grantedBy, nil)) {
			return
		}
		result := createAssignmentJSON(t, runner, userID, role, grantedBy)
		assignmentID := extractAssignmentID(t, result)

		// Delete assignment
		deleteCmd := IAMAdminAssignmentDeleteCommand(assignmentID)
		stdout, _, err := runner.Run(deleteCmd)
		require.NoError(t, err, "delete assignment should succeed")
		assert.Contains(t, stdout, assignmentID, "delete output should confirm assignment ID")

		// Verify get after delete fails
		getCmd := CommandDef{
			Name:           fmt.Sprintf("iam admin assignment get %s after delete", assignmentID),
			Args:           []string{"iam", "admin", "assignment", "get", "--assignment-id", assignmentID},
			ExpectSuccess:  false,
			Timeout:        10 * time.Second,
			SkipTransports: iamTransportsToSkip,
		}
		_, _, err = runner.Run(getCmd)
		assert.Error(t, err, "get after delete should fail with not found")
	})
}

// TestIAMAdminAssignmentList tests creating multiple assignments and verifying
// both appear in the list output.
func TestIAMAdminAssignmentList(t *testing.T) {
	RunForTransports(t, "IAMAdminAssignmentList", iamTransportsToSkip, func(t *testing.T, runner *TestRunner) {
		if !runner.RequireIAMAvailable() {
			return
		}

		userID1 := uniqueNumericUserID()
		userID2 := uniqueNumericUserID()
		grantedBy := "admin"

		if expectGRPCUnmappedRefusal(t, runner, IAMAdminAssignmentCreateCommand(userID1, "tenant_admin", grantedBy, nil)) {
			return
		}
		result1 := createAssignmentJSON(t, runner, userID1, "tenant_admin", grantedBy)
		assignmentID1 := extractAssignmentID(t, result1)
		defer deleteAssignment(t, runner, assignmentID1)

		result2 := createAssignmentJSON(t, runner, userID2, "policy_admin", grantedBy)
		assignmentID2 := extractAssignmentID(t, result2)
		defer deleteAssignment(t, runner, assignmentID2)

		// List all assignments
		listCmd := IAMAdminAssignmentListCommand()
		stdout, _, err := runner.Run(listCmd)
		require.NoError(t, err, "list assignments should succeed")
		assert.Contains(t, stdout, assignmentID1, "list output should contain first assignment")
		assert.Contains(t, stdout, assignmentID2, "list output should contain second assignment")
	})
}

// TestIAMAdminAssignmentListActiveOnly tests listing assignments with the
// --active-only flag, verifying deactivated assignments are excluded.
func TestIAMAdminAssignmentListActiveOnly(t *testing.T) {
	RunForTransports(t, "IAMAdminAssignmentListActiveOnly", iamTransportsToSkip, func(t *testing.T, runner *TestRunner) {
		if !runner.RequireIAMAvailable() {
			return
		}

		activeUserID := uniqueNumericUserID()
		inactiveUserID := uniqueNumericUserID()
		grantedBy := "admin"

		// Create active assignment
		if expectGRPCUnmappedRefusal(t, runner, IAMAdminAssignmentCreateCommand(activeUserID, "tenant_admin", grantedBy, nil)) {
			return
		}
		activeResult := createAssignmentJSON(t, runner, activeUserID, "tenant_admin", grantedBy)
		activeID := extractAssignmentID(t, activeResult)
		defer deleteAssignment(t, runner, activeID)

		// Create assignment and deactivate it
		inactiveResult := createAssignmentJSON(t, runner, inactiveUserID, "policy_admin", grantedBy)
		inactiveID := extractAssignmentID(t, inactiveResult)
		defer deleteAssignment(t, runner, inactiveID)

		deactivateCmd := CommandDef{
			Name: fmt.Sprintf("deactivate assignment %s", inactiveID),
			Args: []string{
				"iam", "admin", "assignment", "update", "--assignment-id", inactiveID,
				"--active=false",
			},
			ExpectSuccess:  true,
			Timeout:        10 * time.Second,
			SkipTransports: iamTransportsToSkip,
		}
		_, _, err := runner.Run(deactivateCmd)
		require.NoError(t, err, "deactivate should succeed")

		// List with --active-only
		listCmd := CommandDef{
			Name:           "iam admin assignment list active-only",
			Args:           []string{"iam", "admin", "assignment", "list", "--active-only"},
			ExpectSuccess:  true,
			Timeout:        15 * time.Second,
			SkipTransports: iamTransportsToSkip,
		}
		stdout, _, err := runner.Run(listCmd)
		require.NoError(t, err, "list active-only should succeed")
		assert.Contains(t, stdout, activeID, "active-only list should contain the active assignment")
		assert.NotContains(t, stdout, inactiveID, "active-only list should not contain the deactivated assignment")
	})
}

// TestIAMAdminAssignmentCreateInvalidRole tests that creating an assignment
// with an invalid role returns an error.
func TestIAMAdminAssignmentCreateInvalidRole(t *testing.T) {
	RunForTransports(t, "IAMAdminAssignmentCreateInvalidRole", iamTransportsToSkip, func(t *testing.T, runner *TestRunner) {
		if !runner.RequireIAMAvailable() {
			return
		}

		userID := uniqueNumericUserID()
		invalidRole := "nonexistent_role"
		grantedBy := "admin"

		cmd := CommandDef{
			Name: "iam admin assignment create invalid role",
			Args: []string{
				"iam", "admin", "assignment", "create",
				"--user", userID, "--role", invalidRole,
				"--granted-by", grantedBy,
			},
			ExpectSuccess:  false,
			Timeout:        10 * time.Second,
			SkipTransports: iamTransportsToSkip,
		}
		_, stderr, err := runner.Run(cmd)
		assert.Error(t, err, "create with invalid role should fail")
		assert.NotEmpty(t, stderr, "stderr should contain an error message for invalid role")
	})
}

// TestIAMAdminAssignmentGetNonExistent tests that getting a nonexistent
// assignment returns an appropriate error.
func TestIAMAdminAssignmentGetNonExistent(t *testing.T) {
	RunForTransports(t, "IAMAdminAssignmentGetNonExistent", iamTransportsToSkip, func(t *testing.T, runner *TestRunner) {
		if !runner.RequireIAMAvailable() {
			return
		}

		nonExistentID := UniqueKey("nonexistent-assignment")
		cmd := CommandDef{
			Name:           fmt.Sprintf("iam admin assignment get %s nonexistent", nonExistentID),
			Args:           []string{"iam", "admin", "assignment", "get", "--assignment-id", nonExistentID},
			ExpectSuccess:  false,
			Timeout:        10 * time.Second,
			SkipTransports: iamTransportsToSkip,
		}
		_, _, err := runner.Run(cmd)
		assert.Error(t, err, "get nonexistent assignment should fail")
	})
}

// requireNotFound requires a refusal whose error or output says the
// assignment was not found: another tenant's assignment is hidden, not
// forbidden, so its existence is not disclosed.
func requireNotFound(t *testing.T, err error, out string) {
	t.Helper()
	require.Error(t, err, "expected a not-found refusal: %s", out)
	text := strings.ToLower(err.Error() + " " + out)
	require.True(t,
		strings.Contains(text, "not found") || strings.Contains(text, "not_found") || strings.Contains(text, "notfound"),
		"expected a not-found refusal, got: %s", text)
}

// requireCrossTenantRefused requires a refusal naming FORBIDDEN or
// PermissionDenied: a tenant admin naming a tenant other than its own.
func requireCrossTenantRefused(t *testing.T, err error, out string) {
	t.Helper()
	require.Error(t, err, "expected a forbidden refusal: %s", out)
	text := err.Error() + " " + out
	require.True(t,
		strings.Contains(text, "FORBIDDEN") || strings.Contains(text, "PermissionDenied"),
		"expected FORBIDDEN or PermissionDenied, got: %s", text)
}

// TestIAMAdminAssignmentCrossTenant proves, end to end through the CLI, that
// a tenant admin's assignments stay in its tenant: another tenant's admin
// can neither see, change nor delete them, and neither admin can scope an
// assignment to a tenant other than its own (#2861).
func TestIAMAdminAssignmentCrossTenant(t *testing.T) {
	RunForTransports(t, "IAMAdminAssignmentCrossTenant", iamTransportsToSkip, func(t *testing.T, runner *TestRunner) {
		if !runner.RequireIAMAvailable() {
			return
		}

		tenantA := UniqueKey("asga")
		tenantB := UniqueKey("asgb")
		runner.ActAsTenantAdmin(tenantA)
		userID := uniqueNumericUserID()

		// gRPC and unix refuse the admin-assignment RPCs until their grants
		// are named (#2861 finding 1).
		if expectGRPCUnmappedRefusal(t, runner, IAMAdminAssignmentCreateCommand(userID, "tenant_admin", "admin", []string{tenantA})) {
			return
		}

		createCmd := IAMAdminAssignmentCreateCommand(userID, "tenant_admin", "admin", []string{tenantA})
		createCmd.Name += " json"
		createCmd.Args = append(createCmd.Args, "--output", "json")
		stdout, stderr, err := runner.Run(createCmd)
		require.NoError(t, err, "owner create should succeed: stdout=%s stderr=%s", stdout, stderr)
		var created map[string]interface{}
		require.NoError(t, json.Unmarshal([]byte(stdout), &created),
			"create output should be valid JSON: %s", stdout)
		id := extractAssignmentID(t, created)
		defer deleteAssignment(t, runner, id)

		other := NewTestRunner(t, runner.transport, runner.address)
		require.NoError(t, other.Authenticate())
		other.ActAsTenantAdmin(tenantB)

		// (a) another tenant's admin cannot see the assignment.
		stdout, stderr, err = other.Run(IAMAdminAssignmentGetCommand(id))
		requireNotFound(t, err, stdout+stderr)
		assert.NotContains(t, stdout+stderr, userID, "another tenant's get must not disclose the assignment")

		// (b) nor update it.
		stdout, stderr, err = other.Run(IAMAdminAssignmentUpdateCommand(id, "policy_admin"))
		requireNotFound(t, err, stdout+stderr)

		// (c) nor delete it; the owner still reads it afterwards.
		stdout, stderr, err = other.Run(IAMAdminAssignmentDeleteCommand(id))
		requireNotFound(t, err, stdout+stderr)
		stdout, stderr, err = runner.Run(IAMAdminAssignmentGetCommand(id))
		require.NoError(t, err, "owner get after the other tenant's delete should succeed: stdout=%s stderr=%s", stdout, stderr)
		assert.Contains(t, stdout, id, "owner get should still return the assignment")

		// (d) another tenant's admin cannot create an assignment scoped to
		// the owner's tenant.
		stdout, stderr, err = other.Run(IAMAdminAssignmentCreateCommand(userID, "tenant_admin", "admin", []string{tenantA}))
		requireCrossTenantRefused(t, err, stdout+stderr)

		// (e) the owner cannot rescope its assignment into another tenant.
		rescope := IAMAdminAssignmentUpdateCommand(id, "tenant_admin")
		rescope.Name += " to " + tenantB
		rescope.Args = append(rescope.Args, "--tenant-ids", tenantB)
		stdout, stderr, err = runner.Run(rescope)
		requireCrossTenantRefused(t, err, stdout+stderr)

		// (f) only the owner's list shows the assignment.
		stdout, stderr, err = other.Run(IAMAdminAssignmentListCommand())
		require.NoError(t, err, "other tenant's list should succeed: stdout=%s stderr=%s", stdout, stderr)
		assert.NotContains(t, stdout, id, "another tenant's list must not show the assignment")
		stdout, stderr, err = runner.Run(IAMAdminAssignmentListCommand())
		require.NoError(t, err, "owner list should succeed: stdout=%s stderr=%s", stdout, stderr)
		assert.Contains(t, stdout, id, "owner list should show the assignment")
	})
}

// =============================================================================
// Check Permission Tests
// =============================================================================

// TestIAMAdminCheckPermission tests checking a permission for a user and
// verifying the response contains permission check results.
func TestIAMAdminCheckPermission(t *testing.T) {
	RunForTransports(t, "IAMAdminCheckPermission", iamTransportsToSkip, func(t *testing.T, runner *TestRunner) {
		if !runner.RequireIAMAvailable() {
			return
		}

		userID := uniqueNumericUserID()
		permission := "user:read"
		grantedBy := "admin"

		// Create an assignment so the user has a role
		if expectGRPCUnmappedRefusal(t, runner, IAMAdminAssignmentCreateCommand(userID, "tenant_admin", grantedBy, nil)) {
			return
		}
		result := createAssignmentJSON(t, runner, userID, "tenant_admin", grantedBy)
		assignmentID := extractAssignmentID(t, result)
		defer deleteAssignment(t, runner, assignmentID)

		// Check permission
		checkCmd := IAMAdminCheckPermissionCommand(userID, permission)
		stdout, _, err := runner.Run(checkCmd)
		require.NoError(t, err, "check-permission should succeed")
		assert.Contains(t, stdout, userID, "check output should contain user ID")
	})
}

// TestIAMAdminCheckPermissionWithTenant tests checking a permission with a
// specific tenant scope using the --tenant flag.
func TestIAMAdminCheckPermissionWithTenant(t *testing.T) {
	RunForTransports(t, "IAMAdminCheckPermissionWithTenant", iamTransportsToSkip, func(t *testing.T, runner *TestRunner) {
		if !runner.RequireIAMAvailable() {
			return
		}

		userID := uniqueNumericUserID()
		tenantID := UniqueKey("checkperm-tenant")
		permission := "user:create"
		grantedBy := "admin"

		// Create an assignment with tenant scope
		if expectGRPCUnmappedRefusal(t, runner, IAMAdminAssignmentCreateCommand(userID, "tenant_admin", grantedBy, nil)) {
			return
		}
		result := createAssignmentJSON(t, runner, userID, "tenant_admin", grantedBy)
		assignmentID := extractAssignmentID(t, result)
		defer deleteAssignment(t, runner, assignmentID)

		// Check permission with tenant
		checkCmd := IAMAdminCheckPermissionWithTenantCommand(userID, permission, tenantID)
		stdout, _, err := runner.Run(checkCmd)
		require.NoError(t, err, "check-permission with tenant should succeed")
		assert.Contains(t, stdout, userID, "check output should contain user ID")
	})
}

// TestIAMAdminCheckPermissionWithResource tests checking a permission with
// --resource-type and --resource-id flags for fine-grained resource access checks.
func TestIAMAdminCheckPermissionWithResource(t *testing.T) {
	RunForTransports(t, "IAMAdminCheckPermissionWithResource", iamTransportsToSkip, func(t *testing.T, runner *TestRunner) {
		if !runner.RequireIAMAvailable() {
			return
		}

		userID := uniqueNumericUserID()
		permission := "document:read"
		resourceType := "document"
		resourceID := UniqueKey("resource")
		grantedBy := "admin"

		// Create an assignment so the user has a role
		if expectGRPCUnmappedRefusal(t, runner, IAMAdminAssignmentCreateCommand(userID, "tenant_admin", grantedBy, nil)) {
			return
		}
		result := createAssignmentJSON(t, runner, userID, "tenant_admin", grantedBy)
		assignmentID := extractAssignmentID(t, result)
		defer deleteAssignment(t, runner, assignmentID)

		// Check permission with resource type and ID
		checkCmd := CommandDef{
			Name: fmt.Sprintf("iam admin check-permission %s %s resource", userID, permission),
			Args: []string{
				"iam", "admin", "check-permission",
				"--user-id", userID, "--permission", permission,
				"--resource-type", resourceType, "--resource-id", resourceID,
			},
			ExpectSuccess:  true,
			Timeout:        10 * time.Second,
			SkipTransports: iamTransportsToSkip,
		}
		stdout, _, err := runner.Run(checkCmd)
		require.NoError(t, err, "check-permission with resource should succeed")
		assert.Contains(t, stdout, userID, "check output should contain user ID")
	})
}

// =============================================================================
// Impersonate Tests
// =============================================================================

// TestIAMAdminImpersonateStart tests starting an impersonation session and
// verifying a session ID is returned.
func TestIAMAdminImpersonateStart(t *testing.T) {
	RunForTransports(t, "IAMAdminImpersonateStart", iamTransportsToSkip, func(t *testing.T, runner *TestRunner) {
		if !runner.RequireIAMAvailable() {
			return
		}

		tenantID, targetUserID := createImpersonationTarget(t, runner, "impersonate")
		// The target's tenant refused the system admin (tenant isolation).
		if targetUserID == "" {
			return
		}
		reason := "integration test impersonation"

		// No test-created admin assignment: the authenticated caller (the
		// runner's firstboot super_admin credential) already holds
		// user:impersonate, and the actor can no longer be named by the
		// request (go-quicbaas#383).
		// REST refuses impersonation of a user in another tenant.
		if expectCrossTenantRefusal(t, runner, impersonationStartCommand(targetUserID, tenantID, reason), TransportREST) {
			return
		}
		result := startImpersonationJSON(t, runner, targetUserID, tenantID, reason)
		sessionID := extractSessionID(t, result)
		defer endImpersonation(t, runner, sessionID)

		assert.NotEmpty(t, sessionID, "impersonation session should have a session ID")
		assert.Equal(t, targetUserID, result["target_user_id"],
			"response should contain the target user ID")

		// The recorded actor is the AUTHENTICATED caller, resolved
		// server-side — never a client-chosen value, and never the target.
		// The CLI serializes the session's acting admin as "user_id"
		// (ImpersonationSession.AdminID json:"user_id").
		actor, _ := result["user_id"].(string)
		assert.NotEmpty(t, actor, "session must record the authenticated caller as the acting admin")
		assert.NotEqual(t, targetUserID, actor, "the acting admin must not be the impersonation target")
	})
}

// TestIAMAdminImpersonateEnd tests starting and then ending an impersonation
// session, verifying the session is terminated successfully.
func TestIAMAdminImpersonateEnd(t *testing.T) {
	RunForTransports(t, "IAMAdminImpersonateEnd", iamTransportsToSkip, func(t *testing.T, runner *TestRunner) {
		if !runner.RequireIAMAvailable() {
			return
		}

		tenantID, targetUserID := createImpersonationTarget(t, runner, "end-impersonate")
		// The target's tenant refused the system admin (tenant isolation).
		if targetUserID == "" {
			return
		}
		reason := "integration test end impersonation"

		// The authenticated caller is already privileged (#383).
		// REST refuses impersonation of a user in another tenant.
		if expectCrossTenantRefusal(t, runner, impersonationStartCommand(targetUserID, tenantID, reason), TransportREST) {
			return
		}
		result := startImpersonationJSON(t, runner, targetUserID, tenantID, reason)
		sessionID := extractSessionID(t, result)

		// End the impersonation session
		endCmd := IAMAdminImpersonateEndCommand(sessionID)
		stdout, _, err := runner.Run(endCmd)
		require.NoError(t, err, "end impersonation should succeed")
		assert.Contains(t, stdout, sessionID, "end output should confirm session ID")
	})
}

// TestIAMAdminImpersonateList tests listing active impersonation sessions
// for an admin user.
func TestIAMAdminImpersonateList(t *testing.T) {
	RunForTransports(t, "IAMAdminImpersonateList", iamTransportsToSkip, func(t *testing.T, runner *TestRunner) {
		if !runner.RequireIAMAvailable() {
			return
		}

		tenantID, targetUserID := createImpersonationTarget(t, runner, "list-impersonate")
		// The target's tenant refused the system admin (tenant isolation).
		if targetUserID == "" {
			return
		}
		reason := "integration test list impersonations"

		// Start a session so the list has something to return. The actor
		// is the authenticated caller (#383), so list by the id the
		// session actually recorded rather than a client-chosen one.
		// REST refuses impersonation of a user in another tenant.
		if expectCrossTenantRefusal(t, runner, impersonationStartCommand(targetUserID, tenantID, reason), TransportREST) {
			return
		}
		result := startImpersonationJSON(t, runner, targetUserID, tenantID, reason)
		sessionID := extractSessionID(t, result)
		defer endImpersonation(t, runner, sessionID)

		// The CLI serializes the acting admin as "user_id"
		// (ImpersonationSession.AdminID json:"user_id").
		actorID, _ := result["user_id"].(string)
		require.NotEmpty(t, actorID, "session must record the authenticated caller as the acting admin")

		// List impersonation sessions for the acting admin (the caller).
		listCmd := IAMAdminImpersonateListCommand(actorID)
		stdout, _, err := runner.Run(listCmd)
		require.NoError(t, err, "list impersonations should succeed")
		assert.Contains(t, stdout, sessionID, "list output should contain the active session ID")
		// Table output truncates long user IDs, so check for a short prefix.
		targetPrefix := targetUserID
		if len(targetPrefix) > 15 {
			targetPrefix = targetPrefix[:15]
		}
		assert.Contains(t, stdout, targetPrefix, "list output should contain target user ID (or prefix)")
	})
}

// TestIAMAdminImpersonateEndNonExistent tests that ending a nonexistent
// impersonation session returns an appropriate error.
func TestIAMAdminImpersonateEndNonExistent(t *testing.T) {
	RunForTransports(t, "IAMAdminImpersonateEndNonExistent", iamTransportsToSkip, func(t *testing.T, runner *TestRunner) {
		if !runner.RequireIAMAvailable() {
			return
		}

		nonExistentSessionID := UniqueKey("nonexistent-session")
		cmd := CommandDef{
			Name:           fmt.Sprintf("iam admin impersonate end %s nonexistent", nonExistentSessionID),
			Args:           []string{"iam", "admin", "impersonate", "end", "--session-id", nonExistentSessionID},
			ExpectSuccess:  false,
			Timeout:        10 * time.Second,
			SkipTransports: iamTransportsToSkip,
		}
		_, _, err := runner.Run(cmd)
		assert.Error(t, err, "end nonexistent impersonation session should fail")
	})
}
