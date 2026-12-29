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

package orchestration

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/fleetregistry"
	"github.com/jeremyhahn/go-quicbaas/pkg/measure"
)

// memorySeries is an in-memory fleetregistry.TelemetrySeries test double: points are kept
// per tenant and filtered by metric, tags and time exactly as the time-series
// engine filters them.
type memorySeries struct {
	mu       sync.Mutex
	points   map[string][]fleetregistry.TelemetryPoint
	writeErr error
	queryErr error
}

func newMemorySeries() *memorySeries {
	return &memorySeries{points: make(map[string][]fleetregistry.TelemetryPoint)}
}

func (m *memorySeries) WritePoints(_ context.Context, tenantID string, points []fleetregistry.TelemetryPoint) error {
	if m.writeErr != nil {
		return m.writeErr
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.points[tenantID] = append(m.points[tenantID], points...)
	return nil
}

func (m *memorySeries) QueryPoints(_ context.Context, tenantID, metric string, match map[string]string, from, to time.Time) ([]fleetregistry.TelemetryPoint, error) {
	if m.queryErr != nil {
		return nil, m.queryErr
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []fleetregistry.TelemetryPoint
	for _, p := range m.points[tenantID] {
		if p.Metric != metric || p.At.Before(from) || p.At.After(to) {
			continue
		}
		matched := true
		for k, v := range match {
			if p.Tags[k] != v {
				matched = false
			}
		}
		if matched {
			out = append(out, p)
		}
	}
	return out, nil
}

func gpuSample(id string, watts float64) fleetregistry.DeviceSample {
	return fleetregistry.DeviceSample{
		Kind:             fleetregistry.DeviceGPU,
		ID:               id,
		Name:             "RTX",
		PowerWatts:       measure.Measured(watts),
		Utilization:      measure.Measured(0.9),
		MemoryUsedBytes:  measure.Measured(1024),
		MemoryTotalBytes: measure.Measured(4096),
	}
}

func TestFleetNodeHeartbeat_FilesDeviceTelemetryUnderTheNodesHost(t *testing.T) {
	t.Parallel()
	impl := newTestService(t)
	impl.SetFleetRegistry(fleetregistry.NewInMemoryFleetRegistry())
	series := newMemorySeries()
	store, err := fleetregistry.NewFleetTelemetryStore(series)
	require.NoError(t, err)
	impl.SetFleetTelemetryStore(store)
	ctx := context.Background()

	resp, err := impl.RegisterFleetNode(ctx, &fleetregistry.RegisterFleetNodeRequest{
		TenantID: "tenant-1", Name: "gpu-01", Host: "gpu-01:9091", NodeType: "agent-runtime",
	})
	require.NoError(t, err)

	observed := &fleetregistry.FleetNodeObservation{Backends: []string{"ollama"}, Devices: []fleetregistry.DeviceSample{gpuSample("GPU-1", 420)}}
	require.NoError(t, impl.FleetNodeHeartbeat(ctx, "tenant-1", resp.Node.ID, observed))

	points := series.points["tenant-1"]
	require.NotEmpty(t, points)
	assert.Equal(t, "gpu-01:9091", points[0].Tags["host"])
	assert.Equal(t, resp.Node.ID, points[0].Tags["node"])
}

func TestFleetNodeHeartbeat_TelemetryFailureDoesNotFailTheHeartbeat(t *testing.T) {
	t.Parallel()
	impl := newTestService(t)
	impl.SetFleetRegistry(fleetregistry.NewInMemoryFleetRegistry())
	series := newMemorySeries()
	series.writeErr = errors.New("disk full")
	store, err := fleetregistry.NewFleetTelemetryStore(series)
	require.NoError(t, err)
	impl.SetFleetTelemetryStore(store)
	ctx := context.Background()

	resp, err := impl.RegisterFleetNode(ctx, &fleetregistry.RegisterFleetNodeRequest{
		TenantID: "tenant-1", Name: "n", Host: "n:1", NodeType: "agent-runtime",
	})
	require.NoError(t, err)
	observed := &fleetregistry.FleetNodeObservation{Backends: []string{"ollama"}, Devices: []fleetregistry.DeviceSample{gpuSample("GPU-1", 1)}}
	assert.NoError(t, impl.FleetNodeHeartbeat(ctx, "tenant-1", resp.Node.ID, observed),
		"a heartbeat is a liveness signal first; telemetry storage must not report the node dead")

	// An unknown node is refused by the registry before telemetry is touched.
	assert.Error(t, impl.FleetNodeHeartbeat(ctx, "tenant-1", "no-such-node", observed))
}
