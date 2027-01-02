//go:build !integration && raft && local && quic && rest && mcp && vector && timeseries && rag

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
	"context"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"sync"
	"testing"
	"time"

	xkmssdk "github.com/jeremyhahn/go-xkms/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/config"
	"github.com/jeremyhahn/go-quicbaas/pkg/fleet"
	"github.com/jeremyhahn/go-quicbaas/pkg/testutil/xkmsca"
)

func TestNodeLinkClientTLS_NotComposedIsNil(t *testing.T) {
	s := &Server{config: &config.Config{}}
	if got := s.nodeLinkClientTLS(); got != nil {
		t.Fatalf("nodeLinkClientTLS before the CA-backed configuration = %+v, want nil", got)
	}
}

// serverAuthOnlyListener replaces the server's listener certificate with one
// that may serve TLS only, as an operator-supplied listener certificate may.
func serverAuthOnlyListener(t *testing.T, s *Server) *x509.Certificate {
	t.Helper()
	cert := newTestCA(t, "operator listener CA").issue(t, "control.quicbaas.test", x509.ExtKeyUsageServerAuth)
	leaf, err := x509.ParseCertificate(cert.Certificate[0])
	if err != nil {
		t.Fatalf("parse the listener certificate: %v", err)
	}
	cert.Leaf = leaf
	s.tlsConfig = &tls.Config{
		MinVersion:     tls.VersionTLS13,
		Certificates:   []tls.Certificate{cert},
		GetCertificate: func(*tls.ClientHelloInfo) (*tls.Certificate, error) { return &cert, nil },
		ClientCAs:      x509.NewCertPool(),
	}
	return cert.Leaf
}

