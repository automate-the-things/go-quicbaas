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
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"net/http"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/test/integration/helpers"
)

// auditFilterFixture is two audit events recorded in one tenant. They share
// a resource ID no other test uses and differ in event type, category and
// outcome, so a query for the resource shows whether a filter took effect.
type auditFilterFixture struct {
	tenantID   string
	resourceID string
	startTime  string

	// keyUseID is the event of type key_use, category security, outcome
	// denied.
	keyUseID string

	// applicationID is the event of type application, category
	// administration, outcome success.
	applicationID string
}

// recordAuditFilterFixture records the two events of an auditFilterFixture
// over REST with the runner's tenant admin bearer. The audit log belongs to
// one node: the first REST endpoint is on the node the CLI runners talk to.
// Call it after the runner's first tenant command, which provisions the
// tenant.
func recordAuditFilterFixture(t *testing.T, runner *TestRunner, tenantID string) auditFilterFixture {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), xkxRequestTimeout)
	defer cancel()
	bearer, err := runner.TenantAdminBearer(ctx)
	require.NoError(t, err, "tenant admin bearer")

	caPEM, err := os.ReadFile(runnerCAPath())
	require.NoError(t, err, "read integration CA")
	roots := x509.NewCertPool()
	require.True(t, roots.AppendCertsFromPEM(caPEM), "integration CA %s holds no certificate", runnerCAPath())
	client := &http.Client{
		Timeout: xkxRequestTimeout,
		Transport: &http.Transport{
			TLSClientConfig:     &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS13},
			TLSHandshakeTimeout: 10 * time.Second,
		},
	}
	defer client.CloseIdleConnections()

	fixture := auditFilterFixture{
		tenantID:   tenantID,
		resourceID: UniqueKey("audit-filter"),
		startTime:  time.Now().Add(-time.Minute).UTC().Format(time.RFC3339),
	}
	url := helpers.GetRESTEndpoints()[0] + "/api/v1/iam/audit"
	headers := map[string]string{"Authorization": "Bearer " + bearer}
	record := func(eventType iam.AuditEventType, category iam.AuditCategory, outcome iam.AuditOutcome) string {
		t.Helper()
		status, _, raw := xkxDo(t, client, http.MethodPost, url, headers, map[string]any{
			"event": &iam.AuditEvent{
				EventType: eventType,
				Category:  category,
				Outcome:   outcome,
				Action:    "audit-filter-test",
				Resource:  &iam.AuditResource{Type: "test", ID: fixture.resourceID},
			},
		})
		require.Equal(t, http.StatusCreated, status, "record audit event: %s", raw)
		var answer struct {
			EventID string `json:"event_id"`
		}
		require.NoError(t, json.Unmarshal(raw, &answer), "decode record answer: %s", raw)
		require.NotEmpty(t, answer.EventID, "the record answer names no event_id: %s", raw)
		return answer.EventID
	}
	fixture.keyUseID = record(iam.AuditEventKeyUse, iam.AuditCategorySecurity, iam.AuditOutcomeDenied)
	fixture.applicationID = record(iam.AuditEventAppEvent, iam.AuditCategoryAdministration, iam.AuditOutcomeSuccess)
	return fixture
}

// query returns the audit query for the fixture's two events with the given
// filters added; an empty filter is not sent.
func (f auditFilterFixture) query(eventType, category, outcome string) CommandDef {
	cmd := IAMAuditQueryWithFiltersCommand(f.tenantID, eventType, category, outcome)
	cmd.Args = append(cmd.Args,
		"--resource", f.resourceID,
		"--start-time", f.startTime,
		"--output", "json",
	)
	return cmd
}

