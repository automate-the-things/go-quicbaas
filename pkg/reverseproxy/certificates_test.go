package reverseproxy

import (
	"bufio"
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httptrace"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const (
	hostA = "a.example.com"
	hostB = "b.example.com"
)

var errKeyDisabled = errors.New("key is disabled")

// fakeKeyService holds private keys and signs with them by key ID. It hands out
// no key, as a key service does.
type fakeKeyService struct {
	mu       sync.Mutex
	keys     map[string]*ecdsa.PrivateKey
	disabled map[string]bool
	signs    map[string]int
	spent    time.Duration
}

func newFakeKeyService() *fakeKeyService {
	return &fakeKeyService{keys: map[string]*ecdsa.PrivateKey{}, disabled: map[string]bool{}, signs: map[string]int{}}
}

func (s *fakeKeyService) create(tb testing.TB, keyID string) *keyServiceSigner {
	tb.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		tb.Fatalf("generate key: %v", err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.keys[keyID] = key
	return &keyServiceSigner{service: s, keyID: keyID, public: key.Public()}
}

func (s *fakeKeyService) sign(keyID string, digest []byte, opts crypto.SignerOpts) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.disabled[keyID] {
		return nil, errKeyDisabled
	}
	start := time.Now()
	sig, err := s.keys[keyID].Sign(rand.Reader, digest, opts)
	s.spent += time.Since(start)
	s.signs[keyID]++
	return sig, err
}

func (s *fakeKeyService) disable(keyID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.disabled[keyID] = true
}

// used returns the signatures made with a key and the time all signatures took.
func (s *fakeKeyService) used(keyID string) (int, time.Duration) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.signs[keyID], s.spent
}

// keyServiceSigner is a crypto.Signer that knows a key's ID and public half
// only. It is no key type of the standard library.
type keyServiceSigner struct {
	service *fakeKeyService
	keyID   string
	public  crypto.PublicKey
}

func (s *keyServiceSigner) Public() crypto.PublicKey { return s.public }

func (s *keyServiceSigner) Sign(_ io.Reader, digest []byte, opts crypto.SignerOpts) ([]byte, error) {
	return s.service.sign(s.keyID, digest, opts)
}

// fakeSource is a CertificateSource over a fixed set of hosts.
type fakeSource struct {
	certs map[string]*tls.Certificate
	err   error

	mu    sync.Mutex
	asked []string
}

func (s *fakeSource) Certificate(_ context.Context, serverName string) (*tls.Certificate, error) {
	s.mu.Lock()
	s.asked = append(s.asked, serverName)
	s.mu.Unlock()
	return s.certs[serverName], s.err
}

func (s *fakeSource) names() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.asked)
}

// hostCert issues a self-signed certificate for host over a key of the key
// service, under the host's name as key ID, and adds it to roots.
func hostCert(tb testing.TB, service *fakeKeyService, host string, roots *x509.CertPool) *tls.Certificate {
	tb.Helper()
	signer := service.create(tb, host)
	serial, err := rand.Int(rand.Reader, big.NewInt(1<<62))
	if err != nil {
		tb.Fatalf("serial: %v", err)
	}
	tmpl := &x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{CommonName: host},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth},
		BasicConstraintsValid: true,
		IsCA:                  true,
		DNSNames:              []string{host},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, signer.Public(), signer)
	if err != nil {
		tb.Fatalf("create certificate: %v", err)
	}
	leaf, err := x509.ParseCertificate(der)
	if err != nil {
		tb.Fatalf("parse certificate: %v", err)
	}
	roots.AddCert(leaf)
	return &tls.Certificate{Certificate: [][]byte{der}, PrivateKey: signer, Leaf: leaf}
}

// twoHosts returns a source with a certificate for each of the two hosts.
func twoHosts(tb testing.TB) (*fakeSource, *fakeKeyService, *x509.CertPool) {
	tb.Helper()
	service, roots := newFakeKeyService(), x509.NewCertPool()
	return &fakeSource{certs: map[string]*tls.Certificate{
		hostA: hostCert(tb, service, hostA, roots),
		hostB: hostCert(tb, service, hostB, roots),
	}}, service, roots
}

