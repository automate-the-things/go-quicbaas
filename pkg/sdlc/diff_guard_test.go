package sdlc

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	softwarefactoryworker "github.com/jeremyhahn/go-quicbaas/deployments/agents/software-factory-worker"
	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
)

// guardExec is a container that answers the diff guard's two command lines
// from a script and records every line it was asked to run.
type guardExec struct {
	answers map[string]*orchestration.ExecResult
	ran     []string
	dirs    []string
}

func (g *guardExec) exec(spec *orchestration.ExecSpec) (*orchestration.ExecResult, error) {
	if len(spec.Cmd) != 3 || spec.Cmd[0] != verificationShell || spec.Cmd[1] != "-c" {
		return nil, &InvalidInputError{Field: "cmd", Message: "the guard runs the shell, -c and one line"}
	}
	g.ran = append(g.ran, spec.Cmd[2])
	g.dirs = append(g.dirs, spec.WorkDir)
	if answer, ok := g.answers[spec.Cmd[2]]; ok {
		return answer, nil
	}
	return nil, &InvalidInputError{Field: "cmd", Message: "unscripted: " + spec.Cmd[2]}
}

const (
	guardTestBaseCommit = "base-head-0"
	guardTestHead       = "head-1"

	// rigPublishedHead is the commit the runner rig's publisher answers for
	// rev-parse refs/heads/<branch> in the attempt's checkout, so it is the
	// head the daemon publishes and records as the delivery's head there.
	rigPublishedHead = "cloned-api"
)

func newGuardExec(paths string, gitleaks *orchestration.ExecResult) *guardExec {
	return &guardExec{answers: map[string]*orchestration.ExecResult{
		DiffGuardPathsCommand(guardTestBaseCommit, guardTestHead):       {Stdout: paths},
		DiffGuardCredentialsCommand(guardTestBaseCommit, guardTestHead): gitleaks,
	}}
}

func TestCheckPushedDiff_ProtectedPathRefused(t *testing.T) {
	g := newGuardExec(".github/workflows/ci.yml\npkg/x.go\n", &orchestration.ExecResult{})
	err := CheckPushedDiff(g.exec, "/work/repo", guardTestBaseCommit, guardTestHead, ProfileAINative)
	var refused *PushedDiffRefusedError
	if !errors.As(err, &refused) {
		t.Fatalf("err = %v, want *PushedDiffRefusedError", err)
	}
	if len(refused.Paths) != 1 || refused.Paths[0] != ".github/workflows/ci.yml" {
		t.Errorf("paths = %v, want only the workflow", refused.Paths)
	}
	if !strings.Contains(err.Error(), ".github/workflows/ci.yml") {
		t.Errorf("error %q does not name the path", err.Error())
	}
	for _, dir := range g.dirs {
		if dir != "/work/repo" {
			t.Errorf("a guard command ran in %q, want the checkout", dir)
		}
	}
}

func TestCheckPushedDiff_ReviewGuideIsProtected(t *testing.T) {
	g := newGuardExec("REVIEW.md\n", &orchestration.ExecResult{})
	var refused *PushedDiffRefusedError
	if err := CheckPushedDiff(g.exec, "/w", guardTestBaseCommit, guardTestHead, ProfileAINative); !errors.As(err, &refused) || refused.Paths[0] != "REVIEW.md" {
		t.Fatalf("err = %v, want REVIEW.md refused", err)
	}
	g = newGuardExec("docs/REVIEW.md\n.gitea/workflowsX\n", &orchestration.ExecResult{})
	if err := CheckPushedDiff(g.exec, "/w", guardTestBaseCommit, guardTestHead, ProfileAINative); err != nil {
		t.Fatalf("err = %v, want a near miss to pass", err)
	}
}

func TestCheckPushedDiff_CleanDiffPasses(t *testing.T) {
	g := newGuardExec("pkg/x.go\nREADME.md\n", &orchestration.ExecResult{})
	if err := CheckPushedDiff(g.exec, "/w", guardTestBaseCommit, guardTestHead, ProfileAINative); err != nil {
		t.Fatalf("err = %v, want a clean diff to pass", err)
	}
	if len(g.ran) != 2 {
		t.Fatalf("ran = %v, want the paths line and gitleaks", g.ran)
	}
}