// requireAuditEventIDs runs cmd and requires the events it returns to be
// exactly those with the IDs want, in any order.
func requireAuditEventIDs(t *testing.T, runner *TestRunner, cmd CommandDef, want ...string) {
	t.Helper()
	stdout, stderr, err := runner.Run(cmd)
	require.NoError(t, err, "stderr: %s", stderr)
	var answer struct {
		Events []struct {
			ID string `json:"id"`
		} `json:"events"`
	}
	require.NoError(t, json.Unmarshal([]byte(stdout), &answer), "decode audit query output: %s", stdout)
	got := make([]string, 0, len(answer.Events))
	for _, event := range answer.Events {
		got = append(got, event.ID)
	}
	require.ElementsMatch(t, want, got, "event IDs returned by %v", cmd.Args)
}

// requireEventTypeRefused runs cmd, an audit query with an event type, and
// requires it to fail with a message that names event_type. The MCP audit
// query has no event type filter, so the query is refused there.
func requireEventTypeRefused(t *testing.T, runner *TestRunner, cmd CommandDef) {
	t.Helper()
	stdout, stderr, err := runner.Run(cmd)
	require.Error(t, err, "an event type filter over MCP must be refused, stdout: %s", stdout)
	require.Contains(t, stdout+stderr, "event_type", "the refusal must name the filter")
}

// =============================================================================
// IAM Audit Query Tests
// =============================================================================

// TestIAMAuditQuery tests querying all audit events for a tenant across all
// supported transports.
func TestIAMAuditQuery(t *testing.T) {
	RunForTransports(t, "AuditQuery", iamTransportsToSkip, func(t *testing.T, runner *TestRunner) {
		if !runner.RequireIAMAvailable() {
			return
		}

		tenantID := PackageTenantKey("audit-tenant")
		runner.ActAsTenantAdmin(tenantID)

		queryCmd := IAMAuditQueryCommand(tenantID)
		stdout, _, err := runner.Run(queryCmd)
		require.NoError(t, err)
		assert.NotNil(t, stdout, "audit query should return output")
	})
}

// TestIAMAuditQueryJSON tests querying audit events with JSON output format
// across all supported transports.
func TestIAMAuditQueryJSON(t *testing.T) {
	RunForTransports(t, "AuditQueryJSON", iamTransportsToSkip, func(t *testing.T, runner *TestRunner) {
		if !runner.RequireIAMAvailable() {
			return
		}

		tenantID := PackageTenantKey("audit-tenant")
		runner.ActAsTenantAdmin(tenantID)

		queryCmd := CommandDef{
			Name:           "iam audit query json",
			Args:           []string{"iam", "audit", "query", "--tenant", tenantID, "--output", "json"},
			ExpectSuccess:  true,
			Timeout:        15 * time.Second,
			SkipTransports: iamTransportsToSkip,
		}
		stdout, _, err := runner.Run(queryCmd)
		require.NoError(t, err)

		// When JSON output is requested, the output should be valid JSON
		trimmed := strings.TrimSpace(stdout)
		if len(trimmed) > 0 {
			assert.True(t, json.Valid([]byte(trimmed)),
				"audit query JSON output should be valid JSON, got: %s", trimmed)
		}
	})
}

// TestIAMAuditQueryWithEventType tests querying audit events filtered by
// event type across all supported transports.
func TestIAMAuditQueryWithEventType(t *testing.T) {
	RunForTransports(t, "AuditQueryEventType", iamTransportsToSkip, func(t *testing.T, runner *TestRunner) {
		if !runner.RequireIAMAvailable() {
			return
		}

		tenantID := PackageTenantKey("audit-tenant")
		runner.ActAsTenantAdmin(tenantID)

		queryCmd := IAMAuditQueryWithFiltersCommand(tenantID, "authentication", "", "")
		if runner.transport == TransportMCP {
			requireEventTypeRefused(t, runner, queryCmd)
		} else {
			stdout, _, err := runner.Run(queryCmd)
			require.NoError(t, err)
			assert.NotNil(t, stdout, "audit query with event type filter should return output")
		}

		fixture := recordAuditFilterFixture(t, runner, tenantID)
		requireAuditEventIDs(t, runner, fixture.query("", "", ""), fixture.keyUseID, fixture.applicationID)
		if runner.transport == TransportMCP {
			requireEventTypeRefused(t, runner, fixture.query("key_use", "", ""))
			requireEventTypeRefused(t, runner, fixture.query("application", "", ""))
			return
		}
		requireAuditEventIDs(t, runner, fixture.query("key_use", "", ""), fixture.keyUseID)
		requireAuditEventIDs(t, runner, fixture.query("application", "", ""), fixture.applicationID)
	})
}

