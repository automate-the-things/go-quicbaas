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

	member := newClientCATestServer(t, true, "")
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

// gatedPublishSource is the replicated store whose writes count, fail while
// failing is set, and block, ignoring their context, while gate is set.
type gatedPublishSource struct {
	*fakeClusterClientCASource
	writes  atomic.Int32
	failing atomic.Bool
	entered chan struct{}
	gate    chan struct{}
}

func (g *gatedPublishSource) publish(ctx context.Context, key string, bundle []byte) error {
	g.writes.Add(1)
	if g.gate != nil {
		g.entered <- struct{}{}
		<-g.gate
	}
	if g.failing.Load() {
		return errors.New("store unavailable")
	}
	return g.fakeClusterClientCASource.publish(ctx, key, bundle)
}

func newPublishTestMember(t *testing.T, store clusterClientCASource) *Server {
	t.Helper()
	member := newClientCATestServer(t, true, "")
	member.config.Server.Mode = config.ServerModeCluster
	member.config.Raft.NodeID = 1
	member.clusterClientCAs.source = store
	member.xkmsCA = xkmsca.New(t, "member CA "+t.Name())
	return member
}

// A background write blocked in the store holds the publication slot; a
// foreground publication (UpdateCA's) waiting behind it returns when its own
// deadline passes, not when the blocked write ends.
func TestPublishClusterClientCA_ForegroundDeadlineWhileBackgroundWriteBlocks(t *testing.T) {
	store := &gatedPublishSource{
		fakeClusterClientCASource: &fakeClusterClientCASource{entries: map[string][]byte{}, ids: map[uint64]bool{1: true}, leader: 1},
		entered:                   make(chan struct{}, 1),
		gate:                      make(chan struct{}),
	}
	member := newPublishTestMember(t, store)
	background := make(chan error, 1)
	go func() { background <- member.publishClusterClientCA(context.Background()) }()
	<-store.entered

	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	start := time.Now()
	err := member.publishClusterClientCA(ctx)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("foreground publication = %v, want its deadline", err)
	}
	if took := time.Since(start); took > 2*time.Second {
		t.Fatalf("foreground publication returned after %s, behind the blocked background write", took)
	}
	close(store.gate)
	if err := <-background; err != nil {
		t.Fatalf("background publication: %v", err)
	}
}

// Repeated requests to republish during a store outage share one retry
// worker per server, and that worker stops once the write succeeds.
func TestRepublishClusterClientCA_CoalescesIntoOneWorker(t *testing.T) {
	store := &gatedPublishSource{
		fakeClusterClientCASource: &fakeClusterClientCASource{entries: map[string][]byte{}, ids: map[uint64]bool{1: true}, leader: 1},
	}
	store.failing.Store(true)
	member := newPublishTestMember(t, store)
	for range 5 {
		member.republishClusterClientCA()
	}
	time.Sleep(150 * time.Millisecond)
	if n := store.writes.Load(); n != 1 {
		t.Fatalf("five republish requests made %d writes before the first backoff, want one worker's one", n)
	}
	store.failing.Store(false)
	deadline := time.Now().Add(10 * time.Second)
	for {
		c := &member.clusterClientCAs
		c.mu.Lock()
		running := c.retrying
		c.mu.Unlock()
		store.fakeClusterClientCASource.mu.Lock()
		written := len(store.fakeClusterClientCASource.entries) > 0
		store.fakeClusterClientCASource.mu.Unlock()
		if !running && written {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the retry worker never wrote the bundle and stopped")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// UpdateCA, and a refresh that changes the members' bundles, announce the
// change of the node-link trust (the pool revalidates its links on it); a
// refresh that reads the same set does not.
func TestNodeLinkTrustChange_AnnouncedOnUpdateCAAndMemberChange(t *testing.T) {
	member := newClientCATestServer(t, true, "")
	member.caWired.Store(true)
	var announced atomic.Int32
	member.onNodeLinkTrustChange(func() { announced.Add(1) })
	if err := member.UpdateCA(xkmsca.New(t, "rotated "+t.Name())); err != nil {
		t.Fatalf("UpdateCA: %v", err)
	}
	if n := announced.Load(); n != 1 {
		t.Fatalf("UpdateCA announced %d trust changes, want 1", n)
	}

	peerBundle, err := xkmsca.New(t, "peer "+t.Name()).CABundle()
	if err != nil {
		t.Fatal(err)
	}
	store := &fakeClusterClientCASource{entries: map[string][]byte{"node-2": peerBundle}, ids: map[uint64]bool{1: true, 2: true}, leader: 1}
	cfg := &config.Config{}
	cfg.Server.Mode = config.ServerModeCluster
	cfg.Raft.NodeID = 1
	peer := &Server{xkmsCA: newFakeTrustedCA(t), config: cfg}
	peer.clusterClientCAs.source = store
	var changes atomic.Int32
	peer.onNodeLinkTrustChange(func() { changes.Add(1) })
	for range 2 {
		if err := peer.refreshClusterClientCAs(context.Background()); err != nil {
			t.Fatalf("refresh: %v", err)
		}
	}
	if n := changes.Load(); n != 1 {
		t.Fatalf("two refreshes of one member set announced %d changes, want 1", n)
	}
	store.mu.Lock()
	delete(store.entries, "node-2")
	store.mu.Unlock()
	if err := peer.refreshClusterClientCAs(context.Background()); err != nil {
		t.Fatalf("refresh: %v", err)
	}
	if n := changes.Load(); n != 2 {
		t.Fatalf("a withdrawn member CA announced %d changes in all, want 2", n)
	}
}
