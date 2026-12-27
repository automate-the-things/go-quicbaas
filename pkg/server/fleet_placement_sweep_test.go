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
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jeremyhahn/go-quicbaas/pkg/fleetregistry"
	"github.com/jeremyhahn/go-quicbaas/pkg/measure"
	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
)

type placementTenants struct {
	ids []string
	err error
}

func (p placementTenants) ListTenantIDs(context.Context) ([]string, error) { return p.ids, p.err }

// recordingPlacementSweep records the tenant each sweep's context routes to.
type recordingPlacementSweep struct {
	mu    sync.Mutex
	swept map[string]string
	fail  map[string]error
	calls chan struct{}
}

func (r *recordingPlacementSweep) SweepTenant(ctx context.Context, tenantID string) (*orchestration.PlacementSweepResult, error) {
	r.mu.Lock()
	r.swept[tenantID] = orchestration.TenantFromContext(ctx)
	r.mu.Unlock()
	if r.calls != nil {
		select {
		case r.calls <- struct{}{}:
		case <-ctx.Done():
		}
	}
	return nil, r.fail[tenantID]
}

type placementLeaderAnswer struct {
	leads bool
	err   error
}

func (p placementLeaderAnswer) IsLeader() (bool, error) { return p.leads, p.err }

type placementLoad struct{}

func (placementLoad) LiveJobsByHost() map[string]int { return nil }

func TestPlacementLeader_FailsClosedOnACluster(t *testing.T) {
	t.Parallel()
	if !placementLeader(false, nil)() {
		t.Fatal("a single node does not lead")
	}
	if placementLeader(true, nil) != nil {
		t.Fatal("a clustered node with no leadership to read was given an answer")
	}
	for _, tc := range []struct {
		answer placementLeaderAnswer
		want   bool
	}{
		{placementLeaderAnswer{leads: true}, true},
		{placementLeaderAnswer{}, false},
		{placementLeaderAnswer{leads: true, err: errors.New("no quorum")}, false},
	} {
		if got := placementLeader(true, tc.answer)(); got != tc.want {
			t.Fatalf("leader of %+v = %v, want %v", tc.answer, got, tc.want)
		}
	}
}

// Every tenant is swept under its own routing tenant, and one tenant's
// failure does not stop the others.
func TestSweepFleetPlacement_SweepsEveryTenantInItsOwnContext(t *testing.T) {
	t.Parallel()
	srv := &Server{logger: newDrainTestLogger(t)}
	broken := errors.New("kv down")
	sweep := &recordingPlacementSweep{swept: map[string]string{}, fail: map[string]error{"a": broken}}
	err := srv.sweepFleetPlacement(context.Background(), sweep, placementTenants{ids: []string{"a", "b", "c"}})
	if !errors.Is(err, broken) {
		t.Fatalf("sweep = %v, want tenant a's failure", err)
	}
	if len(sweep.swept) != 3 {
		t.Fatalf("swept = %v, want all three tenants", sweep.swept)
	}
	for tenant, carried := range sweep.swept {
		if tenant != carried {
			t.Fatalf("tenant %s was swept as %q", tenant, carried)
		}
	}

	listErr := errors.New("no tenants")
	if err := srv.sweepFleetPlacement(context.Background(), sweep, placementTenants{err: listErr}); !errors.Is(err, listErr) {
		t.Fatalf("sweep = %v, want the listing failure", err)
	}
}

func TestRunFleetPlacementSweep_SweepsOnlyWhileLeaderAndStops(t *testing.T) {
	t.Parallel()
	srv := &Server{logger: newDrainTestLogger(t)}
	srv.stopFleetPlacementSweep() // never started
	var leads atomic.Bool
	asked := make(chan struct{}, 1)
	leader := func() bool {
		select {
		case asked <- struct{}{}:
		default:
		}
		return leads.Load()
	}
	sweep := &recordingPlacementSweep{swept: map[string]string{}, calls: make(chan struct{})}
	srv.runFleetPlacementSweep(sweep, placementTenants{ids: []string{"a"}}, leader, time.Millisecond)
	for range 3 {
		<-asked
	}
	sweep.mu.Lock()
	early := len(sweep.swept)
	sweep.mu.Unlock()
	if early != 0 {
		t.Fatal("a node that does not lead swept")
	}
	leads.Store(true)
	<-sweep.calls
	srv.stopFleetPlacementSweep()
	if srv.fleetPlacementSweep != nil {
		t.Fatal("a stopped sweep is still recorded")
	}
}

