// Copyright (c) 2026 Jeremy Hahn
// Copyright (c) 2026 Automate The Things, LLC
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

// Package cli provides E2E integration tests for the `quicbaas account`
// command tree — the pooled provider account surface.
package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// =============================================================================
// Helpers
// =============================================================================

// accountCredentialMarkers are the distinctive values the test credential
// carries. None of them may appear in ANY command's output on ANY transport.
var accountCredentialMarkers = []string{
	"SECRET-ACCESS-TOKEN",
	"SECRET-REFRESH-TOKEN",
	"SECRET-ENV-VALUE",
	"access_token",
	"refresh_token",
}

// accountFixtureTokenEndpoint is the operator-supplied OAuth2 token endpoint
// the test credential carries. It is never contacted: the lifecycle verbs only
// store and read the account, and no refresh is driven. A placeholder host
// keeps the suite from depending on (or documenting) a vendor endpoint.
const accountFixtureTokenEndpoint = "https://oauth2.invalid/token"

// writeAccountCredential writes a credential JSON document to a temp file and
// returns its path. Credentials are never passed as flag values, so every
// create/rotate command reads one from disk.
func writeAccountCredential(t *testing.T, accessToken string) string {
	t.Helper()
	body := map[string]interface{}{
		"access_token":  accessToken,
		"refresh_token": "SECRET-REFRESH-TOKEN",
		// The built-in claude descriptor deliberately ships NO default token
		// endpoint (no vendor documents one; see
		// TestBuiltinAccountProviders_ShipNoUnverifiedVendorDetails), and
		// ValidateCredential rejects an oauth_refresh account whose endpoint
		// resolves to empty. The operator supplies it per account, so the
		// fixture supplies a placeholder rather than a real vendor URL.
		"token_endpoint":       accountFixtureTokenEndpoint,
		"access_token_env_key": "CLAUDE_CODE_OAUTH_TOKEN",
		"env":                  map[string]string{"POOLED_ACCOUNT_MARKER": "SECRET-ENV-VALUE"},
	}
	encoded, err := json.Marshal(body)
	require.NoError(t, err)

	path := filepath.Join(t.TempDir(), "credential.json")
	require.NoError(t, os.WriteFile(path, encoded, 0o600))
	return path
}

// assertNoCredentialLeak fails when any credential marker appears in output.
func assertNoCredentialLeak(t *testing.T, transport Transport, command, output string) {
	t.Helper()
	for _, marker := range accountCredentialMarkers {
		assert.NotContains(t, output, marker,
			"[%s] %s leaked credential marker %q", transport, command, marker)
	}
}

// accountIDFromJSON extracts the account ID from a JSON account document.
func accountIDFromJSON(t *testing.T, transport Transport, stdout string) string {
	t.Helper()
	var info struct {
		ID string `json:"id"`
	}
	require.NoError(t, json.Unmarshal([]byte(stdout), &info),
		"[%s] create output is not an account document: %s", transport, stdout)
	require.NotEmpty(t, info.ID, "[%s] create returned no account ID: %s", transport, stdout)
	return info.ID
}

// =============================================================================
// Command Definitions
// =============================================================================

// AccountCreateCommand creates a pooled provider account.
func AccountCreateCommand(credentialPath string) CommandDef {
	return CommandDef{
		Name: "account create",
		Args: []string{
			"account", "create",
			"--provider", "claude",
			"--display-name", "integration-pool",
			"--refresh-policy", "oauth2",
			"--credential-file", credentialPath,
			"--output", "json",
		},
		ExpectSuccess: true,
		Timeout:       20 * time.Second,
	}
}

// AccountListCommand lists pooled provider accounts.
func AccountListCommand() CommandDef {
	return CommandDef{
		Name:          "agent account list",
		Args:          []string{"account", "list", "--output", "json"},
		ExpectSuccess: true,
		Timeout:       20 * time.Second,
	}
}

