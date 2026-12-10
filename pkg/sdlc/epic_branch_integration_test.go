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
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"testing"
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
