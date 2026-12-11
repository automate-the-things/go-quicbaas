package buildgates

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// #3000: make lint ran serially in one job. ci.yml fans it out: the lint job
// runs make lint-core, lint-secure-analyzer runs each secure-analyzer pass and
// the self-test as a matrix leg, and lint-vet each vet-integration pass.

// lintFanOutJobs maps each fan-out job to its Makefile target prefix and the
// matrix passes it must run.
var lintFanOutJobs = []struct {
	job, prefix string
	passes      []string
}{
	{"lint-secure-analyzer", "secure-analyzer-", []string{"maximal", "standard", "lean", "minimal", "desktop", "integration", "self-test-planted", "self-test-hardware", "self-test-clean"}},
	{"lint-vet", "vet-integration-", []string{"tree", "hardware", "sdk"}},
}

// lintCoreRun is the command the lint job runs.
const lintCoreRun = "make lint-core GO_BUILD_TAGS='$GO_BUILD_TAGS'"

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

// matrixPasses returns the matrix pass list of ci.yml's job name.
func matrixPasses(ci []byte, name string) []string {
	return scalarList(mapValue(mapValue(mapValue(ciJobNode(ci, name), "strategy"), "matrix"), "pass"))
}

// lintFanOutTargets is every Makefile target the Lint jobs of ci run.
func lintFanOutTargets(ci []byte) []string {
	targets := []string{"lint-core"}
	for _, f := range lintFanOutJobs {
		for _, pass := range matrixPasses(ci, f.job) {
			targets = append(targets, f.prefix+pass)
		}
	}
	return targets
}

// lintFanOutProblems checks that ci runs make lint as the lint job (make
// lint-core) and the two matrix jobs, that CI Gate needs each, and that every
// command of lintCmds (make -n lint) is printed by one of fanOutCmds, the
// make -n output of each fan-out target, keyed by target.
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
		if got := matrixPasses(ci, f.job); !slices.Equal(got, f.passes) {
			problems = append(problems, fmt.Sprintf("%s matrix pass is %v, want %v", f.job, got, f.passes))
		}
		if ff := mapValue(mapValue(job, "strategy"), "fail-fast"); ff == nil || ff.Value != "false" {
			problems = append(problems, fmt.Sprintf("%s strategy fail-fast is not false", f.job))
		}
		if cmd := "make " + f.prefix + "$PASS"; !jobRunsContain(job, cmd) {
			problems = append(problems, fmt.Sprintf("%s has no step running %q", f.job, cmd))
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
// fan-out jobs of ci (and of the full pass lists) run.
func lintDryRuns(t *testing.T, ci []byte) ([]string, map[string][]string) {
	t.Helper()
	const arg = "GO_BUILD_TAGS=gobuildtagsprobea"
	lintCmds := shellCommands(makeDryRun(t, makefilePath, "lint", arg))
	targets := lintFanOutTargets(ci)
	for _, f := range lintFanOutJobs {
		for _, pass := range f.passes {
			if !slices.Contains(targets, f.prefix+pass) {
				targets = append(targets, f.prefix+pass)
			}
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
	lintCmds, fanOut := lintDryRuns(t, ci)
	if len(lintCmds) == 0 {
		t.Fatal("make -n lint printed no command")
	}
	for _, p := range lintFanOutProblems(ci, lintCmds, fanOut) {
		t.Error(p)
	}
}

func TestLintFanOutRunsEveryLintCheck_Mutations(t *testing.T) {
	body := readFile(t, ciWorkflowPath)
	lintCmds, fanOut := lintDryRuns(t, []byte(body))
	// replaceIn replaces old by repl once, in the job named after from.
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
	for _, c := range []struct {
		name, from, old, repl, want string
	}{
		{"desktop removed", "\n  lint-secure-analyzer:\n", "minimal, desktop, integration", "minimal, integration", "but no Lint job does"},
		{"sdk removed", "\n  lint-vet:\n", "pass: [tree, hardware, sdk]", "pass: [tree, hardware]", "lint-vet matrix pass is"},
		{"lint-vet not needed", "\n  ci-gate:\n", "lint-secure-analyzer, lint-vet, image", "lint-secure-analyzer, image", "needs lacks lint-vet"},
		{"fail-fast flipped", "\n  lint-vet:\n", "fail-fast: false", "fail-fast: true", "lint-vet strategy fail-fast is not false"},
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
