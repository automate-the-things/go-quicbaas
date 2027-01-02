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

package sdlc

import (
	"context"
	"errors"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
)

// putTestDelivery records a delivery for taskID that has been granted bonus
// review rounds.
func putTestDelivery(t *testing.T, store *Store, taskID string, bonus int) {
	t.Helper()
	delivery := &Delivery{TaskID: taskID, ProjectID: testProject, Attempt: 1, Branch: "b", ReviewRoundBonus: bonus}
	if err := store.PutDelivery(context.Background(), testTenant, delivery); err != nil {
		t.Fatalf("PutDelivery: %v", err)
	}
}

func TestExtendReviewRounds_BoundedAndAdditive(t *testing.T) {
	store := newTestStore(t)
	ctx := context.Background()
	putTestDelivery(t, store, testTask, 0)

	for want := 1; want <= MaxReviewRoundBonus; want++ {
		got, err := ExtendReviewRounds(ctx, store, testTenant, testTask)
		if err != nil {
			t.Fatalf("grant %d: %v", want, err)
		}
		if got != want {
			t.Fatalf("grant %d returned %d", want, got)
		}
	}

	_, err := ExtendReviewRounds(ctx, store, testTenant, testTask)
	var exhausted *ReviewRoundBudgetExhaustedError
	if !errors.As(err, &exhausted) || exhausted.TaskID != testTask || exhausted.Max != MaxReviewRoundBonus {
		t.Fatalf("grant past the maximum = %v, want a ReviewRoundBudgetExhaustedError", err)
	}
	if !errors.Is(err, ErrInvalidInput) {
		t.Errorf("grant past the maximum = %v, want ErrInvalidInput so every transport refuses it as the caller's", err)
	}
	held, err := store.GetDelivery(ctx, testTenant, testTask)
	if err != nil {
		t.Fatal(err)
	}
	if held.ReviewRoundBonus != MaxReviewRoundBonus {
		t.Errorf("stored bonus = %d, want %d", held.ReviewRoundBonus, MaxReviewRoundBonus)
	}
}

// racingGrant lets one other grant land between a caller's read and its write.
type racingGrant struct {
	*Store
	raced bool
}

func (r *racingGrant) UpdateDelivery(ctx context.Context, tenantID string, delivery *Delivery) error {
	if !r.raced {
		r.raced = true
		if _, err := ExtendReviewRounds(ctx, r.Store, tenantID, delivery.TaskID); err != nil {
			return err
		}
	}
	return r.Store.UpdateDelivery(ctx, tenantID, delivery)
}

func TestExtendReviewRounds_ConcurrentGrantsBothCount(t *testing.T) {
	store := newTestStore(t)
	ctx := context.Background()
	putTestDelivery(t, store, testTask, 0)

	got, err := ExtendReviewRounds(ctx, &racingGrant{Store: store}, testTenant, testTask)
	if err != nil {
		t.Fatalf("ExtendReviewRounds: %v", err)
	}
	if got != 2 {
		t.Fatalf("bonus = %d, want 2: both grants count", got)
	}
}

func TestExtendReviewRounds_APermanentConflictSurfaces(t *testing.T) {
	store := newTestStore(t)
	putTestDelivery(t, store, testTask, 0)
	if _, err := ExtendReviewRounds(context.Background(), &alwaysConflicts{Store: store}, testTenant, testTask); !errors.Is(err, ErrVersionConflict) {
		t.Fatalf("ExtendReviewRounds = %v, want ErrVersionConflict", err)
	}
}

func TestExtendReviewRounds_ATaskWithNoDeliveryIsRefused(t *testing.T) {
	if _, err := ExtendReviewRounds(context.Background(), newTestStore(t), testTenant, testTask); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("ExtendReviewRounds = %v, want ErrInvalidInput", err)
	}
}

func TestReleaseReviewRound_NeverFallsBelowZero(t *testing.T) {
	store := newTestStore(t)
	ctx := context.Background()
	putTestDelivery(t, store, testTask, 1)

	for range 2 {
		if err := releaseReviewRound(ctx, store, testTenant, testTask); err != nil {
			t.Fatalf("releaseReviewRound: %v", err)
		}
		held, err := store.GetDelivery(ctx, testTenant, testTask)
		if err != nil {
			t.Fatal(err)
		}
		if held.ReviewRoundBonus != 0 {
			t.Errorf("stored bonus = %d, want 0", held.ReviewRoundBonus)
		}
	}
}

