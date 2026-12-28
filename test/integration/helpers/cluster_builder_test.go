// Copyright (c) 2025 Jeremy Hahn
// Copyright (c) 2025 Automate The Things, LLC
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
//go:build integration

package helpers

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	quicbaas "github.com/jeremyhahn/go-quicbaas/sdk/go"
	sdkerrors "github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/qrdbcluster"
)

// fakeMembership answers Members with a fixed shard view, the leader marked
// on its member as go-qrdb's Peers reports it, or an error. Every other
// membership call, Leader included, panics through the nil embedded
// interface: the views are read as the tenant admin, who may not call
// GetShardState, which Leader reads.
type fakeMembership struct {
	qrdbcluster.Membership
	members   []uint64
	leader    uint64
	hasLeader bool
	err       error
	// hang makes Members block until its context is done, as a node that
	// never answers does.
	hang bool
}

// Members answers like a real client: a context that is already done, or
// ends while hang holds the call, fails it with the context's error.
func (f *fakeMembership) Members(ctx context.Context, _ uint64) ([]qrdbcluster.Member, error) {
	if f.hang {
		<-ctx.Done()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if f.err != nil {
		return nil, f.err
	}
	members := make([]qrdbcluster.Member, 0, len(f.members))
	for _, id := range f.members {
		members = append(members, qrdbcluster.Member{ReplicaID: id, IsLeader: f.hasLeader && id == f.leader})
	}
	return members, nil
}

// fakeClusterMgmt hands out the node's membership client.
type fakeClusterMgmt struct {
	quicbaas.ClusterManagementService
	membership *fakeMembership
}

func (m *fakeClusterMgmt) QRDBCluster() (*qrdbcluster.Clients, error) {
	return &qrdbcluster.Clients{Membership: m.membership}, nil
}

// fakeMembershipClient is a quicbaas.Client whose ClusterMgmt reaches a
// fakeMembership. Every other client call panics through the nil embedded
// interface.
type fakeMembershipClient struct {
	quicbaas.Client
	mgmt *fakeClusterMgmt
}

func (c *fakeMembershipClient) ClusterMgmt() quicbaas.ClusterManagementService { return c.mgmt }

// fakeDataClient is a node's data client. Every call panics through the nil
// embedded interface, so a membership read made on it fails the test.
type fakeDataClient struct {
	quicbaas.Client
}

// newFakeCluster builds a cluster whose membership clients answer with
// answers, one node each, and whose data clients are distinct fakeDataClients.
func newFakeCluster(answers ...*fakeMembership) *TestCluster {
	tc := &TestCluster{}
	for i, a := range answers {
		tc.Nodes = append(tc.Nodes, &TestNode{ID: uint64(i + 1)})
		tc.Clients = append(tc.Clients, &fakeDataClient{})
		tc.MembershipClients = append(tc.MembershipClients, &fakeMembershipClient{mgmt: &fakeClusterMgmt{membership: a}})
	}
	return tc
}

// healthyShardFromNode3 is the shard view node 3 of a healthy three-node
// cluster returns: node 2 leads the shard.
func healthyShardFromNode3() *fakeMembership {
	return &fakeMembership{members: []uint64{3, 1, 2}, leader: 2, hasLeader: true}
}

func TestShardView_MapsMembersAndLeader(t *testing.T) {
	tc := newFakeCluster(healthyShardFromNode3())

	view, err := shardView(context.Background(), tc.MembershipClients[0], 1)

	require.NoError(t, err)
	assert.Equal(t, uint64(1), view.ShardID)
	assert.Equal(t, "2", view.LeaderID)
	assert.Equal(t, []MemberView{{ID: "3"}, {ID: "1"}, {ID: "2", IsLeader: true}}, view.Members)
}

func TestShardView_NoLeaderLeavesLeaderIDEmpty(t *testing.T) {
	tc := newFakeCluster(&fakeMembership{members: []uint64{1, 2}})

	view, err := shardView(context.Background(), tc.MembershipClients[0], 1)

	require.NoError(t, err)
	assert.Empty(t, view.LeaderID)
	for _, m := range view.Members {
		assert.False(t, m.IsLeader)
	}
}

func TestPopulateShardLeaders_PerShardViews(t *testing.T) {
	shardMap := map[uint64]*ShardInfo{1: {ShardID: 1}, 2: {ShardID: 2}}
	views := map[uint64]*ClusterView{
		1: {ShardID: 1, LeaderID: "2", Members: []MemberView{{ID: "1"}, {ID: "2", IsLeader: true}}},
		2: {ShardID: 2, Members: []MemberView{{ID: "3"}}},
		9: {ShardID: 9, LeaderID: "1"},
	}

	populateShardLeaders(shardMap, views)

	assert.Equal(t, []uint64{2}, shardMap[1].LeaderNodes)
	assert.Equal(t, []uint64{1, 2}, shardMap[1].Replicas)
	assert.Empty(t, shardMap[2].LeaderNodes)
	assert.Equal(t, []uint64{3}, shardMap[2].Replicas)
	assert.NotContains(t, shardMap, uint64(9))
}

func TestFindLeader_ReadsLeaderFromMembership(t *testing.T) {
	tc := newFakeCluster(healthyShardFromNode3(), healthyShardFromNode3(), healthyShardFromNode3())

	node, client, err := tc.FindLeader(context.Background())
	if err != nil {
		t.Fatalf("FindLeader: %v", err)
	}
	if node.ID != 2 || !node.IsLeader {
		t.Fatalf("leader = node %d (IsLeader=%v), want node 2", node.ID, node.IsLeader)
	}
	if client != tc.Clients[1] {
		t.Fatalf("leader client is not node 2's client")
	}
}

// TestFindLeader_LeaderNotAmongMembers proves the leader is the member the
// Peers answer marks: a leader no member carries is not looked up through
// Membership.Leader, which reads the system-tenant-only GetShardState, so
// FindLeader reports no leader.
func TestFindLeader_LeaderNotAmongMembers(t *testing.T) {
	answer := &fakeMembership{members: []uint64{1, 3}, leader: 2, hasLeader: true}
	tc := newFakeCluster(answer, answer, answer)

	node, _, err := tc.FindLeader(context.Background())
	require.Error(t, err)
	assert.Nil(t, node)
	assert.Contains(t, err.Error(), "node1: no member marked leader (2 members)")
}

func TestFindLeader_SurfacesRefusedStatus(t *testing.T) {
	for _, refusal := range []error{
		sdkerrors.NewUnauthorized("cluster.Members", "missing bearer"),
		sdkerrors.NewForbidden("cluster.Members", "admin:peers not granted"),
	} {
		tc := newFakeCluster(&fakeMembership{err: refusal}, &fakeMembership{err: refusal}, &fakeMembership{err: refusal})

		_, _, err := tc.FindLeader(context.Background())

		var refused *ClusterStatusRefusedError
		if !errors.As(err, &refused) {
			t.Fatalf("FindLeader error = %v, want *ClusterStatusRefusedError", err)
		}
		if refused.NodeID != 1 {
			t.Fatalf("refused node = %d, want 1", refused.NodeID)
		}
		if !errors.Is(err, refusal) {
			t.Fatalf("FindLeader error does not wrap the membership refusal %v", refusal)
		}
	}
}

func TestFindLeader_NoLeaderKeepsLastStatusError(t *testing.T) {
	transient := errors.New("connection reset")
	tc := newFakeCluster(&fakeMembership{members: []uint64{1, 2, 3}}, &fakeMembership{err: transient})

	_, _, err := tc.FindLeader(context.Background())

	var none *NoLeaderError
	if !errors.As(err, &none) {
		t.Fatalf("FindLeader error = %v, want *NoLeaderError", err)
	}
	if !errors.Is(err, transient) {
		t.Fatalf("FindLeader error does not wrap the last membership error")
	}
}

func TestFindLeaderReportsEachNodeStatusError(t *testing.T) {
	tc := newFakeCluster(
		&fakeMembership{err: errors.New("permission denied: platform token rejected")},
		&fakeMembership{err: errors.New("unexpected EOF")},
		&fakeMembership{err: errors.New("connection refused")},
	)

	node, client, err := tc.FindLeader(context.Background())

	require.Error(t, err)
	assert.Nil(t, node)
	assert.Nil(t, client)
	msg := err.Error()
	assert.Contains(t, msg, "no leader found in cluster")
	assert.Contains(t, msg, "node1: shard 1 members: permission denied: platform token rejected")
	assert.Contains(t, msg, "node2: shard 1 members: unexpected EOF")
	assert.Contains(t, msg, "node3: shard 1 members: connection refused")
}

func TestFindLeaderReportsEmptyAndLeaderlessStatus(t *testing.T) {
	tc := newFakeCluster(
		&fakeMembership{},
		&fakeMembership{members: []uint64{1, 2}},
	)

	_, _, err := tc.FindLeader(context.Background())

	require.Error(t, err)
	assert.Contains(t, err.Error(), "node1: no members")
	assert.Contains(t, err.Error(), "node2: no member marked leader")
}

func TestFindLeaderReturnsMarkedLeader(t *testing.T) {
	tc := newFakeCluster(
		&fakeMembership{err: errors.New("unavailable")},
		&fakeMembership{members: []uint64{1, 2}, leader: 2, hasLeader: true},
	)

	node, client, err := tc.FindLeader(context.Background())

	require.NoError(t, err)
	require.NotNil(t, node)
	assert.Equal(t, uint64(2), node.ID)
	assert.True(t, node.IsLeader)
	assert.Same(t, tc.Clients[1], client)
}

// TestFindLeaderBoundsEachNodeStatusCall checks that a node that never
// answers uses up only its own bound, not the whole context, so the next
// node is still asked and its leader is found.
func TestFindLeaderBoundsEachNodeStatusCall(t *testing.T) {
	tc := newFakeCluster(
		&fakeMembership{hang: true},
		&fakeMembership{members: []uint64{1, 2}, leader: 2, hasLeader: true},
	)

	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(len(tc.Clients))*nodeStatusTimeout+time.Second)
	defer cancel()

	node, client, err := tc.FindLeader(ctx)

	require.NoError(t, err)
	require.NotNil(t, node)
	assert.Equal(t, uint64(2), node.ID)
	assert.Same(t, tc.Clients[1], client)
}

