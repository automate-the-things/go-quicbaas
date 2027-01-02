//go:build rest && mcp && timeseries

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

package apimodule

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	"github.com/jeremyhahn/go-qrdb/sdk/go/transport"

	pb "github.com/jeremyhahn/go-quicbaas/api/proto"
	grpcapi "github.com/jeremyhahn/go-quicbaas/pkg/api/grpc"
	restapi "github.com/jeremyhahn/go-quicbaas/pkg/api/rest"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	"github.com/jeremyhahn/go-quicbaas/pkg/logger"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// refusingQRDB is a go-qrdb client and a time-series storage that refuse
// every call a time-series verb ends in.
type refusingQRDB struct {
	transport.Transport
	transport.KVClient
	transport.TimeSeriesClient
}

func (refusingQRDB) Close() error { return nil }

func (refusingQRDB) Scan(context.Context, string, ...transport.ReadOption) (map[string][]byte, error) {
	return nil, &qrdbsdk.PermissionDeniedError{}
}

func (refusingQRDB) TSWritePoint(context.Context, *transport.TSDataPoint) error {
	return &qrdbsdk.PermissionDeniedError{}
}

func (refusingQRDB) TSWriteBatch(context.Context, []transport.TSDataPoint) error {
	return &qrdbsdk.PermissionDeniedError{}
}

// refusingStorage is refusingQRDB as the service's time-series storage.
type refusingStorage struct{ interfaces.TimeSeriesStorage }

func (refusingStorage) QueryRich(context.Context, *interfaces.QueryRequest) (*interfaces.QueryResult, error) {
	return nil, &qrdbsdk.PermissionDeniedError{}
}

func (refusingStorage) DeleteSeries(context.Context, *interfaces.DeleteRequest) error {
	return &qrdbsdk.PermissionDeniedError{}
}

func (refusingStorage) GetRetentionPolicy(context.Context, string) (*interfaces.RetentionPolicy, error) {
	return nil, &qrdbsdk.PermissionDeniedError{}
}

func (refusingStorage) SetRetentionPolicy(context.Context, string, *interfaces.RetentionPolicy) error {
	return &qrdbsdk.PermissionDeniedError{}
}

func (refusingStorage) ListMetrics(context.Context, string, int) ([]string, error) {
	return nil, &qrdbsdk.PermissionDeniedError{}
}

// refusingProvider hands out one client for every shard.
type refusingProvider struct{ client *qrdbsdk.Client }

func (p refusingProvider) ForShard(uint64) (*qrdbsdk.Client, error) { return p.client, nil }
func (p refusingProvider) Close() error                             { return nil }

// timeSeriesQueryStream is the server side of a TimeSeriesQuery call.
type timeSeriesQueryStream struct {
	grpc.ServerStream
	ctx context.Context
}

func (s timeSeriesQueryStream) Context() context.Context               { return s.ctx }
func (s timeSeriesQueryStream) Send(*pb.TimeSeriesQueryResponse) error { return nil }