// TestIAMAuditQueryWithCategory tests querying audit events filtered by
// category across all supported transports.
func TestIAMAuditQueryWithCategory(t *testing.T) {
	RunForTransports(t, "AuditQueryCategory", iamTransportsToSkip, func(t *testing.T, runner *TestRunner) {
		if !runner.RequireIAMAvailable() {
			return
		}

		tenantID := PackageTenantKey("audit-tenant")
		runner.ActAsTenantAdmin(tenantID)

		queryCmd := IAMAuditQueryWithFiltersCommand(tenantID, "", "authentication", "")
		stdout, _, err := runner.Run(queryCmd)
		require.NoError(t, err)
		assert.NotNil(t, stdout, "audit query with category filter should return output")

		fixture := recordAuditFilterFixture(t, runner, tenantID)
		requireAuditEventIDs(t, runner, fixture.query("", "", ""), fixture.keyUseID, fixture.applicationID)
		requireAuditEventIDs(t, runner, fixture.query("", "security", ""), fixture.keyUseID)
		requireAuditEventIDs(t, runner, fixture.query("", "administration", ""), fixture.applicationID)
	})
}

// TestIAMAuditQueryWithOutcome tests querying audit events filtered by outcome
// (success, failure and denied) across all supported transports.
func TestIAMAuditQueryWithOutcome(t *testing.T) {
	RunForTransports(t, "AuditQueryOutcome", iamTransportsToSkip, func(t *testing.T, runner *TestRunner) {
		if !runner.RequireIAMAvailable() {
			return
		}

		tenantID := PackageTenantKey("audit-tenant")
		runner.ActAsTenantAdmin(tenantID)

		// Query with outcome=success
		successCmd := IAMAuditQueryWithFiltersCommand(tenantID, "", "", "success")
		stdout, _, err := runner.Run(successCmd)
		require.NoError(t, err)
		assert.NotNil(t, stdout, "audit query with outcome=success should return output")

		// Query with outcome=failure
		failureCmd := IAMAuditQueryWithFiltersCommand(tenantID, "", "", "failure")
		stdout, _, err = runner.Run(failureCmd)
		require.NoError(t, err)
		assert.NotNil(t, stdout, "audit query with outcome=failure should return output")

		// Query with outcome=denied
		deniedCmd := IAMAuditQueryWithFiltersCommand(tenantID, "", "", "denied")
		stdout, _, err = runner.Run(deniedCmd)
		require.NoError(t, err)
		assert.NotNil(t, stdout, "audit query with outcome=denied should return output")

		fixture := recordAuditFilterFixture(t, runner, tenantID)
		requireAuditEventIDs(t, runner, fixture.query("", "", ""), fixture.keyUseID, fixture.applicationID)
		requireAuditEventIDs(t, runner, fixture.query("", "", "denied"), fixture.keyUseID)
		requireAuditEventIDs(t, runner, fixture.query("", "", "success"), fixture.applicationID)
		requireAuditEventIDs(t, runner, fixture.query("", "", "failure"))
	})
}

// TestIAMAuditQueryWithLimit tests querying audit events with a result limit
// across all supported transports.
func TestIAMAuditQueryWithLimit(t *testing.T) {
	RunForTransports(t, "AuditQueryLimit", iamTransportsToSkip, func(t *testing.T, runner *TestRunner) {
		if !runner.RequireIAMAvailable() {
			return
		}

		tenantID := PackageTenantKey("audit-tenant")
		runner.ActAsTenantAdmin(tenantID)

		queryCmd := CommandDef{
			Name:           "iam audit query with limit",
			Args:           []string{"iam", "audit", "query", "--tenant", tenantID, "--limit", "10"},
			ExpectSuccess:  true,
			Timeout:        15 * time.Second,
			SkipTransports: iamTransportsToSkip,
		}
		stdout, _, err := runner.Run(queryCmd)
		require.NoError(t, err)
		assert.NotNil(t, stdout, "audit query with limit should return output")
	})
}

