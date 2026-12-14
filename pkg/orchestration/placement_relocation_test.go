// Copyright (c) 2025 Jeremy Hahn
// SPDX-License-Identifier: AGPL-3.0-only

package orchestration

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

// listedFleetRegistry lists a fixed set of nodes.
type listedFleetRegistry struct {
	FleetRegistry
	nodes []*FleetNode
	err   error
}

func (r *listedFleetRegistry) ListFleetNodes(context.Context, string, *FleetNodeFilter) ([]*FleetNode, error) {
	return r.nodes, r.err
}

type hostLoad map[string]int

func (l hostLoad) LiveJobsByHost() map[string]int { return l }

func nodeAt(t *testing.T, id, endpoint string, now time.Time) *FleetNode {
	t.Helper()
	node := measuredNode(id, now)
	node.Host = endpoint
	return node
}

func TestFleetDestinationAdmission(t *testing.T) {
	ctx := context.Background()
	now := time.Now()
	unmeasured := &FleetNode{ID: "n0", Host: "good1:7000", LastSeen: now.UnixNano()}
	registry := &listedFleetRegistry{nodes: []*FleetNode{unmeasured, nodeAt(t, "n1", "good1:7001", now), nodeAt(t, "n2", "full:7000", now)}}
	full := nodeAt(t, "n2", "full:7000", now)
	full.MaxConcurrentJobs = 1
	registry.nodes[2] = full

	adm, err := NewFleetDestinationAdmission(registry, defaultAdmission(t), hostLoad{"full:7000": 1})
	if err != nil {
		t.Fatalf("NewFleetDestinationAdmission: %v", err)
	}
	adm.now = func() time.Time { return now }

	// One unmeasured node and one healthy node on a host: admitted.
	if refusal, err := adm.AdmitDestination(ctx, "t", "good1", "ci"); err != nil || refusal != nil {
		t.Fatalf("good1: refusal=%v err=%v, want admitted", refusal, err)
	}
	// The only node on the host is at its declared width.
	if refusal, err := adm.AdmitDestination(ctx, "t", "full", "ci"); err != nil || refusal == nil || refusal.Reason != FleetAdmissionAtWidth {
		t.Fatalf("full: refusal=%v err=%v, want at_declared_width", refusal, err)
	}
	// No node on the host at all.
	if refusal, err := adm.AdmitDestination(ctx, "t", "absent", "ci"); err != nil || refusal == nil || refusal.Reason != FleetAdmissionUnregistered {
		t.Fatalf("absent: refusal=%v err=%v, want unregistered", refusal, err)
	}
	registry.err = errors.New("down")
	if _, err := adm.AdmitDestination(ctx, "t", "good1", "ci"); err == nil {
		t.Fatal("a registry failure was not an error")
	}
	if _, err := NewFleetDestinationAdmission(nil, defaultAdmission(t), nil); !errors.Is(err, ErrDestinationAdmissionIncomplete) {
		t.Fatalf("nil registry: err=%v", err)
	}
}

// recordStore serves one session record.
type recordStore struct {
	AgentStore
	record *SessionRecord
}

func (s *recordStore) GetSession(_ context.Context, _, id string) (*SessionRecord, error) {
	if s.record == nil || s.record.SessionID != id {
		return nil, errors.New("not found")
	}
	return s.record, nil
}

// spawnCloser records spawns and closes; failSpawn fails spawns pinned to the
// listed endpoints, failClose fails closes of the listed sessions.
type spawnCloser struct {
	spawns    []*SpawnSessionRequest
	tenants   []string
	closes    []string
	failSpawn map[string]bool
	failClose map[string]bool
}

func (s *spawnCloser) SpawnSession(ctx context.Context, req *SpawnSessionRequest) (*SpawnSessionResponse, error) {
	s.spawns = append(s.spawns, req)
	s.tenants = append(s.tenants, TenantFromContext(ctx))
	if s.failSpawn[req.HostAffinity] {
		return nil, errors.New("no room")
	}
	return &SpawnSessionResponse{SessionID: "new-" + req.HostAffinity}, nil
}

