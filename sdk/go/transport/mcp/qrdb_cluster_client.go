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
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"time"

	qrdbtransport "github.com/jeremyhahn/go-qrdb/sdk/go/transport"

	"github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/qrdbcluster"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport/internal/qrdbclusterwire"
)

const qrdbClusterComponent = "mcp.QRDBClusterClient"

// QRDBClusterClient is go-qrdb's cluster membership and rebalance surface
// over this transport's MCP session. Calls go through callQRDBTool, so they
// carry the transport's token (WithMCPAuthToken, or WithAuthToken); a
// transport with only a user name and password is refused before anything
// is sent, as MCP has no password login. Tool
// names follow go-qrdb's own MCP transport: qrdb_peers, qrdb_shard_state,
// qrdb_add_member, qrdb_remove_member and qrdb_rebalance_*. Shard and
// replica IDs are sent as decimal strings, so an ID above 2^53 reaches the
// server exact.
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
	c.Membership = qrdbclusterwire.New(mcpClusterBackend{t: t})
	return c
}

// clusterID renders an ID as the decimal string go-qrdb's tools parse.
func clusterID(v uint64) string { return strconv.FormatUint(v, 10) }

// qrdbClusterCall calls one tool and decodes its text into v, refusing an
// empty, null or unreadable reply.
func (t *Transport) qrdbClusterCall(ctx context.Context, what, tool string, args map[string]interface{}, v any) error {
	text, err := t.callQRDBTool(ctx, tool, args)
	if err != nil {
		return err
	}
	return qrdbclusterwire.DecodeReply(qrdbClusterComponent, what, []byte(text), v)
}

type mcpClusterBackend struct{ t *Transport }

// mcpPeers mirrors go-qrdb's service.PeersInfo (PascalCase, no tags).
type mcpPeers struct {
	Shards []struct {
		ShardID  uint64
		LeaderID uint64
		Peers    []struct {
			ReplicaID uint64
			Address   string
			IsLeader  bool
		}
	}
}

func (b mcpClusterBackend) Peers(ctx context.Context) (*qrdbtransport.PeersResponse, error) {
	var w mcpPeers
	if err := b.t.qrdbClusterCall(ctx, "Peers", "qrdb_peers", map[string]interface{}{}, &w); err != nil {
		return nil, err
	}
	resp := &qrdbtransport.PeersResponse{Shards: make([]qrdbtransport.ShardPeers, len(w.Shards))}
	for i, sp := range w.Shards {
		peers := make([]qrdbtransport.PeerInfo, len(sp.Peers))
		for j, p := range sp.Peers {
			peers[j] = qrdbtransport.PeerInfo{ReplicaID: p.ReplicaID, Address: p.Address, IsLeader: p.IsLeader}
		}
		resp.Shards[i] = qrdbtransport.ShardPeers{ShardID: sp.ShardID, LeaderID: sp.LeaderID, Peers: peers}
	}
	return resp, nil
}

func (b mcpClusterBackend) ShardState(ctx context.Context, shardID uint64) (*qrdbtransport.ShardStateResponse, error) {
	// go-qrdb's service.ShardStateResponse has the field names of
	// qrdbtransport.ShardStateResponse and no tags; json matches them
	// case-insensitively.
	var w struct {
		ShardID           uint64
		ConfigChangeIndex uint64
		Term              uint64
		LeaderID          uint64
		HasLeader         bool
	}
	if err := b.t.qrdbClusterCall(ctx, "GetShardState", "qrdb_shard_state", map[string]interface{}{"shard_id": clusterID(shardID)}, &w); err != nil {
		return nil, err
	}
	return &qrdbtransport.ShardStateResponse{
		ShardID: w.ShardID, ConfigChangeIndex: w.ConfigChangeIndex, Term: w.Term,
		LeaderID: w.LeaderID, HasLeader: w.HasLeader,
	}, nil
}

// change calls a membership tool. go-qrdb answers "ok" on success; any other
// text, an empty one included, is an error carrying that text.
func (b mcpClusterBackend) change(ctx context.Context, what, tool string, args map[string]interface{}) error {
	text, err := b.t.callQRDBTool(ctx, tool, args)
	if err != nil {
		return err
	}
	if strings.TrimSpace(text) != "ok" {
		return qrdbclusterwire.NotSucceeded(qrdbClusterComponent, what, strings.TrimSpace(text))
	}
	return nil
}

func (b mcpClusterBackend) AddMember(ctx context.Context, shardID, replicaID uint64, raftAddr, identity string) error {
	args := map[string]interface{}{"shard_id": clusterID(shardID), "replica_id": clusterID(replicaID), "raft_addr": raftAddr}
	if identity != "" {
		args["identity"] = identity
	}
	return b.change(ctx, "AddReplica", "qrdb_add_member", args)
}

func (b mcpClusterBackend) RemoveMember(ctx context.Context, shardID, replicaID uint64) error {
	return b.change(ctx, "RemoveReplica", "qrdb_remove_member", map[string]interface{}{"shard_id": clusterID(shardID), "replica_id": clusterID(replicaID)})
}

