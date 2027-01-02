// Copyright (c) 2026 Jeremy Hahn
// Copyright (c) 2026 Automate The Things, LLC
//
// This file is part of go-quicbaas.

package mcp

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/cluster"
)

// clusterToolNames are the cluster tools the daemon registers
// (pkg/api/mcp/tools.go).
var clusterToolNames = []string{"quicbaas_cluster_status", "quicbaas_add_node", "quicbaas_remove_node"}

// singleNodeStatusResult is the quicbaas_cluster_status result a
// single-node daemon returns: service.ClusterStatusResponse in JSON.
func singleNodeStatusResult() map[string]interface{} {
	return map[string]interface{}{
		"cluster_id": "c1",
		"nodes": []interface{}{map[string]interface{}{
			"node_id": 1, "address": "127.0.0.1:63001", "is_leader": true,
			"health_status": 1, "version": "", "uptime_seconds": 5,
		}},
		"shards": []interface{}{map[string]interface{}{
			"shard_id": 1, "leader_id": 1, "replicas": []interface{}{1}, "status": 1, "data_size": 0,
		}},
		"timestamp": 1,
	}
}

// TestClusterClient_MCPSingleNodeStatusAndNodes checks the cluster client
// decodes the single-node daemon's status tool result for Status and Nodes
// instead of rejecting it as an invalid response type.
func TestClusterClient_MCPSingleNodeStatusAndNodes(t *testing.T) {
	var args []map[string]interface{}
	tr, called, done := newMultiToolMCPServer(t, clusterToolNames, func(_ *testing.T, _ string, a map[string]interface{}) map[string]interface{} {
		args = append(args, a)
		return singleNodeStatusResult()
	})
	defer done()
	client := cluster.NewClient(tr)

	status, err := client.Status(context.Background())
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	want := &cluster.ClusterStatus{
		ClusterID: "c1",
		LeaderID:  "1",
		Members:   []cluster.ClusterMember{{ID: "1", Name: "127.0.0.1:63001", Address: "127.0.0.1:63001", IsLeader: true, Healthy: true}},
		Healthy:   true,
		Shards:    []cluster.ClusterShard{{ShardID: 1, LeaderID: 1, Replicas: []uint64{1}}},
	}
	if !reflect.DeepEqual(status, want) {
		t.Fatalf("Status = %+v, want %+v", status, want)
	}

	nodes, err := client.Nodes(context.Background())
	if err != nil {
		t.Fatalf("Nodes: %v", err)
	}
	wantNodes := []cluster.NodeInfo{{ID: "1", Name: "127.0.0.1:63001", Address: "127.0.0.1:63001", State: cluster.NodeStateHealthy}}
	if !reflect.DeepEqual(nodes.Nodes, wantNodes) {
		t.Fatalf("Nodes = %+v, want %+v", nodes.Nodes, wantNodes)
	}

	if got := *called; !reflect.DeepEqual(got, []string{"quicbaas_cluster_status", "quicbaas_cluster_status"}) {
		t.Fatalf("tools called = %v", got)
	}
	for _, a := range args {
		if a["includeDetails"] != true {
			t.Fatalf("status tool arguments = %v, want includeDetails", a)
		}
	}
}

// TestClusterClient_MCPKeepsTheExactNodeID checks a node ID above 2^53 comes
// back with every digit, as a node and as a replica: a rounded one names
// another node.
func TestClusterClient_MCPKeepsTheExactNodeID(t *testing.T) {
	const nodeID uint64 = 9007199254740993
	tr, _, done := newMultiToolMCPServer(t, clusterToolNames, func(*testing.T, string, map[string]interface{}) map[string]interface{} {
		return map[string]interface{}{
			"nodes": []interface{}{map[string]interface{}{
				"node_id": nodeID, "address": "127.0.0.1:63001", "is_leader": true, "health_status": 1,
			}},
			"shards": []interface{}{map[string]interface{}{
				"shard_id": 1, "leader_id": nodeID, "replicas": []interface{}{nodeID},
			}},
		}
	})
	defer done()
	client := cluster.NewClient(tr)

	status, err := client.Status(context.Background())
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	if want := "9007199254740993"; len(status.Members) != 1 || status.Members[0].ID != want || status.LeaderID != want {
		t.Errorf("Status members = %+v, leader = %s, want node %s", status.Members, status.LeaderID, want)
	}
	wantShards := []cluster.ClusterShard{{ShardID: 1, LeaderID: nodeID, Replicas: []uint64{nodeID}}}
	if !reflect.DeepEqual(status.Shards, wantShards) {
		t.Errorf("Status shards = %+v, want %+v", status.Shards, wantShards)
	}

	nodes, err := client.Nodes(context.Background())
	if err != nil {
		t.Fatalf("Nodes: %v", err)
	}
	if len(nodes.Nodes) != 1 || nodes.Nodes[0].ID != "9007199254740993" {
		t.Errorf("Nodes = %+v, want node 9007199254740993", nodes.Nodes)
	}
}

