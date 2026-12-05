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

package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/cli"
	"github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/logger"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/iam"
)

func TestNewIAMCommand(t *testing.T) {
	cmd := newIAMCommand()

	assert.NotNil(t, cmd)
	assert.Equal(t, "iam", cmd.Use)
	assert.NotEmpty(t, cmd.Short)
	assert.NotEmpty(t, cmd.Long)

	// Verify subcommands are registered
	subcommands := cmd.Commands()
	expectedSubcommands := []string{"tenant", "user", "role", "app", "policy", "mfa", "webauthn", "session", "pep", "audit", "admin", "gdpr", "invite", "provider", "identity"}

	assert.Len(t, subcommands, len(expectedSubcommands))

	for _, expected := range expectedSubcommands {
		found := false
		for _, sub := range subcommands {
			if sub.Use == expected {
				found = true
				break
			}
		}
		assert.True(t, found, "Expected subcommand '%s' not found", expected)
	}
}

// TestIAMCommandFlags tests that IAM command has the expected persistent flags.
func TestIAMCommandFlags(t *testing.T) {
	cmd := newIAMCommand()

	// Check for expected flags
	assert.NotNil(t, cmd.PersistentFlags().Lookup("output"))
	assert.NotNil(t, cmd.PersistentFlags().Lookup("yes"))
}

// TestIAMTenantIDRequired tests that tenant ID is required for tenant-scoped commands.
func TestIAMTenantIDRequired(t *testing.T) {
	// Save original factory and restore after test
	originalFactory := iamClientFactory
	defer func() {
		iamClientFactory = originalFactory
	}()

	// Replace factory with mock
	mockClient := newTestMockIAMClient()
	iamClientFactory = func() (iam.Client, error) {
		return mockClient, nil
	}

	tests := []struct {
		name        string
		commandFunc func() *cobra.Command
		args        []string
		expectError bool
	}{
		{
			name:        "user list without tenant",
			commandFunc: newIAMUserListCommand,
			args:        []string{},
			expectError: true,
		},
		{
			name:        "role list without tenant",
			commandFunc: newIAMRoleListCommand,
			args:        []string{},
			expectError: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cmd := tt.commandFunc()
			cmd.SetArgs(tt.args)

			// Don't set the tenant flag
			globalTenantID = ""

			err := cmd.Execute()
			if tt.expectError {
				assert.Error(t, err)
				assert.Contains(t, err.Error(), "tenant")
			}
		})
	}
}

// BenchmarkIAMCommandCreation benchmarks IAM command creation.
func BenchmarkIAMCommandCreation(b *testing.B) {
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		_ = newIAMCommand()
	}
}

// BenchmarkIAMSubcommandLookup benchmarks subcommand lookup.
func BenchmarkIAMSubcommandLookup(b *testing.B) {
	cmd := newIAMCommand()
	b.ResetTimer()
	b.ReportAllocs()

	for i := 0; i < b.N; i++ {
		_ = cmd.Commands()
	}
}

// TestIAMErrorHandling tests error handling in IAM commands.
func TestIAMErrorHandling(t *testing.T) {
	// Save original factory and restore after test
	originalFactory := iamClientFactory
	defer func() {
		iamClientFactory = originalFactory
	}()

	// Setup mock client that returns an error
	iamClientFactory = func() (iam.Client, error) {
		return nil, assert.AnError
	}

	cmd := newIAMTenantListCommand()
	err := cmd.Execute()

	require.Error(t, err)
	assert.Equal(t, assert.AnError, err)
}

// =============================================================================
// Session Command Tests
// =============================================================================

// commandHasPrefix checks if a subcommand's Use field starts with the expected name.
func commandHasPrefix(subcommands []*cobra.Command, expected string) bool {
	for _, sub := range subcommands {
		if sub.Use == expected || strings.HasPrefix(sub.Use, expected+" ") {
			return true
		}
	}
	return false
}

// TestNewIAMSessionCommand tests the session command structure.
func TestNewIAMSessionCommand(t *testing.T) {
	cmd := newIAMSessionCommand()
	assert.NotNil(t, cmd)
	assert.Equal(t, "session", cmd.Use)
	assert.NotEmpty(t, cmd.Short)
	assert.NotEmpty(t, cmd.Long)

	// Verify subcommands: list, get, revoke, revoke-all
	subcommands := cmd.Commands()
	expectedSubs := []string{"list", "get", "revoke", "revoke-all"}
	assert.GreaterOrEqual(t, len(subcommands), len(expectedSubs))

	for _, expected := range expectedSubs {
		assert.True(t, commandHasPrefix(subcommands, expected),
			"Expected subcommand '%s' not found in session command", expected)
	}
}

// TestIAMSessionListWithMock tests the session list command with a mock client.
func TestIAMSessionListWithMock(t *testing.T) {
	cleanup := testInitLogger(t)
	defer cleanup()

	originalFactory := iamClientFactory
	originalTenantID := globalTenantID
	originalOutputFormat := iamOutputFormat
	defer func() {
		iamClientFactory = originalFactory
		globalTenantID = originalTenantID
		iamOutputFormat = originalOutputFormat
	}()

	now := time.Now()
	mockClient := newTestMockIAMClient()
	mockClient.sessionClient.ListFunc = func(ctx context.Context, req *iam.ListSessionsRequest) (*iam.ListSessionsResponse, error) {
		return &iam.ListSessionsResponse{
			Sessions: []iam.Session{
				{
					ID:          "sess-123",
					UserID:      "user-456",
					TenantID:    req.TenantID,
					Created:     now,
					LastActive:  now,
					ExpiresAt:   now.Add(24 * time.Hour),
					MFAVerified: true,
					IPAddress:   "192.0.2.1",
					UserAgent:   "Mozilla/5.0",
				},
			},
			TotalCount: 1,
		}, nil
	}

	iamClientFactory = func() (iam.Client, error) { return mockClient, nil }
	globalTenantID = "test-tenant"
	iamOutputFormat = "table"
	cmd := newIAMSessionListCommand()
	sessionUserID = "user-456"
	buf := new(bytes.Buffer)
	cmd.SetOut(buf)

	err := cmd.Execute()
	assert.NoError(t, err)
}

// TestIAMSessionRevokeWithMock tests the session revoke command with a mock client.
func TestIAMSessionRevokeWithMock(t *testing.T) {
	cleanup := testInitLogger(t)
	defer cleanup()

	originalFactory := iamClientFactory
	originalTenantID := globalTenantID
	originalForce := iamForce
	defer func() {
		iamClientFactory = originalFactory
		globalTenantID = originalTenantID
		iamForce = originalForce
	}()

	revokedSessionID := ""
	mockClient := newTestMockIAMClient()
	mockClient.sessionClient.RevokeFunc = func(ctx context.Context, sessionID string) error {
		revokedSessionID = sessionID
		return nil
	}

	iamClientFactory = func() (iam.Client, error) { return mockClient, nil }
	globalTenantID = "test-tenant"
	iamForce = true // Skip confirmation

	cmd := newIAMSessionRevokeCommand()
	cmd.SetArgs([]string{"sess-123"})
	buf := new(bytes.Buffer)
	cmd.SetOut(buf)

	err := cmd.Execute()
	assert.NoError(t, err)
	assert.Equal(t, "sess-123", revokedSessionID)
}

// TestIAMSessionRevokeAllWithMock tests the session revoke-all command with a mock client.
func TestIAMSessionRevokeAllWithMock(t *testing.T) {
	cleanup := testInitLogger(t)
	defer cleanup()

	originalFactory := iamClientFactory
	originalTenantID := globalTenantID
	originalForce := iamForce
	originalSessionUserID := sessionUserID
	defer func() {
		iamClientFactory = originalFactory
		globalTenantID = originalTenantID
		iamForce = originalForce
		sessionUserID = originalSessionUserID
	}()

	revokedTenantID := ""
	revokedUserID := ""
	mockClient := newTestMockIAMClient()
	mockClient.sessionClient.RevokeAllFunc = func(ctx context.Context, tenantID, userID string) error {
		revokedTenantID = tenantID
		revokedUserID = userID
		return nil
	}

	iamClientFactory = func() (iam.Client, error) { return mockClient, nil }
	globalTenantID = "test-tenant"
	iamForce = true // Skip confirmation
	cmd := newIAMSessionRevokeAllCommand()
	sessionUserID = "test-user"
	buf := new(bytes.Buffer)
	cmd.SetOut(buf)

	err := cmd.Execute()
	assert.NoError(t, err)
	assert.Equal(t, "test-tenant", revokedTenantID)
	assert.Equal(t, "test-user", revokedUserID)
}

// =============================================================================
// Audit Command Tests
// =============================================================================

// TestNewIAMAuditCommand tests the audit command structure.
func TestNewIAMAuditCommand(t *testing.T) {
	cmd := newIAMAuditCommand()
	assert.NotNil(t, cmd)
	assert.Equal(t, "audit", cmd.Use)
	assert.NotEmpty(t, cmd.Short)
	assert.NotEmpty(t, cmd.Long)

	// Verify subcommands: query, get
	subcommands := cmd.Commands()
	assert.GreaterOrEqual(t, len(subcommands), 2)

	expectedSubs := []string{"query", "get"}
	for _, expected := range expectedSubs {
		assert.True(t, commandHasPrefix(subcommands, expected),
			"Expected subcommand '%s' not found in audit command", expected)
	}
}

// TestIAMAuditQueryJSONFormat tests audit query with JSON output.
func TestIAMAuditQueryJSONFormat(t *testing.T) {
	cleanup := testInitLogger(t)
	defer cleanup()

	originalFactory := iamClientFactory
	originalTenantID := globalTenantID
	originalOutputFormat := iamOutputFormat
	defer func() {
		iamClientFactory = originalFactory
		globalTenantID = originalTenantID
		iamOutputFormat = originalOutputFormat
	}()

	now := time.Now()
	mockClient := newTestMockIAMClient()
	mockClient.auditClient.QueryFunc = func(ctx context.Context, filter *iam.AuditFilter) (*iam.AuditQueryResponse, error) {
		return &iam.AuditQueryResponse{
			Events: []iam.AuditEvent{
				{
					ID:        "evt-123",
					TenantID:  filter.TenantID,
					EventType: iam.AuditEventTypeAuthentication,
					Action:    "user.login",
					Outcome:   iam.AuditOutcomeSuccess,
					Timestamp: now,
				},
			},
			TotalCount: 1,
		}, nil
	}

	iamClientFactory = func() (iam.Client, error) { return mockClient, nil }
	globalTenantID = "test-tenant"
	iamOutputFormat = "json"

	cmd := newIAMAuditQueryCommand()
	buf := new(bytes.Buffer)
	cmd.SetOut(buf)

	err := cmd.Execute()
	assert.NoError(t, err)
}

// TestIAMAuditGetJSONFormat tests audit get with JSON output.
func TestIAMAuditGetJSONFormat(t *testing.T) {
	cleanup := testInitLogger(t)
	defer cleanup()

	originalFactory := iamClientFactory
	originalTenantID := globalTenantID
	originalOutputFormat := iamOutputFormat
	defer func() {
		iamClientFactory = originalFactory
		globalTenantID = originalTenantID
		iamOutputFormat = originalOutputFormat
	}()

	now := time.Now()
	mockClient := newTestMockIAMClient()
	mockClient.auditClient.GetFunc = func(ctx context.Context, tenantID, eventID string) (*iam.AuditEvent, error) {
		return &iam.AuditEvent{
			ID:        eventID,
			TenantID:  tenantID,
			EventType: iam.AuditEventTypeAuthentication,
			Action:    "user.login",
			Outcome:   iam.AuditOutcomeSuccess,
			Timestamp: now,
		}, nil
	}

	iamClientFactory = func() (iam.Client, error) { return mockClient, nil }
	globalTenantID = "test-tenant"
	iamOutputFormat = "json"

	cmd := newIAMAuditGetCommand()
	cmd.SetArgs([]string{"evt-123"})
	buf := new(bytes.Buffer)
	cmd.SetOut(buf)

	err := cmd.Execute()
	assert.NoError(t, err)
}

// =============================================================================
// PEP Command Tests
// =============================================================================

// TestIAMPEPCheckWithMock tests the PEP check command with a mock client.
func TestIAMPEPCheckWithMock(t *testing.T) {
	cleanup := testInitLogger(t)
	defer cleanup()

	originalFactory := iamClientFactory
	originalTenantID := globalTenantID
	originalOutputFormat := iamOutputFormat
	originalPepSubject := pepSubject
	originalPepAction := pepAction
	originalPepResource := pepResource
	defer func() {
		iamClientFactory = originalFactory
		globalTenantID = originalTenantID
		iamOutputFormat = originalOutputFormat
		pepSubject = originalPepSubject
		pepAction = originalPepAction
		pepResource = originalPepResource
	}()

	mockClient := newTestMockIAMClient()
	mockClient.pepClient.CheckFunc = func(ctx context.Context, req *iam.CheckRequest) (*iam.CheckResponse, error) {
		return &iam.CheckResponse{
			Allowed:          true,
			MatchedPolicy:    "admin-policy",
			MatchedRule:      "allow-all",
			EvaluationTimeNs: 150000,
		}, nil
	}

	iamClientFactory = func() (iam.Client, error) { return mockClient, nil }
	globalTenantID = "test-tenant"
	iamOutputFormat = "table"

	// Define values as constants BEFORE creating command
	// because Cobra's StringVar sets the global to default when the flag is defined
	testSubject := `{"id":"user1","roles":["admin"]}`
	testAction := "read"
	testResource := "keys/foo"

	cmd := newIAMPEPCheckCommand()
	cmd.SetArgs([]string{"--subject", testSubject, "--action", testAction, "--resource", testResource})
	buf := new(bytes.Buffer)
	cmd.SetOut(buf)

	err := cmd.Execute()
	assert.NoError(t, err)
}

// TestIAMPEPCheckJSONFormat tests PEP check with JSON output.
func TestIAMPEPCheckJSONFormat(t *testing.T) {
	cleanup := testInitLogger(t)
	defer cleanup()

	originalFactory := iamClientFactory
	originalTenantID := globalTenantID
	originalOutputFormat := iamOutputFormat
	originalPepSubject := pepSubject
	originalPepAction := pepAction
	originalPepResource := pepResource
	defer func() {
		iamClientFactory = originalFactory
		globalTenantID = originalTenantID
		iamOutputFormat = originalOutputFormat
		pepSubject = originalPepSubject
		pepAction = originalPepAction
		pepResource = originalPepResource
	}()

	mockClient := newTestMockIAMClient()
	mockClient.pepClient.CheckFunc = func(ctx context.Context, req *iam.CheckRequest) (*iam.CheckResponse, error) {
		return &iam.CheckResponse{
			Allowed:          false,
			EvaluationTimeNs: 100000,
			Reason:           "No matching policy found",
		}, nil
	}

	iamClientFactory = func() (iam.Client, error) { return mockClient, nil }
	globalTenantID = "test-tenant"
	iamOutputFormat = "json"

	testSubject := `{"id":"user1","roles":["viewer"]}`
	testAction := "write"
	testResource := "keys/bar"

	cmd := newIAMPEPCheckCommand()
	cmd.SetArgs([]string{"--subject", testSubject, "--action", testAction, "--resource", testResource})
	buf := new(bytes.Buffer)
	cmd.SetOut(buf)

	err := cmd.Execute()
	assert.NoError(t, err)
}

// =============================================================================
// Error Handling Tests
// =============================================================================

// TestIAMCommands_ClientError checks that an error from the IAM client is
// returned by the session, audit and PEP commands.
func TestIAMCommands_ClientError(t *testing.T) {
	cleanup := testInitLogger(t)
	defer cleanup()

	originalFactory := iamClientFactory
	originalTenantID := globalTenantID
	originalSessionUserID := sessionUserID
	originalPepSubject := pepSubject
	originalPepAction := pepAction
	originalPepResource := pepResource
	originalPepContext := pepContext
	defer func() {
		iamClientFactory = originalFactory
		globalTenantID = originalTenantID
		sessionUserID = originalSessionUserID
		pepSubject = originalPepSubject
		pepAction = originalPepAction
		pepResource = originalPepResource
		pepContext = originalPepContext
	}()

	tests := []struct {
		name      string
		setupMock func(m *testMockIAMClient)
		cmd       func() *cobra.Command
		args      []string
	}{
		{
			name: "session list",
			setupMock: func(m *testMockIAMClient) {
				m.sessionClient.ListFunc = func(ctx context.Context, req *iam.ListSessionsRequest) (*iam.ListSessionsResponse, error) {
					return nil, assert.AnError
				}
			},
			cmd:  newIAMSessionListCommand,
			args: []string{"--user", "test-user"},
		},
		{
			name: "audit query",
			setupMock: func(m *testMockIAMClient) {
				m.auditClient.QueryFunc = func(ctx context.Context, filter *iam.AuditFilter) (*iam.AuditQueryResponse, error) {
					return nil, assert.AnError
				}
			},
			cmd: newIAMAuditQueryCommand,
		},
		{
			name: "pep check",
			setupMock: func(m *testMockIAMClient) {
				m.pepClient.CheckFunc = func(ctx context.Context, req *iam.CheckRequest) (*iam.CheckResponse, error) {
					return nil, assert.AnError
				}
			},
			cmd:  newIAMPEPCheckCommand,
			args: []string{"--subject", `{"id":"user1"}`, "--action", "read", "--resource", "keys/foo"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mockClient := newTestMockIAMClient()
			tt.setupMock(mockClient)
			iamClientFactory = func() (iam.Client, error) { return mockClient, nil }
			globalTenantID = "test-tenant"

			cmd := tt.cmd()
			// A non-nil slice keeps cobra from parsing the test binary's own flags.
			cmd.SetArgs(append([]string{}, tt.args...))

			err := cmd.Execute()
			assert.ErrorContains(t, err, assert.AnError.Error())
		})
	}
}

