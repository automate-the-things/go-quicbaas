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

// Package main: command-handler coverage for agent_account.go.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	stderrors "errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	accountSDK "github.com/jeremyhahn/go-quicbaas/sdk/go/client/account"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/page"
)

// =============================================================================
// Mock
// =============================================================================

// mockAccountClient implements accountSDK.Client for command-handler tests.
// Unset function fields return benign zero-value responses so each test only
// wires the call it exercises.
type mockAccountClient struct {
	createFn     func(ctx context.Context, req *accountSDK.CreateAccountRequest) (*accountSDK.AccountInfo, error)
	getFn        func(ctx context.Context, tenantID, accountID string) (*accountSDK.AccountInfo, error)
	listFn       func(ctx context.Context, req *accountSDK.ListAccountsRequest) (*accountSDK.ListAccountsResponse, error)
	updateFn     func(ctx context.Context, req *accountSDK.UpdateAccountRequest) (*accountSDK.AccountInfo, error)
	deleteFn     func(ctx context.Context, tenantID, accountID string) (*accountSDK.DeleteAccountResponse, error)
	rotateFn     func(ctx context.Context, req *accountSDK.RotateCredentialRequest) (*accountSDK.AccountAckResponse, error)
	revokeFn     func(ctx context.Context, req *accountSDK.RevokeAccountRequest) (*accountSDK.AccountInfo, error)
	setDefaultFn func(ctx context.Context, tenantID, accountID string) (*accountSDK.AccountAckResponse, error)
	usageFn      func(ctx context.Context, tenantID, accountID string) (*accountSDK.UsageReport, error)

	listAdmissionsFn func(ctx context.Context, req *accountSDK.ListOrphanedAdmissionsRequest) (*accountSDK.ListOrphanedAdmissionsResponse, error)
	clearAdmissionFn func(ctx context.Context, req *accountSDK.ClearOrphanedAdmissionRequest) (*accountSDK.OrphanedAdmission, error)
}

func (m *mockAccountClient) ListOrphanedAdmissions(ctx context.Context, req *accountSDK.ListOrphanedAdmissionsRequest) (*accountSDK.ListOrphanedAdmissionsResponse, error) {
	if m.listAdmissionsFn != nil {
		return m.listAdmissionsFn(ctx, req)
	}
	return &accountSDK.ListOrphanedAdmissionsResponse{}, nil
}

func (m *mockAccountClient) ClearOrphanedAdmission(ctx context.Context, req *accountSDK.ClearOrphanedAdmissionRequest) (*accountSDK.OrphanedAdmission, error) {
	if m.clearAdmissionFn != nil {
		return m.clearAdmissionFn(ctx, req)
	}
	return &accountSDK.OrphanedAdmission{TenantID: req.TenantID, AccountID: req.AccountID, SessionID: req.SessionID}, nil
}

func (m *mockAccountClient) Create(ctx context.Context, req *accountSDK.CreateAccountRequest) (*accountSDK.AccountInfo, error) {
	if m.createFn != nil {
		return m.createFn(ctx, req)
	}
	return &accountSDK.AccountInfo{ID: "acct_1", TenantID: req.TenantID, Provider: req.Provider}, nil
}

func (m *mockAccountClient) Get(ctx context.Context, tenantID, accountID string) (*accountSDK.AccountInfo, error) {
	if m.getFn != nil {
		return m.getFn(ctx, tenantID, accountID)
	}
	return &accountSDK.AccountInfo{ID: accountID, TenantID: tenantID}, nil
}

func (m *mockAccountClient) List(ctx context.Context, req *accountSDK.ListAccountsRequest) (*accountSDK.ListAccountsResponse, error) {
	if m.listFn != nil {
		return m.listFn(ctx, req)
	}
	return &accountSDK.ListAccountsResponse{}, nil
}

func (m *mockAccountClient) Update(ctx context.Context, req *accountSDK.UpdateAccountRequest) (*accountSDK.AccountInfo, error) {
	if m.updateFn != nil {
		return m.updateFn(ctx, req)
	}
	return &accountSDK.AccountInfo{ID: req.AccountID, TenantID: req.TenantID}, nil
}

func (m *mockAccountClient) Delete(ctx context.Context, tenantID, accountID string) (*accountSDK.DeleteAccountResponse, error) {
	if m.deleteFn != nil {
		return m.deleteFn(ctx, tenantID, accountID)
	}
	return &accountSDK.DeleteAccountResponse{AccountID: accountID, Deleted: true}, nil
}

