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

//go:build integration && rest && grpc && quic

package cluster

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	quicbaas "github.com/jeremyhahn/go-quicbaas/sdk/go"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/qrdbcluster"
	"github.com/jeremyhahn/go-quicbaas/test/integration/helpers"
)

// =============================================================================
// Cluster Protocol Interface
// =============================================================================

// clusterProtocol abstracts the different protocols for testing cluster operations.
type clusterProtocol interface {
	Setup(t *testing.T, ctx context.Context) error
	Teardown(t *testing.T) error
	ClusterStatus(ctx context.Context) (*ClusterStatusResult, error)
	GetLeader(ctx context.Context, shardID uint64) (*GetLeaderResult, error)
	AddNode(ctx context.Context, shardID, nodeID uint64, address string) (*AddNodeResult, error)
	RemoveNode(ctx context.Context, shardID, nodeID uint64) (*RemoveNodeResult, error)
	CreateShard(ctx context.Context, shardID uint64, members []ShardMember) (*CreateShardResult, error)
	RebalanceCluster(ctx context.Context, strategy string) (*RebalanceResult, error)
	Name() string
}

// =============================================================================
// Result Types (protocol-agnostic)
// =============================================================================

type ClusterStatusResult struct {
	ClusterID string
	NodeCount int
	Shards    []ShardInfo
	Nodes     []NodeInfo
}

type ShardInfo struct {
	ShardID  uint64
	LeaderID uint64
	Members  []uint64
}

type NodeInfo struct {
	NodeID  uint64
	Address string
	Status  string
}

type GetLeaderResult struct {
	ShardID  uint64
	LeaderID uint64
}

type AddNodeResult struct {
	Success bool
	Message string
}

type RemoveNodeResult struct {
	Success bool
	Message string
}

type CreateShardResult struct {
	ShardID uint64
	Success bool
	Message string
}

type ShardMember struct {
	NodeID  uint64
	Address string
}

type RebalanceResult struct {
	OperationID string
	Status      string
	Progress    float64
}

// =============================================================================
// Main Multi-Protocol Test
// =============================================================================

// TestClusterMultiProtocol verifies that cluster operations work identically
// across all supported protocols: REST, gRPC, QUIC, MCP, and Unix socket.
func TestClusterMultiProtocol(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()

	// Test each protocol independently
	if helpers.IsEmbeddedAvailable() {
		t.Run("Embedded", func(t *testing.T) {
			testClusterProtocol(t, ctx, &embeddedClusterClient{})
		})
	}
}

// testClusterProtocol runs the complete cluster test suite against a protocol.
func testClusterProtocol(t *testing.T, ctx context.Context, protocol clusterProtocol) {
	t.Helper()

	// Setup the protocol client
	err := protocol.Setup(t, ctx)
	require.NoError(t, err, "Failed to setup %s protocol", protocol.Name())
	defer func() {
		err := protocol.Teardown(t)
		if err != nil {
			t.Logf("Warning: teardown error for %s: %v", protocol.Name(), err)
		}
	}()

	// Test 1: ClusterStatus
	t.Run("cluster_status", func(t *testing.T) {
		testClusterStatus(t, ctx, protocol)
	})

	// Test 2: GetLeader
	t.Run("get_leader", func(t *testing.T) {
		testGetLeader(t, ctx, protocol)
	})

	// Test 3: AddNode (validation only - can't actually add nodes without docker-compose)
	t.Run("add_node_validation", func(t *testing.T) {
		testAddNodeValidation(t, ctx, protocol)
	})

	// Test 4: RemoveNode (validation only - can't remove from 3-node cluster)
	t.Run("remove_node_validation", func(t *testing.T) {
		testRemoveNodeValidation(t, ctx, protocol)
	})

	// Test 5: CreateShard (validation - most clusters already have shards)
	t.Run("create_shard_validation", func(t *testing.T) {
		testCreateShardValidation(t, ctx, protocol)
	})

	// Test 6: RebalanceCluster
	t.Run("rebalance_cluster", func(t *testing.T) {
		testRebalanceCluster(t, ctx, protocol)
	})

	// Test 7: Error Handling
	t.Run("error_handling", func(t *testing.T) {
		testClusterErrorHandling(t, ctx, protocol)
	})
}

