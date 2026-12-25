//go:build integration

// Package plugin_ingress drives the host's listener of row plugin-ingress
// (docs/plans/3842.md, slice host-listener) through its public API on real
// loopback sockets, with a test handler in place of a plugin. It proves the
// slice's acceptance: a client under the limit reaches the handler with its
// address; a client over the limit is refused and the handler sees no byte of
// it; a port removed from the list accepts nothing; and the host stays healthy
// when the handler is gone.
package plugin_ingress

import (
	"context"
	"errors"
	"io"
	"net"
	"net/netip"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jeremyhahn/go-quicbaas/pkg/pluginingress"
)

// handler echoes each connection and datagram and records who sent what.
// While gone is set it fails every call, as a handler with no ready instance
// behind it would.
type handler struct {
	gone atomic.Bool

	mu      sync.Mutex
	clients []netip.AddrPort
	bytes   []byte
}

func (h *handler) record(client netip.AddrPort, b []byte) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.clients = append(h.clients, client)
	h.bytes = append(h.bytes, b...)
}

func (h *handler) seen() ([]netip.AddrPort, string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]netip.AddrPort(nil), h.clients...), string(h.bytes)
}

func (h *handler) HandleConn(_ context.Context, c *pluginingress.Conn) error {
	if h.gone.Load() {
		return errors.New("no ready instance")
	}
	buf := make([]byte, 256)
	n, err := c.Read(buf)
	if err != nil {
		return nil
	}
	h.record(c.Client(), buf[:n])
	_, err = c.Write(buf[:n])
	return err
}

func (h *handler) HandleDatagram(_ context.Context, d *pluginingress.Datagram) error {
	if h.gone.Load() {
		return errors.New("no ready instance")
	}
	h.record(d.Client(), d.Payload())
	return d.Reply(d.Payload())
}

func ep(p pluginingress.Protocol) pluginingress.Endpoint {
	return pluginingress.Endpoint{Addr: netip.MustParseAddrPort("127.0.0.1:0"), Protocol: p}
}

func start(t *testing.T, cfg pluginingress.Config) (*pluginingress.Host, *handler, netip.AddrPort, netip.AddrPort) {
	t.Helper()
	h := &handler{}
	host, err := pluginingress.New(h, cfg)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() { _ = host.Close() })
	if err := host.Apply([]pluginingress.Endpoint{ep(pluginingress.TCP), ep(pluginingress.UDP)}); err != nil {
		t.Fatalf("Apply: %v", err)
	}
	ta, ok1 := host.Bound(ep(pluginingress.TCP))
	ua, ok2 := host.Bound(ep(pluginingress.UDP))
	if !ok1 || !ok2 {
		t.Fatal("endpoints not open after Apply")
	}
	return host, h, ta, ua
}

func roundTripTCP(a netip.AddrPort, msg string) (netip.AddrPort, string, error) {
	c, err := net.DialTimeout("tcp4", a.String(), 5*time.Second)
	if err != nil {
		return netip.AddrPort{}, "", err
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(5 * time.Second))
	if _, err := c.Write([]byte(msg)); err != nil {
		return netip.AddrPort{}, "", err
	}
	got := make([]byte, len(msg))
	_, err = io.ReadFull(c, got)
	return c.LocalAddr().(*net.TCPAddr).AddrPort(), string(got), err
}

func roundTripUDP(a netip.AddrPort, msg string) (netip.AddrPort, string, error) {
	c, err := net.DialUDP("udp4", nil, net.UDPAddrFromAddrPort(a))
	if err != nil {
		return netip.AddrPort{}, "", err
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(2 * time.Second))
	if _, err := c.Write([]byte(msg)); err != nil {
		return netip.AddrPort{}, "", err
	}
	buf := make([]byte, 256)
	n, err := c.Read(buf)
	return c.LocalAddr().(*net.UDPAddr).AddrPort(), string(buf[:n]), err
}

