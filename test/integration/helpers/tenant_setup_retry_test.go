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
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type fakeTimeoutError struct{}

func (fakeTimeoutError) Error() string   { return "i/o timeout" }
func (fakeTimeoutError) Timeout() bool   { return true }
func (fakeTimeoutError) Temporary() bool { return true }

const internalBody = `{"error":"internal: the request could not be completed","code":"internal"}`

func badStatus(status int, body string) error {
	return &AuthBadStatusError{URL: "https://example.test/api", Status: status, Body: body}
}

func TestLeaderLossError(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want bool
	}{
		{"503", badStatus(503, "unavailable"), true},
		{"500 internal body", badStatus(500, internalBody), true},
		{"500 not leader", badStatus(500, "service: not leader for shard 1"), true},
		{"401 not leader", badStatus(401, `{"error":"platformtoken: liveness check failed: service: not leader for shard 1, leader unknown"}`), true},
		{"wrapped 500 internal", &TenantDeleteError{TenantID: "t", Cause: badStatus(500, internalBody)}, true},
		{"deadline in AuthError", &AuthError{Op: "post", URL: "https://example.test", Cause: context.DeadlineExceeded}, true},
		{"net timeout", &AuthError{Op: "post", URL: "https://example.test", Cause: fakeTimeoutError{}}, true},
		{"nil", nil, false},
		{"404", badStatus(404, "not found"), false},
		{"409", badStatus(409, "conflict"), false},
		{"500 other body", badStatus(500, "boom"), false},
		{"401 invalid token", badStatus(401, "invalid token"), false},
		{"plain error", errors.New("something else"), false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := leaderLossError(tc.err); got != tc.want {
				t.Fatalf("leaderLossError(%v) = %v, want %v", tc.err, got, tc.want)
			}
		})
	}
}

func shrinkTenantSetupRetry(t *testing.T, window, pause time.Duration) {
	t.Helper()
	oldWindow, oldPause := tenantSetupRetryWindow, tenantSetupRetryPause
	tenantSetupRetryWindow, tenantSetupRetryPause = window, pause
	t.Cleanup(func() {
		tenantSetupRetryWindow, tenantSetupRetryPause = oldWindow, oldPause
	})
}

// fakeClock is the clock retryTenantSetup reads in a test: time moves only
// when the helper pauses, by exactly the pause.
type fakeClock struct {
	start  time.Time
	offset time.Duration
}

// elapsed is the fake time that has passed since the clock was installed.
func (c *fakeClock) elapsed() time.Duration { return c.offset }

// fakeTenantSetupClock installs a fake clock for tenantSetupNow and
// tenantSetupSleep until the test ends. A pause returns at once, after
// moving the clock forward by its length, so no assertion depends on the
// scheduler.
func fakeTenantSetupClock(t *testing.T) *fakeClock {
	t.Helper()
	c := &fakeClock{start: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)}
	oldNow, oldSleep := tenantSetupNow, tenantSetupSleep
	tenantSetupNow = func() time.Time { return c.start.Add(c.offset) }
	tenantSetupSleep = func(ctx context.Context, d time.Duration) error {
		c.offset += d
		return ctx.Err()
	}
	t.Cleanup(func() { tenantSetupNow, tenantSetupSleep = oldNow, oldSleep })
	return c
}

