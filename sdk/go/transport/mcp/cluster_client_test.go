// Copyright (c) 2026 Jeremy Hahn
// Copyright (c) 2026 Automate The Things, LLC
//
// This file is part of go-quicbaas.

package mcp

import (
	"context"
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

// TestClusterClient_MCPStatusExactIDs round-trips two adjacent uint64 IDs
// above 2^53 through Status and Nodes: decoded through float64 they would
// be the same ID.
func TestClusterClient_MCPStatusExactIDs(t *testing.T) {
	const a, b = uint64(9007199254740993), uint64(9007199254740994)
	tr, _, done := newMultiToolMCPServer(t, clusterToolNames, func(_ *testing.T, _ string, _ map[string]interface{}) map[string]interface{} {
		return map[string]interface{}{
			"cluster_id": "c1",
			"nodes": []interface{}{
				map[string]interface{}{"node_id": a, "address": "n1:1", "is_leader": true, "health_status": 1},
				map[string]interface{}{"node_id": b, "address": "n2:1", "health_status": 1},
			},
			"shards": []interface{}{map[string]interface{}{"shard_id": b, "leader_id": a, "replicas": []interface{}{a, b}}},
		}
	})
	defer done()
	client := cluster.NewClient(tr)

	status, err := client.Status(context.Background())
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	if len(status.Members) != 2 || status.Members[0].ID != "9007199254740993" || status.Members[1].ID != "9007199254740994" {
		t.Fatalf("Status members = %+v", status.Members)
	}
	if status.LeaderID != "9007199254740993" {
		t.Fatalf("Status leader = %q", status.LeaderID)
	}
	wantShards := []cluster.ClusterShard{{ShardID: b, LeaderID: a, Replicas: []uint64{a, b}}}
	if !reflect.DeepEqual(status.Shards, wantShards) {
		t.Fatalf("Status shards = %+v, want %+v", status.Shards, wantShards)
	}

	nodes, err := client.Nodes(context.Background())
	if err != nil {
		t.Fatalf("Nodes: %v", err)
	}
	if len(nodes.Nodes) != 2 || nodes.Nodes[0].ID != "9007199254740993" || nodes.Nodes[1].ID != "9007199254740994" {
		t.Fatalf("Nodes = %+v", nodes.Nodes)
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

// TestTransformClusterResponse_StatusRequiresFields checks Status and Nodes
// refuse an object without the status tool's fields instead of reading it
// as an empty cluster, and accept a genuinely empty topology.
func TestTransformClusterResponse_StatusRequiresFields(t *testing.T) {
	for _, method := range []string{"Status", "Nodes"} {
		for _, bad := range []map[string]interface{}{{}, {"status": "ok"}, {"nodes": []interface{}{}}, {"shards": nil}} {
			if resp, err := transformClusterResponse(method, bad); err == nil {
				t.Errorf("%s accepted %v as %+v", method, bad, resp)
			}
		}
	}
	empty := map[string]interface{}{"cluster_id": "c1", "nodes": nil, "shards": []interface{}{}}
	status, err := transformClusterResponse("Status", empty)
	if err != nil {
		t.Fatalf("Status of an empty topology: %v", err)
	}
	if s := status.(*cluster.ClusterStatus); len(s.Members) != 0 || s.Healthy {
		t.Fatalf("Status of an empty topology = %+v", s)
	}
	if _, err := transformClusterResponse("Nodes", empty); err != nil {
		t.Fatalf("Nodes of an empty topology: %v", err)
	}
}

// TestConvertMCPClusterNodes_HealthStates maps every daemon health status.
func TestConvertMCPClusterNodes_HealthStates(t *testing.T) {
	result := map[string]interface{}{"nodes": []interface{}{
		map[string]interface{}{"node_id": 1, "health_status": 0},
		map[string]interface{}{"node_id": 2, "health_status": 1},
		map[string]interface{}{"node_id": 3, "health_status": 2},
		map[string]interface{}{"node_id": 4, "health_status": 3},
	}, "shards": nil}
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
	if err := client.RemoveNode(context.Background(), &cluster.RemoveNodeRequest{ShardID: 3, NodeID: "4"}); err != nil {
		t.Fatalf("RemoveNode: %v", err)
	}
	if got := *called; !reflect.DeepEqual(got, []string{"quicbaas_add_node", "quicbaas_remove_node"}) {
		t.Fatalf("tools called = %v", got)
	}
	wantAdd := map[string]interface{}{"shardID": "1", "nodeID": "4", "address": "node-4:63001", "identity": "spki:ab"}
	if !reflect.DeepEqual(args[0], wantAdd) {
		t.Fatalf("add_node arguments = %v, want %v", args[0], wantAdd)
	}
	wantRemove := map[string]interface{}{"shardID": "3", "nodeID": "4"}
	if !reflect.DeepEqual(args[1], wantRemove) {
		t.Fatalf("remove_node arguments = %v, want %v", args[1], wantRemove)
	}

	success = false
	if err := client.AddNode(context.Background(), &cluster.AddNodeRequest{ShardID: 1, NodeID: 4, Address: "a:1"}); err == nil || !strings.Contains(err.Error(), "membership refused") {
		t.Fatalf("AddNode on a failure result: err = %v", err)
	}
	if err := client.RemoveNode(context.Background(), &cluster.RemoveNodeRequest{ShardID: 3, NodeID: "4"}); err == nil || !strings.Contains(err.Error(), "membership refused") {
		t.Fatalf("RemoveNode on a failure result: err = %v", err)
	}

	before := len(*called)
	if err := client.RemoveNode(context.Background(), &cluster.RemoveNodeRequest{ShardID: 3, NodeID: "node-4"}); err == nil {
		t.Fatal("RemoveNode accepted a node ID that is not a number")
	}
	if len(*called) != before {
		t.Fatal("RemoveNode called a tool for an invalid node ID")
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

// TestClusterArguments_MembershipIDsExact checks the membership tools get
// shard and node IDs above 2^53 as their exact decimal strings: as JSON
// numbers the daemon would read them as float64 and target another ID.
func TestClusterArguments_MembershipIDsExact(t *testing.T) {
	generic := func(interface{}) map[string]interface{} { return nil }
	add, err := clusterArguments("AddNode", &cluster.AddNodeRequest{ShardID: 9007199254740993, NodeID: 9007199254740995, Address: "a:1"}, generic)
	if err != nil {
		t.Fatalf("AddNode arguments: %v", err)
	}
	if add["shardID"] != "9007199254740993" || add["nodeID"] != "9007199254740995" {
		t.Fatalf("AddNode arguments = %v", add)
	}
	remove, err := clusterArguments("RemoveNode", &cluster.RemoveNodeRequest{ShardID: 9007199254740993, NodeID: "18446744073709551615"}, generic)
	if err != nil {
		t.Fatalf("RemoveNode arguments: %v", err)
	}
	if remove["shardID"] != "9007199254740993" || remove["nodeID"] != "18446744073709551615" {
		t.Fatalf("RemoveNode arguments = %v", remove)
	}
}
