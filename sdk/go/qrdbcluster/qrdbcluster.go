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

// Package qrdbcluster re-exports go-qrdb's cluster membership and rebalance
// clients for platform consoles, so a console reaches them through the
// QuicBaaS SDK (ClusterMgmt().QRDBCluster()) and keeps the SDK's credential
// handling instead of importing go-qrdb directly.
package qrdbcluster

import (
	"context"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	qrdbtransport "github.com/jeremyhahn/go-qrdb/sdk/go/transport"

	sdkerrors "github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
)

// ClusterClient is go-qrdb's cluster membership and leadership client.
type ClusterClient = qrdbsdk.ClusterClient

// Member is one replica of a shard, as ClusterClient reports it.
type Member = qrdbsdk.Member

// MembershipEvent is a membership snapshot emitted by WatchMembership.
type MembershipEvent = qrdbsdk.MembershipEvent

// APIProtocol names one of the client-facing API protocols a replica serves.
type APIProtocol = qrdbsdk.APIProtocol

// The client-facing API protocols a replica can advertise.
const (
	APIProtocolREST = qrdbsdk.APIProtocolREST
	APIProtocolGRPC = qrdbsdk.APIProtocolGRPC
	APIProtocolQUIC = qrdbsdk.APIProtocolQUIC
	APIProtocolMCP  = qrdbsdk.APIProtocolMCP
)

// ShardNotFoundError is returned when the shard is not in the node's
// membership view.
type ShardNotFoundError = qrdbsdk.ShardNotFoundError

// NoLeaderError is returned by leader-directed calls when the shard has no
// elected leader.
type NoLeaderError = qrdbsdk.NoLeaderError

// LeaderEndpointUnknownError is returned by LeaderEndpoint when the leader
// advertises no address for the requested protocol.
type LeaderEndpointUnknownError = qrdbsdk.LeaderEndpointUnknownError

// RebalanceClient is go-qrdb's shard statistics and rebalancing client.
type RebalanceClient = qrdbtransport.RebalanceClient

// Rebalance request and response types.
type (
	ShardStatsResponse   = qrdbtransport.ShardStatsResponse
	RebalancePlanRequest = qrdbtransport.RebalancePlanRequest
	RebalanceMove        = qrdbtransport.RebalanceMove
	RebalancePlan        = qrdbtransport.RebalancePlan
	RebalanceResult      = qrdbtransport.RebalanceResult
	NodeLoad             = qrdbtransport.NodeLoad
	ImbalanceReport      = qrdbtransport.ImbalanceReport
)

// Membership is the cluster membership surface of go-qrdb's ClusterClient.
type Membership interface {
	// Members returns the replicas of the shard.
	Members(ctx context.Context, shardID uint64) ([]Member, error)
	// LeaderEndpoint returns the address the shard's leader serves the
	// protocol on.
	LeaderEndpoint(ctx context.Context, shardID uint64, p APIProtocol) (string, error)
	// Leader returns the shard's leader replica, if it has one.
	Leader(ctx context.Context, shardID uint64) (replicaID uint64, hasLeader bool, err error)
	// AddReplica adds a replica to the shard.
	AddReplica(ctx context.Context, shardID, replicaID uint64, raftAddr, identity string) error
	// RemoveReplica removes a replica from the shard.
	RemoveReplica(ctx context.Context, shardID, replicaID uint64) error
	// WatchMembership streams membership snapshots until ctx is done.
	WatchMembership(ctx context.Context, shardID uint64) (<-chan MembershipEvent, error)
}

var _ Membership = (*ClusterClient)(nil)

// Clients holds go-qrdb's cluster clients. Rebalance is nil when the
// transport has no rebalance service.
type Clients struct {
	Membership Membership
	Rebalance  RebalanceClient
}

// New takes the cluster and rebalance clients from qc. When decorate is not
// nil, every call passes its ctx through decorate first (the SDK uses it to
// attach the caller's bearer); a nil decorate returns go-qrdb's clients
// unwrapped.
func New(qc *qrdbsdk.Client, decorate func(context.Context) context.Context) (*Clients, error) {
	if qc == nil {
		return nil, sdkerrors.NewInvalidInput("qrdbcluster.New", "the QRDB client is nil")
	}
	var m Membership = qc.Cluster()
	r := qc.Rebalance()
	if decorate != nil {
		m = decoratedMembership{inner: m, decorate: decorate}
		if r != nil {
			r = decoratedRebalance{inner: r, decorate: decorate}
		}
	}
	return &Clients{Membership: m, Rebalance: r}, nil
}

// decoratedMembership passes each call's ctx through decorate.
type decoratedMembership struct {
	inner    Membership
	decorate func(context.Context) context.Context
}

func (d decoratedMembership) Members(ctx context.Context, shardID uint64) ([]Member, error) {
	return d.inner.Members(d.decorate(ctx), shardID)
}

func (d decoratedMembership) LeaderEndpoint(ctx context.Context, shardID uint64, p APIProtocol) (string, error) {
	return d.inner.LeaderEndpoint(d.decorate(ctx), shardID, p)
}

func (d decoratedMembership) Leader(ctx context.Context, shardID uint64) (uint64, bool, error) {
	return d.inner.Leader(d.decorate(ctx), shardID)
}

func (d decoratedMembership) AddReplica(ctx context.Context, shardID, replicaID uint64, raftAddr, identity string) error {
	return d.inner.AddReplica(d.decorate(ctx), shardID, replicaID, raftAddr, identity)
}

func (d decoratedMembership) RemoveReplica(ctx context.Context, shardID, replicaID uint64) error {
	return d.inner.RemoveReplica(d.decorate(ctx), shardID, replicaID)
}

// WatchMembership decorates the ctx the watch polls with, so every poll
// carries the decoration.
func (d decoratedMembership) WatchMembership(ctx context.Context, shardID uint64) (<-chan MembershipEvent, error) {
	return d.inner.WatchMembership(d.decorate(ctx), shardID)
}

// decoratedRebalance passes each call's ctx through decorate.
type decoratedRebalance struct {
	inner    RebalanceClient
	decorate func(context.Context) context.Context
}

func (d decoratedRebalance) GetShardStats(ctx context.Context, shardID uint64) (*ShardStatsResponse, error) {
	return d.inner.GetShardStats(d.decorate(ctx), shardID)
}

func (d decoratedRebalance) CreateRebalancePlan(ctx context.Context, req *RebalancePlanRequest) (*RebalancePlan, error) {
	return d.inner.CreateRebalancePlan(d.decorate(ctx), req)
}

func (d decoratedRebalance) ExecuteRebalance(ctx context.Context, plan *RebalancePlan) (*RebalanceResult, error) {
	return d.inner.ExecuteRebalance(d.decorate(ctx), plan)
}

func (d decoratedRebalance) GetImbalanceReport(ctx context.Context) (*ImbalanceReport, error) {
	return d.inner.GetImbalanceReport(d.decorate(ctx))
}
