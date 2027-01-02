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
	"errors"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// versionServer starts an HTTPS server that speaks up to maxVersion.
func versionServer(t *testing.T, maxVersion uint16) *httptest.Server {
	t.Helper()
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	srv.TLS = &tls.Config{MaxVersion: maxVersion}
	srv.Config.ErrorLog = log.New(io.Discard, "", 0)
	srv.StartTLS()
	t.Cleanup(srv.Close)
	return srv
}

func TestNewTLS13Client_RefusesTLS12PeerByName(t *testing.T) {
	srv := versionServer(t, tls.VersionTLS12)

	resp, err := NewTLS13Client(10 * time.Second).Get(srv.URL)
	if err == nil {
		_ = resp.Body.Close()
		t.Fatal("a TLS 1.2 peer was accepted")
	}
	var refused *PeerTLSVersionError
	if !errors.As(err, &refused) {
		t.Fatalf("error = %v, want a *PeerTLSVersionError", err)
	}
	if want := strings.TrimPrefix(srv.URL, "https://"); refused.Peer != want {
		t.Errorf("Peer = %q, want %q", refused.Peer, want)
	}
	if errors.Unwrap(refused) == nil || !strings.Contains(refused.Error(), refused.Peer) {
		t.Errorf("error %q must name the peer and keep its cause", refused.Error())
	}
}

// The version is not the reason a TLS 1.3 peer with an unknown CA is refused,
// so the version error must not be reported for it.
func TestNewTLS13Client_OtherHandshakeErrorsKeepTheirType(t *testing.T) {
	srv := versionServer(t, tls.VersionTLS13)

	resp, err := NewTLS13Client(10 * time.Second).Get(srv.URL)
	if err == nil {
		_ = resp.Body.Close()
		t.Fatal("a certificate of an unknown CA was accepted")
	}
	var refused *PeerTLSVersionError
	if errors.As(err, &refused) {
		t.Fatalf("an unknown CA was reported as a version refusal: %v", err)
	}
	var verification *tls.CertificateVerificationError
	if !errors.As(err, &verification) {
		t.Fatalf("error = %v, want a certificate verification error", err)
	}
}

func TestTLS13ClientConfig_RaisesTheFloorOnAClone(t *testing.T) {
	for _, floor := range []uint16{0, tls.VersionTLS12, tls.VersionTLS13} {
		caller := &tls.Config{ServerName: "peer", MinVersion: floor}
		got := TLS13ClientConfig(caller)
		if got.MinVersion != tls.VersionTLS13 || got.ServerName != "peer" {
			t.Errorf("floor %#x: got MinVersion %#x, ServerName %q", floor, got.MinVersion, got.ServerName)
		}
		if caller.MinVersion != floor {
			t.Errorf("floor %#x: the caller's configuration was changed to %#x", floor, caller.MinVersion)
		}
	}
	if got := TLS13ClientConfig(nil); got == nil || got.MinVersion != tls.VersionTLS13 {
		t.Errorf("nil configuration: got %+v, want TLS 1.3 only", got)
	}
}

func TestRefuseBelowTLS13_AcceptsTLS13AndClosesIdleConnections(t *testing.T) {
	srv := versionServer(t, tls.VersionTLS13)
	base, ok := srv.Client().Transport.(*http.Transport)
	if !ok {
		t.Fatal("the test server's client has no *http.Transport")
	}
	base.TLSClientConfig = TLS13ClientConfig(base.TLSClientConfig)
	closer := &idleCloseRecorder{RoundTripper: base}
	client := &http.Client{Transport: RefuseBelowTLS13(closer), Timeout: 10 * time.Second}

	resp, err := client.Get(srv.URL)
	if err != nil {
		t.Fatalf("a TLS 1.3 peer was refused: %v", err)
	}
	_ = resp.Body.Close()
	if resp.TLS == nil || resp.TLS.Version != tls.VersionTLS13 {
		t.Errorf("negotiated %+v, want TLS 1.3", resp.TLS)
	}
	client.CloseIdleConnections()
	if !closer.closed {
		t.Error("CloseIdleConnections did not reach the base transport")
	}
}

type idleCloseRecorder struct {
	http.RoundTripper
	closed bool
}

func (c *idleCloseRecorder) CloseIdleConnections() { c.closed = true }
