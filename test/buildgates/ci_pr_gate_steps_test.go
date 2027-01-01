package buildgates

// Issue #4067: the step scripts of ci.yml that the short pull request run
// changed, run as they stand: CI Gate's check, preflight's list of touched
// components, and the image job's steps.

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

const (
	gateCheckStep   = "Fail closed on any non-success"
	diffStepName    = "Is every changed file docs or markdown?"
	touchedStepName = "make the tests of the touched components (#4067)"

	// everyTouchedTarget is touched_tests on any doubt.
	everyTouchedTarget = "test-sdk-go,test-sdk-ts,test-sdk-js,test-software-factory-worker,test-tooling"
)

// ciStepNode is the one step of a ci.yml job with this name.
func ciStepNode(t *testing.T, job, name string) *yaml.Node {
	t.Helper()
	var found *yaml.Node
	if steps := mapValue(parsedJob(t, job), "steps"); steps != nil {
		for _, s := range steps.Content {
			if n := mapValue(s, "name"); n != nil && n.Value == name {
				if found != nil {
					t.Fatalf("job %s has two steps named %q", job, name)
				}
				found = s
			}
		}
	}
	if found == nil {
		t.Fatalf("job %s has no step %q", job, name)
	}
	return found
}

// scalar is the text of a step's or job's key, empty without it.
func scalar(n *yaml.Node, key string) string {
	if v := mapValue(n, key); v != nil {
		return v.Value
	}
	return ""
}

// runStepScript runs a step's script in dir as the runner does (bash -e) and
// returns its output and whether it exited zero.
func runStepScript(t *testing.T, dir, script string, env map[string]string) (string, bool) {
	t.Helper()
	cmd := exec.Command("bash", "--noprofile", "--norc", "-e", "-c", script)
	cmd.Dir = dir
	cmd.Env = gitEnv(dir)
	for k, v := range env {
		cmd.Env = append(cmd.Env, k+"="+v)
	}
	out, err := cmd.CombinedOutput()
	var exit *exec.ExitError
	if err != nil && !errors.As(err, &exit) {
		t.Fatalf("run the step script: %v", err)
	}
	return string(out), err == nil
}

// gateRun runs CI Gate's check for a run: its env and its needs' results come
// from the workflow's own expressions, with the results in override on top.
// The variables in unset are removed from its env.
func gateRun(t *testing.T, r ciRun, override map[string]string, unset ...string) (string, bool) {
	t.Helper()
	results := ciJobResults(t, r)
	for j, res := range override {
		if _, ok := results[j]; !ok {
			t.Fatalf("ci.yml has no job %q", j)
		}
		results[j] = res
	}
	ctx := ciRunContext(t, r, results)
	step := ciStepNode(t, gateJobName, gateCheckStep)
	env := map[string]string{}
	if e := mapValue(step, "env"); e != nil {
		for i := 0; i+1 < len(e.Content); i += 2 {
			env[e.Content[i].Value] = ghString(ciEval(t, e.Content[i+1].Value, r, ctx))
		}
	}
	for _, name := range unset {
		if _, ok := env[name]; !ok {
			t.Fatalf("step %q has no env %s", gateCheckStep, name)
		}
		delete(env, name)
	}
	script := regexp.MustCompile(`\$\{\{.*?\}\}`).ReplaceAllStringFunc(scalar(step, "run"), func(expr string) string {
		return ghString(ciEval(t, expr, r, ctx))
	})
	if !strings.Contains(script, "queue_runs") {
		t.Fatalf("step %q has no queue_runs", gateCheckStep)
	}
	return runStepScript(t, t.TempDir(), script, env)
}

// wantGateFail checks that CI Gate fails, and on this job.
func wantGateFail(t *testing.T, name, job, out string, ok bool) {
	t.Helper()
	if ok || !strings.Contains(out, "FAIL "+job+" (") {
		t.Errorf("%s: CI Gate passed = %v, want a failure that names %s:\n%s", name, ok, job, out)
	}
}

