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
	"testing"

	qrdbservice "github.com/jeremyhahn/go-qrdb/pkg/service"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/metadata"
)

// fakeBearerRebalanceClient records the authorization metadata each call
// carries and answers with fixed, distinguishable responses.
type fakeBearerRebalanceClient struct {
	seen   map[string][]string
	stats  *QRDBShardStatsResponse
	plan   *QRDBRebalancePlan
	result *QRDBRebalanceResult
	report *QRDBImbalanceReport
}

func (f *fakeBearerRebalanceClient) record(ctx context.Context, verb string) {
	md, _ := metadata.FromOutgoingContext(ctx)
	f.seen[verb] = md.Get("authorization")
}

func (f *fakeBearerRebalanceClient) GetShardStats(ctx context.Context, _ uint64) (*QRDBShardStatsResponse, error) {
	f.record(ctx, "GetShardStats")
	return f.stats, nil
}

func (f *fakeBearerRebalanceClient) CreateRebalancePlan(ctx context.Context, _ *QRDBRebalancePlanRequest) (*QRDBRebalancePlan, error) {
	f.record(ctx, "CreateRebalancePlan")
	return f.plan, nil
}

func (f *fakeBearerRebalanceClient) ExecuteRebalance(ctx context.Context, _ *QRDBRebalancePlan) (*QRDBRebalanceResult, error) {
	f.record(ctx, "ExecuteRebalance")
	return f.result, nil
}

func (f *fakeBearerRebalanceClient) GetImbalanceReport(ctx context.Context) (*QRDBImbalanceReport, error) {
	f.record(ctx, "GetImbalanceReport")
	return f.report, nil
}

func TestQRDBRebalance_BearerClientForwardsEveryVerb(t *testing.T) {
	fake := &fakeBearerRebalanceClient{
		seen:   map[string][]string{},
		stats:  &QRDBShardStatsResponse{ShardID: 7},
		plan:   &QRDBRebalancePlan{},
		result: &QRDBRebalanceResult{},
		report: &QRDBImbalanceReport{},
	}
	b := &qrdbBearerRebalanceClient{inner: fake, bearer: "Bearer x"}
	ctx := context.Background()

	stats, err := b.GetShardStats(ctx, 7)
	require.NoError(t, err)
	assert.Same(t, fake.stats, stats)
	assert.Equal(t, uint64(7), stats.ShardID)

	plan, err := b.CreateRebalancePlan(ctx, &QRDBRebalancePlanRequest{})
	require.NoError(t, err)
	assert.Same(t, fake.plan, plan)

	result, err := b.ExecuteRebalance(ctx, plan)
	require.NoError(t, err)
	assert.Same(t, fake.result, result)

	report, err := b.GetImbalanceReport(ctx)
	require.NoError(t, err)
	assert.Same(t, fake.report, report)

	for _, verb := range []string{"GetShardStats", "CreateRebalancePlan", "ExecuteRebalance", "GetImbalanceReport"} {
		assert.Equal(t, []string{"Bearer x"}, fake.seen[verb], verb)
	}
}

// mdRecordingRebalanceService records the authorization metadata its
// context carries, incoming and outgoing.
type mdRecordingRebalanceService struct {
	QRDBRebalanceServicer
	calls int
	auth  []string
}

func (s *mdRecordingRebalanceService) GetShardStats(ctx context.Context, shardID uint64) (*qrdbservice.ShardStats, error) {
	s.calls++
	if md, ok := metadata.FromIncomingContext(ctx); ok {
		s.auth = append(s.auth, md.Get("authorization")...)
	}
	if md, ok := metadata.FromOutgoingContext(ctx); ok {
		s.auth = append(s.auth, md.Get("authorization")...)
	}
	return &qrdbservice.ShardStats{ShardID: shardID}, nil
}

// TestQRDBRebalance_EmbeddedNeverCarriesBearer: with WithEmbeddedQRDB and a
// gRPC outer transport holding a platform token, the in-process Rebalance
// servicer must never see that token.
func TestQRDBRebalance_EmbeddedNeverCarriesBearer(t *testing.T) {
	for _, tt := range []TransportType{TransportGRPC, TransportUnix} {
		reb := &mdRecordingRebalanceService{}
		c := buildEmbeddedQRDBClient(t, QRDBEmbeddedServicers{KV: stubKVService{}, Admin: stubAdminService{}, Rebalance: reb})
		require.NoError(t, WithAuthToken("platform-secret")(c.opts))
		c.opts.transportType = tt

		rc, err := c.QRDBRebalance()
		require.NoError(t, err, tt)
		_, isBearer := rc.(*qrdbBearerRebalanceClient)
		assert.False(t, isBearer, "%v: embedded rebalance client carries a bearer", tt)

		_, err = rc.GetShardStats(context.Background(), 3)
		require.NoError(t, err, tt)
		assert.Equal(t, 1, reb.calls, tt)
		assert.Empty(t, reb.auth, "%v: embedded servicer saw authorization metadata", tt)
	}
}
