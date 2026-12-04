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

	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	"github.com/jeremyhahn/go-quicbaas/pkg/kvstore"
)

func testTenantAgent(principal string) *TenantAgent {
	return &TenantAgent{
		Agent:        AgentRefTo("lead-1"),
		Principal:    principal,
		SigningKeyID: "tenant-agent-signing-tenant-a",
	}
}

// guardedTestKV is a KV that offers every guarded write the tenant stores use.
type guardedTestKV interface {
	interfaces.KVStore
	guardedCreator
	guardedDeleter
	guardedSwapper
}

// racingKV runs onGet once, right after the next Get returns from the inner
// KV: it stands in for another store instance (another node) writing between
// this instance's read and its write.
type racingKV struct {
	guardedTestKV
	mu    sync.Mutex
	onGet func()
	fired bool
}

func newRacingKV(t *testing.T) *racingKV {
	t.Helper()
	inner, ok := NewMemoryTaskKV().(guardedTestKV)
	if !ok {
		t.Fatal("NewMemoryTaskKV does not offer every guarded write")
	}
	return &racingKV{guardedTestKV: inner}
}

func (k *racingKV) Get(ctx context.Context, key string) ([]byte, error) {
	k.mu.Lock()
	hook := k.onGet
	k.onGet = nil
	k.mu.Unlock()
	data, err := k.guardedTestKV.Get(ctx, key)
	if hook != nil {
		hook()
		k.mu.Lock()
		k.fired = true
		k.mu.Unlock()
	}
	return data, err
}

func TestTenantAgentStore_CompetingInstancesOneWins(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	kv := newRacingKV(t)
	a := NewTenantAgentStore(kv)
	b := NewTenantAgentStore(kv)

	var errB error
	kv.onGet = func() { errB = b.CreateTenantAgent(ctx, "tenant-a", testTenantAgent("principal-b")) }
	errA := a.CreateTenantAgent(ctx, "tenant-a", testTenantAgent("principal-a"))
	if !kv.fired {
		t.Fatal("the competing write never ran")
	}
	if errB != nil {
		t.Fatalf("competing CreateTenantAgent() error = %v", errB)
	}
	var exists *TenantAgentExistsError
	if !errors.As(errA, &exists) {
		t.Errorf("CreateTenantAgent() error = %v, want *TenantAgentExistsError", errA)
	} else if exists.Principal != "principal-b" {
		t.Errorf("exists principal = %q, want principal-b", exists.Principal)
	}
	got, err := a.GetTenantAgent(ctx, "tenant-a")
	if err != nil {
		t.Fatalf("GetTenantAgent() error = %v", err)
	}
	if got.Principal != "principal-b" {
		t.Errorf("stored principal = %q, want principal-b", got.Principal)
	}
}

func TestTenantStores_RefuseAnUnguardedKV(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	var storeErr *AgentCatalogStoreError

	plans := NewTenantPlanStore(kvstore.NewMemory())
	if err := plans.PutTenantPlan(ctx, "tenant-a", testTenantPlan(1), 0); !errors.As(err, &storeErr) {
		t.Errorf("PutTenantPlan() error = %v, want *AgentCatalogStoreError", err)
	}
	if _, err := plans.GetTenantPlan(ctx, "tenant-a"); !errors.Is(err, ErrTenantPlanUnknown) {
		t.Errorf("GetTenantPlan() error = %v, want unknown", err)
	}

	agents := NewTenantAgentStore(kvstore.NewMemory())
	if err := agents.CreateTenantAgent(ctx, "tenant-a", testTenantAgent("principal-a")); !errors.As(err, &storeErr) {
		t.Errorf("CreateTenantAgent() error = %v, want *AgentCatalogStoreError", err)
	}
	if _, err := agents.GetTenantAgent(ctx, "tenant-a"); !errors.Is(err, ErrTenantAgentUnknown) {
		t.Errorf("GetTenantAgent() error = %v, want unknown", err)
	}
}