func (m *mockAccountClient) RotateCredential(ctx context.Context, req *accountSDK.RotateCredentialRequest) (*accountSDK.AccountAckResponse, error) {
	if m.rotateFn != nil {
		return m.rotateFn(ctx, req)
	}
	return &accountSDK.AccountAckResponse{AccountID: req.AccountID}, nil
}

func (m *mockAccountClient) Revoke(ctx context.Context, req *accountSDK.RevokeAccountRequest) (*accountSDK.AccountInfo, error) {
	if m.revokeFn != nil {
		return m.revokeFn(ctx, req)
	}
	return &accountSDK.AccountInfo{ID: req.AccountID, TenantID: req.TenantID, Status: accountSDK.StatusRevoked}, nil
}

func (m *mockAccountClient) SetDefault(ctx context.Context, tenantID, accountID string) (*accountSDK.AccountAckResponse, error) {
	if m.setDefaultFn != nil {
		return m.setDefaultFn(ctx, tenantID, accountID)
	}
	return &accountSDK.AccountAckResponse{AccountID: accountID}, nil
}

func (m *mockAccountClient) Usage(ctx context.Context, tenantID, accountID string) (*accountSDK.UsageReport, error) {
	if m.usageFn != nil {
		return m.usageFn(ctx, tenantID, accountID)
	}
	return &accountSDK.UsageReport{}, nil
}

// Materialize satisfies the client interface. The CLI has no release verb —
// materializing a credential is what an enrolled fleet node daemon does on a worker
// host, not what an operator does at a terminal — so the double answers with an
// EMPTY envelope rather than a plausible-looking token: a CLI test that somehow
// reached this must not accidentally assert that a credential was printed.
func (m *mockAccountClient) Materialize(_ context.Context, req *accountSDK.MaterializeCredentialRequest) (*accountSDK.MaterializedCredential, error) {
	return &accountSDK.MaterializedCredential{
		AccountID:  req.AccountID,
		Credential: &accountSDK.ReleasedCredential{},
	}, nil
}

// ReserveSession is a daemon verb the CLI never calls; the double answers an
// unmetered account's empty reservation.
func (m *mockAccountClient) ReserveSession(context.Context, *accountSDK.ReserveSessionRequest) (*accountSDK.SessionReservation, error) {
	return &accountSDK.SessionReservation{}, nil
}

// ReleaseSession is a daemon verb the CLI never calls.
func (m *mockAccountClient) ReleaseSession(_ context.Context, req *accountSDK.ReleaseSessionRequest) (*accountSDK.SessionReservation, error) {
	return &accountSDK.SessionReservation{ReservationID: req.ReservationID}, nil
}

// =============================================================================
// Helpers
// =============================================================================

// withMockAccount installs an accountClientFactory returning the supplied mock
// and restores the previous factory, timeout, and flag state on cleanup.
func withMockAccount(t *testing.T, mc *mockAccountClient) {
	t.Helper()
	origFactory := accountClientFactory
	origTimeout := globalTimeout
	origTenant := globalTenantID
	origOutput := accountOutputFmt

	accountClientFactory = func() (accountSDK.Client, error) { return mc, nil }
	if globalTimeout == 0 {
		globalTimeout = 5 * time.Second
	}
	globalTenantID = "acme"
	accountOutputFmt = "table"

	t.Cleanup(func() {
		accountClientFactory = origFactory
		globalTimeout = origTimeout
		globalTenantID = origTenant
		accountOutputFmt = origOutput
		resetAccountFlags()
	})
}

// withFailingAccountFactory installs an accountClientFactory that always fails.
func withFailingAccountFactory(t *testing.T, err error) {
	t.Helper()
	orig := accountClientFactory
	accountClientFactory = func() (accountSDK.Client, error) { return nil, err }
	t.Cleanup(func() { accountClientFactory = orig })
}

// resetAccountFlags clears every package-level account flag.
func resetAccountFlags() {
	accountProvider = ""
	accountProject = ""
	accountDisplayName = ""
	accountDefault = false
	accountRefreshPolicy = ""
	accountClearProject = false
	accountCredentialFile = ""
	accountRevokeReason = ""
	accountCredentialSecretRef = ""
	accountCredentialSecretFile = ""
	accountMaxSessions = 0
	accountListPage = pageFlags{}
	accountAdmissionPage = pageFlags{}
}

// credentialFile writes a credential JSON document to a temp file and returns
// its path.
func credentialFile(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "credential.json")
	require.NoError(t, os.WriteFile(path, []byte(body), 0o600))
	return path
}

// stdinCommand returns a cobra command whose stdin yields body, so the '-'
// credential source can be exercised without touching the process's stdin.
func stdinCommand(body string) *cobra.Command {
	cmd := &cobra.Command{}
	cmd.SetIn(strings.NewReader(body))
	return cmd
}

