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
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// =============================================================================
// IAM MFA Status Tests
// =============================================================================

// TestIAMMFAStatus verifies that checking MFA status for a user within a tenant
// succeeds and reports MFA as not enabled for a fresh user.
func TestIAMMFAStatus(t *testing.T) {
	RunForTransports(t, "MFAStatus", iamTransportsToSkip, func(t *testing.T, runner *TestRunner) {
		if !runner.RequireIAMAvailable() {
			return
		}

		tenantID := SharedTenantKey(t, "mfa-status")

		runner.ActAsTenantAdminWithOwnLogin(tenantID)
		userID := createTenantUserID(t, runner, tenantID, "mfa-user")

		statusCmd := IAMMFAStatusCommand(tenantID, userID)
		stdout, stderr, err := runner.Run(statusCmd)
		if runner.IsSkipped(statusCmd) {
			return
		}
		if refusedAsUnmappedOnMCP(t, runner, err, stdout+stderr) {
			return
		}
		skipIfNoMFAService(t, err, stdout+stderr)
		require.NoError(t, err, "iam mfa status should succeed: stdout=%s stderr=%s", stdout, stderr)

		combined := stdout + stderr
		assert.Contains(t, strings.ToLower(combined), "false",
			"MFA should not be enabled for a fresh user, got: %s", combined)
	})
}

// TestIAMMFAStatusJSON verifies that MFA status with JSON output returns valid
// JSON containing MFA enablement state.
func TestIAMMFAStatusJSON(t *testing.T) {
	RunForTransports(t, "MFAStatusJSON", iamTransportsToSkip, func(t *testing.T, runner *TestRunner) {
		if !runner.RequireIAMAvailable() {
			return
		}

		tenantID := SharedTenantKey(t, "mfa-json")

		runner.ActAsTenantAdminWithOwnLogin(tenantID)
		userID := createTenantUserID(t, runner, tenantID, "mfa-user")

		statusCmd := CommandDef{
			Name:           "iam mfa status json",
			Args:           []string{"iam", "mfa", "status", "--tenant", tenantID, "--user", userID, "--output", "json"},
			ExpectSuccess:  true,
			Timeout:        10 * time.Second,
			SkipTransports: iamTransportsToSkip,
		}
		stdout, stderr, err := runner.Run(statusCmd)
		if runner.IsSkipped(statusCmd) {
			return
		}
		if refusedAsUnmappedOnMCP(t, runner, err, stdout+stderr) {
			return
		}
		skipIfNoMFAService(t, err, stdout+stderr)
		require.NoError(t, err, "iam mfa status --output json should succeed: stdout=%s stderr=%s", stdout, stderr)

		trimmed := strings.TrimSpace(stdout)
		if trimmed != "" {
			assert.True(t, json.Valid([]byte(trimmed)),
				"MFA status JSON output should be valid JSON, got: %s", trimmed)
		}
	})
}

// =============================================================================
// IAM MFA Enroll Tests
// =============================================================================