func TestCheckPushedDiff_CredentialRefused(t *testing.T) {
	planted := "ghp_" + strings.Repeat("a1B2", 9)
	if redactSecrets(planted) == planted {
		t.Fatal("the planted secret is not a shape redaction knows")
	}
	g := newGuardExec("pkg/x.go\n", &orchestration.ExecResult{
		ExitCode: 1,
		Stdout:   "Finding: token = " + planted + "\nRuleID: github-pat\nFile: pkg/x.go\n",
		Stderr:   "leaks found: 1\n",
	})
	err := CheckPushedDiff(g.exec, "/w", guardTestBaseCommit, guardTestHead, ProfileAINative)
	var refused *PushedDiffRefusedError
	if !errors.As(err, &refused) {
		t.Fatalf("err = %v, want *PushedDiffRefusedError", err)
	}
	if !refused.Credentials {
		t.Error("the refusal does not say a credential was found")
	}
	if !strings.Contains(refused.Evidence, "github-pat") {
		t.Errorf("evidence = %q, want gitleaks' finding", refused.Evidence)
	}
	if strings.Contains(refused.Evidence, planted) || strings.Contains(err.Error(), planted) {
		t.Fatal("the refusal carries the planted secret")
	}
}

func TestCheckPushedDiff_MissingScannerIsAnOperatorFault(t *testing.T) {
	g := newGuardExec("pkg/x.go\n", &orchestration.ExecResult{ExitCode: 127, Stderr: "sh: gitleaks: not found\n"})
	err := CheckPushedDiff(g.exec, "/w", guardTestBaseCommit, guardTestHead, ProfileAINative)
	var unavailable *DiffGuardUnavailableError
	if !errors.As(err, &unavailable) {
		t.Fatalf("err = %v, want *DiffGuardUnavailableError", err)
	}
	if unavailable.Tool != "gitleaks" {
		t.Errorf("tool = %q, want gitleaks", unavailable.Tool)
	}
}

func TestCheckPushedDiff_ScannerErrorIsNotAPass(t *testing.T) {
	g := newGuardExec("pkg/x.go\n", &orchestration.ExecResult{ExitCode: 2, Stderr: "boom\n"})
	err := CheckPushedDiff(g.exec, "/w", guardTestBaseCommit, guardTestHead, ProfileAINative)
	if err == nil {
		t.Fatal("a scanner that failed passed the diff")
	}
	var refused *PushedDiffRefusedError
	if errors.As(err, &refused) {
		t.Fatalf("err = %v, want an error, not a refusal", err)
	}
	g = &guardExec{answers: map[string]*orchestration.ExecResult{
		DiffGuardPathsCommand(guardTestBaseCommit, guardTestHead): {ExitCode: 128, Stderr: "fatal: bad revision\n"},
	}}
	if err := CheckPushedDiff(g.exec, "/w", guardTestBaseCommit, guardTestHead, ProfileAINative); err == nil {
		t.Fatal("a git diff that failed passed the diff")
	}
}

func TestCheckPushedDiff_BadBaseRefused(t *testing.T) {
	for _, base := range []string{"", "main; rm -rf /", "a b", "$(x)", "`x`"} {
		g := &guardExec{}
		err := CheckPushedDiff(g.exec, "/w", base, guardTestHead, ProfileAINative)
		var invalid *InvalidInputError
		if !errors.As(err, &invalid) || invalid.Field != "base" {
			t.Errorf("base %q: err = %v, want InvalidInputError on base", base, err)
		}
		if len(g.ran) != 0 {
			t.Errorf("base %q: ran %v before refusing", base, g.ran)
		}
	}
}

func TestProtectedPaths_StandardHasNone(t *testing.T) {
	if paths := ProtectedPaths(ProfileStandard); len(paths) != 0 {
		t.Fatalf("standard protected paths = %v, want none", paths)
	}
	g := &guardExec{}
	if err := CheckPushedDiff(g.exec, "/w", guardTestBaseCommit, guardTestHead, ProfileStandard); err != nil || len(g.ran) != 0 {
		t.Fatalf("standard profile: err = %v, ran = %v; want nothing run", err, g.ran)
	}
	want := map[string]bool{"REVIEW.md": true, ".github/workflows/": true, ".gitea/workflows/": true}
	for _, p := range ProtectedPaths(ProfileAINative) {
		delete(want, p)
	}
	if len(want) != 0 {
		t.Fatalf("ai-native protected paths miss %v", want)
	}
}

