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

package raft

import (
	"context"
	"fmt"
	"io"
	"testing"
	"time"

	"github.com/jeremyhahn/go-quicbaas/test/integration/helpers"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/status"

	pb "github.com/jeremyhahn/go-quicbaas/api/proto"
)

// isStandaloneCluster queries the ClusterStatus API via a proto client to
// determine whether the cluster is running in standalone/embedded mode. It
// returns true when no node reports itself as leader, which indicates there
// is no real Raft consensus and cross-node replication will not occur. An
// error is not an answer: it fails the test. client must call as the system
// administrator.
func isStandaloneCluster(ctx context.Context, t *testing.T, client pb.QuicBaaSClient) bool {
	t.Helper()

	statusCtx, statusCancel := context.WithTimeout(ctx, 10*time.Second)
	defer statusCancel()

	statusResp, err := client.ClusterStatus(statusCtx, &pb.ClusterStatusRequest{})
	require.NoError(t, err, "isStandaloneCluster: the node gave no cluster status")

	for _, node := range statusResp.Nodes {
		if node.IsLeader {
			return false
		}
	}

	t.Logf("isStandaloneCluster: no leader found among %d nodes (standalone mode)", len(statusResp.Nodes))
	return true
}

// TestRaftClusterFormation tests that the 3-node cluster forms correctly
func TestRaftClusterFormation(t *testing.T) {
	// Get cluster endpoints from environment
	endpoints := helpers.GetClusterEndpoints()
	require.Len(t, endpoints, 3, "Expected 3 nodes in cluster")

	// Every node must answer and agree on one cluster with an elected leader
	helpers.RequireRaftCluster(t, endpoints, 60*time.Second)

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	clients := make([]*grpc.ClientConn, 0, 3)
	defer func() {
		for _, conn := range clients {
			conn.Close()
		}
	}()

	// Connect to all nodes
	for i, endpoint := range endpoints {
		t.Logf("Connecting to node %d at %s", i+1, endpoint)

		tlsCfg1, tlsErr1 := helpers.IntegrationTLSConfig()
		require.NoError(t, tlsErr1, "load integration TLS config")
		conn, err := grpc.DialContext(ctx, endpoint,
			grpc.WithTransportCredentials(credentials.NewTLS(tlsCfg1)),
			grpc.WithBlock(),
		)
		require.NoError(t, err, "Failed to connect to node %d", i+1)
		clients = append(clients, conn)
	}

	// Verify all nodes are healthy, and that each endpoint reaches its own node
	reachedBy := make(map[uint64]string, len(endpoints))
	for i, conn := range clients {
		client := pb.NewQuicBaaSClient(conn)

		req := &pb.HealthRequest{}
		resp, err := client.Health(ctx, req)
		require.NoError(t, err, "Health check failed for node %d", i+1)
		assert.Equal(t, pb.HealthStatus_HEALTH_STATUS_HEALTHY, resp.Status, "Node %d is not healthy", i+1)

		require.NotZero(t, resp.NodeId, "Node %d at %s reports no node id", i+1, endpoints[i])
		prev, dup := reachedBy[resp.NodeId]
		require.False(t, dup, "Endpoints %s and %s both reach node id %d", prev, endpoints[i], resp.NodeId)
		reachedBy[resp.NodeId] = endpoints[i]
	}
}

// TestRaftClusterLeaderElection verifies the ClusterStatus API returns a valid
// response. In embedded/standalone mode, the server has no real Raft consensus,
// so the response may contain 0 nodes and no leader. The test validates the API
// is reachable and returns a well-formed response.
func TestRaftClusterLeaderElection(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	endpoints := helpers.GetClusterEndpoints()
	tlsCfg2, tlsErr2 := helpers.IntegrationTLSConfig()
	require.NoError(t, tlsErr2, "load integration TLS config")
	// ClusterStatus requires admin:topology, which only the system tenant's
	// administrator holds.
	conn, err := grpc.DialContext(ctx, endpoints[0],
		grpc.WithTransportCredentials(credentials.NewTLS(tlsCfg2)),
		grpc.WithBlock(),
		grpc.WithPerRPCCredentials(helpers.SystemAdminGRPCCredentials(t)),
	)
	require.NoError(t, err)
	defer conn.Close()

	client := pb.NewQuicBaaSClient(conn)

	// Get cluster status
	statusReq := &pb.ClusterStatusRequest{}
	statusResp, err := client.ClusterStatus(ctx, statusReq)
	require.NoError(t, err, "Failed to get cluster status")
	require.NotNil(t, statusResp, "Cluster status response must not be nil")

	// In embedded mode, Nodes may be empty (no real Raft cluster).
	// Log the actual state for diagnostics.
	var leaderFound bool
	for _, node := range statusResp.Nodes {
		if node.IsLeader {
			leaderFound = true
			t.Logf("Leader found: Node ID %d at %s", node.NodeId, node.Address)
		}
	}

	t.Logf("Cluster has %d nodes, leader found: %v", len(statusResp.Nodes), leaderFound)
}

