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
	"context"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	sdkiam "github.com/jeremyhahn/go-quicbaas/sdk/go/client/iam"
)

// setupClientOutputTest installs mock behind both client command groups and
// restores every flag variable they share.
func setupClientOutputTest(t *testing.T, mock *testMockIAMClient) {
	t.Helper()
	resetOAuth2ClientFlags(t)
	t.Cleanup(testInitLogger(t))

	name, uri, uris, prefix := iamAppName, iamAppRedirectURI, iamAppRedirectURIs, iamAppResourcePrefix
	t.Cleanup(func() {
		iamAppName, iamAppRedirectURI, iamAppRedirectURIs, iamAppResourcePrefix = name, uri, uris, prefix
	})

	withMockIAM(t, mock)
	withTenant(t, "acme")
}

// runClientCommand sets the flags on a command and calls its RunE, returning
// what it printed.
func runClientCommand(t *testing.T, cmd *cobra.Command, flags map[string]string, args ...string) (string, error) {
	t.Helper()
	for name, value := range flags {
		require.NoError(t, cmd.Flags().Set(name, value))
	}
	return captureRoleStdout(t, func() error { return cmd.RunE(cmd, args) })
}

// TestClientCommands_UnknownOutputRefusedBeforeWrite verifies an unknown
// --output stops the commands that write before the server is called: a secret
// issued by such a call would never be shown.
func TestClientCommands_UnknownOutputRefusedBeforeWrite(t *testing.T) {
	name := map[string]string{"name": "svc"}
	tests := []struct {
		name  string
		cmd   func() *cobra.Command
		flags map[string]string
		args  []string
	}{
		{"oauth2 client register", newOAuth2ClientRegisterCommand, name, nil},
		{"oauth2 client update", newOAuth2ClientUpdateCommand, name, []string{"app_1"}},
		{"oauth2 client rotate-secret", newOAuth2ClientRotateSecretCommand, nil, []string{"app_1"}},
		{"iam app register", newIAMAppRegisterCommand, name, nil},
		{"iam app update", newIAMAppUpdateCommand, name, []string{"app_1"}},
		{"iam app rotate-secret", newIAMAppRotateSecretCommand, nil, []string{"app_1"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			called := false
			mock := newTestMockIAMClient()
			mock.appClient.RegisterFunc = func(context.Context, string, *sdkiam.RegisterAppRequest) (*sdkiam.Application, error) {
				called = true
				return &sdkiam.Application{}, nil
			}
			mock.appClient.UpdateFunc = func(context.Context, string, string, *sdkiam.UpdateAppRequest) (*sdkiam.Application, error) {
				called = true
				return &sdkiam.Application{}, nil
			}
			mock.appClient.RotateSecretFunc = func(context.Context, string, string) (*sdkiam.RotateSecretResponse, error) {
				called = true
				return &sdkiam.RotateSecretResponse{}, nil
			}
			setupClientOutputTest(t, mock)
			iamOutputFormat = "xml"

			_, err := runClientCommand(t, tt.cmd(), tt.flags, tt.args...)

			assert.False(t, called, "the server must not be called with an unknown --output")
			assert.ErrorContains(t, err, "xml")
		})
	}
}
