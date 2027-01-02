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

package helpers

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/test/integration/certfixture"
)

// tenantCertLoginPath is the route that serves a tenant-scoped cert login on
// a composed node: quicbaas's OIDC-session PIVLogin (pkg/api/rest/routes_iam.go
// iamManagedRouteSpecs). /api/v1/auth/login/piv belongs to xkms's module,
// which does not resolve tenant-scoped users.
const tenantCertLoginPath = "/api/v1/iam/login/piv"

// newClientCertPair mints a self-signed ECDSA client certificate and key, PEM
// encoded, for the mTLS handshake postLoginWithCert performs.
func newClientCertPair(t *testing.T) (certPEM, keyPEM []byte) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	template := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "tenant-admin"},
		NotBefore:    time.Now().Add(-time.Minute),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	require.NoError(t, err)
	keyDER, err := x509.MarshalPKCS8PrivateKey(key)
	require.NoError(t, err)
	certPEM = pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyPEM = pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER})
	return certPEM, keyPEM
}

// newLoginServer starts a TLS server that requires a client certificate,
// serves handler, and returns the server plus a CA file trusting it.
func newLoginServer(t *testing.T, handler http.Handler) (*httptest.Server, string) {
	t.Helper()
	return newLoginServerWithConnState(t, handler, nil)
}

// newLoginServerWithConnState is newLoginServer with onState told of every
// state change of a client connection. onState must not block.
func newLoginServerWithConnState(t *testing.T, handler http.Handler, onState func(net.Conn, http.ConnState)) (*httptest.Server, string) {
	t.Helper()
	server := httptest.NewUnstartedServer(handler)
	server.Config.ConnState = onState
	server.TLS = &tls.Config{ClientAuth: tls.RequireAnyClientCert, MinVersion: tls.VersionTLS13}
	server.StartTLS()
	t.Cleanup(server.Close)

	caPath := filepath.Join(t.TempDir(), "ca.pem")
	caPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw})
	require.NoError(t, os.WriteFile(caPath, caPEM, 0o600))
	return server, caPath
}

func TestPostLoginWithCert_UsesTenantCertLoginRoute(t *testing.T) {
	var gotMethod, gotPath string
	server, caPath := newLoginServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMethod, gotPath = r.Method, r.URL.Path
		if r.URL.Path != tenantCertLoginPath {
			http.Error(w, `{"error":"unauthorized","message":"authentication failed","code":401}`, http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, err := w.Write([]byte(`{"access_token":"tenant-bearer","token_type":"Bearer","expires_in":900}`))
		require.NoError(t, err)
	}))
	certPEM, keyPEM := newClientCertPair(t)

	bearer, expiresIn, err := postLoginWithCert(context.Background(), server.URL, certPEM, keyPEM, caPath)

	require.NoError(t, err)
	require.Equal(t, http.MethodPost, gotMethod)
	require.Equal(t, tenantCertLoginPath, gotPath, "a tenant-scoped cert login must use quicbaas's PIVLogin route")
	require.Equal(t, "tenant-bearer", bearer)
	require.Equal(t, 900, expiresIn)
}

func TestPostLoginWithCert_RejectedLoginIsTyped(t *testing.T) {
	server, caPath := newLoginServer(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, `{"error":"unauthorized"}`, http.StatusUnauthorized)
	}))
	certPEM, keyPEM := newClientCertPair(t)

	bearer, _, err := postLoginWithCert(context.Background(), server.URL, certPEM, keyPEM, caPath)

	require.Empty(t, bearer)
	var statusErr *AuthBadStatusError
	require.ErrorAs(t, err, &statusErr)
	require.Equal(t, http.StatusUnauthorized, statusErr.Status)
	require.Equal(t, server.URL+tenantCertLoginPath, statusErr.URL)
}

