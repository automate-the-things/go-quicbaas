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

package sdlc

import (
	"context"
	"crypto"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
)

const placeTenant = "tenant-place"

var placeEpoch = time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)

// placeRegistry is a FleetRegistry fake holding nodes in memory. Only the
// reads the placer makes are implemented; the embedded interface panics on
// any other call.
type placeRegistry struct {
	orchestration.FleetRegistry
	mu    sync.Mutex
	nodes map[string]*orchestration.FleetNode
}

func (r *placeRegistry) put(node *orchestration.FleetNode) {
	r.mu.Lock()
	defer r.mu.Unlock()
	copied := *node
	r.nodes[node.ID] = &copied
}

func (r *placeRegistry) ListFleetNodes(_ context.Context, tenantID string, _ *orchestration.FleetNodeFilter) ([]*orchestration.FleetNode, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]*orchestration.FleetNode, 0, len(r.nodes))
	for _, node := range r.nodes {
		if node.TenantID == tenantID {
			copied := *node
			out = append(out, &copied)
		}
	}
	return out, nil
}

func (r *placeRegistry) GetFleetNode(_ context.Context, tenantID, nodeID string) (*orchestration.FleetNode, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	node, ok := r.nodes[nodeID]
	if !ok || node.TenantID != tenantID {
		return nil, errors.New("fleet node not found")
	}
	copied := *node
	return &copied, nil
}

// placeCapacity is a FleetCapacityReader fake.
type placeCapacity struct {
	capacity orchestration.FleetCapacity
	err      error
}

func (c *placeCapacity) FleetCapacity(context.Context, time.Time) (orchestration.FleetCapacity, error) {
	return c.capacity, c.err
}

// placeAppraiser is a HostAppraiser fake keyed by the evidence's reference
// values, which placeEvidence sets to the host name.
type placeAppraiser struct {
	mu         sync.Mutex
	unverified map[string]bool
	failing    map[string]bool
}

func (a *placeAppraiser) ReferencePCRs(context.Context, string, crypto.Hash) ([]uint32, error) {
	return nil, nil
}

func (a *placeAppraiser) AppraiseHost(_ context.Context, evidence *orchestration.HostEvidence) (*orchestration.HostAppraisal, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.failing[evidence.ReferenceValues] {
		return nil, errors.New("appraisal could not run")
	}
	return &orchestration.HostAppraisal{Verified: !a.unverified[evidence.ReferenceValues]}, nil
}

type placeEvidence struct{}

func (placeEvidence) HostEvidence(_ context.Context, _ string, host string) (*orchestration.HostEvidence, error) {
	return &orchestration.HostEvidence{ReferenceValues: host}, nil
}

// placeLoad is a FleetLoadReporter fake.
type placeLoad struct {
	mu   sync.Mutex
	live map[string]int
}

func (l *placeLoad) LiveJobsByHost() map[string]int {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := make(map[string]int, len(l.live))
	for host, n := range l.live {
		out[host] = n
	}
	return out
}

type placeFixture struct {
	registry  *placeRegistry
	capacity  *placeCapacity
	appraiser *placeAppraiser
	load      *placeLoad
	leases    orchestration.JobLeaseStore
	placer    *LanePlacer
	now       time.Time
}

func testPlacePolicy() LanePlacePolicy {
	health := orchestration.DefaultFleetHealthThresholds()
	health.MaxSampleAge = time.Hour
	return LanePlacePolicy{
		StaleAfter:     time.Hour,
		SlotHold:       3 * time.Minute,
		ReservationTTL: 5 * time.Minute,
		Health:         health,
	}
}

