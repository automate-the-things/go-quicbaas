package buildgates

// Issue #4067: a pull request under the merge queue, without the ci:full
// label, is a short run (format, lint, build and the unit tests of the touched
// packages); the merge_group run runs the full suite once. These tests take
// each job's `if:` from ci.yml and evaluate it for one run; the step scripts
// are in ci_pr_gate_steps_test.go.

import (
	"errors"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"

	"gopkg.in/yaml.v3"
)

// queueTerm is the `if:` term of a job that skips on a short run.
const queueTerm = "(github.event_name != 'pull_request' || vars.CI_MERGE_QUEUE != 'true' || contains(github.event.pull_request.labels.*.name, 'ci:full'))"

// queueTermJobs are the jobs that carry queueTerm. integration skips on a
// short run as well, but through its needs.
var queueTermJobs = map[string]bool{
	"lint-secure-analyzer":         true,
	"lint-vet":                     true,
	"coverage":                     true,
	"unit-pass":                    true,
	"unit-passes":                  true,
	"lint-gates":                   true,
	"integration-shards":           true,
	"integration-image":            true,
	"integration-test-image":       true,
	"containerruntime-integration": true,
	arm64NodeRolesJob:              true,
}

// parseCI parses ci.yml once: these tests evaluate it for many runs.
var parseCI = sync.OnceValues(func() (*yaml.Node, error) {
	raw, err := os.ReadFile(ciWorkflowPath)
	if err != nil {
		return nil, err
	}
	var doc yaml.Node
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		return nil, err
	}
	if len(doc.Content) == 0 {
		return nil, errors.New("ci.yml is empty")
	}
	return doc.Content[0], nil
})

func parsedCI(t *testing.T) *yaml.Node {
	t.Helper()
	root, err := parseCI()
	if err != nil {
		t.Fatalf("parse ci.yml: %v", err)
	}
	return root
}

// parsedJob is ciJobNode on the parsed workflow.
func parsedJob(t *testing.T, name string) *yaml.Node {
	t.Helper()
	return mapValue(mapValue(parsedCI(t), "jobs"), name)
}

// ciRun is one run of ci.yml on github.com, on hosted runners: its event, the
// variable CI_MERGE_QUEUE and the label ci:full. outputs replaces preflight
// outputs, shards the count of integration-shards.
type ciRun struct {
	event, queue string
	ciFull       bool
	outputs      map[string]string
	shards       string
}

var (
	shortRun   = ciRun{event: "pull_request", queue: "true"}
	fullRun    = ciRun{event: "pull_request", queue: "true", ciFull: true}
	noQueueRun = ciRun{event: "pull_request"}
	groupRun   = ciRun{event: "merge_group", queue: "true"}
	pushRun    = ciRun{event: "push", queue: "true"}
)

// ciRunContext is the expression context of a run after these job results. A
// job hands over its outputs only when it succeeded.
func ciRunContext(t *testing.T, r ciRun, results map[string]string) map[string]any {
	t.Helper()
	ref := map[string]string{"pull_request": prRef, "merge_group": "refs/heads/gh-readonly-queue/main/pr-1-0"}[r.event]
	if ref == "" {
		ref = mainRef
	}
	ctx := ghContext(githubCom, r.event, ref, "o/r")
	ctx["vars"] = map[string]any{"CI_MERGE_QUEUE": r.queue}

	outputs := map[string]map[string]any{
		"preflight": {
			"verdict": "run", "runner_docker": `"ubuntu-latest"`, "toolchain_hit": "false",
			"docs_only": "false", "lint_gates": "true", "integration_paths": "true",
			"code_paths": "true", "web_paths": "true", "go_paths": "true", "mq_skip": "", "mq_proof": "",
		},
		"integration-shards": {"count": "8", "full": "true"},
		"integration-image":  {"it_shards": ""},
	}
	for k, v := range r.outputs {
		outputs["preflight"][k] = v
	}
	if r.shards != "" {
		outputs["integration-shards"]["count"] = r.shards
	}
	needs := map[string]any{}
	for j, res := range results {
		need := map[string]any{"result": res}
		if res == "success" {
			need["outputs"] = outputs[j]
		}
		needs[j] = need
	}
	ctx["needs"] = needs

	env := map[string]any{}
	if e := mapValue(parsedCI(t), "env"); e != nil {
		for i := 0; i+1 < len(e.Content); i += 2 {
			env[e.Content[i].Value] = ciEval(t, e.Content[i+1].Value, r, ctx)
		}
	}
	ctx["env"] = env
	return ctx
}

// mqSkipCall is a test of preflight's list of proven jobs.
var mqSkipCall = regexp.MustCompile(`contains\(needs\.preflight\.outputs\.mq_skip, '(,[a-z-]+,)'\)`)