func TestFindLeaderReportsUnknownLeaderIDs(t *testing.T) {
	tests := []struct {
		name   string
		answer *fakeMembership
		want   string
	}{
		{
			name:   "unknown member-marked leader",
			answer: &fakeMembership{members: []uint64{1, 9}, leader: 9, hasLeader: true},
			want:   "node2: leader member 9 is not a test node",
		},
		{
			name:   "leader outside the members",
			answer: &fakeMembership{members: []uint64{1, 2}, leader: 42, hasLeader: true},
			want:   "node2: no member marked leader (2 members)",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tc := newFakeCluster(
				&fakeMembership{err: errors.New("unavailable")},
				tt.answer,
			)

			node, client, err := tc.FindLeader(context.Background())

			require.Error(t, err)
			assert.Nil(t, node)
			assert.Nil(t, client)
			assert.Contains(t, err.Error(), "node1: shard 1 members: unavailable")
			assert.Contains(t, err.Error(), tt.want)
		})
	}
}

// TestClusterBuilderAuthToken checks that a built cluster's clients carry the
// tenant operator's bearer unless the caller sets one, and that a bearer the
// source cannot supply fails Build before it connects.
func TestClusterBuilderAuthToken(t *testing.T) {
	t.Run("DefaultIsTenantOperator", func(t *testing.T) {
		calls := 0
		cb := NewClusterBuilder()
		cb.bearerSource = func(context.Context) (string, error) {
			calls++
			return "fake-bearer", nil
		}

		token, err := cb.resolveAuthToken(context.Background())
		require.NoError(t, err)
		assert.Equal(t, "fake-bearer", token)
		assert.Equal(t, 1, calls)
	})

	t.Run("ExplicitTokenWins", func(t *testing.T) {
		calls := 0
		cb := NewClusterBuilder().WithAuthToken("explicit")
		cb.bearerSource = func(context.Context) (string, error) {
			calls++
			return "fake-bearer", nil
		}

		token, err := cb.resolveAuthToken(context.Background())
		require.NoError(t, err)
		assert.Equal(t, "explicit", token)
		assert.Zero(t, calls)
	})

	t.Run("SourceErrorFailsBuild", func(t *testing.T) {
		sourceErr := errors.New("fake source failure")
		cb := NewClusterBuilder().WithEndpoints([]string{"127.0.0.1:1"})
		cb.bearerSource = func(context.Context) (string, error) {
			return "", sourceErr
		}

		cluster, err := cb.Build(context.Background())
		assert.Nil(t, cluster)
		require.Error(t, err)
		assert.ErrorIs(t, err, sourceErr)
		assert.NotContains(t, err.Error(), "failed to connect")
	})

	// The membership clients carry the tenant admin's bearer; a bearer the
	// membership source cannot supply fails Build before it connects, even
	// when WithAuthToken sets the data clients' bearer.
	t.Run("MembershipSourceErrorFailsBuild", func(t *testing.T) {
		sourceErr := errors.New("fake tenant admin failure")
		cb := NewClusterBuilder().WithEndpoints([]string{"127.0.0.1:1"}).WithAuthToken("explicit")
		cb.membershipBearerSource = func(context.Context) (string, error) {
			return "", sourceErr
		}

		cluster, err := cb.Build(context.Background())
		assert.Nil(t, cluster)
		require.Error(t, err)
		assert.ErrorIs(t, err, sourceErr)
		assert.Contains(t, err.Error(), "tenant admin bearer")
		assert.NotContains(t, err.Error(), "failed to connect")
	})
}