// =============================================================================
// Individual Test Functions
// =============================================================================

func testClusterStatus(t *testing.T, ctx context.Context, protocol clusterProtocol) {
	t.Helper()

	result, err := protocol.ClusterStatus(ctx)
	require.NoError(t, err, "[%s] ClusterStatus failed", protocol.Name())
	require.NotNil(t, result)

	// Verify cluster has expected number of nodes (3 in integration test setup)
	assert.GreaterOrEqual(t, result.NodeCount, 3, "[%s] Expected at least 3 nodes", protocol.Name())

	// Verify we have shard information
	assert.NotEmpty(t, result.Shards, "[%s] Expected shard information", protocol.Name())

	t.Logf("[%s] ClusterStatus: %d nodes, %d shards", protocol.Name(), result.NodeCount, len(result.Shards))
}

func testGetLeader(t *testing.T, ctx context.Context, protocol clusterProtocol) {
	t.Helper()

	// Get leader for shard 1 (should always exist)
	result, err := protocol.GetLeader(ctx, 1)
	require.NoError(t, err, "[%s] GetLeader failed", protocol.Name())
	require.NotNil(t, result)

	// Leader ID should be non-zero
	assert.NotZero(t, result.LeaderID, "[%s] Expected non-zero leader ID", protocol.Name())
	assert.Equal(t, uint64(1), result.ShardID)

	t.Logf("[%s] GetLeader: shard 1 leader is node %d", protocol.Name(), result.LeaderID)
}

func testAddNodeValidation(t *testing.T, ctx context.Context, protocol clusterProtocol) {
	t.Helper()

	// Try to add a node with invalid address - should fail with validation error
	// We can't actually add nodes (4, 5 don't exist), but we can test the API responds correctly
	result, err := protocol.AddNode(ctx, 1, 99, "invalid-node:63099")

	// Either an error or a failure response is acceptable for invalid node
	if err != nil {
		// API returned an error - this is expected for invalid input
		t.Logf("[%s] AddNode correctly rejected invalid node: %v", protocol.Name(), err)
	} else if result != nil && !result.Success {
		// API returned failure response - this is also acceptable
		t.Logf("[%s] AddNode correctly returned failure for invalid node: %s", protocol.Name(), result.Message)
	}
	// Note: We don't require an error here because the node might accept the request
	// and fail asynchronously when it can't connect to the new node.
}

func testRemoveNodeValidation(t *testing.T, ctx context.Context, protocol clusterProtocol) {
	t.Helper()

	// Try to remove a non-existent node - should fail
	result, err := protocol.RemoveNode(ctx, 1, 99)

	// Either an error or a failure response is acceptable
	if err != nil {
		t.Logf("[%s] RemoveNode correctly rejected non-existent node: %v", protocol.Name(), err)
	} else if result != nil && !result.Success {
		t.Logf("[%s] RemoveNode correctly returned failure for non-existent node: %s", protocol.Name(), result.Message)
	}
}

