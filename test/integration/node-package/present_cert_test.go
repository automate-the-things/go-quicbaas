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

//go:build integration

package nodepackage

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/quic-go/quic-go"
	"github.com/quic-go/quic-go/http3"
)

// alertUnknownCA is the TLS alert unknown_ca (RFC 8446, section 6.2): what a
// node answers a client certificate that none of its CAs issued.
const alertUnknownCA = tls.AlertError(48)

// quicCryptoError is the first QUIC error code of a TLS alert (RFC 9001,
// section 4.8): the code of an alert is this plus the alert.
const quicCryptoError = 0x100

// presentTimeout bounds one call of present.
const presentTimeout = 20 * time.Second

// http2Preface opens an HTTP/2 connection (RFC 9113, section 3.4): the client
// preface and an empty SETTINGS frame, which a server answers with its own.
const http2Preface = "PRI * HTTP/2.0\r\n\r\nSM\r\n\r\n" + "\x00\x00\x00\x04\x00\x00\x00\x00\x00"

// presentingConfig is a client TLS configuration that presents cert whatever
// issuers the server names. A certificate in tls.Config.Certificates is left
// out when the server does not name its issuer, and the caller is then an
// anonymous one. presented counts the server's requests for a certificate.
func presentingConfig(roots *x509.CertPool, cert *tls.Certificate, presented *atomic.Int32) *tls.Config {
	return &tls.Config{
		MinVersion: tls.VersionTLS12,
		RootCAs:    roots,
		GetClientCertificate: func(*tls.CertificateRequestInfo) (*tls.Certificate, error) {
			presented.Add(1)
			return cert, nil
		},
	}
}

// present connects to address over transport with cfg and returns nil when the
// server answered over the connection. With TLS 1.3 a server judges the
// client certificate after the client's side of the handshake is done, so
// only an answer shows that the certificate was taken.
func present(transport, address string, cfg *tls.Config) error {
	address = strings.TrimPrefix(address, "https://")
	ctx, cancel := context.WithTimeout(context.Background(), presentTimeout)
	defer cancel()
	if transport == "quic" {
		return presentQUIC(ctx, address, cfg)
	}
	cfg = cfg.Clone()
	cfg.NextProtos = []string{"h2", "http/1.1"}
	network := "tcp"
	if transport == "unix" {
		// A socket path is no name a certificate carries.
		network, cfg.ServerName = "unix", "localhost"
	}
	raw, err := (&tls.Dialer{Config: cfg}).DialContext(ctx, network, address)
	if err != nil {
		return err
	}
	defer func() { _ = raw.Close() }()
	conn, ok := raw.(*tls.Conn)
	if !ok {
		return fmt.Errorf("the dialer returned a %T", raw)
	}
	if err := conn.SetDeadline(time.Now().Add(presentTimeout)); err != nil {
		return err
	}
	hello := "GET /health HTTP/1.1\r\nHost: " + address + "\r\nConnection: close\r\n\r\n"
	if conn.ConnectionState().NegotiatedProtocol == "h2" {
		hello = http2Preface
	}
	// The server may have closed the connection already; its alert is then
	// still there to read, and says more than the failed write.
	_, writeErr := io.WriteString(conn, hello)
	if _, err := conn.Read(make([]byte, 1)); err != nil {
		return errors.Join(err, writeErr)
	}
	return nil
}

func presentQUIC(ctx context.Context, address string, cfg *tls.Config) error {
	tr := &http3.Transport{TLSClientConfig: cfg}
	defer func() { _ = tr.Close() }()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://"+address+"/health", nil)
	if err != nil {
		return err
	}
	resp, err := tr.RoundTrip(req)
	if err != nil {
		return err
	}
	return resp.Body.Close()
}

