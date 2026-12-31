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
	"sync"
	"testing"
	"time"

	qrdbservice "github.com/jeremyhahn/go-qrdb/pkg/service"
	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	dberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
)

// leaseClock is the clock of the creation lease, which the tests move.
type leaseClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *leaseClock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *leaseClock) move(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

// createdCount counts the TenantCreated calls per tenant.
type createdCount struct {
	mu sync.Mutex
	n  map[string]int
}

func (o *createdCount) TenantCreated(_ context.Context, id string) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.n == nil {
		o.n = map[string]int{}
	}
	o.n[id]++
}

func (o *createdCount) count(id string) int {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.n[id]
}

// pausingSeeder seeds the built-in roles once the test lets it: it reports
// that it was entered, then returns what release sends.
type pausingSeeder struct {
	entered chan struct{}
	release chan error
}

func (s *pausingSeeder) SeedBuiltInRoles(context.Context, string) error {
	s.entered <- struct{}{}
	return <-s.release
}

func (s *pausingSeeder) DeleteBuiltInRoles(context.Context, string) error { return nil }

// funcSeeder seeds roles and prompts with the given functions.
type funcSeeder struct {
	roles, prompts func(context.Context) error
}

func (s funcSeeder) SeedBuiltInRoles(ctx context.Context, _ string) error {
	if s.roles == nil {
		return nil
	}
	return s.roles(ctx)
}

func (s funcSeeder) DeleteBuiltInRoles(context.Context, string) error { return nil }

func (s funcSeeder) SeedTenant(ctx context.Context, _ string) error {
	if s.prompts == nil {
		return nil
	}
	return s.prompts(ctx)
}

// nodes are managers of one cluster: they share the storage, the engine and
// the clock, and each has its own observer.
type nodes struct {
	engine *tombstoneEngine
	store  *scriptedMemoryStorage
	clock  *leaseClock
}

func newNodes() *nodes {
	return &nodes{
		engine: newTombstoneEngine(),
		store:  &scriptedMemoryStorage{MemoryStorage: NewMemoryStorage()},
		clock:  &leaseClock{t: time.Now()},
	}
}

func (n *nodes) node() (*DefaultTenantManager, *createdCount) {
	m := NewDefaultTenantManager(n.store)
	m.SetQRDBTenantProvisioner(n.engine)
	m.seedRetryWait = func(context.Context, time.Duration) error { return nil }
	setLeaseClock(m, n.clock.now)
	created := &createdCount{}
	m.AddCreatedObserver(created)
	return m, created
}

// startPaused sends keepOpts to m in the background and returns once its role
// seeder is entered. finish lets the seeder return seedErr and returns what
// CreateTenant answered.
func startPaused(t *testing.T, m *DefaultTenantManager) (finish func(seedErr error) (*Tenant, error)) {
	t.Helper()
	seeder := &pausingSeeder{entered: make(chan struct{}), release: make(chan error)}
	m.SetRoleSeeder(seeder)
	type result struct {
		tenant *Tenant
		err    error
	}
	done := make(chan result, 1)
	go func() {
		tenant, err := m.CreateTenant(context.Background(), keepOpts())
		done <- result{tenant, err}
	}()
	select {
	case <-seeder.entered:
	case r := <-done:
		t.Fatalf("CreateTenant returned %v before its role seeder", r.err)
	}
	return func(seedErr error) (*Tenant, error) {
		seeder.release <- seedErr
		r := <-done
		return r.tenant, r.err
	}
}

// requireFinished wants the finished tenant.
func requireFinished(t *testing.T, tenant *Tenant, err error) {
	t.Helper()
	if err != nil || tenant == nil || tenant.Provisioning != nil {
		t.Fatalf("CreateTenant = %+v, %v; want the finished tenant", tenant, err)
	}
}