func TestStartFleetPlacementSweep_NeedsItsCollaborators(t *testing.T) {
	t.Parallel()
	srv := &Server{logger: newDrainTestLogger(t)}
	kv, sessions := orchestration.NewMemoryTaskKV(), orchestration.NewInMemoryAgentStore()
	srv.startFleetPlacementSweep(placementLoad{}, kv, sessions) // no registry
	srv.fleetRegistry = orchestration.NewInMemoryFleetRegistry()
	srv.startFleetPlacementSweep(struct{}{}, kv, sessions)      // no load reporter
	srv.startFleetPlacementSweep(placementLoad{}, kv, sessions) // no tenants
	if srv.fleetPlacementSweep != nil {
		t.Fatal("a sweep started without a registry, a load reporter or tenants")
	}
}

// The sweep the server builds moves a drifted review session through the job
// that holds it, and only raises a consent request for a drifted agent one.
func TestNewFleetPlacementSweep_MovesReviewWorkAndAsksForAgentWork(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(orchestration.ContextWithTenant(context.Background(), "acme"), time.Minute)
	defer cancel()
	now := time.Now()
	registry := orchestration.NewInMemoryFleetRegistry()
	for _, host := range []string{"h1", "h2"} {
		if err := registry.RegisterFleetNode(ctx, &orchestration.FleetNode{
			ID: host, TenantID: "acme", Name: host, Host: host + ":9091", NodeType: "worker",
			Status: orchestration.FleetNodeStatusRunning, MaxConcurrentJobs: 4, LastSeen: now.UnixNano(),
			HostMetrics: &fleetregistry.HostMetrics{
				CollectedAt: now, CPUUtilization: measure.Derived(0.1), CPUCount: measure.Measured(32),
				Load1: measure.Measured(1), Load5: measure.Measured(1), Load15: measure.Measured(1),
				MemTotalBytes: measure.Measured(128 << 30), MemAvailableBytes: measure.Measured(120 << 30),
				DiskTotalBytes: measure.Measured(1 << 40), DiskAvailableBytes: measure.Measured(1 << 39),
			},
		}); err != nil {
			t.Fatalf("RegisterFleetNode: %v", err)
		}
	}
	sessions := orchestration.NewInMemoryAgentStore()
	for id, role := range map[string]orchestration.AgentRole{
		"rev-1": orchestration.AgentRoleReview, "code-1": orchestration.AgentRoleCoding,
	} {
		if err := sessions.PutSession(ctx, &orchestration.SessionRecord{
			SessionID: id, TenantID: "acme", Backend: "bot", Role: role, HostAffinity: "h1", Status: orchestration.SessionStateActive,
		}); err != nil {
			t.Fatalf("PutSession: %v", err)
		}
	}
	kv := orchestration.NewMemoryTaskKV()
	parts, err := newFleetPlacementParts(kv, registry, sessions)
	if err != nil {
		t.Fatal(err)
	}
	for name, role := range map[string]string{"reviews": "review", "agents": "agent"} {
		if _, err := parts.specs.DeclarePlacement(ctx, "acme", &orchestration.PlacementSpec{
			Name: name, Role: role, Hosts: []string{"h2"}, Actuate: true,
		}); err != nil {
			t.Fatalf("DeclarePlacement: %v", err)
		}
	}
	sweep, err := newFleetPlacementSweep(kv, registry, sessions, placementLoad{}, time.Hour, func() bool { return true })
	if err != nil {
		t.Fatalf("newFleetPlacementSweep: %v", err)
	}

	orders, err := orchestration.NewRelocationStore(kv)
	if err != nil {
		t.Fatal(err)
	}
	job := make(chan error, 1)
	go func() {
		for ctx.Err() == nil {
			order, err := orders.Take(ctx, "acme", "rev-1")
			if err != nil {
				job <- err
				return
			}
			if order != nil {
				if order.Move.ToHost != "h2" {
					err = errors.New("ordered to " + order.Move.ToHost)
				}
				job <- errors.Join(err, orders.Settle(ctx, order, err))
				return
			}
			time.Sleep(time.Millisecond)
		}
		job <- ctx.Err()
	}()
	result, err := sweep.SweepTenant(ctx, "acme")
	if err != nil {
		t.Fatalf("SweepTenant: %v", err)
	}
	if err := <-job; err != nil {
		t.Fatalf("job: %v; sweep = %+v", err, result)
	}
	// Every order the sweep places ends as a record, so one record means the
	// agent session was never ordered to move.
	records, err := parts.actuations.List(ctx, "acme")
	if err != nil || len(records) != 1 || records[0].WorkID != "rev-1" {
		t.Fatalf("actuations = %+v, %v; want the review session's move alone", records, err)
	}
	asked, err := parts.consents.List(ctx, "acme", "")
	if err != nil || len(asked) != 1 || asked[0].Move.WorkID != "code-1" {
		t.Fatalf("consent requests = %+v, %v; want one for the agent session", asked, err)
	}
}