func TestTenantAgentStore_Lifecycle(t *testing.T) {
	t.Parallel()

	auditor := &recordingAuditor{}
	store := NewTenantAgentStore(NewMemoryTaskKV(), WithStoreAuditor(auditor)).(*tenantAgentStore)
	clock := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
	store.now = func() time.Time { return clock }
	ctx := context.Background()

	if err := store.CreateTenantAgent(ctx, "tenant-a", testTenantAgent("tenant-agent-a")); err != nil {
		t.Fatalf("CreateTenantAgent() error = %v", err)
	}
	got, err := store.GetTenantAgent(ctx, "tenant-a")
	if err != nil {
		t.Fatalf("GetTenantAgent() error = %v", err)
	}
	if got.TenantID != "tenant-a" || got.Agent != AgentRefTo("lead-1") || got.Principal != "tenant-agent-a" ||
		got.SigningKeyID != "tenant-agent-signing-tenant-a" || !got.CreatedAt.Equal(clock) || !got.UpdatedAt.Equal(clock) {
		t.Fatalf("round trip = %+v", got)
	}

	err = store.CreateTenantAgent(ctx, "tenant-a", testTenantAgent("tenant-agent-other"))
	if !errors.Is(err, ErrTenantAgentExists) {
		t.Fatalf("second create error = %v, want ErrTenantAgentExists", err)
	}
	var exists *TenantAgentExistsError
	if !errors.As(err, &exists) || exists.Principal != "tenant-agent-a" {
		t.Fatalf("second create error = %#v, want the holder named", err)
	}
	if held, _ := store.GetTenantAgent(ctx, "tenant-a"); held.Principal != "tenant-agent-a" {
		t.Fatalf("a refused create changed the record: %+v", held)
	}

	later := clock.Add(time.Hour)
	store.now = func() time.Time { return later }
	update := testTenantAgent("tenant-agent-a")
	update.Agent = AgentRef{PoolID: "leads"}
	if err := store.UpdateTenantAgent(ctx, "tenant-a", update); err != nil {
		t.Fatalf("UpdateTenantAgent() error = %v", err)
	}
	got, err = store.GetTenantAgent(ctx, "tenant-a")
	if err != nil {
		t.Fatalf("GetTenantAgent() after update error = %v", err)
	}
	if !got.CreatedAt.Equal(clock) || !got.UpdatedAt.Equal(later) || got.Agent.PoolID != "leads" {
		t.Fatalf("after update = %+v", got)
	}

	if err := store.DeleteTenantAgent(ctx, "tenant-a"); err != nil {
		t.Fatalf("DeleteTenantAgent() error = %v", err)
	}
	if _, err := store.GetTenantAgent(ctx, "tenant-a"); !errors.Is(err, ErrTenantAgentUnknown) {
		t.Fatalf("get after delete error = %v, want ErrTenantAgentUnknown", err)
	}
	if err := store.DeleteTenantAgent(ctx, "tenant-a"); err != nil {
		t.Fatalf("second delete error = %v, want nil", err)
	}

	creates := auditActions(auditor, AuditActionCreate)
	if len(creates) != 2 || !creates[0].Success || creates[1].Success {
		t.Fatalf("create events = %+v, want one success then one refusal", creates)
	}
	if updates := auditActions(auditor, AuditActionUpdate); len(updates) != 1 || !updates[0].Success {
		t.Fatalf("update events = %+v", updates)
	}
	if deletes := auditActions(auditor, AuditActionDelete); len(deletes) != 2 {
		t.Fatalf("delete events = %+v, want 2", deletes)
	}
	for _, event := range auditor.all() {
		if event.Resource != AuditResourceTenantAgent || event.ResourceID != TenantAgentRecordID || event.TenantID != "tenant-a" {
			t.Fatalf("event = %+v", event)
		}
	}
	if n := len(auditor.all()); n != 5 {
		t.Fatalf("recorded %d events, want 5", n)
	}
}

func TestTenantAgentStore_RefusesBadWrites(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		agent *TenantAgent
	}{
		{name: "nil", agent: nil},
		{name: "zero agent ref", agent: &TenantAgent{Principal: "p-1", SigningKeyID: "k"}},
		{name: "agent and pool", agent: &TenantAgent{Agent: AgentRef{AgentID: "lead-1", PoolID: "leads"}, Principal: "p-1", SigningKeyID: "k"}},
		{name: "blank principal", agent: &TenantAgent{Agent: AgentRefTo("lead-1"), Principal: " ", SigningKeyID: "k"}},
		{name: "blank key", agent: &TenantAgent{Agent: AgentRefTo("lead-1"), Principal: "p-1", SigningKeyID: ""}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			store := NewInMemoryTenantAgentStore()
			ctx := context.Background()
			err := store.CreateTenantAgent(ctx, "tenant-a", tt.agent)
			var invalid *InputValidationError
			if !errors.As(err, &invalid) {
				t.Fatalf("error = %v, want *InputValidationError", err)
			}
			if _, err := store.GetTenantAgent(ctx, "tenant-a"); !errors.Is(err, ErrTenantAgentUnknown) {
				t.Fatalf("a refused write stored a record: %v", err)
			}
		})
	}
}

