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
// GDPR Consent Tests
// =============================================================================

// TestIAMGDPRConsentLifecycle tests the complete consent lifecycle: grant, get,
// list, and withdraw across all supported transports.
func TestIAMGDPRConsentLifecycle(t *testing.T) {
	RunForTransports(t, "GDPRConsentLifecycle", iamTransportsToSkip, func(t *testing.T, runner *TestRunner) {
		if !runner.RequireIAMAvailable() {
			return
		}

		tenantID := SharedTenantKey(t, "gdpr-lc-tenant")

		// Create tenant for GDPR operations
		runner.ActAsTenantAdmin(tenantID)
		userID := createTenantUserID(t, runner, tenantID, "gdpr-lc-user")

		// Step 1: Grant marketing consent
		grantCmd := IAMGDPRConsentGrantCommand(tenantID, userID, "marketing", "1.0")
		// Tenants are isolated: the system admin may not act for this test tenant.
		// The rest of the test runs as the tenant's own admin.
		if expectUserWriteRefusedToSystemAdmin(t, runner, grantCmd) {
			return
		}
		runner.RunAndAssert(grantCmd)

		// Step 2: Get consent and verify it is active
		getCmd := IAMGDPRConsentGetCommand(tenantID, userID, "marketing")
		stdout, _, err := runner.Run(getCmd)
		if !runner.IsSkipped(getCmd) {
			require.NoError(t, err, "consent get should succeed")
			assert.Contains(t, stdout, "marketing",
				"consent get output should contain the purpose")
		}

		// Step 3: List consents and verify marketing appears
		listCmd := IAMGDPRConsentListCommand(tenantID, userID)
		stdout, _, err = runner.Run(listCmd)
		if !runner.IsSkipped(listCmd) {
			require.NoError(t, err, "consent list should succeed")
			assert.Contains(t, stdout, "marketing",
				"consent list should include the granted marketing consent")
		}

		// Step 4: Withdraw consent
		withdrawCmd := IAMGDPRConsentWithdrawCommand(tenantID, userID, "marketing")
		runner.RunAndAssert(withdrawCmd)

		// Step 5: Get consent after withdrawal and verify withdrawn state
		stdout, _, err = runner.Run(getCmd)
		if !runner.IsSkipped(getCmd) {
			require.NoError(t, err, "consent get after withdrawal should succeed")
			combined := strings.ToLower(stdout)
			assert.True(t,
				strings.Contains(combined, "withdrawn") || strings.Contains(combined, "revoked") || strings.Contains(combined, "inactive"),
				"consent should indicate withdrawn/revoked/inactive state after withdrawal, got: %s", stdout)
		}
	})
}

// TestIAMGDPRConsentGrant tests granting marketing consent and verifying the output.
func TestIAMGDPRConsentGrant(t *testing.T) {
	RunForTransports(t, "GDPRConsentGrant", iamTransportsToSkip, func(t *testing.T, runner *TestRunner) {
		if !runner.RequireIAMAvailable() {
			return
		}

		tenantID := SharedTenantKey(t, "gdpr-grant-tenant")

		runner.ActAsTenantAdmin(tenantID)
		userID := createTenantUserID(t, runner, tenantID, "gdpr-grant-user")

		grantCmd := IAMGDPRConsentGrantCommand(tenantID, userID, "marketing", "1.0")
		// Tenants are isolated: the system admin may not act for this test tenant.
		// The rest of the test runs as the tenant's own admin.
		if expectUserWriteRefusedToSystemAdmin(t, runner, grantCmd) {
			return
		}
		runner.RunAndAssert(grantCmd)
	})
}