// requireNothingLeft wants neither the record nor the engine tenant of keepid.
func requireNothingLeft(t *testing.T, store TenantStorage, engine *tombstoneEngine) {
	t.Helper()
	if _, err := store.GetTenant(context.Background(), "keepid"); !dberrors.IsNotFound(err) {
		t.Fatalf("record lookup error = %v, want not found", err)
	}
	if engine.live["keepid"] {
		t.Fatal("the engine tenant was left")
	}
}

// requireRunningDeleteRefusal wants the conflict of a DELETE that a running
// creation refuses.
func requireRunningDeleteRefusal(t *testing.T, err error) {
	t.Helper()
	requireCode(t, err, dberrors.ErrConflict)
	if !strings.Contains(err.Error(), "still working on it") {
		t.Fatalf("error = %v, want it to say a request is still working on the tenant", err)
	}
}

// A creation that runs on one node is not taken over by the same request on
// another: the second gets a conflict, and the first finishes and tells its
// observers once.
func TestCreationLease_RepeatWaitsForTheRunningCreation(t *testing.T) {
	n := newNodes()
	a, aCreated := n.node()
	b, bCreated := n.node()
	finish := startPaused(t, a)

	_, err := b.CreateTenant(context.Background(), keepOpts())
	requireUnfinishedCreation(t, err)

	tenant, err := finish(nil)
	requireFinished(t, tenant, err)
	if aCreated.count("keepid") != 1 || bCreated.count("keepid") != 0 {
		t.Fatalf("observers told %d and %d times, want 1 and 0", aCreated.count("keepid"), bCreated.count("keepid"))
	}
}

// A DELETE on another node refuses a running creation and removes nothing;
// once the creation has finished, the DELETE removes everything.
func TestCreationLease_DeleteWaitsForTheRunningCreation(t *testing.T) {
	n := newNodes()
	a, _ := n.node()
	b, _ := n.node()
	finish := startPaused(t, a)

	requireRunningDeleteRefusal(t, b.DeleteTenant(context.Background(), "keepid"))
	stored, err := n.store.GetTenant(context.Background(), "keepid")
	if err != nil || stored.Provisioning == nil || stored.Provisioning.State != "" || n.engine.deletes != 0 || !n.engine.live["keepid"] {
		t.Fatalf("stored = %+v (%v), engine deletes = %d; want the creation untouched", stored, err, n.engine.deletes)
	}

	tenant, err := finish(nil)
	requireFinished(t, tenant, err)
	if err := b.DeleteTenant(context.Background(), "keepid"); err != nil {
		t.Fatalf("DeleteTenant after the creation error = %v", err)
	}
	requireNothingLeft(t, n.store, n.engine)
}

// A creation that has written its record but not yet created its engine
// tenant is refused to a DELETE as well.
func TestCreationLease_DeleteBeforeTheEngineCreate(t *testing.T) {
	n := newNodes()
	a, _ := n.node()
	b, _ := n.node()
	entered, release := make(chan struct{}), make(chan struct{})
	n.engine.beforeCreate = func(string) {
		close(entered)
		<-release
	}
	done := make(chan error, 1)
	go func() {
		_, err := a.CreateTenant(context.Background(), keepOpts())
		done <- err
	}()
	<-entered

	requireRunningDeleteRefusal(t, b.DeleteTenant(context.Background(), "keepid"))

	close(release)
	if err := <-done; err != nil {
		t.Fatalf("CreateTenant error = %v", err)
	}
}

// The lease of a node that is gone runs out: another node may then finish the
// creation or delete the tenant.
func TestCreationLease_GoneNodeLeaseRunsOut(t *testing.T) {
	for name, deleting := range map[string]bool{"create": false, "delete": true} {
		t.Run(name, func(t *testing.T) {
			n := newNodes()
			a, aCreated := n.node()
			b, bCreated := n.node()
			finish := startPaused(t, a)
			t.Cleanup(func() { _, _ = finish(errors.New("node gone")) })
			n.clock.move(pastTheLease)

			if deleting {
				if err := b.DeleteTenant(context.Background(), "keepid"); err != nil {
					t.Fatalf("DeleteTenant error = %v", err)
				}
				requireNothingLeft(t, n.store, n.engine)
				return
			}
			tenant, err := b.CreateTenant(context.Background(), keepOpts())
			requireFinished(t, tenant, err)
			if bCreated.count("keepid") != 1 || aCreated.count("keepid") != 0 {
				t.Fatalf("observers told %d and %d times, want 1 and 0", bCreated.count("keepid"), aCreated.count("keepid"))
			}
		})
	}
}

