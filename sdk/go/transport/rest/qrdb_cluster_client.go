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
	"strconv"
	"time"

	qrdbtransport "github.com/jeremyhahn/go-qrdb/sdk/go/transport"

	"github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/qrdbcluster"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport/internal/qrdbclusterwire"
)

const qrdbClusterComponent = "rest.QRDBClusterClient"

// QRDBClusterClient is go-qrdb's cluster membership and rebalance surface
// over this transport. Requests go through doJSONResult, so they carry the
// transport's bearer. Paths and wire shapes follow go-qrdb's own REST
// transport: GET /peers, GET /admin/shards/{id}/state, POST
// /membership/add and /membership/remove, and /v1/rebalance/*.
type QRDBClusterClient struct {
	*qrdbclusterwire.Membership
	t *Transport
}

var (
	_ qrdbcluster.Membership      = (*QRDBClusterClient)(nil)
	_ qrdbcluster.RebalanceClient = (*QRDBClusterClient)(nil)
)

// QRDBCluster returns go-qrdb's cluster membership and rebalance client over
// this transport.
func (t *Transport) QRDBCluster() *QRDBClusterClient {
	c := &QRDBClusterClient{t: t}
	c.Membership = qrdbclusterwire.New(restClusterBackend{t: t})
	return c
}

// qrdbClusterCall sends one request and decodes its reply into v, refusing an empty,
// null or unreadable body.
func (t *Transport) qrdbClusterCall(ctx context.Context, what, method, path string, body, v any) error {
	var raw json.RawMessage
	if err := doJSONResult(ctx, t, qrdbClusterComponent, method, path, body, &raw); err != nil {
		return err
	}
	return qrdbclusterwire.DecodeReply(qrdbClusterComponent, what, raw, v)
}

type restClusterBackend struct{ t *Transport }

func (b restClusterBackend) Peers(ctx context.Context) (*qrdbtransport.PeersResponse, error) {
	var resp qrdbtransport.PeersResponse
	if err := b.t.qrdbClusterCall(ctx, "Peers", http.MethodGet, "/peers", nil, &resp); err != nil {
		return nil, err
	}
	return &resp, nil
}

func (b restClusterBackend) ShardState(ctx context.Context, shardID uint64) (*qrdbtransport.ShardStateResponse, error) {
	var resp qrdbtransport.ShardStateResponse
	path := "/admin/shards/" + strconv.FormatUint(shardID, 10) + "/state"
	if err := b.t.qrdbClusterCall(ctx, "GetShardState", http.MethodGet, path, nil, &resp); err != nil {
		return nil, err
	}
	return &resp, nil
}

// restMembershipReply is go-qrdb's membership change reply: {"status":"ok"}
// on success.
type restMembershipReply struct {
	Status  string `json:"status"`
	Message string `json:"message"`
	Error   string `json:"error"`
}

func (b restClusterBackend) change(ctx context.Context, what, path string, body any) error {
	var reply restMembershipReply
	if err := b.t.qrdbClusterCall(ctx, what, http.MethodPost, path, body, &reply); err != nil {
		return err
	}
	if reply.Status != "ok" {
		msg := reply.Message
		if msg == "" {
			msg = reply.Error
		}
		if msg == "" && reply.Status != "" {
			msg = "status " + reply.Status
		}
		return qrdbclusterwire.NotSucceeded(qrdbClusterComponent, what, msg)
	}
	return nil
}

func (b restClusterBackend) AddMember(ctx context.Context, shardID, replicaID uint64, raftAddr, identity string) error {
	return b.change(ctx, "AddReplica", "/membership/add", qrdbtransport.AddMemberRequest{
		ShardID: shardID, ReplicaID: replicaID, Address: raftAddr, Identity: identity,
	})
}

func (b restClusterBackend) RemoveMember(ctx context.Context, shardID, replicaID uint64) error {
	return b.change(ctx, "RemoveReplica", "/membership/remove", qrdbtransport.RemoveMemberRequest{
		ShardID: shardID, ReplicaID: replicaID,
	})
}

// restClusterShardStats is GET /v1/rebalance/shards/{id}.
type restClusterShardStats struct {
	ShardID      uint64 `json:"shard_id"`
	KeyCount     uint64 `json:"key_count"`
	ByteCount    uint64 `json:"byte_count"`
	LeaderID     uint64 `json:"leader_id"`
	ReplicaCount int    `json:"replica_count"`
}

// GetShardStats is GET /v1/rebalance/shards/{id}.
func (c *QRDBClusterClient) GetShardStats(ctx context.Context, shardID uint64) (*qrdbcluster.ShardStatsResponse, error) {
	var w restClusterShardStats
	path := "/v1/rebalance/shards/" + strconv.FormatUint(shardID, 10)
	if err := c.t.qrdbClusterCall(ctx, "GetShardStats", http.MethodGet, path, nil, &w); err != nil {
		return nil, err
	}
	return &qrdbcluster.ShardStatsResponse{
		ShardID: w.ShardID, KeyCount: w.KeyCount, ByteCount: w.ByteCount,
		LeaderID: w.LeaderID, ReplicaCount: w.ReplicaCount,
	}, nil
}