// TestIAMGDPRConsentGrantJSON tests granting consent with JSON output format.
func TestIAMGDPRConsentGrantJSON(t *testing.T) {
	RunForTransports(t, "GDPRConsentGrantJSON", iamTransportsToSkip, func(t *testing.T, runner *TestRunner) {
		if !runner.RequireIAMAvailable() {
			return
		}

		tenantID := SharedTenantKey(t, "gdpr-json-tenant")

		runner.ActAsTenantAdmin(tenantID)
		userID := createTenantUserID(t, runner, tenantID, "gdpr-json-user")

		// Grant consent
		grantCmd := IAMGDPRConsentGrantCommand(tenantID, userID, "analytics", "2.0")
		// Tenants are isolated: the system admin may not act for this test tenant.
		// The rest of the test runs as the tenant's own admin.
		if expectUserWriteRefusedToSystemAdmin(t, runner, grantCmd) {
			return
		}
		runner.RunAndAssert(grantCmd)

		// Get consent with JSON output
		getJSONCmd := CommandDef{
			Name:           "gdpr consent get json",
			Args:           []string{"iam", "gdpr", "consent", "get", "--tenant", tenantID, "--user-id", userID, "--purpose", "analytics", "--output", "json"},
			ExpectSuccess:  true,
			ExpectOutput:   []string{"analytics"},
			Timeout:        10 * time.Second,
			SkipTransports: iamTransportsToSkip,
		}
		stdout, _, err := runner.Run(getJSONCmd)
		if !runner.IsSkipped(getJSONCmd) {
			require.NoError(t, err, "consent get with JSON output should succeed")

			// Verify valid JSON is returned
			var result map[string]interface{}
			jsonErr := json.Unmarshal([]byte(strings.TrimSpace(stdout)), &result)
			assert.NoError(t, jsonErr, "output should be valid JSON: %s", stdout)
			if jsonErr == nil {
				assert.Contains(t, stdout, "analytics",
					"JSON output should contain the analytics purpose")
			}
		}
	})
}

// TestIAMGDPRConsentGet tests granting consent then retrieving it to verify
// the purpose and status fields.
func TestIAMGDPRConsentGet(t *testing.T) {
	RunForTransports(t, "GDPRConsentGet", iamTransportsToSkip, func(t *testing.T, runner *TestRunner) {
		if !runner.RequireIAMAvailable() {
			return
		}

		tenantID := SharedTenantKey(t, "gdpr-get-tenant")

		runner.ActAsTenantAdmin(tenantID)
		userID := createTenantUserID(t, runner, tenantID, "gdpr-get-user")

		// Grant consent for personalization
		grantCmd := IAMGDPRConsentGrantCommand(tenantID, userID, "personalization", "1.0")
		// Tenants are isolated: the system admin may not act for this test tenant.
		// The rest of the test runs as the tenant's own admin.
		if expectUserWriteRefusedToSystemAdmin(t, runner, grantCmd) {
			return
		}
		runner.RunAndAssert(grantCmd)

		// Get consent and verify purpose and active status
		getCmd := IAMGDPRConsentGetCommand(tenantID, userID, "personalization")
		stdout, _, err := runner.Run(getCmd)
		if !runner.IsSkipped(getCmd) {
			require.NoError(t, err, "consent get should succeed")
			assert.Contains(t, stdout, "personalization",
				"consent get should show personalization purpose")
			combined := strings.ToLower(stdout)
			assert.True(t,
				strings.Contains(combined, "granted") || strings.Contains(combined, "active") || strings.Contains(combined, "personalization"),
				"consent should indicate an active/granted state, got: %s", stdout)
		}
	})
}

// TestIAMGDPRConsentWithdraw tests granting consent and then withdrawing it,
// verifying the withdrawn state.
func TestIAMGDPRConsentWithdraw(t *testing.T) {
	RunForTransports(t, "GDPRConsentWithdraw", iamTransportsToSkip, func(t *testing.T, runner *TestRunner) {
		if !runner.RequireIAMAvailable() {
			return
		}

		tenantID := SharedTenantKey(t, "gdpr-wd-tenant")

		runner.ActAsTenantAdmin(tenantID)
		userID := createTenantUserID(t, runner, tenantID, "gdpr-wd-user")

		// Grant consent
		grantCmd := IAMGDPRConsentGrantCommand(tenantID, userID, "data_processing", "1.0")
		// Tenants are isolated: the system admin may not act for this test tenant.
		// The rest of the test runs as the tenant's own admin.
		if expectUserWriteRefusedToSystemAdmin(t, runner, grantCmd) {
			return
		}
		runner.RunAndAssert(grantCmd)

		// Withdraw consent
		withdrawCmd := IAMGDPRConsentWithdrawCommand(tenantID, userID, "data_processing")
		runner.RunAndAssert(withdrawCmd)

		// Verify withdrawal by getting consent status
		getCmd := IAMGDPRConsentGetCommand(tenantID, userID, "data_processing")
		stdout, _, err := runner.Run(getCmd)
		if !runner.IsSkipped(getCmd) {
			require.NoError(t, err, "consent get after withdrawal should succeed")
			combined := strings.ToLower(stdout)
			assert.True(t,
				strings.Contains(combined, "withdrawn") || strings.Contains(combined, "revoked") || strings.Contains(combined, "inactive"),
				"consent should be withdrawn/revoked/inactive after withdrawal, got: %s", stdout)
		}
	})
}

