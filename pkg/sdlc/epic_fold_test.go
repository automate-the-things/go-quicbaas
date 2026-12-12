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
	"strings"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
)

// foldForge holds pull requests by number and records the fold's writes.
// Every other ForgeBackend call reaches the nil embedded interface and
// panics, so a fold that rebased, force-pushed or opened anything would fail.
type foldForge struct {
	ForgeBackend
	pulls    map[int]ForgePullRequest
	comments map[int][]string
	closed   []int
	closeErr error
}

func (f *foldForge) GetPullRequest(_ context.Context, _ RepoRef, number int) (*ForgePullRequest, error) {
	pr, ok := f.pulls[number]
	if !ok {
		return nil, errors.New("no such pull request")
	}
	return &pr, nil
}

func (f *foldForge) CommentOnPullRequest(_ context.Context, _ RepoRef, number int, body string) (*ForgeComment, error) {
	if f.comments == nil {
		f.comments = map[int][]string{}
	}
	f.comments[number] = append(f.comments[number], body)
	return &ForgeComment{}, nil
}

func (f *foldForge) ClosePullRequest(_ context.Context, _ RepoRef, number int) error {
	if f.closeErr != nil {
		return f.closeErr
	}
	pr := f.pulls[number]
	pr.State = "closed"
	f.pulls[number] = pr
	f.closed = append(f.closed, number)
	return nil
}

// fakeFoldMerger answers a scripted merge and records what was merged and
// pushed.
type fakeFoldMerger struct {
	target  string
	sha     string
	refusal *mergeRefusal
	merged  []mergeSource
	pushes  int
}

func (m *fakeFoldMerger) Target() string { return m.target }

func (m *fakeFoldMerger) Merge(src mergeSource) (string, *mergeRefusal, error) {
	m.merged = append(m.merged, src)
	if m.refusal != nil {
		return "", m.refusal, nil
	}
	return m.sha, nil, nil
}

func (m *fakeFoldMerger) Push() (string, error) {
	m.pushes++
	return m.sha, nil
}

const foldEpicBranch = "issue/2362-epic"

func foldEpic() ForgePullRequest {
	return ForgePullRequest{Number: 40, State: "open", HeadRef: foldEpicBranch, BaseRef: "main",
		HeadRepo: epicRepo, URL: "https://forge.test/acme/widgets/pull/40"}
}

func foldMember() ForgePullRequest {
	return ForgePullRequest{Number: 101, Title: "Fix the widget", State: "open", HeadRef: "issue/1-widget",
		HeadSHA: "abc123", BaseRef: "main", HeadRepo: epicRepo}
}

func newFoldForge(prs ...ForgePullRequest) *foldForge {
	f := &foldForge{pulls: map[int]ForgePullRequest{}}
	for _, pr := range prs {
		f.pulls[pr.Number] = pr
	}
	return f
}

// TestSF_TR_03_FoldMemberPRMergesClosesAndPointsInOnePass: one call merges
// the member's branch at its head into the epic branch, pushes it, posts a
// comment pointing to the epic PR and closes the member; a second call finds
// it closed and does nothing.
func TestSF_TR_03_FoldMemberPRMergesClosesAndPointsInOnePass(t *testing.T) {
	ctx := context.Background()
	forge := newFoldForge(foldEpic(), foldMember())
	merger := &fakeFoldMerger{target: foldEpicBranch, sha: "merged1234567"}

	got, err := FoldMemberPR(ctx, forge, epicRepo, foldEpic(), 101, merger)
	if err != nil {
		t.Fatalf("FoldMemberPR: %v", err)
	}
	if !got.Folded || got.Refusal != nil || got.NeedsFixLane || got.MergeSHA != "merged1234567" || got.Member != 101 || got.Epic != 40 {
		t.Fatalf("result = %+v, want folded at merged1234567", got)
	}
	want := mergeSource{PullRequest: 101, Title: "Fix the widget", Branch: "issue/1-widget", HeadSHA: "abc123"}
	if len(merger.merged) != 1 || merger.merged[0] != want || merger.pushes != 1 {
		t.Fatalf("merged %+v pushed %d, want one merge of %+v and one push", merger.merged, merger.pushes, want)
	}
	if !slices.Equal(forge.closed, []int{101}) {
		t.Fatalf("closed = %v, want [101]", forge.closed)
	}
	comments := forge.comments[101]
	if len(comments) != 1 {
		t.Fatalf("comments on #101 = %v, want one pointer", comments)
	}
	for _, part := range []string{"#40", "https://forge.test/acme/widgets/pull/40", "`issue/1-widget`", "`" + foldEpicBranch + "`", "no-fast-forward"} {
		if !strings.Contains(comments[0], part) {
			t.Errorf("pointer %q is missing %q", comments[0], part)
		}
	}
	if len(forge.comments[40]) != 0 || slices.Contains(forge.closed, 40) {
		t.Fatal("the epic pull request was commented on or closed")
	}

	again, err := FoldMemberPR(ctx, forge, epicRepo, foldEpic(), 101, merger)
	if err != nil {
		t.Fatalf("second FoldMemberPR: %v", err)
	}
	if again.Folded || again.Refusal != nil || len(merger.merged) != 1 || merger.pushes != 1 ||
		len(forge.comments[101]) != 1 || len(forge.closed) != 1 {
		t.Fatalf("second call = %+v, merges %d pushes %d comments %d closes %d; want a no-op",
			again, len(merger.merged), merger.pushes, len(forge.comments[101]), len(forge.closed))
	}
}

