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
	"testing"
	"time"
)

// claimAt takes a claim at a fixed clock and returns its fence.
func claimAt(t *testing.T, mgr *DefaultTenantManager, state, holder string, now time.Time) SelfRegistrationFence {
	t.Helper()
	got, err := mgr.ClaimSelfRegistration(context.Background(), selfRegClaimTenant, SelfRegistrationClaim{State: state, Holder: holder, Lease: time.Minute, Now: now})
	if err != nil {
		t.Fatalf("claim %s by %s: %v", state, holder, err)
	}
	return SelfRegistrationFenceOf(got)
}

func requireRegistrationHeldBy(t *testing.T, mgr *DefaultTenantManager, state, holder string) {
	t.Helper()
	stored, err := mgr.GetTenant(context.Background(), selfRegClaimTenant)
	if err != nil {
		t.Fatalf("GetTenant: %v", err)
	}
	if stored.SelfRegistration == nil || stored.SelfRegistration.State != state || stored.SelfRegistration.Holder != holder {
		t.Fatalf("stored registration %+v, want %s held by %s", stored.SelfRegistration, state, holder)
	}
}

func TestSelfRegistrationLeaseTakeoverFencesStaleFinisher(t *testing.T) {
	forEachClaimStore(t, func(t *testing.T, s selfRegistrationClaimTestStorage) {
		ctx := context.Background()
		seedSelfRegTenant(t, s, true)
		mgr := NewDefaultTenantManager(s)
		t0 := time.Now()

		// A finisher's lease lapses and a discard takes it over.
		staleFinish := claimAt(t, mgr, SelfRegistrationFinishing, "finisher-a", t0)
		discard := claimAt(t, mgr, SelfRegistrationDiscarding, "discard-b", t0.Add(2*time.Minute))

		// The stale finisher's finish aborts and writes nothing.
		_, err := mgr.FinishSelfRegistration(ctx, selfRegClaimTenant, staleFinish)
		requireClaimReason(t, err, SelfRegistrationClaimLost)
		requireRegistrationHeldBy(t, mgr, SelfRegistrationDiscarding, "discard-b")

		// The discard's lease lapses in turn and a finisher takes it over:
		// the stale discard aborts and removes nothing.
		finish := claimAt(t, mgr, SelfRegistrationFinishing, "finisher-c", t0.Add(4*time.Minute))
		err = mgr.DiscardSelfRegistration(ctx, selfRegClaimTenant, discard)
		requireClaimReason(t, err, SelfRegistrationClaimLost)
		requireRegistrationHeldBy(t, mgr, SelfRegistrationFinishing, "finisher-c")

		// The same holder's later claim moves the version on: its own
		// earlier fence is stale too.
		renewed := claimAt(t, mgr, SelfRegistrationFinishing, "finisher-c", t0.Add(4*time.Minute+time.Second))
		_, err = mgr.FinishSelfRegistration(ctx, selfRegClaimTenant, finish)
		requireClaimReason(t, err, SelfRegistrationClaimLost)

		// The live holder finishes.
		done, err := mgr.FinishSelfRegistration(ctx, selfRegClaimTenant, renewed)
		if err != nil {
			t.Fatalf("live finisher: %v", err)
		}
		if done.SelfRegistration != nil {
			t.Fatalf("finish left registration %+v", done.SelfRegistration)
		}
		stored, err := mgr.GetTenant(ctx, selfRegClaimTenant)
		if err != nil {
			t.Fatalf("GetTenant: %v", err)
		}
		if stored.SelfRegistration != nil {
			t.Fatalf("stored registration %+v after finish", stored.SelfRegistration)
		}

		// A finished registration refuses a late discard.
		err = mgr.DiscardSelfRegistration(ctx, selfRegClaimTenant, discard)
		requireClaimReason(t, err, SelfRegistrationClaimFinished)
		if _, err := mgr.GetTenant(ctx, selfRegClaimTenant); err != nil {
			t.Fatalf("finished tenant removed: %v", err)
		}
	})
}

func TestSelfRegistrationFencedDiscardRemovesTenant(t *testing.T) {
	forEachClaimStore(t, func(t *testing.T, s selfRegistrationClaimTestStorage) {
		ctx := context.Background()
		seedSelfRegTenant(t, s, true)
		mgr := NewDefaultTenantManager(s)

		fence := claimAt(t, mgr, SelfRegistrationDiscarding, "discard-a", time.Now())
		if err := mgr.DiscardSelfRegistration(ctx, selfRegClaimTenant, fence); err != nil {
			t.Fatalf("live discard: %v", err)
		}
		if _, err := mgr.GetTenant(ctx, selfRegClaimTenant); err == nil {
			t.Fatal("tenant still stored after its discard")
		}
	})
}