// hostsConfig returns publicConfig with its route limited to hosts.
func hostsConfig(backendURL string, hosts ...string) Config {
	cfg := publicConfig(backendURL)
	cfg.Routes[0].Hosts = hosts
	return cfg
}

// startEngine runs an engine and returns it with the address it listens on.
func startEngine(tb testing.TB, cfg Config, deps Deps) (*Engine, string) {
	tb.Helper()
	deps.Logger = testLogger()
	e, err := New(cfg, deps)
	if err != nil {
		tb.Fatalf("New: %v", err)
	}
	if err := e.Start(); err != nil {
		tb.Fatalf("Start: %v", err)
	}
	tb.Cleanup(func() {
		if err := e.Stop(context.Background()); err != nil {
			tb.Errorf("Stop: %v", err)
		}
	})
	return e, e.Status().Listeners[0].BoundAddress
}

// newClient returns an HTTP client that resolves every host to addr.
func newClient(t *testing.T, addr string, keepAlive bool, c *tls.Config) *http.Client {
	t.Helper()
	tr := &http.Transport{
		TLSClientConfig:   c,
		DisableKeepAlives: !keepAlive,
		DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, network, addr)
		},
	}
	t.Cleanup(tr.CloseIdleConnections)
	return &http.Client{Transport: tr, Timeout: 30 * time.Second}
}

// fetch requests host and returns the certificate it answered with.
func fetch(t *testing.T, client *http.Client, host string) (*x509.Certificate, error) {
	t.Helper()
	resp, err := client.Get("https://" + host + "/")
	if err != nil {
		return nil, err
	}
	defer closeBody(t, resp)
	if body := readBody(t, resp); resp.StatusCode != http.StatusOK || body != "ok" {
		t.Errorf("GET %s = %d %q, want 200 ok", host, resp.StatusCode, body)
	}
	return resp.TLS.PeerCertificates[0], nil
}

// wantServed fails unless host answers a new connection with want.
func wantServed(t *testing.T, client *http.Client, host string, want *tls.Certificate) {
	t.Helper()
	got, err := fetch(t, client, host)
	if err != nil {
		t.Fatalf("GET %s: %v", host, err)
	}
	if !got.Equal(want.Leaf) {
		t.Fatalf("%s answered with the certificate of %q, serial %v; want serial %v", host, got.Subject.CommonName, got.SerialNumber, want.Leaf.SerialNumber)
	}
}

// wantRefused fails if a new connection to host completes.
func wantRefused(t *testing.T, client *http.Client, host string) {
	t.Helper()
	if _, err := fetch(t, client, host); err == nil {
		t.Fatalf("%s was served, want its handshake refused", host)
	}
}

func TestCertificates_TwoHostsOnOneListener(t *testing.T) {
	source, _, roots := twoHosts(t)
	_, addr := startEngine(t, hostsConfig(okBackend(t).URL, hostA, hostB), Deps{Certificates: source})
	client := newClient(t, addr, false, &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS13})
	wantServed(t, client, hostA, source.certs[hostA])
	wantServed(t, client, hostB, source.certs[hostB])

	conn, err := tls.Dial("tcp", addr, &tls.Config{RootCAs: roots, ServerName: "A.Example.COM", MinVersion: tls.VersionTLS13})
	if err != nil {
		t.Fatalf("name in capitals: %v", err)
	}
	if err := conn.Close(); err != nil {
		t.Errorf("close: %v", err)
	}
	if got, want := source.names(), []string{hostA, hostB, hostA}; !slices.Equal(got, want) {
		t.Errorf("source was asked for %q, want %q", got, want)
	}

	conn, err = tls.Dial("tcp", addr, &tls.Config{RootCAs: roots, ServerName: hostA, MinVersion: tls.VersionTLS12, MaxVersion: tls.VersionTLS12})
	if err == nil {
		_ = conn.Close()
		t.Error("a TLS 1.2 client completed the handshake")
	}
}

