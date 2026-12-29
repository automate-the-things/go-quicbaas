package sdlc

import (
	"context"
	"crypto"
	"encoding/json"
	"errors"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jeremyhahn/go-quicbaas/pkg/container"
	"github.com/jeremyhahn/go-quicbaas/pkg/fleetregistry"
	"github.com/jeremyhahn/go-quicbaas/pkg/measure"
	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
)

const (
	lpTenant = "tenant-a"
	lpGiB    = int64(1) << 30
)

var lpNow = time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)

// lpFleet is one fake fleet: it serves as the inventory, the node reader
// and the load reporter.
type lpFleet struct {
	mu    sync.Mutex
	nodes map[string]*fleetregistry.FleetNode
	live  map[string]int
}

func newLPFleet(nodes ...*fleetregistry.FleetNode) *lpFleet {
	f := &lpFleet{nodes: make(map[string]*fleetregistry.FleetNode), live: make(map[string]int)}
	for _, n := range nodes {
		f.nodes[n.ID] = n
	}
	return f
}

func (f *lpFleet) PlacementHosts(_ context.Context, tenantID string) ([]orchestration.PlacementHost, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	hosts := make([]orchestration.PlacementHost, 0, len(f.nodes))
	for _, n := range f.nodes {
		if n.TenantID == tenantID {
			hosts = append(hosts, orchestration.PlacementHost{Host: orchestration.PlacementHostIdentity(n.Host), NodeIDs: []string{n.ID}})
		}
	}
	sort.Slice(hosts, func(i, j int) bool { return hosts[i].Host < hosts[j].Host })
	return hosts, nil
}

func (f *lpFleet) GetFleetNode(_ context.Context, _, nodeID string) (*fleetregistry.FleetNode, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	n, ok := f.nodes[nodeID]
	if !ok {
		return nil, errors.New("not found")
	}
	cp := *n
	return &cp, nil
}

func (f *lpFleet) LiveJobsByHost() map[string]int {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make(map[string]int, len(f.live))
	for k, v := range f.live {
		out[k] = v
	}
	return out
}

func (f *lpFleet) set(id string, mutate func(*fleetregistry.FleetNode)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	mutate(f.nodes[id])
}

// lpNode is a healthy node on host whose measured room is set by its
// available memory: 16 GiB is 4 jobs, 24 GiB 8, 32 GiB 12.
func lpNode(host string, memAvailGiB, diskAvailGiB int64) *fleetregistry.FleetNode {
	return &fleetregistry.FleetNode{
		ID:       "node-" + host,
		TenantID: lpTenant,
		Host:     host + ":7443",
		LastSeen: lpNow.UnixNano(),
		HostMetrics: &fleetregistry.HostMetrics{
			CollectedAt:        lpNow,
			CPUUtilization:     measure.Measured(0.1),
			CPUCount:           measure.Measured(16),
			Load1:              measure.Measured(1),
			Load5:              measure.Measured(1),
			Load15:             measure.Measured(1),
			MemTotalBytes:      measure.Measured(float64(64 * lpGiB)),
			MemAvailableBytes:  measure.Measured(float64(memAvailGiB * lpGiB)),
			DiskTotalBytes:     measure.Measured(float64(200 * lpGiB)),
			DiskAvailableBytes: measure.Measured(float64(diskAvailGiB * lpGiB)),
		},
	}
}

type lpAppraiser struct{}

func (lpAppraiser) ReferencePCRs(context.Context, string, crypto.Hash) ([]uint32, error) {
	return nil, nil
}

func (lpAppraiser) AppraiseHost(_ context.Context, ev *container.HostEvidence) (*container.HostAppraisal, error) {
	switch ev.ReferenceValues {
	case "good":
		return &container.HostAppraisal{Verified: true}, nil
	case "error":
		return nil, errors.New("post https://attest.internal:9443/appraise: 503")
	default:
		return &container.HostAppraisal{Failures: []container.HostAppraisalFailure{{Check: "baseline"}}}, nil
	}
}

