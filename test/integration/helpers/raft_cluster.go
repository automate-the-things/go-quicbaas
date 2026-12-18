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
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	quicbaas "github.com/jeremyhahn/go-quicbaas/sdk/go"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/cluster"
	sdkerrors "github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
)

// clusterModeProbeInterval is the pause between two rounds of cluster
// status calls in RequireRaftCluster.
const clusterModeProbeInterval = 2 * time.Second

// ClusterMode is what one node's cluster status establishes about the
// deployment it belongs to.
type ClusterMode int

const (
	// ClusterModeUnknown: the status does not settle the question (no
	// leader elected yet, or no members listed).
	ClusterModeUnknown ClusterMode = iota
	// ClusterModeStandalone: the node is the only member of its cluster.
	ClusterModeStandalone
	// ClusterModeRaft: more than one member and an elected leader.
	ClusterModeRaft
)

// String names the mode for test logs.
func (m ClusterMode) String() string {
	switch m {
	case ClusterModeStandalone:
		return "standalone"
	case ClusterModeRaft:
		return "raft"
	default:
		return "unknown"
	}
}

// ClusterModeOf returns what status establishes. Only a node that lists
// itself as the one member is standalone; a status with several members
// and no leader, or with none, establishes nothing.
func ClusterModeOf(status *cluster.ClusterStatus) ClusterMode {
	if status == nil {
		return ClusterModeUnknown
	}
	switch {
	case len(status.Members) == 1:
		return ClusterModeStandalone
	case len(status.Members) > 1 && clusterStatusHasLeader(status):
		return ClusterModeRaft
	default:
		return ClusterModeUnknown
	}
}

// clusterStatusHasLeader reports whether status names an elected leader.
func clusterStatusHasLeader(status *cluster.ClusterStatus) bool {
	for _, member := range status.Members {
		if member.IsLeader {
			return true
		}
	}
	return status.LeaderID != "" && status.LeaderID != "0"
}

// GetClusterMemberEndpoints returns the gRPC endpoint of every node the
// cluster suite runs against: GetClusterEndpoints' three bootstrap nodes,
// and the dynamically joined fourth node when QUICBAAS_NODE4_GRPC names it.
func GetClusterMemberEndpoints() []string {
	endpoints := GetClusterEndpoints()
	if node4 := strings.TrimSpace(os.Getenv("QUICBAAS_NODE4_GRPC")); node4 != "" {
		endpoints = append(endpoints, node4)
	}
	return endpoints
}

// CheckEndpointsAreDistinctMembers checks that the endpoints a cluster test
// runs against reach distinct members, and every member: replicaIDs[i] is the
// replica ID endpoint i's Health reports for its own node, and members is the
// cluster's member set. Two endpoints that reach one replica (the same
// endpoint twice, or two ports of one node), an endpoint whose replica is not
// a member, and a member no endpoint reaches are each an error.
func CheckEndpointsAreDistinctMembers(endpoints []string, replicaIDs, members []uint64) error {
	if len(replicaIDs) != len(endpoints) {
		return fmt.Errorf("%d replica IDs for %d endpoints %v", len(replicaIDs), len(endpoints), endpoints)
	}
	isMember := make(map[uint64]bool, len(members))
	for _, id := range members {
		isMember[id] = true
	}
	reachedBy := make(map[uint64]string, len(replicaIDs))
	for i, id := range replicaIDs {
		if prev, dup := reachedBy[id]; dup {
			return fmt.Errorf("endpoints %s and %s both reach replica %d: the test does not run on distinct nodes", prev, endpoints[i], id)
		}
		reachedBy[id] = endpoints[i]
		if !isMember[id] {
			return fmt.Errorf("endpoint %s reaches replica %d, which is not a member of the cluster %v", endpoints[i], id, members)
		}
	}
	for id := range isMember {
		if _, ok := reachedBy[id]; !ok {
			return fmt.Errorf("cluster member %d is reached by none of the endpoints %v (replicas %v)", id, endpoints, replicaIDs)
		}
	}
	return nil
}

// clusterModeProbe asks one endpoint for its cluster status.
type clusterModeProbe func(ctx context.Context, endpoint string) (*cluster.ClusterStatus, error)

// RequireRaftCluster returns when every node of endpoints reports a Raft
// cluster of more than one member with an elected leader. It skips the test
// only when every node reports itself the sole member of its cluster
// (standalone mode, positively established by all of them). An endpoint
// that cannot be reached, endpoints that disagree (one a sole member, the
// others a cluster), or a cluster that has elected no leader within timeout
// fail the test: a configured cluster that does not answer is a failure,
// never a skip.
func RequireRaftCluster(t *testing.T, endpoints []string, timeout time.Duration) {
	t.Helper()

	bearer := tenantOperatorAuth.mustBearer(t, GetRESTEndpoints()[0])
	probe := func(ctx context.Context, endpoint string) (*cluster.ClusterStatus, error) {
		client, err := connectToNode(ctx, endpoint, 10*time.Second, 1, 500*time.Millisecond,
			quicbaas.WithAuthToken(bearer))
		if err != nil {
			return nil, fmt.Errorf("connect: %w", err)
		}
		defer func() { _ = client.Close() }()
		sctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		return client.Cluster().Status(sctx)
	}

	mode, err := awaitClusterMode(t.Context(), endpoints, probe, timeout, clusterModeProbeInterval)
	switch {
	case err != nil:
		t.Fatalf("RequireRaftCluster: %v", err)
	case mode == ClusterModeStandalone:
		t.Skip("cluster running in standalone/embedded mode (every node reports itself the sole member); the test needs a Raft cluster")
	}
}

