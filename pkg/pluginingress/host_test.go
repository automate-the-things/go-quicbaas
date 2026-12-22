package pluginingress

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/netip"
	"os"
	"sync"
	"testing"
	"time"
)

// recorder is the test handler: it records every connection and datagram it
// is handed and the bytes of each, and echoes them back.
type recorder struct {
	mu      sync.Mutex
	conns   []netip.AddrPort
	lns     []Endpoint
	dgrams  []netip.AddrPort
	payload [][]byte
	bytes   []byte
	connFn  func(ctx context.Context, c *Conn) error
	dgramFn func(ctx context.Context, d *Datagram) error
}

func (r *recorder) HandleConn(ctx context.Context, c *Conn) error {
	r.mu.Lock()
	r.conns = append(r.conns, c.Client())
	r.lns = append(r.lns, c.Listener())
	fn := r.connFn
	r.mu.Unlock()
	if fn != nil {
		return fn(ctx, c)
	}
	return r.echo(c)
}

// echo copies what the client sends back to it, recording the bytes.
func (r *recorder) echo(c *Conn) error {
	buf := make([]byte, 64)
	for {
		n, err := c.Read(buf)
		if n > 0 {
			r.mu.Lock()
			r.bytes = append(r.bytes, buf[:n]...)
			r.mu.Unlock()
			if _, werr := c.Write(buf[:n]); werr != nil {
				return nil
			}
		}
		if err != nil {
			return nil
		}
	}
}

func (r *recorder) HandleDatagram(ctx context.Context, d *Datagram) error {
	r.mu.Lock()
	r.dgrams = append(r.dgrams, d.Client())
	r.payload = append(r.payload, d.Payload())
	fn := r.dgramFn
	r.mu.Unlock()
	if fn != nil {
		return fn(ctx, d)
	}
	return d.Reply(d.Payload())
}

func (r *recorder) snapshot() (conns, dgrams int, b []byte) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.conns), len(r.dgrams), append([]byte(nil), r.bytes...)
}

var loopback = netip.MustParseAddr("127.0.0.1")

func tcpEP() Endpoint { return Endpoint{Addr: netip.AddrPortFrom(loopback, 0), Protocol: TCP} }
func udpEP() Endpoint { return Endpoint{Addr: netip.AddrPortFrom(loopback, 0), Protocol: UDP} }

func newHost(t *testing.T, r *recorder, cfg Config, eps ...Endpoint) *Host {
	t.Helper()
	if cfg.Logger == nil {
		cfg.Logger = slog.New(slog.DiscardHandler)
	}
	h, err := New(r, cfg)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() { _ = h.Close() })
	if err := h.Apply(eps); err != nil {
		t.Fatalf("Apply: %v", err)
	}
	return h
}

func bound(t *testing.T, h *Host, ep Endpoint) netip.AddrPort {
	t.Helper()
	a, ok := h.Bound(ep)
	if !ok {
		t.Fatalf("endpoint %s is not open", ep)
	}
	return a
}

func dialTCP(t *testing.T, a netip.AddrPort) *net.TCPConn {
	t.Helper()
	c, err := net.DialTCP("tcp4", nil, net.TCPAddrFromAddrPort(a))
	if err != nil {
		t.Fatalf("dial %s: %v", a, err)
	}
	t.Cleanup(func() { _ = c.Close() })
	_ = c.SetDeadline(time.Now().Add(5 * time.Second))
	return c
}

// refusedTCP reports whether the host refused a connection: the dial is reset
// (the host's reset can arrive before connect returns) or the connection is
// closed before it answers.
func refusedTCP(a netip.AddrPort, msg string) bool {
	c, err := net.DialTimeout("tcp4", a.String(), 5*time.Second)
	if err != nil {
		return true
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(5 * time.Second))
	_, _ = c.Write([]byte(msg))
	_, err = c.Read(make([]byte, 16))
	return err != nil && !errors.Is(err, os.ErrDeadlineExceeded)
}

func dialUDP(t *testing.T, a netip.AddrPort) *net.UDPConn {
	t.Helper()
	c, err := net.DialUDP("udp4", nil, net.UDPAddrFromAddrPort(a))
	if err != nil {
		t.Fatalf("dial %s: %v", a, err)
	}
	t.Cleanup(func() { _ = c.Close() })
	_ = c.SetDeadline(time.Now().Add(5 * time.Second))
	return c
}