// TestIAMMFAEnroll verifies that enrolling a user in MFA succeeds and returns
// an enrollment identifier and a TOTP secret or provisioning URI.
func TestIAMMFAEnroll(t *testing.T) {
	RunForTransports(t, "MFAEnroll", iamTransportsToSkip, func(t *testing.T, runner *TestRunner) {
		if !runner.RequireIAMAvailable() {
			return
		}

		tenantID := SharedTenantKey(t, "mfa-enroll")

		runner.ActAsTenantAdminWithOwnLogin(tenantID)
		// MFA is a verb a user runs on itself: a fresh user of the tenant,
		// bound to the built-in Admin role, runs every MFA command on its own ID.
		self, userID := runner.NewTenantAdminRoleUserSession("mfa-user")
		runner.AsTenantOperator(self, func() {
			defer func() {
				// Disable MFA to clean up state
				runner.Run(IAMMFADisableCommand(tenantID, userID))
			}()

			enrollCmd := IAMMFAEnrollCommand(tenantID, userID)
			stdout, stderr, err := runner.Run(enrollCmd)
			if runner.IsSkipped(enrollCmd) {
				return
			}
			if refusedAsUnmappedOnMCP(t, runner, err, stdout+stderr) {
				return
			}
			skipIfNoMFAService(t, err, stdout+stderr)
			require.NoError(t, err, "iam mfa enroll should succeed: stdout=%s stderr=%s", stdout, stderr)

			combined := stdout + stderr
			// Enrollment must return at least one of: enrollment ID, secret, or provisioning URI
			hasEnrollmentData := strings.Contains(combined, "enrollment") ||
				strings.Contains(combined, "secret") ||
				strings.Contains(combined, "otpauth://") ||
				strings.Contains(combined, userID)
			assert.True(t, hasEnrollmentData,
				"MFA enroll should return enrollment data (enrollment ID, secret, or URI), got: %s", combined)
		})
	})
}

// TestIAMMFAEnrollWithMethod verifies that enrolling a user in MFA with an
// explicit --method totp flag succeeds and returns enrollment data.
func TestIAMMFAEnrollWithMethod(t *testing.T) {
	RunForTransports(t, "MFAEnrollMethod", iamTransportsToSkip, func(t *testing.T, runner *TestRunner) {
		if !runner.RequireIAMAvailable() {
			return
		}

		tenantID := SharedTenantKey(t, "mfa-method")

		runner.ActAsTenantAdminWithOwnLogin(tenantID)
		// MFA is a verb a user runs on itself: a fresh user of the tenant,
		// bound to the built-in Admin role, runs every MFA command on its own ID.
		self, userID := runner.NewTenantAdminRoleUserSession("mfa-user")
		runner.AsTenantOperator(self, func() {
			defer func() {
				runner.Run(IAMMFADisableCommand(tenantID, userID))
			}()

			enrollCmd := CommandDef{
				Name:           "iam mfa enroll with method",
				Args:           []string{"iam", "mfa", "enroll", "--tenant", tenantID, "--user", userID, "--method", "totp"},
				ExpectSuccess:  true,
				ExpectOutput:   []string{userID},
				Timeout:        10 * time.Second,
				SkipTransports: iamTransportsToSkip,
			}
			stdout, stderr, err := runner.Run(enrollCmd)
			if runner.IsSkipped(enrollCmd) {
				return
			}
			if refusedAsUnmappedOnMCP(t, runner, err, stdout+stderr) {
				return
			}
			skipIfNoMFAService(t, err, stdout+stderr)
			require.NoError(t, err, "iam mfa enroll --method totp should succeed: stdout=%s stderr=%s", stdout, stderr)

			combined := stdout + stderr
			hasEnrollmentData := strings.Contains(combined, "enrollment") ||
				strings.Contains(combined, "secret") ||
				strings.Contains(combined, "otpauth://") ||
				strings.Contains(combined, userID)
			assert.True(t, hasEnrollmentData,
				"MFA enroll with --method totp should return enrollment data, got: %s", combined)
		})
	})
}

// =============================================================================
// IAM MFA Verify Tests
// =============================================================================

