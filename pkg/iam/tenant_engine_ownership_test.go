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
	"time"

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
// The creation's lease has ended.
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
	movePastTheGrace(mgr)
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

// An ID that only the engine holds, such as a tenant made through the
// engine's own tenant API, has no IAM tenant: DELETE answers not found and
// leaves the engine tenant.
func TestDeleteTenant_EngineOnlyIDNotFound(t *testing.T) {
	mgr, engine, _ := newResumableManager()
	engine.foreign("keepid")
	if err := mgr.DeleteTenant(context.Background(), "keepid"); !dberrors.IsNotFound(err) {
		t.Fatalf("DeleteTenant error = %v, want not found", err)
	}
	if !engine.live["keepid"] || engine.deletes != 0 {
		t.Fatal("the engine tenant of an ID without a record was deleted")
	}
}

// DELETE of an unfinished creation whose ID another caller took in the
// engine removes the record and leaves the foreign engine tenant.
func TestDeleteTenant_UnfinishedLeavesForeignEngineTenant(t *testing.T) {
	mgr, engine, store := interruptedBeforeEngine(t)
	if err := mgr.DeleteTenant(context.Background(), "keepid"); err != nil {
		t.Fatalf("DeleteTenant error = %v", err)
	}
	requireForeignUntouched(t, engine, store, nil)
}

// goneUserStorage is a routed user store whose tenant is retired.
type goneUserStorage struct{ UserStorage }

func (goneUserStorage) ListUsers(_ context.Context, tenantID string, _ ListOptions) ([]*User, error) {
	return nil, NewTenantNotFoundError(tenantID)
}

// A DELETE whose engine deletion failed keeps a deleting record, which
// refuses the tenant to everyone, and a second DELETE finishes it.
func TestDeleteTenant_FailedEngineDeletionKeepsDeletingRecord(t *testing.T) {
	ctx := context.Background()
	mgr, engine, store := newResumableManager()
	if _, err := mgr.CreateTenant(ctx, keepOpts()); err != nil {
		t.Fatal(err)
	}
	engine.errs["delete"] = []error{errors.New("store down")}
	var cleanup *TenantEngineCleanupError
	if err := mgr.DeleteTenant(ctx, "keepid"); !errors.As(err, &cleanup) {
		t.Fatalf("DeleteTenant error = %v, want *TenantEngineCleanupError", err)
	}
	if !engine.live["keepid"] {
		t.Fatal("the engine tenant is gone although its deletion failed")
	}
	_, err := mgr.GetTenant(ctx, "keepid")
	requireUnfinishedTenant(t, err)
	record, err := TenantRecord(ctx, mgr, "keepid")
	if err != nil || record.Provisioning == nil || record.Provisioning.State != TenantProvisioningDeleting {
		t.Fatalf("TenantRecord = %+v (%v), want the state %s", record, err, TenantProvisioningDeleting)
	}
	if p := store.tenants["keepid"].Provisioning; !p.EngineOwned || p.Attempt == "" {
		t.Fatalf("stored mark = %+v, want the engine tenant owned and the DELETE's token", p)
	}
	_, err = mgr.CreateTenant(ctx, keepOpts())
	requireUnfinishedCreation(t, err)
	if engine.creates != 1 {
		t.Fatal("a create of a deleting tenant reached the engine")
	}

	// The repeated DELETE goes on although the user store has let the
	// tenant go.
	mgr.SetUserStorage(goneUserStorage{})
	if err := mgr.DeleteTenant(ctx, "keepid"); err != nil {
		t.Fatalf("repeated DeleteTenant error = %v", err)
	}
	if engine.live["keepid"] || !engine.retired["keepid"] {
		t.Fatal("the engine tenant was not deleted")
	}
	if err := mgr.DeleteTenant(ctx, "keepid"); !dberrors.IsNotFound(err) {
		t.Fatalf("DeleteTenant of a removed tenant error = %v, want not found", err)
	}
}

