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
	"encoding/json"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	softwarefactoryworker "github.com/jeremyhahn/go-quicbaas/deployments/agents/software-factory-worker"
	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
)

// hooksEnvRun is a run of the ai-native profile with every setting made, on an
// issue that carries the labels.
func hooksEnvRun(labels ...string) (*runnerRun, *fakeForge) {
	forge := newFakeForge()
	forge.putIssue(25, "Fix the thing", labels...)
	return &runnerRun{
		runner:   &Runner{hooks: &Hooks{}},
		job:      &orchestration.JobRun{Project: testOrchProject()},
		delivery: &Delivery{Base: "main"},
		attempt: &attempt{
			forge: forge,
			issue: 25,
			binding: &ProjectBinding{
				Profile: ProfileAINative,
				Hooks: HookConfig{
					Format:    []string{"make fmt", `sh -c "printf '%s\n' a b"`},
					Lint:      []string{"make lint"},
					BugLabels: []string{"Bug"},
					TestPaths: []string{"test/", `a "b" c.txt`},
				},
			},
		},
	}, forge
}

func TestWorkerHooksEnv_AINativeCarriesTheTasksSettings(t *testing.T) {
	run, _ := hooksEnvRun("task:ready", "bug")
	env, err := run.workerHooksEnv(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string][]string{
		softwarefactoryworker.EnvHookProtectedPaths: ProtectedPaths(ProfileAINative),
		softwarefactoryworker.EnvHookFormat:         run.attempt.binding.Hooks.Format,
		softwarefactoryworker.EnvHookLint:           run.attempt.binding.Hooks.Lint,
		softwarefactoryworker.EnvHookTestPaths:      run.attempt.binding.Hooks.TestPaths,
	} {
		var got []string
		if err := json.Unmarshal([]byte(env[name]), &got); err != nil {
			t.Fatalf("%s = %q: %v", name, env[name], err)
		}
		if !slices.Equal(got, want) {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
		if strings.ContainsAny(env[name], "\n\x00") {
			t.Errorf("%s is not one line: %q", name, env[name])
		}
	}
	if got := env[softwarefactoryworker.EnvHookBaseBranch]; got != "main" {
		t.Errorf("base branch = %q", got)
	}
	if got := env[softwarefactoryworker.EnvHookBugFix]; got != softwarefactoryworker.HookBugFix {
		t.Errorf("bug fix = %q", got)
	}
	if len(env) != 6 {
		t.Errorf("env = %v, want six variables", env)
	}
}

func TestWorkerHooksEnv_LeavesOutWhatTheBindingDoesNotSet(t *testing.T) {
	run, forge := hooksEnvRun("feature")
	env, err := run.workerHooksEnv(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if value, ok := env[softwarefactoryworker.EnvHookBugFix]; ok {
		t.Errorf("an issue that is no bug set the flag to %q", value)
	}
	// Without bug labels or test paths the issue is not read at all.
	forge.getIssueErr = errors.New("the forge is down")
	for _, hooks := range []HookConfig{{}, {BugLabels: []string{"bug"}}, {TestPaths: []string{"test/"}}} {
		run.attempt.binding.Hooks = hooks
		env, err = run.workerHooksEnv(context.Background())
		if err != nil {
			t.Fatalf("%+v: %v", hooks, err)
		}
		if want := 2 + len(hooks.TestPaths); len(env) != want {
			t.Errorf("%+v: env = %v, want %d variables", hooks, env, want)
		}
	}
}

func TestWorkerHooksEnv_AnyOtherProfileGetsNothing(t *testing.T) {
	run, forge := hooksEnvRun("bug")
	forge.getIssueErr = errors.New("the forge is down")
	for _, profile := range []SDLCProfile{ProfileStandard, ""} {
		run.attempt.binding.Profile = profile
		env, err := run.workerHooksEnv(context.Background())
		if err != nil || env != nil {
			t.Errorf("profile %q: env = %v, err = %v, want neither", profile, env, err)
		}
	}
}

// An issue that cannot be read is an error of the spawn, never a task that is
// taken for no bug fix.
func TestWorkerHooksEnv_AnUnreadableIssueFailsTheSpawn(t *testing.T) {
	run, forge := hooksEnvRun("bug")
	forge.getIssueErr = errors.New("the forge is down")
	if env, err := run.workerHooksEnv(context.Background()); !errors.Is(err, forge.getIssueErr) || env != nil {
		t.Errorf("env = %v, err = %v, want the read error alone", env, err)
	}
	if req, err := run.spawnRequest(context.Background()); !errors.Is(err, forge.getIssueErr) || req != nil {
		t.Errorf("spawn request = %v, err = %v, want the read error alone", req, err)
	}
}

// A run with no binding is refused with an error and never a panic.
func TestWorkerHooksEnv_ARunWithNoBindingIsRefused(t *testing.T) {
	unbound, _ := hooksEnvRun()
	unbound.attempt.binding = nil
	idle, _ := hooksEnvRun()
	idle.attempt = nil
	for name, run := range map[string]*runnerRun{"no binding": unbound, "no attempt": idle} {
		var invalid *InvalidInputError
		if env, err := run.workerHooksEnv(context.Background()); !errors.As(err, &invalid) || invalid.Field != "binding" || env != nil {
			t.Errorf("%s: env = %v, err = %v, want the binding refused", name, env, err)
		}
		invalid = nil
		if req, err := run.spawnRequest(context.Background()); !errors.As(err, &invalid) || invalid.Field != "binding" || req != nil {
			t.Errorf("%s: spawn request = %v, err = %v, want the binding refused", name, req, err)
		}
	}
}

func TestAddGitConfig_KeepsWhatIsThere(t *testing.T) {
	env := map[string]string{}
	for _, key := range []string{"a.one", "b.two"} {
		if err := addGitConfig(env, key, "value of "+key); err != nil {
			t.Fatal(err)
		}
	}
	if want := map[string]string{
		"GIT_CONFIG_COUNT": "2",
		"GIT_CONFIG_KEY_0": "a.one", "GIT_CONFIG_VALUE_0": "value of a.one",
		"GIT_CONFIG_KEY_1": "b.two", "GIT_CONFIG_VALUE_1": "value of b.two",
	}; !maps.Equal(env, want) {
		t.Errorf("env = %v, want %v", env, want)
	}
	if err := addGitConfig(map[string]string{"GIT_CONFIG_COUNT": "x"}, "a.one", "v"); err == nil {
		t.Error("a count that is no number was accepted")
	}
}

// TestRunner_OnlyAnAINativeWorkersGitReadsTheProfileHooks: the image sets no
// core.hooksPath, so a project of any other profile keeps its own hooks. The
// setting goes beside the module policy's rewrite and never over it.
func TestRunner_OnlyAnAINativeWorkersGitReadsTheProfileHooks(t *testing.T) {
	const rewrite = "https://github.com/acme/"
	for name, tc := range map[string]struct {
		profile SDLCProfile
		modules bool
		want    map[string]string
	}{
		"standard": {ProfileStandard, false, map[string]string{}},
		"standard with modules": {ProfileStandard, true, map[string]string{
			"GIT_CONFIG_COUNT": "1", "GIT_CONFIG_VALUE_0": rewrite,
		}},
		"ai-native": {ProfileAINative, false, map[string]string{
			"GIT_CONFIG_COUNT": "1", "GIT_CONFIG_KEY_0": "core.hooksPath", "GIT_CONFIG_VALUE_0": softwarefactoryworker.HooksDir,
		}},
		"ai-native with modules": {ProfileAINative, true, map[string]string{
			"GIT_CONFIG_COUNT": "2", "GIT_CONFIG_VALUE_0": rewrite,
			"GIT_CONFIG_KEY_1": "core.hooksPath", "GIT_CONFIG_VALUE_1": softwarefactoryworker.HooksDir,
		}},
	} {
		t.Run(name, func(t *testing.T) {
			settings := func(b *ProjectBinding) {
				oneRound(b)
				if tc.modules {
					b.Modules.RewritePrefix = rewrite
				}
			}
			rig := hookProofRig(t, settings)
			if tc.profile == ProfileAINative {
				rebindAINative(t, rig, settings)
			}
			// How the run ends is not what is judged here.
			runErr := rig.runner.Run(context.Background(), rig.job(t))
			if len(rig.agents.spawns) == 0 {
				t.Fatalf("nothing was spawned: %v", runErr)
			}
			got := map[string]string{}
			for key, value := range rig.agents.spawns[0].Env {
				if key == "GIT_CONFIG_KEY_0" && tc.modules {
					if !strings.HasPrefix(value, "url.") {
						t.Errorf("the module rewrite was replaced by %q", value)
					}
					continue
				}
				if strings.HasPrefix(key, "GIT_CONFIG_") {
					got[key] = value
				}
			}
			if !maps.Equal(got, tc.want) {
				t.Errorf("git configuration = %v, want %v", got, tc.want)
			}
		})
	}
}

// TestRunner_OnlyAnAINativeWorkerIsHandedHookSettings drives both profiles to
// their spawn.
func TestRunner_OnlyAnAINativeWorkerIsHandedHookSettings(t *testing.T) {
	for _, profile := range []SDLCProfile{ProfileStandard, ProfileAINative} {
		settings := func(b *ProjectBinding) {
			oneRound(b)
			b.Hooks = HookConfig{BugLabels: []string{"bug"}, TestPaths: []string{"test/"}}
		}
		rig := hookProofRig(t, settings)
		if profile == ProfileAINative {
			rebindAINative(t, rig, settings)
		}
		// How the run ends is not what is judged here.
		runErr := rig.runner.Run(context.Background(), rig.job(t))
		if len(rig.agents.spawns) == 0 {
			t.Fatalf("%s: nothing was spawned: %v", profile, runErr)
		}
		var names []string
		for name := range rig.agents.spawns[0].Env {
			if strings.HasPrefix(name, "QUICBAAS_HOOK_") {
				names = append(names, name)
			}
		}
		if want := map[SDLCProfile]int{ProfileStandard: 0, ProfileAINative: 4}[profile]; len(names) != want {
			t.Errorf("%s: hook variables = %v, want %d", profile, names, want)
		}
	}
}

// TestPublisher_CommitRunsNoHook: the hooks the environment names judge the
// worker's commit. A refusal of the daemon's own would end the attempt.
func TestPublisher_CommitRunsNoHook(t *testing.T) {
	r := newHookProofRepo(t)
	dir := t.TempDir()
	hook := filepath.Join(dir, "hooks", "pre-commit")
	if err := os.MkdirAll(filepath.Dir(hook), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(hook, []byte("#!/bin/sh\necho refused >&2\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	withHooks := func(spec *orchestration.ExecSpec) (*orchestration.ExecResult, error) {
		inner := *spec
		inner.Cmd = append([]string{"env", "GIT_CONFIG_COUNT=1",
			"GIT_CONFIG_KEY_0=core.hooksPath", "GIT_CONFIG_VALUE_0=" + filepath.Dir(hook)}, spec.Cmd...)
		return hookProofExec(&inner)
	}
	r.write(t, "pkg/x.go", "package x\n\nvar Changed = true\n")

	// The fixture's hook does refuse a commit that does not switch it off.
	r.run(t, "add", "--all")
	refused, err := withHooks(&orchestration.ExecSpec{Cmd: []string{"git", "commit", "-m", "x"}, WorkDir: r.dir})
	if err != nil || refused.ExitCode == 0 {
		t.Fatalf("the hook did not refuse: %+v, %v", refused, err)
	}

	pub := &publisher{exec: withHooks, project: testOrchProject(), taskID: testTask, admit: func() error { return nil }}
	committed, err := pub.Commit(publishPlan{WorkDir: r.dir, Branch: "main", Base: "main", Message: "Change x"})
	if err != nil || !committed {
		t.Fatalf("Commit = %v, %v, want a commit", committed, err)
	}
	if head := r.run(t, "rev-parse", "HEAD"); head == r.base {
		t.Error("HEAD did not move")
	}
}
