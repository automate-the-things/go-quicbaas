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
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	qrdbservice "github.com/jeremyhahn/go-qrdb/pkg/service"
	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	dberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
)

// tombstoneEngine is an engine whose deleted tenant IDs are retired for good,
// as qrdb's are. Each errs entry fails one call of the named operation; each
// lost entry fails one create after the tenant was made, as an answer lost to
// an election does. beforeCreate, when set, runs at the start of every create.
type tombstoneEngine struct {
	live, retired map[string]bool
	names         map[string]string
	errs, lost    map[string][]error
	beforeCreate  func(id string)
	createNames   []string
	creates       int
	deletes       int
}

func newTombstoneEngine() *tombstoneEngine {
	return &tombstoneEngine{
		live: map[string]bool{}, retired: map[string]bool{}, names: map[string]string{},
		errs: map[string][]error{}, lost: map[string][]error{},
	}
}

func (e *tombstoneEngine) next(op string) error {
	if len(e.errs[op]) == 0 {
		return nil
	}
	err := e.errs[op][0]
	e.errs[op] = e.errs[op][1:]
	return err
}

func (e *tombstoneEngine) EngineTenant(_ context.Context, id string) (string, bool, error) {
	if err := e.next("probe"); err != nil {
		return "", false, err
	}
	if !e.live[id] {
		return "", false, nil
	}
	return e.names[id], true, nil
}

func (e *tombstoneEngine) RenameEngineTenant(_ context.Context, id, name string) error {
	if err := e.next("rename"); err != nil {
		return err
	}
	if !e.live[id] {
		return qrdbsdk.ErrTenantMissing
	}
	e.names[id] = name
	return nil
}

func (e *tombstoneEngine) CreateTenant(_ context.Context, id, name, _ string) error {
	e.creates++
	e.createNames = append(e.createNames, name)
	if e.beforeCreate != nil {
		e.beforeCreate(id)
	}
	if err := e.next("create"); err != nil {
		return err
	}
	if e.retired[id] {
		return &qrdbsdk.TenantDeletedError{}
	}
	if e.live[id] {
		return qrdbsdk.ErrTenantExists
	}
	e.live[id] = true
	e.names[id] = name
	if len(e.lost["create"]) > 0 {
		err := e.lost["create"][0]
		e.lost["create"] = e.lost["create"][1:]
		return err
	}
	return nil
}

// foreign makes id an engine tenant that no creation of the manager made.
func (e *tombstoneEngine) foreign(id string) {
	e.live[id] = true
	e.names[id] = "someone else's"
}

func (e *tombstoneEngine) DeleteTenant(_ context.Context, id string) error {
	e.deletes++
	if err := e.next("delete"); err != nil {
		return err
	}
	if !e.live[id] {
		return qrdbsdk.ErrTenantMissing
	}
	delete(e.live, id)
	e.retired[id] = true
	return nil
}

func (e *tombstoneEngine) UpdateQuotas(context.Context, string, qrdbsdk.Quotas) error {
	return e.next("quotas")
}

func (e *tombstoneEngine) UpdateEntitlements(context.Context, string, qrdbsdk.Entitlements) error {
	return e.next("entitlements")
}

// electionErrs is a leader election that outlasts one retried step.
func electionErrs() []error {
	errs := make([]error, tenantSeedAttempts)
	for i := range errs {
		errs[i] = seedLeaderLoss(&qrdbservice.NotLeaderError{ShardID: 1})
	}
	return errs
}

// scriptedMemoryStorage is MemoryStorage whose record writes and swaps fail
// with the queued errors first.
type scriptedMemoryStorage struct {
	*MemoryStorage
	createErrs, swapErrs []error
}

func (s *scriptedMemoryStorage) CreateTenant(ctx context.Context, t *Tenant) error {
	if len(s.createErrs) > 0 {
		err := s.createErrs[0]
		s.createErrs = s.createErrs[1:]
		return err
	}
	return s.MemoryStorage.CreateTenant(ctx, t)
}

