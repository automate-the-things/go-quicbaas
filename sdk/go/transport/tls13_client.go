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

package transport

import (
	"crypto/tls"
	"net/http"
	"strings"
	"sync"
	"time"
)

// PeerTLSVersionError is returned when a peer does not speak TLS 1.3. The
// connection is refused; nothing retries it on a lower version.
type PeerTLSVersionError struct {
	// Peer is the host, with its port when the URL names one, that was dialed.
	Peer string
	// Cause is the handshake error.
	Cause error
}

// Error implements the error interface.
func (e *PeerTLSVersionError) Error() string {
	return e.Peer + " does not speak TLS 1.3: " + e.Cause.Error()
}

// Unwrap returns the handshake error.
func (e *PeerTLSVersionError) Unwrap() error { return e.Cause }

// TLS13ClientConfig returns a clone of cfg that accepts TLS 1.3 only. A nil
// cfg gives a configuration that verifies the peer against the system roots.
// cfg is never changed.
func TLS13ClientConfig(cfg *tls.Config) *tls.Config {
	if cfg == nil {
		return &tls.Config{MinVersion: tls.VersionTLS13}
	}
	clone := cfg.Clone()
	if clone.MinVersion < tls.VersionTLS13 {
		clone.MinVersion = tls.VersionTLS13
	}
	return clone
}

// tls13Transport is the one connection pool every user of TLS13Transport
// shares, as clients without a transport share http.DefaultTransport.
var tls13Transport = sync.OnceValue(func() http.RoundTripper {
	var base *http.Transport
	if std, ok := http.DefaultTransport.(*http.Transport); ok {
		base = std.Clone()
	} else {
		// The process replaced http.DefaultTransport with a type that has no
		// TLS configuration to set.
		base = &http.Transport{
			Proxy:               http.ProxyFromEnvironment,
			ForceAttemptHTTP2:   true,
			MaxIdleConns:        100,
			IdleConnTimeout:     90 * time.Second,
			TLSHandshakeTimeout: 10 * time.Second,
		}
	}
	base.TLSClientConfig = TLS13ClientConfig(base.TLSClientConfig)
	return RefuseBelowTLS13(base)
})

// TLS13Transport returns the shared round tripper of NewTLS13Client. Use it
// where http.DefaultTransport would be used.
func TLS13Transport() http.RoundTripper { return tls13Transport() }

// NewTLS13Client returns an HTTP client for a peer verified against the
// system roots, with http.DefaultTransport's proxy, pool and dial settings. A
// peer without TLS 1.3 is refused with a *PeerTLSVersionError. A zero timeout
// means none. Use it where http.DefaultClient would be used: net/http's own
// default accepts TLS 1.2.
func NewTLS13Client(timeout time.Duration) *http.Client {
	return &http.Client{Transport: tls13Transport(), Timeout: timeout}
}

// RefuseBelowTLS13 returns a round tripper that sends through base and reports
// a handshake that failed on the protocol version as a *PeerTLSVersionError.
// It sets no version: base's TLS configuration does (TLS13ClientConfig).
func RefuseBelowTLS13(base http.RoundTripper) http.RoundTripper {
	return &tls13RoundTripper{base: base}
}

type tls13RoundTripper struct {
	base http.RoundTripper
}

// RoundTrip implements http.RoundTripper.
func (t *tls13RoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	resp, err := t.base.RoundTrip(req)
	if isTLSVersionRefusal(err) {
		return resp, &PeerTLSVersionError{Peer: req.URL.Host, Cause: err}
	}
	return resp, err
}

// CloseIdleConnections closes base's idle connections, so
// http.Client.CloseIdleConnections still reaches them.
func (t *tls13RoundTripper) CloseIdleConnections() {
	if c, ok := t.base.(interface{ CloseIdleConnections() }); ok {
		c.CloseIdleConnections()
	}
}

// isTLSVersionRefusal reports whether err is a TLS handshake that failed on
// the protocol version. crypto/tls exports no type for it; the two texts are
// the server's alert and the client's own check of the version the server
// selected.
func isTLSVersionRefusal(err error) bool {
	if err == nil {
		return false
	}
	text := err.Error()
	return strings.Contains(text, "tls: protocol version not supported") ||
		strings.Contains(text, "tls: server selected unsupported protocol version")
}
