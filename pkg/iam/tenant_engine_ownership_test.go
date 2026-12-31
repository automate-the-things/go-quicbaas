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

package iam

import (
	"context"
	"errors"
	"strings"
	"testing"

	dberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
)

// requireForeignUntouched wants the foreign engine tenant of keepid live and
// unchanged, no engine step run on it, and no record of keepid.
func requireForeignUntouched(t *testing.T, engine *tombstoneEngine, store *scriptedMemoryStorage, roles *scriptedSeeder) {
	t.Helper()
	if !engine.live["keepid"] || engine.names["keepid"] != "someone else's" || engine.deletes != 0 {
		t.Fatalf("engine tenant live=%v name=%q deletes=%d, want the foreign tenant untouched",
			engine.live["keepid"], engine.names["keepid"], engine.deletes)
	}
	if len(engine.errs["quotas"]) != 1 || len(engine.errs["entitlements"]) != 1 {
		t.Fatal("a quota or entitlement step ran on the foreign engine tenant")
	}
	if roles != nil && roles.calls != 0 {
		t.Fatal("the role step ran on the foreign engine tenant")
	}
	if _, ok := store.tenants["keepid"]; ok {
		t.Fatalf("keepid has a record %+v, want none", store.tenants["keepid"])
	}
}

// armSteps makes every engine configuration step fail, so that a step run on
// the foreign tenant is seen.
func armSteps(engine *tombstoneEngine) {
	engine.errs["quotas"] = []error{errors.New("quota step ran")}
	engine.errs["entitlements"] = []error{errors.New("entitlement step ran")}
}

// Another caller creates the id in the engine between the probe and the
// engine create: the id is that caller's.
func TestCreateTenant_ForeignEngineCreateAfterProbe(t *testing.T) {
	mgr, engine, store := newResumableManager()
	roles := &scriptedSeeder{}
	mgr.SetRoleSeeder(roles)
	armSteps(engine)
	engine.beforeCreate = func(id string) {
		if !engine.live[id] {
			engine.foreign(id)
		}
	}
	_, err := mgr.CreateTenant(context.Background(), keepOpts())
	requireCode(t, err, dberrors.ErrAlreadyExists)
	requireForeignUntouched(t, engine, store, roles)
}

// interruptedBeforeEngine leaves "keepid" with an unfinished creation whose
// engine create never ran, and then another caller takes the id in the engine.
func interruptedBeforeEngine(t *testing.T) (*DefaultTenantManager, *tombstoneEngine, *scriptedMemoryStorage) {
	t.Helper()
	mgr, engine, store := newResumableManager()
	engine.errs["create"] = electionErrs()
	if _, err := mgr.CreateTenant(context.Background(), keepOpts()); !IsLeaderLoss(err) {
		t.Fatalf("CreateTenant error = %v, want a leader loss", err)
	}
	if engine.live["keepid"] {
		t.Fatal("the interrupted create made an engine tenant")
	}
	engine.foreign("keepid")
	armSteps(engine)
	return mgr, engine, store
}

// The id is taken in the engine while an interrupted creation waits for its
// retry: the retry is refused and leaves the foreign tenant alone.
func TestCreateTenant_ForeignEngineCreateWhileInterrupted(t *testing.T) {
	mgr, engine, store := interruptedBeforeEngine(t)
	_, err := mgr.CreateTenant(context.Background(), keepOpts())
	requireCode(t, err, dberrors.ErrAlreadyExists)
	requireForeignUntouched(t, engine, store, nil)
}

// requireTokenNames wants every engine create asked under one token name.
func requireTokenNames(t *testing.T, engine *tombstoneEngine, creates int) {
	t.Helper()
	if len(engine.createNames) != creates {
		t.Fatalf("engine creates = %q, want %d", engine.createNames, creates)
	}
	for _, name := range engine.createNames {
		if !strings.HasPrefix(name, "creating:") || len(name) != len("creating:")+32 || name != engine.createNames[0] {
			t.Fatalf("engine creates = %q, want one token name", engine.createNames)
		}
	}
}

