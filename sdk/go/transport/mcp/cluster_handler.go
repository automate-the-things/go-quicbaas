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

package mcp

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/cluster"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
)

// isMCPClusterService returns true if the service is a Cluster service.
func isMCPClusterService(service string) bool {
	svc := service
	if idx := strings.LastIndex(service, "."); idx >= 0 {
		svc = service[idx+1:]
	}
	return svc == "Cluster"
}

// transformClusterResponse converts a raw MCP response to the appropriate SDK cluster type.
func transformClusterResponse(method string, result interface{}) (interface{}, error) {
	switch method {
	case "Status":
		var body mcpClusterStatus
		if err := decodeClusterResult("mcp.cluster.Status", result, &body, mcpClusterStatusFields...); err != nil {
			return nil, err
		}
		return convertMCPClusterStatus(&body), nil
	case "Nodes":
		var body mcpClusterStatus
		if err := decodeClusterResult("mcp.cluster.Nodes", result, &body, mcpClusterStatusFields...); err != nil {
			return nil, err
		}
		return convertMCPClusterNodes(&body), nil
	case "AddNode", "RemoveNode":
		var body mcpMembershipResult
		if err := decodeClusterResult("mcp.cluster."+method, result, &body); err != nil {
			return nil, err
		}
		if !body.Success {
			message := body.Message
			if message == "" {
				message = camelToSnake(method) + " failed"
			}
			return nil, errors.NewInternal("mcp.cluster."+method, message)
		}
		// The SDK client takes a nil response as success, as the gRPC
		// transport returns it.
		return nil, nil
	}

	data, ok := result.(map[string]interface{})
	if !ok {
		return result, nil
	}

	switch method {
	case "Rebalance":
		return convertMCPRebalanceClusterResponse(data), nil
	case "GetRebalanceStatus":
		return convertMCPGetRebalanceProgressResponse(data), nil
	default:
		return result, nil
	}
}

// mcpClusterStatus is the quicbaas_cluster_status tool's result: the
// daemon's service.ClusterStatusResponse in its JSON form.
type mcpClusterStatus struct {
	ClusterID string `json:"cluster_id"`
	Nodes     []struct {
		NodeID       uint64 `json:"node_id"`
		Address      string `json:"address"`
		IsLeader     bool   `json:"is_leader"`
		HealthStatus int    `json:"health_status"`
	} `json:"nodes"`
	Shards []struct {
		ShardID  uint64   `json:"shard_id"`
		LeaderID uint64   `json:"leader_id"`
		Replicas []uint64 `json:"replicas"`
	} `json:"shards"`
}

// mcpMembershipResult is the quicbaas_add_node and quicbaas_remove_node
// tools' result: service.AddNodeResponse or RemoveNodeResponse, which carry
// no JSON tags.
type mcpMembershipResult struct {
	Success bool
	Message string
}

// Service health statuses as the daemon encodes them (service.HealthStatus).
const (
	mcpHealthHealthy   = 1
	mcpHealthDegraded  = 2
	mcpHealthUnhealthy = 3
)

// mcpClusterStatusFields are the fields the status tool's result always
// carries (service.ClusterStatusResponse has no omitempty). Either may be
// null or empty, a genuinely empty topology; a result without them is not
// the status tool's.
var mcpClusterStatusFields = []string{"nodes", "shards"}

// decodeClusterResult decodes a tool result into out. A result that is not
// a JSON object, lacks a required field, or does not decode into out, is an
// error: the client never gets a reply it cannot read as success.
func decodeClusterResult(op string, result interface{}, out interface{}, required ...string) error {
	fields, ok := result.(map[string]interface{})
	if !ok {
		return errors.NewInternal(op, fmt.Sprintf("unexpected tool result type %T", result))
	}
	for _, name := range required {
		if _, ok := fields[name]; !ok {
			return errors.NewInternal(op, "tool result has no "+name+" field")
		}
	}
	data, err := json.Marshal(result)
	if err != nil {
		return errors.Wrap(err, errors.CodeInternal, op, "failed to encode tool result")
	}
	if err := json.Unmarshal(data, out); err != nil {
		return errors.Wrap(err, errors.CodeInternal, op, "failed to decode tool result")
	}
	return nil
}

// convertMCPClusterStatus converts the status tool's result to the SDK
// cluster client's ClusterStatus, as the gRPC transport does: the cluster
// is healthy when it has members and every member is healthy.
func convertMCPClusterStatus(body *mcpClusterStatus) *cluster.ClusterStatus {
	status := &cluster.ClusterStatus{
		ClusterID: body.ClusterID,
		Members:   make([]cluster.ClusterMember, 0, len(body.Nodes)),
		Healthy:   len(body.Nodes) > 0,
		Shards:    make([]cluster.ClusterShard, 0, len(body.Shards)),
	}
	for _, node := range body.Nodes {
		member := cluster.ClusterMember{
			ID:       strconv.FormatUint(node.NodeID, 10),
			Name:     node.Address,
			Address:  node.Address,
			IsLeader: node.IsLeader,
			Healthy:  node.HealthStatus == mcpHealthHealthy,
		}
		status.Members = append(status.Members, member)
		if member.IsLeader {
			status.LeaderID = member.ID
		}
		if !member.Healthy {
			status.Healthy = false
		}
	}
	for _, shard := range body.Shards {
		status.Shards = append(status.Shards, cluster.ClusterShard{
			ShardID:  shard.ShardID,
			LeaderID: shard.LeaderID,
			Replicas: shard.Replicas,
		})
	}
	return status
}

