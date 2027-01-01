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
	"slices"
	"sync"
	"testing"
	"time"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	dberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
)

// loggedContents stands for every content of a tenant outside its record: it
// logs each removal step, and on runs a step's hook, whose error fails it.
type loggedContents struct {
	mu    sync.Mutex // the sweep removes credentials in parallel
	steps []string
	on    map[string]func() error
}

func (c *loggedContents) step(name string) error {
	c.mu.Lock()
	c.steps = append(c.steps, name)
	hook := c.on[name]
	c.mu.Unlock()
	if hook != nil {
		return hook()
	}
	return nil
}

func (c *loggedContents) ProvisionTenant(context.Context, string) error   { return nil }
func (c *loggedContents) DeprovisionTenant(context.Context, string) error { return c.step("database") }
func (c *loggedContents) ProvisionDEK(context.Context, string) error      { return nil }
func (c *loggedContents) DeprovisionDEK(context.Context, string) error    { return c.step("dek") }
func (c *loggedContents) SeedBuiltInRoles(context.Context, string) error  { return nil }
func (c *loggedContents) DeleteBuiltInRoles(context.Context, string) error {
	return c.step("roles")
}
func (c *loggedContents) SeedTenant(context.Context, string) error {
	if hook := c.on["seed"]; hook != nil {
		return hook()
	}
	return nil
}
func (c *loggedContents) PurgeTenant(context.Context, string) error { return c.step("prompts") }
func (c *loggedContents) DeleteCredentials(context.Context, string, string) (int, error) {
	return 0, c.step("credentials")
}

// A creation that the caller's end cut off before it owned an engine tenant
// takes back only its record.
func TestCreateTenant_CutOffRecordWriteKeepsForeignContents(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	mgr, _, store := newHookedManager()
	if err := store.MemoryStorage.CreateTenant(ctx, &Tenant{ID: "keepid", Name: "probe"}); err != nil {
		t.Fatal(err)
	}
	seedContents(t, store)
	if err := store.removeTenantRecord(ctx, "keepid", func(*Tenant) error { return nil }); err != nil {
		t.Fatal(err)
	}
	store.afterCreate = func() error {
		cancel()
		return ctx.Err()
	}
	if _, err := mgr.CreateTenant(ctx, keepOpts()); !errors.Is(err, context.Canceled) {
		t.Fatalf("CreateTenant error = %v, want context.Canceled", err)
	}
	ctx = context.Background()
	if _, err := mgr.TenantRecord(ctx, "keepid"); !dberrors.IsNotFound(err) {
		t.Fatalf("record lookup error = %v, want not found", err)
	}
	store.afterCreate = nil
	if err := store.CreateTenant(ctx, &Tenant{ID: "keepid", Name: "probe"}); err != nil {
		t.Fatal(err)
	}
	requireContents(t, store, true)
}

// loggedEngine logs the deletion of an engine tenant with the contents' steps.
type loggedEngine struct {
	*tombstoneEngine
	contents *loggedContents
}

func (e *loggedEngine) DeleteTenant(ctx context.Context, id string) error {
	if err := e.contents.step("engine"); err != nil {
		return err
	}
	return e.tombstoneEngine.DeleteTenant(ctx, id)
}

// logContents wires every content of mgr, and its user store, to one log.
func logContents(mgr *DefaultTenantManager, users UserStorage) *loggedContents {
	contents := &loggedContents{on: map[string]func() error{}}
	mgr.SetProvisioner(contents)
	mgr.SetDEKProvisioner(contents)
	mgr.SetRoleSeeder(contents)
	mgr.SetPromptSeeder(contents)
	mgr.webauthnCredentials = contents
	mgr.SetUserStorage(users)
	if engine, ok := mgr.qrdbProvisioner.(*tombstoneEngine); ok {
		mgr.SetQRDBTenantProvisioner(&loggedEngine{tombstoneEngine: engine, contents: contents})
	}
	return contents
}

