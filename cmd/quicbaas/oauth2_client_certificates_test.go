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
	"encoding/pem"
	"os"
	"path/filepath"
	"testing"

	"github.com/go-jose/go-jose/v4"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	sdkiam "github.com/jeremyhahn/go-quicbaas/sdk/go/client/iam"
)

const selfSignedMethod = "self_signed_tls_client_auth"

// oauth2ClientCalls records what a run of the command asked the server for.
type oauth2ClientCalls struct {
	registered *sdkiam.RegisterAppRequest
	updated    *sdkiam.UpdateAppRequest
}

// runOAuth2Client runs "oauth2 client <args>" through the whole command tree
// against a server whose stored client uses method.
func runOAuth2Client(t *testing.T, method sdkiam.TokenEndpointAuthMethod, args ...string) (*oauth2ClientCalls, error) {
	t.Helper()
	resetOAuth2ClientFlags(t)
	withTenant(t, "acme")

	calls := &oauth2ClientCalls{}
	mock := newTestMockIAMClient()
	mock.appClient.RegisterFunc = func(_ context.Context, tenantID string, req *sdkiam.RegisterAppRequest) (*sdkiam.Application, error) {
		calls.registered = req
		return &sdkiam.Application{ClientID: "app_1", TenantID: tenantID, JWKS: req.JWKS, JWKSURI: req.JWKSURI}, nil
	}
	mock.appClient.GetFunc = func(_ context.Context, tenantID, clientID string) (*sdkiam.Application, error) {
		return &sdkiam.Application{ClientID: clientID, TenantID: tenantID, TokenEndpointAuthMethod: method}, nil
	}
	mock.appClient.UpdateFunc = func(_ context.Context, _, clientID string, req *sdkiam.UpdateAppRequest) (*sdkiam.Application, error) {
		calls.updated = req
		return &sdkiam.Application{ClientID: clientID, JWKS: req.JWKS, JWKSURI: req.JWKSURI}, nil
	}
	withMockIAM(t, mock)

	cmd := newOAuth2Command()
	cmd.SilenceUsage = true
	cmd.SilenceErrors = true
	cmd.SetArgs(append([]string{"client"}, args...))
	err := cmd.Execute()
	return calls, err
}

// requireSetOf checks that jwks is a JWK Set of exactly the certificate in the
// PEM file at certPath.
func requireSetOf(t *testing.T, jwks, certPath string) {
	t.Helper()
	data, err := os.ReadFile(certPath)
	require.NoError(t, err)
	block, _ := pem.Decode(data)
	require.NotNil(t, block)

	var set jose.JSONWebKeySet
	require.NoError(t, json.Unmarshal([]byte(jwks), &set))
	require.Len(t, set.Keys, 1)
	require.Len(t, set.Keys[0].Certificates, 1)
	assert.Equal(t, block.Bytes, set.Keys[0].Certificates[0].Raw)
	assert.True(t, set.Keys[0].IsPublic())
}

func writeCertTestFile(t *testing.T, name, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
	return path
}

// TestOAuth2ClientRegister_SelfSigned verifies that register sends the
// client's certificates in each of the three forms the command takes.
func TestOAuth2ClientRegister_SelfSigned(t *testing.T) {
	certPath, _ := writePEMCert(t)
	const set = `{"keys":[]}`
	const address = "https://client.example.com/jwks.json"

	t.Run("cert-pem", func(t *testing.T) {
		calls, err := runOAuth2Client(t, 0, "register", "--name", "svc",
			"--auth-method", selfSignedMethod, "--cert-pem", certPath)
		require.NoError(t, err)
		require.NotNil(t, calls.registered)
		assert.Equal(t, sdkiam.TokenEndpointAuthSelfSignedTLSClientAuth, calls.registered.TokenEndpointAuthMethod)
		requireSetOf(t, calls.registered.JWKS, certPath)
		assert.Empty(t, calls.registered.JWKSURI)
		assert.Empty(t, calls.registered.MTLSCertThumbprint)
	})
	t.Run("jwks", func(t *testing.T) {
		calls, err := runOAuth2Client(t, 0, "register", "--name", "svc",
			"--auth-method", selfSignedMethod, "--jwks", writeCertTestFile(t, "jwks.json", set+"\n"))
		require.NoError(t, err)
		require.NotNil(t, calls.registered)
		assert.Equal(t, set, calls.registered.JWKS)
		assert.Empty(t, calls.registered.JWKSURI)
	})
	t.Run("jwks-uri", func(t *testing.T) {
		calls, err := runOAuth2Client(t, 0, "register", "--name", "svc",
			"--auth-method", selfSignedMethod, "--jwks-uri", address)
		require.NoError(t, err)
		require.NotNil(t, calls.registered)
		assert.Equal(t, address, calls.registered.JWKSURI)
		assert.Empty(t, calls.registered.JWKS)
	})
}

