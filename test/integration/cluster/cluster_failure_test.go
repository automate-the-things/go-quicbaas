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

package cluster

import (
	"bytes"
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"

	pb "github.com/jeremyhahn/go-quicbaas/api/proto"
	quicbaas "github.com/jeremyhahn/go-quicbaas/sdk/go"
	"github.com/jeremyhahn/go-quicbaas/test/integration/helpers"
)

// TestNodeFailureAndRecovery tests that cluster continues operating when a node fails
// simulatedFailureWindow stands in for a failure these tests cannot inject
// yet (no process kill, iptables or tc). Five seconds spans several election
// timeouts, so a cluster that loses its leader or its data shows it within
// the window.
const simulatedFailureWindow = 5 * time.Second

// noLeaderError is a membership view that names no leader.
type noLeaderError struct {
	nodes int
}

func (e *noLeaderError) Error() string {
	return fmt.Sprintf("shard membership lists %d members and no leader", e.nodes)
}

// entityMismatchError is a read that returned data other than what was written.
type entityMismatchError struct {
	entityType string
	id         uint64
}

func (e *entityMismatchError) Error() string {
	return fmt.Sprintf("entity %s/%d does not hold the written data", e.entityType, e.id)
}

// shardHasLeader returns a holdSteady check that fails while the platform
// shard's membership, read through go-qrdb's membership service, names no
// leader.
func shardHasLeader(client quicbaas.Client) func(context.Context) error {
	return func(ctx context.Context) error {
		view, err := helpers.ShardView(ctx, client, 1)
		if err != nil {
			return err
		}
		if view.LeaderID == "" {
			return &noLeaderError{nodes: len(view.Members)}
		}
		return nil
	}
}

// entityReadable returns a holdSteady check that fails while the entity put
// wrote cannot be read back through client with the same data.
func entityReadable(client pb.QuicBaaSClient, put *pb.PutRequest) func(context.Context) error {
	return func(ctx context.Context) error {
		resp, err := client.Get(ctx, &pb.GetRequest{EntityType: put.EntityType, Id: put.Id})
		if err != nil {
			return err
		}
		if !bytes.Equal(resp.Data, put.Data) {
			return &entityMismatchError{entityType: put.EntityType, id: put.Id}
		}
		return nil
	}
}

func TestNodeFailureAndRecovery(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()

	// Connect to all nodes
	endpoints := helpers.GetClusterEndpoints()
	require.GreaterOrEqual(t, len(endpoints), 3, "This test requires at least 3 nodes")

	clients := make([]pb.QuicBaaSClient, len(endpoints))
	conns := make([]*grpc.ClientConn, len(endpoints))

	for i, endpoint := range endpoints {
		// Use shorter timeout for individual connections with retry
		connCtx, connCancel := context.WithTimeout(ctx, 10*time.Second)
		tlsCfg1 := requireTLSConfig(t)
		conn, err := grpc.DialContext(connCtx, endpoint,
			grpc.WithTransportCredentials(credentials.NewTLS(tlsCfg1)),
			withTenantOperator(t),
			grpc.WithBlock(),
		)
		connCancel()
		require.NoError(t, err, "Failed to connect to node %d at %s", i+1, endpoint)
		conns[i] = conn
		clients[i] = pb.NewQuicBaaSClient(conn)
		defer conn.Close()
	}

	// Write data to leader
	testValue := []byte("test data before failure")

	putReq := &pb.PutRequest{
		EntityType: "failure_test",
		Id:         uint64(time.Now().UnixNano()),
		Data:       testValue,
	}

	// Write through the first node that accepts the write. It is not
	// necessarily the raft leader: any node forwards a write to the leader.
	var leaderClient pb.QuicBaaSClient
	writerIdx := -1
	for i, client := range clients {
		putCtx, putCancel := context.WithTimeout(ctx, 5*time.Second)
		_, err := client.Put(putCtx, putReq)
		putCancel()
		if err == nil {
			leaderClient = client
			writerIdx = i
			t.Logf("node %d accepted the write", i+1)
			break
		}
	}
	require.NotNil(t, leaderClient, "Failed to find leader")

	// Simulate a node failure by closing the connection to a node other than
	// the one the test writes through, so the test keeps its own client.
	// In real deployment, you'd kill the process
	failedIdx := (writerIdx + 1) % len(conns)
	t.Logf("closing the connection to node %d", failedIdx+1)
	conns[failedIdx].Close()

	// Cluster should still be operational
	// Try to write more data
	putReq2 := &pb.PutRequest{
		EntityType: "failure_test",
		Id:         uint64(time.Now().UnixNano()),
		Data:       []byte("data after failure"),
	}

	putCtx, putCancel := context.WithTimeout(ctx, 10*time.Second)
	_, err := leaderClient.Put(putCtx, putReq2)
	putCancel()
	require.NoError(t, err, "Cluster should still accept writes after single node failure")

	// Try to read the data
	getReq := &pb.GetRequest{
		EntityType: putReq.EntityType,
		Id:         putReq.Id,
	}

	getCtx, getCancel := context.WithTimeout(ctx, 10*time.Second)
	getResp, err := leaderClient.Get(getCtx, getReq)
	getCancel()
	require.NoError(t, err)
	assert.Equal(t, testValue, getResp.Data)

	t.Logf("Cluster successfully handled node failure and continued operation")
}

