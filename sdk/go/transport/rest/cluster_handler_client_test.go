// Copyright (c) 2026 Jeremy Hahn
// Copyright (c) 2026 Automate The Things, LLC
//
// This file is part of go-quicbaas.

package rest

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/cluster"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport"
)

// singleNodeDaemon answers the cluster routes with the bodies a single-node
// daemon's REST server sends (pkg/api/rest HandleClusterStatus,
// HandleListNodes, HandleAddNode, HandleRemoveNode). It records each
// request's method and URI, and the body of the last one.
type singleNodeDaemon struct {
	requests   []string
	lastBody   []byte
	memberResp string
}

func (d *singleNodeDaemon) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	d.requests = append(d.requests, r.Method+" "+r.URL.RequestURI())
	d.lastBody, _ = io.ReadAll(r.Body)
	w.Header().Set("Content-Type", "application/json")
	switch {
	case r.Method == http.MethodGet && r.URL.Path == "/api/v1/cluster/status":
		_, _ = w.Write([]byte(`{"node_id":1,"raft_address":"","leader_id":"1","total_nodes":1,"members":[1],` +
			`"shards":[{"shard_id":1,"leader_id":1,"is_leader":false,"members":[1],"state":"healthy"}],` +
			`"healthy":true,"timestamp":"2026-12-16T00:00:00Z"}`))
	case r.Method == http.MethodGet && r.URL.Path == "/api/v1/cluster/nodes/":
		_, _ = w.Write([]byte(`{"nodes":[{"node_id":1,"address":"127.0.0.1:63001","raft_address":"127.0.0.1:63001",` +
			`"is_leader":true,"health_status":"healthy","version":"","uptime_seconds":5}],"total_count":1,` +
			`"timestamp":"2026-12-16T00:00:00Z"}`))
	case r.Method == http.MethodPost && r.URL.Path == "/api/v1/cluster/nodes/",
		r.Method == http.MethodDelete && r.URL.Path == "/api/v1/cluster/nodes/4":
		_, _ = w.Write([]byte(d.memberResp))
	default:
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"error":"not found"}`))
	}
}

func newSingleNodeClusterClient(t *testing.T, d *singleNodeDaemon) cluster.Client {
	t.Helper()
	server := httptest.NewServer(d)
	t.Cleanup(server.Close)
	return cluster.NewClient(newTestTransport(t, server))
}

// TestClusterClient_SingleNodeStatus checks the cluster client decodes the
// single-node daemon's status body instead of rejecting it as an invalid
// response type.
func TestClusterClient_SingleNodeStatus(t *testing.T) {
	d := &singleNodeDaemon{}
	status, err := newSingleNodeClusterClient(t, d).Status(context.Background())
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	want := &cluster.ClusterStatus{
		LeaderID: "1",
		Members:  []cluster.ClusterMember{{ID: "1", IsLeader: true, Healthy: true}},
		Healthy:  true,
		Shards:   []cluster.ClusterShard{{ShardID: 1, LeaderID: 1, Replicas: []uint64{1}}},
	}
	if !reflect.DeepEqual(status, want) {
		t.Fatalf("Status = %+v, want %+v", status, want)
	}
	if got := d.requests; len(got) != 1 || got[0] != "GET /api/v1/cluster/status" {
		t.Fatalf("requests = %v", got)
	}
}

// TestClusterClient_SingleNodeNodes checks Nodes reads the daemon's node list
// route and decodes its body.
func TestClusterClient_SingleNodeNodes(t *testing.T) {
	d := &singleNodeDaemon{}
	nodes, err := newSingleNodeClusterClient(t, d).Nodes(context.Background())
	if err != nil {
		t.Fatalf("Nodes: %v", err)
	}
	want := []cluster.NodeInfo{{ID: "1", Name: "127.0.0.1:63001", Address: "127.0.0.1:63001", State: cluster.NodeStateHealthy}}
	if !reflect.DeepEqual(nodes.Nodes, want) {
		t.Fatalf("Nodes = %+v, want %+v", nodes.Nodes, want)
	}
	if got := d.requests; len(got) != 1 || got[0] != "GET /api/v1/cluster/nodes/" {
		t.Fatalf("requests = %v", got)
	}
}

// TestConvertRESTClusterStatus_MembersFromEveryShard checks the members are
// the replicas of every shard, each once, not only the first shard's, which
// is all the daemon puts in its top-level members.
func TestConvertRESTClusterStatus_MembersFromEveryShard(t *testing.T) {
	var body restClusterStatus
	if err := json.Unmarshal([]byte(`{"node_id":1,"leader_id":"1","total_nodes":4,"members":[1,2],"healthy":true,`+
		`"shards":[{"shard_id":1,"leader_id":1,"members":[1,2]},{"shard_id":2,"leader_id":3,"members":[2,3,4]}]}`), &body); err != nil {
		t.Fatal(err)
	}
	status := convertRESTClusterStatus(&body)
	var ids []string
	for _, m := range status.Members {
		ids = append(ids, m.ID)
	}
	if want := []string{"1", "2", "3", "4"}; !reflect.DeepEqual(ids, want) {
		t.Fatalf("member IDs = %v, want %v", ids, want)
	}
}

// TestClusterClient_StatusRetriesUnavailable checks a status read takes
// the transport's retry policy: a 503 followed by a valid reply succeeds.
func TestClusterClient_StatusRetriesUnavailable(t *testing.T) {
	d := &singleNodeDaemon{}
	attempts := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts++
		if attempts == 1 {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`{"error":"leader election in progress"}`))
			return
		}
		d.ServeHTTP(w, r)
	}))
	defer server.Close()
	tr, err := New(&transport.Config{Address: server.URL, MaxRetries: 2, RetryBackoff: time.Millisecond, MaxRetryBackoff: time.Millisecond},
		WithInsecurePlaintextCredentials())
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	status, err := cluster.NewClient(tr).Status(context.Background())
	if err != nil {
		t.Fatalf("Status after a 503: %v", err)
	}
	if attempts != 2 || len(status.Members) != 1 || status.Members[0].ID != "1" || !status.Healthy {
		t.Fatalf("attempts = %d, status = %+v", attempts, status)
	}
}

// TestClusterClient_RefusesUnrecognizedReply checks Status and Nodes refuse
// a reply that is not the daemon's (empty, null, {} or another shape)
// instead of reading it as an empty cluster, and accept a genuinely empty
// topology.
func TestClusterClient_RefusesUnrecognizedReply(t *testing.T) {
	var reply string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(reply))
	}))
	defer server.Close()
	client := cluster.NewClient(newTestTransport(t, server))
	ctx := context.Background()

	for _, bad := range []string{"", "null", "{}", `{"status":"ok"}`, `{"healthy":true}`, "[]"} {
		reply = bad
		if status, err := client.Status(ctx); err == nil {
			t.Errorf("Status accepted %q as %+v", bad, status)
		}
		if nodes, err := client.Nodes(ctx); err == nil {
			t.Errorf("Nodes accepted %q as %+v", bad, nodes)
		}
	}

	reply = `{"node_id":1,"healthy":false,"shards":null,"timestamp":"2026-12-16T00:00:00Z"}`
	status, err := client.Status(ctx)
	if err != nil {
		t.Fatalf("Status of an empty topology: %v", err)
	}
	if len(status.Members) != 0 || len(status.Shards) != 0 || status.Healthy {
		t.Fatalf("Status of an empty topology = %+v", status)
	}
	reply = `{"nodes":[],"total_count":0}`
	nodes, err := client.Nodes(ctx)
	if err != nil || len(nodes.Nodes) != 0 {
		t.Fatalf("Nodes of an empty topology = %+v, %v", nodes, err)
	}
}

// TestRESTNodeState maps every health string the daemon sends.
func TestRESTNodeState(t *testing.T) {
	cases := map[string]cluster.NodeState{
		"healthy":   cluster.NodeStateHealthy,
		"degraded":  cluster.NodeStateUnhealthy,
		"unhealthy": cluster.NodeStateUnhealthy,
		"unknown":   cluster.NodeStateUnknown,
		"":          cluster.NodeStateUnknown,
	}
	for in, want := range cases {
		if got := restNodeState(in); got != want {
			t.Errorf("restNodeState(%q) = %v, want %v", in, got, want)
		}
	}
}

// TestClusterClient_AddNode checks AddNode posts the request to the node
// route and takes the daemon's success reply as success, and its failure
// reply as an error carrying the daemon's message.
func TestClusterClient_AddNode(t *testing.T) {
	req := &cluster.AddNodeRequest{ShardID: 1, NodeID: 4, Address: "node-4:63001", Identity: "spki:ab"}

	d := &singleNodeDaemon{memberResp: `{"success":true,"message":"","shard_id":1,"node_id":4}`}
	if err := newSingleNodeClusterClient(t, d).AddNode(context.Background(), req); err != nil {
		t.Fatalf("AddNode: %v", err)
	}
	if got := d.requests; len(got) != 1 || got[0] != "POST /api/v1/cluster/nodes/" {
		t.Fatalf("requests = %v", got)
	}
	var sent map[string]interface{}
	if err := json.Unmarshal(d.lastBody, &sent); err != nil {
		t.Fatalf("request body: %v", err)
	}
	if sent["shard_id"] != float64(1) || sent["node_id"] != float64(4) || sent["address"] != "node-4:63001" || sent["identity"] != "spki:ab" {
		t.Fatalf("request body = %v", sent)
	}

	d = &singleNodeDaemon{memberResp: `{"success":false,"message":"shard 1 refused node 4"}`}
	err := newSingleNodeClusterClient(t, d).AddNode(context.Background(), req)
	if err == nil || !strings.Contains(err.Error(), "shard 1 refused node 4") {
		t.Fatalf("AddNode on a failure reply: err = %v", err)
	}
}

// TestClusterClient_RemoveNode checks RemoveNode deletes the node's route
// with the request's shard, takes the success reply as success and a failure reply, or
// a node ID that is not a number, as an error.
func TestClusterClient_RemoveNode(t *testing.T) {
	d := &singleNodeDaemon{memberResp: `{"success":true,"shard_id":3,"node_id":4}`}
	client := newSingleNodeClusterClient(t, d)
	if err := client.RemoveNode(context.Background(), &cluster.RemoveNodeRequest{ShardID: 3, NodeID: "4"}); err != nil {
		t.Fatalf("RemoveNode: %v", err)
	}
	if got := d.requests; len(got) != 1 || got[0] != "DELETE /api/v1/cluster/nodes/4?shard_id=3" {
		t.Fatalf("requests = %v", got)
	}

	d.memberResp = `{"success":false}`
	if err := client.RemoveNode(context.Background(), &cluster.RemoveNodeRequest{ShardID: 3, NodeID: "4"}); err == nil || !strings.Contains(err.Error(), "remove node failed") {
		t.Fatalf("RemoveNode on a failure reply: err = %v", err)
	}

	before := len(d.requests)
	if err := client.RemoveNode(context.Background(), &cluster.RemoveNodeRequest{ShardID: 3, NodeID: "node-4"}); err == nil {
		t.Fatal("RemoveNode accepted a node ID that is not a number")
	}
	if len(d.requests) != before {
		t.Fatalf("RemoveNode sent a request for an invalid node ID: %v", d.requests[before:])
	}
}

// TestClusterHandler_MembershipRejectsNilRequest checks the handler refuses
// a nil cluster client request without calling the daemon.
func TestClusterHandler_MembershipRejectsNilRequest(t *testing.T) {
	d := &singleNodeDaemon{}
	server := httptest.NewServer(d)
	defer server.Close()
	tr := newTestTransport(t, server)
	if _, err := tr.Request(context.Background(), "Cluster", "AddNode", (*cluster.AddNodeRequest)(nil)); err == nil {
		t.Error("AddNode accepted a nil request")
	}
	if _, err := tr.Request(context.Background(), "Cluster", "RemoveNode", (*cluster.RemoveNodeRequest)(nil)); err == nil {
		t.Error("RemoveNode accepted a nil request")
	}
	if len(d.requests) != 0 {
		t.Fatalf("requests sent for a nil request: %v", d.requests)
	}
}