func newLPPlacer(t *testing.T, fleet *lpFleet, cfg LanePlaceConfig, slots int, mutate func(*LanePlacerSources)) *LanePlacer {
	t.Helper()
	admission, err := orchestration.NewDefaultFleetAdmission(0)
	if err != nil {
		t.Fatal(err)
	}
	capacity, err := orchestration.NewDeclaredFleetCapacity(slots)
	if err != nil {
		t.Fatal(err)
	}
	src := LanePlacerSources{
		Inventory: fleet,
		Nodes:     fleet,
		Capacity:  capacity,
		Admission: admission,
		Load:      fleet,
		Now:       func() time.Time { return lpNow },
	}
	if mutate != nil {
		mutate(&src)
	}
	if cfg.HoldTTL == 0 {
		cfg.HoldTTL = 10 * time.Minute
	}
	placer, err := NewLanePlacer(src, cfg)
	if err != nil {
		t.Fatal(err)
	}
	return placer
}

func lpRefusal(p LanePlacement, host string) (LaneHostRefusal, bool) {
	for _, r := range p.Refusals {
		if r.Host == host {
			return r, true
		}
	}
	return LaneHostRefusal{}, false
}

func TestSF_PL_01_MeasuredRoomPicksRoomiestAdmittedHost(t *testing.T) {
	tests := []struct {
		name   string
		nodes  []*fleetregistry.FleetNode
		live   map[string]int
		want   string
		wantRm int
	}{
		{
			name:   "roomiest of three",
			nodes:  []*fleetregistry.FleetNode{lpNode("a", 16, 100), lpNode("b", 32, 100), lpNode("c", 24, 100)},
			want:   "b",
			wantRm: 12,
		},
		{
			name: "roomiest at its declared width is passed over",
			nodes: func() []*fleetregistry.FleetNode {
				b := lpNode("b", 32, 100)
				b.MaxConcurrentJobs = 2
				return []*fleetregistry.FleetNode{lpNode("a", 16, 100), b, lpNode("c", 24, 100)}
			}(),
			live:   map[string]int{"b:7443": 2},
			want:   "c",
			wantRm: 8,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fleet := newLPFleet(tt.nodes...)
			for k, v := range tt.live {
				fleet.live[k] = v
			}
			placer := newLPPlacer(t, fleet, LanePlaceConfig{}, 0, nil)
			got, err := placer.Place(context.Background(), lpTenant, LanePlaceRequest{LaneID: "l1"})
			if err != nil {
				t.Fatal(err)
			}
			if got.Parked || got.Host != tt.want || got.Room != tt.wantRm || got.NodeID != "node-"+tt.want {
				t.Fatalf("placement = %+v, want host %s room %d", got, tt.want, tt.wantRm)
			}
		})
	}
}

func TestSF_PL_02_ConcurrentPlacementsSerializePerHost(t *testing.T) {
	tests := []struct {
		name       string
		nodes      []*fleetregistry.FleetNode
		wantPlaced int
	}{
		{name: "one host takes one at a time", nodes: []*fleetregistry.FleetNode{lpNode("a", 32, 100)}, wantPlaced: 1},
		{name: "two hosts take one each", nodes: []*fleetregistry.FleetNode{lpNode("a", 32, 100), lpNode("b", 32, 100)}, wantPlaced: 2},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			placer := newLPPlacer(t, newLPFleet(tt.nodes...), LanePlaceConfig{}, 0, nil)
			results := make([]LanePlacement, 2)
			var wg sync.WaitGroup
			for i := range results {
				wg.Add(1)
				go func(i int) {
					defer wg.Done()
					p, err := placer.Place(context.Background(), lpTenant, LanePlaceRequest{LaneID: []string{"l1", "l2"}[i]})
					if err != nil {
						t.Error(err)
					}
					results[i] = p
				}(i)
			}
			wg.Wait()

			hosts := map[string]bool{}
			var parked []LanePlacement
			for _, r := range results {
				if r.Parked {
					parked = append(parked, r)
					continue
				}
				if hosts[r.Host] {
					t.Fatalf("host %s took two placements at once", r.Host)
				}
				hosts[r.Host] = true
			}
			if len(hosts) != tt.wantPlaced {
				t.Fatalf("placed %d lanes, want %d: %+v", len(hosts), tt.wantPlaced, results)
			}
			for _, p := range parked {
				if r, _ := lpRefusal(p, "a"); r.Reason != LaneHostPlacementInFlight {
					t.Fatalf("parked refusal = %+v, want %q", p.Refusals, LaneHostPlacementInFlight)
				}
			}
			for _, r := range results {
				placer.Done(r)
			}
			readmitted, err := placer.Readmit(context.Background(), lpTenant)
			if err != nil {
				t.Fatal(err)
			}
			if len(readmitted) != len(parked) {
				t.Fatalf("readmitted %d, want %d once the host is done", len(readmitted), len(parked))
			}
		})
	}
}