func TestTenantSetupRetry(t *testing.T) {
	shrinkTenantSetupRetry(t, 2*time.Second, 10*time.Millisecond)

	t.Run("recovers after leader loss", func(t *testing.T) {
		calls := 0
		err := retryTenantSetup(context.Background(), "provision", "t1", func() error {
			calls++
			if calls <= 2 {
				return badStatus(500, internalBody)
			}
			return nil
		})
		if err != nil {
			t.Fatalf("err = %v, want nil", err)
		}
		if calls != 3 {
			t.Fatalf("calls = %d, want 3", calls)
		}
	})

	t.Run("other error fails at once", func(t *testing.T) {
		calls := 0
		want := badStatus(404, "not found")
		err := retryTenantSetup(context.Background(), "delete", "t2", func() error {
			calls++
			return want
		})
		if err != want {
			t.Fatalf("err = %v, want %v", err, want)
		}
		if calls != 1 {
			t.Fatalf("calls = %d, want 1", calls)
		}
	})

	t.Run("window ends with last error", func(t *testing.T) {
		// A pause longer than what is left of the window: the second
		// failure comes 250ms in, with 50ms of the window left, so no
		// third call may start and the helper returns when the window ends.
		window := 300 * time.Millisecond
		shrinkTenantSetupRetry(t, window, 250*time.Millisecond)
		clock := fakeTenantSetupClock(t)
		calls := 0
		err := retryTenantSetup(context.Background(), "provision", "t3", func() error {
			calls++
			return badStatus(503, "unavailable")
		})
		elapsed := clock.elapsed()
		var bad *AuthBadStatusError
		if !errors.As(err, &bad) || bad.Status != 503 {
			t.Fatalf("err = %v, want the 503", err)
		}
		if calls != 2 {
			t.Fatalf("calls = %d, want 2: no call may start after the window", calls)
		}
		if elapsed < window {
			t.Fatalf("returned after %v of fake time, before the window ended", elapsed)
		}
		if elapsed > window {
			t.Fatalf("returned after %v of fake time, past the %v window", elapsed, window)
		}
	})

	t.Run("cancelled ctx stops retrying", func(t *testing.T) {
		shrinkTenantSetupRetry(t, 2*time.Second, 500*time.Millisecond)
		ctx, cancel := context.WithCancel(context.Background())
		calls := 0
		start := time.Now()
		err := retryTenantSetup(ctx, "delete", "t4", func() error {
			calls++
			cancel()
			return badStatus(503, "unavailable")
		})
		var bad *AuthBadStatusError
		if !errors.As(err, &bad) || bad.Status != 503 {
			t.Fatalf("err = %v, want the 503", err)
		}
		if calls != 1 {
			t.Fatalf("calls = %d, want 1", calls)
		}
		if elapsed := time.Since(start); elapsed > time.Second {
			t.Fatalf("waited %v after ctx was cancelled", elapsed)
		}
	})
}

// tenantServer starts a TLS server that answers each request to path with
// the next of replies (the last one repeats), counts the requests, and makes
// NewHTTPClient trust it for the test.
func tenantServer(t *testing.T, method, path string, replies ...func(http.ResponseWriter)) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	var calls atomic.Int32
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != method || r.URL.Path != path {
			http.Error(w, "unexpected "+r.Method+" "+r.URL.Path, http.StatusTeapot)
			return
		}
		n := int(calls.Add(1))
		if n > len(replies) {
			n = len(replies)
		}
		replies[n-1](w)
	}))
	t.Cleanup(srv.Close)

	pool := x509.NewCertPool()
	pool.AddCert(srv.Certificate())
	integrationCAOnce.Do(func() {})
	oldPool, oldErr := integrationCAPool, integrationCAErr
	integrationCAPool, integrationCAErr = pool, nil
	t.Cleanup(func() { integrationCAPool, integrationCAErr = oldPool, oldErr })
	return srv, &calls
}

func reply(status int, body string) func(http.ResponseWriter) {
	return func(w http.ResponseWriter) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}
}

func TestProvisionTenantRetriesLeaderLoss(t *testing.T) {
	shrinkTenantSetupRetry(t, 2*time.Second, 10*time.Millisecond)
	const path = "/api/v1/tenants/t1/provision"

	t.Run("retries until the provision succeeds", func(t *testing.T) {
		// The successful reply carries no admin cert, so the helper stops
		// at decoding it: that step is reached only once the provision
		// call itself succeeded after the leader-loss replies.
		srv, calls := tenantServer(t, http.MethodPost, path,
			reply(http.StatusInternalServerError, internalBody),
			reply(http.StatusServiceUnavailable, `{"error":"unavailable"}`),
			reply(http.StatusOK, `{}`))
		_, err := ProvisionTenant(context.Background(), srv.URL, "t1", "system-token")
		var perr *TenantProvisionError
		if !errors.As(err, &perr) || perr.Step != "decode provision response" {
			t.Fatalf("err = %v, want the decode step after a successful provision", err)
		}
		var missing *MissingAdminCertError
		if !errors.As(err, &missing) {
			t.Fatalf("err = %v, want MissingAdminCertError", err)
		}
		if got := calls.Load(); got != 3 {
			t.Fatalf("provision requests = %d, want 3", got)
		}
	})

	t.Run("other status fails at once", func(t *testing.T) {
		srv, calls := tenantServer(t, http.MethodPost, path,
			reply(http.StatusConflict, `{"error":"tenant exists"}`))
		_, err := ProvisionTenant(context.Background(), srv.URL, "t1", "system-token")
		var perr *TenantProvisionError
		if !errors.As(err, &perr) || perr.Step != "provision" {
			t.Fatalf("err = %v, want the provision step", err)
		}
		var bad *AuthBadStatusError
		if !errors.As(err, &bad) || bad.Status != http.StatusConflict {
			t.Fatalf("err = %v, want the 409", err)
		}
		if got := calls.Load(); got != 1 {
			t.Fatalf("provision requests = %d, want 1", got)
		}
	})
}