// TestTimeSeriesVerbs_AnswerARefusalAsARefusal: a call go-qrdb refuses
// reaches the caller of each time-series verb as 403 over REST and
// PermissionDenied over gRPC, not as a server fault.
func TestTimeSeriesVerbs_AnswerARefusalAsARefusal(t *testing.T) {
	client, err := qrdbsdk.NewClient(refusingQRDB{})
	require.NoError(t, err)
	log := newTestLogger(t)
	svc, err := service.NewServiceBuilder().
		WithLogger(logger.NewAdapter(log)).
		WithConfig(&service.ServiceConfig{NodeID: 1, Version: "test", Shards: []uint64{1}}).
		WithQRDBClient(refusingProvider{client: client}).
		WithTimeSeriesStorage(refusingStorage{}).
		Build()
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, svc.Close()) })
	ctx := tenantctx.WithTenant(context.Background(), "acme")

	restSrv, err := restapi.NewServer(svc, restapi.DefaultConfig(), log)
	require.NoError(t, err)
	const (
		point = `{"metric":"m","value":1,"timestamp":"2026-01-01T00:00:00Z"}`
		query = `{"metric":"m","start_time":"2026-01-01T00:00:00Z","end_time":"2026-01-02T00:00:00Z"}`
	)
	for _, tc := range []struct {
		method, pattern, path, body string
		handler                     http.HandlerFunc
	}{
		{http.MethodPost, "/write", "/write", point, restSrv.HandleWritePoint},
		{http.MethodPost, "/write-batch", "/write-batch", `{"points":[` + point + `]}`, restSrv.HandleWriteBatch},
		{http.MethodPost, "/query", "/query", query, restSrv.HandleTSQuery},
		{http.MethodDelete, "/series", "/series", `{"metric":"m"}`, restSrv.HandleDeleteSeries},
		{http.MethodGet, "/retention/{metric}", "/retention/m", "", restSrv.HandleGetRetentionPolicy},
		{http.MethodPut, "/retention/{metric}", "/retention/m", `{"policy":{"duration_sec":3600}}`, restSrv.HandleSetRetentionPolicy},
		{http.MethodGet, "/metrics", "/metrics", "", restSrv.HandleListMetrics},
	} {
		t.Run("REST "+tc.method+" "+tc.pattern, func(t *testing.T) {
			router := chi.NewRouter()
			router.Method(tc.method, tc.pattern, tc.handler)
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body)).WithContext(ctx))
			assert.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
		})
	}

	grpcSrv, err := grpcapi.NewServer(svc, log, 1, "test")
	require.NoError(t, err)
	for name, call := range map[string]func() error{
		"TSWritePoint": func() error {
			_, err := grpcSrv.TSWritePoint(ctx, &pb.TSWritePointRequest{Metric: "m", Value: 1, Timestamp: 1})
			return err
		},
		"TSWriteBatch": func() error {
			_, err := grpcSrv.TSWriteBatch(ctx, &pb.TSWriteBatchRequest{Points: []*pb.TSDataPoint{{Metric: "m", Value: 1, Timestamp: 1}}})
			return err
		},
		"TSQuery": func() error {
			_, err := grpcSrv.TSQuery(ctx, &pb.TSQueryRequest{Metric: "m", StartTime: 1, EndTime: 2})
			return err
		},
		"TSDeleteSeries": func() error {
			_, err := grpcSrv.TSDeleteSeries(ctx, &pb.TSDeleteSeriesRequest{Metric: "m"})
			return err
		},
		"TSGetRetentionPolicy": func() error {
			_, err := grpcSrv.TSGetRetentionPolicy(ctx, &pb.TSGetRetentionPolicyRequest{Metric: "m"})
			return err
		},
		"TSSetRetentionPolicy": func() error {
			_, err := grpcSrv.TSSetRetentionPolicy(ctx, &pb.TSSetRetentionPolicyRequest{Metric: "m", Policy: &pb.TSRetentionPolicy{}})
			return err
		},
		"TSListMetrics": func() error {
			_, err := grpcSrv.TSListMetrics(ctx, &pb.TSListMetricsRequest{Limit: 10})
			return err
		},
		"Aggregate": func() error {
			_, err := grpcSrv.Aggregate(ctx, &pb.AggregateRequest{
				EntityType: "reading", FieldName: "value", StartTime: 1, EndTime: 2,
				Function: pb.AggregateFunction_AGGREGATE_FUNCTION_SUM,
			})
			return err
		},
		"TimeSeriesQuery": func() error {
			return grpcSrv.TimeSeriesQuery(&pb.TimeSeriesQueryRequest{EntityType: "reading", StartTime: 1, EndTime: 2},
				timeSeriesQueryStream{ctx: ctx})
		},
	} {
		t.Run("gRPC "+name, func(t *testing.T) {
			err := call()
			assert.Equal(t, codes.PermissionDenied, status.Code(err), "%v", err)
		})
	}
}