func TestSF_PL_03_NoAdmittingHostParksAndReadmitPlaces(t *testing.T) {
	tests := []struct {
		name      string
		memAvail  int64
		wantAdmit orchestration.FleetAdmissionReason
	}{
		// 3 GiB available of 64 is past the used-fraction ceiling.
		{name: "unhealthy host", memAvail: 3, wantAdmit: orchestration.FleetAdmissionUnhealthy},
		// 8 GiB clears health but leaves no 2 GiB job above the reserve.
		{name: "no measured room", memAvail: 8, wantAdmit: orchestration.FleetAdmissionNoRoom},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fleet := newLPFleet(lpNode("a", tt.memAvail, 100))
			placer := newLPPlacer(t, fleet, LanePlaceConfig{}, 0, nil)
			ctx := context.Background()

			got, err := placer.Place(ctx, lpTenant, LanePlaceRequest{LaneID: "l1"})
			if err != nil {
				t.Fatal(err)
			}
			r, ok := lpRefusal(got, "a")
			if !got.Parked || !ok || r.Admission != tt.wantAdmit {
				t.Fatalf("placement = %+v, want parked with %q", got, tt.wantAdmit)
			}
			if ids := placer.Parked(lpTenant); len(ids) != 1 || ids[0] != "l1" {
				t.Fatalf("parked = %v, want [l1]", ids)
			}

			again, err := placer.Readmit(ctx, lpTenant)
			if err != nil || len(again) != 0 {
				t.Fatalf("readmit before the host frees = %+v, %v", again, err)
			}

			fleet.set("node-a", func(n *fleetregistry.FleetNode) {
				n.HostMetrics.MemAvailableBytes = measure.Measured(float64(32 * lpGiB))
			})
			placed, err := placer.Readmit(ctx, lpTenant)
			if err != nil {
				t.Fatal(err)
			}
			if len(placed) != 1 || placed[0].Host != "a" || placed[0].LaneID != "l1" {
				t.Fatalf("readmit = %+v, want l1 on a", placed)
			}
			if ids := placer.Parked(lpTenant); len(ids) != 0 {
				t.Fatalf("parked after readmit = %v", ids)
			}
		})
	}
}

