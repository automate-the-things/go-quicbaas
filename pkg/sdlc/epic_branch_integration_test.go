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

//go:build integration

package sdlc

import (
	"context"
	"errors"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
)

// epicGit runs git in one directory of the epic-branch fixture, with the
// same isolated identity and config the snapshot suite uses.
type epicGit struct {
	t   *testing.T
	dir string
}

func (g epicGit) run(args ...string) (string, error) {
	g.t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = g.dir
	cmd.Env = snapshotGitEnv(nil)
	out, err := cmd.CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

func (g epicGit) git(args ...string) string {
	g.t.Helper()
	out, err := g.run(args...)
	if err != nil {
		g.t.Fatalf("git %v in %s failed: %v: %s", args, g.dir, err, out)
	}
	return out
}

func (g epicGit) commit(name, content, message string) string {
	g.t.Helper()
	(&snapshotRepo{t: g.t, dir: g.dir}).write(name, content)
	g.git("add", name)
	g.git("commit", "-qm", message)
	return g.git("rev-parse", "HEAD")
}

// TestEpicBranch_TwoLanesLandOnOnePRWithMainMergedIn is SF-TR-01 and
// SF-TR-07 against real git. Two lanes push their slices to the epic's one
// issue branch. The second lane, behind the first, takes it by a merge and
// pushes plainly. Main then moves, and the behind branch takes main by a
// merge commit, never a rebase. No train/ or queue/ branch exists at any
// point, no earlier tip is rewritten, and the one pull request's head is the
// epic branch.
func TestEpicBranch_TwoLanesLandOnOnePRWithMainMergedIn(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Fatalf("git is required: %v", err)
	}
	repoRef := RepoRef{Owner: "acme", Repo: "widgets"}
	epic := IssueRef{Number: 2362, Title: "Epic PRs and trains"}
	branch, err := EpicBranch(epic)
	if err != nil {
		t.Fatalf("EpicBranch: %v", err)
	}

	origin := epicGit{t: t, dir: t.TempDir()}
	origin.git("init", "-q", "--bare", "-b", "main")
	clone := func() epicGit {
		g := epicGit{t: t, dir: t.TempDir()}
		g.git("clone", "-q", origin.dir, ".")
		return g
	}

	seed := epicGit{t: t, dir: t.TempDir()}
	seed.git("init", "-q", "-b", "main")
	seed.commit("README.md", "widgets\n", "init")
	seed.git("remote", "add", "origin", origin.dir)
	seed.git("push", "-q", "origin", "main")

	// Both lanes start from main before either pushes.
	laneA, laneB := clone(), clone()
	for _, lane := range []epicGit{laneA, laneB} {
		lane.git("checkout", "-q", "-b", branch, "origin/main")
	}

	tipA := laneA.commit("a.go", "package widgets\n\nconst A = 1\n", "lane A slice")
	laneA.git("push", "-q", "origin", "HEAD:refs/heads/"+branch)

	laneB.commit("b.go", "package widgets\n\nconst B = 2\n", "lane B slice")
	if out, err := laneB.run("push", "-q", "origin", "HEAD:refs/heads/"+branch); err == nil {
		t.Fatalf("a behind lane's plain push was accepted; it must take the epic branch first: %s", out)
	}
	laneB.git("fetch", "-q", "origin")
	laneB.git("merge", "-q", "--no-ff", "--no-edit", "origin/"+branch)
	laneB.git("push", "-q", "origin", "HEAD:refs/heads/"+branch)
	tipB := laneB.git("rev-parse", "HEAD")
	if _, err := laneB.run("merge-base", "--is-ancestor", tipA, tipB); err != nil {
		t.Fatalf("lane A's tip %s is not in lane B's push %s: history was rewritten", tipA, tipB)
	}

	// Main moves on; the epic branch is now behind it.
	mainTip := seed.commit("main.txt", "moved\n", "main moves")
	seed.git("push", "-q", "origin", "main")

	laneA.git("fetch", "-q", "origin")
	behind, err := strconv.Atoi(laneA.git("rev-list", "--count", "origin/"+branch+"..origin/main"))
	if err != nil || behind == 0 {
		t.Fatalf("the epic branch is not behind main (%d, %v)", behind, err)
	}
	pr := ForgePullRequest{Number: 1, State: "open", HeadRef: branch, HeadRepo: repoRef, Mergeable: true}
	step, err := PlanBranchUpdate(repoRef, "main", pr, behind > 0)
	if err != nil || step == nil {
		t.Fatalf("PlanBranchUpdate = %+v, %v; want one back-merge step", step, err)
	}
	if step.Kind != StepBackMerge || step.Source != "main" || step.Target != branch {
		t.Fatalf("step = %+v, want a back-merge of main into %s", step, branch)
	}

	// The step as a lane runs it: a merge commit from main, then a plain push.
	laneA.git("merge", "-q", "--ff-only", "origin/"+branch)
	laneA.git("merge", "-q", "--no-ff", "--no-edit", "origin/"+step.Source)
	laneA.git("push", "-q", "origin", "HEAD:refs/heads/"+step.Target)

	tip := origin.git("rev-parse", "refs/heads/"+branch)
	parents := strings.Fields(origin.git("rev-list", "--parents", "-n", "1", tip))
	if len(parents) != 3 || !slices.Contains(parents[1:], mainTip) {
		t.Fatalf("the epic tip %s has parents %v, want a merge commit with main %s as a parent", tip, parents[1:], mainTip)
	}
	for _, earlier := range []string{tipA, tipB} {
		if _, err := origin.run("merge-base", "--is-ancestor", earlier, tip); err != nil {
			t.Fatalf("earlier tip %s is not an ancestor of %s: the branch was rebased or force-pushed", earlier, tip)
		}
	}
	files := strings.Fields(origin.git("ls-tree", "-r", "--name-only", tip))
	for _, want := range []string{"README.md", "a.go", "b.go", "main.txt"} {
		if !slices.Contains(files, want) {
			t.Fatalf("the epic branch lacks %s: %v", want, files)
		}
	}

	heads := strings.Fields(origin.git("for-each-ref", "--format=%(refname)", "refs/heads/"))
	if !slices.Equal(heads, []string{"refs/heads/" + branch, "refs/heads/main"}) {
		t.Fatalf("origin heads = %v, want only main and the epic branch", heads)
	}
	if trains := origin.git("for-each-ref", "refs/heads/train/", "refs/heads/queue/"); trains != "" {
		t.Fatalf("a train branch exists: %s", trains)
	}

	changed := strings.Fields(origin.git("diff", "--name-only", "main..."+branch))
	spec, err := EpicPullRequestSpec(EpicPRInput{
		Epic: epic, Base: "main", HeadSHA: tip, BackupSHA: tip, ChangedPaths: changed,
	})
	if err != nil {
		t.Fatalf("EpicPullRequestSpec: %v", err)
	}
	if spec.HeadRef != branch || spec.BaseRef != "main" || !spec.Draft {
		t.Fatalf("spec = head %q base %q draft %v, want the epic branch into main, draft until labelled",
			spec.HeadRef, spec.BaseRef, spec.Draft)
	}
	if !strings.Contains(spec.Body, "Closes #2362") {
		t.Fatalf("the epic PR body does not close the epic:\n%s", spec.Body)
	}
}

