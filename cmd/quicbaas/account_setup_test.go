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

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	accountSDK "github.com/jeremyhahn/go-quicbaas/sdk/go/client/account"
)

// runSetup runs account setup against mc with stdin as the answers and
// format as the output format.
func runSetup(t *testing.T, mc *mockAccountClient, stdin, format string) (stdout, stderr string, err error) {
	t.Helper()
	withMockAccount(t, mc)
	accountOutputFmt = format

	var out, errOut bytes.Buffer
	cmd := newAccountSetupCommand()
	cmd.SetIn(strings.NewReader(stdin))
	cmd.SetOut(&out)
	cmd.SetErr(&errOut)
	err = runAccountSetup(cmd, nil)
	return out.String(), errOut.String(), err
}

// listOf returns a listFn that answers with accounts.
func listOf(accounts ...*accountSDK.AccountInfo) func(context.Context, *accountSDK.ListAccountsRequest) (*accountSDK.ListAccountsResponse, error) {
	return func(context.Context, *accountSDK.ListAccountsRequest) (*accountSDK.ListAccountsResponse, error) {
		return &accountSDK.ListAccountsResponse{Accounts: accounts}, nil
	}
}

// awaitingDefaults are the two default accounts a new tenant gets.
func awaitingDefaults() []*accountSDK.AccountInfo {
	return []*accountSDK.AccountInfo{
		{ID: "default-claude", Provider: accountSDK.Provider("claude"), Status: accountSDK.StatusAwaitingCredential},
		{ID: "default-codex", Provider: accountSDK.Provider("codex"), Status: accountSDK.StatusAwaitingCredential},
	}
}

// decodeSetup decodes the JSON output of account setup.
func decodeSetup(t *testing.T, stdout string) (configured, skipped []string) {
	t.Helper()
	var result struct {
		Configured []string `json:"configured"`
		Skipped    []string `json:"skipped"`
	}
	require.NoError(t, json.Unmarshal([]byte(stdout), &result), stdout)
	return result.Configured, result.Skipped
}

func TestAccountSetup_SetsEachAwaitingAccountInIDOrder(t *testing.T) {
	var rotated []*accountSDK.RotateCredentialRequest
	mc := &mockAccountClient{
		listFn: listOf(
			&accountSDK.AccountInfo{ID: "default-codex", Provider: accountSDK.Provider("codex"), Status: accountSDK.StatusAwaitingCredential},
			&accountSDK.AccountInfo{ID: "acct_live", Provider: accountSDK.Provider("claude"), Status: accountSDK.Status("active")},
			&accountSDK.AccountInfo{ID: "default-claude", Provider: accountSDK.Provider("claude"), Status: accountSDK.StatusAwaitingCredential},
		),
		rotateFn: func(_ context.Context, req *accountSDK.RotateCredentialRequest) (*accountSDK.AccountAckResponse, error) {
			rotated = append(rotated, req)
			return &accountSDK.AccountAckResponse{AccountID: req.AccountID}, nil
		},
	}

	stdin := "SECRET-TOKEN-A\n{\"access_token\":\"SECRET-TOKEN-B\",\"access_token_env_key\":\"CODEX_API_KEY\"}\n"
	stdout, stderr, err := runSetup(t, mc, stdin, "json")
	require.NoError(t, err)

	require.Len(t, rotated, 2)
	assert.Equal(t, "default-claude", rotated[0].AccountID)
	assert.Equal(t, "acme", rotated[0].TenantID)
	require.NotNil(t, rotated[0].Credential)
	assert.Equal(t, "SECRET-TOKEN-A", rotated[0].Credential.AccessToken)
	assert.Equal(t, "default-codex", rotated[1].AccountID)
	require.NotNil(t, rotated[1].Credential)
	assert.Equal(t, "SECRET-TOKEN-B", rotated[1].Credential.AccessToken)
	assert.Equal(t, "CODEX_API_KEY", rotated[1].Credential.AccessTokenEnvKey)

	configured, skipped := decodeSetup(t, stdout)
	assert.Equal(t, []string{"default-claude", "default-codex"}, configured)
	assert.Empty(t, skipped)
	assert.Contains(t, stderr, "Credential for default-claude (claude)")
	assert.NotContains(t, stdout, "SECRET-TOKEN")
	assert.NotContains(t, stderr, "SECRET-TOKEN")
}

func TestAccountSetup_EmptyAnswerSkips(t *testing.T) {
	calls := 0
	mc := &mockAccountClient{
		listFn: listOf(awaitingDefaults()...),
		rotateFn: func(_ context.Context, req *accountSDK.RotateCredentialRequest) (*accountSDK.AccountAckResponse, error) {
			calls++
			return &accountSDK.AccountAckResponse{AccountID: req.AccountID}, nil
		},
	}

	stdout, _, err := runSetup(t, mc, "\n", "json")
	require.NoError(t, err)
	assert.Zero(t, calls)

	configured, skipped := decodeSetup(t, stdout)
	assert.Empty(t, configured)
	assert.Equal(t, []string{"default-claude", "default-codex"}, skipped)
}

