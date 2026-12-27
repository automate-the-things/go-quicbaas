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
	"testing"
	"time"

	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
)

// orderMove places an order to move session to host-b.
func (r *reviewRunnerRig) orderMove(session string) {
	r.t.Helper()
	if r.relocations == nil {
		store, err := orchestration.NewRelocationStore(orchestration.NewMemoryTaskKV())
		if err != nil {
			r.t.Fatal(err)
		}
		r.relocations = store
	}
	if _, err := r.relocations.Place(context.Background(), orchestration.PlacementMove{
		TenantID: testTenant, SpecName: "reviews", SpecGeneration: 1, Role: "review",
		WorkID: session, FromHost: "host-a", ToHost: "host-b",
	}, time.Hour); err != nil {
		r.t.Fatal(err)
	}
}

// A reviewer ordered elsewhere is closed and re-spawned there, strictly,
// before its first prompt, and the review is the moved session's.
func TestReviewRunner_AnOrderedReviewerMovesBeforeItsFirstPrompt(t *testing.T) {
	t.Parallel()
	rig := newReviewRunnerRig(t)
	rig.reviewerSays(reviewSaying("fine", ReviewCodeApprove))
	rig.orderMove("session-1")
	if err := rig.run(41); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(rig.agents.spawns) != 2 {
		t.Fatalf("spawns = %d, want the reviewer and its replacement", len(rig.agents.spawns))
	}
	if first := rig.agents.spawns[0]; first.HostAffinity != "" {
		t.Fatalf("first spawn affinity = %q, want none", first.HostAffinity)
	}
	if moved := rig.agents.spawns[1]; moved.HostAffinity != "host-b" || !moved.HostAffinityStrict {
		t.Fatalf("replacement affinity = %q strict=%v, want host-b strictly", moved.HostAffinity, moved.HostAffinityStrict)
	}
	if rig.agents.closedAtSpawn[1] != 1 {
		t.Fatal("the replacement was spawned beside the session it replaces")
	}
	if len(rig.agents.prompts) == 0 {
		t.Fatal("no reviewer was prompted")
	}
	for _, prompt := range rig.agents.prompts {
		if prompt.SessionID != "session-2" {
			t.Fatalf("prompted %s, want only the moved session", prompt.SessionID)
		}
	}
	if got := rig.auditDetails(orchestration.AuditSessionRelocated); len(got) != 1 {
		t.Fatalf("relocation audits = %q, want one", got)
	}
}

// A destination that refuses the reviewer costs the review nothing: it goes
// back without the ordered host and is judged there.
func TestReviewRunner_ARefusedMoveReviewsWhereItCan(t *testing.T) {
	t.Parallel()
	rig := newReviewRunnerRig(t)
	rig.reviewerSays(reviewSaying("fine", ReviewCodeApprove))
	rig.agents.refuseHost = "host-b"
	rig.orderMove("session-1")
	if err := rig.run(41); err != nil {
		t.Fatalf("Run: %v", err)
	}
	last := rig.agents.spawns[len(rig.agents.spawns)-1]
	if last.HostAffinity != "" || last.HostAffinityStrict {
		t.Fatalf("fallback affinity = %q strict=%v, want none", last.HostAffinity, last.HostAffinityStrict)
	}
	if len(rig.agents.prompts) == 0 {
		t.Fatal("no reviewer was prompted")
	}
	if got := rig.auditDetails(orchestration.AuditSessionRelocationFailed); len(got) != 1 {
		t.Fatalf("failure audits = %q, want one", got)
	}
}

// A seat an operator pinned to a host stays on it.
func TestReviewRunner_APinnedSeatIsNotMoved(t *testing.T) {
	t.Parallel()
	rig := newReviewRunnerRig(t)
	rig.rebind(func(b *ProjectBinding) { b.Reviewer.HostAffinity = "host-a" })
	rig.reviewerSays(reviewSaying("fine", ReviewCodeApprove))
	rig.orderMove("session-1")
	if err := rig.run(41); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(rig.agents.spawns) != 1 {
		t.Fatalf("spawns = %d, want the pinned reviewer only", len(rig.agents.spawns))
	}
}

// An order that arrives once the reviewer has had a turn is not taken: the
// conversation would be lost.
func TestReviewRunner_AReviewerIsNotMovedAfterItsFirstTurn(t *testing.T) {
	t.Parallel()
	rig := newReviewRunnerRig(t)
	store, err := orchestration.NewRelocationStore(orchestration.NewMemoryTaskKV())
	if err != nil {
		t.Fatal(err)
	}
	rig.relocations = store
	// The first reply declares no verdict, so the same session is asked again.
	rig.reviewerSaysInOrder("still thinking", reviewSaying("fine", ReviewCodeApprove))
	placed := false
	rig.agents.onPrompt = func(*orchestration.PromptSessionRequest) {
		if !placed {
			placed = true
			rig.orderMove("session-1")
		}
	}
	if err := rig.run(41); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(rig.agents.prompts) != 2 || len(rig.agents.spawns) != 1 {
		t.Fatalf("prompts = %d spawns = %d, want two turns of one session", len(rig.agents.prompts), len(rig.agents.spawns))
	}
	if order, err := store.Take(context.Background(), testTenant, "session-1"); err != nil || order == nil {
		t.Fatalf("Take = %+v, %v; want the order still untaken", order, err)
	}
}
