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

package reverseproxy

import (
	"bufio"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"
)

// trafficCounters is what fakeMeter counted for one tenant.
type trafficCounters struct {
	listenerID                 string
	bytesIn, bytesOut          uint64
	connsOpened, connsInFlight int
}

// fakeMeter is a Meter that counts bytes and connections in memory. A set err
// is returned instead of a listener.
type fakeMeter struct {
	err error

	mu      sync.Mutex
	tenants map[string]*trafficCounters
	conns   int // calls of Conn
}

func (m *fakeMeter) Listener(ln net.Listener, tenant, listenerID string) (net.Listener, error) {
	if m.err != nil {
		return nil, m.err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.tenants == nil {
		m.tenants = map[string]*trafficCounters{}
	}
	m.tenants[tenant] = &trafficCounters{listenerID: listenerID}
	return &fakeMeteredListener{Listener: ln, meter: m, tenant: tenant}, nil
}

func (m *fakeMeter) Conn(conn net.Conn, tenant, listenerID string) (net.Conn, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.conns++
	if m.err != nil {
		return nil, m.err
	}
	if m.tenants == nil {
		m.tenants = map[string]*trafficCounters{}
	}
	if m.tenants[tenant] == nil {
		m.tenants[tenant] = &trafficCounters{listenerID: listenerID}
	}
	m.tenants[tenant].connsOpened++
	m.tenants[tenant].connsInFlight++
	return &fakeMeteredConn{Conn: conn, listener: &fakeMeteredListener{meter: m, tenant: tenant}}, nil
}

// connCalls returns how often Conn was called.
func (m *fakeMeter) connCalls() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.conns
}

func (m *fakeMeter) count(tenant string, f func(*trafficCounters)) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if c := m.tenants[tenant]; c != nil {
		f(c)
	}
}

type fakeMeteredListener struct {
	net.Listener
	meter  *fakeMeter
	tenant string
}

func (l *fakeMeteredListener) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	l.meter.count(l.tenant, func(t *trafficCounters) { t.connsOpened++; t.connsInFlight++ })
	return &fakeMeteredConn{Conn: c, listener: l}, nil
}

type fakeMeteredConn struct {
	net.Conn
	listener *fakeMeteredListener
	closed   sync.Once
}

func (c *fakeMeteredConn) Read(p []byte) (int, error) {
	n, err := c.Conn.Read(p)
	c.listener.meter.count(c.listener.tenant, func(t *trafficCounters) { t.bytesIn += uint64(n) })
	return n, err
}

func (c *fakeMeteredConn) Write(p []byte) (int, error) {
	n, err := c.Conn.Write(p)
	c.listener.meter.count(c.listener.tenant, func(t *trafficCounters) { t.bytesOut += uint64(n) })
	return n, err
}

func (c *fakeMeteredConn) Close() error {
	c.closed.Do(func() {
		c.listener.meter.count(c.listener.tenant, func(t *trafficCounters) { t.connsInFlight-- })
	})
	return c.Conn.Close()
}

// rawSession sends one HTTP/1.1 request on its own connection, reads the
// reply to EOF and returns the bytes it sent and received.
func rawSession(t *testing.T, addr, path string) (sent, received uint64) {
	t.Helper()
	c, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatalf("dial %s: %v", addr, err)
	}
	defer c.Close()
	req := "GET " + path + " HTTP/1.1\r\nHost: svc.example\r\nConnection: close\r\n\r\n"
	n, err := io.WriteString(c, req)
	if err != nil {
		t.Fatalf("write request: %v", err)
	}
	reply, err := io.ReadAll(c)
	if err != nil {
		t.Fatalf("read reply: %v", err)
	}
	if !strings.HasPrefix(string(reply), "HTTP/1.1 200") {
		t.Fatalf("reply = %q, want 200", reply)
	}
	return uint64(n), uint64(len(reply))
}