// A call that keeps its record after a leader loss gives its lease up, so the
// same request on another node resumes at once.
func TestCreationLease_LeaderLossGivesTheLeaseUp(t *testing.T) {
	n := newNodes()
	a, _ := n.node()
	b, bCreated := n.node()
	n.engine.errs["quotas"] = electionErrs()[:1]
	if _, err := a.CreateTenant(context.Background(), keepOpts()); !IsLeaderLoss(err) {
		t.Fatalf("CreateTenant error = %v, want a leader loss", err)
	}
	tenant, err := b.CreateTenant(context.Background(), keepOpts())
	requireFinished(t, tenant, err)
	if bCreated.count("keepid") != 1 {
		t.Fatalf("observer told %d times, want 1", bCreated.count("keepid"))
	}
}

// A DELETE that read the record before a take-over and marks it after is
// refused by the check inside its swap.
func TestCreationLease_DeleteRacingATakeOver(t *testing.T) {
	n := newNodes()
	a, _ := n.node()
	b, _ := n.node()
	c, _ := n.node()
	finishA := startPaused(t, a)
	t.Cleanup(func() { _, _ = finishA(errors.New("node gone")) })
	n.clock.move(pastTheLease)

	var finishC func(error) (*Tenant, error)
	err := b.deprovisionTenantWith(context.Background(), "keepid", deprovisionOptions{
		sweepUsers: true,
		beforeDestroy: func() error {
			finishC = startPaused(t, c)
			return nil
		},
	})
	if finishC == nil {
		t.Fatalf("DeleteTenant error = %v before the take-over ran", err)
	}
	requireRunningDeleteRefusal(t, err)
	tenant, err := finishC(nil)
	requireFinished(t, tenant, err)
}

// The lease is stored only.
func TestCreationLease_NotShown(t *testing.T) {
	n := newNodes()
	a, _ := n.node()
	b, _ := n.node()
	finish := startPaused(t, a)
	defer func() { _, _ = finish(nil) }()

	stored, err := n.store.GetTenant(context.Background(), "keepid")
	if err != nil || stored.Provisioning == nil || leaseOf(stored.Provisioning).IsZero() {
		t.Fatalf("stored = %+v (%v), want a lease", stored, err)
	}
	record, err := b.TenantRecord(context.Background(), "keepid")
	if err != nil || record.Provisioning == nil || !leaseOf(record.Provisioning).IsZero() {
		t.Fatalf("TenantRecord = %+v (%v), want the state without the lease", record, err)
	}
	list, err := b.ListTenants(context.Background(), ListOptions{})
	if err != nil {
		t.Fatal(err)
	}
	for _, tenant := range list {
		if tenant.Provisioning != nil && !leaseOf(tenant.Provisioning).IsZero() {
			t.Fatalf("ListTenants shows the lease of %s", tenant.ID)
		}
	}
}

// lossyFinishStorage commits the finishing swap, then answers it, and the
// swaps after it, with a leader loss, losses times in all.
type lossyFinishStorage struct {
	*MemoryStorage
	losses int
}

func (s *lossyFinishStorage) swapSelfRegistration(ctx context.Context, id string, check func(*Tenant) error, next func(Tenant) Tenant) (*Tenant, error) {
	tenant, err := s.MemoryStorage.swapSelfRegistration(ctx, id, check, next)
	if s.losses > 0 {
		if stored, getErr := s.MemoryStorage.GetTenant(ctx, id); getErr == nil && stored.Provisioning == nil {
			s.losses--
			return nil, seedLeaderLoss(&qrdbservice.NotLeaderError{ShardID: 1})
		}
	}
	return tenant, err
}

