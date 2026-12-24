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
