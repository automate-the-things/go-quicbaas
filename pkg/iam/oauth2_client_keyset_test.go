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

package iam

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	dberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
)

// keySetServer is a client's own https server for its JWK Set.
type keySetServer struct {
	*httptest.Server
	reads atomic.Int32

	mu     sync.Mutex
	status int
	body   string
}

func newKeySetServer(t *testing.T, body string) *keySetServer {
	t.Helper()
	s := &keySetServer{status: http.StatusOK, body: body}
	s.Server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.reads.Add(1)
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.status == http.StatusFound {
			w.Header().Set("Location", "/elsewhere")
		}
		w.WriteHeader(s.status)
		_, _ = w.Write([]byte(s.body))
	}))
	t.Cleanup(s.Close)
	return s
}

func (s *keySetServer) serve(status int, body string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.status, s.body = status, body
}

// testClock is a clock the test moves.
type testClock struct{ offset atomic.Int64 }

func (c *testClock) now() time.Time          { return time.Now().Add(time.Duration(c.offset.Load())) }
func (c *testClock) advance(d time.Duration) { c.offset.Add(int64(d)) }

// testAddressRefusedError is the refusal of the transports of these tests;
// the guard of the server has its own.
type testAddressRefusedError struct{}

func (testAddressRefusedError) Error() string { return "address refused by the test transport" }

func testAddressRefused(err error) bool {
	var refused testAddressRefusedError
	return errors.As(err, &refused)
}

// testKeySetTransport is a plain transport that may connect to the loopback
// address the guard of the server refuses.
func testKeySetTransport() ClientKeySetTransport {
	return ClientKeySetTransport{Transport: &http.Transport{}, AddressRefused: testAddressRefused}
}

// keySetAuth returns an authenticator that may connect to server, which
// listens on the loopback address the production guard refuses.
func keySetAuth(storage AppStorage, server *keySetServer, clock *testClock) MTLSClientAuthenticator {
	roots := x509.NewCertPool()
	roots.AddCert(server.Certificate())
	return &selfSignedClientAuth{storage: storage, certificates: &ClientCertificateVerifier{
		now:     time.Now,
		keySets: newClientKeySets(clock.now, testKeySetTransport(), roots),
	}}
}

// TestSelfSignedAuth_JWKSURIRotation proves a client changes its certificate
// at its own address alone: the new certificate is accepted because the set is
// read again, and the old one stops with that read.
func TestSelfSignedAuth_JWKSURIRotation(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	oldCert, newCert := validClientCert(t, "old"), validClientCert(t, "new")
	server, clock := newKeySetServer(t, jwksOf(t, oldCert)), &testClock{}
	_, storage, app := registerSelfSigned(t, "", server.URL)
	auth := keySetAuth(storage, server, clock)

	for range 3 {
		if _, err := auth.AuthenticateClient(ctx, oldCert, app.ClientID); err != nil {
			t.Fatalf("the certificate of the set: %v", err)
		}
	}
	if got := server.reads.Load(); got != 1 {
		t.Fatalf("the set was read %d times for a known certificate, want 1", got)
	}

	server.serve(http.StatusOK, jwksOf(t, newCert))
	clock.advance(clientKeySetRetryAfter)
	if _, err := auth.AuthenticateClient(ctx, newCert, app.ClientID); err != nil {
		t.Fatalf("the new certificate after the rotation: %v", err)
	}
	if _, err := auth.AuthenticateClient(ctx, oldCert, app.ClientID); !errors.Is(err, ErrMTLSThumbprintMismatch) {
		t.Fatalf("the old certificate after the rotation: err = %v, want ErrMTLSThumbprintMismatch", err)
	}
}