// rebindAINative puts the rig's binding under the ai-native profile, with
// the issue carrying the acceptance criteria the profile's readiness wants.
func rebindAINative(t *testing.T, rig *runnerRig, mutate func(*ProjectBinding)) {
	t.Helper()
	if err := rig.rebind(context.Background(), func(b *ProjectBinding) {
		ai := aiNativeBinding()
		b.Profile = ai.Profile
		b.Verification = ai.Verification
		b.Reviewer = ai.Reviewer
		b.Review.RequireIndependentReviewer = true
		b.Review.RequireGreenChecks = true
		b.MergeTrain.Disabled = false
		b.Readiness.RequireAcceptanceCriteria = true
		b.Readiness.SkipDependencies = false
		if mutate != nil {
			mutate(b)
		}
	}); err != nil {
		t.Fatal(err)
	}
	rig.forge.mu.Lock()
	rig.forge.issues[25].Body = "The thing is broken.\n\n## Acceptance criteria\n\n- [ ] the thing works\n"
	rig.forge.mu.Unlock()
}

func (r *runnerRig) guardLinesRun() []string {
	r.container.mu.Lock()
	defer r.container.mu.Unlock()
	var lines []string
	for _, call := range r.container.execs {
		if len(call.Cmd) == 3 && call.Cmd[0] == verificationShell &&
			(strings.Contains(call.Cmd[2], "git --no-replace-objects diff --no-renames") || strings.Contains(call.Cmd[2], "gitleaks git ")) {
			lines = append(lines, call.Cmd[2])
		}
	}
	return lines
}

func TestRunner_BypassedHookDoesNotReachReview(t *testing.T) {
	rig := newRunnerRig(t)
	rebindAINative(t, rig, func(b *ProjectBinding) {
		b.MaxReviewRounds = 1
		b.Forge.Labels[LabelEscalated] = "factory:escalated"
	})
	rig.container.scriptVerification(DiffGuardPathsCommand(defaultBaseHead, rigPublishedHead), &orchestration.ExecResult{Stdout: "REVIEW.md\npkg/thing/x.go\n"})
	rig.workerWrote()

	err := rig.runner.Run(context.Background(), rig.job(t, "make test"))
	var escalated *EscalatedError
	if !errors.As(err, &escalated) {
		t.Fatalf("Run err = %v, want an escalation", err)
	}
	if !strings.Contains(escalated.Reason, "the pushed diff was refused") {
		t.Errorf("escalation reason = %q", escalated.Reason)
	}
	prompts := rig.agents.promptTexts()
	if len(prompts) != 2 {
		t.Fatalf("prompts = %d, want the first turn and one round", len(prompts))
	}
	if !strings.Contains(prompts[1], "REVIEW.md") {
		t.Errorf("the round did not name the protected path:\n%s", prompts[1])
	}
	rig.forge.mu.Lock()
	prs := len(rig.forge.prs)
	rig.forge.mu.Unlock()
	if prs != 0 {
		t.Fatalf("a refused diff reached review: %d pull request(s)", prs)
	}
}

func TestRunner_DiffGuardMissingScannerParks(t *testing.T) {
	rig := newRunnerRig(t)
	rebindAINative(t, rig, nil)
	rig.container.scriptVerification(DiffGuardPathsCommand(defaultBaseHead, rigPublishedHead), &orchestration.ExecResult{Stdout: "pkg/thing/x.go\n"})
	rig.container.scriptVerification(DiffGuardCredentialsCommand(defaultBaseHead, rigPublishedHead), &orchestration.ExecResult{ExitCode: 127, Stderr: "sh: gitleaks: not found\n"})
	rig.workerWrote()

	job := rig.job(t, "make test")
	if err := rig.runner.Run(context.Background(), job); err != nil && !errors.Is(err, ErrRunner) {
		t.Fatalf("Run: %v", err)
	}
	parked := job.Parked()
	if parked == nil {
		t.Fatal("the task was not parked")
	}
	if parked.FaultClass != orchestration.FaultConfigError {
		t.Fatalf("park fault class = %q, want %q", parked.FaultClass, orchestration.FaultConfigError)
	}
	if prompts := rig.agents.promptTexts(); len(prompts) != 1 {
		t.Fatalf("prompts = %d, want the first turn only: a missing scanner charges no round", len(prompts))
	}
}