// TestIAMSessionList_NoUserNoToken checks that session list without --user
// fails when no stored token names the current user. HOME points at an empty
// temp dir so the host's own token is never read.
func TestIAMSessionList_NoUserNoToken(t *testing.T) {
	cleanupLog := testInitLogger(t)
	defer cleanupLog()

	origTenant := globalTenantID
	defer func() { globalTenantID = origTenant }()

	t.Setenv("HOME", t.TempDir())

	cmd := newIAMSessionListCommand()
	globalTenantID = "test-tenant"

	err := runIAMSessionListCommand(cmd, []string{})
	assert.ErrorContains(t, err, "failed to get current user ID")
}

// TestTruncateString tests the truncateString helper function.

// =============================================================================
// Benchmarks
// =============================================================================

// BenchmarkIAMSessionCommandCreation benchmarks session command creation.
func BenchmarkIAMSessionCommandCreation(b *testing.B) {
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		_ = newIAMSessionCommand()
	}
}

// BenchmarkIAMAuditCommandCreation benchmarks audit command creation.
func BenchmarkIAMAuditCommandCreation(b *testing.B) {
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		_ = newIAMAuditCommand()
	}
}

// BenchmarkIAMPEPCommandCreation benchmarks PEP command creation.
func BenchmarkIAMPEPCommandCreation(b *testing.B) {
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		_ = newIAMPEPCommand()
	}
}

func testInitLogger(t *testing.T) func() {
	origLog := log
	logConfig := logger.LogConfig{
		Level:     "error",
		Output:    "stderr",
		Component: "test",
	}
	testLog, err := logger.New(logConfig)
	require.NoError(t, err)
	log = testLog
	return func() {
		log = origLog
	}
}

// TestIAMTestMain initializes the test environment for IAM tests.
func init() {
	// Initialize logger for tests
	logConfig := logger.LogConfig{
		Level:     "error",
		Output:    "stderr",
		Component: "test",
	}
	testLog, err := logger.New(logConfig)
	if err != nil {
		panic(err)
	}
	log = testLog
}

// =============================================================================
// IAM Command Tests - Factory Error Paths
// =============================================================================

// TestIAMCommands_FactoryError runs every IAM command with a client factory
// that fails and checks that the factory error reaches the caller.
func TestIAMCommands_FactoryError(t *testing.T) {
	cleanup := testInitLogger(t)
	defer cleanup()

	origFactory := iamClientFactory
	defer func() { iamClientFactory = origFactory }()

	iamClientFactory = func() (iam.Client, error) {
		return nil, errors.New(errors.ErrUnavailable, "test", "connection failed")
	}

	tests := []struct {
		name   string
		newCmd func() *cobra.Command
		run    func(*cobra.Command, []string) error
		args   []string
		// setup sets the flag variables after the command is built,
		// because building a command resets them to their defaults.
		setup func()
	}{
		// App
		{"app register", newIAMAppRegisterCommand, runIAMAppRegisterCommand, nil, func() {
			iamAppName = "test-app"
			globalTenantID = "tenant_test"
		}},
		{"app get", newIAMAppGetCommand, runIAMAppGetCommand, []string{"app_test123"}, nil},
		{"app update", newIAMAppUpdateCommand, runIAMAppUpdateCommand, []string{"app_test123"}, nil},
		{"app delete", newIAMAppDeleteCommand, runIAMAppDeleteCommand, []string{"app_test123"}, func() {
			iamForce = true
		}},
		{"app list", newIAMAppListCommand, runIAMAppListCommand, nil, func() {
			globalTenantID = "tenant_test"
		}},
		{"app rotate-secret", newIAMAppRotateSecretCommand, runIAMAppRotateSecretCommand, []string{"app_test123"}, nil},

		// Audit
		{"audit query", newIAMAuditQueryCommand, runIAMAuditQueryCommand, nil, func() {
			globalTenantID = "tenant_test"
		}},
		{"audit get", newIAMAuditGetCommand, runIAMAuditGetCommand, []string{"event_test123"}, nil},

		// GDPR
		{"gdpr consent grant", newIAMGDPRConsentGrantCommand, runIAMGDPRConsentGrantCommand, nil, func() {
			gdprUserID = "user_test123"
			gdprPurpose = "marketing"
			globalTenantID = "tenant_test"
		}},
		{"gdpr consent withdraw", newIAMGDPRConsentWithdrawCommand, runIAMGDPRConsentWithdrawCommand, nil, func() {
			gdprUserID = "user_test123"
			gdprPurpose = "marketing"
			globalTenantID = "tenant_test"
			iamForce = true
		}},
		{"gdpr consent get", newIAMGDPRConsentGetCommand, runIAMGDPRConsentGetCommand, nil, func() {
			gdprUserID = "user_test123"
			gdprPurpose = "marketing"
			globalTenantID = "tenant_test"
		}},
		{"gdpr consent list", newIAMGDPRConsentListCommand, runIAMGDPRConsentListCommand, nil, func() {
			gdprUserID = "user_test123"
			globalTenantID = "tenant_test"
		}},
		{"gdpr export request", newIAMGDPRExportRequestCommand, runIAMGDPRExportRequestCommand, nil, func() {
			gdprUserID = "user_test123"
			globalTenantID = "tenant_test"
		}},
		{"gdpr export status", newIAMGDPRExportStatusCommand, runIAMGDPRExportStatusCommand, nil, func() {
			gdprExportID = "req_test123"
			globalTenantID = "tenant_test"
		}},
		{"gdpr deletion request", newIAMGDPRDeletionRequestCommand, runIAMGDPRDeletionRequestCommand, nil, func() {
			gdprUserID = "user_test123"
			globalTenantID = "tenant_test"
			iamForce = true
		}},
		{"gdpr deletion cancel", newIAMGDPRDeletionCancelCommand, runIAMGDPRDeletionCancelCommand, nil, func() {
			gdprDeletionID = "req_test123"
			globalTenantID = "tenant_test"
		}},
		{"gdpr deletion status", newIAMGDPRDeletionStatusCommand, runIAMGDPRDeletionStatusCommand, nil, func() {
			gdprDeletionID = "req_test123"
			globalTenantID = "tenant_test"
		}},

		// Role
		{"role create", newIAMRoleCreateCommand, runIAMRoleCreateCommand, []string{"role_test"}, func() {
			iamRoleName = "test-role"
			globalTenantID = "tenant_test"
		}},
		{"role get", newIAMRoleGetCommand, runIAMRoleGetCommand, []string{"role_test123"}, func() {
			iamRoleID = "role_test123"
		}},
		{"role update", newIAMRoleUpdateCommand, runIAMRoleUpdateCommand, []string{"role_test123"}, func() {
			iamRoleID = "role_test123"
		}},
		{"role delete", newIAMRoleDeleteCommand, runIAMRoleDeleteCommand, []string{"role_test123"}, func() {
			iamRoleID = "role_test123"
		}},
		{"role list", newIAMRoleListCommand, runIAMRoleListCommand, nil, func() {
			globalTenantID = "tenant_test"
		}},
		{"role assign", newIAMRoleAssignCommand, runIAMRoleAssignCommand, []string{"role_test123", "user_test123"}, func() {
			iamRoleID = "role_test123"
			iamRoleUserID = "user_test123"
		}},
		{"role revoke", newIAMRoleRevokeCommand, runIAMRoleRevokeCommand, []string{"role_test123", "user_test123"}, func() {
			iamRoleID = "role_test123"
			iamRoleUserID = "user_test123"
		}},

		// Policy
		{"policy apply", newIAMPolicyApplyCommand, runIAMPolicyApplyCommand, nil, func() {
			globalTenantID = "tenant_test"
		}},
		{"policy get", newIAMPolicyGetCommand, runIAMPolicyGetCommand, []string{"policy_test123"}, nil},
		{"policy delete", newIAMPolicyDeleteCommand, runIAMPolicyDeleteCommand, []string{"policy_test123"}, nil},
		{"policy list", newIAMPolicyListCommand, runIAMPolicyListCommand, nil, func() {
			globalTenantID = "tenant_test"
		}},
		{"policy validate", newIAMPolicyValidateCommand, runIAMPolicyValidateCommand, []string{`{"effect": "allow"}`}, nil},
		{"policy test", newIAMPolicyTestCommand, runIAMPolicyTestCommand, []string{"policy_test123"}, func() {
			iamPolicySubject = "user_test123"
			iamPolicyAction = "read"
			iamPolicyResource = "document/123"
			globalTenantID = "tenant_test"
		}},

		// Session
		{"session list", newIAMSessionListCommand, runIAMSessionListCommand, nil, func() {
			sessionUserID = "user_test123"
			globalTenantID = "tenant_test"
		}},
		{"session get", newIAMSessionGetCommand, runIAMSessionGetCommand, []string{"session_test123"}, nil},
		{"session revoke", newIAMSessionRevokeCommand, runIAMSessionRevokeCommand, []string{"session_test123"}, nil},
		{"session revoke-all", newIAMSessionRevokeAllCommand, runIAMSessionRevokeAllCommand, nil, func() {
			sessionUserID = "user_test123"
			globalTenantID = "tenant_test"
		}},

		// MFA
		{"mfa status", newMFAStatusCommand, runMFAStatusCommand, nil, func() {
			mfaUserID = "user_test123"
			globalTenantID = "tenant_test"
		}},
		{"mfa enroll", newMFAEnrollCommand, runMFAEnrollCommand, nil, func() {
			mfaUserID = "user_test123"
			mfaMethod = "totp"
			globalTenantID = "tenant_test"
		}},
		{"mfa verify", newMFAVerifyCommand, runMFAVerifyCommand, []string{"enroll_test123"}, func() {
			mfaCode = "123456"
		}},
		{"mfa disable", newMFADisableCommand, runMFADisableCommand, nil, func() {
			mfaUserID = "user_test123"
			globalTenantID = "tenant_test"
			iamForce = true
		}},
		{"mfa backup-codes status", newMFABackupCodesStatusCommand, runMFABackupCodesStatusCommand, nil, func() {
			mfaUserID = "user_test123"
			globalTenantID = "tenant_test"
		}},
		{"mfa backup-codes generate", newMFABackupCodesGenerateCommand, runMFABackupCodesGenerateCommand, nil, func() {
			mfaUserID = "user_test123"
			globalTenantID = "tenant_test"
		}},

		// PEP
		{"pep check", newIAMPEPCheckCommand, runIAMPEPCheckCommand, nil, func() {
			pepSubject = "user_test123"
			pepAction = "read"
			pepResource = "document/123"
			globalTenantID = "tenant_test"
		}},
		{"pep check-batch", newIAMPEPCheckBatchCommand, runIAMPEPCheckBatchCommand, nil, func() {
			pepFile = ""
			globalTenantID = "tenant_test"
		}},

		// Federation
		{"provider create", newIAMProviderCreateCommand, runIAMProviderCreateCommand, nil, func() {
			providerName = "test-provider"
			providerType = "oidc"
			globalTenantID = "tenant_test"
		}},
		{"provider get", newIAMProviderGetCommand, runIAMProviderGetCommand, nil, func() {
			providerID = "provider_test123"
			globalTenantID = "tenant_test"
		}},
		{"provider update", newIAMProviderUpdateCommand, runIAMProviderUpdateCommand, nil, func() {
			providerID = "provider_test123"
			globalTenantID = "tenant_test"
		}},
		{"provider delete", newIAMProviderDeleteCommand, runIAMProviderDeleteCommand, nil, func() {
			providerID = "provider_test123"
			globalTenantID = "tenant_test"
			iamForce = true
		}},
		{"provider list", newIAMProviderListCommand, runIAMProviderListCommand, nil, func() {
			globalTenantID = "tenant_test"
		}},
		{"identity link", newIAMIdentityLinkCommand, runIAMIdentityLinkCommand, nil, func() {
			identityUserID = "user_test123"
			identityProviderID = "provider_test123"
			globalTenantID = "tenant_test"
		}},
		{"identity unlink", newIAMIdentityUnlinkCommand, runIAMIdentityUnlinkCommand, nil, func() {
			identityUserID = "user_test123"
			identityProviderID = "provider_test123"
			globalTenantID = "tenant_test"
			iamForce = true
		}},
		{"identity list", newIAMIdentityListCommand, runIAMIdentityListCommand, nil, func() {
			identityUserID = "user_test123"
			globalTenantID = "tenant_test"
		}},
	}

	// These commands reject their input before they build a client, so the
	// row checks the input error instead of the factory error.
	inputErrors := map[string]string{
		"app update":      "at least one of --name, --redirect-uri, or --redirect-uris must be specified",
		"role update":     "at least one of --name or --description must be specified",
		"policy apply":    "failed to read policy file",
		"policy validate": "failed to read policy file",
		"policy test":     "failed to parse subject JSON",
		"pep check":       "failed to parse subject JSON",
		"pep check-batch": "failed to read batch file",
		"provider create": "either --provider or --provider-id is required",
		"provider update": "at least one update flag must be specified",
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cmd := tt.newCmd()
			if tt.setup != nil {
				tt.setup()
			}
			wantErr, ok := inputErrors[tt.name]
			if !ok {
				wantErr = "connection failed"
			}
			err := tt.run(cmd, tt.args)
			assert.ErrorContains(t, err, wantErr)
		})
	}
}

// =============================================================================
// Command Structure Tests
// =============================================================================

// TestIAMSubcommands_Structure checks that each IAM command group has its
// name, a short description and at least one subcommand.
func TestIAMSubcommands_Structure(t *testing.T) {
	tests := []struct {
		use    string
		newCmd func() *cobra.Command
	}{
		{"app", newIAMAppCommand},
		{"gdpr", newIAMGDPRCommand},
		{"role", newIAMRoleCommand},
		{"policy", newIAMPolicyCommand},
		{"mfa", newIAMMFACommand},
		{"pep", newIAMPEPCommand},
		{"provider", newIAMProviderCommand},
		{"identity", newIAMIdentityCommand},
	}

	for _, tt := range tests {
		t.Run(tt.use, func(t *testing.T) {
			cmd := tt.newCmd()
			require.NotNil(t, cmd)
			assert.Equal(t, tt.use, cmd.Use)
			assert.NotEmpty(t, cmd.Short)
			assert.NotEmpty(t, cmd.Commands())
		})
	}
}

// =============================================================================
// Command Structure Tests
// =============================================================================

func TestNewIAMAdminAssignmentCommand_StructureComplete(t *testing.T) {
	cmd := newIAMAdminAssignmentCommand()
	require.NotNil(t, cmd)
	assert.Equal(t, "assignment", cmd.Use)
	assert.NotEmpty(t, cmd.Short)
	assert.NotEmpty(t, cmd.Long)

	expectedSubcmds := []string{"create", "get", "update", "delete", "list"}
	for _, expected := range expectedSubcmds {
		found := false
		for _, sub := range cmd.Commands() {
			if sub.Use == expected || sub.Name() == expected {
				found = true
				break
			}
		}
		assert.True(t, found, "Expected subcommand %s not found", expected)
	}
}

func TestNewIAMAdminCheckPermissionCommand_StructureComplete(t *testing.T) {
	cmd := newIAMAdminCheckPermissionCommand()
	require.NotNil(t, cmd)
	assert.Equal(t, "check-permission", cmd.Use)
	assert.NotEmpty(t, cmd.Short)
	assert.NotEmpty(t, cmd.Long)
	assert.NotNil(t, cmd.Flags().Lookup("user-id"))
	assert.NotNil(t, cmd.Flags().Lookup("permission"))
}

func TestNewIAMAdminAssignmentCreateCommand_Flags(t *testing.T) {
	cmd := newIAMAdminAssignmentCreateCommand()
	require.NotNil(t, cmd)
	assert.NotNil(t, cmd.Flags().Lookup("user"))
	assert.NotNil(t, cmd.Flags().Lookup("role"))
	assert.NotNil(t, cmd.Flags().Lookup("tenant-ids"))
	assert.NotNil(t, cmd.Flags().Lookup("permissions"))
	assert.NotNil(t, cmd.Flags().Lookup("denied-permissions"))
	assert.NotNil(t, cmd.Flags().Lookup("expires-at"))
	assert.NotNil(t, cmd.Flags().Lookup("granted-by"))
}

func TestNewIAMAdminAssignmentGetCommand_Flags(t *testing.T) {
	cmd := newIAMAdminAssignmentGetCommand()
	require.NotNil(t, cmd)
	assert.NotNil(t, cmd.Flags().Lookup("assignment-id"))
}

func TestNewIAMAdminAssignmentUpdateCommand_Flags(t *testing.T) {
	cmd := newIAMAdminAssignmentUpdateCommand()
	require.NotNil(t, cmd)
	assert.NotNil(t, cmd.Flags().Lookup("assignment-id"))
	assert.NotNil(t, cmd.Flags().Lookup("role"))
	assert.NotNil(t, cmd.Flags().Lookup("tenant-ids"))
	assert.NotNil(t, cmd.Flags().Lookup("permissions"))
	assert.NotNil(t, cmd.Flags().Lookup("expires-at"))
	assert.NotNil(t, cmd.Flags().Lookup("active"))
}

