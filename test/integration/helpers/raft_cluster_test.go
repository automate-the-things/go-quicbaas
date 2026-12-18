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

//go:build integration

package helpers

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/cluster"
)

func members(n int, leader int) []cluster.ClusterMember {
	out := make([]cluster.ClusterMember, n)
	for i := range out {
		out[i] = cluster.ClusterMember{ID: string(rune('1' + i)), IsLeader: i == leader}
	}
	return out
}

func TestClusterModeOf_OnlyASoleMemberIsStandalone(t *testing.T) {
	cases := map[string]struct {
		status *cluster.ClusterStatus
		want   ClusterMode
	}{
		"nil status":                      {nil, ClusterModeUnknown},
		"no members, no leader":           {&cluster.ClusterStatus{}, ClusterModeUnknown},
		"no members, leader id":           {&cluster.ClusterStatus{LeaderID: "1"}, ClusterModeUnknown},
		"sole member, leader":             {&cluster.ClusterStatus{Members: members(1, 0)}, ClusterModeStandalone},
		"sole member, no leader":          {&cluster.ClusterStatus{Members: members(1, -1)}, ClusterModeStandalone},
		"three members, no leader":        {&cluster.ClusterStatus{Members: members(3, -1)}, ClusterModeUnknown},
		"three members, leader id zero":   {&cluster.ClusterStatus{Members: members(3, -1), LeaderID: "0"}, ClusterModeUnknown},
		"three members, member is leader": {&cluster.ClusterStatus{Members: members(3, 1)}, ClusterModeRaft},
		"four members, leader id":         {&cluster.ClusterStatus{Members: members(4, -1), LeaderID: "2"}, ClusterModeRaft},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			require.Equal(t, tc.want, ClusterModeOf(tc.status))
		})
	}
}

func TestAwaitClusterMode_UnreachableClusterFailsAndDoesNotSkip(t *testing.T) {
	down := errors.New("connection refused")
	probe := func(context.Context, string) (*cluster.ClusterStatus, error) { return nil, down }

	mode, err := awaitClusterMode(t.Context(), []string{"n1:1", "n2:2"}, probe, 20*time.Millisecond, time.Millisecond)
	require.Error(t, err)
	require.Equal(t, ClusterModeUnknown, mode)
	require.ErrorContains(t, err, "cluster unreachable")
	require.ErrorContains(t, err, "n1:1")
	require.ErrorContains(t, err, "n2:2")
}

func TestAwaitClusterMode_LeaderlessClusterFailsAtDeadline(t *testing.T) {
	probe := func(context.Context, string) (*cluster.ClusterStatus, error) {
		return &cluster.ClusterStatus{Members: members(3, -1)}, nil
	}

	mode, err := awaitClusterMode(t.Context(), []string{"n1:1"}, probe, 20*time.Millisecond, time.Millisecond)
	require.Error(t, err)
	require.Equal(t, ClusterModeUnknown, mode)
	require.ErrorContains(t, err, "no node reported an elected leader")
}

func TestAwaitClusterMode_WaitsForTheLeader(t *testing.T) {
	calls := 0
	probe := func(_ context.Context, endpoint string) (*cluster.ClusterStatus, error) {
		calls++
		if endpoint == "n1:1" && calls < 4 {
			return nil, errors.New("not yet")
		}
		if calls < 6 {
			return &cluster.ClusterStatus{Members: members(4, -1)}, nil
		}
		return &cluster.ClusterStatus{Members: members(4, 3)}, nil
	}

	mode, err := awaitClusterMode(t.Context(), []string{"n1:1", "n2:2"}, probe, 5*time.Second, time.Millisecond)
	require.NoError(t, err)
	require.Equal(t, ClusterModeRaft, mode)
}

func TestAwaitClusterMode_SoleMemberIsStandalone(t *testing.T) {
	probe := func(context.Context, string) (*cluster.ClusterStatus, error) {
		return &cluster.ClusterStatus{Members: members(1, 0)}, nil
	}

	mode, err := awaitClusterMode(t.Context(), []string{"n1:1"}, probe, time.Second, time.Millisecond)
	require.NoError(t, err)
	require.Equal(t, ClusterModeStandalone, mode)

	mode, err = awaitClusterMode(t.Context(), []string{"n1:1", "n2:2", "n3:3"}, probe, time.Second, time.Millisecond)
	require.NoError(t, err)
	require.Equal(t, ClusterModeStandalone, mode, "every endpoint a sole member is a standalone deployment")
}