// localGitExec runs a container exec spec as a local command, so the branch
// merger's git steps run against real repositories.
func localGitExec(spec *orchestration.ExecSpec) (*orchestration.ExecResult, error) {
	cmd := exec.Command(spec.Cmd[0], spec.Cmd[1:]...)
	cmd.Dir = spec.WorkDir
	cmd.Env = snapshotGitEnv(spec.Env)
	var stdout, stderr strings.Builder
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	result := &orchestration.ExecResult{Stdout: stdout.String(), Stderr: stderr.String()}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		result.ExitCode = exitErr.ExitCode()
		return result, nil
	}
	return result, err
}

// TestEpicBranch_AMemberPRIsFoldedByAMergeAndClosedWithAPointer is the member
// fold (plan #2362 S2, SF-TR-03, SF-TR-04) against real git. A member pull
// request open beside the epic's is folded in one pass: its branch is merged
// into the epic branch by a no-fast-forward merge whose parents are the epic
// tip and the member tip, the epic branch is pushed plainly, and the member
// is closed with a pointer; a second pass does nothing. A second member that
// conflicts leaves the epic branch where it was, closes nothing and asks for
// a fix lane. No train/ or queue/ branch exists.
func TestEpicBranch_AMemberPRIsFoldedByAMergeAndClosedWithAPointer(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Fatalf("git is required: %v", err)
	}
	ctx := context.Background()
	repoRef := RepoRef{Owner: "acme", Repo: "widgets"}
	branch, err := EpicBranch(IssueRef{Number: 2362, Title: "Epic PRs and trains"})
	if err != nil {
		t.Fatalf("EpicBranch: %v", err)
	}

	origin := epicGit{t: t, dir: t.TempDir()}
	origin.git("init", "-q", "--bare", "-b", "main")
	seed := epicGit{t: t, dir: t.TempDir()}
	seed.git("init", "-q", "-b", "main")
	seed.commit("README.md", "widgets\n", "init")
	seed.git("remote", "add", "origin", origin.dir)
	seed.git("push", "-q", "origin", "main")

	push := func(name, file, content string) string {
		lane := epicGit{t: t, dir: t.TempDir()}
		lane.git("clone", "-q", origin.dir, ".")
		lane.git("checkout", "-q", "-b", name, "origin/main")
		tip := lane.commit(file, content, name+" slice")
		lane.git("push", "-q", "origin", "HEAD:refs/heads/"+name)
		return tip
	}
	epicTip := push(branch, "a.go", "package widgets\n\nconst A = 1\n")
	memberTip := push("issue/7-gadget", "c.go", "package widgets\n\nconst C = 3\n")
	clashTip := push("issue/8-clash", "a.go", "package widgets\n\nconst A = 2\n")

	checkout := epicGit{t: t, dir: t.TempDir()}
	checkout.git("clone", "-q", origin.dir, ".")
	checkout.git("checkout", "-q", branch)
	project := testOrchProject()
	project.Git.RepoURL = origin.dir
	merger := &branchMerger{
		gitSteps:  gitSteps{exec: localGitExec, taskID: "epic_fold:proj-1"},
		publisher: &publisher{exec: localGitExec, project: project, taskID: "epic_fold:proj-1", admit: func() error { return nil }},
		project:   project,
		workDir:   checkout.dir,
		target:    branch,
	}

	epicPR := ForgePullRequest{Number: 1, State: "open", HeadRef: branch, BaseRef: "main", HeadRepo: repoRef, URL: "https://forge.test/acme/widgets/pull/1"}
	member := ForgePullRequest{Number: 7, Title: "Add the gadget", State: "open", HeadRef: "issue/7-gadget", HeadSHA: memberTip, BaseRef: "main", HeadRepo: repoRef}
	clash := ForgePullRequest{Number: 8, Title: "Change A", State: "open", HeadRef: "issue/8-clash", HeadSHA: clashTip, BaseRef: "main", HeadRepo: repoRef}
	forge := newFoldForge(epicPR, member, clash)

	got, err := FoldMemberPR(ctx, forge, repoRef, epicPR, 7, merger)
	if err != nil || !got.Folded {
		t.Fatalf("FoldMemberPR = %+v, %v; want folded", got, err)
	}
	tip := origin.git("rev-parse", "refs/heads/"+branch)
	if tip != got.MergeSHA {
		t.Fatalf("origin's epic tip %s, want the pushed merge %s", tip, got.MergeSHA)
	}
	parents := strings.Fields(origin.git("rev-list", "--parents", "-n", "1", tip))
	if len(parents) != 3 || parents[1] != epicTip || parents[2] != memberTip {
		t.Fatalf("the fold commit %s has parents %v, want [%s %s]: a no-fast-forward merge", tip, parents[1:], epicTip, memberTip)
	}
	if subject := origin.git("log", "-1", "--format=%s", tip); subject != "Merge #7: Add the gadget" {
		t.Fatalf("fold subject = %q", subject)
	}
	if !slices.Equal(forge.closed, []int{7}) || len(forge.comments[7]) != 1 || !strings.Contains(forge.comments[7][0], "#1") {
		t.Fatalf("closed %v comments %v, want #7 closed with one pointer to #1", forge.closed, forge.comments)
	}

	again, err := FoldMemberPR(ctx, forge, repoRef, epicPR, 7, merger)
	if err != nil || again.Folded || origin.git("rev-parse", "refs/heads/"+branch) != tip || len(forge.comments[7]) != 1 {
		t.Fatalf("second pass = %+v, %v; want a no-op", again, err)
	}

	conflict, err := FoldMemberPR(ctx, forge, repoRef, epicPR, 8, merger)
	if err != nil {
		t.Fatalf("conflicting FoldMemberPR: %v", err)
	}
	if conflict.Folded || !conflict.NeedsFixLane || conflict.Refusal == nil || !strings.Contains(conflict.Refusal.Detail, "a.go") {
		t.Fatalf("conflicting fold = %+v, want refused with a fix lane, naming a.go", conflict)
	}
	if origin.git("rev-parse", "refs/heads/"+branch) != tip || slices.Contains(forge.closed, 8) || len(forge.comments[8]) != 0 {
		t.Fatal("a conflicting fold moved the epic branch, commented or closed the member")
	}
	if status := checkout.git("status", "--porcelain"); status != "" {
		t.Fatalf("the aborted merge left the checkout dirty: %s", status)
	}
	if trains := origin.git("for-each-ref", "refs/heads/train/", "refs/heads/queue/"); trains != "" {
		t.Fatalf("a train branch exists: %s", trains)
	}
}