func TestCertificates_UnknownNameRefusedInTheHandshake(t *testing.T) {
	source, _, roots := twoHosts(t)
	_, addr := startEngine(t, hostsConfig(okBackend(t).URL, hostA), Deps{Certificates: source})
	// The source has a certificate for hostB, but no route serves it. A client
	// sends no server name for an IP address.
	for _, name := range []string{hostB, "127.0.0.1"} {
		conn, err := tls.Dial("tcp", addr, &tls.Config{RootCAs: roots, ServerName: name, MinVersion: tls.VersionTLS13})
		if err == nil {
			_ = conn.Close()
			t.Errorf("%s: handshake completed", name)
			continue
		}
		var alert *net.OpError
		if !errors.As(err, &alert) || alert.Op != "remote error" {
			t.Errorf("%s: err = %v, want a refusal by the server", name, err)
		}
	}
	if got := source.names(); len(got) != 0 {
		t.Errorf("source was asked for %q, want no question", got)
	}
}

func TestCertificates_KeyStaysInTheKeyService(t *testing.T) {
	source, service, roots := twoHosts(t)
	_, addr := startEngine(t, hostsConfig(okBackend(t).URL, hostA), Deps{Certificates: source})
	before, _ := service.used(hostA)
	client := newClient(t, addr, false, &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS13})
	wantServed(t, client, hostA, source.certs[hostA])
	if after, _ := service.used(hostA); after-before != 1 {
		t.Errorf("the key service signed %d times for one handshake, want 1", after-before)
	}
}

func TestCertificates_DisabledKeyStopsOneHostOnly(t *testing.T) {
	source, service, roots := twoHosts(t)
	_, addr := startEngine(t, hostsConfig(okBackend(t).URL, hostA, hostB), Deps{Certificates: source})
	fresh := newClient(t, addr, false, &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS13})
	cached := newClient(t, addr, false, &tls.Config{
		RootCAs: roots, MinVersion: tls.VersionTLS13, ClientSessionCache: tls.NewLRUClientSessionCache(8),
	})
	open := newClient(t, addr, true, &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS13})
	for _, client := range []*http.Client{fresh, cached, open} {
		wantServed(t, client, hostA, source.certs[hostA])
		wantServed(t, client, hostB, source.certs[hostB])
	}

	service.disable(hostA)

	for _, client := range []*http.Client{fresh, cached} {
		wantRefused(t, client, hostA)
		wantServed(t, client, hostB, source.certs[hostB])
	}
	// A connection that was open stays open.
	wantServed(t, open, hostA, source.certs[hostA])
}

func TestCertificates_SourceReplacedWithoutARestart(t *testing.T) {
	source, service, roots := twoHosts(t)
	e, addr := startEngine(t, hostsConfig(okBackend(t).URL, hostA), Deps{Certificates: source})
	client := newClient(t, addr, false, &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS13})
	wantServed(t, client, hostA, source.certs[hostA])

	next := &fakeSource{certs: map[string]*tls.Certificate{hostA: hostCert(t, service, hostA, roots)}}
	if err := e.SetCertificates(next); err != nil {
		t.Fatalf("SetCertificates: %v", err)
	}
	wantServed(t, client, hostA, next.certs[hostA])

	if err := e.SetCertificates(nil); !errors.Is(err, ErrCertificateSourceRequired) {
		t.Errorf("SetCertificates(nil) = %v, want ErrCertificateSourceRequired", err)
	}
	wantServed(t, client, hostA, next.certs[hostA])
}

func TestCertificates_SetWithoutASourceAtNew(t *testing.T) {
	e, _ := newPublicEngine(t, okBackend(t).URL)
	if err := e.SetCertificates(&fakeSource{}); !errors.Is(err, ErrCertificateSourceNotConfigured) {
		t.Fatalf("SetCertificates = %v, want ErrCertificateSourceNotConfigured", err)
	}
}

func TestCertificates_RouteAddedByReload(t *testing.T) {
	source, _, roots := twoHosts(t)
	backend := okBackend(t)
	e, addr := startEngine(t, hostsConfig(backend.URL, hostA), Deps{Certificates: source})
	client := newClient(t, addr, false, &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS13})
	wantRefused(t, client, hostB)
	if err := e.Reload(hostsConfig(backend.URL, hostA, hostB)); err != nil {
		t.Fatalf("Reload: %v", err)
	}
	wantServed(t, client, hostB, source.certs[hostB])
	if err := e.Reload(hostsConfig(backend.URL, hostB)); err != nil {
		t.Fatalf("Reload: %v", err)
	}
	wantRefused(t, client, hostA)
}

