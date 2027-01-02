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
	"errors"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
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
	server := httptest.NewUnstartedServer(handler)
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

// TestEnrolledUsername pins the username the helpers enrol a user under and
// the server's 64-character limit on it.
func TestEnrolledUsername(t *testing.T) {
	const (
		stamp  = "1790000000000000000"
		tenant = "cli-role-test-" + stamp
	)
	cases := []struct {
		name       string
		principal  string
		tenantID   string
		want       string
		wantLength int
		refused    bool
	}{
		{"65 characters is refused", "cli-role-so-" + stamp, tenant, "cli-role-so-" + stamp + "-" + tenant, 65, true},
		{"60 characters is accepted", "cli-so-" + stamp, tenant, "cli-so-" + stamp + "-" + tenant, 60, false},
		{"exactly 64 characters is accepted", strings.Repeat("p", 30), strings.Repeat("t", 33), strings.Repeat("p", 30) + "-" + strings.Repeat("t", 33), 64, false},
		{"the tenant is sanitized", "so", "acme_corp.eu", "so-acme-corp-eu", 15, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			require.Len(t, tc.want, tc.wantLength, "the case's own length")

			username, err := enrolledUsername(tc.principal, tc.tenantID)

			if tc.refused {
				var tooLong *UsernameTooLongError
				require.ErrorAs(t, err, &tooLong)
				require.Equal(t, tc.want, tooLong.Username)
				require.Equal(t, tc.wantLength, tooLong.Length)
				require.ErrorContains(t, err, tc.want)
				require.ErrorContains(t, err, "65")
				require.Empty(t, username)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tc.want, username)
		})
	}
}

// TestEnrolledUsername_CheckedBeforeCertificate: an enrolment whose username
// is too long stops before the fixture CA or the server is asked for
// anything, for the tenant admin too, whose CommonName is not its username.
func TestEnrolledUsername_CheckedBeforeCertificate(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		w.WriteHeader(http.StatusBadRequest)
	}))
	t.Cleanup(server.Close)

	for _, principal := range []string{tenantAdminPrincipal, tenantSecurityOfficerPrincipal} {
		t.Run(principal, func(t *testing.T) {
			_, _, _, err := enrollTenantPIVUser(context.Background(), server.URL, strings.Repeat("t", 64), principal, "bearer")

			var tooLong *UsernameTooLongError
			require.ErrorAs(t, err, &tooLong)
			var certErr *TenantAdminCertError
			require.False(t, errors.As(err, &certErr), "refused before a certificate is asked for")
		})
	}
	require.Zero(t, requests.Load(), "the server got a request")
}