// settledCounters waits for tenant's connections to close and returns what was
// counted for it.
func settledCounters(t *testing.T, m *fakeMeter, tenant string) trafficCounters {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		var got trafficCounters
		m.count(tenant, func(c *trafficCounters) { got = *c })
		if got.connsInFlight == 0 || time.Now().After(deadline) {
			return got
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func listenerAddr(t *testing.T, e *Engine, id string) string {
	t.Helper()
	for _, l := range e.Status().Listeners {
		if l.ID == id {
			return l.BoundAddress
		}
	}
	t.Fatalf("listener %q not bound", id)
	return ""
}

// TestTenantListenersMeterTheirOwnSessions drives a recorded session of
// each tenant through its gateway listener and checks the counters equal
// the session, with the other tenant's traffic in neither.
func TestTenantListenersMeterTheirOwnSessions(t *testing.T) {
	backend := okBackend(t)
	cfg := publicConfig(backend.URL)
	cfg.Listeners = []ListenerConfig{
		{ID: "tenant-a-edge", Address: "127.0.0.1:0", Tenant: "tenant-a"},
		{ID: "tenant-b-edge", Address: "127.0.0.1:0", Tenant: "tenant-b"},
		{ID: "shared", Address: "127.0.0.1:0"},
	}
	m := &fakeMeter{}
	e, err := New(cfg, Deps{Audit: &captureSink{}, Logger: testLogger(), Meter: m})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if err := e.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(func() { _ = e.Stop(context.Background()) })

	var sentA, recvA, sentB, recvB uint64
	for i := 0; i < 3; i++ {
		s, r := rawSession(t, listenerAddr(t, e, "tenant-a-edge"), "/a")
		sentA, recvA = sentA+s, recvA+r
	}
	s, r := rawSession(t, listenerAddr(t, e, "tenant-b-edge"), "/a-much-longer-path-for-tenant-b")
	sentB, recvB = s, r
	rawSession(t, listenerAddr(t, e, "shared"), "/unmetered")

	a := settledCounters(t, m, "tenant-a")
	b := settledCounters(t, m, "tenant-b")
	if want := (trafficCounters{listenerID: "tenant-a-edge", bytesIn: sentA, bytesOut: recvA, connsOpened: 3}); a != want {
		t.Fatalf("tenant-a counters = %+v, want %+v", a, want)
	}
	if want := (trafficCounters{listenerID: "tenant-b-edge", bytesIn: sentB, bytesOut: recvB, connsOpened: 1}); b != want {
		t.Fatalf("tenant-b counters = %+v, want %+v", b, want)
	}
}

func TestTenantListenerWithoutMeterIsRefused(t *testing.T) {
	cfg := publicConfig("http://127.0.0.1:1")
	cfg.Listeners[0].Tenant = "tenant-a"
	if _, err := New(cfg, Deps{Logger: testLogger()}); !errors.Is(err, ErrMeterRequired) {
		t.Fatalf("New without meter err = %v, want ErrMeterRequired", err)
	}
}

func TestListenerTenantWithSpacesIsRefused(t *testing.T) {
	for _, tenant := range []string{" ", "tenant-a ", " tenant-a"} {
		cfg := publicConfig("http://127.0.0.1:1")
		cfg.Listeners[0].Tenant = tenant
		if _, err := New(cfg, Deps{Logger: testLogger(), Meter: &fakeMeter{}}); !errors.Is(err, ErrListenerTenantInvalid) {
			t.Fatalf("tenant %q err = %v, want ErrListenerTenantInvalid", tenant, err)
		}
	}
}

func TestStartRefusesTenantListenerWhenMeterIsGone(t *testing.T) {
	cfg := publicConfig("http://127.0.0.1:1")
	cfg.Listeners[0].Tenant = "tenant-a"
	e, err := New(cfg, Deps{Logger: testLogger(), Meter: &fakeMeter{}})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	e.deps.Meter = nil
	if err := e.Start(); !errors.Is(err, ErrMeterRequired) {
		_ = e.Stop(context.Background())
		t.Fatalf("Start err = %v, want ErrMeterRequired", err)
	}
	if err := e.Start(); !errors.Is(err, ErrMeterRequired) {
		t.Fatalf("second Start err = %v, want the engine left unstarted and ErrMeterRequired again", err)
	}
}

// TestMeter_CountsAListenerThatNamesATenant checks that the engine hands the
// meter exactly the listeners that name a tenant, and serves through what the
// meter returns.
func TestMeter_CountsAListenerThatNamesATenant(t *testing.T) {
	cfg := publicConfig(okBackend(t).URL)
	cfg.Listeners = []ListenerConfig{
		{ID: "edge", Address: "127.0.0.1:0", Tenant: "tenant-a"},
		{ID: "shared", Address: "127.0.0.1:0"},
	}
	m := &fakeMeter{}
	e, err := New(cfg, Deps{Logger: testLogger(), Meter: m})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if err := e.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(func() { _ = e.Stop(context.Background()) })

	rawSession(t, listenerAddr(t, e, "shared"), "/uncounted")
	sent, received := rawSession(t, listenerAddr(t, e, "edge"), "/counted")

	got := settledCounters(t, m, "tenant-a")
	if want := (trafficCounters{listenerID: "edge", bytesIn: sent, bytesOut: received, connsOpened: 1}); got != want {
		t.Fatalf("counters = %+v, want %+v", got, want)
	}
	if len(m.tenants) != 1 {
		t.Fatalf("the meter was given %d tenants, want only tenant-a", len(m.tenants))
	}
}

// TestMeter_RefusalKeepsTheEngineStopped checks that a tenant's listener the
// meter refuses is not served uncounted.
func TestMeter_RefusalKeepsTheEngineStopped(t *testing.T) {
	refused := errors.New("no counter for this tenant")
	cfg := publicConfig("http://127.0.0.1:1")
	cfg.Listeners[0].Tenant = "tenant-a"
	e, err := New(cfg, Deps{Logger: testLogger(), Meter: &fakeMeter{err: refused}})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	var lerr *ListenerError
	if err := e.Start(); !errors.Is(err, refused) || !errors.As(err, &lerr) || lerr.ID != "main" {
		_ = e.Stop(context.Background())
		t.Fatalf("Start err = %v, want a ListenerError of main that wraps the meter's refusal", err)
	}
	if got := e.Status().Listeners[0].BoundAddress; got != "" {
		t.Fatalf("bound address = %q after a refused start, want none", got)
	}
}

// noListenerMeter is a Meter that returns nothing and no error.
type noListenerMeter struct{}

func (noListenerMeter) Conn(net.Conn, string, string) (net.Conn, error) { return nil, nil }

func (noListenerMeter) Listener(net.Listener, string, string) (net.Listener, error) { return nil, nil }

// TestMeter_NoListenerKeepsTheEngineStopped checks that a meter which returns
// no listener is taken as a refusal.
func TestMeter_NoListenerKeepsTheEngineStopped(t *testing.T) {
	cfg := publicConfig("http://127.0.0.1:1")
	cfg.Listeners[0].Tenant = "tenant-a"
	e, err := New(cfg, Deps{Logger: testLogger(), Meter: noListenerMeter{}})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	var lerr *ListenerError
	if err := e.Start(); !errors.Is(err, ErrMeterNoListener) || !errors.As(err, &lerr) || lerr.ID != "main" {
		t.Fatalf("Start err = %v, want ErrMeterNoListener of main", err)
	}
}

// tallyConn counts the bytes a client sends and receives on a connection.
type tallyConn struct {
	net.Conn
	sent, received uint64
}

func (c *tallyConn) Read(p []byte) (int, error) {
	n, err := c.Conn.Read(p)
	c.received += uint64(n)
	return n, err
}

func (c *tallyConn) Write(p []byte) (int, error) {
	n, err := c.Conn.Write(p)
	c.sent += uint64(n)
	return n, err
}

// tlsSession sends one request for host on its own TLS connection, reads to
// the end and returns the bytes the client sent and received below TLS, the
// client hello among them.
func tlsSession(t *testing.T, addr, host string, roots *x509.CertPool) (sent, received uint64) {
	t.Helper()
	sent, received, _ = tlsSessionState(t, addr, host, roots)
	return sent, received
}

// tlsSessionState is tlsSession with the state of the client's connection.
func tlsSessionState(t *testing.T, addr, host string, roots *x509.CertPool) (sent, received uint64, state tls.ConnectionState) {
	t.Helper()
	raw, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer func() { _ = raw.Close() }()
	if err := raw.SetDeadline(time.Now().Add(30 * time.Second)); err != nil {
		t.Fatalf("set deadline: %v", err)
	}
	tally := &tallyConn{Conn: raw}
	conn := tls.Client(tally, &tls.Config{RootCAs: roots, ServerName: host, MinVersion: tls.VersionTLS13})
	if _, err := io.WriteString(conn, "GET / HTTP/1.1\r\nHost: "+host+"\r\nConnection: close\r\n\r\n"); err != nil {
		t.Fatalf("%s: write request: %v", host, err)
	}
	reply, err := io.ReadAll(conn)
	if err != nil {
		t.Fatalf("%s: read reply: %v", host, err)
	}
	if !strings.HasPrefix(string(reply), "HTTP/1.1 200") {
		t.Fatalf("%s: reply = %q, want 200", host, reply)
	}
	return tally.sent, tally.received, conn.ConnectionState()
}

// hostFree is a host of no tenant.
const hostFree = "free.example.com"

// threeHosts returns twoHosts with a certificate for hostFree too.
func threeHosts(t *testing.T) (*fakeSource, *x509.CertPool) {
	t.Helper()
	source, service, roots := twoHosts(t)
	source.certs[hostFree] = hostCert(t, service, hostFree, roots)
	return source, roots
}

// withFreeRoute adds a route for every other host, which has no tenant.
func withFreeRoute(cfg Config, backendURL string) Config {
	free := publicConfig(backendURL)
	cfg.Routes = append(cfg.Routes, free.Routes...)
	cfg.Pools = append(cfg.Pools, free.Pools...)
	return cfg
}

// TestMeter_CountsForTheTenantOfTheRoute checks that two tenants on one
// listener each have their own connections and every byte of them counted.
func TestMeter_CountsForTheTenantOfTheRoute(t *testing.T) {
	source, roots := threeHosts(t)
	backend := okBackend(t)
	m := &fakeMeter{}
	deps := tenantDeps()
	deps.Certificates, deps.Meter = source, m
	_, addr := startEngine(t, withFreeRoute(twoTenantsConfig(backend.URL), backend.URL), deps)

	want := map[string]trafficCounters{}
	for _, tt := range []struct {
		host, tenant string
		sessions     int
	}{{hostA, "tenant-a", 3}, {hostB, "tenant-b", 1}, {hostFree, "", 2}} {
		w := trafficCounters{listenerID: "main", connsOpened: tt.sessions}
		for range tt.sessions {
			sent, received := tlsSession(t, addr, tt.host, roots)
			w.bytesIn, w.bytesOut = w.bytesIn+sent, w.bytesOut+received
		}
		want[tt.tenant] = w
	}
	for _, tenant := range []string{"tenant-a", "tenant-b"} {
		if got := settledCounters(t, m, tenant); got != want[tenant] {
			t.Errorf("%s counters = %+v, want %+v", tenant, got, want[tenant])
		}
	}
	if len(m.tenants) != 2 || m.connCalls() != 4 {
		t.Errorf("the meter was asked %d times for %d tenants, want 4 times for 2", m.connCalls(), len(m.tenants))
	}
}

// TestMeter_CountsBothClientHellos checks a handshake in which the engine asks
// for a second client hello: both are counted, the question is not.
func TestMeter_CountsBothClientHellos(t *testing.T) {
	source, _, roots := twoHosts(t)
	m := &fakeMeter{}
	deps := tenantDeps()
	deps.Certificates, deps.Meter = source, m
	// The client offers P-521 but sends no key share for it.
	deps.ServerTLS = &tls.Config{MinVersion: tls.VersionTLS13, CurvePreferences: []tls.CurveID{tls.CurveP521}}
	_, addr := startEngine(t, twoTenantsConfig(okBackend(t).URL), deps)
	sent, received, state := tlsSessionState(t, addr, hostA, roots)
	if !state.HelloRetryRequest {
		t.Fatal("the engine did not ask for a second client hello")
	}
	got := settledCounters(t, m, "tenant-a")
	if got.bytesIn != sent || got.connsOpened != 1 {
		t.Errorf("counters = %+v, want %d bytes in on 1 connection", got, sent)
	}
	if got.bytesOut == 0 || got.bytesOut >= received {
		t.Errorf("bytes out = %d, want less than the %d the client received", got.bytesOut, received)
	}
}

func TestMeter_RefusalFailsTheHandshake(t *testing.T) {
	refused := errors.New("no counter for this tenant")
	for _, tt := range []struct {
		name  string
		meter Meter
		want  []error
	}{
		{"error", &fakeMeter{err: refused}, []error{ErrMeterRefusedConn, refused}},
		{"no connection", noListenerMeter{}, []error{ErrMeterNoConn}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			source, roots := threeHosts(t)
			backend, calls := countingBackend(t)
			deps := tenantDeps()
			deps.Certificates, deps.Meter = source, tt.meter
			e, addr := startEngine(t, withFreeRoute(twoTenantsConfig(backend.URL), backend.URL), deps)
			client := newClient(t, addr, false, &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS13})
			wantRefused(t, client, hostA)
			if got := calls.Load(); got != 0 {
				t.Errorf("the backend was called %d times, want 0", got)
			}
			wantServed(t, client, hostFree, source.certs[hostFree])

			near, far := net.Pipe()
			defer func() { _ = near.Close(); _ = far.Close() }()
			cert, err := e.certificateFor(&tls.ClientHelloInfo{ServerName: hostA, Conn: newEntryConn(near, "main")})
			var typed *CertificateError
			if cert != nil || !errors.As(err, &typed) || typed.ServerName != hostA {
				t.Fatalf("certificateFor = %v, %v; want a CertificateError of %s", cert, err, hostA)
			}
			for _, want := range tt.want {
				if !errors.Is(err, want) {
					t.Errorf("certificateFor = %v, want %v", err, want)
				}
			}
		})
	}
}