// TestCertificates_ClientAuthenticationStaysInForce checks that a source does
// not loosen what ServerTLS asks of a client.
func TestCertificates_ClientAuthenticationStaysInForce(t *testing.T) {
	source, _, roots := twoHosts(t)
	_, addr := startEngine(t, hostsConfig(okBackend(t).URL, hostA), Deps{
		Certificates: source,
		ServerTLS:    &tls.Config{ClientAuth: tls.RequireAndVerifyClientCert, ClientCAs: roots, MinVersion: tls.VersionTLS13},
	})
	wantRefused(t, newClient(t, addr, false, &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS13}), hostA)
	known := newClient(t, addr, false, &tls.Config{
		RootCAs: roots, MinVersion: tls.VersionTLS13, Certificates: []tls.Certificate{*source.certs[hostB]},
	})
	wantServed(t, known, hostA, source.certs[hostA])
}

// protocolClient returns a client that keeps its connection to addr and speaks
// HTTP/1.1, or HTTP/2 if major is 2.
func protocolClient(t *testing.T, addr string, major int, c *tls.Config) *http.Client {
	t.Helper()
	client := newClient(t, addr, true, c)
	tr, ok := client.Transport.(*http.Transport)
	if !ok {
		t.Fatalf("transport is a %T", client.Transport)
	}
	tr.ForceAttemptHTTP2 = major == 2
	return client
}

// getAs requests hostA's URL with host as the request's host. It returns the
// status and the body, and whether the connection was open before.
func getAs(t *testing.T, client *http.Client, major int, host string) (int, string, bool) {
	t.Helper()
	var reused bool
	ctx := httptrace.WithClientTrace(t.Context(), &httptrace.ClientTrace{
		GotConn: func(info httptrace.GotConnInfo) { reused = info.Reused },
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://"+hostA+"/", http.NoBody)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	req.Host = host
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("GET with host %q: %v", host, err)
	}
	defer closeBody(t, resp)
	if resp.ProtoMajor != major {
		t.Fatalf("answered over %s, want HTTP/%d", resp.Proto, major)
	}
	return resp.StatusCode, readBody(t, resp), reused
}

// countingBackend answers "ok" and counts the requests that reach it.
func countingBackend(t *testing.T) (*httptest.Server, *atomic.Int64) {
	t.Helper()
	var calls atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		if _, err := w.Write([]byte("ok")); err != nil {
			t.Errorf("backend write: %v", err)
		}
	}))
	t.Cleanup(srv.Close)
	return srv, &calls
}

// wantMisdirected fails unless status is 421, the backend was called calls
// times, and the sink holds one event, which is the refusal.
func wantMisdirected(t *testing.T, status int, backend *atomic.Int64, calls int64, sink *captureSink) {
	t.Helper()
	if status != http.StatusMisdirectedRequest {
		t.Errorf("status = %d, want 421", status)
	}
	if got := backend.Load(); got != calls {
		t.Errorf("the backend was called %d times, want %d", got, calls)
	}
	sink.mu.Lock()
	defer sink.mu.Unlock()
	if len(sink.events) != 1 {
		t.Errorf("%d audit events, want 1", len(sink.events))
		return
	}
	if ev := sink.events[0]; ev.Decision != DecisionDeny || ev.RouteID != "" || !strings.Contains(ev.Reason, "handshake") {
		t.Errorf("audit event = %+v, want a denial without a route that names the handshake", ev)
	}
}