// AccountGetCommand retrieves one account.
func AccountGetCommand(accountID string) CommandDef {
	return CommandDef{
		Name:          "agent account get",
		Args:          []string{"account", "get", accountID, "--output", "json"},
		ExpectSuccess: true,
		ExpectOutput:  []string{accountID},
		Timeout:       20 * time.Second,
	}
}

// AccountUpdateCommand renames an account.
func AccountUpdateCommand(accountID string) CommandDef {
	return CommandDef{
		Name: "account update",
		Args: []string{"account", "update", accountID,
			"--display-name", "integration-pool-renamed", "--output", "json"},
		ExpectSuccess: true,
		ExpectOutput:  []string{"integration-pool-renamed"},
		Timeout:       20 * time.Second,
	}
}

// AccountUpdateSecretRefCommand points an account at the tenant secret ref.
func AccountUpdateSecretRefCommand(accountID, ref string) CommandDef {
	return CommandDef{
		Name: "account update --credential-secret-ref",
		Args: []string{"account", "update", accountID,
			"--credential-secret-ref", ref, "--output", "json"},
		ExpectSuccess: true,
		Timeout:       20 * time.Second,
	}
}

// secretsStoreFileCommand stores the raw bytes of a file as the tenant secret
// path: the verbatim shape an account's credential reference reads (a --data
// pair would store a JSON map instead). It keeps SecretsStoreCommand's
// transports and unseal requirement.
func secretsStoreFileCommand(t *testing.T, path, value string) CommandDef {
	t.Helper()
	file := filepath.Join(t.TempDir(), "secret-value")
	require.NoError(t, os.WriteFile(file, []byte(value), 0o600))
	cmd := SecretsStoreCommand(path, value)
	cmd.Args = []string{"secrets", "put", path, "--from-file", file}
	return cmd
}

// AccountSetDefaultCommand marks an account the tenant default.
func AccountSetDefaultCommand(accountID string) CommandDef {
	return CommandDef{
		Name:          "agent account set-default",
		Args:          []string{"account", "set-default", accountID, "--output", "json"},
		ExpectSuccess: true,
		ExpectOutput:  []string{accountID},
		Timeout:       20 * time.Second,
	}
}

// AccountRotateCommand replaces an account's credential.
func AccountRotateCommand(accountID, credentialPath string) CommandDef {
	return CommandDef{
		Name: "account rotate",
		Args: []string{"account", "rotate", accountID,
			"--credential-file", credentialPath, "--output", "json"},
		ExpectSuccess: true,
		ExpectOutput:  []string{accountID},
		Timeout:       20 * time.Second,
	}
}

// AccountRevokeCommand revokes an account.
func AccountRevokeCommand(accountID string) CommandDef {
	return CommandDef{
		Name: "account revoke", Args: []string{"account", "revoke", accountID,
			"--reason", "integration test", "--output", "json"},
		ExpectSuccess: true,
		ExpectOutput:  []string{"revoked"},
		Timeout:       20 * time.Second,
	}
}

// AccountDeleteCommand deletes an account.
func AccountDeleteCommand(accountID string) CommandDef {
	return CommandDef{
		Name:          "agent account delete",
		Args:          []string{"account", "delete", accountID, "--output", "json"},
		ExpectSuccess: true,
		Timeout:       20 * time.Second,
	}
}

// AccountSetupCommand runs the first-login step, answering its prompts from stdin.
func AccountSetupCommand(answers string) CommandDef {
	return CommandDef{
		Name:          "account setup",
		Args:          []string{"account", "setup", "--output", "json"},
		Stdin:         answers,
		ExpectSuccess: true,
		Timeout:       30 * time.Second,
	}
}

// accountSetupResultFromJSON decodes the account IDs account setup configured
// and skipped.
func accountSetupResultFromJSON(t *testing.T, transport Transport, stdout string) (configured, skipped []string) {
	t.Helper()
	var result struct {
		Configured []string `json:"configured"`
		Skipped    []string `json:"skipped"`
	}
	require.NoError(t, json.Unmarshal([]byte(stdout), &result),
		"[%s] output is not an account setup result: %s", transport, stdout)
	return result.Configured, result.Skipped
}

