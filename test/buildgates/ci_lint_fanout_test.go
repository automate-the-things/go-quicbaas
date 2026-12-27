package buildgates

import (
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// #3000, #3437: make lint ran serially in one job. ci.yml fans it out into
// three: the lint job runs make lint-core, lint-secure-analyzer runs the unit
// tag sets of the secure analyzer, and lint-vet runs the go vet passes with
// the analyzer's integration pass and self-test. Each target is its own step.

// lintTarget is one Makefile target a fan-out job runs. A pull_request run
// skips it when queueOnly is set; every other event runs it.
type lintTarget struct {
	name      string
	queueOnly bool
}

// lintFanOutJobs maps each fan-out job to the targets it must run, in order.
var lintFanOutJobs = []struct {
	job     string
	targets []lintTarget
}{
	{"lint-secure-analyzer", []lintTarget{
		{"secure-analyzer-maximal", false},
		{"secure-analyzer-minimal", false},
		{"secure-analyzer-standard", true},
		{"secure-analyzer-lean", true},
		{"secure-analyzer-desktop", true},
	}},
	{"lint-vet", []lintTarget{
		{"vet-integration-tree", false},
		{"vet-integration-hardware", false},
		{"vet-integration-sdk", false},
		{"secure-analyzer-integration", true},
		{"secure-analyzer-self-test-planted", true},
		{"secure-analyzer-self-test-hardware", true},
		{"secure-analyzer-self-test-clean", true},
	}},
}

const (
	// lintCoreRun is the command the lint job runs.
	lintCoreRun = "make lint-core GO_BUILD_TAGS='$GO_BUILD_TAGS'"

	// A fan-out step's run is lintRunPrefix, the target, lintRunSuffix.
	lintRunPrefix = `scripts/in-toolchain-image.sh "$TOOLCHAIN_IMAGE" "make `
	lintRunSuffix = ` GO_BUILD_TAGS='$GO_BUILD_TAGS'"`

	// lintEveryRunIf runs a step after a failed one, on every event.
	lintEveryRunIf = "${{ !cancelled() && env.TOOLCHAIN_IMAGE != '' }}"
	// lintQueueOnlyIf is lintEveryRunIf without the pull_request event.
	lintQueueOnlyIf = "${{ !cancelled() && env.TOOLCHAIN_IMAGE != '' && github.event_name != 'pull_request' }}"
)

// scalarList returns the values of the sequence n.
func scalarList(n *yaml.Node) []string {
	if n == nil || n.Kind != yaml.SequenceNode {
		return nil
	}
	var out []string
	for _, c := range n.Content {
		out = append(out, c.Value)
	}
	return out
}

// jobRunsContain reports whether a step of job runs a command containing cmd.
func jobRunsContain(job *yaml.Node, cmd string) bool {
	steps := mapValue(job, "steps")
	if steps == nil {
		return false
	}
	for _, s := range steps.Content {
		if run := mapValue(s, "run"); run != nil && strings.Contains(run.Value, cmd) {
			return true
		}
	}
	return false
}

// lintJobSteps returns the make targets ci.yml's job name runs in the
// toolchain image, in order, and each one's step `if:`.
func lintJobSteps(ci []byte, name string) (targets []string, conds map[string]string) {
	conds = map[string]string{}
	steps := mapValue(ciJobNode(ci, name), "steps")
	if steps == nil {
		return nil, conds
	}
	for _, s := range steps.Content {
		run := mapValue(s, "run")
		if run == nil {
			continue
		}
		rest, ok := strings.CutPrefix(strings.TrimSpace(run.Value), lintRunPrefix)
		if !ok {
			continue
		}
		target, ok := strings.CutSuffix(rest, lintRunSuffix)
		if !ok {
			continue
		}
		targets = append(targets, target)
		if cond := mapValue(s, "if"); cond != nil {
			conds[target] = cond.Value
		}
	}
	return targets, conds
}

// lintFanOutTargets is every Makefile target the Lint jobs of ci run.
func lintFanOutTargets(ci []byte) []string {
	targets := []string{"lint-core"}
	for _, f := range lintFanOutJobs {
		got, _ := lintJobSteps(ci, f.job)
		targets = append(targets, got...)
	}
	return targets
}

// lintFanOutProblems checks that ci runs make lint as the lint job (make
// lint-core) and the two fan-out jobs, that each target runs on the events
// it must, that CI Gate needs each job, and that every command of lintCmds
// (make -n lint) is printed by one of fanOutCmds, the make -n output of each
// fan-out target, keyed by target.
func lintFanOutProblems(ci []byte, lintCmds []string, fanOutCmds map[string][]string) []string {
	var problems []string
	if lint := ciJobNode(ci, "lint"); lint == nil {
		problems = append(problems, "ci.yml has no lint job")
	} else if !jobRunsContain(lint, lintCoreRun) {
		problems = append(problems, fmt.Sprintf("the lint job has no step running %q", lintCoreRun))
	}
	for _, f := range lintFanOutJobs {
		job := ciJobNode(ci, f.job)
		if job == nil {
			problems = append(problems, fmt.Sprintf("ci.yml has no %s job", f.job))
			continue
		}
		if mapValue(job, "strategy") != nil {
			problems = append(problems, fmt.Sprintf("%s has a strategy; it runs every target on one runner", f.job))
		}
		var want []string
		got, conds := lintJobSteps(ci, f.job)
		for _, target := range f.targets {
			want = append(want, target.name)
			cond := lintEveryRunIf
			if target.queueOnly {
				cond = lintQueueOnlyIf
			}
			if slices.Contains(got, target.name) && conds[target.name] != cond {
				problems = append(problems, fmt.Sprintf("%s step %s has if %q, want %q", f.job, target.name, conds[target.name], cond))
			}
		}
		if !slices.Equal(got, want) {
			problems = append(problems, fmt.Sprintf("%s runs %v, want %v", f.job, got, want))
		}
	}
	needs := scalarList(mapValue(ciJobNode(ci, gateJobName), "needs"))
	for _, name := range []string{"lint", "lint-secure-analyzer", "lint-vet"} {
		if !slices.Contains(needs, name) {
			problems = append(problems, fmt.Sprintf("%s needs lacks %s", gateJobName, name))
		}
	}
	covered := map[string]bool{}
	for _, target := range lintFanOutTargets(ci) {
		for _, c := range fanOutCmds[target] {
			covered[c] = true
		}
	}
	for _, c := range lintCmds {
		if !covered[c] {
			problems = append(problems, fmt.Sprintf("make lint runs %q but no Lint job does", c))
		}
	}
	return problems
}

// lintDryRuns returns make -n's commands for lint and for every target the
// fan-out jobs must run, lint-core included.
func lintDryRuns(t *testing.T) ([]string, map[string][]string) {
	t.Helper()
	const arg = "GO_BUILD_TAGS=gobuildtagsprobea"
	lintCmds := shellCommands(makeDryRun(t, makefilePath, "lint", arg))
	targets := []string{"lint-core"}
	for _, f := range lintFanOutJobs {
		for _, target := range f.targets {
			targets = append(targets, target.name)
		}
	}
	fanOut := map[string][]string{}
	for _, target := range targets {
		fanOut[target] = shellCommands(makeDryRun(t, makefilePath, target, arg))
	}
	return lintCmds, fanOut
}

func TestLintFanOutRunsEveryLintCheck(t *testing.T) {
	ci := []byte(readFile(t, ciWorkflowPath))
	lintCmds, fanOut := lintDryRuns(t)
	if len(lintCmds) == 0 {
		t.Fatal("make -n lint printed no command")
	}
	for _, p := range lintFanOutProblems(ci, lintCmds, fanOut) {
		t.Error(p)
	}
}

func TestLintFanOutRunsEveryLintCheck_Mutations(t *testing.T) {
	body := readFile(t, ciWorkflowPath)
	lintCmds, fanOut := lintDryRuns(t)
	// replaceIn replaces old by repl once, after from.
	replaceIn := func(t *testing.T, from, old, repl string) string {
		t.Helper()
		i := strings.Index(body, from)
		if i < 0 {
			t.Fatalf("ci.yml has no %q", from)
		}
		mutated := body[:i] + strings.Replace(body[i:], old, repl, 1)
		if mutated == body {
			t.Fatal("the mutation changed nothing")
		}
		return mutated
	}
	const (
		maximal = "\n      - name: make secure-analyzer-maximal\n"
		desktop = "\n      - name: make secure-analyzer-desktop\n"
		vetSDK  = "\n      - name: make vet-integration-sdk\n"
	)
	for _, c := range []struct {
		name, from, old, repl, want string
	}{
		{"desktop not covered", desktop, `"make secure-analyzer-desktop `, `"make secure-analyzer-lean `, "but no Lint job does"},
		{"sdk not run", vetSDK, `"make vet-integration-sdk `, `"make vet-integration-tree `, "lint-vet runs ["},
		{"lint-vet not needed", "\n  ci-gate:\n", "lint-secure-analyzer, lint-vet, image", "lint-secure-analyzer, image", "needs lacks lint-vet"},
		{"maximal skips pull requests", maximal, lintEveryRunIf, lintQueueOnlyIf, "step secure-analyzer-maximal has if"},
		{"desktop runs on pull requests", desktop, lintQueueOnlyIf, lintEveryRunIf, "step secure-analyzer-desktop has if"},
		{"sdk stops at a failed step", vetSDK, "!cancelled() && ", "", "step vet-integration-sdk has if"},
		{"a matrix returns", "\n  lint-vet:\n", "    steps:\n", "    strategy:\n      fail-fast: false\n    steps:\n", "lint-vet has a strategy"},
	} {
		t.Run(c.name, func(t *testing.T) {
			mutated := replaceIn(t, c.from, c.old, c.repl)
			p := lintFanOutProblems([]byte(mutated), lintCmds, fanOut)
			if !slices.ContainsFunc(p, func(s string) bool { return strings.Contains(s, c.want) }) {
				t.Fatalf("want a problem containing %q, got %v", c.want, p)
			}
		})
	}
}

// lintBaselineStep is the lint job's step that fetches main, the baseline
// make proto-breaking (run by make lint-core) compares api/proto with.
const lintBaselineStep = "Fetch main for the public-surface guards"

// TestLintJobFetchesTheProtoBaseline runs the step's own command in a checkout
// as actions/checkout leaves a merge_group run: a squashed queue commit, one
// commit deep, with no main. The merge base with origin/main must then resolve.
func TestLintJobFetchesTheProtoBaseline(t *testing.T) {
	steps := mapValue(ciJobNode([]byte(readFile(t, ciWorkflowPath)), "lint"), "steps")
	if steps == nil {
		t.Fatal("ci.yml has no lint job with steps")
	}
	fetchAt, lintAt, command := -1, -1, ""
	for i, s := range steps.Content {
		run := mapValue(s, "run")
		if run == nil {
			continue
		}
		if name := mapValue(s, "name"); name != nil && name.Value == lintBaselineStep {
			fetchAt, command = i, run.Value
			cond := mapValue(s, "if")
			for _, event := range []string{"merge_group", "workflow_dispatch"} {
				if cond == nil || !strings.Contains(cond.Value, "github.event_name == '"+event+"'") {
					t.Errorf("step %q does not run on %s", lintBaselineStep, event)
				}
			}
		}
		if lintAt < 0 && strings.Contains(run.Value, lintCoreRun) {
			lintAt = i
		}
	}
	if fetchAt < 0 || lintAt < fetchAt {
		t.Fatalf("the lint job must run step %q before make lint-core (steps %d and %d)", lintBaselineStep, fetchAt, lintAt)
	}

	const queueRef = "refs/heads/gh-readonly-queue/main/pr-1"
	git := func(dir string, args ...string) string {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@localhost", "-c", "commit.gpgsign=false"}, args...)...)
		cmd.Dir = dir
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
		}
		return strings.TrimSpace(string(out))
	}
	origin, checkout := t.TempDir(), t.TempDir()
	git(origin, "init", "-q", "-b", "main")
	git(origin, "commit", "-q", "--allow-empty", "-m", "first")
	git(origin, "commit", "-q", "--allow-empty", "-m", "main tip")
	mainTip := git(origin, "rev-parse", "HEAD")
	queued := git(origin, "commit-tree", "-p", mainTip, "-m", "queued", "HEAD^{tree}")
	git(origin, "update-ref", queueRef, queued)

	git(checkout, "init", "-q")
	git(checkout, "remote", "add", "origin", "file://"+origin)
	git(checkout, "fetch", "-q", "--no-tags", "--depth=1", "origin", queueRef)
	git(checkout, "checkout", "-q", "--detach", queued)

	cmd := exec.Command("bash", "-e", "-c", command)
	cmd.Dir = checkout
	cmd.Env = append(os.Environ(), "GITHUB_SHA="+queued)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("step %q: %v\n%s", lintBaselineStep, err, out)
	}
	if got := git(checkout, "merge-base", "HEAD", "origin/main"); got != mainTip {
		t.Errorf("merge base of the queue commit and origin/main = %s, want main's tip %s", got, mainTip)
	}
}