func TestSelfRegistrationCommitDiscardIsFencedAndRemovesNothing(t *testing.T) {
	forEachClaimStore(t, func(t *testing.T, s selfRegistrationClaimTestStorage) {
		ctx := context.Background()
		seedSelfRegTenant(t, s, true)
		mgr := NewDefaultTenantManager(s)

		// discard-a's lease lapsed and discard-b took the registration over.
		stale := claimAt(t, mgr, SelfRegistrationDiscarding, "discard-a", time.Now().Add(-2*time.Minute))
		live := claimAt(t, mgr, SelfRegistrationDiscarding, "discard-b", time.Now())

		err := mgr.CommitSelfRegistrationDiscard(ctx, selfRegClaimTenant, stale)
		requireClaimReason(t, err, SelfRegistrationClaimLost)
		requireRegistrationHeldBy(t, mgr, SelfRegistrationDiscarding, "discard-b")

		if err := mgr.CommitSelfRegistrationDiscard(ctx, selfRegClaimTenant, live); err != nil {
			t.Fatalf("live commit: %v", err)
		}
		got, err := mgr.GetTenant(ctx, selfRegClaimTenant)
		if err != nil {
			t.Fatalf("tenant removed by a commit that only records the discard: %v", err)
		}
		if got.SelfRegistration == nil || got.SelfRegistration.State != SelfRegistrationDiscarded {
			t.Fatalf("state after commit = %+v, want %s", got.SelfRegistration, SelfRegistrationDiscarded)
		}
	})
}

func TestSelfRegistrationCommittedDiscardRefusesFinish(t *testing.T) {
	now := time.Now()
	committed := &Tenant{ID: selfRegClaimTenant, SelfRegistration: &TenantSelfRegistration{
		State: SelfRegistrationDiscarded, Holder: "discard-a", LeaseUntil: now.Add(-time.Minute),
	}}

	// Lapsed or not, a committed discard is never taken by a finish.
	_, err := decideSelfRegistrationClaim(committed, SelfRegistrationClaim{State: SelfRegistrationFinishing, Holder: "finisher-b", Lease: time.Minute, Now: now})
	requireClaimReason(t, err, SelfRegistrationClaimHeld)

	// A discard that takes it over keeps it committed.
	next, err := decideSelfRegistrationClaim(committed, SelfRegistrationClaim{State: SelfRegistrationDiscarding, Holder: "discard-c", Lease: time.Minute, Now: now})
	if err != nil {
		t.Fatalf("discard takeover: %v", err)
	}
	if next.SelfRegistration.State != SelfRegistrationDiscarded || next.SelfRegistration.Holder != "discard-c" {
		t.Fatalf("takeover wrote %+v", next.SelfRegistration)
	}
}

// An UpdateTenant that runs between a claim and its finish keeps the claim:
// it writes the stored SelfRegistration, not one it read before the claim.
func TestSelfRegistrationUpdateTenantBetweenClaimAndFinish(t *testing.T) {
	forEachClaimStore(t, func(t *testing.T, s selfRegistrationClaimTestStorage) {
		ctx := context.Background()
		seedSelfRegTenant(t, s, true)
		mgr := NewDefaultTenantManager(s)

		fence := claimAt(t, mgr, SelfRegistrationFinishing, "finisher-a", time.Now())
		name := "renamed"
		if _, err := mgr.UpdateTenant(ctx, selfRegClaimTenant, UpdateTenantOptions{Name: &name}); err != nil {
			t.Fatalf("UpdateTenant: %v", err)
		}
		if _, err := mgr.FinishSelfRegistration(ctx, selfRegClaimTenant, fence); err != nil {
			t.Fatalf("finish after update: %v", err)
		}
		stored, err := s.GetTenant(ctx, selfRegClaimTenant)
		if err != nil {
			t.Fatalf("GetTenant: %v", err)
		}
		if stored.SelfRegistration != nil {
			t.Fatalf("finished tenant still holds %+v", stored.SelfRegistration)
		}
		if stored.Name != name {
			t.Fatalf("name %q, want %q", stored.Name, name)
		}
	})
}

// A storage UpdateTenant with a copy read before the finish cannot write the
// pending registration back: the finish stays committed.
func TestSelfRegistrationStaleUpdateTenantKeepsFinish(t *testing.T) {
	forEachClaimStore(t, func(t *testing.T, s selfRegistrationClaimTestStorage) {
		ctx := context.Background()
		seedSelfRegTenant(t, s, true)
		mgr := NewDefaultTenantManager(s)

		fence := claimAt(t, mgr, SelfRegistrationFinishing, "finisher-a", time.Now())
		stale, err := s.GetTenant(ctx, selfRegClaimTenant)
		if err != nil {
			t.Fatalf("GetTenant: %v", err)
		}
		if _, err := mgr.FinishSelfRegistration(ctx, selfRegClaimTenant, fence); err != nil {
			t.Fatalf("finish: %v", err)
		}
		if err := s.UpdateTenant(ctx, stale); err != nil {
			t.Fatalf("stale UpdateTenant: %v", err)
		}
		stored, err := s.GetTenant(ctx, selfRegClaimTenant)
		if err != nil {
			t.Fatalf("GetTenant: %v", err)
		}
		if stored.SelfRegistration != nil {
			t.Fatalf("stale update restored %+v", stored.SelfRegistration)
		}
		_, err = s.ClaimSelfRegistration(ctx, selfRegClaimTenant, SelfRegistrationClaim{State: SelfRegistrationDiscarding, Holder: "discard-b", Lease: time.Minute, Now: time.Now()})
		requireClaimReason(t, err, SelfRegistrationClaimFinished)
	})
}
