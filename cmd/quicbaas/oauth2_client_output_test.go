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
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"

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

// clientOutputCases are the commands that print a client, with the first line
// of their table output.
var clientOutputCases = []struct {
	name    string
	cmd     func() *cobra.Command
	flags   map[string]string
	args    []string
	heading string
	want    func() interface{}
}{
	{"oauth2 client register", newOAuth2ClientRegisterCommand, map[string]string{"name": "svc"}, nil,
		"OAuth2 client registered successfully:", func() interface{} { return clientOutputApp("s3cret") }},
	{"oauth2 client list", newOAuth2ClientListCommand, nil, nil,
		"CLIENT ID", func() interface{} { return []sdkiam.Application{*clientOutputApp("")} }},
	{"oauth2 client show", newOAuth2ClientShowCommand, nil, []string{"app_1"},
		"OAuth2 Client Details:", func() interface{} { return clientOutputApp("") }},
	{"oauth2 client update", newOAuth2ClientUpdateCommand, map[string]string{"name": "svc"}, []string{"app_1"},
		"OAuth2 client 'app_1' updated successfully", func() interface{} { return clientOutputApp("") }},
	{"oauth2 client rotate-secret", newOAuth2ClientRotateSecretCommand, nil, []string{"app_1"},
		"OAuth2 client secret rotated:", func() interface{} { return clientOutputRotated() }},
	{"iam app register", newIAMAppRegisterCommand, map[string]string{"name": "svc"}, nil,
		"Application registered successfully:", func() interface{} { return clientOutputApp("s3cret") }},
	{"iam app get", newIAMAppGetCommand, nil, []string{"app_1"},
		"Application Details:", func() interface{} { return clientOutputApp("") }},
	{"iam app update", newIAMAppUpdateCommand, map[string]string{"name": "svc"}, []string{"app_1"},
		"Application updated successfully:", func() interface{} { return clientOutputApp("") }},
	{"iam app list", newIAMAppListCommand, nil, nil,
		"CLIENT ID", func() interface{} { return []sdkiam.Application{*clientOutputApp("")} }},
	{"iam app rotate-secret", newIAMAppRotateSecretCommand, nil, []string{"app_1"},
		"Client secret rotated successfully:", func() interface{} { return clientOutputRotated() }},
}

// clientOutputApp is the application the mock server replies with.
func clientOutputApp(secret string) *sdkiam.Application {
	at := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	return &sdkiam.Application{
		ClientID:                "app_1",
		TenantID:                "acme",
		Name:                    "svc",
		ClientSecret:            secret,
		GrantTypes:              []sdkiam.GrantType{sdkiam.GrantTypeClientCredentials},
		TokenEndpointAuthMethod: sdkiam.TokenEndpointAuthTLSClientAuth,
		CreatedAt:               at,
		UpdatedAt:               at,
	}
}

// clientOutputRotated is the reply of the mock server to a secret rotation.
func clientOutputRotated() *sdkiam.RotateSecretResponse {
	return &sdkiam.RotateSecretResponse{ClientID: "app_1", ClientSecret: "s3cret"}
}

// clientOutputMock replies with clientOutputApp and clientOutputRotated; only
// register and rotate-secret carry the secret, as on the server.
func clientOutputMock() *testMockIAMClient {
	mock := newTestMockIAMClient()
	mock.appClient.RegisterFunc = func(context.Context, string, *sdkiam.RegisterAppRequest) (*sdkiam.Application, error) {
		return clientOutputApp("s3cret"), nil
	}
	mock.appClient.GetFunc = func(context.Context, string, string) (*sdkiam.Application, error) {
		return clientOutputApp(""), nil
	}
	mock.appClient.UpdateFunc = func(context.Context, string, string, *sdkiam.UpdateAppRequest) (*sdkiam.Application, error) {
		return clientOutputApp(""), nil
	}
	mock.appClient.ListFunc = func(context.Context, string) (*sdkiam.ListAppsResponse, error) {
		return &sdkiam.ListAppsResponse{Applications: []sdkiam.Application{*clientOutputApp("")}, TotalCount: 1}, nil
	}
	mock.appClient.RotateSecretFunc = func(context.Context, string, string) (*sdkiam.RotateSecretResponse, error) {
		return clientOutputRotated(), nil
	}
	return mock
}

