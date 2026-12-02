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
	"slices"
	"sync"
	"testing"
	"time"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	dberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration/prompts"
)

// seedOrder records which seeding steps ran, in order.
type seedOrder struct {
	steps []string
}

type orderedRoleSeeder struct{ order *seedOrder }

func (s orderedRoleSeeder) SeedBuiltInRoles(_ context.Context, tenantID string) error {
	s.order.steps = append(s.order.steps, "roles:"+tenantID)
	return nil
}

func (s orderedRoleSeeder) DeleteBuiltInRoles(_ context.Context, tenantID string) error {
	s.order.steps = append(s.order.steps, "unroles:"+tenantID)
	return nil
}

type orderedPromptSeeder struct {
	order *seedOrder
	err   error
}

func (s orderedPromptSeeder) SeedTenant(_ context.Context, tenantID string) error {
	s.order.steps = append(s.order.steps, "prompts:"+tenantID)
	return s.err
}

func (s orderedPromptSeeder) UnseedTenant(_ context.Context, tenantID string) error {
	s.order.steps = append(s.order.steps, "unprompts:"+tenantID)
	return nil
}

// TestCreateTenant_SeedsPromptsAfterRoles proves the prompt set is copied
// into a new tenant, and only once its roles exist.
func TestCreateTenant_SeedsPromptsAfterRoles(t *testing.T) {
	mgr := newTestTenantManager()
	order := &seedOrder{}
	mgr.SetRoleSeeder(orderedRoleSeeder{order: order})
	mgr.SetPromptSeeder(orderedPromptSeeder{order: order})

	if _, err := mgr.CreateTenant(context.Background(), CreateTenantOptions{ID: "burnin", Name: "Burn-in"}); err != nil {
		t.Fatalf("CreateTenant: %v", err)
	}
	if len(order.steps) != 2 || order.steps[0] != "roles:burnin" || order.steps[1] != "prompts:burnin" {
		t.Fatalf("seeding steps = %v, want roles then prompts", order.steps)
	}
}

// TestCreateTenant_PromptSeedFailureRollsBack proves a prompt-seed failure
// fails the creation and leaves no tenant behind.
func TestCreateTenant_PromptSeedFailureRollsBack(t *testing.T) {
	mgr := newTestTenantManager()
	boom := errors.New("prompt store sealed")
	mgr.SetPromptSeeder(orderedPromptSeeder{order: &seedOrder{}, err: boom})
	engine := &recordingQRDBProvisioner{}
	mgr.SetQRDBTenantProvisioner(engine)
	ctx := context.Background()

	_, err := mgr.CreateTenant(ctx, CreateTenantOptions{ID: "burnin", Name: "Burn-in"})
	if !errors.Is(err, boom) {
		t.Fatalf("CreateTenant error = %v, want it to wrap the seed cause", err)
	}
	if _, err := mgr.GetTenant(ctx, "burnin"); err == nil {
		t.Fatal("tenant survived a failed prompt seed; the creation was not rolled back")
	}
	if !engine.createCalled {
		t.Fatal("the engine tenant was never created, so its rollback went unexercised")
	}
}

// TestCreateTenant_PromptSeedFailureUnseedsRoles proves the rollback of a
// failed prompt seed undoes the role seed that succeeded before it.
func TestCreateTenant_PromptSeedFailureUnseedsRoles(t *testing.T) {
	mgr := newTestTenantManager()
	order := &seedOrder{}
	mgr.SetRoleSeeder(orderedRoleSeeder{order: order})
	mgr.SetPromptSeeder(orderedPromptSeeder{order: order, err: errors.New("prompt store sealed")})

	if _, err := mgr.CreateTenant(context.Background(), CreateTenantOptions{ID: "burnin", Name: "Burn-in"}); err == nil {
		t.Fatal("CreateTenant succeeded over a failing prompt seed")
	}
	want := []string{"roles:burnin", "prompts:burnin", "unroles:burnin"}
	if !slices.Equal(order.steps, want) {
		t.Fatalf("seeding steps = %v, want %v", order.steps, want)
	}
}