func TestRunner_NoProfileRunsNoDiffGuard(t *testing.T) {
	rig := newRunnerRig(t)
	rig.rebindVerification(t, "true")
	rig.workerWrote()
	rig.verdictOnPublish("APPROVED", "lgtm")
	if err := rig.runner.Run(context.Background(), rig.job(t, "true")); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if lines := rig.guardLinesRun(); len(lines) != 0 {
		t.Fatalf("a binding with no profile ran the diff guard: %v", lines)
	}
}

func TestCheckPushedDiff_BadHeadRefused(t *testing.T) {
	for _, head := range []string{"", "HEAD", "origin/main", "a b", "$(x)", "-x"} {
		g := &guardExec{}
		err := CheckPushedDiff(g.exec, "/w", guardTestBaseCommit, head, ProfileAINative)
		var invalid *InvalidInputError
		if !errors.As(err, &invalid) || invalid.Field != "head" {
			t.Errorf("head %q: err = %v, want InvalidInputError on head", head, err)
		}
		if len(g.ran) != 0 {
			t.Errorf("head %q: ran %v before refusing", head, g.ran)
		}
	}
}

func TestCheckPushedDiff_RunsOnlyTheGivenCommits(t *testing.T) {
	g := newGuardExec("pkg/x.go\n", &orchestration.ExecResult{})
	if err := CheckPushedDiff(g.exec, "/w", guardTestBaseCommit, guardTestHead, ProfileAINative); err != nil {
		t.Fatalf("err = %v, want a clean diff to pass", err)
	}
	want := []string{
		DiffGuardPathsCommand(guardTestBaseCommit, guardTestHead),
		DiffGuardCredentialsCommand(guardTestBaseCommit, guardTestHead),
	}
	if len(g.ran) != len(want) {
		t.Fatalf("ran = %v, want %v", g.ran, want)
	}
	for i, line := range g.ran {
		if line != want[i] {
			t.Errorf("line %d = %q, want %q", i, line, want[i])
		}
		if strings.Contains(line, "HEAD") || strings.Contains(line, "origin/") {
			t.Errorf("line %q names a ref the worker can move", line)
		}
	}
}

func TestRunner_DiffGuardChecksThePublishedHeadNotTheWorkersRefs(t *testing.T) {
	planted := "ghp_" + strings.Repeat("a1B2", 9)
	cases := []struct {
		name     string
		paths    string
		gitleaks *orchestration.ExecResult
	}{
		{name: "protected path", paths: "REVIEW.md\npkg/thing/x.go\n", gitleaks: &orchestration.ExecResult{}},
		{name: "credential", paths: "pkg/thing/x.go\n", gitleaks: &orchestration.ExecResult{
			ExitCode: 1,
			Stdout:   "Finding: token = " + planted + "\nRuleID: github-pat\nFile: pkg/thing/x.go\n",
			Stderr:   "leaks found: 1\n",
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rig := newRunnerRig(t)
			rebindAINative(t, rig, func(b *ProjectBinding) {
				b.MaxReviewRounds = 1
				b.Forge.Labels[LabelEscalated] = "factory:escalated"
			})
			rig.container.mu.Lock()
			rig.container.baseHead = "base-head-fresh"
			rig.container.mu.Unlock()
			// What a worker that moved HEAD or origin/main would make the old
			// lines answer: an empty range that passes.
			rig.container.scriptVerification("git diff --no-renames --name-only origin/main...HEAD", &orchestration.ExecResult{Stdout: ""})
			rig.container.scriptVerification(`gitleaks git --no-banner --redact --exit-code 1 --log-opts="--no-merges origin/main..HEAD" .`, &orchestration.ExecResult{})
			rig.container.scriptVerification(DiffGuardPathsCommand("base-head-fresh", rigPublishedHead), &orchestration.ExecResult{Stdout: tc.paths})
			rig.container.scriptVerification(DiffGuardCredentialsCommand("base-head-fresh", rigPublishedHead), tc.gitleaks)
			rig.workerWrote()

			err := rig.runner.Run(context.Background(), rig.job(t, "make test"))
			var escalated *EscalatedError
			if !errors.As(err, &escalated) {
				t.Fatalf("Run err = %v, want an escalation", err)
			}
			if !strings.Contains(escalated.Reason, "the pushed diff was refused") {
				t.Errorf("escalation reason = %q", escalated.Reason)
			}
			rig.forge.mu.Lock()
			prs := len(rig.forge.prs)
			rig.forge.mu.Unlock()
			if prs != 0 {
				t.Fatalf("a refused diff reached review: %d pull request(s)", prs)
			}
			lines := rig.guardLinesRun()
			if len(lines) == 0 {
				t.Fatal("the diff guard ran no line")
			}
			for _, line := range lines {
				if !strings.Contains(line, "base-head-fresh") || !strings.Contains(line, rigPublishedHead) {
					t.Errorf("guard line %q is not pinned to the fetched base and the published head", line)
				}
				if strings.Contains(line, "HEAD") || strings.Contains(line, "origin/") {
					t.Errorf("guard line %q names a ref the worker can move", line)
				}
			}
			rig.container.mu.Lock()
			fetched := false
			for _, f := range rig.container.fetches {
				if f.Remote != testOrchProject().Git.RepoURL {
					continue
				}
				for _, ref := range f.Refs {
					if strings.Contains(ref, "main") {
						fetched = true
					}
				}
			}
			rig.container.mu.Unlock()
			if !fetched {
				t.Fatal("the daemon did not fetch the base itself")
			}
		})
	}
}