func eventually(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func echo(t *testing.T, c net.Conn, msg string) {
	t.Helper()
	if _, err := c.Write([]byte(msg)); err != nil {
		t.Fatalf("write: %v", err)
	}
	got := make([]byte, len(msg))
	if _, err := io.ReadFull(c, got); err != nil {
		t.Fatalf("read echo: %v", err)
	}
	if string(got) != msg {
		t.Fatalf("echo = %q, want %q", got, msg)
	}
}

func TestTCPConnReachesHandlerWithClientAddress(t *testing.T) {
	r := &recorder{}
	h := newHost(t, r, Config{}, tcpEP())
	c := dialTCP(t, bound(t, h, tcpEP()))
	echo(t, c, "hello")

	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.conns) != 1 {
		t.Fatalf("handler saw %d connections, want 1", len(r.conns))
	}
	if want := c.LocalAddr().(*net.TCPAddr).AddrPort(); r.conns[0] != want {
		t.Fatalf("client address = %s, want %s", r.conns[0], want)
	}
	if r.lns[0] != tcpEP() {
		t.Fatalf("listener = %s, want %s", r.lns[0], tcpEP())
	}
}

func TestUDPDatagramReachesHandlerWithClientAddressAndReplies(t *testing.T) {
	r := &recorder{}
	h := newHost(t, r, Config{}, udpEP())
	c := dialUDP(t, bound(t, h, udpEP()))
	if _, err := c.Write([]byte("ping")); err != nil {
		t.Fatalf("write: %v", err)
	}
	buf := make([]byte, 16)
	n, err := c.Read(buf)
	if err != nil {
		t.Fatalf("read reply: %v", err)
	}
	if string(buf[:n]) != "ping" {
		t.Fatalf("reply = %q, want ping", buf[:n])
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if want := c.LocalAddr().(*net.UDPAddr).AddrPort(); len(r.dgrams) != 1 || r.dgrams[0] != want {
		t.Fatalf("datagram clients = %v, want [%s]", r.dgrams, want)
	}
}

// A client over its connection rate is closed by the host and the handler
// sees no byte of it.
func TestTCPClientOverRateIsRefusedBeforeAnyByte(t *testing.T) {
	r := &recorder{}
	h := newHost(t, r, Config{ConnRate: 0.001, ConnBurst: 1}, tcpEP())
	a := bound(t, h, tcpEP())

	first := dialTCP(t, a)
	echo(t, first, "a")

	if !refusedTCP(a, "forbidden") {
		t.Fatal("connection over the rate stayed open")
	}
	eventually(t, "the refusal to be counted", func() bool { return h.Stats().ConnsRefusedRate == 1 })

	conns, _, got := r.snapshot()
	if conns != 1 || string(got) != "a" {
		t.Fatalf("handler saw %d connections and bytes %q; want 1 and %q", conns, got, "a")
	}
	if s := h.Stats(); s.ConnsAccepted != 1 {
		t.Fatalf("ConnsAccepted = %d, want 1", s.ConnsAccepted)
	}
}

func TestUDPClientOverRateIsDropped(t *testing.T) {
	r := &recorder{dgramFn: func(context.Context, *Datagram) error { return nil }}
	h := newHost(t, r, Config{DatagramRate: 0.001, DatagramBurst: 1}, udpEP())
	c := dialUDP(t, bound(t, h, udpEP()))
	for _, m := range []string{"one", "two"} {
		if _, err := c.Write([]byte(m)); err != nil {
			t.Fatalf("write: %v", err)
		}
	}
	eventually(t, "the drop to be counted", func() bool { return h.Stats().DatagramsDroppedRate == 1 })
	eventually(t, "the first datagram", func() bool { _, d, _ := r.snapshot(); return d == 1 })
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.payload) != 1 || string(r.payload[0]) != "one" {
		t.Fatalf("handler payloads = %q, want [one]", r.payload)
	}
}