// cancelAwareStorage fails a delete made on a cancelled request, as the real
// store's does.
type cancelAwareStorage struct{ TenantStorage }

func (s cancelAwareStorage) DeleteTenant(ctx context.Context, id string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return s.TenantStorage.DeleteTenant(ctx, id)
}

// cancelAwareRoleSeeder records the roles it seeds, can fail its seed after
// cancelling the request, and refuses a delete made on a cancelled request.
type cancelAwareRoleSeeder struct {
	roles    map[string]bool
	failSeed error
	cancel   context.CancelFunc
}

func (s *cancelAwareRoleSeeder) SeedBuiltInRoles(_ context.Context, tenantID string) error {
	s.roles[tenantID] = true
	if s.failSeed != nil {
		s.cancel()
		return s.failSeed
	}
	return nil
}

func (s *cancelAwareRoleSeeder) DeleteBuiltInRoles(ctx context.Context, tenantID string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	delete(s.roles, tenantID)
	return nil
}

// cancellingPromptSeeder fails its seed after the request has timed out.
type cancellingPromptSeeder struct {
	cancel context.CancelFunc
	err    error
}

func (s cancellingPromptSeeder) SeedTenant(_ context.Context, _ string) error {
	s.cancel()
	return s.err
}

func (s cancellingPromptSeeder) UnseedTenant(_ context.Context, _ string) error { return nil }

// TestCreateTenant_PromptSeedFailureAfterCancelRollsBack proves a prompt-seed
// failure on a request that timed out mid-seed still removes the roles and
// the catalog record, so a retried create never finds a half-made tenant.
func TestCreateTenant_PromptSeedFailureAfterCancelRollsBack(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	mgr := NewDefaultTenantManager(cancelAwareStorage{newMockTenantStorage()})
	roles := &cancelAwareRoleSeeder{roles: map[string]bool{}}
	mgr.SetRoleSeeder(roles)
	boom := errors.New("prompt store sealed")
	mgr.SetPromptSeeder(cancellingPromptSeeder{cancel: cancel, err: boom})

	_, err := mgr.CreateTenant(ctx, CreateTenantOptions{ID: "burnin", Name: "Burn-in"})
	if !errors.Is(err, boom) {
		t.Fatalf("CreateTenant error = %v, want it to wrap the seed cause", err)
	}
	if roles.roles["burnin"] {
		t.Fatal("built-in roles still readable after a failed prompt seed, so a retried create would count the tenant as created")
	}
	if _, err := mgr.GetTenant(context.Background(), "burnin"); err == nil {
		t.Fatal("catalog record survived a failed prompt seed on a cancelled request")
	}
}

// TestCreateTenant_RoleSeedFailureAfterCancelRollsBack proves a role-seed
// failure on a request that timed out mid-seed still removes the catalog
// record.
func TestCreateTenant_RoleSeedFailureAfterCancelRollsBack(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	mgr := NewDefaultTenantManager(cancelAwareStorage{newMockTenantStorage()})
	boom := errors.New("role store sealed")
	mgr.SetRoleSeeder(&cancelAwareRoleSeeder{roles: map[string]bool{}, failSeed: boom, cancel: cancel})

	_, err := mgr.CreateTenant(ctx, CreateTenantOptions{ID: "burnin", Name: "Burn-in"})
	if !errors.Is(err, boom) {
		t.Fatalf("CreateTenant error = %v, want it to wrap the seed cause", err)
	}
	if _, err := mgr.GetTenant(context.Background(), "burnin"); err == nil {
		t.Fatal("catalog record survived a failed role seed on a cancelled request")
	}
}

// pausingPromptSeeder blocks the prompt seed after the roles exist, so a test
// can look at the tenant while its creation is still running.
type pausingPromptSeeder struct {
	entered chan struct{}
	release chan error
}

