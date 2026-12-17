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

package server

import (
	"crypto/tls"
	"crypto/x509"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/config"
)

func TestNodeLinkClientTLS_NotComposedIsNil(t *testing.T) {
	s := &Server{config: &config.Config{}}
	if got := s.nodeLinkClientTLS(); got != nil {
		t.Fatalf("nodeLinkClientTLS before the CA-backed configuration = %+v, want nil", got)
	}
}

func TestNodeLinkClientTLS_PresentsTheServerCertificate(t *testing.T) {
	cert := tls.Certificate{Certificate: [][]byte{{0x01}}}
	s := newClientCATestServer(t, true)
	s.tlsConfig = &tls.Config{
		MinVersion:   tls.VersionTLS13,
		Certificates: []tls.Certificate{cert},
		ClientCAs:    x509.NewCertPool(),
	}
	got := s.nodeLinkClientTLS()
	if got == nil {
		t.Fatal("nodeLinkClientTLS = nil, want the node link's TLS")
	}
	if got.MinVersion != tls.VersionTLS13 {
		t.Errorf("MinVersion = %x, want TLS 1.3", got.MinVersion)
	}
	if len(got.Certificates) != 1 || &got.Certificates[0].Certificate[0][0] != &cert.Certificate[0][0] {
		t.Errorf("Certificates = %v, want the server's certificate", got.Certificates)
	}
	if got.RootCAs == nil {
		t.Error("RootCAs is nil, want the platform CA")
	}
}

func TestNodeLinkClientTLS_NoPlatformCAIsNil(t *testing.T) {
	s := &Server{config: &config.Config{}, tlsConfig: &tls.Config{
		MinVersion:   tls.VersionTLS13,
		Certificates: []tls.Certificate{{Certificate: [][]byte{{0x01}}}},
		ClientCAs:    x509.NewCertPool(),
	}}
	if got := s.nodeLinkClientTLS(); got != nil {
		t.Fatalf("nodeLinkClientTLS without the platform CA = %+v, want nil", got)
	}
}

func TestNodeLinkClientTLS_GetCertificateIsPresentedAsTheClientCertificate(t *testing.T) {
	cert := &tls.Certificate{Certificate: [][]byte{{0x02}}}
	s := newClientCATestServer(t, true)
	s.tlsConfig = &tls.Config{
		MinVersion:     tls.VersionTLS13,
		GetCertificate: func(*tls.ClientHelloInfo) (*tls.Certificate, error) { return cert, nil },
		ClientCAs:      x509.NewCertPool(),
	}
	got := s.nodeLinkClientTLS()
	if got == nil || got.GetClientCertificate == nil {
		t.Fatal("nodeLinkClientTLS presents no client certificate for a GetCertificate-backed server")
	}
	presented, err := got.GetClientCertificate(&tls.CertificateRequestInfo{})
	if err != nil {
		t.Fatalf("GetClientCertificate: %v", err)
	}
	if presented != cert {
		t.Error("the presented client certificate is not the server's certificate")
	}
}

// constructionNodeLinkTLS is the node link's client TLS for tests that only
// construct a remote backend and never complete a handshake: it carries a
// control-plane certificate and a root pool, which is what construction checks.
func constructionNodeLinkTLS() *tls.Config {
	return &tls.Config{
		MinVersion:   tls.VersionTLS13,
		Certificates: []tls.Certificate{{Certificate: [][]byte{{0x01}}}},
		RootCAs:      x509.NewCertPool(),
	}
}