func TestTenantAgentStore_UpdateRequiresAnAppointment(t *testing.T) {
	t.Parallel()

	store := NewInMemoryTenantAgentStore()
	err := store.UpdateTenantAgent(context.Background(), "tenant-a", testTenantAgent("tenant-agent-a"))
	if !errors.Is(err, ErrTenantAgentUnknown) {
		t.Fatalf("error = %v, want ErrTenantAgentUnknown", err)
	}
}

func createEnrollingTenantAgent(t *testing.T, store TenantAgentStore, tenant, claimID string) *TenantAgent {
	t.Helper()
	agent := testTenantAgent("tenant-agent-a")
	agent.State = TenantAgentEnrolling
	agent.ClaimID = claimID
	if err := store.CreateTenantAgent(context.Background(), tenant, agent); err != nil {
		t.Fatalf("CreateTenantAgent() error = %v", err)
	}
	return agent
}

func TestTenantAgentStore_ActivateOnTheMatchingClaim(t *testing.T) {
	t.Parallel()

	store := NewInMemoryTenantAgentStore()
	ctx := context.Background()
	createEnrollingTenantAgent(t, store, "tenant-a", "claim-1")
	active, err := store.ActivateTenantAgent(ctx, "tenant-a", "claim-1")
	if err != nil {
		t.Fatalf("ActivateTenantAgent() error = %v", err)
	}
	if active.State != TenantAgentActive || !active.IsActive() || active.Principal != "tenant-agent-a" {
		t.Fatalf("activated = %+v, want the active appointment", active)
	}
	got, err := store.GetTenantAgent(ctx, "tenant-a")
	if err != nil || got.State != TenantAgentActive {
		t.Fatalf("GetTenantAgent() = %+v, %v; want active", got, err)
	}
}

func TestTenantAgentStore_ActivateRefusesALostClaim(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	t.Run("deleted", func(t *testing.T) {
		t.Parallel()
		store := NewInMemoryTenantAgentStore()
		createEnrollingTenantAgent(t, store, "tenant-a", "claim-1")
		if err := store.DeleteTenantAgent(ctx, "tenant-a"); err != nil {
			t.Fatalf("DeleteTenantAgent() error = %v", err)
		}
		if _, err := store.ActivateTenantAgent(ctx, "tenant-a", "claim-1"); !errors.Is(err, ErrTenantAgentClaimLost) {
			t.Fatalf("error = %v, want ErrTenantAgentClaimLost", err)
		}
		if _, err := store.GetTenantAgent(ctx, "tenant-a"); !errors.Is(err, ErrTenantAgentUnknown) {
			t.Fatalf("GetTenantAgent() error = %v, want no record", err)
		}
	})
	t.Run("another claim", func(t *testing.T) {
		t.Parallel()
		store := NewInMemoryTenantAgentStore()
		createEnrollingTenantAgent(t, store, "tenant-a", "claim-2")
		if _, err := store.ActivateTenantAgent(ctx, "tenant-a", "claim-1"); !errors.Is(err, ErrTenantAgentClaimLost) {
			t.Fatalf("error = %v, want ErrTenantAgentClaimLost", err)
		}
		if got, _ := store.GetTenantAgent(ctx, "tenant-a"); got.State != TenantAgentEnrolling {
			t.Fatalf("record = %+v, want it left enrolling", got)
		}
	})
	t.Run("retiring", func(t *testing.T) {
		t.Parallel()
		store := NewInMemoryTenantAgentStore()
		createEnrollingTenantAgent(t, store, "tenant-a", "claim-1")
		if _, err := store.BeginRetireTenantAgent(ctx, "tenant-a", time.Now().Add(time.Hour)); err != nil {
			t.Fatalf("BeginRetireTenantAgent() error = %v", err)
		}
		if _, err := store.ActivateTenantAgent(ctx, "tenant-a", "claim-1"); !errors.Is(err, ErrTenantAgentClaimLost) {
			t.Fatalf("error = %v, want ErrTenantAgentClaimLost", err)
		}
	})
}

