// Copyright (c) 2025 Jeremy Hahn
// Copyright (c) 2025 Automate The Things, LLC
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
)

const (
	updateMainBranch = "main"
	updateMainHead   = "0123456789abcdef0123456789abcdef01234567"
)

// updatePull is an open pull request of epicRepo whose head branch the
// factory owns.
func updatePull() ForgePullRequest {
	return ForgePullRequest{Number: 12, Title: "Fix the widget", State: "open", HeadRef: "issue/1-widget",
		HeadSHA: "abc123", BaseRef: updateMainBranch, HeadRepo: epicRepo, Mergeable: true}
}

// TestSF_TR_07_UpdateBehindBranchMergesMain: a behind branch takes main at
// its head by one merge into the head branch (never a rebase, SF-TR-07,
// SF-D-27), then one plain push; the result names the new head.
func TestSF_TR_07_UpdateBehindBranchMergesMain(t *testing.T) {
	pr := updatePull()
	merger := &fakeFoldMerger{target: pr.HeadRef, sha: "feedface"}
	got, err := UpdateBehindBranch(context.Background(), epicRepo, updateMainBranch, updateMainHead, pr, true, merger)
	if err != nil {
		t.Fatalf("UpdateBehindBranch: %v", err)
	}
	if len(merger.merged) != 1 {
		t.Fatalf("merges = %d, want 1", len(merger.merged))
	}
	src := merger.merged[0]
	if src.Branch != updateMainBranch || src.HeadSHA != updateMainHead || src.PullRequest != pr.Number {
		t.Errorf("merged %+v, want branch %q at %q for #%d", src, updateMainBranch, updateMainHead, pr.Number)
	}
	if merger.pushes != 1 {
		t.Errorf("pushes = %d, want 1", merger.pushes)
	}
	if !got.Updated || got.HeadSHA != "feedface" || got.PullRequest != pr.Number {
		t.Errorf("result = %+v, want Updated at feedface for #%d", got, pr.Number)
	}
	if got.Refusal != nil || got.NeedsFixLane {
		t.Errorf("result = %+v, want no refusal and no fix lane", got)
	}
}

// TestSF_TR_07_UpdateBehindBranchUpToDateIsNoOp: a branch that is not
// behind and merges cleanly needs no step: nothing is merged or pushed.
func TestSF_TR_07_UpdateBehindBranchUpToDateIsNoOp(t *testing.T) {
	pr := updatePull()
	merger := &fakeFoldMerger{target: pr.HeadRef, sha: "feedface"}
	got, err := UpdateBehindBranch(context.Background(), epicRepo, updateMainBranch, updateMainHead, pr, false, merger)
	if err != nil {
		t.Fatalf("UpdateBehindBranch: %v", err)
	}
	if len(merger.merged) != 0 || merger.pushes != 0 {
		t.Errorf("merges = %d, pushes = %d, want none", len(merger.merged), merger.pushes)
	}
	if got.Updated || got.HeadSHA != "" || got.Refusal != nil || got.NeedsFixLane {
		t.Errorf("result = %+v, want a not-Updated result", got)
	}
}

// TestSF_TR_04_UpdateBehindBranchConflictWakesFixLane: a conflict with main
// pushes nothing and asks for a fix lane on the head branch (SF-TR-04).
func TestSF_TR_04_UpdateBehindBranchConflictWakesFixLane(t *testing.T) {
	pr := updatePull()
	pr.Mergeable = false
	merger := &fakeFoldMerger{target: pr.HeadRef, refusal: &mergeRefusal{Reason: mergeRefusedConflict, Detail: "Conflicted: `a.go`."}}
	got, err := UpdateBehindBranch(context.Background(), epicRepo, updateMainBranch, updateMainHead, pr, false, merger)
	if err != nil {
		t.Fatalf("UpdateBehindBranch: %v", err)
	}
	if len(merger.merged) != 1 {
		t.Errorf("merges = %d, want 1", len(merger.merged))
	}
	if merger.pushes != 0 {
		t.Errorf("pushes = %d, want 0", merger.pushes)
	}
	if got.Updated || !got.NeedsFixLane {
		t.Errorf("result = %+v, want not Updated and NeedsFixLane", got)
	}
	if got.Refusal == nil || got.Refusal.Reason != string(mergeRefusedConflict) || got.Refusal.Detail != "Conflicted: `a.go`." {
		t.Errorf("refusal = %+v, want the conflict and its detail", got.Refusal)
	}
}

// TestSF_TR_07_UpdateBehindBranchRefusals: what the factory does not own or
// cannot name is refused before any write; a merge refused for a moved head,
// an unsigned or an attributed commit pushes nothing and wakes no fix lane.
func TestSF_TR_07_UpdateBehindBranchRefusals(t *testing.T) {
	invalid := []struct {
		name     string
		mainHead string
		target   string
		edit     func(*ForgePullRequest)
	}{
		{name: "empty main head", mainHead: "", target: "issue/1-widget"},
		{name: "merger off the head branch", mainHead: updateMainHead, target: "issue/2-other"},
		{name: "closed", mainHead: updateMainHead, target: "issue/1-widget", edit: func(p *ForgePullRequest) { p.State = "closed" }},
		{name: "merged", mainHead: updateMainHead, target: "issue/1-widget", edit: func(p *ForgePullRequest) { p.Merged = true }},
		{name: "fork", mainHead: updateMainHead, target: "issue/1-widget", edit: func(p *ForgePullRequest) { p.HeadRepo = RepoRef{Owner: "someone", Repo: "widgets"} }},
		{name: "empty head ref", mainHead: updateMainHead, target: "", edit: func(p *ForgePullRequest) { p.HeadRef = "" }},
	}
	for _, tc := range invalid {
		t.Run(tc.name, func(t *testing.T) {
			pr := updatePull()
			if tc.edit != nil {
				tc.edit(&pr)
			}
			merger := &fakeFoldMerger{target: tc.target, sha: "feedface"}
			got, err := UpdateBehindBranch(context.Background(), epicRepo, updateMainBranch, tc.mainHead, pr, true, merger)
			var invalidErr *InvalidInputError
			if !errors.As(err, &invalidErr) {
				t.Fatalf("err = %v (result %+v), want *InvalidInputError", err, got)
			}
			if len(merger.merged) != 0 || merger.pushes != 0 {
				t.Errorf("merges = %d, pushes = %d, want none", len(merger.merged), merger.pushes)
			}
		})
	}

	for _, reason := range []mergeRefusalReason{mergeRefusedHeadMoved, mergeRefusedUnsigned, mergeRefusedAttribution} {
		t.Run(string(reason), func(t *testing.T) {
			pr := updatePull()
			merger := &fakeFoldMerger{target: pr.HeadRef, refusal: &mergeRefusal{Reason: reason, Detail: "refused"}}
			got, err := UpdateBehindBranch(context.Background(), epicRepo, updateMainBranch, updateMainHead, pr, true, merger)
			if err != nil {
				t.Fatalf("UpdateBehindBranch: %v", err)
			}
			if merger.pushes != 0 {
				t.Errorf("pushes = %d, want 0", merger.pushes)
			}
			if got.Updated || got.NeedsFixLane {
				t.Errorf("result = %+v, want not Updated and no fix lane", got)
			}
			if got.Refusal == nil || got.Refusal.Reason != string(reason) {
				t.Errorf("refusal = %+v, want %s", got.Refusal, reason)
			}
		})
	}
}