func TestClientUnderLimitReachesHandlerWithItsAddress(t *testing.T) {
	_, h, ta, ua := start(t, pluginingress.Config{})
	tcpClient, got, err := roundTripTCP(ta, "tcp-hello")
	if err != nil || got != "tcp-hello" {
		t.Fatalf("TCP round trip = %q, %v", got, err)
	}
	udpClient, got, err := roundTripUDP(ua, "udp-hello")
	if err != nil || got != "udp-hello" {
		t.Fatalf("UDP round trip = %q, %v", got, err)
	}
	clients, _ := h.seen()
	if len(clients) != 2 || clients[0] != tcpClient || clients[1] != udpClient {
		t.Fatalf("handler saw clients %v, want [%s %s]", clients, tcpClient, udpClient)
	}
}

func TestClientOverLimitIsRefusedWithNoByteDelivered(t *testing.T) {
	host, h, ta, ua := start(t, pluginingress.Config{
		ConnRate: 0.001, ConnBurst: 1, DatagramRate: 0.001, DatagramBurst: 1,
	})
	if _, _, err := roundTripTCP(ta, "first"); err != nil {
		t.Fatalf("first TCP connection: %v", err)
	}
	if _, _, err := roundTripTCP(ta, "over-tcp"); err == nil {
		t.Fatal("TCP connection over the limit was answered")
	}
	if _, _, err := roundTripUDP(ua, "first"); err != nil {
		t.Fatalf("first datagram: %v", err)
	}
	if _, _, err := roundTripUDP(ua, "over-udp"); err == nil {
		t.Fatal("datagram over the limit was answered")
	}
	s := host.Stats()
	if s.ConnsRefusedRate != 1 || s.DatagramsDroppedRate != 1 {
		t.Fatalf("refused %d connections and dropped %d datagrams for the rate, want 1 and 1", s.ConnsRefusedRate, s.DatagramsDroppedRate)
	}
	if _, b := h.seen(); b != "firstfirst" {
		t.Fatalf("handler saw bytes %q, want only the two first messages", b)
	}
}

func TestRemovedPortAcceptsNothing(t *testing.T) {
	host, h, ta, ua := start(t, pluginingress.Config{})
	if err := host.Apply([]pluginingress.Endpoint{ep(pluginingress.UDP)}); err != nil {
		t.Fatalf("Apply without the TCP endpoint: %v", err)
	}
	if _, _, err := roundTripTCP(ta, "x"); err == nil {
		t.Fatal("removed TCP port answered")
	}
	if _, got, err := roundTripUDP(ua, "kept"); err != nil || got != "kept" {
		t.Fatalf("UDP endpoint left in the list: %q, %v", got, err)
	}
	if err := host.Apply(nil); err != nil {
		t.Fatalf("Apply(nil): %v", err)
	}
	if _, _, err := roundTripUDP(ua, "gone"); err == nil {
		t.Fatal("removed UDP port answered")
	}
	if _, b := h.seen(); b != "kept" {
		t.Fatalf("handler saw bytes %q, want only %q", b, "kept")
	}
}

func TestHostHealthyWhenHandlerIsGone(t *testing.T) {
	host, h, ta, ua := start(t, pluginingress.Config{})
	h.gone.Store(true)
	if _, _, err := roundTripTCP(ta, "x"); err == nil {
		t.Fatal("TCP answered with no handler behind it")
	}
	if _, _, err := roundTripUDP(ua, "x"); err == nil {
		t.Fatal("UDP answered with no handler behind it")
	}
	if f := host.Stats().HandlerFailures; f != 2 {
		t.Fatalf("HandlerFailures = %d, want 2", f)
	}
	h.gone.Store(false)
	if _, got, err := roundTripTCP(ta, "back"); err != nil || got != "back" {
		t.Fatalf("TCP after the handler came back: %q, %v", got, err)
	}
	if _, got, err := roundTripUDP(ua, "back"); err != nil || got != "back" {
		t.Fatalf("UDP after the handler came back: %q, %v", got, err)
	}
}
