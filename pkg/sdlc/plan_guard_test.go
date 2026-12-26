package sdlc

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
)

// planTestEpic is the issue the runner rig drives, labelled an epic by the
// tests that need one.
const planTestEpic = 25

// planTestRepo is a real git repository holding an epic branch, isolated from
// the host's git configuration.
type planTestRepo struct {
	t   *testing.T
	dir string
	env []string
	// base is the commit the epic branch is cut from.
	base string
}

func newPlanTestRepo(t *testing.T) *planTestRepo {
	t.Helper()
	r := &planTestRepo{t: t, dir: t.TempDir()}
	for _, entry := range os.Environ() {
		if !strings.HasPrefix(entry, "GIT_") {
			r.env = append(r.env, entry)
		}
	}
	r.env = append(r.env,
		"GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1",
		"GIT_AUTHOR_NAME=fixture", "GIT_AUTHOR_EMAIL=fixture@example.test",
		"GIT_COMMITTER_NAME=fixture", "GIT_COMMITTER_EMAIL=fixture@example.test",
	)
	r.git("init", "--quiet", "--initial-branch=main")
	r.base = r.commit("README.md", "base\n")
	r.git("checkout", "--quiet", "-b", "issue/25-epic")
	return r
}

func (r *planTestRepo) git(args ...string) string {
	r.t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir, cmd.Env = r.dir, r.env
	out, err := cmd.CombinedOutput()
	if err != nil {
		r.t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return strings.TrimSpace(string(out))
}

// commit writes one file, commits it and answers the commit.
func (r *planTestRepo) commit(path, content string) string {
	r.t.Helper()
	full := filepath.Join(r.dir, path)
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		r.t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
		r.t.Fatal(err)
	}
	r.git("add", "--", path)
	r.git("commit", "--quiet", "-m", "write "+path)
	return r.git("rev-parse", "HEAD")
}

// exec runs a guard line for real, as the container's shell would.
func (r *planTestRepo) exec(spec *orchestration.ExecSpec) (*orchestration.ExecResult, error) {
	var stdout, stderr bytes.Buffer
	cmd := exec.Command(spec.Cmd[0], spec.Cmd[1:]...)
	cmd.Dir, cmd.Env, cmd.Stdout, cmd.Stderr = spec.WorkDir, r.env, &stdout, &stderr
	err := cmd.Run()
	var exit *exec.ExitError
	if err != nil && !errors.As(err, &exit) {
		return nil, err
	}
	return &orchestration.ExecResult{Stdout: stdout.String(), Stderr: stderr.String(), ExitCode: cmd.ProcessState.ExitCode()}, nil
}

func (r *planTestRepo) check(base string) error {
	r.t.Helper()
	return CheckPlanFirst(r.exec, r.dir, base, r.git("rev-parse", "HEAD"), planTestEpic)
}

// assertPlanRefused fails unless err refuses the plan for the epic, naming
// the first commit the check judged.
func assertPlanRefused(t *testing.T, err error, commit string) {
	t.Helper()
	var refused *PlanNotFirstError
	if !errors.As(err, &refused) {
		t.Fatalf("err = %v, want *PlanNotFirstError", err)
	}
	if want := (PlanNotFirstError{Epic: planTestEpic, Path: "docs/plans/25.md", Commit: commit}); *refused != want {
		t.Fatalf("refusal = %+v, want %+v", *refused, want)
	}
	if !strings.Contains(err.Error(), "docs/plans/25.md") {
		t.Errorf("error %q does not name the plan", err.Error())
	}
}

