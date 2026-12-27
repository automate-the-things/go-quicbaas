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
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	grpcstatus "google.golang.org/grpc/status"

	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/cluster"
	sdkerrors "github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
)

func members(n int, leader int) []cluster.ClusterMember {
	out := make([]cluster.ClusterMember, n)
	for i := range out {
		out[i] = cluster.ClusterMember{ID: string(rune('1' + i)), IsLeader: i == leader}
	}
	return out
}

// view is the answer of replica self whose cluster has n members, member
// leader (or none, when out of range) the leader.
func view(self uint64, n, leader int) nodeClusterView {
	return nodeClusterView{SelfID: self, Status: &cluster.ClusterStatus{Members: members(n, leader)}}
}

// soleView is the answer of replica self that is the only member of its
// cluster.
func soleView(self uint64) nodeClusterView {
	return nodeClusterView{SelfID: self, Status: &cluster.ClusterStatus{
		Members: []cluster.ClusterMember{{ID: strconv.FormatUint(self, 10), IsLeader: true}},
	}}
}

// replicaOf is the replica the test endpoint "nK:K" reaches: K.
func replicaOf(t *testing.T, endpoint string) uint64 {
	t.Helper()
	_, port, ok := strings.Cut(endpoint, ":")
	require.True(t, ok, "endpoint %q", endpoint)
	id, err := strconv.ParseUint(port, 10, 64)
	require.NoError(t, err, "endpoint %q", endpoint)
	return id
}

func TestClusterModeOf_OnlyASoleMemberIsStandalone(t *testing.T) {
	cases := map[string]struct {
		self   uint64
		status *cluster.ClusterStatus
		want   ClusterMode
	}{
		"nil status":                      {1, nil, ClusterModeUnknown},
		"no members, no leader":           {1, &cluster.ClusterStatus{}, ClusterModeUnknown},
		"no members, leader id":           {1, &cluster.ClusterStatus{LeaderID: "1"}, ClusterModeUnknown},
		"sole member, leader":             {1, &cluster.ClusterStatus{Members: members(1, 0)}, ClusterModeStandalone},
		"sole member, no leader":          {1, &cluster.ClusterStatus{Members: members(1, -1)}, ClusterModeStandalone},
		"sole member is self":             {1, &cluster.ClusterStatus{Members: members(1, 0)}, ClusterModeStandalone},
		"sole member is another node":     {2, &cluster.ClusterStatus{Members: members(1, 0)}, ClusterModeUnknown},
		"sole member, self unknown":       {0, &cluster.ClusterStatus{Members: members(1, 0)}, ClusterModeUnknown},
		"three members, no leader":        {1, &cluster.ClusterStatus{Members: members(3, -1)}, ClusterModeUnknown},
		"three members, leader id zero":   {1, &cluster.ClusterStatus{Members: members(3, -1), LeaderID: "0"}, ClusterModeUnknown},
		"three members, member is leader": {1, &cluster.ClusterStatus{Members: members(3, 1)}, ClusterModeRaft},
		"four members, leader id":         {1, &cluster.ClusterStatus{Members: members(4, -1), LeaderID: "2"}, ClusterModeRaft},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			require.Equal(t, tc.want, ClusterModeOf(tc.self, tc.status))
		})
	}
}

func TestAwaitClusterMode_UnreachableClusterFailsAndDoesNotSkip(t *testing.T) {
	down := errors.New("connection refused")
	probe := func(context.Context, string) (nodeClusterView, error) { return nodeClusterView{}, down }

	mode, err := awaitClusterMode(t.Context(), []string{"n1:1", "n2:2"}, probe, 20*time.Millisecond, time.Millisecond)
	require.Error(t, err)
	require.Equal(t, ClusterModeUnknown, mode)
	require.ErrorContains(t, err, "cluster unreachable")
	require.ErrorContains(t, err, "n1:1")
	require.ErrorContains(t, err, "n2:2")
}

func TestAwaitClusterMode_LeaderlessClusterFailsAtDeadline(t *testing.T) {
	probe := func(_ context.Context, endpoint string) (nodeClusterView, error) {
		return view(replicaOf(t, endpoint), 3, -1), nil
	}

	mode, err := awaitClusterMode(t.Context(), []string{"n1:1"}, probe, 20*time.Millisecond, time.Millisecond)
	require.Error(t, err)
	require.Equal(t, ClusterModeUnknown, mode)
	require.ErrorContains(t, err, "no node reported an elected leader")
}

func TestAwaitClusterMode_WaitsForTheLeader(t *testing.T) {
	calls := 0
	probe := func(_ context.Context, endpoint string) (nodeClusterView, error) {
		calls++
		if endpoint == "n1:1" && calls < 4 {
			return nodeClusterView{}, errors.New("not yet")
		}
		if calls < 6 {
			return view(replicaOf(t, endpoint), 4, -1), nil
		}
		return view(replicaOf(t, endpoint), 4, 3), nil
	}

	mode, err := awaitClusterMode(t.Context(), []string{"n1:1", "n2:2"}, probe, 5*time.Second, time.Millisecond)
	require.NoError(t, err)
	require.Equal(t, ClusterModeRaft, mode)
}

