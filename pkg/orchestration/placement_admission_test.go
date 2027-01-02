// Copyright (c) 2025 Jeremy Hahn
// SPDX-License-Identifier: AGPL-3.0-only

package orchestration

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jeremyhahn/go-quicbaas/pkg/fleetregistry"
)

// staticLoad is a FleetLoadReporter with a fixed answer.
type staticLoad map[string]int

func (l staticLoad) LiveJobsByHost() map[string]int { return l }

// admissionNode is a healthy, measured node of tenant on host.
func admissionNode(tenant, id, host string, width int, now time.Time) *fleetregistry.FleetNode {
	node := measuredNode(id, now)
	node.TenantID, node.Host, node.MaxConcurrentJobs = tenant, host, width
	return node
}

func newTestPlacementAdmission(t *testing.T, registry fleetregistry.FleetRegistry, load FleetLoadReporter, now time.Time) *FleetPlacementAdmission {
	t.Helper()
	a, err := NewFleetPlacementAdmission(registry, defaultAdmission(t), load, func() time.Time { return now })
	if err != nil {
		t.Fatalf("NewFleetPlacementAdmission: %v", err)
	}
	return a
}

func wantAdmissionRefused(t *testing.T, err error) *PlacementAdmissionRefusedError {
	t.Helper()
	if !errors.Is(err, ErrPlacementAdmissionRefused) {
		t.Fatalf("AdmitPlacement = %v, want ErrPlacementAdmissionRefused", err)
	}
	var refused *PlacementAdmissionRefusedError
	if !errors.As(err, &refused) {
		t.Fatalf("AdmitPlacement = %T, want *PlacementAdmissionRefusedError", err)
	}
	return refused
}

func TestPlacementAdmission_NewRefusesANilArgument(t *testing.T) {
	t.Parallel()
	registry := &staticFleetRegistry{}
	admission := defaultAdmission(t)
	load := staticLoad{}
	if _, err := NewFleetPlacementAdmission(nil, admission, load, nil); err == nil {
		t.Fatal("nil registry accepted")
	}
	if _, err := NewFleetPlacementAdmission(registry, nil, load, nil); err == nil {
		t.Fatal("nil admission accepted")
	}
	if _, err := NewFleetPlacementAdmission(registry, admission, nil, nil); err == nil {
		t.Fatal("nil load reporter accepted")
	}
	a, err := NewFleetPlacementAdmission(registry, admission, load, nil)
	if err != nil || a.now == nil {
		t.Fatalf("nil now = %v, %v; want time.Now", a, err)
	}
}

// A registry record names a daemon's host:port, and a drift finding names the
// host alone. The destination is matched by host, and each node on it is
// judged at the load of its own endpoint.
func TestPlacementAdmission_MatchesANodeByHostWithoutItsPort(t *testing.T) {
	t.Parallel()
	now := time.Now()
	registry := &staticFleetRegistry{byTenant: map[string][]*fleetregistry.FleetNode{
		"tenant-a": {
			admissionNode("tenant-a", "n1", "host-b:9443", 1, now),
			admissionNode("tenant-a", "n2", "host-b:9444", 1, now),
		},
	}}

	a := newTestPlacementAdmission(t, registry, staticLoad{"host-b:9443": 1}, now)
	if err := a.AdmitPlacement(context.Background(), "tenant-a", "host-b", nil); err != nil {
		t.Fatalf("AdmitPlacement = %v, want admitted on the node with room", err)
	}

	a = newTestPlacementAdmission(t, registry, staticLoad{"host-b:9443": 1, "host-b:9444": 1}, now)
	refused := wantAdmissionRefused(t, a.AdmitPlacement(context.Background(), "tenant-a", "host-b", nil))
	if len(refused.Refusals) != 2 {
		t.Fatalf("refusals = %v, want one per full node", refused.Refusals)
	}
}

func TestPlacementAdmission_AHealthyNodeWithRoomAdmits(t *testing.T) {
	t.Parallel()
	now := time.Now()
	registry := &staticFleetRegistry{byTenant: map[string][]*fleetregistry.FleetNode{
		"tenant-a": {admissionNode("tenant-a", "n1", "host-b", 4, now)},
	}}
	a := newTestPlacementAdmission(t, registry, staticLoad{"host-b": 1}, now)
	if err := a.AdmitPlacement(context.Background(), "tenant-a", "host-b", nil); err != nil {
		t.Fatalf("AdmitPlacement = %v, want admitted", err)
	}
}

// A role's own resource profile sizes the destination: a node with room for
// the fleet's average job has none for one far larger, and a profile nothing
// can be divided by is refused.
func TestPlacementAdmission_TheRolesProfileSizesTheRoom(t *testing.T) {
	t.Parallel()
	now := time.Now()
	registry := &staticFleetRegistry{byTenant: map[string][]*fleetregistry.FleetNode{
		"tenant-a": {admissionNode("tenant-a", "n1", "host-b", 4, now)},
	}}
	a := newTestPlacementAdmission(t, registry, staticLoad{}, now)
	small := &FleetJobProfile{CPUCores: 0.01, MemoryBytes: 1 << 20}
	if err := a.AdmitPlacement(context.Background(), "tenant-a", "host-b", small); err != nil {
		t.Fatalf("small profile = %v, want admitted", err)
	}
	huge := &FleetJobProfile{CPUCores: 0.01, MemoryBytes: 1 << 50}
	if refused := wantAdmissionRefused(t, a.AdmitPlacement(context.Background(), "tenant-a", "host-b", huge)); len(refused.Refusals) != 1 {
		t.Fatalf("huge profile refusals = %v, want the node's own", refused.Refusals)
	}
	if refused := wantAdmissionRefused(t, a.AdmitPlacement(context.Background(), "tenant-a", "host-b", &FleetJobProfile{})); refused.Cause == nil {
		t.Fatal("an invalid profile was refused without its cause")
	}
}

