package sdlc

import (
	"context"
	"crypto"
	"errors"
	"sort"
	"sync"
	"testing"
	"time"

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
	nodes map[string]*orchestration.FleetNode
	live  map[string]int
}

func newLPFleet(nodes ...*orchestration.FleetNode) *lpFleet {
	f := &lpFleet{nodes: make(map[string]*orchestration.FleetNode), live: make(map[string]int)}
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

func (f *lpFleet) GetFleetNode(_ context.Context, _, nodeID string) (*orchestration.FleetNode, error) {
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

func (f *lpFleet) set(id string, mutate func(*orchestration.FleetNode)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	mutate(f.nodes[id])
}

// lpNode is a healthy node on host whose measured room is set by its
// available memory: 16 GiB is 4 jobs, 24 GiB 8, 32 GiB 12.
func lpNode(host string, memAvailGiB, diskAvailGiB int64) *orchestration.FleetNode {
	return &orchestration.FleetNode{
		ID:       "node-" + host,
		TenantID: lpTenant,
		Host:     host + ":7443",
		LastSeen: lpNow.UnixNano(),
		HostMetrics: &orchestration.HostMetrics{
			CollectedAt:        lpNow,
			CPUUtilization:     orchestration.Measured(0.1),
			CPUCount:           orchestration.Measured(16),
			Load1:              orchestration.Measured(1),
			Load5:              orchestration.Measured(1),
			Load15:             orchestration.Measured(1),
			MemTotalBytes:      orchestration.Measured(float64(64 * lpGiB)),
			MemAvailableBytes:  orchestration.Measured(float64(memAvailGiB * lpGiB)),
			DiskTotalBytes:     orchestration.Measured(float64(200 * lpGiB)),
			DiskAvailableBytes: orchestration.Measured(float64(diskAvailGiB * lpGiB)),
		},
	}
}

type lpAppraiser struct{}

func (lpAppraiser) ReferencePCRs(context.Context, string, crypto.Hash) ([]uint32, error) {
	return nil, nil
}

func (lpAppraiser) AppraiseHost(_ context.Context, ev *orchestration.HostEvidence) (*orchestration.HostAppraisal, error) {
	switch ev.ReferenceValues {
	case "good":
		return &orchestration.HostAppraisal{Verified: true}, nil
	case "error":
		return nil, errors.New("appraisal could not run")
	default:
		return &orchestration.HostAppraisal{Failures: []orchestration.HostAppraisalFailure{{Check: "baseline"}}}, nil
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
		nodes  []*orchestration.FleetNode
		live   map[string]int
		want   string
		wantRm int
	}{
		{
			name:   "roomiest of three",
			nodes:  []*orchestration.FleetNode{lpNode("a", 16, 100), lpNode("b", 32, 100), lpNode("c", 24, 100)},
			want:   "b",
			wantRm: 12,
		},
		{
			name: "roomiest at its declared width is passed over",
			nodes: func() []*orchestration.FleetNode {
				b := lpNode("b", 32, 100)
				b.MaxConcurrentJobs = 2
				return []*orchestration.FleetNode{lpNode("a", 16, 100), b, lpNode("c", 24, 100)}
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
		nodes      []*orchestration.FleetNode
		wantPlaced int
	}{
		{name: "one host takes one at a time", nodes: []*orchestration.FleetNode{lpNode("a", 32, 100)}, wantPlaced: 1},
		{name: "two hosts take one each", nodes: []*orchestration.FleetNode{lpNode("a", 32, 100), lpNode("b", 32, 100)}, wantPlaced: 2},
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

			fleet.set("node-a", func(n *orchestration.FleetNode) {
				n.HostMetrics.MemAvailableBytes = orchestration.Measured(float64(32 * lpGiB))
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
		node   func() *orchestration.FleetNode
		cfg    LanePlaceConfig
		slots  int
		live   map[string]int
		reason LaneHostRefusalReason
	}{
		{
			name:   "excluded host",
			node:   func() *orchestration.FleetNode { return lpNode("a", 32, 100) },
			cfg:    LanePlaceConfig{ExcludedHosts: []string{"a:9999"}},
			reason: LaneHostExcluded,
		},
		{
			name:   "disk under the configured floor",
			node:   func() *orchestration.FleetNode { return lpNode("a", 32, 50) },
			cfg:    LanePlaceConfig{DiskFloorBytes: 80 * lpGiB},
			reason: LaneHostDiskFull,
		},
		{
			name: "disk not in the node report",
			node: func() *orchestration.FleetNode {
				n := lpNode("a", 32, 100)
				n.HostMetrics.DiskAvailableBytes = orchestration.Unread()
				return n
			},
			reason: LaneHostMeasurementMissing,
		},
		{
			name: "no host metrics at all",
			node: func() *orchestration.FleetNode {
				n := lpNode("a", 32, 100)
				n.HostMetrics = nil
				return n
			},
			reason: LaneHostMeasurementMissing,
		},
		{
			name:   "fleet slots used",
			node:   func() *orchestration.FleetNode { return lpNode("a", 32, 100) },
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
	}{
		{name: "verified host places", evidence: map[string]string{"a": "good"}, want: "a"},
		{name: "failed appraisal", evidence: map[string]string{"a": "bad"}, parked: true},
		{name: "appraisal cannot run", evidence: map[string]string{"a": "error"}, parked: true},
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
				src.Evidence = func(_ context.Context, _, host string) (*orchestration.HostEvidence, error) {
					ref, ok := tt.evidence[host]
					if !ok {
						return nil, nil
					}
					return &orchestration.HostEvidence{ReferenceValues: ref}, nil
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
