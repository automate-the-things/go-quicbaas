//go:build !integration && raft && local && timeseries && rest && mcp

package server

import (
	"context"
	"testing"
	"time"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	qrdbv1 "github.com/jeremyhahn/go-qrdb/sdk/go/proto/qrdb/v1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"

	pb "github.com/jeremyhahn/go-quicbaas/api/proto"
	mcpapi "github.com/jeremyhahn/go-quicbaas/pkg/api/mcp"
	restapi "github.com/jeremyhahn/go-quicbaas/pkg/api/rest"
	"github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/logger"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	qbshards "github.com/jeremyhahn/go-quicbaas/pkg/shards"
)

// timeSeriesVerbs is what the service offers beyond its facade for time
// series, as the transports assert it.
type timeSeriesVerbs interface {
	service.QuicBaaS
	WritePoint(context.Context, *service.WritePointRequest) (*service.WritePointResponse, error)
	WriteBatch(context.Context, *service.WriteBatchRequest) (*service.WriteBatchResponse, error)
	TSQuery(context.Context, *service.TSQueryRequest) (*service.TSQueryResponse, error)
	DeleteSeries(context.Context, *service.TSDeleteRequest) (*service.TSDeleteResponse, error)
	GetRetentionPolicy(context.Context, *service.TSGetRetentionPolicyRequest) (*service.TSGetRetentionPolicyResponse, error)
	SetRetentionPolicy(context.Context, *service.TSSetRetentionPolicyRequest) (*service.TSSetRetentionPolicyResponse, error)
	ListMetrics(context.Context, *service.TSListMetricsRequest) (*service.TSListMetricsResponse, error)
}

// timeSeriesGates returns the permission every transport's gate names for one
// verb. A route or a tool that is not registered fails the test.
func timeSeriesGates(t *testing.T, rpc, route, tool string) map[string]string {
	t.Helper()
	gates := map[string]string{}

	method := pb.File_api_proto_quicbaas_proto.Services().ByName("QuicBaaS").Methods().ByName(protoreflect.Name(rpc))
	require.NotNil(t, method, "no gRPC method %s", rpc)
	perm, ok := proto.GetExtension(method.Options(), qrdbv1.E_Permission).(string)
	require.True(t, ok)
	gates["gRPC "+rpc] = perm

	if route != "" {
		for _, spec := range restapi.ModuleRoutes() {
			if spec.Method+" "+spec.Pattern == route {
				gates["REST "+route] = spec.Resource + ":" + spec.Action
			}
		}
		require.Contains(t, gates, "REST "+route)
	}
	if tool != "" {
		for _, spec := range mcpapi.ModuleTools() {
			if spec.Name == tool {
				gates["MCP "+tool] = spec.Resource + ":" + spec.Action
			}
		}
		require.Contains(t, gates, "MCP "+tool)
	}
	return gates
}

// TestTimeSeriesVerbs_TheGatesPermissionIsTheOneQRDBAsks runs each verb
// through the service on a node that authorizes every call. A user whose role
// holds exactly the permission a gate names passes go-qrdb, and a user of the
// same tenant without it is refused, so no caller a gate admits is refused
// one layer below.
func TestTimeSeriesVerbs_TheGatesPermissionIsTheOneQRDBAsks(t *testing.T) {
	srv := newEnforcingNode(t)
	built, err := service.NewServiceBuilder().
		WithLogger(logger.NewAdapter(srv.logger)).
		WithConfig(&service.ServiceConfig{NodeID: 1, Version: "test", Shards: []uint64{qbshards.PlatformShardID}}).
		WithQRDBClient(srv.qrdbClient).
		WithTimeSeriesStorage(newNodeTimeSeriesStorage(srv.GetQRDBNodeClient())).
		Build()
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, built.Close()) })
	svc, ok := built.(timeSeriesVerbs)
	require.True(t, ok, "the service offers the time-series verbs")

	now := time.Now()
	point := &service.WritePointRequest{Metric: "m", Value: 1, Timestamp: now}
	for _, verb := range []struct {
		rpc, route, tool string
		call             func(ctx context.Context) error
	}{
		{"TSWritePoint", "POST /api/v1/timeseries/write", "", func(ctx context.Context) error {
			_, err := svc.WritePoint(ctx, point)
			return err
		}},
		{"TSWriteBatch", "POST /api/v1/timeseries/write-batch", "", func(ctx context.Context) error {
			_, err := svc.WriteBatch(ctx, &service.WriteBatchRequest{Points: []*service.WritePointRequest{point}})
			return err
		}},
		{"TSQuery", "POST /api/v1/timeseries/query", "", func(ctx context.Context) error {
			_, err := svc.TSQuery(ctx, &service.TSQueryRequest{Metric: "m", StartTime: now.Add(-time.Hour), EndTime: now})
			return err
		}},
		{"TSDeleteSeries", "DELETE /api/v1/timeseries/series", "", func(ctx context.Context) error {
			_, err := svc.DeleteSeries(ctx, &service.TSDeleteRequest{Metric: "m"})
			return err
		}},
		{"TSGetRetentionPolicy", "GET /api/v1/timeseries/retention/{metric}", "", func(ctx context.Context) error {
			_, err := svc.GetRetentionPolicy(ctx, &service.TSGetRetentionPolicyRequest{Metric: "m"})
			return err
		}},
		{"TSSetRetentionPolicy", "PUT /api/v1/timeseries/retention/{metric}", "", func(ctx context.Context) error {
			_, err := svc.SetRetentionPolicy(ctx, &service.TSSetRetentionPolicyRequest{
				Metric: "m", Policy: &service.TSRetentionPolicy{Duration: time.Hour},
			})
			return err
		}},
		{"TSListMetrics", "GET /api/v1/timeseries/metrics", "", func(ctx context.Context) error {
			_, err := svc.ListMetrics(ctx, &service.TSListMetricsRequest{Limit: 10})
			return err
		}},
		{"Aggregate", "", "quicbaas_aggregate", func(ctx context.Context) error {
			_, err := svc.Aggregate(ctx, &service.AggregateRequest{
				EntityType: "reading", Function: service.AggregateFunctionSum, StartTime: 1, EndTime: 2,
			})
			return err
		}},
		{"TimeSeriesQuery", "", "", func(ctx context.Context) error {
			return svc.TimeSeriesQuery(ctx, &service.TimeSeriesQueryRequest{EntityType: "reading", StartTime: 1, EndTime: 2},
				make(chan *service.TimeSeriesQueryResponse, 1))
		}},
	} {
		t.Run(verb.rpc, func(t *testing.T) {
			gates := timeSeriesGates(t, verb.rpc, verb.route, verb.tool)
			want := gates["gRPC "+verb.rpc]
			for gate, perm := range gates {
				require.Equal(t, want, perm, "%s names another permission than the gRPC gate", gate)
			}
			tenant := "gate-" + verb.rpc
			role := defineRole(t, srv, tenant, want)

			err := verb.call(callerIn(tenant))
			var denied *qrdbsdk.PermissionDeniedError
			require.ErrorAs(t, err, &denied, "a user without %s is refused", want)
			var qbErr *errors.QBError
			require.ErrorAs(t, err, &qbErr)
			assert.Equal(t, errors.ErrForbidden, qbErr.Code, "a refusal is no server fault")

			assert.NoError(t, verb.call(callerIn(tenant, role)), "a user whose role holds %s alone is allowed", want)
		})
	}
}