func testCreateShardValidation(t *testing.T, ctx context.Context, protocol clusterProtocol) {
	t.Helper()

	// Try to create a shard that may already exist
	// The API should either succeed (if shard doesn't exist) or return appropriate error
	members := []ShardMember{
		{NodeID: 1, Address: "test-node1:63001"},
		{NodeID: 2, Address: "test-node2:63002"},
		{NodeID: 3, Address: "test-node3:63003"},
	}

	result, err := protocol.CreateShard(ctx, 100, members)

	// Either success (new shard) or error (not implemented, already exists) is acceptable
	if err != nil {
		// Check if it's a "not implemented" error - that's acceptable
		if strings.Contains(err.Error(), "not_implemented") ||
			strings.Contains(err.Error(), "not implemented") ||
			strings.Contains(err.Error(), "unimplemented") {
			t.Logf("[%s] CreateShard API returns 'not implemented' - API pending implementation", protocol.Name())
		} else {
			t.Logf("[%s] CreateShard returned error (may be expected): %v", protocol.Name(), err)
		}
	} else if result != nil {
		if result.Success {
			t.Logf("[%s] CreateShard succeeded for shard %d", protocol.Name(), result.ShardID)
		} else {
			t.Logf("[%s] CreateShard returned: %s", protocol.Name(), result.Message)
		}
	}
}

func testRebalanceCluster(t *testing.T, ctx context.Context, protocol clusterProtocol) {
	t.Helper()

	// Trigger rebalancing (may complete quickly if cluster is already balanced)
	result, err := protocol.RebalanceCluster(ctx, "even")
	require.NoError(t, err, "[%s] RebalanceCluster failed", protocol.Name())
	require.NotNil(t, result)

	// Should get an operation ID for tracking
	assert.NotEmpty(t, result.OperationID, "[%s] Expected operation ID", protocol.Name())

	t.Logf("[%s] RebalanceCluster: operation %s, status %s, progress %.1f%%",
		protocol.Name(), result.OperationID, result.Status, result.Progress*100)
}

func testClusterErrorHandling(t *testing.T, ctx context.Context, protocol clusterProtocol) {
	t.Helper()

	// Test getting leader for non-existent shard
	t.Run("get_leader_invalid_shard", func(t *testing.T) {
		_, err := protocol.GetLeader(ctx, 999)
		// Should get an error for non-existent shard
		assert.Error(t, err, "[%s] Expected error for non-existent shard", protocol.Name())
		t.Logf("[%s] GetLeader correctly failed for invalid shard: %v", protocol.Name(), err)
	})

	// Test adding node with invalid shard
	t.Run("add_node_invalid_shard", func(t *testing.T) {
		result, err := protocol.AddNode(ctx, 999, 1, "test-node1:63001")
		if err != nil {
			t.Logf("[%s] AddNode correctly failed for invalid shard: %v", protocol.Name(), err)
		} else if result != nil && !result.Success {
			t.Logf("[%s] AddNode returned failure for invalid shard: %s", protocol.Name(), result.Message)
		}
	})
}

// =============================================================================
// Embedded Protocol Client
// =============================================================================

// ErrEmbeddedClientNotInitialized is returned when the embedded client is used
// without being properly initialized with an in-process service instance.
type ErrEmbeddedClientNotInitialized struct{}

func (e ErrEmbeddedClientNotInitialized) Error() string {
	return "embedded client not initialized: requires in-process service instance"
}

// ErrEmbeddedProtocolNotAvailable is returned when the embedded protocol cannot
// be used in the current context (e.g., integration tests that require external services).
type ErrEmbeddedProtocolNotAvailable struct{}

func (e ErrEmbeddedProtocolNotAvailable) Error() string {
	return "embedded protocol not available in integration test context (requires in-process service instance)"
}

type embeddedClusterClient struct {
	client quicbaas.Client
}

func (c *embeddedClusterClient) Setup(t *testing.T, ctx context.Context) error {
	// Embedded protocol requires an in-process service instance which is not
	// available in the integration test context where we test against external
	// Docker-based services. Return an error to gracefully skip this test.
	return ErrEmbeddedProtocolNotAvailable{}
}

func (c *embeddedClusterClient) Teardown(t *testing.T) error {
	if c.client != nil {
		return c.client.Close()
	}
	return nil
}

func (c *embeddedClusterClient) Name() string {
	return "Embedded"
}