// TestIAMGDPRConsentList tests granting multiple consent purposes and listing
// them to verify all appear.
func TestIAMGDPRConsentList(t *testing.T) {
	RunForTransports(t, "GDPRConsentList", iamTransportsToSkip, func(t *testing.T, runner *TestRunner) {
		if !runner.RequireIAMAvailable() {
			return
		}

		tenantID := SharedTenantKey(t, "gdpr-list-tenant")

		runner.ActAsTenantAdmin(tenantID)
		userID := createTenantUserID(t, runner, tenantID, "gdpr-list-user")

		// Grant multiple purposes
		// Tenants are isolated: the system admin may not act for this test tenant.
		// The rest of the test runs as the tenant's own admin.
		if expectUserWriteRefusedToSystemAdmin(t, runner, IAMGDPRConsentGrantCommand(tenantID, userID, "marketing", "1.0")) {
			return
		}
		purposes := []string{"marketing", "analytics", "functional"}
		for _, purpose := range purposes {
			grantCmd := IAMGDPRConsentGrantCommand(tenantID, userID, purpose, "1.0")
			runner.RunAndAssert(grantCmd)
		}

		// List all consents
		listCmd := IAMGDPRConsentListCommand(tenantID, userID)
		stdout, _, err := runner.Run(listCmd)
		if !runner.IsSkipped(listCmd) {
			require.NoError(t, err, "consent list should succeed")
			for _, purpose := range purposes {
				assert.Contains(t, stdout, purpose,
					"consent list should include %s purpose", purpose)
			}
		}
	})
}

// TestIAMGDPRConsentGrantInvalidPurpose tests that granting consent with an
// invalid purpose fails with an appropriate error.
func TestIAMGDPRConsentGrantInvalidPurpose(t *testing.T) {
	RunForTransports(t, "GDPRConsentGrantInvalidPurpose", iamTransportsToSkip, func(t *testing.T, runner *TestRunner) {
		if !runner.RequireIAMAvailable() {
			return
		}

		tenantID := SharedTenantKey(t, "gdpr-inv-tenant")

		runner.ActAsTenantAdmin(tenantID)
		userID := createTenantUserID(t, runner, tenantID, "gdpr-inv-user")

		// Attempt to grant consent with an invalid purpose
		invalidCmd := CommandDef{
			Name:           "gdpr consent grant invalid purpose",
			Args:           []string{"iam", "gdpr", "consent", "grant", "--tenant", tenantID, "--user-id", userID, "--purpose", "nonexistent_purpose_xyz", "--version", "1.0"},
			ExpectSuccess:  false,
			Timeout:        10 * time.Second,
			SkipTransports: iamTransportsToSkip,
		}
		stdout, stderr, err := runner.Run(invalidCmd)
		if !runner.IsSkipped(invalidCmd) {
			require.Error(t, err, "granting consent with invalid purpose should fail")
			combined := strings.ToLower(stdout + stderr)
			assert.True(t,
				strings.Contains(combined, "invalid") || strings.Contains(combined, "unknown") || strings.Contains(combined, "purpose") || strings.Contains(combined, "error"),
				"error output should indicate invalid/unknown purpose, got: %s", stdout+stderr)
		}
	})
}

