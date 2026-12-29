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
	"math"
	"testing"
	"time"

	"github.com/jeremyhahn/go-quicbaas/pkg/fleetregistry"
	"github.com/jeremyhahn/go-quicbaas/pkg/measure"
)

// healthyHostMetrics is a fully measured sample of a quiet host collected at.
func healthyHostMetrics(at time.Time) *fleetregistry.HostMetrics {
	return &fleetregistry.HostMetrics{
		CollectedAt:        at,
		CPUUtilization:     measure.Derived(0.25),
		CPUCount:           measure.Measured(16),
		Load1:              measure.Measured(2.5),
		Load5:              measure.Measured(2),
		Load15:             measure.Measured(1.5),
		MemTotalBytes:      measure.Measured(64 << 30),
		MemAvailableBytes:  measure.Measured(48 << 30),
		DiskTotalBytes:     measure.Measured(1 << 40),
		DiskAvailableBytes: measure.Measured(512 << 30),
	}
}

// A failed calculation (a division by a zero interval) produces NaN, and NaN
// compares false against every bound. It must never become a measurement
// (wp11 fail-open fix: NaN passed validation).
func TestHostMetrics_NaNIsNeverAMeasurement(t *testing.T) {
	sample := healthyHostMetrics(time.Now())
	sample.CPUUtilization = measure.Derived(math.NaN())
	sample.MemAvailableBytes = measure.Measured(math.Inf(1))

	if sample.CPUUtilization.Known() || sample.MemAvailableBytes.Known() {
		t.Fatal("a non-finite value became a known reading")
	}
	judge := defaultJudge(t)
	now := time.Now()
	verdict := judge.Judge(&fleetregistry.FleetNode{ID: "n", LastSeen: now.UnixNano(), HostMetrics: sample}, now)
	if verdict.Healthy || verdict.Reason != FleetNodeHealthUnmeasured {
		t.Fatalf("verdict = %+v, want unhealthy and unmeasured", verdict)
	}
}

func TestHeartbeat_RecordsTheReportedHostMetrics(t *testing.T) {
	registry := fleetregistry.NewInMemoryFleetRegistry()
	ctx := context.Background()
	if err := registry.RegisterFleetNode(ctx, &fleetregistry.FleetNode{ID: "n1", TenantID: "t", Name: "n1", Host: "h", NodeType: "claude-code"}); err != nil {
		t.Fatalf("RegisterFleetNode: %v", err)
	}
	sample := healthyHostMetrics(time.Now().Truncate(time.Second))
	observed := &fleetregistry.FleetNodeObservation{Backends: []string{"claude"}, HostMetrics: sample}
	if err := registry.Heartbeat(ctx, "t", "n1", observed); err != nil {
		t.Fatalf("Heartbeat: %v", err)
	}
	node, err := registry.GetFleetNode(ctx, "t", "n1")
	if err != nil {
		t.Fatalf("GetFleetNode: %v", err)
	}
	if node.HostMetrics == nil {
		t.Fatal("the reported sample was not recorded")
	}
	if got, _ := node.HostMetrics.MemAvailableBytes.Value(); got != 48<<30 {
		t.Errorf("mem available = %v, want 48 GiB", got)
	}
	if !node.HostMetrics.CollectedAt.Equal(sample.CollectedAt) {
		t.Errorf("collected_at = %v, want %v", node.HostMetrics.CollectedAt, sample.CollectedAt)
	}
}

func TestHeartbeat_SilenceOnHostMetricsKeepsTheSampleToAgeOut(t *testing.T) {
	registry := fleetregistry.NewInMemoryFleetRegistry()
	ctx := context.Background()
	if err := registry.RegisterFleetNode(ctx, &fleetregistry.FleetNode{ID: "n1", TenantID: "t", Name: "n1", Host: "h", NodeType: "claude-code"}); err != nil {
		t.Fatalf("RegisterFleetNode: %v", err)
	}
	first := healthyHostMetrics(time.Now().Add(-time.Hour))
	if err := registry.Heartbeat(ctx, "t", "n1", &fleetregistry.FleetNodeObservation{Backends: []string{"claude"}, HostMetrics: first}); err != nil {
		t.Fatalf("Heartbeat: %v", err)
	}
	if err := registry.Heartbeat(ctx, "t", "n1", &fleetregistry.FleetNodeObservation{Backends: []string{"claude"}}); err != nil {
		t.Fatalf("Heartbeat without metrics: %v", err)
	}
	if err := registry.Heartbeat(ctx, "t", "n1", nil); err != nil {
		t.Fatalf("bare Heartbeat: %v", err)
	}
	node, err := registry.GetFleetNode(ctx, "t", "n1")
	if err != nil {
		t.Fatalf("GetFleetNode: %v", err)
	}
	if node.HostMetrics == nil || !node.HostMetrics.CollectedAt.Equal(first.CollectedAt) {
		t.Fatalf("host metrics = %+v, want the earlier sample kept", node.HostMetrics)
	}
	// The kept sample is an hour old by its collection clock even though the
	// node heartbeated just now, so the verdict is stale, not healthy.
	verdict := defaultJudge(t).Judge(node, time.Now())
	if verdict.Healthy || verdict.Reason != FleetNodeHealthStale {
		t.Fatalf("verdict = %+v, want stale", verdict)
	}
}