// closeCounter counts the calls of Close.
type closeCounter struct {
	net.Conn
	mu     sync.Mutex
	closes int
}

func (c *closeCounter) Close() error {
	c.mu.Lock()
	c.closes++
	c.mu.Unlock()
	return c.Conn.Close()
}

func (c *closeCounter) count() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.closes
}

// hookMeter is a Meter whose connections count their closes. It calls hook
// while the engine waits for a connection.
type hookMeter struct {
	hook func()
	conn *closeCounter
}

func (*hookMeter) Listener(ln net.Listener, _, _ string) (net.Listener, error) { return ln, nil }

func (m *hookMeter) Conn(conn net.Conn, _, _ string) (net.Conn, error) {
	m.conn = &closeCounter{Conn: conn}
	if m.hook != nil {
		m.hook()
	}
	return m.conn, nil
}

func TestMeter_ConnectionClosedOnce(t *testing.T) {
	setup := func(t *testing.T) (*entryConn, *closeCounter, *hookMeter) {
		near, far := net.Pipe()
		t.Cleanup(func() { _ = far.Close() })
		raw := &closeCounter{Conn: near}
		return newEntryConn(raw, "main"), raw, &hookMeter{}
	}
	t.Run("before an entry takes it", func(t *testing.T) {
		entry, raw, m := setup(t)
		if err := entry.Close(); err != nil {
			t.Errorf("close: %v", err)
		}
		if err := entry.take(m, "tenant-a"); !errors.Is(err, net.ErrClosed) {
			t.Errorf("take = %v, want net.ErrClosed", err)
		}
		if m.conn != nil || raw.count() != 1 {
			t.Errorf("closes of the raw connection = %d, meter asked %t; want 1 and not asked", raw.count(), m.conn != nil)
		}
	})
	t.Run("while the meter is asked", func(t *testing.T) {
		entry, raw, m := setup(t)
		m.hook = func() { _ = entry.Close() }
		if err := entry.take(m, "tenant-a"); !errors.Is(err, net.ErrClosed) {
			t.Errorf("take = %v, want net.ErrClosed", err)
		}
		_ = entry.Close()
		if m.conn.count() != 1 || raw.count() == 0 {
			t.Errorf("closes = %d counted, %d raw; want 1 counted and the raw one closed", m.conn.count(), raw.count())
		}
	})
	t.Run("after an entry took it", func(t *testing.T) {
		entry, raw, m := setup(t)
		if err := entry.take(m, "tenant-a"); err != nil {
			t.Fatalf("take: %v", err)
		}
		if err := entry.Close(); err != nil {
			t.Errorf("close: %v", err)
		}
		if err := entry.Close(); !errors.Is(err, net.ErrClosed) {
			t.Errorf("second close = %v, want net.ErrClosed", err)
		}
		if m.conn.count() != 1 || raw.count() != 1 {
			t.Errorf("closes = %d counted, %d raw; want 1 of each", m.conn.count(), raw.count())
		}
	})
	t.Run("from another goroutine", func(t *testing.T) {
		for range 500 {
			entry, raw, m := setup(t)
			done := make(chan struct{})
			go func() { defer close(done); _ = entry.Close() }()
			_ = entry.take(m, "tenant-a")
			<-done
			if m.conn != nil && m.conn.count() != 1 || raw.count() == 0 {
				t.Fatalf("closes of the raw connection = %d, meter asked %t; want each closed", raw.count(), m.conn != nil)
			}
		}
	})
}