func (s *spawnCloser) CloseSession(_ context.Context, req *CloseSessionRequest) (*CloseSessionResponse, error) {
	s.closes = append(s.closes, req.SessionID)
	if s.failClose[req.SessionID] {
		return nil, errors.New("close failed")
	}
	return &CloseSessionResponse{}, nil
}

func relocationRig(t *testing.T) (*SessionRelocator, *recordStore, *spawnCloser) {
	t.Helper()
	now := time.Now()
	store := &recordStore{record: &SessionRecord{
		SessionID: "w1", TenantID: "t", Backend: "claude", ProjectID: "p", Model: "opus",
		HostAffinity: "bad:7000", Status: SessionStateActive, Persistent: true, AccountID: "acct",
	}}
	registry := &listedFleetRegistry{nodes: []*FleetNode{nodeAt(t, "b", "good:7001", now), nodeAt(t, "a", "good:7000", now), nodeAt(t, "x", "other:7000", now)}}
	service := &spawnCloser{failSpawn: map[string]bool{}, failClose: map[string]bool{}}
	relocator, err := NewSessionRelocator(store, registry, service)
	if err != nil {
		t.Fatalf("NewSessionRelocator: %v", err)
	}
	return relocator, store, service
}

var relocationMove = PlacementMove{TenantID: "t", SpecName: "s", SpecGeneration: 1, Role: "ci", WorkID: "w1", SourceHost: "bad", DestinationHost: "good"}

func TestSessionRelocator_RespawnsPinnedThenClosesTheSource(t *testing.T) {
	relocator, _, service := relocationRig(t)
	service.failSpawn["good:7000"] = true
	if err := relocator.Relocate(context.Background(), relocationMove); err != nil {
		t.Fatalf("Relocate: %v", err)
	}
	// Nodes on the destination are tried in id order: a (7000) refused, b (7001) took it.
	if len(service.spawns) != 2 || service.spawns[0].HostAffinity != "good:7000" || service.spawns[1].HostAffinity != "good:7001" {
		t.Fatalf("spawns = %+v", service.spawns)
	}
	req := service.spawns[1]
	if !req.HostAffinityStrict || req.Backend != "claude" || req.ProjectID != "p" || req.AccountID != "acct" || !req.Persistent {
		t.Fatalf("spawn request = %+v, want the record's request pinned strictly", req)
	}
	if service.tenants[1] != "t" {
		t.Fatalf("spawn tenant = %q", service.tenants[1])
	}
	if len(service.closes) != 1 || service.closes[0] != "w1" {
		t.Fatalf("closes = %v, want the source session", service.closes)
	}
}

func TestSessionRelocator_ASpawnFailureLeavesTheWork(t *testing.T) {
	relocator, _, service := relocationRig(t)
	service.failSpawn["good:7000"], service.failSpawn["good:7001"] = true, true
	if err := relocator.Relocate(context.Background(), relocationMove); err == nil || !strings.Contains(err.Error(), "no node") {
		t.Fatalf("err = %v, want no node took the spawn", err)
	}
	if len(service.closes) != 0 {
		t.Fatalf("closed %v after no spawn succeeded", service.closes)
	}
}

func TestSessionRelocator_ACloseFailureClosesTheNewSession(t *testing.T) {
	relocator, _, service := relocationRig(t)
	service.failClose["w1"] = true
	if err := relocator.Relocate(context.Background(), relocationMove); err == nil {
		t.Fatal("a failed close of the source was not an error")
	}
	if len(service.closes) != 2 || service.closes[1] != "new-good:7000" {
		t.Fatalf("closes = %v, want the new session closed again", service.closes)
	}
}