func newPlaceFixture(t *testing.T, policy LanePlacePolicy) *placeFixture {
	t.Helper()
	f := &placeFixture{
		registry:  &placeRegistry{nodes: map[string]*orchestration.FleetNode{}},
		capacity:  &placeCapacity{capacity: orchestration.FleetCapacity{Source: orchestration.FleetCapacityUndeclared}},
		appraiser: &placeAppraiser{unverified: map[string]bool{}, failing: map[string]bool{}},
		load:      &placeLoad{live: map[string]int{}},
		now:       placeEpoch,
	}
	inventory, err := orchestration.NewFleetInventory(f.registry)
	if err != nil {
		t.Fatalf("NewFleetInventory: %v", err)
	}
	judge, err := orchestration.NewFleetHealthJudge(policy.Health)
	if err != nil {
		t.Fatalf("NewFleetHealthJudge: %v", err)
	}
	admission, err := orchestration.NewFleetAdmission(judge, orchestration.DefaultFleetJobProfile())
	if err != nil {
		t.Fatalf("NewFleetAdmission: %v", err)
	}
	f.leases, err = orchestration.NewProcessJobLeaseStore(time.Hour)
	if err != nil {
		t.Fatalf("NewProcessJobLeaseStore: %v", err)
	}
	f.placer, err = NewLanePlacer(policy, LanePlacerDeps{
		Inventory: inventory,
		Registry:  f.registry,
		Capacity:  f.capacity,
		Admission: admission,
		Appraiser: f.appraiser,
		Evidence:  placeEvidence{},
		Load:      f.load,
		Leases:    f.leases,
	})
	if err != nil {
		t.Fatalf("NewLanePlacer: %v", err)
	}
	f.placer.now = func() time.Time { return f.now }
	return f
}

// addHost registers one node on host with a sample taken at collected. cpu
// is the busy fraction of cores; disk is the available disk in GiB.
func (f *placeFixture) addHost(host string, cores, cpu float64, diskGiB float64, collected time.Time) {
	f.registry.put(&orchestration.FleetNode{
		ID:       "node-" + host,
		TenantID: placeTenant,
		Host:     host + ":7000",
		LastSeen: collected.UnixNano(),
		HostMetrics: &orchestration.HostMetrics{
			CollectedAt:        collected,
			CPUUtilization:     orchestration.Measured(cpu),
			CPUCount:           orchestration.Measured(cores),
			MemTotalBytes:      orchestration.Measured(64 << 30),
			MemAvailableBytes:  orchestration.Measured(48 << 30),
			DiskTotalBytes:     orchestration.Measured(500 << 30),
			DiskAvailableBytes: orchestration.Measured(diskGiB * (1 << 30)),
		},
	})
}

func measureByHost(t *testing.T, f *placeFixture) map[string]LaneHostMeasure {
	t.Helper()
	hosts, err := f.placer.Measure(context.Background(), placeTenant)
	if err != nil {
		t.Fatalf("Measure: %v", err)
	}
	out := make(map[string]LaneHostMeasure, len(hosts))
	for _, h := range hosts {
		if _, dup := out[h.Host]; dup {
			t.Fatalf("Measure returned host %q twice", h.Host)
		}
		out[h.Host] = h
	}
	return out
}

func refusalFor(placement LanePlacement, host string) (LanePlaceRefusal, bool) {
	for _, r := range placement.Refusals {
		if r.Host == host {
			return r, true
		}
	}
	return LanePlaceRefusal{}, false
}

func TestSF_PL_01_MeasuresEveryHost(t *testing.T) {
	f := newPlaceFixture(t, testPlacePolicy())
	f.addHost("a.example.test", 16, 0.1, 400, f.now)
	f.addHost("b.example.test", 16, 0.1, 400, f.now)
	f.load.live["a.example.test:7000"] = 2

	got := measureByHost(t, f)
	if len(got) != 2 {
		t.Fatalf("measured %d hosts, want 2", len(got))
	}
	a := got["a.example.test"]
	if a.Live != 2 || a.PlacedSinceSample != 0 {
		t.Fatalf("a: live=%d placed=%d, want 2 and 0", a.Live, a.PlacedSinceSample)
	}
	if len(a.NodeIDs) != 1 || a.NodeIDs[0] != "node-a.example.test" {
		t.Fatalf("a: node ids %v", a.NodeIDs)
	}
	if !a.SampledAt.Equal(f.now) {
		t.Fatalf("a: sampled at %v, want %v", a.SampledAt, f.now)
	}

	if _, err := f.placer.Place(context.Background(), placeTenant, "lane-1"); err != nil {
		t.Fatalf("Place: %v", err)
	}
	got = measureByHost(t, f)
	if got["a.example.test"].PlacedSinceSample+got["b.example.test"].PlacedSinceSample != 1 {
		t.Fatalf("one placed lane must count once across hosts: %+v", got)
	}
}