func TestNewIAMAdminAssignmentDeleteCommand_Flags(t *testing.T) {
	cmd := newIAMAdminAssignmentDeleteCommand()
	require.NotNil(t, cmd)
	assert.NotNil(t, cmd.Flags().Lookup("assignment-id"))
}

func TestNewIAMAdminImpersonateStartCommand_Flags(t *testing.T) {
	cmd := newIAMAdminImpersonateStartCommand()
	require.NotNil(t, cmd)
	// No --admin-user-id: the acting admin is the authenticated caller,
	// never named on the command line (go-quicbaas#383).
	assert.Nil(t, cmd.Flags().Lookup("admin-user-id"))
	assert.NotNil(t, cmd.Flags().Lookup("target-user-id"))
	assert.NotNil(t, cmd.Flags().Lookup("tenant-id"))
	assert.NotNil(t, cmd.Flags().Lookup("reason"))
}

func TestNewIAMAdminImpersonateEndCommand_Flags(t *testing.T) {
	cmd := newIAMAdminImpersonateEndCommand()
	require.NotNil(t, cmd)
	assert.NotNil(t, cmd.Flags().Lookup("session-id"))
}

// =============================================================================
// Policy Apply - Success & Error Paths (covers YAML parsing, metadata)
// =============================================================================

func TestIAMPolicyApply_Success(t *testing.T) {
	_, cleanup := setupIAMMock(t)
	defer cleanup()
	cleanupLog := testInitLogger(t)
	defer cleanupLog()

	tmpDir := t.TempDir()
	policyPath := filepath.Join(tmpDir, "policy.yaml")
	policyYAML := `apiVersion: abac.quicbaas.io/v1
kind: Policy
metadata:
  name: test-policy
  tenant: tenant_test
  description: A test policy
spec:
  rules:
    - name: allow-read
      effect: allow
      actions: [read]
    - name: deny-delete
      effect: deny
      actions: [delete]
`
	err := os.WriteFile(policyPath, []byte(policyYAML), 0o600)
	assert.NoError(t, err)

	cmd := newIAMPolicyApplyCommand()
	iamPolicyFile = policyPath
	iamOutputFormat = "table"

	err = runIAMPolicyApplyCommand(cmd, []string{})
	assert.NoError(t, err)
}

func TestIAMPolicyApply_SuccessJSON(t *testing.T) {
	_, cleanup := setupIAMMock(t)
	defer cleanup()
	cleanupLog := testInitLogger(t)
	defer cleanupLog()

	tmpDir := t.TempDir()
	policyPath := filepath.Join(tmpDir, "policy.yaml")
	policyYAML := `apiVersion: abac.quicbaas.io/v1
kind: Policy
metadata:
  name: json-policy
  tenant: tenant_test
spec:
  rules:
    - name: allow-all
      effect: allow
`
	err := os.WriteFile(policyPath, []byte(policyYAML), 0o600)
	assert.NoError(t, err)

	cmd := newIAMPolicyApplyCommand()
	iamPolicyFile = policyPath
	iamOutputFormat = "json"

	err = runIAMPolicyApplyCommand(cmd, []string{})
	assert.NoError(t, err)
}

func TestIAMPolicyApply_InvalidYAML(t *testing.T) {
	_, cleanup := setupIAMMock(t)
	defer cleanup()
	cleanupLog := testInitLogger(t)
	defer cleanupLog()

	tmpDir := t.TempDir()
	policyPath := filepath.Join(tmpDir, "bad.yaml")
	err := os.WriteFile(policyPath, []byte("{{invalid yaml content"), 0o600)
	assert.NoError(t, err)

	cmd := newIAMPolicyApplyCommand()
	iamPolicyFile = policyPath

	err = runIAMPolicyApplyCommand(cmd, []string{})
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "failed to parse policy YAML")
}

// =============================================================================
// Policy Validate - Success & Error Paths (covers 8.8% -> ~90%)
// =============================================================================

func TestIAMPolicyValidate_Success(t *testing.T) {
	_, cleanup := setupIAMMock(t)
	defer cleanup()
	cleanupLog := testInitLogger(t)
	defer cleanupLog()

	tmpDir := t.TempDir()
	policyPath := filepath.Join(tmpDir, "valid-policy.yaml")
	policyYAML := `apiVersion: abac.quicbaas.io/v1
kind: Policy
metadata:
  name: valid-policy
  tenant: tenant_test
spec:
  rules:
    - name: allow-read
      effect: allow
`
	err := os.WriteFile(policyPath, []byte(policyYAML), 0o600)
	assert.NoError(t, err)

	cmd := newIAMPolicyValidateCommand()
	iamPolicyFile = policyPath

	err = runIAMPolicyValidateCommand(cmd, []string{})
	assert.NoError(t, err)
}

func TestIAMPolicyValidate_ValidationFailed(t *testing.T) {
	mockClient, cleanup := setupIAMMock(t)
	defer cleanup()
	cleanupLog := testInitLogger(t)
	defer cleanupLog()

	mockClient.policyClient.ValidateFunc = func(ctx context.Context, tenantID string, policy *iam.Policy) (*iam.ValidationResult, error) {
		return &iam.ValidationResult{
			Valid: false,
			Errors: []iam.ValidationError{
				{Field: "rules[0].effect", Message: "effect must be 'allow' or 'deny'"},
			},
		}, nil
	}

	tmpDir := t.TempDir()
	policyPath := filepath.Join(tmpDir, "invalid-policy.yaml")
	policyYAML := `metadata:
  name: bad-policy
  tenant: tenant_test
spec:
  rules:
    - name: bad-rule
      effect: invalid
`
	err := os.WriteFile(policyPath, []byte(policyYAML), 0o600)
	assert.NoError(t, err)

	cmd := newIAMPolicyValidateCommand()
	iamPolicyFile = policyPath

	err = runIAMPolicyValidateCommand(cmd, []string{})
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "policy validation failed")
}

func TestIAMPolicyValidate_MissingFile(t *testing.T) {
	_, cleanup := setupIAMMock(t)
	defer cleanup()
	cleanupLog := testInitLogger(t)
	defer cleanupLog()

	cmd := newIAMPolicyValidateCommand()
	iamPolicyFile = "/nonexistent/file.yaml"

	err := runIAMPolicyValidateCommand(cmd, []string{})
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "failed to read policy file")
}

func TestIAMPolicyValidate_InvalidYAML(t *testing.T) {
	_, cleanup := setupIAMMock(t)
	defer cleanup()
	cleanupLog := testInitLogger(t)
	defer cleanupLog()

	tmpDir := t.TempDir()
	policyPath := filepath.Join(tmpDir, "bad.yaml")
	err := os.WriteFile(policyPath, []byte("{{bad yaml"), 0o600)
	assert.NoError(t, err)

	cmd := newIAMPolicyValidateCommand()
	iamPolicyFile = policyPath

	err = runIAMPolicyValidateCommand(cmd, []string{})
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "failed to parse policy YAML")
}

func TestIAMPolicyValidate_MissingMetadata(t *testing.T) {
	_, cleanup := setupIAMMock(t)
	defer cleanup()
	cleanupLog := testInitLogger(t)
	defer cleanupLog()

	tmpDir := t.TempDir()
	policyPath := filepath.Join(tmpDir, "no-meta.yaml")
	err := os.WriteFile(policyPath, []byte("kind: Policy\n"), 0o600)
	assert.NoError(t, err)

	cmd := newIAMPolicyValidateCommand()
	iamPolicyFile = policyPath

	err = runIAMPolicyValidateCommand(cmd, []string{})
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "policy must have metadata section")
}

func TestIAMPolicyValidate_MissingName(t *testing.T) {
	_, cleanup := setupIAMMock(t)
	defer cleanup()
	cleanupLog := testInitLogger(t)
	defer cleanupLog()

	tmpDir := t.TempDir()
	policyPath := filepath.Join(tmpDir, "no-name.yaml")
	err := os.WriteFile(policyPath, []byte("metadata:\n  tenant: acme\n"), 0o600)
	assert.NoError(t, err)

	cmd := newIAMPolicyValidateCommand()
	iamPolicyFile = policyPath

	err = runIAMPolicyValidateCommand(cmd, []string{})
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "policy must have metadata.name")
}

func TestIAMPolicyValidate_MissingTenant(t *testing.T) {
	_, cleanup := setupIAMMock(t)
	defer cleanup()
	cleanupLog := testInitLogger(t)
	defer cleanupLog()

	tmpDir := t.TempDir()
	policyPath := filepath.Join(tmpDir, "no-tenant.yaml")
	err := os.WriteFile(policyPath, []byte("metadata:\n  name: test\n"), 0o600)
	assert.NoError(t, err)

	cmd := newIAMPolicyValidateCommand()
	iamPolicyFile = policyPath

	err = runIAMPolicyValidateCommand(cmd, []string{})
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "policy must have metadata.tenant")
}

// =============================================================================
// Policy Test - Success & Error Paths (covers 10.5% -> ~90%)
// =============================================================================

func TestIAMPolicyTest_Success(t *testing.T) {
	_, cleanup := setupIAMMock(t)
	defer cleanup()
	cleanupLog := testInitLogger(t)
	defer cleanupLog()

	cmd := newIAMPolicyTestCommand()
	globalTenantID = "tenant_test"
	iamPolicySubject = `{"id":"user1","roles":["admin"]}`
	iamPolicyAction = "read"
	iamPolicyResource = "keys/foo"
	iamOutputFormat = "table"

	err := runIAMPolicyTestCommand(cmd, []string{})
	assert.NoError(t, err)
}

func TestIAMPolicyTest_SuccessJSON(t *testing.T) {
	_, cleanup := setupIAMMock(t)
	defer cleanup()
	cleanupLog := testInitLogger(t)
	defer cleanupLog()

	cmd := newIAMPolicyTestCommand()
	globalTenantID = "tenant_test"
	iamPolicySubject = `{"id":"user1","roles":["admin","developer"]}`
	iamPolicyAction = "write"
	iamPolicyResource = "orders://orders/123"
	iamOutputFormat = "json"

	err := runIAMPolicyTestCommand(cmd, []string{})
	assert.NoError(t, err)
}

func TestIAMPolicyTest_WithMatchedPoliciesAndRules(t *testing.T) {
	mockClient, cleanup := setupIAMMock(t)
	defer cleanup()
	cleanupLog := testInitLogger(t)
	defer cleanupLog()

	mockClient.policyClient.SimulateFunc = func(ctx context.Context, tenantID string, req *iam.SimulateRequest) (*iam.SimulateResponse, error) {
		return &iam.SimulateResponse{
			Allowed:          true,
			MatchedPolicies:  []string{"order-access", "admin-override"},
			MatchedRules:     []string{"read-own", "admin-all"},
			EvaluationTimeNs: 12345,
		}, nil
	}

	cmd := newIAMPolicyTestCommand()
	globalTenantID = "tenant_test"
	iamPolicySubject = `{"id":"user1","roles":["admin"]}`
	iamPolicyAction = "read"
	iamPolicyResource = "orders://orders/123"
	iamOutputFormat = "table"

	err := runIAMPolicyTestCommand(cmd, []string{})
	assert.NoError(t, err)
}

func TestIAMPolicyTest_MissingTenant(t *testing.T) {
	_, cleanup := setupIAMMock(t)
	defer cleanup()
	cleanupLog := testInitLogger(t)
	defer cleanupLog()

	cmd := newIAMPolicyTestCommand()
	globalTenantID = ""
	iamPolicySubject = `{"id":"user1"}`
	iamPolicyAction = "read"
	iamPolicyResource = "keys/foo"

	err := runIAMPolicyTestCommand(cmd, []string{})
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "--tenant flag is required")
}

func TestIAMPolicyTest_InvalidSubjectJSON(t *testing.T) {
	_, cleanup := setupIAMMock(t)
	defer cleanup()
	cleanupLog := testInitLogger(t)
	defer cleanupLog()

	cmd := newIAMPolicyTestCommand()
	globalTenantID = "tenant_test"
	iamPolicySubject = "not valid json"
	iamPolicyAction = "read"
	iamPolicyResource = "keys/foo"

	err := runIAMPolicyTestCommand(cmd, []string{})
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "failed to parse subject JSON")
}

// =============================================================================
// PEP Check Batch - Success & Error Paths (covers 35% -> ~90%)
// =============================================================================

func TestIAMPEPCheckBatch_Success(t *testing.T) {
	_, cleanup := setupIAMMock(t)
	defer cleanup()
	cleanupLog := testInitLogger(t)
	defer cleanupLog()

	tmpDir := t.TempDir()
	batchPath := filepath.Join(tmpDir, "requests.json")
	batchJSON := `{
  "requests": [
    {"subject": {"id": "user1", "roles": ["admin"]}, "action": "read", "resource": "keys/foo"},
    {"subject": {"id": "user2", "roles": ["viewer"], "groups": ["engineering"]}, "action": "write", "resource": "keys/bar"}
  ]
}`
	err := os.WriteFile(batchPath, []byte(batchJSON), 0o600)
	assert.NoError(t, err)

	cmd := newIAMPEPCheckBatchCommand()
	pepFile = batchPath
	globalTenantID = "tenant_test"
	iamOutputFormat = "table"

	err = runIAMPEPCheckBatchCommand(cmd, []string{})
	assert.NoError(t, err)
}

func TestIAMPEPCheckBatch_SuccessJSON(t *testing.T) {
	_, cleanup := setupIAMMock(t)
	defer cleanup()
	cleanupLog := testInitLogger(t)
	defer cleanupLog()

	tmpDir := t.TempDir()
	batchPath := filepath.Join(tmpDir, "requests.json")
	batchJSON := `{
  "requests": [
    {"subject": {"id": "user1", "roles": ["admin"]}, "action": "read", "resource": "keys/foo"}
  ]
}`
	err := os.WriteFile(batchPath, []byte(batchJSON), 0o600)
	assert.NoError(t, err)

	cmd := newIAMPEPCheckBatchCommand()
	pepFile = batchPath
	globalTenantID = "tenant_test"
	iamOutputFormat = "json"

	err = runIAMPEPCheckBatchCommand(cmd, []string{})
	assert.NoError(t, err)
}

func TestIAMPEPCheckBatch_MissingFile(t *testing.T) {
	_, cleanup := setupIAMMock(t)
	defer cleanup()
	cleanupLog := testInitLogger(t)
	defer cleanupLog()

	cmd := newIAMPEPCheckBatchCommand()
	pepFile = "/nonexistent/batch.json"
	globalTenantID = "tenant_test"

	err := runIAMPEPCheckBatchCommand(cmd, []string{})
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "failed to read batch file")
}

func TestIAMPEPCheckBatch_InvalidJSON(t *testing.T) {
	_, cleanup := setupIAMMock(t)
	defer cleanup()
	cleanupLog := testInitLogger(t)
	defer cleanupLog()

	tmpDir := t.TempDir()
	batchPath := filepath.Join(tmpDir, "bad.json")
	err := os.WriteFile(batchPath, []byte("not valid json"), 0o600)
	assert.NoError(t, err)

	cmd := newIAMPEPCheckBatchCommand()
	pepFile = batchPath
	globalTenantID = "tenant_test"

	err = runIAMPEPCheckBatchCommand(cmd, []string{})
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "failed to parse batch file JSON")
}

func TestIAMPEPCheckBatch_EmptyRequests(t *testing.T) {
	_, cleanup := setupIAMMock(t)
	defer cleanup()
	cleanupLog := testInitLogger(t)
	defer cleanupLog()

	tmpDir := t.TempDir()
	batchPath := filepath.Join(tmpDir, "empty.json")
	err := os.WriteFile(batchPath, []byte(`{"requests": []}`), 0o600)
	assert.NoError(t, err)

	cmd := newIAMPEPCheckBatchCommand()
	pepFile = batchPath
	globalTenantID = "tenant_test"

	err = runIAMPEPCheckBatchCommand(cmd, []string{})
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "batch file contains no requests")
}

// =============================================================================
// PEP Check - Additional Paths (context parsing, groups, denial)
// =============================================================================

func TestIAMPEPCheck_WithContext(t *testing.T) {
	_, cleanup := setupIAMMock(t)
	defer cleanup()
	cleanupLog := testInitLogger(t)
	defer cleanupLog()

	cmd := newIAMPEPCheckCommand()
	pepSubject = `{"id":"user_001","roles":["developer"],"groups":["engineering"]}`
	pepAction = "write"
	pepResource = "orders://orders/123"
	pepContext = `{"ip":"192.0.2.1","time":"2025-01-01T12:00:00Z"}`
	globalTenantID = "tenant_test"
	iamOutputFormat = "table"

	err := runIAMPEPCheckCommand(cmd, []string{})
	assert.NoError(t, err)
	pepContext = ""
}

func TestIAMPEPCheck_InvalidContext(t *testing.T) {
	_, cleanup := setupIAMMock(t)
	defer cleanup()
	cleanupLog := testInitLogger(t)
	defer cleanupLog()

	cmd := newIAMPEPCheckCommand()
	pepSubject = `{"id":"user1"}`
	pepAction = "read"
	pepResource = "keys/foo"
	pepContext = "invalid json"
	globalTenantID = "tenant_test"

	err := runIAMPEPCheckCommand(cmd, []string{})
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "failed to parse context JSON")
	pepContext = ""
}