// requireStoredState wants keepid's record in state.
func requireStoredState(t *testing.T, store TenantStorage, state string) *Tenant {
	t.Helper()
	stored, err := store.GetTenant(context.Background(), "keepid")
	if err != nil || stored.Provisioning == nil || stored.Provisioning.State != state {
		t.Fatalf("record = %+v (%v), want the state %q", stored, err, state)
	}
	return stored
}

// requireAllKept wants every seeded content and user of keepid, no removal
// step run and no record.
func requireAllKept(t *testing.T, store *scriptedMemoryStorage, contents *loggedContents) {
	t.Helper()
	ctx := context.Background()
	if len(contents.steps) != 0 {
		t.Errorf("removal steps = %q, want none", contents.steps)
	}
	users, err := store.ListUsers(ctx, "keepid", ListOptions{})
	if err != nil || len(users) != 3 {
		t.Errorf("users = %d (%v), want all 3", len(users), err)
	}
	if _, err := store.GetTenant(ctx, "keepid"); !dberrors.IsNotFound(err) {
		t.Errorf("record lookup error = %v, want not found", err)
	}
	// The memory storage reads settings only for a tenant with a record.
	if err := store.CreateTenant(ctx, &Tenant{ID: "keepid", Name: "probe"}); err != nil {
		t.Fatal(err)
	}
	requireContents(t, store, true)
}

// A DELETE of an unfinished creation whose ID the engine holds as someone
// else's tenant removes the record and nothing that tenant holds.
func TestDeleteTenant_ForeignEngineTenantKeepsItsContents(t *testing.T) {
	mgr, engine, store := interruptedBeforeEngine(t)
	contents := logContents(mgr, store)
	seedContents(t, store)
	seedTenantUsers(t, store, "keepid", 3)

	if err := mgr.DeleteTenant(context.Background(), "keepid"); err != nil {
		t.Fatalf("DeleteTenant error = %v", err)
	}
	if !engine.live["keepid"] || engine.deletes != 0 {
		t.Fatal("the foreign engine tenant was touched")
	}
	requireAllKept(t, store, contents)
}

// A create that the engine refuses removes only the record it wrote, whether
// the engine holds the ID as another tenant or refuses the create itself.
func TestCreateTenant_RefusedKeepsForeignContents(t *testing.T) {
	refused := errors.New("engine refused")
	for name, createErr := range map[string][]error{"exists": nil, "refused": {refused}} {
		t.Run(name, func(t *testing.T) {
			mgr, engine, store := interruptedBeforeEngine(t)
			contents := logContents(mgr, store)
			seedContents(t, store)
			seedTenantUsers(t, store, "keepid", 3)
			engine.errs["create"] = createErr

			if _, err := mgr.CreateTenant(context.Background(), keepOpts()); err == nil {
				t.Fatal("CreateTenant error = nil, want the refusal")
			}
			if !engine.live["keepid"] || engine.deletes != 0 {
				t.Fatal("the foreign engine tenant was touched")
			}
			requireAllKept(t, store, contents)
		})
	}
}

// When the engine cannot say whose tenant it holds, the DELETE changes nothing.
func TestDeleteTenant_OwnershipProbeFailureChangesNothing(t *testing.T) {
	mgr, engine, store := interruptedBeforeEngine(t)
	contents := logContents(mgr, store)
	seedTenantUsers(t, store, "keepid", 3)
	down := errors.New("engine down")
	engine.errs["probe"] = []error{down}

	if err := mgr.DeleteTenant(context.Background(), "keepid"); !errors.Is(err, down) {
		t.Fatalf("DeleteTenant error = %v, want the probe's", err)
	}
	requireStoredState(t, store, "")
	if len(contents.steps) != 0 {
		t.Fatalf("removal steps = %q, want none", contents.steps)
	}
}

