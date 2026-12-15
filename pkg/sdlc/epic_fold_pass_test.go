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
	"slices"
	"sort"
	"strings"
	"testing"
)

// passForge adds the open pull request listing to foldForge, so the fold
// pass can find members beside the epic pull request. Every other call still
// reaches foldForge, whose unset ForgeBackend panics on anything a fold must
// never do (rebase, force-push, open a pull request).
type passForge struct {
	*foldForge
	lists   int
	listErr error
}

func (f *passForge) ListOpenPullRequests(_ context.Context, _ RepoRef) ([]ForgePullRequest, error) {
	f.lists++
	if f.listErr != nil {
		return nil, f.listErr
	}
	var open []ForgePullRequest
	for _, pr := range f.pulls {
		if strings.EqualFold(pr.State, "open") && !pr.Merged {
			open = append(open, pr)
		}
	}
	// The forge lists in its own order; newest first exercises the pass's sort.
	sort.Slice(open, func(i, j int) bool { return open[i].Number > open[j].Number })
	return open, nil
}

// epicPassPulls is an epic pull request with two members beside it, one found
// by its branch and one by its Closes line, and four pull requests that are
// not members: another issue's branch, a fork carrying a member's branch
// name, a closed member and a draft of an unrelated issue.
func epicPassPulls() []ForgePullRequest {
	epic := foldEpic()
	epic.Body = "Closes #1\nCloses #2\n"
	byBranch := foldMember()
	byBody := ForgePullRequest{Number: 102, Title: "Mend the gear", State: "open", HeadRef: "lane/gear",
		HeadSHA: "def456", BaseRef: "main", HeadRepo: epicRepo, Body: "Fixes the gear.\n\nCloses #2"}
	other := ForgePullRequest{Number: 103, Title: "Other work", State: "open", HeadRef: "issue/9-other",
		HeadSHA: "aaa111", BaseRef: "main", HeadRepo: epicRepo, Body: "Closes #9"}
	fork := ForgePullRequest{Number: 104, Title: "Fork copy", State: "open", HeadRef: "issue/1-widget",
		HeadSHA: "bbb222", BaseRef: "main", HeadRepo: RepoRef{Owner: "stranger", Repo: epicRepo.Repo}, Body: "Closes #1"}
	closed := ForgePullRequest{Number: 105, Title: "Old try", State: "closed", HeadRef: "issue/1-old",
		HeadSHA: "ccc333", BaseRef: "main", HeadRepo: epicRepo}
	draft := ForgePullRequest{Number: 106, Title: "Draft", State: "open", Draft: true, HeadRef: "issue/12-draft",
		HeadSHA: "ddd444", BaseRef: "main", HeadRepo: epicRepo}
	return []ForgePullRequest{epic, byBranch, byBody, other, fork, closed, draft}
}

var epicPassMembers = []IssueRef{{Number: 1, Title: "Fix the widget"}, {Number: 2, Title: "Mend the gear"}}

// TestSF_TR_03_FoldEpicMembersFoldsEveryMemberBesideTheEpicInOnePass proves
// the row's acceptance: a member pull request found beside its epic pull
// request is folded into the epic branch and closed with a pointer in the
// same pass, and nothing else is touched. A second pass is a no-op.
func TestSF_TR_03_FoldEpicMembersFoldsEveryMemberBesideTheEpicInOnePass(t *testing.T) {
	ctx := context.Background()
	forge := &passForge{foldForge: newFoldForge(epicPassPulls()...)}
	merger := &fakeFoldMerger{target: foldEpicBranch, sha: "merged1234567"}
	epic := forge.pulls[40]

	got, err := FoldEpicMembers(ctx, forge, epicRepo, epic, epicPassMembers, merger)
	if err != nil {
		t.Fatalf("FoldEpicMembers: %v", err)
	}
	if len(got) != 2 || got[0].Member != 101 || got[1].Member != 102 {
		t.Fatalf("results = %+v, want #101 then #102", got)
	}
	for _, r := range got {
		if !r.Folded || r.Epic != 40 || r.Refusal != nil || r.NeedsFixLane {
			t.Fatalf("result = %+v, want folded into #40", r)
		}
	}
	branches := []string{merger.merged[0].Branch, merger.merged[1].Branch}
	if !slices.Equal(branches, []string{"issue/1-widget", "lane/gear"}) || merger.pushes != 2 {
		t.Fatalf("merged %v pushed %d, want issue/1-widget and lane/gear, two pushes", branches, merger.pushes)
	}
	if !slices.Equal(forge.closed, []int{101, 102}) {
		t.Fatalf("closed = %v, want [101 102]", forge.closed)
	}
	for _, n := range []int{101, 102} {
		if c := forge.comments[n]; len(c) != 1 || !strings.Contains(c[0], "#40") {
			t.Fatalf("comments on #%d = %v, want one pointer to #40", n, c)
		}
	}
	for _, n := range []int{40, 103, 104, 105, 106} {
		if len(forge.comments[n]) != 0 || slices.Contains(forge.closed, n) {
			t.Fatalf("pull request #%d was commented on or closed; it is not a member", n)
		}
	}

	again, err := FoldEpicMembers(ctx, forge, epicRepo, forge.pulls[40], epicPassMembers, merger)
	if err != nil {
		t.Fatalf("second FoldEpicMembers: %v", err)
	}
	if len(again) != 0 || len(merger.merged) != 2 || merger.pushes != 2 || len(forge.closed) != 2 {
		t.Fatalf("second pass = %+v (merges %d pushes %d closes %v), want a no-op",
			again, len(merger.merged), merger.pushes, forge.closed)
	}
}