func TestCertificates_RequestForAnotherHostRefused(t *testing.T) {
	for _, major := range []int{1, 2} {
		for _, disabled := range []bool{false, true} {
			t.Run(fmt.Sprintf("HTTP/%d, key of the other host disabled %t", major, disabled), func(t *testing.T) {
				source, service, roots := twoHosts(t)
				backend, calls := countingBackend(t)
				sink := &captureSink{}
				_, addr := startEngine(t, hostsConfig(backend.URL, hostA, hostB), Deps{Certificates: source, Audit: sink})
				client := protocolClient(t, addr, major, &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS13})
				if status, body, _ := getAs(t, client, major, hostA); status != http.StatusOK || body != "ok" {
					t.Fatalf("host of the handshake = %d %q, want 200 ok", status, body)
				}
				if disabled {
					service.disable(hostB)
				}

				status, _, reused := getAs(t, client, major, hostB)
				if !reused {
					t.Error("the request for the other host opened a connection")
				}
				wantMisdirected(t, status, calls, 1, sink)

				status, body, reused := getAs(t, client, major, hostA)
				if status != http.StatusOK || body != "ok" || !reused {
					t.Errorf("host of the handshake afterwards = %d %q, same connection %t; want 200 ok on it", status, body, reused)
				}
			})
		}
	}

	// The route serves every host, so only the check refuses the request.
	t.Run("no host", func(t *testing.T) {
		source, _, roots := twoHosts(t)
		backend, calls := countingBackend(t)
		sink := &captureSink{}
		_, addr := startEngine(t, hostsConfig(backend.URL), Deps{Certificates: source, Audit: sink})
		conn, err := tls.Dial("tcp", addr, &tls.Config{RootCAs: roots, ServerName: hostA, MinVersion: tls.VersionTLS13})
		if err != nil {
			t.Fatalf("handshake: %v", err)
		}
		defer func() { _ = conn.Close() }()
		if err := conn.SetDeadline(time.Now().Add(30 * time.Second)); err != nil {
			t.Fatalf("set deadline: %v", err)
		}
		if _, err := io.WriteString(conn, "GET / HTTP/1.1\r\nHost:\r\n\r\n"); err != nil {
			t.Fatalf("write request: %v", err)
		}
		resp, err := http.ReadResponse(bufio.NewReader(conn), nil)
		if err != nil {
			t.Fatalf("read response: %v", err)
		}
		defer closeBody(t, resp)
		wantMisdirected(t, resp.StatusCode, calls, 0, sink)
	})
}

func TestCertificates_HostSpellings(t *testing.T) {
	source, _, roots := twoHosts(t)
	_, addr := startEngine(t, hostsConfig(okBackend(t).URL, hostA), Deps{Certificates: source})
	for _, major := range []int{1, 2} {
		for _, serverName := range []string{hostA, "A.Example.COM"} {
			client := protocolClient(t, addr, major, &tls.Config{RootCAs: roots, ServerName: serverName, MinVersion: tls.VersionTLS13})
			for _, host := range []string{hostA, "A.EXAMPLE.com", hostA + ":8443", hostA + ".", "A.Example.Com.:443"} {
				if status, body, _ := getAs(t, client, major, host); status != http.StatusOK || body != "ok" {
					t.Errorf("HTTP/%d, handshake %q, host %q = %d %q, want 200 ok", major, serverName, host, status, body)
				}
			}
		}
	}
}

// TestListener_NoSourceServesEveryHost checks that the hosts of an engine
// without a source share its one TLS configuration.
func TestListener_NoSourceServesEveryHost(t *testing.T) {
	source, _, roots := twoHosts(t)
	_, addr := startEngine(t, hostsConfig(okBackend(t).URL, hostA, hostB), Deps{
		ServerTLS: &tls.Config{Certificates: []tls.Certificate{*source.certs[hostA]}, MinVersion: tls.VersionTLS13},
	})
	for _, major := range []int{1, 2} {
		client := protocolClient(t, addr, major, &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS13})
		for _, host := range []string{hostA, hostB} {
			if status, body, _ := getAs(t, client, major, host); status != http.StatusOK || body != "ok" {
				t.Errorf("HTTP/%d, host %q = %d %q, want 200 ok", major, host, status, body)
			}
		}
	}
}