// TestClientCommands_OutputYAML verifies --output yaml prints YAML with the
// keys and enum names of the JSON output.
func TestClientCommands_OutputYAML(t *testing.T) {
	for _, tt := range clientOutputCases {
		t.Run(tt.name, func(t *testing.T) {
			setupClientOutputTest(t, clientOutputMock())
			iamOutputFormat = "yaml"

			out, err := runClientCommand(t, tt.cmd(), tt.flags, tt.args...)
			require.NoError(t, err)
			assert.NotContains(t, out, tt.heading)

			var got interface{}
			require.NoError(t, yaml.Unmarshal([]byte(out), &got), "output: %s", out)
			if list, ok := got.([]interface{}); ok {
				require.Len(t, list, 1)
				got = list[0]
			}
			doc, ok := got.(map[string]interface{})
			require.True(t, ok, "output is not a YAML mapping: %s", out)

			assert.Equal(t, "app_1", doc["client_id"])
			if _, rotated := tt.want().(*sdkiam.RotateSecretResponse); !rotated {
				assert.Equal(t, []interface{}{"client_credentials"}, doc["grant_types"])
				assert.Equal(t, "tls_client_auth", doc["token_endpoint_auth_method"])
			}
			if strings.HasSuffix(tt.name, "register") || strings.HasSuffix(tt.name, "rotate-secret") {
				assert.Equal(t, "s3cret", doc["client_secret"])
			} else {
				assert.NotContains(t, doc, "client_secret")
			}
		})
	}
}

// TestClientCommands_OutputJSON pins the JSON output byte for byte.
func TestClientCommands_OutputJSON(t *testing.T) {
	for _, tt := range clientOutputCases {
		t.Run(tt.name, func(t *testing.T) {
			setupClientOutputTest(t, clientOutputMock())
			iamOutputFormat = "json"

			want, err := json.MarshalIndent(tt.want(), "", "  ")
			require.NoError(t, err)

			out, err := runClientCommand(t, tt.cmd(), tt.flags, tt.args...)
			require.NoError(t, err)
			assert.Equal(t, string(want)+"\n", out)
		})
	}
}

// TestClientCommands_OutputTable verifies the text output keeps its heading.
func TestClientCommands_OutputTable(t *testing.T) {
	for _, tt := range clientOutputCases {
		t.Run(tt.name, func(t *testing.T) {
			setupClientOutputTest(t, clientOutputMock())
			iamOutputFormat = "table"

			out, err := runClientCommand(t, tt.cmd(), tt.flags, tt.args...)
			require.NoError(t, err)
			assert.True(t, strings.HasPrefix(out, tt.heading), "output: %s", out)
		})
	}
}

// TestIAMAppRegister_SendsResourcePrefix verifies --resource-prefix reaches the
// server and the stored value is printed.
func TestIAMAppRegister_SendsResourcePrefix(t *testing.T) {
	var got *sdkiam.RegisterAppRequest
	mock := newTestMockIAMClient()
	mock.appClient.RegisterFunc = func(_ context.Context, _ string, req *sdkiam.RegisterAppRequest) (*sdkiam.Application, error) {
		got = req
		return &sdkiam.Application{ClientID: "app_1", ResourcePrefix: req.ResourcePrefix}, nil
	}
	setupClientOutputTest(t, mock)

	out, err := runClientCommand(t, newIAMAppRegisterCommand(),
		map[string]string{"name": "svc", "resource-prefix": "orders://"})
	require.NoError(t, err)
	require.NotNil(t, got)
	assert.Equal(t, "orders://", got.ResourcePrefix)
	assert.Contains(t, out, "  Resource Prefix: orders://\n")
}

// TestIAMAppList_ShowsAuthMethod verifies the table shows the stored auth
// method and not an application type, which no server reply carries.
func TestIAMAppList_ShowsAuthMethod(t *testing.T) {
	setupClientOutputTest(t, clientOutputMock())

	out, err := runClientCommand(t, newIAMAppListCommand(), nil)
	require.NoError(t, err)
	assert.Contains(t, out, "AUTH METHOD")
	assert.Contains(t, out, "tls_client_auth")
	assert.NotContains(t, out, "TYPE")
}

// TestOAuth2ClientUpdate_GrantTypeHelp verifies the help of update says what an
// omitted --grant-type does.
func TestOAuth2ClientUpdate_GrantTypeHelp(t *testing.T) {
	resetOAuth2ClientFlags(t)

	flag := newOAuth2ClientUpdateCommand().Flags().Lookup("grant-type")
	require.NotNil(t, flag)
	assert.Contains(t, flag.Usage, "leaves the stored list")
}