func TestTenantAgentStore_RebindRequiresTheObservedRecord(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	read := func(t *testing.T, store TenantAgentStore) *TenantAgent {
		t.Helper()
		got, err := store.GetTenantAgent(ctx, "tenant-a")
		if err != nil {
			t.Fatalf("GetTenantAgent() error = %v", err)
		}
		return got
	}

	t.Run("observed", func(t *testing.T) {
		t.Parallel()
		store := NewInMemoryTenantAgentStore()
		createEnrollingTenantAgent(t, store, "tenant-a", "claim-1")
		observed := read(t, store)
		got, err := store.RebindTenantAgent(ctx, "tenant-a", observed, AgentRefTo("lead-2"), "")
		if err != nil {
			t.Fatalf("RebindTenantAgent() error = %v", err)
		}
		stored := read(t, store)
		for _, rec := range []*TenantAgent{got, stored} {
			if rec.Agent != AgentRefTo("lead-2") {
				t.Fatalf("Agent = %+v, want lead-2", rec.Agent)
			}
			if rec.State != observed.State || rec.ClaimID != observed.ClaimID || !rec.CreatedAt.Equal(observed.CreatedAt) ||
				rec.Principal != observed.Principal || rec.SigningKeyID != observed.SigningKeyID {
				t.Fatalf("record = %+v, want only Agent changed from %+v", rec, observed)
			}
		}
	})
	t.Run("stale state", func(t *testing.T) {
		t.Parallel()
		store := NewInMemoryTenantAgentStore()
		createEnrollingTenantAgent(t, store, "tenant-a", "claim-1")
		observed := read(t, store)
		if _, err := store.ActivateTenantAgent(ctx, "tenant-a", "claim-1"); err != nil {
			t.Fatalf("ActivateTenantAgent() error = %v", err)
		}
		before := read(t, store)
		if _, err := store.RebindTenantAgent(ctx, "tenant-a", observed, AgentRefTo("lead-2"), ""); !errors.Is(err, ErrTenantAgentClaimLost) {
			t.Fatalf("RebindTenantAgent(stale) error = %v, want ErrTenantAgentClaimLost", err)
		}
		after := read(t, store)
		if *after != *before {
			t.Fatalf("record = %+v, want it unchanged %+v", after, before)
		}
	})
	t.Run("another principal", func(t *testing.T) {
		t.Parallel()
		store := NewInMemoryTenantAgentStore()
		createEnrollingTenantAgent(t, store, "tenant-a", "claim-1")
		observed := read(t, store)
		observed.Principal = "tenant-agent-b"
		before := read(t, store)
		if _, err := store.RebindTenantAgent(ctx, "tenant-a", observed, AgentRefTo("lead-2"), ""); !errors.Is(err, ErrTenantAgentClaimLost) {
			t.Fatalf("RebindTenantAgent(other principal) error = %v, want ErrTenantAgentClaimLost", err)
		}
		if after := read(t, store); *after != *before {
			t.Fatalf("record = %+v, want it unchanged %+v", after, before)
		}
	})
	t.Run("missing", func(t *testing.T) {
		t.Parallel()
		store := NewInMemoryTenantAgentStore()
		observed := testTenantAgent("tenant-agent-a")
		if _, err := store.RebindTenantAgent(ctx, "tenant-a", observed, AgentRefTo("lead-2"), ""); !errors.Is(err, ErrTenantAgentUnknown) {
			t.Fatalf("RebindTenantAgent(missing) error = %v, want ErrTenantAgentUnknown", err)
		}
	})
}