// Without an engine that can say whose tenant the ID names, a DELETE of an
// unfinished creation fails and changes nothing.
func TestDeleteTenant_NoProberChangesNothing(t *testing.T) {
	for name, provisioner := range map[string]func(*tombstoneEngine) QRDBTenantProvisioner{
		"no_engine": func(*tombstoneEngine) QRDBTenantProvisioner { return nil },
		"no_prober": func(e *tombstoneEngine) QRDBTenantProvisioner { return struct{ QRDBTenantProvisioner }{e} },
	} {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			mgr, engine, store := interruptedBeforeEngine(t)
			contents := logContents(mgr, store)
			mgr.qrdbProvisioner = provisioner(engine)
			seedContents(t, store)
			seedTenantUsers(t, store, "keepid", 3)

			if err := mgr.DeleteTenant(ctx, "keepid"); !errors.Is(err, errEngineOwnerUnknown) {
				t.Fatalf("DeleteTenant error = %v, want errEngineOwnerUnknown", err)
			}
			if got := requireStoredState(t, store, ""); got.Provisioning.EngineOwned {
				t.Fatal("the record claims an engine tenant that nothing proved")
			}
			requireContents(t, store, true)
			users, err := store.ListUsers(ctx, "keepid", ListOptions{})
			if err != nil || len(users) != 3 || len(contents.steps) != 0 || engine.deletes != 0 {
				t.Fatalf("users = %d (%v), steps = %q, want nothing removed", len(users), err, contents.steps)
			}
		})
	}
}

// The tenant's own store refuses every access once the engine tenant is
// retired, so a DELETE and a rollback empty it before that.
func TestTenantRemoval_StoreRefusesAfterRetirement(t *testing.T) {
	ctx := context.Background()
	seedFails := errors.New("seed refused")
	for name, rollback := range map[string]bool{"delete": false, "rollback": true} {
		t.Run(name, func(t *testing.T) {
			kv := newRoutingTestKV()
			own := kv.barrierTenant("keepid")
			store := NewBackendStorage(kv)
			mgr := NewDefaultTenantManager(store)
			contents := &loggedContents{on: map[string]func() error{}}
			contents.on["engine"] = func() error { kv.sealTenant("keepid"); return nil }
			mgr.SetPromptSeeder(contents)
			mgr.SetQRDBTenantProvisioner(&loggedEngine{tombstoneEngine: newTombstoneEngine(), contents: contents})
			if rollback {
				contents.on["seed"] = func() error { seedContents(t, store); return seedFails }
			}
			_, err := mgr.CreateTenant(ctx, keepOpts())
			if rollback {
				var failed *TenantRollbackError
				if !errors.Is(err, seedFails) || errors.As(err, &failed) {
					t.Fatalf("CreateTenant error = %v, want the seed's with a complete rollback", err)
				}
			} else {
				if err != nil {
					t.Fatal(err)
				}
				seedContents(t, store)
				if err := mgr.DeleteTenant(ctx, "keepid"); err != nil {
					t.Fatalf("DeleteTenant error = %v", err)
				}
			}
			// The policies apply until the engine tenant takes them with it.
			if n := own.keyCount(); n != 1 {
				t.Fatalf("keys left in the tenant's store = %d, want the policy alone", n)
			}
			if _, err := mgr.TenantRecord(ctx, "keepid"); !dberrors.IsNotFound(err) {
				t.Fatalf("record lookup error = %v, want not found", err)
			}
		})
	}
}

// Taking back a creation that owned no engine tenant leaves no quota behind,
// and leaves one that the ID already had.
func TestCreateTenant_RecordOnlyRollbackQuota(t *testing.T) {
	for name, foreign := range map[string]*TenantQuota{"none": nil, "foreign": {MaxApps: 7}} {
		t.Run(name, func(t *testing.T) {
			mgr, engine, store := newResumableManager()
			engine.errs["create"] = []error{errors.New("engine refused")}
			if foreign != nil {
				store.tenantQuotas["keepid"] = foreign
			}
			if _, err := mgr.CreateTenant(context.Background(), keepOpts()); err == nil {
				t.Fatal("CreateTenant error = nil, want the refusal")
			}
			if got := store.tenantQuotas["keepid"]; got != foreign {
				t.Fatalf("quota = %+v, want %+v", got, foreign)
			}
		})
	}
}