// TestIAMCommands_MissingTenant runs each tenant-scoped IAM command with no
// --tenant and checks that it is refused before any client call.
func TestIAMCommands_MissingTenant(t *testing.T) {
	tests := []struct {
		name string
		run  func() error
	}{
		{"pep check", func() error {
			cmd := newIAMPEPCheckCommand()
			pepSubject = `{"id":"user1"}`
			pepAction = "read"
			pepResource = "keys/foo"
			pepContext = ""
			return runIAMPEPCheckCommand(cmd, []string{})
		}},
		{"audit query", func() error {
			return runIAMAuditQueryCommand(newIAMAuditQueryCommand(), []string{})
		}},
		{"audit get", func() error {
			return runIAMAuditGetCommand(newIAMAuditGetCommand(), []string{"evt_001"})
		}},
		{"session list", func() error {
			return runIAMSessionListCommand(newIAMSessionListCommand(), []string{})
		}},
		{"session get", func() error {
			return runIAMSessionGetCommand(newIAMSessionGetCommand(), []string{"sess_001"})
		}},
		{"session revoke", func() error {
			return runIAMSessionRevokeCommand(newIAMSessionRevokeCommand(), []string{"sess_001"})
		}},
		{"session revoke-all", func() error {
			return runIAMSessionRevokeAllCommand(newIAMSessionRevokeAllCommand(), []string{})
		}},
		{"gdpr consent grant", func() error {
			cmd := newIAMGDPRConsentGrantCommand()
			gdprUserID = "user_001"
			gdprPurpose = "marketing"
			return runIAMGDPRConsentGrantCommand(cmd, []string{})
		}},
		{"gdpr consent withdraw", func() error {
			cmd := newIAMGDPRConsentWithdrawCommand()
			gdprUserID = "user_001"
			gdprPurpose = "marketing"
			return runIAMGDPRConsentWithdrawCommand(cmd, []string{})
		}},
		{"gdpr consent get", func() error {
			cmd := newIAMGDPRConsentGetCommand()
			gdprUserID = "user_001"
			gdprPurpose = "analytics"
			return runIAMGDPRConsentGetCommand(cmd, []string{})
		}},
		{"gdpr consent list", func() error {
			cmd := newIAMGDPRConsentListCommand()
			gdprUserID = "user_001"
			return runIAMGDPRConsentListCommand(cmd, []string{})
		}},
		{"gdpr export request", func() error {
			cmd := newIAMGDPRExportRequestCommand()
			gdprUserID = "user_001"
			gdprExportFormat = "json"
			return runIAMGDPRExportRequestCommand(cmd, []string{})
		}},
		{"gdpr export status", func() error {
			cmd := newIAMGDPRExportStatusCommand()
			gdprUserID = "user_001"
			gdprExportID = "export_001"
			return runIAMGDPRExportStatusCommand(cmd, []string{})
		}},
		{"gdpr deletion request", func() error {
			cmd := newIAMGDPRDeletionRequestCommand()
			gdprUserID = "user_001"
			gdprDeletionReason = "reason"
			return runIAMGDPRDeletionRequestCommand(cmd, []string{})
		}},
		{"gdpr deletion cancel", func() error {
			cmd := newIAMGDPRDeletionCancelCommand()
			gdprUserID = "user_001"
			gdprDeletionID = "del_001"
			return runIAMGDPRDeletionCancelCommand(cmd, []string{})
		}},
		{"gdpr deletion status", func() error {
			cmd := newIAMGDPRDeletionStatusCommand()
			gdprUserID = "user_001"
			gdprDeletionID = "del_001"
			return runIAMGDPRDeletionStatusCommand(cmd, []string{})
		}},
		{"policy get", func() error {
			return runIAMPolicyGetCommand(newIAMPolicyGetCommand(), []string{"test-policy"})
		}},
		{"policy delete", func() error {
			return runIAMPolicyDeleteCommand(newIAMPolicyDeleteCommand(), []string{"test-policy"})
		}},
		{"policy list", func() error {
			return runIAMPolicyListCommand(newIAMPolicyListCommand(), []string{})
		}},
		{"app register", func() error {
			cmd := newIAMAppRegisterCommand()
			iamAppName = "test-app"
			return runIAMAppRegisterCommand(cmd, []string{})
		}},
		{"app list", func() error {
			return runIAMAppListCommand(newIAMAppListCommand(), []string{})
		}},
		{"mfa disable", func() error {
			cmd := newMFADisableCommand()
			mfaUserID = "user_001"
			return runMFADisableCommand(cmd, []string{})
		}},
		{"mfa backup-codes generate", func() error {
			cmd := newMFABackupCodesGenerateCommand()
			mfaUserID = "user_001"
			return runMFABackupCodesGenerateCommand(cmd, []string{})
		}},
		{"provider get", func() error {
			cmd := newIAMProviderGetCommand()
			providerID = "provider_test"
			return runIAMProviderGetCommand(cmd, []string{})
		}},
		{"provider delete", func() error {
			cmd := newIAMProviderDeleteCommand()
			providerID = "provider_test"
			return runIAMProviderDeleteCommand(cmd, []string{})
		}},
		{"provider list", func() error {
			return runIAMProviderListCommand(newIAMProviderListCommand(), []string{})
		}},
		{"identity unlink", func() error {
			cmd := newIAMIdentityUnlinkCommand()
			identityUserID = "user_001"
			identityProviderID = "provider_test"
			return runIAMIdentityUnlinkCommand(cmd, []string{})
		}},
		{"identity list", func() error {
			cmd := newIAMIdentityListCommand()
			identityUserID = "user_001"
			return runIAMIdentityListCommand(cmd, []string{})
		}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, cleanup := setupIAMMock(t)
			defer cleanup()
			cleanupLog := testInitLogger(t)
			defer cleanupLog()

			globalTenantID = ""

			err := tt.run()
			assert.ErrorContains(t, err, "--tenant flag is required")
		})
	}
}

func TestIAMPEPCheck_InvalidSubject(t *testing.T) {
	_, cleanup := setupIAMMock(t)
	defer cleanup()
	cleanupLog := testInitLogger(t)
	defer cleanupLog()

	cmd := newIAMPEPCheckCommand()
	pepSubject = "not json"
	pepAction = "read"
	pepResource = "keys/foo"
	pepContext = ""
	globalTenantID = "tenant_test"

	err := runIAMPEPCheckCommand(cmd, []string{})
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "failed to parse subject JSON")
}

func TestIAMPEPCheck_WithMatchedPolicyAndRule(t *testing.T) {
	mockClient, cleanup := setupIAMMock(t)
	defer cleanup()
	cleanupLog := testInitLogger(t)
	defer cleanupLog()

	mockClient.pepClient.CheckFunc = func(ctx context.Context, req *iam.CheckRequest) (*iam.CheckResponse, error) {
		return &iam.CheckResponse{
			Allowed:          false,
			MatchedPolicy:    "deny-all-policy",
			MatchedRule:      "deny-external",
			Reason:           "Access denied by policy",
			EvaluationTimeNs: 5678,
		}, nil
	}

	cmd := newIAMPEPCheckCommand()
	pepSubject = `{"id":"user1","roles":["viewer"]}`
	pepAction = "delete"
	pepResource = "keys/important"
	pepContext = ""
	globalTenantID = "tenant_test"
	iamOutputFormat = "table"

	err := runIAMPEPCheckCommand(cmd, []string{})
	assert.NoError(t, err)
}

// =============================================================================
// Audit Query - Filter Paths (covers 56.9% -> ~90%)
// =============================================================================

func TestIAMAuditQuery_WithAllFilters(t *testing.T) {
	_, cleanup := setupIAMMock(t)
	defer cleanup()
	cleanupLog := testInitLogger(t)
	defer cleanupLog()

	cmd := newIAMAuditQueryCommand()
	globalTenantID = "tenant_test"
	iamAuditEventType = "user.login"
	iamAuditCategory = "authentication"
	iamAuditOutcome = "success"
	iamAuditActor = "user_abc"
	iamAuditResource = "session_001"
	iamAuditStartTime = "2025-01-01T00:00:00Z"
	iamAuditEndTime = "2025-12-31T23:59:59Z"
	iamAuditLimit = 50
	iamAuditOffset = 10
	iamOutputFormat = "table"

	err := runIAMAuditQueryCommand(cmd, []string{})
	assert.NoError(t, err)

	iamAuditEventType = ""
	iamAuditCategory = ""
	iamAuditOutcome = ""
	iamAuditActor = ""
	iamAuditResource = ""
	iamAuditStartTime = ""
	iamAuditEndTime = ""
	iamAuditLimit = 100
	iamAuditOffset = 0
}

func TestIAMAuditQuery_WithFailureOutcome(t *testing.T) {
	_, cleanup := setupIAMMock(t)
	defer cleanup()
	cleanupLog := testInitLogger(t)
	defer cleanupLog()

	cmd := newIAMAuditQueryCommand()
	globalTenantID = "tenant_test"
	iamAuditOutcome = "failure"
	iamOutputFormat = "table"

	err := runIAMAuditQueryCommand(cmd, []string{})
	assert.NoError(t, err)
	iamAuditOutcome = ""
}

func TestIAMAuditQuery_InvalidOutcome(t *testing.T) {
	_, cleanup := setupIAMMock(t)
	defer cleanup()
	cleanupLog := testInitLogger(t)
	defer cleanupLog()

	cmd := newIAMAuditQueryCommand()
	globalTenantID = "tenant_test"
	iamAuditOutcome = "invalid"

	err := runIAMAuditQueryCommand(cmd, []string{})
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "--outcome must be 'success' or 'failure'")
	iamAuditOutcome = ""
}

func TestIAMAuditQuery_InvalidStartTime(t *testing.T) {
	_, cleanup := setupIAMMock(t)
	defer cleanup()
	cleanupLog := testInitLogger(t)
	defer cleanupLog()

	cmd := newIAMAuditQueryCommand()
	globalTenantID = "tenant_test"
	iamAuditStartTime = "not-a-date"

	err := runIAMAuditQueryCommand(cmd, []string{})
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "invalid start-time format")
	iamAuditStartTime = ""
}

func TestIAMAuditQuery_InvalidEndTime(t *testing.T) {
	_, cleanup := setupIAMMock(t)
	defer cleanup()
	cleanupLog := testInitLogger(t)
	defer cleanupLog()

	cmd := newIAMAuditQueryCommand()
	globalTenantID = "tenant_test"
	iamAuditEndTime = "not-a-date"

	err := runIAMAuditQueryCommand(cmd, []string{})
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "invalid end-time format")
	iamAuditEndTime = ""
}

func TestIAMAuditQuery_EmptyResults(t *testing.T) {
	mockClient, cleanup := setupIAMMock(t)
	defer cleanup()
	cleanupLog := testInitLogger(t)
	defer cleanupLog()

	mockClient.auditClient.QueryFunc = func(ctx context.Context, filter *iam.AuditFilter) (*iam.AuditQueryResponse, error) {
		return &iam.AuditQueryResponse{Events: []iam.AuditEvent{}, TotalCount: 0}, nil
	}

	cmd := newIAMAuditQueryCommand()
	globalTenantID = "tenant_test"
	iamOutputFormat = "table"

	err := runIAMAuditQueryCommand(cmd, []string{})
	assert.NoError(t, err)
}

func TestIAMAuditQuery_WithActorAndResource(t *testing.T) {
	mockClient, cleanup := setupIAMMock(t)
	defer cleanup()
	cleanupLog := testInitLogger(t)
	defer cleanupLog()

	mockClient.auditClient.QueryFunc = func(ctx context.Context, filter *iam.AuditFilter) (*iam.AuditQueryResponse, error) {
		return &iam.AuditQueryResponse{
			Events: []iam.AuditEvent{
				{
					ID: "evt_001", TenantID: "tenant_test", Action: "user.login",
					Outcome: iam.AuditOutcomeSuccess, Timestamp: time.Now(),
					Actor:    &iam.AuditActor{ID: "user_abc", Type: "user", IPAddress: "10.0.0.1"},
					Resource: &iam.AuditResource{ID: "session_001", Type: "session"},
				},
			},
			TotalCount: 1,
		}, nil
	}

	cmd := newIAMAuditQueryCommand()
	globalTenantID = "tenant_test"
	iamOutputFormat = "table"

	err := runIAMAuditQueryCommand(cmd, []string{})
	assert.NoError(t, err)
}

// =============================================================================
// Audit Get - Additional Paths
// =============================================================================

func TestIAMAuditGet_WithFullDetails(t *testing.T) {
	mockClient, cleanup := setupIAMMock(t)
	defer cleanup()
	cleanupLog := testInitLogger(t)
	defer cleanupLog()

	mockClient.auditClient.GetFunc = func(ctx context.Context, tenantID, eventID string) (*iam.AuditEvent, error) {
		return &iam.AuditEvent{
			ID: eventID, TenantID: tenantID, Action: "user.login",
			EventType: iam.AuditEventTypeAuthentication, Outcome: iam.AuditOutcomeSuccess,
			Severity: iam.AuditSeverityInfo, Timestamp: time.Now(),
			Actor:    &iam.AuditActor{ID: "user_abc", Type: "user", IPAddress: "10.0.0.1", UserAgent: "test-agent/1.0"},
			Resource: &iam.AuditResource{ID: "session_001", Type: "session"},
			Details:  map[string]interface{}{"method": "password", "mfa": true},
		}, nil
	}

	cmd := newIAMAuditGetCommand()
	globalTenantID = "tenant_test"
	iamOutputFormat = "table"

	err := runIAMAuditGetCommand(cmd, []string{"evt_001"})
	assert.NoError(t, err)
}

// =============================================================================
// Session Commands - Additional Paths
// =============================================================================

func TestIAMSessionList_SuccessJSON(t *testing.T) {
	_, cleanup := setupIAMMock(t)
	defer cleanup()
	cleanupLog := testInitLogger(t)
	defer cleanupLog()

	cmd := newIAMSessionListCommand()
	sessionUserID = "user_001"
	globalTenantID = "tenant_test"
	iamOutputFormat = "json"

	err := runIAMSessionListCommand(cmd, []string{})
	assert.NoError(t, err)
}

func TestIAMSessionList_SuccessYAML(t *testing.T) {
	_, cleanup := setupIAMMock(t)
	defer cleanup()
	cleanupLog := testInitLogger(t)
	defer cleanupLog()

	cmd := newIAMSessionListCommand()
	sessionUserID = "user_001"
	globalTenantID = "tenant_test"
	iamOutputFormat = "yaml"

	err := runIAMSessionListCommand(cmd, []string{})
	assert.NoError(t, err)
}

func TestIAMSessionList_EmptyResults(t *testing.T) {
	mockClient, cleanup := setupIAMMock(t)
	defer cleanup()
	cleanupLog := testInitLogger(t)
	defer cleanupLog()

	mockClient.sessionClient.ListFunc = func(ctx context.Context, req *iam.ListSessionsRequest) (*iam.ListSessionsResponse, error) {
		return &iam.ListSessionsResponse{Sessions: []iam.Session{}, TotalCount: 0}, nil
	}

	cmd := newIAMSessionListCommand()
	sessionUserID = "user_001"
	globalTenantID = "tenant_test"
	iamOutputFormat = "table"

	err := runIAMSessionListCommand(cmd, []string{})
	assert.NoError(t, err)
}

func TestIAMSessionList_LongUserAgent(t *testing.T) {
	mockClient, cleanup := setupIAMMock(t)
	defer cleanup()
	cleanupLog := testInitLogger(t)
	defer cleanupLog()

	mockClient.sessionClient.ListFunc = func(ctx context.Context, req *iam.ListSessionsRequest) (*iam.ListSessionsResponse, error) {
		return &iam.ListSessionsResponse{
			Sessions: []iam.Session{{
				ID: "sess_001", UserID: "user_001", TenantID: "tenant_test",
				IPAddress: "127.0.0.1",
				UserAgent: "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0.0.0 Safari/537.36",
				Created:   time.Now(), LastActive: time.Now(),
			}},
			TotalCount: 1,
		}, nil
	}

	cmd := newIAMSessionListCommand()
	sessionUserID = "user_001"
	globalTenantID = "tenant_test"
	iamOutputFormat = "table"

	err := runIAMSessionListCommand(cmd, []string{})
	assert.NoError(t, err)
}

func TestIAMSessionGet_WithDeviceInfo(t *testing.T) {
	mockClient, cleanup := setupIAMMock(t)
	defer cleanup()
	cleanupLog := testInitLogger(t)
	defer cleanupLog()

	mockClient.sessionClient.GetFunc = func(ctx context.Context, sessionID string) (*iam.Session, error) {
		return &iam.Session{
			ID: sessionID, UserID: "user_001", TenantID: "tenant_test",
			IPAddress: "10.0.0.1", UserAgent: "test-agent",
			DeviceInfo: "Windows 10 / Chrome 120", MFAVerified: true,
			Created: time.Now(), LastActive: time.Now(), ExpiresAt: time.Now().Add(time.Hour),
		}, nil
	}

	cmd := newIAMSessionGetCommand()
	globalTenantID = "tenant_test"
	iamOutputFormat = "table"

	err := runIAMSessionGetCommand(cmd, []string{"sess_001"})
	assert.NoError(t, err)
}

// =============================================================================
// GDPR Commands - JSON Output & Error Paths
// =============================================================================

