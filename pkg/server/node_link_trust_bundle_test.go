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
	"bytes"
	"encoding/pem"
	"testing"
	"time"

	"github.com/jeremyhahn/go-quicbaas/pkg/config"
)

// nodeLinkTrustTestServer is a cluster-mode server whose member bundle cache
// is already loaded with members, so no refresh reads a store.
func nodeLinkTrustTestServer(t *testing.T, mode string, members ...[]byte) (*Server, *fakeTrustedCA) {
	t.Helper()
	ca := newFakeTrustedCA(t)
	cfg := &config.Config{}
	cfg.Server.Mode = mode
	s := &Server{xkmsCA: ca, config: cfg}
	s.clusterClientCAs.loaded = true
	s.clusterClientCAs.checked = time.Now()
	s.clusterClientCAs.bundles = members
	return s, ca
}

// certCount counts the CERTIFICATE blocks in bundle equal to want's block.
func certCount(t *testing.T, bundle, want []byte) int {
	t.Helper()
	wb, _ := pem.Decode(want)
	if wb == nil {
		t.Fatalf("want is not PEM")
	}
	n := 0
	rest := bundle
	for {
		var b *pem.Block
		b, rest = pem.Decode(rest)
		if b == nil {
			return n
		}
		if bytes.Equal(b.Bytes, wb.Bytes) {
			n++
		}
	}
}

// In cluster mode the bundle holds the platform CA and a second member's CA.
func TestNodeLinkTrustBundle_HoldsEveryMember(t *testing.T) {
	second := newFakeTrustedCA(t).bundlePEM
	s, ca := nodeLinkTrustTestServer(t, config.ServerModeCluster, second)

	got := s.NodeLinkTrustBundle()
	if n := certCount(t, got, ca.bundlePEM); n != 1 {
		t.Fatalf("platform CA appears %d times, want 1", n)
	}
	if n := certCount(t, got, second); n != 1 {
		t.Fatalf("second member's CA appears %d times, want 1", n)
	}
}

// This member's own published bundle is also in the member cache: it
// appears once.
func TestNodeLinkTrustBundle_DuplicatesOnce(t *testing.T) {
	second := newFakeTrustedCA(t).bundlePEM
	s, ca := nodeLinkTrustTestServer(t, config.ServerModeCluster)
	s.clusterClientCAs.bundles = [][]byte{ca.bundlePEM, second, second}

	got := s.NodeLinkTrustBundle()
	if n := certCount(t, got, ca.bundlePEM); n != 1 {
		t.Fatalf("platform CA appears %d times, want 1", n)
	}
	if n := certCount(t, got, second); n != 1 {
		t.Fatalf("second member's CA appears %d times, want 1", n)
	}
}

// Outside cluster mode the bundle is the platform CA only.
func TestNodeLinkTrustBundle_StandaloneIsPlatformCA(t *testing.T) {
	stale := newFakeTrustedCA(t).bundlePEM
	s, ca := nodeLinkTrustTestServer(t, config.ServerModeStandalone, stale)

	got := s.NodeLinkTrustBundle()
	if n := certCount(t, got, ca.bundlePEM); n != 1 {
		t.Fatalf("platform CA appears %d times, want 1", n)
	}
	if n := certCount(t, got, stale); n != 0 {
		t.Fatalf("a member bundle appears %d times outside cluster mode, want 0", n)
	}
}

// Without a platform CA there is no bundle.
func TestNodeLinkTrustBundle_NoCA(t *testing.T) {
	if got := (&Server{}).NodeLinkTrustBundle(); got != nil {
		t.Fatalf("NodeLinkTrustBundle without a CA = %q, want nil", got)
	}
}