func TestCheckPlanFirst_PlanInFirstCommitPasses(t *testing.T) {
	t.Run("added", func(t *testing.T) {
		r := newPlanTestRepo(t)
		r.commit("docs/plans/25.md", "the plan\n")
		r.commit("pkg/x.go", "package x\n")
		if err := r.check(r.base); err != nil {
			t.Fatalf("err = %v, want a pass", err)
		}
	})
	t.Run("changed", func(t *testing.T) {
		r := newPlanTestRepo(t)
		base := r.commit("docs/plans/25.md", "the plan\n")
		r.commit("docs/plans/25.md", "the plan, changed\n")
		if err := r.check(base); err != nil {
			t.Fatalf("err = %v, want a changed plan to pass", err)
		}
	})
	t.Run("first commit is a merge that brings the plan", func(t *testing.T) {
		r := newPlanTestRepo(t)
		r.git("checkout", "--quiet", "-b", "side")
		r.commit("pkg/x.go", "package x\n")
		r.commit("docs/plans/25.md", "the plan\n")
		r.git("checkout", "--quiet", "issue/25-epic")
		r.git("merge", "--quiet", "--no-ff", "-m", "merge side", "side")
		if err := r.check(r.base); err != nil {
			t.Fatalf("err = %v, want the first-parent line judged", err)
		}
	})
	t.Run("first commit is a root", func(t *testing.T) {
		r := newPlanTestRepo(t)
		r.git("checkout", "--quiet", "--orphan", "fresh")
		r.commit("docs/plans/25.md", "the plan\n")
		if err := r.check(r.base); err != nil {
			t.Fatalf("err = %v, want a pass", err)
		}
	})
}

func TestCheckPlanFirst_PlanInLaterCommitRefused(t *testing.T) {
	r := newPlanTestRepo(t)
	first := r.commit("pkg/x.go", "package x\n")
	r.commit("docs/plans/25.md", "the plan\n")
	assertPlanRefused(t, r.check(r.base), first)
}

func TestCheckPlanFirst_NoPlanRefused(t *testing.T) {
	t.Run("no commit carries it", func(t *testing.T) {
		r := newPlanTestRepo(t)
		first := r.commit("pkg/x.go", "package x\n")
		assertPlanRefused(t, r.check(r.base), first)
	})
	t.Run("another epic's plan", func(t *testing.T) {
		r := newPlanTestRepo(t)
		first := r.commit("docs/plans/250.md", "another plan\n")
		assertPlanRefused(t, r.check(r.base), first)
	})
	t.Run("a directory under the plan's name", func(t *testing.T) {
		r := newPlanTestRepo(t)
		first := r.commit("docs/plans/25.md/x", "not a plan\n")
		assertPlanRefused(t, r.check(r.base), first)
	})
	t.Run("the first commit deletes it", func(t *testing.T) {
		r := newPlanTestRepo(t)
		base := r.commit("docs/plans/25.md", "the plan\n")
		r.git("rm", "--quiet", "docs/plans/25.md")
		r.git("commit", "--quiet", "-m", "drop the plan")
		assertPlanRefused(t, r.check(base), r.git("rev-parse", "HEAD"))
	})
	t.Run("empty range", func(t *testing.T) {
		r := newPlanTestRepo(t)
		assertPlanRefused(t, r.check(r.base), "")
	})
}

// A git command that fails or answers nothing is an error, never a pass and
// never the worker's to fix.
func TestCheckPlanFirst_GitFailureIsNotAPass(t *testing.T) {
	commits := planCommitsCommand(guardTestBaseCommit, guardTestHead)
	paths := planChangedCommand("first-1", "docs/plans/25.md")
	listed := &orchestration.ExecResult{Stdout: "first-1\nsecond-2\n"}
	for name, answers := range map[string]map[string]*orchestration.ExecResult{
		"commits not run":      {},
		"commits fail":         {commits: {ExitCode: 128, Stderr: "fatal: bad revision\n"}},
		"commits no result":    {commits: nil},
		"commits not a commit": {commits: {Stdout: "$(x)\n"}},
		"paths not run":        {commits: listed},
		"paths fail":           {commits: listed, paths: {ExitCode: 128, Stdout: "docs/plans/25.md\n", Stderr: "fatal: bad object\n"}},
		"paths no result":      {commits: listed, paths: nil},
	} {
		t.Run(name, func(t *testing.T) {
			g := &guardExec{answers: answers}
			err := CheckPlanFirst(g.exec, "/w", guardTestBaseCommit, guardTestHead, planTestEpic)
			if err == nil {
				t.Fatal("a check that could not run passed")
			}
			var refused *PlanNotFirstError
			if errors.As(err, &refused) {
				t.Fatalf("err = %v, want an error, not a refusal", err)
			}
		})
	}
}

