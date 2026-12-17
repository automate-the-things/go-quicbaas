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
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/cluster"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
)

// clusterHandler handles Cluster REST requests with proper response type conversion.
type clusterHandler struct {
	transport *Transport
}

// newClusterHandler creates a new cluster handler.
func newClusterHandler(t *Transport) *clusterHandler {
	return &clusterHandler{transport: t}
}

// isClusterService returns true if the service is a Cluster service.
func isClusterService(service string) bool {
	svc := service
	if idx := strings.LastIndex(service, "."); idx >= 0 {
		svc = service[idx+1:]
	}
	return svc == "Cluster"
}

// clusterMethodHandler defines a handler function for cluster methods.
type clusterMethodHandler func(ctx context.Context, req interface{}) (interface{}, error)

// handleRequest routes cluster requests to appropriate handlers using map-based dispatch.
func (h *clusterHandler) handleRequest(ctx context.Context, method string, req interface{}) (interface{}, error) {
	handlers := map[string]clusterMethodHandler{
		"Status":             h.handleStatus,
		"Nodes":              h.handleNodes,
		"AddNode":            h.handleAddNode,
		"RemoveNode":         h.handleRemoveNode,
		"Rebalance":          h.handleRebalance,
		"GetRebalanceStatus": h.handleGetRebalanceStatus,
	}

	handler, ok := handlers[method]
	if !ok {
		// Fall through to the generic REST request for methods the SDK
		// cluster client does not call (GetLeader, Shards, CreateShard).
		return h.transport.requestWithRetry(ctx, "quicbaas.Cluster", method, req)
	}

	return handler(ctx, req)
}

// handleRebalance handles the Rebalance cluster request.
// restClusterStatus is the body of GET /api/v1/cluster/status
// (pkg/api/rest ClusterStatusResponse).
type restClusterStatus struct {
	NodeID   uint64   `json:"node_id"`
	LeaderID string   `json:"leader_id"`
	Members  []uint64 `json:"members"`
	Healthy  bool     `json:"healthy"`
	Shards   []struct {
		ShardID  uint64   `json:"shard_id"`
		LeaderID uint64   `json:"leader_id"`
		Members  []uint64 `json:"members"`
	} `json:"shards"`
}

// restNodeList is the body of GET /api/v1/cluster/nodes/
// (pkg/api/rest ListNodesResponse).
type restNodeList struct {
	Nodes []struct {
		NodeID       uint64 `json:"node_id"`
		Address      string `json:"address"`
		HealthStatus string `json:"health_status"`
	} `json:"nodes"`
}

// restMembershipResult is the body the daemon answers a node add or removal
// with (pkg/api/rest AddNodeResponse and RemoveNodeResponse).
type restMembershipResult struct {
	Success bool   `json:"success"`
	Message string `json:"message"`
}

// handleStatus serves the cluster client's Status: it decodes the daemon's
// status body into *cluster.ClusterStatus, as the gRPC transport returns it.
// The REST body names members by ID only, so a member's address is empty
// and its health is the node's reported health.
func (h *clusterHandler) handleStatus(ctx context.Context, _ interface{}) (interface{}, error) {
	var raw json.RawMessage
	if err := h.transport.doJSONRequestWithRetry(ctx, http.MethodGet, "/api/v1/cluster/status", nil, &raw); err != nil {
		return nil, err
	}
	var body restClusterStatus
	if err := decodeClusterReply("rest.cluster.handleStatus", raw, &body, "healthy", "shards"); err != nil {
		return nil, err
	}
	return convertRESTClusterStatus(&body), nil
}

// decodeClusterReply decodes a cluster reply into out after checking it is
// a JSON object carrying every required field, which the daemon always
// sends. A field may hold an empty list or null (a node with no shards), but
// an empty body, null, {} or an object of another shape is an error: it is
// not the daemon's reply, and read as one it would be an empty cluster.
func decodeClusterReply(op string, raw json.RawMessage, out interface{}, required ...string) error {
	var fields map[string]json.RawMessage
	if len(raw) == 0 {
		return errors.NewInternal(op, "empty cluster reply")
	}
	if err := json.Unmarshal(raw, &fields); err != nil {
		return errors.Wrap(err, errors.CodeInternal, op, "cluster reply is not a JSON object")
	}
	if fields == nil {
		return errors.NewInternal(op, "cluster reply is null")
	}
	for _, name := range required {
		if _, ok := fields[name]; !ok {
			return errors.NewInternal(op, "cluster reply has no "+name+" field")
		}
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return errors.Wrap(err, errors.CodeInternal, op, "failed to decode cluster reply")
	}
	return nil
}