// TestIAMMFAVerifyInvalidCode verifies that MFA verification fails when
// provided with an invalid TOTP code, ensuring proper error handling.
func TestIAMMFAVerifyInvalidCode(t *testing.T) {
	RunForTransports(t, "MFAVerifyInvalid", iamTransportsToSkip, func(t *testing.T, runner *TestRunner) {
		if !runner.RequireIAMAvailable() {
			return
		}

		tenantID := SharedTenantKey(t, "mfa-verify")

		runner.ActAsTenantAdminWithOwnLogin(tenantID)
		// MFA is a verb a user runs on itself: a fresh user of the tenant,
		// bound to the built-in Admin role, runs every MFA command on its own ID.
		self, userID := runner.NewTenantAdminRoleUserSession("mfa-user")
		runner.AsTenantOperator(self, func() {
			defer func() {
				runner.Run(IAMMFADisableCommand(tenantID, userID))
			}()

			// Enroll first so we have a valid enrollment to verify against
			enrollCmd := IAMMFAEnrollCommand(tenantID, userID)
			stdout, enrollStderr, err := runner.Run(enrollCmd)
			if runner.IsSkipped(enrollCmd) {
				return
			}
			if refusedAsUnmappedOnMCP(t, runner, err, stdout+enrollStderr) {
				return
			}
			skipIfNoMFAService(t, err, stdout+enrollStderr)
			require.NoError(t, err, "iam mfa enroll should succeed before verify test")

			// The verify step runs against the enrollment the server issued.
			enrollmentID := extractEnrollmentID(stdout)
			require.NotEmpty(t, enrollmentID, "iam mfa enroll must print the issued enrollment ID: %s", stdout)

			// Attempt verification with an invalid code
			verifyCmd := IAMMFAVerifyCommand(tenantID, userID, enrollmentID, "000000")
			verifyCmd.ExpectSuccess = false
			verifyStdout, verifyStderr, verifyErr := runner.Run(verifyCmd)
			if runner.IsSkipped(verifyCmd) {
				return
			}

			// Verification with an invalid code must fail
			assert.Error(t, verifyErr,
				"iam mfa verify with invalid code should fail: stdout=%s stderr=%s",
				verifyStdout, verifyStderr)

			// The refusal is the server's answer to the wrong code, not the
			// command line parser's or the SDK's refusal of the arguments.
			combined := strings.ToLower(verifyStdout + verifyStderr)
			assert.NotContains(t, combined, "unknown flag",
				"iam mfa verify must reach the server: %s", combined)
			assert.NotContains(t, combined, "accepts 1 arg",
				"iam mfa verify must reach the server: %s", combined)
			assert.NotContains(t, combined, "is required",
				"iam mfa verify must carry the enrollment's tenant and user: %s", combined)
			assert.Contains(t, combined, "invalid mfa code",
				"MFA verify must report the server's refusal of the code, got: %s", combined)
		})
	})
}

// =============================================================================
// IAM MFA Disable Tests
// =============================================================================

// TestIAMMFADisableNotEnrolled verifies that disabling MFA for a user who
// has not enrolled either fails gracefully with an appropriate error or
// succeeds as a no-op.
func TestIAMMFADisableNotEnrolled(t *testing.T) {
	RunForTransports(t, "MFADisableNotEnrolled", iamTransportsToSkip, func(t *testing.T, runner *TestRunner) {
		if !runner.RequireIAMAvailable() {
			return
		}

		tenantID := SharedTenantKey(t, "mfa-dis-nop")

		runner.ActAsTenantAdminWithOwnLogin(tenantID)
		userID := createTenantUserID(t, runner, tenantID, "mfa-user")

		disableCmd := IAMMFADisableCommand(tenantID, userID)
		disableCmd.ExpectSuccess = false // May fail for unenrolled user
		stdout, stderr, err := runner.Run(disableCmd)
		if runner.IsSkipped(disableCmd) {
			return
		}
		if refusedAsUnmappedOnMCP(t, runner, err, stdout+stderr) {
			return
		}
		skipIfNoMFAService(t, err, stdout+stderr)

		combined := stdout + stderr
		if err != nil {
			// Failure is expected; verify the error is meaningful
			hasErrorIndication := strings.Contains(strings.ToLower(combined), "not enrolled") ||
				strings.Contains(strings.ToLower(combined), "not enabled") ||
				strings.Contains(strings.ToLower(combined), "not found") ||
				strings.Contains(strings.ToLower(combined), "error") ||
				strings.Contains(strings.ToLower(combined), "fail")
			assert.True(t, hasErrorIndication,
				"MFA disable for unenrolled user should return a meaningful error, got: %s", combined)
		} else {
			// If it succeeds, that is also acceptable (idempotent disable)
			t.Logf("MFA disable for unenrolled user succeeded as no-op: %s", combined)
		}
	})
}