func TestIAMGDPRConsentGrant_SuccessJSON(t *testing.T) {
	_, cleanup := setupIAMMock(t)
	defer cleanup()
	cleanupLog := testInitLogger(t)
	defer cleanupLog()

	cmd := newIAMGDPRConsentGrantCommand()
	gdprUserID = "user_001"
	gdprPurpose = "marketing"
	globalTenantID = "tenant_test"
	iamOutputFormat = "json"

	err := runIAMGDPRConsentGrantCommand(cmd, []string{})
	assert.NoError(t, err)
}

func TestIAMGDPRConsentGrant_InvalidPurpose(t *testing.T) {
	_, cleanup := setupIAMMock(t)
	defer cleanup()
	cleanupLog := testInitLogger(t)
	defer cleanupLog()

	cmd := newIAMGDPRConsentGrantCommand()
	gdprUserID = "user_001"
	gdprPurpose = "invalid_purpose"
	globalTenantID = "tenant_test"

	err := runIAMGDPRConsentGrantCommand(cmd, []string{})
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "invalid purpose")
}

func TestIAMGDPRConsentGet_SuccessJSON(t *testing.T) {
	_, cleanup := setupIAMMock(t)
	defer cleanup()
	cleanupLog := testInitLogger(t)
	defer cleanupLog()

	cmd := newIAMGDPRConsentGetCommand()
	gdprUserID = "user_001"
	gdprPurpose = "analytics"
	globalTenantID = "tenant_test"
	iamOutputFormat = "json"

	err := runIAMGDPRConsentGetCommand(cmd, []string{})
	assert.NoError(t, err)
}

func TestIAMGDPRConsentGet_WithTimestamps(t *testing.T) {
	mockClient, cleanup := setupIAMMock(t)
	defer cleanup()
	cleanupLog := testInitLogger(t)
	defer cleanupLog()

	mockClient.gdprClient.GetConsentFunc = func(ctx context.Context, tenantID, userID, purpose string) (*iam.Consent, error) {
		return &iam.Consent{
			ID: "consent_001", UserID: userID, TenantID: tenantID, Purpose: purpose,
			Status:    iam.ConsentStatusWithdrawn,
			GrantedAt: time.Now().Add(-24 * time.Hour), WithdrawnAt: time.Now(),
			ExpiresAt: time.Now().Add(30 * 24 * time.Hour),
		}, nil
	}

	cmd := newIAMGDPRConsentGetCommand()
	gdprUserID = "user_001"
	gdprPurpose = "analytics"
	globalTenantID = "tenant_test"
	iamOutputFormat = "table"

	err := runIAMGDPRConsentGetCommand(cmd, []string{})
	assert.NoError(t, err)
}

func TestIAMGDPRConsentList_SuccessJSON(t *testing.T) {
	_, cleanup := setupIAMMock(t)
	defer cleanup()
	cleanupLog := testInitLogger(t)
	defer cleanupLog()

	cmd := newIAMGDPRConsentListCommand()
	gdprUserID = "user_001"
	globalTenantID = "tenant_test"
	iamOutputFormat = "json"

	err := runIAMGDPRConsentListCommand(cmd, []string{})
	assert.NoError(t, err)
}

func TestIAMGDPRConsentList_EmptyResults(t *testing.T) {
	mockClient, cleanup := setupIAMMock(t)
	defer cleanup()
	cleanupLog := testInitLogger(t)
	defer cleanupLog()

	mockClient.gdprClient.ListConsentsFunc = func(ctx context.Context, tenantID, userID string) (*iam.ListConsentsResponse, error) {
		return &iam.ListConsentsResponse{Consents: []iam.Consent{}, TotalCount: 0}, nil
	}

	cmd := newIAMGDPRConsentListCommand()
	gdprUserID = "user_001"
	globalTenantID = "tenant_test"
	iamOutputFormat = "table"

	err := runIAMGDPRConsentListCommand(cmd, []string{})
	assert.NoError(t, err)
}

func TestIAMGDPRConsentList_WithWithdrawnTimestamp(t *testing.T) {
	mockClient, cleanup := setupIAMMock(t)
	defer cleanup()
	cleanupLog := testInitLogger(t)
	defer cleanupLog()

	mockClient.gdprClient.ListConsentsFunc = func(ctx context.Context, tenantID, userID string) (*iam.ListConsentsResponse, error) {
		return &iam.ListConsentsResponse{
			Consents: []iam.Consent{
				{ID: "c1", Purpose: "marketing", Status: iam.ConsentStatusGranted, GrantedAt: time.Now()},
				{ID: "c2", Purpose: "analytics", Status: iam.ConsentStatusWithdrawn, GrantedAt: time.Now().Add(-24 * time.Hour), WithdrawnAt: time.Now()},
			},
			TotalCount: 2,
		}, nil
	}

	cmd := newIAMGDPRConsentListCommand()
	gdprUserID = "user_001"
	globalTenantID = "tenant_test"
	iamOutputFormat = "table"

	err := runIAMGDPRConsentListCommand(cmd, []string{})
	assert.NoError(t, err)
}

func TestIAMGDPRExportRequest_SuccessJSON(t *testing.T) {
	_, cleanup := setupIAMMock(t)
	defer cleanup()
	cleanupLog := testInitLogger(t)
	defer cleanupLog()

	cmd := newIAMGDPRExportRequestCommand()
	gdprUserID = "user_001"
	gdprExportFormat = "json"
	globalTenantID = "tenant_test"
	iamOutputFormat = "json"

	err := runIAMGDPRExportRequestCommand(cmd, []string{})
	assert.NoError(t, err)
}

func TestIAMGDPRExportRequest_CSVFormat(t *testing.T) {
	_, cleanup := setupIAMMock(t)
	defer cleanup()
	cleanupLog := testInitLogger(t)
	defer cleanupLog()

	cmd := newIAMGDPRExportRequestCommand()
	gdprUserID = "user_001"
	gdprExportFormat = "csv"
	globalTenantID = "tenant_test"
	iamOutputFormat = "table"

	err := runIAMGDPRExportRequestCommand(cmd, []string{})
	assert.NoError(t, err)
}

func TestIAMGDPRExportRequest_XMLFormat(t *testing.T) {
	_, cleanup := setupIAMMock(t)
	defer cleanup()
	cleanupLog := testInitLogger(t)
	defer cleanupLog()

	cmd := newIAMGDPRExportRequestCommand()
	gdprUserID = "user_001"
	gdprExportFormat = "xml"
	globalTenantID = "tenant_test"
	iamOutputFormat = "table"

	err := runIAMGDPRExportRequestCommand(cmd, []string{})
	assert.NoError(t, err)
}

func TestIAMGDPRExportRequest_InvalidFormat(t *testing.T) {
	_, cleanup := setupIAMMock(t)
	defer cleanup()
	cleanupLog := testInitLogger(t)
	defer cleanupLog()

	cmd := newIAMGDPRExportRequestCommand()
	gdprUserID = "user_001"
	gdprExportFormat = "pdf"
	globalTenantID = "tenant_test"

	err := runIAMGDPRExportRequestCommand(cmd, []string{})
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "invalid format")
}

func TestIAMGDPRExportStatus_SuccessJSON(t *testing.T) {
	_, cleanup := setupIAMMock(t)
	defer cleanup()
	cleanupLog := testInitLogger(t)
	defer cleanupLog()

	cmd := newIAMGDPRExportStatusCommand()
	gdprUserID = "user_001"
	gdprExportID = "export_001"
	globalTenantID = "tenant_test"
	iamOutputFormat = "json"

	err := runIAMGDPRExportStatusCommand(cmd, []string{})
	assert.NoError(t, err)
}

func TestIAMGDPRExportStatus_WithFullDetails(t *testing.T) {
	mockClient, cleanup := setupIAMMock(t)
	defer cleanup()
	cleanupLog := testInitLogger(t)
	defer cleanupLog()

	mockClient.gdprClient.GetExportStatusFunc = func(ctx context.Context, tenantID, userID, exportID string) (*iam.DataExportRequest, error) {
		return &iam.DataExportRequest{
			ID: exportID, UserID: userID, TenantID: tenantID,
			Format: iam.ExportFormatJSON, Status: iam.ExportStatusCompleted,
			RequestedAt: time.Now().Add(-time.Hour), CompletedAt: time.Now(),
			DownloadURL: "https://example.com/export/file.json",
			ExpiresAt:   time.Now().Add(24 * time.Hour), SizeBytes: 1048576,
		}, nil
	}

	cmd := newIAMGDPRExportStatusCommand()
	gdprUserID = "user_001"
	gdprExportID = "export_001"
	globalTenantID = "tenant_test"
	iamOutputFormat = "table"

	err := runIAMGDPRExportStatusCommand(cmd, []string{})
	assert.NoError(t, err)
}

func TestIAMGDPRExportStatus_WithError(t *testing.T) {
	mockClient, cleanup := setupIAMMock(t)
	defer cleanup()
	cleanupLog := testInitLogger(t)
	defer cleanupLog()

	mockClient.gdprClient.GetExportStatusFunc = func(ctx context.Context, tenantID, userID, exportID string) (*iam.DataExportRequest, error) {
		return &iam.DataExportRequest{
			ID: exportID, UserID: userID, TenantID: tenantID,
			Status: iam.ExportStatusFailed, RequestedAt: time.Now(),
			ErrorMessage: "export generation failed",
		}, nil
	}

	cmd := newIAMGDPRExportStatusCommand()
	gdprUserID = "user_001"
	gdprExportID = "export_001"
	globalTenantID = "tenant_test"
	iamOutputFormat = "table"

	err := runIAMGDPRExportStatusCommand(cmd, []string{})
	assert.NoError(t, err)
}

func TestIAMGDPRDeletionRequest_SuccessJSON(t *testing.T) {
	_, cleanup := setupIAMMock(t)
	defer cleanup()
	cleanupLog := testInitLogger(t)
	defer cleanupLog()

	cmd := newIAMGDPRDeletionRequestCommand()
	gdprUserID = "user_001"
	gdprDeletionReason = "user request"
	globalTenantID = "tenant_test"
	iamForce = true
	iamOutputFormat = "json"

	err := runIAMGDPRDeletionRequestCommand(cmd, []string{})
	assert.NoError(t, err)
}

func TestIAMGDPRDeletionRequest_WithScheduledFor(t *testing.T) {
	mockClient, cleanup := setupIAMMock(t)
	defer cleanup()
	cleanupLog := testInitLogger(t)
	defer cleanupLog()

	mockClient.gdprClient.RequestDeletionFunc = func(ctx context.Context, tenantID, userID string, req *iam.DeletionRequest) (*iam.DataDeletionRequest, error) {
		return &iam.DataDeletionRequest{
			ID: "del_001", UserID: userID, TenantID: tenantID,
			Status: iam.DeletionStatusPending, Reason: req.Reason,
			RequestedAt: time.Now(), ScheduledFor: req.ScheduledFor,
		}, nil
	}

	cmd := newIAMGDPRDeletionRequestCommand()
	gdprUserID = "user_001"
	gdprDeletionReason = "GDPR request"
	gdprGracePeriodDays = 14
	globalTenantID = "tenant_test"
	iamForce = true
	iamOutputFormat = "table"

	err := runIAMGDPRDeletionRequestCommand(cmd, []string{})
	assert.NoError(t, err)
	gdprGracePeriodDays = 30
}

func TestIAMGDPRDeletionStatus_SuccessJSON(t *testing.T) {
	_, cleanup := setupIAMMock(t)
	defer cleanup()
	cleanupLog := testInitLogger(t)
	defer cleanupLog()

	cmd := newIAMGDPRDeletionStatusCommand()
	gdprUserID = "user_001"
	gdprDeletionID = "del_001"
	globalTenantID = "tenant_test"
	iamOutputFormat = "json"

	err := runIAMGDPRDeletionStatusCommand(cmd, []string{})
	assert.NoError(t, err)
}

func TestIAMGDPRDeletionStatus_WithFullDetails(t *testing.T) {
	mockClient, cleanup := setupIAMMock(t)
	defer cleanup()
	cleanupLog := testInitLogger(t)
	defer cleanupLog()

	mockClient.gdprClient.GetDeletionStatusFunc = func(ctx context.Context, tenantID, userID, deletionID string) (*iam.DataDeletionRequest, error) {
		return &iam.DataDeletionRequest{
			ID: deletionID, UserID: userID, TenantID: tenantID,
			Status: iam.DeletionStatusCompleted, Reason: "GDPR Article 17",
			RequestedAt:         time.Now().Add(-72 * time.Hour),
			ScheduledFor:        time.Now().Add(-48 * time.Hour),
			ProcessingStartedAt: time.Now().Add(-24 * time.Hour),
			CompletedAt:         time.Now(),
		}, nil
	}

	cmd := newIAMGDPRDeletionStatusCommand()
	gdprUserID = "user_001"
	gdprDeletionID = "del_001"
	globalTenantID = "tenant_test"
	iamOutputFormat = "table"

	err := runIAMGDPRDeletionStatusCommand(cmd, []string{})
	assert.NoError(t, err)
}

func TestIAMGDPRDeletionStatus_Cancelled(t *testing.T) {
	mockClient, cleanup := setupIAMMock(t)
	defer cleanup()
	cleanupLog := testInitLogger(t)
	defer cleanupLog()

	mockClient.gdprClient.GetDeletionStatusFunc = func(ctx context.Context, tenantID, userID, deletionID string) (*iam.DataDeletionRequest, error) {
		return &iam.DataDeletionRequest{
			ID: deletionID, UserID: userID, TenantID: tenantID,
			Status: iam.DeletionStatusCancelled, Reason: "User changed mind",
			RequestedAt: time.Now().Add(-24 * time.Hour), CancelledAt: time.Now(),
		}, nil
	}

	cmd := newIAMGDPRDeletionStatusCommand()
	gdprUserID = "user_001"
	gdprDeletionID = "del_001"
	globalTenantID = "tenant_test"
	iamOutputFormat = "table"

	err := runIAMGDPRDeletionStatusCommand(cmd, []string{})
	assert.NoError(t, err)
}

func TestIAMGDPRDeletionStatus_WithError(t *testing.T) {
	mockClient, cleanup := setupIAMMock(t)
	defer cleanup()
	cleanupLog := testInitLogger(t)
	defer cleanupLog()

	mockClient.gdprClient.GetDeletionStatusFunc = func(ctx context.Context, tenantID, userID, deletionID string) (*iam.DataDeletionRequest, error) {
		return &iam.DataDeletionRequest{
			ID: deletionID, UserID: userID, TenantID: tenantID,
			Status: iam.DeletionStatusFailed, Reason: "User request",
			RequestedAt: time.Now(), ErrorMessage: "deletion processing failed",
		}, nil
	}

	cmd := newIAMGDPRDeletionStatusCommand()
	gdprUserID = "user_001"
	gdprDeletionID = "del_001"
	globalTenantID = "tenant_test"
	iamOutputFormat = "table"

	err := runIAMGDPRDeletionStatusCommand(cmd, []string{})
	assert.NoError(t, err)
}

// =============================================================================
// Policy Get/Delete/List - Additional Paths
// =============================================================================

func TestIAMPolicyGet_SuccessYAML(t *testing.T) {
	_, cleanup := setupIAMMock(t)
	defer cleanup()
	cleanupLog := testInitLogger(t)
	defer cleanupLog()

	cmd := newIAMPolicyGetCommand()
	globalTenantID = "tenant_test"
	iamOutputFormat = "yaml"

	err := runIAMPolicyGetCommand(cmd, []string{"test-policy"})
	assert.NoError(t, err)
}

func TestIAMPolicyList_EmptyResults(t *testing.T) {
	mockClient, cleanup := setupIAMMock(t)
	defer cleanup()
	cleanupLog := testInitLogger(t)
	defer cleanupLog()

	mockClient.policyClient.ListFunc = func(ctx context.Context, tenantID string, req *iam.ListPoliciesRequest) (*iam.ListPoliciesResponse, error) {
		return &iam.ListPoliciesResponse{Policies: []iam.Policy{}}, nil
	}

	cmd := newIAMPolicyListCommand()
	globalTenantID = "tenant_test"
	iamOutputFormat = "table"

	err := runIAMPolicyListCommand(cmd, []string{})
	assert.NoError(t, err)
}

// =============================================================================
// Admin Assignment Update - Additional Paths
// =============================================================================

func TestIAMAdminAssignmentUpdate_WithExpiresAt(t *testing.T) {
	_, cleanup := setupIAMMock(t)
	defer cleanup()
	cleanupLog := testInitLogger(t)
	defer cleanupLog()

	cmd := newIAMAdminAssignmentUpdateCommand()
	adminAssignmentID = "adm_test123"
	cmd.Flags().Set("expires-at", time.Now().Add(48*time.Hour).Format(time.RFC3339))
	iamOutputFormat = "table"

	err := runIAMAdminAssignmentUpdateCommand(cmd, []string{})
	assert.NoError(t, err)
}

func TestIAMAdminAssignmentUpdate_WithPermissions(t *testing.T) {
	_, cleanup := setupIAMMock(t)
	defer cleanup()
	cleanupLog := testInitLogger(t)
	defer cleanupLog()

	cmd := newIAMAdminAssignmentUpdateCommand()
	adminAssignmentID = "adm_test123"
	cmd.Flags().Set("permissions", "user:read,user:write")
	iamOutputFormat = "json"

	err := runIAMAdminAssignmentUpdateCommand(cmd, []string{})
	assert.NoError(t, err)
}