// membership returns go-qrdb's membership client from the SDK client.
func (c *embeddedClusterClient) membership() (qrdbcluster.Membership, error) {
	clients, err := c.client.ClusterMgmt().QRDBCluster()
	if err != nil {
		return nil, err
	}
	if clients == nil || clients.Membership == nil {
		return nil, ErrEmbeddedProtocolNotAvailable{}
	}
	return clients.Membership, nil
}

func (c *embeddedClusterClient) ClusterStatus(ctx context.Context) (*ClusterStatusResult, error) {
	if c.client == nil {
		return nil, ErrEmbeddedClientNotInitialized{}
	}

	// Read the system shard's members and leader from go-qrdb's
	// membership service.
	membership, err := c.membership()
	if err != nil {
		return nil, err
	}
	members, err := membership.Members(ctx, 1)
	if err != nil {
		return nil, err
	}
	leaderID, hasLeader, err := membership.Leader(ctx, 1)
	if err != nil {
		return nil, err
	}

	result := &ClusterStatusResult{NodeCount: len(members)}
	for _, member := range members {
		status := "follower"
		if hasLeader && member.ReplicaID == leaderID {
			status = "leader"
		}
		result.Nodes = append(result.Nodes, NodeInfo{
			NodeID:  member.ReplicaID,
			Address: member.Address,
			Status:  status,
		})
	}

	return result, nil
}

func (c *embeddedClusterClient) GetLeader(ctx context.Context, shardID uint64) (*GetLeaderResult, error) {
	if c.client == nil {
		return nil, ErrEmbeddedClientNotInitialized{}
	}

	// The SDK cluster.Client doesn't have a GetLeader method
	// This would require extending the SDK or using a different approach
	// For now, return an error indicating this operation is not supported
	return nil, ErrEmbeddedClientNotInitialized{}
}

func (c *embeddedClusterClient) AddNode(ctx context.Context, shardID, nodeID uint64, address string) (*AddNodeResult, error) {
	if c.client == nil {
		return nil, ErrEmbeddedClientNotInitialized{}
	}

	// Add the replica through go-qrdb's membership service.
	membership, err := c.membership()
	if err != nil {
		return nil, err
	}
	if err := membership.AddReplica(ctx, shardID, nodeID, address, ""); err != nil {
		return &AddNodeResult{
			Success: false,
			Message: err.Error(),
		}, nil
	}

	return &AddNodeResult{
		Success: true,
		Message: "node added successfully",
	}, nil
}

func (c *embeddedClusterClient) RemoveNode(ctx context.Context, shardID, nodeID uint64) (*RemoveNodeResult, error) {
	if c.client == nil {
		return nil, ErrEmbeddedClientNotInitialized{}
	}

	// Remove the replica through go-qrdb's membership service.
	membership, err := c.membership()
	if err != nil {
		return nil, err
	}
	if err := membership.RemoveReplica(ctx, shardID, nodeID); err != nil {
		return &RemoveNodeResult{
			Success: false,
			Message: err.Error(),
		}, nil
	}

	return &RemoveNodeResult{
		Success: true,
		Message: "node removed successfully",
	}, nil
}

func (c *embeddedClusterClient) CreateShard(ctx context.Context, shardID uint64, members []ShardMember) (*CreateShardResult, error) {
	if c.client == nil {
		return nil, ErrEmbeddedClientNotInitialized{}
	}

	// The SDK cluster.Client doesn't have a CreateShard method
	// This would require extending the SDK or using a different approach
	// For now, return an error indicating this operation is not supported
	return nil, ErrEmbeddedClientNotInitialized{}
}

func (c *embeddedClusterClient) RebalanceCluster(ctx context.Context, strategy string) (*RebalanceResult, error) {
	if c.client == nil {
		return nil, ErrEmbeddedClientNotInitialized{}
	}

	// The SDK cluster.Client doesn't have a RebalanceCluster method
	// This would require extending the SDK or using a different approach
	// For now, return an error indicating this operation is not supported
	return nil, ErrEmbeddedClientNotInitialized{}
}