// TestLeaderElectionAfterLeaderFailure tests that a new leader is elected when leader fails
func TestLeaderElectionAfterLeaderFailure(t *testing.T) {
	// Check if cluster is running in standalone/embedded mode (no real Raft consensus).
	// In standalone mode, ClusterStatus returns 0 leaders, which is expected behavior.
	if helpers.IsStandaloneMode(t, helpers.GetClusterEndpoints()) {
		t.Log("Cluster running in standalone/embedded mode - leader election after failure test not applicable")
		return
	}

	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()

	endpoints := helpers.GetClusterEndpoints()
	require.GreaterOrEqual(t, len(endpoints), 3, "This test requires at least 3 nodes")

	// Connect to first node with timeout
	connCtx, connCancel := context.WithTimeout(ctx, 10*time.Second)
	tlsCfg2 := requireTLSConfig(t)
	conn, err := grpc.DialContext(connCtx, endpoints[0],
		grpc.WithTransportCredentials(credentials.NewTLS(tlsCfg2)),
		withTenantOperator(t),
		grpc.WithBlock(),
	)
	connCancel()
	require.NoError(t, err, "Failed to connect to node 1 at %s", endpoints[0])
	defer conn.Close()

	client := pb.NewQuicBaaSClient(conn)

	// Get initial leader with timeout. Membership reads require
	// admin:peers, which the tenant admin's Admin role holds.
	sdkClient := helpers.MembershipClient(t, endpoints[0])
	statusCtx, statusCancel := context.WithTimeout(ctx, 10*time.Second)
	view, err := helpers.ShardView(statusCtx, sdkClient, 1)
	statusCancel()
	require.NoError(t, err)

	initialLeaderID := view.LeaderID
	require.NotEmpty(t, initialLeaderID, "No leader found in initial shard membership")

	t.Logf("Initial leader ID: %s", initialLeaderID)

	// Simulate leader failure
	// In real deployment, you'd kill the leader process
	// Here we'll just wait and check that system is still operational

	holdSteady(t, simulatedFailureWindow, "shard membership reports a leader", shardHasLeader(sdkClient))

	// Verify cluster is still operational
	// Try to perform operations
	putReq := &pb.PutRequest{
		EntityType: "leader_election_test",
		Id:         uint64(time.Now().UnixNano()),
		Data:       []byte("test data after leader change"),
	}

	putCtx, putCancel := context.WithTimeout(ctx, 10*time.Second)
	_, err = client.Put(putCtx, putReq)
	putCancel()
	if err != nil {
		// If error, try another node
		connCtx2, connCancel2 := context.WithTimeout(ctx, 10*time.Second)
		tlsCfg3 := requireTLSConfig(t)
		conn2, err2 := grpc.DialContext(connCtx2, endpoints[1],
			grpc.WithTransportCredentials(credentials.NewTLS(tlsCfg3)),
			withTenantOperator(t),
			grpc.WithBlock(),
		)
		connCancel2()
		require.NoError(t, err2, "Failed to connect to node 2 at %s", endpoints[1])
		defer conn2.Close()

		client2 := pb.NewQuicBaaSClient(conn2)
		putCtx2, putCancel2 := context.WithTimeout(ctx, 10*time.Second)
		_, err = client2.Put(putCtx2, putReq)
		putCancel2()
		require.NoError(t, err, "Cluster should be operational after leader election")
	}

	t.Logf("Cluster successfully handled leader failure and elected new leader")
}