// TestSF_TR_03_FoldMemberPRAlreadyMergedIsANoOp: a member that merged on its
// own is not merged again or commented on.
func TestSF_TR_03_FoldMemberPRAlreadyMergedIsANoOp(t *testing.T) {
	member := foldMember()
	member.State, member.Merged = "closed", true
	forge := newFoldForge(foldEpic(), member)
	merger := &fakeFoldMerger{target: foldEpicBranch, sha: "x"}
	got, err := FoldMemberPR(context.Background(), forge, epicRepo, foldEpic(), 101, merger)
	if err != nil || got.Folded || len(merger.merged) != 0 || len(forge.comments) != 0 || len(forge.closed) != 0 {
		t.Fatalf("result %+v err %v merges %d, want a no-op", got, err, len(merger.merged))
	}
}

// TestSF_TR_04_FoldMemberPRConflictClosesNothingAndWakesAFixLane: a merge
// that conflicts, or is refused for another reason, pushes, comments on and
// closes nothing; only the conflict asks for a fix lane.
func TestSF_TR_04_FoldMemberPRConflictClosesNothingAndWakesAFixLane(t *testing.T) {
	for _, tc := range []struct {
		reason  mergeRefusalReason
		fixLane bool
	}{
		{mergeRefusedConflict, true},
		{mergeRefusedHeadMoved, false},
		{mergeRefusedUnsigned, false},
		{mergeRefusedAttribution, false},
	} {
		t.Run(string(tc.reason), func(t *testing.T) {
			forge := newFoldForge(foldEpic(), foldMember())
			merger := &fakeFoldMerger{target: foldEpicBranch, refusal: &mergeRefusal{Reason: tc.reason, Detail: "Conflicted: `pkg/widget.go`."}}
			got, err := FoldMemberPR(context.Background(), forge, epicRepo, foldEpic(), 101, merger)
			if err != nil {
				t.Fatalf("FoldMemberPR: %v", err)
			}
			if got.Folded || got.Refusal == nil || got.Refusal.Reason != string(tc.reason) || got.Refusal.Detail == "" {
				t.Fatalf("result = %+v, want refused for %s", got, tc.reason)
			}
			if got.NeedsFixLane != tc.fixLane {
				t.Fatalf("NeedsFixLane = %v, want %v", got.NeedsFixLane, tc.fixLane)
			}
			if merger.pushes != 0 || len(forge.comments) != 0 || len(forge.closed) != 0 {
				t.Fatalf("pushes %d comments %v closes %v, want none", merger.pushes, forge.comments, forge.closed)
			}
		})
	}
}