func TestTenantAgentStore_RebindRecordsTheThumbprint(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	store := NewInMemoryTenantAgentStore()
	createEnrollingTenantAgent(t, store, "tenant-a", "claim-1")
	observed, err := store.GetTenantAgent(ctx, "tenant-a")
	if err != nil {
		t.Fatalf("GetTenantAgent() error = %v", err)
	}
	got, err := store.RebindTenantAgent(ctx, "tenant-a", observed, AgentRefTo("lead-2"), "thumb-2")
	if err != nil {
		t.Fatalf("RebindTenantAgent() error = %v", err)
	}
	stored, err := store.GetTenantAgent(ctx, "tenant-a")
	if err != nil {
		t.Fatalf("GetTenantAgent() error = %v", err)
	}
	for _, rec := range []*TenantAgent{got, stored} {
		if rec.CertThumbprint != "thumb-2" {
			t.Fatalf("CertThumbprint = %q, want thumb-2", rec.CertThumbprint)
		}
	}

	// observed still carries the thumbprint from before the rebind.
	if _, err := store.RebindTenantAgent(ctx, "tenant-a", observed, AgentRefTo("lead-3"), "thumb-3"); !errors.Is(err, ErrTenantAgentClaimLost) {
		t.Fatalf("RebindTenantAgent(stale thumbprint) error = %v, want ErrTenantAgentClaimLost", err)
	}
	after, err := store.GetTenantAgent(ctx, "tenant-a")
	if err != nil {
		t.Fatalf("GetTenantAgent() error = %v", err)
	}
	if *after != *stored {
		t.Fatalf("record = %+v, want it unchanged %+v", after, stored)
	}
}

func TestTenantAgentStore_BeginRetireRefusesAFreshEnrollment(t *testing.T) {
	t.Parallel()

	store := NewInMemoryTenantAgentStore()
	ctx := context.Background()
	createEnrollingTenantAgent(t, store, "tenant-a", "claim-1")
	if _, err := store.BeginRetireTenantAgent(ctx, "tenant-a", time.Now().Add(-time.Hour)); !errors.Is(err, ErrTenantAgentEnrolling) {
		t.Fatalf("error = %v, want ErrTenantAgentEnrolling", err)
	}
	if _, err := store.ActivateTenantAgent(ctx, "tenant-a", "claim-1"); err != nil {
		t.Fatalf("the enrollment keeps its claim: %v", err)
	}
}

func TestTenantAgentStore_BeginRetireTakesOverAStaleEnrollment(t *testing.T) {
	t.Parallel()

	store := NewInMemoryTenantAgentStore()
	ctx := context.Background()
	createEnrollingTenantAgent(t, store, "tenant-a", "claim-1")
	held, err := store.BeginRetireTenantAgent(ctx, "tenant-a", time.Now().Add(time.Hour))
	if err != nil {
		t.Fatalf("BeginRetireTenantAgent() error = %v", err)
	}
	if held.State != TenantAgentRetiring || held.IsActive() || held.Principal != "tenant-agent-a" {
		t.Fatalf("held = %+v, want the retiring appointment", held)
	}
	again, err := store.BeginRetireTenantAgent(ctx, "tenant-a", time.Now().Add(-time.Hour))
	if err != nil || again.State != TenantAgentRetiring {
		t.Fatalf("a retry of retirement = %+v, %v; want it retiring", again, err)
	}
}

func TestTenantAgentStore_FinishRetireDeletesOnlyTheRetiringRecord(t *testing.T) {
	t.Parallel()

	store := NewInMemoryTenantAgentStore()
	ctx := context.Background()
	if err := store.CreateTenantAgent(ctx, "tenant-a", testTenantAgent("tenant-agent-a")); err != nil {
		t.Fatalf("CreateTenantAgent() error = %v", err)
	}
	held, err := store.BeginRetireTenantAgent(ctx, "tenant-a", time.Now())
	if err != nil {
		t.Fatalf("BeginRetireTenantAgent() error = %v", err)
	}
	if err := store.FinishRetireTenantAgent(ctx, "tenant-a", testTenantAgent("tenant-agent-a")); err == nil {
		t.Fatal("FinishRetireTenantAgent() accepted a record that is not retiring")
	}

	// A record replaced after retirement began is not the one retired.
	if err := store.DeleteTenantAgent(ctx, "tenant-a"); err != nil {
		t.Fatalf("DeleteTenantAgent() error = %v", err)
	}
	if err := store.CreateTenantAgent(ctx, "tenant-a", testTenantAgent("tenant-agent-b")); err != nil {
		t.Fatalf("CreateTenantAgent() error = %v", err)
	}
	if err := store.FinishRetireTenantAgent(ctx, "tenant-a", held); err != nil {
		t.Fatalf("FinishRetireTenantAgent() error = %v", err)
	}
	if got, err := store.GetTenantAgent(ctx, "tenant-a"); err != nil || got.Principal != "tenant-agent-b" {
		t.Fatalf("GetTenantAgent() = %+v, %v; want the new appointment kept", got, err)
	}

	held, err = store.BeginRetireTenantAgent(ctx, "tenant-a", time.Now())
	if err != nil {
		t.Fatalf("BeginRetireTenantAgent() error = %v", err)
	}
	if err := store.FinishRetireTenantAgent(ctx, "tenant-a", held); err != nil {
		t.Fatalf("FinishRetireTenantAgent() error = %v", err)
	}
	if _, err := store.GetTenantAgent(ctx, "tenant-a"); !errors.Is(err, ErrTenantAgentUnknown) {
		t.Fatalf("GetTenantAgent() error = %v, want the retired record gone", err)
	}
}

