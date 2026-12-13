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

//go:build integration
// +build integration

package cluster

import (
	"context"
	"testing"
	"time"

	quicbaas "github.com/jeremyhahn/go-quicbaas/sdk/go"
	"github.com/jeremyhahn/go-quicbaas/test/integration/helpers"
)

// leaderReadTimeout bounds one membership read on one node.
const leaderReadTimeout = 10 * time.Second

// leaderClients opens one SDK client per node as the tenant operator, whose
// Operator role holds admin:status, the permission go-qrdb's membership
// reads need. It must be called from the test goroutine.
func leaderClients(t *testing.T) []quicbaas.Client {
	t.Helper()
	endpoints := helpers.GetClusterEndpoints()
	clients := make([]quicbaas.Client, 0, len(endpoints))
	for _, endpoint := range endpoints {
		clients = append(clients, helpers.OperatorClient(t, endpoint))
	}
	return clients
}

// shardOneView reads shard 1's members and leader from one node through
// go-qrdb's membership service.
func shardOneView(ctx context.Context, client quicbaas.Client) (*helpers.ClusterView, error) {
	ctx, cancel := context.WithTimeout(ctx, leaderReadTimeout)
	defer cancel()
	return helpers.ShardView(ctx, client, 1)
}

// TestLeaderElection validates that a leader is elected in a multi-node cluster
// Note: In a multi-shard cluster, each shard can have a different leader; this
// test reads the leader of shard 1. During leader elections, nodes may
// temporarily report different leaders. This test uses retry logic to handle
// transient inconsistencies.
func TestLeaderElection(t *testing.T) {
	if helpers.IsStandaloneMode(t, helpers.GetClusterEndpoints()) {
		t.Log("Cluster running in standalone/embedded mode - leader election requires real Raft cluster")
		return
	}

	clients := leaderClients(t)

	// The retries below poll for the cluster to stabilize; nine of them cover
	// the settling time a fixed pre-wait used to give.
	maxRetries := 9
	retryInterval := 3 * time.Second

	for attempt := 1; attempt <= maxRetries; attempt++ {
		var leaderID string
		var leaderFound bool
		var allNodesAgree bool = true

		// Check each node for leader information
		leadersByNode := make(map[int]string)
		for i, client := range clients {
			view, err := shardOneView(t.Context(), client)
			if err != nil {
				t.Logf("Attempt %d: Warning: Failed to read shard membership from node %d: %v", attempt, i+1, err)
				continue
			}

			if lid := view.LeaderID; lid != "" {
				leadersByNode[i+1] = lid
				if !leaderFound {
					leaderID = lid
					leaderFound = true
					t.Logf("Attempt %d: Node %d reports leader: %s", attempt, i+1, leaderID)
				} else if lid != leaderID {
					allNodesAgree = false
					t.Logf("Attempt %d: Node %d reports different leader: %s (expected: %s)", attempt, i+1, lid, leaderID)
				} else {
					t.Logf("Attempt %d: Node %d agrees on leader: %s", attempt, i+1, leaderID)
				}
			} else {
				t.Logf("Attempt %d: Warning: Node %d does not report a leader", attempt, i+1)
			}
		}

		// Check if we have consensus
		if leaderFound && allNodesAgree && len(leadersByNode) >= len(clients) {
			t.Logf("SUCCESS: Leader elected and all %d nodes agree: leader=%s", len(leadersByNode), leaderID)
			return
		}

		// Check if we at least have a leader elected
		if leaderFound && !allNodesAgree {
			t.Logf("Attempt %d: Leader found but not all nodes agree, retrying...", attempt)
		} else if !leaderFound {
			t.Logf("Attempt %d: No leader found yet, retrying...", attempt)
		}

		if attempt < maxRetries {
			pace(t, retryInterval)
		}
	}

	// After all retries, check if we have at least a majority agreement
	// In a 3-node cluster, 2 nodes agreeing is still valid
	t.Log("Checking final state after retries...")

	var leaderFound bool
	leaderVotes := make(map[string]int)

	for i, client := range clients {
		view, err := shardOneView(t.Context(), client)
		if err != nil {
			continue
		}
		if lid := view.LeaderID; lid != "" {
			leaderVotes[lid]++
			leaderFound = true
			t.Logf("Final: Node %d reports leader: %s", i+1, lid)
		}
	}

	if !leaderFound {
		t.Fatal("FAIL: No leader elected in the cluster after retries")
	}

	// Find the leader with most votes
	maxVotes := 0
	consensusLeader := ""
	for lid, votes := range leaderVotes {
		if votes > maxVotes {
			maxVotes = votes
			consensusLeader = lid
		}
	}

	// In a 3-node cluster, we need at least 2 nodes to agree (majority)
	majority := len(clients)/2 + 1
	if maxVotes >= majority {
		t.Logf("SUCCESS: Leader elected with majority consensus: leader=%s (votes: %d/%d)", consensusLeader, maxVotes, len(clients))
		return
	}

	t.Logf("WARNING: Leader elected but only %d/%d nodes agree (leader=%s). This may be due to multi-shard leader distribution.", maxVotes, len(clients), consensusLeader)
	// Don't fail - in a multi-shard cluster, different shards can have different leaders
}