// =============================================================================
// IAM MFA Backup Codes Status Tests
// =============================================================================

// TestIAMMFABackupCodesStatus verifies that checking backup codes status
// for a user within a tenant succeeds.
func TestIAMMFABackupCodesStatus(t *testing.T) {
	RunForTransports(t, "MFABackupCodesStatus", iamTransportsToSkip, func(t *testing.T, runner *TestRunner) {
		if !runner.RequireIAMAvailable() {
			return
		}

		tenantID := SharedTenantKey(t, "mfa-bcs")

		runner.ActAsTenantAdminWithOwnLogin(tenantID)
		// MFA is a verb a user runs on itself: a fresh user of the tenant,
		// bound to the built-in Admin role, runs every MFA command on its own ID.
		self, userID := runner.NewTenantAdminRoleUserSession("mfa-user")
		runner.AsTenantOperator(self, func() {
			defer func() {
				runner.Run(IAMMFADisableCommand(tenantID, userID))
			}()

			// Enroll user in MFA first (backup codes status requires MFA enrollment).
			// Note: BeginEnrollment starts MFA but does not complete it. The server
			// may require completed enrollment (verified TOTP code) before backup
			// codes are available.
			enrollCmd := IAMMFAEnrollCommand(tenantID, userID)
			enrollStdout, enrollStderr, enrollErr := runner.Run(enrollCmd)
			if runner.IsSkipped(enrollCmd) {
				return
			}
			if refusedAsUnmappedOnMCP(t, runner, enrollErr, enrollStdout+enrollStderr) {
				return
			}
			skipIfNoMFAService(t, enrollErr, enrollStdout+enrollStderr)
			require.NoError(t, enrollErr, "MFA enrollment should succeed before checking backup codes status")

			statusCmd := IAMMFABackupCodesStatusCommand(tenantID, userID)
			statusCmd.ExpectSuccess = false // May fail if enrollment is not completed
			stdout, stderr, err := runner.Run(statusCmd)
			if runner.IsSkipped(statusCmd) {
				return
			}

			combined := strings.ToLower(stdout + stderr)
			if err != nil {
				// Enrollment was begun but not completed; "not enrolled" is acceptable.
				assert.True(t,
					strings.Contains(combined, "not enrolled") ||
						strings.Contains(combined, "not found") ||
						strings.Contains(combined, "not enabled"),
					"backup codes status error should indicate MFA not enrolled, got: %s", stdout+stderr)
			} else {
				assert.NotEmpty(t, stdout, "backup codes status should produce output")
			}
		})
	})
}

// TestIAMMFABackupCodesStatusJSON verifies that backup codes status with JSON
// output returns valid JSON.
func TestIAMMFABackupCodesStatusJSON(t *testing.T) {
	RunForTransports(t, "MFABackupCodesStatusJSON", iamTransportsToSkip, func(t *testing.T, runner *TestRunner) {
		if !runner.RequireIAMAvailable() {
			return
		}

		tenantID := SharedTenantKey(t, "mfa-bcj")

		runner.ActAsTenantAdminWithOwnLogin(tenantID)
		userID := createTenantUserID(t, runner, tenantID, "mfa-user")

		statusCmd := CommandDef{
			Name:           "iam mfa backup-codes status json",
			Args:           []string{"iam", "mfa", "backup-codes", "status", "--tenant", tenantID, "--user", userID, "--output", "json"},
			ExpectSuccess:  true,
			Timeout:        10 * time.Second,
			SkipTransports: iamTransportsToSkip,
		}
		stdout, stderr, err := runner.Run(statusCmd)
		if runner.IsSkipped(statusCmd) {
			return
		}
		skipIfNoMFAService(t, err, stdout+stderr)
		require.NoError(t, err, "iam mfa backup-codes status --output json should succeed: stdout=%s stderr=%s", stdout, stderr)

		trimmed := strings.TrimSpace(stdout)
		if trimmed != "" {
			assert.True(t, json.Valid([]byte(trimmed)),
				"backup codes status JSON output should be valid JSON, got: %s", trimmed)
		}
	})
}