// TestOAuth2ClientRegister_DefaultAuthMethod verifies that the default of
// register is not lost to the update command, which has another default.
func TestOAuth2ClientRegister_DefaultAuthMethod(t *testing.T) {
	calls, err := runOAuth2Client(t, 0, "register", "--name", "svc")
	require.NoError(t, err)
	require.NotNil(t, calls.registered)
	assert.Equal(t, sdkiam.TokenEndpointAuthClientSecretBasic, calls.registered.TokenEndpointAuthMethod)
}

// TestOAuth2ClientCertificates_Refused verifies the refusals the command makes
// before it asks the server for anything.
func TestOAuth2ClientCertificates_Refused(t *testing.T) {
	certPath, _ := writePEMCert(t)
	other, _ := writePEMCert(t)
	first, err := os.ReadFile(certPath)
	require.NoError(t, err)
	second, err := os.ReadFile(other)
	require.NoError(t, err)
	two := writeCertTestFile(t, "two.pem", string(first)+string(second))
	noCert := writeCertTestFile(t, "key.pem", string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: []byte{1}})))
	notJSON := writeCertTestFile(t, "jwks.json", "not json")
	const address = "https://client.example.com/jwks.json"

	register := func(args ...string) []string { return append([]string{"register", "--name", "svc"}, args...) }
	selfSigned := func(args ...string) []string {
		return append(register("--auth-method", selfSignedMethod), args...)
	}
	for _, tc := range []struct {
		name string
		args []string
		want string
	}{
		{"register without a certificate", selfSigned(), "--cert-pem, --jwks or --jwks-uri is required"},
		{"register with a set and an address", selfSigned("--cert-pem", certPath, "--jwks-uri", address), "only one of --cert-pem, --jwks and --jwks-uri"},
		{"register with two sets", selfSigned("--cert-pem", certPath, "--jwks", notJSON), "only one of --cert-pem, --jwks and --jwks-uri"},
		{"register a file of two certificates", selfSigned("--cert-pem", two), "2 certificates"},
		{"register a file without a certificate", selfSigned("--cert-pem", noCert), "no certificate found"},
		{"register a set that is not JSON", selfSigned("--jwks", notJSON), "is not JSON"},
		{"register a set that is not there", selfSigned("--jwks", notJSON+".missing"), "failed to read --jwks file"},
		{"register a secret client with a certificate", register("--cert-pem", certPath), "--cert-pem does not apply to client_secret_basic"},
		{"register a secret client with a set", register("--auth-method", "client_secret_post", "--jwks", notJSON), "--jwks does not apply to client_secret_post"},
		{"register a PKI client with an address", register("--auth-method", "tls_client_auth", "--cert-pem", certPath, "--jwks-uri", address), "--jwks-uri does not apply to tls_client_auth"},
		{"register by thumbprint", selfSigned("--cert-thumbprint", "abc"), "unknown flag: --cert-thumbprint"},
		{"update to an unknown method", []string{"update", "app_1", "--auth-method", "none"}, "unsupported --auth-method"},
		{"update a PKI client with a certificate", []string{"update", "app_1", "--auth-method", "tls_client_auth", "--cert-pem", certPath}, "--cert-pem does not apply to tls_client_auth"},
		{"update with a set and an address", []string{"update", "app_1", "--cert-pem", certPath, "--jwks-uri", address}, "only one of --cert-pem, --jwks and --jwks-uri"},
		{"pin-cert without a certificate", []string{"pin-cert", "app_1"}, "--cert-pem, --jwks or --jwks-uri is required"},
		{"pin-cert by thumbprint", []string{"pin-cert", "app_1", "--cert-thumbprint", "abc"}, "unknown flag: --cert-thumbprint"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls, err := runOAuth2Client(t, sdkiam.TokenEndpointAuthSelfSignedTLSClientAuth, tc.args...)
			require.ErrorContains(t, err, tc.want)
			assert.Nil(t, calls.registered)
			assert.Nil(t, calls.updated)
		})
	}
}

