package reverseproxy

import (
	"context"
	"crypto/tls"
	"fmt"
	"io"
	"net"
	"sync"
)

// entryListener makes each connection it accepts an entryConn.
type entryListener struct {
	net.Listener
	id string
}

// Accept implements net.Listener.
func (l *entryListener) Accept() (net.Conn, error) {
	conn, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	return newEntryConn(conn, l.id), nil
}

// entryConn is a connection of a listener that names no tenant. It reads from
// the raw connection and keeps what it read until take decides whose it is.
// What it keeps is a client hello, or two, whose size crypto/tls bounds.
// What the engine writes before that is not counted for any tenant.
type entryConn struct {
	net.Conn   // the raw connection
	listenerID string

	mu      sync.Mutex // guards the fields below; not held while reading, writing or closing
	taken   bool
	kept    []byte
	tenant  string
	counted net.Conn // the meter's connection over the raw one, or nil
	closed  bool
}

func newEntryConn(raw net.Conn, listenerID string) *entryConn {
	return &entryConn{Conn: raw, listenerID: listenerID}
}

// current returns the connection that carries the traffic now.
func (c *entryConn) current() net.Conn {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.counted != nil {
		return c.counted
	}
	return c.Conn
}

// Read implements net.Conn.
func (c *entryConn) Read(p []byte) (int, error) {
	n, err := c.current().Read(p)
	c.mu.Lock()
	if !c.taken {
		c.kept = append(c.kept, p[:n]...)
	}
	c.mu.Unlock()
	return n, err
}

// Write implements net.Conn.
func (c *entryConn) Write(p []byte) (int, error) { return c.current().Write(p) }

// Close implements net.Conn. Only the first call closes the connection.
func (c *entryConn) Close() error {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return net.ErrClosed
	}
	c.closed, c.taken, c.kept = true, true, nil
	conn := c.Conn
	if c.counted != nil {
		conn = c.counted
	}
	c.mu.Unlock()
	return conn.Close()
}

// take gives the connection to tenant for the rest of its life, or to none when
// tenant is empty. It is called once, by the goroutine that reads. What was
// kept goes through the meter's connection, so the client hello is counted.
// After an error the connection is good for a TLS alert and Close only.
func (c *entryConn) take(meter Meter, tenant string) error {
	c.mu.Lock()
	kept, closed := c.kept, c.closed
	c.kept, c.taken = nil, true
	c.mu.Unlock()
	if tenant == "" {
		return nil
	}
	if closed {
		return net.ErrClosed
	}
	counted, err := meter.Conn(&replayConn{Conn: c.Conn, kept: kept}, tenant, c.listenerID)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrMeterRefusedConn, err)
	}
	if counted == nil {
		return ErrMeterNoConn
	}
	c.mu.Lock()
	closed = c.closed
	if !closed {
		c.counted, c.tenant = counted, tenant
	}
	c.mu.Unlock()
	if closed {
		// Close saw the raw connection only.
		_ = counted.Close()
		return net.ErrClosed
	}
	// TLS has these bytes already.
	if _, err := io.CopyN(io.Discard, counted, int64(len(kept))); err != nil {
		return fmt.Errorf("%w: %w", ErrMeterRefusedConn, err)
	}
	return nil
}

// owner returns the tenant the connection was given to, or "".
func (c *entryConn) owner() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.tenant
}

// replayConn returns kept to its reader before it reads the connection.
type replayConn struct {
	net.Conn
	kept []byte
}

// Read implements net.Conn.
func (c *replayConn) Read(p []byte) (int, error) {
	if len(c.kept) == 0 {
		return c.Conn.Read(p)
	}
	n := copy(p, c.kept)
	c.kept = c.kept[n:]
	if len(c.kept) == 0 {
		c.kept = nil
	}
	return n, nil
}

// connOwnerKey is the context key of a connection's connOwner.
type connOwnerKey struct{}

// connOwner says whose a connection is.
type connOwner struct {
	listenerTenant string     // the tenant of its listener, or ""
	entry          *entryConn // nil on a listener that names a tenant
}

// withConnOwner returns an http.Server.ConnContext for a listener of
// listenerTenant. It runs before the handshake, so it stores the connection and
// not yet its tenant.
func withConnOwner(listenerTenant string) func(context.Context, net.Conn) context.Context {
	return func(ctx context.Context, conn net.Conn) context.Context {
		owner := connOwner{listenerTenant: listenerTenant}
		if c, ok := conn.(*tls.Conn); ok {
			conn = c.NetConn()
		}
		if c, ok := conn.(*entryConn); ok {
			owner.entry = c
		}
		return context.WithValue(ctx, connOwnerKey{}, owner)
	}
}

// mayServe reports whether the connection of ctx belongs to tenant, the one of
// a route. The listener of a tenant serves the routes of none as well, and
// counts them for its tenant. A connection that is unknown belongs to none.
func mayServe(ctx context.Context, tenant string) bool {
	owner, _ := ctx.Value(connOwnerKey{}).(connOwner)
	if owner.listenerTenant != "" {
		return tenant == "" || tenant == owner.listenerTenant
	}
	if owner.entry == nil {
		return tenant == ""
	}
	return tenant == owner.entry.owner()
}