// =============================================================================
// Tests
// =============================================================================

// TestAgentAccountLifecycle exercises the full pooled-account verb set on
// every transport. It is the Phase 8 parity proof for the account surface: a
// transport that drops a verb fails here rather than silently answering
// "not supported by SDK".
func TestAgentAccountLifecycle(t *testing.T) {
	RunForAllTransports(t, "AgentAccountLifecycle", func(t *testing.T, runner *TestRunner) {
		// Accounts are tenant data: act as the tenant admin, as a production
		// caller does, not as the system admin.
		runner.ActAsTenantAdmin(UniqueKey("acct"))
		credentialPath := writeAccountCredential(t, "SECRET-ACCESS-TOKEN")

		create := AccountCreateCommand(credentialPath)
		stdout, stderr, err := runner.Run(create)
		if runner.IsSkipped(create) {
			return
		}
		require.NoError(t, err, "[%s] create failed: stdout=%s stderr=%s", runner.transport, stdout, stderr)
		assertNoCredentialLeak(t, runner.transport, create.Name, stdout)

		accountID := accountIDFromJSON(t, runner.transport, stdout)

		// Every read/write verb in sequence. Each output is checked for
		// credential leakage in addition to the per-command assertions.
		follow := []CommandDef{
			AccountListCommand(),
			AccountGetCommand(accountID),
			AccountUpdateCommand(accountID),
			AccountSetDefaultCommand(accountID),
			AccountRotateCommand(accountID, writeAccountCredential(t, "SECRET-ACCESS-TOKEN-2")),
			AccountRevokeCommand(accountID),
			AccountDeleteCommand(accountID),
		}
		for _, cmd := range follow {
			out, errOut, runErr := runner.Run(cmd)
			require.NoError(t, runErr, "[%s] %s failed: stdout=%s stderr=%s",
				runner.transport, cmd.Name, out, errOut)
			for _, expected := range cmd.ExpectOutput {
				assert.Contains(t, out, expected,
					"[%s] %s output should contain %q", runner.transport, cmd.Name, expected)
			}
			assertNoCredentialLeak(t, runner.transport, cmd.Name, out)
		}

		// The account is gone: a get must now fail.
		gone := AccountGetCommand(accountID)
		gone.Name = "agent account get after delete"
		gone.ExpectSuccess = false
		gone.ExpectOutput = nil
		if _, _, getErr := runner.Run(gone); getErr == nil {
			t.Errorf("[%s] get succeeded for a deleted account", runner.transport)
		}
	})
}

// writeStaticAccountCredential writes a static_token credential, the refresh
// policy a seeded default account carries: an access token and the variable
// it is exported as, and no refresh token.
func writeStaticAccountCredential(t *testing.T, accessToken string) string {
	t.Helper()
	encoded, err := json.Marshal(map[string]interface{}{
		"access_token":         accessToken,
		"access_token_env_key": "CLAUDE_CODE_OAUTH_TOKEN",
	})
	require.NoError(t, err)

	path := filepath.Join(t.TempDir(), "static-credential.json")
	require.NoError(t, os.WriteFile(path, encoded, 0o600))
	return path
}

// accountStatusFromJSON decodes an account document and returns its status.
func accountStatusFromJSON(t *testing.T, transport Transport, stdout string) string {
	t.Helper()
	var info struct {
		Status string `json:"status"`
	}
	require.NoError(t, json.Unmarshal([]byte(stdout), &info),
		"[%s] output is not an account document: %s", transport, stdout)
	return info.Status
}