// TestOAuth2ClientUpdate_AuthMethodAndCertificates verifies that update changes
// the method and the certificates only when it is given them.
func TestOAuth2ClientUpdate_AuthMethodAndCertificates(t *testing.T) {
	certPath, _ := writePEMCert(t)
	const address = "https://client.example.com/jwks.json"

	calls, err := runOAuth2Client(t, 0, "update", "app_1", "--auth-method", selfSignedMethod, "--cert-pem", certPath)
	require.NoError(t, err)
	require.NotNil(t, calls.updated)
	require.NotNil(t, calls.updated.TokenEndpointAuthMethod)
	assert.Equal(t, sdkiam.TokenEndpointAuthSelfSignedTLSClientAuth, *calls.updated.TokenEndpointAuthMethod)
	requireSetOf(t, calls.updated.JWKS, certPath)

	calls, err = runOAuth2Client(t, 0, "update", "app_1", "--jwks-uri", address)
	require.NoError(t, err)
	require.NotNil(t, calls.updated)
	assert.Nil(t, calls.updated.TokenEndpointAuthMethod)
	assert.Equal(t, address, calls.updated.JWKSURI)

	calls, err = runOAuth2Client(t, 0, "update", "app_1", "--auth-method", "client_secret_basic")
	require.NoError(t, err)
	require.NotNil(t, calls.updated)
	require.NotNil(t, calls.updated.TokenEndpointAuthMethod)
	assert.Equal(t, sdkiam.TokenEndpointAuthClientSecretBasic, *calls.updated.TokenEndpointAuthMethod)

	calls, err = runOAuth2Client(t, 0, "update", "app_1", "--name", "new")
	require.NoError(t, err)
	require.NotNil(t, calls.updated)
	assert.Nil(t, calls.updated.TokenEndpointAuthMethod)
	assert.Empty(t, calls.updated.JWKS)
	assert.Empty(t, calls.updated.JWKSURI)
}

// TestOAuth2ClientPinCert_ReplacesTheSet verifies that pin-cert sends a whole
// set, and only for a client that authenticates with its own certificate.
func TestOAuth2ClientPinCert_ReplacesTheSet(t *testing.T) {
	certPath, _ := writePEMCert(t)

	calls, err := runOAuth2Client(t, sdkiam.TokenEndpointAuthSelfSignedTLSClientAuth, "pin-cert", "app_1", "--cert-pem", certPath)
	require.NoError(t, err)
	require.NotNil(t, calls.updated)
	requireSetOf(t, calls.updated.JWKS, certPath)
	assert.Empty(t, calls.updated.MTLSCertThumbprint)

	for _, method := range []sdkiam.TokenEndpointAuthMethod{
		sdkiam.TokenEndpointAuthClientSecretBasic, sdkiam.TokenEndpointAuthTLSClientAuth,
	} {
		calls, err = runOAuth2Client(t, method, "pin-cert", "app_1", "--cert-pem", certPath)
		require.ErrorContains(t, err, selfSignedMethod)
		assert.Nil(t, calls.updated)
	}
}

// TestOAuth2ClientCertificateLines verifies what the text output says about a
// client's certificates.
func TestOAuth2ClientCertificateLines(t *testing.T) {
	certPath, _ := writePEMCert(t)
	thumbprint, _, err := certMetadataFromPEM(certPath)
	require.NoError(t, err)
	set, err := jwksFromPEM("test", certPath)
	require.NoError(t, err)

	assert.Empty(t, clientCertificateLines(&sdkiam.Application{}))
	assert.Equal(t, []string{"Cert Thumbprint (SHA-256): " + thumbprint}, clientCertificateLines(&sdkiam.Application{JWKS: set}))
	assert.Equal(t, []string{"Cert Thumbprint (SHA-256): pinned"}, clientCertificateLines(&sdkiam.Application{MTLSCertThumbprint: "pinned"}))
	assert.Equal(t, []string{"JWKS URI: https://c.example.com/k"}, clientCertificateLines(&sdkiam.Application{JWKSURI: "https://c.example.com/k"}))
}