func TestIAMAdminAssignmentUpdate_WithActive(t *testing.T) {
	_, cleanup := setupIAMMock(t)
	defer cleanup()
	cleanupLog := testInitLogger(t)
	defer cleanupLog()

	cmd := newIAMAdminAssignmentUpdateCommand()
	adminAssignmentID = "adm_test123"
	cmd.Flags().Set("active", "false")
	iamOutputFormat = "table"

	err := runIAMAdminAssignmentUpdateCommand(cmd, []string{})
	assert.NoError(t, err)
}

// =============================================================================
// App Commands - Missing Tenant & JSON
// =============================================================================

func TestIAMAppGet_WithRedirectURIs(t *testing.T) {
	mockClient, cleanup := setupIAMMock(t)
	defer cleanup()
	cleanupLog := testInitLogger(t)
	defer cleanupLog()

	mockClient.appClient.GetFunc = func(ctx context.Context, tenantID, clientID string) (*iam.Application, error) {
		return &iam.Application{ClientID: clientID, Name: "App With URIs", TenantID: tenantID, RedirectURIs: []string{"https://app.com/cb1", "https://app.com/cb2"}, CreatedAt: time.Now(), UpdatedAt: time.Now()}, nil
	}
	cmd := newIAMAppGetCommand()
	globalTenantID = "tenant_test"
	iamOutputFormat = "table"
	err := runIAMAppGetCommand(cmd, []string{"app_test"})
	assert.NoError(t, err)
}

func TestIAMAppGet_SuccessJSON_WithRedirectURIs(t *testing.T) {
	_, cleanup := setupIAMMock(t)
	defer cleanup()
	cleanupLog := testInitLogger(t)
	defer cleanupLog()

	cmd := newIAMAppGetCommand()
	globalTenantID = "tenant_test"
	iamOutputFormat = "json"

	err := runIAMAppGetCommand(cmd, []string{"app_test"})
	assert.NoError(t, err)
}

func TestIAMAppDelete_SuccessForce(t *testing.T) {
	_, cleanup := setupIAMMock(t)
	defer cleanup()
	cleanupLog := testInitLogger(t)
	defer cleanupLog()

	cmd := newIAMAppDeleteCommand()
	globalTenantID = "tenant_test"
	iamForce = true

	err := runIAMAppDeleteCommand(cmd, []string{"app_test"})
	assert.NoError(t, err)
}

func TestIAMAppRotateSecret_SuccessJSON(t *testing.T) {
	_, cleanup := setupIAMMock(t)
	defer cleanup()
	cleanupLog := testInitLogger(t)
	defer cleanupLog()

	cmd := newIAMAppRotateSecretCommand()
	globalTenantID = "tenant_test"
	iamForce = true
	iamOutputFormat = "json"

	err := runIAMAppRotateSecretCommand(cmd, []string{"app_test123"})
	assert.NoError(t, err)
}

// =============================================================================
// MFA Missing Tenant Tests
// =============================================================================

// =============================================================================
// Utility function: truncateString
// =============================================================================

func TestTruncateString_ShortString(t *testing.T) {
	result := truncateString("hello", 10)
	assert.Equal(t, "hello", result)
}

func TestTruncateString_ExactLength(t *testing.T) {
	result := truncateString("hello", 5)
	assert.Equal(t, "hello", result)
}

func TestTruncateString_Truncated(t *testing.T) {
	result := truncateString("hello world", 8)
	assert.Equal(t, "hello...", result)
}

func TestTruncateString_VeryShortMax(t *testing.T) {
	result := truncateString("hello", 3)
	assert.Equal(t, "hel", result)
}

func withStdinInput(t *testing.T, input string) func() {
	t.Helper()
	oldStdin := os.Stdin
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("failed to create pipe: %v", err)
	}
	os.Stdin = r
	go func() {
		w.Write([]byte(input))
		w.Close()
	}()
	return func() {
		os.Stdin = oldStdin
	}
}

// =============================================================================
// Destructive Commands - Confirmation Prompt Paths
// =============================================================================

// TestIAMCommands_ConfirmPrompt runs each destructive IAM command without
// --force and answers its confirmation prompt on stdin, so both the confirmed
// and the declined branch of every prompt run. Each row builds its command
// before setting flag globals, because binding the flags resets them.
func TestIAMCommands_ConfirmPrompt(t *testing.T) {
	tests := []struct {
		name  string
		input string
		run   func() error
	}{
		{"app delete yes", "y\n", func() error {
			return runIAMAppDeleteCommand(newIAMAppDeleteCommand(), []string{"app_test123"})
		}},
		{"app delete no", "n\n", func() error {
			return runIAMAppDeleteCommand(newIAMAppDeleteCommand(), []string{"app_test123"})
		}},
		{"policy delete yes", "yes\n", func() error {
			return runIAMPolicyDeleteCommand(newIAMPolicyDeleteCommand(), []string{"test-policy"})
		}},
		{"policy delete no", "n\n", func() error {
			return runIAMPolicyDeleteCommand(newIAMPolicyDeleteCommand(), []string{"test-policy"})
		}},
		{"session revoke yes", "y\n", func() error {
			return runIAMSessionRevokeCommand(newIAMSessionRevokeCommand(), []string{"sess_001"})
		}},
		{"session revoke no", "no\n", func() error {
			return runIAMSessionRevokeCommand(newIAMSessionRevokeCommand(), []string{"sess_001"})
		}},
		{"session revoke-all no", "n\n", func() error {
			cmd := newIAMSessionRevokeAllCommand()
			sessionKeepCurrent = false
			return runIAMSessionRevokeAllCommand(cmd, []string{})
		}},
		{"session revoke-all keep-current no", "n\n", func() error {
			cmd := newIAMSessionRevokeAllCommand()
			sessionKeepCurrent = true
			defer func() { sessionKeepCurrent = false }()
			return runIAMSessionRevokeAllCommand(cmd, []string{})
		}},
		{"gdpr consent withdraw yes", "y\n", func() error {
			cmd := newIAMGDPRConsentWithdrawCommand()
			gdprUserID = "user_001"
			gdprPurpose = "marketing"
			return runIAMGDPRConsentWithdrawCommand(cmd, []string{})
		}},
		{"gdpr consent withdraw no", "n\n", func() error {
			cmd := newIAMGDPRConsentWithdrawCommand()
			gdprUserID = "user_001"
			gdprPurpose = "marketing"
			return runIAMGDPRConsentWithdrawCommand(cmd, []string{})
		}},
		{"gdpr deletion request yes", "yes\n", func() error {
			cmd := newIAMGDPRDeletionRequestCommand()
			gdprUserID = "user_001"
			gdprDeletionReason = "user request"
			return runIAMGDPRDeletionRequestCommand(cmd, []string{})
		}},
		{"gdpr deletion request no", "n\n", func() error {
			cmd := newIAMGDPRDeletionRequestCommand()
			gdprUserID = "user_001"
			gdprDeletionReason = "user request"
			return runIAMGDPRDeletionRequestCommand(cmd, []string{})
		}},
		{"admin assignment delete yes", "y\n", func() error {
			cmd := newIAMAdminAssignmentDeleteCommand()
			adminAssignmentID = "adm_test123"
			return runIAMAdminAssignmentDeleteCommand(cmd, []string{})
		}},
		{"admin assignment delete no", "n\n", func() error {
			cmd := newIAMAdminAssignmentDeleteCommand()
			adminAssignmentID = "adm_test123"
			return runIAMAdminAssignmentDeleteCommand(cmd, []string{})
		}},
		{"mfa disable yes", "y\n", func() error {
			cmd := newMFADisableCommand()
			mfaUserID = "user_001"
			return runMFADisableCommand(cmd, []string{})
		}},
		{"mfa disable no", "n\n", func() error {
			cmd := newMFADisableCommand()
			mfaUserID = "user_001"
			return runMFADisableCommand(cmd, []string{})
		}},
		{"mfa backup-codes generate yes", "y\n", func() error {
			cmd := newMFABackupCodesGenerateCommand()
			mfaUserID = "user_001"
			return runMFABackupCodesGenerateCommand(cmd, []string{})
		}},
		{"mfa backup-codes generate no", "n\n", func() error {
			cmd := newMFABackupCodesGenerateCommand()
			mfaUserID = "user_001"
			return runMFABackupCodesGenerateCommand(cmd, []string{})
		}},
		{"provider delete yes", "y\n", func() error {
			cmd := newIAMProviderDeleteCommand()
			providerID = "provider_test"
			return runIAMProviderDeleteCommand(cmd, []string{})
		}},
		{"provider delete no", "n\n", func() error {
			cmd := newIAMProviderDeleteCommand()
			providerID = "provider_test"
			return runIAMProviderDeleteCommand(cmd, []string{})
		}},
		{"identity unlink yes", "y\n", func() error {
			cmd := newIAMIdentityUnlinkCommand()
			identityUserID = "user_001"
			identityProviderID = "provider_test"
			return runIAMIdentityUnlinkCommand(cmd, []string{})
		}},
		{"identity unlink no", "n\n", func() error {
			cmd := newIAMIdentityUnlinkCommand()
			identityUserID = "user_001"
			identityProviderID = "provider_test"
			return runIAMIdentityUnlinkCommand(cmd, []string{})
		}},
		{"role delete yes", "y\n", func() error {
			return runIAMRoleDeleteCommand(newIAMRoleDeleteCommand(), []string{"role_test"})
		}},
		{"role delete no", "n\n", func() error {
			return runIAMRoleDeleteCommand(newIAMRoleDeleteCommand(), []string{"role_test"})
		}},
		{"tenant delete yes", "y\n", func() error {
			return runIAMTenantDeleteCommand(newIAMTenantDeleteCommand(), []string{"tenant_test"})
		}},
		{"tenant delete no", "n\n", func() error {
			return runIAMTenantDeleteCommand(newIAMTenantDeleteCommand(), []string{"tenant_test"})
		}},
		{"user delete yes", "y\n", func() error {
			return runIAMUserDeleteCommand(newIAMUserDeleteCommand(), []string{"user_test"})
		}},
		{"user delete no", "n\n", func() error {
			return runIAMUserDeleteCommand(newIAMUserDeleteCommand(), []string{"user_test"})
		}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, cleanup := setupIAMMock(t)
			defer cleanup()
			cleanupLog := testInitLogger(t)
			defer cleanupLog()
			restoreStdin := withStdinInput(t, tt.input)
			defer restoreStdin()

			globalTenantID = "tenant_test"
			iamOutputFormat = "table"
			iamForce = false

			assert.NoError(t, tt.run())
		})
	}
}

func TestIAMSessionRevokeAll_WithExplicitUserID(t *testing.T) {
	_, cleanup := setupIAMMock(t)
	defer cleanup()
	cleanupLog := testInitLogger(t)
	defer cleanupLog()

	cmd := newIAMSessionRevokeAllCommand()
	globalTenantID = "tenant_test"
	iamForce = true
	sessionKeepCurrent = false
	sessionUserID = "user_explicit"

	err := runIAMSessionRevokeAllCommand(cmd, []string{})
	assert.NoError(t, err)
	sessionUserID = ""
}

// =============================================================================
// GDPR Consent Grant - Additional Purpose Paths
// =============================================================================

func TestIAMGDPRConsentGrant_ValidPurposes(t *testing.T) {
	for _, purpose := range []string{"data_processing", "personalization"} {
		t.Run(purpose, func(t *testing.T) {
			_, cleanup := setupIAMMock(t)
			defer cleanup()
			cleanupLog := testInitLogger(t)
			defer cleanupLog()

			cmd := newIAMGDPRConsentGrantCommand()
			gdprUserID = "user_001"
			gdprPurpose = purpose
			globalTenantID = "tenant_test"
			iamOutputFormat = "table"

			err := runIAMGDPRConsentGrantCommand(cmd, []string{})
			assert.NoError(t, err)
		})
	}
}

// =============================================================================
// Admin Assignment List - JSON & Empty
// =============================================================================

func TestIAMAdminAssignmentList_JSONOutput(t *testing.T) {
	_, cleanup := setupIAMMock(t)
	defer cleanup()
	cleanupLog := testInitLogger(t)
	defer cleanupLog()

	cmd := newIAMAdminAssignmentListCommand()
	iamOutputFormat = "json"

	err := runIAMAdminAssignmentListCommand(cmd, []string{})
	assert.NoError(t, err)
}

func TestIAMAdminAssignmentList_EmptyResults(t *testing.T) {
	mockClient, cleanup := setupIAMMock(t)
	defer cleanup()
	cleanupLog := testInitLogger(t)
	defer cleanupLog()

	mockClient.adminClient.ListAssignmentsFunc = func(ctx context.Context, req *iam.ListAdminAssignmentsRequest) (*iam.ListAdminAssignmentsResponse, error) {
		return &iam.ListAdminAssignmentsResponse{Assignments: []iam.AdminAssignment{}}, nil
	}

	cmd := newIAMAdminAssignmentListCommand()
	iamOutputFormat = "table"

	err := runIAMAdminAssignmentListCommand(cmd, []string{})
	assert.NoError(t, err)
}

// =============================================================================
// Admin Check Permission - JSON Output
// =============================================================================

func TestIAMAdminCheckPermission_JSONOutput(t *testing.T) {
	_, cleanup := setupIAMMock(t)
	defer cleanup()
	cleanupLog := testInitLogger(t)
	defer cleanupLog()

	cmd := newIAMAdminCheckPermissionCommand()
	adminUserID = "user_abc123"
	adminCheckPermission = "user:create"
	iamOutputFormat = "json"

	err := runIAMAdminCheckPermissionCommand(cmd, []string{})
	assert.NoError(t, err)
}

// =============================================================================
// Admin Impersonation - JSON Output & Empty
// =============================================================================

func TestIAMAdminImpersonateList_JSONOutput(t *testing.T) {
	_, cleanup := setupIAMMock(t)
	defer cleanup()
	cleanupLog := testInitLogger(t)
	defer cleanupLog()

	cmd := newIAMAdminImpersonateListCommand()
	iamOutputFormat = "json"

	err := runIAMAdminImpersonateListCommand(cmd, []string{})
	assert.NoError(t, err)
}

func TestIAMAdminImpersonateList_EmptyResults(t *testing.T) {
	mockClient, cleanup := setupIAMMock(t)
	defer cleanup()
	cleanupLog := testInitLogger(t)
	defer cleanupLog()

	mockClient.adminClient.ListActiveImpersonationsFunc = func(ctx context.Context) (*iam.ListImpersonationsResponse, error) {
		return &iam.ListImpersonationsResponse{Sessions: []iam.ImpersonationSession{}}, nil
	}

	cmd := newIAMAdminImpersonateListCommand()
	iamOutputFormat = "table"

	err := runIAMAdminImpersonateListCommand(cmd, []string{})
	assert.NoError(t, err)
}

// =============================================================================
// App Update - Redirect URI Paths
// =============================================================================

func TestIAMAppUpdate_WithRedirectURI(t *testing.T) {
	mockClient, cleanup := setupIAMMock(t)
	defer cleanup()
	cleanupLog := testInitLogger(t)
	defer cleanupLog()

	mockClient.appClient.UpdateFunc = func(ctx context.Context, tenantID, clientID string, req *iam.UpdateAppRequest) (*iam.Application, error) {
		return &iam.Application{
			ClientID: clientID, Name: "Updated", TenantID: tenantID,
			RedirectURIs: req.RedirectURIs, CreatedAt: time.Now(), UpdatedAt: time.Now(),
		}, nil
	}

	cmd := newIAMAppUpdateCommand()
	cmd.Flags().Set("redirect-uri", "https://newapp.com/callback")
	iamAppRedirectURI = "https://newapp.com/callback"
	globalTenantID = "tenant_test"

	err := runIAMAppUpdateCommand(cmd, []string{"app_test123"})
	assert.NoError(t, err)
	iamAppRedirectURI = ""
}

func TestIAMAppUpdate_WithRedirectURIs(t *testing.T) {
	mockClient, cleanup := setupIAMMock(t)
	defer cleanup()
	cleanupLog := testInitLogger(t)
	defer cleanupLog()

	mockClient.appClient.UpdateFunc = func(ctx context.Context, tenantID, clientID string, req *iam.UpdateAppRequest) (*iam.Application, error) {
		return &iam.Application{
			ClientID: clientID, Name: "Updated", TenantID: tenantID,
			RedirectURIs: req.RedirectURIs, CreatedAt: time.Now(), UpdatedAt: time.Now(),
		}, nil
	}

	cmd := newIAMAppUpdateCommand()
	cmd.Flags().Set("redirect-uris", "https://app.com/cb1,https://app.com/cb2")
	globalTenantID = "tenant_test"

	err := runIAMAppUpdateCommand(cmd, []string{"app_test123"})
	assert.NoError(t, err)
}

func TestIAMAppUpdate_NoFlagsChanged(t *testing.T) {
	_, cleanup := setupIAMMock(t)
	defer cleanup()
	cleanupLog := testInitLogger(t)
	defer cleanupLog()

	cmd := newIAMAppUpdateCommand()
	globalTenantID = "tenant_test"

	err := runIAMAppUpdateCommand(cmd, []string{"app_test123"})
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "at least one of --name, --redirect-uri, or --redirect-uris must be specified")
}

// =============================================================================
// App Register - JSON & With Redirect URIs
// =============================================================================

func TestIAMAppRegister_JSONOutput(t *testing.T) {
	_, cleanup := setupIAMMock(t)
	defer cleanup()
	cleanupLog := testInitLogger(t)
	defer cleanupLog()

	cmd := newIAMAppRegisterCommand()
	iamAppName = "test-app"
	globalTenantID = "tenant_test"
	iamOutputFormat = "json"

	err := runIAMAppRegisterCommand(cmd, []string{})
	assert.NoError(t, err)
}