func (s *scriptedMemoryStorage) swapSelfRegistration(ctx context.Context, id string, check func(*Tenant) error, next func(Tenant) Tenant) (*Tenant, error) {
	if len(s.swapErrs) > 0 {
		err := s.swapErrs[0]
		s.swapErrs = s.swapErrs[1:]
		return nil, err
	}
	return s.MemoryStorage.swapSelfRegistration(ctx, id, check, next)
}

func newResumableManager() (*DefaultTenantManager, *tombstoneEngine, *scriptedMemoryStorage) {
	engine := newTombstoneEngine()
	store := &scriptedMemoryStorage{MemoryStorage: NewMemoryStorage()}
	mgr := NewDefaultTenantManager(store)
	mgr.SetQRDBTenantProvisioner(engine)
	mgr.seedRetryWait = func(context.Context, time.Duration) error { return nil }
	return mgr, engine, store
}

func keepOpts() CreateTenantOptions {
	return CreateTenantOptions{
		ID: "keepid", Name: "Keep ID",
		EngineQuotas:       &qrdbsdk.Quotas{MaxDatabases: 4},
		EngineEntitlements: &qrdbsdk.Entitlements{},
	}
}

// TestCreateTenant_ElectionOutlastsSeedRetries_KeepsID holds an election past
// the retries at each step in turn: the creation fails replayable, deletes no
// engine tenant, and the same request then creates the tenant.
func TestCreateTenant_ElectionOutlastsSeedRetries_KeepsID(t *testing.T) {
	cases := map[string]func(*DefaultTenantManager, *tombstoneEngine, *scriptedMemoryStorage){
		"probe": func(_ *DefaultTenantManager, e *tombstoneEngine, _ *scriptedMemoryStorage) {
			e.errs["probe"] = electionErrs()
		},
		"record": func(_ *DefaultTenantManager, _ *tombstoneEngine, s *scriptedMemoryStorage) {
			s.createErrs = electionErrs()
		},
		"engine": func(_ *DefaultTenantManager, e *tombstoneEngine, _ *scriptedMemoryStorage) {
			e.errs["create"] = electionErrs()
		},
		"quotas": func(_ *DefaultTenantManager, e *tombstoneEngine, _ *scriptedMemoryStorage) {
			e.errs["quotas"] = electionErrs()[:1]
		},
		"entitlements": func(_ *DefaultTenantManager, e *tombstoneEngine, _ *scriptedMemoryStorage) {
			e.errs["entitlements"] = electionErrs()[:1]
		},
		"roles": func(m *DefaultTenantManager, _ *tombstoneEngine, _ *scriptedMemoryStorage) {
			m.SetRoleSeeder(&scriptedSeeder{errs: electionErrs()})
		},
		"prompts": func(m *DefaultTenantManager, _ *tombstoneEngine, _ *scriptedMemoryStorage) {
			m.SetPromptSeeder(&scriptedSeeder{errs: electionErrs()})
		},
		"finish": func(_ *DefaultTenantManager, _ *tombstoneEngine, s *scriptedMemoryStorage) {
			s.swapErrs = electionErrs()
		},
	}
	for name, arrange := range cases {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			mgr, engine, store := newResumableManager()
			arrange(mgr, engine, store)

			_, err := mgr.CreateTenant(ctx, keepOpts())
			if !IsLeaderLoss(err) || IsReplayUnsafe(err) {
				t.Fatalf("CreateTenant error = %v, want a replayable leader loss", err)
			}
			if engine.deletes != 0 {
				t.Fatal("the engine tenant was deleted, which retires the ID")
			}
			if name == "engine" {
				// The engine create may still commit, so the retry waits.
				_, err := mgr.CreateTenant(ctx, keepOpts())
				requireUnfinishedCreation(t, err)
				movePastTheGrace(mgr)
			}
			tenant, err := mgr.CreateTenant(ctx, keepOpts())
			if err != nil {
				t.Fatalf("retry with the same ID error = %v, want the tenant", err)
			}
			stored, err := mgr.GetTenant(ctx, "keepid")
			if err != nil || stored.Provisioning != nil || tenant.Provisioning != nil {
				t.Fatalf("tenant = %+v, stored = %+v (%v), want a finished tenant", tenant, stored, err)
			}
			_, err = mgr.CreateTenant(ctx, keepOpts())
			requireCode(t, err, dberrors.ErrAlreadyExists)
		})
	}
}