// TestAgentAccountDefaultProviderAccounts proves that a tenant created after
// the server started has both default provider accounts awaiting their
// credential, and that the first-login rotate activates one without showing
// the credential.
func TestAgentAccountDefaultProviderAccounts(t *testing.T) {
	RunForAllTransports(t, "AgentAccountDefaultProviderAccounts", func(t *testing.T, runner *TestRunner) {
		// A fresh tenant, provisioned after startup: the case neither the
		// boot pass nor a barrier unseal reaches.
		runner.ActAsTenantAdmin(UniqueKey("acctdef"))

		for _, accountID := range []string{"default-claude", "default-codex"} {
			get := AccountGetCommand(accountID)
			stdout, stderr, err := runner.Run(get)
			if runner.IsSkipped(get) {
				return
			}
			require.NoError(t, err, "[%s] get %s failed: stdout=%s stderr=%s", runner.transport, accountID, stdout, stderr)
			assertNoCredentialLeak(t, runner.transport, get.Name, stdout)
			assert.Equal(t, "awaiting_credential", accountStatusFromJSON(t, runner.transport, stdout),
				"[%s] %s status in a new tenant", runner.transport, accountID)
		}

		rotate := AccountRotateCommand("default-claude", writeStaticAccountCredential(t, "SECRET-ACCESS-TOKEN"))
		stdout, stderr, err := runner.Run(rotate)
		require.NoError(t, err, "[%s] rotate failed: stdout=%s stderr=%s", runner.transport, stdout, stderr)
		assertNoCredentialLeak(t, runner.transport, rotate.Name, stdout)

		get := AccountGetCommand("default-claude")
		stdout, stderr, err = runner.Run(get)
		require.NoError(t, err, "[%s] get after rotate failed: stdout=%s stderr=%s", runner.transport, stdout, stderr)
		assertNoCredentialLeak(t, runner.transport, get.Name, stdout)
		assert.Equal(t, "active", accountStatusFromJSON(t, runner.transport, stdout),
			"[%s] default-claude status after its first credential", runner.transport)
	})
}

// TestAgentAccountDefaultProviderAccountSecretRef: a new tenant's default
// account takes its first credential by reference too. Pointing default-claude
// at a tenant secret with account update makes it active, and no output ever
// shows the secret.
func TestAgentAccountDefaultProviderAccountSecretRef(t *testing.T) {
	RunForAllTransports(t, "AgentAccountDefaultProviderAccountSecretRef", func(t *testing.T, runner *TestRunner) {
		runner.ActAsTenantAdmin(UniqueKey("acctref"))
		const (
			ref    = "agents/claude/default/oauth_token"
			marker = "SECRET-REF-TOKEN"
		)
		assertClean := func(name, stdout, stderr string) {
			t.Helper()
			assertNoCredentialLeak(t, runner.transport, name, stdout)
			assert.NotContains(t, stdout, marker, "[%s] %s stdout shows the secret", runner.transport, name)
			assert.NotContains(t, stderr, marker, "[%s] %s stderr shows the secret", runner.transport, name)
		}

		put := secretsStoreFileCommand(t, ref, marker)
		stdout, stderr, err := runner.Run(put)
		if runner.IsSkipped(put) {
			return
		}
		require.NoError(t, err, "[%s] secrets put failed: stdout=%s stderr=%s", runner.transport, stdout, stderr)
		assertClean(put.Name, stdout, stderr)

		update := AccountUpdateSecretRefCommand("default-claude", ref)
		stdout, stderr, err = runner.Run(update)
		if runner.IsSkipped(update) {
			return
		}
		require.NoError(t, err, "[%s] update failed: stdout=%s stderr=%s", runner.transport, stdout, stderr)
		assertClean(update.Name, stdout, stderr)

		get := AccountGetCommand("default-claude")
		stdout, stderr, err = runner.Run(get)
		require.NoError(t, err, "[%s] get after update failed: stdout=%s stderr=%s", runner.transport, stdout, stderr)
		assertClean(get.Name, stdout, stderr)
		assert.Equal(t, "active", accountStatusFromJSON(t, runner.transport, stdout),
			"[%s] default-claude status after its secret reference", runner.transport)
	})
}