// finishedTenant is a finished keepid with three users and logged contents.
func finishedTenant(t *testing.T) (*DefaultTenantManager, *tombstoneEngine, *scriptedMemoryStorage, *loggedContents) {
	t.Helper()
	mgr, engine, store := newResumableManager()
	contents := logContents(mgr, store)
	if _, err := mgr.CreateTenant(context.Background(), keepOpts()); err != nil {
		t.Fatal(err)
	}
	seedTenantUsers(t, store, "keepid", 3)
	return mgr, engine, store, contents
}

// A DELETE that stops in the user sweep leaves the tenant deleting, and a
// repeated one finishes it.
func TestDeleteTenant_StoppedSweepStaysDeleting(t *testing.T) {
	ctx := context.Background()
	mgr, engine, store, contents := finishedTenant(t)
	down := errors.New("credential store down")
	contents.on["credentials"] = func() error { return down }

	if err := mgr.DeleteTenant(ctx, "keepid"); !errors.Is(err, down) {
		t.Fatalf("DeleteTenant error = %v, want the sweep's", err)
	}
	stored := requireStoredState(t, store, TenantProvisioningDeleting)
	if !stored.Provisioning.EngineOwned || stored.Provisioning.Attempt == "" {
		t.Fatalf("mark = %+v, want the engine tenant owned and a token", stored.Provisioning)
	}
	_, err := mgr.GetTenant(ctx, "keepid")
	requireUnfinishedTenant(t, err)

	contents.on = nil
	if err := mgr.DeleteTenant(ctx, "keepid"); err != nil {
		t.Fatalf("repeated DeleteTenant error = %v", err)
	}
	requireNothingLeft(t, store, engine)
}

// A precondition that fails leaves a finished tenant as it was.
func TestDeleteTenant_FailedPreconditionLeavesNoMark(t *testing.T) {
	ctx := context.Background()
	residue := errors.New("residue")
	for name, run := range map[string]func(*DefaultTenantManager) error{
		"user_listing": func(m *DefaultTenantManager) error {
			m.SetUserStorage(goneUserStorage{})
			return m.DeleteTenant(ctx, "keepid")
		},
		"before_destroy": func(m *DefaultTenantManager) error {
			return m.deprovisionTenantWith(ctx, "keepid", deprovisionOptions{
				sweepUsers: true, beforeDestroy: func() error { return residue },
			})
		},
	} {
		t.Run(name, func(t *testing.T) {
			mgr, _, store, contents := finishedTenant(t)
			if err := run(mgr); err == nil {
				t.Fatal("the removal passed over a failed precondition")
			}
			if _, err := mgr.GetTenant(ctx, "keepid"); err != nil {
				t.Fatalf("GetTenant error = %v, want the tenant unmarked", err)
			}
			users, err := store.ListUsers(ctx, "keepid", ListOptions{})
			if err != nil || len(users) != 3 || len(contents.steps) != 0 {
				t.Fatalf("users = %d (%v), steps = %q, want nothing removed", len(users), err, contents.steps)
			}
		})
	}
}

// The DELETE of an interrupted creation removes the contents in order, the
// built-in roles before the engine tenant.
func TestDeleteTenant_InterruptedCreationOrder(t *testing.T) {
	mgr, engine, store := interruptedTenant(t)
	contents := logContents(mgr, store)
	seedContents(t, store)
	contents.on["engine"] = func() error {
		requireStoredState(t, store, TenantProvisioningDeleting)
		requireContents(t, store, true)
		return nil
	}
	if err := mgr.DeleteTenant(context.Background(), "keepid"); err != nil {
		t.Fatal(err)
	}
	if want := []string{"prompts", "roles", "dek", "database", "engine"}; !slices.Equal(contents.steps, want) {
		t.Fatalf("steps = %q, want %q", contents.steps, want)
	}
	requireNothingLeft(t, store, engine)
	if err := store.CreateTenant(context.Background(), &Tenant{ID: "keepid", Name: "probe"}); err != nil {
		t.Fatal(err)
	}
	requireContents(t, store, false)
}

// requireTakenOver wants the conflict of a DELETE that lost its mark.
func requireTakenOver(t *testing.T, err error) {
	t.Helper()
	requireCode(t, err, dberrors.ErrConflict)
	var taken *tenantDeletionTakenOverError
	if !errors.As(err, &taken) || taken.tenantID != "keepid" {
		t.Fatalf("error = %v, want *tenantDeletionTakenOverError for keepid", err)
	}
}