// A grant that lands between the read and the write is kept.
func TestReleaseReviewRound_AConflictIsReapplied(t *testing.T) {
	store := newTestStore(t)
	ctx := context.Background()
	putTestDelivery(t, store, testTask, 2)

	if err := releaseReviewRound(ctx, &racingGrant{Store: store}, testTenant, testTask); err != nil {
		t.Fatalf("releaseReviewRound: %v", err)
	}
	held, err := store.GetDelivery(ctx, testTenant, testTask)
	if err != nil {
		t.Fatal(err)
	}
	if held.ReviewRoundBonus != 2 {
		t.Errorf("stored bonus = %d, want 2: one granted, one given back", held.ReviewRoundBonus)
	}

	if err := releaseReviewRound(ctx, &alwaysConflicts{Store: store}, testTenant, testTask); !errors.Is(err, ErrVersionConflict) {
		t.Errorf("releaseReviewRound = %v, want ErrVersionConflict", err)
	}
}

// The next attempt replaces the delivery whole, on whatever branch it works;
// the rounds a person granted the task are not the attempt's to drop.
func TestPutDelivery_KeepsTheGrantedReviewRounds(t *testing.T) {
	store := newTestStore(t)
	ctx := context.Background()
	putTestDelivery(t, store, testTask, 2)

	next := &Delivery{TaskID: testTask, ProjectID: testProject, Attempt: 2, Branch: "another"}
	if err := store.PutDelivery(ctx, testTenant, next); err != nil {
		t.Fatal(err)
	}
	held, err := store.GetDelivery(ctx, testTenant, testTask)
	if err != nil {
		t.Fatal(err)
	}
	if held.Attempt != 2 || held.ReviewRoundBonus != 2 {
		t.Fatalf("attempt %d holds a bonus of %d, want attempt 2 with 2", held.Attempt, held.ReviewRoundBonus)
	}
}

// A round given back after the caller read the record does not return with the
// caller's copy.
func TestPutDelivery_AReleasedRoundDoesNotReturn(t *testing.T) {
	store := newTestStore(t)
	ctx := context.Background()
	putTestDelivery(t, store, testTask, 2)
	read, err := store.GetDelivery(ctx, testTenant, testTask)
	if err != nil {
		t.Fatal(err)
	}
	stored, err := store.GetDelivery(ctx, testTenant, testTask)
	if err != nil {
		t.Fatal(err)
	}
	stored.ReviewRoundBonus--
	if err := store.UpdateDelivery(ctx, testTenant, stored); err != nil {
		t.Fatal(err)
	}

	if err := store.PutDelivery(ctx, testTenant, read); err != nil {
		t.Fatal(err)
	}
	held, err := store.GetDelivery(ctx, testTenant, testTask)
	if err != nil {
		t.Fatal(err)
	}
	if held.ReviewRoundBonus != 1 {
		t.Errorf("stored bonus = %d, want 1", held.ReviewRoundBonus)
	}
}

// The runner spends the granted round: a run whose binding allows one round
// gets a second one, and only one.
func TestRunnerRun_AGrantedRoundExtendsTheBudget(t *testing.T) {
	rig := newRunnerRig(t)
	ctx := context.Background()
	if err := rig.rebind(ctx, func(b *ProjectBinding) { b.MaxReviewRounds = 1 }); err != nil {
		t.Fatal(err)
	}
	putTestDelivery(t, rig.store, testTask, 1)
	// Nothing is loaded yet, as on a run resumed in redelegating.
	run := &runnerRun{runner: rig.runner, job: rig.job(t)}

	for round, want := range []orchestration.JobState{
		orchestration.JobStateExecuting, orchestration.JobStateExecuting, orchestration.JobStateEscalating,
	} {
		next, err := run.nextRound(ctx, "changes requested")
		if err != nil {
			t.Fatalf("round %d: %v", round+1, err)
		}
		if next != want {
			t.Fatalf("round %d answered %q, want %q", round+1, next, want)
		}
	}
}

// A delivery that cannot be read is not a task with no granted round.
func TestRunnerRun_AnUnreadableBonusIsAnError(t *testing.T) {
	rig := newRunnerRig(t)
	run := newRunnerRun(t, rig)
	run.delivery = nil
	unreadable := errors.New("the store is unreachable")
	rig.runner.hooks.deliveries = &unreadableDeliveries{Store: rig.store, err: unreadable}

	if _, err := run.nextRound(context.Background(), "changes requested"); !errors.Is(err, unreadable) {
		t.Fatalf("nextRound = %v, want the store's failure", err)
	}
}
