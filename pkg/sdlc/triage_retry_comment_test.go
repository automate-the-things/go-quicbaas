//go:build codec_json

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

package sdlc

import (
	"slices"
	"strings"
	"testing"
	"time"
)

// unusableTriageReply names an outcome and gives no evidence for it, so the
// runner sets it aside.
const unusableTriageReply = "SDLC-TRIAGE: not-actionable"

// triagePassAfter runs one more pass of first's runner over first's forge, so
// the counts it keeps carry over, and returns the rig that recorded the pass.
func triagePassAfter(t *testing.T, first *triageRig, reply string) *triageRig {
	t.Helper()
	next := newTriageRigOver(t, first)
	next.runner = first.runner
	next.answers(reply)
	if err := next.run(); err != nil {
		t.Fatalf("run: %v", err)
	}
	return next
}

// exhaustedTriageRig returns a rig whose runner has set two replies aside for
// one issue, and proves that the next pass skips it.
func exhaustedTriageRig(t *testing.T, number int) *triageRig {
	t.Helper()
	first := newTriageRig(t)
	first.forge.putIssue(number, "some issue")
	first.answers(unusableTriageReply)
	if err := first.run(); err != nil {
		t.Fatalf("first run: %v", err)
	}
	if !first.audited("sdlc:triage_unusable") {
		t.Fatal("the first reply is set aside")
	}
	if second := triagePassAfter(t, first, unusableTriageReply); !second.audited("sdlc:triage_unusable") {
		t.Fatal("the second pass still asks, and sets the reply aside")
	}
	third := triagePassAfter(t, first, unusableTriageReply)
	if third.audited("sdlc:triage_unusable") {
		t.Fatal("the third pass must not ask again")
	}
	if !third.audited("sdlc:triage_skipped") {
		t.Fatal("the third pass is skipped, and the skip is audited")
	}
	return first
}

// TestTriageRunner_NewCommentMakesAnExhaustedIssueEligibleAgain proves what
// the skip's audit text promises: an issue the runner stopped asking about is
// asked about again once somebody comments, at the same head (go-quicbaas#1688).
func TestTriageRunner_NewCommentMakesAnExhaustedIssueEligibleAgain(t *testing.T) {
	first := exhaustedTriageRig(t, 305)
	first.forge.putComment(305, "The encoder in pkg/codec is the one I mean.", time.Now())

	next := triagePassAfter(t, first, "This is a decision reserved for the owner.\n\nSDLC-TRIAGE: not-actionable")
	if details, ok := next.auditDetails("sdlc:triage_skipped"); ok {
		t.Fatalf("a new comment makes the issue eligible again, but it was skipped: %q", details)
	}
	if details, ok := next.auditDetails("sdlc:triage_verdict"); !ok || !strings.Contains(details, "issue=305") {
		t.Fatalf("the pass after the comment reaches a verdict on the issue, got %q", details)
	}
}

// TestTriageRunner_NewCommentGivesTwoTriesNotMore proves the bound survives
// the reset: a comment buys two more tries, not an unbounded number.
func TestTriageRunner_NewCommentGivesTwoTriesNotMore(t *testing.T) {
	first := exhaustedTriageRig(t, 306)
	first.forge.putComment(306, "The encoder in pkg/codec is the one I mean.", time.Now())

	for _, tries := range []string{"tries=1", "tries=2"} {
		pass := triagePassAfter(t, first, unusableTriageReply)
		if details, ok := pass.auditDetails("sdlc:triage_unusable"); !ok || !strings.Contains(details, tries+" ") {
			t.Fatalf("the pass asks and counts from the comment, want %s, got %q", tries, details)
		}
	}
	last := triagePassAfter(t, first, unusableTriageReply)
	if last.audited("sdlc:triage_unusable") {
		t.Fatal("two tries after the comment is the bound; the next pass must not ask")
	}
	if details, ok := last.auditDetails("sdlc:triage_skipped"); !ok || !strings.Contains(details, "issue=306") {
		t.Fatalf("the skip is audited with the issue, got %q", details)
	}
}

// TestTriageRun_UnusableKeyIgnoresTriagesOwnComment proves what the count is
// kept by: the issue, the head and the newest comment that is not triage's.
func TestTriageRun_UnusableKeyIgnoresTriagesOwnComment(t *testing.T) {
	at := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	person := ForgeComment{ID: 11, Body: "It is the second overload.", Created: at}
	triage := ForgeComment{ID: 12, Body: "Which overload?\n<!-- " + triageCommentMarker + " -->", Created: at.Add(time.Hour)}
	later := ForgeComment{ID: 13, Body: "Any news?", Created: at.Add(2 * time.Hour)}
	sameTime := ForgeComment{ID: 14, Body: "Same second.", Created: later.Created}

	key := func(number int, head string, comments ...ForgeComment) string {
		run := &triageRun{
			repo:        RepoRef{Owner: "acme", Repo: "api"},
			headSHA:     head,
			discussions: map[int][]ForgeComment{number: comments},
		}
		return run.unusableKey(ForgeIssue{Number: number})
	}

	silent := key(7, "head-a")
	if got := key(7, "head-a", triage); got != silent {
		t.Fatalf("triage's own comment alone is no comment: got %q, want %q", got, silent)
	}
	answered := key(7, "head-a", person)
	if answered == silent {
		t.Fatalf("a person's first comment changes the key, both are %q", answered)
	}
	if got := key(7, "head-a", person, triage); got != answered {
		t.Fatalf("a later comment of triage's leaves the key: got %q, want %q", got, answered)
	}
	again := key(7, "head-a", person, triage, later)
	if again == answered {
		t.Fatalf("a person's later comment changes the key, both are %q", again)
	}
	reversed := []ForgeComment{person, triage, later}
	slices.Reverse(reversed)
	if got := key(7, "head-a", reversed...); got != again {
		t.Fatalf("the creation time decides, not the order of the list: got %q, want %q", got, again)
	}
	if got, want := key(7, "head-a", later, sameTime), key(7, "head-a", sameTime); got != want {
		t.Fatalf("of two comments of one time the later in the list wins: got %q, want %q", got, want)
	}
	if got := key(8, "head-a", person); got == answered {
		t.Fatalf("another issue has another key, both are %q", got)
	}
	if got := key(7, "head-b", person); got == answered {
		t.Fatalf("another head has another key, both are %q", got)
	}
}
