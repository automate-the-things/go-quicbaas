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
	"context"
	"encoding/json"
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/cli"
	"github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/iam"
)

// setupWebAuthn installs the IAM mock and a logger, keeps every flag the
// WebAuthn verbs read to be restored, and sets a tenant and a user.
func setupWebAuthn(t *testing.T) *testMockIAMClient {
	t.Helper()
	// The delete command binds its flags to their defaults when it is built,
	// so it is built before the flags are set.
	webauthnDeleteCmd = newWebAuthnDeleteCommand()
	mock, cleanup := setupIAMMock(t)
	t.Cleanup(cleanup)
	t.Cleanup(testInitLogger(t))
	origTenant, origUser, origCredential := globalTenantID, webauthnUserID, webauthnCredentialID
	origAll, origForce, origFormat := webauthnAll, iamForce, iamOutputFormat
	t.Cleanup(func() {
		globalTenantID, webauthnUserID, webauthnCredentialID = origTenant, origUser, origCredential
		webauthnAll, iamForce, iamOutputFormat = origAll, origForce, origFormat
	})
	globalTenantID = "tenant_webauthn"
	webauthnUserID = "user_1"
	webauthnCredentialID = ""
	webauthnAll = false
	iamForce = true
	iamOutputFormat = "table"
	return mock
}

// failingIAMFactory makes the client factory fail.
func failingIAMFactory() (iam.Client, error) {
	return nil, errors.New(errors.ErrUnavailable, "test", "connection failed")
}

// runCaptured runs fn with stdout captured and returns its output and error.
func runCaptured(fn func() error) (string, error) {
	var err error
	out := captureStdoutOutput(func() { err = fn() })
	return out, err
}

func listWebAuthn() error { return runWebAuthnListCommand(newWebAuthnListCommand(), nil) }

// webauthnDeleteCmd is the delete command setupWebAuthn built.
var webauthnDeleteCmd = newWebAuthnDeleteCommand()

func deleteWebAuthn() error { return runWebAuthnDeleteCommand(webauthnDeleteCmd, nil) }

func TestWebAuthnList_RequiresTenantAndUser(t *testing.T) {
	setupWebAuthn(t)
	globalTenantID = ""
	err := listWebAuthn()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "--tenant flag is required")

	globalTenantID = "tenant_webauthn"
	webauthnUserID = ""
	err = listWebAuthn()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "--user flag is required")
}

func TestWebAuthnList_FactoryError(t *testing.T) {
	setupWebAuthn(t)
	iamClientFactory = failingIAMFactory
	err := listWebAuthn()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "connection failed")
}

func TestWebAuthnList_ClientError(t *testing.T) {
	mock := setupWebAuthn(t)
	mock.ListWebAuthnCredentialsFunc = func(context.Context, string, string) ([]*cli.WebAuthnCredential, error) {
		return nil, errors.New(errors.ErrForbidden, "test", "list refused")
	}
	err := listWebAuthn()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "list refused")
}

func TestWebAuthnList_BadOutputFormat(t *testing.T) {
	setupWebAuthn(t)
	iamOutputFormat = "no-such-format"
	out, err := runCaptured(listWebAuthn)
	require.Error(t, err)
	assert.Empty(t, out)
}

func TestWebAuthnList_JSON(t *testing.T) {
	mock := setupWebAuthn(t)
	var gotTenant, gotUser string
	mock.ListWebAuthnCredentialsFunc = func(_ context.Context, tenantID, userID string) ([]*cli.WebAuthnCredential, error) {
		gotTenant, gotUser = tenantID, userID
		return []*cli.WebAuthnCredential{{ID: "cred-1", SignCount: 3}}, nil
	}
	iamOutputFormat = "json"

	out, err := runCaptured(listWebAuthn)
	require.NoError(t, err)
	assert.Equal(t, "tenant_webauthn", gotTenant)
	assert.Equal(t, "user_1", gotUser)
	var got []cli.WebAuthnCredential
	require.NoError(t, json.Unmarshal([]byte(out), &got), "output: %s", out)
	require.Len(t, got, 1)
	assert.Equal(t, "cred-1", got[0].ID)
	assert.Equal(t, uint32(3), uint32(got[0].SignCount))
}

func TestWebAuthnList_NoCredentials(t *testing.T) {
	setupWebAuthn(t)
	out, err := runCaptured(listWebAuthn)
	require.NoError(t, err)
	assert.Contains(t, out, "No WebAuthn credentials registered to user 'user_1'")
}

func TestWebAuthnList_OneCredentialWithEveryField(t *testing.T) {
	mock := setupWebAuthn(t)
	mock.ListWebAuthnCredentialsFunc = func(context.Context, string, string) ([]*cli.WebAuthnCredential, error) {
		return []*cli.WebAuthnCredential{{
			ID:              "cred-1",
			AAGUID:          "00112233",
			AttestationType: "packed",
			Transports:      []string{"usb", "nfc"},
			SignCount:       42,
			BackupState:     true,
			CloneWarning:    true,
		}}, nil
	}

	out, err := runCaptured(listWebAuthn)
	require.NoError(t, err)
	for _, want := range []string{
		"WebAuthn credentials for user 'user_1':",
		"ID: cred-1",
		"AAGUID: 00112233",
		"Attestation: packed",
		"Transports: usb, nfc",
		"Sign Count: 42",
		"Backed Up: true",
		"WARNING: the authenticator's signature counter went backwards (possible clone)",
	} {
		assert.Contains(t, out, want)
	}
}

