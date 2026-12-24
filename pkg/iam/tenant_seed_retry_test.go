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
	"fmt"
	"testing"
	"time"

	qrdbservice "github.com/jeremyhahn/go-qrdb/pkg/service"
	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	qrdbtransport "github.com/jeremyhahn/go-qrdb/sdk/go/transport"

	dberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
)

// scriptedSeeder returns its queued errors one call at a time, then nil.
type scriptedSeeder struct {
	errs  []error
	calls int
}

func (s *scriptedSeeder) next() error {
	s.calls++
	if len(s.errs) == 0 {
		return nil
	}
	err := s.errs[0]
	s.errs = s.errs[1:]
	return err
}

func (s *scriptedSeeder) SeedBuiltInRoles(context.Context, string) error { return s.next() }

func (s *scriptedSeeder) DeleteBuiltInRoles(context.Context, string) error { return nil }

func (s *scriptedSeeder) SeedTenant(context.Context, string) error { return s.next() }

// seedLeaderLoss wraps a not-leader error the way the real seed chain does.
func seedLeaderLoss(notLeader error) error {
	return fmt.Errorf("seed role admin: %w",
		dberrors.Wrapf(notLeader, dberrors.ErrStorage, "iam.CheckQuota", "failed to get quota"))
}

// newSeedRetryManager wires a faulty engine and counts the retry waits.
func newSeedRetryManager() (*DefaultTenantManager, *faultyEngine, *int) {
	engine := &faultyEngine{}
	mgr := newTestTenantManager()
	mgr.SetQRDBTenantProvisioner(engine)
	waits := 0
	mgr.seedRetryWait = func(context.Context, time.Duration) error {
		waits++
		return nil
	}
	return mgr, engine, &waits
}

func TestCreateTenant_SeedLeaderLossIsRetried(t *testing.T) {
	cases := []struct {
		name      string
		notLeader error
	}{
		{"service_not_leader", &qrdbservice.NotLeaderError{ShardID: 1}},
		{"transport_not_leader", &qrdbtransport.NotLeaderError{ShardID: 1}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			mgr, engine, waits := newSeedRetryManager()
			seeder := &scriptedSeeder{errs: []error{seedLeaderLoss(tc.notLeader)}}
			mgr.SetRoleSeeder(seeder)

			tenant, err := mgr.CreateTenant(context.Background(), CreateTenantOptions{ID: "seedretry", Name: "Seed retry"})
			if err != nil {
				t.Fatalf("CreateTenant error = %v, want the tenant", err)
			}
			if tenant == nil || tenant.ID != "seedretry" {
				t.Fatalf("CreateTenant tenant = %+v, want seedretry", tenant)
			}
			if seeder.calls != 2 {
				t.Errorf("seed calls = %d, want 2", seeder.calls)
			}
			if *waits != 1 {
				t.Errorf("waits = %d, want 1", *waits)
			}
			if engine.deleted {
				t.Error("engine tenant deleted, want it kept")
			}
			if _, err := mgr.GetTenant(context.Background(), "seedretry"); err != nil {
				t.Errorf("GetTenant error = %v, want the tenant", err)
			}
		})
	}
}

func TestCreateTenant_SeedLeaderLossExhaustedRollsBack(t *testing.T) {
	mgr, engine, waits := newSeedRetryManager()
	loss := seedLeaderLoss(&qrdbservice.NotLeaderError{ShardID: 1})
	seeder := &scriptedSeeder{errs: []error{loss, loss, loss, loss, loss, loss}}
	mgr.SetRoleSeeder(seeder)

	_, err := mgr.CreateTenant(context.Background(), CreateTenantOptions{ID: "seedretry", Name: "Seed retry"})
	if err == nil {
		t.Fatal("CreateTenant error = nil, want the seed failure")
	}
	if seeder.calls != tenantSeedAttempts {
		t.Errorf("seed calls = %d, want %d", seeder.calls, tenantSeedAttempts)
	}
	if *waits != tenantSeedAttempts-1 {
		t.Errorf("waits = %d, want %d", *waits, tenantSeedAttempts-1)
	}
	if !engine.deleted {
		t.Error("engine tenant not deleted, want the rollback")
	}
	if !IsReplayUnsafe(err) {
		t.Errorf("IsReplayUnsafe(%v) = false, want true", err)
	}
}

// scriptedTenantStorage fails CreateTenant with its queued errors one call at
// a time, then writes through to the mock storage.
type scriptedTenantStorage struct {
	*mockTenantStorage
	errs  []error
	calls int
}

func (s *scriptedTenantStorage) CreateTenant(ctx context.Context, tenant *Tenant) error {
	s.calls++
	if len(s.errs) > 0 {
		err := s.errs[0]
		s.errs = s.errs[1:]
		return err
	}
	return s.mockTenantStorage.CreateTenant(ctx, tenant)
}