func TestSF_PL_02_AdmitsThroughFleetAdmission(t *testing.T) {
	ctx := context.Background()

	t.Run("refused host never chosen", func(t *testing.T) {
		f := newPlaceFixture(t, testPlacePolicy())
		f.addHost("a.example.test", 16, 0.95, 400, f.now) // CPU saturated
		f.addHost("b.example.test", 16, 0.5, 400, f.now)
		placement, err := f.placer.Place(ctx, placeTenant, "lane-1")
		if err != nil {
			t.Fatalf("Place: %v", err)
		}
		if placement.Parked || placement.Host != "b.example.test" {
			t.Fatalf("placement %+v, want b.example.test", placement)
		}
		if r, ok := refusalFor(placement, "a.example.test"); !ok || r.Reason != LanePlaceNoRoom {
			t.Fatalf("a refusal %+v ok=%v, want no_room", r, ok)
		}
	})

	t.Run("most room less placed wins", func(t *testing.T) {
		f := newPlaceFixture(t, testPlacePolicy())
		f.addHost("a.example.test", 16, 0.7, 400, f.now) // room 3
		f.addHost("b.example.test", 16, 0.6, 400, f.now) // room 4
		first, err := f.placer.Place(ctx, placeTenant, "lane-1")
		if err != nil || first.Host != "b.example.test" {
			t.Fatalf("first %+v err=%v, want b.example.test", first, err)
		}
		// b now has 4-1 = 3, tied with a; the tie goes to the host name.
		second, err := f.placer.Place(ctx, placeTenant, "lane-2")
		if err != nil || second.Host != "a.example.test" {
			t.Fatalf("second %+v err=%v, want a.example.test", second, err)
		}
	})

	t.Run("ties by host name", func(t *testing.T) {
		f := newPlaceFixture(t, testPlacePolicy())
		f.addHost("b.example.test", 16, 0.1, 400, f.now)
		f.addHost("a.example.test", 16, 0.1, 400, f.now)
		placement, err := f.placer.Place(ctx, placeTenant, "lane-1")
		if err != nil || placement.Host != "a.example.test" {
			t.Fatalf("placement %+v err=%v, want a.example.test", placement, err)
		}
	})

	t.Run("unknown fleet capacity leaves the axis out", func(t *testing.T) {
		f := newPlaceFixture(t, testPlacePolicy())
		f.addHost("a.example.test", 16, 0.1, 400, f.now)
		f.load.live["a.example.test:7000"] = 50
		placement, err := f.placer.Place(ctx, placeTenant, "lane-1")
		if err != nil || placement.Parked {
			t.Fatalf("placement %+v err=%v, want placed", placement, err)
		}
	})

	t.Run("fleet slots reached parks", func(t *testing.T) {
		f := newPlaceFixture(t, testPlacePolicy())
		f.capacity.capacity = orchestration.FleetCapacity{Slots: 2, Source: orchestration.FleetCapacityOperator}
		f.addHost("a.example.test", 16, 0.1, 400, f.now)
		f.load.live["a.example.test:7000"] = 1
		if p, err := f.placer.Place(ctx, placeTenant, "lane-1"); err != nil || p.Parked {
			t.Fatalf("lane-1 %+v err=%v, want placed under the fleet cap", p, err)
		}
		placement, err := f.placer.Place(ctx, placeTenant, "lane-2")
		if err != nil {
			t.Fatalf("Place: %v", err)
		}
		if !placement.Parked || len(placement.Refusals) != 1 || placement.Refusals[0].Reason != LanePlaceNoRoom {
			t.Fatalf("placement %+v, want parked on the fleet's slots", placement)
		}
	})

	t.Run("capacity reader error fails closed", func(t *testing.T) {
		f := newPlaceFixture(t, testPlacePolicy())
		f.capacity.err = errors.New("capacity unavailable")
		f.addHost("a.example.test", 16, 0.1, 400, f.now)
		if _, err := f.placer.Place(ctx, placeTenant, "lane-1"); err == nil {
			t.Fatal("Place succeeded with no capacity answer")
		}
	})
}