func TestAwaitClusterMode_SoleMemberIsStandalone(t *testing.T) {
	probe := func(context.Context, string) (nodeClusterView, error) {
		return soleView(1), nil
	}

	mode, err := awaitClusterMode(t.Context(), []string{"n1:1"}, probe, time.Second, time.Millisecond)
	require.NoError(t, err)
	require.Equal(t, ClusterModeStandalone, mode)

	mode, err = awaitClusterMode(t.Context(), []string{"n1:1", "n2:2", "n3:3"}, probe, time.Second, time.Millisecond)
	require.NoError(t, err)
	require.Equal(t, ClusterModeStandalone, mode, "one node, its own sole member, behind every endpoint is a standalone deployment")
}

// Three configured nodes that never joined each other each report themselves
// the sole member: that is a cluster that did not form, which fails and never
// skips.
func TestAwaitClusterMode_DistinctSoleMembersFailAndDoNotSkip(t *testing.T) {
	probe := func(_ context.Context, endpoint string) (nodeClusterView, error) {
		return soleView(replicaOf(t, endpoint)), nil
	}

	mode, err := awaitClusterMode(t.Context(), []string{"n1:1", "n2:2", "n3:3"}, probe, 20*time.Millisecond, time.Millisecond)
	require.Error(t, err)
	require.Equal(t, ClusterModeUnknown, mode)
	require.ErrorContains(t, err, "have not joined one cluster")
	require.ErrorContains(t, err, "n1:1 replica 1")
	require.ErrorContains(t, err, "n2:2 replica 2")
	require.ErrorContains(t, err, "n3:3 replica 3")
}

// A node that failed to join reports itself the sole member while the others
// report the cluster: that is a broken cluster, which fails and never skips,
// whichever endpoint is probed first.
func TestAwaitClusterMode_MixedMembershipFailsAndDoesNotSkip(t *testing.T) {
	for _, loner := range []string{"n1:1", "n2:2", "n3:3"} {
		t.Run(loner, func(t *testing.T) {
			probe := func(_ context.Context, endpoint string) (nodeClusterView, error) {
				if endpoint == loner {
					return soleView(replicaOf(t, endpoint)), nil
				}
				return view(replicaOf(t, endpoint), 3, 0), nil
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
	probe := func(_ context.Context, endpoint string) (nodeClusterView, error) {
		if endpoint == "n1:1" {
			return soleView(1), nil
		}
		return nodeClusterView{}, errors.New("connection refused")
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
	probe := func(_ context.Context, endpoint string) (nodeClusterView, error) {
		if endpoint == "n1:1" {
			rounds++
		}
		if endpoint == "n2:2" && rounds < 3 {
			return soleView(2), nil
		}
		return view(replicaOf(t, endpoint), 2, 0), nil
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

// statusAnswer is what one endpoint answers to a cluster status call.
type statusAnswer struct {
	status *cluster.ClusterStatus
	err    error
}

func TestStandaloneMode_AnErrorIsNotAnAnswer(t *testing.T) {
	refused := statusAnswer{err: sdkerrors.NewForbidden("cluster.Status", "admin:topology not granted")}
	refusedGRPC := statusAnswer{err: grpcstatus.Error(codes.PermissionDenied, "admin:topology not granted")}
	down := statusAnswer{err: errors.New("connection refused")}
	alone := statusAnswer{status: &cluster.ClusterStatus{Members: members(1, -1)}}
	empty := statusAnswer{status: &cluster.ClusterStatus{}}
	leaderless := statusAnswer{status: &cluster.ClusterStatus{Members: members(3, -1), LeaderID: "0"}}
	led := statusAnswer{status: &cluster.ClusterStatus{Members: members(3, 1)}}
	ledByID := statusAnswer{status: &cluster.ClusterStatus{Members: members(3, -1), LeaderID: "2"}}

	cases := map[string]struct {
		answers    []statusAnswer
		standalone bool
		errs       []string
	}{
		"every endpoint refuses":           {answers: []statusAnswer{refused, refused, refused}, errs: []string{"n0 refused", "admin:topology"}},
		"every endpoint refuses over gRPC": {answers: []statusAnswer{refusedGRPC, refusedGRPC}, errs: []string{"n0 refused", "admin:topology"}},
		"a refusal after a leaderless one": {answers: []statusAnswer{alone, refused}, errs: []string{"n1 refused"}},
		"every endpoint is down":           {answers: []statusAnswer{down, down}, errs: []string{"n0: connection refused", "n1: connection refused"}},
		"an empty answer is no status":     {answers: []statusAnswer{{}}, errs: []string{"n0: empty cluster status"}},
		"no endpoints":                     {errs: []string{"none of the 0 endpoints"}},
		"one alone":                        {answers: []statusAnswer{alone}, standalone: true},
		"one without members":              {answers: []statusAnswer{empty}, standalone: true},
		"one alone behind a dead endpoint": {answers: []statusAnswer{down, alone}, standalone: true},
		"several with a leader":            {answers: []statusAnswer{led, led, led}},
		"several with a leader ID":         {answers: []statusAnswer{leaderless, ledByID}},
		"a leader behind a dead endpoint":  {answers: []statusAnswer{down, led}},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			names := make([]string, len(tc.answers))
			for i := range names {
				names[i] = "n" + strconv.Itoa(i)
			}
			standalone, err := standaloneMode(names, func(i int) (*cluster.ClusterStatus, error) {
				return tc.answers[i].status, tc.answers[i].err
			})
			require.Equal(t, tc.standalone, standalone)
			if len(tc.errs) == 0 {
				require.NoError(t, err)
				return
			}
			for _, want := range tc.errs {
				require.ErrorContains(t, err, want)
			}
		})
	}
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