// TestAgentAccountSetupFirstLogin proves that a new tenant's first login runs
// account setup, which asks for each default provider account's credential in
// ID order: an answer activates its account and an empty one leaves it
// awaiting, a second run asks only for the account still waiting, and no
// output shows the credential.
func TestAgentAccountSetupFirstLogin(t *testing.T) {
	RunForAllTransports(t, "AgentAccountSetupFirstLogin", func(t *testing.T, runner *TestRunner) {
		runner.ActAsTenantAdmin(UniqueKey("acctsetup"))

		setup := AccountSetupCommand("SECRET-ACCESS-TOKEN\n\n")
		stdout, stderr, err := runner.Run(setup)
		if runner.IsSkipped(setup) {
			return
		}
		require.NoError(t, err, "[%s] account setup failed: stdout=%s stderr=%s", runner.transport, stdout, stderr)
		assertNoCredentialLeak(t, runner.transport, "account setup", stdout)
		assertNoCredentialLeak(t, runner.transport, "account setup", stderr)
		configured, skipped := accountSetupResultFromJSON(t, runner.transport, stdout)
		assert.Equal(t, []string{"default-claude"}, configured, "[%s] configured accounts", runner.transport)
		assert.Equal(t, []string{"default-codex"}, skipped, "[%s] skipped accounts", runner.transport)
		assert.Contains(t, stderr, "Credential for default-codex", "[%s] setup prompt", runner.transport)

		for accountID, want := range map[string]string{
			"default-claude": "active",
			"default-codex":  "awaiting_credential",
		} {
			getStdout, getStderr, err := runner.Run(AccountGetCommand(accountID))
			require.NoError(t, err, "[%s] get %s failed: stdout=%s stderr=%s", runner.transport, accountID, getStdout, getStderr)
			assertNoCredentialLeak(t, runner.transport, "account get", getStdout)
			assertNoCredentialLeak(t, runner.transport, "account get", getStderr)
			assert.Equal(t, want, accountStatusFromJSON(t, runner.transport, getStdout),
				"[%s] %s status after account setup", runner.transport, accountID)
		}

		again := AccountSetupCommand("\n")
		stdout, stderr, err = runner.Run(again)
		require.NoError(t, err, "[%s] second account setup failed: stdout=%s stderr=%s", runner.transport, stdout, stderr)
		configured, skipped = accountSetupResultFromJSON(t, runner.transport, stdout)
		assert.Empty(t, configured, "[%s] second run configured accounts", runner.transport)
		assert.Equal(t, []string{"default-codex"}, skipped, "[%s] second run skipped accounts", runner.transport)
		assert.NotContains(t, stderr, "default-claude", "[%s] second run asked for an active account", runner.transport)
	})
}

// TestAgentAccountUsage checks the usage report verb separately: it is the one
// verb that depends on a wired CostTracker, so it is asserted to either
// succeed or fail with the explicit "usage tracker not configured" condition
// rather than an unmapped-transport error.
func TestAgentAccountUsage(t *testing.T) {
	RunForAllTransports(t, "AgentAccountUsage", func(t *testing.T, runner *TestRunner) {
		// Accounts are tenant data: act as the tenant admin, as a production
		// caller does, not as the system admin.
		runner.ActAsTenantAdmin(UniqueKey("acct"))
		credentialPath := writeAccountCredential(t, "SECRET-ACCESS-TOKEN")

		create := AccountCreateCommand(credentialPath)
		stdout, stderr, err := runner.Run(create)
		if runner.IsSkipped(create) {
			return
		}
		require.NoError(t, err, "[%s] create failed: stdout=%s stderr=%s", runner.transport, stdout, stderr)
		accountID := accountIDFromJSON(t, runner.transport, stdout)

		usage := CommandDef{
			Name:          "agent account usage",
			Args:          []string{"account", "usage", accountID, "--output", "json"},
			ExpectSuccess: true,
			Timeout:       20 * time.Second,
		}
		out, errOut, usageErr := runner.Run(usage)
		if usageErr != nil {
			// The only acceptable failure is an explicitly unconfigured usage
			// tracker; anything else means the verb is not reachable.
			combined := out + errOut
			assert.True(t,
				strings.Contains(combined, "usage tracker not configured"),
				"[%s] usage failed for an unexpected reason: %s", runner.transport, combined)
		} else {
			assertNoCredentialLeak(t, runner.transport, usage.Name, out)
		}

		_, _, _ = runner.Run(AccountDeleteCommand(accountID))
	})
}