// TestSF_TR_03_FoldMemberPRRefusalsWriteNothing: inputs that do not describe
// a member beside its epic are refused before any merge or forge write.
func TestSF_TR_03_FoldMemberPRRefusalsWriteNothing(t *testing.T) {
	fork := foldMember()
	fork.HeadRepo = RepoRef{Owner: "mallory", Repo: "widgets"}
	fromEpic := foldMember()
	fromEpic.HeadRef = foldEpicBranch
	closedEpic := foldEpic()
	closedEpic.State = "closed"
	forkEpic := foldEpic()
	forkEpic.HeadRepo = RepoRef{Owner: "mallory", Repo: "widgets"}

	for _, tc := range []struct {
		name   string
		nilFge bool
		repo   RepoRef
		epic   ForgePullRequest
		member ForgePullRequest
		number int
		target string
		field  string
	}{
		{name: "no forge", nilFge: true, field: "forge"},
		{name: "no repository", repo: RepoRef{}, field: "repo"},
		{name: "epic closed", epic: closedEpic, field: "epic"},
		{name: "epic from a fork", epic: forkEpic, field: "epic"},
		{name: "member is the epic", number: 40, field: "member"},
		{name: "merger off the epic branch", target: "main", field: "merger"},
		{name: "member from a fork", member: fork, field: "member"},
		{name: "member from the epic branch", member: fromEpic, field: "member"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo, epic, member, number, target := epicRepo, foldEpic(), foldMember(), 101, foldEpicBranch
			if tc.name == "no repository" {
				repo = tc.repo
			}
			if tc.epic.Number != 0 {
				epic = tc.epic
			}
			if tc.member.Number != 0 {
				member = tc.member
			}
			if tc.number != 0 {
				number = tc.number
			}
			if tc.target != "" {
				target = tc.target
			}
			forge := newFoldForge(foldEpic(), member)
			merger := &fakeFoldMerger{target: target, sha: "x"}
			var backend ForgeBackend = forge
			if tc.nilFge {
				backend = nil
			}
			_, err := FoldMemberPR(context.Background(), backend, repo, epic, number, merger)
			var invalid *InvalidInputError
			if !errors.As(err, &invalid) || invalid.Field != tc.field {
				t.Fatalf("err = %v, want InvalidInputError on %s", err, tc.field)
			}
			if len(merger.merged) != 0 || merger.pushes != 0 || len(forge.comments) != 0 || len(forge.closed) != 0 {
				t.Fatal("a refused fold wrote")
			}
		})
	}
	if _, err := FoldMemberPR(context.Background(), newFoldForge(), epicRepo, foldEpic(), 101, nil); err == nil {
		t.Fatal("a fold without a merger was accepted")
	}
}

// TestSF_TR_03_FoldMemberPRCloseFailureIsAnError: the close is the fold's last
// write; when it fails the call errors and the next pass retries it.
func TestSF_TR_03_FoldMemberPRCloseFailureIsAnError(t *testing.T) {
	cause := errors.New("the forge refused")
	forge := newFoldForge(foldEpic(), foldMember())
	forge.closeErr = cause
	_, err := FoldMemberPR(context.Background(), forge, epicRepo, foldEpic(), 101, &fakeFoldMerger{target: foldEpicBranch, sha: "x"})
	if !errors.Is(err, cause) {
		t.Fatalf("err = %v, want the close failure", err)
	}
}

// TestSF_TR_03_FoldMemberPRMergeIsSignedNoFastForward drives the fold through
// the branch merger: the member's approved head is merged --no-ff with the
// project's signing configuration, and the epic branch is pushed with a plain
// push. Nothing is rebased, reset, amended or force-pushed, and no train ref
// is named.
func TestSF_TR_03_FoldMemberPRMergeIsSignedNoFastForward(t *testing.T) {
	git := &scriptedGit{answers: map[string]*orchestration.ExecResult{
		"rev-parse FETCH_HEAD":                   {Stdout: "abc123\n"},
		"rev-parse HEAD":                         {Stdout: "merged1\n"},
		"rev-parse refs/heads/" + foldEpicBranch: {Stdout: "merged1\n"},
	}}
	merger := newScriptedBuilder(git)
	merger.signing = &SigningSession{PublicKey: testSigningKey}
	forge := newFoldForge(foldEpic(), foldMember())

	got, err := FoldMemberPR(context.Background(), forge, epicRepo, foldEpic(), 101, merger)
	if err != nil || !got.Folded || got.MergeSHA != "merged1" {
		t.Fatalf("result %+v err %v, want folded at merged1", got, err)
	}
	var mergeSpec *orchestration.ExecSpec
	for i, args := range git.ran {
		if len(args) > 0 && args[0] == "merge" {
			mergeSpec = git.specs[i]
			if !slices.Contains(args, "--no-ff") || args[len(args)-1] != "abc123" {
				t.Fatalf("merge = %v, want a no-fast-forward merge of abc123", args)
			}
		}
	}
	if mergeSpec == nil {
		t.Fatalf("no merge ran: %v", git.ran)
	}
	if cmd := strings.Join(mergeSpec.Cmd, " "); !strings.Contains(cmd, "commit.gpgsign=true") {
		t.Fatalf("merge %q is not signed", cmd)
	}
	if !git.ranLine("push origin " + foldEpicBranch) {
		t.Fatalf("ran %v, want a plain push of the epic branch", git.ran)
	}
	for _, args := range git.ran {
		line := strings.Join(args, " ")
		for _, forbidden := range []string{"rebase", "reset", "--force", "push -f", "--amend", "cherry-pick", "train/", "queue/"} {
			if strings.Contains(line, forbidden) {
				t.Fatalf("the fold ran %q", line)
			}
		}
	}
	if !slices.Equal(forge.closed, []int{101}) {
		t.Fatalf("closed = %v, want [101]", forge.closed)
	}
}
