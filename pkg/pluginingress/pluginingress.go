// Package pluginingress is the host's listener for a plugin's port (SPEC row
// plugin-ingress, docs/plans/3842.md slice host-listener).
//
// A plugin instance holds no listener and has no network interface. The host
// holds the listener instead: it opens a TCP or UDP socket on each endpoint of
// the list it is given, refuses a client over its rate limit before any byte of
// that client is read, and hands every other connection or datagram, with the
// client's address, to a Handler. The open socket is never handed out: a
// Handler sees a Conn or a Datagram, which carry the bytes, the client's address
// and the listener, and nothing that reaches the socket itself.
//
// The package is pure Go with no build tag, so quicbaasd (cgo off) and the node
// agent link the same listener.
package pluginingress

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/netip"
	"time"
)

// Errors the listener returns. Each is wrapped with what failed and its
// subject; test with errors.Is.
var (
	// ErrInvalidEndpoint: an endpoint names no address or a protocol other
	// than tcp or udp.
	ErrInvalidEndpoint = errors.New("pluginingress: invalid endpoint")
	// ErrInvalidConfig: a limit of the Config is negative.
	ErrInvalidConfig = errors.New("pluginingress: invalid config")
	// ErrNoHandler: New was given no Handler.
	ErrNoHandler = errors.New("pluginingress: no handler")
	// ErrPrivilegedPort: a port below 1024 was asked of a process that may
	// not bind it (it needs CAP_NET_BIND_SERVICE).
	ErrPrivilegedPort = errors.New("pluginingress: privileged port needs CAP_NET_BIND_SERVICE")
	// ErrListen: the socket of an endpoint could not be opened.
	ErrListen = errors.New("pluginingress: cannot open listener")
	// ErrClosed: the Host is closed.
	ErrClosed = errors.New("pluginingress: host closed")
	// ErrHandlerPanic: the Handler panicked; the connection or datagram is
	// dropped and the listener keeps serving.
	ErrHandlerPanic = errors.New("pluginingress: handler panicked")
)

// Protocol is the transport of an endpoint.
type Protocol string

// The two protocols a listener serves.
const (
	TCP Protocol = "tcp"
	UDP Protocol = "udp"
)

// Endpoint is one approved address, port and protocol. Port 0 binds an
// ephemeral port (Host.Bound reports it); an approved list names real ports.
type Endpoint struct {
	Addr     netip.AddrPort
	Protocol Protocol
}

func (e Endpoint) String() string {
	return string(e.Protocol) + "/" + e.Addr.String()
}

// normalise unmaps an IPv4-mapped IPv6 address, so that one socket has one key.
func (e Endpoint) normalise() Endpoint {
	e.Addr = netip.AddrPortFrom(e.Addr.Addr().Unmap(), e.Addr.Port())
	return e
}

func (e Endpoint) validate() error {
	if e.Protocol != TCP && e.Protocol != UDP {
		return fmt.Errorf("%w: %s: protocol %q is neither tcp nor udp", ErrInvalidEndpoint, e, string(e.Protocol))
	}
	if !e.Addr.Addr().IsValid() {
		return fmt.Errorf("%w: %s: no address", ErrInvalidEndpoint, e)
	}
	return nil
}

// network is the Go network name of the endpoint's socket, pinned to the
// address family so that an IPv4 endpoint never answers on IPv6.
func (e Endpoint) network() string {
	family := "6"
	if e.Addr.Addr().Is4() {
		family = "4"
	}
	return string(e.Protocol) + family
}

// Handler receives what the listener admits. The listener calls it on a
// goroutine of its own per connection and per datagram.
//
// HandleConn owns the Conn until it returns; the listener then closes the
// connection. HandleDatagram may reply through the Datagram until it returns.
// Both must return once ctx is done: ctx ends when the endpoint leaves the list
// or the Host closes. An error or a panic is counted and logged, the
// connection is closed or the datagram dropped, and the listener keeps
// serving.
type Handler interface {
	HandleConn(ctx context.Context, c *Conn) error
	HandleDatagram(ctx context.Context, d *Datagram) error
}

// Conn is one admitted TCP connection: its bytes in both directions, the
// client's address and the listener that took it. It does not expose the
// socket.
type Conn struct {
	nc       net.Conn
	client   netip.AddrPort
	listener Endpoint
}

var _ io.ReadWriteCloser = (*Conn)(nil)

// Client is the address of the connection's peer, as the socket reports it.
func (c *Conn) Client() netip.AddrPort { return c.client }

// Listener is the endpoint that accepted the connection.
func (c *Conn) Listener() Endpoint { return c.listener }

// Read reads bytes the client sent.
func (c *Conn) Read(p []byte) (int, error) { return c.nc.Read(p) }

// Write sends bytes to the client.
func (c *Conn) Write(p []byte) (int, error) { return c.nc.Write(p) }

// SetDeadline sets the read and write deadline of the connection.
func (c *Conn) SetDeadline(t time.Time) error { return c.nc.SetDeadline(t) }

// CloseWrite ends the stream towards the client and leaves the other
// direction open.
func (c *Conn) CloseWrite() error {
	if cw, ok := c.nc.(interface{ CloseWrite() error }); ok {
		return cw.CloseWrite()
	}
	return c.nc.Close()
}