func TestDeleteTenantRetriesLeaderLoss(t *testing.T) {
	shrinkTenantSetupRetry(t, 2*time.Second, 10*time.Millisecond)
	const path = "/api/v1/tenants/t1"

	t.Run("retries until the delete succeeds", func(t *testing.T) {
		srv, calls := tenantServer(t, http.MethodDelete, path,
			reply(http.StatusInternalServerError, `{"error":"service: not leader for shard 1"}`),
			reply(http.StatusUnauthorized, `{"error":"platformtoken: liveness check failed: service: not leader for shard 1"}`),
			reply(http.StatusNoContent, ``))
		if err := DeleteTenant(context.Background(), srv.URL, "t1", "system-token"); err != nil {
			t.Fatalf("err = %v, want nil", err)
		}
		if got := calls.Load(); got != 3 {
			t.Fatalf("delete requests = %d, want 3", got)
		}
	})

	t.Run("other status fails at once", func(t *testing.T) {
		srv, calls := tenantServer(t, http.MethodDelete, path,
			reply(http.StatusForbidden, `{"error":"forbidden"}`))
		err := DeleteTenant(context.Background(), srv.URL, "t1", "system-token")
		var derr *TenantDeleteError
		if !errors.As(err, &derr) {
			t.Fatalf("err = %v, want TenantDeleteError", err)
		}
		var bad *AuthBadStatusError
		if !errors.As(err, &bad) || bad.Status != http.StatusForbidden {
			t.Fatalf("err = %v, want the 403", err)
		}
		if got := calls.Load(); got != 1 {
			t.Fatalf("delete requests = %d, want 1", got)
		}
	})
}

// shrinkTenantSetupRequestTimeout sets the per-attempt timeout until the
// test ends.
func shrinkTenantSetupRequestTimeout(t *testing.T, d time.Duration) {
	t.Helper()
	old := tenantSetupRequestTimeout
	tenantSetupRequestTimeout = d
	t.Cleanup(func() { tenantSetupRequestTimeout = old })
}

// slowReply writes 200 only after d, past a shrunk per-attempt timeout.
func slowReply(d time.Duration) func(http.ResponseWriter) {
	return func(w http.ResponseWriter) {
		time.Sleep(d)
		w.WriteHeader(http.StatusOK)
	}
}

func TestTenantSetupBudgetCoversWindow(t *testing.T) {
	if got, min := tenantSetupBudget(), tenantSetupRetryWindow+tenantSetupRequestTimeout; got <= min {
		t.Fatalf("tenantSetupBudget() = %v, want more than the window plus one request timeout (%v)", got, min)
	}
}

func TestTenantSetupRecoversFromRequestTimeout(t *testing.T) {
	shrinkTenantSetupRetry(t, 2*time.Second, 10*time.Millisecond)
	shrinkTenantSetupRequestTimeout(t, 100*time.Millisecond)

	t.Run("provision", func(t *testing.T) {
		const path = "/api/v1/tenants/t1/provision"
		srv, calls := tenantServer(t, http.MethodPost, path,
			slowReply(300*time.Millisecond),
			reply(http.StatusOK, `{}`))
		ctx, cancel := context.WithTimeout(context.Background(), tenantSetupBudget())
		defer cancel()
		_, err := ProvisionTenant(ctx, srv.URL, "t1", "system-token")
		var perr *TenantProvisionError
		if !errors.As(err, &perr) || perr.Step != "decode provision response" {
			t.Fatalf("err = %v, want the decode step after a successful provision", err)
		}
		var missing *MissingAdminCertError
		if !errors.As(err, &missing) {
			t.Fatalf("err = %v, want MissingAdminCertError", err)
		}
		if got := calls.Load(); got != 2 {
			t.Fatalf("provision requests = %d, want 2", got)
		}
	})

	t.Run("delete", func(t *testing.T) {
		const path = "/api/v1/tenants/t1"
		srv, calls := tenantServer(t, http.MethodDelete, path,
			slowReply(300*time.Millisecond),
			reply(http.StatusNoContent, ``))
		ctx, cancel := context.WithTimeout(context.Background(), tenantSetupBudget())
		defer cancel()
		if err := DeleteTenant(ctx, srv.URL, "t1", "system-token"); err != nil {
			t.Fatalf("err = %v, want nil", err)
		}
		if got := calls.Load(); got != 2 {
			t.Fatalf("delete requests = %d, want 2", got)
		}
	})
}

