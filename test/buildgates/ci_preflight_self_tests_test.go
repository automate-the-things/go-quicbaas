package buildgates

// Issue #4069: preflight runs the Python self-tests of the workflow files on
// a pull request only when its diff has a CI file; every other event, and any
// doubt, runs them.

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

const (
	selfTestScopeStep = "Do the workflow self-tests apply?"
	notHeldIf         = `${{ steps.guard.outputs.verdict != 'held' }}`
	selfTestIf        = `${{ steps.guard.outputs.verdict != 'held' && steps.selftests.outputs.run != 'false' }}`
)

// selfTestRunRe is the run of a workflow self-test step.
var selfTestRunRe = regexp.MustCompile(`^python3 -I (?:\S*/)?testdata/\S+-tests\.py(?:\s|$)`)

// TestPreflightSelfTestScope runs the scope step's script, as it stands, on a
// repository of two commits.
func TestPreflightSelfTestScope(t *testing.T) {
	script := scalar(ciStepNode(t, "preflight", selfTestScopeStep), "run")
	write := func(paths ...string) func(*testing.T, string) {
		return func(t *testing.T, dir string) {
			for _, p := range paths {
				writeRepoFile(t, dir, p, "changed\n")
			}
		}
	}
	const unknownSHA = "1111111111111111111111111111111111111111"
	for _, c := range []struct {
		name, event, base string // base: empty for the first commit
		change            func(*testing.T, string)
		want              string
		notice            bool
	}{
		{name: "a Go file", event: "pull_request", change: write("pkg/a.go"), want: "false"},
		{name: "a workflow", event: "pull_request", change: write("pkg/a.go", ".github/workflows/x.yml"), want: "true"},
		{name: "a CI script", event: "pull_request", change: write("scripts/ci-x.sh"), want: "true"},
		{name: "a file moved out of .github", event: "pull_request", change: func(t *testing.T, dir string) {
			writeRepoFile(t, dir, "docs/.keep", "")
			runGit(t, dir, "mv", ".github/old.yml", "docs/old.yml")
		}, want: "true"},
		{name: "a non-ASCII name under .github", event: "pull_request", change: write(".github/é.yml"), want: "true"},
		{name: "a quoted name under .github", event: "pull_request", change: write(".github/a\"b.yml"), want: "true"},
		{name: ".github below docs", event: "pull_request", change: write("docs/.github/x"), want: "false"},
		{name: "a script that only starts with ci", event: "pull_request", change: write("scripts/cite.sh"), want: "false"},
		{name: "an unknown base", event: "pull_request", base: unknownSHA, change: write("pkg/a.go"), want: "true", notice: true},
		{name: "an empty diff", event: "pull_request", change: func(*testing.T, string) {}, want: "true"},
		{name: "a merge group", event: "merge_group", change: write("pkg/a.go"), want: "true"},
		{name: "a push", event: "push", change: write("pkg/a.go"), want: "true"},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			runGit(t, dir, "init", "-q")
			writeRepoFile(t, dir, "pkg/a.go", "package a\n")
			writeRepoFile(t, dir, ".github/old.yml", "a: workflow\nwith: lines\n")
			runGit(t, dir, "add", "-A")
			runGit(t, dir, "commit", "-q", "-m", "base")
			base := c.base
			if base == "" {
				base = runGit(t, dir, "rev-parse", "HEAD")
			}
			c.change(t, dir)
			runGit(t, dir, "add", "-A")
			runGit(t, dir, "commit", "-q", "--allow-empty", "-m", "change")

			output := filepath.Join(t.TempDir(), "output")
			log, ok := runStepScript(t, dir, script, map[string]string{
				"EVENT": c.event, "BASE_SHA": base, "GITHUB_OUTPUT": output,
			})
			if !ok {
				t.Fatalf("the step failed:\n%s", log)
			}
			got, err := os.ReadFile(output)
			if err != nil {
				t.Fatalf("read the step's output: %v", err)
			}
			if string(got) != "run="+c.want+"\n" {
				t.Errorf("output %q, want run=%s; log:\n%s", got, c.want, log)
			}
			if strings.Contains(log, "::notice::") != c.notice {
				t.Errorf("a notice in the log: want %v; log:\n%s", c.notice, log)
			}
			line := "The workflow self-tests run."
			if c.want == "false" {
				line = "The workflow self-tests do not run"
			}
			if !strings.Contains(log, line) {
				t.Errorf("the log does not say %q:\n%s", line, log)
			}
		})
	}
}

// TestPreflightSelfTestSteps: every self-test step of preflight, and no
// integration shard step, follows the scope step.
func TestPreflightSelfTestSteps(t *testing.T) {
	job := parsedJob(t, "preflight")
	if got := scalar(job, "timeout-minutes"); got != "45" {
		t.Errorf("preflight's timeout-minutes is %q, want 45", got)
	}
	scope := ciStepNode(t, "preflight", selfTestScopeStep)
	if got := scalar(scope, "id"); got != "selftests" {
		t.Errorf("step %q has the id %q, want selftests", selfTestScopeStep, got)
	}
	if got := scalar(scope, "if"); got != notHeldIf {
		t.Errorf("step %q has if: %s, want %s", selfTestScopeStep, got, notHeldIf)
	}
	env := mapValue(scope, "env")
	for name, want := range map[string]string{
		"EVENT":    "${{ github.event_name }}",
		"BASE_SHA": "${{ github.event.pull_request.base.sha }}",
	} {
		if got := scalar(env, name); got != want {
			t.Errorf("step %q has the env %s %q, want %q", selfTestScopeStep, name, got, want)
		}
	}

	steps := mapValue(job, "steps")
	if steps == nil {
		t.Fatal("preflight has no steps")
	}
	afterCheckout, selfTests := false, 0
	for i, s := range steps.Content {
		if strings.HasPrefix(scalar(s, "uses"), "actions/checkout@") && i+1 < len(steps.Content) && steps.Content[i+1] == scope {
			afterCheckout = true
		}
		if run := scalar(s, "run"); selfTestRunRe.MatchString(run) {
			selfTests++
			if got := scalar(s, "if"); got != selfTestIf {
				t.Errorf("the step of %q has if: %s, want %s", run, got, selfTestIf)
			}
		}
	}
	if !afterCheckout {
		t.Errorf("step %q does not stand directly after the checkout", selfTestScopeStep)
	}
	if selfTests == 0 {
		t.Error("found no self-test step in preflight; the parse found too little")
	}

	for name, want := range map[string]string{
		"Integration shard selection tests": "python3 -I scripts/ci-integration-shards_test.py",
		"Integration shard script tests":    "sh test/integration/shard_packages_test.sh",
	} {
		s := ciStepNode(t, "preflight", name)
		if got := scalar(s, "run"); got != want {
			t.Errorf("step %q runs %q, want %q", name, got, want)
		}
		if got := scalar(s, "if"); got != notHeldIf {
			t.Errorf("step %q has if: %s, want %s", name, got, notHeldIf)
		}
	}
}
