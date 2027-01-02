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

package service

import (
	"context"
	stderrors "errors"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	"github.com/jeremyhahn/go-qrdb/sdk/go/transport"

	"github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// failingTimeSeriesStorage fails every call with err.
type failingTimeSeriesStorage struct{ err error }

func (f failingTimeSeriesStorage) WritePoint(context.Context, *interfaces.DataPoint) error {
	return f.err
}

func (f failingTimeSeriesStorage) WriteBatch(context.Context, []interfaces.DataPoint) error {
	return f.err
}

func (f failingTimeSeriesStorage) QueryRich(context.Context, *interfaces.QueryRequest) (*interfaces.QueryResult, error) {
	return nil, f.err
}

func (f failingTimeSeriesStorage) DeleteSeries(context.Context, *interfaces.DeleteRequest) error {
	return f.err
}

func (f failingTimeSeriesStorage) GetRetentionPolicy(context.Context, string) (*interfaces.RetentionPolicy, error) {
	return nil, f.err
}

func (f failingTimeSeriesStorage) SetRetentionPolicy(context.Context, string, *interfaces.RetentionPolicy) error {
	return f.err
}

func (f failingTimeSeriesStorage) ListMetrics(context.Context, string, int) ([]string, error) {
	return nil, f.err
}

// failingTimeSeriesTransport is a go-qrdb transport whose scan and
// time-series writes fail with err.
type failingTimeSeriesTransport struct {
	*svcBoostMockTransport
	transport.TimeSeriesClient
	err error
}

func (f *failingTimeSeriesTransport) TSWritePoint(context.Context, *transport.TSDataPoint) error {
	return f.err
}

func (f *failingTimeSeriesTransport) TSWriteBatch(context.Context, []transport.TSDataPoint) error {
	return f.err
}

// TestTimeSeriesService_RefusalIsForbidden: go-qrdb's refusal is a permission
// refusal at every time-series verb, and every other failure keeps the class
// the verb gives it.
func TestTimeSeriesService_RefusalIsForbidden(t *testing.T) {
	now := time.Now()
	point := &WritePointRequest{Metric: "m", Value: 1, Timestamp: now}
	writes := map[string]func(context.Context, *timeSeriesService) error{
		"WritePoint": func(ctx context.Context, ts *timeSeriesService) error {
			_, err := ts.WritePoint(ctx, point)
			return err
		},
		"WriteBatch": func(ctx context.Context, ts *timeSeriesService) error {
			_, err := ts.WriteBatch(ctx, &WriteBatchRequest{Points: []*WritePointRequest{point}})
			return err
		},
	}
	scans := map[string]func(context.Context, *timeSeriesService) error{
		"Aggregate": func(ctx context.Context, ts *timeSeriesService) error {
			_, err := ts.Aggregate(ctx, &AggregateRequest{EntityType: "reading", StartTime: 1, EndTime: 2})
			return err
		},
		"TimeSeriesQuery": func(ctx context.Context, ts *timeSeriesService) error {
			return ts.TimeSeriesQuery(ctx, &TimeSeriesQueryRequest{EntityType: "reading", StartTime: 1, EndTime: 2},
				make(chan *TimeSeriesQueryResponse, 1))
		},
	}
	stored := map[string]func(context.Context, *timeSeriesService) error{
		"TSQuery": func(ctx context.Context, ts *timeSeriesService) error {
			_, err := ts.TSQuery(ctx, &TSQueryRequest{Metric: "m", StartTime: now.Add(-time.Hour), EndTime: now})
			return err
		},
		"DeleteSeries": func(ctx context.Context, ts *timeSeriesService) error {
			_, err := ts.DeleteSeries(ctx, &TSDeleteRequest{Metric: "m"})
			return err
		},
		"GetRetentionPolicy": func(ctx context.Context, ts *timeSeriesService) error {
			_, err := ts.GetRetentionPolicy(ctx, &TSGetRetentionPolicyRequest{Metric: "m"})
			return err
		},
		"SetRetentionPolicy": func(ctx context.Context, ts *timeSeriesService) error {
			_, err := ts.SetRetentionPolicy(ctx, &TSSetRetentionPolicyRequest{
				Metric: "m", Policy: &TSRetentionPolicy{Duration: time.Hour},
			})
			return err
		},
		"ListMetrics": func(ctx context.Context, ts *timeSeriesService) error {
			_, err := ts.ListMetrics(ctx, &TSListMetricsRequest{Limit: 10})
			return err
		},
	}

	for _, path := range []struct {
		name      string
		verbs     map[string]func(context.Context, *timeSeriesService) error
		client    bool
		otherwise errors.ErrorCode
	}{
		{"client write", writes, true, errors.ErrRaft},
		{"direct write", writes, false, errors.ErrInternal},
		{"client scan", scans, true, errors.ErrRaft},
		{"storage", stored, true, errors.ErrInternal},
	} {
		for name, tc := range map[string]struct {
			cause error
			want  errors.ErrorCode
		}{
			"refused":     {fmt.Errorf("timeseries: %w", &qrdbsdk.PermissionDeniedError{}), errors.ErrForbidden},
			"unreachable": {stderrors.New("no leader available"), path.otherwise},
		} {
			svc := &quicBaaS{}
			if path.client {
				client, err := qrdbsdk.NewClient(&failingTimeSeriesTransport{
					svcBoostMockTransport: &svcBoostMockTransport{scanErr: tc.cause}, err: tc.cause,
				})
				require.NoError(t, err)
				svc.qrdbClient = &svcBoostMockQRDBProvider{client: client}
			}
			ts := &timeSeriesService{svc: svc, tsStorage: failingTimeSeriesStorage{err: tc.cause}, shardID: 1}
			for verb, call := range path.verbs {
				t.Run(path.name+"/"+verb+"/"+name, func(t *testing.T) {
					err := call(tenantctx.WithTenant(context.Background(), "acme"), ts)
					var qbErr *errors.QBError
					require.ErrorAs(t, err, &qbErr)
					assert.Equal(t, tc.want, qbErr.Code)
					assert.ErrorIs(t, err, tc.cause, "the cause is kept")
				})
			}
		}
	}
}