// TestTransformClusterResponse_RebalanceReadsExactNumbers checks the rebalance
// results are read from the exact numbers the transport decodes.
func TestTransformClusterResponse_RebalanceReadsExactNumbers(t *testing.T) {
	started, err := transformClusterResponse("Rebalance", map[string]interface{}{
		"job_id": "j1", "estimated_completion": json.Number("1767312000123456789"),
	})
	if err != nil {
		t.Fatalf("Rebalance: %v", err)
	}
	if want := (&cluster.RebalanceClusterResponse{OperationID: "j1", Started: 1767312000123456789}); !reflect.DeepEqual(started, want) {
		t.Errorf("Rebalance = %+v, want %+v", started, want)
	}

	progress, err := transformClusterResponse("GetRebalanceStatus", map[string]interface{}{
		"operation_id": "j1", "status": "running", "progress": json.Number("37.5"),
		"shards_moved": json.Number("3"), "total_shards": json.Number("8"), "elapsed_seconds": json.Number("1.5"),
	})
	if err != nil {
		t.Fatalf("GetRebalanceStatus: %v", err)
	}
	want := &cluster.GetRebalanceProgressResponse{
		OperationID: "j1", Status: "running", PercentComplete: 37.5, ShardsMoved: 3, TotalShards: 8, ElapsedTime: 1500000000,
	}
	if !reflect.DeepEqual(progress, want) {
		t.Errorf("GetRebalanceStatus = %+v, want %+v", progress, want)
	}
}

// TestTransformClusterResponse_StatusRefusesNonObject checks a status or
// nodes result that is not a JSON object is an error, not a raw value the
// client cannot read.
func TestTransformClusterResponse_StatusRefusesNonObject(t *testing.T) {
	for _, method := range []string{"Status", "Nodes", "AddNode", "RemoveNode"} {
		if _, err := transformClusterResponse(method, "raw"); err == nil {
			t.Errorf("%s accepted a non-object result", method)
		}
		if _, err := transformClusterResponse(method, nil); err == nil {
			t.Errorf("%s accepted a nil result", method)
		}
	}
	if _, err := transformClusterResponse("Status", map[string]interface{}{"nodes": "x"}); err == nil {
		t.Error("Status accepted a result whose nodes are not a list")
	}
}

// TestConvertMCPClusterNodes_HealthStates maps every daemon health status.
func TestConvertMCPClusterNodes_HealthStates(t *testing.T) {
	result := map[string]interface{}{"nodes": []interface{}{
		map[string]interface{}{"node_id": 1, "health_status": 0},
		map[string]interface{}{"node_id": 2, "health_status": 1},
		map[string]interface{}{"node_id": 3, "health_status": 2},
		map[string]interface{}{"node_id": 4, "health_status": 3},
	}}
	resp, err := transformClusterResponse("Nodes", result)
	if err != nil {
		t.Fatalf("Nodes: %v", err)
	}
	var got []cluster.NodeState
	for _, n := range resp.(*cluster.NodesResponse).Nodes {
		got = append(got, n.State)
	}
	want := []cluster.NodeState{cluster.NodeStateUnknown, cluster.NodeStateHealthy, cluster.NodeStateUnhealthy, cluster.NodeStateUnhealthy}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("states = %v, want %v", got, want)
	}

	status, err := transformClusterResponse("Status", result)
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	if status.(*cluster.ClusterStatus).Healthy {
		t.Fatal("Status is healthy with unhealthy members")
	}
}