// Of two DELETEs the slower one removes neither the record nor the contents
// of a tenant that a later creation made under the same ID. Without an engine
// the ID can be used again.
func TestDeleteTenant_SlowerDeleteSparesALaterCreation(t *testing.T) {
	ctx := context.Background()
	store := &scriptedMemoryStorage{MemoryStorage: NewMemoryStorage()}
	mgr := NewDefaultTenantManager(store)
	contents := logContents(mgr, store)
	if _, err := mgr.CreateTenant(ctx, CreateTenantOptions{ID: "keepid", Name: "first"}); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	mgr.now = func() time.Time { return now }
	contents.on["prompts"] = func() error {
		contents.on = nil
		now = now.Add(tenantCreationLease + time.Second)
		if err := mgr.DeleteTenant(ctx, "keepid"); err != nil {
			t.Errorf("faster DeleteTenant error = %v", err)
		}
		if _, err := mgr.CreateTenant(ctx, CreateTenantOptions{ID: "keepid", Name: "second"}); err != nil {
			t.Errorf("later CreateTenant error = %v", err)
		}
		seedContents(t, store)
		contents.steps = nil
		return nil
	}
	requireTakenOver(t, mgr.DeleteTenant(ctx, "keepid"))
	got, err := mgr.GetTenant(ctx, "keepid")
	if err != nil || got.Name != "second" {
		t.Fatalf("GetTenant = %+v (%v), want the later creation's tenant", got, err)
	}
	requireContents(t, store, true)
	if len(contents.steps) != 0 {
		t.Fatalf("steps after the later creation = %q, want none", contents.steps)
	}
}

// A DELETE whose mark another DELETE took stops with a conflict, and one whose
// record another DELETE removed is done.
func TestDeleteTenant_TwoDeletes(t *testing.T) {
	ctx := context.Background()
	t.Run("taken_over", func(t *testing.T) {
		mgr, engine, store, contents := finishedTenant(t)
		down := errors.New("dek store down")
		now := time.Now()
		mgr.now = func() time.Time { return now }
		contents.on["prompts"] = func() error {
			// While the first DELETE holds the record, another is refused.
			requireTakenOver(t, mgr.DeleteTenant(ctx, "keepid"))
			now = now.Add(tenantCreationLease + time.Second)
			contents.on = map[string]func() error{"dek": func() error { return down }}
			if err := mgr.DeleteTenant(ctx, "keepid"); !errors.Is(err, down) {
				t.Errorf("second DeleteTenant error = %v, want the DEK step's", err)
			}
			return nil
		}
		requireTakenOver(t, mgr.DeleteTenant(ctx, "keepid"))
		requireStoredState(t, store, TenantProvisioningDeleting)
		contents.on = nil
		if err := mgr.DeleteTenant(ctx, "keepid"); err != nil {
			t.Fatalf("repeated DeleteTenant error = %v", err)
		}
		requireNothingLeft(t, store, engine)
	})
	t.Run("finished_by_the_other", func(t *testing.T) {
		mgr, engine, store, contents := finishedTenant(t)
		now := time.Now()
		mgr.now = func() time.Time { return now }
		contents.on["prompts"] = func() error {
			contents.on = nil
			now = now.Add(tenantCreationLease + time.Second)
			return mgr.DeleteTenant(ctx, "keepid")
		}
		if err := mgr.DeleteTenant(ctx, "keepid"); err != nil {
			t.Fatalf("DeleteTenant error = %v, want nil: the tenant is gone", err)
		}
		requireNothingLeft(t, store, engine)
	})
}

// hookedStorage runs a hook before and after each record swap and after each
// conditional removal. An after hook's error replaces the answer of a write
// that landed.
type hookedStorage struct {
	*MemoryStorage
	beforeSwap                          func(ctx context.Context) error
	afterCreate, afterSwap, afterRemove func() error
}