func TestIAMAppRegister_WithRedirectURIs(t *testing.T) {
	mockClient, cleanup := setupIAMMock(t)
	defer cleanup()
	cleanupLog := testInitLogger(t)
	defer cleanupLog()

	mockClient.appClient.RegisterFunc = func(ctx context.Context, tenantID string, req *iam.RegisterAppRequest) (*iam.Application, error) {
		return &iam.Application{
			ClientID: "app_new", ClientSecret: "secret123",
			Name: req.Name, TenantID: tenantID,
			RedirectURIs: req.RedirectURIs,
			CreatedAt:    time.Now(),
		}, nil
	}

	cmd := newIAMAppRegisterCommand()
	iamAppName = "test-app-uris"
	globalTenantID = "tenant_test"
	iamAppRedirectURIs = []string{"https://app.com/cb1", "https://app.com/cb2"}
	iamOutputFormat = "table"

	err := runIAMAppRegisterCommand(cmd, []string{})
	assert.NoError(t, err)
	iamAppRedirectURIs = nil
}

// =============================================================================
// App List - JSON & Empty
// =============================================================================

func TestIAMAppList_JSONOutput(t *testing.T) {
	_, cleanup := setupIAMMock(t)
	defer cleanup()
	cleanupLog := testInitLogger(t)
	defer cleanupLog()

	cmd := newIAMAppListCommand()
	globalTenantID = "tenant_test"
	iamOutputFormat = "json"

	err := runIAMAppListCommand(cmd, []string{})
	assert.NoError(t, err)
}

func TestIAMAppList_EmptyResults(t *testing.T) {
	mockClient, cleanup := setupIAMMock(t)
	defer cleanup()
	cleanupLog := testInitLogger(t)
	defer cleanupLog()

	mockClient.appClient.ListFunc = func(ctx context.Context, tenantID string) (*iam.ListAppsResponse, error) {
		return &iam.ListAppsResponse{Applications: []iam.Application{}}, nil
	}

	cmd := newIAMAppListCommand()
	globalTenantID = "tenant_test"
	iamOutputFormat = "table"

	err := runIAMAppListCommand(cmd, []string{})
	assert.NoError(t, err)
}

// =============================================================================
// Federation Provider Delete - Confirmation Prompt Paths
// =============================================================================

// =============================================================================
// Federation Identity Unlink - Confirmation Prompt
// =============================================================================

// =============================================================================
// Federation Identity List - JSON & Missing Tenant
// =============================================================================

// =============================================================================
// Federation Provider List - JSON, Empty, Missing Tenant
// =============================================================================

func TestIAMProviderList_EmptyResults(t *testing.T) {
	mockClient, cleanup := setupIAMMock(t)
	defer cleanup()
	cleanupLog := testInitLogger(t)
	defer cleanupLog()

	mockClient.ListProvidersFunc = func(ctx context.Context, tenantID string) ([]*cli.Provider, error) {
		return []*cli.Provider{}, nil
	}

	cmd := newIAMProviderListCommand()
	globalTenantID = "tenant_test"
	iamOutputFormat = "table"

	err := runIAMProviderListCommand(cmd, []string{})
	assert.NoError(t, err)
}

// =============================================================================
// Federation Provider Get - JSON & Missing Tenant
// =============================================================================

// =============================================================================
// Role List - Empty
// =============================================================================

func TestIAMRoleList_EmptyResults(t *testing.T) {
	mockClient, cleanup := setupIAMMock(t)
	defer cleanup()
	cleanupLog := testInitLogger(t)
	defer cleanupLog()

	mockClient.roleClient.ListFunc = func(ctx context.Context, tenantID string, req *iam.ListRolesRequest) (*iam.ListRolesResponse, error) {
		return &iam.ListRolesResponse{Roles: []iam.Role{}}, nil
	}

	cmd := newIAMRoleListCommand()
	globalTenantID = "tenant_test"
	iamOutputFormat = "table"

	err := runIAMRoleListCommand(cmd, []string{})
	assert.NoError(t, err)
}

// =============================================================================
// Tenant List - Empty
// =============================================================================

func TestIAMTenantList_EmptyResults(t *testing.T) {
	mockClient, cleanup := setupIAMMock(t)
	defer cleanup()
	cleanupLog := testInitLogger(t)
	defer cleanupLog()

	mockClient.tenantClient.ListFunc = func(ctx context.Context, req *iam.ListTenantsRequest) (*iam.ListTenantsResponse, error) {
		return &iam.ListTenantsResponse{Tenants: []iam.Tenant{}}, nil
	}

	cmd := newIAMTenantListCommand()
	iamOutputFormat = "table"

	err := runIAMTenantListCommand(cmd, []string{})
	assert.NoError(t, err)
}

// =============================================================================
// Tenant Commands - Success Paths
// =============================================================================

func TestIAMTenantCreate_Success(t *testing.T) {
	_, cleanup := setupIAMMock(t)
	defer cleanup()
	cleanupLog := testInitLogger(t)
	defer cleanupLog()

	cmd := newIAMTenantCreateCommand()
	tenantName = "Acme Corporation"
	tenantMaxUsers = 100
	tenantMFARequired = false
	iamOutputFormat = "table"

	err := runIAMTenantCreateCommand(cmd, []string{"acme-corp"})
	assert.NoError(t, err)
}

func TestIAMTenantCreate_SuccessJSON(t *testing.T) {
	_, cleanup := setupIAMMock(t)
	defer cleanup()
	cleanupLog := testInitLogger(t)
	defer cleanupLog()

	cmd := newIAMTenantCreateCommand()
	tenantName = "Acme Corporation"
	tenantMaxUsers = 0
	tenantMFARequired = true
	iamOutputFormat = "json"

	err := runIAMTenantCreateCommand(cmd, []string{"acme-corp"})
	assert.NoError(t, err)
}

func TestIAMTenantGet_Success(t *testing.T) {
	_, cleanup := setupIAMMock(t)
	defer cleanup()
	cleanupLog := testInitLogger(t)
	defer cleanupLog()

	cmd := newIAMTenantGetCommand()
	iamOutputFormat = "table"

	err := runIAMTenantGetCommand(cmd, []string{"acme-corp"})
	assert.NoError(t, err)
}

func TestIAMTenantGet_SuccessJSON(t *testing.T) {
	_, cleanup := setupIAMMock(t)
	defer cleanup()
	cleanupLog := testInitLogger(t)
	defer cleanupLog()

	cmd := newIAMTenantGetCommand()
	iamOutputFormat = "json"

	err := runIAMTenantGetCommand(cmd, []string{"acme-corp"})
	assert.NoError(t, err)
}

func TestIAMTenantUpdate_Success(t *testing.T) {
	_, cleanup := setupIAMMock(t)
	defer cleanup()
	cleanupLog := testInitLogger(t)
	defer cleanupLog()

	cmd := newIAMTenantUpdateCommand()
	cmd.Flags().Set("name", "Updated Acme Corp")
	iamOutputFormat = "table"

	err := runIAMTenantUpdateCommand(cmd, []string{"acme-corp"})
	assert.NoError(t, err)
}

func TestIAMTenantUpdate_SuccessJSON(t *testing.T) {
	_, cleanup := setupIAMMock(t)
	defer cleanup()
	cleanupLog := testInitLogger(t)
	defer cleanupLog()

	cmd := newIAMTenantUpdateCommand()
	cmd.Flags().Set("name", "Updated Acme")
	cmd.Flags().Set("mfa-required", "true")
	cmd.Flags().Set("max-users", "500")
	iamOutputFormat = "json"

	err := runIAMTenantUpdateCommand(cmd, []string{"acme-corp"})
	assert.NoError(t, err)
}

func TestIAMTenantDelete_Success(t *testing.T) {
	_, cleanup := setupIAMMock(t)
	defer cleanup()
	cleanupLog := testInitLogger(t)
	defer cleanupLog()

	cmd := newIAMTenantDeleteCommand()
	iamForce = true

	err := runIAMTenantDeleteCommand(cmd, []string{"acme-corp"})
	assert.NoError(t, err)
}

func TestIAMTenantList_Success(t *testing.T) {
	_, cleanup := setupIAMMock(t)
	defer cleanup()
	cleanupLog := testInitLogger(t)
	defer cleanupLog()

	cmd := newIAMTenantListCommand()
	iamOutputFormat = "table"

	err := runIAMTenantListCommand(cmd, []string{})
	assert.NoError(t, err)
}

func TestIAMTenantList_SuccessJSON(t *testing.T) {
	_, cleanup := setupIAMMock(t)
	defer cleanup()
	cleanupLog := testInitLogger(t)
	defer cleanupLog()

	cmd := newIAMTenantListCommand()
	iamOutputFormat = "json"

	err := runIAMTenantListCommand(cmd, []string{})
	assert.NoError(t, err)
}

// =============================================================================
// User Commands - Success Paths
// =============================================================================

func TestIAMUserCreate_Success(t *testing.T) {
	_, cleanup := setupIAMMock(t)
	defer cleanup()
	cleanupLog := testInitLogger(t)
	defer cleanupLog()

	cmd := newIAMUserCreateCommand()
	iamUserName = "Test User"
	globalTenantID = "tenant_test"
	iamOutputFormat = "table"
	iamUserRoles = nil

	err := runIAMUserCreateCommand(cmd, []string{"user@example.com"})
	assert.NoError(t, err)
}

func TestIAMUserCreate_SuccessJSON(t *testing.T) {
	_, cleanup := setupIAMMock(t)
	defer cleanup()
	cleanupLog := testInitLogger(t)
	defer cleanupLog()

	cmd := newIAMUserCreateCommand()
	iamUserName = "Test User JSON"
	globalTenantID = "tenant_test"
	iamOutputFormat = "json"
	iamUserRoles = []string{"admin"}

	err := runIAMUserCreateCommand(cmd, []string{"user@example.com"})
	assert.NoError(t, err)
}

func TestIAMUserGet_Success(t *testing.T) {
	_, cleanup := setupIAMMock(t)
	defer cleanup()
	cleanupLog := testInitLogger(t)
	defer cleanupLog()

	cmd := newIAMUserGetCommand()
	globalTenantID = "tenant_test"
	iamOutputFormat = "table"

	err := runIAMUserGetCommand(cmd, []string{"user_001"})
	assert.NoError(t, err)
}

func TestIAMUserGet_SuccessJSON(t *testing.T) {
	_, cleanup := setupIAMMock(t)
	defer cleanup()
	cleanupLog := testInitLogger(t)
	defer cleanupLog()

	cmd := newIAMUserGetCommand()
	globalTenantID = "tenant_test"
	iamOutputFormat = "json"

	err := runIAMUserGetCommand(cmd, []string{"user_001"})
	assert.NoError(t, err)
}

func TestIAMUserUpdate_Success(t *testing.T) {
	_, cleanup := setupIAMMock(t)
	defer cleanup()
	cleanupLog := testInitLogger(t)
	defer cleanupLog()

	cmd := newIAMUserUpdateCommand()
	cmd.Flags().Set("name", "Updated Name")
	globalTenantID = "tenant_test"
	iamOutputFormat = "table"

	err := runIAMUserUpdateCommand(cmd, []string{"user_001"})
	assert.NoError(t, err)
}

func TestIAMUserUpdate_SuccessJSON(t *testing.T) {
	_, cleanup := setupIAMMock(t)
	defer cleanup()
	cleanupLog := testInitLogger(t)
	defer cleanupLog()

	cmd := newIAMUserUpdateCommand()
	cmd.Flags().Set("name", "Updated Name JSON")
	globalTenantID = "tenant_test"
	iamOutputFormat = "json"

	err := runIAMUserUpdateCommand(cmd, []string{"user_001"})
	assert.NoError(t, err)
}

func TestIAMUserDelete_Success(t *testing.T) {
	_, cleanup := setupIAMMock(t)
	defer cleanup()
	cleanupLog := testInitLogger(t)
	defer cleanupLog()

	cmd := newIAMUserDeleteCommand()
	globalTenantID = "tenant_test"
	iamForce = true

	err := runIAMUserDeleteCommand(cmd, []string{"user_001"})
	assert.NoError(t, err)
}

func TestIAMUserList_Success(t *testing.T) {
	_, cleanup := setupIAMMock(t)
	defer cleanup()
	cleanupLog := testInitLogger(t)
	defer cleanupLog()

	cmd := newIAMUserListCommand()
	globalTenantID = "tenant_test"
	iamOutputFormat = "table"

	err := runIAMUserListCommand(cmd, []string{})
	assert.NoError(t, err)
}

func TestIAMUserList_SuccessJSON(t *testing.T) {
	_, cleanup := setupIAMMock(t)
	defer cleanup()
	cleanupLog := testInitLogger(t)
	defer cleanupLog()

	cmd := newIAMUserListCommand()
	globalTenantID = "tenant_test"
	iamOutputFormat = "json"

	err := runIAMUserListCommand(cmd, []string{})
	assert.NoError(t, err)
}

func TestIAMUserRoleAssign_Success(t *testing.T) {
	_, cleanup := setupIAMMock(t)
	defer cleanup()
	cleanupLog := testInitLogger(t)
	defer cleanupLog()

	cmd := newIAMUserRoleAssignCommand()
	iamUserRole = "admin"
	iamUserName = "user_001"
	globalTenantID = "tenant_test"

	err := runIAMUserRoleAssignCommand(cmd, []string{})
	assert.NoError(t, err)
}

func TestIAMUserRoleRevoke_Success(t *testing.T) {
	_, cleanup := setupIAMMock(t)
	defer cleanup()
	cleanupLog := testInitLogger(t)
	defer cleanupLog()

	cmd := newIAMUserRoleRevokeCommand()
	iamUserRole = "admin"
	iamUserName = "user_001"
	globalTenantID = "tenant_test"

	err := runIAMUserRoleRevokeCommand(cmd, []string{})
	assert.NoError(t, err)
}

// =============================================================================
// Role Commands - Success Paths
// =============================================================================

func TestIAMRoleCreate_Success(t *testing.T) {
	_, cleanup := setupIAMMock(t)
	defer cleanup()
	cleanupLog := testInitLogger(t)
	defer cleanupLog()

	cmd := newIAMRoleCreateCommand()
	iamRoleName = "Team Lead"
	iamRoleDescription = "Can manage team resources"
	globalTenantID = "tenant_test"
	iamOutputFormat = "table"

	err := runIAMRoleCreateCommand(cmd, []string{"team-lead"})
	assert.NoError(t, err)
}

func TestIAMRoleCreate_SuccessJSON(t *testing.T) {
	_, cleanup := setupIAMMock(t)
	defer cleanup()
	cleanupLog := testInitLogger(t)
	defer cleanupLog()

	cmd := newIAMRoleCreateCommand()
	iamRoleName = "Team Lead"
	iamRoleDescription = ""
	globalTenantID = "tenant_test"
	iamOutputFormat = "json"

	err := runIAMRoleCreateCommand(cmd, []string{"team-lead"})
	assert.NoError(t, err)
}

func TestIAMRoleGet_Success(t *testing.T) {
	_, cleanup := setupIAMMock(t)
	defer cleanup()
	cleanupLog := testInitLogger(t)
	defer cleanupLog()

	cmd := newIAMRoleGetCommand()
	globalTenantID = "tenant_test"
	iamOutputFormat = "table"

	err := runIAMRoleGetCommand(cmd, []string{"admin"})
	assert.NoError(t, err)
}

func TestIAMRoleGet_SuccessJSON(t *testing.T) {
	_, cleanup := setupIAMMock(t)
	defer cleanup()
	cleanupLog := testInitLogger(t)
	defer cleanupLog()

	cmd := newIAMRoleGetCommand()
	globalTenantID = "tenant_test"
	iamOutputFormat = "json"

	err := runIAMRoleGetCommand(cmd, []string{"admin"})
	assert.NoError(t, err)
}

func TestIAMRoleUpdate_Success(t *testing.T) {
	_, cleanup := setupIAMMock(t)
	defer cleanup()
	cleanupLog := testInitLogger(t)
	defer cleanupLog()

	cmd := newIAMRoleUpdateCommand()
	cmd.Flags().Set("name", "Updated Role")
	globalTenantID = "tenant_test"
	iamOutputFormat = "table"

	err := runIAMRoleUpdateCommand(cmd, []string{"admin"})
	assert.NoError(t, err)
}

func TestIAMRoleUpdate_SuccessJSON(t *testing.T) {
	_, cleanup := setupIAMMock(t)
	defer cleanup()
	cleanupLog := testInitLogger(t)
	defer cleanupLog()

	cmd := newIAMRoleUpdateCommand()
	cmd.Flags().Set("description", "Updated description")
	globalTenantID = "tenant_test"
	iamOutputFormat = "json"

	err := runIAMRoleUpdateCommand(cmd, []string{"admin"})
	assert.NoError(t, err)
}

func TestIAMRoleDelete_Success(t *testing.T) {
	_, cleanup := setupIAMMock(t)
	defer cleanup()
	cleanupLog := testInitLogger(t)
	defer cleanupLog()

	cmd := newIAMRoleDeleteCommand()
	globalTenantID = "tenant_test"
	iamForce = true

	err := runIAMRoleDeleteCommand(cmd, []string{"admin"})
	assert.NoError(t, err)
}