// ciEval evaluates one value of ci.yml. ghEval refuses contains(), so each
// call this test knows is replaced by its answer first; any other call is
// still an error.
func ciEval(t *testing.T, value string, r ciRun, ctx map[string]any) any {
	t.Helper()
	output := func(job, name string) string {
		v, err := ghEval("${{ needs."+job+"."+name+" }}", ctx)
		if err != nil {
			t.Fatal(err)
		}
		return ghString(v)
	}
	expr := value
	for call, answer := range map[string]bool{
		`contains(github.event.pull_request.labels.*.name, 'ci:full')`: r.ciFull,
		`contains(fromJSON('["success","skipped"]'), needs.toolchain.result)`: slices.Contains(
			[]string{"success", "skipped"}, output("toolchain", "result")),
		`contains(needs.preflight.outputs.runner_docker, 'self-hosted')`: strings.Contains(
			output("preflight", "outputs.runner_docker"), "self-hosted"),
	} {
		expr = strings.ReplaceAll(expr, call, ghString(answer))
	}
	expr = mqSkipCall.ReplaceAllStringFunc(expr, func(call string) string {
		return ghString(strings.Contains(output("preflight", "outputs.mq_skip"), mqSkipCall.FindStringSubmatch(call)[1]))
	})
	v, err := ghEval(expr, ctx)
	if err != nil {
		t.Fatalf("evaluate %s: %v", value, err)
	}
	return v
}

// ciStatusCall: an `if:` with one of these runs whatever its needs' results.
var ciStatusCall = regexp.MustCompile(`\b(always|cancelled|failure|success)\(\)`)

// ciJobResults is the result of every ci.yml job in a run where each job that
// starts succeeds: success, or skipped by its `if:` or by its needs.
func ciJobResults(t *testing.T, r ciRun) map[string]string {
	t.Helper()
	order, _ := ciJobs(t, readFile(t, ciWorkflowPath))
	results := map[string]string{}
	for _, j := range order {
		job := parsedJob(t, j)
		needs := map[string]string{}
		if n := mapValue(job, "needs"); n != nil {
			for _, need := range n.Content {
				res, ok := results[need.Value]
				if !ok {
					t.Fatalf("job %s needs %s, which is not above it in ci.yml", j, need.Value)
				}
				needs[need.Value] = res
			}
		}
		cond, runs := scalar(job, "if"), true
		if !ciStatusCall.MatchString(cond) {
			for _, res := range needs {
				runs = runs && res == "success"
			}
		}
		if runs && cond != "" {
			runs = ghTruthy(ciEval(t, cond, r, ciRunContext(t, r, needs)))
		}
		results[j] = "skipped"
		if runs {
			results[j] = "success"
		}
	}
	return results
}

func jobsWithResult(results map[string]string, want string) []string {
	var jobs []string
	for j, res := range results {
		if res == want {
			jobs = append(jobs, j)
		}
	}
	slices.Sort(jobs)
	return jobs
}

// suiteJobs are the jobs that gate a merge: CI Gate and all it needs.
func suiteJobs(t *testing.T) []string {
	t.Helper()
	_, bodies := ciJobs(t, readFile(t, ciWorkflowPath))
	return append(gateNeeds(t, bodies[gateJobName]), gateJobName)
}

// TestMergeGroupRunsTheFullSuite: with nothing proven, every job that gates a
// merge runs in the merge queue. So no job is skipped on both a short pull
// request run and the merge_group run.
func TestMergeGroupRunsTheFullSuite(t *testing.T) {
	group := groupRun
	group.outputs = diffOutputs(t, groupRun, "pkg/x/x.go")
	inQueue := ciJobResults(t, group)
	suite := suiteJobs(t)
	for _, j := range suite {
		if inQueue[j] != "success" {
			t.Errorf("job %s is %s on a merge_group run with nothing proven", j, inQueue[j])
		}
	}
	for _, change := range []string{"pkg/x/x.go", "sdk/javascript/index.js", "docs/x.md", "Makefile"} {
		short := shortRun
		short.outputs = diffOutputs(t, shortRun, change)
		onPR := ciJobResults(t, short)
		for _, j := range suite {
			if onPR[j] == "skipped" && inQueue[j] == "skipped" {
				t.Errorf("change of %s: job %s runs neither on the pull request nor in the merge queue", change, j)
			}
		}
	}
}

func TestShortRunJobs(t *testing.T) {
	for change, want := range map[string][]string{
		"pkg/x/x.go": {"ci-gate", "gitleaks", "image", "lint", "preflight", "template-tests", "toolchain", "unit"},
		"docs/x.md":  {"ci-gate", "gitleaks", "lint", "preflight", "template-tests", "toolchain"},
	} {
		r := shortRun
		r.outputs = diffOutputs(t, shortRun, change)
		if got := jobsWithResult(ciJobResults(t, r), "success"); !slices.Equal(got, want) {
			t.Errorf("short run, change of %s: the jobs %v run, want %v", change, got, want)
		}
	}
}

// TestFullRunsRunTheQueueJobs: the label ci:full, or a repository without the
// merge queue, runs the whole suite on the pull request.
func TestFullRunsRunTheQueueJobs(t *testing.T) {
	off := noQueueRun
	off.queue = "false"
	for name, r := range map[string]ciRun{"ci:full": fullRun, "CI_MERGE_QUEUE unset": noQueueRun, "CI_MERGE_QUEUE false": off} {
		r.outputs = diffOutputs(t, r, "pkg/x/x.go")
		results := ciJobResults(t, r)
		for _, j := range append(queueJobList(t), suiteJobs(t)...) {
			if results[j] != "success" {
				t.Errorf("pull request, %s: job %s is %s", name, j, results[j])
			}
		}
	}
}