func TestSF_PL_03_SerializesPerHost(t *testing.T) {
	ctx := context.Background()

	t.Run("held host lease skips the host", func(t *testing.T) {
		f := newPlaceFixture(t, testPlacePolicy())
		f.addHost("a.example.test", 16, 0.1, 400, f.now)
		f.addHost("b.example.test", 16, 0.5, 400, f.now)
		held := &orchestration.JobLease{
			TenantID:   placeTenant,
			Workflow:   LanePlaceWorkflow,
			Ref:        orchestration.PlacementHostIdentity("a.example.test:7000"),
			JobID:      "another-decision",
			Generation: 1,
		}
		if err := f.leases.Acquire(ctx, held); err != nil {
			t.Fatalf("Acquire: %v", err)
		}
		placement, err := f.placer.Place(ctx, placeTenant, "lane-1")
		if err != nil || placement.Host != "b.example.test" {
			t.Fatalf("placement %+v err=%v, want b.example.test", placement, err)
		}
		if r, ok := refusalFor(placement, "a.example.test"); !ok || r.Reason != LanePlaceHeld {
			t.Fatalf("a refusal %+v ok=%v, want held", r, ok)
		}
		// The decision released its own lease: b can be taken again.
		again := &orchestration.JobLease{TenantID: placeTenant, Workflow: LanePlaceWorkflow, Ref: "b.example.test", JobID: "probe", Generation: 1}
		if err := f.leases.Acquire(ctx, again); err != nil {
			t.Fatalf("b lease still held after the decision: %v", err)
		}
	})

	t.Run("concurrent decisions never share the last room", func(t *testing.T) {
		f := newPlaceFixture(t, testPlacePolicy())
		f.addHost("a.example.test", 2, 0.4, 400, f.now) // room 1
		var wg sync.WaitGroup
		results := make([]LanePlacement, 4)
		for i := range results {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				p, err := f.placer.Place(ctx, placeTenant, "lane-"+string(rune('a'+i)))
				if err != nil {
					t.Errorf("Place: %v", err)
				}
				results[i] = p
			}(i)
		}
		wg.Wait()
		placed := 0
		for _, p := range results {
			if !p.Parked {
				placed++
			}
		}
		if placed != 1 {
			t.Fatalf("%d lanes placed on a host with room for one", placed)
		}
	})

	t.Run("placed lane counts until a newer sample", func(t *testing.T) {
		policy := testPlacePolicy()
		f := newPlaceFixture(t, policy)
		f.addHost("a.example.test", 16, 0.1, 400, f.now)
		placement, err := f.placer.Place(ctx, placeTenant, "lane-1")
		if err != nil || placement.Parked {
			t.Fatalf("placement %+v err=%v", placement, err)
		}
		if !placement.ExpiresAt.Equal(placement.PlacedAt.Add(policy.ReservationTTL)) {
			t.Fatalf("expires %v, want placed + ReservationTTL", placement.ExpiresAt)
		}
		f.now = f.now.Add(policy.SlotHold + time.Second)
		if got := measureByHost(t, f)["a.example.test"].PlacedSinceSample; got != 1 {
			t.Fatalf("placed since sample %d before a newer sample, want 1", got)
		}
		f.addHost("a.example.test", 16, 0.1, 400, placement.PlacedAt.Add(time.Second))
		if got := measureByHost(t, f)["a.example.test"].PlacedSinceSample; got != 0 {
			t.Fatalf("placed since sample %d after a newer sample past the hold, want 0", got)
		}
	})

	t.Run("newer sample inside the slot hold still counts", func(t *testing.T) {
		policy := testPlacePolicy()
		f := newPlaceFixture(t, policy)
		f.addHost("a.example.test", 16, 0.1, 400, f.now)
		placement, err := f.placer.Place(ctx, placeTenant, "lane-1")
		if err != nil || placement.Parked {
			t.Fatalf("placement %+v err=%v", placement, err)
		}
		f.now = f.now.Add(time.Second)
		f.addHost("a.example.test", 16, 0.1, 400, f.now)
		if got := measureByHost(t, f)["a.example.test"].PlacedSinceSample; got != 1 {
			t.Fatalf("placed since sample %d inside the slot hold, want 1", got)
		}
	})

	t.Run("reservation expires after its TTL", func(t *testing.T) {
		policy := testPlacePolicy()
		f := newPlaceFixture(t, policy)
		f.addHost("a.example.test", 16, 0.1, 400, f.now)
		placement, err := f.placer.Place(ctx, placeTenant, "lane-1")
		if err != nil || placement.Parked {
			t.Fatalf("placement %+v err=%v", placement, err)
		}
		f.now = placement.PlacedAt.Add(policy.ReservationTTL)
		if got := measureByHost(t, f)["a.example.test"].PlacedSinceSample; got != 0 {
			t.Fatalf("placed since sample %d after the reservation TTL, want 0", got)
		}
	})

	t.Run("a reserved lane is not placed twice", func(t *testing.T) {
		f := newPlaceFixture(t, testPlacePolicy())
		f.addHost("a.example.test", 16, 0.1, 400, f.now)
		first, err := f.placer.Place(ctx, placeTenant, "lane-1")
		if err != nil {
			t.Fatalf("Place: %v", err)
		}
		second, err := f.placer.Place(ctx, placeTenant, "lane-1")
		if err != nil || second.Host != first.Host || !second.PlacedAt.Equal(first.PlacedAt) {
			t.Fatalf("second %+v err=%v, want the first reservation", second, err)
		}
		if got := measureByHost(t, f)["a.example.test"].PlacedSinceSample; got != 1 {
			t.Fatalf("placed since sample %d, want 1", got)
		}
	})
}