// convertMCPClusterNodes converts the status tool's result to the SDK
// cluster client's NodesResponse, as the gRPC transport serves Nodes.
func convertMCPClusterNodes(body *mcpClusterStatus) *cluster.NodesResponse {
	resp := &cluster.NodesResponse{Nodes: make([]cluster.NodeInfo, 0, len(body.Nodes))}
	for _, node := range body.Nodes {
		state := cluster.NodeStateUnknown
		switch node.HealthStatus {
		case mcpHealthHealthy:
			state = cluster.NodeStateHealthy
		case mcpHealthDegraded, mcpHealthUnhealthy:
			state = cluster.NodeStateUnhealthy
		}
		resp.Nodes = append(resp.Nodes, cluster.NodeInfo{
			ID:      strconv.FormatUint(node.NodeID, 10),
			Name:    node.Address,
			Address: node.Address,
			State:   state,
		})
	}
	return resp
}

// clusterArguments builds the tool arguments for a cluster method. Status and
// Nodes ask the status tool for details; AddNode and RemoveNode use the
// membership tools' camelCase names, with IDs as exact decimal strings. Any other method takes the generic
// conversion.
func clusterArguments(method string, req interface{}, generic func(interface{}) map[string]interface{}) (map[string]interface{}, error) {
	switch method {
	case "Status", "Nodes":
		return map[string]interface{}{"includeDetails": true}, nil
	case "AddNode":
		r, ok := req.(*cluster.AddNodeRequest)
		if !ok || r == nil {
			return nil, errors.NewInvalidInput("mcp.cluster.AddNode",
				"invalid request type, expected *cluster.AddNodeRequest")
		}
		// IDs go as decimal strings: the daemon decodes a JSON number as
		// float64, which changes an ID above 2^53.
		args := map[string]interface{}{
			"shardID": strconv.FormatUint(r.ShardID, 10),
			"nodeID":  strconv.FormatUint(r.NodeID, 10),
			"address": r.Address,
		}
		if r.Identity != "" {
			args["identity"] = r.Identity
		}
		return args, nil
	case "RemoveNode":
		r, ok := req.(*cluster.RemoveNodeRequest)
		if !ok || r == nil {
			return nil, errors.NewInvalidInput("mcp.cluster.RemoveNode",
				"invalid request type, expected *cluster.RemoveNodeRequest")
		}
		nodeID, err := strconv.ParseUint(r.NodeID, 10, 64)
		if err != nil {
			return nil, errors.Wrap(err, errors.CodeInvalidInput, "mcp.cluster.RemoveNode",
				"invalid node ID format: "+r.NodeID)
		}
		return map[string]interface{}{
			"shardID": strconv.FormatUint(r.ShardID, 10),
			"nodeID":  strconv.FormatUint(nodeID, 10),
		}, nil
	default:
		return generic(req), nil
	}
}

// convertMCPRebalanceClusterResponse converts a raw map response to the SDK RebalanceClusterResponse.
// The MCP server marshals service.RebalanceClusterResponse which uses JSON tags:
// job_id, progress, estimated_completion.
func convertMCPRebalanceClusterResponse(data map[string]interface{}) *cluster.RebalanceClusterResponse {
	resp := &cluster.RebalanceClusterResponse{}

	// Service type uses "job_id" JSON tag
	if v, ok := data["job_id"].(string); ok {
		resp.OperationID = v
	}
	// PascalCase fallback (Go struct marshaling without JSON tags)
	if resp.OperationID == "" {
		if v, ok := data["JobID"].(string); ok {
			resp.OperationID = v
		}
	}
	// REST-style response fallback
	if resp.OperationID == "" {
		if v, ok := data["operation_id"].(string); ok {
			resp.OperationID = v
		}
	}

	// Service type uses "estimated_completion" JSON tag
	if v, ok := data["estimated_completion"].(float64); ok {
		resp.Started = int64(v)
	}
	// PascalCase fallback
	if resp.Started == 0 {
		if v, ok := data["EstimatedCompletion"].(float64); ok {
			resp.Started = int64(v)
		}
	}

	return resp
}

// convertMCPGetRebalanceProgressResponse converts a raw map response to the SDK GetRebalanceProgressResponse.
// The MCP server marshals service.GetRebalanceProgressResponse which uses JSON tags:
// operation_id, status, progress, message, shards_moved, total_shards, start_time, elapsed_seconds, error.
func convertMCPGetRebalanceProgressResponse(data map[string]interface{}) *cluster.GetRebalanceProgressResponse {
	resp := &cluster.GetRebalanceProgressResponse{}

	if v, ok := data["operation_id"].(string); ok {
		resp.OperationID = v
	} else if v, ok := data["OperationID"].(string); ok {
		resp.OperationID = v
	}

	if v, ok := data["status"].(string); ok {
		resp.Status = v
	} else if v, ok := data["Status"].(string); ok {
		resp.Status = v
	}

	if v, ok := data["progress"].(float64); ok {
		resp.PercentComplete = v
	} else if v, ok := data["Progress"].(float64); ok {
		resp.PercentComplete = v
	}

	if v, ok := data["shards_moved"].(float64); ok {
		resp.ShardsMoved = int32(v)
	} else if v, ok := data["ShardsMoved"].(float64); ok {
		resp.ShardsMoved = int32(v)
	}

	if v, ok := data["total_shards"].(float64); ok {
		resp.TotalShards = int32(v)
	} else if v, ok := data["TotalShards"].(float64); ok {
		resp.TotalShards = int32(v)
	}

	if v, ok := data["elapsed_seconds"].(float64); ok {
		resp.ElapsedTime = int64(v * 1e9) // Convert seconds to nanoseconds
	} else if v, ok := data["ElapsedSeconds"].(float64); ok {
		resp.ElapsedTime = int64(v * 1e9)
	} else if v, ok := data["elapsed_time"].(float64); ok {
		resp.ElapsedTime = int64(v)
	}

	return resp
}