// Close closes the connection. The listener also closes it when the handler
// returns, when the endpoint leaves the list and when the Host closes.
func (c *Conn) Close() error { return c.nc.Close() }

// Datagram is one admitted UDP datagram with the client's address and the
// listener that took it. A reply goes to that client only.
type Datagram struct {
	pc       *net.UDPConn
	client   netip.AddrPort
	listener Endpoint
	payload  []byte
}

// Client is the address the datagram came from.
func (d *Datagram) Client() netip.AddrPort { return d.client }

// Listener is the endpoint that received the datagram.
func (d *Datagram) Listener() Endpoint { return d.listener }

// Payload is the datagram's bytes. The Handler may keep them.
func (d *Datagram) Payload() []byte { return d.payload }

// Reply sends one datagram to the client this datagram came from, from the
// listener's socket. A reply can name no other address.
func (d *Datagram) Reply(p []byte) error {
	if _, err := d.pc.WriteToUDPAddrPort(p, d.client); err != nil {
		return fmt.Errorf("pluginingress: reply on %s to %s: %w", d.listener, d.client, err)
	}
	return nil
}

// Defaults of Config. A zero field takes its default; no field means
// "unlimited".
const (
	DefaultConnRate             = 20.0
	DefaultConnBurst            = 40
	DefaultDatagramRate         = 200.0
	DefaultDatagramBurst        = 400
	DefaultMaxClients           = 65536
	DefaultMaxConns             = 4096
	DefaultMaxInflightDatagrams = 1024
	DefaultMaxDatagramSize      = 65507
)

// Config bounds a Host. The rate limit is per client address and per
// endpoint: an IPv4 client is keyed by its address, an IPv6 client by its /64
// prefix (IPv6PrefixBits), since one IPv6 host is given a /64.
type Config struct {
	// ConnRate and ConnBurst bound the new TCP connections a client may
	// open per second, as a token bucket.
	ConnRate  float64
	ConnBurst int
	// DatagramRate and DatagramBurst bound the datagrams a client may send
	// per second.
	DatagramRate  float64
	DatagramBurst int
	// MaxClients bounds the clients an endpoint keeps a bucket for. Once it
	// is full and no bucket is idle, every further client shares one
	// overflow bucket of the same rate, so memory stays bounded and no
	// client goes unlimited.
	MaxClients int
	// MaxConns bounds the open connections of the Host; a connection over
	// it is closed before any byte is read.
	MaxConns int
	// MaxInflightDatagrams bounds the datagrams of one endpoint the Handler
	// holds at once; a datagram over it is dropped and counted.
	MaxInflightDatagrams int
	// MaxDatagramSize is the largest datagram delivered; a larger one is
	// dropped and counted.
	MaxDatagramSize int
	// Logger receives handler failures. Nil logs to slog.Default().
	Logger *slog.Logger
}

// IPv6PrefixBits is the prefix an IPv6 client is rate-limited by.
const IPv6PrefixBits = 64

func (c Config) withDefaults() (Config, error) {
	if c.ConnRate < 0 || c.ConnBurst < 0 || c.DatagramRate < 0 || c.DatagramBurst < 0 ||
		c.MaxClients < 0 || c.MaxConns < 0 || c.MaxInflightDatagrams < 0 || c.MaxDatagramSize < 0 {
		return c, fmt.Errorf("%w: a limit is negative", ErrInvalidConfig)
	}
	if c.MaxDatagramSize > DefaultMaxDatagramSize {
		return c, fmt.Errorf("%w: MaxDatagramSize %d is over %d", ErrInvalidConfig, c.MaxDatagramSize, DefaultMaxDatagramSize)
	}
	def := func(v *int, d int) {
		if *v == 0 {
			*v = d
		}
	}
	if c.ConnRate == 0 {
		c.ConnRate = DefaultConnRate
	}
	if c.DatagramRate == 0 {
		c.DatagramRate = DefaultDatagramRate
	}
	def(&c.ConnBurst, DefaultConnBurst)
	def(&c.DatagramBurst, DefaultDatagramBurst)
	def(&c.MaxClients, DefaultMaxClients)
	def(&c.MaxConns, DefaultMaxConns)
	def(&c.MaxInflightDatagrams, DefaultMaxInflightDatagrams)
	def(&c.MaxDatagramSize, DefaultMaxDatagramSize)
	if c.Logger == nil {
		c.Logger = slog.Default()
	}
	return c, nil
}

// Stats counts what the Host admitted and refused since New.
type Stats struct {
	ConnsAccepted            uint64 // connections handed to the Handler
	ConnsRefusedRate         uint64 // connections closed: client over its rate
	ConnsRefusedCapacity     uint64 // connections closed: MaxConns reached
	ConnsRefusedPeer         uint64 // connections closed: no client address
	DatagramsDelivered       uint64 // datagrams handed to the Handler
	DatagramsDroppedRate     uint64 // datagrams dropped: client over its rate
	DatagramsDroppedCapacity uint64 // datagrams dropped: MaxInflightDatagrams reached
	DatagramsDroppedSize     uint64 // datagrams dropped: over MaxDatagramSize
	HandlerFailures          uint64 // handler calls that returned an error or panicked
}