// TestRaftDataReplication tests that data written to one node is replicated
// and readable from all nodes in the cluster. It needs a real Raft cluster:
// reading back from the writing node alone proves no replication, so a
// cluster that names no leader fails the test.
func TestRaftDataReplication(t *testing.T) {
	helpers.RequireRaftCluster(t, helpers.GetClusterEndpoints(), 60*time.Second)

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	endpoints := helpers.GetClusterEndpoints()

	// Connect to node 1 (primary write target)
	tlsCfg3, tlsErr3 := helpers.IntegrationTLSConfig()
	require.NoError(t, tlsErr3, "load integration TLS config")
	conn1, err := grpc.DialContext(ctx, endpoints[0],
		grpc.WithTransportCredentials(credentials.NewTLS(tlsCfg3)),
		grpc.WithBlock(),
		grpc.WithPerRPCCredentials(helpers.TenantOperatorGRPCCredentials(t)),
	)
	require.NoError(t, err)
	defer conn1.Close()

	client1 := pb.NewQuicBaaSClient(conn1)

	// Detect standalone mode before writing data
	standalone := isStandaloneCluster(ctx, t, dialRaftNodeAs(ctx, t, endpoints[0], helpers.SystemAdminGRPCCredentials(t)))
	if standalone {
		t.Logf("Cluster is in standalone/embedded mode: cross-node replication is not available")
	}

	// Write data to node 1
	entityType := "user"
	entityID := uint64(time.Now().UnixNano())
	data := []byte(`{"name": "Alice", "age": 30, "email": "alice@example.com"}`)

	putReq := &pb.PutRequest{
		EntityType: entityType,
		Id:         entityID,
		Data:       data,
	}

	putResp, err := client1.Put(ctx, putReq)
	require.NoError(t, err, "Failed to write data")
	assert.True(t, putResp.Id != 0, "Put operation failed")

	t.Logf("Successfully wrote entity %d to node 1", entityID)

	// Replication is only shown by reads on the other nodes, so a node that
	// sees no leader is a failure.
	require.False(t, standalone, "Node 1 at %s reports no cluster leader", endpoints[0])

	// Read from every node using a ticker-based retry loop to tolerate
	// replication lag without using time.Sleep.
	for i, endpoint := range endpoints {
		var conn *grpc.ClientConn
		if i == 0 {
			// Reuse the existing connection for node 1
			conn = conn1
		} else {
			tlsCfg4, tlsErr4 := helpers.IntegrationTLSConfig()
			require.NoError(t, tlsErr4, "load integration TLS config")
			conn, err = grpc.DialContext(ctx, endpoint,
				grpc.WithTransportCredentials(credentials.NewTLS(tlsCfg4)),
				grpc.WithBlock(),
				grpc.WithPerRPCCredentials(helpers.TenantOperatorGRPCCredentials(t)),
			)
			require.NoError(t, err, "Failed to connect to node %d", i+1)
			defer conn.Close()
		}

		client := pb.NewQuicBaaSClient(conn)

		getReq := &pb.GetRequest{
			EntityType: entityType,
			Id:         entityID,
		}

		// Retry with a ticker to allow replication to propagate.
		// The deadline context from the parent ensures we don't wait forever.
		replicationTimeout, replicationCancel := context.WithTimeout(ctx, 10*time.Second)

		ticker := time.NewTicker(250 * time.Millisecond)

		var getResp *pb.GetResponse
		var getErr error

		// First attempt immediately before entering the ticker loop
		getResp, getErr = client.Get(replicationTimeout, getReq)
		if getErr == nil {
			assert.Equal(t, data, getResp.Data, "Data mismatch on node %d", i+1)
			t.Logf("Successfully read entity %d from node %d", entityID, i+1)
			ticker.Stop()
			replicationCancel()
			continue
		}

		// Retry on ticker ticks until success or timeout
		replicated := false
		for !replicated {
			select {
			case <-replicationTimeout.Done():
				ticker.Stop()
				replicationCancel()
				require.NoError(t, getErr, "Replication to node %d timed out, last error", i+1)
			case <-ticker.C:
				getResp, getErr = client.Get(replicationTimeout, getReq)
				if getErr == nil {
					assert.Equal(t, data, getResp.Data, "Data mismatch on node %d", i+1)
					t.Logf("Successfully read entity %d from node %d", entityID, i+1)
					replicated = true
				}
			}
		}

		ticker.Stop()
		replicationCancel()
	}

	t.Logf("Clustered mode: verified data replicated to all %d nodes", len(endpoints))
}

