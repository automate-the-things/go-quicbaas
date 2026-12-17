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
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// fakeTenantSetupServer answers the calls a tenant fixture makes: the PIV
// login (system admin and tenant admin alike) and the provision POST. The
// first loginUnavailable logins answer the auth path's store-unavailable
// 503, and the first provisionUnavailable provisions the
// leader_not_available 503; every later call succeeds.
type fakeTenantSetupServer struct {
	loginUnavailable     int32
	provisionUnavailable int32

	logins     atomic.Int32
	provisions atomic.Int32

	caCert *x509.Certificate
	caKey  *ecdsa.PrivateKey
}

func (f *fakeTenantSetupServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch {
	case r.Method == http.MethodPost && r.URL.Path == "/api/v1/iam/login/piv":
		if f.logins.Add(1) <= f.loginUnavailable {
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`{"error":"auth/middleware: user store unavailable: not leader for shard 3, leader unknown"}`))
			return
		}
		_, _ = w.Write([]byte(`{"access_token":"bearer","expires_in":900}`))
	case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/provision"):
		if f.provisions.Add(1) <= f.provisionUnavailable {
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`{"code":"leader_not_available","error":"no leader for shard 3"}`))
			return
		}
		var req struct {
			AdminCSRPEM string `json:"admin_csr_pem"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		certPEM, err := f.sign([]byte(req.AdminCSRPEM))
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]string{"admin_cert_pem": string(certPEM)})
	default:
		http.NotFound(w, r)
	}
}

// sign issues the tenant admin's certificate for the CSR the provision
// request carries, so the admin PIV login that follows has a usable pair.
func (f *fakeTenantSetupServer) sign(csrPEM []byte) ([]byte, error) {
	block, _ := pem.Decode(csrPEM)
	if block == nil {
		return nil, fmt.Errorf("admin_csr_pem is not PEM")
	}
	csr, err := x509.ParseCertificateRequest(block.Bytes)
	if err != nil {
		return nil, err
	}
	template := &x509.Certificate{
		SerialNumber: big.NewInt(2),
		Subject:      csr.Subject,
		NotBefore:    time.Now().Add(-time.Minute),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, template, f.caCert, csr.PublicKey, f.caKey)
	if err != nil {
		return nil, err
	}
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), nil
}

// startFakeTenantSetupServer serves f over TLS and points the real fixture
// clients at it: postJSON's client (NewHTTPClient, with its
// LeaderRetryTransport) trusts it, and the PIV logins present a throwaway
// system-admin pair and trust it through the QUICBAAS_TEST_PIV_* files.
func startFakeTenantSetupServer(t *testing.T, f *fakeTenantSetupServer) string {
	t.Helper()
	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	caTemplate := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "fake tenant CA"},
		NotBefore:             time.Now().Add(-time.Minute),
		NotAfter:              time.Now().Add(time.Hour),
		KeyUsage:              x509.KeyUsageCertSign,
		BasicConstraintsValid: true,
		IsCA:                  true,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, caTemplate, caTemplate, &caKey.PublicKey, caKey)
	require.NoError(t, err)
	f.caCert, err = x509.ParseCertificate(caDER)
	require.NoError(t, err)
	f.caKey = caKey

	srv := httptest.NewTLSServer(f)
	t.Cleanup(srv.Close)
	trustOnlyForTest(t, srv.Certificate())

	dir := t.TempDir()
	certPEM, keyPEM := newClientCertPair(t)
	write := func(name string, data []byte) string {
		path := filepath.Join(dir, name)
		require.NoError(t, os.WriteFile(path, data, 0o600))
		return path
	}
	t.Setenv("QUICBAAS_TEST_PIV_CERT", write("admin.crt", certPEM))
	t.Setenv("QUICBAAS_TEST_PIV_KEY", write("admin.key", keyPEM))
	t.Setenv("QUICBAAS_TEST_PIV_CA", write("ca.crt",
		pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw})))
	return srv.URL
}

// lineLog collects the lines a retry logger is given.
type lineLog struct {
	mu    sync.Mutex
	lines []string
}

func (l *lineLog) logf(format string, args ...any) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.lines = append(l.lines, fmt.Sprintf(format, args...))
}

func (l *lineLog) matching(subs ...string) []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	var out []string
	for _, line := range l.lines {
		if containsAll(line, subs...) {
			out = append(out, line)
		}
	}
	return out
}

func containsAll(s string, subs ...string) bool {
	for _, sub := range subs {
		if !strings.Contains(s, sub) {
			return false
		}
	}
	return true
}

// TestProvisionTenant_LogsLeaderRetryTransportResends pins that a
// leader-election 503 the provisioning HTTP client's LeaderRetryTransport
// resends below retryUnavailable is still logged: the provision POST runs
// twice, retryUnavailable sees one attempt, and the transport's resend is
// the line that names it.
func TestProvisionTenant_LogsLeaderRetryTransportResends(t *testing.T) {
	fake := &fakeTenantSetupServer{provisionUnavailable: 1}
	baseURL := startFakeTenantSetupServer(t, fake)

	var log lineLog
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	ctx = withRetryLog(ctx, log.logf)

	tenant, err := ProvisionTenant(ctx, baseURL, "t-leader", "system-bearer")
	require.NoError(t, err)
	require.Equal(t, "bearer", tenant.AdminBearer)
	require.Equal(t, int32(2), fake.provisions.Load(), "provision POSTs")

	resends := log.matching("POST /api/v1/tenants/t-leader/provision", "leader retry 1", "503", "leader_not_available")
	require.Len(t, resends, 1, "transport resend lines in %q", log.lines)
	require.Empty(t, log.matching("provision: attempt"),
		"retryUnavailable saw the 503 the transport consumed: %q", log.lines)
}

// TestProvisionTenantLogged_LogsEveryRetry pins the shared fixtures' setup
// path: ProvisionTenantLogged attaches the caller's logger, so the system
// admin login's 503 (retried by retryUnavailable) and the provision POST's
// leader-election 503 (resent by LeaderRetryTransport) are both logged under
// the tenant, with each step's time.
func TestProvisionTenantLogged_LogsEveryRetry(t *testing.T) {
	fake := &fakeTenantSetupServer{loginUnavailable: 1, provisionUnavailable: 1}
	baseURL := startFakeTenantSetupServer(t, fake)

	var log lineLog
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	tenant, err := ProvisionTenantLogged(ctx, baseURL, "t-shared", log.logf)
	require.NoError(t, err)
	require.Equal(t, "t-shared", tenant.TenantID)

	for _, want := range [][]string{
		{"tenant t-shared: system admin login: attempt 1 got 503", "leader unknown"},
		{"tenant t-shared: POST /api/v1/tenants/t-shared/provision: leader retry 1 got 503", "leader_not_available"},
		{"tenant t-shared: system admin login took"},
		{"tenant t-shared: provision and first admin login took"},
	} {
		require.Len(t, log.matching(want...), 1, "lines matching %q in %q", want, log.lines)
	}
}
