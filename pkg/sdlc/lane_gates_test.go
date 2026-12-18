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
	"errors"
	"testing"
)

var lgRepo = RepoRef{Owner: "acme", Repo: "widgets"}

// TestSF_LN_02_EpicCheck: a row whose epic has an open PR from the epic
// branch of the repository itself launches on that PR's head branch; every
// other row launches on its own branch.
func TestSF_LN_02_EpicCheck(t *testing.T) {
	const rowBranch = "issue/41-row-work"
	epic := &IssueRef{Number: 40, Title: "Lane gates"}
	epicHead, err := EpicBranch(*epic)
	if err != nil {
		t.Fatalf("EpicBranch: %v", err)
	}
	open := ForgePullRequest{Number: 7, State: "open", HeadRef: epicHead, HeadRepo: lgRepo}
	fork := open
	fork.Number = 8
	fork.HeadRepo = RepoRef{Owner: "someone", Repo: "widgets"}
	merged := open
	merged.Number = 9
	merged.State = "closed"
	merged.Merged = true
	other := ForgePullRequest{Number: 10, State: "open", HeadRef: "issue/99-other", HeadRepo: lgRepo}

	tests := []struct {
		name  string
		epic  *IssueRef
		pulls []ForgePullRequest
		want  string
	}{
		{name: "no epic", epic: nil, pulls: []ForgePullRequest{open}, want: rowBranch},
		{name: "epic without PR", epic: epic, pulls: []ForgePullRequest{other}, want: rowBranch},
		{name: "epic with open PR", epic: epic, pulls: []ForgePullRequest{other, open}, want: epicHead},
		{name: "fork PR same name", epic: epic, pulls: []ForgePullRequest{fork}, want: rowBranch},
		{name: "merged epic PR", epic: epic, pulls: []ForgePullRequest{merged}, want: rowBranch},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := laneLaunchBranch(lgRepo, tc.epic, rowBranch, tc.pulls)
			if err != nil {
				t.Fatalf("laneLaunchBranch: %v", err)
			}
			if got != tc.want {
				t.Fatalf("branch = %q, want %q", got, tc.want)
			}
		})
	}

	t.Run("unnamed epic refused", func(t *testing.T) {
		_, err := laneLaunchBranch(lgRepo, &IssueRef{Number: 0}, rowBranch, nil)
		var invalid *InvalidInputError
		if !errors.As(err, &invalid) {
			t.Fatalf("err = %v, want *InvalidInputError", err)
		}
	})
}

// TestSF_LN_02_EpicCheckSurvivesARename: the epic's open pull request is
// found by the epic's issue number in its head branch, never by the slug of
// the epic's current title, so a renamed epic keeps its pull request.
func TestSF_LN_02_EpicCheckSurvivesARename(t *testing.T) {
	const rowBranch = "issue/41-row-work"
	epic := &IssueRef{Number: 40, Title: "Lane gates, renamed"}
	pr := func(n int, head string, repo RepoRef) ForgePullRequest {
		return ForgePullRequest{Number: n, State: "open", HeadRef: head, HeadRepo: repo}
	}
	fork := RepoRef{Owner: "someone", Repo: "widgets"}

	tests := []struct {
		name  string
		pulls []ForgePullRequest
		want  string
	}{
		{name: "old slug", pulls: []ForgePullRequest{pr(7, "issue/40-lane-gates", lgRepo)}, want: "issue/40-lane-gates"},
		{name: "bare number", pulls: []ForgePullRequest{pr(7, "issue/40", lgRepo)}, want: "issue/40"},
		{name: "longer number", pulls: []ForgePullRequest{pr(7, "issue/400-x", lgRepo)}, want: rowBranch},
		{name: "leading zero", pulls: []ForgePullRequest{pr(7, "issue/040-x", lgRepo)}, want: rowBranch},
		{name: "fork", pulls: []ForgePullRequest{pr(7, "issue/40-lane-gates", fork)}, want: rowBranch},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := laneLaunchBranch(lgRepo, epic, rowBranch, tc.pulls)
			if err != nil {
				t.Fatalf("laneLaunchBranch: %v", err)
			}
			if got != tc.want {
				t.Fatalf("branch = %q, want %q", got, tc.want)
			}
		})
	}

	t.Run("two open epic PRs refused", func(t *testing.T) {
		pulls := []ForgePullRequest{pr(7, "issue/40-a", lgRepo), pr(8, "issue/40-b", lgRepo)}
		_, err := laneLaunchBranch(lgRepo, epic, rowBranch, pulls)
		var invalid *InvalidInputError
		if !errors.As(err, &invalid) {
			t.Fatalf("err = %v, want *InvalidInputError", err)
		}
	})
}

// lgOpenPRs is n open, non-draft pull requests in lgRepo.
func lgOpenPRs(n int) []ForgePullRequest {
	pulls := make([]ForgePullRequest, 0, n)
	for i := 1; i <= n; i++ {
		pulls = append(pulls, ForgePullRequest{Number: i, State: "open", HeadRepo: lgRepo})
	}
	return pulls
}