const sampleCredentialJSON = `{"access_token":"SECRET-ACCESS-TOKEN","refresh_token":"SECRET-REFRESH-TOKEN"}`

// =============================================================================
// Vocabulary validation
// =============================================================================

func TestParseAccountProvider(t *testing.T) {
	for _, name := range []string{"claude", "codex", "opencode", "  CLAUDE  "} {
		provider, err := parseAccountProvider(name)
		require.NoError(t, err, name)
		assert.NotEmpty(t, provider)
	}
}

func TestParseAccountProvider_Invalid(t *testing.T) {
	_, err := parseAccountProvider("gemini")
	require.Error(t, err)
	var typed *InvalidAccountProviderError
	require.True(t, stderrors.As(err, &typed))
	assert.Contains(t, err.Error(), "claude")
}

func TestParseAccountRefreshPolicy(t *testing.T) {
	policy, err := parseAccountRefreshPolicy("")
	require.NoError(t, err)
	assert.Empty(t, policy, "an empty policy must stay unset so the server default applies")

	policy, err = parseAccountRefreshPolicy("OAuth2")
	require.NoError(t, err)
	assert.Equal(t, accountSDK.RefreshOAuth2, policy)
}

func TestParseAccountRefreshPolicy_Invalid(t *testing.T) {
	_, err := parseAccountRefreshPolicy("magic")
	require.Error(t, err)
	var typed *InvalidAccountRefreshPolicyError
	require.True(t, stderrors.As(err, &typed))
}

// =============================================================================
// Credential input
// =============================================================================

func TestReadAccountCredential_FromFile(t *testing.T) {
	t.Cleanup(resetAccountFlags)
	accountCredentialFile = credentialFile(t, sampleCredentialJSON)

	credential, err := readAccountCredential(&cobra.Command{}, "account.create")
	require.NoError(t, err)
	assert.Equal(t, "SECRET-ACCESS-TOKEN", credential.AccessToken)
	assert.Equal(t, "SECRET-REFRESH-TOKEN", credential.RefreshToken)
}

func TestReadAccountCredential_FromStdin(t *testing.T) {
	t.Cleanup(resetAccountFlags)
	accountCredentialFile = "-"

	credential, err := readAccountCredential(stdinCommand(sampleCredentialJSON), "account.create")
	require.NoError(t, err)
	assert.Equal(t, "SECRET-ACCESS-TOKEN", credential.AccessToken)
}

func TestReadAccountCredential_ErrorPaths(t *testing.T) {
	t.Cleanup(resetAccountFlags)

	t.Run("no source", func(t *testing.T) {
		accountCredentialFile = ""
		_, err := readAccountCredential(&cobra.Command{}, "account.create")
		require.Error(t, err)
		var typed *AccountCredentialSourceRequiredError
		assert.True(t, stderrors.As(err, &typed))
	})

	t.Run("missing file", func(t *testing.T) {
		accountCredentialFile = filepath.Join(t.TempDir(), "absent.json")
		_, err := readAccountCredential(&cobra.Command{}, "account.create")
		require.Error(t, err)
		var typed *AccountCredentialReadError
		assert.True(t, stderrors.As(err, &typed))
	})

	t.Run("empty stdin", func(t *testing.T) {
		accountCredentialFile = "-"
		_, err := readAccountCredential(stdinCommand(""), "account.create")
		require.Error(t, err)
		var typed *AccountCredentialSourceRequiredError
		assert.True(t, stderrors.As(err, &typed))
	})

	t.Run("malformed json", func(t *testing.T) {
		accountCredentialFile = credentialFile(t, "{not-json")
		_, err := readAccountCredential(&cobra.Command{}, "account.create")
		require.Error(t, err)
		var typed *AccountCredentialParseError
		assert.True(t, stderrors.As(err, &typed))
	})
}

// =============================================================================
// Command handlers — success
// =============================================================================

func TestRunAgentAccountCreate(t *testing.T) {
	var captured *accountSDK.CreateAccountRequest
	mc := &mockAccountClient{
		createFn: func(ctx context.Context, req *accountSDK.CreateAccountRequest) (*accountSDK.AccountInfo, error) {
			captured = req
			return &accountSDK.AccountInfo{ID: "acct_1", TenantID: req.TenantID, Provider: req.Provider}, nil
		},
	}
	withMockAccount(t, mc)

	accountProvider = "claude"
	accountDisplayName = "alice-work"
	accountRefreshPolicy = "oauth2"
	accountDefault = true
	accountCredentialFile = "-"

	require.NoError(t, runAccountCreate(stdinCommand(sampleCredentialJSON), nil))
	require.NotNil(t, captured)
	assert.Equal(t, "acme", captured.TenantID)
	assert.Equal(t, accountSDK.ProviderClaude, captured.Provider)
	assert.Equal(t, accountSDK.RefreshOAuth2, captured.RefreshPolicy)
	assert.True(t, captured.Default)
	require.NotNil(t, captured.Credential)
	assert.Equal(t, "SECRET-ACCESS-TOKEN", captured.Credential.AccessToken)
}

