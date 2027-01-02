package reverseproxy

import (
	"context"
	"crypto"
	"crypto/tls"
	"net/http"
	"strings"
)

// CertificateSource supplies the certificate of a host. The engine asks it once
// for each handshake, and only for a name the current routes serve.
type CertificateSource interface {
	// Certificate returns the certificate for serverName, which is lower case
	// and has no final dot. Its PrivateKey is a crypto.Signer, so the key can
	// stay in a key service. An error refuses the handshake. ctx ends with the
	// handshake and carries no deadline: a source that makes a call bounds it.
	Certificate(ctx context.Context, serverName string) (*tls.Certificate, error)
}

// certificateHolder lets an atomic.Pointer hold a CertificateSource.
type certificateHolder struct {
	source CertificateSource
}

// SetCertificates replaces the certificate source. The next handshake asks the
// new one; an open connection is not touched. It refuses a nil source, and an
// engine that was built without one: its listeners do not choose by name.
func (e *Engine) SetCertificates(source CertificateSource) error {
	if source == nil {
		return ErrCertificateSourceRequired
	}
	if e.deps.Certificates == nil {
		return ErrCertificateSourceNotConfigured
	}
	e.certificates.Store(&certificateHolder{source: source})
	return nil
}

// serverTLS returns the TLS configuration of one listener.
func (e *Engine) serverTLS() *tls.Config {
	c := listenerTLS(e.deps.ServerTLS)
	if e.deps.Certificates != nil {
		c.GetCertificate = e.certificateFor
		// A resumed session needs no signature, so a ticket would keep a host
		// served after its key was disabled.
		c.SessionTicketsDisabled = true
	}
	return c
}

// certificateFor chooses the certificate of a handshake by its server name. A
// name without a route is refused before the source is asked. No other
// certificate takes the place of one that is refused. The connection is then
// given to the tenant of the name's routes, if they have one.
func (e *Engine) certificateFor(hello *tls.ClientHelloInfo) (*tls.Certificate, error) {
	name := strings.TrimSuffix(strings.ToLower(hello.ServerName), ".")
	if name == "" {
		return nil, &CertificateError{Err: ErrServerNameRequired}
	}
	table := e.state.Load().table
	if !table.serves(name) {
		return nil, &CertificateError{ServerName: name, Err: ErrServerNameNotServed}
	}
	cert, err := e.certificates.Load().source.Certificate(hello.Context(), name)
	if err != nil {
		return nil, &CertificateError{ServerName: name, Err: err}
	}
	if cert == nil || len(cert.Certificate) == 0 {
		return nil, &CertificateError{ServerName: name, Err: ErrNoCertificate}
	}
	if _, ok := cert.PrivateKey.(crypto.Signer); !ok {
		return nil, &CertificateError{ServerName: name, Err: ErrCertificateNoSigner}
	}
	// A connection of a listener that names a tenant is no entryConn: the
	// listener counts it already.
	if conn, ok := hello.Conn.(*entryConn); ok {
		if err := conn.take(e.deps.Meter, table.tenantOf(name)); err != nil {
			return nil, &CertificateError{ServerName: name, Err: err}
		}
	}
	return cert, nil
}

// misdirected reports whether r is for another host than the one its handshake
// named, or for none. Such a request would be answered under the certificate of
// a host it does not name. Without a certificate source no host has one of its
// own, and no request is misdirected.
func (e *Engine) misdirected(r *http.Request) bool {
	if e.deps.Certificates == nil || r.TLS == nil {
		return false
	}
	host := normalizeHost(r.Host)
	return host == "" || host != normalizeHost(r.TLS.ServerName)
}

// serves reports whether a route serves host, which is lower case and has no
// final dot. A route without a host serves every one.
func (t *routeTable) serves(host string) bool {
	return t.wildcard != nil || t.hosts[host] != nil
}

// tenantOf returns the tenant the routes of host name, or "". host is in the
// form serves takes.
func (t *routeTable) tenantOf(host string) string {
	if hr := t.hosts[host]; hr != nil {
		return hr.tenant
	}
	return ""
}