// A leader loss at the engine probe is retried like one at any other step.
func TestCreateTenant_ProbeLeaderLossIsRetried(t *testing.T) {
	mgr, engine, _ := newResumableManager()
	engine.errs["probe"] = electionErrs()[:1]
	if _, err := mgr.CreateTenant(context.Background(), keepOpts()); err != nil {
		t.Fatalf("CreateTenant error = %v, want the probe retried", err)
	}
	if len(engine.errs["probe"]) != 0 {
		t.Fatal("the engine was not probed")
	}
}

// A caller that gave up during the election can still retry: the leader
// loss keeps the record under the ended context. A plain cancellation rolls
// back (TestCreateTenant_CallerCancelRollsBack).
func TestCreateTenant_CanceledDuringElection_KeepsID(t *testing.T) {
	mgr, engine, store := newResumableManager()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	calls := 0
	mgr.SetRoleSeeder(funcSeeder{roles: func(context.Context) error {
		calls++
		if calls > tenantSeedAttempts {
			return nil
		}
		cancel()
		return seedLeaderLoss(&qrdbservice.NotLeaderError{ShardID: 1})
	}})
	if _, err := mgr.CreateTenant(ctx, keepOpts()); !IsLeaderLoss(err) {
		t.Fatalf("CreateTenant error = %v, want the leader loss", err)
	}
	stored, err := store.GetTenant(context.Background(), "keepid")
	if err != nil || stored.Provisioning == nil || !engine.live["keepid"] {
		t.Fatalf("stored = %+v (%v), want the record and the engine tenant kept", stored, err)
	}
	if _, err := mgr.CreateTenant(context.Background(), keepOpts()); err != nil {
		t.Fatalf("retry error = %v, want the tenant", err)
	}
}

// TestCreateTenant_RollbackRetriesInBothPaths pins that every rollback
// deletes the engine tenant with the leader retry, in both creation paths.
func TestCreateTenant_RollbackRetriesInBothPaths(t *testing.T) {
	refused := errors.New("refused")
	cases := map[string]func(*DefaultTenantManager, *tombstoneEngine){
		"quotas":       func(_ *DefaultTenantManager, e *tombstoneEngine) { e.errs["quotas"] = []error{refused} },
		"entitlements": func(_ *DefaultTenantManager, e *tombstoneEngine) { e.errs["entitlements"] = []error{refused} },
		"database":     func(m *DefaultTenantManager, _ *tombstoneEngine) { m.SetProvisioner(faultyDBProvisioner{err: refused}) },
		"key": func(m *DefaultTenantManager, _ *tombstoneEngine) {
			m.SetDEKProvisioner(faultyDEKProvisioner{err: refused})
		},
		"roles": func(m *DefaultTenantManager, _ *tombstoneEngine) {
			m.SetRoleSeeder(&scriptedSeeder{errs: []error{refused}})
		},
	}
	for name, arrange := range cases {
		for _, resumable := range []bool{true, false} {
			t.Run(name+map[bool]string{true: "/resumable", false: "/one_pass"}[resumable], func(t *testing.T) {
				mgr, engine, _ := newResumableManager()
				if !resumable {
					// Without the prober the creation cannot be resumed.
					mgr.SetQRDBTenantProvisioner(struct{ QRDBTenantProvisioner }{engine})
				}
				arrange(mgr, engine)
				engine.errs["delete"] = electionErrs()[:2]

				_, err := mgr.CreateTenant(context.Background(), keepOpts())
				var rollback *TenantRollbackError
				if !errors.Is(err, refused) || errors.As(err, &rollback) {
					t.Fatalf("CreateTenant error = %v, want the refusal with a clean rollback", err)
				}
				if engine.deletes != 3 || engine.live["keepid"] {
					t.Fatalf("engine deletes = %d, live = %v, want 3 and gone", engine.deletes, engine.live["keepid"])
				}
				if _, err := mgr.GetTenant(context.Background(), "keepid"); !dberrors.IsNotFound(err) {
					t.Fatalf("GetTenant error = %v, want not found", err)
				}
			})
		}
	}
}