func TestCheckPlanFirst_BadInputRunsNothing(t *testing.T) {
	for _, tc := range []struct {
		base, head string
		epic       int
		field      string
	}{
		{"origin/main", guardTestHead, 25, "base"},
		{"", guardTestHead, 25, "base"},
		{guardTestBaseCommit, "HEAD", 25, "head"},
		{guardTestBaseCommit, "$(x)", 25, "head"},
		{guardTestBaseCommit, guardTestHead, 0, "epic"},
	} {
		g := &guardExec{}
		err := CheckPlanFirst(g.exec, "/w", tc.base, tc.head, tc.epic)
		var invalid *InvalidInputError
		if !errors.As(err, &invalid) || invalid.Field != tc.field {
			t.Errorf("%+v: err = %v, want InvalidInputError on %s", tc, err, tc.field)
		}
		if len(g.ran) != 0 {
			t.Errorf("%+v: ran %v before refusing", tc, g.ran)
		}
	}
}

// labelPlanEpic labels the rig's issue as an epic, in another case than the
// check names it.
func labelPlanEpic(rig *runnerRig) {
	rig.forge.mu.Lock()
	defer rig.forge.mu.Unlock()
	rig.forge.issues[planTestEpic].Labels = append(rig.forge.issues[planTestEpic].Labels, "Epic")
}

// passDiffGuard scripts a pushed diff the diff guard lets through, and
// verification that passes after it.
func passDiffGuard(rig *runnerRig) {
	rig.container.scriptVerification(DiffGuardPathsCommand(defaultBaseHead, rigPublishedHead), &orchestration.ExecResult{Stdout: "pkg/thing/x.go\n"})
	rig.container.scriptVerification(DiffGuardCredentialsCommand(defaultBaseHead, rigPublishedHead), &orchestration.ExecResult{})
	rig.container.scriptVerification("make test", &orchestration.ExecResult{})
}

// planLinesRun is every line of the plan check the container was asked to run.
func planLinesRun(rig *runnerRig) []string {
	rig.container.mu.Lock()
	defer rig.container.mu.Unlock()
	var lines []string
	for _, call := range rig.container.execs {
		line := strings.Join(call.Cmd, " ")
		if strings.Contains(line, "rev-list --first-parent") || strings.Contains(line, "diff-tree") {
			lines = append(lines, line)
		}
	}
	return lines
}

func openedPullRequests(rig *runnerRig) int {
	rig.forge.mu.Lock()
	defer rig.forge.mu.Unlock()
	return len(rig.forge.prs)
}