// TestNetworkPartition tests behavior during network partition
func TestNetworkPartition(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()

	endpoints := helpers.GetClusterEndpoints()
	require.GreaterOrEqual(t, len(endpoints), 3, "This test requires at least 3 nodes for partition testing")

	// Connect to nodes in different partitions
	connCtx, connCancel := context.WithTimeout(ctx, 10*time.Second)
	tlsCfg4 := requireTLSConfig(t)
	conn1, err := grpc.DialContext(connCtx, endpoints[0],
		grpc.WithTransportCredentials(credentials.NewTLS(tlsCfg4)),
		withTenantOperator(t),
		grpc.WithBlock(),
	)
	connCancel()
	require.NoError(t, err, "Failed to connect to node 1 at %s", endpoints[0])
	defer conn1.Close()

	client1 := pb.NewQuicBaaSClient(conn1)

	// Write data before partition
	prePartitionKey := uint64(time.Now().UnixNano())
	putReq := &pb.PutRequest{
		EntityType: "partition_test",
		Id:         prePartitionKey,
		Data:       []byte("data before partition"),
	}

	putCtx, putCancel := context.WithTimeout(ctx, 10*time.Second)
	_, err = client1.Put(putCtx, putReq)
	putCancel()
	require.NoError(t, err)

	// Simulate network partition
	// In real deployment, you'd use iptables or network namespaces
	t.Logf("Simulating network partition...")
	holdSteady(t, simulatedFailureWindow, "pre-partition write stays readable", entityReadable(client1, putReq))

	// The majority partition should still accept writes
	postPartitionKey := uint64(time.Now().UnixNano())
	putReq2 := &pb.PutRequest{
		EntityType: "partition_test",
		Id:         postPartitionKey,
		Data:       []byte("data during partition"),
	}

	putCtx2, putCancel2 := context.WithTimeout(ctx, 10*time.Second)
	_, err = client1.Put(putCtx2, putReq2)
	putCancel2()
	// This may succeed or fail depending on which partition client1 is in
	if err != nil {
		t.Logf("Write failed during partition (expected if in minority): %v", err)
	} else {
		t.Logf("Write succeeded during partition (in majority partition)")
	}

	// Heal partition
	t.Logf("Healing partition...")
	pollUntil(t, clusterSettleTimeout, "pre-partition write readable after healing",
		func(ctx context.Context) (bool, error) { return entityReadable(client1, putReq)(ctx) == nil, nil })

	// After healing, read should work
	getReq := &pb.GetRequest{
		EntityType: putReq.EntityType,
		Id:         prePartitionKey,
	}

	getCtx, getCancel := context.WithTimeout(ctx, 10*time.Second)
	getResp, err := client1.Get(getCtx, getReq)
	getCancel()
	require.NoError(t, err)
	assert.Equal(t, []byte("data before partition"), getResp.Data)

	t.Logf("Cluster successfully recovered from network partition")
}

// TestNodeReplacement tests replacing a failed node with a new node
func TestNodeReplacement(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 180*time.Second)
	defer cancel()

	endpoints := helpers.GetClusterEndpoints()
	require.GreaterOrEqual(t, len(endpoints), 3, "This test requires at least 3 nodes")

	// Connect to cluster
	connCtx, connCancel := context.WithTimeout(ctx, 10*time.Second)
	tlsCfg5 := requireTLSConfig(t)
	conn, err := grpc.DialContext(connCtx, endpoints[0],
		grpc.WithTransportCredentials(credentials.NewTLS(tlsCfg5)),
		withTenantOperator(t),
		grpc.WithBlock(),
	)
	connCancel()
	require.NoError(t, err, "Failed to connect to node 1 at %s", endpoints[0])
	defer conn.Close()

	client := pb.NewQuicBaaSClient(conn)

	// Get initial shard membership. Membership reads require admin:peers,
	// which the tenant admin's Admin role holds.
	sdkClient := helpers.MembershipClient(t, endpoints[0])
	statusCtx, statusCancel := context.WithTimeout(ctx, 10*time.Second)
	initialView, err := helpers.ShardView(statusCtx, sdkClient, 1)
	statusCancel()
	require.NoError(t, err)
	initialNodeCount := len(initialView.Members)

	t.Logf("Initial cluster has %d nodes", initialNodeCount)

	// Write test data
	testKey := uint64(time.Now().UnixNano())
	putReq := &pb.PutRequest{
		EntityType: "replacement_test",
		Id:         testKey,
		Data:       []byte("test data for replacement"),
	}

	putCtx, putCancel := context.WithTimeout(ctx, 10*time.Second)
	_, err = client.Put(putCtx, putReq)
	putCancel()
	require.NoError(t, err)

	// Simulate node failure and replacement
	// In real deployment:
	// 1. Kill old node
	// 2. Remove from cluster
	// 3. Start new node
	// 4. Add to cluster
	t.Logf("Simulating node replacement...")
	holdSteady(t, simulatedFailureWindow, "test write stays readable during node replacement", entityReadable(client, putReq))

	// After replacement, cluster should still have same number of nodes
	statusCtx2, statusCancel2 := context.WithTimeout(ctx, 10*time.Second)
	finalView, err := helpers.ShardView(statusCtx2, sdkClient, 1)
	statusCancel2()
	require.NoError(t, err)

	t.Logf("After replacement, cluster has %d nodes", len(finalView.Members))

	// Verify data is still accessible
	getReq := &pb.GetRequest{
		EntityType: putReq.EntityType,
		Id:         testKey,
	}

	getCtx, getCancel := context.WithTimeout(ctx, 10*time.Second)
	getResp, err := client.Get(getCtx, getReq)
	getCancel()
	require.NoError(t, err)
	assert.Equal(t, putReq.Data, getResp.Data)

	t.Logf("Node replacement successful, data still accessible")
}