// recordingContents provisions a tenant's database, key and roles, and
// records which of them exist. An errs entry fails every call that makes the
// named content.
type recordingContents struct {
	made map[string]bool
	errs map[string]error
}

func (c *recordingContents) make(name string) error {
	if err := c.errs[name]; err != nil {
		return err
	}
	c.made[name] = true
	return nil
}

func (c *recordingContents) undo(name string) error {
	delete(c.made, name)
	return nil
}

func (c *recordingContents) ProvisionTenant(context.Context, string) error { return c.make("database") }
func (c *recordingContents) DeprovisionTenant(context.Context, string) error {
	return c.undo("database")
}
func (c *recordingContents) ProvisionDEK(context.Context, string) error       { return c.make("key") }
func (c *recordingContents) DeprovisionDEK(context.Context, string) error     { return c.undo("key") }
func (c *recordingContents) SeedBuiltInRoles(context.Context, string) error   { return c.make("roles") }
func (c *recordingContents) DeleteBuiltInRoles(context.Context, string) error { return c.undo("roles") }

// TestCreateTenant_ResumedRollbackUndoesEarlierCall interrupts a creation
// after it made every content, and fails the retry for good at each step: the
// rollback removes what the first call made too.
func TestCreateTenant_ResumedRollbackUndoesEarlierCall(t *testing.T) {
	refused := errors.New("refused")
	for _, step := range []string{"quotas", "database", "key", "roles"} {
		t.Run(step, func(t *testing.T) {
			ctx := context.Background()
			mgr, engine, _ := newResumableManager()
			contents := &recordingContents{made: map[string]bool{}, errs: map[string]error{}}
			mgr.SetProvisioner(contents)
			mgr.SetDEKProvisioner(contents)
			mgr.SetRoleSeeder(contents)
			mgr.SetPromptSeeder(&scriptedSeeder{errs: electionErrs()})

			if _, err := mgr.CreateTenant(ctx, keepOpts()); !IsLeaderLoss(err) {
				t.Fatalf("CreateTenant error = %v, want the leader loss", err)
			}
			if len(contents.made) != 3 {
				t.Fatalf("contents = %v, want the interrupted creation to keep all three", contents.made)
			}

			if step == "quotas" {
				engine.errs["quotas"] = []error{refused}
			} else {
				contents.errs[step] = refused
			}
			_, err := mgr.CreateTenant(ctx, keepOpts())
			var rollback *TenantRollbackError
			if !errors.Is(err, refused) || errors.As(err, &rollback) {
				t.Fatalf("retry error = %v, want the refusal with a clean rollback", err)
			}
			if len(contents.made) != 0 || engine.live["keepid"] {
				t.Fatalf("contents = %v, engine live = %v, want nothing left", contents.made, engine.live["keepid"])
			}
		})
	}
}

// Roles a failed seed could not remove make the rollback of a resumable
// creation a failed one.
func TestCreateTenant_ResumableRoleCleanupFailureIsReported(t *testing.T) {
	refused, kept := errors.New("refused"), errors.New("role delete refused")
	mgr, _, _ := newResumableManager()
	mgr.SetRoleSeeder(&scriptedSeeder{errs: []error{&RoleSeedCleanupError{TenantID: "keepid", Seed: refused, Cleanup: kept}}})

	_, err := mgr.CreateTenant(context.Background(), keepOpts())
	var rollback *TenantRollbackError
	if !errors.Is(err, refused) || !errors.As(err, &rollback) || !errors.Is(rollback, kept) {
		t.Fatalf("CreateTenant error = %v, want the refusal with a failed rollback naming the role delete", err)
	}
}

// An ID a real delete retired is refused, and the refusal leaves no record.
func TestCreateTenant_DeletedIDStillRefused(t *testing.T) {
	ctx := context.Background()
	mgr, _, _ := newResumableManager()
	if _, err := mgr.CreateTenant(ctx, keepOpts()); err != nil {
		t.Fatal(err)
	}
	if err := mgr.DeleteTenant(ctx, "keepid"); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		_, err := mgr.CreateTenant(ctx, keepOpts())
		var retired *qrdbsdk.TenantDeletedError
		if !errors.As(err, &retired) {
			t.Fatalf("CreateTenant error = %v, want the retired ID refused", err)
		}
		if _, err := mgr.GetTenant(ctx, "keepid"); !dberrors.IsNotFound(err) {
			t.Fatalf("GetTenant error = %v, want not found", err)
		}
	}
}

