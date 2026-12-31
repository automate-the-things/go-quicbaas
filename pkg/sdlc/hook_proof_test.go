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
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
)

// =============================================================================
// The daemon's proof of a binding's hook settings, before review
// =============================================================================

// hookProofEnv is a clean git environment: no system or global config, so no
// signing, and one fixed author and committer.
func hookProofEnv() []string {
	return append(os.Environ(),
		"GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_AUTHOR_NAME=fixture", "GIT_AUTHOR_EMAIL=fixture@example.test",
		"GIT_COMMITTER_NAME=fixture", "GIT_COMMITTER_EMAIL=fixture@example.test",
	)
}

// hookProofRepo is a real repository whose base commit holds one source file
// and one test.
type hookProofRepo struct {
	dir  string
	base string
}

func newHookProofRepo(t *testing.T) *hookProofRepo {
	t.Helper()
	r := &hookProofRepo{dir: t.TempDir()}
	r.run(t, "init", "-q", "-b", "main")
	r.write(t, "pkg/x.go", "package x\n")
	r.write(t, "test/x_test.go", "package test\n\n// the test the base holds\n")
	r.base = r.commit(t, "base")
	return r
}

func (r *hookProofRepo) run(t *testing.T, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = r.dir
	cmd.Env = hookProofEnv()
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func (r *hookProofRepo) write(t *testing.T, name, content string) {
	t.Helper()
	full := filepath.Join(r.dir, name)
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func (r *hookProofRepo) commit(t *testing.T, message string) string {
	t.Helper()
	r.run(t, "add", "--all")
	r.run(t, "commit", "-q", "-m", message)
	return r.run(t, "rev-parse", "HEAD")
}

// hookProofExec runs a guard line for real in the directory it names.
func hookProofExec(spec *orchestration.ExecSpec) (*orchestration.ExecResult, error) {
	cmd := exec.Command(spec.Cmd[0], spec.Cmd[1:]...)
	cmd.Dir = spec.WorkDir
	cmd.Env = hookProofEnv()
	var stdout, stderr strings.Builder
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	result := &orchestration.ExecResult{}
	if err := cmd.Run(); err != nil {
		var exit *exec.ExitError
		if !errors.As(err, &exit) {
			return nil, err
		}
		result.ExitCode = exit.ExitCode()
	}
	result.Stdout, result.Stderr = stdout.String(), stderr.String()
	return result, nil
}

// lockedHooks locks test/ for an issue labelled Bug.
func lockedHooks() HookConfig {
	return HookConfig{BugLabels: []string{"Bug"}, TestPaths: []string{"test/"}}
}

func TestCheckTestsLocked_BugFixEditingABaseTestRefused(t *testing.T) {
	const locked = "test/x_test.go"
	cases := []struct {
		name   string
		change func(t *testing.T, r *hookProofRepo)
	}{
		{"edited", func(t *testing.T, r *hookProofRepo) { r.write(t, locked, "package test\n") }},
		{"deleted", func(t *testing.T, r *hookProofRepo) { r.run(t, "rm", "-q", locked) }},
		{"renamed", func(t *testing.T, r *hookProofRepo) { r.run(t, "mv", locked, "test/y_test.go") }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := newHookProofRepo(t)
			tc.change(t, r)
			head := r.commit(t, tc.name)
			err := CheckTestsLocked(hookProofExec, r.dir, r.base, head, lockedHooks(), []string{"task:ready", "bug"})
			var refused *PushedDiffRefusedError
			if !errors.As(err, &refused) {
				t.Fatalf("err = %v, want *PushedDiffRefusedError", err)
			}
			if !slices.Equal(refused.LockedTests, []string{locked}) {
				t.Errorf("locked tests = %q, want only %q", refused.LockedTests, locked)
			}
			if !strings.Contains(err.Error(), "it changes locked test file(s) "+locked) {
				t.Errorf("error %q does not name the locked test", err)
			}
		})
	}
}

func TestCheckTestsLocked_BugFixAddingATestPasses(t *testing.T) {
	r := newHookProofRepo(t)
	r.write(t, "test/fix_test.go", "package test\n")
	r.write(t, "pkg/x.go", "package x\n\nvar Fixed = true\n")
	head := r.commit(t, "fix")
	if err := CheckTestsLocked(hookProofExec, r.dir, r.base, head, lockedHooks(), []string{"bug"}); err != nil {
		t.Fatalf("err = %v, want a new test file and a changed source file to pass", err)
	}
}

func TestCheckTestsLocked_NotABugFixPasses(t *testing.T) {
	r := newHookProofRepo(t)
	r.write(t, "test/x_test.go", "package test\n")
	head := r.commit(t, "edit")
	noLabels, noPaths := lockedHooks(), lockedHooks()
	noLabels.BugLabels = nil
	noPaths.TestPaths = nil
	for _, tc := range []struct {
		name   string
		hooks  HookConfig
		labels []string
	}{
		{"no bug label on the issue", lockedHooks(), []string{"enhancement", "bugfix"}},
		{"no bug labels set", noLabels, []string{"bug"}},
		{"no test paths set", noPaths, []string{"bug"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			run := func(spec *orchestration.ExecSpec) (*orchestration.ExecResult, error) {
				t.Errorf("the check ran %v", spec.Cmd)
				return hookProofExec(spec)
			}
			if err := CheckTestsLocked(run, r.dir, r.base, head, tc.hooks, tc.labels); err != nil {
				t.Fatalf("err = %v, want a pass", err)
			}
		})
	}
}

func TestCheckTestsLocked_TestPathsMatchAsProtectedPathsDo(t *testing.T) {
	r := newHookProofRepo(t)
	r.write(t, "test/x_test.go", "package test\n")
	head := r.commit(t, "edit")
	for entry, want := range map[string]bool{
		"test/": true, "test/x_test.go": true,
		"test": false, "test/*": false, "x_test.go": false, "": false, " ": false,
	} {
		hooks := HookConfig{BugLabels: []string{"bug"}, TestPaths: []string{entry}}
		err := CheckTestsLocked(hookProofExec, r.dir, r.base, head, hooks, []string{"bug"})
		var refused *PushedDiffRefusedError
		if got := errors.As(err, &refused); got != want || (err != nil && !got) {
			t.Errorf("test path %q: err = %v, want refused = %t", entry, err, want)
		}
	}
}

func TestCheckTestsLocked_AFailedListingIsNotAPass(t *testing.T) {
	unknown := strings.Repeat("0", 40)
	r := newHookProofRepo(t)
	answers := map[string]sessionExecFunc{
		"git fails": hookProofExec,
		"exec fails": func(*orchestration.ExecSpec) (*orchestration.ExecResult, error) {
			return nil, errors.New("the container is gone")
		},
		"no result": func(*orchestration.ExecSpec) (*orchestration.ExecResult, error) { return nil, nil },
	}
	for name, run := range answers {
		err := CheckTestsLocked(run, r.dir, r.base, unknown, lockedHooks(), []string{"bug"})
		var refused *PushedDiffRefusedError
		if err == nil || errors.As(err, &refused) {
			t.Errorf("%s: err = %v, want an error that is not a refusal", name, err)
		}
	}
	for _, bad := range []string{"", "HEAD", "origin/main", "$(x)"} {
		if err := CheckTestsLocked(hookProofExec, r.dir, r.base, bad, lockedHooks(), []string{"bug"}); !errors.Is(err, ErrInvalidInput) {
			t.Errorf("head %q: err = %v, want refused input", bad, err)
		}
	}
}

// oneRound bounds the run to one round and names the label an exhausted run
// is parked under.
func oneRound(b *ProjectBinding) {
	b.MaxReviewRounds = 1
	b.Forge.Labels[LabelEscalated] = "factory:escalated"
}

// hookProofRig is the runner rig under a binding whose hooks and verification
// are the test's own, with work the checkout has not committed. A published
// pull request is approved at once, so work a check fails to stop ends the run
// instead of waiting for a review.
func hookProofRig(t *testing.T, mutate func(*ProjectBinding)) *runnerRig {
	t.Helper()
	rig := newRunnerRig(t)
	if err := rig.rebind(context.Background(), func(b *ProjectBinding) {
		b.Verification = nil
		mutate(b)
	}); err != nil {
		t.Fatal(err)
	}
	rig.workerWrote()
	rig.verdictOnPublish("APPROVED", "lgtm")
	return rig
}

// requireSentBack asserts that the run spent its one round for reason, that
// the round's prompt carries every want, and that nothing reached review.
func requireSentBack(t *testing.T, rig *runnerRig, err error, reason string, want ...string) {
	t.Helper()
	var escalated *EscalatedError
	if !errors.As(err, &escalated) {
		t.Fatalf("Run err = %v, want an escalation", err)
	}
	if !strings.Contains(escalated.Reason, reason) {
		t.Errorf("escalation reason = %q, want %q in it", escalated.Reason, reason)
	}
	prompts := rig.agents.promptTexts()
	if len(prompts) != 2 {
		t.Fatalf("prompts = %d, want the first turn and one round", len(prompts))
	}
	for _, text := range want {
		if !strings.Contains(prompts[1], text) {
			t.Errorf("the round does not carry %q:\n%s", text, prompts[1])
		}
	}
	rig.forge.mu.Lock()
	defer rig.forge.mu.Unlock()
	if len(rig.forge.prs) != 0 {
		t.Fatalf("refused work reached review: %d pull request(s)", len(rig.forge.prs))
	}
}

func TestRunner_LockedTestChangeIsSentBack(t *testing.T) {
	rig := hookProofRig(t, func(b *ProjectBinding) {
		oneRound(b)
		b.Hooks = HookConfig{BugLabels: []string{"bug"}, TestPaths: []string{"test/"}}
	})
	// The branch head is clean; what the checkout has not committed is not.
	// Each of the two turns is snapshotted once.
	rig.container.scriptVerification(TestsLockedPathsCommand(defaultBaseHead, rigPublishedHead), &orchestration.ExecResult{})
	for _, snapshot := range []string{"snapshot-1", "snapshot-2"} {
		rig.container.scriptVerification(TestsLockedPathsCommand(defaultBaseHead, snapshot),
			&orchestration.ExecResult{Stdout: "pkg/thing/x.go\x00test/thing_test.go\x00"})
	}

	err := rig.runner.Run(context.Background(), rig.job(t))
	requireSentBack(t, rig, err, "the pushed diff was refused", "test/thing_test.go", "with a new test file")
	rig.container.mu.Lock()
	defer rig.container.mu.Unlock()
	if want := mergeResultIndex(rig.container.checkout); !slices.Contains(rig.container.removals, want) {
		t.Errorf("removals = %v, want the snapshot's throwaway index %s", rig.container.removals, want)
	}
}

// TestFormatChangesCommand_ListsWhatAFormatterChanged runs the line against
// real git: a clean tree lists nothing, and an edit, a deletion, a rename and a
// new file are each listed by the path alone.
func TestFormatChangesCommand_ListsWhatAFormatterChanged(t *testing.T) {
	r := newHookProofRepo(t)
	changed, err := formatChanges(hookProofExec, r.dir)
	if err != nil || len(changed) != 0 {
		t.Fatalf("a clean tree: changed = %v, err = %v, want nothing", changed, err)
	}
	r.write(t, "new dir/a b.go", "package a\n")
	r.run(t, "mv", "test/x_test.go", "test/y_test.go")
	changed, err = formatChanges(hookProofExec, r.dir)
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(changed)
	if want := []string{"new dir/a b.go", "test/x_test.go", "test/y_test.go"}; !slices.Equal(changed, want) {
		t.Errorf("changed = %v, want %v", changed, want)
	}
}

func TestFormatChanges_AFailedListingIsNotAPass(t *testing.T) {
	for name, run := range map[string]sessionExecFunc{
		"exec fails": func(*orchestration.ExecSpec) (*orchestration.ExecResult, error) {
			return nil, errors.New("the container is gone")
		},
		"no result": func(*orchestration.ExecSpec) (*orchestration.ExecResult, error) { return nil, nil },
		"git fails": func(*orchestration.ExecSpec) (*orchestration.ExecResult, error) {
			return &orchestration.ExecResult{ExitCode: 128, Stderr: "fatal: not a git repository"}, nil
		},
		"no path": func(*orchestration.ExecSpec) (*orchestration.ExecResult, error) {
			return &orchestration.ExecResult{Stdout: " M \x00"}, nil
		},
	} {
		if changed, err := formatChanges(run, "/workspace/api"); err == nil {
			t.Errorf("%s: changed = %v and no error", name, changed)
		}
	}
}

// ranIn answers the directories command ran in, in order.
func ranIn(rig *runnerRig, command string) []string {
	rig.container.mu.Lock()
	defer rig.container.mu.Unlock()
	var dirs []string
	for _, call := range rig.container.execs {
		if len(call.Cmd) == 3 && call.Cmd[0] == verificationShell && call.Cmd[2] == command {
			dirs = append(dirs, call.WorkDir)
		}
	}
	return dirs
}

// requireNoWorktree asserts that no throwaway worktree outlived the run.
func requireNoWorktree(t *testing.T, rig *runnerRig) {
	t.Helper()
	rig.container.mu.Lock()
	defer rig.container.mu.Unlock()
	if len(rig.container.worktrees) != 0 {
		t.Errorf("the throwaway worktree outlived the attempt: %v", rig.container.worktrees)
	}
}

func TestRunner_UnformattedHeadIsSentBack(t *testing.T) {
	rig := hookProofRig(t, func(b *ProjectBinding) {
		oneRound(b)
		b.Hooks = HookConfig{Format: []string{"make fmt"}}
	})
	rig.container.scriptMergeResultVerification("make fmt", &orchestration.ExecResult{})
	rig.container.scriptMergeResultVerification(FormatChangesCommand(), &orchestration.ExecResult{Stdout: " M pkg/thing/x.go\x00"})

	err := rig.runner.Run(context.Background(), rig.job(t, "make fmt"))
	requireSentBack(t, rig, err, "the pushed head is not formatted", "- pkg/thing/x.go\n", "- make fmt\n", "commit the formatted files")
	requireNoWorktree(t, rig)
	// The formatter judged the work, uncommitted files included.
	if adds := rig.container.worktreeAdds; len(adds) != 2 || adds[0].Ref != "snapshot-1" {
		t.Errorf("worktree adds = %+v, want one for each turn, the first from snapshot-1", adds)
	}
}

func TestRunner_FormattedHeadGoesOn(t *testing.T) {
	rig := hookProofRig(t, func(b *ProjectBinding) {
		b.Hooks = HookConfig{Format: []string{"make fmt"}}
		b.Verification = []string{"make test"}
	})
	rig.container.scriptMergeResultVerification("make fmt", &orchestration.ExecResult{})
	rig.container.scriptMergeResultVerification(FormatChangesCommand(), &orchestration.ExecResult{})
	rig.container.scriptVerification("make test", &orchestration.ExecResult{Stdout: "ok\n"})

	if err := rig.runner.Run(context.Background(), rig.job(t, "make fmt", "make test")); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if prompts := rig.agents.promptTexts(); len(prompts) != 1 {
		t.Fatalf("prompts = %d, want the first turn alone", len(prompts))
	}
	rig.forge.mu.Lock()
	if len(rig.forge.prs) != 1 {
		t.Errorf("pull requests = %d, want one", len(rig.forge.prs))
	}
	rig.forge.mu.Unlock()
	checkout := rig.container.checkout
	if dirs := ranIn(rig, "make fmt"); !slices.Equal(dirs, []string{mergeResultDir(checkout)}) {
		t.Errorf("the formatter ran in %v, want the throwaway worktree alone", dirs)
	}
	if dirs := ranIn(rig, "make test"); !slices.Equal(dirs, []string{checkout}) {
		t.Errorf("verification ran in %v, want the checkout %s", dirs, checkout)
	}
	requireNoWorktree(t, rig)
}

func TestRunner_FormatCommandFailureIsSentBack(t *testing.T) {
	rig := hookProofRig(t, func(b *ProjectBinding) {
		oneRound(b)
		b.Hooks = HookConfig{Format: []string{"make fmt"}}
	})
	rig.container.scriptMergeResultVerification("make fmt", &orchestration.ExecResult{
		ExitCode: 2, Stderr: "x.go:3:1: expected declaration\n",
	})

	err := rig.runner.Run(context.Background(), rig.job(t, "make fmt"))
	requireSentBack(t, rig, err, "the format command failed", "make fmt", "x.go:3:1: expected declaration")
	requireNoWorktree(t, rig)
}

// TestRunner_AFormatWorktreeThatWillNotGoIsAudited: the clean-up failure is on
// the record and the formatter's answer still decides the round.
func TestRunner_AFormatWorktreeThatWillNotGoIsAudited(t *testing.T) {
	rig := hookProofRig(t, func(b *ProjectBinding) {
		b.Hooks = HookConfig{Format: []string{"make fmt"}}
	})
	rig.container.scriptMergeResultVerification("make fmt", &orchestration.ExecResult{})
	rig.container.scriptMergeResultVerification(FormatChangesCommand(), &orchestration.ExecResult{})
	rig.container.worktreeRemoveErr = errors.New("device or resource busy")

	if err := rig.runner.Run(context.Background(), rig.job(t, "make fmt")); err != nil {
		t.Fatalf("Run: %v", err)
	}
	audits := strings.Join(rig.auditDetails(auditVerification), "\n")
	for _, want := range []string{"the format worktree was not thrown away", "device or resource busy", "format: passed"} {
		if !strings.Contains(audits, want) {
			t.Errorf("the job does not record %q:\n%s", want, audits)
		}
	}
}

// TestRunner_LintFailureIsSentBack has no verification commands: lint runs
// without them.
func TestRunner_LintFailureIsSentBack(t *testing.T) {
	rig := hookProofRig(t, func(b *ProjectBinding) {
		oneRound(b)
		b.Hooks = HookConfig{Lint: []string{"make lint"}}
	})
	rig.container.scriptVerification("make lint", &orchestration.ExecResult{
		ExitCode: 1, Stdout: "x.go:3:1: unused variable\n",
	})

	err := rig.runner.Run(context.Background(), rig.job(t, "make lint"))
	requireSentBack(t, rig, err, "lint failed", "make lint", "x.go:3:1: unused variable")
}

func TestRunner_LintWithoutAMergeResultIsAudited(t *testing.T) {
	rig := hookProofRig(t, func(b *ProjectBinding) {
		b.Hooks = HookConfig{Lint: []string{"make lint"}}
	})
	rig.container.baseMissing = true
	if err := rig.runner.Run(context.Background(), rig.job(t, "make lint")); err == nil {
		t.Fatal("lint that could not prepare its tree let the run go on")
	}
	if audits := strings.Join(rig.auditDetails(auditVerification), "\n"); !strings.Contains(audits, "lint: failed: ") {
		t.Errorf("the job does not record why lint did not run:\n%s", audits)
	}
}

// TestRunner_LintRunsOnTheMergeResult: behind its base, lint and verification
// each judge a merge result of their own, and both are thrown away.
func TestRunner_LintRunsOnTheMergeResult(t *testing.T) {
	rig := hookProofRig(t, func(b *ProjectBinding) {
		b.Hooks = HookConfig{Lint: []string{"make lint"}}
		b.Verification = []string{"make test"}
	})
	rig.container.behind = 1
	rig.container.scriptMergeResultVerification("make lint", &orchestration.ExecResult{})
	rig.container.scriptMergeResultVerification("make test", &orchestration.ExecResult{})

	if err := rig.runner.Run(context.Background(), rig.job(t, "make lint", "make test")); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if adds := rig.container.worktreeAdds; len(adds) != 2 {
		t.Errorf("worktree adds = %+v, want one for lint and one for verification", adds)
	}
	requireNoWorktree(t, rig)
}

func TestRunner_HookCommandOutsideTheAllowlistStartsNoWorker(t *testing.T) {
	for want, hooks := range map[string]HookConfig{
		`hooks.format[1] "make fmt"`: {Format: []string{"true", " make fmt "}},
		`hooks.lint[0] "make lint"`:  {Format: []string{"true"}, Lint: []string{"make lint"}},
	} {
		t.Run(want, func(t *testing.T) {
			rig := hookProofRig(t, func(b *ProjectBinding) { b.Hooks = hooks })
			job := rig.job(t, "true")
			if err := rig.runner.Run(context.Background(), job); err != nil && !errors.Is(err, ErrRunner) {
				t.Fatalf("Run: %v", err)
			}
			if got := len(rig.agents.promptTexts()); got != 0 || rig.agents.sessionCount() != 0 {
				t.Fatalf("a worker was started for a command this node refuses: %d prompt(s)", got)
			}
			parked := job.Parked()
			if parked == nil {
				t.Fatal("the task was not parked")
			}
			if parked.FaultClass != orchestration.FaultConfigError || !strings.Contains(parked.Message, want) {
				t.Errorf("park = %q (%s), want a config error naming %s", parked.Message, parked.FaultClass, want)
			}
			err := (&ProjectBinding{Hooks: hooks}).checkHookCommands(testGuard(t, "true"))
			if !errors.Is(err, ErrInvalidInput) || !errors.Is(err, orchestration.ErrCommandRefused) {
				t.Errorf("err = %v, want refused input and a refused command", err)
			}
		})
	}
}
