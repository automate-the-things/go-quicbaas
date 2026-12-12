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
	"context"
	"errors"
	"strconv"
	"strings"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
)

// =============================================================================
// Folding a stray member pull request into its epic (#2362 S2, SF-TR-03)
// =============================================================================
//
// The owner's answer to plan Q3 is (b): a member pull request found beside
// its epic is folded by a signed no-fast-forward merge of its branch into the
// epic branch, then closed (never merged) with a pointer to the epic.

const (
	foldEpicBranch   = "issue/2362-epic-prs"
	foldMemberBranch = "issue/2370-widget"
	foldMemberSHA    = "abc123"
)

// foldForge answers only the calls FoldMemberPR may make: any other call
// reaches the nil embedded ForgeBackend and panics, which proves the fold
// never merges a pull request through the forge.
type foldForge struct {
	ForgeBackend
	pulls    map[int]*ForgePullRequest
	comments map[int][]ForgeComment
	posted   []int
	closed   []int
	log      *[]string
}

func (f *foldForge) GetPullRequest(_ context.Context, _ RepoRef, number int) (*ForgePullRequest, error) {
	pr, ok := f.pulls[number]
	if !ok {
		return nil, errors.New("no such pull request")
	}
	clone := *pr
	return &clone, nil
}

func (f *foldForge) ListPullRequestComments(_ context.Context, _ RepoRef, number int) ([]ForgeComment, error) {
	return append([]ForgeComment(nil), f.comments[number]...), nil
}

func (f *foldForge) CommentOnPullRequest(_ context.Context, _ RepoRef, number int, body string) (*ForgeComment, error) {
	*f.log = append(*f.log, "comment #"+strconv.Itoa(number))
	f.posted = append(f.posted, number)
	comment := ForgeComment{Body: body}
	f.comments[number] = append(f.comments[number], comment)
	return &comment, nil
}

func (f *foldForge) ClosePullRequest(_ context.Context, _ RepoRef, number int) error {
	*f.log = append(*f.log, "close #"+strconv.Itoa(number))
	f.closed = append(f.closed, number)
	if pr, ok := f.pulls[number]; ok {
		pr.State = "closed"
	}
	return nil
}

// fakeFoldGit records the merges and pushes the fold asks for.
type fakeFoldGit struct {
	merges   []branchMergeHead
	pushes   []string
	refusal  *mergeRefusal
	mergeErr error
	pushErr  error
	log      *[]string
}

func (g *fakeFoldGit) merge(head branchMergeHead) (string, *mergeRefusal, error) {
	*g.log = append(*g.log, "merge "+head.Branch)
	g.merges = append(g.merges, head)
	if g.mergeErr != nil || g.refusal != nil {
		return "", g.refusal, g.mergeErr
	}
	return "merged1", nil, nil
}

func (g *fakeFoldGit) push(branch string) (string, error) {
	*g.log = append(*g.log, "push "+branch)
	g.pushes = append(g.pushes, branch)
	if g.pushErr != nil {
		return "", g.pushErr
	}
	return "pushed1", nil
}

func (g *fakeFoldGit) calls() int { return len(g.merges) + len(g.pushes) }

// newFoldFixture is an open epic #10 on the epic branch and an open member
// #7 beside it, both from the project's own repository.
func newFoldFixture() (*foldForge, *fakeFoldGit, *[]string) {
	log := &[]string{}
	forge := &foldForge{
		pulls: map[int]*ForgePullRequest{
			10: {Number: 10, Title: "Epic: PRs", State: "open", HeadRef: foldEpicBranch, HeadSHA: "epic0", BaseRef: "main", HeadRepo: epicRepo},
			7:  {Number: 7, Title: "  Fix the widget\n", State: "open", HeadRef: foldMemberBranch, HeadSHA: foldMemberSHA, BaseRef: "main", HeadRepo: epicRepo},
		},
		comments: map[int][]ForgeComment{},
		log:      log,
	}
	return forge, &fakeFoldGit{log: log}, log
}

func foldPointerMarker(epic int) string {
	return "<!-- quicbaas-sdlc:epic-fold epic=" + strconv.Itoa(epic) + " -->"
}

