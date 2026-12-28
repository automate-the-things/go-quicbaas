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
	"errors"
	"fmt"
	"io"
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

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeTenantSetupServer answers the calls a tenant fixture makes: the PIV
// login (system admin and tenant admin alike) and the provision POST. The
// first loginUnavailable logins answer the auth path's store-unavailable
// 503, and the first provisionUnavailable provisions the
// leader_not_available 503. Once a provision has succeeded, the first
// adminLoginUnavailable logins (the tenant admin's) answer a 503 of their own,
// naming shard 7, so a test can tell that step's retry line from the system
// admin's. Every later call succeeds.
// adminLoginUnavailableBody is the 503 the fake answers the tenant admin's
// first PIV logins with: the auth path's store-unavailable answer, for a
// shard the system admin's 503 does not name.
const adminLoginUnavailableBody = `{"error":"auth/middleware: user store unavailable: not leader for shard 7, leader unknown"}`

type fakeTenantSetupServer struct {
	loginUnavailable      int32
	provisionUnavailable  int32
	adminLoginUnavailable int32
	// loginRefused is the status every login is refused with, when it is set.
	loginRefused int

	logins      atomic.Int32
	provisions  atomic.Int32
	provisioned atomic.Bool
	adminLogins atomic.Int32

	// clusterStatus is the body of GET /api/v1/cluster/status; when it is
	// empty the route answers 404.
	clusterStatus string
	// requests holds "METHOD host path" of every request, so a fake served
	// at several addresses tells which of them each request went to.
	requests lineLog

	caCert *x509.Certificate
	caKey  *ecdsa.PrivateKey
}

func (f *fakeTenantSetupServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.requests.logf("%s %s %s", r.Method, r.Host, r.URL.Path)
	switch {
	case r.Method == http.MethodGet && r.URL.Path == "/api/v1/cluster/status" && f.clusterStatus != "":
		_, _ = w.Write([]byte(f.clusterStatus))
	case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/api/v1/tenants/"):
		w.WriteHeader(http.StatusNoContent)
	case r.Method == http.MethodPost && r.URL.Path == "/api/v1/iam/login/piv":
		if f.provisioned.Load() && f.adminLogins.Add(1) <= f.adminLoginUnavailable {
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(adminLoginUnavailableBody))
			return
		}
		logins := f.logins.Add(1)
		if f.loginRefused != 0 {
			w.WriteHeader(f.loginRefused)
			return
		}
		if logins <= f.loginUnavailable {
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
		f.provisioned.Store(true)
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

// A node that has just become ready can answer a login with 503: AuthPIV tries
// again until the login works.
func TestAuthPIV_RetriesALoginAnswered503(t *testing.T) {
	f := &fakeTenantSetupServer{loginUnavailable: 2}
	require.Equal(t, "bearer", AuthPIV(t, startFakeTenantSetupServer(t, f)))
	require.EqualValues(t, 3, f.logins.Load())
}

// A refused login is an answer, not a node that is still starting: the login
// AuthPIV makes fails at the first one.
func TestAuthSystemAdminContext_RefusedLoginFailsAtOnce(t *testing.T) {
	for _, status := range []int{http.StatusUnauthorized, http.StatusForbidden} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			f := &fakeTenantSetupServer{loginRefused: status}
			_, err := AuthSystemAdminContext(t.Context(), startFakeTenantSetupServer(t, f))
			var bad *AuthBadStatusError
			require.ErrorAs(t, err, &bad)
			require.Equal(t, status, bad.Status)
			require.EqualValues(t, 1, f.logins.Load())
		})
	}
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
// admin login's 503 (retried by retryUnavailable), the provision POST's
// leader-election 503 (resent by LeaderRetryTransport) and the tenant admin
// PIV login's own 503 after provisioning (retried by retryUnavailable) are
// all logged under the tenant, with each step's time.
func TestProvisionTenantLogged_LogsEveryRetry(t *testing.T) {
	fake := &fakeTenantSetupServer{loginUnavailable: 1, provisionUnavailable: 1, adminLoginUnavailable: 1}
	baseURL := startFakeTenantSetupServer(t, fake)

	var log lineLog
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	tenant, err := ProvisionTenantLogged(ctx, baseURL, "t-shared", log.logf)
	require.NoError(t, err)
	require.Equal(t, "t-shared", tenant.TenantID)
	require.Equal(t, int32(2), fake.adminLogins.Load(), "tenant admin PIV logins")

	// The tenant admin's retry line names the tenant, its own step, the
	// attempt, the status and the response's reason (shard 7, which only
	// that step's 503 carries).
	adminRetries := log.matching("tenant t-shared: admin PIV login: attempt 1 got 503", "not leader for shard 7, leader unknown")
	require.Len(t, adminRetries, 1, "tenant admin PIV login retry lines in %q", log.lines)
	require.Empty(t, log.matching("system admin login", "shard 7"),
		"the tenant admin's 503 was logged under the system admin step: %q", log.lines)

	for _, want := range [][]string{
		{"tenant t-shared: system admin login: attempt 1 got 503", "leader unknown"},
		{"tenant t-shared: POST /api/v1/tenants/t-shared/provision: leader retry 1 got 503", "leader_not_available"},
		{"tenant t-shared: system admin login took"},
		{"tenant t-shared: provision and first admin login took"},
	} {
		require.Len(t, log.matching(want...), 1, "lines matching %q in %q", want, log.lines)
	}
}