// provisionDeleteServer serves the provision route with provisions in turn
// (the last repeats), answers every delete of the tenant with 204 and counts
// the deletes, so a test can check that provisioning never deletes a tenant.
func provisionDeleteServer(t *testing.T, provisions ...func(http.ResponseWriter)) (srvURL string, posts, deletes *atomic.Int32) {
	t.Helper()
	const provisionPath, deletePath = "/api/v1/tenants/t1/provision", "/api/v1/tenants/t1"
	srv, calls := tenantServer(t, http.MethodPost, provisionPath, provisions...)
	var dels atomic.Int32
	inner := srv.Config.Handler
	srv.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodDelete && r.URL.Path == deletePath {
			dels.Add(1)
			w.WriteHeader(http.StatusNoContent)
			return
		}
		inner.ServeHTTP(w, r)
	})
	return srv.URL, calls, &dels
}

func TestProvisionTenantConflictAfterLeaderLoss(t *testing.T) {
	shrinkTenantSetupRetry(t, 2*time.Second, 10*time.Millisecond)

	t.Run("a conflict after leader loss is returned and deletes nothing", func(t *testing.T) {
		url, posts, deletes := provisionDeleteServer(t,
			reply(http.StatusInternalServerError, internalBody),
			reply(http.StatusConflict, `{"error":"tenant already exists"}`))
		ctx, cancel := context.WithTimeout(context.Background(), tenantSetupBudget())
		defer cancel()
		_, err := ProvisionTenant(ctx, url, "t1", "system-token")
		var perr *TenantProvisionError
		if !errors.As(err, &perr) || perr.Step != "provision" {
			t.Fatalf("err = %v, want a TenantProvisionError in the provision step", err)
		}
		var bad *AuthBadStatusError
		if !errors.As(err, &bad) || bad.Status != http.StatusConflict {
			t.Fatalf("err = %v, want a 409 AuthBadStatusError", err)
		}
		if got := posts.Load(); got != 2 {
			t.Fatalf("provision requests = %d, want 2", got)
		}
		if got := deletes.Load(); got != 0 {
			t.Fatalf("delete requests = %d, want 0", got)
		}
	})

	t.Run("a first-attempt conflict fails at once", func(t *testing.T) {
		url, posts, deletes := provisionDeleteServer(t,
			reply(http.StatusConflict, `{"error":"tenant already exists"}`))
		ctx, cancel := context.WithTimeout(context.Background(), tenantSetupBudget())
		defer cancel()
		_, err := ProvisionTenant(ctx, url, "t1", "system-token")
		var bad *AuthBadStatusError
		if !errors.As(err, &bad) || bad.Status != http.StatusConflict {
			t.Fatalf("err = %v, want the 409", err)
		}
		if got := posts.Load(); got != 1 {
			t.Fatalf("provision requests = %d, want 1", got)
		}
		if got := deletes.Load(); got != 0 {
			t.Fatalf("delete requests = %d, want 0", got)
		}
	})
}