// convertRESTClusterStatus converts the daemon's REST status body to the SDK
// cluster client's ClusterStatus.
func convertRESTClusterStatus(body *restClusterStatus) *cluster.ClusterStatus {
	status := &cluster.ClusterStatus{
		LeaderID: body.LeaderID,
		Members:  make([]cluster.ClusterMember, 0, len(body.Members)),
		Healthy:  body.Healthy,
		Shards:   make([]cluster.ClusterShard, 0, len(body.Shards)),
	}
	// The daemon fills members from the first shard only, so the members
	// are every replica of every shard, each once, in the order first seen.
	seen := make(map[uint64]bool, len(body.Members))
	addMember := func(id uint64) {
		if seen[id] {
			return
		}
		seen[id] = true
		memberID := strconv.FormatUint(id, 10)
		status.Members = append(status.Members, cluster.ClusterMember{
			ID:       memberID,
			IsLeader: memberID == body.LeaderID,
			Healthy:  body.Healthy,
		})
	}
	for _, id := range body.Members {
		addMember(id)
	}
	for _, shard := range body.Shards {
		for _, id := range shard.Members {
			addMember(id)
		}
	}
	for _, shard := range body.Shards {
		status.Shards = append(status.Shards, cluster.ClusterShard{
			ShardID:  shard.ShardID,
			LeaderID: shard.LeaderID,
			Replicas: shard.Members,
		})
	}
	return status
}

// handleNodes serves the cluster client's Nodes: it decodes the daemon's
// node list into *cluster.NodesResponse, as the gRPC transport returns it.
func (h *clusterHandler) handleNodes(ctx context.Context, _ interface{}) (interface{}, error) {
	var raw json.RawMessage
	if err := h.transport.doJSONRequestWithRetry(ctx, http.MethodGet, "/api/v1/cluster/nodes/", nil, &raw); err != nil {
		return nil, err
	}
	var body restNodeList
	if err := decodeClusterReply("rest.cluster.handleNodes", raw, &body, "nodes"); err != nil {
		return nil, err
	}
	resp := &cluster.NodesResponse{Nodes: make([]cluster.NodeInfo, 0, len(body.Nodes))}
	for _, node := range body.Nodes {
		resp.Nodes = append(resp.Nodes, cluster.NodeInfo{
			ID:      strconv.FormatUint(node.NodeID, 10),
			Name:    node.Address,
			Address: node.Address,
			State:   restNodeState(node.HealthStatus),
		})
	}
	return resp, nil
}

// restNodeState maps the daemon's REST health string to a node state.
func restNodeState(health string) cluster.NodeState {
	switch health {
	case "healthy":
		return cluster.NodeStateHealthy
	case "degraded", "unhealthy":
		return cluster.NodeStateUnhealthy
	default:
		return cluster.NodeStateUnknown
	}
}

// handleAddNode serves the cluster client's AddNode. Success is a nil
// response, as the gRPC transport returns it; a reply that does not report
// success is an error carrying the daemon's message. A request that is not
// the cluster client's takes the generic REST request, as before.
func (h *clusterHandler) handleAddNode(ctx context.Context, req interface{}) (interface{}, error) {
	sdkReq, ok := req.(*cluster.AddNodeRequest)
	if !ok {
		return h.transport.requestWithRetry(ctx, "quicbaas.Cluster", "AddNode", req)
	}
	if sdkReq == nil {
		return nil, errors.NewInvalidInput("rest.cluster.handleAddNode", "add node request is required")
	}
	var body restMembershipResult
	if err := h.transport.doJSONRequestWithRetry(ctx, http.MethodPost, "/api/v1/cluster/nodes/", sdkReq, &body); err != nil {
		return nil, err
	}
	return nil, membershipResultError("rest.cluster.handleAddNode", "add node", &body)
}