// TestLeaderRetryTransport_LogsOnlyDispatchedResends pins that the transport
// reports a resend only when it makes one: a setup deadline that expires
// during the backoff, or a body that cannot be rebuilt, returns the 503
// without a second request and without a "leader retry" line.
func TestLeaderRetryTransport_LogsOnlyDispatchedResends(t *testing.T) {
	const (
		url         = "http://cluster.test/api/v1/tenants/t1/provision"
		created     = `{"created":true}`
		requestBody = `{"admin_csr_pem":"x"}`
	)
	newReq := func(t *testing.T, ctx context.Context, log *lineLog) *http.Request {
		t.Helper()
		req, err := http.NewRequestWithContext(withRetryLog(ctx, log.logf), http.MethodPost, url, strings.NewReader(requestBody))
		require.NoError(t, err)
		return req
	}

	t.Run("deadline_expires_during_backoff", func(t *testing.T) {
		var log lineLog
		base := &leaderRetryTransport{responses: []leaderRetryResponse{
			{http.StatusServiceUnavailable, authLeaderUnknown},
			{http.StatusOK, created},
		}}
		ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
		defer cancel()
		rt := &LeaderRetryTransport{Base: base, Retries: 3, Wait: time.Minute}
		resp, err := rt.RoundTrip(newReq(t, ctx, &log))
		require.NoError(t, err)
		defer func() { _ = resp.Body.Close() }()
		assert.Equal(t, http.StatusServiceUnavailable, resp.StatusCode)
		assert.Len(t, base.requests, 1, "requests sent")
		assert.Empty(t, log.matching("leader retry"), "resend lines in %q", log.lines)
	})

	t.Run("body_rebuild_fails", func(t *testing.T) {
		var log lineLog
		base := &leaderRetryTransport{responses: []leaderRetryResponse{
			{http.StatusServiceUnavailable, authLeaderUnknown},
			{http.StatusOK, created},
		}}
		req := newReq(t, context.Background(), &log)
		req.GetBody = func() (io.ReadCloser, error) { return nil, errors.New("body gone") }
		rt := &LeaderRetryTransport{Base: base, Retries: 3, Wait: 0}
		resp, err := rt.RoundTrip(req)
		require.NoError(t, err)
		defer func() { _ = resp.Body.Close() }()
		assert.Equal(t, http.StatusServiceUnavailable, resp.StatusCode)
		assert.Len(t, base.requests, 1, "requests sent")
		assert.Empty(t, log.matching("leader retry"), "resend lines in %q", log.lines)
	})

	t.Run("resend_is_logged_once_per_request", func(t *testing.T) {
		var log lineLog
		base := &leaderRetryTransport{responses: []leaderRetryResponse{
			{http.StatusServiceUnavailable, authLeaderUnknown},
			{http.StatusOK, created},
		}}
		rt := &LeaderRetryTransport{Base: base, Retries: 3, Wait: 0}
		resp, err := rt.RoundTrip(newReq(t, context.Background(), &log))
		require.NoError(t, err)
		defer func() { _ = resp.Body.Close() }()
		assert.Equal(t, http.StatusOK, resp.StatusCode)
		assert.Len(t, base.requests, 2, "requests sent")
		assert.Len(t, log.matching("POST /api/v1/tenants/t1/provision: leader retry 1 got 503", "leader unknown"), 1,
			"resend lines in %q", log.lines)
		assert.Len(t, log.lines, len(base.requests)-1, "one line per resend: %q", log.lines)
	})
}