func TestAccountSetup_NothingAwaitsSaysSo(t *testing.T) {
	calls := 0
	mc := &mockAccountClient{
		listFn: listOf(&accountSDK.AccountInfo{ID: "acct_live", Provider: accountSDK.Provider("claude"), Status: accountSDK.Status("active")}),
		rotateFn: func(_ context.Context, req *accountSDK.RotateCredentialRequest) (*accountSDK.AccountAckResponse, error) {
			calls++
			return &accountSDK.AccountAckResponse{AccountID: req.AccountID}, nil
		},
	}

	stdout, stderr, err := runSetup(t, mc, "", "table")
	require.NoError(t, err)
	assert.Equal(t, "No provider account awaits a credential\n", stdout)
	assert.Empty(t, stderr)
	assert.Zero(t, calls)
}

func TestAccountSetup_BadJSONAnswerIsRefused(t *testing.T) {
	calls := 0
	mc := &mockAccountClient{
		listFn: listOf(awaitingDefaults()[0]),
		rotateFn: func(_ context.Context, req *accountSDK.RotateCredentialRequest) (*accountSDK.AccountAckResponse, error) {
			calls++
			return &accountSDK.AccountAckResponse{AccountID: req.AccountID}, nil
		},
	}

	_, _, err := runSetup(t, mc, "{not json\n", "json")
	require.Error(t, err)
	assert.Zero(t, calls)
}

func TestAccountSetup_RotateErrorStops(t *testing.T) {
	calls := 0
	mc := &mockAccountClient{
		listFn: listOf(awaitingDefaults()...),
		rotateFn: func(context.Context, *accountSDK.RotateCredentialRequest) (*accountSDK.AccountAckResponse, error) {
			calls++
			return nil, errors.New("rotate refused")
		},
	}

	_, _, err := runSetup(t, mc, "SECRET-TOKEN-A\nSECRET-TOKEN-B\n", "json")
	require.Error(t, err)
	assert.Equal(t, 1, calls)
}

// withLoginAccounts makes the login hint list mc's accounts, recording the
// tenant and bearer it was given.
func withLoginAccounts(t *testing.T, mc *mockAccountClient, gotTenant, gotBearer *string) {
	t.Helper()
	orig := loginAwaitingAccounts
	loginAwaitingAccounts = func(ctx context.Context, tenantID, bearer string) ([]*accountSDK.AccountInfo, error) {
		*gotTenant, *gotBearer = tenantID, bearer
		return listAwaitingCredentialAccounts(ctx, mc, tenantID)
	}
	t.Cleanup(func() { loginAwaitingAccounts = orig })
}

func TestLoginAccountSetupHint_NamesAwaitingAccountsAndTheCommand(t *testing.T) {
	var tenant, bearer string
	var listedTenant string
	mc := &mockAccountClient{listFn: func(_ context.Context, req *accountSDK.ListAccountsRequest) (*accountSDK.ListAccountsResponse, error) {
		listedTenant = req.TenantID
		return &accountSDK.ListAccountsResponse{Accounts: append(awaitingDefaults(),
			&accountSDK.AccountInfo{ID: "acct_live", Provider: accountSDK.Provider("claude"), Status: accountSDK.Status("active")})}, nil
	}}
	withLoginAccounts(t, mc, &tenant, &bearer)

	var out bytes.Buffer
	writeLoginAccountSetupHint(&out, "acme", "tok-1")
	assert.Equal(t, "acme", tenant)
	assert.Equal(t, "tok-1", bearer)
	assert.Equal(t, "acme", listedTenant)
	assert.Equal(t, "Provider accounts awaiting their first credential: default-claude, default-codex\n"+
		"Set them with: quicbaas --tenant acme account setup\n", out.String())
}

func TestLoginAccountSetupHint_SilentWhenNothingAwaits(t *testing.T) {
	var tenant, bearer string
	mc := &mockAccountClient{listFn: listOf(&accountSDK.AccountInfo{ID: "acct_live", Status: accountSDK.Status("active")})}
	withLoginAccounts(t, mc, &tenant, &bearer)

	var out bytes.Buffer
	writeLoginAccountSetupHint(&out, "acme", "tok-1")
	assert.Empty(t, out.String())
}

func TestLoginAccountSetupHint_SilentWhenListingFails(t *testing.T) {
	var tenant, bearer string
	mc := &mockAccountClient{listFn: func(context.Context, *accountSDK.ListAccountsRequest) (*accountSDK.ListAccountsResponse, error) {
		return nil, errors.New("forbidden")
	}}
	withLoginAccounts(t, mc, &tenant, &bearer)

	var out bytes.Buffer
	writeLoginAccountSetupHint(&out, "acme", "tok-1")
	assert.Empty(t, out.String())
}

func TestLoginAccountSetupHint_NoTenantNoCall(t *testing.T) {
	var tenant, bearer string
	called := false
	mc := &mockAccountClient{listFn: func(context.Context, *accountSDK.ListAccountsRequest) (*accountSDK.ListAccountsResponse, error) {
		called = true
		return &accountSDK.ListAccountsResponse{Accounts: awaitingDefaults()}, nil
	}}
	withLoginAccounts(t, mc, &tenant, &bearer)

	var out bytes.Buffer
	writeLoginAccountSetupHint(&out, "", "tok-1")
	assert.Empty(t, out.String())
	assert.False(t, called)
}