func TestRunAgentAccountListGetUpdate(t *testing.T) {
	var listReq *accountSDK.ListAccountsRequest
	var updateReq *accountSDK.UpdateAccountRequest
	mc := &mockAccountClient{
		listFn: func(ctx context.Context, req *accountSDK.ListAccountsRequest) (*accountSDK.ListAccountsResponse, error) {
			listReq = req
			return &accountSDK.ListAccountsResponse{
				Accounts: []*accountSDK.AccountInfo{{ID: "acct_1", Provider: accountSDK.ProviderClaude}},
				Total:    1,
			}, nil
		},
		updateFn: func(ctx context.Context, req *accountSDK.UpdateAccountRequest) (*accountSDK.AccountInfo, error) {
			updateReq = req
			return &accountSDK.AccountInfo{ID: req.AccountID}, nil
		},
	}
	withMockAccount(t, mc)

	accountProvider = "claude"
	accountProject = "proj_1"
	require.NoError(t, runAccountList(&cobra.Command{}, nil))
	require.NotNil(t, listReq)
	assert.Equal(t, accountSDK.ProviderClaude, listReq.Provider)
	assert.Equal(t, "proj_1", listReq.ProjectID)

	resetAccountFlags()
	require.NoError(t, runAccountGet(&cobra.Command{}, []string{"acct_1"}))

	accountClearProject = true
	accountDisplayName = "renamed"
	require.NoError(t, runAccountUpdate(&cobra.Command{}, []string{"acct_1"}))
	require.NotNil(t, updateReq)
	assert.True(t, updateReq.ClearProjectID)
	assert.Equal(t, "renamed", updateReq.DisplayName)
}

func TestRunAgentAccountLifecycleVerbs(t *testing.T) {
	var rotateReq *accountSDK.RotateCredentialRequest
	var revokeReq *accountSDK.RevokeAccountRequest
	mc := &mockAccountClient{
		rotateFn: func(ctx context.Context, req *accountSDK.RotateCredentialRequest) (*accountSDK.AccountAckResponse, error) {
			rotateReq = req
			return &accountSDK.AccountAckResponse{AccountID: req.AccountID}, nil
		},
		revokeFn: func(ctx context.Context, req *accountSDK.RevokeAccountRequest) (*accountSDK.AccountInfo, error) {
			revokeReq = req
			return &accountSDK.AccountInfo{ID: req.AccountID, Status: accountSDK.StatusRevoked}, nil
		},
		usageFn: func(ctx context.Context, tenantID, accountID string) (*accountSDK.UsageReport, error) {
			return &accountSDK.UsageReport{TotalTokens: 4242, ByAgent: map[string]int64{"a": 42}}, nil
		},
	}
	withMockAccount(t, mc)

	accountCredentialFile = "-"
	require.NoError(t, runAccountRotate(stdinCommand(sampleCredentialJSON), []string{"acct_1"}))
	require.NotNil(t, rotateReq)
	require.NotNil(t, rotateReq.Credential)
	assert.Equal(t, "SECRET-REFRESH-TOKEN", rotateReq.Credential.RefreshToken)

	resetAccountFlags()
	accountRevokeReason = "leaked"
	require.NoError(t, runAccountRevoke(&cobra.Command{}, []string{"acct_1"}))
	require.NotNil(t, revokeReq)
	assert.Equal(t, "leaked", revokeReq.Reason)

	require.NoError(t, runAccountSetDefault(&cobra.Command{}, []string{"acct_1"}))
	require.NoError(t, runAccountDelete(&cobra.Command{}, []string{"acct_1"}))
	require.NoError(t, runAccountUsage(&cobra.Command{}, []string{"acct_1"}))
}

// =============================================================================
// Command handlers — error paths
// =============================================================================

