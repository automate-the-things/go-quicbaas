// Copyright (c) 2025 Jeremy Hahn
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

package qrdbclusterwire

import (
	"context"
	stderrors "errors"
	"sync"
	"testing"
	"time"

	qrdbtransport "github.com/jeremyhahn/go-qrdb/sdk/go/transport"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	sdkerrors "github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/qrdbcluster"
)

// peersStep is one scripted Peers reply.
type peersStep struct {
	resp *qrdbtransport.PeersResponse
	err  error
}

// scriptedBackend replays Peers replies in order and repeats the last one.
// WatchMembership polls it from its own goroutine, so it is locked.
type scriptedBackend struct {
	mu    sync.Mutex
	steps []peersStep
	calls int
}

func (b *scriptedBackend) Peers(context.Context) (*qrdbtransport.PeersResponse, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	i := b.calls
	if i >= len(b.steps) {
		i = len(b.steps) - 1
	}
	b.calls++
	return b.steps[i].resp, b.steps[i].err
}

func (b *scriptedBackend) ShardState(context.Context, uint64) (*qrdbtransport.ShardStateResponse, error) {
	return nil, stderrors.New("not scripted")
}

func (b *scriptedBackend) AddMember(context.Context, uint64, uint64, string, string) error {
	return stderrors.New("not scripted")
}

func (b *scriptedBackend) RemoveMember(context.Context, uint64, uint64) error {
	return stderrors.New("not scripted")
}

// shard builds a Peers reply for shard 7 with the given replicas; leader 0
// means no leader.
func shard(leader uint64, replicas ...uint64) peersStep {
	sp := qrdbtransport.ShardPeers{ShardID: 7, LeaderID: leader}
	for _, id := range replicas {
		sp.Peers = append(sp.Peers, qrdbtransport.PeerInfo{ReplicaID: id, Address: "raft-addr", IsLeader: id == leader})
	}
	return peersStep{resp: &qrdbtransport.PeersResponse{Shards: []qrdbtransport.ShardPeers{sp}}}
}

func replicaIDs(members []qrdbcluster.Member) []uint64 {
	ids := make([]uint64, 0, len(members))
	for _, m := range members {
		ids = append(ids, m.ReplicaID)
	}
	return ids
}

func nextEvent(t *testing.T, ch <-chan qrdbcluster.MembershipEvent) qrdbcluster.MembershipEvent {
	t.Helper()
	select {
	case ev, ok := <-ch:
		require.True(t, ok, "the channel closed before the next event")
		return ev
	case <-time.After(5 * time.Second):
		t.Fatal("no membership event within 5s")
		return qrdbcluster.MembershipEvent{}
	}
}

// WatchMembership emits the current membership, skips an unchanged poll and a
// failed poll, emits each replica or leader change, and closes the channel
// once ctx is done.
func TestWatchMembership_EmitsChangesAndClosesOnCancel(t *testing.T) {
	b := &scriptedBackend{steps: []peersStep{
		shard(1, 1, 2),
		shard(1, 1, 2),
		{err: stderrors.New("poll failed")},
		shard(3, 1, 2, 3),
		shard(3, 1, 3),
	}}
	m := &Membership{B: b, pollInterval: time.Millisecond}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	ch, err := m.WatchMembership(ctx, 7)
	require.NoError(t, err)

	ev := nextEvent(t, ch)
	assert.Equal(t, uint64(7), ev.ShardID)
	assert.Equal(t, uint64(1), ev.LeaderID)
	assert.ElementsMatch(t, []uint64{1, 2}, replicaIDs(ev.Added))
	assert.ElementsMatch(t, []uint64{1, 2}, replicaIDs(ev.Members))

	ev = nextEvent(t, ch)
	assert.ElementsMatch(t, []uint64{3}, replicaIDs(ev.Added), "replica 3 joined")
	assert.Empty(t, ev.Removed)
	assert.True(t, ev.LeaderChanged)
	assert.Equal(t, uint64(3), ev.LeaderID)

	ev = nextEvent(t, ch)
	assert.Empty(t, ev.Added)
	assert.ElementsMatch(t, []uint64{2}, replicaIDs(ev.Removed), "replica 2 left")
	assert.False(t, ev.LeaderChanged)
	assert.ElementsMatch(t, []uint64{1, 3}, replicaIDs(ev.Members))

	cancel()
	deadline := time.After(5 * time.Second)
	for {
		select {
		case _, ok := <-ch:
			if !ok {
				return
			}
			t.Fatal("an event arrived after the last membership change")
		case <-deadline:
			t.Fatal("the channel stayed open after ctx was cancelled")
		}
	}
}

// A failed first read or an unknown shard is returned at once, with no
// channel, never an empty membership.
func TestWatchMembership_FirstReadRefusals(t *testing.T) {
	readErr := stderrors.New("peers refused")
	m := New(&scriptedBackend{steps: []peersStep{{err: readErr}}})
	ch, err := m.WatchMembership(context.Background(), 7)
	assert.ErrorIs(t, err, readErr)
	assert.Nil(t, ch)

	m = New(&scriptedBackend{steps: []peersStep{shard(1, 1)}})
	ch, err = m.WatchMembership(context.Background(), 8)
	var notFound *qrdbcluster.ShardNotFoundError
	require.True(t, stderrors.As(err, &notFound), "err = %v, want ShardNotFoundError", err)
	assert.Equal(t, uint64(8), notFound.ShardID)
	assert.Nil(t, ch)
}

// LeaderEndpoint refuses an unknown protocol, reports a shard without a
// leader, passes a failed read through, and answers LeaderEndpointUnknownError
// for an elected leader, since members over REST and MCP carry no endpoints.
func TestLeaderEndpoint(t *testing.T) {
	ctx := context.Background()

	_, err := New(&scriptedBackend{steps: []peersStep{shard(1, 1)}}).LeaderEndpoint(ctx, 7, qrdbcluster.APIProtocol("bogus"))
	assert.True(t, sdkerrors.IsInvalidInput(err), "err = %v, want InvalidInput", err)

	_, err = New(&scriptedBackend{steps: []peersStep{shard(0, 1, 2)}}).LeaderEndpoint(ctx, 7, qrdbcluster.APIProtocolREST)
	var noLeader *qrdbcluster.NoLeaderError
	require.True(t, stderrors.As(err, &noLeader), "err = %v, want NoLeaderError", err)

	readErr := stderrors.New("peers refused")
	_, err = New(&scriptedBackend{steps: []peersStep{{err: readErr}}}).LeaderEndpoint(ctx, 7, qrdbcluster.APIProtocolREST)
	assert.ErrorIs(t, err, readErr)

	addr, err := New(&scriptedBackend{steps: []peersStep{shard(2, 1, 2)}}).LeaderEndpoint(ctx, 7, qrdbcluster.APIProtocolREST)
	var unknown *qrdbcluster.LeaderEndpointUnknownError
	require.True(t, stderrors.As(err, &unknown), "err = %v, want LeaderEndpointUnknownError", err)
	assert.Equal(t, uint64(2), unknown.ReplicaID)
	assert.Empty(t, addr)
}

// NotSucceeded names the change and carries the server's message, or says
// there was none.
func TestNotSucceeded(t *testing.T) {
	err := NotSucceeded("c", "AddMember", "shard busy")
	assert.Contains(t, err.Error(), "AddMember did not report success: shard busy")
	assert.Contains(t, NotSucceeded("c", "RemoveMember", "").Error(), "(no message)")
}
