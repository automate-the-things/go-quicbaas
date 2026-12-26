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

// Package tls12peer is an HTTPS server that speaks at most TLS 1.2, for the
// tests that prove a client refuses such a peer.
package tls12peer

import (
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport"
)

// Peer is a running TLS 1.2 server.
type Peer struct {
	// URL is the server's https URL.
	URL string
	// Roots trusts the server's certificate.
	Roots *x509.CertPool

	requests atomic.Int64
}

// Start starts a Peer that is closed when t ends.
func Start(t testing.TB) *Peer {
	t.Helper()
	p := &Peer{Roots: x509.NewCertPool()}
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		p.requests.Add(1)
		w.WriteHeader(http.StatusNoContent)
	}))
	srv.TLS = &tls.Config{MaxVersion: tls.VersionTLS12}
	srv.Config.ErrorLog = log.New(io.Discard, "", 0)
	srv.StartTLS()
	t.Cleanup(srv.Close)
	p.URL = srv.URL
	p.Roots.AddCert(srv.Certificate())
	return p
}

// RequireRefused fails t unless err is a *transport.PeerTLSVersionError that
// names p, and no request reached p.
func (p *Peer) RequireRefused(t testing.TB, err error) {
	t.Helper()
	var refused *transport.PeerTLSVersionError
	if !errors.As(err, &refused) {
		t.Fatalf("error = %v, want a *transport.PeerTLSVersionError", err)
	}
	if want := strings.TrimPrefix(p.URL, "https://"); refused.Peer != want {
		t.Errorf("the refusal names %q, want %q", refused.Peer, want)
	}
	if n := p.requests.Load(); n != 0 {
		t.Errorf("%d requests reached the TLS 1.2 peer, want none", n)
	}
}

// RequireClientRefuses sends a GET to p through client and requires the
// refusal.
func (p *Peer) RequireClientRefuses(t testing.TB, client *http.Client) {
	t.Helper()
	resp, err := client.Get(p.URL)
	if err == nil {
		_ = resp.Body.Close()
	}
	p.RequireRefused(t, err)
}
