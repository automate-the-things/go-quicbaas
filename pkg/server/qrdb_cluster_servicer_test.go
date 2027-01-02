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
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/emptypb"

	qrdbgrpc "github.com/jeremyhahn/go-qrdb/pkg/api/grpc"
	"github.com/jeremyhahn/go-qrdb/pkg/api/grpc/proto/qrdbv1"
	qrdbservice "github.com/jeremyhahn/go-qrdb/pkg/service"
)

// stubRebalanceServicer records which methods the proxy delegated to it.
type stubRebalanceServicer struct {
	calls []string
}

func (s *stubRebalanceServicer) GetShardStats(context.Context, uint64) (*qrdbservice.ShardStats, error) {
	s.calls = append(s.calls, "GetShardStats")
	return &qrdbservice.ShardStats{}, nil
}

func (s *stubRebalanceServicer) CreateRebalancePlan(context.Context, *qrdbservice.RebalancePlanOptions) (*qrdbservice.RebalancePlanResult, error) {
	s.calls = append(s.calls, "CreateRebalancePlan")
	return &qrdbservice.RebalancePlanResult{}, nil
}

func (s *stubRebalanceServicer) ExecuteRebalance(context.Context, *qrdbservice.RebalancePlanResult) (*qrdbservice.RebalanceExecutionResult, error) {
	s.calls = append(s.calls, "ExecuteRebalance")
	return &qrdbservice.RebalanceExecutionResult{}, nil
}

func (s *stubRebalanceServicer) GetImbalanceReport(context.Context) (*qrdbservice.ImbalanceReportResult, error) {
	s.calls = append(s.calls, "GetImbalanceReport")
	return &qrdbservice.ImbalanceReportResult{}, nil
}

func callAllRebalanceMethods(p qrdbservice.RebalanceServicer) []error {
	ctx := context.Background()
	_, e1 := p.GetShardStats(ctx, 1)
	_, e2 := p.CreateRebalancePlan(ctx, &qrdbservice.RebalancePlanOptions{})
	_, e3 := p.ExecuteRebalance(ctx, &qrdbservice.RebalancePlanResult{})
	_, e4 := p.GetImbalanceReport(ctx)
	return []error{e1, e2, e3, e4}
}

func TestQRDBRebalanceServicerProxy_NotConfiguredWithoutNode(t *testing.T) {
	for _, p := range []*qrdbRebalanceServicerProxy{
		newQRDBRebalanceServicerProxy(nil),
		newQRDBRebalanceServicerProxy(withTempServer(t)),
	} {
		for _, err := range callAllRebalanceMethods(p) {
			var notConfigured *qrdbgrpc.ServiceNotConfiguredError
			require.True(t, errors.As(err, &notConfigured), "want ServiceNotConfiguredError, got %v", err)
			assert.Equal(t, "rebalance", notConfigured.Service)
		}
	}
}

func TestQRDBRebalanceServicerProxy_DelegatesToResolvedServicer(t *testing.T) {
	stub := &stubRebalanceServicer{}
	p := &qrdbRebalanceServicerProxy{resolve: func() qrdbservice.RebalanceServicer { return stub }}
	for _, err := range callAllRebalanceMethods(p) {
		require.NoError(t, err)
	}
	assert.Equal(t, []string{"GetShardStats", "CreateRebalancePlan", "ExecuteRebalance", "GetImbalanceReport"}, stub.calls)
}

func TestQRDBClusterOverQuicBaaSGRPC_ServesNodeClusterServices(t *testing.T) {
	srv := withTempServer(t)
	require.NoError(t, srv.initStandaloneQRDBNode())
	t.Cleanup(func() { _ = srv.stopQRDBNode() })
	require.NotNil(t, srv.GetQRDBRebalanceServicer(), "the embedded node must expose its rebalance service")

	client := serveQuicBaaSQRDBOverTCP(t, srv)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	_, err := client.Peers(ctx, &emptypb.Empty{})
	require.NoError(t, err, "Peers must reach the node's admin service")

	_, err = client.GetShardState(ctx, &qrdbv1.GetShardStateRequest{ShardId: 1})
	if err != nil {
		assert.NotEqual(t, codes.Unimplemented, status.Code(err), "GetShardState must not be unimplemented: %v", err)
	}

	_, err = client.RebalanceGetImbalanceReport(ctx, &emptypb.Empty{})
	if err != nil {
		assert.NotEqual(t, codes.Unimplemented, status.Code(err), "RebalanceGetImbalanceReport must not be unimplemented: %v", err)
	}
}

func TestQRDBClusterOverQuicBaaSGRPC_RebalanceUnimplementedWithoutNode(t *testing.T) {
	srv := withTempServer(t)
	client := serveQuicBaaSQRDBOverTCP(t, srv)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	_, err := client.RebalanceGetImbalanceReport(ctx, &emptypb.Empty{})
	require.Error(t, err)
	assert.Equal(t, codes.Unimplemented, status.Code(err), "want Unimplemented, not Internal: %v", err)

	_, err = client.RebalanceGetShardStats(ctx, &qrdbv1.RebalanceShardStatsRequest{ShardId: 1})
	require.Error(t, err)
	assert.Equal(t, codes.Unimplemented, status.Code(err), "want Unimplemented, not Internal: %v", err)
}
