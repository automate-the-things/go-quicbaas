package pluginingress

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"slices"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

// acceptBackoff spaces retries after an accept or read error that is not the
// socket's close (a full file table, for one).
const acceptBackoff = 20 * time.Millisecond

// Host holds the listeners of the endpoints it is given and hands what they
// admit to one Handler.
type Host struct {
	handler   Handler
	cfg       Config
	now       func() time.Time
	privCheck func(port uint16) error

	// mu guards open and closed. Lock order: Host.mu, then listener.mu.
	mu     sync.Mutex
	open   map[Endpoint]*listener
	closed bool

	activeConns atomic.Int64
	wg          sync.WaitGroup
	stats       counters
}

type counters struct {
	connsAccepted, connsRefusedRate, connsRefusedCapacity, connsRefusedPeer      atomic.Uint64
	dgramsDelivered, dgramsDroppedRate, dgramsDroppedCapacity, dgramsDroppedSize atomic.Uint64
	handlerFailures                                                              atomic.Uint64
}

// New returns a Host that opens nothing until Apply is called.
func New(h Handler, cfg Config) (*Host, error) {
	if h == nil {
		return nil, ErrNoHandler
	}
	cfg, err := cfg.withDefaults()
	if err != nil {
		return nil, err
	}
	return &Host{
		handler:   h,
		cfg:       cfg,
		now:       time.Now,
		privCheck: checkPrivilegedPort,
		open:      make(map[Endpoint]*listener),
	}, nil
}

// Apply makes the open endpoints equal the list: it opens each endpoint of the
// list that is not open and closes each open endpoint the list no longer
// holds, with every connection in flight on it. An empty list closes every
// endpoint.
//
// The list is checked and every new socket opened before anything is closed
// or served: when one endpoint is invalid or cannot be opened, Apply returns
// its error, closes the sockets it opened and leaves the open endpoints as
// they were.
func (h *Host) Apply(list []Endpoint) error {
	want := make(map[Endpoint]struct{}, len(list))
	for _, ep := range list {
		ep = ep.normalise()
		if err := ep.validate(); err != nil {
			return err
		}
		want[ep] = struct{}{}
	}

	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return ErrClosed
	}
	var opened []*listener
	for ep := range want {
		if _, ok := h.open[ep]; ok {
			continue
		}
		l, err := h.openListener(ep)
		if err != nil {
			for _, o := range opened {
				o.close()
			}
			return err
		}
		opened = append(opened, l)
	}
	for ep, l := range h.open {
		if _, ok := want[ep]; !ok {
			l.close()
			delete(h.open, ep)
		}
	}
	for _, l := range opened {
		h.open[l.ep] = l
		l.start()
	}
	return nil
}

// Endpoints lists the open endpoints, ordered by their text.
func (h *Host) Endpoints() []Endpoint {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := make([]Endpoint, 0, len(h.open))
	for ep := range h.open {
		out = append(out, ep)
	}
	slices.SortFunc(out, func(a, b Endpoint) int { return cmp.Compare(a.String(), b.String()) })
	return out
}

// Bound reports the address the socket of an open endpoint is bound to, which
// differs from the endpoint only for port 0.
func (h *Host) Bound(ep Endpoint) (netip.AddrPort, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	l, ok := h.open[ep.normalise()]
	if !ok {
		return netip.AddrPort{}, false
	}
	return l.bound, true
}

// Stats returns the counters.
func (h *Host) Stats() Stats {
	return Stats{
		ConnsAccepted:            h.stats.connsAccepted.Load(),
		ConnsRefusedRate:         h.stats.connsRefusedRate.Load(),
		ConnsRefusedCapacity:     h.stats.connsRefusedCapacity.Load(),
		ConnsRefusedPeer:         h.stats.connsRefusedPeer.Load(),
		DatagramsDelivered:       h.stats.dgramsDelivered.Load(),
		DatagramsDroppedRate:     h.stats.dgramsDroppedRate.Load(),
		DatagramsDroppedCapacity: h.stats.dgramsDroppedCapacity.Load(),
		DatagramsDroppedSize:     h.stats.dgramsDroppedSize.Load(),
		HandlerFailures:          h.stats.handlerFailures.Load(),
	}
}

// Close closes every endpoint and every connection, then waits for every
// handler call to return. Apply after Close returns ErrClosed.
func (h *Host) Close() error {
	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		return nil
	}
	h.closed = true
	for ep, l := range h.open {
		l.close()
		delete(h.open, ep)
	}
	h.mu.Unlock()
	h.wg.Wait()
	return nil
}

