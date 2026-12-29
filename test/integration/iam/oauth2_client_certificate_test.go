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

package iam_test

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/test/integration/helpers"
)

// TestCLIOAuth2ClientCertificateToken registers a self_signed_tls_client_auth
// client from the command line and lets it ask for a token over its own TLS
// connection. The client's certificate is the fixture administrator's: the
// listener must trust a client's certificate, or its issuer, before the token
// endpoint sees it, and only the fixture's client CA is trusted. The token
// endpoint takes the tenant from the certificate, so the client belongs to the
// system tenant.
func TestCLIOAuth2ClientCertificateToken(t *testing.T) {
	proto := getGRPCProtocolConfig()
	cli := newIAMCLITestContext(t, proto.name, proto.address, qrdbsdk.SystemTenantID)

	conn, err := helpers.PIVMTLSClient("", "", "")
	require.NoError(t, err, "build the client's TLS connection")
	defer conn.CloseIdleConnections()
	transport, ok := conn.Transport.(*http.Transport)
	require.True(t, ok, "the client connects through an http.Transport")
	require.Len(t, transport.TLSClientConfig.Certificates, 1, "the client presents one certificate")
	leaf := transport.TLSClientConfig.Certificates[0].Certificate[0]

	output, err := cli.run("oauth2", "client", "register",
		"--tenant", qrdbsdk.SystemTenantID,
		"--name", fmt.Sprintf("cert-client-%d", time.Now().UnixNano()),
		"--auth-method", "self_signed_tls_client_auth",
		"--cert-pem", writeClientCertificate(t, leaf),
		"--grant-type", "authorization_code",
		"--grant-type", "client_credentials",
		"--response-type", "code",
		"--redirect-uri", "https://client.example.com/callback")
	require.NoError(t, err, "register a client with its certificate")

	var app struct {
		ClientID string `json:"client_id"`
		JWKS     string `json:"jwks"`
	}
	require.NoError(t, cli.unmarshalJSON(output, &app), "register prints a JSON object")
	require.NotEmpty(t, app.ClientID, "a registered client has an id")
	defer func() {
		_, err := cli.run("oauth2", "client", "delete", app.ClientID,
			"--tenant", qrdbsdk.SystemTenantID, "--yes")
		assert.NoError(t, err, "delete the client")
	}()
	assert.Contains(t, app.JWKS, base64.StdEncoding.EncodeToString(leaf), "the client keeps its certificate")

	t.Run("registered certificate", func(t *testing.T) {
		status, body := requestCertificateToken(t, conn, app.ClientID)
		require.Equal(t, http.StatusOK, status, "token response: %s", body)

		var token struct {
			AccessToken string `json:"access_token"`
		}
		require.NoError(t, json.Unmarshal(body, &token), "parse the token response")
		parts := strings.Split(token.AccessToken, ".")
		require.Len(t, parts, 3, "the access token is a JWT")
		payload, err := base64.RawURLEncoding.DecodeString(parts[1])
		require.NoError(t, err, "decode the token's claims")

		var claims struct {
			ClientID     string            `json:"client_id"`
			TenantID     string            `json:"tenant_id"`
			Confirmation map[string]string `json:"cnf"`
		}
		require.NoError(t, json.Unmarshal(payload, &claims), "parse the token's claims")
		sum := sha256.Sum256(leaf)
		assert.Equal(t, app.ClientID, claims.ClientID)
		assert.Equal(t, qrdbsdk.SystemTenantID, claims.TenantID)
		assert.Equal(t, base64.RawURLEncoding.EncodeToString(sum[:]), claims.Confirmation["x5t#S256"],
			"the token is bound to the certificate of the connection")
	})

	t.Run("no certificate", func(t *testing.T) {
		status, body := requestCertificateToken(t, helpers.NewHTTPClient(30*time.Second), app.ClientID)
		assert.Equal(t, http.StatusUnauthorized, status, "token response: %s", body)
		assert.Contains(t, string(body), "invalid_client")
	})

	t.Run("replaced certificate", func(t *testing.T) {
		_, err := cli.run("oauth2", "client", "pin-cert", app.ClientID,
			"--tenant", qrdbsdk.SystemTenantID,
			"--cert-pem", writeClientCertificate(t, newClientCertificate(t)))
		require.NoError(t, err, "replace the client's certificate")

		status, body := requestCertificateToken(t, conn, app.ClientID)
		assert.Equal(t, http.StatusUnauthorized, status, "token response: %s", body)
		assert.Contains(t, string(body), "invalid_client")
	})
}

// requestCertificateToken asks the token endpoint for client certificates for a
// token as clientID and returns the status and the body of the answer.
func requestCertificateToken(t *testing.T, conn *http.Client, clientID string) (int, []byte) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	form := url.Values{"grant_type": {"client_credentials"}, "client_id": {clientID}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		getRESTEndpointForCLI()+"/oauth2/token-mtls", strings.NewReader(form.Encode()))
	require.NoError(t, err)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	resp, err := conn.Do(req)
	require.NoError(t, err, "request a token")
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err, "read the token response")
	return resp.StatusCode, body
}

// writeClientCertificate writes the DER certificate der to a PEM file and
// returns its path.
func writeClientCertificate(t *testing.T, der []byte) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "client.pem")
	block := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	require.NoError(t, os.WriteFile(path, block, 0o600), "write the client's certificate")
	return path
}

// newClientCertificate returns a self-signed client certificate in DER.
func newClientCertificate(t *testing.T) []byte {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err, "generate the client's key")
	template := &x509.Certificate{
		SerialNumber: big.NewInt(time.Now().UnixNano()),
		Subject:      pkix.Name{CommonName: "replacement-client"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	require.NoError(t, err, "sign the client's certificate")
	return der
}