// An engine tenant that is live without a record may hold a former tenant's
// data, so a create never adopts it.
func TestCreateTenant_EngineResidueRefused(t *testing.T) {
	mgr, engine, _ := newResumableManager()
	engine.live["keepid"] = true
	_, err := mgr.CreateTenant(context.Background(), keepOpts())
	requireCode(t, err, dberrors.ErrAlreadyExists)
	if _, err := mgr.GetTenant(context.Background(), "keepid"); !dberrors.IsNotFound(err) {
		t.Fatalf("GetTenant error = %v, want not found", err)
	}

	engine.errs["probe"] = []error{errors.New("store down")}
	delete(engine.live, "keepid")
	if _, err := mgr.CreateTenant(context.Background(), keepOpts()); err == nil {
		t.Fatal("a failed probe must refuse the create")
	}
}

// interruptedTenant leaves "keepid" with an unfinished creation.
func interruptedTenant(t *testing.T) (*DefaultTenantManager, *tombstoneEngine, *scriptedMemoryStorage) {
	t.Helper()
	mgr, engine, store := newResumableManager()
	engine.errs["quotas"] = electionErrs()[:1]
	if _, err := mgr.CreateTenant(context.Background(), keepOpts()); !IsLeaderLoss(err) {
		t.Fatalf("CreateTenant error = %v, want a leader loss", err)
	}
	return mgr, engine, store
}

// requireUnfinishedCreation wants a conflict that names the unfinished
// creation and does not claim that the tenant already exists.
func requireUnfinishedCreation(t *testing.T, err error) {
	t.Helper()
	requireCode(t, err, dberrors.ErrConflict)
	if !strings.Contains(err.Error(), "unfinished creation") || strings.Contains(err.Error(), "already exists") {
		t.Fatalf("error = %v, want it to name an unfinished creation", err)
	}
}

func TestCreateTenant_ResumeRefusals(t *testing.T) {
	ctx := context.Background()
	t.Run("other_options", func(t *testing.T) {
		mgr, _, _ := interruptedTenant(t)
		opts := keepOpts()
		opts.IsolationType = qrdbsdk.TenantIsolationBarrier
		_, err := mgr.CreateTenant(ctx, opts)
		requireCode(t, err, dberrors.ErrConflict)
	})
	t.Run("rolling_back", func(t *testing.T) {
		mgr, _, store := interruptedTenant(t)
		store.tenants["keepid"].Provisioning.State = TenantProvisioningRollingBack
		_, err := mgr.CreateTenant(ctx, keepOpts())
		requireCode(t, err, dberrors.ErrConflict)
	})
	t.Run("still_running", func(t *testing.T) {
		mgr, _, store := interruptedTenant(t)
		store.tenants["keepid"].Provisioning.LeaseUntil = time.Now().Add(time.Minute)
		_, err := mgr.CreateTenant(ctx, keepOpts())
		requireUnfinishedCreation(t, err)
	})
	// A creation that owns its engine tenant asks the engine to rename it; one
	// interrupted before its engine create asks for the create again. A
	// definitive refusal rolls either back: the engine tenant the creation owns
	// is deleted, and an ID without one stays free.
	for step, interrupt := range map[string]func(*testing.T) (*DefaultTenantManager, *tombstoneEngine, *scriptedMemoryStorage){
		"rename": interruptedTenant,
		"create": engineInterrupted,
	} {
		t.Run("engine_refusal_rolls_back/"+step, func(t *testing.T) {
			mgr, engine, store := interrupt(t)
			owned := engine.live["keepid"]
			engine.errs[step] = []error{errors.New("engine refused")}
			if _, err := mgr.CreateTenant(ctx, keepOpts()); err == nil {
				t.Fatal("CreateTenant error = nil, want the refusal")
			}
			if _, err := store.GetTenant(ctx, "keepid"); !dberrors.IsNotFound(err) {
				t.Fatalf("record lookup error = %v, want the record gone", err)
			}
			if engine.live["keepid"] || (owned && engine.deletes != 1) || (!owned && engine.deletes != 0) {
				t.Fatalf("engine live = %v, deletes = %d; want the owned engine tenant deleted only", engine.live["keepid"], engine.deletes)
			}
			_, err := mgr.CreateTenant(ctx, keepOpts())
			if owned && err == nil {
				t.Fatal("retry error = nil, want the retired ID refused")
			}
			if !owned && err != nil {
				t.Fatalf("retry error = %v, want the tenant", err)
			}
		})
	}
}