// listener is one open endpoint. mu guards conns and closed.
type listener struct {
	host     *Host
	ep       Endpoint
	bound    netip.AddrPort
	lim      *limiter
	ctx      context.Context
	cancel   context.CancelFunc
	tcp      *net.TCPListener
	udp      *net.UDPConn
	inflight chan struct{}

	mu     sync.Mutex
	conns  map[net.Conn]struct{}
	closed bool
}

// openListener binds the endpoint's socket. It serves nothing until start.
func (h *Host) openListener(ep Endpoint) (*listener, error) {
	port := ep.Addr.Port()
	if port != 0 && port < 1024 {
		if err := h.privCheck(port); err != nil {
			return nil, fmt.Errorf("open %s: %w", ep, err)
		}
	}
	l := &listener{host: h, ep: ep, conns: make(map[net.Conn]struct{})}
	switch ep.Protocol {
	case TCP:
		ln, err := net.ListenTCP(ep.network(), net.TCPAddrFromAddrPort(ep.Addr))
		if err != nil {
			return nil, bindError(ep, err)
		}
		addr, ok := ln.Addr().(*net.TCPAddr)
		if !ok {
			_ = ln.Close()
			return nil, fmt.Errorf("%w: open %s: bound address %T is not TCP", ErrListen, ep, ln.Addr())
		}
		l.tcp = ln
		l.bound = addr.AddrPort()
		l.lim = newLimiter(h.cfg.ConnRate, h.cfg.ConnBurst, h.cfg.MaxClients, h.now)
	case UDP:
		pc, err := net.ListenUDP(ep.network(), net.UDPAddrFromAddrPort(ep.Addr))
		if err != nil {
			return nil, bindError(ep, err)
		}
		addr, ok := pc.LocalAddr().(*net.UDPAddr)
		if !ok {
			_ = pc.Close()
			return nil, fmt.Errorf("%w: open %s: bound address %T is not UDP", ErrListen, ep, pc.LocalAddr())
		}
		l.udp = pc
		l.bound = addr.AddrPort()
		l.lim = newLimiter(h.cfg.DatagramRate, h.cfg.DatagramBurst, h.cfg.MaxClients, h.now)
		l.inflight = make(chan struct{}, h.cfg.MaxInflightDatagrams)
	default:
		return nil, fmt.Errorf("%w: %s", ErrInvalidEndpoint, ep)
	}
	l.bound = netip.AddrPortFrom(l.bound.Addr().Unmap(), l.bound.Port())
	l.ctx, l.cancel = context.WithCancel(context.Background())
	return l, nil
}

func bindError(ep Endpoint, err error) error {
	if ep.Addr.Port() != 0 && ep.Addr.Port() < 1024 &&
		(errors.Is(err, syscall.EACCES) || errors.Is(err, syscall.EPERM)) {
		return fmt.Errorf("open %s: %w: %w", ep, ErrPrivilegedPort, err)
	}
	return fmt.Errorf("open %s: %w: %w", ep, ErrListen, err)
}

func (l *listener) start() {
	l.host.wg.Add(1)
	if l.tcp != nil {
		go l.serveTCP()
		return
	}
	go l.serveUDP()
}

// close closes the socket and every connection in flight on it, and ends the
// context of the handler calls. It does not wait for them.
func (l *listener) close() {
	l.mu.Lock()
	if l.closed {
		l.mu.Unlock()
		return
	}
	l.closed = true
	conns := l.conns
	l.conns = nil
	l.mu.Unlock()

	l.cancel()
	if l.tcp != nil {
		_ = l.tcp.Close()
	}
	if l.udp != nil {
		_ = l.udp.Close()
	}
	for nc := range conns {
		_ = nc.Close()
	}
}

func (l *listener) isClosed() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.closed
}

// track records a connection so that close reaches it; it reports false when
// the listener is already closed.
func (l *listener) track(nc net.Conn) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed {
		return false
	}
	l.conns[nc] = struct{}{}
	return true
}

func (l *listener) untrack(nc net.Conn) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.conns, nc)
}