// scriptedDeleteEngine fails DeleteTenant with its queued errors one call at
// a time, then succeeds.
type scriptedDeleteEngine struct {
	*faultyEngine
	errs    []error
	deletes int
}

func (e *scriptedDeleteEngine) DeleteTenant(ctx context.Context, id string) error {
	e.deletes++
	e.deleted = true
	if len(e.errs) > 0 {
		err := e.errs[0]
		e.errs = e.errs[1:]
		return err
	}
	return nil
}

func recordLeaderLoss() error {
	return dberrors.Wrapf(&qrdbservice.NotLeaderError{ShardID: 1}, dberrors.ErrStorage, "storage.CreateTenant", "failed to create tenant")
}

func TestCreateTenant_RecordWriteLeaderLossIsRetried(t *testing.T) {
	mgr, engine, waits := newSeedRetryManager()
	store := &scriptedTenantStorage{mockTenantStorage: mgr.storage.(*mockTenantStorage), errs: []error{recordLeaderLoss()}}
	mgr.storage = store

	if _, err := mgr.CreateTenant(context.Background(), CreateTenantOptions{ID: "recordretry", Name: "Record retry"}); err != nil {
		t.Fatalf("CreateTenant error = %v, want nil", err)
	}
	if store.calls != 2 {
		t.Errorf("record writes = %d, want 2", store.calls)
	}
	if *waits != 1 {
		t.Errorf("waits = %d, want 1", *waits)
	}
	if engine.deleted {
		t.Error("engine tenant deleted, want it kept")
	}
}

func TestCreateTenant_RecordWriteLeaderLossExhaustedRollsBack(t *testing.T) {
	mgr, engine, _ := newSeedRetryManager()
	errs := make([]error, tenantSeedAttempts+1)
	for i := range errs {
		errs[i] = recordLeaderLoss()
	}
	store := &scriptedTenantStorage{mockTenantStorage: mgr.storage.(*mockTenantStorage), errs: errs}
	mgr.storage = store

	_, err := mgr.CreateTenant(context.Background(), CreateTenantOptions{ID: "recordretry", Name: "Record retry"})
	if err == nil {
		t.Fatal("CreateTenant error = nil, want the record write failure")
	}
	if !IsLeaderLoss(err) {
		t.Errorf("IsLeaderLoss(%v) = false, want true", err)
	}
	if store.calls != tenantSeedAttempts {
		t.Errorf("record writes = %d, want %d", store.calls, tenantSeedAttempts)
	}
	if !engine.deleted {
		t.Error("engine tenant not deleted, want the rollback")
	}
}

func TestCreateTenant_RollbackLeaderLossIsRetried(t *testing.T) {
	mgr, base, waits := newSeedRetryManager()
	engine := &scriptedDeleteEngine{faultyEngine: base, errs: []error{recordLeaderLoss()}}
	mgr.SetQRDBTenantProvisioner(engine)
	store := &scriptedTenantStorage{mockTenantStorage: mgr.storage.(*mockTenantStorage), errs: []error{errors.New("disk full")}}
	mgr.storage = store

	_, err := mgr.CreateTenant(context.Background(), CreateTenantOptions{ID: "rollbackretry", Name: "Rollback retry"})
	if err == nil {
		t.Fatal("CreateTenant error = nil, want the record write failure")
	}
	if store.calls != 1 {
		t.Errorf("record writes = %d, want 1 (a plain error is not retried)", store.calls)
	}
	if engine.deletes != 2 {
		t.Errorf("engine deletes = %d, want 2", engine.deletes)
	}
	if *waits != 1 {
		t.Errorf("waits = %d, want 1", *waits)
	}
	var rbErr *TenantRollbackError
	if errors.As(err, &rbErr) {
		t.Errorf("error %v is a *TenantRollbackError, want the rollback to have succeeded", err)
	}
}

