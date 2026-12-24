// Copyright (c) 2026 Jeremy Hahn
// Copyright (c) 2026 Automate The Things, LLC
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

package server

import (
	"context"

	qrdbgrpc "github.com/jeremyhahn/go-qrdb/pkg/api/grpc"
	qrdbservice "github.com/jeremyhahn/go-qrdb/pkg/service"
)

// qrdbRebalanceServicerProxy serves the qrdb.v1.QRDBService Rebalance* RPCs
// on QuicBaaS's own gRPC servers (the Unix socket listener and the
// sealed-window server) from the embedded qrdb node's rebalance service.
//
// Registration runs before the node is built and unsealed, so the servicer
// is resolved PER CALL. While it is absent every call fails closed with
// go-qrdb's ServiceNotConfiguredError, which go-qrdb answers as
// Unimplemented, exactly as an unregistered rebalance service did.
type qrdbRebalanceServicerProxy struct {
	resolve func() qrdbservice.RebalanceServicer
}

var _ qrdbservice.RebalanceServicer = (*qrdbRebalanceServicerProxy)(nil)

// newQRDBRebalanceServicerProxy returns a proxy that resolves s's embedded
// node rebalance service per call. A nil s yields a proxy that always fails
// closed.
func newQRDBRebalanceServicerProxy(s *Server) *qrdbRebalanceServicerProxy {
	p := &qrdbRebalanceServicerProxy{}
	if s != nil {
		p.resolve = s.GetQRDBRebalanceServicer
	}
	return p
}

func (p *qrdbRebalanceServicerProxy) servicer() (qrdbservice.RebalanceServicer, error) {
	if p.resolve != nil {
		if svc := p.resolve(); svc != nil {
			return svc, nil
		}
	}
	return nil, &qrdbgrpc.ServiceNotConfiguredError{
		Service: "rebalance",
		Hint:    "embedded qrdb node absent or sealed",
	}
}

// GetShardStats delegates to the node's rebalance service.
func (p *qrdbRebalanceServicerProxy) GetShardStats(ctx context.Context, shardID uint64) (*qrdbservice.ShardStats, error) {
	svc, err := p.servicer()
	if err != nil {
		return nil, err
	}
	return svc.GetShardStats(ctx, shardID)
}

// CreateRebalancePlan delegates to the node's rebalance service.
func (p *qrdbRebalanceServicerProxy) CreateRebalancePlan(ctx context.Context, opts *qrdbservice.RebalancePlanOptions) (*qrdbservice.RebalancePlanResult, error) {
	svc, err := p.servicer()
	if err != nil {
		return nil, err
	}
	return svc.CreateRebalancePlan(ctx, opts)
}

// ExecuteRebalance delegates to the node's rebalance service.
func (p *qrdbRebalanceServicerProxy) ExecuteRebalance(ctx context.Context, plan *qrdbservice.RebalancePlanResult) (*qrdbservice.RebalanceExecutionResult, error) {
	svc, err := p.servicer()
	if err != nil {
		return nil, err
	}
	return svc.ExecuteRebalance(ctx, plan)
}

// GetImbalanceReport delegates to the node's rebalance service.
func (p *qrdbRebalanceServicerProxy) GetImbalanceReport(ctx context.Context) (*qrdbservice.ImbalanceReportResult, error) {
	svc, err := p.servicer()
	if err != nil {
		return nil, err
	}
	return svc.GetImbalanceReport(ctx)
}