// TestSF_TR_03_FoldMergesSignedNoFastForward drives the real folder over
// the scripted container: the member's head is merged with a signed
// --no-ff merge and the epic branch is pushed plainly, and nothing rewrites
// history.
func TestSF_TR_03_FoldMergesSignedNoFastForward(t *testing.T) {
	git := &scriptedGit{answers: map[string]*orchestration.ExecResult{
		"rev-parse FETCH_HEAD":                   {Stdout: foldMemberSHA + "\n"},
		"rev-parse HEAD":                         {Stdout: "merged1\n"},
		"rev-parse refs/heads/" + foldEpicBranch: {Stdout: "merged1\n"},
	}}
	merger := signingScriptedMerger(git)
	forge, _, _ := newFoldFixture()
	result, err := FoldMemberPR(context.Background(), forge, epicRepo, &containerEpicFolder{merger: merger},
		FoldMemberInput{Epic: 10, Member: 7})
	if err != nil {
		t.Fatalf("fold: %v", err)
	}
	if !result.Folded || result.EpicHead != "merged1" {
		t.Fatalf("result = %+v, want folded at merged1", result)
	}
	mergeLine := "merge --no-ff --no-edit -m Merge #7: Fix the widget " + foldMemberSHA
	found := false
	for i, args := range git.ran {
		if strings.Join(args, " ") != mergeLine {
			continue
		}
		found = true
		if !strings.Contains(strings.Join(git.specs[i].Cmd, " "), "commit.gpgsign=true") {
			t.Fatalf("the merge was not signed: %v", git.specs[i].Cmd)
		}
	}
	if !found {
		t.Fatalf("no %q in %v", mergeLine, git.ran)
	}
	if !git.ranLine("push origin " + foldEpicBranch) {
		t.Fatalf("the epic branch was not pushed: %v", git.ran)
	}
	for _, forbidden := range []string{"rebase", "cherry-pick", "reset", "merge --squash", "merge --ff-only",
		"push --force", "push -f", "commit --amend"} {
		if git.ranLine(forbidden) {
			t.Fatalf("the fold ran %q", forbidden)
		}
	}
}

func TestSF_TR_03_FoldConflictClosesNothingAndWakesAFixLane(t *testing.T) {
	forge, git, _ := newFoldFixture()
	git.refusal = &mergeRefusal{Reason: mergeRefusedConflict, Detail: "pkg/widget.go conflicts"}
	result, err := FoldMemberPR(context.Background(), forge, epicRepo, git, FoldMemberInput{Epic: 10, Member: 7})
	if err != nil {
		t.Fatalf("fold: %v", err)
	}
	if result.Folded || result.FoldRefusal != "conflict" || !result.WakeFixLane ||
		!strings.Contains(result.Detail, "pkg/widget.go") {
		t.Fatalf("result = %+v, want a conflict that wakes a fix lane", result)
	}
	if len(git.pushes) != 0 || len(forge.posted) != 0 || len(forge.closed) != 0 {
		t.Fatalf("a conflicted fold wrote: pushes %v comments %v closes %v", git.pushes, forge.posted, forge.closed)
	}
}

func TestEpicFold_OneCallFoldsClosesAndPoints(t *testing.T) {
	forge, git, log := newFoldFixture()
	result, err := FoldMemberPR(context.Background(), forge, epicRepo, git, FoldMemberInput{Epic: 10, Member: 7})
	if err != nil {
		t.Fatalf("fold: %v", err)
	}
	want := []string{"merge " + foldMemberBranch, "push " + foldEpicBranch, "comment #7", "close #7"}
	if strings.Join(*log, "|") != strings.Join(want, "|") {
		t.Fatalf("calls = %v, want %v", *log, want)
	}
	head := git.merges[0]
	if head.Branch != foldMemberBranch || head.HeadSHA != foldMemberSHA || head.Message != "Merge #7: Fix the widget" {
		t.Fatalf("merge head = %+v", head)
	}
	body := forge.comments[7][0].Body
	for _, wantText := range []string{"#10", foldEpicBranch, foldPointerMarker(10)} {
		if !strings.Contains(body, wantText) {
			t.Fatalf("pointer %q does not carry %q", body, wantText)
		}
	}
	if !result.Folded || result.AlreadyFolded || result.EpicHead != "pushed1" {
		t.Fatalf("result = %+v, want folded at the pushed head", result)
	}
	if len(forge.comments[10]) != 0 || forge.pulls[10].State != "open" {
		t.Fatal("the epic pull request was commented on or closed")
	}
}

func TestEpicFold_SecondCallIsANoOp(t *testing.T) {
	forge, git, _ := newFoldFixture()
	in := FoldMemberInput{Epic: 10, Member: 7}
	if _, err := FoldMemberPR(context.Background(), forge, epicRepo, git, in); err != nil {
		t.Fatalf("first fold: %v", err)
	}
	again := &fakeFoldGit{log: git.log}
	result, err := FoldMemberPR(context.Background(), forge, epicRepo, again, in)
	if err != nil {
		t.Fatalf("second fold: %v", err)
	}
	if !result.AlreadyFolded || result.Folded {
		t.Fatalf("result = %+v, want already folded", result)
	}
	if again.calls() != 0 || len(forge.posted) != 1 || len(forge.closed) != 1 {
		t.Fatalf("the second call acted: git %d, comments %v, closes %v", again.calls(), forge.posted, forge.closed)
	}
}