func TestIAMRoleList_Success(t *testing.T) {
	_, cleanup := setupIAMMock(t)
	defer cleanup()
	cleanupLog := testInitLogger(t)
	defer cleanupLog()

	cmd := newIAMRoleListCommand()
	globalTenantID = "tenant_test"
	iamOutputFormat = "table"

	err := runIAMRoleListCommand(cmd, []string{})
	assert.NoError(t, err)
}

func TestIAMRoleList_SuccessJSON(t *testing.T) {
	_, cleanup := setupIAMMock(t)
	defer cleanup()
	cleanupLog := testInitLogger(t)
	defer cleanupLog()

	cmd := newIAMRoleListCommand()
	globalTenantID = "tenant_test"
	iamOutputFormat = "json"

	err := runIAMRoleListCommand(cmd, []string{})
	assert.NoError(t, err)
}

func TestIAMRoleAssign_Success(t *testing.T) {
	_, cleanup := setupIAMMock(t)
	defer cleanup()
	cleanupLog := testInitLogger(t)
	defer cleanupLog()

	cmd := newIAMRoleAssignCommand()
	iamRoleID = "admin"
	iamRoleUserID = "user_001"
	globalTenantID = "tenant_test"

	err := runIAMRoleAssignCommand(cmd, []string{})
	assert.NoError(t, err)
}

func TestIAMRoleAssign_SuccessWithArgs(t *testing.T) {
	_, cleanup := setupIAMMock(t)
	defer cleanup()
	cleanupLog := testInitLogger(t)
	defer cleanupLog()

	cmd := newIAMRoleAssignCommand()
	iamRoleID = ""
	iamRoleUserID = ""
	globalTenantID = "tenant_test"

	err := runIAMRoleAssignCommand(cmd, []string{"user_001", "admin"})
	assert.NoError(t, err)
}

func TestIAMRoleRevoke_Success(t *testing.T) {
	_, cleanup := setupIAMMock(t)
	defer cleanup()
	cleanupLog := testInitLogger(t)
	defer cleanupLog()

	cmd := newIAMRoleRevokeCommand()
	iamRoleID = "admin"
	iamRoleUserID = "user_001"
	globalTenantID = "tenant_test"
	iamForce = true

	err := runIAMRoleRevokeCommand(cmd, []string{})
	assert.NoError(t, err)
}

// =============================================================================
// Federation - Provider Commands - Success Paths
// =============================================================================

func TestIAMProviderCreate_Success(t *testing.T) {
	_, cleanup := setupIAMMock(t)
	defer cleanup()
	cleanupLog := testInitLogger(t)
	defer cleanupLog()

	cmd := newIAMProviderCreateCommand()
	providerName = "Google OIDC"
	providerID = "google-oidc"
	providerType = "oidc"
	providerClientID = "client_abc"
	providerSecret = "secret_xyz"
	providerIssuerURL = "https://accounts.google.com"
	providerScopes = []string{"openid", "profile", "email"}
	providerPreset = ""
	providerDomain = ""
	providerEnabled = true
	autoProvision = true
	allowLinking = true
	defaultRoles = []string{"user"}
	globalTenantID = "tenant_test"
	iamOutputFormat = "table"

	err := runIAMProviderCreateCommand(cmd, []string{})
	assert.NoError(t, err)
}

func TestIAMProviderCreate_SuccessJSON(t *testing.T) {
	_, cleanup := setupIAMMock(t)
	defer cleanup()
	cleanupLog := testInitLogger(t)
	defer cleanupLog()

	cmd := newIAMProviderCreateCommand()
	providerName = "GitHub"
	providerID = "github-oauth"
	providerType = "oauth2"
	providerClientID = "client_github"
	providerSecret = "secret_github"
	providerIssuerURL = "https://github.com"
	providerScopes = []string{"read:user"}
	providerPreset = ""
	providerDomain = ""
	providerEnabled = true
	autoProvision = false
	allowLinking = false
	defaultRoles = nil
	globalTenantID = "tenant_test"
	iamOutputFormat = "json"

	err := runIAMProviderCreateCommand(cmd, []string{})
	assert.NoError(t, err)
}

func TestIAMProviderGet_Success(t *testing.T) {
	_, cleanup := setupIAMMock(t)
	defer cleanup()
	cleanupLog := testInitLogger(t)
	defer cleanupLog()

	cmd := newIAMProviderGetCommand()
	providerID = "provider_001"
	globalTenantID = "tenant_test"
	iamOutputFormat = "table"

	err := runIAMProviderGetCommand(cmd, []string{})
	assert.NoError(t, err)
}

func TestIAMProviderGet_SuccessJSON(t *testing.T) {
	_, cleanup := setupIAMMock(t)
	defer cleanup()
	cleanupLog := testInitLogger(t)
	defer cleanupLog()

	cmd := newIAMProviderGetCommand()
	providerID = "provider_001"
	globalTenantID = "tenant_test"
	iamOutputFormat = "json"

	err := runIAMProviderGetCommand(cmd, []string{})
	assert.NoError(t, err)
}

func TestIAMProviderUpdate_Success(t *testing.T) {
	_, cleanup := setupIAMMock(t)
	defer cleanup()
	cleanupLog := testInitLogger(t)
	defer cleanupLog()

	cmd := newIAMProviderUpdateCommand()
	cmd.Flags().Set("name", "Updated Provider")
	providerID = "provider_001"
	globalTenantID = "tenant_test"
	iamOutputFormat = "table"

	err := runIAMProviderUpdateCommand(cmd, []string{})
	assert.NoError(t, err)
}

func TestIAMProviderUpdate_AllowedEmailDomains(t *testing.T) {
	savedDomains := allowedEmailDomains
	savedProvider, savedTenant, savedFormat := providerID, globalTenantID, iamOutputFormat
	savedName := providerName
	t.Cleanup(func() {
		allowedEmailDomains = savedDomains
		providerID, globalTenantID, iamOutputFormat = savedProvider, savedTenant, savedFormat
		providerName = savedName
	})

	for _, tc := range []struct {
		name    string
		setFlag bool
		value   string
		setNil  bool
		want    []string // nil means the list is left unchanged
	}{
		{"sets the list", true, "example.com", false, []string{"example.com"}},
		{"clears the list", true, "", false, []string{}},
		{"sends a nil list as an empty list", true, "", true, []string{}},
		{"no flag leaves the list unchanged", false, "", false, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mock, cleanup := setupIAMMock(t)
			defer cleanup()
			cleanupLog := testInitLogger(t)
			defer cleanupLog()

			allowedEmailDomains = nil
			cmd := newIAMProviderUpdateCommand()
			if tc.setFlag {
				require.NoError(t, cmd.Flags().Set("allowed-email-domains", tc.value))
			} else {
				// The command needs some update flag; change only the name.
				require.NoError(t, cmd.Flags().Set("name", "Renamed Provider"))
			}
			if tc.setNil {
				allowedEmailDomains = nil
			}
			providerID = "provider_001"
			globalTenantID = "tenant_test"
			iamOutputFormat = "table"

			err := runIAMProviderUpdateCommand(cmd, []string{})
			require.NoError(t, err)
			require.NotNil(t, mock.LastUpdateProviderOpts)
			got := mock.LastUpdateProviderOpts.AllowedEmailDomains
			if tc.want == nil {
				assert.Nil(t, got)
				return
			}
			require.NotNil(t, got)
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestIAMProviderUpdate_EveryFlag(t *testing.T) {
	savedName, savedClientID, savedSecret, savedIssuer := providerName, providerClientID, providerSecret, providerIssuerURL
	savedScopes, savedEnabled, savedAuto, savedLinking := providerScopes, providerEnabled, autoProvision, allowLinking
	savedDomains, savedRoles, savedTenant := allowedEmailDomains, defaultRoles, globalTenantID
	t.Cleanup(func() {
		providerName, providerClientID, providerSecret, providerIssuerURL = savedName, savedClientID, savedSecret, savedIssuer
		providerScopes, providerEnabled, autoProvision, allowLinking = savedScopes, savedEnabled, savedAuto, savedLinking
		allowedEmailDomains, defaultRoles, globalTenantID = savedDomains, savedRoles, savedTenant
	})
	_, cleanup := setupIAMMock(t)
	defer cleanup()
	cleanupLog := testInitLogger(t)
	defer cleanupLog()

	cmd := newIAMProviderUpdateCommand()
	for flag, value := range map[string]string{
		"name":                  "Updated Provider",
		"client-id":             "client-1",
		"client-secret":         "secret-1",
		"issuer-url":            "https://idp.example.com",
		"scopes":                "openid,email",
		"enabled":               "true",
		"auto-provision":        "true",
		"allow-linking":         "true",
		"allowed-email-domains": "example.com",
		"default-roles":         "user",
	} {
		require.NoError(t, cmd.Flags().Set(flag, value), flag)
	}
	providerID = "provider_001"
	iamOutputFormat = "table"

	globalTenantID = ""
	assert.Error(t, runIAMProviderUpdateCommand(cmd, []string{}), "a missing tenant is refused")

	globalTenantID = "tenant_test"
	assert.NoError(t, runIAMProviderUpdateCommand(cmd, []string{}))
}

func TestIAMProviderDelete_Success(t *testing.T) {
	_, cleanup := setupIAMMock(t)
	defer cleanup()
	cleanupLog := testInitLogger(t)
	defer cleanupLog()

	cmd := newIAMProviderDeleteCommand()
	providerID = "provider_001"
	globalTenantID = "tenant_test"
	iamForce = true

	err := runIAMProviderDeleteCommand(cmd, []string{})
	assert.NoError(t, err)
}

func TestIAMProviderList_Success(t *testing.T) {
	_, cleanup := setupIAMMock(t)
	defer cleanup()
	cleanupLog := testInitLogger(t)
	defer cleanupLog()

	cmd := newIAMProviderListCommand()
	globalTenantID = "tenant_test"
	iamOutputFormat = "table"

	err := runIAMProviderListCommand(cmd, []string{})
	assert.NoError(t, err)
}

func TestIAMProviderList_SuccessJSON(t *testing.T) {
	_, cleanup := setupIAMMock(t)
	defer cleanup()
	cleanupLog := testInitLogger(t)
	defer cleanupLog()

	cmd := newIAMProviderListCommand()
	globalTenantID = "tenant_test"
	iamOutputFormat = "json"

	err := runIAMProviderListCommand(cmd, []string{})
	assert.NoError(t, err)
}

// =============================================================================
// Federation - Identity Commands - Success Paths
// =============================================================================

func TestIAMIdentityLink_Success(t *testing.T) {
	_, cleanup := setupIAMMock(t)
	defer cleanup()
	cleanupLog := testInitLogger(t)
	defer cleanupLog()

	cmd := newIAMIdentityLinkCommand()
	identityUserID = "user_001"
	identityProviderID = "provider_001"
	identityAuthCode = "auth_code_abc"
	globalTenantID = "tenant_test"
	iamOutputFormat = "table"

	err := runIAMIdentityLinkCommand(cmd, []string{})
	assert.NoError(t, err)
}

func TestIAMIdentityLink_SuccessJSON(t *testing.T) {
	_, cleanup := setupIAMMock(t)
	defer cleanup()
	cleanupLog := testInitLogger(t)
	defer cleanupLog()

	cmd := newIAMIdentityLinkCommand()
	identityUserID = "user_001"
	identityProviderID = "provider_001"
	identityAuthCode = "auth_code_abc"
	globalTenantID = "tenant_test"
	iamOutputFormat = "json"

	err := runIAMIdentityLinkCommand(cmd, []string{})
	assert.NoError(t, err)
}

func TestIAMIdentityUnlink_Success(t *testing.T) {
	_, cleanup := setupIAMMock(t)
	defer cleanup()
	cleanupLog := testInitLogger(t)
	defer cleanupLog()

	cmd := newIAMIdentityUnlinkCommand()
	identityUserID = "user_001"
	identityProviderID = "provider_001"
	globalTenantID = "tenant_test"
	iamForce = true

	err := runIAMIdentityUnlinkCommand(cmd, []string{})
	assert.NoError(t, err)
}

func TestIAMIdentityList_Success(t *testing.T) {
	_, cleanup := setupIAMMock(t)
	defer cleanup()
	cleanupLog := testInitLogger(t)
	defer cleanupLog()

	cmd := newIAMIdentityListCommand()
	identityUserID = "user_001"
	globalTenantID = "tenant_test"
	iamOutputFormat = "table"

	err := runIAMIdentityListCommand(cmd, []string{})
	assert.NoError(t, err)
}

func TestIAMIdentityList_SuccessJSON(t *testing.T) {
	_, cleanup := setupIAMMock(t)
	defer cleanup()
	cleanupLog := testInitLogger(t)
	defer cleanupLog()

	cmd := newIAMIdentityListCommand()
	identityUserID = "user_001"
	globalTenantID = "tenant_test"
	iamOutputFormat = "json"

	err := runIAMIdentityListCommand(cmd, []string{})
	assert.NoError(t, err)
}

// =============================================================================
// MFA Commands - Success Paths
// =============================================================================

func TestMFAStatus_Success(t *testing.T) {
	_, cleanup := setupIAMMock(t)
	defer cleanup()
	cleanupLog := testInitLogger(t)
	defer cleanupLog()

	cmd := newMFAStatusCommand()
	mfaUserID = "user_001"
	globalTenantID = "tenant_test"
	iamOutputFormat = "table"

	err := runMFAStatusCommand(cmd, []string{})
	assert.NoError(t, err)
}

func TestMFAStatus_SuccessJSON(t *testing.T) {
	_, cleanup := setupIAMMock(t)
	defer cleanup()
	cleanupLog := testInitLogger(t)
	defer cleanupLog()

	cmd := newMFAStatusCommand()
	mfaUserID = "user_001"
	globalTenantID = "tenant_test"
	iamOutputFormat = "json"

	err := runMFAStatusCommand(cmd, []string{})
	assert.NoError(t, err)
}

func TestMFAEnroll_Success(t *testing.T) {
	_, cleanup := setupIAMMock(t)
	defer cleanup()
	cleanupLog := testInitLogger(t)
	defer cleanupLog()

	cmd := newMFAEnrollCommand()
	mfaUserID = "user_001"
	mfaMethod = "totp"
	globalTenantID = "tenant_test"
	iamOutputFormat = "table"

	err := runMFAEnrollCommand(cmd, []string{})
	assert.NoError(t, err)
}

func TestMFAEnroll_SuccessJSON(t *testing.T) {
	_, cleanup := setupIAMMock(t)
	defer cleanup()
	cleanupLog := testInitLogger(t)
	defer cleanupLog()

	cmd := newMFAEnrollCommand()
	mfaUserID = "user_001"
	mfaMethod = "totp"
	globalTenantID = "tenant_test"
	iamOutputFormat = "json"

	err := runMFAEnrollCommand(cmd, []string{})
	assert.NoError(t, err)
}

func TestMFAVerify_Success(t *testing.T) {
	_, cleanup := setupIAMMock(t)
	defer cleanup()
	cleanupLog := testInitLogger(t)
	defer cleanupLog()

	cmd := newMFAVerifyCommand()
	mfaCode = "123456"

	err := runMFAVerifyCommand(cmd, []string{"enroll_001"})
	assert.NoError(t, err)
}

func TestMFADisable_Success(t *testing.T) {
	_, cleanup := setupIAMMock(t)
	defer cleanup()
	cleanupLog := testInitLogger(t)
	defer cleanupLog()

	cmd := newMFADisableCommand()
	mfaUserID = "user_001"
	globalTenantID = "tenant_test"
	iamForce = true

	err := runMFADisableCommand(cmd, []string{})
	assert.NoError(t, err)
}

func TestMFABackupCodesStatus_Success(t *testing.T) {
	_, cleanup := setupIAMMock(t)
	defer cleanup()
	cleanupLog := testInitLogger(t)
	defer cleanupLog()

	cmd := newMFABackupCodesStatusCommand()
	mfaUserID = "user_001"
	globalTenantID = "tenant_test"
	iamOutputFormat = "table"

	err := runMFABackupCodesStatusCommand(cmd, []string{})
	assert.NoError(t, err)
}

func TestMFABackupCodesStatus_SuccessJSON(t *testing.T) {
	_, cleanup := setupIAMMock(t)
	defer cleanup()
	cleanupLog := testInitLogger(t)
	defer cleanupLog()

	cmd := newMFABackupCodesStatusCommand()
	mfaUserID = "user_001"
	globalTenantID = "tenant_test"
	iamOutputFormat = "json"

	err := runMFABackupCodesStatusCommand(cmd, []string{})
	assert.NoError(t, err)
}

func TestMFABackupCodesGenerate_Success(t *testing.T) {
	_, cleanup := setupIAMMock(t)
	defer cleanup()
	cleanupLog := testInitLogger(t)
	defer cleanupLog()

	cmd := newMFABackupCodesGenerateCommand()
	mfaUserID = "user_001"
	globalTenantID = "tenant_test"
	iamForce = true
	iamOutputFormat = "table"

	err := runMFABackupCodesGenerateCommand(cmd, []string{})
	assert.NoError(t, err)
}

func TestMFABackupCodesGenerate_SuccessJSON(t *testing.T) {
	_, cleanup := setupIAMMock(t)
	defer cleanup()
	cleanupLog := testInitLogger(t)
	defer cleanupLog()

	cmd := newMFABackupCodesGenerateCommand()
	mfaUserID = "user_001"
	globalTenantID = "tenant_test"
	iamForce = true
	iamOutputFormat = "json"

	err := runMFABackupCodesGenerateCommand(cmd, []string{})
	assert.NoError(t, err)
}