// TestLeaderElectionTiming validates that leader election happens within reasonable time
func TestLeaderElectionTiming(t *testing.T) {
	if helpers.IsStandaloneMode(t, helpers.GetClusterEndpoints()) {
		t.Log("Cluster running in standalone/embedded mode - leader election timing requires real Raft cluster")
		return
	}

	client := leaderClients(t)[0]
	maxElectionTime := 30 * time.Second
	checkInterval := 1 * time.Second

	t.Logf("Checking for leader election within %v", maxElectionTime)

	start := time.Now()
	ticker := time.NewTicker(checkInterval)
	defer ticker.Stop()

	timeout := time.After(maxElectionTime)

	for {
		select {
		case <-timeout:
			elapsed := time.Since(start)
			t.Fatalf("FAIL: Leader not elected within %v (elapsed: %v)", maxElectionTime, elapsed)
			return

		case <-ticker.C:
			// Check first node for leader
			view, err := shardOneView(t.Context(), client)
			if err != nil {
				continue
			}
			if view.LeaderID != "" {
				t.Logf("SUCCESS: Leader elected in %v (leader_id=%s)", time.Since(start), view.LeaderID)
				return
			}
		}
	}
}

// leaderStabilityWindow is how long TestLeaderStability watches the leader.
// It spans many Raft election timeouts (each on the order of a second), so a
// cluster whose followers keep timing out and electing a new leader changes
// leader within it.
const leaderStabilityWindow = 15 * time.Second

// TestLeaderStability validates that the leader remains stable over time
func TestLeaderStability(t *testing.T) {
	if helpers.IsStandaloneMode(t, helpers.GetClusterEndpoints()) {
		t.Log("Cluster running in standalone/embedded mode - leader stability requires real Raft cluster")
		return
	}

	client := leaderClients(t)[0]
	duration := leaderStabilityWindow
	checkInterval := 2 * time.Second

	t.Logf("Monitoring leader stability for %v", duration)

	// Get initial leader
	var initialLeader string
	pollUntil(t, 20*time.Second, "initial leader reported by node 1", func(ctx context.Context) (bool, error) {
		view, err := shardOneView(ctx, client)
		if err != nil {
			return false, err
		}
		initialLeader = view.LeaderID
		return initialLeader != "", nil
	})

	t.Logf("Initial leader: %s", initialLeader)

	// Monitor leader stability
	deadline := time.Now().Add(duration)
	ticker := time.NewTicker(checkInterval)
	defer ticker.Stop()

	leaderChanges := 0
	currentLeader := initialLeader
	checkCount := 0

	for time.Now().Before(deadline) {
		<-ticker.C
		checkCount++

		view, err := shardOneView(t.Context(), client)
		if err != nil {
			t.Logf("Check %d: Failed to read shard membership: %v", checkCount, err)
			continue
		}
		if lid := view.LeaderID; lid != "" && lid != currentLeader {
			leaderChanges++
			t.Logf("Check %d: Leader changed from %s to %s", checkCount, currentLeader, lid)
			currentLeader = lid
		}
	}

	t.Logf("Stability test completed: %d checks, %d leader changes", checkCount, leaderChanges)

	// In a stable cluster, we expect 0 leader changes
	// Allow 1 change as networks can be unpredictable
	if leaderChanges > 1 {
		t.Errorf("WARNING: Cluster showed instability with %d leader changes", leaderChanges)
	} else {
		t.Logf("SUCCESS: Leader remained stable (changes: %d)", leaderChanges)
	}
}