func queueJobList(t *testing.T) []string {
	t.Helper()
	jobs := []string{"integration"}
	for j := range queueTermJobs {
		jobs = append(jobs, j)
	}
	slices.Sort(jobs)
	if len(jobs) != 12 {
		t.Fatalf("%d queue jobs, want 12", len(jobs))
	}
	return jobs
}

// TestCIGateQueueListMatchesTheJobs: the gate forgives a skip on a short run
// to the jobs that carry the queue term, and to integration, only.
func TestCIGateQueueListMatchesTheJobs(t *testing.T) {
	script := scalar(ciStepNode(t, gateJobName, gateCheckStep), "run")
	m := regexp.MustCompile(`(?s)queue_runs\(\) \{.*?for q in ([^;]*); do`).FindStringSubmatch(script)
	if m == nil {
		t.Fatal("CI Gate's script has no queue_runs list")
	}
	got := strings.Fields(m[1])
	slices.Sort(got)
	if want := queueJobList(t); !slices.Equal(got, want) {
		t.Errorf("queue_runs lists %v, want the jobs with the queue term and integration: %v", got, want)
	}
}

func TestCIGateShortRun(t *testing.T) {
	out, ok := gateRun(t, shortRun, nil)
	if !ok {
		t.Errorf("CI Gate fails a green short run:\n%s", out)
	}
	for _, j := range queueJobList(t) {
		if !strings.Contains(out, "SKIP "+j+" (the merge queue runs it)\n") {
			t.Errorf("CI Gate does not say that the merge queue runs %s:\n%s", j, out)
		}
		for _, res := range []string{"failure", "cancelled", ""} {
			out, ok := gateRun(t, shortRun, map[string]string{j: res})
			wantGateFail(t, "short run, result '"+res+"'", j, out, ok)
		}
	}
	// Every other job runs on a short run, so its skip is a failure.
	for _, j := range []string{"preflight", "template-tests", "toolchain", "lint", "image", "unit", "gitleaks"} {
		for _, res := range []string{"skipped", "failure", "cancelled", ""} {
			out, ok := gateRun(t, shortRun, map[string]string{j: res})
			wantGateFail(t, "short run, result '"+res+"'", j, out, ok)
		}
	}
}

// TestCIGateShortRunPathReasons: unit and image still skip for the path
// reasons they had before the short run, and lint for none.
func TestCIGateShortRunPathReasons(t *testing.T) {
	for output, value := range map[string]string{"docs_only": "true", "code_paths": "false", "go_paths": "false"} {
		r := shortRun
		r.outputs = map[string]string{output: value}
		skips := map[string]string{"unit": "skipped", "image": "skipped"}
		if out, ok := gateRun(t, r, skips); !ok {
			t.Errorf("%s=%s: CI Gate fails skipped unit and image jobs:\n%s", output, value, out)
		}
		skips["lint"] = "skipped"
		out, ok := gateRun(t, r, skips)
		wantGateFail(t, output+"="+value, "lint", out, ok)
	}
}

// TestCIGateFullRunsRefuseASkippedQueueJob: off a short run a skipped queue
// job fails CI Gate, unless one of the older reasons applies.
func TestARM64NodeRolesGate(t *testing.T) {
	step := ciStepNode(t, arm64NodeRolesJob, "Start the Pi node roles and check readiness")
	if mapValue(step, "continue-on-error") != nil {
		t.Errorf("%s readiness step carries continue-on-error", arm64NodeRolesJob)
	}
	run := strings.TrimSpace(scalar(step, "run"))
	lines := strings.Split(run, "\n")
	for i := range lines {
		lines[i] = strings.TrimSpace(lines[i])
	}
	if lines[0] != "set -euo pipefail" {
		t.Errorf("%s readiness step starts with %q, not with set -euo pipefail", arm64NodeRolesJob, lines[0])
	}
	// The image call is the step's last line, so nothing after it hides its exit status.
	const imageCall = `IN_IMAGE_NETWORK=bridge scripts/in-toolchain-image.sh "$image" "make integration-test-arm64-node-roles"`
	for _, want := range []string{
		`version=$(make -s --no-print-directory print-GO_VERSION)`,
		`digest=$(make -s --no-print-directory print-GO_IMAGE_DIGEST)`,
		`image="golang:${version}-trixie@${digest}"`,
		imageCall,
	} {
		n := 0
		for _, line := range lines {
			if line == want {
				n++
			}
		}
		if n != 1 {
			t.Errorf("%s readiness step has the line %q %d times, want once:\n%s", arm64NodeRolesJob, want, n, run)
		}
	}
	if last := lines[len(lines)-1]; last != imageCall {
		t.Errorf("%s readiness step ends with %q, want %q", arm64NodeRolesJob, last, imageCall)
	}
	out, ok := gateRun(t, fullRun, map[string]string{arm64NodeRolesJob: "failure"})
	wantGateFail(t, "ARM64 startup or readiness failure", arm64NodeRolesJob, out, ok)
}

