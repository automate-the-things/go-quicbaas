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
	"crypto/x509"
	"sync"
	"testing"

	"github.com/jeremyhahn/go-qrdb/pkg/clienttrust"

	"github.com/jeremyhahn/go-quicbaas/pkg/config"
)

// TestServer_AdoptCAWritesNoPoolAListenerReads runs what a qrdb listener
// does with the unified TLS config (go-qrdb's trust pool wired onto it,
// checking an issuer against its static ClientCAs, and the handshake
// verifying a client chain against ClientCAs) beside the adoption of the
// xkms CA. Under -race it fails when the adoption writes a pool the
// listener reads.
func TestServer_AdoptCAWritesNoPoolAListenerReads(t *testing.T) {
	s := &Server{logger: buildTestLogger(t)}
	s.qrdbClusterCAOptions()
	cfg := s.unifiedServerTLSConfig()
	pool := clienttrust.New()
	pool.Wire(cfg)

	ca := newClusterCAFake(t)
	leaf := issueClusterCAFakeLeaf(t, ca)
	started := make(chan struct{})
	stop := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		once := sync.OnceFunc(func() { close(started) })
		for {
			_ = pool.IsStaticallyTrusted(ca.cert)
			if roots := cfg.ClientCAs; roots != nil {
				_, _ = leaf.Verify(x509.VerifyOptions{Roots: roots, KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}})
			}
			once()
			select {
			case <-stop:
				return
			default:
			}
		}
	}()
	<-started
	s.bindQRDBClusterCA(ca)
	for range 100 {
		_ = pool.IsStaticallyTrusted(ca.cert)
	}
	close(stop)
	wg.Wait()
}

// newClusterCATrustServer boots a standalone node the way quicbaas does,
// with the xkms CA provider option, on dataDir. With seal set the node is
// seal-enabled and unsealed by its passphrase at boot.
func newClusterCATrustServer(t *testing.T, dataDir string, seal bool) *Server {
	t.Helper()
	cfg := &config.Config{}
	cfg.Storage.Backend = config.StorageBackendPebble
	cfg.Storage.DataDir = dataDir
	var opts []ServerOption
	if seal {
		cfg.Seal.Enabled = true
		cfg.Seal.Strategy = "passphrase"
		opts = append(opts, WithSealPassphrase([]byte("cluster-ca-trust-passphrase")))
	}
	srv, err := NewServer(cfg, opts...)
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	if err := srv.initStandaloneQRDBNode(); err != nil {
		t.Fatalf("initStandaloneQRDBNode: %v", err)
	}
	return srv
}

// stopClusterCATrustServer stops the node, failing the test on an error.
func stopClusterCATrustServer(t *testing.T, srv *Server) {
	t.Helper()
	if err := srv.stopQRDBNode(); err != nil {
		t.Fatalf("stopQRDBNode: %v", err)
	}
}

// clusterCAChainVerdict asks the node's own client-auth trust pool, the one
// its mTLS authenticator enforces, whether a leaf ca issued may
// authenticate as the system tenant.
func clusterCAChainVerdict(t *testing.T, srv *Server, ca *clusterCAFake) error {
	t.Helper()
	verifier, err := srv.getQRDBNode().IssuerVerifier()
	if err != nil {
		t.Fatalf("IssuerVerifier: %v", err)
	}
	leaf := issueClusterCAFakeLeaf(t, ca)
	return verifier.VerifyIssuer(context.Background(), "system", []*x509.Certificate{leaf, ca.cert})
}

// requireClusterCATrusted fails unless the node accepts ca's leaf and
// refuses every foreign CA's leaf.
func requireClusterCATrusted(t *testing.T, srv *Server, ca *clusterCAFake, foreign ...*clusterCAFake) {
	t.Helper()
	if err := clusterCAChainVerdict(t, srv, ca); err != nil {
		t.Fatalf("a leaf of the adopted CA is refused: %v", err)
	}
	for _, f := range foreign {
		if err := clusterCAChainVerdict(t, srv, f); err == nil {
			t.Fatalf("a leaf of foreign CA %q is accepted", f.cert.Subject.CommonName)
		}
	}
}

// requireClusterCARefused fails unless the node refuses ca's leaf.
func requireClusterCARefused(t *testing.T, srv *Server, ca *clusterCAFake) {
	t.Helper()
	if err := clusterCAChainVerdict(t, srv, ca); err == nil {
		t.Fatal("a leaf of a CA not adopted is accepted")
	}
}

func TestServer_AdoptCATrustOnFirstBoot(t *testing.T) {
	srv := newClusterCATrustServer(t, t.TempDir(), false)
	defer stopClusterCATrustServer(t, srv)
	ca, foreign := newClusterCAFake(t), newClusterCAFake(t)

	requireClusterCARefused(t, srv, ca)
	srv.bindQRDBClusterCA(ca)
	requireClusterCATrusted(t, srv, ca, foreign)
}

func TestServer_AdoptCATrustOnSecondBoot(t *testing.T) {
	dataDir := t.TempDir()
	ca, foreign := newClusterCAFake(t), newClusterCAFake(t)

	first := newClusterCATrustServer(t, dataDir, false)
	first.bindQRDBClusterCA(ca)
	requireClusterCATrusted(t, first, ca, foreign)
	stopClusterCATrustServer(t, first)

	second := newClusterCATrustServer(t, dataDir, false)
	defer stopClusterCATrustServer(t, second)
	requireClusterCARefused(t, second, ca)
	second.bindQRDBClusterCA(ca)
	requireClusterCATrusted(t, second, ca, foreign)
}

func TestServer_AdoptCATrustOnSealedBoot(t *testing.T) {
	srv := newClusterCATrustServer(t, t.TempDir(), true)
	defer stopClusterCATrustServer(t, srv)
	ca, foreign := newClusterCAFake(t), newClusterCAFake(t)

	srv.bindQRDBClusterCA(ca)
	requireClusterCATrusted(t, srv, ca, foreign)
}

func TestServer_AdoptCATrustFollowsARotatedCA(t *testing.T) {
	srv := newClusterCATrustServer(t, t.TempDir(), false)
	defer stopClusterCATrustServer(t, srv)
	former, rotated, foreign := newClusterCAFake(t), newClusterCAFake(t), newClusterCAFake(t)

	srv.bindQRDBClusterCA(former)
	requireClusterCATrusted(t, srv, former, rotated, foreign)
	srv.bindQRDBClusterCA(rotated)
	requireClusterCATrusted(t, srv, rotated, former, foreign)
}