// awaitClusterMode probes every endpoint, round after round, until a round
// in which every endpoint answers and all their statuses establish the same
// mode, or timeout passes. Standalone is returned only when every configured
// endpoint reports itself the sole member: one node that has not joined the
// cluster the others report never makes the deployment standalone. It fails
// at once on a refused credential, and at the deadline with the last error
// of each endpoint that never gave a status, or with the endpoints whose
// statuses disagree.
func awaitClusterMode(ctx context.Context, endpoints []string, probe clusterModeProbe,
	timeout, interval time.Duration) (ClusterMode, error) {
	if len(endpoints) == 0 {
		return ClusterModeUnknown, fmt.Errorf("no cluster endpoints configured")
	}

	deadline := time.Now().Add(timeout)
	lastErr := make(map[string]error, len(endpoints))
	var lastModes map[string]ClusterMode
	for {
		modes := make(map[string]ClusterMode, len(endpoints))
		for _, endpoint := range endpoints {
			status, err := probe(ctx, endpoint)
			if sdkerrors.IsUnauthorized(err) || sdkerrors.IsForbidden(err) {
				return ClusterModeUnknown, fmt.Errorf("%s refused the tenant operator's cluster status call: %w", endpoint, err)
			}
			if err != nil {
				lastErr[endpoint] = err
				continue
			}
			delete(lastErr, endpoint)
			modes[endpoint] = ClusterModeOf(status)
		}
		if len(modes) == len(endpoints) {
			if mode, ok := agreedClusterMode(modes); ok {
				return mode, nil
			}
		}
		lastModes = modes
		if !time.Now().Before(deadline) {
			break
		}
		select {
		case <-ctx.Done():
			return ClusterModeUnknown, ctx.Err()
		case <-time.After(interval):
		}
	}

	if len(lastErr) > 0 {
		var b strings.Builder
		for _, endpoint := range endpoints {
			if err, ok := lastErr[endpoint]; ok {
				fmt.Fprintf(&b, "; %s: %v", endpoint, err)
			}
		}
		return ClusterModeUnknown, fmt.Errorf("cluster unreachable after %v%s", timeout, b.String())
	}
	if describeModes(endpoints, lastModes, ClusterModeStandalone) != "" {
		return ClusterModeUnknown, fmt.Errorf("the endpoints disagree on the cluster after %v: %s report themselves the sole member, %s do not",
			timeout, describeModes(endpoints, lastModes, ClusterModeStandalone),
			describeOtherModes(endpoints, lastModes, ClusterModeStandalone))
	}
	return ClusterModeUnknown, fmt.Errorf("no node reported an elected leader of a multi-member cluster within %v (%s)",
		timeout, describeOtherModes(endpoints, lastModes, ClusterModeRaft))
}

// agreedClusterMode returns the mode every endpoint's status establishes,
// and whether they all establish the same, settled mode. One endpoint that
// reports itself the sole member while another does not is no deployment
// mode: it is a node that has not joined the configured cluster.
func agreedClusterMode(modes map[string]ClusterMode) (ClusterMode, bool) {
	agreed := ClusterModeUnknown
	for _, mode := range modes {
		if mode == ClusterModeUnknown {
			return ClusterModeUnknown, false
		}
		if agreed == ClusterModeUnknown {
			agreed = mode
			continue
		}
		if mode != agreed {
			return ClusterModeUnknown, false
		}
	}
	return agreed, agreed != ClusterModeUnknown
}

// describeModes lists, in endpoint order, the endpoints whose mode is mode.
func describeModes(endpoints []string, modes map[string]ClusterMode, mode ClusterMode) string {
	var names []string
	for _, endpoint := range endpoints {
		if m, ok := modes[endpoint]; ok && m == mode {
			names = append(names, endpoint)
		}
	}
	return strings.Join(names, ", ")
}

// describeOtherModes lists, in endpoint order, each endpoint whose mode is
// not mode, with the mode it reported.
func describeOtherModes(endpoints []string, modes map[string]ClusterMode, mode ClusterMode) string {
	var parts []string
	for _, endpoint := range endpoints {
		if m, ok := modes[endpoint]; ok && m != mode {
			parts = append(parts, endpoint+" "+m.String())
		}
	}
	return strings.Join(parts, ", ")
}