func TestSF_PL_04_ParksAndReadmits(t *testing.T) {
	ctx := context.Background()
	f := newPlaceFixture(t, testPlacePolicy())
	f.addHost("a.example.test", 16, 0.95, 400, f.now) // CPU saturated

	placement, err := f.placer.Place(ctx, placeTenant, "lane-1")
	if err != nil {
		t.Fatalf("Place: %v", err)
	}
	if !placement.Parked || placement.Host != "" {
		t.Fatalf("placement %+v, want parked", placement)
	}
	if parked := f.placer.Parked(placeTenant); len(parked) != 1 || parked[0] != "lane-1" {
		t.Fatalf("parked %v, want [lane-1]", parked)
	}

	// No newer measurement: nothing is retried, even with room.
	f.addHost("a.example.test", 16, 0.1, 400, placeEpoch)
	f.now = f.now.Add(time.Minute)
	placed, err := f.placer.Readmit(ctx, placeTenant)
	if err != nil || len(placed) != 0 {
		t.Fatalf("Readmit placed %+v err=%v on an unchanged sample", placed, err)
	}

	// A newer sample readmits the parked lane.
	f.addHost("a.example.test", 16, 0.1, 400, f.now)
	placed, err = f.placer.Readmit(ctx, placeTenant)
	if err != nil {
		t.Fatalf("Readmit: %v", err)
	}
	if len(placed) != 1 || placed[0].Lane != "lane-1" || placed[0].Host != "a.example.test" {
		t.Fatalf("Readmit placed %+v, want lane-1 on a.example.test", placed)
	}
	if parked := f.placer.Parked(placeTenant); len(parked) != 0 {
		t.Fatalf("parked %v after readmission, want none", parked)
	}
	if other := f.placer.Parked("tenant-other"); len(other) != 0 {
		t.Fatalf("another tenant sees parked lanes %v", other)
	}
}

