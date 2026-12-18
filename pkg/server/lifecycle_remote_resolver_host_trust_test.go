//go:build !integration

// Copyright (c) 2025 Automate The Things, LLC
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
	"net"
	"sync"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
)

// handshakeNode runs a node-link handshake for reg through the pool's
// recording TLS: the node serves a certificate ca issued, and the control
// plane verifies it against roots.
func handshakeNode(t *testing.T, pool *remoteBackendPool, reg *orchestration.FleetNode, ca *testCA, roots *x509.CertPool) {
	t.Helper()
	const name = "node.link.test"
	client := pool.recordingLinkTLS(&tls.Config{MinVersion: tls.VersionTLS13, RootCAs: roots, ServerName: name}, reg)
	server := &tls.Config{MinVersion: tls.VersionTLS13, Certificates: []tls.Certificate{ca.issue(t, name, x509.ExtKeyUsageServerAuth)}}
	cc, sc := net.Pipe()
	defer cc.Close()
	defer sc.Close()
	done := make(chan error, 1)
	go func() { done <- tls.Server(sc, server).Handshake() }()
	if err := tls.Client(cc, client).Handshake(); err != nil {
		t.Fatalf("node-link handshake for %s: %v", reg.Host, err)
	}
	if err := <-done; err != nil {
		t.Fatalf("node handshake for %s: %v", reg.Host, err)
	}
}

// Two hosts verified under different member CAs: removing one host's CA
// retires that host's pooled backend only; the other keeps its own
// generation and its pooled backend.
func TestRemoteBackendPool_TrustGenerationIsPerHost(t *testing.T) {
	t.Parallel()
	caA, caB := newTestCA(t, "host A member CA"), newTestCA(t, "host B member CA")
	regA := remoteDaemonReg("daemon-host-a", "10.0.0.41:9090", "codex")
	regB := remoteDaemonReg("daemon-host-b", "10.0.0.42:9090", "codex")
	pool := cachePool(regA, regB)

	var mu sync.Mutex
	generation := "trust-1"
	trusted := map[string]bool{string(caA.cert.Raw): true, string(caB.cert.Raw): true}
	pool.trustGeneration = func() string {
		mu.Lock()
		defer mu.Unlock()
		return generation
	}
	pool.trustsCA = func(der []byte) bool {
		mu.Lock()
		defer mu.Unlock()
		return trusted[string(der)]
	}
	roots := x509.NewCertPool()
	roots.AddCert(caA.cert)
	roots.AddCert(caB.cert)

	first := map[string]*orchestration.RemoteACPBackend{}
	for _, tc := range []struct {
		reg *orchestration.FleetNode
		ca  *testCA
	}{{regA, caA}, {regB, caB}} {
		built := remoteBackendOrFail(t, pool, tc.reg, "codex")
		t.Cleanup(func() { _ = built.CloseAll() })
		first[tc.reg.Host] = built
		handshakeNode(t, pool, tc.reg, tc.ca, roots)
	}
	for _, reg := range []*orchestration.FleetNode{regA, regB} {
		if got, _, ok := pool.cachedBackend(reg, "codex"); !ok || got != first[reg.Host] {
			t.Fatalf("recording the verifying CA retired the pooled backend of %s", reg.Host)
		}
	}

	// Host A's CA leaves the trust, which moves the whole generation.
	mu.Lock()
	generation = "trust-2"
	delete(trusted, string(caA.cert.Raw))
	mu.Unlock()

	if got, _, ok := pool.cachedBackend(regB, "codex"); !ok || got != first[regB.Host] {
		t.Fatal("a change of host A's trust retired host B's pooled backend")
	}
	if _, _, ok := pool.cachedBackend(regA, "codex"); ok {
		t.Fatal("host A's pooled backend outlived the CA its chain was verified under")
	}
}