type restClusterPlanRequest struct {
	MaxMoves      int     `json:"max_moves,omitempty"`
	DryRun        bool    `json:"dry_run,omitempty"`
	TargetBalance float64 `json:"target_balance,omitempty"`
}

type restClusterMove struct {
	ShardID        uint64 `json:"shard_id"`
	FromNode       string `json:"from_node"`
	ToNode         string `json:"to_node"`
	EstimatedBytes uint64 `json:"estimated_bytes"`
}

// restClusterPlan is the plan reply and the execute request body.
type restClusterPlan struct {
	Moves               []restClusterMove `json:"moves"`
	EstimatedDurationMs int64             `json:"estimated_duration_ms"`
	CurrentImbalance    float64           `json:"current_imbalance"`
}

// CreateRebalancePlan is POST /v1/rebalance/plan. A nil request is refused.
func (c *QRDBClusterClient) CreateRebalancePlan(ctx context.Context, req *qrdbcluster.RebalancePlanRequest) (*qrdbcluster.RebalancePlan, error) {
	if req == nil {
		return nil, errors.New(errors.CodeInvalidInput, qrdbClusterComponent, "CreateRebalancePlan: the request is nil")
	}
	var w restClusterPlan
	body := restClusterPlanRequest{MaxMoves: req.MaxMoves, DryRun: req.DryRun, TargetBalance: req.TargetBalance}
	if err := c.t.qrdbClusterCall(ctx, "CreateRebalancePlan", http.MethodPost, "/v1/rebalance/plan", body, &w); err != nil {
		return nil, err
	}
	plan := &qrdbcluster.RebalancePlan{
		Moves:             make([]qrdbcluster.RebalanceMove, len(w.Moves)),
		EstimatedDuration: time.Duration(w.EstimatedDurationMs) * time.Millisecond,
		CurrentImbalance:  w.CurrentImbalance,
	}
	for i, m := range w.Moves {
		plan.Moves[i] = qrdbcluster.RebalanceMove{ShardID: m.ShardID, FromNode: m.FromNode, ToNode: m.ToNode, EstimatedBytes: m.EstimatedBytes}
	}
	return plan, nil
}

type restClusterExecution struct {
	MovesCompleted int     `json:"moves_completed"`
	MovesFailed    int     `json:"moves_failed"`
	DurationMs     int64   `json:"duration_ms"`
	FinalImbalance float64 `json:"final_imbalance"`
}

// ExecuteRebalance is POST /v1/rebalance/execute. A nil plan is refused.
func (c *QRDBClusterClient) ExecuteRebalance(ctx context.Context, plan *qrdbcluster.RebalancePlan) (*qrdbcluster.RebalanceResult, error) {
	if plan == nil {
		return nil, errors.New(errors.CodeInvalidInput, qrdbClusterComponent, "ExecuteRebalance: the plan is nil")
	}
	body := restClusterPlan{
		Moves:               make([]restClusterMove, len(plan.Moves)),
		EstimatedDurationMs: plan.EstimatedDuration.Milliseconds(),
		CurrentImbalance:    plan.CurrentImbalance,
	}
	for i, m := range plan.Moves {
		body.Moves[i] = restClusterMove{ShardID: m.ShardID, FromNode: m.FromNode, ToNode: m.ToNode, EstimatedBytes: m.EstimatedBytes}
	}
	var w restClusterExecution
	if err := c.t.qrdbClusterCall(ctx, "ExecuteRebalance", http.MethodPost, "/v1/rebalance/execute", body, &w); err != nil {
		return nil, err
	}
	return &qrdbcluster.RebalanceResult{
		MovesCompleted: w.MovesCompleted, MovesFailed: w.MovesFailed,
		Duration: time.Duration(w.DurationMs) * time.Millisecond, FinalImbalance: w.FinalImbalance,
	}, nil
}

type restClusterReport struct {
	Nodes []struct {
		NodeID      string `json:"node_id"`
		Address     string `json:"address"`
		ShardCount  int    `json:"shard_count"`
		TotalKeys   uint64 `json:"total_keys"`
		TotalBytes  uint64 `json:"total_bytes"`
		LeaderCount int    `json:"leader_count"`
	} `json:"nodes"`
	ImbalanceScore float64  `json:"imbalance_score"`
	Hotspots       []string `json:"hotspots,omitempty"`
}

// GetImbalanceReport is GET /v1/rebalance/report.
func (c *QRDBClusterClient) GetImbalanceReport(ctx context.Context) (*qrdbcluster.ImbalanceReport, error) {
	var w restClusterReport
	if err := c.t.qrdbClusterCall(ctx, "GetImbalanceReport", http.MethodGet, "/v1/rebalance/report", nil, &w); err != nil {
		return nil, err
	}
	rep := &qrdbcluster.ImbalanceReport{Nodes: make([]qrdbcluster.NodeLoad, len(w.Nodes)), ImbalanceScore: w.ImbalanceScore, Hotspots: w.Hotspots}
	for i, n := range w.Nodes {
		rep.Nodes[i] = qrdbcluster.NodeLoad{
			NodeID: n.NodeID, Address: n.Address, ShardCount: n.ShardCount,
			TotalKeys: n.TotalKeys, TotalBytes: n.TotalBytes, LeaderCount: n.LeaderCount,
		}
	}
	return rep, nil
}