// handleRemoveNode serves the cluster client's RemoveNode: it deletes the
// node's route with the request's shard as shard_id. A request that is not
// the cluster client's takes the generic REST request.
func (h *clusterHandler) handleRemoveNode(ctx context.Context, req interface{}) (interface{}, error) {
	sdkReq, ok := req.(*cluster.RemoveNodeRequest)
	if !ok {
		return h.transport.requestWithRetry(ctx, "quicbaas.Cluster", "RemoveNode", req)
	}
	if sdkReq == nil {
		return nil, errors.NewInvalidInput("rest.cluster.handleRemoveNode", "remove node request is required")
	}
	nodeID, err := strconv.ParseUint(sdkReq.NodeID, 10, 64)
	if err != nil {
		return nil, errors.Wrap(err, errors.CodeInvalidInput, "rest.cluster.handleRemoveNode",
			"invalid node ID format: "+sdkReq.NodeID)
	}
	endpoint := "/api/v1/cluster/nodes/" + strconv.FormatUint(nodeID, 10) +
		"?shard_id=" + strconv.FormatUint(sdkReq.ShardID, 10)
	var body restMembershipResult
	if err := h.transport.doJSONRequestWithRetry(ctx, http.MethodDelete, endpoint, nil, &body); err != nil {
		return nil, err
	}
	return nil, membershipResultError("rest.cluster.handleRemoveNode", "remove node", &body)
}

// membershipResultError returns nil when the daemon reports success and an
// internal error carrying its message otherwise.
func membershipResultError(op, verb string, body *restMembershipResult) error {
	if body.Success {
		return nil
	}
	message := body.Message
	if message == "" {
		message = verb + " failed"
	}
	return errors.NewInternal(op, message)
}

func (h *clusterHandler) handleRebalance(ctx context.Context, req interface{}) (interface{}, error) {
	sdkReq, ok := req.(*cluster.RebalanceClusterRequest)
	if !ok {
		return nil, errors.NewInvalidInput("rest.cluster.handleRebalance",
			"invalid request type, expected *cluster.RebalanceClusterRequest")
	}

	restReq := map[string]interface{}{
		"strategy": sdkReq.Strategy,
	}

	var respMap map[string]interface{}
	if err := h.transport.doJSONRequestWithRetry(ctx, http.MethodPost, "/api/v1/cluster/rebalance", restReq, &respMap); err != nil {
		return nil, err
	}

	return convertRebalanceClusterResponse(respMap), nil
}

// handleGetRebalanceStatus handles the GetRebalanceStatus request.
func (h *clusterHandler) handleGetRebalanceStatus(ctx context.Context, req interface{}) (interface{}, error) {
	sdkReq, ok := req.(*cluster.GetRebalanceProgressRequest)
	if !ok {
		return nil, errors.NewInvalidInput("rest.cluster.handleGetRebalanceStatus",
			"invalid request type, expected *cluster.GetRebalanceProgressRequest")
	}

	endpoint := "/api/v1/cluster/rebalance/status?operation_id=" + url.QueryEscape(sdkReq.OperationID)

	var respMap map[string]interface{}
	if err := h.transport.doJSONRequestWithRetry(ctx, http.MethodGet, endpoint, nil, &respMap); err != nil {
		return nil, err
	}

	return convertGetRebalanceProgressResponse(respMap), nil
}

// convertRebalanceClusterResponse converts a raw map response to the SDK RebalanceClusterResponse.
func convertRebalanceClusterResponse(data map[string]interface{}) *cluster.RebalanceClusterResponse {
	resp := &cluster.RebalanceClusterResponse{}

	// REST server returns "operation_id", service returns "job_id"
	if v, ok := data["operation_id"].(string); ok {
		resp.OperationID = v
	} else if v, ok := data["job_id"].(string); ok {
		resp.OperationID = v
	}

	// REST server returns "started" as a time string; service returns "estimated_completion"
	if v, ok := data["estimated_completion"].(float64); ok {
		resp.Started = int64(v)
	}

	return resp
}

// convertGetRebalanceProgressResponse converts a raw map response to the SDK GetRebalanceProgressResponse.
func convertGetRebalanceProgressResponse(data map[string]interface{}) *cluster.GetRebalanceProgressResponse {
	resp := &cluster.GetRebalanceProgressResponse{}

	if v, ok := data["operation_id"].(string); ok {
		resp.OperationID = v
	}
	if v, ok := data["status"].(string); ok {
		resp.Status = v
	}
	if v, ok := data["percent_complete"].(float64); ok {
		resp.PercentComplete = v
	} else if v, ok := data["progress"].(float64); ok {
		resp.PercentComplete = v
	}
	if v, ok := data["shards_moved"].(float64); ok {
		resp.ShardsMoved = int32(v)
	}
	if v, ok := data["total_shards"].(float64); ok {
		resp.TotalShards = int32(v)
	}
	if v, ok := data["elapsed_time"].(float64); ok {
		resp.ElapsedTime = int64(v)
	} else if v, ok := data["elapsed_seconds"].(float64); ok {
		resp.ElapsedTime = int64(v * 1e9) // Convert seconds to nanoseconds
	}

	return resp
}