func TestSF_PL_04_DiskExclusionAndMeasurementRefusals(t *testing.T) {
	tests := []struct {
		name   string
		node   func() *fleetregistry.FleetNode
		cfg    LanePlaceConfig
		slots  int
		live   map[string]int
		reason LaneHostRefusalReason
	}{
		{
			name:   "excluded host",
			node:   func() *fleetregistry.FleetNode { return lpNode("a", 32, 100) },
			cfg:    LanePlaceConfig{ExcludedHosts: []string{"a:9999"}},
			reason: LaneHostExcluded,
		},
		{
			name:   "disk under the configured floor",
			node:   func() *fleetregistry.FleetNode { return lpNode("a", 32, 50) },
			cfg:    LanePlaceConfig{DiskFloorBytes: 80 * lpGiB},
			reason: LaneHostDiskFull,
		},
		{
			name: "disk not in the node report",
			node: func() *fleetregistry.FleetNode {
				n := lpNode("a", 32, 100)
				n.HostMetrics.DiskAvailableBytes = measure.Unread()
				return n
			},
			reason: LaneHostMeasurementMissing,
		},
		{
			name: "no host metrics at all",
			node: func() *fleetregistry.FleetNode {
				n := lpNode("a", 32, 100)
				n.HostMetrics = nil
				return n
			},
			reason: LaneHostMeasurementMissing,
		},
		{
			name:   "fleet slots used",
			node:   func() *fleetregistry.FleetNode { return lpNode("a", 32, 100) },
			slots:  2,
			live:   map[string]int{"a:7443": 2},
			reason: LaneHostFleetFull,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fleet := newLPFleet(tt.node())
			for k, v := range tt.live {
				fleet.live[k] = v
			}
			placer := newLPPlacer(t, fleet, tt.cfg, tt.slots, nil)
			got, err := placer.Place(context.Background(), lpTenant, LanePlaceRequest{LaneID: "l1"})
			if err != nil {
				t.Fatal(err)
			}
			r, ok := lpRefusal(got, "a")
			if !got.Parked || !ok || r.Reason != tt.reason {
				t.Fatalf("placement = %+v, want parked with %q", got, tt.reason)
			}
		})
	}

	t.Run("a refused host leaves the next one", func(t *testing.T) {
		fleet := newLPFleet(lpNode("a", 32, 100), lpNode("b", 16, 100))
		placer := newLPPlacer(t, fleet, LanePlaceConfig{ExcludedHosts: []string{"a"}}, 0, nil)
		got, err := placer.Place(context.Background(), lpTenant, LanePlaceRequest{LaneID: "l1"})
		if err != nil || got.Host != "b" {
			t.Fatalf("placement = %+v, %v, want b", got, err)
		}
	})

	t.Run("a negative floor is refused", func(t *testing.T) {
		_, err := NewLanePlacer(LanePlacerSources{}, LanePlaceConfig{DiskFloorBytes: -1})
		if !errors.Is(err, ErrLanePlacerConfig) {
			t.Fatalf("err = %v, want ErrLanePlacerConfig", err)
		}
	})
}

func TestSF_PL_05_UnpreparedHostIsRefused(t *testing.T) {
	tests := []struct {
		name     string
		evidence map[string]string // host -> reference values; absent is no evidence
		want     string
		parked   bool
		cause    bool // the source failed: its error is the refusal's Cause, not its Detail
	}{
		{name: "verified host places", evidence: map[string]string{"a": "good"}, want: "a"},
		{name: "failed appraisal", evidence: map[string]string{"a": "bad"}, parked: true},
		{name: "appraisal cannot run", evidence: map[string]string{"a": "error"}, parked: true, cause: true},
		{name: "evidence cannot be read", evidence: map[string]string{"a": "evidence-error"}, parked: true, cause: true},
		{name: "no evidence", evidence: map[string]string{}, parked: true},
		{name: "roomier unprepared host is passed over", evidence: map[string]string{"a": "bad", "b": "good"}, want: "b"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fleet := newLPFleet(lpNode("a", 32, 100), lpNode("b", 16, 100))
			if tt.want == "" {
				fleet = newLPFleet(lpNode("a", 32, 100))
			}
			placer := newLPPlacer(t, fleet, LanePlaceConfig{}, 0, func(src *LanePlacerSources) {
				src.Appraiser = lpAppraiser{}
				src.Evidence = func(_ context.Context, _, host string) (*container.HostEvidence, error) {
					ref, ok := tt.evidence[host]
					if !ok {
						return nil, nil
					}
					if ref == "evidence-error" {
						return nil, errors.New("dial tcp 10.0.0.9:8443: connection refused")
					}
					return &container.HostEvidence{ReferenceValues: ref}, nil
				}
			})
			got, err := placer.Place(context.Background(), lpTenant, LanePlaceRequest{LaneID: "l1"})
			if err != nil {
				t.Fatal(err)
			}
			if tt.parked {
				r, ok := lpRefusal(got, "a")
				if !got.Parked || !ok || r.Reason != LaneHostUnprepared {
					t.Fatalf("placement = %+v, want parked unprepared", got)
				}
				if tt.cause != (r.Cause != nil) {
					t.Fatalf("refusal cause = %v, want one: %v", r.Cause, tt.cause)
				}
				out, err := json.Marshal(got)
				if err != nil {
					t.Fatal(err)
				}
				for _, internal := range []string{"10.0.0.9", "attest.internal", "connection refused", "503"} {
					if strings.Contains(string(out), internal) || strings.Contains(r.String(), internal) {
						t.Fatalf("placement shows the source's error text %q: %s", internal, out)
					}
				}
				return
			}
			if got.Parked || got.Host != tt.want {
				t.Fatalf("placement = %+v, want %s", got, tt.want)
			}
		})
	}

	t.Run("appraiser without evidence is refused", func(t *testing.T) {
		fleet := newLPFleet()
		admission, _ := orchestration.NewDefaultFleetAdmission(0)
		capacity, _ := orchestration.NewDeclaredFleetCapacity(0)
		_, err := NewLanePlacer(LanePlacerSources{
			Inventory: fleet, Nodes: fleet, Capacity: capacity, Admission: admission, Appraiser: lpAppraiser{},
		}, LanePlaceConfig{})
		if !errors.Is(err, ErrLanePlacerConfig) {
			t.Fatalf("err = %v, want ErrLanePlacerConfig", err)
		}
	})
}

