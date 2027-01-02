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
	"fmt"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	grpcstatus "google.golang.org/grpc/status"

	pb "github.com/jeremyhahn/go-quicbaas/api/proto"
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
	// ClusterModeStandalone: the node is the only member of its cluster, by
	// its own replica ID.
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

// ClusterModeOf returns what status, reported by the node whose own replica
// ID is selfID, establishes. Only a node that lists itself, by that replica
// ID, as the one member is standalone: a single member that is another node,
// or a reporting node whose replica ID is unknown (zero), establishes
// nothing, and neither does a status with several members and no leader, or
// with none.
func ClusterModeOf(selfID uint64, status *cluster.ClusterStatus) ClusterMode {
	if status == nil {
		return ClusterModeUnknown
	}
	switch {
	case len(status.Members) == 1:
		if selfID != 0 && status.Members[0].ID == strconv.FormatUint(selfID, 10) {
			return ClusterModeStandalone
		}
		return ClusterModeUnknown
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

// clusterStatusRefused reports whether err refuses a cluster status call as
// unauthenticated or forbidden, as the SDK or as gRPC reports it.
func clusterStatusRefused(err error) bool {
	return sdkerrors.IsUnauthorized(err) || sdkerrors.IsForbidden(err) ||
		grpcstatus.Code(err) == codes.Unauthenticated || grpcstatus.Code(err) == codes.PermissionDenied
}

// standaloneMode asks the named nodes in order for their cluster status and
// reports whether the deployment is standalone: at least one node gave a
// status and none names a leader. The first status that names a leader, as a
// member or only through LeaderID, settles that it is not. A refusal says
// nothing about the mode and is returned at once; when no node gave a status,
// the error lists what each answered. A status that lists several members and
// names no leader is a cluster without a quorum, which proves nothing either:
// unless a later node names a leader, it is an error.
func standaloneMode(names []string, probe func(i int) (*cluster.ClusterStatus, error)) (bool, error) {
	answered := false
	errs := make([]error, 0, len(names))
	var leaderless error
	for i, name := range names {
		status, err := probe(i)
		switch {
		case clusterStatusRefused(err):
			return false, fmt.Errorf("%s refused the system administrator's cluster status call: %w", name, err)
		case err != nil:
			errs = append(errs, fmt.Errorf("%s: %w", name, err))
		case status == nil:
			errs = append(errs, fmt.Errorf("%s: empty cluster status", name))
		case clusterStatusHasLeader(status):
			return false, nil
		default:
			answered = true
			if len(status.Members) > 1 && leaderless == nil {
				leaderless = fmt.Errorf("%s lists %d members but no leader: quorum loss or an inconclusive probe",
					name, len(status.Members))
			}
		}
	}
	if !answered {
		return false, fmt.Errorf("none of the %d endpoints gave a cluster status: %w", len(names), errors.Join(errs...))
	}
	if leaderless != nil {
		return false, leaderless
	}
	return true, nil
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

// nodeClusterView is what one endpoint answers: the replica ID its node's
// Health reports for itself, and that node's cluster status.
type nodeClusterView struct {
	SelfID uint64
	Status *cluster.ClusterStatus
}

// clusterModeProbe asks one endpoint for its node's replica ID and cluster
// status.
type clusterModeProbe func(ctx context.Context, endpoint string) (nodeClusterView, error)

// RequireRaftCluster returns when every node of endpoints reports a Raft
// cluster of more than one member with an elected leader. It skips the test
// only when one node, the sole member of its cluster by its own replica ID
// (from Health), is behind every endpoint (standalone mode, positively
// established). An endpoint that cannot be reached, endpoints that disagree
// (one a sole member, the others a cluster), distinct nodes that are each
// their own sole member (nodes that never joined one cluster), or a cluster
// that has elected no leader within timeout fail the test: a configured
// cluster that does not answer is a failure, never a skip. It asks as the
// system administrator: the cluster status needs admin:topology.
func RequireRaftCluster(t *testing.T, endpoints []string, timeout time.Duration) {
	t.Helper()

	bearer, err := systemAdminBearers.bearer(t.Context(), GetRESTEndpoints()[0])
	if err != nil {
		t.Fatalf("RequireRaftCluster: system administrator bearer: %v", err)
	}
	tlsCfg, err := IntegrationTLSConfig()
	if err != nil {
		t.Fatalf("RequireRaftCluster: TLS config: %v", err)
	}
	creds := SystemAdminGRPCCredentials(t)
	healthClients := make(map[string]pb.QuicBaaSClient, len(endpoints))
	for _, endpoint := range endpoints {
		conn, err := grpc.NewClient(endpoint,
			grpc.WithTransportCredentials(credentials.NewTLS(tlsCfg)),
			grpc.WithPerRPCCredentials(creds))
		if err != nil {
			t.Fatalf("RequireRaftCluster: dial %s: %v", endpoint, err)
		}
		t.Cleanup(func() { _ = conn.Close() })
		healthClients[endpoint] = pb.NewQuicBaaSClient(conn)
	}
	probe := func(ctx context.Context, endpoint string) (nodeClusterView, error) {
		client, err := connectToNode(ctx, endpoint, 10*time.Second, 1, 500*time.Millisecond,
			quicbaas.WithAuthToken(bearer))
		if err != nil {
			return nodeClusterView{}, fmt.Errorf("connect: %w", err)
		}
		defer func() { _ = client.Close() }()
		sctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		status, err := client.Cluster().Status(sctx)
		if err != nil {
			return nodeClusterView{}, err
		}
		health, err := healthClients[endpoint].Health(sctx, &pb.HealthRequest{})
		if err != nil {
			return nodeClusterView{}, fmt.Errorf("health: %w", err)
		}
		return nodeClusterView{SelfID: health.GetNodeId(), Status: status}, nil
	}

	mode, err := awaitClusterMode(t.Context(), endpoints, probe, timeout, clusterModeProbeInterval)
	switch {
	case err != nil:
		t.Fatalf("RequireRaftCluster: %v", err)
	case mode == ClusterModeStandalone:
		t.Skip("cluster running in standalone/embedded mode (one node, its own sole member, behind every endpoint); the test needs a Raft cluster")
	}
}

// awaitClusterMode probes every endpoint, round after round, until a round
// in which every endpoint answers and all their statuses establish the same
// mode, or timeout passes. Standalone is returned only when one replica, its
// own sole member, is behind every configured endpoint: one node that has not
// joined the cluster the others report never makes the deployment
// standalone, and distinct replicas each claiming sole membership are nodes
// that never joined one cluster, an error and never a skip. It fails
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
	var lastSelves map[string]uint64
	for {
		modes := make(map[string]ClusterMode, len(endpoints))
		selves := make(map[string]uint64, len(endpoints))
		for _, endpoint := range endpoints {
			view, err := probe(ctx, endpoint)
			if clusterStatusRefused(err) {
				return ClusterModeUnknown, fmt.Errorf("%s refused the system administrator's cluster status call: %w", endpoint, err)
			}
			if err != nil {
				lastErr[endpoint] = err
				continue
			}
			delete(lastErr, endpoint)
			selves[endpoint] = view.SelfID
			modes[endpoint] = ClusterModeOf(view.SelfID, view.Status)
		}
		if len(modes) == len(endpoints) {
			if mode, ok := agreedClusterMode(modes); ok && (mode != ClusterModeStandalone || oneSelf(selves)) {
				return mode, nil
			}
		}
		lastModes = modes
		lastSelves = selves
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
	if len(lastModes) == len(endpoints) && describeOtherModes(endpoints, lastModes, ClusterModeStandalone) == "" {
		parts := make([]string, 0, len(endpoints))
		for _, endpoint := range endpoints {
			parts = append(parts, fmt.Sprintf("%s replica %d", endpoint, lastSelves[endpoint]))
		}
		return ClusterModeUnknown, fmt.Errorf("the nodes have not joined one cluster after %v: each endpoint reaches a node that is its own sole member (%s)",
			timeout, strings.Join(parts, ", "))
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

// oneSelf reports whether every endpoint reaches the same replica.
func oneSelf(selves map[string]uint64) bool {
	var first uint64
	seen := false
	for _, id := range selves {
		if !seen {
			first, seen = id, true
			continue
		}
		if id != first {
			return false
		}
	}
	return true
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