// TestSelfSignedAuth_JWKSURISetExpires proves a certificate taken out of the
// set stops when the kept copy is too old, with no other certificate presented.
func TestSelfSignedAuth_JWKSURISetExpires(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	oldCert := validClientCert(t, "old")
	server, clock := newKeySetServer(t, jwksOf(t, oldCert)), &testClock{}
	_, storage, app := registerSelfSigned(t, "", server.URL)
	auth := keySetAuth(storage, server, clock)

	if _, err := auth.AuthenticateClient(ctx, oldCert, app.ClientID); err != nil {
		t.Fatalf("the certificate of the set: %v", err)
	}
	server.serve(http.StatusOK, jwksOf(t, validClientCert(t, "new")))
	clock.advance(clientKeySetTTL)
	if _, err := auth.AuthenticateClient(ctx, oldCert, app.ClientID); !errors.Is(err, ErrMTLSThumbprintMismatch) {
		t.Fatalf("err = %v, want ErrMTLSThumbprintMismatch", err)
	}
}

// TestSelfSignedAuth_JWKSURIReadsAreBounded proves certificates nobody
// registered cannot make the server read the address at every request, and
// that a failed read does not lock out a certificate that is already known.
func TestSelfSignedAuth_JWKSURIReadsAreBounded(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	known, stranger := validClientCert(t, "known"), validClientCert(t, "stranger")
	server, clock := newKeySetServer(t, jwksOf(t, known)), &testClock{}
	_, storage, app := registerSelfSigned(t, "", server.URL)
	auth := keySetAuth(storage, server, clock)

	var wg sync.WaitGroup
	for range 20 {
		wg.Go(func() {
			if _, err := auth.AuthenticateClient(ctx, stranger, app.ClientID); !errors.Is(err, ErrMTLSThumbprintMismatch) {
				t.Errorf("stranger: err = %v, want ErrMTLSThumbprintMismatch", err)
			}
		})
	}
	wg.Wait()
	if got := server.reads.Load(); got != 1 {
		t.Fatalf("20 strangers caused %d reads, want 1", got)
	}

	server.serve(http.StatusInternalServerError, "")
	clock.advance(clientKeySetRetryAfter)
	if _, err := auth.AuthenticateClient(ctx, stranger, app.ClientID); !errors.Is(err, ErrMTLSKeySetUnavailable) {
		t.Fatalf("stranger while the address fails: err = %v, want ErrMTLSKeySetUnavailable", err)
	}
	if _, err := auth.AuthenticateClient(ctx, known, app.ClientID); err != nil {
		t.Fatalf("known certificate while the address fails: %v", err)
	}
}

// TestSelfSignedAuth_JWKSURIWithoutTransport proves an authenticator given no
// transport fails closed: a client that has only a jwks_uri is refused and
// nothing is sent, while a client with a registered jwks is still accepted.
func TestSelfSignedAuth_JWKSURIWithoutTransport(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	cert := validClientCert(t, "client")
	server := newKeySetServer(t, jwksOf(t, cert))

	partial := []ClientKeySetTransport{
		{},
		{Transport: &http.Transport{}},
		{AddressRefused: testAddressRefused},
	}
	for i, transport := range partial {
		_, storage, app := registerSelfSigned(t, "", server.URL)
		_, err := NewSelfSignedClientAuth(storage, WithClientKeySetTransport(transport)).AuthenticateClient(ctx, cert, app.ClientID)
		var readErr *MTLSKeySetReadError
		if !errors.As(err, &readErr) || !strings.Contains(readErr.Reason, "no transport") || !errors.Is(err, ErrMTLSKeySetUnavailable) {
			t.Fatalf("transport %d: err = %v, want MTLSKeySetReadError saying no transport is configured", i, err)
		}
	}
	_, storage, app := registerSelfSigned(t, "", server.URL)
	if _, err := NewSelfSignedClientAuth(storage).AuthenticateClient(ctx, cert, app.ClientID); !errors.Is(err, ErrMTLSKeySetUnavailable) {
		t.Fatalf("no option: err = %v, want ErrMTLSKeySetUnavailable", err)
	}
	if got := server.reads.Load(); got != 0 {
		t.Fatalf("an authenticator without a transport read the address %d times", got)
	}

	_, storage, app = registerSelfSigned(t, jwksOf(t, cert), "")
	if _, err := NewSelfSignedClientAuth(storage).AuthenticateClient(ctx, cert, app.ClientID); err != nil {
		t.Fatalf("a client with a registered jwks: %v", err)
	}
}