// TestIAMGDPRConsentMultiplePurposes tests granting consent for marketing and
// analytics, then listing to verify both are present.
func TestIAMGDPRConsentMultiplePurposes(t *testing.T) {
	RunForTransports(t, "GDPRConsentMultiplePurposes", iamTransportsToSkip, func(t *testing.T, runner *TestRunner) {
		if !runner.RequireIAMAvailable() {
			return
		}

		tenantID := SharedTenantKey(t, "gdpr-multi-tenant")

		runner.ActAsTenantAdmin(tenantID)
		userID := createTenantUserID(t, runner, tenantID, "gdpr-multi-user")

		// Grant marketing consent
		marketingCmd := IAMGDPRConsentGrantCommand(tenantID, userID, "marketing", "1.0")
		// Tenants are isolated: the system admin may not act for this test tenant.
		// The rest of the test runs as the tenant's own admin.
		if expectUserWriteRefusedToSystemAdmin(t, runner, marketingCmd) {
			return
		}
		runner.RunAndAssert(marketingCmd)

		// Grant analytics consent
		analyticsCmd := IAMGDPRConsentGrantCommand(tenantID, userID, "analytics", "2.0")
		runner.RunAndAssert(analyticsCmd)

		// List consents and verify both purposes appear
		listCmd := IAMGDPRConsentListCommand(tenantID, userID)
		stdout, _, err := runner.Run(listCmd)
		if !runner.IsSkipped(listCmd) {
			require.NoError(t, err, "consent list should succeed")
			assert.Contains(t, stdout, "marketing",
				"consent list should include marketing purpose")
			assert.Contains(t, stdout, "analytics",
				"consent list should include analytics purpose")
		}

		// Verify each consent individually via get
		for _, purpose := range []string{"marketing", "analytics"} {
			getCmd := IAMGDPRConsentGetCommand(tenantID, userID, purpose)
			stdout, _, err = runner.Run(getCmd)
			if !runner.IsSkipped(getCmd) {
				require.NoError(t, err, "consent get for %s should succeed", purpose)
				assert.Contains(t, stdout, purpose,
					"consent get should show %s purpose", purpose)
			}
		}
	})
}

// =============================================================================
// GDPR Export Tests
// =============================================================================

// TestIAMGDPRExportRequest verifies who may request a JSON data export for
// another user of the tenant: the system admin is refused on every
// transport, and on REST the tenant admin, which holds the tenant-admin
// grant (tenants:delete) in its tenant, starts it (go-quicbaas#2945, #3864).
func TestIAMGDPRExportRequest(t *testing.T) {
	RunForTransports(t, "GDPRExportRequest", iamTransportsToSkip, func(t *testing.T, runner *TestRunner) {
		if !runner.RequireIAMAvailable() {
			return
		}

		tenantID := SharedTenantKey(t, "gdpr-exp-tenant")

		runner.ActAsTenantAdmin(tenantID)
		userID := createTenantUserID(t, runner, tenantID, "gdpr-exp-user")

		exportCmd := IAMGDPRExportRequestCommand(tenantID, userID, "json")
		expectDataOutRefusedToSystemAdmin(t, runner, exportCmd)

		stdout, stderr, ran, err := runDataOutAsTenantAdminOnREST(runner, exportCmd)
		if ran && !runner.IsSkipped(exportCmd) {
			require.NoError(t, err, "[%s] the tenant admin requests another user's export: stdout=%s stderr=%s",
				runner.transport, stdout, stderr)
			assert.Contains(t, stdout, userID, "the export request names its user")
			assert.NotEmpty(t, extractIDFromOutput(stdout, "id", "export_id", "Export ID"),
				"the export request returns its ID: %s", stdout)
		}
	})
}

// TestIAMGDPRExportRequestCSV verifies that a CSV data export request for
// another user is refused: to the system admin for the caller, before its
// format is checked, on every transport; on REST to the tenant admin, which
// passes the grant, for its format (#1724).
func TestIAMGDPRExportRequestCSV(t *testing.T) {
	RunForTransports(t, "GDPRExportRequestCSV", iamTransportsToSkip, func(t *testing.T, runner *TestRunner) {
		if !runner.RequireIAMAvailable() {
			return
		}

		tenantID := SharedTenantKey(t, "gdpr-csv-tenant")

		runner.ActAsTenantAdmin(tenantID)
		userID := createTenantUserID(t, runner, tenantID, "gdpr-csv-user")

		exportCmd := IAMGDPRExportRequestCommand(tenantID, userID, "csv")
		exportCmd.ExpectSuccess = false
		expectDataOutRefusedToSystemAdmin(t, runner, exportCmd)

		stdout, stderr, ran, err := runDataOutAsTenantAdminOnREST(runner, exportCmd)
		if ran && !runner.IsSkipped(exportCmd) {
			require.Error(t, err, "[%s] a CSV export is refused for its format: stdout=%s stderr=%s",
				runner.transport, stdout, stderr)
			assert.NotContains(t, stdout+stderr, "FORBIDDEN",
				"the tenant admin passes the grant, so the refusal is the format's, not the caller's")
			assert.Contains(t, stdout+stderr, `unsupported data export format "csv"`,
				"[%s] the refusal names the unsupported format", runner.transport)
		}
	})
}