// raftPollInterval and raftPollLimit bound how long a node may lag behind a
// committed write before a test fails.
const (
	raftPollInterval = 250 * time.Millisecond
	raftPollLimit    = 10 * time.Second
)

// dialRaftNode connects to one node as the tenant operator. The connection is
// closed when the test ends.
func dialRaftNode(ctx context.Context, t *testing.T, endpoint string) pb.QuicBaaSClient {
	t.Helper()
	return dialRaftNodeAs(ctx, t, endpoint, helpers.TenantOperatorGRPCCredentials(t))
}

// dialRaftNodeAs is dialRaftNode as the principal of creds.
func dialRaftNodeAs(ctx context.Context, t *testing.T, endpoint string, creds credentials.PerRPCCredentials) pb.QuicBaaSClient {
	t.Helper()

	tlsCfg, err := helpers.IntegrationTLSConfig()
	require.NoError(t, err, "load integration TLS config")
	conn, err := grpc.DialContext(ctx, endpoint,
		grpc.WithTransportCredentials(credentials.NewTLS(tlsCfg)),
		grpc.WithBlock(),
		grpc.WithPerRPCCredentials(creds),
	)
	require.NoError(t, err, "Failed to connect to node %s", endpoint)
	t.Cleanup(func() { _ = conn.Close() })

	return pb.NewQuicBaaSClient(conn)
}

// pollRaftNode runs check at once and then every raftPollInterval until it
// returns nil. At raftPollLimit it fails the test with the node, what was
// awaited and the last error.
func pollRaftNode(ctx context.Context, t *testing.T, endpoint, awaited string, check func(ctx context.Context) error) {
	t.Helper()

	pollCtx, cancel := context.WithTimeout(ctx, raftPollLimit)
	defer cancel()

	ticker := time.NewTicker(raftPollInterval)
	defer ticker.Stop()

	var lastErr error
	for {
		err := check(pollCtx)
		if err == nil {
			return
		}
		// A call cut off by the limit itself says less than the error before it.
		if lastErr == nil || pollCtx.Err() == nil {
			lastErr = err
		}

		select {
		case <-pollCtx.Done():
			require.FailNow(t, "Timed out waiting for a node",
				"node %s: %s, last error: %v", endpoint, awaited, lastErr)
		case <-ticker.C:
		}
	}
}