// TestSF_TR_04_FoldEpicMembersConflictClosesNothingAndGoesOn: a member whose
// merge conflicts is not closed and asks for a fix lane; the pass still
// reaches the next member.
func TestSF_TR_04_FoldEpicMembersConflictClosesNothingAndGoesOn(t *testing.T) {
	forge := &passForge{foldForge: newFoldForge(epicPassPulls()...)}
	merger := &fakeFoldMerger{target: foldEpicBranch, refusal: &mergeRefusal{Reason: mergeRefusedConflict, Detail: "Conflicted: `pkg/widget.go`."}}

	got, err := FoldEpicMembers(context.Background(), forge, epicRepo, forge.pulls[40], epicPassMembers, merger)
	if err != nil {
		t.Fatalf("FoldEpicMembers: %v", err)
	}
	if len(got) != 2 || len(merger.merged) != 2 {
		t.Fatalf("results = %+v after %d merges, want both members tried", got, len(merger.merged))
	}
	for _, r := range got {
		if r.Folded || !r.NeedsFixLane || r.Refusal == nil {
			t.Fatalf("result = %+v, want refused with a fix lane", r)
		}
	}
	if merger.pushes != 0 || len(forge.comments) != 0 || len(forge.closed) != 0 {
		t.Fatalf("pushes %d comments %v closes %v, want none", merger.pushes, forge.comments, forge.closed)
	}
}

// TestSF_TR_03_FoldEpicMembersRefusals: a pass with no forge or no open epic
// pull request is refused; a pass with no members lists nothing; a listing
// error stops the pass before any write.
func TestSF_TR_03_FoldEpicMembersRefusals(t *testing.T) {
	ctx := context.Background()
	merger := &fakeFoldMerger{target: foldEpicBranch, sha: "merged1234567"}

	if _, err := FoldEpicMembers(ctx, nil, epicRepo, foldEpic(), epicPassMembers, merger); err == nil {
		t.Fatal("a pass with no forge was not refused")
	}
	closedEpic := foldEpic()
	closedEpic.State = "closed"
	forge := &passForge{foldForge: newFoldForge(epicPassPulls()...)}
	var invalid *InvalidInputError
	if _, err := FoldEpicMembers(ctx, forge, epicRepo, closedEpic, epicPassMembers, merger); !errors.As(err, &invalid) {
		t.Fatalf("closed epic: err = %v, want an InvalidInputError", err)
	}
	got, err := FoldEpicMembers(ctx, forge, epicRepo, foldEpic(), nil, merger)
	if err != nil || len(got) != 0 || forge.lists != 0 {
		t.Fatalf("no members: results %+v err %v lists %d, want nothing listed", got, err, forge.lists)
	}
	listErr := errors.New("forge down")
	forge.listErr = listErr
	if _, err := FoldEpicMembers(ctx, forge, epicRepo, foldEpic(), epicPassMembers, merger); !errors.Is(err, listErr) {
		t.Fatalf("list error: err = %v, want %v", err, listErr)
	}
	if len(merger.merged) != 0 || len(forge.closed) != 0 || len(forge.comments) != 0 {
		t.Fatal("a refused pass wrote something")
	}
}

func TestIssueBranchNumber(t *testing.T) {
	for _, tc := range []struct {
		branch string
		want   int
		ok     bool
	}{
		{"issue/1-widget", 1, true},
		{"issue/2362", 2362, true},
		{"issue/2362-epic-prs", 2362, true},
		{"issue/0-zero", 0, false},
		{"issue/07-lead", 0, false},
		{"issue/x-slug", 0, false},
		{"issue/", 0, false},
		{"lane/1-widget", 0, false},
		{"row/2362-epic", 0, false},
	} {
		got, ok := issueBranchNumber(tc.branch)
		if got != tc.want || ok != tc.ok {
			t.Errorf("issueBranchNumber(%q) = %d, %v; want %d, %v", tc.branch, got, ok, tc.want, tc.ok)
		}
	}
}