// lpNodeFunc is a node reader the test steers.
type lpNodeFunc func(ctx context.Context, tenantID, nodeID string) (*fleetregistry.FleetNode, error)

func (f lpNodeFunc) GetFleetNode(ctx context.Context, tenantID, nodeID string) (*fleetregistry.FleetNode, error) {
	return f(ctx, tenantID, nodeID)
}

// lpInventoryFunc is an inventory the test steers.
type lpInventoryFunc func(ctx context.Context, tenantID string) ([]orchestration.PlacementHost, error)

func (f lpInventoryFunc) PlacementHosts(ctx context.Context, tenantID string) ([]orchestration.PlacementHost, error) {
	return f(ctx, tenantID)
}

// lpWithin runs f and fails the test when it does not return in time.
func lpWithin(t *testing.T, what string, f func()) {
	t.Helper()
	done := make(chan struct{})
	go func() {
		defer close(done)
		f()
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatalf("%s blocked", what)
	}
}

// SF-PL-02: a placement in flight takes a fleet slot until Done, so the
// fleet's bound holds before the placed lanes launch.
func TestSF_PL_02_PlacementsInFlightCountAgainstFleetSlots(t *testing.T) {
	nodes := func() []*fleetregistry.FleetNode {
		return []*fleetregistry.FleetNode{lpNode("a", 32, 100), lpNode("b", 32, 100), lpNode("c", 32, 100)}
	}
	ctx := context.Background()

	t.Run("one slot left takes one placement", func(t *testing.T) {
		fleet := newLPFleet(nodes()...)
		fleet.live["a:7443"] = 1
		placer := newLPPlacer(t, fleet, LanePlaceConfig{}, 2, nil)
		first, err := placer.Place(ctx, lpTenant, LanePlaceRequest{LaneID: "l1"})
		if err != nil || first.Parked {
			t.Fatalf("first placement = %+v, %v, want placed", first, err)
		}
		second, err := placer.Place(ctx, lpTenant, LanePlaceRequest{LaneID: "l2"})
		if err != nil {
			t.Fatal(err)
		}
		if !second.Parked || len(second.Refusals) != 3 {
			t.Fatalf("second placement = %+v, want parked on every host", second)
		}
		for _, r := range second.Refusals {
			if r.Reason != LaneHostFleetFull {
				t.Fatalf("refusal = %+v, want %q", r, LaneHostFleetFull)
			}
		}
		placer.Done(first)
		third, err := placer.Place(ctx, lpTenant, LanePlaceRequest{LaneID: "l3"})
		if err != nil || third.Parked {
			t.Fatalf("placement after Done = %+v, %v, want placed", third, err)
		}
	})

	t.Run("concurrent placements take only the free slot", func(t *testing.T) {
		fleet := newLPFleet(nodes()...)
		fleet.live["a:7443"] = 1
		placer := newLPPlacer(t, fleet, LanePlaceConfig{}, 2, nil)
		results := make([]LanePlacement, 3)
		var wg sync.WaitGroup
		for i := range results {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				p, err := placer.Place(ctx, lpTenant, LanePlaceRequest{LaneID: []string{"l1", "l2", "l3"}[i]})
				if err != nil {
					t.Error(err)
				}
				results[i] = p
			}(i)
		}
		wg.Wait()
		placed := 0
		for _, r := range results {
			if !r.Parked {
				placed++
			}
		}
		if placed != 1 {
			t.Fatalf("placed %d lanes with one fleet slot free: %+v", placed, results)
		}
	})

	t.Run("fleet-full refusals name the host identity", func(t *testing.T) {
		fleet := newLPFleet(lpNode("a", 32, 100))
		fleet.live["a:7443"] = 1
		placer := newLPPlacer(t, fleet, LanePlaceConfig{}, 1, func(src *LanePlacerSources) {
			src.Inventory = lpInventoryFunc(func(context.Context, string) ([]orchestration.PlacementHost, error) {
				return []orchestration.PlacementHost{{Host: "a:7443", NodeIDs: []string{"node-a"}}}, nil
			})
		})
		got, err := placer.Place(ctx, lpTenant, LanePlaceRequest{LaneID: "l1"})
		if err != nil {
			t.Fatal(err)
		}
		if r, ok := lpRefusal(got, "a"); !got.Parked || !ok || r.Reason != LaneHostFleetFull {
			t.Fatalf("placement = %+v, want fleet full on host a", got)
		}
	})
}