func TestRunner_PlanNotFirstIsSentBack(t *testing.T) {
	rig := newRunnerRig(t)
	rebindAINative(t, rig, func(b *ProjectBinding) {
		b.MaxReviewRounds = 1
		b.Forge.Labels[LabelEscalated] = "factory:escalated"
	})
	labelPlanEpic(rig)
	passDiffGuard(rig)
	rig.container.scriptVerification(planCommitsCommand(defaultBaseHead, rigPublishedHead), &orchestration.ExecResult{Stdout: "first-1\nsecond-2\n"})
	rig.container.scriptVerification(planChangedCommand("first-1", "docs/plans/25.md"), &orchestration.ExecResult{})
	// A branch the check let through would be approved and merged.
	rig.verdictOnPublish("APPROVED", "lgtm")
	rig.workerWrote()
	var pushedAtPrompt []int
	rig.agents.onPrompt = func(*orchestration.PromptSessionRequest) {
		pushedAtPrompt = append(pushedAtPrompt, len(rig.pushes()))
		rig.workerWrote()
	}

	// One round is allowed: the first refusal spends it on the worker, and the
	// second escalates, which shows that the refusal counted.
	err := rig.runner.Run(context.Background(), rig.job(t, "make test"))
	var escalated *EscalatedError
	if !errors.As(err, &escalated) {
		t.Fatalf("Run err = %v, want an escalation", err)
	}
	if !strings.Contains(escalated.Reason, "docs/plans/25.md") {
		t.Errorf("escalation reason = %q, want the plan named", escalated.Reason)
	}
	prompts := rig.agents.promptTexts()
	if len(prompts) != 2 {
		t.Fatalf("prompts = %d, want the first turn and one round", len(prompts))
	}
	if !strings.Contains(prompts[1], "docs/plans/25.md") || !strings.Contains(prompts[1], "first commit") {
		t.Errorf("the round does not say the first commit must carry the plan:\n%s", prompts[1])
	}
	if len(pushedAtPrompt) != 2 || pushedAtPrompt[1] != 0 {
		t.Errorf("pushes at each prompt = %v, want none before the round", pushedAtPrompt)
	}
	if prs := openedPullRequests(rig); prs != 0 {
		t.Fatalf("a branch without its plan reached review: %d pull request(s)", prs)
	}
	refusals := 0
	for _, detail := range rig.auditDetails(auditVerification) {
		if strings.HasPrefix(detail, "plan guard: refused: ") {
			refusals++
		}
	}
	if refusals != 2 {
		t.Errorf("audited refusals = %d, want 2", refusals)
	}
}

func TestRunner_PlanFirstReachesReview(t *testing.T) {
	rig := newRunnerRig(t)
	rebindAINative(t, rig, nil)
	labelPlanEpic(rig)
	passDiffGuard(rig)
	rig.container.scriptVerification(planCommitsCommand(defaultBaseHead, rigPublishedHead), &orchestration.ExecResult{Stdout: "first-1\n"})
	rig.container.scriptVerification(planChangedCommand("first-1", "docs/plans/25.md"), &orchestration.ExecResult{Stdout: "docs/plans/25.md\n"})
	rig.workerWrote()
	rig.verdictOnPublish("APPROVED", "lgtm")

	if err := rig.runner.Run(context.Background(), rig.job(t, "make test")); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if prs := openedPullRequests(rig); prs != 1 {
		t.Fatalf("pull requests = %d, want 1", prs)
	}
	if lines := planLinesRun(rig); len(lines) != 2 {
		t.Fatalf("plan lines = %v, want the two of one check", lines)
	}
}

// An ai-native branch whose issue is no epic is read, and runs no git command.
func TestRunner_IssueWithoutTheEpicLabelSkipsThePlanCheck(t *testing.T) {
	rig := newRunnerRig(t)
	rebindAINative(t, rig, nil)
	passDiffGuard(rig)
	rig.workerWrote()
	rig.verdictOnPublish("APPROVED", "lgtm")

	if err := rig.runner.Run(context.Background(), rig.job(t, "make test")); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if lines := planLinesRun(rig); len(lines) != 0 {
		t.Fatalf("an issue without the epic label ran the plan check: %v", lines)
	}
}

