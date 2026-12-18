//go:build !integration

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
	"context"
	"encoding/pem"
	"strings"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/config"
)

// nodeLinkTrustTestServer is a cluster-mode server whose member bundle cache
// is already loaded with members, so no refresh reads a store.
func nodeLinkTrustTestServer(t *testing.T, mode string, members ...[]byte) (*Server, *fakeTrustedCA) {
	t.Helper()
	ca := newFakeTrustedCA(t)
	cfg := &config.Config{}
	cfg.Server.Mode = mode
	cfg.Raft.NodeID = 1
	s := &Server{xkmsCA: ca, config: cfg}
	src := &fakeClusterClientCASource{
		entries: map[string][]byte{clusterClientCAKey(1): ca.bundlePEM},
		ids:     map[uint64]bool{1: true},
		leader:  1,
	}
	for i, b := range members {
		id := uint64(i + 2)
		src.entries[clusterClientCAKey(id)] = b
		src.ids[id] = true
	}
	s.clusterClientCAs.source = src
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

	got := mustNodeLinkTrustBundle(t, s)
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
	s, ca := nodeLinkTrustTestServer(t, config.ServerModeCluster, second, second)

	got := mustNodeLinkTrustBundle(t, s)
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

	got := mustNodeLinkTrustBundle(t, s)
	if n := certCount(t, got, ca.bundlePEM); n != 1 {
		t.Fatalf("platform CA appears %d times, want 1", n)
	}
	if n := certCount(t, got, stale); n != 0 {
		t.Fatalf("a member bundle appears %d times outside cluster mode, want 0", n)
	}
}

// Without a platform CA there is no bundle.
func TestNodeLinkTrustBundle_NoCA(t *testing.T) {
	if got, err := (&Server{}).NodeLinkTrustBundle(context.Background()); err == nil || got != nil {
		t.Fatalf("NodeLinkTrustBundle without a CA = (%q, %v), want no bundle and an error", got, err)
	}
}

// mustNodeLinkTrustBundle reads the bundle and fails the test on an error.
func mustNodeLinkTrustBundle(t *testing.T, s *Server) []byte {
	t.Helper()
	got, err := s.NodeLinkTrustBundle(context.Background())
	if err != nil {
		t.Fatalf("NodeLinkTrustBundle: %v", err)
	}
	return got
}

// A member whose CA is not published makes the set incomplete: the error
// names it and no bundle is returned.
func TestNodeLinkTrustBundle_MissingMemberIsNamed(t *testing.T) {
	second := newFakeTrustedCA(t).bundlePEM
	s, _ := nodeLinkTrustTestServer(t, config.ServerModeCluster, second)
	src := s.clusterClientCAs.source.(*fakeClusterClientCASource)
	src.ids[3] = true

	got, err := s.NodeLinkTrustBundle(context.Background())
	if err == nil || !strings.Contains(err.Error(), "node-3") {
		t.Fatalf("NodeLinkTrustBundle = %v, want an error naming node-3", err)
	}
	if strings.Contains(err.Error(), "node-2") || got != nil {
		t.Fatalf("NodeLinkTrustBundle = (%q, %v), want no bundle and only node-3 named", got, err)
	}
}

// This node's own CA need not be published: the platform CA stands for it.
func TestNodeLinkTrustBundle_OwnBundleNotRequired(t *testing.T) {
	second := newFakeTrustedCA(t).bundlePEM
	s, ca := nodeLinkTrustTestServer(t, config.ServerModeCluster, second)
	delete(s.clusterClientCAs.source.(*fakeClusterClientCASource).entries, clusterClientCAKey(1))

	got := mustNodeLinkTrustBundle(t, s)
	if certCount(t, got, ca.bundlePEM) != 1 || certCount(t, got, second) != 1 {
		t.Fatalf("bundle does not hold the platform CA and the second member's CA once each")
	}
}