// provisionLoginServer serves the tenant provision and the admin PIV login
// endpoints, replaying provisions and logins in order (the last reply
// repeats) and counting each path's requests. A nil provision reply is a
// success: the server signs the request's admin CSR with a test CA and
// answers with the certificate. The CA is published through
// QUICBAAS_TEST_PIV_CA so the login helper can load its root pool.
func provisionLoginServer(t *testing.T, provisionDelay time.Duration, provisions, logins []func(http.ResponseWriter)) (srv *httptest.Server, provisionCalls, loginCalls *atomic.Int32) {
	t.Helper()
	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate CA key: %v", err)
	}
	caTmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "test PIV CA"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		IsCA:                  true,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageCertSign,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, caTmpl, caTmpl, &caKey.PublicKey, caKey)
	if err != nil {
		t.Fatalf("create CA cert: %v", err)
	}
	caCert, err := x509.ParseCertificate(caDER)
	if err != nil {
		t.Fatalf("parse CA cert: %v", err)
	}
	caFile := filepath.Join(t.TempDir(), "piv-ca.pem")
	if err := os.WriteFile(caFile, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caDER}), 0o600); err != nil {
		t.Fatalf("write CA file: %v", err)
	}
	t.Setenv("QUICBAAS_TEST_PIV_CA", caFile)
	// The provision POST goes through the integration HTTP client, which
	// loads its CA once; pin it here as tenantServer does so the result
	// does not depend on whether an earlier test loaded it.
	caPool := x509.NewCertPool()
	caPool.AddCert(caCert)
	integrationCAOnce.Do(func() {})
	oldPool, oldErr := integrationCAPool, integrationCAErr
	integrationCAPool, integrationCAErr = caPool, nil
	t.Cleanup(func() { integrationCAPool, integrationCAErr = oldPool, oldErr })

	signCSR := func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			CSRPEM string `json:"admin_csr_pem"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, "decode body: "+err.Error(), http.StatusBadRequest)
			return
		}
		block, _ := pem.Decode([]byte(req.CSRPEM))
		if block == nil {
			http.Error(w, "no CSR PEM", http.StatusBadRequest)
			return
		}
		csr, err := x509.ParseCertificateRequest(block.Bytes)
		if err != nil {
			http.Error(w, "parse CSR: "+err.Error(), http.StatusBadRequest)
			return
		}
		tmpl := &x509.Certificate{
			SerialNumber: big.NewInt(2),
			Subject:      csr.Subject,
			NotBefore:    time.Now().Add(-time.Hour),
			NotAfter:     time.Now().Add(time.Hour),
			KeyUsage:     x509.KeyUsageDigitalSignature,
			ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
		}
		der, err := x509.CreateCertificate(rand.Reader, tmpl, caCert, csr.PublicKey, caKey)
		if err != nil {
			http.Error(w, "sign CSR: "+err.Error(), http.StatusInternalServerError)
			return
		}
		out, err := json.Marshal(map[string]string{
			"admin_cert_pem": string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})),
		})
		if err != nil {
			http.Error(w, "encode reply: "+err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(out)
	}

	pick := func(replies []func(http.ResponseWriter), n int) func(http.ResponseWriter) {
		if n > len(replies) {
			n = len(replies)
		}
		return replies[n-1]
	}

	provisionCalls, loginCalls = new(atomic.Int32), new(atomic.Int32)
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/api/v1/tenants/") && strings.HasSuffix(r.URL.Path, "/provision"):
			if rep := pick(provisions, int(provisionCalls.Add(1))); rep != nil {
				rep(w)
				return
			}
			time.Sleep(provisionDelay)
			signCSR(w, r)
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/iam/login/piv":
			pick(logins, int(loginCalls.Add(1)))(w)
		default:
			http.Error(w, "unexpected "+r.Method+" "+r.URL.Path, http.StatusTeapot)
		}
	}))
	t.Cleanup(srv.Close)
	return srv, provisionCalls, loginCalls
}

func TestProvisionTenantRecoversFromLoginLeaderLoss(t *testing.T) {
	shrinkTenantSetupRetry(t, 2*time.Second, 10*time.Millisecond)
	srv, provisions, logins := provisionLoginServer(t, 0,
		[]func(http.ResponseWriter){nil},
		[]func(http.ResponseWriter){
			reply(http.StatusServiceUnavailable, `{"error":"unavailable"}`),
			reply(http.StatusOK, `{"access_token":"tok","expires_in":60}`),
		})
	tenant, err := ProvisionTenant(context.Background(), srv.URL, "t1", "system-token")
	if err != nil {
		t.Fatalf("ProvisionTenant = %v, want success after the login 503", err)
	}
	if tenant.AdminBearer != "tok" {
		t.Errorf("AdminBearer = %q, want %q", tenant.AdminBearer, "tok")
	}
	if len(tenant.AdminCertPEM) == 0 || len(tenant.AdminKeyPEM) == 0 {
		t.Errorf("admin credentials missing: cert %d bytes, key %d bytes", len(tenant.AdminCertPEM), len(tenant.AdminKeyPEM))
	}
	if got := provisions.Load(); got != 1 {
		t.Errorf("provision requests = %d, want 1", got)
	}
	if got := logins.Load(); got != 2 {
		t.Errorf("login requests = %d, want 2", got)
	}
}

func TestProvisionTenantLoginFailureNeverReprovisions(t *testing.T) {
	shrinkTenantSetupRetry(t, 2*time.Second, 10*time.Millisecond)
	srv, provisions, logins := provisionLoginServer(t, 0,
		[]func(http.ResponseWriter){nil},
		[]func(http.ResponseWriter){
			reply(http.StatusServiceUnavailable, `{"error":"unavailable"}`),
			reply(http.StatusUnauthorized, `{"error":"unauthorized"}`),
		})
	_, err := ProvisionTenant(context.Background(), srv.URL, "t1", "system-token")
	var perr *TenantProvisionError
	if !errors.As(err, &perr) || perr.Step != "admin PIV login" {
		t.Fatalf("err = %v, want the admin PIV login step", err)
	}
	var bad *AuthBadStatusError
	if !errors.As(err, &bad) || bad.Status != http.StatusUnauthorized {
		t.Fatalf("err = %v, want the 401", err)
	}
	if got := provisions.Load(); got != 1 {
		t.Errorf("provision requests = %d, want 1", got)
	}
	if got := logins.Load(); got != 2 {
		t.Errorf("login requests = %d, want 2", got)
	}
}

// slowLogin answers a PIV login with a bearer after d.
func slowLogin(d time.Duration) func(http.ResponseWriter) {
	return func(w http.ResponseWriter) {
		time.Sleep(d)
		reply(http.StatusOK, `{"access_token":"tok","expires_in":60}`)(w)
	}
}

func TestProvisionTenantLoginGetsFreshRequestTimeout(t *testing.T) {
	shrinkTenantSetupRetry(t, 5*time.Second, 10*time.Millisecond)
	shrinkTenantSetupRequestTimeout(t, 400*time.Millisecond)

	t.Run("slow provision then slow login", func(t *testing.T) {
		// The provision uses most of one request timeout and the login
		// most of another: together they exceed one timeout.
		srv, provisions, logins := provisionLoginServer(t, 300*time.Millisecond,
			[]func(http.ResponseWriter){nil},
			[]func(http.ResponseWriter){slowLogin(300 * time.Millisecond)})
		tenant, err := ProvisionTenant(context.Background(), srv.URL, "t1", "system-token")
		if err != nil {
			t.Fatalf("ProvisionTenant = %v, want success", err)
		}
		if tenant.AdminBearer != "tok" {
			t.Errorf("AdminBearer = %q, want %q", tenant.AdminBearer, "tok")
		}
		if got := provisions.Load(); got != 1 {
			t.Errorf("provision requests = %d, want 1", got)
		}
		if got := logins.Load(); got != 1 {
			t.Errorf("login requests = %d, want 1", got)
		}
	})

	t.Run("login timeout retried with the same credentials", func(t *testing.T) {
		srv, provisions, logins := provisionLoginServer(t, 300*time.Millisecond,
			[]func(http.ResponseWriter){nil},
			[]func(http.ResponseWriter){
				slowLogin(time.Second),
				reply(http.StatusOK, `{"access_token":"tok","expires_in":60}`),
			})
		ctx, cancel := context.WithTimeout(context.Background(), tenantSetupBudget())
		defer cancel()
		tenant, err := ProvisionTenant(ctx, srv.URL, "t1", "system-token")
		if err != nil {
			t.Fatalf("ProvisionTenant = %v, want success after the login timeout", err)
		}
		if tenant.AdminBearer != "tok" || len(tenant.AdminCertPEM) == 0 || len(tenant.AdminKeyPEM) == 0 {
			t.Errorf("tenant = bearer %q, cert %d bytes, key %d bytes; want the provisioned credentials",
				tenant.AdminBearer, len(tenant.AdminCertPEM), len(tenant.AdminKeyPEM))
		}
		if got := provisions.Load(); got != 1 {
			t.Errorf("provision requests = %d, want 1", got)
		}
		if got := logins.Load(); got != 2 {
			t.Errorf("login requests = %d, want 2", got)
		}
	})
}