func TestPlacementAdmission_OneAdmittingNodeOnTheHostIsEnough(t *testing.T) {
	t.Parallel()
	now := time.Now()
	stale := admissionNode("tenant-a", "n0", "host-b", 4, now)
	stale.HostMetrics = nil
	registry := &staticFleetRegistry{byTenant: map[string][]*fleetregistry.FleetNode{
		"tenant-a": {stale, admissionNode("tenant-a", "n1", "host-b", 4, now)},
	}}
	a := newTestPlacementAdmission(t, registry, staticLoad{}, now)
	if err := a.AdmitPlacement(context.Background(), "tenant-a", "host-b", nil); err != nil {
		t.Fatalf("AdmitPlacement = %v, want admitted", err)
	}
}

func TestPlacementAdmission_AnUnhealthyOrFullNodeIsRefusedWithItsReason(t *testing.T) {
	t.Parallel()
	now := time.Now()
	unhealthy := admissionNode("tenant-a", "n1", "host-b", 4, now)
	unhealthy.HostMetrics = nil
	cases := []struct {
		name string
		node *fleetregistry.FleetNode
		load staticLoad
		want FleetAdmissionReason
	}{
		{"unhealthy", unhealthy, staticLoad{}, FleetAdmissionUnhealthy},
		{"at width", admissionNode("tenant-a", "n1", "host-b", 2, now), staticLoad{"host-b": 2}, FleetAdmissionAtWidth},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			registry := &staticFleetRegistry{byTenant: map[string][]*fleetregistry.FleetNode{"tenant-a": {tc.node}}}
			a := newTestPlacementAdmission(t, registry, tc.load, now)
			refused := wantAdmissionRefused(t, a.AdmitPlacement(context.Background(), "tenant-a", "host-b", nil))
			if len(refused.Refusals) != 1 || refused.Refusals[0].Reason != tc.want {
				t.Fatalf("refusals = %+v, want one %s", refused.Refusals, tc.want)
			}
			if !strings.Contains(refused.Error(), string(tc.want)) {
				t.Fatalf("error %q does not name %s", refused.Error(), tc.want)
			}
		})
	}
}

func TestPlacementAdmission_AnUnknownHostIsRefused(t *testing.T) {
	t.Parallel()
	now := time.Now()
	registry := &staticFleetRegistry{byTenant: map[string][]*fleetregistry.FleetNode{
		"tenant-a": {admissionNode("tenant-a", "n1", "host-b", 4, now)},
	}}
	a := newTestPlacementAdmission(t, registry, staticLoad{}, now)
	refused := wantAdmissionRefused(t, a.AdmitPlacement(context.Background(), "tenant-a", "host-z", nil))
	if refused.Reason != "no registered node" || len(refused.Refusals) != 0 {
		t.Fatalf("refused = %+v, want no registered node", refused)
	}
	wantAdmissionRefused(t, a.AdmitPlacement(context.Background(), "tenant-a", "", nil))
	wantAdmissionRefused(t, a.AdmitPlacement(context.Background(), "", "host-b", nil))
}

func TestPlacementAdmission_ARegistryErrorIsARefusal(t *testing.T) {
	t.Parallel()
	boom := errors.New("registry down")
	a := newTestPlacementAdmission(t, &erroringFleetRegistry{err: boom}, staticLoad{}, time.Now())
	err := a.AdmitPlacement(context.Background(), "tenant-a", "host-b", nil)
	wantAdmissionRefused(t, err)
	if !errors.Is(err, boom) {
		t.Fatalf("AdmitPlacement = %v, want it to carry the registry's error", err)
	}
}

func TestPlacementAdmission_AnotherTenantsNodeNeverAdmits(t *testing.T) {
	t.Parallel()
	now := time.Now()
	// A registry that leaks tenant-b's node into tenant-a's list still does
	// not make host-b a destination for tenant-a.
	registry := &staticFleetRegistry{byTenant: map[string][]*fleetregistry.FleetNode{
		"tenant-a": {admissionNode("tenant-b", "n1", "host-b", 4, now)},
		"tenant-b": {admissionNode("tenant-b", "n1", "host-b", 4, now)},
	}}
	a := newTestPlacementAdmission(t, registry, staticLoad{}, now)
	refused := wantAdmissionRefused(t, a.AdmitPlacement(context.Background(), "tenant-a", "host-b", nil))
	if refused.Reason != "no registered node" {
		t.Fatalf("refused = %+v, want no registered node", refused)
	}
	if err := a.AdmitPlacement(context.Background(), "tenant-b", "host-b", nil); err != nil {
		t.Fatalf("tenant-b AdmitPlacement = %v, want admitted", err)
	}
}