// TestEpicBranch_TheFoldPassFoldsEveryMemberBesideTheEpicPR is the row's
// acceptance against real git (row #2362: "a member PR found beside its epic
// PR is folded and closed with a pointer in the same pass"). Three pull
// requests stand beside the epic's: a member found by its issue branch, a
// member found by its Closes line, and another issue's pull request. One
// FoldEpicMembers pass merges both members into the epic branch, signed and
// no-fast-forward, closes them with a pointer, and leaves the third alone.
func TestEpicBranch_TheFoldPassFoldsEveryMemberBesideTheEpicPR(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Fatalf("git is required: %v", err)
	}
	ctx := context.Background()
	repoRef := RepoRef{Owner: "acme", Repo: "widgets"}
	branch, err := EpicBranch(IssueRef{Number: 2362, Title: "Epic PRs and trains"})
	if err != nil {
		t.Fatalf("EpicBranch: %v", err)
	}

	origin := epicGit{t: t, dir: t.TempDir()}
	origin.git("init", "-q", "--bare", "-b", "main")
	seed := epicGit{t: t, dir: t.TempDir()}
	seed.git("init", "-q", "-b", "main")
	seed.commit("README.md", "widgets\n", "init")
	seed.git("remote", "add", "origin", origin.dir)
	seed.git("push", "-q", "origin", "main")

	push := func(name, file, content string) string {
		lane := epicGit{t: t, dir: t.TempDir()}
		lane.git("clone", "-q", origin.dir, ".")
		lane.git("checkout", "-q", "-b", name, "origin/main")
		tip := lane.commit(file, content, name+" slice")
		lane.git("push", "-q", "origin", "HEAD:refs/heads/"+name)
		return tip
	}
	push(branch, "a.go", "package widgets\n\nconst A = 1\n")
	byBranchTip := push("issue/7-gadget", "c.go", "package widgets\n\nconst C = 3\n")
	byBodyTip := push("lane/gizmo", "d.go", "package widgets\n\nconst D = 4\n")
	otherTip := push("issue/8-other", "e.go", "package widgets\n\nconst E = 5\n")

	checkout := epicGit{t: t, dir: t.TempDir()}
	checkout.git("clone", "-q", origin.dir, ".")
	checkout.git("checkout", "-q", branch)
	project := testOrchProject()
	project.Git.RepoURL = origin.dir
	merger := &branchMerger{
		gitSteps:  gitSteps{exec: localGitExec, taskID: "epic_fold:proj-1"},
		publisher: &publisher{exec: localGitExec, project: project, taskID: "epic_fold:proj-1", admit: func() error { return nil }},
		project:   project,
		workDir:   checkout.dir,
		target:    branch,
	}

	epicPR := ForgePullRequest{Number: 1, State: "open", HeadRef: branch, BaseRef: "main", HeadRepo: repoRef,
		URL: "https://forge.test/acme/widgets/pull/1", Body: "Closes #2362\nCloses #7\nCloses #9\n"}
	byBranch := ForgePullRequest{Number: 10, Title: "Add the gadget", State: "open", HeadRef: "issue/7-gadget", HeadSHA: byBranchTip, BaseRef: "main", HeadRepo: repoRef}
	byBody := ForgePullRequest{Number: 11, Title: "Add the gizmo", State: "open", HeadRef: "lane/gizmo", HeadSHA: byBodyTip, BaseRef: "main", HeadRepo: repoRef, Body: "Closes #9"}
	other := ForgePullRequest{Number: 12, Title: "Other work", State: "open", HeadRef: "issue/8-other", HeadSHA: otherTip, BaseRef: "main", HeadRepo: repoRef, Body: "Closes #8"}
	forge := &passForge{foldForge: newFoldForge(epicPR, byBranch, byBody, other)}
	members := []IssueRef{{Number: 7, Title: "Add the gadget"}, {Number: 9, Title: "Add the gizmo"}}

	got, err := FoldEpicMembers(ctx, forge, repoRef, epicPR, members, merger)
	if err != nil {
		t.Fatalf("FoldEpicMembers: %v", err)
	}
	if len(got) != 2 || got[0].Member != 10 || got[1].Member != 11 || !got[0].Folded || !got[1].Folded {
		t.Fatalf("results = %+v, want #10 and #11 folded", got)
	}
	tip := origin.git("rev-parse", "refs/heads/"+branch)
	if tip != got[1].MergeSHA {
		t.Fatalf("origin's epic tip %s, want the last pushed merge %s", tip, got[1].MergeSHA)
	}
	for _, member := range []string{byBranchTip, byBodyTip} {
		if _, err := exec.Command("git", "-C", origin.dir, "merge-base", "--is-ancestor", member, tip).CombinedOutput(); err != nil {
			t.Fatalf("member tip %s is not on the epic branch", member)
		}
	}
	if _, err := exec.Command("git", "-C", origin.dir, "merge-base", "--is-ancestor", otherTip, tip).CombinedOutput(); err == nil {
		t.Fatal("a pull request that is not a member was merged into the epic branch")
	}
	for _, r := range got {
		parents := strings.Fields(origin.git("rev-list", "--parents", "-n", "1", r.MergeSHA))
		if len(parents) != 3 {
			t.Fatalf("fold commit %s has parents %v, want a no-fast-forward merge", r.MergeSHA, parents[1:])
		}
	}
	if !slices.Equal(forge.closed, []int{10, 11}) || slices.Contains(forge.closed, 12) || len(forge.comments[12]) != 0 {
		t.Fatalf("closed %v, want #10 and #11 only", forge.closed)
	}
	for _, n := range []int{10, 11} {
		if c := forge.comments[n]; len(c) != 1 || !strings.Contains(c[0], "#1") {
			t.Fatalf("comments on #%d = %v, want one pointer to #1", n, c)
		}
	}

	again, err := FoldEpicMembers(ctx, forge, repoRef, epicPR, members, merger)
	if err != nil || len(again) != 0 || origin.git("rev-parse", "refs/heads/"+branch) != tip {
		t.Fatalf("second pass = %+v, %v; want a no-op", again, err)
	}
	if trains := origin.git("for-each-ref", "refs/heads/train/", "refs/heads/queue/"); trains != "" {
		t.Fatalf("a train branch exists: %s", trains)
	}
}