// tenantOfHostA returns twoTenantsConfig with the host of tenant-a given to
// tenant, or to none.
func tenantOfHostA(backendURL, tenant string) Config {
	cfg := twoTenantsConfig(backendURL)
	cfg.Routes[0].Tenant, cfg.Pools[0].Tenant = tenant, tenant
	return cfg
}

// TestMeter_HostMovedToAnotherTenantIsMisdirected checks that a connection
// counted for one tenant serves no route of another after a reload, and that
// the client reaches the host again on a new one.
func TestMeter_HostMovedToAnotherTenantIsMisdirected(t *testing.T) {
	for _, major := range []int{1, 2} {
		for _, tt := range []struct{ from, to string }{{"tenant-a", "tenant-b"}, {"tenant-a", ""}, {"", "tenant-a"}} {
			t.Run(fmt.Sprintf("HTTP/%d from %q to %q", major, tt.from, tt.to), func(t *testing.T) {
				source, _, roots := twoHosts(t)
				backend, calls := countingBackend(t)
				m, sink := &fakeMeter{}, &captureSink{}
				deps := tenantDeps()
				deps.Certificates, deps.Meter, deps.Audit = source, m, sink
				e, addr := startEngine(t, tenantOfHostA(backend.URL, tt.from), deps)
				client := protocolClient(t, addr, major, &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS13})
				if status, _, _ := getAs(t, client, major, hostA); status != http.StatusOK {
					t.Fatalf("before the reload = %d, want 200", status)
				}
				if err := e.Reload(tenantOfHostA(backend.URL, tt.to)); err != nil {
					t.Fatalf("Reload: %v", err)
				}

				status, _, reused := getAs(t, client, major, hostA)
				if status != http.StatusMisdirectedRequest || !reused {
					t.Fatalf("after the reload = %d, same connection %t; want 421 on it", status, reused)
				}
				if ev := sink.last(t); ev.Decision != DecisionDeny || ev.RouteID != "route-tenant-a" {
					t.Errorf("audit event = %+v, want a denial of the route", ev)
				}
				if got := calls.Load(); got != 1 {
					t.Errorf("the backend was called %d times, want 1", got)
				}

				// An HTTP/2 client may send on the old connection until it has
				// read that the connection ends.
				deadline := time.Now().Add(30 * time.Second)
				for reused {
					status, _, reused = getAs(t, client, major, hostA)
					if reused && status != http.StatusMisdirectedRequest {
						t.Fatalf("old connection = %d, want 421", status)
					}
					if time.Now().After(deadline) {
						t.Fatal("the old connection was not closed")
					}
				}
				if status != http.StatusOK {
					t.Errorf("new connection = %d, want 200", status)
				}
				opened := 0
				m.count(tt.to, func(c *trafficCounters) { opened = c.connsOpened })
				if want := min(len(tt.to), 1); opened != want {
					t.Errorf("%d connections counted for %q, want %d", opened, tt.to, want)
				}
			})
		}
	}
}

