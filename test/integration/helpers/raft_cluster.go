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

// clusterModeProbe asks one endpoint for its cluster status.
type clusterModeProbe func(ctx context.Context, endpoint string) (*cluster.ClusterStatus, error)

// RequireRaftCluster returns when a node of endpoints reports a Raft
// cluster of more than one member with an elected leader. It skips the test
// only when a node it reached reports itself the sole member of its cluster
// (standalone mode, positively established). An endpoint that cannot be
// reached, or a cluster that has elected no leader within timeout, fails
// the test: a configured cluster that does not answer is a failure, never
// a skip.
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
		t.Skip("cluster running in standalone/embedded mode (a node reports itself the sole member); the test needs a Raft cluster")
	}
}

// awaitClusterMode probes every endpoint, round after round, until one
// status settles the mode or timeout passes. Standalone and Raft are
// returned as found. It fails at once on a refused credential, and at the
// deadline with the last error of each endpoint that never gave a status.
func awaitClusterMode(ctx context.Context, endpoints []string, probe clusterModeProbe,
	timeout, interval time.Duration) (ClusterMode, error) {
	if len(endpoints) == 0 {
		return ClusterModeUnknown, fmt.Errorf("no cluster endpoints configured")
	}

	deadline := time.Now().Add(timeout)
	lastErr := make(map[string]error, len(endpoints))
	for {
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
			if mode := ClusterModeOf(status); mode != ClusterModeUnknown {
				return mode, nil
			}
		}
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
	return ClusterModeUnknown, fmt.Errorf("no node reported an elected leader of a multi-member cluster within %v", timeout)
}