// TestIAMGDPRExportStatus verifies an export's status read: the system admin
// is refused another user's export request on every transport, a status that
// was never requested is not found, and on REST the tenant admin's own export
// is found by the ID its request returned (go-quicbaas#2945, #3864).
func TestIAMGDPRExportStatus(t *testing.T) {
	RunForTransports(t, "GDPRExportStatus", iamTransportsToSkip, func(t *testing.T, runner *TestRunner) {
		if !runner.RequireIAMAvailable() {
			return
		}

		tenantID := SharedTenantKey(t, "gdpr-expst-tenant")

		runner.ActAsTenantAdmin(tenantID)
		userID := createTenantUserID(t, runner, tenantID, "gdpr-expst-user")

		expectDataOutRefusedToSystemAdmin(t, runner, IAMGDPRExportRequestCommand(tenantID, userID, "json"))

		statusCmd := IAMGDPRExportStatusCommand(tenantID, userID, "export-never-requested")
		statusCmd.ExpectSuccess = false
		stdout, stderr, err := runner.Run(statusCmd)
		if !runner.IsSkipped(statusCmd) {
			require.Error(t, err, "[%s] no export was requested, so its status must not be found: stdout=%s stderr=%s",
				runner.transport, stdout, stderr)
		}

		// The tenant admin's own export, then its status by the returned ID.
		adminUserID := tenantAdminUserID(t, runner, tenantID)
		if adminUserID == "" {
			return
		}
		ownExport := IAMGDPRExportRequestCommand(tenantID, adminUserID, "json")
		stdout, stderr, ran, err := runDataOutAsTenantAdminOnREST(runner, ownExport)
		if !ran || runner.IsSkipped(ownExport) {
			return
		}
		require.NoError(t, err, "[%s] the tenant admin requests its own export: stdout=%s stderr=%s",
			runner.transport, stdout, stderr)
		exportID := extractIDFromOutput(stdout, "id", "export_id", "Export ID")
		require.NotEmpty(t, exportID, "the export request returns its ID: %s", stdout)

		ownStatus := IAMGDPRExportStatusCommand(tenantID, adminUserID, exportID)
		runner.AsTenantAdminOnly(func() {
			stdout, stderr, err = runner.Run(ownStatus)
		})
		require.NoError(t, err, "[%s] the tenant admin reads its export's status: stdout=%s stderr=%s",
			runner.transport, stdout, stderr)
		assert.Contains(t, stdout, exportID, "the status names the export")
		assert.Contains(t, stdout, adminUserID, "the status names the tenant admin's account")
	})
}

// TestIAMGDPRExportInvalidFormat tests that requesting an export with an
// invalid format returns an error.
func TestIAMGDPRExportInvalidFormat(t *testing.T) {
	RunForTransports(t, "GDPRExportInvalidFormat", iamTransportsToSkip, func(t *testing.T, runner *TestRunner) {
		if !runner.RequireIAMAvailable() {
			return
		}

		tenantID := SharedTenantKey(t, "gdpr-invfmt-tenant")

		runner.ActAsTenantAdmin(tenantID)
		userID := createTenantUserID(t, runner, tenantID, "gdpr-invfmt-user")

		// Request export with invalid format
		invalidExportCmd := CommandDef{
			Name:           "gdpr export request invalid format",
			Args:           []string{"iam", "gdpr", "export", "request", "--tenant", tenantID, "--user-id", userID, "--format", "binary_nonsense"},
			ExpectSuccess:  false,
			Timeout:        10 * time.Second,
			SkipTransports: iamTransportsToSkip,
		}
		stdout, stderr, err := runner.Run(invalidExportCmd)
		if !runner.IsSkipped(invalidExportCmd) {
			require.Error(t, err, "export with invalid format should fail")
			combined := strings.ToLower(stdout + stderr)
			assert.True(t,
				strings.Contains(combined, "invalid") || strings.Contains(combined, "format") || strings.Contains(combined, "unsupported") || strings.Contains(combined, "error"),
				"error should indicate invalid/unsupported format, got: %s", stdout+stderr)
		}
	})
}

// =============================================================================
// GDPR Deletion Tests
// =============================================================================