// TestMeter_ListenerOfAnotherTenantServesNoRouteOfThisOne checks a listener
// that names a tenant: it serves that tenant's routes and those of none, and
// counts each connection once.
func TestMeter_ListenerOfAnotherTenantServesNoRouteOfThisOne(t *testing.T) {
	source, roots := threeHosts(t)
	backend, calls := countingBackend(t)
	m, sink := &fakeMeter{}, &captureSink{}
	deps := tenantDeps()
	deps.Certificates, deps.Meter, deps.Audit = source, m, sink
	cfg := withFreeRoute(twoTenantsConfig(backend.URL), backend.URL)
	cfg.Listeners[0].Tenant = "tenant-b"
	_, addr := startEngine(t, cfg, deps)

	conn, err := tls.Dial("tcp", addr, &tls.Config{RootCAs: roots, ServerName: hostA, MinVersion: tls.VersionTLS13})
	if err != nil {
		t.Fatalf("handshake: %v", err)
	}
	defer func() { _ = conn.Close() }()
	if err := conn.SetDeadline(time.Now().Add(30 * time.Second)); err != nil {
		t.Fatalf("set deadline: %v", err)
	}
	if _, err := io.WriteString(conn, "GET / HTTP/1.1\r\nHost: "+hostA+"\r\n\r\n"); err != nil {
		t.Fatalf("write request: %v", err)
	}
	resp, err := http.ReadResponse(bufio.NewReader(conn), nil)
	if err != nil {
		t.Fatalf("read response: %v", err)
	}
	defer closeBody(t, resp)
	if resp.StatusCode != http.StatusMisdirectedRequest || !resp.Close || calls.Load() != 0 {
		t.Errorf("route of tenant-a = %d, connection closes %t, %d backend calls; want 421, true and 0", resp.StatusCode, resp.Close, calls.Load())
	}
	if ev := sink.last(t); ev.Decision != DecisionDeny || ev.RouteID != "route-tenant-a" {
		t.Errorf("audit event = %+v, want a denial of the route", ev)
	}

	client := newClient(t, addr, false, &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS13})
	wantServed(t, client, hostB, source.certs[hostB])
	wantServed(t, client, hostFree, source.certs[hostFree])
	if got := settledCounters(t, m, "tenant-b"); got.connsOpened != 3 || got.connsInFlight != 0 {
		t.Errorf("tenant-b counters = %+v, want 3 connections, all closed", got)
	}
	if m.connCalls() != 0 || len(m.tenants) != 1 {
		t.Errorf("the meter was asked for %d connections and %d tenants, want none beside the listener's", m.connCalls(), len(m.tenants))
	}
}