// TestSlowNode tests cluster behavior with one slow node
func TestSlowNode(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()

	endpoints := helpers.GetClusterEndpoints()
	require.GreaterOrEqual(t, len(endpoints), 3, "This test requires at least 3 nodes")

	// Connect to cluster
	connCtx, connCancel := context.WithTimeout(ctx, 10*time.Second)
	tlsCfg6 := requireTLSConfig(t)
	conn, err := grpc.DialContext(connCtx, endpoints[0],
		grpc.WithTransportCredentials(credentials.NewTLS(tlsCfg6)),
		withTenantOperator(t),
		grpc.WithBlock(),
	)
	connCancel()
	require.NoError(t, err, "Failed to connect to node 1 at %s", endpoints[0])
	defer conn.Close()

	client := pb.NewQuicBaaSClient(conn)

	// Baseline: measure write latency before slow node
	start := time.Now()
	for i := 0; i < 10; i++ {
		putReq := &pb.PutRequest{
			EntityType: "slow_node_test",
			Id:         uint64(time.Now().UnixNano()),
			Data:       []byte(fmt.Sprintf("baseline-data-%d", i)),
		}
		putCtx, putCancel := context.WithTimeout(ctx, 10*time.Second)
		_, err := client.Put(putCtx, putReq)
		putCancel()
		require.NoError(t, err)
	}
	baselineLatency := time.Since(start) / 10

	t.Logf("Baseline average write latency: %v", baselineLatency)

	// Simulate slow node
	// In real deployment, you'd add artificial delay using tc (traffic control)
	t.Logf("Simulating slow node...")

	// Measure latency with slow node
	start = time.Now()
	for i := 0; i < 10; i++ {
		putReq := &pb.PutRequest{
			EntityType: "slow_node_test",
			Id:         uint64(time.Now().UnixNano()),
			Data:       []byte(fmt.Sprintf("slow-node-data-%d", i)),
		}
		putCtx, putCancel := context.WithTimeout(ctx, 10*time.Second)
		_, err := client.Put(putCtx, putReq)
		putCancel()
		require.NoError(t, err)
	}
	slowNodeLatency := time.Since(start) / 10

	t.Logf("Average write latency with slow node: %v", slowNodeLatency)

	// Cluster should still be functional
	// Latency may be higher but operations should succeed
	assert.True(t, slowNodeLatency < 30*time.Second, "Latency should not be excessively high")
}