// TestCreateTenant_RollbackRetriesOnLeaderChange proves the rollback of every
// step after the engine tenant's creation repeats an engine delete that met a
// leader election, and so ends clean.
func TestCreateTenant_RollbackRetriesOnLeaderChange(t *testing.T) {
	stepErr := errors.New("step refused")
	points := []struct {
		name  string
		setup func(m *DefaultTenantManager, e *faultyEngine, opts *CreateTenantOptions)
	}{
		{"quotas", func(_ *DefaultTenantManager, e *faultyEngine, opts *CreateTenantOptions) {
			e.quotasErr = stepErr
			opts.EngineQuotas = &qrdbsdk.Quotas{}
		}},
		{"entitlements", func(_ *DefaultTenantManager, e *faultyEngine, opts *CreateTenantOptions) {
			e.entitlementsErr = stepErr
			opts.EngineEntitlements = &qrdbsdk.Entitlements{}
		}},
		{"database_provision", func(m *DefaultTenantManager, _ *faultyEngine, _ *CreateTenantOptions) {
			m.SetProvisioner(faultyDBProvisioner{err: stepErr})
		}},
		{"dek", func(m *DefaultTenantManager, _ *faultyEngine, _ *CreateTenantOptions) {
			m.SetDEKProvisioner(faultyDEKProvisioner{err: stepErr})
		}},
		{"role_seed", func(m *DefaultTenantManager, _ *faultyEngine, _ *CreateTenantOptions) {
			m.SetRoleSeeder(failingRoleSeeder{err: stepErr})
		}},
		{"prompt_seed", func(m *DefaultTenantManager, _ *faultyEngine, _ *CreateTenantOptions) {
			m.SetPromptSeeder(failingPromptSeeder{err: stepErr})
		}},
	}
	for _, p := range points {
		t.Run(p.name, func(t *testing.T) {
			mgr, base, waits := newSeedRetryManager()
			engine := &scriptedDeleteEngine{faultyEngine: base, errs: []error{recordLeaderLoss()}}
			mgr.SetQRDBTenantProvisioner(engine)
			opts := CreateTenantOptions{ID: "rollbackretry", Name: "Rollback retry"}
			p.setup(mgr, base, &opts)

			_, err := mgr.CreateTenant(context.Background(), opts)
			if !errors.Is(err, stepErr) {
				t.Fatalf("CreateTenant error = %v, want it to wrap the step failure", err)
			}
			if engine.deletes != 2 {
				t.Errorf("engine deletes = %d, want 2", engine.deletes)
			}
			if *waits != 1 {
				t.Errorf("waits = %d, want 1", *waits)
			}
			var rbErr *TenantRollbackError
			if errors.As(err, &rbErr) {
				t.Errorf("error %v is a *TenantRollbackError, want the rollback to have succeeded", err)
			}
		})
	}
}

// TestCreateTenant_RollbackLeaderLossExhaustedIsReported proves an engine
// delete that never finds a leader ends the retry and is reported as a failed
// rollback.
func TestCreateTenant_RollbackLeaderLossExhaustedIsReported(t *testing.T) {
	mgr, base, _ := newSeedRetryManager()
	errs := make([]error, tenantSeedAttempts)
	for i := range errs {
		errs[i] = recordLeaderLoss()
	}
	engine := &scriptedDeleteEngine{faultyEngine: base, errs: errs}
	mgr.SetQRDBTenantProvisioner(engine)
	mgr.SetRoleSeeder(failingRoleSeeder{err: errors.New("role store refused")})

	_, err := mgr.CreateTenant(context.Background(), CreateTenantOptions{ID: "rollbackretry", Name: "Rollback retry"})
	if err == nil {
		t.Fatal("CreateTenant error = nil, want the seed failure")
	}
	if engine.deletes != tenantSeedAttempts {
		t.Errorf("engine deletes = %d, want %d", engine.deletes, tenantSeedAttempts)
	}
	var rbErr *TenantRollbackError
	if !errors.As(err, &rbErr) {
		t.Errorf("CreateTenant error = %v, want a *TenantRollbackError", err)
	}
	if !IsReplayUnsafe(err) {
		t.Errorf("IsReplayUnsafe(%v) = false, want true", err)
	}
}

// TestCreateTenant_RoleCleanupFailureAcrossRetries proves roles an earlier
// seed attempt could not remove are reported when the seed finally fails, and
// are no failure when a later attempt succeeds over them.
func TestCreateTenant_RoleCleanupFailureAcrossRetries(t *testing.T) {
	cleanupErr := errors.New("role delete refused")
	firstAttempt := &RoleSeedCleanupError{
		TenantID: "generated",
		Seed:     seedLeaderLoss(&qrdbservice.NotLeaderError{ShardID: 1}),
		Cleanup:  cleanupErr,
	}

	t.Run("later_attempt_fails", func(t *testing.T) {
		mgr, _, _ := newSeedRetryManager()
		seeder := &scriptedSeeder{errs: []error{firstAttempt, errors.New("role store refused")}}
		mgr.SetRoleSeeder(seeder)

		_, err := mgr.CreateTenant(context.Background(), CreateTenantOptions{Name: "Cleanup retry"})
		if err == nil {
			t.Fatal("CreateTenant error = nil, want the seed failure")
		}
		if seeder.calls != 2 {
			t.Errorf("seed calls = %d, want 2", seeder.calls)
		}
		var rbErr *TenantRollbackError
		if !errors.As(err, &rbErr) {
			t.Errorf("CreateTenant error = %v, want a *TenantRollbackError", err)
		}
		if !errors.Is(err, cleanupErr) {
			t.Errorf("CreateTenant error = %v, want it to wrap the cleanup failure", err)
		}
	})

	t.Run("later_attempt_succeeds", func(t *testing.T) {
		mgr, engine, _ := newSeedRetryManager()
		seeder := &scriptedSeeder{errs: []error{firstAttempt}}
		mgr.SetRoleSeeder(seeder)

		if _, err := mgr.CreateTenant(context.Background(), CreateTenantOptions{Name: "Cleanup retry"}); err != nil {
			t.Fatalf("CreateTenant error = %v, want nil", err)
		}
		if seeder.calls != 2 {
			t.Errorf("seed calls = %d, want 2", seeder.calls)
		}
		if engine.deleted {
			t.Error("engine tenant deleted, want it kept")
		}
	})
}