// A finishing swap that committed although a leader loss hid its answer
// finishes the creation and tells the observers once.
func TestCreateTenant_LastSwapCommittedUnseen(t *testing.T) {
	for name, losses := range map[string]int{"once": 1, "every_retry": tenantSeedAttempts} {
		t.Run(name, func(t *testing.T) {
			store := &lossyFinishStorage{MemoryStorage: NewMemoryStorage(), losses: losses}
			mgr := NewDefaultTenantManager(store)
			mgr.SetQRDBTenantProvisioner(newTombstoneEngine())
			mgr.seedRetryWait = func(context.Context, time.Duration) error { return nil }
			created := &createdCount{}
			mgr.AddCreatedObserver(created)

			tenant, err := mgr.CreateTenant(context.Background(), keepOpts())
			requireFinished(t, tenant, err)
			if tenant.ID != "keepid" || created.count("keepid") != 1 {
				t.Fatalf("tenant %q, observer told %d times; want keepid once", tenant.ID, created.count("keepid"))
			}
		})
	}
}

// finishingSeeder has another request finish the creation while this one
// seeds.
type finishingSeeder struct {
	store *scriptedMemoryStorage
}

func (s *finishingSeeder) SeedBuiltInRoles(context.Context, string) error {
	other := s.store.tenants["keepid"]
	other.Provisioning = nil
	other.Created = other.Created.Add(-time.Second)
	return nil
}

func (s *finishingSeeder) DeleteBuiltInRoles(context.Context, string) error { return nil }

// A record that another request finished is not this call's: it answers
// already exists and tells no observer.
func TestCreateTenant_OtherAttemptFinished(t *testing.T) {
	mgr, _, store := newResumableManager()
	created := &createdCount{}
	mgr.AddCreatedObserver(created)
	mgr.SetRoleSeeder(&finishingSeeder{store: store})
	_, err := mgr.CreateTenant(context.Background(), keepOpts())
	requireCode(t, err, dberrors.ErrAlreadyExists)
	if created.count("keepid") != 0 {
		t.Fatalf("observer told %d times, want none", created.count("keepid"))
	}
}

// engineInterrupted leaves keepid's creation interrupted before its engine
// tenant was made.
func engineInterrupted(t *testing.T) (*DefaultTenantManager, *tombstoneEngine, *scriptedMemoryStorage) {
	t.Helper()
	mgr, engine, store := newResumableManager()
	engine.errs["create"] = electionErrs()
	if _, err := mgr.CreateTenant(context.Background(), keepOpts()); !IsLeaderLoss(err) {
		t.Fatalf("CreateTenant error = %v, want a leader loss", err)
	}
	return mgr, engine, store
}

