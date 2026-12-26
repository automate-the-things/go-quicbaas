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
	"slices"
	"sync"
	"time"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/fleetregistry"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// fleetTelemetrySeries files fleet device telemetry in the node's time-series
// storage — the qrdb node's own engine, reached through its SDK transport
// (node_timeseries_storage.go) — under each tenant's scoped metric names.
//
// Every fleet.device.* series carries a retention policy. It is applied to
// the series already stored at startup (ApplyRetention) and to a tenant's
// series on the tenant's first report after startup, so a tenant created
// while the node runs is covered too. Setting a policy is a keyed overwrite,
// so both are idempotent.
type fleetTelemetrySeries struct {
	storage   interfaces.TimeSeriesStorage
	retention time.Duration

	// retained holds the tenants whose series carry the policy in this
	// process's lifetime; a tenant is added only once its policy is set.
	retained sync.Map
}

// FleetTelemetryRetentionError reports a retention policy the node's
// time-series engine refused for a fleet device series.
type FleetTelemetryRetentionError struct {
	Metric string
	Cause  error
}

// Error implements error.
func (e *FleetTelemetryRetentionError) Error() string {
	return "fleet telemetry: setting the retention of " + e.Metric + ": " + e.Cause.Error()
}

// Unwrap returns the engine's error.
func (e *FleetTelemetryRetentionError) Unwrap() error { return e.Cause }

// FleetTelemetryRetentionInvalidError reports a retention that is not a
// positive duration.
type FleetTelemetryRetentionInvalidError struct {
	Retention time.Duration
}

// Error implements error.
func (e *FleetTelemetryRetentionInvalidError) Error() string {
	return "fleet telemetry: retention must be positive; got " + e.Retention.String()
}

// Compile-time interface check.
var _ fleetregistry.TelemetrySeries = (*fleetTelemetrySeries)(nil)

// errFleetTelemetryNoStorage reports a series built over no storage.
var errFleetTelemetryNoStorage = errors.New("fleet telemetry: time-series storage is not configured")

// newFleetTelemetrySeries returns a TelemetrySeries over storage whose series
// keep retention of raw points.
func newFleetTelemetrySeries(storage interfaces.TimeSeriesStorage, retention time.Duration) (*fleetTelemetrySeries, error) {
	if storage == nil {
		return nil, errFleetTelemetryNoStorage
	}
	if retention <= 0 {
		return nil, &FleetTelemetryRetentionInvalidError{Retention: retention}
	}
	return &fleetTelemetrySeries{storage: storage, retention: retention}, nil
}

// WritePoints implements fleetregistry.TelemetrySeries. The points are written
// as one batch, so a heartbeat's telemetry lands whole or not at all. The
// caller's context reaches the storage unchanged, so go-qrdb decides the write
// for the caller, in the caller's tenant. The tenant's first write in this
// process also sets its series' retention; a failure to is reported after the
// points are filed, and retried next write.
func (f *fleetTelemetrySeries) WritePoints(ctx context.Context, tenantID string, points []fleetregistry.TelemetryPoint) error {
	batch := make([]interfaces.DataPoint, len(points))
	for i, p := range points {
		batch[i] = interfaces.DataPoint{
			Metric:    service.TenantScopedMetric(tenantID, p.Metric),
			Tags:      p.Tags,
			Value:     p.Value,
			Timestamp: p.At,
		}
	}
	if err := f.storage.WriteBatch(ctx, batch); err != nil {
		return err
	}
	return f.retainTenant(ctx, tenantID)
}

// ApplyRetention sets the retention policy on every fleet device series
// already stored, under every tenant. It is run at startup, so series whose
// tenants never report again still age out.
func (f *fleetTelemetrySeries) ApplyRetention() error {
	// Startup work no caller is behind: the call is anonymous, and the
	// node's context binder decides what it runs as.
	ctx := context.Background()
	stored, err := f.storage.ListMetrics(ctx, "", 0)
	if err != nil {
		return err
	}
	for _, metric := range stored {
		if !isFleetDeviceSeries(metric) {
			continue
		}
		if err := f.setRetention(ctx, metric); err != nil {
			return err
		}
	}
	return nil
}

// retainTenant sets the retention policy on tenantID's fleet device series
// once per process lifetime.
func (f *fleetTelemetrySeries) retainTenant(ctx context.Context, tenantID string) error {
	if _, done := f.retained.Load(tenantID); done {
		return nil
	}
	// The policy is the platform's, not the reporting device's: the caller's
	// identity is removed on purpose, so the node's context binder runs the
	// call as the service principal. That principal acts only in the system
	// tenant, so the call is bound there; the policy is keyed by the metric's
	// name, which carries the tenant, and applies to the tenant's points.
	ctx = tenantctx.WithSystem(qrdbsdk.WithIdentity(ctx, nil))
	for _, metric := range fleetregistry.DeviceMetrics() {
		if err := f.setRetention(ctx, service.TenantScopedMetric(tenantID, metric)); err != nil {
			return err
		}
	}
	f.retained.Store(tenantID, struct{}{})
	return nil
}

// setRetention keeps metric's raw points for the series' retention.
func (f *fleetTelemetrySeries) setRetention(ctx context.Context, metric string) error {
	policy := &interfaces.RetentionPolicy{Duration: f.retention, Aggregation: interfaces.AggNone}
	if err := f.storage.SetRetentionPolicy(ctx, metric, policy); err != nil {
		return &FleetTelemetryRetentionError{Metric: metric, Cause: err}
	}
	return nil
}

// isFleetDeviceSeries reports whether a stored metric name is a fleet device
// series under any tenant.
func isFleetDeviceSeries(stored string) bool {
	_, metric, ok := service.SplitTenantScopedMetric(stored)
	return ok && slices.Contains(fleetregistry.DeviceMetrics(), metric)
}

// QueryPoints implements fleetregistry.TelemetrySeries.
func (f *fleetTelemetrySeries) QueryPoints(ctx context.Context, tenantID, metric string, match map[string]string, from, to time.Time) ([]fleetregistry.TelemetryPoint, error) {
	result, err := f.storage.QueryRich(ctx, &interfaces.QueryRequest{
		Metric:      service.TenantScopedMetric(tenantID, metric),
		Tags:        match,
		StartTime:   from,
		EndTime:     to,
		Aggregation: interfaces.AggNone,
	})
	if err != nil {
		return nil, err
	}
	points := make([]fleetregistry.TelemetryPoint, 0, len(result.Points))
	for _, p := range result.Points {
		if p == nil {
			continue
		}
		points = append(points, fleetregistry.TelemetryPoint{
			Metric: metric,
			Tags:   p.Tags,
			Value:  p.Value,
			At:     p.Timestamp,
		})
	}
	return points, nil
}