// TestClusterClient_MCPMembership checks AddNode and RemoveNode call the
// daemon's membership tools with the arguments they read, take a success
// result as success and a failure result as an error with its message.
func TestClusterClient_MCPMembership(t *testing.T) {
	success := true
	var args []map[string]interface{}
	tr, called, done := newMultiToolMCPServer(t, clusterToolNames, func(_ *testing.T, _ string, a map[string]interface{}) map[string]interface{} {
		args = append(args, a)
		return map[string]interface{}{"Success": success, "Message": "membership refused"}
	})
	defer done()
	client := cluster.NewClient(tr)

	if err := client.AddNode(context.Background(), &cluster.AddNodeRequest{ShardID: 1, NodeID: 4, Address: "node-4:63001", Identity: "spki:ab"}); err != nil {
		t.Fatalf("AddNode: %v", err)
	}
	if err := client.RemoveNode(context.Background(), &cluster.RemoveNodeRequest{NodeID: "4"}); err != nil {
		t.Fatalf("RemoveNode: %v", err)
	}
	if got := *called; !reflect.DeepEqual(got, []string{"quicbaas_add_node", "quicbaas_remove_node"}) {
		t.Fatalf("tools called = %v", got)
	}
	wantAdd := map[string]interface{}{"shardID": float64(1), "nodeID": float64(4), "address": "node-4:63001", "identity": "spki:ab"}
	if !reflect.DeepEqual(args[0], wantAdd) {
		t.Fatalf("add_node arguments = %v, want %v", args[0], wantAdd)
	}
	wantRemove := map[string]interface{}{"shardID": float64(0), "nodeID": float64(4)}
	if !reflect.DeepEqual(args[1], wantRemove) {
		t.Fatalf("remove_node arguments = %v, want %v", args[1], wantRemove)
	}

	success = false
	if err := client.AddNode(context.Background(), &cluster.AddNodeRequest{ShardID: 1, NodeID: 4, Address: "a:1"}); err == nil || !strings.Contains(err.Error(), "membership refused") {
		t.Fatalf("AddNode on a failure result: err = %v", err)
	}
	if err := client.RemoveNode(context.Background(), &cluster.RemoveNodeRequest{NodeID: "4"}); err == nil || !strings.Contains(err.Error(), "membership refused") {
		t.Fatalf("RemoveNode on a failure result: err = %v", err)
	}

	before := len(*called)
	if err := client.RemoveNode(context.Background(), &cluster.RemoveNodeRequest{NodeID: "node-4"}); err == nil {
		t.Fatal("RemoveNode accepted a node ID that is not a number")
	}
	if len(*called) != before {
		t.Fatal("RemoveNode called a tool for an invalid node ID")
	}
}

// TestClusterClient_MCPRemoveNodeNamesTheShard checks the shard of the SDK
// request reaches the membership tool.
func TestClusterClient_MCPRemoveNodeNamesTheShard(t *testing.T) {
	var got map[string]interface{}
	tr, _, done := newMultiToolMCPServer(t, clusterToolNames, func(_ *testing.T, _ string, a map[string]interface{}) map[string]interface{} {
		got = a
		return map[string]interface{}{"Success": true}
	})
	defer done()

	req := &cluster.RemoveNodeRequest{ShardID: 2, NodeID: "4"}
	if err := cluster.NewClient(tr).RemoveNode(context.Background(), req); err != nil {
		t.Fatalf("RemoveNode: %v", err)
	}
	want := map[string]interface{}{"shardID": float64(2), "nodeID": float64(4)}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("remove_node arguments = %v, want %v", got, want)
	}
}

// TestClusterArguments_RejectsWrongRequestType checks the membership
// argument builder refuses a request that is not the cluster client's.
func TestClusterArguments_RejectsWrongRequestType(t *testing.T) {
	for _, method := range []string{"AddNode", "RemoveNode"} {
		if _, err := clusterArguments(method, "wrong", func(interface{}) map[string]interface{} { return nil }); err == nil {
			t.Errorf("%s accepted a wrong request type", method)
		}
	}
}
