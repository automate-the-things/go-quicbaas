//go:build !integration && raft && local && quic && rest && mcp && vector && timeseries && rag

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
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jeremyhahn/go-quicbaas/pkg/config"
	"github.com/jeremyhahn/go-quicbaas/pkg/testutil/xkmsca"
)

// flakyPublishSource is the replicated store whose first writes fail.
type flakyPublishSource struct {
	*fakeClusterClientCASource
	failures atomic.Int32
	writes   atomic.Int32
}

func (f *flakyPublishSource) publish(ctx context.Context, key string, bundle []byte) error {
	f.writes.Add(1)
	if f.failures.Add(-1) >= 0 {
		return errors.New("store unavailable")
	}
	return f.fakeClusterClientCASource.publish(ctx, key, bundle)
}

// A member that rotates its CA with UpdateCA republishes its bundle, through
// failed writes, so a deploy from a peer member reads the rotated CA as that
// member's node-link trust and no longer the former one.
func TestUpdateCA_RepublishesForAPeerDeploy(t *testing.T) {
	store := &flakyPublishSource{fakeClusterClientCASource: &fakeClusterClientCASource{
		entries: map[string][]byte{},
		ids:     map[uint64]bool{1: true, 2: true},
		leader:  1,
	}}

	member := newClientCATestServer(t, true)
	member.caWired.Store(true)
	member.config.Server.Mode = config.ServerModeCluster
	member.config.Raft.NodeID = 1
	member.clusterClientCAs.source = store
	former := xkmsca.New(t, "member CA before rotation "+t.Name())
	if err := member.UpdateCA(former); err != nil {
		t.Fatalf("UpdateCA: %v", err)
	}
	formerPEM, err := former.CABundle()
	if err != nil {
		t.Fatal(err)
	}

	peerCfg := &config.Config{}
	peerCfg.Server.Mode = config.ServerModeCluster
	peerCfg.Raft.NodeID = 2
	peer := &Server{xkmsCA: newFakeTrustedCA(t), config: peerCfg}
	peer.clusterClientCAs.source = store

	waitForPeerTrust(t, peer, formerPEM, nil)

	store.failures.Store(2)
	before := store.writes.Load()
	rotated := xkmsca.New(t, "member CA after rotation "+t.Name())
	if err := member.UpdateCA(rotated); err != nil {
		t.Fatalf("UpdateCA: %v", err)
	}
	rotatedPEM, err := rotated.CABundle()
	if err != nil {
		t.Fatal(err)
	}
	waitForPeerTrust(t, peer, rotatedPEM, formerPEM)
	if n := store.writes.Load() - before; n < 3 {
		t.Fatalf("the rotated bundle was written in %d attempts, want the two failures retried", n)
	}
}

// waitForPeerTrust waits until the peer's node-link trust bundle holds want
// and not gone.
func waitForPeerTrust(t *testing.T, peer *Server, want, gone []byte) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		got, err := peer.NodeLinkTrustBundle(context.Background())
		if err == nil && certCount(t, got, want) == 1 && (gone == nil || certCount(t, got, gone) == 0) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("the peer's node-link trust never held the member's current CA alone: (%q, %v)", got, err)
		}
		time.Sleep(20 * time.Millisecond)
	}
}