// A definitive refusal of a resumed creation rolls it back: the ID is retired
// only when this creation's engine tenant was deleted, and an engine tenant
// with another name is never touched.
func TestCreateTenant_ResumedEngineRefusal(t *testing.T) {
	refused := errors.New("engine refused")
	ctx := context.Background()
	t.Run("create_no_engine_tenant", func(t *testing.T) {
		mgr, engine, store := engineInterrupted(t)
		engine.errs["create"] = []error{refused}
		_, err := mgr.CreateTenant(ctx, keepOpts())
		var retired *TenantIDRetiredError
		if !errors.Is(err, refused) || errors.As(err, &retired) {
			t.Fatalf("CreateTenant error = %v, want the refusal with the ID free", err)
		}
		requireNothingLeft(t, store, engine)
		opts := keepOpts()
		opts.Name = "Other options"
		tenant, err := mgr.CreateTenant(ctx, opts)
		requireFinished(t, tenant, err)
	})
	t.Run("create_own_engine_tenant", func(t *testing.T) {
		mgr, engine, store := engineInterrupted(t)
		stored, err := store.GetTenant(ctx, "keepid")
		if err != nil {
			t.Fatal(err)
		}
		engine.live["keepid"] = true
		engine.names["keepid"] = engineCreationName(stored.Provisioning.Engine)
		engine.errs["create"] = []error{refused}
		_, err = mgr.CreateTenant(ctx, keepOpts())
		var retired *TenantIDRetiredError
		if !errors.Is(err, refused) || !errors.As(err, &retired) {
			t.Fatalf("CreateTenant error = %v, want the refusal with the ID retired", err)
		}
		requireNothingLeft(t, store, engine)
	})
	t.Run("create_foreign_engine_tenant", func(t *testing.T) {
		mgr, engine, store := engineInterrupted(t)
		engine.foreign("keepid")
		engine.errs["create"] = []error{refused}
		_, err := mgr.CreateTenant(ctx, keepOpts())
		var retired *TenantIDRetiredError
		if !errors.Is(err, refused) || errors.As(err, &retired) {
			t.Fatalf("CreateTenant error = %v, want the refusal with the ID free", err)
		}
		if engine.deletes != 0 || !engine.live["keepid"] || engine.names["keepid"] != "someone else's" {
			t.Fatal("the foreign engine tenant was touched")
		}
		if _, err := store.GetTenant(ctx, "keepid"); !dberrors.IsNotFound(err) {
			t.Fatalf("record lookup error = %v, want not found", err)
		}
	})
	t.Run("rename", func(t *testing.T) {
		mgr, engine, store := interruptedTenant(t)
		engine.errs["rename"] = []error{refused}
		_, err := mgr.CreateTenant(ctx, keepOpts())
		var retired *TenantIDRetiredError
		if !errors.Is(err, refused) || !errors.As(err, &retired) {
			t.Fatalf("CreateTenant error = %v, want the refusal with the ID retired", err)
		}
		requireNothingLeft(t, store, engine)
	})
}

// quotaHookEngine runs onQuotas in its quota update.
type quotaHookEngine struct {
	*tombstoneEngine
	onQuotas func() error
}

func (e *quotaHookEngine) UpdateQuotas(context.Context, string, qrdbsdk.Quotas) error {
	return e.onQuotas()
}

// A caller that cancels its request has the creation rolled back, wherever it
// was, and leaves nothing behind.
func TestCreateTenant_CallerCancelRollsBack(t *testing.T) {
	cases := map[string]func(*DefaultTenantManager, *tombstoneEngine, context.CancelFunc){
		"prompt_seeder": func(m *DefaultTenantManager, _ *tombstoneEngine, cancel context.CancelFunc) {
			m.SetPromptSeeder(funcSeeder{prompts: func(ctx context.Context) error {
				cancel()
				return ctx.Err()
			}})
		},
		"quotas": func(m *DefaultTenantManager, e *tombstoneEngine, cancel context.CancelFunc) {
			m.SetQRDBTenantProvisioner(&quotaHookEngine{tombstoneEngine: e, onQuotas: func() error {
				cancel()
				return context.Canceled
			}})
		},
		"engine_create_commits": func(_ *DefaultTenantManager, e *tombstoneEngine, cancel context.CancelFunc) {
			e.beforeCreate = func(string) { cancel() }
		},
	}
	for name, arrange := range cases {
		t.Run(name, func(t *testing.T) {
			mgr, engine, store := newResumableManager()
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			arrange(mgr, engine, cancel)
			if _, err := mgr.CreateTenant(ctx, keepOpts()); err == nil {
				t.Fatal("CreateTenant error = nil, want the cancellation")
			}
			requireNothingLeft(t, store, engine)
		})
	}
}

// pastTheLease moves the clock past tenantCreationLease.
const pastTheLease = 5*time.Minute + time.Second

// setLeaseClock has m read the lease clock from now.
func setLeaseClock(m *DefaultTenantManager, now func() time.Time) { m.now = now }

// leaseOf returns p's lease.
func leaseOf(p *TenantProvisioning) time.Time { return p.LeaseUntil }