// AccountAdmissionListCommand lists the tenant's orphaned turn admissions.
func AccountAdmissionListCommand() CommandDef {
	return CommandDef{
		Name:          "account admission list",
		Args:          []string{"account", "admission", "list", "--output", "json"},
		ExpectSuccess: true,
		Timeout:       20 * time.Second,
	}
}

// TestAgentAccountAdmissions proves the orphaned-admission commands reach the
// server on every transport: a tenant with no turns lists none, and clearing
// an admission no session holds is refused as not found.
func TestAgentAccountAdmissions(t *testing.T) {
	RunForAllTransports(t, "AgentAccountAdmissions", func(t *testing.T, runner *TestRunner) {
		runner.ActAsTenantAdmin(UniqueKey("acctadm"))

		list := AccountAdmissionListCommand()
		stdout, stderr, err := runner.Run(list)
		if runner.IsSkipped(list) {
			return
		}
		require.NoError(t, err, "[%s] admission list failed: stdout=%s stderr=%s", runner.transport, stdout, stderr)
		var listed struct {
			Admissions []json.RawMessage `json:"admissions"`
			Total      int               `json:"total"`
		}
		require.NoError(t, json.Unmarshal([]byte(stdout), &listed),
			"[%s] admission list output is not JSON: %s", runner.transport, stdout)
		assert.NotNil(t, listed.Admissions, "[%s] admission list has no admissions array: %s", runner.transport, stdout)
		assert.Empty(t, listed.Admissions, "[%s] a new tenant has orphaned admissions", runner.transport)
		assert.Zero(t, listed.Total, "[%s] a new tenant counts orphaned admissions", runner.transport)

		stdout, stderr, err = runner.Run(CommandDef{
			Name:          "account admission clear",
			Args:          []string{"account", "admission", "clear", "acct-does-not-exist", "sess-does-not-exist"},
			ExpectSuccess: false,
			Timeout:       20 * time.Second,
		})
		require.Error(t, err, "[%s] clearing an unknown admission succeeded: %s", runner.transport, stdout)
		assert.Contains(t, strings.ToLower(stdout+stderr), "not found",
			"[%s] clearing an unknown admission failed for another reason", runner.transport)
	})
}

// TestAgentAccountInvalidInput proves the CLI rejects bad input before it
// reaches the server, identically on every transport.
func TestAgentAccountInvalidInput(t *testing.T) {
	RunForAllTransports(t, "AgentAccountInvalidInput", func(t *testing.T, runner *TestRunner) {
		// Accounts are tenant data: act as the tenant admin, as a production
		// caller does, not as the system admin.
		runner.ActAsTenantAdmin(SharedTenantKey(t, "acct"))
		credentialPath := writeAccountCredential(t, "SECRET-ACCESS-TOKEN")

		cases := []CommandDef{
			{
				Name: "create with unknown provider",
				Args: []string{"account", "create", "--provider", "gemini",
					"--credential-file", credentialPath},
				ExpectSuccess: false,
				Timeout:       15 * time.Second,
			},
			{
				Name:          "create with no credential source",
				Args:          []string{"account", "create", "--provider", "claude"},
				ExpectSuccess: false,
				Timeout:       15 * time.Second,
			},
			{
				Name: "create with unknown refresh policy",
				Args: []string{"account", "create", "--provider", "claude",
					"--refresh-policy", "magic", "--credential-file", credentialPath},
				ExpectSuccess: false,
				Timeout:       15 * time.Second,
			},
			{
				Name:          "get an unknown account",
				Args:          []string{"account", "get", "acct-does-not-exist"},
				ExpectSuccess: false,
				Timeout:       15 * time.Second,
			},
		}
		for _, cmd := range cases {
			runner.RunAndAssert(cmd)
		}
	})
}