// =============================================================================
// IAM MFA Backup Codes Generate Tests
// =============================================================================

// TestIAMMFABackupCodesGenerate verifies who may generate backup codes for
// another user of the tenant. The system admin is refused on every
// transport, before and independently of MFA enrollment: REST refuses it in
// another tenant, MCP leaves the tool unmapped, and gRPC and the Unix socket
// refuse it too (UNIMPLEMENTED on a node with no MFA manager). Once enrollment has begun, the tenant admin on REST, which holds
// the tenant-admin grant (tenants:delete) in its tenant, is not refused for
// the caller (go-quicbaas#2945, #3864).
func TestIAMMFABackupCodesGenerate(t *testing.T) {
	RunForTransports(t, "MFABackupCodesGenerate", iamTransportsToSkip, func(t *testing.T, runner *TestRunner) {
		if !runner.RequireIAMAvailable() {
			return
		}

		tenantID := SharedTenantKey(t, "mfa-bcg")

		runner.ActAsTenantAdminWithOwnLogin(tenantID)
		// MFA enrollment is a verb a user runs on itself, so a fresh user of
		// the tenant enrolls and disables; the backup-code calls below are
		// other callers' requests for that user.
		self, userID := runner.NewTenantAdminRoleUserSession("mfa-user")
		defer runner.AsTenantOperator(self, func() {
			runner.Run(IAMMFADisableCommand(tenantID, userID))
		})

		// Another tenant's recovery codes are its own: the system admin is
		// refused, enrolled or not. On gRPC and the Unix socket a node with no
		// MFA manager does not serve MFAService (skipIfNoMFAService), so the
		// call is refused there as UNIMPLEMENTED and the test ends; every
		// other refusal must be FORBIDDEN.
		genCmd := IAMMFABackupCodesGenerateCommand(tenantID, userID)
		genCmd.ExpectSuccess = false
		expectBackupCodesRefusedToSystemAdmin(t, runner, genCmd)

		// Enroll user in MFA first (backup codes typically require MFA enrollment).
		// Note: BeginEnrollment starts MFA but does not complete it. The server
		// may require completed enrollment (verified TOTP code) before backup
		// codes can be generated.
		enrollCmd := IAMMFAEnrollCommand(tenantID, userID)
		var enrollStdout, enrollStderr string
		var enrollErr error
		runner.AsTenantOperator(self, func() {
			enrollStdout, enrollStderr, enrollErr = runner.Run(enrollCmd)
		})
		if runner.IsSkipped(enrollCmd) {
			return
		}
		if refusedAsUnmappedOnMCP(t, runner, enrollErr, enrollStdout+enrollStderr) {
			return
		}
		skipIfNoMFAService(t, enrollErr, enrollStdout+enrollStderr)
		require.NoError(t, enrollErr, "MFA enrollment should succeed before generating backup codes")

		// Another user's recovery codes keep the tenant-admin grant, which the
		// tenant admin holds: on REST it is not refused for the caller. The
		// enrollment above is begun but not verified, so the refusal is that
		// the user is not enrolled.
		stdout, stderr, ran, err := runDataOutAsTenantAdminOnREST(runner, genCmd)
		if ran && !runner.IsSkipped(genCmd) {
			require.Error(t, err, "[%s] backup codes need a completed enrollment: stdout=%s stderr=%s",
				runner.transport, stdout, stderr)
			assert.NotContains(t, stdout+stderr, "FORBIDDEN",
				"[%s] the tenant admin passes the grant for another user's backup codes", runner.transport)
			assert.Contains(t, stdout+stderr, "MFA not enrolled",
				"[%s] the refusal names the missing enrollment", runner.transport)
		}
	})
}

