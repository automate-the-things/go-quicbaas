//go:build !integration && raft && local && timeseries

package server

import (
	"context"
	"testing"
	"time"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/fleetregistry"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

const aliceTenant = "tenant-a"

// callerIn returns the context of a request made by alice, a user of tenantID
// who holds roles.
func callerIn(tenantID string, roles ...string) context.Context {
	ctx := qrdbsdk.WithIdentity(context.Background(), &qrdbsdk.Identity{
		Subject:  "alice",
		TenantID: tenantID,
		Roles:    roles,
	})
	return tenantctx.WithTenant(ctx, tenantID)
}

// defineRole defines a role of tenantID that grants permissions, and returns
// its ID.
func defineRole(t *testing.T, srv *Server, tenantID string, permissions ...string) string {
	t.Helper()
	id := "caller-role-" + tenantID
	_, err := newNodeRoleStore(t, srv.getQRDBNode()).CreateRole(
		systemRoleWorkIn(context.Background(), tenantID), tenantID,
		iam.CreateRoleOptions{ID: id, Name: id, Permissions: permissions})
	require.NoError(t, err)
	return id
}

// TestNodeTimeSeriesStorage_CallsCarryTheCallersContext makes each call as a
// tenant user bound to that tenant and asserts go-qrdb's client receives the
// user's identity and tenant, not an anonymous context.
func TestNodeTimeSeriesStorage_CallsCarryTheCallersContext(t *testing.T) {
	srv := withTempServer(t)
	rec := &identityRecorder{}
	node := buildMemoryStandaloneNode(t, rec.binder(srv.bindServicePrincipalWhenAnonymous))
	t.Cleanup(func() { require.NoError(t, node.Close()) })
	srv.setQRDBNode(node)
	storage := newNodeTimeSeriesStorage(node.Client())

	// The outcome of each call is go-qrdb's to decide; the identity and
	// tenant it receives are what this test pins.
	for name, call := range map[string]func(ctx context.Context){
		"WriteBatch": func(ctx context.Context) {
			_ = storage.WriteBatch(ctx, []interfaces.DataPoint{{Metric: "m", Value: 1, Timestamp: time.Now()}})
		},
		"GetRetentionPolicy": func(ctx context.Context) { _, _ = storage.GetRetentionPolicy(ctx, "m") },
		"SetRetentionPolicy": func(ctx context.Context) {
			_ = storage.SetRetentionPolicy(ctx, "m", &interfaces.RetentionPolicy{Duration: time.Hour})
		},
		"ListMetrics": func(ctx context.Context) { _, _ = storage.ListMetrics(ctx, "", 10) },
	} {
		t.Run(name, func(t *testing.T) {
			rec.reset()
			call(callerIn(aliceTenant))

			subjects, tenants := rec.seen()
			require.NotEmpty(t, subjects, "the call never reached go-qrdb's client")
			for i, subject := range subjects {
				require.Equal(t, "alice", subject, "the call reached go-qrdb's client as another identity")
				require.Equal(t, aliceTenant, tenants[i])
			}
		})
	}
}

// TestNodeTimeSeriesStorage_ListMetricsNeedsTheUsersOwnPermission proves the
// service principal's timeseries:list_metrics does not reach a user's call.
func TestNodeTimeSeriesStorage_ListMetricsNeedsTheUsersOwnPermission(t *testing.T) {
	srv := newEnforcingNode(t)
	storage := newNodeTimeSeriesStorage(srv.GetQRDBNodeClient())
	role := defineRole(t, srv, aliceTenant, "timeseries:list_metrics")

	_, err := storage.ListMetrics(context.Background(), "", 10)
	require.NoError(t, err, "the node's own task lists the metrics")

	_, err = storage.ListMetrics(callerIn(aliceTenant), "", 10)
	var denied *qrdbsdk.PermissionDeniedError
	require.ErrorAs(t, err, &denied, "a user without the permission is refused")

	_, err = storage.ListMetrics(callerIn(aliceTenant, role), "", 10)
	require.NoError(t, err, "a user holding the permission is allowed")
}

// TestFleetTelemetrySeries_RetentionRunsAsTheServicePrincipal files a
// reporter's points as the reporter, who may not set a retention, and asserts
// the platform's policy is set on them, at the first write and at start.
func TestFleetTelemetrySeries_RetentionRunsAsTheServicePrincipal(t *testing.T) {
	srv := newEnforcingNode(t)
	storage := newNodeTimeSeriesStorage(srv.GetQRDBNodeClient())
	role := defineRole(t, srv, aliceTenant, "timeseries:write_batch", "timeseries:get_retention")
	series, err := newFleetTelemetrySeries(storage, time.Hour)
	require.NoError(t, err)
	points := []fleetregistry.TelemetryPoint{
		{Metric: fleetregistry.MetricDevicePowerWatts, Value: 1, At: time.Now()},
	}

	var denied *qrdbsdk.PermissionDeniedError
	require.ErrorAs(t, series.WritePoints(callerIn(aliceTenant), aliceTenant, points), &denied,
		"a reporter without the write permission is refused")

	ctx := callerIn(aliceTenant, role)
	require.NoError(t, series.WritePoints(ctx, aliceTenant, points))
	metric := service.TenantScopedMetric(aliceTenant, fleetregistry.MetricDevicePowerWatts)
	policy, err := storage.GetRetentionPolicy(ctx, metric)
	require.NoError(t, err)
	require.NotNil(t, policy, "the first write sets the retention")
	require.Equal(t, time.Hour, policy.Duration)

	restarted, err := newFleetTelemetrySeries(storage, 2*time.Hour)
	require.NoError(t, err)
	require.NoError(t, restarted.ApplyRetention())
	policy, err = storage.GetRetentionPolicy(ctx, metric)
	require.NoError(t, err)
	require.NotNil(t, policy)
	require.Equal(t, 2*time.Hour, policy.Duration, "the start applies the retention to stored series")
}