// Removing an endpoint closes its socket and the connections in flight on it;
// the port then accepts nothing.
func TestRemovedEndpointClosesSocketAndConnections(t *testing.T) {
	r := &recorder{}
	h := newHost(t, r, Config{}, tcpEP(), udpEP())
	ta, ua := bound(t, h, tcpEP()), bound(t, h, udpEP())
	inflight := dialTCP(t, ta)
	echo(t, inflight, "x")

	if err := h.Apply(nil); err != nil {
		t.Fatalf("Apply(nil): %v", err)
	}
	if eps := h.Endpoints(); len(eps) != 0 {
		t.Fatalf("Endpoints = %v, want none", eps)
	}
	if _, err := inflight.Read(make([]byte, 1)); err == nil {
		t.Fatal("in-flight connection still open after its endpoint left the list")
	}
	if c, err := net.DialTimeout("tcp4", ta.String(), time.Second); err == nil {
		_ = c.Close()
		t.Fatalf("removed TCP endpoint %s still accepts", ta)
	}
	// The sockets are released: the same ports bind again.
	ln, err := net.ListenTCP("tcp4", net.TCPAddrFromAddrPort(ta))
	if err != nil {
		t.Fatalf("TCP port of the removed endpoint is still held: %v", err)
	}
	_ = ln.Close()
	pc, err := net.ListenUDP("udp4", net.UDPAddrFromAddrPort(ua))
	if err != nil {
		t.Fatalf("UDP port of the removed endpoint is still held: %v", err)
	}
	_ = pc.Close()
}

// Apply keeps an endpoint that stays in the list open, with its connections.
func TestApplyKeepsListedEndpoint(t *testing.T) {
	r := &recorder{}
	h := newHost(t, r, Config{}, tcpEP(), udpEP())
	c := dialTCP(t, bound(t, h, tcpEP()))
	echo(t, c, "1")
	if err := h.Apply([]Endpoint{tcpEP()}); err != nil {
		t.Fatalf("Apply: %v", err)
	}
	echo(t, c, "2")
	if eps := h.Endpoints(); len(eps) != 1 || eps[0] != tcpEP() {
		t.Fatalf("Endpoints = %v, want [%s]", eps, tcpEP())
	}
}

// A handler that panics or fails loses its connection or datagram; the
// listener keeps serving the next.
func TestHandlerGoneHostStaysHealthy(t *testing.T) {
	var mu sync.Mutex
	gone := true
	r := &recorder{}
	r.connFn = func(ctx context.Context, c *Conn) error {
		mu.Lock()
		g := gone
		mu.Unlock()
		if g {
			panic("instance gone")
		}
		return r.echo(c)
	}
	r.dgramFn = func(_ context.Context, d *Datagram) error {
		mu.Lock()
		defer mu.Unlock()
		if gone {
			return errors.New("no ready instance")
		}
		return d.Reply(d.Payload())
	}
	h := newHost(t, r, Config{}, tcpEP(), udpEP())
	ta, ua := bound(t, h, tcpEP()), bound(t, h, udpEP())

	c := dialTCP(t, ta)
	if _, err := c.Read(make([]byte, 1)); err == nil {
		t.Fatal("connection of a panicked handler stayed open")
	}
	u := dialUDP(t, ua)
	if _, err := u.Write([]byte("lost")); err != nil {
		t.Fatalf("write: %v", err)
	}
	eventually(t, "both failures", func() bool { return h.Stats().HandlerFailures == 2 })

	mu.Lock()
	gone = false
	mu.Unlock()
	echo(t, dialTCP(t, ta), "back")
	if _, err := u.Write([]byte("back")); err != nil {
		t.Fatalf("write: %v", err)
	}
	buf := make([]byte, 8)
	if n, err := u.Read(buf); err != nil || string(buf[:n]) != "back" {
		t.Fatalf("datagram after recovery: %q, %v", buf[:n], err)
	}
}

func TestMaxConnsRefusesOverCapacity(t *testing.T) {
	release := make(chan struct{})
	r := &recorder{connFn: func(ctx context.Context, c *Conn) error {
		select {
		case <-release:
		case <-ctx.Done():
		}
		return nil
	}}
	h := newHost(t, r, Config{MaxConns: 1}, tcpEP())
	a := bound(t, h, tcpEP())
	_ = dialTCP(t, a)
	eventually(t, "the first connection", func() bool { return h.Stats().ConnsAccepted == 1 })
	if !refusedTCP(a, "over") {
		t.Fatal("connection over MaxConns stayed open")
	}
	eventually(t, "the refusal", func() bool { return h.Stats().ConnsRefusedCapacity == 1 })
	close(release)
	if conns, _, _ := r.snapshot(); conns != 1 {
		t.Fatalf("handler saw %d connections, want 1", conns)
	}
}

func TestDatagramOverMaxSizeIsDropped(t *testing.T) {
	r := &recorder{dgramFn: func(context.Context, *Datagram) error { return nil }}
	h := newHost(t, r, Config{MaxDatagramSize: 4}, udpEP())
	c := dialUDP(t, bound(t, h, udpEP()))
	_, _ = c.Write([]byte("12345"))
	_, _ = c.Write([]byte("1234"))
	eventually(t, "the size drop", func() bool { return h.Stats().DatagramsDroppedSize == 1 })
	eventually(t, "the datagram within the size", func() bool { _, d, _ := r.snapshot(); return d == 1 })
}