// SF-PL-02: a hold Done is never called for lapses after the hold TTL, and
// the lapsed placement's late Done does not release the next one.
func TestSF_PL_02_HoldLapsesAfterTTL(t *testing.T) {
	now := lpNow
	fleet := newLPFleet(lpNode("a", 32, 100))
	placer := newLPPlacer(t, fleet, LanePlaceConfig{HoldTTL: 5 * time.Minute}, 0, func(src *LanePlacerSources) {
		src.Now = func() time.Time { return now }
	})
	ctx := context.Background()
	// advance moves the clock and keeps the node's report fresh, so only the
	// hold decides.
	advance := func(d time.Duration) {
		now = now.Add(d)
		fleet.set("node-a", func(n *fleetregistry.FleetNode) {
			n.LastSeen = now.UnixNano()
			n.HostMetrics.CollectedAt = now
		})
	}

	first, err := placer.Place(ctx, lpTenant, LanePlaceRequest{LaneID: "l1"})
	if err != nil || first.Host != "a" {
		t.Fatalf("first placement = %+v, %v, want a", first, err)
	}
	advance(5*time.Minute - time.Second)
	held, err := placer.Place(ctx, lpTenant, LanePlaceRequest{LaneID: "l2"})
	if err != nil {
		t.Fatal(err)
	}
	if r, _ := lpRefusal(held, "a"); !held.Parked || r.Reason != LaneHostPlacementInFlight || r.Detail != "lane l1" {
		t.Fatalf("placement inside the TTL = %+v, want parked behind l1", held)
	}

	advance(time.Second)
	readmitted, err := placer.Readmit(ctx, lpTenant)
	if err != nil || len(readmitted) != 1 || readmitted[0].LaneID != "l2" || readmitted[0].Host != "a" {
		t.Fatalf("readmit after the TTL = %+v, %v, want l2 on a", readmitted, err)
	}

	placer.Done(first)
	third, err := placer.Place(ctx, lpTenant, LanePlaceRequest{LaneID: "l3"})
	if err != nil {
		t.Fatal(err)
	}
	if r, _ := lpRefusal(third, "a"); !third.Parked || r.Detail != "lane l2" {
		t.Fatalf("placement after l1's late Done = %+v, want parked behind l2", third)
	}

	t.Run("a hold TTL must be set", func(t *testing.T) {
		admission, _ := orchestration.NewDefaultFleetAdmission(0)
		capacity, _ := orchestration.NewDeclaredFleetCapacity(0)
		for _, ttl := range []time.Duration{0, -time.Second} {
			_, err := NewLanePlacer(LanePlacerSources{Inventory: fleet, Nodes: fleet, Capacity: capacity, Admission: admission}, LanePlaceConfig{HoldTTL: ttl})
			if !errors.Is(err, ErrLanePlacerConfig) {
				t.Fatalf("TTL %v: err = %v, want ErrLanePlacerConfig", ttl, err)
			}
		}
	})
}