// overtakingSeeder has another node take the creation over while this one
// seeds, then returns err.
type overtakingSeeder struct {
	scriptedSeeder
	store *scriptedMemoryStorage
	err   error
}

func (s *overtakingSeeder) SeedBuiltInRoles(context.Context, string) error {
	s.store.tenants["keepid"].Provisioning.Attempt = "other"
	return s.err
}

// A creation that a retry took over neither succeeds nor undoes anything.
func TestCreateTenant_OvertakenAttemptLoses(t *testing.T) {
	for name, seedErr := range map[string]error{"finish": nil, "rollback": errors.New("refused")} {
		t.Run(name, func(t *testing.T) {
			mgr, engine, store := newResumableManager()
			mgr.SetRoleSeeder(&overtakingSeeder{store: store, err: seedErr})
			_, err := mgr.CreateTenant(context.Background(), keepOpts())
			requireUnfinishedCreation(t, err)
			stored, err := store.GetTenant(context.Background(), "keepid")
			if err != nil || stored.Provisioning == nil || engine.deletes != 0 {
				t.Fatalf("stored = %+v (%v), deletes = %d, want the other attempt untouched", stored, err, engine.deletes)
			}
		})
	}
}

// An unfinished tenant can be deleted, with or without its engine tenant.
func TestDeleteTenant_UnfinishedCreation(t *testing.T) {
	for _, withEngine := range []bool{true, false} {
		mgr, engine, _ := interruptedTenant(t)
		if !withEngine {
			delete(engine.live, "keepid")
		}
		if err := mgr.DeleteTenant(context.Background(), "keepid"); err != nil {
			t.Fatalf("DeleteTenant (engine tenant %v) error = %v", withEngine, err)
		}
	}
}

// UpdateTenant writes the caller's copy but never the creation's mark.
func TestUpdateTenant_KeepsProvisioning(t *testing.T) {
	ctx := context.Background()
	for name, store := range map[string]TenantStorage{"memory": NewMemoryStorage(), "backend": NewBackendStorage(qrdbsdk.NewMemoryKVStore())} {
		t.Run(name, func(t *testing.T) {
			if !store.(resumableCreateStorage).swapsTenants() {
				t.Fatal("the storage cannot resume a creation")
			}
			if err := store.CreateTenant(ctx, &Tenant{ID: "keepid", Name: "a", Provisioning: &TenantProvisioning{Attempt: "one"}}); err != nil {
				t.Fatal(err)
			}
			if err := store.UpdateTenant(ctx, &Tenant{ID: "keepid", Name: "b"}); err != nil {
				t.Fatal(err)
			}
			got, err := store.GetTenant(ctx, "keepid")
			if err != nil || got.Name != "b" || got.Provisioning == nil || got.Provisioning.Attempt != "one" {
				raw, _ := json.Marshal(got)
				t.Fatalf("tenant = %s (%v), want the name updated and the mark kept", raw, err)
			}
			for what, change := range map[string]func(*Tenant){
				"cleared":          func(t *Tenant) { t.Provisioning = nil },
				"changed in place": func(t *Tenant) { t.Provisioning.Attempt = "two" },
			} {
				if _, err := store.(tenantModifier).ModifyTenant(ctx, "keepid", change); err != nil {
					t.Fatal(err)
				}
				got, err := store.GetTenant(ctx, "keepid")
				if err != nil || got.Provisioning == nil || got.Provisioning.Attempt != "one" {
					t.Fatalf("a mark %s by ModifyTenant was stored (%v)", what, err)
				}
			}
		})
	}
}