func TestCertificates_Refusals(t *testing.T) {
	service, roots := newFakeKeyService(), x509.NewCertPool()
	good := hostCert(t, service, hostA, roots)
	failed := errors.New("source failed")
	tests := []struct {
		name       string
		hosts      []string
		serverName string
		cert       *tls.Certificate
		err        error
		want       error
	}{
		{"served", []string{hostA}, hostA, good, nil, nil},
		{"capitals and final dot", []string{hostA}, "A.Example.Com.", good, nil, nil},
		{"route without a host", nil, hostA, good, nil, nil},
		{"no name", []string{hostA}, "", good, nil, ErrServerNameRequired},
		{"no name, route without a host", nil, ".", good, nil, ErrServerNameRequired},
		{"no route", []string{hostB}, hostA, good, nil, ErrServerNameNotServed},
		{"source error", nil, hostA, nil, failed, failed},
		{"source error beside a certificate", nil, hostA, good, failed, failed},
		{"nil certificate", nil, hostA, nil, nil, ErrNoCertificate},
		{"empty chain", nil, hostA, &tls.Certificate{PrivateKey: good.PrivateKey}, nil, ErrNoCertificate},
		{"no private key", nil, hostA, &tls.Certificate{Certificate: good.Certificate}, nil, ErrCertificateNoSigner},
		{"key that cannot sign", nil, hostA, &tls.Certificate{Certificate: good.Certificate, PrivateKey: "key"}, nil, ErrCertificateNoSigner},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			source := &fakeSource{certs: map[string]*tls.Certificate{hostA: tt.cert}, err: tt.err}
			e, err := New(hostsConfig("http://127.0.0.1:1", tt.hosts...), Deps{Logger: testLogger(), Certificates: source})
			if err != nil {
				t.Fatalf("New: %v", err)
			}
			cert, err := e.certificateFor(&tls.ClientHelloInfo{ServerName: tt.serverName})
			if tt.want == nil {
				if err != nil || cert != tt.cert {
					t.Fatalf("certificateFor = %v, %v; want the source's certificate", cert, err)
				}
				return
			}
			var refused *CertificateError
			if !errors.As(err, &refused) || !errors.Is(err, tt.want) || cert != nil {
				t.Fatalf("certificateFor = %v, %v; want a CertificateError of %v", cert, err, tt.want)
			}
		})
	}
}

func TestNew_RefusesTwoChoicesOfACertificate(t *testing.T) {
	cert, _ := genTestCert(t)
	tests := []struct {
		name      string
		serverTLS *tls.Config
		want      error
	}{
		{"certificates", &tls.Config{Certificates: []tls.Certificate{cert}}, ErrServerTLSChoosesCertificate},
		{"GetCertificate", &tls.Config{
			GetCertificate: func(*tls.ClientHelloInfo) (*tls.Certificate, error) { return &cert, nil },
		}, ErrServerTLSChoosesCertificate},
		{"GetConfigForClient", &tls.Config{
			GetConfigForClient: func(*tls.ClientHelloInfo) (*tls.Config, error) { return nil, nil },
		}, ErrServerTLSChoosesCertificate},
		{"highest version 1.2", &tls.Config{MaxVersion: tls.VersionTLS12}, ErrTLSVersionTooLow},
		{"client authentication only", &tls.Config{ClientAuth: tls.RequestClientCert}, nil},
		{"none", nil, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			deps := Deps{Logger: testLogger(), Certificates: &fakeSource{}, ServerTLS: tt.serverTLS}
			if _, err := New(publicConfig("http://127.0.0.1:1"), deps); !errors.Is(err, tt.want) {
				t.Fatalf("New = %v, want %v", err, tt.want)
			}
		})
	}
}

// BenchmarkHandshake_KeyServiceSigner measures a full TLS 1.3 handshake, client
// and server, over loopback, with a P-256 key behind a signer in the same
// process. It reports the signatures of a handshake and the time they took; a
// key service on the network adds its round trip to each signature.
func BenchmarkHandshake_KeyServiceSigner(b *testing.B) {
	source, service, roots := twoHosts(b)
	_, addr := startEngine(b, hostsConfig("http://127.0.0.1:1", hostA), Deps{Certificates: source})
	client := &tls.Config{RootCAs: roots, ServerName: hostA, MinVersion: tls.VersionTLS13}
	signsBefore, spentBefore := service.used(hostA)
	for b.Loop() {
		conn, err := tls.Dial("tcp", addr, client)
		if err != nil {
			b.Fatalf("handshake: %v", err)
		}
		if err := conn.Close(); err != nil {
			b.Fatalf("close: %v", err)
		}
	}
	signs, spent := service.used(hostA)
	b.ReportMetric(float64(signs-signsBefore)/float64(b.N), "signatures/op")
	b.ReportMetric(float64((spent-spentBefore).Nanoseconds())/float64(b.N), "sign-ns/op")
}
