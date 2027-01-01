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
	"testing"
	"time"

	dberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
)

// A retry whose takeover landed although a leader change hid its answer goes
// on with the creation, and keeps the engine token of the earlier attempt.
func TestCreateTenant_TakeOverCommittedUnseen(t *testing.T) {
	for name, interrupt := range map[string]string{"engine_unowned": "create", "engine_owned": "rename"} {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			mgr, engine, store := newHookedManager()
			now := time.Now()
			mgr.now = func() time.Time { return now }
			engine.errs[interrupt] = electionErrs()
			if _, err := mgr.CreateTenant(ctx, keepOpts()); !IsLeaderLoss(err) {
				t.Fatalf("interrupted CreateTenant error = %v, want a leader loss", err)
			}
			now = now.Add(tenantCreationLease + time.Second)

			store.afterSwap = loseOnce()
			tenant, err := mgr.CreateTenant(ctx, keepOpts())
			requireFinished(t, tenant, err)
			if !engine.live["keepid"] || engine.deletes != 0 {
				t.Fatal("the earlier attempt's engine tenant was not kept")
			}
		})
	}
}

// A deadline that the engine reports leaves the outcome of its create open,
// also while the creation's own context lives: the record stays, so the
// create that commits late is found again.
func TestCreateTenant_EngineDeadlineKeepsTheRecord(t *testing.T) {
	ctx := context.Background()
	mgr, engine, store := newResumableManager()
	now := time.Now()
	mgr.now = func() time.Time { return now }
	engine.errs["create"] = []error{context.DeadlineExceeded}

	_, err := mgr.CreateTenant(ctx, keepOpts())
	if !endedContext(err) {
		t.Fatalf("CreateTenant error = %v, want the engine's deadline", err)
	}
	stored := requireStoredState(t, store, "")
	if left := stored.Provisioning.LeaseUntil.Sub(now); left != tenantLateWriteGrace {
		t.Fatalf("lease left = %v, want %v for the late write", left, tenantLateWriteGrace)
	}

	// The create commits late; the same request finds it after the grace.
	engine.live["keepid"] = true
	engine.names["keepid"] = engineCreationName(stored.Provisioning.Engine)
	now = now.Add(tenantLateWriteGrace + time.Second)
	tenant, err := mgr.CreateTenant(ctx, keepOpts())
	requireFinished(t, tenant, err)
}

// finishHook returns the finishing swap's hook: swap runs at the swap that
// finds the contents made.
func finishHook(contents *loggedContents, swap func() error) func() error {
	seeded := false
	contents.on["seed"] = func() error { seeded = true; return nil }
	return func() error {
		if !seeded {
			return nil
		}
		seeded = false
		return swap()
	}
}

// A creation whose caller ends before its finishing swap commits is rolled
// back like any other cancelled step.
func TestCreateTenant_CancelledBeforeTheFinish(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	mgr, engine, store := newHookedManager()
	contents := logContents(mgr, store)
	hook := finishHook(contents, func() error { cancel(); return context.Canceled })
	store.beforeSwap = func(context.Context) error { return hook() }

	_, err := mgr.CreateTenant(ctx, keepOpts())
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("CreateTenant error = %v, want context.Canceled", err)
	}
	if _, err := mgr.TenantRecord(context.Background(), "keepid"); !dberrors.IsNotFound(err) {
		t.Fatalf("record lookup error = %v, want not found", err)
	}
	if want := []string{"prompts", "roles", "dek", "database", "engine"}; !slices.Equal(contents.steps, want) || engine.live["keepid"] {
		t.Fatalf("rollback steps = %q, want %q", contents.steps, want)
	}
}

// A finishing swap that committed is a success, although the caller's end hid
// its answer.
func TestCreateTenant_CancelledAfterTheFinish(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	mgr, engine, store := newHookedManager()
	contents := logContents(mgr, store)
	store.afterSwap = finishHook(contents, func() error { cancel(); return context.Canceled })

	tenant, err := mgr.CreateTenant(ctx, keepOpts())
	requireFinished(t, tenant, err)
	if _, err := mgr.GetTenant(context.Background(), "keepid"); err != nil || !engine.live["keepid"] || len(contents.steps) != 0 {
		t.Fatalf("GetTenant error = %v, steps = %q, want the finished tenant untouched", err, contents.steps)
	}
}

// A creation that another request has taken over when its caller ends is that
// request's: nothing of it is undone.
func TestCreateTenant_CancelledFinishOfALostCreation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	mgr, engine, store := newHookedManager()
	contents := logContents(mgr, store)
	hook := finishHook(contents, func() error {
		cancel()
		_, err := store.MemoryStorage.swapSelfRegistration(context.Background(), "keepid",
			func(*Tenant) error { return nil },
			func(t Tenant) Tenant {
				p := *t.Provisioning
				p.Attempt = "another"
				t.Provisioning = &p
				return t
			})
		return errors.Join(context.Canceled, err)
	})
	store.beforeSwap = func(context.Context) error { return hook() }

	_, err := mgr.CreateTenant(ctx, keepOpts())
	requireUnfinishedCreation(t, err)
	if got := requireStoredState(t, store, ""); got.Provisioning.Attempt != "another" || !engine.live["keepid"] || len(contents.steps) != 0 {
		t.Fatalf("record = %+v, steps = %q, want the other request's creation untouched", got.Provisioning, contents.steps)
	}
}

// A rollback that cannot remove one content stops there: the later steps
// remove the key and the database that the failed one needs. The engine tenant
// and the record stay for a DELETE, which finishes the removal.
func TestCreateTenant_FailedUndoStepKeepsTheRecord(t *testing.T) {
	ctx := context.Background()
	refused, down := errors.New("seed refused"), errors.New("store down")
	steps := []string{"prompts", "roles", "dek", "database"}
	for i, failing := range steps {
		t.Run(failing, func(t *testing.T) {
			mgr, engine, store := newResumableManager()
			contents := logContents(mgr, store)
			contents.on["seed"] = func() error { return refused }
			contents.on[failing] = func() error { return down }

			_, err := mgr.CreateTenant(ctx, keepOpts())
			var rollback *TenantRollbackError
			if !errors.Is(err, refused) || !errors.Is(err, down) || !errors.As(err, &rollback) {
				t.Fatalf("CreateTenant error = %v, want the seed's with a *TenantRollbackError", err)
			}
			if want := steps[:i+1]; !slices.Equal(contents.steps, want) {
				t.Fatalf("rollback steps = %q, want %q", contents.steps, want)
			}
			stored := requireStoredState(t, store, TenantProvisioningRollingBack)
			if !engine.live["keepid"] || stored.Provisioning.LeaseUntil.After(time.Now()) {
				t.Fatalf("mark = %+v, engine live = %v; want the engine tenant kept and the lease given up", stored.Provisioning, engine.live["keepid"])
			}

			contents.on = map[string]func() error{failing: func() error {
				if i < 2 && slices.Contains(contents.steps, "dek") {
					return errors.New("the store cannot be read without its key")
				}
				return nil
			}}
			if err := mgr.DeleteTenant(ctx, "keepid"); err != nil {
				t.Fatalf("DeleteTenant error = %v", err)
			}
			requireNothingLeft(t, store, engine)
		})
	}
}