func TestCIGateFullRunsRefuseASkippedQueueJob(t *testing.T) {
	for _, tc := range []struct {
		name  string
		run   ciRun
		unset []string
	}{
		{"ci:full pull request", fullRun, nil},
		{"pull request without a merge queue", noQueueRun, nil},
		{"SHORT_PR unset", shortRun, []string{"SHORT_PR"}},
	} {
		for _, j := range queueJobList(t) {
			out, ok := gateRun(t, tc.run, map[string]string{j: "skipped"}, tc.unset...)
			wantGateFail(t, tc.name, j, out, ok)
		}
	}

	older := func(output, value string) ciRun {
		r := fullRun
		r.outputs = map[string]string{output: value}
		return r
	}
	noShard := fullRun
	noShard.shards = "0"
	for _, tc := range []struct {
		name string
		run  ciRun
		jobs []string
	}{
		{"docs-only", older("docs_only", "true"), []string{
			"coverage", "unit-pass", "unit-passes", "integration-shards", "integration-image",
			"integration-test-image", "containerruntime-integration", arm64NodeRolesJob,
		}},
		{"no lint-gates path", older("lint_gates", "false"), []string{"lint-gates"}},
		{"no integration path", older("integration_paths", "false"), []string{"integration"}},
		{"no integration shard", noShard, []string{"integration"}},
	} {
		for _, j := range tc.jobs {
			if out, _ := gateRun(t, tc.run, map[string]string{j: "skipped"}); !strings.Contains(out, "SKIP "+j+" (") {
				t.Errorf("%s: CI Gate refuses a skipped %s:\n%s", tc.name, j, out)
			}
		}
	}
}

func TestCIGateMergeGroup(t *testing.T) {
	if out, ok := gateRun(t, groupRun, nil); !ok {
		t.Errorf("CI Gate fails a green merge_group run:\n%s", out)
	}
	// Another job's proof is not this job's.
	other := groupRun
	other.outputs = map[string]string{"mq_skip": ",unit,", "mq_proof": "42"}
	for _, j := range queueJobList(t) {
		for _, res := range []string{"skipped", "failure", "cancelled", ""} {
			out, ok := gateRun(t, groupRun, map[string]string{j: res})
			wantGateFail(t, "merge_group, result '"+res+"'", j, out, ok)
		}
		out, ok := gateRun(t, other, map[string]string{j: "skipped"})
		wantGateFail(t, "merge_group, only unit proven", j, out, ok)
	}
}

// preflightDiff runs preflight's diff step in dir, with ci.yml's own path
// patterns, and returns the step's outputs, its log and whether it passed.
func preflightDiff(t *testing.T, r ciRun, dir, baseSHA string) (map[string]string, string, bool) {
	t.Helper()
	step := ciStepNode(t, "preflight", diffStepName)
	ctx := ciRunContext(t, r, nil)
	env := map[string]string{}
	for k, v := range ctx["env"].(map[string]any) {
		env[k] = ghString(v)
	}
	if e := mapValue(step, "env"); e != nil {
		for i := 0; i+1 < len(e.Content); i += 2 {
			env[e.Content[i].Value] = ghString(ciEval(t, e.Content[i+1].Value, r, ctx))
		}
	}
	env["BASE_SHA"] = baseSHA
	env["GITHUB_OUTPUT"] = filepath.Join(t.TempDir(), "output")
	log, ok := runStepScript(t, dir, scalar(step, "run"), env)
	raw, err := os.ReadFile(env["GITHUB_OUTPUT"])
	if err != nil {
		t.Fatalf("read the step's outputs: %v", err)
	}
	out := map[string]string{}
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		k, v, _ := strings.Cut(line, "=")
		out[k] = v
	}
	return out, log, ok
}