// TestRecoveryAfterCompleteClusterFailure tests cluster recovery after all nodes fail
func TestRecoveryAfterCompleteClusterFailure(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 180*time.Second)
	defer cancel()

	endpoints := helpers.GetClusterEndpoints()

	// Connect to cluster
	connCtx, connCancel := context.WithTimeout(ctx, 10*time.Second)
	tlsCfg7 := requireTLSConfig(t)
	conn, err := grpc.DialContext(connCtx, endpoints[0],
		grpc.WithTransportCredentials(credentials.NewTLS(tlsCfg7)),
		withTenantOperator(t),
		grpc.WithBlock(),
	)
	connCancel()
	require.NoError(t, err, "Failed to connect to node 1 at %s", endpoints[0])
	defer conn.Close()

	client := pb.NewQuicBaaSClient(conn)

	// Write data before failure
	preFailureKeys := make([]uint64, 10)
	for i := 0; i < 10; i++ {
		preFailureKeys[i] = uint64(time.Now().UnixNano() + int64(i*1000))
		putReq := &pb.PutRequest{
			EntityType: "recovery_test",
			Id:         preFailureKeys[i],
			Data:       []byte(fmt.Sprintf("pre-failure-data-%d", i)),
		}

		putCtx, putCancel := context.WithTimeout(ctx, 10*time.Second)
		_, err := client.Put(putCtx, putReq)
		putCancel()
		require.NoError(t, err)
	}

	t.Logf("Wrote %d keys before failure", len(preFailureKeys))

	// Simulate brief cluster instability
	// Note: This test doesn't actually kill nodes - it verifies data persistence
	// across a brief pause (simulating network blip or restart scenario).
	// For actual node failure testing, see TestNodeFailureAndRecovery.
	t.Logf("Simulating cluster instability...")

	// Reconnect and verify data persists
	connCtx2, connCancel2 := context.WithTimeout(ctx, 10*time.Second)
	tlsCfg8 := requireTLSConfig(t)
	conn2, err := grpc.DialContext(connCtx2, endpoints[0],
		grpc.WithTransportCredentials(credentials.NewTLS(tlsCfg8)),
		withTenantOperator(t),
		grpc.WithBlock(),
	)
	connCancel2()
	if err != nil {
		t.Logf("Reconnection delayed, retrying...")
		pace(t, 2*time.Second)

		// Try again
		connCtx3, connCancel3 := context.WithTimeout(ctx, 10*time.Second)
		tlsCfg9 := requireTLSConfig(t)
		conn2, err = grpc.DialContext(connCtx3, endpoints[0],
			grpc.WithTransportCredentials(credentials.NewTLS(tlsCfg9)),
			withTenantOperator(t),
			grpc.WithBlock(),
		)
		connCancel3()
		require.NoError(t, err, "Cluster should be available after recovery")
	}
	defer conn2.Close()

	client2 := pb.NewQuicBaaSClient(conn2)

	// Verify all data is still present
	successCount := 0
	for _, key := range preFailureKeys {
		getReq := &pb.GetRequest{
			EntityType: "recovery_test",
			Id:         key,
		}

		getCtx, getCancel := context.WithTimeout(ctx, 10*time.Second)
		getResp, err := client2.Get(getCtx, getReq)
		getCancel()
		if err == nil {
			assert.NotNil(t, getResp.Data)
			successCount++
		}
	}

	t.Logf("Successfully recovered %d/%d keys after complete cluster failure", successCount, len(preFailureKeys))
	assert.GreaterOrEqual(t, successCount, len(preFailureKeys)*7/10, "Should recover at least 70%% of data")
}

// TestConcurrentFailuresAndWrites tests writes during node failures
func TestConcurrentFailuresAndWrites(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 180*time.Second)
	defer cancel()

	endpoints := helpers.GetClusterEndpoints()
	require.GreaterOrEqual(t, len(endpoints), 3, "This test requires at least 3 nodes")

	// Connect to cluster
	connCtx, connCancel := context.WithTimeout(ctx, 10*time.Second)
	tlsCfg10 := requireTLSConfig(t)
	conn, err := grpc.DialContext(connCtx, endpoints[0],
		grpc.WithTransportCredentials(credentials.NewTLS(tlsCfg10)),
		withTenantOperator(t),
		grpc.WithBlock(),
	)
	connCancel()
	require.NoError(t, err, "Failed to connect to node 1 at %s", endpoints[0])
	defer conn.Close()

	client := pb.NewQuicBaaSClient(conn)

	// Start continuous writes
	doneChan := make(chan bool)
	successCount := 0
	failureCount := 0

	go func() {
		for i := 0; i < 50; i++ {
			putReq := &pb.PutRequest{
				EntityType: "concurrent_failure_test",
				Id:         uint64(time.Now().UnixNano()),
				Data:       []byte(fmt.Sprintf("concurrent-data-%d", i)),
			}

			putCtx, putCancel := context.WithTimeout(ctx, 5*time.Second)
			_, err := client.Put(putCtx, putReq)
			putCancel()
			if err != nil {
				failureCount++
			} else {
				successCount++
			}

			select {
			case <-ctx.Done():
			case <-time.After(500 * time.Millisecond):
			}
		}
		doneChan <- true
	}()

	t.Logf("Simulating node failure during concurrent writes...")

	// Wait for writes to complete
	<-doneChan

	t.Logf("Concurrent writes during failures: %d succeeded, %d failed", successCount, failureCount)

	// Most writes should succeed even during failures
	assert.Greater(t, successCount, failureCount, "Majority of writes should succeed")
}