// TestSelfSignedAuth_JWKSURIAddressRefusedMapped proves a refusal the
// transport reports is the coded refusal of the address, and that nothing is
// read.
func TestSelfSignedAuth_JWKSURIAddressRefusedMapped(t *testing.T) {
	t.Parallel()
	cert := validClientCert(t, "client")
	server := newKeySetServer(t, jwksOf(t, cert))
	_, storage, app := registerSelfSigned(t, "", server.URL)
	transport := ClientKeySetTransport{
		Transport: &http.Transport{DialContext: func(context.Context, string, string) (net.Conn, error) {
			return nil, testAddressRefusedError{}
		}},
		AddressRefused: testAddressRefused,
	}
	_, err := NewSelfSignedClientAuth(storage, WithClientKeySetTransport(transport)).AuthenticateClient(context.Background(), cert, app.ClientID)
	if !errors.Is(err, ErrMTLSKeySetAddressRefused) {
		t.Fatalf("err = %v, want ErrMTLSKeySetAddressRefused", err)
	}
	if got := server.reads.Load(); got != 0 {
		t.Fatalf("the refused address was read %d times", got)
	}
}

// TestSelfSignedAuth_JWKSURIBodyLimit proves a set of exactly the limit is
// read and one byte more is refused, not cut.
func TestSelfSignedAuth_JWKSURIBodyLimit(t *testing.T) {
	t.Parallel()
	cert := validClientCert(t, "client")
	good := jwksOf(t, cert)
	exact := good + strings.Repeat(" ", clientKeySetMaxBytes-len(good))

	server := newKeySetServer(t, exact)
	_, storage, app := registerSelfSigned(t, "", server.URL)
	if _, err := keySetAuth(storage, server, &testClock{}).AuthenticateClient(context.Background(), cert, app.ClientID); err != nil {
		t.Fatalf("a set of exactly the limit: %v", err)
	}

	over := newKeySetServer(t, exact+" ")
	_, storage, app = registerSelfSigned(t, "", over.URL)
	_, err := keySetAuth(storage, over, &testClock{}).AuthenticateClient(context.Background(), cert, app.ClientID)
	var tooLarge *MTLSKeySetTooLargeError
	if !errors.As(err, &tooLarge) || tooLarge.Limit != clientKeySetMaxBytes || !errors.Is(err, ErrMTLSKeySetUnavailable) {
		t.Fatalf("a set one byte over the limit: err = %v, want MTLSKeySetTooLargeError", err)
	}
}

// writeCountingStorage counts the writes of application records.
type writeCountingStorage struct {
	AppStorage
	writes atomic.Int32
}

func (s *writeCountingStorage) CreateApp(ctx context.Context, app *Application) error {
	s.writes.Add(1)
	return s.AppStorage.CreateApp(ctx, app)
}

func (s *writeCountingStorage) UpdateApp(ctx context.Context, app *Application) error {
	s.writes.Add(1)
	return s.AppStorage.UpdateApp(ctx, app)
}

func TestSelfSignedAuth_JWKSURISetIsNotStored(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	cert := validClientCert(t, "client")
	server := newKeySetServer(t, jwksOf(t, cert))
	_, inner, app := registerSelfSigned(t, "", server.URL)
	storage := &writeCountingStorage{AppStorage: inner}
	record := func() string {
		stored, err := inner.GetApp(ctx, app.ClientID)
		if err != nil {
			t.Fatalf("GetApp: %v", err)
		}
		raw, err := json.Marshal(stored)
		if err != nil {
			t.Fatalf("marshal the record: %v", err)
		}
		return string(raw)
	}
	before := record()

	if _, err := keySetAuth(storage, server, &testClock{}).AuthenticateClient(ctx, cert, app.ClientID); err != nil {
		t.Fatalf("AuthenticateClient: %v", err)
	}
	if after := record(); after != before {
		t.Fatalf("the record changed:\nbefore %s\nafter  %s", before, after)
	}
	if got := storage.writes.Load(); got != 0 {
		t.Fatalf("authentication wrote the application %d times", got)
	}
}