// guardFlagValue is the word after flag in a guard line ("" when absent).
func guardFlagValue(line, flag string) string {
	fields := strings.Fields(line)
	for i, f := range fields {
		if f == flag && i+1 < len(fields) {
			return fields[i+1]
		}
	}
	return ""
}

func TestDiffGuardCredentialsCommand_ConfigIgnoreAndSourceOutsideTheCheckout(t *testing.T) {
	line := DiffGuardCredentialsCommand(guardTestBaseCommit, guardTestHead)
	dir := softwarefactoryworker.GitleaksGuardDir
	if !strings.HasPrefix(dir, "/") {
		t.Fatalf("GitleaksGuardDir = %q, want an absolute path", dir)
	}
	fields := strings.Fields(line)
	for name, value := range map[string]string{
		"--config":               guardFlagValue(line, "--config"),
		"--gitleaks-ignore-path": guardFlagValue(line, "--gitleaks-ignore-path"),
		"the source argument":    fields[len(fields)-1],
	} {
		if value == "" || value == "." || !strings.HasPrefix(value, "/") {
			t.Errorf("%s = %q in %q, want an absolute path", name, value, line)
			continue
		}
		if value != dir && !strings.HasPrefix(value, dir+"/") {
			t.Errorf("%s = %q, want it under the image's %s", name, value, dir)
		}
		if strings.Contains(value, "..") {
			t.Errorf("%s = %q climbs out of %s", name, value, dir)
		}
	}
	scanner := strings.Index(line, "gitleaks git ")
	gitDir := strings.Index(line, "GIT_DIR=")
	if scanner < 0 || gitDir < 0 || gitDir > scanner {
		t.Errorf("credentials line %q does not set GIT_DIR= before running gitleaks", line)
	}
}

func TestProtectedPaths_GitleaksFilesAreProtected(t *testing.T) {
	protected := ProtectedPaths(ProfileAINative)
	for _, want := range []string{".gitleaks.toml", ".gitleaksignore"} {
		found := false
		for _, p := range protected {
			if p == want {
				found = true
			}
		}
		if !found {
			t.Errorf("ProtectedPaths(ai-native) = %v, missing %q", protected, want)
		}
		g := newGuardExec(want+"\n", &orchestration.ExecResult{})
		err := CheckPushedDiff(g.exec, "/w", guardTestBaseCommit, guardTestHead, ProfileAINative)
		var refused *PushedDiffRefusedError
		if !errors.As(err, &refused) {
			t.Errorf("a pushed %s: err = %v, want *PushedDiffRefusedError", want, err)
			continue
		}
		if len(refused.Paths) != 1 || refused.Paths[0] != want {
			t.Errorf("a pushed %s: paths = %v", want, refused.Paths)
		}
	}
	g := newGuardExec("docs/.gitleaksignore\n", &orchestration.ExecResult{})
	if err := CheckPushedDiff(g.exec, "/w", guardTestBaseCommit, guardTestHead, ProfileAINative); err != nil {
		t.Errorf("docs/.gitleaksignore: err = %v, want a pass", err)
	}
}