func TestRunner_PlanCheckThatFailsIsNotAPass(t *testing.T) {
	rig := newRunnerRig(t)
	rebindAINative(t, rig, nil)
	labelPlanEpic(rig)
	passDiffGuard(rig)
	rig.container.scriptVerification(planCommitsCommand(defaultBaseHead, rigPublishedHead), &orchestration.ExecResult{ExitCode: 128, Stderr: "fatal: bad revision\n"})
	rig.workerWrote()
	rig.verdictOnPublish("APPROVED", "lgtm")

	if err := rig.runner.Run(context.Background(), rig.job(t, "make test")); err == nil {
		t.Fatal("a plan check that failed let the run go on")
	}
	if prompts := rig.agents.promptTexts(); len(prompts) != 1 {
		t.Errorf("prompts = %d, want 1: a failed check is not the worker's round", len(prompts))
	}
	if prs := openedPullRequests(rig); prs != 0 {
		t.Fatalf("an unchecked branch reached review: %d pull request(s)", prs)
	}
}

func TestRunner_StandardProfileSkipsThePlanCheck(t *testing.T) {
	rig := newRunnerRig(t)
	rig.rebindVerification(t, "true")
	labelPlanEpic(rig)
	rig.workerWrote()
	rig.verdictOnPublish("APPROVED", "lgtm")
	if err := rig.runner.Run(context.Background(), rig.job(t, "true")); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if lines := planLinesRun(rig); len(lines) != 0 {
		t.Fatalf("the standard profile ran the plan check: %v", lines)
	}

	// The forge refuses every read and the run holds no session, so a check
	// that read the issue or ran a command would answer an error.
	run := planGuardRun(t, ProfileStandard, "issue/92-x")
	run.attempt.forge.(*fakeForge).getIssueErr = errors.New("the forge is down")
	if state, done, err := run.guardChain(context.Background()); state != "" || done || err != nil {
		t.Fatalf("guardChain = %q, %v, %v; want nothing done", state, done, err)
	}
}

// planGuardRun is a run on one branch whose issue 92 is an epic, with no
// session to run a command in.
func planGuardRun(t *testing.T, profile SDLCProfile, branch string) *runnerRun {
	t.Helper()
	run := resumeRun(t, &Delivery{Branch: branch, Base: "main", HeadSHA: guardTestHead}, nil)
	run.attempt.binding = &ProjectBinding{Profile: profile}
	run.attempt.forge.(*fakeForge).putIssue(92, "An epic", "epic")
	return run
}

func TestGuardChain_FailsClosed(t *testing.T) {
	t.Run("no checkout", func(t *testing.T) {
		run := planGuardRun(t, ProfileAINative, "issue/92-x")
		_, done, err := run.guardChain(context.Background())
		var missing *DiffGuardNoCheckoutError
		if !done || !errors.As(err, &missing) {
			t.Fatalf("done = %v, err = %v; want *DiffGuardNoCheckoutError", done, err)
		}
	})
	t.Run("issue read fails", func(t *testing.T) {
		run := planGuardRun(t, ProfileAINative, "issue/92-x")
		run.sessionID, run.containerDir = "session-1", "/w"
		down := errors.New("the forge is down")
		run.attempt.forge.(*fakeForge).getIssueErr = down
		if _, done, err := run.guardChain(context.Background()); !done || !errors.Is(err, down) {
			t.Fatalf("done = %v, err = %v; want the forge's error", done, err)
		}
	})
	t.Run("issue read answers nothing", func(t *testing.T) {
		run := planGuardRun(t, ProfileAINative, "issue/92-x")
		run.sessionID, run.containerDir = "session-1", "/w"
		run.attempt.forge.(*fakeForge).getIssueNil = true
		_, done, err := run.guardChain(context.Background())
		var missing *NotFoundError
		if !done || !errors.As(err, &missing) {
			t.Fatalf("done = %v, err = %v; want *NotFoundError", done, err)
		}
	})
	t.Run("a branch with no issue number is no epic branch", func(t *testing.T) {
		run := planGuardRun(t, ProfileAINative, "work/plain")
		run.sessionID, run.containerDir = "session-1", "/w"
		if state, done, err := run.guardChain(context.Background()); state != "" || done || err != nil {
			t.Fatalf("guardChain = %q, %v, %v; want nothing done", state, done, err)
		}
	})
}