// changeRepo is a repository whose head changes these files, with the
// docs-only filter the step calls beside them, untracked.
func changeRepo(t *testing.T, files ...string) (dir, baseSHA string) {
	t.Helper()
	dir, baseSHA = commitChange(t, docsOnlyChange{write: files})
	writeRepoFile(t, dir, "scripts/docs-only.sh", readFile(t, docsOnlyScript))
	if err := os.Chmod(filepath.Join(dir, "scripts", "docs-only.sh"), 0o755); err != nil {
		t.Fatal(err)
	}
	return dir, baseSHA
}

// diffOutputs is the outputs of the diff step for a change of these files.
func diffOutputs(t *testing.T, r ciRun, files ...string) map[string]string {
	t.Helper()
	dir, baseSHA := changeRepo(t, files...)
	out, log, ok := preflightDiff(t, r, dir, baseSHA)
	if !ok {
		t.Fatalf("the diff step fails for %v:\n%s", files, log)
	}
	return out
}

func TestCIPreflightTouchedTests(t *testing.T) {
	for _, tc := range []struct {
		files []string
		want  string
	}{
		{[]string{"sdk/go/client.go"}, "test-sdk-go"},
		{[]string{"sdk/typescript/src/index.ts"}, "test-sdk-ts"},
		{[]string{"sdk/javascript/index.js"}, "test-sdk-js"},
		{[]string{"deployments/agents/software-factory-worker/Dockerfile"}, "test-software-factory-worker"},
		{[]string{"scripts/x.sh"}, "test-tooling"},
		{[]string{"test/buildgates/x_test.go"}, "test-tooling"},
		{[]string{".github/workflows/x.yml"}, "test-tooling"},
		{[]string{"Makefile"}, "test-tooling"},
		{[]string{"pkg/x/x.go"}, ""},
		// A path that only looks like one of them.
		{[]string{"pkg/sdk/go/x.go", "examples/Makefile", "Makefile.txt", "xgithub/x"}, ""},
		{[]string{"pkg/x/x.go", "sdk/go/client.go", "scripts/x.sh"}, "test-sdk-go,test-tooling"},
		// An empty diff is a doubt.
		{nil, everyTouchedTarget},
	} {
		got, ok := diffOutputs(t, shortRun, tc.files...)["touched_tests"]
		if !ok || got != tc.want {
			t.Errorf("change of %v: touched_tests = %q (written: %v), want %q", tc.files, got, ok, tc.want)
		}
	}

	// Off a pull request there is no diff to read.
	if got := diffOutputs(t, groupRun, "pkg/x/x.go")["touched_tests"]; got != everyTouchedTarget {
		t.Errorf("merge_group: touched_tests = %q, want every target", got)
	}
}

// TestCIPreflightTouchedTestsUnreadableBase: the docs-only filter fails the
// step on a base git cannot read, so CI Gate fails. If the filter ever passes
// there, the list still names every target.
func TestCIPreflightTouchedTestsUnreadableBase(t *testing.T) {
	const noBase = "1111111111111111111111111111111111111111"
	dir, _ := changeRepo(t, "pkg/x/x.go")
	if _, log, ok := preflightDiff(t, shortRun, dir, noBase); ok {
		t.Errorf("the diff step passes on an unreadable base:\n%s", log)
	}
	writeRepoFile(t, dir, "scripts/docs-only.sh", "#!/bin/sh\necho docs_only=false\n")
	out, log, ok := preflightDiff(t, shortRun, dir, noBase)
	if !ok || out["touched_tests"] != everyTouchedTarget {
		t.Errorf("unreadable base: step passed = %v, touched_tests = %q, want every target:\n%s", ok, out["touched_tests"], log)
	}
}