func TestCheckPushedDiff_MissingGuardConfigIsAnOperatorFault(t *testing.T) {
	dir := softwarefactoryworker.GitleaksGuardDir
	line := DiffGuardCredentialsCommand(guardTestBaseCommit, guardTestHead)
	scanner := strings.Index(line, "gitleaks git ")
	for _, check := range []string{"[ -r " + dir + "/gitleaks.toml ]", "[ -r " + dir + "/.gitleaksignore ]"} {
		at := strings.Index(line, check)
		if at < 0 || scanner < 0 || at > scanner {
			t.Errorf("credentials line %q does not check %q before running gitleaks", line, check)
		}
	}
	g := newGuardExec("pkg/x.go\n", &orchestration.ExecResult{ExitCode: 127, Stderr: dir + " is not on the worker image\n"})
	err := CheckPushedDiff(g.exec, "/w", guardTestBaseCommit, guardTestHead, ProfileAINative)
	var unavailable *DiffGuardUnavailableError
	if !errors.As(err, &unavailable) {
		t.Fatalf("err = %v, want *DiffGuardUnavailableError", err)
	}
}

func TestDiffGuardLines_DisableReplaceObjectsAndGrafts(t *testing.T) {
	for _, c := range []struct {
		line, tool string
	}{
		{DiffGuardPathsCommand(guardTestBaseCommit, guardTestHead), "git "},
		{DiffGuardCredentialsCommand(guardTestBaseCommit, guardTestHead), "gitleaks "},
	} {
		fields := strings.Fields(c.line)
		tool := -1
		for i, f := range fields {
			if f+" " == c.tool {
				tool = i
				break
			}
		}
		if tool < 0 {
			t.Errorf("guard line %q runs no %q", c.line, c.tool)
			continue
		}
		replace, graft := false, false
		for _, f := range fields[:tool] {
			if f == "GIT_NO_REPLACE_OBJECTS=1" {
				replace = true
			}
			if file, ok := strings.CutPrefix(f, "GIT_GRAFT_FILE="); ok && strings.HasPrefix(file, "/") {
				graft = true
			}
		}
		if !replace {
			t.Errorf("guard line %q does not set GIT_NO_REPLACE_OBJECTS=1 before %q", c.line, c.tool)
		}
		if !graft {
			t.Errorf("guard line %q does not set an absolute GIT_GRAFT_FILE= before %q", c.line, c.tool)
		}
		before := map[string]bool{}
		for _, f := range fields[:tool] {
			before[f] = true
		}
		for _, want := range []string{
			"GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null",
			"GIT_CONFIG_COUNT=1", "GIT_CONFIG_KEY_0=core.attributesFile", "GIT_CONFIG_VALUE_0=/dev/null",
		} {
			if !before[want] {
				t.Errorf("guard line %q does not set %s before %q", c.line, want, c.tool)
			}
		}
	}
	credentials := DiffGuardCredentialsCommand(guardTestBaseCommit, guardTestHead)
	_, logOpts, ok := strings.Cut(credentials, `--log-opts="`)
	logOpts, _, _ = strings.Cut(logOpts, `"`)
	if !ok {
		t.Errorf("credentials line %q passes gitleaks no --log-opts", credentials)
	}
	for _, want := range []string{"--text", "--no-textconv", "--no-ext-diff"} {
		if !slices.Contains(strings.Fields(logOpts), want) {
			t.Errorf("credentials line's --log-opts %q lacks %s", logOpts, want)
		}
	}
	if paths := DiffGuardPathsCommand(guardTestBaseCommit, guardTestHead); !strings.Contains(paths, "git --no-replace-objects diff") {
		t.Errorf("paths line %q does not run git --no-replace-objects diff", paths)
	}
}