// TestSF_LN_03_OpenPRCapGate: the launch gate admits a lane below the cap,
// admits it with a draft hold at the cap, counts no drafts, and refuses
// every lane on an invalid cap with the policy's *InvalidInputError.
func TestSF_LN_03_OpenPRCapGate(t *testing.T) {
	green := BaseState{Branch: "main", CI: CISuccess}
	drafts := lgOpenPRs(3)
	for i := range drafts {
		drafts[i].Draft = true
	}
	tests := []struct {
		name      string
		limit     int
		pulls     []ForgePullRequest
		holdDraft bool
	}{
		{name: "below cap", limit: 3, pulls: lgOpenPRs(2), holdDraft: false},
		{name: "at cap", limit: 3, pulls: lgOpenPRs(3), holdDraft: true},
		{name: "drafts not counted", limit: 3, pulls: append(lgOpenPRs(2), drafts...), holdDraft: false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := laneLaunchGate(green, nil, OpenPRCapPolicy{Cap: tc.limit}, tc.pulls)
			if err != nil {
				t.Fatalf("laneLaunchGate: %v", err)
			}
			if !got.admit {
				t.Fatalf("admit = false (%s), want true", got.reason)
			}
			if got.holdDraft != tc.holdDraft {
				t.Fatalf("holdDraft = %v, want %v", got.holdDraft, tc.holdDraft)
			}
			if tc.holdDraft && got.reason == "" {
				t.Fatal("a draft hold carries no reason")
			}
		})
	}

	t.Run("cap 0 refused", func(t *testing.T) {
		got, err := laneLaunchGate(green, nil, OpenPRCapPolicy{Cap: 0}, nil)
		var invalid *InvalidInputError
		if !errors.As(err, &invalid) || invalid.Field != "open_pr_cap" {
			t.Fatalf("err = %v, want *InvalidInputError on open_pr_cap", err)
		}
		if got.admit {
			t.Fatal("admit = true on an invalid cap, want refused")
		}
		if got.reason != err.Error() {
			t.Fatalf("reason = %q, want %q", got.reason, err.Error())
		}
	})
}

// TestSF_LN_02_RedMainAdmitsOnlyMainFix: while main is red only a main-fix
// lane is admitted; a green or pending main admits every lane.
func TestSF_LN_02_RedMainAdmitsOnlyMainFix(t *testing.T) {
	red := BaseState{Branch: "main", CI: CIFailure}
	tests := []struct {
		name   string
		base   BaseState
		labels []string
		admit  bool
	}{
		{name: "red refuses feature", base: red, labels: []string{"feature"}, admit: false},
		{name: "red admits main-fix", base: red, labels: []string{"feature", " Main-Fix "}, admit: true},
		{name: "green admits all", base: BaseState{Branch: "main", CI: CISuccess}, labels: []string{"feature"}, admit: true},
		{name: "pending is not red", base: BaseState{Branch: "main", CI: CIPending}, labels: []string{"feature"}, admit: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := laneLaunchGate(tc.base, tc.labels, OpenPRCapPolicy{Cap: 5}, lgOpenPRs(1))
			if err != nil {
				t.Fatalf("laneLaunchGate: %v", err)
			}
			if got.admit != tc.admit {
				t.Fatalf("admit = %v (%s), want %v", got.admit, got.reason, tc.admit)
			}
			if got.holdDraft {
				t.Fatal("holdDraft = true below the cap")
			}
			want := ""
			if !tc.admit {
				want = "base branch main is red: only a lane labelled main-fix is admitted"
			}
			if got.reason != want {
				t.Fatalf("reason = %q, want %q", got.reason, want)
			}
		})
	}
}

// TestSF_LN_02_RedMainBeforeOpenPRCap: at the open-PR cap a red main still
// refuses an ordinary feature lane (the draft hold never admits it), and a
// main-fix lane is admitted with the draft hold set.
func TestSF_LN_02_RedMainBeforeOpenPRCap(t *testing.T) {
	red := BaseState{Branch: "main", CI: CIFailure}
	capPolicy := OpenPRCapPolicy{Cap: 3}
	atCap := lgOpenPRs(3)

	t.Run("feature refused at cap", func(t *testing.T) {
		got, err := laneLaunchGate(red, []string{"feature"}, capPolicy, atCap)
		if err != nil {
			t.Fatalf("laneLaunchGate: %v", err)
		}
		if got.admit {
			t.Fatalf("admit = true (%s), want refused on a red main", got.reason)
		}
		if got.holdDraft {
			t.Fatal("holdDraft = true on a refused lane")
		}
		want := "base branch main is red: only a lane labelled main-fix is admitted"
		if got.reason != want {
			t.Fatalf("reason = %q, want %q", got.reason, want)
		}
	})

	t.Run("main-fix admitted with draft hold at cap", func(t *testing.T) {
		got, err := laneLaunchGate(red, []string{"main-fix"}, capPolicy, atCap)
		if err != nil {
			t.Fatalf("laneLaunchGate: %v", err)
		}
		if !got.admit {
			t.Fatalf("admit = false (%s), want a main-fix lane admitted", got.reason)
		}
		if !got.holdDraft {
			t.Fatal("holdDraft = false at the cap, want true")
		}
		if got.reason == "" {
			t.Fatal("a draft hold carries no reason")
		}
	})
}