// GetShardStats calls qrdb_rebalance_shard_stats.
func (c *QRDBClusterClient) GetShardStats(ctx context.Context, shardID uint64) (*qrdbcluster.ShardStatsResponse, error) {
	var w struct {
		ShardID      uint64
		KeyCount     uint64
		ByteCount    uint64
		LeaderID     uint64
		ReplicaCount int
	}
	if err := c.t.qrdbClusterCall(ctx, "GetShardStats", "qrdb_rebalance_shard_stats", map[string]interface{}{"shard_id": clusterID(shardID)}, &w); err != nil {
		return nil, err
	}
	return &qrdbcluster.ShardStatsResponse{
		ShardID: w.ShardID, KeyCount: w.KeyCount, ByteCount: w.ByteCount,
		LeaderID: w.LeaderID, ReplicaCount: w.ReplicaCount,
	}, nil
}

// mcpClusterPlan mirrors go-qrdb's service.RebalancePlanResult (PascalCase,
// durations in nanoseconds): the plan reply and the execute tool's plan.
type mcpClusterPlan struct {
	Moves []struct {
		ShardID        uint64
		FromNode       string
		ToNode         string
		EstimatedBytes uint64
	}
	EstimatedDuration time.Duration
	CurrentImbalance  float64
}

// CreateRebalancePlan calls qrdb_rebalance_plan. A nil request is refused.
func (c *QRDBClusterClient) CreateRebalancePlan(ctx context.Context, req *qrdbcluster.RebalancePlanRequest) (*qrdbcluster.RebalancePlan, error) {
	if req == nil {
		return nil, errors.New(errors.CodeInvalidInput, qrdbClusterComponent, "CreateRebalancePlan: the request is nil")
	}
	args := map[string]interface{}{}
	if req.MaxMoves != 0 {
		args["max_moves"] = req.MaxMoves
	}
	if req.DryRun {
		args["dry_run"] = true
	}
	if req.TargetBalance != 0 {
		args["target_balance"] = req.TargetBalance
	}
	var w mcpClusterPlan
	if err := c.t.qrdbClusterCall(ctx, "CreateRebalancePlan", "qrdb_rebalance_plan", args, &w); err != nil {
		return nil, err
	}
	plan := &qrdbcluster.RebalancePlan{
		Moves:             make([]qrdbcluster.RebalanceMove, len(w.Moves)),
		EstimatedDuration: w.EstimatedDuration,
		CurrentImbalance:  w.CurrentImbalance,
	}
	for i, m := range w.Moves {
		plan.Moves[i] = qrdbcluster.RebalanceMove{ShardID: m.ShardID, FromNode: m.FromNode, ToNode: m.ToNode, EstimatedBytes: m.EstimatedBytes}
	}
	return plan, nil
}

// ExecuteRebalance calls qrdb_rebalance_execute with the plan as JSON text,
// as go-qrdb's MCP transport does. A nil plan is refused.
func (c *QRDBClusterClient) ExecuteRebalance(ctx context.Context, plan *qrdbcluster.RebalancePlan) (*qrdbcluster.RebalanceResult, error) {
	if plan == nil {
		return nil, errors.New(errors.CodeInvalidInput, qrdbClusterComponent, "ExecuteRebalance: the plan is nil")
	}
	var wire mcpClusterPlan
	wire.EstimatedDuration, wire.CurrentImbalance = plan.EstimatedDuration, plan.CurrentImbalance
	for _, m := range plan.Moves {
		wire.Moves = append(wire.Moves, struct {
			ShardID        uint64
			FromNode       string
			ToNode         string
			EstimatedBytes uint64
		}{m.ShardID, m.FromNode, m.ToNode, m.EstimatedBytes})
	}
	planJSON, err := json.Marshal(wire)
	if err != nil {
		return nil, errors.Wrap(err, errors.CodeInvalidInput, qrdbClusterComponent, "ExecuteRebalance: encode the plan")
	}
	var w struct {
		MovesCompleted int
		MovesFailed    int
		Duration       time.Duration
		FinalImbalance float64
	}
	if err := c.t.qrdbClusterCall(ctx, "ExecuteRebalance", "qrdb_rebalance_execute", map[string]interface{}{"plan": string(planJSON)}, &w); err != nil {
		return nil, err
	}
	return &qrdbcluster.RebalanceResult{MovesCompleted: w.MovesCompleted, MovesFailed: w.MovesFailed, Duration: w.Duration, FinalImbalance: w.FinalImbalance}, nil
}

// GetImbalanceReport calls qrdb_rebalance_report.
func (c *QRDBClusterClient) GetImbalanceReport(ctx context.Context) (*qrdbcluster.ImbalanceReport, error) {
	var w struct {
		Nodes []struct {
			NodeID      string
			Address     string
			ShardCount  int
			TotalKeys   uint64
			TotalBytes  uint64
			LeaderCount int
		}
		ImbalanceScore float64
		Hotspots       []string
	}
	if err := c.t.qrdbClusterCall(ctx, "GetImbalanceReport", "qrdb_rebalance_report", map[string]interface{}{}, &w); err != nil {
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