// =============================================================================
// IAM MFA Lifecycle Tests
// =============================================================================

// TestIAMMFALifecycle performs an end-to-end MFA lifecycle test: checks initial
// status (not enrolled), enrolls the user, verifies status changes to enrolled,
// and finally disables MFA.
func TestIAMMFALifecycle(t *testing.T) {
	RunForTransports(t, "MFALifecycle", iamTransportsToSkip, func(t *testing.T, runner *TestRunner) {
		if !runner.RequireIAMAvailable() {
			return
		}

		tenantID := SharedTenantKey(t, "mfa-life")

		runner.ActAsTenantAdminWithOwnLogin(tenantID)
		// MFA is a verb a user runs on itself: a fresh user of the tenant,
		// bound to the built-in Admin role, runs every MFA command on its own ID.
		self, userID := runner.NewTenantAdminRoleUserSession("mfa-user")
		runner.AsTenantOperator(self, func() {

			// Step 1: Check initial MFA status (should not be enabled)
			statusCmd := IAMMFAStatusCommand(tenantID, userID)
			statusStdout, statusStderr, statusErr := runner.Run(statusCmd)
			if runner.IsSkipped(statusCmd) {
				return
			}
			if refusedAsUnmappedOnMCP(t, runner, statusErr, statusStdout+statusStderr) {
				return
			}
			skipIfNoMFAService(t, statusErr, statusStdout+statusStderr)
			require.NoError(t, statusErr,
				"initial MFA status check should succeed: stdout=%s stderr=%s", statusStdout, statusStderr)

			initialCombined := strings.ToLower(statusStdout + statusStderr)
			assert.Contains(t, initialCombined, "false",
				"MFA should initially report as not enabled, got: %s", statusStdout+statusStderr)

			// Step 2: Enroll user in MFA
			enrollCmd := IAMMFAEnrollCommand(tenantID, userID)
			enrollStdout, enrollStderr, enrollErr := runner.Run(enrollCmd)
			require.NoError(t, enrollErr,
				"MFA enrollment should succeed: stdout=%s stderr=%s", enrollStdout, enrollStderr)

			enrollCombined := enrollStdout + enrollStderr
			hasEnrollmentData := strings.Contains(enrollCombined, "enrollment") ||
				strings.Contains(enrollCombined, "secret") ||
				strings.Contains(enrollCombined, "otpauth://") ||
				strings.Contains(enrollCombined, userID)
			assert.True(t, hasEnrollmentData,
				"MFA enrollment should return enrollment data, got: %s", enrollCombined)

			// Step 3: Check MFA status after enrollment (should reflect pending or enabled)
			postEnrollStatus := IAMMFAStatusCommand(tenantID, userID)
			postStdout, postStderr, postErr := runner.Run(postEnrollStatus)
			require.NoError(t, postErr,
				"post-enrollment MFA status check should succeed: stdout=%s stderr=%s", postStdout, postStderr)

			postCombined := postStdout + postStderr
			// After enrollment, status should indicate MFA is enrolled or pending verification
			hasStatusChange := strings.Contains(strings.ToLower(postCombined), "true") ||
				strings.Contains(strings.ToLower(postCombined), "pending") ||
				strings.Contains(strings.ToLower(postCombined), "enrolled")
			assert.True(t, hasStatusChange,
				"MFA status after enrollment should indicate enabled or pending, got: %s", postCombined)

			// Step 4: Disable MFA
			disableCmd := IAMMFADisableCommand(tenantID, userID)
			disableStdout, disableStderr, disableErr := runner.Run(disableCmd)
			require.NoError(t, disableErr,
				"MFA disable should succeed: stdout=%s stderr=%s", disableStdout, disableStderr)

			// Step 5: Verify MFA is disabled
			finalStatus := IAMMFAStatusCommand(tenantID, userID)
			finalStdout, finalStderr, finalErr := runner.Run(finalStatus)
			require.NoError(t, finalErr,
				"final MFA status check should succeed: stdout=%s stderr=%s", finalStdout, finalStderr)

			finalCombined := strings.ToLower(finalStdout + finalStderr)
			assert.Contains(t, finalCombined, "false",
				"MFA should report as not enabled after disable, got: %s", finalStdout+finalStderr)
		})
	})
}