// requireCreated wants keepid finished, its engine tenant live under the
// requested name and never deleted.
func requireCreated(t *testing.T, mgr *DefaultTenantManager, engine *tombstoneEngine) {
	t.Helper()
	stored, err := mgr.GetTenant(context.Background(), "keepid")
	if err != nil || stored.Provisioning != nil {
		t.Fatalf("GetTenant = %+v (%v), want a finished tenant", stored, err)
	}
	if !engine.live["keepid"] || engine.names["keepid"] != "Keep ID" || engine.deletes != 0 {
		t.Fatalf("engine tenant live=%v name=%q deletes=%d, want it live under the requested name",
			engine.live["keepid"], engine.names["keepid"], engine.deletes)
	}
}

// An engine create whose answer an election hid made this creation's tenant,
// which the token name proves: the creation adopts it.
func TestCreateTenant_LostEngineAnswerAdopted(t *testing.T) {
	t.Run("within_the_call", func(t *testing.T) {
		mgr, engine, _ := newResumableManager()
		engine.lost["create"] = electionErrs()[:1]
		if _, err := mgr.CreateTenant(context.Background(), keepOpts()); err != nil {
			t.Fatalf("CreateTenant error = %v, want the tenant", err)
		}
		requireTokenNames(t, engine, 2)
		requireCreated(t, mgr, engine)
	})
	t.Run("by_the_retry", func(t *testing.T) {
		mgr, engine, store := newResumableManager()
		store.swapErrs = electionErrs() // the record cannot yet say it owns the engine tenant
		if _, err := mgr.CreateTenant(context.Background(), keepOpts()); !IsLeaderLoss(err) {
			t.Fatalf("CreateTenant error = %v, want a leader loss", err)
		}
		if p := store.tenants["keepid"].Provisioning; p == nil || p.EngineOwned {
			t.Fatalf("record = %+v, want an unfinished creation that does not yet own its engine tenant", p)
		}
		if _, err := mgr.CreateTenant(context.Background(), keepOpts()); err != nil {
			t.Fatalf("retry error = %v, want the tenant", err)
		}
		requireTokenNames(t, engine, 2)
		requireCreated(t, mgr, engine)
	})
}

// A creation interrupted after its engine tenant was renamed is resumed: the
// record says it owns the engine tenant, so the retry creates nothing.
func TestCreateTenant_ResumedAfterRename(t *testing.T) {
	mgr, engine, store := interruptedTenant(t)
	if p := store.tenants["keepid"].Provisioning; p == nil || !p.EngineOwned || p.Engine == "" {
		t.Fatalf("record = %+v, want an unfinished creation that owns its engine tenant", p)
	}
	if engine.names["keepid"] != "Keep ID" {
		t.Fatalf("engine name = %q, want the requested name", engine.names["keepid"])
	}
	if _, err := mgr.CreateTenant(context.Background(), keepOpts()); err != nil {
		t.Fatalf("retry error = %v, want the tenant", err)
	}
	requireTokenNames(t, engine, 1)
	requireCreated(t, mgr, engine)
}

// A rename the engine refuses rolls the creation back like any other step,
// and the rollback deletes the creation's own engine tenant.
func TestCreateTenant_RenameRefusedRollsBack(t *testing.T) {
	mgr, engine, store := newResumableManager()
	engine.errs["rename"] = []error{errors.New("engine refused")}
	if _, err := mgr.CreateTenant(context.Background(), keepOpts()); err == nil {
		t.Fatal("CreateTenant error = nil, want the refusal")
	}
	if engine.live["keepid"] || !engine.retired["keepid"] {
		t.Fatal("the creation's own engine tenant was not deleted")
	}
	if _, ok := store.tenants["keepid"]; ok {
		t.Fatal("the record of a rolled-back creation is left")
	}
}