// refusedByTLS returns nil when err is the server's own refusal of the client
// certificate in the handshake: the alert unknown_ca, sent by the peer.
func refusedByTLS(err error) error {
	var overTCP *net.OpError
	var overQUIC *quic.TransportError
	switch {
	case err == nil:
		return errors.New("the connection was served")
	case errors.As(err, &overQUIC):
		if overQUIC.Remote && overQUIC.ErrorCode == quicCryptoError+quic.TransportErrorCode(alertUnknownCA) {
			return nil
		}
	case errors.As(err, &overTCP):
		// crypto/tls keeps the type of a TCP peer's alert to itself; its text
		// is that of the exported AlertError.
		if overTCP.Op == "remote error" && overTCP.Err.Error() == alertUnknownCA.Error() {
			return nil
		}
	}
	return fmt.Errorf("not the alert unknown_ca of the peer: %w", err)
}

// presentCert presents the certificate at certPath to the node over transport
// and returns what came of it. It fails the test when the node did not ask for
// a certificate, because then none was presented.
func (n *node) presentCert(t *testing.T, transport, certPath, keyPath string) error {
	t.Helper()
	ca, err := os.ReadFile(n.caPath())
	if err != nil {
		t.Fatalf("read the node's CA: %v", err)
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(ca) {
		t.Fatalf("no certificate in %s", n.caPath())
	}
	cert, err := tls.LoadX509KeyPair(certPath, keyPath)
	if err != nil {
		t.Fatalf("load the client certificate: %v", err)
	}
	var presented atomic.Int32
	err = present(transport, n.address(transport), presentingConfig(roots, &cert, &presented))
	if presented.Load() == 0 {
		t.Fatalf("over %s the node asked for no client certificate: %v", transport, err)
	}
	return err
}

// TestPresent_ForeignCertificate: a server that names its CA never sees a
// foreign certificate of tls.Config.Certificates, and serves the caller as an
// anonymous one. The presenting client is refused in the handshake, over TCP
// and over QUIC.
func TestPresent_ForeignCertificate(t *testing.T) {
	certPath, keyPath := writeForeignClientCert(t, t.TempDir())
	cert, err := tls.LoadX509KeyPair(certPath, keyPath)
	if err != nil {
		t.Fatalf("load the foreign certificate: %v", err)
	}

	handler := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	tcp := httptest.NewUnstartedServer(handler)
	tcp.EnableHTTP2 = true
	tcp.TLS = &tls.Config{MinVersion: tls.VersionTLS12, ClientAuth: tls.VerifyClientCertIfGiven}
	roots := x509.NewCertPool()
	tcp.TLS.ClientCAs = roots // the server's own certificate stands for its CA
	tcp.StartTLS()
	t.Cleanup(tcp.Close)
	roots.AddCert(tcp.Certificate())

	udp, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen on UDP: %v", err)
	}
	h3 := &http3.Server{Handler: handler, TLSConfig: http3.ConfigureTLSConfig(&tls.Config{
		MinVersion: tls.VersionTLS13, Certificates: tcp.TLS.Certificates,
		ClientAuth: tls.VerifyClientCertIfGiven, ClientCAs: roots,
	})}
	served := make(chan struct{})
	go func() { defer close(served); _ = h3.Serve(udp) }()
	t.Cleanup(func() { _ = h3.Close(); _ = udp.Close(); <-served })

	for transport, address := range map[string]string{
		"rest": tcp.Listener.Addr().String(),
		"quic": udp.LocalAddr().String(),
	} {
		t.Run(transport, func(t *testing.T) {
			left := &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: roots, Certificates: []tls.Certificate{cert}}
			if err := present(transport, address, left); err != nil {
				t.Errorf("the certificate of tls.Config.Certificates was not left out: %v", err)
			}
			var presented atomic.Int32
			err := present(transport, address, presentingConfig(roots, &cert, &presented))
			if presented.Load() == 0 {
				t.Fatalf("the server asked for no certificate: %v", err)
			}
			if err := refusedByTLS(err); err != nil {
				t.Errorf("the foreign certificate: %v", err)
			}
		})
	}
}