// =============================================================================
// Helpers
// =============================================================================

// extractEnrollmentID attempts to extract an enrollment ID from MFA enroll
// command output. It looks for common patterns in both table and JSON output
// formats. Returns an empty string if no enrollment ID can be extracted.
func extractEnrollmentID(stdout string) string {
	// Try JSON format: "enrollment_id": "some-id"
	if strings.Contains(stdout, "enrollment_id") {
		var result map[string]interface{}
		if err := json.Unmarshal([]byte(strings.TrimSpace(stdout)), &result); err == nil {
			if id, ok := result["enrollment_id"].(string); ok && id != "" {
				return id
			}
		}
	}

	// Try table format: look for lines containing "Enrollment ID:" followed by a value
	for _, line := range strings.Split(stdout, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "Enrollment ID:") || strings.HasPrefix(trimmed, "enrollment_id:") {
			parts := strings.SplitN(trimmed, ":", 2)
			if len(parts) == 2 {
				value := strings.TrimSpace(parts[1])
				if value != "" {
					return value
				}
			}
		}
	}

	return ""
}

// The MFA tools carry no MCP permission registration on purpose
// (pkg/api/mcp/authz_qrdb_unmapped.go), so each test first asserts that MCP
// refuses its first MFA command and ends there on MCP.
//
// skipIfNoMFAService skips the test when the node does not serve the gRPC
// MFAService: pkg/server registers it only on nodes with an MFA manager, and
// the integration node has none, so gRPC/unix answer UNIMPLEMENTED. Any other
// error is left for the caller's assertions.
// expectBackupCodesRefusedToSystemAdmin runs cmd, which generates backup codes
// for a user of the runner's tenant, as the system admin, selected explicitly,
// and requires it to be refused: another tenant's recovery codes are that
// tenant's own (go-quicbaas#2945). REST and MCP refuse it with FORBIDDEN. On
// gRPC and the Unix socket a node with no MFA manager does not serve
// MFAService, so the refusal is UNIMPLEMENTED and skipIfNoMFAService ends the
// test; any other gRPC refusal must be FORBIDDEN as well.
func expectBackupCodesRefusedToSystemAdmin(t *testing.T, runner *TestRunner, cmd CommandDef) {
	t.Helper()
	runner.AsSystemAdmin(func() {
		stdout, stderr, err := runner.Run(cmd)
		if runner.IsSkipped(cmd) {
			return
		}
		require.Error(t, err, "[%s] %s: a system admin acting for another tenant must be refused: stdout=%s stderr=%s",
			runner.transport, cmd.Name, stdout, stderr)
		skipIfNoMFAService(t, err, stdout+stderr)
		require.Contains(t, stdout+stderr, "FORBIDDEN", "[%s] %s should be refused with FORBIDDEN", runner.transport, cmd.Name)
	})
}

func skipIfNoMFAService(t *testing.T, err error, output string) {
	t.Helper()
	if err == nil {
		return
	}
	text := output + " " + err.Error()
	if strings.Contains(strings.ToUpper(text), "UNIMPLEMENTED") &&
		strings.Contains(text, "unknown service quicbaas.iam.v1.MFAService") {
		t.Skip("node has no MFA manager: quicbaas.iam.v1.MFAService is not registered (UNIMPLEMENTED)")
	}
}
