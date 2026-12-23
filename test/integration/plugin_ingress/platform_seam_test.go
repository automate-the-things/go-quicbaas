//go:build integration

package plugin_ingress

// Slice platform-seam of docs/plans/3842.md. Under go-trusted-platform the
// listener's address is a service address of its service-vip or its gateway,
// handed to the host from outside; the platform routes it to the node and
// keeps the client's source address. These tests stand in for that route on
// loopback: the listener is bound to a service address the test hands in
// (127.0.0.2, not the address the clients use), clients dial from addresses of
// their own (127.0.0.3 and 127.0.0.4), and the handler must see each client's
// address as its connection or datagram arrives, never the service address.
// The rate limit is keyed on that same address.

import (
	"context"
	"io"
	"net"
	"net/netip"
	"sync"
	"testing"
	"time"

	"github.com/jeremyhahn/go-quicbaas/pkg/pluginingress"
)

var (
	serviceAddr = netip.MustParseAddr("127.0.0.2")
	clientA     = netip.MustParseAddr("127.0.0.3")
	clientB     = netip.MustParseAddr("127.0.0.4")
)

// seen is one call the seam handler received.
type seen struct {
	client   netip.AddrPort
	listener pluginingress.Endpoint
}

// seamHandler echoes and records the client and the listener of every call.
type seamHandler struct {
	mu    sync.Mutex
	calls []seen
}

func (h *seamHandler) add(c netip.AddrPort, l pluginingress.Endpoint) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.calls = append(h.calls, seen{client: c, listener: l})
}

func (h *seamHandler) all() []seen {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]seen(nil), h.calls...)
}

func (h *seamHandler) HandleConn(_ context.Context, c *pluginingress.Conn) error {
	buf := make([]byte, 64)
	n, err := c.Read(buf)
	if err != nil {
		return err
	}
	h.add(c.Client(), c.Listener())
	_, err = c.Write(buf[:n])
	return err
}

func (h *seamHandler) HandleDatagram(_ context.Context, d *pluginingress.Datagram) error {
	h.add(d.Client(), d.Listener())
	return d.Reply(d.Payload())
}

// startSeam opens TCP and UDP endpoints on the service address handed in.
func startSeam(t *testing.T, cfg pluginingress.Config) (*pluginingress.Host, *seamHandler, netip.AddrPort, netip.AddrPort) {
	t.Helper()
	h := &seamHandler{}
	host, err := pluginingress.New(h, cfg)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() { _ = host.Close() })
	tcp := pluginingress.Endpoint{Addr: netip.AddrPortFrom(serviceAddr, 0), Protocol: pluginingress.TCP}
	udp := pluginingress.Endpoint{Addr: netip.AddrPortFrom(serviceAddr, 0), Protocol: pluginingress.UDP}
	if err := host.Apply([]pluginingress.Endpoint{tcp, udp}); err != nil {
		t.Fatalf("Apply on service address %s: %v", serviceAddr, err)
	}
	ta, ok1 := host.Bound(tcp)
	ua, ok2 := host.Bound(udp)
	if !ok1 || !ok2 {
		t.Fatal("service address endpoints not open after Apply")
	}
	if ta.Addr() != serviceAddr || ua.Addr() != serviceAddr {
		t.Fatalf("bound to %s and %s, want the service address %s", ta, ua, serviceAddr)
	}
	return host, h, ta, ua
}

// tcpFrom dials the listener from the given client address.
func tcpFrom(from, to netip.AddrPort, msg string) (netip.AddrPort, error) {
	d := net.Dialer{Timeout: 5 * time.Second, LocalAddr: net.TCPAddrFromAddrPort(from)}
	c, err := d.Dial("tcp4", to.String())
	if err != nil {
		return netip.AddrPort{}, err
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(5 * time.Second))
	if _, err := c.Write([]byte(msg)); err != nil {
		return netip.AddrPort{}, err
	}
	got := make([]byte, len(msg))
	if _, err := io.ReadFull(c, got); err != nil {
		return netip.AddrPort{}, err
	}
	return c.LocalAddr().(*net.TCPAddr).AddrPort(), nil
}