func TestEpicFold_RetryPostsThePointerOnce(t *testing.T) {
	forge, git, _ := newFoldFixture()
	forge.comments[7] = []ForgeComment{{Body: "Folded.\n" + foldPointerMarker(10) + "\n"}}
	result, err := FoldMemberPR(context.Background(), forge, epicRepo, git, FoldMemberInput{Epic: 10, Member: 7})
	if err != nil {
		t.Fatalf("fold: %v", err)
	}
	if !result.Folded || len(git.merges) != 1 || len(git.pushes) != 1 {
		t.Fatalf("result = %+v, merges %d, pushes %d", result, len(git.merges), len(git.pushes))
	}
	if len(forge.posted) != 0 || len(forge.closed) != 1 || forge.closed[0] != 7 {
		t.Fatalf("comments %v closes %v, want no second pointer and the member closed", forge.posted, forge.closed)
	}
}

func TestEpicFold_OtherRefusalsCloseNothing(t *testing.T) {
	for _, reason := range []mergeRefusalReason{mergeRefusedHeadMoved, mergeRefusedUnsigned, mergeRefusedAttribution} {
		t.Run(string(reason), func(t *testing.T) {
			forge, git, _ := newFoldFixture()
			git.refusal = &mergeRefusal{Reason: reason, Detail: "why"}
			result, err := FoldMemberPR(context.Background(), forge, epicRepo, git, FoldMemberInput{Epic: 10, Member: 7})
			if err != nil {
				t.Fatalf("fold: %v", err)
			}
			if result.Folded || result.WakeFixLane || result.FoldRefusal != string(reason) || result.Detail != "why" {
				t.Fatalf("result = %+v", result)
			}
			if len(git.pushes) != 0 || len(forge.posted) != 0 || len(forge.closed) != 0 {
				t.Fatalf("a refused fold wrote: pushes %v comments %v closes %v", git.pushes, forge.posted, forge.closed)
			}
		})
	}
}

func TestEpicFold_PushErrorClosesNothing(t *testing.T) {
	forge, git, _ := newFoldFixture()
	git.pushErr = errors.New("push refused")
	if _, err := FoldMemberPR(context.Background(), forge, epicRepo, git, FoldMemberInput{Epic: 10, Member: 7}); err == nil {
		t.Fatal("a failed push was not reported")
	}
	if len(forge.posted) != 0 || len(forge.closed) != 0 {
		t.Fatalf("a failed push wrote: comments %v closes %v", forge.posted, forge.closed)
	}
}

func TestEpicFold_RefusesBadInput(t *testing.T) {
	other := RepoRef{Owner: "fork", Repo: "widgets"}
	cases := []struct {
		name  string
		nilF  bool
		nilG  bool
		repo  RepoRef
		in    FoldMemberInput
		setup func(f *foldForge)
	}{
		{name: "nil forge", nilF: true},
		{name: "nil git", nilG: true},
		{name: "blank repo", repo: RepoRef{Owner: " "}},
		{name: "epic zero", in: FoldMemberInput{Epic: 0, Member: 7}},
		{name: "member zero", in: FoldMemberInput{Epic: 10, Member: -1}},
		{name: "epic is member", in: FoldMemberInput{Epic: 7, Member: 7}},
		{name: "epic closed", setup: func(f *foldForge) { f.pulls[10].State = "closed" }},
		{name: "epic merged", setup: func(f *foldForge) { f.pulls[10].Merged = true }},
		{name: "epic in a fork", setup: func(f *foldForge) { f.pulls[10].HeadRepo = other }},
		{name: "epic zero repo", setup: func(f *foldForge) { f.pulls[10].HeadRepo = RepoRef{} }},
		{name: "member in a fork", setup: func(f *foldForge) { f.pulls[7].HeadRepo = other }},
		{name: "member zero repo", setup: func(f *foldForge) { f.pulls[7].HeadRepo = RepoRef{} }},
		{name: "member is the epic branch", setup: func(f *foldForge) { f.pulls[7].HeadRef = foldEpicBranch }},
		{name: "member closed unfolded", setup: func(f *foldForge) { f.pulls[7].State = "closed" }},
		{name: "member merged unfolded", setup: func(f *foldForge) { f.pulls[7].Merged = true }},
		{name: "member folded into another epic", setup: func(f *foldForge) {
			f.pulls[7].State = "closed"
			f.comments[7] = []ForgeComment{{Body: foldPointerMarker(11)}}
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			forge, git, _ := newFoldFixture()
			if tc.setup != nil {
				tc.setup(forge)
			}
			repo := epicRepo
			if tc.repo != (RepoRef{}) {
				repo = tc.repo
			}
			in := FoldMemberInput{Epic: 10, Member: 7}
			if tc.in != (FoldMemberInput{}) {
				in = tc.in
			}
			var f ForgeBackend = forge
			if tc.nilF {
				f = nil
			}
			var g epicFoldGit = git
			if tc.nilG {
				g = nil
			}
			_, err := FoldMemberPR(context.Background(), f, repo, g, in)
			var invalid *InvalidInputError
			if !errors.As(err, &invalid) {
				t.Fatalf("err = %v, want *InvalidInputError", err)
			}
			if git.calls() != 0 || len(forge.posted) != 0 || len(forge.closed) != 0 {
				t.Fatalf("a refused input acted: git %d comments %v closes %v", git.calls(), forge.posted, forge.closed)
			}
		})
	}
}