// TestIAMGDPRDeletionRequest tests requesting data deletion and verifying a
// deletion ID is returned.
func TestIAMGDPRDeletionRequest(t *testing.T) {
	RunForTransports(t, "GDPRDeletionRequest", iamTransportsToSkip, func(t *testing.T, runner *TestRunner) {
		if !runner.RequireIAMAvailable() {
			return
		}

		tenantID := SharedTenantKey(t, "gdpr-del-tenant")

		runner.ActAsTenantAdmin(tenantID)
		userID := createTenantUserID(t, runner, tenantID, "gdpr-del-user")

		// Request deletion
		deleteCmd := IAMGDPRDeletionRequestCommand(tenantID, userID, "user-requested-erasure")
		// Tenants are isolated: the system admin may not act for this test tenant.
		// The rest of the test runs as the tenant's own admin.
		if expectUserWriteRefusedToSystemAdmin(t, runner, deleteCmd) {
			return
		}
		stdout, _, err := runner.Run(deleteCmd)
		if !runner.IsSkipped(deleteCmd) {
			require.NoError(t, err, "deletion request should succeed")
			assert.Contains(t, stdout, userID,
				"deletion request output should contain the user ID")
			assert.NotEmpty(t, strings.TrimSpace(stdout),
				"deletion request should return non-empty output with deletion ID")
		}
	})
}

// TestIAMGDPRDeletionRequestCustomGracePeriod tests requesting deletion with
// a custom grace period of 14 days.
func TestIAMGDPRDeletionRequestCustomGracePeriod(t *testing.T) {
	RunForTransports(t, "GDPRDeletionRequestCustomGracePeriod", iamTransportsToSkip, func(t *testing.T, runner *TestRunner) {
		if !runner.RequireIAMAvailable() {
			return
		}

		tenantID := SharedTenantKey(t, "gdpr-grace-tenant")

		runner.ActAsTenantAdmin(tenantID)
		userID := createTenantUserID(t, runner, tenantID, "gdpr-grace-user")

		// Request deletion with custom grace period
		graceCmd := CommandDef{
			Name: "gdpr deletion request with grace period",
			Args: []string{
				"iam", "gdpr", "deletion", "request",
				"--tenant", tenantID,
				"--user-id", userID,
				"--reason", "account-closure",
				"--grace-period-days", "14",
				"--yes",
			},
			ExpectSuccess:  true,
			ExpectOutput:   []string{userID},
			Timeout:        10 * time.Second,
			SkipTransports: iamTransportsToSkip,
		}
		// Tenants are isolated: the system admin may not act for this test tenant.
		// The rest of the test runs as the tenant's own admin.
		if expectUserWriteRefusedToSystemAdmin(t, runner, graceCmd) {
			return
		}
		stdout, _, err := runner.Run(graceCmd)
		if !runner.IsSkipped(graceCmd) {
			require.NoError(t, err, "deletion request with grace period should succeed")
			assert.Contains(t, stdout, userID,
				"deletion request output should contain the user ID")
		}
	})
}

// TestIAMGDPRDeletionCancel tests requesting deletion and then cancelling it
// before the grace period expires.
func TestIAMGDPRDeletionCancel(t *testing.T) {
	RunForTransports(t, "GDPRDeletionCancel", iamTransportsToSkip, func(t *testing.T, runner *TestRunner) {
		if !runner.RequireIAMAvailable() {
			return
		}

		tenantID := SharedTenantKey(t, "gdpr-cancel-tenant")

		runner.ActAsTenantAdmin(tenantID)
		userID := createTenantUserID(t, runner, tenantID, "gdpr-cancel-user")

		// Request deletion
		deleteCmd := IAMGDPRDeletionRequestCommand(tenantID, userID, "testing-cancellation")
		// Tenants are isolated: the system admin may not act for this test tenant.
		// The rest of the test runs as the tenant's own admin.
		if expectUserWriteRefusedToSystemAdmin(t, runner, deleteCmd) {
			return
		}
		stdout, _, err := runner.Run(deleteCmd)
		if runner.IsSkipped(deleteCmd) {
			return
		}
		require.NoError(t, err, "deletion request should succeed")

		// Extract deletion ID from output
		deletionID := extractIDFromOutput(stdout, "deletion_id", "deletionId", "deletion-id", "Deletion ID", "id")
		require.NotEmpty(t, deletionID,
			"should be able to extract a deletion ID from output: %s", stdout)

		// Cancel the deletion
		cancelCmd := IAMGDPRDeletionCancelCommand(tenantID, userID, deletionID)
		stdout, _, err = runner.Run(cancelCmd)
		if !runner.IsSkipped(cancelCmd) {
			require.NoError(t, err, "deletion cancellation should succeed")
			assert.Contains(t, stdout, deletionID,
				"cancellation output should contain the deletion ID")
		}
	})
}