func TestTenantAgentStore_TenantsAreIsolated(t *testing.T) {
	t.Parallel()

	store := NewInMemoryTenantAgentStore()
	ctx := context.Background()

	if err := store.CreateTenantAgent(ctx, "tenant-a", testTenantAgent("tenant-agent-a")); err != nil {
		t.Fatalf("create in tenant-a: %v", err)
	}
	if _, err := store.GetTenantAgent(ctx, "tenant-b"); !errors.Is(err, ErrTenantAgentUnknown) {
		t.Fatalf("tenant-b sees an appointment: %v", err)
	}
	if err := store.CreateTenantAgent(ctx, "tenant-b", testTenantAgent("tenant-agent-b")); err != nil {
		t.Fatalf("create in tenant-b: %v", err)
	}
	if err := store.DeleteTenantAgent(ctx, "tenant-b"); err != nil {
		t.Fatalf("delete tenant-b: %v", err)
	}
	a, err := store.GetTenantAgent(ctx, "tenant-a")
	if err != nil || a.Principal != "tenant-agent-a" {
		t.Fatalf("tenant-a after tenant-b's delete = %+v, %v", a, err)
	}

	other := NewInMemoryTenantAgentStore()
	forged := testTenantAgent("tenant-agent-a")
	forged.TenantID = "tenant-b"
	if err := other.CreateTenantAgent(ctx, "tenant-a", forged); err != nil {
		t.Fatalf("create with a foreign body tenant: %v", err)
	}
	if forged.TenantID != "tenant-a" {
		t.Fatalf("stored body names tenant %q, want tenant-a", forged.TenantID)
	}
	got, err := other.GetTenantAgent(ctx, "tenant-a")
	if err != nil || got.TenantID != "tenant-a" {
		t.Fatalf("read back = %+v, %v; want tenant-a", got, err)
	}
	if _, err := other.GetTenantAgent(ctx, "tenant-b"); !errors.Is(err, ErrTenantAgentUnknown) {
		t.Fatalf("the body's tenant gained an appointment: %v", err)
	}
}

func TestTenantAgentStore_RefusesAContextScopedToAnotherTenant(t *testing.T) {
	t.Parallel()

	store := NewInMemoryTenantAgentStore()
	ctx := ContextWithTenant(context.Background(), "tenant-b")

	checks := map[string]error{
		"create": store.CreateTenantAgent(ctx, "tenant-a", testTenantAgent("tenant-agent-a")),
		"update": store.UpdateTenantAgent(ctx, "tenant-a", testTenantAgent("tenant-agent-a")),
		"delete": store.DeleteTenantAgent(ctx, "tenant-a"),
	}
	_, checks["get"] = store.GetTenantAgent(ctx, "tenant-a")
	for name, err := range checks {
		if !errors.Is(err, ErrAccountTenantScope) {
			t.Errorf("%s error = %v, want ErrAccountTenantScope", name, err)
		}
	}
}

func TestTenantAgentStore_CorruptRecordIsAStoreError(t *testing.T) {
	t.Parallel()

	kv := kvstore.NewMemory()
	store := NewTenantAgentStore(kv)
	ctx := context.Background()
	key, err := tenantAgentKey("tenant-a")
	if err != nil {
		t.Fatalf("tenantAgentKey() error = %v", err)
	}
	if err := kv.Put(ctx, key, []byte("{not json")); err != nil {
		t.Fatalf("Put() error = %v", err)
	}
	if _, err := store.GetTenantAgent(ctx, "tenant-a"); !errors.Is(err, ErrAgentCatalogStore) {
		t.Fatalf("error = %v, want ErrAgentCatalogStore", err)
	}
}