// pause waits acceptBackoff, and reports false when the listener closed
// meanwhile.
func (l *listener) pause() bool {
	t := time.NewTimer(acceptBackoff)
	defer t.Stop()
	select {
	case <-l.ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

func (l *listener) serveTCP() {
	defer l.host.wg.Done()
	for {
		nc, err := l.tcp.AcceptTCP()
		if err != nil {
			if l.isClosed() || errors.Is(err, net.ErrClosed) {
				return
			}
			if !l.pause() {
				return
			}
			continue
		}
		l.admitConn(nc)
	}
}

// admitConn applies the limits to a new connection before any byte of it is
// read, and hands it to the handler or closes it.
func (l *listener) admitConn(nc *net.TCPConn) {
	h := l.host
	peer, ok := nc.RemoteAddr().(*net.TCPAddr)
	if !ok || peer == nil {
		_ = nc.Close()
		h.stats.connsRefusedPeer.Add(1)
		return
	}
	client := peer.AddrPort()
	client = netip.AddrPortFrom(client.Addr().Unmap(), client.Port())
	if !client.Addr().IsValid() {
		_ = nc.Close()
		h.stats.connsRefusedPeer.Add(1)
		return
	}
	if !l.lim.allow(client.Addr()) {
		_ = nc.SetLinger(0)
		_ = nc.Close()
		h.stats.connsRefusedRate.Add(1)
		return
	}
	if h.activeConns.Add(1) > int64(h.cfg.MaxConns) {
		h.activeConns.Add(-1)
		_ = nc.SetLinger(0)
		_ = nc.Close()
		h.stats.connsRefusedCapacity.Add(1)
		return
	}
	if !l.track(nc) {
		h.activeConns.Add(-1)
		_ = nc.Close()
		return
	}
	h.wg.Add(1)
	go l.serveConn(&Conn{nc: nc, client: client, listener: l.ep})
}

func (l *listener) serveConn(c *Conn) {
	h := l.host
	defer h.wg.Done()
	defer h.activeConns.Add(-1)
	defer l.untrack(c.nc)
	defer func() { _ = c.nc.Close() }()
	h.stats.connsAccepted.Add(1)
	if err := h.callConn(l.ctx, c); err != nil {
		h.stats.handlerFailures.Add(1)
		h.cfg.Logger.Warn("pluginingress: connection handler failed",
			"listener", l.ep.String(), "client", c.client.String(), "error", err)
	}
}

func (h *Host) callConn(ctx context.Context, c *Conn) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("%w: connection from %s on %s: %v", ErrHandlerPanic, c.client, c.listener, r)
		}
	}()
	return h.handler.HandleConn(ctx, c)
}

func (l *listener) serveUDP() {
	h := l.host
	defer h.wg.Done()
	// One byte over the bound, so that a datagram over it is seen and dropped
	// rather than delivered cut short.
	buf := make([]byte, h.cfg.MaxDatagramSize+1)
	for {
		n, from, err := l.udp.ReadFromUDPAddrPort(buf)
		if err != nil {
			if l.isClosed() || errors.Is(err, net.ErrClosed) {
				return
			}
			if !l.pause() {
				return
			}
			continue
		}
		client := netip.AddrPortFrom(from.Addr().Unmap(), from.Port())
		if !l.lim.allow(client.Addr()) {
			h.stats.dgramsDroppedRate.Add(1)
			continue
		}
		if n > h.cfg.MaxDatagramSize {
			h.stats.dgramsDroppedSize.Add(1)
			continue
		}
		select {
		case l.inflight <- struct{}{}:
		default:
			h.stats.dgramsDroppedCapacity.Add(1)
			continue
		}
		d := &Datagram{pc: l.udp, client: client, listener: l.ep, payload: bytes.Clone(buf[:n])}
		h.wg.Add(1)
		go l.serveDatagram(d)
	}
}

func (l *listener) serveDatagram(d *Datagram) {
	h := l.host
	defer h.wg.Done()
	defer func() { <-l.inflight }()
	h.stats.dgramsDelivered.Add(1)
	if err := h.callDatagram(l.ctx, d); err != nil {
		h.stats.handlerFailures.Add(1)
		h.cfg.Logger.Warn("pluginingress: datagram handler failed",
			"listener", l.ep.String(), "client", d.client.String(), "error", err)
	}
}

func (h *Host) callDatagram(ctx context.Context, d *Datagram) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("%w: datagram from %s on %s: %v", ErrHandlerPanic, d.client, d.listener, r)
		}
	}()
	return h.handler.HandleDatagram(ctx, d)
}