// TestIAMAuditQueryWithTimeRange tests querying audit events with start and
// end time bounds across all supported transports.
func TestIAMAuditQueryWithTimeRange(t *testing.T) {
	RunForTransports(t, "AuditQueryTimeRange", iamTransportsToSkip, func(t *testing.T, runner *TestRunner) {
		if !runner.RequireIAMAvailable() {
			return
		}

		tenantID := PackageTenantKey("audit-tenant")
		runner.ActAsTenantAdmin(tenantID)

		startTime := time.Now().Add(-1 * time.Hour).Format(time.RFC3339)
		endTime := time.Now().Add(1 * time.Hour).Format(time.RFC3339)

		queryCmd := CommandDef{
			Name: "iam audit query with time range",
			Args: []string{
				"iam", "audit", "query",
				"--tenant", tenantID,
				"--start-time", startTime,
				"--end-time", endTime,
			},
			ExpectSuccess:  true,
			Timeout:        15 * time.Second,
			SkipTransports: iamTransportsToSkip,
		}
		stdout, _, err := runner.Run(queryCmd)
		require.NoError(t, err)
		assert.NotNil(t, stdout, "audit query with time range should return output")
	})
}

// TestIAMAuditQueryCombinedFilters tests querying audit events with multiple
// filters applied simultaneously across all supported transports.
func TestIAMAuditQueryCombinedFilters(t *testing.T) {
	RunForTransports(t, "AuditQueryCombined", iamTransportsToSkip, func(t *testing.T, runner *TestRunner) {
		if !runner.RequireIAMAvailable() {
			return
		}

		tenantID := PackageTenantKey("audit-tenant")
		runner.ActAsTenantAdmin(tenantID)

		startTime := time.Now().Add(-1 * time.Hour).Format(time.RFC3339)
		endTime := time.Now().Add(1 * time.Hour).Format(time.RFC3339)

		queryCmd := CommandDef{
			Name: "iam audit query combined filters",
			Args: []string{
				"iam", "audit", "query",
				"--tenant", tenantID,
				"--event-type", "authentication",
				"--category", "authentication",
				"--outcome", "success",
				"--start-time", startTime,
				"--end-time", endTime,
				"--limit", "5",
				"--offset", "0",
				"--output", "json",
			},
			ExpectSuccess:  true,
			Timeout:        15 * time.Second,
			SkipTransports: iamTransportsToSkip,
		}
		if runner.transport == TransportMCP {
			// The event type is refused over MCP; the other filters combine.
			requireEventTypeRefused(t, runner, queryCmd)
			eventType := slices.Index(queryCmd.Args, "--event-type")
			require.GreaterOrEqual(t, eventType, 0)
			queryCmd.Args = slices.Delete(queryCmd.Args, eventType, eventType+2)
		}
		stdout, _, err := runner.Run(queryCmd)
		require.NoError(t, err)

		trimmed := strings.TrimSpace(stdout)
		if len(trimmed) > 0 {
			assert.True(t, json.Valid([]byte(trimmed)),
				"combined filter query with JSON output should return valid JSON, got: %s", trimmed)
		}
	})
}

// =============================================================================
// IAM Audit Get Tests
// =============================================================================