func TestSF_PL_05_RefusesUnpreparedDiskFullExcluded(t *testing.T) {
	ctx := context.Background()

	cases := []struct {
		name   string
		setup  func(f *placeFixture)
		reason LanePlaceReason
	}{
		{"unverified appraisal", func(f *placeFixture) { f.appraiser.unverified["a.example.test"] = true }, LanePlaceUnprepared},
		{"appraiser error", func(f *placeFixture) { f.appraiser.failing["a.example.test"] = true }, LanePlaceUnprepared},
		{"disk exhausted", func(f *placeFixture) { f.addHost("a.example.test", 16, 0.1, 1, f.now) }, LanePlaceDiskFull},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newPlaceFixture(t, testPlacePolicy())
			f.addHost("a.example.test", 16, 0.1, 400, f.now)
			tc.setup(f)
			placement, err := f.placer.Place(ctx, placeTenant, "lane-1")
			if err != nil {
				t.Fatalf("Place: %v", err)
			}
			r, ok := refusalFor(placement, "a.example.test")
			if !placement.Parked || !ok || r.Reason != tc.reason || r.Detail == "" {
				t.Fatalf("placement %+v, want parked with %s", placement, tc.reason)
			}
		})
	}

	t.Run("excluded host", func(t *testing.T) {
		policy := testPlacePolicy()
		policy.ExcludedHosts = []string{"a.example.test"}
		f := newPlaceFixture(t, policy)
		f.addHost("a.example.test", 16, 0.1, 400, f.now)
		f.addHost("b.example.test", 16, 0.8, 400, f.now)
		placement, err := f.placer.Place(ctx, placeTenant, "lane-1")
		if err != nil || placement.Host != "b.example.test" {
			t.Fatalf("placement %+v err=%v, want b.example.test", placement, err)
		}
		if r, ok := refusalFor(placement, "a.example.test"); !ok || r.Reason != LanePlaceExcluded {
			t.Fatalf("a refusal %+v ok=%v, want excluded", r, ok)
		}
	})

	t.Run("policy values come from configuration", func(t *testing.T) {
		mutations := map[string]func(p *LanePlacePolicy){
			"stale_after":         func(p *LanePlacePolicy) { p.StaleAfter = 0 },
			"slot_hold":           func(p *LanePlacePolicy) { p.SlotHold = -time.Second },
			"reservation_ttl":     func(p *LanePlacePolicy) { p.ReservationTTL = 0 },
			"health":              func(p *LanePlacePolicy) { p.Health.MaxDiskUsedFraction = 0 },
			"excluded_hosts":      func(p *LanePlacePolicy) { p.ExcludedHosts = []string{" "} },
			"zero_policy":         func(p *LanePlacePolicy) { *p = LanePlacePolicy{} },
			"negative_stale":      func(p *LanePlacePolicy) { p.StaleAfter = -time.Minute },
			"negative_reservaton": func(p *LanePlacePolicy) { p.ReservationTTL = -time.Minute },
		}
		for name, mutate := range mutations {
			policy := testPlacePolicy()
			mutate(&policy)
			err := policy.Validate()
			var invalid *InvalidInputError
			if !errors.As(err, &invalid) {
				t.Errorf("%s: Validate = %v, want *InvalidInputError", name, err)
			}
		}
		if err := testPlacePolicy().Validate(); err != nil {
			t.Fatalf("valid policy refused: %v", err)
		}
	})

	t.Run("placer refuses missing dependencies", func(t *testing.T) {
		_, err := NewLanePlacer(testPlacePolicy(), LanePlacerDeps{})
		var invalid *InvalidInputError
		if !errors.As(err, &invalid) {
			t.Fatalf("NewLanePlacer = %v, want *InvalidInputError", err)
		}
	})
}