// A node that failed to join reports itself the sole member while the others
// report the cluster: that is a broken cluster, which fails and never skips,
// whichever endpoint is probed first.
func TestAwaitClusterMode_MixedMembershipFailsAndDoesNotSkip(t *testing.T) {
	for _, loner := range []string{"n1:1", "n2:2", "n3:3"} {
		t.Run(loner, func(t *testing.T) {
			probe := func(_ context.Context, endpoint string) (*cluster.ClusterStatus, error) {
				if endpoint == loner {
					return &cluster.ClusterStatus{Members: members(1, 0)}, nil
				}
				return &cluster.ClusterStatus{Members: members(3, 0)}, nil
			}

			mode, err := awaitClusterMode(t.Context(), []string{"n1:1", "n2:2", "n3:3"}, probe, 20*time.Millisecond, time.Millisecond)
			require.Error(t, err)
			require.Equal(t, ClusterModeUnknown, mode)
			require.ErrorContains(t, err, "disagree")
			require.ErrorContains(t, err, loner+" report themselves the sole member")
		})
	}
}

// A sole-member status from one endpoint while another cannot be reached
// does not establish standalone mode: the unreachable endpoint fails the test.
func TestAwaitClusterMode_SoleMemberWithAnUnreachablePeerFails(t *testing.T) {
	probe := func(_ context.Context, endpoint string) (*cluster.ClusterStatus, error) {
		if endpoint == "n1:1" {
			return &cluster.ClusterStatus{Members: members(1, 0)}, nil
		}
		return nil, errors.New("connection refused")
	}

	mode, err := awaitClusterMode(t.Context(), []string{"n1:1", "n2:2"}, probe, 20*time.Millisecond, time.Millisecond)
	require.Error(t, err)
	require.Equal(t, ClusterModeUnknown, mode)
	require.ErrorContains(t, err, "cluster unreachable")
	require.ErrorContains(t, err, "n2:2")
}

// A node still joining reports itself the sole member for a while; once it
// reports the cluster the others do, the mode is Raft.
func TestAwaitClusterMode_JoiningNodeSettlesToRaft(t *testing.T) {
	rounds := 0
	probe := func(_ context.Context, endpoint string) (*cluster.ClusterStatus, error) {
		if endpoint == "n1:1" {
			rounds++
		}
		if endpoint == "n2:2" && rounds < 3 {
			return &cluster.ClusterStatus{Members: members(1, 0)}, nil
		}
		return &cluster.ClusterStatus{Members: members(2, 0)}, nil
	}

	mode, err := awaitClusterMode(t.Context(), []string{"n1:1", "n2:2"}, probe, 5*time.Second, time.Millisecond)
	require.NoError(t, err)
	require.Equal(t, ClusterModeRaft, mode)
	require.GreaterOrEqual(t, rounds, 3)
}

func TestAwaitClusterMode_NoEndpointsFails(t *testing.T) {
	_, err := awaitClusterMode(t.Context(), nil, nil, time.Second, time.Millisecond)
	require.ErrorContains(t, err, "no cluster endpoints configured")
}

func TestGetClusterMemberEndpoints_IncludesTheJoinedFourthNode(t *testing.T) {
	t.Setenv("QUICBAAS_NODE1_GRPC", "localhost:32001")
	t.Setenv("QUICBAAS_NODE2_GRPC", "localhost:32002")
	t.Setenv("QUICBAAS_NODE3_GRPC", "localhost:32003")
	t.Setenv("QUICBAAS_NODE4_GRPC", "localhost:32004")
	require.Equal(t,
		[]string{"localhost:32001", "localhost:32002", "localhost:32003", "localhost:32004"},
		GetClusterMemberEndpoints())

	t.Setenv("QUICBAAS_NODE4_GRPC", "")
	require.Equal(t,
		[]string{"localhost:32001", "localhost:32002", "localhost:32003"},
		GetClusterMemberEndpoints())
}

func TestCheckEndpointsAreDistinctMembers(t *testing.T) {
	endpoints := []string{"n1:1", "n2:2", "n3:3"}
	cases := map[string]struct {
		endpoints []string
		replicas  []uint64
		members   []uint64
		wantErr   string // substring; empty means no error
	}{
		"distinct members, every member reached": {endpoints, []uint64{3, 1, 2}, []uint64{1, 2, 3}, ""},
		"the same endpoint twice":                {[]string{"n1:1", "n1:1", "n3:3"}, []uint64{1, 1, 3}, []uint64{1, 2, 3}, "both reach replica 1"},
		"two endpoints of one node":              {endpoints, []uint64{1, 2, 2}, []uint64{1, 2, 3}, "n2:2 and n3:3 both reach replica 2"},
		"an endpoint outside the cluster":        {endpoints, []uint64{1, 2, 9}, []uint64{1, 2, 3}, "n3:3 reaches replica 9, which is not a member"},
		"a member no endpoint reaches":           {endpoints[:2], []uint64{1, 2}, []uint64{1, 2, 3}, "member 3 is reached by none"},
		"replica IDs short of the endpoints":     {endpoints, []uint64{1, 2}, []uint64{1, 2, 3}, "2 replica IDs for 3 endpoints"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			err := CheckEndpointsAreDistinctMembers(tc.endpoints, tc.replicas, tc.members)
			if tc.wantErr == "" {
				require.NoError(t, err)
				return
			}
			require.ErrorContains(t, err, tc.wantErr)
		})
	}
}