// SF-PL-03: Readmit stops at a fleet read error and returns the placements it
// made before it; each holds its host until Done.
func TestSF_PL_03_ReadmitErrorReturnsHeldPlacements(t *testing.T) {
	fleet := newLPFleet(lpNode("a", 3, 100), lpNode("b", 3, 100))
	var (
		mu       sync.Mutex
		calls    int
		failFrom int // the call that fails first; zero never fails
	)
	placer := newLPPlacer(t, fleet, LanePlaceConfig{}, 0, func(src *LanePlacerSources) {
		src.Nodes = lpNodeFunc(func(ctx context.Context, tenantID, nodeID string) (*fleetregistry.FleetNode, error) {
			mu.Lock()
			calls++
			fail := failFrom > 0 && calls >= failFrom
			mu.Unlock()
			if fail {
				return nil, errors.New("fleet registry unavailable")
			}
			return fleet.GetFleetNode(ctx, tenantID, nodeID)
		})
	})
	ctx := context.Background()
	for _, id := range []string{"l1", "l2"} {
		if p, err := placer.Place(ctx, lpTenant, LanePlaceRequest{LaneID: id}); err != nil || !p.Parked {
			t.Fatalf("placing %s on unhealthy hosts = %+v, %v, want parked", id, p, err)
		}
	}
	fleet.set("node-a", func(n *fleetregistry.FleetNode) {
		n.HostMetrics.MemAvailableBytes = measure.Measured(float64(32 * lpGiB))
	})
	fleet.set("node-b", func(n *fleetregistry.FleetNode) {
		n.HostMetrics.MemAvailableBytes = measure.Measured(float64(16 * lpGiB))
	})

	// l1 reads nodes a and b and takes a; l2 skips held a and fails reading b.
	mu.Lock()
	calls, failFrom = 0, 3
	mu.Unlock()
	placed, err := placer.Readmit(ctx, lpTenant)
	if err == nil {
		t.Fatal("Readmit: no error, want the node read's")
	}
	if len(placed) != 1 || placed[0].LaneID != "l1" || placed[0].Host != "a" {
		t.Fatalf("Readmit placed %+v with its error, want l1 on a", placed)
	}
	if ids := placer.Parked(lpTenant); len(ids) != 1 || ids[0] != "l2" {
		t.Fatalf("parked after the error = %v, want [l2]", ids)
	}

	mu.Lock()
	failFrom = 0
	mu.Unlock()
	again, err := placer.Readmit(ctx, lpTenant)
	if err != nil || len(again) != 1 || again[0].Host != "b" {
		t.Fatalf("Readmit while l1 holds a = %+v, %v, want l2 on b", again, err)
	}
	placer.Done(placed[0])
	next, err := placer.Place(ctx, lpTenant, LanePlaceRequest{LaneID: "l3"})
	if err != nil || next.Host != "a" {
		t.Fatalf("placement after Done on the error-path result = %+v, %v, want a", next, err)
	}
}