func TestSessionRelocator_Refusals(t *testing.T) {
	ctx := context.Background()
	cases := map[string]func(*SessionRecord, *PlacementMove){
		"foreign tenant": func(r *SessionRecord, _ *PlacementMove) { r.TenantID = "other" },
		"closed":         func(r *SessionRecord, _ *PlacementMove) { r.Status = SessionStateClosed },
		"local":          func(r *SessionRecord, _ *PlacementMove) { r.BackendLocal = true },
		"moved already":  func(r *SessionRecord, _ *PlacementMove) { r.HostAffinity = "good:7000" },
		"no destination": func(_ *SessionRecord, m *PlacementMove) { m.DestinationHost = "nowhere" },
	}
	for name, mutate := range cases {
		relocator, store, service := relocationRig(t)
		move := relocationMove
		mutate(store.record, &move)
		if err := relocator.Relocate(ctx, move); !errors.Is(err, ErrPlacementRelocationRefused) {
			t.Fatalf("%s: err = %v, want a relocation refusal", name, err)
		}
		if len(service.spawns) != 0 || len(service.closes) != 0 {
			t.Fatalf("%s: a refused move reached the service", name)
		}
	}
	if _, err := NewSessionRelocator(nil, &listedFleetRegistry{}, &spawnCloser{}); !errors.Is(err, ErrSessionRelocatorIncomplete) {
		t.Fatalf("nil store: err=%v", err)
	}
}

// fixedSpecs lists fixed specs per tenant.
type fixedSpecs struct {
	PlacementStore
	specs map[string][]*PlacementSpec
	err   map[string]error
}

func (f *fixedSpecs) ListPlacements(_ context.Context, tenantID string) ([]*PlacementSpec, error) {
	return f.specs[tenantID], f.err[tenantID]
}

// fixedDrift reports driftFor for each spec it is asked about.
type fixedDrift struct {
	asked []string
	fail  map[string]bool
}

func (f *fixedDrift) ReportDrift(_ context.Context, tenantID, name string) (*DriftReport, error) {
	f.asked = append(f.asked, tenantID+"/"+name)
	if f.fail[name] {
		return nil, errors.New("inventory down")
	}
	report := driftFor("ci", PlacementAutomatic, 1)
	report.TenantID, report.Spec = tenantID, name
	return report, nil
}

func TestPlacementReconciler_SweepsActuatedSpecsOnly(t *testing.T) {
	ctx := context.Background()
	rig := newActuationRig(t)
	specs := &fixedSpecs{
		specs: map[string][]*PlacementSpec{
			"t1": {{Name: "on", Actuate: true}, {Name: "off"}, {Name: "broken", Actuate: true}},
			"t2": {{Name: "on2", Actuate: true}},
		},
		err: map[string]error{"t3": errors.New("store down")},
	}
	drift := &fixedDrift{fail: map[string]bool{"broken": true}}
	reconciler, err := NewPlacementReconciler(specs, drift, rig.actuator(t), func(context.Context) ([]string, error) {
		return []string{"t1", "t3", "t2"}, nil
	})
	if err != nil {
		t.Fatalf("NewPlacementReconciler: %v", err)
	}
	records, err := reconciler.Sweep(ctx)
	if err == nil || !strings.Contains(err.Error(), "broken") || !strings.Contains(err.Error(), "t3") {
		t.Fatalf("err = %v, want the broken spec and the unlistable tenant", err)
	}
	if strings.Join(drift.asked, ",") != "t1/on,t1/broken,t2/on2" {
		t.Fatalf("asked = %v, want the actuated specs of every listable tenant", drift.asked)
	}
	if len(records) != 2 || records[0].TenantID != "t1" || records[1].TenantID != "t2" || records[0].Outcome != ActuationMoved {
		t.Fatalf("records = %+v, want one move per actuated spec", records)
	}
	if _, err := NewPlacementReconciler(specs, drift, nil, nil); !errors.Is(err, ErrPlacementReconcilerIncomplete) {
		t.Fatalf("incomplete: err=%v", err)
	}
	failing, _ := NewPlacementReconciler(specs, drift, rig.actuator(t), func(context.Context) ([]string, error) { return nil, errors.New("no tenants") })
	if _, err := failing.Sweep(ctx); err == nil {
		t.Fatal("a tenant listing failure was not an error")
	}
}

func TestPlacementReconciler_RunStopsWithItsContext(t *testing.T) {
	rig := newActuationRig(t)
	swept := make(chan struct{}, 8)
	reconciler, err := NewPlacementReconciler(&fixedSpecs{}, &fixedDrift{}, rig.actuator(t), func(context.Context) ([]string, error) {
		swept <- struct{}{}
		return nil, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { reconciler.Run(ctx, time.Millisecond, nil); close(done) }()
	<-swept
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not stop with its context")
	}
}