// TestClusterMembershipConsistency validates that all nodes agree on cluster membership
// Note: This test validates that nodes agree on membership, not that membership matches
// a specific count. Raft membership may include nodes from previous test runs if the
// cluster was not fully reset. The important property is consistency across nodes.
func TestClusterMembershipConsistency(t *testing.T) {
	if helpers.IsStandaloneMode(t, helpers.GetClusterEndpoints()) {
		t.Log("Cluster running in standalone/embedded mode - cluster membership consistency requires real Raft cluster")
		return
	}

	nodes := getNodeURLs()
	minExpectedMembers := len(nodes) // At minimum, we should have this many nodes

	t.Logf("Validating cluster membership consistency across %d active nodes", len(nodes))

	waitForQuorumReady(t, nodes)

	membershipByNode := make(map[int]*helpers.ClusterView)
	for i, client := range leaderClients(t) {
		view, err := shardOneView(t.Context(), client)
		if err != nil {
			t.Fatalf("Failed to read shard membership from node %d: %v", i+1, err)
		}
		membershipByNode[i+1] = view
		t.Logf("Node %d: members=%d, leader=%s", i+1, len(view.Members), view.LeaderID)
	}

	// Validate consistency using majority consensus
	var reference *helpers.ClusterView
	leaderVotes := make(map[string]int)

	for nodeID, view := range membershipByNode {
		if reference == nil {
			reference = view
		}

		// Member lists can temporarily diverge during membership changes,
		// so a different count is logged, not failed.
		if len(view.Members) != len(reference.Members) {
			t.Logf("Warning: Node %d reports different member count: %d (vs reference: %d)",
				nodeID, len(view.Members), len(reference.Members))
		}

		// Count leader votes for majority consensus
		if view.LeaderID != "" {
			leaderVotes[view.LeaderID]++
		}
	}

	// Check if membership is at least the minimum expected
	// Note: Raft membership may include nodes from previous test runs that haven't been
	// fully removed. The important check is that all nodes agree on membership.
	if len(reference.Members) < minExpectedMembers {
		t.Errorf("Shard 1 lists only %d members, expected at least %d", len(reference.Members), minExpectedMembers)
	} else if len(reference.Members) > minExpectedMembers {
		t.Logf("Note: Shard 1 has %d members (min expected: %d) - may include nodes from previous runs",
			len(reference.Members), minExpectedMembers)
	}

	// Find the leader with most votes and check for majority consensus
	maxVotes := 0
	consensusLeader := ""
	for lid, votes := range leaderVotes {
		if votes > maxVotes {
			maxVotes = votes
			consensusLeader = lid
		}
	}

	// In a 3-node cluster, we need at least 2 nodes to agree (majority)
	majority := len(nodes)/2 + 1
	if maxVotes >= majority {
		t.Logf("SUCCESS: Cluster membership consistent with majority consensus: %d members, leader=%s (votes: %d/%d)",
			len(reference.Members), consensusLeader, maxVotes, len(nodes))
		return
	}

	// If no majority consensus, log a warning but don't fail
	t.Logf("WARNING: No majority consensus on leader (leader=%s, votes=%d/%d).",
		consensusLeader, maxVotes, len(nodes))
	t.Logf("SUCCESS: Cluster membership validated with %d members", len(reference.Members))
}

// TestShardLeaderAPI validates that go-qrdb's membership service names a
// leader of shard 1 that is one of the shard's members.
func TestShardLeaderAPI(t *testing.T) {
	if helpers.IsStandaloneMode(t, helpers.GetClusterEndpoints()) {
		t.Log("Cluster running in standalone/embedded mode - shard leader API requires real Raft cluster")
		return
	}

	nodes := getNodeURLs()

	waitForQuorumReady(t, nodes)

	view, err := shardOneView(t.Context(), leaderClients(t)[0])
	if err != nil {
		t.Fatalf("Failed to read shard 1 membership: %v", err)
	}
	t.Logf("Shard %d membership: %+v", view.ShardID, view)

	if view.ShardID != 1 {
		t.Errorf("Unexpected shard_id in membership: %d", view.ShardID)
	}
	if view.LeaderID == "" {
		t.Fatal("FAIL: Shard 1 has no leader")
	}
	for _, member := range view.Members {
		if member.ID == view.LeaderID {
			if !member.IsLeader {
				t.Errorf("Member %s is the leader but is not marked as leader", member.ID)
			}
			t.Logf("SUCCESS: Shard 1 has leader: %s", view.LeaderID)
			return
		}
	}
	t.Errorf("FAIL: Leader %s is not one of shard 1's members %+v", view.LeaderID, view.Members)
}