// TestTenantClientFixture_IssuesUnderTheUsername asserts the CA issues every
// tenant principal's certificate, and that it names the principal by the
// username its user record carries.
func TestTenantClientFixture_IssuesUnderTheUsername(t *testing.T) {
	const tenantID = "acme-1"
	ctx := context.Background()
	authority, err := certfixture.Open(ctx, certfixture.Config{Dir: t.TempDir(), SPIFFETrustDomain: "helpers.test"})
	require.NoError(t, err)

	for _, principal := range []string{tenantAdminPrincipal, tenantOperatorPrincipal} {
		t.Run(principal, func(t *testing.T) {
			issued, err := authority.IssueClient(ctx, tenantClientFixture(tenantID, principal))
			require.NoError(t, err)

			username := principal + "-" + tenantID
			cert := issued.Certificate
			require.Equal(t, username, cert.Subject.CommonName)
			require.Len(t, cert.URIs, 1)
			require.Equal(t, "spiffe://"+tenantID+"/user/"+username, cert.URIs[0].String())
			require.Equal(t, []string{username + "@integration.test"}, cert.EmailAddresses)
		})
	}
}

// idleConnCloseWait is how long a test waits for a client to close its idle
// connection.
const idleConnCloseWait = 10 * time.Second

// newClosedConnServer starts a login server that answers every request with a
// bearer, and returns it, its CA file and a channel that reports the first
// client connection that closed.
func newClosedConnServer(t *testing.T) (server *httptest.Server, caPath string, closed <-chan struct{}) {
	t.Helper()
	closedConn := make(chan struct{}, 1)
	handler := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"access_token":"tenant-bearer","token_type":"Bearer","expires_in":900}`))
	})
	server, caPath = newLoginServerWithConnState(t, handler, func(_ net.Conn, state http.ConnState) {
		if state != http.StateClosed {
			return
		}
		select {
		case closedConn <- struct{}{}:
		default:
		}
	})
	return server, caPath, closedConn
}

// requireConnCloses fails the test unless a client connection closes within
// idleConnCloseWait.
func requireConnCloses(t *testing.T, closed <-chan struct{}) {
	t.Helper()
	select {
	case <-closed:
	case <-time.After(idleConnCloseWait):
		t.Fatalf("the client kept its idle connection open for %s", idleConnCloseWait)
	}
}

// TestHelperLogins_CloseTheirIdleConnection asserts each login helper closes
// the connection its own client leaves idle.
func TestHelperLogins_CloseTheirIdleConnection(t *testing.T) {
	certPEM, keyPEM := newClientCertPair(t)
	dir := t.TempDir()
	certPath := filepath.Join(dir, "client.pem")
	keyPath := filepath.Join(dir, "client.key")
	require.NoError(t, os.WriteFile(certPath, certPEM, 0o600))
	require.NoError(t, os.WriteFile(keyPath, keyPEM, 0o600))

	tests := []struct {
		name  string
		login func(ctx context.Context, baseURL, caPath string) error
	}{
		{"postLoginWithCert", func(ctx context.Context, baseURL, caPath string) error {
			_, _, err := postLoginWithCert(ctx, baseURL, certPEM, keyPEM, caPath)
			return err
		}},
		{"AuthPIVFullSession", func(ctx context.Context, baseURL, caPath string) error {
			_, err := AuthPIVFullSession(ctx, baseURL, certPath, keyPath, caPath)
			return err
		}},
		{"AuthPIVContext", func(ctx context.Context, baseURL, caPath string) error {
			_, err := AuthPIVContext(ctx, baseURL, certPath, keyPath, caPath)
			return err
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			server, caPath, closed := newClosedConnServer(t)
			require.NoError(t, tt.login(context.Background(), server.URL, caPath))
			requireConnCloses(t, closed)
		})
	}
}

// TestNewHelperTransport_ClosesAnIdleConnection asserts the transport every
// helper client is built on, NewHTTPClient's included, closes a connection
// once it is idle.
func TestNewHelperTransport_ClosesAnIdleConnection(t *testing.T) {
	server, caPath, closed := newClosedConnServer(t)
	roots, err := loadCAPool(caPath)
	require.NoError(t, err)
	cert, err := tls.X509KeyPair(newClientCertPair(t))
	require.NoError(t, err)
	client := &http.Client{
		Timeout: 30 * time.Second,
		Transport: newHelperTransport(&tls.Config{
			Certificates: []tls.Certificate{cert},
			RootCAs:      roots,
			MinVersion:   tls.VersionTLS13,
		}),
	}

	resp, err := client.Get(server.URL)
	require.NoError(t, err)
	_, err = io.Copy(io.Discard, resp.Body)
	require.NoError(t, err)
	require.NoError(t, resp.Body.Close())

	requireConnCloses(t, closed)
}