func TestDatagramOverInflightIsDropped(t *testing.T) {
	release := make(chan struct{})
	r := &recorder{dgramFn: func(ctx context.Context, _ *Datagram) error {
		select {
		case <-release:
		case <-ctx.Done():
		}
		return nil
	}}
	h := newHost(t, r, Config{MaxInflightDatagrams: 1}, udpEP())
	c := dialUDP(t, bound(t, h, udpEP()))
	_, _ = c.Write([]byte("held"))
	eventually(t, "the held datagram", func() bool { return h.Stats().DatagramsDelivered == 1 })
	_, _ = c.Write([]byte("over"))
	eventually(t, "the capacity drop", func() bool { return h.Stats().DatagramsDroppedCapacity == 1 })
	close(release)
}

// When one endpoint of a list cannot be opened, Apply opens none of it.
func TestApplyFailureOpensNothing(t *testing.T) {
	taken, err := net.ListenTCP("tcp4", net.TCPAddrFromAddrPort(netip.AddrPortFrom(loopback, 0)))
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer taken.Close()
	busy := Endpoint{Addr: taken.Addr().(*net.TCPAddr).AddrPort(), Protocol: TCP}

	r := &recorder{}
	h := newHost(t, r, Config{})
	err = h.Apply([]Endpoint{udpEP(), busy})
	if !errors.Is(err, ErrListen) {
		t.Fatalf("Apply with a busy port: %v, want ErrListen", err)
	}
	if eps := h.Endpoints(); len(eps) != 0 {
		t.Fatalf("Endpoints = %v after a failed Apply, want none", eps)
	}
}

func TestPrivilegedPortWithoutCapabilityIsRefused(t *testing.T) {
	r := &recorder{}
	h := newHost(t, r, Config{})
	h.privCheck = func(port uint16) error { return ErrPrivilegedPort }
	err := h.Apply([]Endpoint{{Addr: netip.AddrPortFrom(loopback, 53), Protocol: UDP}})
	if !errors.Is(err, ErrPrivilegedPort) {
		t.Fatalf("Apply(udp/53) = %v, want ErrPrivilegedPort", err)
	}
	if eps := h.Endpoints(); len(eps) != 0 {
		t.Fatalf("Endpoints = %v, want none", eps)
	}
}

func TestRefusedInputs(t *testing.T) {
	if _, err := New(nil, Config{}); !errors.Is(err, ErrNoHandler) {
		t.Fatalf("New(nil) = %v, want ErrNoHandler", err)
	}
	for _, cfg := range []Config{{ConnRate: -1}, {DatagramBurst: -1}, {MaxConns: -1}, {MaxDatagramSize: 70000}} {
		if _, err := New(&recorder{}, cfg); !errors.Is(err, ErrInvalidConfig) {
			t.Fatalf("New(%+v) = %v, want ErrInvalidConfig", cfg, err)
		}
	}
	h := newHost(t, &recorder{}, Config{})
	for _, ep := range []Endpoint{
		{Addr: netip.AddrPortFrom(loopback, 0), Protocol: "sctp"},
		{Addr: netip.AddrPortFrom(loopback, 0)},
		{Protocol: TCP},
	} {
		if err := h.Apply([]Endpoint{ep}); !errors.Is(err, ErrInvalidEndpoint) {
			t.Fatalf("Apply(%+v) = %v, want ErrInvalidEndpoint", ep, err)
		}
	}
	if err := h.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if err := h.Apply([]Endpoint{tcpEP()}); !errors.Is(err, ErrClosed) {
		t.Fatalf("Apply after Close = %v, want ErrClosed", err)
	}
}

// Close ends every handler call and leaves no socket open.
func TestCloseEndsHandlersAndSockets(t *testing.T) {
	r := &recorder{}
	h := newHost(t, r, Config{}, tcpEP())
	a := bound(t, h, tcpEP())
	c := dialTCP(t, a)
	echo(t, c, "x")
	if err := h.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if _, err := c.Read(make([]byte, 1)); err == nil {
		t.Fatal("connection open after Close")
	}
	if c2, err := net.DialTimeout("tcp4", a.String(), time.Second); err == nil {
		_ = c2.Close()
		t.Fatal("port accepts after Close")
	}
}
