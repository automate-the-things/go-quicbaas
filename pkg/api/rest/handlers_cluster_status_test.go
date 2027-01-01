//go:build rest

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

package rest

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/logger"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/testutil"
)

// getClusterJSON serves one GET of path on the daemon with the given node ID
// and returns the decoded body, so a test sees which keys the reply carries.
func getClusterJSON(t *testing.T, nodeID uint64, path string, status *service.ClusterStatusResponse) map[string]any {
	t.Helper()
	log, err := logger.New(logger.LogConfig{Level: "error", Format: "json", Output: "stdout"})
	require.NoError(t, err)
	mockSvc := testutil.NewMockQuicBaaS()
	mockSvc.On("ClusterStatus", mock.Anything, mock.Anything).Return(status, nil).Once()

	cfg := DefaultConfig()
	cfg.NodeID = nodeID
	srv, err := NewServer(mockSvc, cfg, log)
	require.NoError(t, err)
	defer srv.Close()

	w := httptest.NewRecorder()
	srv.GetRouter().ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
	require.Equal(t, http.StatusOK, w.Code)

	var body map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&body))
	return body
}

// firstShard returns the first shard of a cluster status or shards reply.
func firstShard(t *testing.T, body map[string]any) map[string]any {
	t.Helper()
	shards, ok := body["shards"].([]any)
	require.True(t, ok, "shards must be a list")
	require.NotEmpty(t, shards)
	shard, ok := shards[0].(map[string]any)
	require.True(t, ok, "a shard must be an object")
	return shard
}

// threeMemberStatus is a cluster of three nodes led by leaderID. The nodes are
// listed out of ID order, as the service gives no order.
func threeMemberStatus(leaderID uint64) *service.ClusterStatusResponse {
	return &service.ClusterStatusResponse{
		ClusterID: "quicbaas",
		Nodes: []*service.NodeInfo{
			{NodeID: 3, Address: "node3:63001", IsLeader: leaderID == 3, HealthStatus: service.HealthStatusHealthy},
			{NodeID: 1, Address: "node1:63001", IsLeader: leaderID == 1, HealthStatus: service.HealthStatusHealthy},
			{NodeID: 2, Address: "node2:63001", IsLeader: leaderID == 2, HealthStatus: service.HealthStatusHealthy},
		},
		Shards: []*service.ShardInfo{
			{ShardID: 1, LeaderID: leaderID, Replicas: []uint64{1, 2, 3}, Status: service.HealthStatusHealthy},
		},
	}
}

// TestClusterStatus_ThreeMembers asks each of three members for the status:
// each answers with its own ID and Raft address, and only the leader says it
// leads the shard.
func TestClusterStatus_ThreeMembers(t *testing.T) {
	const leaderID = 2
	for nodeID := uint64(1); nodeID <= 3; nodeID++ {
		t.Run(fmt.Sprintf("node %d", nodeID), func(t *testing.T) {
			body := getClusterJSON(t, nodeID, "/api/v1/cluster/status", threeMemberStatus(leaderID))
			assert.EqualValues(t, nodeID, body["node_id"])
			assert.Equal(t, fmt.Sprintf("node%d:63001", nodeID), body["raft_address"])
			assert.Equal(t, "2", body["leader_id"])
			assert.Equal(t, nodeID == leaderID, firstShard(t, body)["is_leader"])

			shards := getClusterJSON(t, nodeID, "/api/v1/cluster/shards", threeMemberStatus(leaderID))
			assert.Equal(t, nodeID == leaderID, firstShard(t, shards)["is_leader"])
		})
	}
}

// TestClusterStatus_UnknownValuesLeftOut checks that a value the service does
// not have is absent from the reply.
func TestClusterStatus_UnknownValuesLeftOut(t *testing.T) {
	t.Run("no elected leader", func(t *testing.T) {
		for _, path := range []string{"/api/v1/cluster/status", "/api/v1/cluster/shards"} {
			body := getClusterJSON(t, 1, path, threeMemberStatus(0))
			assert.NotContains(t, firstShard(t, body), "is_leader", path)
		}
	})

	t.Run("no nodes", func(t *testing.T) {
		body := getClusterJSON(t, 1, "/api/v1/cluster/status", &service.ClusterStatusResponse{})
		assert.EqualValues(t, 1, body["node_id"])
		assert.NotContains(t, body, "raft_address")
	})

	t.Run("node without an address", func(t *testing.T) {
		status := threeMemberStatus(1)
		status.Nodes[1].Address = ""
		body := getClusterJSON(t, 1, "/api/v1/cluster/status", status)
		assert.NotContains(t, body, "raft_address")
	})
}