func TestRunAgentAccountCommands_FactoryFailure(t *testing.T) {
	withMockAccount(t, &mockAccountClient{})
	withFailingAccountFactory(t, stderrors.New("no transport"))

	accountProvider = "claude"
	accountCredentialFile = "-"
	assert.Error(t, runAccountCreate(stdinCommand(sampleCredentialJSON), nil))

	resetAccountFlags()
	assert.Error(t, runAccountList(&cobra.Command{}, nil))
	assert.Error(t, runAccountGet(&cobra.Command{}, []string{"acct_1"}))
	assert.Error(t, runAccountUpdate(&cobra.Command{}, []string{"acct_1"}))
	assert.Error(t, runAccountDelete(&cobra.Command{}, []string{"acct_1"}))
	assert.Error(t, runAccountRevoke(&cobra.Command{}, []string{"acct_1"}))
	assert.Error(t, runAccountSetDefault(&cobra.Command{}, []string{"acct_1"}))
	assert.Error(t, runAccountUsage(&cobra.Command{}, []string{"acct_1"}))

	accountCredentialFile = "-"
	assert.Error(t, runAccountRotate(stdinCommand(sampleCredentialJSON), []string{"acct_1"}))
}

func TestRunAgentAccountCommands_ServiceErrors(t *testing.T) {
	boom := stderrors.New("boom")
	mc := &mockAccountClient{
		createFn: func(ctx context.Context, req *accountSDK.CreateAccountRequest) (*accountSDK.AccountInfo, error) {
			return nil, boom
		},
		listFn: func(ctx context.Context, req *accountSDK.ListAccountsRequest) (*accountSDK.ListAccountsResponse, error) {
			return nil, boom
		},
		getFn: func(ctx context.Context, tenantID, accountID string) (*accountSDK.AccountInfo, error) {
			return nil, boom
		},
		updateFn: func(ctx context.Context, req *accountSDK.UpdateAccountRequest) (*accountSDK.AccountInfo, error) {
			return nil, boom
		},
		deleteFn: func(ctx context.Context, tenantID, accountID string) (*accountSDK.DeleteAccountResponse, error) {
			return nil, boom
		},
		rotateFn: func(ctx context.Context, req *accountSDK.RotateCredentialRequest) (*accountSDK.AccountAckResponse, error) {
			return nil, boom
		},
		revokeFn: func(ctx context.Context, req *accountSDK.RevokeAccountRequest) (*accountSDK.AccountInfo, error) {
			return nil, boom
		},
		setDefaultFn: func(ctx context.Context, tenantID, accountID string) (*accountSDK.AccountAckResponse, error) {
			return nil, boom
		},
		usageFn: func(ctx context.Context, tenantID, accountID string) (*accountSDK.UsageReport, error) {
			return nil, boom
		},
	}
	withMockAccount(t, mc)

	accountProvider = "claude"
	accountCredentialFile = "-"
	assert.Error(t, runAccountCreate(stdinCommand(sampleCredentialJSON), nil))

	resetAccountFlags()
	assert.Error(t, runAccountList(&cobra.Command{}, nil))
	assert.Error(t, runAccountGet(&cobra.Command{}, []string{"acct_1"}))
	assert.Error(t, runAccountUpdate(&cobra.Command{}, []string{"acct_1"}))
	assert.Error(t, runAccountDelete(&cobra.Command{}, []string{"acct_1"}))
	assert.Error(t, runAccountRevoke(&cobra.Command{}, []string{"acct_1"}))
	assert.Error(t, runAccountSetDefault(&cobra.Command{}, []string{"acct_1"}))
	assert.Error(t, runAccountUsage(&cobra.Command{}, []string{"acct_1"}))
}

func TestAccountAdmission_List(t *testing.T) {
	var got *accountSDK.ListOrphanedAdmissionsRequest
	mc := &mockAccountClient{
		listAdmissionsFn: func(ctx context.Context, req *accountSDK.ListOrphanedAdmissionsRequest) (*accountSDK.ListOrphanedAdmissionsResponse, error) {
			got = req
			return &accountSDK.ListOrphanedAdmissionsResponse{
				Admissions: []*accountSDK.OrphanedAdmission{{
					TenantID: "acme", AccountID: "acct_1", SessionID: "sess_1", Node: "node-a", TurnID: "turn_1",
					AdmittedAt: time.Unix(1_700_000_000, 0).UTC(), ExpiresAt: time.Unix(1_700_000_600, 0).UTC(),
				}},
				Envelope: page.Envelope{Total: 3, Limit: 1, Offset: 1, NextOffset: 2},
			}, nil
		},
	}
	withMockAccount(t, mc)
	run := func(args ...string) string {
		t.Helper()
		var out bytes.Buffer
		cmd := newAccountAdmissionCommand()
		cmd.SetOut(&out)
		cmd.SetArgs(append([]string{"list"}, args...))
		require.NoError(t, cmd.Execute())
		return out.String()
	}

	assert.Nil(t, newAccountAdmissionListCommand().Flags().Lookup("account"), "the list takes no account filter")
	table := run("--limit", "1", "--offset", "1", "--sort", "expires_at:desc", "--search", "node-a")
	require.NotNil(t, got)
	assert.Equal(t, &accountSDK.ListOrphanedAdmissionsRequest{
		TenantID: "acme",
		Params:   page.Params{Limit: 1, Offset: 1, Sort: "expires_at:desc", Query: "node-a"},
	}, got)
	lines := strings.Split(table, "\n")
	assert.Equal(t, []string{"ACCOUNT", "SESSION", "NODE", "TURN", "ADMITTED", "EXPIRES"}, strings.Fields(lines[0]))
	assert.Equal(t, []string{"acct_1", "sess_1", "node-a", "turn_1", "2023-11-14T22:13:20Z", "2023-11-14T22:23:20Z"}, strings.Fields(lines[1]))
	assert.Contains(t, table, "of 3", "the page footer is missing")

	accountOutputFmt = "json"
	var decoded accountSDK.ListOrphanedAdmissionsResponse
	require.NoError(t, json.Unmarshal([]byte(run()), &decoded))
	require.Len(t, decoded.Admissions, 1)
	assert.Equal(t, "sess_1", decoded.Admissions[0].SessionID)
	assert.Equal(t, 3, decoded.Total)
}

