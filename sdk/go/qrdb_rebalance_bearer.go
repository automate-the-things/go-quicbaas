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

package quicbaas

import (
	"context"

	"google.golang.org/grpc/metadata"
)

// qrdbBearerRebalanceClient forwards to go-qrdb's rebalance client and adds
// the platform bearer as outgoing gRPC authorization metadata on every call,
// the way the SDK's own gRPC transport does.
type qrdbBearerRebalanceClient struct {
	inner  QRDBRebalanceClient
	bearer string
}

var _ QRDBRebalanceClient = (*qrdbBearerRebalanceClient)(nil)

// GetShardStats forwards to go-qrdb's GetShardStats with the bearer attached.
func (b *qrdbBearerRebalanceClient) GetShardStats(ctx context.Context, shardID uint64) (*QRDBShardStatsResponse, error) {
	return b.inner.GetShardStats(metadata.AppendToOutgoingContext(ctx, "authorization", b.bearer), shardID)
}

// CreateRebalancePlan forwards to go-qrdb's CreateRebalancePlan with the
// bearer attached.
func (b *qrdbBearerRebalanceClient) CreateRebalancePlan(ctx context.Context, req *QRDBRebalancePlanRequest) (*QRDBRebalancePlan, error) {
	return b.inner.CreateRebalancePlan(metadata.AppendToOutgoingContext(ctx, "authorization", b.bearer), req)
}

// ExecuteRebalance forwards to go-qrdb's ExecuteRebalance with the bearer
// attached.
func (b *qrdbBearerRebalanceClient) ExecuteRebalance(ctx context.Context, plan *QRDBRebalancePlan) (*QRDBRebalanceResult, error) {
	return b.inner.ExecuteRebalance(metadata.AppendToOutgoingContext(ctx, "authorization", b.bearer), plan)
}

// GetImbalanceReport forwards to go-qrdb's GetImbalanceReport with the bearer
// attached.
func (b *qrdbBearerRebalanceClient) GetImbalanceReport(ctx context.Context) (*QRDBImbalanceReport, error) {
	return b.inner.GetImbalanceReport(metadata.AppendToOutgoingContext(ctx, "authorization", b.bearer))
}

// qrdbRebalanceView exposes only the rebalance methods of a QRDB sub-client.
// The embedded transport that serves rebalance also implements the KV and
// MVCC data clients; handing it out directly would let a caller type-assert
// the rebalance accessor into the data plane. The view forwards each call
// unchanged and adds no metadata.
type qrdbRebalanceView struct{ inner QRDBRebalanceClient }

var _ QRDBRebalanceClient = (*qrdbRebalanceView)(nil)

// GetShardStats forwards to the wrapped rebalance client.
func (v *qrdbRebalanceView) GetShardStats(ctx context.Context, shardID uint64) (*QRDBShardStatsResponse, error) {
	return v.inner.GetShardStats(ctx, shardID)
}

// CreateRebalancePlan forwards to the wrapped rebalance client.
func (v *qrdbRebalanceView) CreateRebalancePlan(ctx context.Context, req *QRDBRebalancePlanRequest) (*QRDBRebalancePlan, error) {
	return v.inner.CreateRebalancePlan(ctx, req)
}

// ExecuteRebalance forwards to the wrapped rebalance client.
func (v *qrdbRebalanceView) ExecuteRebalance(ctx context.Context, plan *QRDBRebalancePlan) (*QRDBRebalanceResult, error) {
	return v.inner.ExecuteRebalance(ctx, plan)
}

// GetImbalanceReport forwards to the wrapped rebalance client.
func (v *qrdbRebalanceView) GetImbalanceReport(ctx context.Context) (*QRDBImbalanceReport, error) {
	return v.inner.GetImbalanceReport(ctx)
}