// With a listener certificate that may serve TLS only, the node link
// presents the control plane's own client credential: clientAuth, the
// control-plane marker, issued by the platform CA -- never the listener's.
func TestNodeLinkClientTLS_PresentsTheControlPlaneCredential(t *testing.T) {
	s := newClientCATestServer(t, true, "")
	listener := serverAuthOnlyListener(t, s)
	got := s.nodeLinkClientTLS()
	if got == nil {
		t.Fatal("nodeLinkClientTLS = nil, want the node link's TLS")
	}
	if got.MinVersion != tls.VersionTLS13 {
		t.Errorf("MinVersion = %x, want TLS 1.3", got.MinVersion)
	}
	if len(got.Certificates) != 0 {
		t.Errorf("Certificates = %d, want the credential presented through GetClientCertificate only", len(got.Certificates))
	}
	if got.GetClientCertificate == nil {
		t.Fatal("nodeLinkClientTLS presents no client certificate")
	}
	presented, err := got.GetClientCertificate(&tls.CertificateRequestInfo{})
	if err != nil {
		t.Fatalf("GetClientCertificate: %v", err)
	}
	leaf, err := x509.ParseCertificate(presented.Certificate[0])
	if err != nil {
		t.Fatalf("parse the presented certificate: %v", err)
	}
	if leaf.Equal(listener) {
		t.Fatal("the node link presents the listener's certificate")
	}
	if !fleet.IsNodeLinkControlPlaneCertificate(leaf) {
		t.Errorf("the presented certificate (EKU %v) is not the control plane's node-link credential", leaf.ExtKeyUsage)
	}
	if _, err := leaf.Verify(x509.VerifyOptions{
		Roots:     got.RootCAs,
		KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
	}); err != nil {
		t.Errorf("the credential does not verify as a client against the platform CA: %v", err)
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
	if _, err := s.nodeLinkClientCredential(context.Background()); err == nil {
		t.Fatal("nodeLinkClientCredential without the platform CA returned no error")
	}
}

// The credential is issued once and reused until its renewal time, then
// replaced by a fresh one with a new key.
func TestNodeLinkClientCredential_CachedThenRenewed(t *testing.T) {
	s := newClientCATestServer(t, true, "")
	first, err := s.nodeLinkClientCredential(context.Background())
	if err != nil {
		t.Fatalf("nodeLinkClientCredential: %v", err)
	}
	again, err := s.nodeLinkClientCredential(context.Background())
	if err != nil {
		t.Fatalf("nodeLinkClientCredential again: %v", err)
	}
	if again != first {
		t.Error("a second call before the renewal time issued a new credential")
	}
	if !first.Leaf.NotAfter.After(time.Now().Add(20 * 24 * time.Hour)) {
		t.Errorf("credential expires at %v, want about %d days", first.Leaf.NotAfter, nodeLinkCredentialValidityDays)
	}
	s.nodeLinkCredential.mu.Lock()
	s.nodeLinkCredential.renewAt = time.Now().Add(-time.Second)
	s.nodeLinkCredential.mu.Unlock()
	renewed, err := s.nodeLinkClientCredential(context.Background())
	if err != nil {
		t.Fatalf("nodeLinkClientCredential after the renewal time: %v", err)
	}
	if renewed == first || renewed.Leaf.Equal(first.Leaf) {
		t.Fatal("the credential was not renewed after its renewal time")
	}
	if !fleet.IsNodeLinkControlPlaneCertificate(renewed.Leaf) {
		t.Error("the renewed credential is not a node-link credential")
	}
}

// TestNodeLinkClientCredential_ReissuedWhenTheCAChanges checks that a cached
// credential is replaced, before its renewal time, once the platform CA is
// another CA, and that the replacement is issued by the new CA.
func TestNodeLinkClientCredential_ReissuedWhenTheCAChanges(t *testing.T) {
	s := newClientCATestServer(t, true, "")
	first, err := s.nodeLinkClientCredential(context.Background())
	if err != nil {
		t.Fatalf("nodeLinkClientCredential: %v", err)
	}
	s.xkmsCA = xkmsca.New(t, "node link replacement CA "+t.Name())
	newCA, err := s.xkmsCA.CACertificate()
	if err != nil {
		t.Fatalf("CACertificate: %v", err)
	}
	if first.Leaf.CheckSignatureFrom(newCA) == nil {
		t.Fatal("the replacement CA verifies the first credential; the test needs two distinct CAs")
	}
	next, err := s.nodeLinkClientCredential(context.Background())
	if err != nil {
		t.Fatalf("nodeLinkClientCredential after the CA changed: %v", err)
	}
	if next == first || next.Leaf.Equal(first.Leaf) {
		t.Fatal("the cached credential was returned after the platform CA changed")
	}
	if err := next.Leaf.CheckSignatureFrom(newCA); err != nil {
		t.Fatalf("the credential after the CA changed is not issued by the new CA: %v", err)
	}
	if !fleet.IsNodeLinkControlPlaneCertificate(next.Leaf) {
		t.Error("the reissued credential is not a node-link credential")
	}
	again, err := s.nodeLinkClientCredential(context.Background())
	if err != nil {
		t.Fatalf("nodeLinkClientCredential again: %v", err)
	}
	if again != next {
		t.Error("a second call under the same CA issued a new credential")
	}
}

// TestNodeLinkClientCredential_CAChangeRacingIssuance changes the platform
// CA while credentials are being issued. Once the change has returned, no
// credential the previous CA issued is cached, and the next credential is
// the new CA's. Run under -race it also checks that the CA is read and
// changed under one lock.
func TestNodeLinkClientCredential_CAChangeRacingIssuance(t *testing.T) {
	s := newClientCATestServer(t, true, "")
	ctx := context.Background()
	for round := 0; round < 4; round++ {
		next := xkmsca.New(t, fmt.Sprintf("node link racing CA %d %s", round, t.Name()))
		nextCert, err := next.CACertificate()
		if err != nil {
			t.Fatalf("CACertificate: %v", err)
		}
		var wg sync.WaitGroup
		for i := 0; i < 4; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				_, _ = s.nodeLinkClientCredential(ctx)
			}()
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			s.adoptCA(next)
		}()
		wg.Wait()

		s.nodeLinkCredential.mu.Lock()
		cached := s.nodeLinkCredential.cert
		s.nodeLinkCredential.mu.Unlock()
		if cached != nil && cached.Leaf.CheckSignatureFrom(nextCert) != nil {
			t.Fatalf("round %d: a credential of the previous CA is cached after the CA changed", round)
		}
		cred, err := s.nodeLinkClientCredential(ctx)
		if err != nil {
			t.Fatalf("round %d: nodeLinkClientCredential after the change: %v", round, err)
		}
		if err := cred.Leaf.CheckSignatureFrom(nextCert); err != nil {
			t.Fatalf("round %d: the credential after the change is not the new CA's: %v", round, err)
		}
	}
}

// TestClientCASnapshot_ReadersRacingUpdateCA reads the client-CA state through
// every reader while UpdateCA replaces the platform CA. Run under -race it
// checks that each reader reads the state only through clientCASnapshot.
func TestClientCASnapshot_ReadersRacingUpdateCA(t *testing.T) {
	s := newClientCATestServer(t, true, "")
	if s.caAdapter == nil {
		t.Fatal("the test server has no CA adapter")
	}
	// startService marks the adapter wired; this server is not started.
	s.caWired.Store(true)
	cas := make([]xkmssdk.TrustedCA, 4)
	for i := range cas {
		cas[i] = xkmsca.New(t, fmt.Sprintf("client CA snapshot %d %s", i, t.Name()))
	}
	if err := s.UpdateCA(cas[0]); err != nil {
		t.Fatalf("UpdateCA: %v", err)
	}
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range cas {
				_ = s.nodeLinkRootCAs()
				_, _ = s.NodeLinkTrustBundle(context.Background())
				_ = s.nodeLinkTrustGeneration()
				_ = s.clientCASnapshot()
			}
		}()
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		for _, ca := range cas[1:] {
			if err := s.UpdateCA(ca); err != nil {
				t.Errorf("UpdateCA: %v", err)
			}
		}
	}()
	wg.Wait()
	if got := s.clientCASnapshot().ca; got != cas[len(cas)-1] {
		t.Fatal("the snapshot after the last UpdateCA does not hold the last CA")
	}
}