func TestAccountAdmission_ListEmpty(t *testing.T) {
	withMockAccount(t, &mockAccountClient{})
	var out bytes.Buffer
	cmd := &cobra.Command{}
	cmd.SetOut(&out)
	require.NoError(t, runAccountAdmissionList(cmd, nil))
	assert.Contains(t, out.String(), "No orphaned admissions found")

	out.Reset()
	accountOutputFmt = "json"
	require.NoError(t, runAccountAdmissionList(cmd, nil))
	assert.Contains(t, out.String(), `"admissions": []`)
}

func TestAccountAdmission_Clear(t *testing.T) {
	var got *accountSDK.ClearOrphanedAdmissionRequest
	mc := &mockAccountClient{
		clearAdmissionFn: func(ctx context.Context, req *accountSDK.ClearOrphanedAdmissionRequest) (*accountSDK.OrphanedAdmission, error) {
			got = req
			return &accountSDK.OrphanedAdmission{AccountID: req.AccountID, SessionID: req.SessionID, Node: "node-a"}, nil
		},
	}
	withMockAccount(t, mc)
	run := func(args ...string) (string, error) {
		var out bytes.Buffer
		cmd := newAccountAdmissionCommand()
		cmd.SilenceUsage, cmd.SilenceErrors = true, true
		cmd.SetOut(&out)
		cmd.SetArgs(append([]string{"clear"}, args...))
		err := cmd.Execute()
		return out.String(), err
	}

	text, err := run("acct_1", "sess_1")
	require.NoError(t, err)
	assert.Equal(t, "Admission of session sess_1 on account acct_1 cleared\n", text)
	assert.Equal(t, &accountSDK.ClearOrphanedAdmissionRequest{TenantID: "acme", AccountID: "acct_1", SessionID: "sess_1"}, got)

	accountOutputFmt = "json"
	text, err = run("acct_1", "sess_1")
	require.NoError(t, err)
	var decoded struct {
		Admission *accountSDK.OrphanedAdmission `json:"admission"`
	}
	require.NoError(t, json.Unmarshal([]byte(text), &decoded))
	require.NotNil(t, decoded.Admission)
	assert.Equal(t, "node-a", decoded.Admission.Node)

	got = nil
	_, err = run("acct_1")
	assert.Error(t, err, "a clear must name the session")
	assert.Nil(t, got)

	mc.clearAdmissionFn = func(context.Context, *accountSDK.ClearOrphanedAdmissionRequest) (*accountSDK.OrphanedAdmission, error) {
		return nil, stderrors.New("the holder of the admission is live")
	}
	text, err = run("acct_1", "sess_1")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "the holder of the admission is live")
	assert.Empty(t, text, "a refused clear must not report success")
}

func TestAccountAdmission_ListRefused(t *testing.T) {
	withMockAccount(t, &mockAccountClient{
		listAdmissionsFn: func(context.Context, *accountSDK.ListOrphanedAdmissionsRequest) (*accountSDK.ListOrphanedAdmissionsResponse, error) {
			return nil, stderrors.New("permission denied")
		},
	})
	assert.ErrorContains(t, runAccountAdmissionList(&cobra.Command{}, nil), "permission denied")

	withFailingAccountFactory(t, stderrors.New("no transport"))
	assert.Error(t, runAccountAdmissionList(&cobra.Command{}, nil))
	assert.Error(t, runAccountAdmissionClear(&cobra.Command{}, []string{"acct_1", "sess_1"}))
}