// udpFrom sends one datagram to the listener from the given client address
// and waits for the echo.
func udpFrom(from, to netip.AddrPort, msg string) (netip.AddrPort, error) {
	c, err := net.DialUDP("udp4", net.UDPAddrFromAddrPort(from), net.UDPAddrFromAddrPort(to))
	if err != nil {
		return netip.AddrPort{}, err
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(2 * time.Second))
	if _, err := c.Write([]byte(msg)); err != nil {
		return netip.AddrPort{}, err
	}
	buf := make([]byte, 64)
	n, err := c.Read(buf)
	if err != nil {
		return netip.AddrPort{}, err
	}
	if string(buf[:n]) != msg {
		return netip.AddrPort{}, io.ErrUnexpectedEOF
	}
	return c.LocalAddr().(*net.UDPAddr).AddrPort(), nil
}

func TestServiceAddressHandedInDeliversClientAddressAsItArrives(t *testing.T) {
	_, h, ta, ua := startSeam(t, pluginingress.Config{})
	tcpClient, err := tcpFrom(netip.AddrPortFrom(clientA, 0), ta, "tcp")
	if err != nil {
		t.Fatalf("TCP from %s to %s: %v", clientA, ta, err)
	}
	udpClient, err := udpFrom(netip.AddrPortFrom(clientB, 0), ua, "udp")
	if err != nil {
		t.Fatalf("UDP from %s to %s: %v", clientB, ua, err)
	}
	if tcpClient.Addr() != clientA || udpClient.Addr() != clientB {
		t.Fatalf("clients dialled from %s and %s, want %s and %s", tcpClient, udpClient, clientA, clientB)
	}
	calls := h.all()
	if len(calls) != 2 {
		t.Fatalf("handler saw %d calls, want 2", len(calls))
	}
	want := []struct {
		client netip.AddrPort
		proto  pluginingress.Protocol
	}{{tcpClient, pluginingress.TCP}, {udpClient, pluginingress.UDP}}
	for i, w := range want {
		got := calls[i]
		if got.client != w.client {
			t.Errorf("%s call: client %s, want %s as it arrived", w.proto, got.client, w.client)
		}
		if got.listener.Protocol != w.proto || got.listener.Addr.Addr() != serviceAddr {
			t.Errorf("%s call: listener %s, want %s on the service address %s", w.proto, got.listener, w.proto, serviceAddr)
		}
	}
}

func TestServiceAddressRateLimitKeysOnClientAddress(t *testing.T) {
	host, h, ta, ua := startSeam(t, pluginingress.Config{
		ConnRate: 0.001, ConnBurst: 1, DatagramRate: 0.001, DatagramBurst: 1,
	})
	fromA := netip.AddrPortFrom(clientA, 0)
	fromB := netip.AddrPortFrom(clientB, 0)
	if _, err := tcpFrom(fromA, ta, "a1"); err != nil {
		t.Fatalf("first TCP connection of %s: %v", clientA, err)
	}
	if _, err := tcpFrom(fromA, ta, "a2"); err == nil {
		t.Fatalf("TCP connection of %s over its limit was answered", clientA)
	}
	if _, err := tcpFrom(fromB, ta, "b1"); err != nil {
		t.Fatalf("TCP connection of %s refused by the limit of %s: %v", clientB, clientA, err)
	}
	if _, err := udpFrom(fromA, ua, "a1"); err != nil {
		t.Fatalf("first datagram of %s: %v", clientA, err)
	}
	if _, err := udpFrom(fromA, ua, "a2"); err == nil {
		t.Fatalf("datagram of %s over its limit was answered", clientA)
	}
	if _, err := udpFrom(fromB, ua, "b1"); err != nil {
		t.Fatalf("datagram of %s dropped by the limit of %s: %v", clientB, clientA, err)
	}
	st := host.Stats()
	if st.ConnsRefusedRate != 1 || st.DatagramsDroppedRate != 1 {
		t.Fatalf("refused %d connections and dropped %d datagrams for the rate, want 1 and 1", st.ConnsRefusedRate, st.DatagramsDroppedRate)
	}
	var perClient = map[netip.Addr]int{}
	for _, c := range h.all() {
		perClient[c.client.Addr()]++
	}
	if perClient[clientA] != 2 || perClient[clientB] != 2 || len(perClient) != 2 {
		t.Fatalf("handler calls per client %v, want 2 for %s and 2 for %s", perClient, clientA, clientB)
	}
}