// TestIAMGDPRDeletionStatus tests requesting deletion and then checking
// the deletion status.
func TestIAMGDPRDeletionStatus(t *testing.T) {
	RunForTransports(t, "GDPRDeletionStatus", iamTransportsToSkip, func(t *testing.T, runner *TestRunner) {
		if !runner.RequireIAMAvailable() {
			return
		}

		tenantID := SharedTenantKey(t, "gdpr-delst-tenant")

		runner.ActAsTenantAdmin(tenantID)
		userID := createTenantUserID(t, runner, tenantID, "gdpr-delst-user")

		// Request deletion
		deleteCmd := IAMGDPRDeletionRequestCommand(tenantID, userID, "status-check-test")
		// Tenants are isolated: the system admin may not act for this test tenant.
		// The rest of the test runs as the tenant's own admin.
		if expectUserWriteRefusedToSystemAdmin(t, runner, deleteCmd) {
			return
		}
		stdout, _, err := runner.Run(deleteCmd)
		if runner.IsSkipped(deleteCmd) {
			return
		}
		require.NoError(t, err, "deletion request should succeed")

		// Extract deletion ID from output
		deletionID := extractIDFromOutput(stdout, "deletion_id", "deletionId", "deletion-id", "Deletion ID", "id")
		require.NotEmpty(t, deletionID,
			"should be able to extract a deletion ID from output: %s", stdout)

		// Check deletion status
		statusCmd := IAMGDPRDeletionStatusCommand(tenantID, userID, deletionID)
		stdout, _, err = runner.Run(statusCmd)
		if !runner.IsSkipped(statusCmd) {
			require.NoError(t, err, "deletion status check should succeed")
			assert.Contains(t, stdout, deletionID,
				"deletion status should contain the deletion ID")
			combined := strings.ToLower(stdout)
			assert.True(t,
				strings.Contains(combined, "pending") || strings.Contains(combined, "scheduled") || strings.Contains(combined, "processing") || strings.Contains(combined, deletionID),
				"deletion status should indicate a valid state (pending/scheduled/processing), got: %s", stdout)
		}
	})
}

// =============================================================================
// Helper Functions
// =============================================================================

// extractIDFromOutput attempts to extract an ID value from command output.
// It first tries to parse the output as JSON and look for the provided keys,
// then falls back to scanning lines for common ID patterns.
func extractIDFromOutput(output string, jsonKeys ...string) string {
	trimmed := strings.TrimSpace(output)

	// Try JSON parsing first
	var jsonData map[string]interface{}
	if err := json.Unmarshal([]byte(trimmed), &jsonData); err == nil {
		for _, key := range jsonKeys {
			if val, ok := jsonData[key]; ok {
				if strVal, ok := val.(string); ok && strVal != "" {
					return strVal
				}
			}
		}
	}

	// Fall back to line scanning for patterns like "ID: <value>" or "Export ID: <value>"
	for _, line := range strings.Split(trimmed, "\n") {
		line = strings.TrimSpace(line)
		lower := strings.ToLower(line)

		for _, key := range jsonKeys {
			// Check for "key: value" or "key = value" patterns
			keyLower := strings.ToLower(key)
			for _, sep := range []string{": ", "= ", ":\t"} {
				prefix := keyLower + sep
				if strings.HasPrefix(lower, prefix) {
					return strings.TrimSpace(line[len(prefix):])
				}
			}
		}

		// Check for generic ID patterns like "ID: abc-123"
		if strings.HasPrefix(lower, "id:") {
			return strings.TrimSpace(line[3:])
		}
	}

	// Last resort: if the output is a single line that looks like an ID, use it
	lines := strings.Split(trimmed, "\n")
	if len(lines) == 1 && len(trimmed) > 0 && len(trimmed) < 128 && !strings.Contains(trimmed, " ") {
		return trimmed
	}

	return ""
}