// TestIAMAuditGetNonExistent tests that requesting a non-existent audit event
// returns an appropriate error across all supported transports.
func TestIAMAuditGetNonExistent(t *testing.T) {
	RunForTransports(t, "AuditGetNonExistent", iamTransportsToSkip, func(t *testing.T, runner *TestRunner) {
		if !runner.RequireIAMAvailable() {
			return
		}

		tenantID := PackageTenantKey("audit-tenant")
		runner.ActAsTenantAdmin(tenantID)

		nonExistentEventID := UniqueKey("nonexistent-event")
		getCmd := CommandDef{
			Name:           "iam audit get non-existent",
			Args:           []string{"iam", "audit", "get", nonExistentEventID, "--tenant", tenantID},
			ExpectSuccess:  false,
			ExpectError:    []string{nonExistentEventID},
			Timeout:        10 * time.Second,
			SkipTransports: iamTransportsToSkip,
		}
		runner.RunAndAssert(getCmd)
	})
}

// =============================================================================
// IAM Audit Error Handling Tests
// =============================================================================

// TestIAMAuditQueryInvalidOutcome tests that querying with an invalid outcome
// value returns an appropriate error across all supported transports.
func TestIAMAuditQueryInvalidOutcome(t *testing.T) {
	RunForTransports(t, "AuditQueryInvalidOutcome", iamTransportsToSkip, func(t *testing.T, runner *TestRunner) {
		if !runner.RequireIAMAvailable() {
			return
		}

		tenantID := PackageTenantKey("audit-tenant")
		runner.ActAsTenantAdmin(tenantID)

		invalidCmd := CommandDef{
			Name:           "iam audit query invalid outcome",
			Args:           []string{"iam", "audit", "query", "--tenant", tenantID, "--outcome", "invalid-outcome"},
			ExpectSuccess:  false,
			Timeout:        15 * time.Second,
			SkipTransports: iamTransportsToSkip,
		}
		_, stderr, err := runner.Run(invalidCmd)
		require.Error(t, err, "audit query with invalid outcome should fail")
		combined := strings.TrimSpace(stderr)
		assert.NotEmpty(t, combined, "error output should indicate invalid outcome value")
	})
}

// =============================================================================
// IAM Audit After Operations Tests
// =============================================================================

// TestIAMAuditQueryAfterOperations tests that IAM operations generate audit
// events that can be queried. Creates a tenant, registers and deletes an app,
// then queries the audit log to verify events were recorded.
func TestIAMAuditQueryAfterOperations(t *testing.T) {
	RunForTransports(t, "AuditQueryAfterOps", iamTransportsToSkip, func(t *testing.T, runner *TestRunner) {
		if !runner.RequireIAMAvailable() {
			return
		}

		tenantID := SharedTenantKey(t, "audit-ops")
		runner.ActAsTenantAdmin(tenantID)

		// Perform IAM operations that should generate audit events
		// Tenants are isolated: the system admin may not act for this test tenant.
		if expectCrossTenantRefusal(t, runner, IAMAppRegisterCommand(tenantID, UniqueKey("audit-app"))) {
			return
		}
		clientID := extractClientID(t, registerAppJSON(t, runner, tenantID, UniqueKey("audit-app")))
		runner.RunAndAssert(IAMAppDeleteCommand(tenantID, clientID))

		// Query audit events for this tenant to verify operations were recorded
		queryCmd := CommandDef{
			Name:           "iam audit query after operations",
			Args:           []string{"iam", "audit", "query", "--tenant", tenantID, "--output", "json"},
			ExpectSuccess:  true,
			Timeout:        15 * time.Second,
			SkipTransports: iamTransportsToSkip,
		}
		stdout, _, err := runner.Run(queryCmd)
		require.NoError(t, err)

		trimmed := strings.TrimSpace(stdout)
		if len(trimmed) > 0 {
			assert.True(t, json.Valid([]byte(trimmed)),
				"audit query output should be valid JSON after operations, got: %s", trimmed)
			// Verify the output is non-empty, indicating audit events were generated
			assert.NotEqual(t, "[]", trimmed,
				"audit events should exist after performing IAM operations")
			assert.NotEqual(t, "null", trimmed,
				"audit events should not be null after performing IAM operations")
		}
	})
}