// TestSelfSignedAuth_JWKSURIBadAnswerRefused proves an answer that is not a
// bounded JWK Set at the address itself lets nobody in.
func TestSelfSignedAuth_JWKSURIBadAnswerRefused(t *testing.T) {
	t.Parallel()
	cert := validClientCert(t, "client")
	good := jwksOf(t, cert)
	cases := map[string]struct {
		status int
		body   string
	}{
		"not found": {http.StatusNotFound, good},
		"redirect":  {http.StatusFound, good},
		"not a set": {http.StatusOK, "<html>"},
		"too large": {http.StatusOK, good + strings.Repeat(" ", clientKeySetMaxBytes)},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			server := newKeySetServer(t, "")
			server.serve(tc.status, tc.body)
			_, storage, app := registerSelfSigned(t, "", server.URL)
			_, err := keySetAuth(storage, server, &testClock{}).AuthenticateClient(context.Background(), cert, app.ClientID)
			if !errors.Is(err, ErrMTLSKeySetUnavailable) || !dberrors.Is(err, dberrors.ErrUnavailable) {
				t.Fatalf("err = %v, want ErrMTLSKeySetUnavailable coded unavailable", err)
			}
			if got := server.reads.Load(); got != 1 {
				t.Fatalf("read %d times, want 1", got)
			}
		})
	}
}

// TestSelfSignedAuth_JWKSURIOtherKeysIgnored proves a set that also publishes
// keys without a certificate still serves the ones that have one.
func TestSelfSignedAuth_JWKSURIOtherKeysIgnored(t *testing.T) {
	t.Parallel()
	cert := validClientCert(t, "client")
	body := strings.Replace(jwksOf(t, cert), `{"keys":[`, `{"keys":[{"kty":"unknown"},`, 1)
	server := newKeySetServer(t, body)
	_, storage, app := registerSelfSigned(t, "", server.URL)
	if _, err := keySetAuth(storage, server, &testClock{}).AuthenticateClient(context.Background(), cert, app.ClientID); err != nil {
		t.Fatalf("AuthenticateClient: %v", err)
	}
}

// TestClientKeySets_ForgetsUnusedAddresses proves the kept sets do not grow
// with every address ever read.
func TestClientKeySets_ForgetsUnusedAddresses(t *testing.T) {
	t.Parallel()
	clock := &testClock{}
	sets := newClientKeySets(clock.now, ClientKeySetTransport{}, nil)
	sets.entry("https://a.example/")
	sets.entry("https://b.example/")
	clock.advance(clientKeySetTTL)
	sets.entry("https://c.example/")
	if got := len(sets.entries); got != 1 {
		t.Fatalf("kept %d addresses, want 1", got)
	}
}

// TestSelfSignedAuth_JWKSURITLS12Refused: a host that offers only TLS 1.2
// cannot supply a client's certificates; the read is refused at the handshake.
func TestSelfSignedAuth_JWKSURITLS12Refused(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	cert := validClientCert(t, "svc")
	server := &keySetServer{status: http.StatusOK, body: jwksOf(t, cert)}
	server.Server = httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		server.reads.Add(1)
		_, _ = w.Write([]byte(server.body))
	}))
	server.TLS = &tls.Config{MinVersion: tls.VersionTLS12, MaxVersion: tls.VersionTLS12}
	server.StartTLS()
	t.Cleanup(server.Close)

	_, storage, app := registerSelfSigned(t, "", server.URL)
	auth := keySetAuth(storage, server, &testClock{})
	if _, err := auth.AuthenticateClient(ctx, cert, app.ClientID); err == nil {
		t.Fatal("a TLS 1.2 host supplied the certificates of a client")
	}
	if got := server.reads.Load(); got != 0 {
		t.Fatalf("the TLS 1.2 host answered %d reads, want 0", got)
	}
}