func TestCIImageJobSteps(t *testing.T) {
	const build, sdk, scope = "make build", "make test-sdk-ts test-sdk-js", "Annotate the short run (#4067)"
	touched := func(r ciRun, targets string) ciRun {
		r.outputs = map[string]string{"touched_tests": targets}
		return r
	}
	for _, tc := range []struct {
		name string
		run  ciRun
		want []string
	}{
		{"short run, one component", touched(shortRun, "test-sdk-go"), []string{scope, build, touchedStepName}},
		{"short run, no component", touched(shortRun, ""), []string{scope, build}},
		{"ci:full pull request", touched(fullRun, "test-sdk-go"), []string{build, sdk}},
		{"no merge queue", touched(noQueueRun, "test-sdk-go"), []string{build, sdk}},
		{"merge_group", touched(groupRun, everyTouchedTarget), []string{build, sdk}},
		{"push to main", touched(pushRun, everyTouchedTarget), []string{build, sdk}},
	} {
		ctx := ciRunContext(t, tc.run, map[string]string{"preflight": "success", "toolchain": "success"})
		ctx["env"].(map[string]any)["TOOLCHAIN_IMAGE"] = "image"
		var got []string
		for _, name := range []string{scope, build, sdk, touchedStepName} {
			if ghTruthy(ciEval(t, scalar(ciStepNode(t, "image", name), "if"), tc.run, ctx)) {
				got = append(got, name)
			}
		}
		if !slices.Equal(got, tc.want) {
			t.Errorf("%s: the image job runs %q, want %q", tc.name, got, tc.want)
		}
	}
	for name, command := range map[string]string{build: `"make build GO_BUILD_TAGS=`, sdk: `"make test-sdk-ts test-sdk-js"`} {
		if run := scalar(ciStepNode(t, "image", name), "run"); !strings.Contains(run, command) {
			t.Errorf("step %q runs %q, want %s", name, run, command)
		}
	}
	// The merge queue proof reads this annotation (MQ_SCOPE_JOBS).
	if run := scalar(ciStepNode(t, "image", scope), "run"); !strings.Contains(run, "::notice title=ci-scope::scoped ") {
		t.Errorf("step %q prints no ci-scope annotation that starts scoped: %q", scope, run)
	}
}

// TestCITouchedStepRunsTheTargets: preflight's list reaches make as targets,
// and the Makefile has each of them.
func TestCITouchedStepRunsTheTargets(t *testing.T) {
	outputs := mapValue(parsedJob(t, "preflight"), "outputs")
	if got, want := scalar(outputs, "touched_tests"), "${{ steps.diff.outputs.touched_tests }}"; got != want {
		t.Errorf("preflight's touched_tests output is %q, want %q", got, want)
	}
	step := ciStepNode(t, "image", touchedStepName)
	r := shortRun
	r.outputs = map[string]string{"touched_tests": everyTouchedTarget}
	ctx := ciRunContext(t, r, map[string]string{"preflight": "success"})
	dir := t.TempDir()
	writeRepoFile(t, dir, "scripts/in-toolchain-image.sh", "#!/bin/sh\nprintf '%s|%s' \"$1\" \"$2\"\n")
	if err := os.Chmod(filepath.Join(dir, "scripts", "in-toolchain-image.sh"), 0o755); err != nil {
		t.Fatal(err)
	}
	out, ok := runStepScript(t, dir, scalar(step, "run"), map[string]string{
		"TOOLCHAIN_IMAGE": "image",
		"TOUCHED_TESTS":   ghString(ciEval(t, scalar(mapValue(step, "env"), "TOUCHED_TESTS"), r, ctx)),
	})
	targets := strings.Split(everyTouchedTarget, ",")
	if want := "image|make " + strings.Join(targets, " "); !ok || out != want {
		t.Errorf("step %q runs %q (passed: %v), want %q", touchedStepName, out, ok, want)
	}
	makefile := readFile(t, filepath.Join(repoRoot, "Makefile"))
	for _, target := range targets {
		if !strings.Contains(makefile, "\n"+target+":") {
			t.Errorf("the Makefile has no target %s", target)
		}
	}
}