// An unknown --output is refused before the client is made, so a clear never
// deletes an admission and then fails to print it.
func TestAccountAdmission_UnknownOutputIsRefusedFirst(t *testing.T) {
	cleared, listed, made := false, false, 0
	withMockAccount(t, &mockAccountClient{
		clearAdmissionFn: func(context.Context, *accountSDK.ClearOrphanedAdmissionRequest) (*accountSDK.OrphanedAdmission, error) {
			cleared = true
			return &accountSDK.OrphanedAdmission{AccountID: "acct_1", SessionID: "sess_1"}, nil
		},
		listAdmissionsFn: func(context.Context, *accountSDK.ListOrphanedAdmissionsRequest) (*accountSDK.ListOrphanedAdmissionsResponse, error) {
			listed = true
			return &accountSDK.ListOrphanedAdmissionsResponse{}, nil
		},
	})
	mocked := accountClientFactory
	accountClientFactory = func() (accountSDK.Client, error) {
		made++
		return mocked()
	}
	accountOutputFmt = "xml"

	assert.Error(t, runAccountAdmissionClear(&cobra.Command{}, []string{"acct_1", "sess_1"}))
	assert.Error(t, runAccountAdmissionList(&cobra.Command{}, nil))
	assert.False(t, cleared, "the clear reached the client with an unknown output format")
	assert.False(t, listed, "the list reached the client with an unknown output format")
	assert.Zero(t, made, "a client was made for an unknown output format")
}

func TestRunAgentAccountCreate_InvalidInput(t *testing.T) {
	withMockAccount(t, &mockAccountClient{
		createFn: func(ctx context.Context, req *accountSDK.CreateAccountRequest) (*accountSDK.AccountInfo, error) {
			t.Fatal("client must not be called for invalid input")
			return nil, nil
		},
	})

	accountProvider = "gemini"
	accountCredentialFile = "-"
	assert.Error(t, runAccountCreate(stdinCommand(sampleCredentialJSON), nil), "unknown provider must fail")

	accountProvider = "claude"
	accountRefreshPolicy = "magic"
	assert.Error(t, runAccountCreate(stdinCommand(sampleCredentialJSON), nil), "unknown refresh policy must fail")

	accountRefreshPolicy = ""
	accountCredentialFile = ""
	assert.Error(t, runAccountCreate(&cobra.Command{}, nil), "missing credential source must fail")
}

func TestRunAgentAccountList_InvalidProvider(t *testing.T) {
	withMockAccount(t, &mockAccountClient{
		listFn: func(ctx context.Context, req *accountSDK.ListAccountsRequest) (*accountSDK.ListAccountsResponse, error) {
			t.Fatal("client must not be called for an invalid provider filter")
			return nil, nil
		},
	})
	accountProvider = "gemini"
	assert.Error(t, runAccountList(&cobra.Command{}, nil))
}

// =============================================================================
// Formatting
// =============================================================================

func TestFormatAccountDetail_AllFormats(t *testing.T) {
	info := &accountSDK.AccountInfo{
		ID:            "acct_1",
		TenantID:      "acme",
		ProjectID:     "proj_1",
		Provider:      accountSDK.ProviderClaude,
		DisplayName:   "alice-work",
		Default:       true,
		Status:        accountSDK.StatusActive,
		RefreshPolicy: accountSDK.RefreshOAuth2,
		CreatedAt:     time.Now().UTC(),
		UpdatedAt:     time.Now().UTC(),
		LastError:     "previous refresh failed",
	}
	for _, format := range []string{"table", "json", "yaml"} {
		var buf bytes.Buffer
		require.NoError(t, formatAccountDetail(info, format, &buf), format)
		assert.Contains(t, buf.String(), "acct_1", format)
	}
}

func TestFormatAccountDetail_InvalidFormat(t *testing.T) {
	var buf bytes.Buffer
	assert.Error(t, formatAccountDetail(&accountSDK.AccountInfo{ID: "a"}, "toml", &buf))
}

func TestFormatAccountList_EmptyAndPopulated(t *testing.T) {
	var empty bytes.Buffer
	require.NoError(t, formatAccountList(&accountSDK.ListAccountsResponse{}, "table", &empty))
	assert.Contains(t, empty.String(), "No accounts found")

	resp := &accountSDK.ListAccountsResponse{
		Accounts: []*accountSDK.AccountInfo{
			{ID: "acct_1", Provider: accountSDK.ProviderClaude, DisplayName: "alice", Status: accountSDK.StatusActive},
			nil, // a nil entry must not panic the renderer
		},
		Total: 1,
	}
	for _, format := range []string{"table", "json", "yaml"} {
		var buf bytes.Buffer
		require.NoError(t, formatAccountList(resp, format, &buf), format)
		assert.Contains(t, buf.String(), "acct_1", format)
	}
}