func TestWebAuthnDelete_RefusesBadFlags(t *testing.T) {
	cases := map[string]struct {
		tenant, user, credential string
		all                      bool
		want                     string
	}{
		"no tenant":    {"", "user_1", "cred-1", false, "--tenant flag is required"},
		"no user":      {"tenant_webauthn", "", "cred-1", false, "--user flag is required"},
		"neither flag": {"tenant_webauthn", "user_1", "", false, "one of --credential or --all is required"},
		"both flags":   {"tenant_webauthn", "user_1", "cred-1", true, "--credential and --all are mutually exclusive"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			mock := setupWebAuthn(t)
			called := false
			mock.DeleteWebAuthnCredentialFunc = func(context.Context, string, string, string) error { called = true; return nil }
			mock.DeleteWebAuthnCredentialsFunc = func(context.Context, string, string) (int, error) { called = true; return 0, nil }
			globalTenantID, webauthnUserID, webauthnCredentialID, webauthnAll = tc.tenant, tc.user, tc.credential, tc.all

			err := deleteWebAuthn()
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.want)
			assert.False(t, called, "a refused delete must not reach the client")
		})
	}
}

func TestWebAuthnDelete_FactoryError(t *testing.T) {
	setupWebAuthn(t)
	webauthnCredentialID = "cred-1"
	iamClientFactory = failingIAMFactory
	err := deleteWebAuthn()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "connection failed")
}

func TestWebAuthnDelete_OneCredential(t *testing.T) {
	mock := setupWebAuthn(t)
	webauthnCredentialID = "cred-1"
	var got []string
	mock.DeleteWebAuthnCredentialFunc = func(_ context.Context, tenantID, userID, credentialID string) error {
		got = []string{tenantID, userID, credentialID}
		return nil
	}

	out, err := runCaptured(deleteWebAuthn)
	require.NoError(t, err)
	assert.Equal(t, []string{"tenant_webauthn", "user_1", "cred-1"}, got)
	assert.Contains(t, out, "Deleted WebAuthn credential 'cred-1' for user 'user_1'")
}

func TestWebAuthnDelete_AllCredentials(t *testing.T) {
	mock := setupWebAuthn(t)
	webauthnAll = true
	var got []string
	mock.DeleteWebAuthnCredentialsFunc = func(_ context.Context, tenantID, userID string) (int, error) {
		got = []string{tenantID, userID}
		return 3, nil
	}

	out, err := runCaptured(deleteWebAuthn)
	require.NoError(t, err)
	assert.Equal(t, []string{"tenant_webauthn", "user_1"}, got)
	assert.Contains(t, out, "Deleted 3 WebAuthn credential(s) for user 'user_1'")
}

func TestWebAuthnDelete_ClientErrors(t *testing.T) {
	t.Run("one credential", func(t *testing.T) {
		mock := setupWebAuthn(t)
		webauthnCredentialID = "cred-1"
		mock.DeleteWebAuthnCredentialFunc = func(context.Context, string, string, string) error {
			return errors.New(errors.ErrNotFound, "test", "credential cred-1 not found")
		}
		out, err := runCaptured(deleteWebAuthn)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "credential cred-1 not found")
		assert.NotContains(t, out, "Deleted")
	})
	t.Run("all credentials", func(t *testing.T) {
		mock := setupWebAuthn(t)
		webauthnAll = true
		mock.DeleteWebAuthnCredentialsFunc = func(context.Context, string, string) (int, error) {
			return 0, errors.New(errors.ErrForbidden, "test", "delete refused")
		}
		out, err := runCaptured(deleteWebAuthn)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "delete refused")
		assert.NotContains(t, out, "Deleted")
	})
}

// Without --yes an empty answer cancels the delete, for either prompt, and
// the client is never called.
func TestWebAuthnDelete_EmptyAnswerCancels(t *testing.T) {
	cases := map[string]struct {
		credential string
		all        bool
		prompt     string
	}{
		"one credential":  {"cred-1", false, "Delete WebAuthn credential 'cred-1' for user 'user_1'?"},
		"all credentials": {"", true, "Delete ALL WebAuthn credentials for user 'user_1'?"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			mock := setupWebAuthn(t)
			iamForce = false
			webauthnCredentialID, webauthnAll = tc.credential, tc.all
			called := false
			mock.DeleteWebAuthnCredentialFunc = func(context.Context, string, string, string) error { called = true; return nil }
			mock.DeleteWebAuthnCredentialsFunc = func(context.Context, string, string) (int, error) { called = true; return 0, nil }
			iamClientFactory = func() (iam.Client, error) { called = true; return mock, nil }

			stdin, err := os.Open(os.DevNull)
			require.NoError(t, err)
			t.Cleanup(func() { _ = stdin.Close() })
			origStdin := os.Stdin
			os.Stdin = stdin
			t.Cleanup(func() { os.Stdin = origStdin })

			out, err := runCaptured(deleteWebAuthn)
			require.NoError(t, err)
			assert.Contains(t, out, tc.prompt)
			assert.Contains(t, out, "Delete cancelled")
			assert.False(t, called, "a cancelled delete must not reach the client")
		})
	}
}