func TestCreateTenant_SeedLeaderLossOtherErrorNotRetried(t *testing.T) {
	mgr, engine, waits := newSeedRetryManager()
	seeder := &scriptedSeeder{errs: []error{errors.New("role store refused")}}
	mgr.SetRoleSeeder(seeder)

	_, err := mgr.CreateTenant(context.Background(), CreateTenantOptions{ID: "seedretry", Name: "Seed retry"})
	if err == nil {
		t.Fatal("CreateTenant error = nil, want the seed failure")
	}
	if seeder.calls != 1 {
		t.Errorf("seed calls = %d, want 1", seeder.calls)
	}
	if *waits != 0 {
		t.Errorf("waits = %d, want 0", *waits)
	}
	if !engine.deleted {
		t.Error("engine tenant not deleted, want the rollback")
	}
}

func TestCreateTenant_SeedLeaderLossPromptSeedIsRetried(t *testing.T) {
	mgr, engine, waits := newSeedRetryManager()
	seeder := &scriptedSeeder{errs: []error{seedLeaderLoss(&qrdbservice.NotLeaderError{ShardID: 1})}}
	mgr.SetPromptSeeder(seeder)

	if _, err := mgr.CreateTenant(context.Background(), CreateTenantOptions{ID: "seedretry", Name: "Seed retry"}); err != nil {
		t.Fatalf("CreateTenant error = %v, want the tenant", err)
	}
	if seeder.calls != 2 {
		t.Errorf("seed calls = %d, want 2", seeder.calls)
	}
	if *waits != 1 {
		t.Errorf("waits = %d, want 1", *waits)
	}
	if engine.deleted {
		t.Error("engine tenant deleted, want it kept")
	}
}

func TestSeedWithLeaderRetry_SeedLeaderLossStopsWhenContextEnds(t *testing.T) {
	mgr := newTestTenantManager()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	calls := 0
	loss := seedLeaderLoss(&qrdbservice.NotLeaderError{ShardID: 1})
	err := mgr.seedWithLeaderRetry(ctx, func(context.Context) error {
		calls++
		return loss
	})
	if !errors.Is(err, loss) {
		t.Errorf("seedWithLeaderRetry error = %v, want the seed error", err)
	}
	if calls != 1 {
		t.Errorf("seed calls = %d, want 1", calls)
	}
}

// ctxTenantStorage fails DeleteTenant with the context's error once the
// context has ended, as a storage call on a canceled request would.
type ctxTenantStorage struct {
	*mockTenantStorage
}

func (s ctxTenantStorage) DeleteTenant(ctx context.Context, id string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return s.mockTenantStorage.DeleteTenant(ctx, id)
}

func TestCreateTenant_SeedLeaderLossCanceledDuringWaitRollsBack(t *testing.T) {
	mgr, engine, _ := newSeedRetryManager()
	mgr.storage = ctxTenantStorage{mockTenantStorage: mgr.storage.(*mockTenantStorage)}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	mgr.seedRetryWait = func(ctx context.Context, _ time.Duration) error {
		cancel()
		return ctx.Err()
	}
	mgr.SetRoleSeeder(&scriptedSeeder{errs: []error{seedLeaderLoss(&qrdbservice.NotLeaderError{ShardID: 1})}})

	_, err := mgr.CreateTenant(ctx, CreateTenantOptions{ID: "seedcancel", Name: "Seed cancel"})
	if err == nil {
		t.Fatal("CreateTenant error = nil, want the seed failure")
	}
	var rbErr *TenantRollbackError
	if errors.As(err, &rbErr) {
		t.Errorf("CreateTenant error holds a rollback failure, want a clean rollback: %v", err)
	}
	if !engine.deleted {
		t.Error("engine tenant not deleted, want the rollback")
	}
	if _, getErr := mgr.GetTenant(context.Background(), "seedcancel"); getErr == nil {
		t.Error("tenant record still present, want it rolled back")
	}
}