// A rolling-back record whose engine tenant is already retired, under a user
// store that answers not found for the retired tenant, goes in one DELETE.
// A finished tenant's first DELETE stays fail-closed on the same answer.
func TestDeleteTenant_RollingBackRecordOfRetiredEngineTenant(t *testing.T) {
	ctx := context.Background()
	mgr, engine, store := interruptedTenant(t)
	store.tenants["keepid"].Provisioning.State = TenantProvisioningRollingBack
	if err := engine.DeleteTenant(ctx, "keepid"); err != nil {
		t.Fatal(err)
	}
	mgr.SetUserStorage(goneUserStorage{})
	if err := mgr.DeleteTenant(ctx, "keepid"); err != nil {
		t.Fatalf("DeleteTenant error = %v, want the record removed", err)
	}
	if _, ok := store.tenants["keepid"]; ok {
		t.Fatal("the rolling-back record is left")
	}

	finished := keepOpts()
	finished.ID = "other"
	mgr.SetUserStorage(nil)
	if _, err := mgr.CreateTenant(ctx, finished); err != nil {
		t.Fatal(err)
	}
	mgr.SetUserStorage(goneUserStorage{})
	if err := mgr.DeleteTenant(ctx, "other"); err == nil {
		t.Fatal("a finished tenant's DELETE passed over a failed user listing")
	}
	if _, err := mgr.GetTenant(ctx, "other"); err != nil || !engine.live["other"] {
		t.Fatalf("GetTenant error = %v, engine live %v, want the tenant untouched", err, engine.live["other"])
	}
}

// The rollback of a creation whose engine deletion failed keeps its record,
// and DELETE finishes the removal.
func TestCreateTenant_RollbackKeepsRecordWhenEngineDeletionFails(t *testing.T) {
	ctx := context.Background()
	mgr, engine, store := newResumableManager()
	engine.errs["quotas"] = []error{errors.New("engine refused")}
	engine.errs["delete"] = []error{errors.New("store down")}
	var rollback *TenantRollbackError
	if _, err := mgr.CreateTenant(ctx, keepOpts()); !errors.As(err, &rollback) {
		t.Fatalf("CreateTenant error = %v, want a failed rollback", err)
	}
	if p := store.tenants["keepid"].Provisioning; p == nil || p.State != TenantProvisioningRollingBack || !engine.live["keepid"] {
		t.Fatalf("record = %+v, engine live %v, want a rolling-back record and its engine tenant", p, engine.live["keepid"])
	}
	if err := mgr.DeleteTenant(ctx, "keepid"); err != nil {
		t.Fatalf("DeleteTenant error = %v", err)
	}
	if engine.live["keepid"] || !engine.retired["keepid"] {
		t.Fatal("the engine tenant was not deleted")
	}
	if _, ok := store.tenants["keepid"]; ok {
		t.Fatal("the record is left")
	}
}

// A self-registration discard whose engine step failed is finished by the
// same discard repeated, and its fence still holds on the deleting record.
func TestDiscardSelfRegistration_RepeatsAfterEngineFailure(t *testing.T) {
	forEachClaimStore(t, func(t *testing.T, s selfRegistrationClaimTestStorage) {
		ctx := context.Background()
		seedSelfRegTenant(t, s, true)
		mgr := NewDefaultTenantManager(s)
		engine := newTombstoneEngine()
		engine.live[selfRegClaimTenant] = true
		mgr.SetQRDBTenantProvisioner(engine)
		mgr.seedRetryWait = func(context.Context, time.Duration) error { return nil }
		engine.errs["delete"] = []error{errors.New("store down")}

		fence := claimAt(t, mgr, SelfRegistrationDiscarding, "discard-a", time.Now())
		var cleanup *TenantEngineCleanupError
		if err := mgr.DiscardSelfRegistration(ctx, selfRegClaimTenant, fence); !errors.As(err, &cleanup) {
			t.Fatalf("discard error = %v, want *TenantEngineCleanupError", err)
		}
		if _, err := s.GetTenant(ctx, selfRegClaimTenant); err != nil {
			t.Fatalf("the record is gone before its engine tenant: %v", err)
		}

		stale := fence
		stale.Holder = "discard-b"
		err := mgr.DiscardSelfRegistration(ctx, selfRegClaimTenant, stale)
		requireClaimReason(t, err, SelfRegistrationClaimLost)
		if !engine.live[selfRegClaimTenant] {
			t.Fatal("a discard without the fence deleted the engine tenant")
		}

		if err := mgr.DiscardSelfRegistration(ctx, selfRegClaimTenant, fence); err != nil {
			t.Fatalf("repeated discard error = %v", err)
		}
		if engine.live[selfRegClaimTenant] {
			t.Fatal("the engine tenant is still live")
		}
		if _, err := s.GetTenant(ctx, selfRegClaimTenant); err == nil {
			t.Fatal("the record is left")
		}
	})
}