func TestFormatAccountUsage_AllFormats(t *testing.T) {
	report := &accountSDK.UsageReport{TotalTokens: 4242, BudgetLimit: 10000, PercentUsed: 42.42,
		ByAgent: map[string]int64{"b": 2, "a": 1}}
	for _, format := range []string{"table", "json", "yaml"} {
		var buf bytes.Buffer
		require.NoError(t, formatAccountUsage("acct_1", report, format, &buf), format)
		assert.Contains(t, buf.String(), "4242", format)
	}

	// A nil report renders zeros rather than panicking.
	var buf bytes.Buffer
	require.NoError(t, formatAccountUsage("acct_1", nil, "table", &buf))
	assert.Contains(t, buf.String(), "acct_1")
}

func TestFormatAccountAck_AllFormats(t *testing.T) {
	payload := map[string]interface{}{"account_id": "acct_1", "deleted": true}
	var table bytes.Buffer
	require.NoError(t, formatAccountAck(payload, "Account acct_1 deleted\n", "table", &table))
	assert.Contains(t, table.String(), "deleted")

	for _, format := range []string{"json", "yaml"} {
		var buf bytes.Buffer
		require.NoError(t, formatAccountAck(payload, "", format, &buf), format)
		assert.Contains(t, buf.String(), "acct_1", format)
	}

	var bad bytes.Buffer
	assert.Error(t, formatAccountAck(payload, "", "toml", &bad))
}

// =============================================================================
// Command tree + credential-leak guard
// =============================================================================

// TestAgentAccountCommandTree pins that every verb is mounted under
// `quicbaas account`, so a missing AddCommand is a build-breaking test
// failure rather than a silently absent subcommand.
func TestAgentAccountCommandTree(t *testing.T) {
	cmd := newAccountCommand()
	got := make(map[string]bool)
	for _, sub := range cmd.Commands() {
		got[sub.Name()] = true
	}
	for _, want := range []string{"create", "list", "get", "update", "delete", "rotate", "revoke", "set-default", "usage", "setup", "admission"} {
		assert.True(t, got[want], "missing subcommand %q", want)
	}
}

// TestAccountCommandIsMountedAtTheRoot proves the group is reachable as
// `quicbaas account`, and that the fleet group no longer carries it.
func TestAccountCommandIsMountedAtTheRoot(t *testing.T) {
	mounted := false
	for _, sub := range rootCmd.Commands() {
		if sub.Name() == "account" {
			mounted = true
		}
	}
	assert.True(t, mounted, "`account` is not mounted at the root command")

	for _, sub := range newFleetCommand().Commands() {
		assert.NotEqual(t, "account", sub.Name(), "`account` must not be mounted under `fleet`")
	}
}

// TestAgentAccountOutputCarriesNoCredential is the CLI-side leak guard: the
// client is handed a fully populated inbound credential, and no rendered
// output may contain any of it.
func TestAgentAccountOutputCarriesNoCredential(t *testing.T) {
	mc := &mockAccountClient{
		createFn: func(ctx context.Context, req *accountSDK.CreateAccountRequest) (*accountSDK.AccountInfo, error) {
			require.NotNil(t, req.Credential, "test setup: credential did not reach the client")
			require.Equal(t, "SECRET-ACCESS-TOKEN", req.Credential.AccessToken)
			return &accountSDK.AccountInfo{ID: "acct_1", TenantID: req.TenantID, Provider: req.Provider}, nil
		},
	}
	withMockAccount(t, mc)

	for _, format := range []string{"table", "json", "yaml"} {
		info, err := mc.Create(context.Background(), &accountSDK.CreateAccountRequest{
			TenantID: "acme",
			Provider: accountSDK.ProviderClaude,
			Credential: &accountSDK.Credential{
				AccessToken:  "SECRET-ACCESS-TOKEN",
				RefreshToken: "SECRET-REFRESH-TOKEN",
				Env:          map[string]string{"CLAUDE_CODE_OAUTH_TOKEN": "SECRET-ENV-VALUE"},
			},
		})
		require.NoError(t, err)

		var buf bytes.Buffer
		require.NoError(t, formatAccountDetail(info, format, &buf))
		rendered := buf.String()
		for _, marker := range []string{"SECRET-ACCESS-TOKEN", "SECRET-REFRESH-TOKEN", "SECRET-ENV-VALUE", "access_token"} {
			assert.NotContains(t, rendered, marker, "format %s leaked %s", format, marker)
		}
	}
}