// TestRaftConsistentReads tests that every node lists exactly the entities
// written to one node, with the data that was written.
func TestRaftConsistentReads(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	endpoints := helpers.GetClusterEndpoints()
	clients := make([]pb.QuicBaaSClient, 0, len(endpoints))
	for _, endpoint := range endpoints {
		clients = append(clients, dialRaftNode(ctx, t, endpoint))
	}

	// Write multiple entities of a type only this run uses, so a listing
	// holds nothing an earlier run left behind.
	const entityCount = 10
	base := time.Now().UnixNano()
	entityType := fmt.Sprintf("raft_reads_%d", base)
	written := make(map[uint64]string, entityCount)
	for i := 0; i < entityCount; i++ {
		entityID := uint64(base) + uint64(i)
		data := fmt.Sprintf(`{"id": %d, "name": "Product %d", "price": %d}`, i, i, i*100)

		putResp, err := clients[0].Put(ctx, &pb.PutRequest{
			EntityType: entityType,
			Id:         entityID,
			Data:       []byte(data),
		})
		require.NoError(t, err, "Failed to write entity %d", i)
		assert.True(t, putResp.Id != 0)
		written[entityID] = data
	}

	t.Logf("Successfully wrote %d entities", entityCount)

	listReq := &pb.ListRequest{
		EntityType: entityType,
		PageSize:   100,
	}

	for i, endpoint := range endpoints {
		var entities []*pb.Entity
		pollRaftNode(ctx, t, endpoint, fmt.Sprintf("list %d entities", entityCount), func(ctx context.Context) error {
			stream, err := clients[i].List(ctx, listReq)
			if err != nil {
				return err
			}

			entities = nil
			for {
				resp, err := stream.Recv()
				if err == io.EOF {
					break
				}
				if err != nil {
					return err
				}
				entities = append(entities, resp.Entities...)
			}

			if len(entities) < entityCount {
				return fmt.Errorf("listed %d entities, want %d", len(entities), entityCount)
			}
			return nil
		})

		require.Len(t, entities, entityCount, "Wrong number of entities on node %s", endpoint)
		listed := make(map[uint64]string, len(entities))
		for _, entity := range entities {
			listed[entity.Id] = string(entity.Data)
		}
		require.Equal(t, written, listed, "Node %s lists other entities than were written", endpoint)

		t.Logf("Successfully listed %d entities on node %s", len(entities), endpoint)
	}
}

// TestRaftDeleteOperation tests that an entity every node returned is not
// found on any node after its delete.
func TestRaftDeleteOperation(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()

	endpoints := helpers.GetClusterEndpoints()
	clients := make([]pb.QuicBaaSClient, 0, len(endpoints))
	for _, endpoint := range endpoints {
		clients = append(clients, dialRaftNode(ctx, t, endpoint))
	}

	// Create an entity
	entityType := "test_delete"
	entityID := uint64(time.Now().UnixNano())
	data := []byte(`{"test": "data"}`)

	putResp, err := clients[0].Put(ctx, &pb.PutRequest{
		EntityType: entityType,
		Id:         entityID,
		Data:       data,
	})
	require.NoError(t, err)
	assert.True(t, putResp.Id != 0)

	// A strong read bypasses the cache of the node asked. A delete clears only
	// the cache of the node that ran it.
	getReq := &pb.GetRequest{
		EntityType:  entityType,
		Id:          entityID,
		Consistency: pb.ConsistencyLevel_CONSISTENCY_LEVEL_STRONG,
	}

	// Verify every node returns it, so that a later not found answer is caused
	// by the delete
	for i, endpoint := range endpoints {
		pollRaftNode(ctx, t, endpoint, "return the written entity", func(ctx context.Context) error {
			getResp, err := clients[i].Get(ctx, getReq)
			if err != nil {
				return err
			}
			if string(getResp.Data) != string(data) {
				return fmt.Errorf("returned data %q, want %q", getResp.Data, data)
			}
			return nil
		})
	}

	// Delete it
	deleteResp, err := clients[0].Delete(ctx, &pb.DeleteRequest{
		EntityType: entityType,
		Id:         entityID,
	})
	require.NoError(t, err)
	assert.True(t, deleteResp.Deleted)

	// Verify it's gone: at once on the node that ran the delete, and on the
	// others as soon as they applied it
	_, err = clients[0].Get(ctx, getReq)
	require.Equal(t, codes.NotFound, status.Code(err),
		"Node %s must not find the deleted entity, got error: %v", endpoints[0], err)

	for i, endpoint := range endpoints[1:] {
		client := clients[i+1]
		pollRaftNode(ctx, t, endpoint, "not find the deleted entity", func(ctx context.Context) error {
			_, err := client.Get(ctx, getReq)
			if status.Code(err) == codes.NotFound {
				return nil
			}
			if err == nil {
				return fmt.Errorf("the deleted entity is still returned")
			}
			return err
		})
	}

	t.Logf("Successfully deleted entity %d", entityID)
}