// TestEpicBranch_ABehindBranchTakesMainByAMergeNeverARebase proves SF-TR-07
// against real git: a behind epic branch takes main by a signed no-fast-forward
// merge whose first parent is the branch's own tip, so the branch keeps its
// reviewed commits and is never rewritten; an up to date branch is left alone;
// and a member branch that conflicts with main pushes nothing and asks for a
// fix lane (SF-TR-04).
func TestEpicBranch_ABehindBranchTakesMainByAMergeNeverARebase(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Fatalf("git is required: %v", err)
	}
	ctx := context.Background()
	repoRef := RepoRef{Owner: "acme", Repo: "widgets"}
	branch, err := EpicBranch(IssueRef{Number: 2362, Title: "Epic PRs and trains"})
	if err != nil {
		t.Fatalf("EpicBranch: %v", err)
	}

	origin := epicGit{t: t, dir: t.TempDir()}
	origin.git("init", "-q", "--bare", "-b", "main")
	seed := epicGit{t: t, dir: t.TempDir()}
	seed.git("init", "-q", "-b", "main")
	seed.commit("README.md", "widgets\n", "init")
	seed.git("remote", "add", "origin", origin.dir)
	seed.git("push", "-q", "origin", "main")

	push := func(name, file, content string) string {
		lane := epicGit{t: t, dir: t.TempDir()}
		lane.git("clone", "-q", origin.dir, ".")
		lane.git("checkout", "-q", "-b", name, "origin/main")
		tip := lane.commit(file, content, name+" slice")
		lane.git("push", "-q", "origin", "HEAD:refs/heads/"+name)
		return tip
	}
	epicTip := push(branch, "a.go", "package widgets\n\nconst A = 1\n")
	clashTip := push("issue/5-clash", "README.md", "widgets, clashing\n")
	// Main moves on after both branches were cut: both are now behind.
	mainHead := seed.commit("README.md", "widgets v2\n", "main moves on")
	seed.git("push", "-q", "origin", "main")

	mergerOn := func(target string) *branchMerger {
		checkout := epicGit{t: t, dir: t.TempDir()}
		checkout.git("clone", "-q", origin.dir, ".")
		checkout.git("checkout", "-q", target)
		project := testOrchProject()
		project.Git.RepoURL = origin.dir
		return &branchMerger{
			gitSteps:  gitSteps{exec: localGitExec, taskID: "branch_update:proj-1"},
			publisher: &publisher{exec: localGitExec, project: project, taskID: "branch_update:proj-1", admit: func() error { return nil }},
			project:   project,
			workDir:   checkout.dir,
			target:    target,
		}
	}

	epicPR := ForgePullRequest{Number: 1, Title: "Epic PRs and trains", State: "open", HeadRef: branch, HeadSHA: epicTip,
		BaseRef: "main", HeadRepo: repoRef, Mergeable: true}
	got, err := UpdateBehindBranch(ctx, repoRef, "main", mainHead, epicPR, true, mergerOn(branch))
	if err != nil {
		t.Fatalf("UpdateBehindBranch: %v", err)
	}
	if !got.Updated || got.Refusal != nil || got.NeedsFixLane || got.PullRequest != 1 {
		t.Fatalf("result = %+v, want the epic branch updated", got)
	}
	tip := origin.git("rev-parse", "refs/heads/"+branch)
	if tip != got.HeadSHA {
		t.Fatalf("origin's epic tip %s, want the pushed merge %s", tip, got.HeadSHA)
	}
	parents := strings.Fields(origin.git("rev-list", "--parents", "-n", "1", tip))
	if len(parents) != 3 || parents[1] != epicTip || parents[2] != mainHead {
		t.Fatalf("update commit parents %v, want [%s %s]: a merge onto the branch's own tip, never a rebase", parents[1:], epicTip, mainHead)
	}
	if subject := origin.git("log", "-1", "--format=%s", epicTip); subject != branch+" slice" {
		t.Fatalf("the branch's own commit %s reads %q; it was rewritten", epicTip, subject)
	}

	upToDate := epicPR
	upToDate.HeadSHA = tip
	again, err := UpdateBehindBranch(ctx, repoRef, "main", mainHead, upToDate, false, mergerOn(branch))
	if err != nil || again.Updated || again.Refusal != nil || origin.git("rev-parse", "refs/heads/"+branch) != tip {
		t.Fatalf("up to date branch = %+v, %v; want a no-op", again, err)
	}

	clashPR := ForgePullRequest{Number: 5, Title: "Clash", State: "open", HeadRef: "issue/5-clash", HeadSHA: clashTip,
		BaseRef: "main", HeadRepo: repoRef}
	clash, err := UpdateBehindBranch(ctx, repoRef, "main", mainHead, clashPR, true, mergerOn("issue/5-clash"))
	if err != nil {
		t.Fatalf("UpdateBehindBranch on a conflict: %v", err)
	}
	if clash.Updated || clash.Refusal == nil || !clash.NeedsFixLane {
		t.Fatalf("conflict result = %+v, want refused with a fix lane", clash)
	}
	if got := origin.git("rev-parse", "refs/heads/issue/5-clash"); got != clashTip {
		t.Fatalf("a conflicting update pushed %s over %s", got, clashTip)
	}
	if trains := origin.git("for-each-ref", "refs/heads/train/", "refs/heads/queue/"); trains != "" {
		t.Fatalf("a train branch exists: %s", trains)
	}
}