func (s pausingPromptSeeder) SeedTenant(_ context.Context, _ string) error {
	s.entered <- struct{}{}
	return <-s.release
}

func (s pausingPromptSeeder) UnseedTenant(_ context.Context, _ string) error { return nil }

// tenantJSON returns the tenant as the REST GET serves it.
func tenantJSON(t *testing.T, tenant *Tenant) map[string]interface{} {
	t.Helper()
	raw, err := json.Marshal(tenant)
	if err != nil {
		t.Fatal(err)
	}
	var out map[string]interface{}
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

// failingUpdateStorage is a store that cannot record the creation's last write.
type failingUpdateStorage struct {
	TenantStorage
	err error
}

func (s failingUpdateStorage) UpdateTenant(context.Context, *Tenant) error {
	return s.err
}

func TestCreateTenant_InProgressTenantReadsAsProvisioning(t *testing.T) {
	mgr := newTestTenantManager()
	roles := &cancelAwareRoleSeeder{roles: map[string]bool{}}
	mgr.SetRoleSeeder(roles)
	seeder := pausingPromptSeeder{entered: make(chan struct{}), release: make(chan error, 1)}
	mgr.SetPromptSeeder(seeder)

	done := make(chan error, 1)
	go func() {
		_, err := mgr.CreateTenant(context.Background(), CreateTenantOptions{ID: "burnin", Name: "Burn-in"})
		done <- err
	}()
	<-seeder.entered

	if !roles.roles["burnin"] {
		t.Fatal("built-in roles not seeded before the prompt seed")
	}
	got, err := mgr.GetTenant(context.Background(), "burnin")
	if err != nil {
		t.Fatalf("GetTenant during creation: %v", err)
	}
	if tenantJSON(t, got)["provisioning"] != true {
		t.Error("a tenant whose creation is still running reads as complete, so a retried create cannot tell it from a finished one")
	}

	boom := errors.New("prompt store sealed")
	seeder.release <- boom
	err = <-done
	if !errors.Is(err, boom) {
		t.Fatalf("CreateTenant error = %v, want %v", err, boom)
	}
	if _, err := mgr.GetTenant(context.Background(), "burnin"); err == nil {
		t.Error("tenant still readable after its creation failed")
	}
	if roles.roles["burnin"] {
		t.Error("built-in roles left behind after the creation failed")
	}
}

func TestCreateTenant_CompletedTenantClearsProvisioning(t *testing.T) {
	mgr := newTestTenantManager()
	roles := &cancelAwareRoleSeeder{roles: map[string]bool{}}
	mgr.SetRoleSeeder(roles)
	seeder := pausingPromptSeeder{entered: make(chan struct{}), release: make(chan error, 1)}
	mgr.SetPromptSeeder(seeder)

	done := make(chan error, 1)
	created := make(chan *Tenant, 1)
	go func() {
		tenant, err := mgr.CreateTenant(context.Background(), CreateTenantOptions{ID: "burnin", Name: "Burn-in"})
		created <- tenant
		done <- err
	}()
	<-seeder.entered

	got, err := mgr.GetTenant(context.Background(), "burnin")
	if err != nil {
		t.Fatalf("GetTenant during creation: %v", err)
	}
	if tenantJSON(t, got)["provisioning"] != true {
		t.Error("a tenant whose creation is still running reads as complete, so a retried create cannot tell it from a finished one")
	}

	seeder.release <- nil
	returned := <-created
	if err := <-done; err != nil {
		t.Fatalf("CreateTenant: %v", err)
	}
	if returned == nil {
		t.Fatal("CreateTenant returned no tenant")
	}
	if _, ok := tenantJSON(t, returned)["provisioning"]; ok {
		t.Error("the tenant CreateTenant returned still reads as being created")
	}
	got, err = mgr.GetTenant(context.Background(), "burnin")
	if err != nil {
		t.Fatalf("GetTenant after creation: %v", err)
	}
	if _, ok := tenantJSON(t, got)["provisioning"]; ok {
		t.Error("a completed tenant still reads as being created")
	}
}

func TestCreateTenant_CompletionMarkerFailureRollsBack(t *testing.T) {
	boom := errors.New("catalog sealed")
	mgr := NewDefaultTenantManager(failingUpdateStorage{TenantStorage: newMockTenantStorage(), err: boom})
	order := &seedOrder{}
	mgr.SetRoleSeeder(orderedRoleSeeder{order: order})
	mgr.SetPromptSeeder(orderedPromptSeeder{order: order})

	_, err := mgr.CreateTenant(context.Background(), CreateTenantOptions{ID: "burnin", Name: "Burn-in"})
	if !errors.Is(err, boom) {
		t.Fatalf("CreateTenant error = %v, want %v: a creation whose completion could not be recorded was reported as created", err, boom)
	}
	if _, err := mgr.GetTenant(context.Background(), "burnin"); err == nil {
		t.Error("tenant still readable after its completion could not be recorded")
	}
	want := []string{"roles:burnin", "prompts:burnin", "unprompts:burnin", "unroles:burnin"}
	if !slices.Equal(order.steps, want) {
		t.Errorf("steps = %v, want %v", order.steps, want)
	}
}

// memoryPromptStores resolves each tenant to its own in-memory store.
type memoryPromptStores struct {
	mu     sync.Mutex
	stores map[string]qrdbsdk.KVStore
}

func (r *memoryPromptStores) Resolve(_ context.Context, tenantID string) (qrdbsdk.KVStore, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	store, ok := r.stores[tenantID]
	if !ok {
		store = qrdbsdk.NewMemoryKVStore()
		r.stores[tenantID] = store
	}
	return store, nil
}

// newRealPromptSeeder is a prompt seeder writing through a real prompt store
// with one registered prompt.
func newRealPromptSeeder(t *testing.T) (*prompts.Seeder, *prompts.Store) {
	t.Helper()
	reg := prompts.NewRegistry()
	if _, err := reg.Register(prompts.SetSpec{
		Kind:        "iam_seed_test",
		Description: "a set for tenant creation tests",
		Prompts:     []prompts.PromptSpec{{Name: "charter", Description: "the worker's charter", Default: "Work the issue."}},
	}); err != nil {
		t.Fatalf("Register: %v", err)
	}
	store, err := prompts.NewStore(&memoryPromptStores{stores: map[string]qrdbsdk.KVStore{}}, prompts.WithRegistry(reg))
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	seeder, err := prompts.NewSeeder(store, "test")
	if err != nil {
		t.Fatalf("NewSeeder: %v", err)
	}
	return seeder, store
}

func TestCreateTenant_CompletionMarkerFailureUnseedsPrompts(t *testing.T) {
	ctx := context.Background()
	seeder, store := newRealPromptSeeder(t)

	ok := NewDefaultTenantManager(newMockTenantStorage())
	ok.SetPromptSeeder(seeder)
	if _, err := ok.CreateTenant(ctx, CreateTenantOptions{ID: "seeded", Name: "Seeded"}); err != nil {
		t.Fatalf("CreateTenant: %v", err)
	}
	records, err := store.List(ctx, "seeded", "", "")
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if n := len(records); n != 1 {
		t.Fatalf("the seeder wrote %d records, want 1; the test would prove nothing", n)
	}

	boom := errors.New("catalog sealed")
	mgr := NewDefaultTenantManager(failingUpdateStorage{TenantStorage: newMockTenantStorage(), err: boom})
	mgr.SetRoleSeeder(orderedRoleSeeder{order: &seedOrder{}})
	mgr.SetPromptSeeder(seeder)
	if _, err := mgr.CreateTenant(ctx, CreateTenantOptions{ID: "burnin", Name: "Burn-in"}); !errors.Is(err, boom) {
		t.Fatalf("CreateTenant error = %v, want %v", err, boom)
	}
	records, err = store.List(ctx, "burnin", "", "")
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(records) != 0 {
		names := make([]string, 0, len(records))
		for _, record := range records {
			names = append(names, record.Name)
		}
		t.Errorf("prompts %v survived a creation whose completion could not be recorded", names)
	}
}

// An update accepted while the creation still runs would be overwritten by
// the creation's last write, which clears the provisioning flag from the
// record it wrote first, so it is refused until the creation has finished.
func TestUpdateTenant_RefusedWhileCreationRuns(t *testing.T) {
	mgr := newTestTenantManager()
	roles := &cancelAwareRoleSeeder{roles: map[string]bool{}}
	mgr.SetRoleSeeder(roles)
	seeder := pausingPromptSeeder{entered: make(chan struct{}), release: make(chan error, 1)}
	mgr.SetPromptSeeder(seeder)
	obs := &countingSettingsObserver{}
	mgr.AddSettingsObserver(obs)

	done := make(chan error, 1)
	go func() {
		_, err := mgr.CreateTenant(context.Background(), CreateTenantOptions{ID: "burnin", Name: "Burn-in"})
		done <- err
	}()
	<-seeder.entered

	renamed := "Renamed"
	_, err := mgr.UpdateTenant(context.Background(), "burnin", UpdateTenantOptions{Name: &renamed})
	var qe *dberrors.QBError
	if !errors.As(err, &qe) || qe.Code != dberrors.ErrConflict {
		t.Errorf("UpdateTenant during creation = %v, want a conflict: the creation's last write would overwrite the update", err)
	}
	if obs.calls != 0 {
		t.Errorf("settings observers notified of an update the creation overwrites")
	}

	seeder.release <- nil
	if err := <-done; err != nil {
		t.Fatalf("CreateTenant: %v", err)
	}

	got, err := mgr.GetTenant(context.Background(), "burnin")
	if err != nil {
		t.Fatalf("GetTenant after creation: %v", err)
	}
	if got.Name != "Burn-in" {
		t.Errorf("Name after creation = %q, want %q: the refused update left a trace", got.Name, "Burn-in")
	}
	if _, err := mgr.UpdateTenant(context.Background(), "burnin", UpdateTenantOptions{Name: &renamed}); err != nil {
		t.Fatalf("UpdateTenant after creation: %v", err)
	}
	got, err = mgr.GetTenant(context.Background(), "burnin")
	if err != nil {
		t.Fatalf("GetTenant after update: %v", err)
	}
	if got.Name != "Renamed" {
		t.Errorf("Name after update = %q, want %q", got.Name, "Renamed")
	}
	if _, ok := tenantJSON(t, got)["provisioning"]; ok {
		t.Error("an updated tenant reads as being created")
	}
	if obs.calls != 1 {
		t.Errorf("settings observer calls = %d, want 1", obs.calls)
	}
}

// interruptedStorage holds a tenant a stopped process left part-way through
// its creation, beside one whose creation finished.
func interruptedStorage(t *testing.T) *mockTenantStorage {
	t.Helper()
	st := newMockTenantStorage()
	now := time.Now()
	for _, tenant := range []*Tenant{
		{ID: "burnin", Name: "Burn-in", Created: now, Updated: now, Provisioning: true},
		{ID: "done", Name: "Done", Created: now, Updated: now},
	} {
		if err := st.CreateTenant(context.Background(), tenant); err != nil {
			t.Fatalf("CreateTenant(%s): %v", tenant.ID, err)
		}
	}
	return st
}

func TestResumeInterruptedCreations_FinishesAPersistedInProgressTenant(t *testing.T) {
	ctx := context.Background()
	mgr := NewDefaultTenantManager(interruptedStorage(t))
	order := &seedOrder{}
	mgr.SetRoleSeeder(orderedRoleSeeder{order: order})
	mgr.SetPromptSeeder(orderedPromptSeeder{order: order})
	announced := &seedOrder{}
	mgr.AddCreatedObserver(orderedCreatedObserver{order: announced})

	renamed := "Renamed"
	_, err := mgr.UpdateTenant(ctx, "burnin", UpdateTenantOptions{Name: &renamed})
	var qe *dberrors.QBError
	if !errors.As(err, &qe) || qe.Code != dberrors.ErrConflict {
		t.Fatalf("UpdateTenant before resuming = %v, want a conflict", err)
	}

	resumed, err := mgr.ResumeInterruptedCreations(ctx)
	if err != nil {
		t.Fatalf("ResumeInterruptedCreations: %v", err)
	}
	if !slices.Equal(resumed, []string{"burnin"}) {
		t.Errorf("resumed = %v, want [burnin]", resumed)
	}
	if want := []string{"roles:burnin", "prompts:burnin"}; !slices.Equal(order.steps, want) {
		t.Errorf("steps = %v, want %v: only the interrupted tenant is seeded again", order.steps, want)
	}
	if want := []string{"created:burnin"}; !slices.Equal(announced.steps, want) {
		t.Errorf("observers saw %v, want %v", announced.steps, want)
	}
	got, err := mgr.GetTenant(ctx, "burnin")
	if err != nil {
		t.Fatalf("GetTenant: %v", err)
	}
	if _, ok := tenantJSON(t, got)["provisioning"]; ok {
		t.Error("a resumed tenant still reads as being created")
	}
	if _, err := mgr.UpdateTenant(ctx, "burnin", UpdateTenantOptions{Name: &renamed}); err != nil {
		t.Fatalf("UpdateTenant after resuming: %v", err)
	}
	got, err = mgr.GetTenant(ctx, "burnin")
	if err != nil {
		t.Fatalf("GetTenant after update: %v", err)
	}
	if got.Name != "Renamed" {
		t.Errorf("Name after update = %q, want %q", got.Name, "Renamed")
	}
}

func TestResumeInterruptedCreations_LeavesTheFlagWhenASeedFails(t *testing.T) {
	ctx := context.Background()
	mgr := NewDefaultTenantManager(interruptedStorage(t))
	order := &seedOrder{}
	boom := errors.New("prompt store sealed")
	mgr.SetRoleSeeder(orderedRoleSeeder{order: order})
	mgr.SetPromptSeeder(orderedPromptSeeder{order: order, err: boom})

	resumed, err := mgr.ResumeInterruptedCreations(ctx)
	if !errors.Is(err, boom) {
		t.Fatalf("ResumeInterruptedCreations error = %v, want %v", err, boom)
	}
	if len(resumed) != 0 {
		t.Errorf("resumed = %v, want none", resumed)
	}
	got, err := mgr.GetTenant(ctx, "burnin")
	if err != nil {
		t.Fatalf("a tenant whose resumption failed was deleted: %v", err)
	}
	if tenantJSON(t, got)["provisioning"] != true {
		t.Error("a tenant whose resumption failed reads as complete")
	}
}

// TestSetPromptSeeder_Accessor proves the setter/accessor round-trips the
// wired seeder and that an unwired one leaves CreateTenant working.
func TestSetPromptSeeder_Accessor(t *testing.T) {
	mgr := newTestTenantManager()
	if mgr.PromptSeeder() != nil {
		t.Fatal("a fresh manager reports a prompt seeder")
	}
	if _, err := mgr.CreateTenant(context.Background(), CreateTenantOptions{ID: "burnin", Name: "Burn-in"}); err != nil {
		t.Fatalf("CreateTenant with no prompt seeder: %v", err)
	}
	seeder := orderedPromptSeeder{order: &seedOrder{}}
	mgr.SetPromptSeeder(seeder)
	if mgr.PromptSeeder() == nil {
		t.Fatal("PromptSeeder did not return the seeder that was set")
	}
}