func (s *hookedStorage) swapSelfRegistration(ctx context.Context, id string, check func(*Tenant) error, next func(Tenant) Tenant) (*Tenant, error) {
	if s.beforeSwap != nil {
		if err := s.beforeSwap(ctx); err != nil {
			return nil, err
		}
	}
	stored, err := s.MemoryStorage.swapSelfRegistration(ctx, id, check, next)
	if err == nil && s.afterSwap != nil {
		if err := s.afterSwap(); err != nil {
			return nil, err
		}
	}
	return stored, err
}

func (s *hookedStorage) removeTenantRecord(ctx context.Context, id string, check func(*Tenant) error) error {
	err := s.MemoryStorage.removeTenantRecord(ctx, id, check)
	if err == nil && s.afterRemove != nil {
		return s.afterRemove()
	}
	return err
}

func (s *hookedStorage) CreateTenant(ctx context.Context, t *Tenant) error {
	err := s.MemoryStorage.CreateTenant(ctx, t)
	if err == nil && s.afterCreate != nil {
		return s.afterCreate()
	}
	return err
}

// loseOnce loses the answer of the first landed write to a leader change.
func loseOnce() func() error {
	lost := false
	return func() error {
		if lost {
			return nil
		}
		lost = true
		return seedLeaderLoss(&qrdbsdk.NotLeaderError{ShardID: 1})
	}
}

// newHookedManager is a manager with an engine over a hooked store.
func newHookedManager() (*DefaultTenantManager, *tombstoneEngine, *hookedStorage) {
	store := &hookedStorage{MemoryStorage: NewMemoryStorage()}
	engine := newTombstoneEngine()
	mgr := NewDefaultTenantManager(store)
	mgr.SetQRDBTenantProvisioner(engine)
	mgr.seedRetryWait = func(context.Context, time.Duration) error { return nil }
	return mgr, engine, store
}

// A DELETE recognizes its own mark and its own removal when a leader change
// hid their answers. It is still a finished tenant's first DELETE, so a step
// that finds nothing to remove fails it.
func TestDeleteTenant_LostAnswers(t *testing.T) {
	ctx := context.Background()
	mgr, _, store := newHookedManager()
	if _, err := mgr.CreateTenant(ctx, keepOpts()); err != nil {
		t.Fatal(err)
	}
	contents := logContents(mgr, store)
	contents.on["dek"] = func() error { return NewTenantNotFoundError("keepid") }
	store.afterSwap, store.afterRemove = loseOnce(), loseOnce()
	if err := mgr.DeleteTenant(ctx, "keepid"); err == nil {
		t.Fatal("DeleteTenant error = nil, want the DEK step's: the first DELETE is fail-closed")
	}
	if slices.Contains(contents.steps, "roles") {
		t.Fatalf("steps = %q: the DELETE took its own mark for an earlier one", contents.steps)
	}
	if err := mgr.DeleteTenant(ctx, "keepid"); err != nil {
		t.Fatalf("repeated DeleteTenant error = %v", err)
	}
	if _, err := mgr.TenantRecord(ctx, "keepid"); !dberrors.IsNotFound(err) {
		t.Fatalf("record lookup error = %v, want not found", err)
	}
}

// A record that became another creation's between the read and the mark is not
// marked: nothing was proven about it.
func TestDeleteTenant_RecordReplacedBeforeTheMark(t *testing.T) {
	ctx := context.Background()
	mgr, _, store, contents := finishedTenant(t)
	err := mgr.deprovisionTenantWith(ctx, "keepid", deprovisionOptions{beforeDestroy: func() error {
		if err := store.MemoryStorage.DeleteTenant(ctx, "keepid"); err != nil {
			return err
		}
		return store.MemoryStorage.CreateTenant(ctx, &Tenant{ID: "keepid", Name: "second"})
	}})
	requireTakenOver(t, err)
	if got, err := mgr.GetTenant(ctx, "keepid"); err != nil || got.Name != "second" || len(contents.steps) != 0 {
		t.Fatalf("GetTenant = %+v (%v), steps %q, want the other tenant untouched", got, err, contents.steps)
	}
}