// SF-PL-02: a lane that holds a host, or that another call is placing, is
// not placed a second time; Readmit leaves it parked for that call.
func TestSF_PL_02_LaneIsPlacedOnce(t *testing.T) {
	ctx := context.Background()

	t.Run("a held lane is refused until Done", func(t *testing.T) {
		placer := newLPPlacer(t, newLPFleet(lpNode("a", 32, 100), lpNode("b", 32, 100)), LanePlaceConfig{}, 0, nil)
		first, err := placer.Place(ctx, lpTenant, LanePlaceRequest{LaneID: "l1"})
		if err != nil || first.Parked {
			t.Fatalf("placement = %+v, %v", first, err)
		}
		if _, err := placer.Place(ctx, lpTenant, LanePlaceRequest{LaneID: "l1"}); !errors.Is(err, ErrLaneAlreadyPlaced) || !errors.Is(err, ErrLanePlaceRequest) {
			t.Fatalf("second placement of l1: err = %v, want ErrLaneAlreadyPlaced", err)
		}
		placer.Done(first)
		if p, err := placer.Place(ctx, lpTenant, LanePlaceRequest{LaneID: "l1"}); err != nil || p.Parked {
			t.Fatalf("placement after Done = %+v, %v", p, err)
		}
	})

	t.Run("readmit skips a lane being placed", func(t *testing.T) {
		entered, release := make(chan struct{}), make(chan struct{})
		var once sync.Once
		var calls int
		var mu sync.Mutex
		placer := newLPPlacer(t, newLPFleet(lpNode("a", 32, 100)), LanePlaceConfig{}, 0, func(src *LanePlacerSources) {
			src.Appraiser = lpAppraiser{}
			src.Evidence = func(context.Context, string, string) (*container.HostEvidence, error) {
				mu.Lock()
				calls++
				n := calls
				mu.Unlock()
				if n == 1 {
					return nil, nil // the first placement parks
				}
				once.Do(func() { close(entered) })
				<-release
				return &container.HostEvidence{ReferenceValues: "good"}, nil
			}
		})
		if p, err := placer.Place(ctx, lpTenant, LanePlaceRequest{LaneID: "l1"}); err != nil || !p.Parked {
			t.Fatalf("placement = %+v, %v, want parked", p, err)
		}
		result := make(chan LanePlacement, 1)
		go func() {
			p, err := placer.Place(ctx, lpTenant, LanePlaceRequest{LaneID: "l1"})
			if err != nil {
				t.Error(err)
			}
			result <- p
		}()
		<-entered
		lpWithin(t, "Readmit", func() {
			readmitted, err := placer.Readmit(ctx, lpTenant)
			if err != nil || len(readmitted) != 0 {
				t.Errorf("Readmit while l1 is being placed = %+v, %v, want nothing", readmitted, err)
			}
		})
		close(release)
		if p := <-result; p.Parked || p.Host != "a" {
			t.Fatalf("placement = %+v, want a", p)
		}
		if ids := placer.Parked(lpTenant); len(ids) != 0 {
			t.Fatalf("parked = %v, want none", ids)
		}
	})
}

// SF-PL-05: a slow evidence source or appraiser holds up only the placement
// waiting on it: another tenant's placement, Done and Parked go on.
func TestSF_PL_05_SlowAppraisalBlocksNoOtherPlacement(t *testing.T) {
	const otherTenant = "tenant-b"
	other := lpNode("x", 32, 100)
	other.TenantID = otherTenant
	entered, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	placer := newLPPlacer(t, newLPFleet(lpNode("a", 32, 100), other), LanePlaceConfig{}, 0, func(src *LanePlacerSources) {
		src.Appraiser = lpAppraiser{}
		src.Evidence = func(_ context.Context, tenantID, _ string) (*container.HostEvidence, error) {
			if tenantID == lpTenant {
				once.Do(func() { close(entered) })
				<-release
			}
			return &container.HostEvidence{ReferenceValues: "good"}, nil
		}
	})
	ctx := context.Background()
	slow := make(chan LanePlacement, 1)
	go func() {
		p, err := placer.Place(ctx, lpTenant, LanePlaceRequest{LaneID: "l1"})
		if err != nil {
			t.Error(err)
		}
		slow <- p
	}()
	<-entered

	lpWithin(t, "another tenant's placement", func() {
		p, err := placer.Place(ctx, otherTenant, LanePlaceRequest{LaneID: "m1"})
		if err != nil || p.Host != "x" {
			t.Errorf("other tenant's placement = %+v, %v, want x", p, err)
		}
		placer.Done(p)
		placer.Parked(lpTenant)
	})
	close(release)
	if p := <-slow; p.Host != "a" {
		t.Fatalf("slow placement = %+v, want a", p)
	}
}
