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
	"context"
	"errors"
	"io"
	"net"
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

func (m *fakeMeter) count(tenant string, f func(*trafficCounters)) {
	m.mu.Lock()
	defer m.mu.Unlock()
	f(m.tenants[tenant])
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

// noListenerMeter is a Meter that returns neither a listener nor an error.
type noListenerMeter struct{}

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
