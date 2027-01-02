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

package buildgates

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"gopkg.in/yaml.v3"
)

const (
	// hostedRunner is the standard GitHub-hosted runner (ci-template v1.43
	// and v1.46). The jobs on overflowRunnerDocker, and CI Gate, take it from
	// the preflight output whenever the balanced selector picks the hosted
	// pool.
	hostedRunner = "ubuntu-latest"
	// overflowRunnerDocker is ci-template v1.48's runs-on for a job that
	// builds or runs images: the preflight `runner_docker` output on
	// github.com ("ubuntu-latest", or the Dells' bigdisk-docker labels when
	// v1.54's balanced selector picks them), and the forge label bigdisk
	// elsewhere.
	overflowRunnerDocker = `${{ github.server_url == 'https://github.com' && fromJSON(needs.preflight.outputs.runner_docker) || 'bigdisk' }}`
	// overflowRunnerGate is the runs-on ci-template v1.48 gave CI Gate: the
	// preflight `runner` output on github.com, and ci-gate elsewhere. No job
	// runs on it since v1.97.0 (gateLightRunner); the mutation tests put it
	// back to show it is caught.
	overflowRunnerGate = `${{ github.server_url == 'https://github.com' && fromJSON(needs.preflight.outputs.runner || '"ubuntu-latest"') || 'ci-gate' }}`
	// gateLightRunner is CI Gate's runs-on (ci-template v1.97.0): on the first
	// attempt of a merge_group run, the self-hosted unit that CI_LIGHT_RUNNER
	// names and that carries pr-tier, under every CI_RUNNER_POOL. Every other
	// event and attempt, and any other value of the variable, falls through to
	// the v1.48 form.
	gateLightRunner = `${{ github.server_url == 'https://github.com' && github.event_name == 'merge_group' && github.run_attempt == 1 && contains(fromJSON('["light","bigdisk","bigdisk-docker"]'), vars.CI_LIGHT_RUNNER) && fromJSON(format('["self-hosted","linux","x64","{0}","pr-tier"]', vars.CI_LIGHT_RUNNER)) || github.server_url == 'https://github.com' && fromJSON(needs.preflight.outputs.runner || '"ubuntu-latest"') || 'ci-gate' }}`
	// lightRunnerTest opens preflight's runs-on (ci-template v1.95.0): a
	// self-hosted unit that also carries pr-tier, when CI_RUNNER_POOL is
	// balanced and CI_LIGHT_RUNNER is one of three pool labels, for the first
	// attempt of a pull request of this repository. The fallback follows it.
	lightRunnerTest = `${{ github.server_url == 'https://github.com' && vars.CI_RUNNER_POOL == 'balanced' && github.event_name == 'pull_request' && github.event.pull_request.head.repo.full_name == github.repository && github.run_attempt == 1 && contains(fromJSON('["light","bigdisk","bigdisk-docker"]'), vars.CI_LIGHT_RUNNER) && fromJSON(format('["self-hosted","linux","x64","{0}","pr-tier"]', vars.CI_LIGHT_RUNNER)) || `
	// lightRunnerHosted is the runs-on of preflight: hostedRunner is its
	// fallback on every server.
	lightRunnerHosted = lightRunnerTest + `'ubuntu-latest' }}`
	// lightRunnerTestV190 is the v1.90.0 test v1.95.0 withdrew (#4790): it
	// also took a push to main, a merge_group run and every attempt, and four
	// jobs opened with it. The mutation tests put it back to show it is caught.
	lightRunnerTestV190 = `${{ github.server_url == 'https://github.com' && vars.CI_RUNNER_POOL == 'balanced' && (github.event_name == 'merge_group' || github.event_name == 'push' && github.ref == 'refs/heads/main' || github.event_name == 'pull_request' && github.event.pull_request.head.repo.full_name == github.repository) && contains(fromJSON('["light","bigdisk","bigdisk-docker"]'), vars.CI_LIGHT_RUNNER) && fromJSON(format('["self-hosted","linux","x64","{0}","pr-tier"]', vars.CI_LIGHT_RUNNER)) || `
	// lightRunnerHostedV190 was the runs-on of preflight, gitleaks and
	// queue-sweep, and lightRunnerGateV190 that of CI Gate.
	lightRunnerHostedV190 = lightRunnerTestV190 + `'ubuntu-latest' }}`
	lightRunnerGateV190   = lightRunnerTestV190 + `github.server_url == 'https://github.com' && fromJSON(needs.preflight.outputs.runner || '"ubuntu-latest"') || 'ci-gate' }}`
	// queueFirstRunner is the v1.89.0 expression v1.89.1 withdrew (#4318)
	// from preflight, gitleaks and queue-sweep: a merge queue runner in a
	// merge_group run whose CI_QUEUE_RUNNER_LABEL is merge-queue, else
	// ubuntu-latest. Those runners lack a tool preflight's tests need. The
	// mutation tests put it back to show it is caught.
	queueFirstRunner = `${{ github.event_name == 'merge_group' && vars.CI_QUEUE_RUNNER_LABEL == 'merge-queue' && fromJSON('["self-hosted","linux","x64","bigdisk","merge-queue"]') || 'ubuntu-latest' }}`
	// preflightRunnerV166 is the v1.66 expression v1.76 withdrew: the v1.63
	// expression with the main-only label's value no longer read
	// (preflightV166Body) under CI_RUNNER_POOL=balanced. The mutation tests
	// put it back to show it is caught.
	preflightRunnerV166 = "${{ vars.CI_RUNNER_POOL == 'balanced' && (" + preflightV166Body + ") || 'ubuntu-latest' }}"
	// preflightRunnerV163 is the v1.63 expression: the main-only label for a
	// push to main with both main labels set, else CI_PREFLIGHT_RUNS_ON or
	// bigdisk for a push to main and a same-repository pull_request, else
	// ubuntu-latest. v1.65 wraps its body in the CI_RUNNER_POOL test; the
	// mutation tests put the bare expression back to show it is caught.
	preflightRunnerV163 = "${{ " + preflightV163Body + " }}"
	preflightV163Body   = `github.server_url == 'https://github.com' && github.event_name == 'push' && github.ref == 'refs/heads/main' && vars.CI_MAIN_RUNNER_LABEL && vars.CI_MAIN_RUNNER_LABEL_DOCKER && fromJSON(format('["self-hosted","linux","x64","{0}"]', vars.CI_MAIN_RUNNER_LABEL)) || github.server_url == 'https://github.com' && ((github.event_name == 'push' && github.ref == 'refs/heads/main') || (github.event_name == 'pull_request' && github.event.pull_request.head.repo.full_name == github.repository)) && fromJSON(vars.CI_PREFLIGHT_RUNS_ON || '["self-hosted","linux","x64","bigdisk"]') || 'ubuntu-latest'`
	preflightV166Body   = `github.server_url == 'https://github.com' && github.event_name == 'push' && github.ref == 'refs/heads/main' && vars.CI_MAIN_RUNNER_LABEL && vars.CI_MAIN_RUNNER_LABEL_DOCKER && 'ubuntu-latest' || github.server_url == 'https://github.com' && ((github.event_name == 'push' && github.ref == 'refs/heads/main') || (github.event_name == 'pull_request' && github.event.pull_request.head.repo.full_name == github.repository)) && fromJSON(vars.CI_PREFLIGHT_RUNS_ON || '["self-hosted","linux","x64","bigdisk"]') || 'ubuntu-latest'`
	// selfHostedWaiver opens the waiver a job that leaves hostedRunner
	// carries in its runs-on line comment, followed by a category and a
	// measured reason.
	selfHostedWaiver = "# self-hosted: "
)

// waiverCategories are the categories a ci.yml waiver may name: the job
// needs specific hardware, or it needs more than a standard hosted runner's
// 4 vCPU, 16 GB memory, about 14 GB free disk or 6 hours. `credential:` is
// only for the Codex review job in code-review.yml, never in ci.yml.
var waiverCategories = []string{"hardware", "oversize"}

// ciJob is one ci.yml job's runs-on node.
type ciJob struct {
	name   string
	runsOn *yaml.Node
}

// runnerJobs parses ci.yml and returns its jobs in order, or a problem.
func runnerJobs(body []byte) ([]ciJob, string) {
	var doc yaml.Node
	if err := yaml.Unmarshal(body, &doc); err != nil || len(doc.Content) == 0 {
		return nil, "ci.yml does not parse: " + errString(err)
	}
	jobs := mapValue(doc.Content[0], "jobs")
	if jobs == nil || len(jobs.Content) == 0 {
		return nil, "ci.yml has no jobs"
	}
	var out []ciJob
	for i := 0; i+1 < len(jobs.Content); i += 2 {
		// A reusable-workflow call (ci-template v1.81's failure-issue job)
		// takes no runner of its own: the called workflow's jobs pick theirs.
		if mapValue(jobs.Content[i+1], "uses") != nil {
			continue
		}
		out = append(out, ciJob{jobs.Content[i].Value, mapValue(jobs.Content[i+1], "runs-on")})
	}
	return out, ""
}

// waiverProblem checks the self-hosted waiver in a runs-on line comment and
// returns "" when it names an allowed category and a non-empty reason.
func waiverProblem(comment string) string {
	i := strings.Index(comment+" ", strings.TrimSpace(selfHostedWaiver)+" ")
	if i < 0 {
		return "carries no `" + selfHostedWaiver + "hardware: <reason>` or `" + selfHostedWaiver + "oversize: <reason>` waiver"
	}
	rest := strings.TrimSpace(comment[i+len(strings.TrimSpace(selfHostedWaiver)):])
	category, reason, ok := strings.Cut(rest, ":")
	category = strings.TrimSpace(category)
	switch {
	case ok && category == "credential":
		return "has a credential: waiver, which only the Codex review job in code-review.yml may carry"
	case !ok || !slices.Contains(waiverCategories, category):
		return "has a waiver that names no category: want `" + selfHostedWaiver + "hardware: <reason>` or `" + selfHostedWaiver + "oversize: <reason>`, got " + strconv.Quote(comment)
	case strings.TrimSpace(reason) == "":
		return "has a " + category + ": waiver with an empty reason"
	}
	return ""
}

// reviewOnlyLabels are the review runners' labels. Only code-review.yml's
// review jobs run on them; no other job may take one, waiver or not.
var reviewOnlyLabels = []string{"codex", "qwen"}

// isReviewOnlyLabel reports whether l is a review runner's label; runner
// labels match without regard to case.
func isReviewOnlyLabel(l string) bool {
	return slices.ContainsFunc(reviewOnlyLabels, func(r string) bool { return strings.EqualFold(r, l) })
}

// exprLiteral is a single- or double-quoted word inside a runs-on
// expression, which catches a label given as a string literal or inside a
// fromJSON array.
var exprLiteral = regexp.MustCompile(`["']([A-Za-z0-9_.-]+)["']`)

// runsOnLabels returns the labels a runs-on node names: the scalar's value
// (for an expression, every quoted word in it, any of which the expression
// can pick), each scalar in a sequence (an expression entry read as a
// scalar runs-on is), or the labels value (scalar or sequence) of a mapping.
func runsOnLabels(n *yaml.Node) []string {
	if n == nil {
		return nil
	}
	switch n.Kind {
	case yaml.ScalarNode:
		if strings.Contains(n.Value, "${{") {
			var out []string
			for _, m := range exprLiteral.FindAllStringSubmatch(n.Value, -1) {
				out = append(out, m[1])
			}
			return out
		}
		return []string{n.Value}
	case yaml.SequenceNode:
		var out []string
		for _, c := range n.Content {
			if c.Kind == yaml.ScalarNode {
				out = append(out, runsOnLabels(c)...)
			}
		}
		return out
	case yaml.MappingNode:
		if l := mapValue(n, "labels"); l != nil && l.Kind != yaml.MappingNode {
			return runsOnLabels(l)
		}
	}
	return nil
}

// reviewLabelProblems reports every job of a workflow that runs on a
// review-only label.
func reviewLabelProblems(body []byte) []string {
	var doc yaml.Node
	if err := yaml.Unmarshal(body, &doc); err != nil || len(doc.Content) == 0 {
		return []string{"the workflow does not parse: " + errString(err)}
	}
	jobs := mapValue(doc.Content[0], "jobs")
	if jobs == nil {
		return nil
	}
	var problems []string
	for i := 0; i+1 < len(jobs.Content); i += 2 {
		for _, l := range runsOnLabels(mapValue(jobs.Content[i+1], "runs-on")) {
			if isReviewOnlyLabel(l) {
				problems = append(problems, "job "+jobs.Content[i].Value+" runs on the review-only label "+strconv.Quote(l))
			}
		}
	}
	return problems
}

// runnerProblems lists every ci.yml job whose runs-on breaks the runner
// rule, given the workflow's text: a job runs on hostedRunner, on exactly
// overflowRunnerDocker (the pool the balanced selector picks), or on a
// self-hosted label with a categorised waiver, and never on
// any other expression, which can pick a self-hosted label. The exactRunners
// jobs run on exactly their own value, with no waiver.
func runnerProblems(body []byte) []string {
	jobs, problem := runnerJobs(body)
	if problem != "" {
		return []string{problem}
	}
	var problems []string
	for _, j := range jobs {
		where := "job " + j.name
		for _, l := range runsOnLabels(j.runsOn) {
			if isReviewOnlyLabel(l) {
				problems = append(problems, where+" runs on the review-only label "+strconv.Quote(l)+", which only code-review.yml may use")
			}
		}
		switch {
		case j.runsOn == nil:
			problems = append(problems, where+" has no runs-on")
		case j.runsOn.Kind != yaml.ScalarNode:
			problems = append(problems, where+" runs on a label list; every job runs on "+hostedRunner+" or one self-hosted label with a waiver")
			if p := waiverProblem(j.runsOn.LineComment); p != "" {
				problems = append(problems, where+" "+p)
			}
		case exactRunners[j.name] != "":
			if j.runsOn.Value != exactRunners[j.name] {
				problems = append(problems, where+" runs on "+strconv.Quote(j.runsOn.Value)+"; "+j.name+" runs on exactly its own runs-on (ci-template v1.95.0)")
			}
		case j.runsOn.Value == overflowRunnerDocker:
		case strings.Contains(j.runsOn.Value, "${{"):
			problems = append(problems, where+" runs on an expression, which can pick a self-hosted label: "+strconv.Quote(j.runsOn.Value))
		case j.runsOn.Value != hostedRunner:
			if p := waiverProblem(j.runsOn.LineComment); p != "" {
				problems = append(problems, where+" runs on "+strconv.Quote(j.runsOn.Value)+" and "+p)
			}
		}
	}
	return problems
}

// exactRunners are the ci.yml jobs that never take a waiver, each with its
// exact runs-on. Two of them can take the units CI_LIGHT_RUNNER names:
// preflight on a pull request (ci-template v1.95.0) and ci-gate in a
// merge_group run (v1.97.0).
var exactRunners = map[string]string{
	"preflight":   lightRunnerHosted,
	"gitleaks":    hostedRunner,
	"ci-gate":     gateLightRunner,
	"queue-sweep": hostedRunner,
}

// mapValue returns the value of key in the mapping n, or nil.
func mapValue(n *yaml.Node, key string) *yaml.Node {
	if n == nil || n.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i+1 < len(n.Content); i += 2 {
		if n.Content[i].Value == key {
			return n.Content[i+1]
		}
	}
	return nil
}

func errString(err error) string {
	if err == nil {
		return "empty document"
	}
	return err.Error()
}

func readCI(t *testing.T) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(repoRoot, ".github", "workflows", "ci.yml"))
	if err != nil {
		t.Fatalf("read ci.yml: %v", err)
	}
	return b
}

// TestCIRunsHostedFirst holds the runner rule on ci.yml, and that no job
// carries a self-hosted waiver today: every job runs on hostedRunner, on
// overflowRunnerDocker or, for an exactRunners job, on its own value.
func TestCIRunsHostedFirst(t *testing.T) {
	body := readCI(t)
	for _, p := range runnerProblems(body) {
		t.Error(p)
	}
	jobs, problem := runnerJobs(body)
	if problem != "" {
		t.Fatal(problem)
	}
	for _, j := range jobs {
		if j.runsOn != nil && j.runsOn.Value != hostedRunner && j.runsOn.Value != overflowRunnerDocker && j.runsOn.Value != exactRunners[j.name] {
			t.Errorf("job %s runs on %q; no ci.yml job is waived off %s today", j.name, j.runsOn.Value, hostedRunner)
		}
	}
}

// TestRunnerProblems_Mutations shows that runnerProblems reports each
// regression of ci.yml's runners, and accepts a categorised waiver.
func TestRunnerProblems_Mutations(t *testing.T) {
	body := string(readCI(t))
	if p := runnerProblems([]byte(body)); len(p) != 0 {
		t.Fatalf("ci.yml itself has problems: %v", p)
	}
	coverage := func(runsOn string) func(string) string {
		return func(b string) string { return replaceJobRunner(t, b, "coverage", runsOn) }
	}
	const split = `${{ contains(fromJSON('[0, 2]'), matrix.shard) && ((github.event_name == 'push' && github.ref == 'refs/heads/main') || (github.event_name == 'pull_request' && github.event.pull_request.head.repo.full_name == github.repository)) && fromJSON('["self-hosted","linux","x64","bigdisk"]') || 'ubuntu-latest' }}`
	for _, c := range []struct {
		name   string
		mutate func(string) string
		want   string // "" when the mutation is allowed
	}{
		{"a job sent to a self-hosted label", coverage("bigdisk"), "job coverage runs on \"bigdisk\" and carries no"},
		{"a job sent to a self-hosted label list", coverage("[self-hosted, linux, x64, bigdisk]"), "job coverage runs on a label list"},
		{"the split expression put back", func(b string) string {
			return replaceJobRunner(t, b, "unit", split+"  "+selfHostedWaiver+"oversize: overflow split")
		}, "job unit runs on an expression"},
		{"the Gitea release arm put back", func(b string) string {
			return replaceJobRunner(t, b, "publish-images", `${{ github.server_url == 'https://github.com' && 'ubuntu-latest' || 'release' }}`)
		}, "job publish-images runs on an expression"},
		{"a v1.48 output read without its forge arm", coverage(`${{ fromJSON(needs.preflight.outputs.runner_docker) }}`), "job coverage runs on an expression"},
		{"preflight's v1.63 runs-on on another job", coverage(preflightRunnerV163), "job coverage runs on an expression"},
		{"preflight's v1.63 runs-on put back", func(b string) string {
			return replaceJobRunner(t, b, "preflight", preflightRunnerV163)
		}, "; preflight runs on exactly its own runs-on"},
		{"preflight's v1.66 runs-on put back", func(b string) string {
			return replaceJobRunner(t, b, "preflight", preflightRunnerV166)
		}, "; preflight runs on exactly its own runs-on"},
		{"preflight on a waived self-hosted label", func(b string) string {
			return replaceJobRunner(t, b, "preflight", "bigdisk  "+selfHostedWaiver+"oversize: measured 40 GB of disk")
		}, "job preflight runs on \"bigdisk\"; preflight runs on exactly its own runs-on"},
		{"preflight's queue label test dropped", func(b string) string {
			return replaceJobRunner(t, b, "preflight", strings.Replace(queueFirstRunner, "vars.CI_QUEUE_RUNNER_LABEL == 'merge-queue' && ", "", 1))
		}, "; preflight runs on exactly its own runs-on"},
		{"gitleaks on the queue runners of every event", func(b string) string {
			return replaceJobRunner(t, b, "gitleaks", strings.Replace(queueFirstRunner, "github.event_name == 'merge_group' && ", "", 1))
		}, "; gitleaks runs on exactly its own runs-on"},
		{"queue-sweep on a waived self-hosted label", func(b string) string {
			return replaceJobRunner(t, b, "queue-sweep", "bigdisk  "+selfHostedWaiver+"oversize: measured 40 GB of disk")
		}, "job queue-sweep runs on \"bigdisk\"; queue-sweep runs on exactly its own runs-on"},
		{"preflight's v1.89.0 runs-on put back", func(b string) string {
			return replaceJobRunner(t, b, "preflight", queueFirstRunner)
		}, "; preflight runs on exactly its own runs-on"},
		{"gitleaks' v1.89.0 runs-on put back", func(b string) string {
			return replaceJobRunner(t, b, "gitleaks", queueFirstRunner)
		}, "; gitleaks runs on exactly its own runs-on"},
		{"queue-sweep's v1.89.0 runs-on put back", func(b string) string {
			return replaceJobRunner(t, b, "queue-sweep", queueFirstRunner)
		}, "; queue-sweep runs on exactly its own runs-on"},
		{"the queue runners' runs-on on another job", coverage(queueFirstRunner), "job coverage runs on an expression"},
		{"the queue runners' runs-on on a hosted job", func(b string) string {
			return replaceJobRunner(t, b, "publish-images", queueFirstRunner)
		}, "job publish-images runs on an expression"},
		{"preflight's v1.89.1 runs-on put back", func(b string) string {
			return replaceJobRunner(t, b, "preflight", hostedRunner)
		}, "; preflight runs on exactly its own runs-on"},
		{"preflight's v1.90.0 runs-on put back", func(b string) string {
			return replaceJobRunner(t, b, "preflight", lightRunnerHostedV190)
		}, "; preflight runs on exactly its own runs-on"},
		{"gitleaks' v1.90.0 runs-on put back", func(b string) string {
			return replaceJobRunner(t, b, "gitleaks", lightRunnerHostedV190)
		}, "; gitleaks runs on exactly its own runs-on"},
		{"queue-sweep's v1.90.0 runs-on put back", func(b string) string {
			return replaceJobRunner(t, b, "queue-sweep", lightRunnerHostedV190)
		}, "; queue-sweep runs on exactly its own runs-on"},
		{"CI Gate's v1.90.0 runs-on put back", func(b string) string {
			return replaceJobRunner(t, b, "ci-gate", lightRunnerGateV190)
		}, "; ci-gate runs on exactly its own runs-on"},
		{"CI Gate's v1.48 runs-on put back", func(b string) string {
			return replaceJobRunner(t, b, "ci-gate", overflowRunnerGate)
		}, "; ci-gate runs on exactly its own runs-on"},
		{"CI Gate on a unit at every attempt", func(b string) string {
			return replaceJobRunner(t, b, "ci-gate", strings.Replace(gateLightRunner, `github.run_attempt == 1 && `, ``, 1))
		}, "; ci-gate runs on exactly its own runs-on"},
		{"CI Gate on a unit at every event", func(b string) string {
			return replaceJobRunner(t, b, "ci-gate", strings.Replace(gateLightRunner, `github.event_name == 'merge_group' && `, ``, 1))
		}, "; ci-gate runs on exactly its own runs-on"},
		{"CI Gate on a unit without the tier label", func(b string) string {
			return replaceJobRunner(t, b, "ci-gate", strings.Replace(gateLightRunner, `,"pr-tier"`, ``, 1))
		}, "; ci-gate runs on exactly its own runs-on"},
		{"CI Gate with a pool label more", func(b string) string {
			return replaceJobRunner(t, b, "ci-gate", strings.Replace(gateLightRunner, `"bigdisk-docker"]`, `"bigdisk-docker","batch"]`, 1))
		}, "; ci-gate runs on exactly its own runs-on"},
		{"CI Gate's runs-on on gitleaks", func(b string) string {
			return replaceJobRunner(t, b, "gitleaks", gateLightRunner)
		}, "; gitleaks runs on exactly its own runs-on"},
		{"CI Gate's runs-on on another job", coverage(gateLightRunner), "job coverage runs on an expression"},
		{"CI Gate's v1.48 runs-on on another job", coverage(overflowRunnerGate), "job coverage runs on an expression"},
		{"gitleaks with a batch fallback off github.com", func(b string) string {
			return replaceJobRunner(t, b, "gitleaks", lightRunnerTest+`github.server_url == 'https://github.com' && 'ubuntu-latest' || 'batch' }}`)
		}, "; gitleaks runs on exactly its own runs-on"},
		{"preflight's light expression on another job", coverage(lightRunnerHosted), "job coverage runs on an expression"},
		{"CI Gate's v1.90.0 expression on another job", coverage(lightRunnerGateV190), "job coverage runs on an expression"},
		{"preflight's light expression on a hosted job", func(b string) string {
			return replaceJobRunner(t, b, "publish-images", lightRunnerHosted)
		}, "job publish-images runs on an expression"},
		{"the light expression on the template tests", func(b string) string {
			return replaceJobRunner(t, b, templateTestsJob, lightRunnerHosted)
		}, "job template-tests runs on an expression"},
		{"a bare waiver", coverage("bigdisk  " + selfHostedWaiver + "needs a big disk"), "names no category"},
		{"a credential waiver", coverage("bigdisk  " + selfHostedWaiver + "credential: the token is here"), "credential: waiver"},
		{"a waiver with an empty reason", coverage("bigdisk  " + selfHostedWaiver + "hardware: "), "hardware: waiver with an empty reason"},
		{"a waiver with an empty oversize reason", coverage("bigdisk  " + selfHostedWaiver + "oversize:"), "oversize: waiver with an empty reason"},
		{"a waiver with neither category nor reason", coverage("bigdisk  " + selfHostedWaiver), "names no category"},
		{"a hardware waiver is allowed", coverage("gpu  " + selfHostedWaiver + "hardware: needs the GPU host"), ""},
		{"an oversize waiver is allowed", coverage("bigdisk  " + selfHostedWaiver + "oversize: measured 40 GB of disk"), ""},
		{"the codex review label with a waiver", coverage("codex  " + selfHostedWaiver + "hardware: x"), "review-only"},
		{"the qwen review label with a waiver", coverage("qwen  " + selfHostedWaiver + "hardware: x"), "review-only"},
		{"the codex review label in a list", coverage("[self-hosted, codex]"), "review-only"},
		{"the codex review label in an expression inside a list", coverage(`[self-hosted, "${{ 'codex' }}"]`), "review-only"},
		{"the qwen review label in an expression inside a labels mapping list", coverage(`{labels: [self-hosted, "${{ 'qwen' }}"]}`), "review-only"},
		{"the codex review label in an expression", coverage("${{ github.server_url == 'https://github.com' && 'codex' || 'ubuntu-latest' }}"), "review-only"},
	} {
		t.Run(c.name, func(t *testing.T) {
			mutated := c.mutate(body)
			if mutated == body {
				t.Fatal("the mutation changed nothing")
			}
			p := runnerProblems([]byte(mutated))
			if c.want == "" {
				if len(p) != 0 {
					t.Fatalf("want no problem, got %v", p)
				}
				return
			}
			if !slices.ContainsFunc(p, func(s string) bool { return strings.Contains(s, c.want) }) {
				t.Fatalf("want a problem containing %q, got %v", c.want, p)
			}
		})
	}
}

// TestRunnerProblems_LightExpressionIsExact: preflight's light expression
// with one part changed or dropped is refused, and so is the expression
// itself in every other job.
func TestRunnerProblems_LightExpressionIsExact(t *testing.T) {
	body := string(readCI(t))
	const labels = `["self-hosted","linux","x64","{0}","pr-tier"]`
	for _, c := range []struct{ name, from, to string }{
		{"the pool test negated", "vars.CI_RUNNER_POOL == 'balanced'", "vars.CI_RUNNER_POOL != 'balanced'"},
		{"the pool test dropped", "vars.CI_RUNNER_POOL == 'balanced' && ", ""},
		{"the repository test negated", "full_name == github.repository", "full_name != github.repository"},
		{"the repository test dropped", "github.event.pull_request.head.repo.full_name == github.repository && ", ""},
		{"every event", "github.event_name == 'pull_request' && ", ""},
		{"another event", "github.event_name == 'pull_request'", "github.event_name == 'merge_group'"},
		{"every attempt", "github.run_attempt == 1 && ", ""},
		{"another attempt", "github.run_attempt == 1", "github.run_attempt == 2"},
		{"the label test negated", "&& contains(", "&& !contains("},
		{"another pool label", `"light",`, `"right",`},
		{"a pool label more", `"bigdisk-docker"]`, `"bigdisk-docker","batch"]`},
		{"another tier label", `"pr-tier"`, `"pr-tien"`},
		{"no tier label", `,"pr-tier"`, ""},
		{"another variable", "vars.CI_LIGHT_RUNNER)) ||", "vars.CI_LIGHT_RUNNEX)) ||"},
		{"the light list twice", "|| 'ubuntu-latest'", "|| fromJSON(format('" + labels + "', vars.CI_LIGHT_RUNNER)) || 'ubuntu-latest'"},
		{"a self-hosted fallback", "|| 'ubuntu-latest'", "|| 'bigdisk'"},
		{"a blank more at the end", " }}", "  }}"},
	} {
		runsOn := strings.Replace(lightRunnerHosted, c.from, c.to, 1)
		if runsOn == lightRunnerHosted {
			t.Fatalf("%s: the mutation changed nothing", c.name)
		}
		const want = "; preflight runs on exactly its own runs-on"
		p := runnerProblems([]byte(replaceJobRunner(t, body, "preflight", runsOn)))
		if !slices.ContainsFunc(p, func(s string) bool { return strings.Contains(s, want) }) {
			t.Errorf("%s: want a problem containing %q, got %v", c.name, want, p)
		}
	}
	jobs, problem := runnerJobs([]byte(body))
	if problem != "" {
		t.Fatal(problem)
	}
	for _, j := range jobs {
		if j.name == "preflight" {
			continue
		}
		p := runnerProblems([]byte(replaceJobRunner(t, body, j.name, lightRunnerHosted)))
		if !slices.ContainsFunc(p, func(s string) bool { return strings.HasPrefix(s, "job "+j.name+" runs on ") }) {
			t.Errorf("the light expression on %s: want a problem of that job, got %v", j.name, p)
		}
	}
}

// mergeGroupRunnerProblems lists every ci.yml job whose runs-on is not one of
// the forms a merge_group run allows (ci-template v1.94.0 and v1.97.0): a job
// runs on hostedRunner, reads preflight's runner_docker output, which such a
// run sets to hostedRunner, or is preflight with its own expression. ci-gate
// alone may take a self-hosted unit, with gateLightRunner. A job whose
// condition keeps it out of a merge_group run is held to it too.
func mergeGroupRunnerProblems(body []byte) []string {
	jobs, problem := runnerJobs(body)
	if problem != "" {
		return []string{problem}
	}
	var problems []string
	for _, j := range jobs {
		switch {
		case j.runsOn == nil:
			problems = append(problems, "job "+j.name+" has no runs-on")
		case j.runsOn.Kind != yaml.ScalarNode:
			problems = append(problems, "job "+j.name+" runs on a label list in a merge_group run")
		case j.runsOn.Value == hostedRunner, j.runsOn.Value == overflowRunnerDocker:
		case j.name == "preflight" && j.runsOn.Value == lightRunnerHosted:
		case j.name == "ci-gate" && j.runsOn.Value == gateLightRunner:
		default:
			problems = append(problems, "job "+j.name+" has a runs-on that is not allowed in a merge_group run: "+strconv.Quote(j.runsOn.Value))
		}
	}
	return problems
}

// TestCIMergeGroupRunsHosted: no ci.yml job but ci-gate can take a self-hosted
// runner in a merge_group run. Each runs-on is one of the allowed forms, and
// gives hostedRunner with the outputs preflight has in such a run
// (TestRunnerSelect) under every value of the runner variables. ci-gate takes
// the unit CI_LIGHT_RUNNER names on the run's first attempt, under every
// CI_RUNNER_POOL, and is hosted on a re-run.
func TestCIMergeGroupRunsHosted(t *testing.T) {
	body := readCI(t)
	for _, p := range mergeGroupRunnerProblems(body) {
		t.Error(p)
	}
	jobs, problem := runnerJobs(body)
	if problem != "" {
		t.Fatal(problem)
	}
	for _, j := range jobs {
		if j.runsOn == nil || j.runsOn.Kind != yaml.ScalarNode {
			continue // reported above
		}
		for _, pool := range []any{"hosted", "self-hosted", "balanced", nil, "", "Balanced"} {
			for _, label := range []any{nil, "", "light", "bigdisk", "bigdisk-docker", "merge-queue"} {
				for _, attempt := range []string{"1", "2"} {
					ctx := ghContext(githubCom, "merge_group", "refs/heads/gh-readonly-queue/main/pr-1-0", "")
					ctx["github"].(map[string]any)["run_attempt"] = attempt
					ctx["vars"] = map[string]any{
						"CI_RUNNER_POOL": pool, "CI_LIGHT_RUNNER": label, "CI_QUEUE_RUNNER_LABEL": label,
						"CI_PR_RUNNER_LABEL": label, "CI_MAIN_RUNNER_LABEL": label, "CI_MAIN_RUNNER_LABEL_DOCKER": label,
					}
					ctx["needs"] = map[string]any{"preflight": map[string]any{"outputs": map[string]any{
						"runner": `"ubuntu-latest"`, "runner_docker": `"ubuntu-latest"`,
					}}}
					var want any = hostedRunner
					if j.name == "ci-gate" && attempt == "1" && slices.Contains([]any{"light", "bigdisk", "bigdisk-docker"}, label) {
						want = []any{"self-hosted", "linux", "x64", label, "pr-tier"}
					}
					got, err := ghEval(j.runsOn.Value, ctx)
					if err != nil {
						t.Fatalf("job %s: %v", j.name, err)
					}
					if !reflect.DeepEqual(got, want) {
						t.Errorf("job %s, attempt %s, pool %v, labels %v: a merge_group run takes %v, want %v", j.name, attempt, pool, label, got, want)
					}
				}
			}
		}
	}
}

// TestCIMergeGroupRunsHosted_Mutations: the check catches each runs-on that
// gave a merge_group run a self-hosted runner before, a plain label, and CI
// Gate's own runs-on on another job or with a part changed.
func TestCIMergeGroupRunsHosted_Mutations(t *testing.T) {
	body := string(readCI(t))
	for _, c := range []struct{ name, job, runsOn string }{
		{"a waived self-hosted label", "lint", "bigdisk  " + selfHostedWaiver + "oversize: measured 40 GB of disk"},
		{"a label list", "image", "[self-hosted, linux, x64, bigdisk]"},
		{"the v1.89.0 queue runner on preflight", "preflight", queueFirstRunner},
		{"the v1.90.0 light expression on preflight", "preflight", lightRunnerHostedV190},
		{"the v1.90.0 light expression on gitleaks", "gitleaks", lightRunnerHostedV190},
		{"the v1.90.0 light expression on queue-sweep", "queue-sweep", lightRunnerHostedV190},
		{"the v1.90.0 light expression on CI Gate", "ci-gate", lightRunnerGateV190},
		{"preflight's expression on gitleaks", "gitleaks", lightRunnerHosted},
		{"CI Gate's v1.48 runs-on put back", "ci-gate", overflowRunnerGate},
		{"CI Gate's runs-on on gitleaks", "gitleaks", gateLightRunner},
		{"CI Gate's runs-on on coverage", "coverage", gateLightRunner},
		{"CI Gate on a unit at every attempt", "ci-gate", strings.Replace(gateLightRunner, "github.run_attempt == 1 && ", "", 1)},
	} {
		p := mergeGroupRunnerProblems([]byte(replaceJobRunner(t, body, c.job, c.runsOn)))
		if len(p) != 1 || !strings.HasPrefix(p[0], "job "+c.job+" ") {
			t.Errorf("%s: want one problem of job %s, got %v", c.name, c.job, p)
		}
	}
}

// gateUnitKeys are the keys that CI Gate, and each of its steps, may not have:
// it runs on a unit that also serves pull requests (ci-template v1.97.0). The
// job's own permissions key is not one of them: gateUnitProblems requires it.
var gateUnitKeys = []string{"uses", "container", "services", "environment"}

// gateUnitProblems lists what ci.yml's ci-gate job has beyond the reading of
// its needs results: a gateUnitKeys key in the job or a step, a permissions
// key in a step, or a text that names a secret or token. GitHub gives every
// job a token, named or not, so the job must declare permissions: {}, which
// leaves that token no rights.
func gateUnitProblems(body []byte) []string {
	job := ciJobNode(body, "ci-gate")
	steps := mapValue(job, "steps")
	if steps == nil || steps.Kind != yaml.SequenceNode || len(steps.Content) == 0 {
		return []string{"ci.yml has no ci-gate job with steps"}
	}
	var problems []string
	if p := mapValue(job, "permissions"); p == nil || p.Kind != yaml.MappingNode || len(p.Content) != 0 {
		problems = append(problems, "ci-gate does not declare permissions: {}")
	}
	for _, key := range gateUnitKeys {
		if mapValue(job, key) != nil {
			problems = append(problems, "ci-gate has the key "+key)
		}
	}
	for i, step := range steps.Content {
		for _, key := range append([]string{"permissions"}, gateUnitKeys...) {
			if mapValue(step, key) != nil {
				problems = append(problems, fmt.Sprintf("ci-gate step %d has the key %s", i+1, key))
			}
		}
	}
	_, text, ok := strings.Cut(string(body), "\n  ci-gate:\n")
	if !ok {
		return append(problems, "ci.yml has no ci-gate: line")
	}
	if end := nextJobLine.FindStringIndex(text); end != nil {
		text = text[:end[0]]
	}
	// This proves that the job's text names no secret or token, not that the
	// job gets no token.
	for _, word := range []string{"secrets.", "github.token", "GITHUB_TOKEN"} {
		if strings.Contains(text, word) {
			problems = append(problems, "ci-gate names "+word)
		}
	}
	return problems
}

// nextJobLine is the first line after a job's own text: a line indented as a
// job key or less.
var nextJobLine = regexp.MustCompile(`(?m)^ {0,2}[^ \n]`)

// TestCIGateReadsNeedsOnly: CI Gate has no action, container, service or
// environment, its token has no rights, and its text names no secret or token.
func TestCIGateReadsNeedsOnly(t *testing.T) {
	for _, p := range gateUnitProblems(readCI(t)) {
		t.Error(p)
	}
}

// TestCIGateReadsNeedsOnly_Mutations: the check catches each of them.
func TestCIGateReadsNeedsOnly_Mutations(t *testing.T) {
	body := string(readCI(t))
	const (
		job  = "    timeout-minutes: "
		step = "      - name: Fail closed on any non-success\n"
	)
	for _, c := range []struct{ name, before, add, want string }{
		{"a uses step", step, "      - uses: actions/checkout@v4\n", "ci-gate step 2 has the key uses"},
		{"a container", job, "    container: alpine\n", "ci-gate has the key container"},
		{"a service", job, "    services: {db: {image: alpine}}\n", "ci-gate has the key services"},
		{"a permission on a step", step, "      - run: \"true\"\n        permissions: {contents: read}\n", "ci-gate step 2 has the key permissions"},
		{"an environment", job, "    environment: release\n", "ci-gate has the key environment"},
		{"a secret", job, "    env: {T: \"${{ secrets.AGENT_TOKEN }}\"}\n", "ci-gate names secrets."},
		{"the run's token", job, "    env: {T: \"${{ github.token }}\"}\n", "ci-gate names github.token"},
		{"the token's variable", step, "      - run: echo \"${GITHUB_TOKEN}\"\n", "ci-gate names GITHUB_TOKEN"},
	} {
		start := strings.Index(body, "\n  ci-gate:\n")
		i := strings.Index(body[max(start, 0):], c.before)
		if start < 0 || i < 0 {
			t.Fatalf("%s: ci-gate has no line %q", c.name, c.before)
		}
		p := gateUnitProblems([]byte(body[:start+i] + c.add + body[start+i:]))
		if !slices.Equal(p, []string{c.want}) {
			t.Errorf("%s: want the problem %q, got %v", c.name, c.want, p)
		}
	}
	// A second permissions key in the job is no valid YAML, so these cases
	// change the line that is there.
	const rights = "\n    permissions: {}"
	for _, c := range []struct{ name, line string }{
		{"no permissions key", "\n   "},
		{"a permission", "\n    permissions: {contents: read}"},
		{"read-all permissions", "\n    permissions: read-all"},
		{"permissions with no value", "\n    permissions:"},
	} {
		start := strings.Index(body, "\n  ci-gate:\n")
		i := strings.Index(body[max(start, 0):], rights)
		if start < 0 || i < 0 {
			t.Fatalf("%s: ci-gate has no line %q", c.name, rights)
		}
		p := gateUnitProblems([]byte(body[:start+i] + c.line + body[start+i+len(rights):]))
		if want := []string{"ci-gate does not declare permissions: {}"}; !slices.Equal(p, want) {
			t.Errorf("%s: want the problems %q, got %v", c.name, want, p)
		}
	}
	if p := gateUnitProblems([]byte("jobs: {}\n")); len(p) != 1 {
		t.Errorf("no ci-gate job: want one problem, got %v", p)
	}
}

// TestReviewRunnerLabelsStayInCodeReview holds the review runners' labels to
// code-review.yml: no other workflow names codex or qwen in a runs-on.
func TestReviewRunnerLabelsStayInCodeReview(t *testing.T) {
	files, err := filepath.Glob(filepath.Join(repoRoot, ".github", "workflows", "*.y*ml"))
	if err != nil {
		t.Fatal(err)
	}
	if len(files) == 0 {
		t.Fatal("no workflow files found")
	}
	for _, f := range files {
		body, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if filepath.Base(f) == "code-review.yml" {
			// The review jobs run here: the gate must still see their labels.
			p := reviewLabelProblems(body)
			for _, l := range reviewOnlyLabels {
				if !slices.ContainsFunc(p, func(s string) bool { return strings.HasSuffix(s, "label "+strconv.Quote(l)) }) {
					t.Errorf("code-review.yml: the gate does not see the review label %q in any runs-on, got %v", l, p)
				}
			}
			continue
		}
		if p := reviewLabelProblems(body); len(p) != 0 {
			t.Errorf("%s: %v", filepath.Base(f), p)
		}
	}
}

func TestReviewLabelProblems_Mutations(t *testing.T) {
	for _, c := range []struct {
		name, runsOn, want string // want is "" when the runs-on is allowed
	}{
		{"a scalar review label", "codex", "job j runs on the review-only label \"codex\""},
		{"a review label in a list", "[self-hosted, qwen]", "job j runs on the review-only label \"qwen\""},
		{"a review label in a labels mapping", "{labels: [codex]}", "job j runs on the review-only label \"codex\""},
		{"a hosted runner", "ubuntu-latest", ""},
		{"a review label in an expression", "${{ github.server_url == 'https://github.com' && 'codex' || 'ubuntu-latest' }}", "job j runs on the review-only label \"codex\""},
		{"a review label in a fromJSON array", "${{ fromJSON('[\"self-hosted\",\"qwen\"]') }}", "job j runs on the review-only label \"qwen\""},
		{"a review label in an expression inside a list", `[self-hosted, "${{ 'codex' }}"]`, "job j runs on the review-only label \"codex\""},
		{"a review label in an expression inside a labels mapping list", `{labels: [self-hosted, "${{ 'qwen' }}"]}`, "job j runs on the review-only label \"qwen\""},
		{"a review label in a fromJSON expression inside a list", `[self-hosted, "${{ fromJSON('[\"linux\",\"codex\"]') }}"]`, "job j runs on the review-only label \"codex\""},
		{"an expression inside a list with no review label", `[self-hosted, "${{ 'bigdisk' }}"]`, ""},
		{"a review label in another case", "Codex", "job j runs on the review-only label \"Codex\""},
		{"an expression with no review label", queueFirstRunner, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			body := "on: push\njobs:\n  j:\n    runs-on: " + c.runsOn + "\n    steps:\n      - run: true\n"
			p := reviewLabelProblems([]byte(body))
			if c.want == "" {
				if len(p) != 0 {
					t.Fatalf("want no problem, got %v", p)
				}
				return
			}
			if !slices.ContainsFunc(p, func(s string) bool { return strings.Contains(s, c.want) }) {
				t.Fatalf("want a problem containing %q, got %v", c.want, p)
			}
		})
	}
}

// TestRunnerProblems_Unparsable shows a broken or empty workflow is reported.
func TestRunnerProblems_Unparsable(t *testing.T) {
	for in, want := range map[string]string{"jobs: [": "does not parse", "on: push\n": "has no jobs"} {
		if p := runnerProblems([]byte(in)); len(p) != 1 || !strings.Contains(p[0], want) {
			t.Errorf("runnerProblems(%q) = %v; want one problem containing %q", in, p, want)
		}
	}
}

// replaceJobRunner replaces the runs-on line of job in the workflow text.
func replaceJobRunner(t *testing.T, body, job, runsOn string) string {
	t.Helper()
	start := strings.Index(body, "\n  "+job+":\n")
	if start < 0 {
		t.Fatalf("ci.yml has no job %s", job)
	}
	i := strings.Index(body[start:], "    runs-on: ") + start
	end := strings.Index(body[i:], "\n") + i
	return body[:i] + "    runs-on: " + runsOn + body[end:]
}

// jobRunners is every ci.yml job's exact runs-on: the hosted-only jobs
// (publish-images, the template tests that need PyYAML, the unit-passes
// aggregator, gitleaks, queue-sweep and the privileged runtime harness),
// preflight, CI Gate, and the
// other jobs that build or run images (the Docker overflow class; since #2427 the unit shards, coverage and
// the unit-pass legs too).
var jobRunners = map[string]string{
	"preflight":                    lightRunnerHosted,
	"template-tests":               hostedRunner, // #4279: the merge queue runners have no PyYAML
	"publish-images":               hostedRunner,
	"toolchain":                    hostedRunner,
	"unit":                         overflowRunnerDocker,
	"coverage":                     overflowRunnerDocker,
	"unit-pass":                    overflowRunnerDocker,
	"unit-passes":                  hostedRunner,
	"lint":                         overflowRunnerDocker,
	"lint-secure-analyzer":         overflowRunnerDocker,
	"lint-vet":                     overflowRunnerDocker,
	"image":                        overflowRunnerDocker,
	"integration-image":            overflowRunnerDocker,
	"integration-test-image":       overflowRunnerDocker,
	"lint-gates":                   overflowRunnerDocker,
	"integration-shards":           overflowRunnerDocker, // #3518: go list in the toolchain image
	"integration":                  overflowRunnerDocker,
	"containerruntime-integration": hostedRunner, // privileged harness on an isolated VM
	"gitleaks":                     hostedRunner,
	"ci-gate":                      gateLightRunner,
	"queue-sweep":                  hostedRunner, // API calls only
}

// jobRunnerProblems lists each ci.yml job whose runs-on is not its jobRunners
// value, each job missing from the table, and each table job missing from
// ci.yml.
func jobRunnerProblems(body []byte) []string {
	jobs, problem := runnerJobs(body)
	if problem != "" {
		return []string{problem}
	}
	var problems []string
	seen := map[string]bool{}
	for _, j := range jobs {
		seen[j.name] = true
		want, ok := jobRunners[j.name]
		switch {
		case !ok:
			problems = append(problems, "job "+j.name+" is not in the runs-on table")
		case j.runsOn == nil:
			problems = append(problems, "job "+j.name+" has no runs-on; want "+strconv.Quote(want))
		case j.runsOn.Kind != yaml.ScalarNode || j.runsOn.Value != want:
			problems = append(problems, "job "+j.name+" runs on "+strconv.Quote(j.runsOn.Value)+"; want "+strconv.Quote(want))
		}
	}
	for _, name := range slices.Sorted(maps.Keys(jobRunners)) {
		if !seen[name] {
			problems = append(problems, "the runs-on table's job "+name+" is not in ci.yml")
		}
	}
	return problems
}

// TestCIJobRunners: each job runs on exactly its class's runs-on.
func TestCIJobRunners(t *testing.T) {
	for _, p := range jobRunnerProblems(readCI(t)) {
		t.Error(p)
	}
}

// TestCIJobRunners_Mutations: the per-job check catches a job moved to
// another class.
func TestCIJobRunners_Mutations(t *testing.T) {
	body := string(readCI(t))
	for _, c := range []struct{ job, runsOn, want string }{
		{"lint", hostedRunner, "job lint runs on \"ubuntu-latest\""},
		{"image", overflowRunnerGate, "job image runs on"},
		{"ci-gate", overflowRunnerDocker, "job ci-gate runs on"},
		{"preflight", hostedRunner, "job preflight runs on \"ubuntu-latest\""},
		{"preflight", lightRunnerHostedV190, "job preflight runs on \"${{"},
		{"ci-gate", lightRunnerGateV190, "job ci-gate runs on"},
		{"ci-gate", overflowRunnerGate, "job ci-gate runs on"},
		{"gitleaks", gateLightRunner, "job gitleaks runs on \"${{"},
		{"gitleaks", lightRunnerHosted, "job gitleaks runs on \"${{"},
		{"queue-sweep", lightRunnerHosted, "job queue-sweep runs on \"${{"},
		{"template-tests", lightRunnerHosted, "job template-tests runs on \"${{"},
		{"unit-passes", lightRunnerGateV190, "job unit-passes runs on \"${{"},
		{"coverage", hostedRunner, "job coverage runs on \"ubuntu-latest\""},
		{"unit-passes", overflowRunnerGate, "job unit-passes runs on"},
		{"unit-pass", hostedRunner, "job unit-pass runs on \"ubuntu-latest\""},
		{"lint-vet", hostedRunner, "job lint-vet runs on \"ubuntu-latest\""},
		// v1.89.1 withdrew queueFirstRunner: no job runs on it.
		{"preflight", queueFirstRunner, "job preflight runs on \"${{ github.event_name == 'merge_group'"},
		{"gitleaks", queueFirstRunner, "job gitleaks runs on \"${{ github.event_name == 'merge_group'"},
		{"queue-sweep", queueFirstRunner, "job queue-sweep runs on \"${{ github.event_name == 'merge_group'"},
		{"publish-images", queueFirstRunner, "job publish-images runs on \"${{"},
		{"template-tests", queueFirstRunner, "job template-tests runs on \"${{"},
		{"toolchain", queueFirstRunner, "job toolchain runs on \"${{"},
		{"unit-passes", queueFirstRunner, "job unit-passes runs on \"${{"},
		{"containerruntime-integration", queueFirstRunner, "job containerruntime-integration runs on \"${{"},
		// The bare v1.63 expression and the v1.66 one v1.76 withdrew are
		// regressions of preflight's runs-on.
		{"preflight", preflightRunnerV163, "job preflight runs on \"${{"},
		{"preflight", preflightRunnerV166, "job preflight runs on \"${{ vars.CI_RUNNER_POOL"},
	} {
		t.Run(c.job, func(t *testing.T) {
			mutated := replaceJobRunner(t, body, c.job, c.runsOn)
			if mutated == body {
				t.Fatal("the mutation changed nothing")
			}
			p := jobRunnerProblems([]byte(mutated))
			if !slices.ContainsFunc(p, func(s string) bool { return strings.Contains(s, c.want) }) {
				t.Fatalf("want a problem containing %q, got %v", c.want, p)
			}
		})
	}
	if p := jobRunnerProblems([]byte(strings.Replace(body, "\n  unit-passes:\n", "\n  unit-passes-renamed:\n", 1))); !slices.ContainsFunc(p, func(s string) bool {
		return strings.Contains(s, "unit-passes-renamed is not in the runs-on table")
	}) || !slices.ContainsFunc(p, func(s string) bool { return strings.Contains(s, "job unit-passes is not in ci.yml") }) {
		t.Errorf("a renamed job: want both the unknown and the missing job reported, got %v", p)
	}
}

// templateTestsJob is the hosted job of the template tests that import
// PyYAML (#4279), and templateTestsIf its condition: every run that is not
// held, as the preflight test steps have it.
const (
	templateTestsJob = "template-tests"
	templateTestsIf  = `${{ needs.preflight.outputs.verdict != 'held' }}`
)

// templateTestsRuns are the commands templateTestsJob runs.
var templateTestsRuns = []string{
	"python3 -I .github/workflows/testdata/code-review-v5230-tests.py .github/workflows/code-review.yml",
	"python3 -I .github/workflows/testdata/ci-v186-tests.py",
}

var (
	// pyImportRe is a Python import statement; group 1 is a from-import's
	// module, group 2 an import's module list.
	pyImportRe = regexp.MustCompile(`(?m)^[ \t]*(?:from[ \t]+([\w.]+)[ \t]+import\b|import[ \t]+([^#;\n]+))`)
	// testdataScriptRe is a script under .github/workflows/testdata in a
	// step's run.
	testdataScriptRe = regexp.MustCompile(`\.github/workflows/testdata/([\w.-]+\.py)`)
)

// importsPyYAML reports whether the script <name> under
// .github/workflows/testdata imports yaml, itself or through a module beside
// it.
func importsPyYAML(t *testing.T, name string, seen map[string]bool) bool {
	t.Helper()
	if seen[name] {
		return false
	}
	seen[name] = true
	dir := filepath.Join(workflowsDir, "testdata")
	for _, m := range pyImportRe.FindAllStringSubmatch(readFile(t, filepath.Join(dir, name)), -1) {
		for _, mod := range strings.Split(m[1]+m[2], ",") {
			fields := strings.Fields(mod)
			if len(fields) == 0 {
				continue
			}
			root, _, _ := strings.Cut(fields[0], ".")
			if root == "yaml" {
				return true
			}
			if _, err := os.Stat(filepath.Join(dir, root+".py")); err == nil && importsPyYAML(t, root+".py", seen) {
				return true
			}
		}
	}
	return false
}

// templateTestsProblems lists what breaks the rule of #4279: preflight, which
// may run on a self-hosted unit without PyYAML (CI_LIGHT_RUNNER), runs no
// testdata script that imports yaml; templateTestsJob runs those scripts on
// hostedRunner in every run that is not held; and CI Gate needs the job and
// checks it as `pr`, the tier a skipped job fails in a merge group.
func templateTestsProblems(t *testing.T, body []byte) []string {
	t.Helper()
	var problems []string
	runs := func(job string) []string {
		var out []string
		if steps := mapValue(ciJobNode(body, job), "steps"); steps != nil {
			for _, s := range steps.Content {
				r := mapValue(s, "run")
				if r == nil {
					continue
				}
				out = append(out, strings.TrimSpace(r.Value))
				if job == templateTestsJob && (mapValue(s, "if") != nil || mapValue(s, "continue-on-error") != nil) {
					problems = append(problems, "a step of "+job+" may be skipped or may fail: "+r.Value)
				}
			}
		}
		return out
	}
	scripts := 0
	for _, r := range runs("preflight") {
		for _, m := range testdataScriptRe.FindAllStringSubmatch(r, -1) {
			scripts++
			if importsPyYAML(t, m[1], map[string]bool{}) {
				problems = append(problems, "preflight runs "+m[1]+", which imports yaml; run it in "+templateTestsJob)
			}
		}
	}
	if scripts == 0 {
		problems = append(problems, "found no testdata script in preflight; the parse found too little")
	}
	job := ciJobNode(body, templateTestsJob)
	if v := mapValue(job, "runs-on"); v == nil || v.Value != hostedRunner {
		problems = append(problems, templateTestsJob+" does not run on "+hostedRunner)
	}
	if v := mapValue(job, "if"); v == nil || v.Value != templateTestsIf {
		problems = append(problems, templateTestsJob+"'s if: is not "+templateTestsIf)
	}
	if mapValue(job, "continue-on-error") != nil {
		problems = append(problems, templateTestsJob+" has continue-on-error")
	}
	got := runs(templateTestsJob)
	for _, want := range templateTestsRuns {
		if !slices.Contains(got, want) {
			problems = append(problems, templateTestsJob+" does not run "+want)
		}
	}
	_, bodies := ciJobs(t, string(body))
	gate := bodies[gateJobName]
	if !slices.Contains(gateNeeds(t, gate), templateTestsJob) {
		problems = append(problems, gateJobName+" does not need "+templateTestsJob)
	}
	if tier := gateChecks(gate)[templateTestsJob]; tier != "pr" {
		problems = append(problems, gateJobName+" checks "+templateTestsJob+" as "+strconv.Quote(tier)+"; want \"pr\"")
	}
	return problems
}

// TestCITemplateTestsRunHosted: the template tests that import PyYAML run in
// their own hosted job, which CI Gate requires, and never in preflight.
func TestCITemplateTestsRunHosted(t *testing.T) {
	for _, r := range templateTestsRuns {
		if m := testdataScriptRe.FindStringSubmatch(r); m == nil || !importsPyYAML(t, m[1], map[string]bool{}) {
			t.Errorf("%q runs no script that imports yaml; the import check finds too little", r)
		}
	}
	for _, p := range templateTestsProblems(t, readCI(t)) {
		t.Error(p)
	}
}

// TestCITemplateTestsRunHosted_Mutations: each part of the rule is caught
// when it breaks.
func TestCITemplateTestsRunHosted_Mutations(t *testing.T) {
	body := string(readCI(t))
	const preflightStep = "      - name: Runner select tests\n"
	inJob := func(from, to string) func(string) string {
		return func(b string) string {
			i := strings.Index(b, "\n  "+templateTestsJob+":\n")
			if i < 0 {
				t.Fatalf("ci.yml has no job %s", templateTestsJob)
			}
			return b[:i] + strings.Replace(b[i:], from, to, 1)
		}
	}
	replace := func(from, to string) func(string) string {
		return func(b string) string { return strings.Replace(b, from, to, 1) }
	}
	for _, c := range []struct {
		name   string
		mutate func(string) string
		want   string
	}{
		{"the code review suite back in preflight", replace(preflightStep, "      - name: Back\n        run: "+templateTestsRuns[0]+"\n"+preflightStep), "preflight runs code-review-v5230-tests.py"},
		{"the scope suite back in preflight", replace(preflightStep, "      - name: Back\n        run: "+templateTestsRuns[1]+"\n"+preflightStep), "preflight runs ci-v186-tests.py"},
		{"a merge queue runner", func(b string) string { return replaceJobRunner(t, b, templateTestsJob, queueFirstRunner) }, "does not run on " + hostedRunner},
		{"a narrower condition", inJob(templateTestsIf, "${{ needs.preflight.outputs.verdict == 'run' }}"), "'s if: is not"},
		{"a suite dropped", inJob("run: "+templateTestsRuns[1]+"\n", "run: true\n"), "does not run " + templateTestsRuns[1]},
		{"a step with a condition", inJob("run: "+templateTestsRuns[0]+"\n", "if: false\n        run: "+templateTestsRuns[0]+"\n"), "may be skipped"},
		{"CI Gate does not need it", replace("needs: [preflight, "+templateTestsJob+", toolchain, lint,", "needs: [preflight, toolchain, lint,"), "does not need " + templateTestsJob},
		{"CI Gate does not check it", replace("          check "+templateTestsJob+" ", "          true "+templateTestsJob+" "), "checks " + templateTestsJob + " as \"\""},
		{"CI Gate lets it skip", replace("needs."+templateTestsJob+".result }}\" pr", "needs."+templateTestsJob+".result }}\" code"), "as \"code\""},
	} {
		t.Run(c.name, func(t *testing.T) {
			mutated := c.mutate(body)
			if mutated == body {
				t.Fatal("the mutation changed nothing")
			}
			p := templateTestsProblems(t, []byte(mutated))
			if !slices.ContainsFunc(p, func(s string) bool { return strings.Contains(s, c.want) }) {
				t.Fatalf("want a problem containing %q, got %v", c.want, p)
			}
		})
	}
}

// ghToken is one token of a GitHub Actions expression: a single-quoted
// string literal (kind 's', text unquoted), an identifier or context path
// (kind 'i') or an operator or bracket (kind 'o').
type ghToken struct {
	kind byte
	text string
}

func ghTokenize(s string) ([]ghToken, error) {
	var toks []ghToken
	for i := 0; i < len(s); {
		c := s[i]
		switch {
		case c == ' ' || c == '\t' || c == '\n':
			i++
		case c == '\'':
			var b strings.Builder
			i++
			for {
				if i >= len(s) {
					return nil, fmt.Errorf("unterminated string in %q", s)
				}
				if s[i] == '\'' {
					if i+1 < len(s) && s[i+1] == '\'' {
						b.WriteByte('\'')
						i += 2
						continue
					}
					i++
					break
				}
				b.WriteByte(s[i])
				i++
			}
			toks = append(toks, ghToken{'s', b.String()})
		case strings.HasPrefix(s[i:], "==") || strings.HasPrefix(s[i:], "!=") ||
			strings.HasPrefix(s[i:], "&&") || strings.HasPrefix(s[i:], "||"):
			toks = append(toks, ghToken{'o', s[i : i+2]})
			i += 2
		case strings.ContainsRune("!(),", rune(c)):
			toks = append(toks, ghToken{'o', string(c)})
			i++
		case c == '_' || c == '-' || c == '.' || c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z':
			j := i
			for j < len(s) && (s[j] == '_' || s[j] == '-' || s[j] == '.' || s[j] >= '0' && s[j] <= '9' ||
				s[j] >= 'a' && s[j] <= 'z' || s[j] >= 'A' && s[j] <= 'Z') {
				j++
			}
			toks = append(toks, ghToken{'i', s[i:j]})
			i = j
		default:
			return nil, fmt.Errorf("unexpected %q in %q", c, s)
		}
	}
	return toks, nil
}

// ghParser evaluates a token list against a context while it parses. With
// eval false it only parses: the operand a short circuit skips. It calls
// six functions: fromJSON, startsWith (case-insensitive, its arguments cast
// to strings), contains (an element of a list, or part of a string, ignoring
// case), format, always() and cancelled(). The context key `__cancelled`
// stands for the run's cancelled status; a context without it is a run that
// is not cancelled.
type ghParser struct {
	toks []ghToken
	pos  int
	ctx  map[string]any
}

func (p *ghParser) peek(op string) bool {
	return p.pos < len(p.toks) && p.toks[p.pos].kind == 'o' && p.toks[p.pos].text == op
}

func (p *ghParser) or(eval bool) (any, error) {
	v, err := p.and(eval)
	for err == nil && p.peek("||") {
		p.pos++
		var r any
		r, err = p.and(eval && !ghTruthy(v))
		if eval && !ghTruthy(v) {
			v = r
		}
	}
	return v, err
}

func (p *ghParser) and(eval bool) (any, error) {
	v, err := p.eq(eval)
	for err == nil && p.peek("&&") {
		p.pos++
		var r any
		r, err = p.eq(eval && ghTruthy(v))
		if eval && ghTruthy(v) {
			v = r
		}
	}
	return v, err
}

func (p *ghParser) eq(eval bool) (any, error) {
	v, err := p.unary(eval)
	for err == nil && (p.peek("==") || p.peek("!=")) {
		neg := p.toks[p.pos].text == "!="
		p.pos++
		var r any
		r, err = p.unary(eval)
		v = ghEqual(v, r) != neg
	}
	return v, err
}

func (p *ghParser) unary(eval bool) (any, error) {
	if p.peek("!") {
		p.pos++
		v, err := p.unary(eval)
		return !ghTruthy(v), err
	}
	return p.primary(eval)
}

func (p *ghParser) primary(eval bool) (any, error) {
	if p.pos >= len(p.toks) {
		return nil, fmt.Errorf("expression ends early")
	}
	t := p.toks[p.pos]
	p.pos++
	switch {
	case t.kind == 'o' && t.text == "(":
		v, err := p.or(eval)
		if err == nil && !p.peek(")") {
			err = fmt.Errorf("missing )")
		}
		p.pos++
		return v, err
	case t.kind == 's':
		return t.text, nil
	case t.kind == 'i' && p.peek("("):
		p.pos++
		var args []any
		if p.peek(")") {
			p.pos++
		} else {
			for {
				arg, err := p.or(eval)
				if err != nil {
					return nil, err
				}
				args = append(args, arg)
				if p.peek(",") {
					p.pos++
					continue
				}
				if !p.peek(")") {
					return nil, fmt.Errorf("%s: missing )", t.text)
				}
				p.pos++
				break
			}
		}
		// format takes a format string and any number of arguments (-1).
		want := map[string]int{"fromjson": 1, "startswith": 2, "contains": 2, "always": 0, "cancelled": 0, "format": -1}
		name := strings.ToLower(t.text)
		n, ok := want[name]
		if !ok {
			return nil, fmt.Errorf("unsupported function %s", t.text)
		}
		if n < 0 && len(args) < 1 {
			return nil, fmt.Errorf("%s: want a format string", t.text)
		}
		if n >= 0 && len(args) != n {
			return nil, fmt.Errorf("%s: want %d arguments, got %d", t.text, n, len(args))
		}
		if !eval {
			return nil, nil
		}
		switch name {
		case "always":
			return true, nil
		case "cancelled":
			return ghTruthy(p.ctx["__cancelled"]), nil
		case "startswith":
			return strings.HasPrefix(strings.ToLower(ghString(args[0])), strings.ToLower(ghString(args[1]))), nil
		case "contains":
			if list, ok := args[0].([]any); ok {
				return slices.ContainsFunc(list, func(e any) bool { return ghEqual(e, args[1]) }), nil
			}
			return strings.Contains(strings.ToLower(ghString(args[0])), strings.ToLower(ghString(args[1]))), nil
		case "format":
			return ghFormat(ghString(args[0]), args[1:])
		}
		s, ok := args[0].(string)
		if !ok {
			return nil, fmt.Errorf("fromJSON of a non-string %v", args[0])
		}
		var v any
		if err := json.Unmarshal([]byte(s), &v); err != nil {
			return nil, fmt.Errorf("fromJSON(%q): %w", s, err)
		}
		return v, nil
	case t.kind == 'i':
		switch t.text {
		case "true":
			return true, nil
		case "false":
			return false, nil
		case "null":
			return nil, nil
		}
		if t.text[0] >= '0' && t.text[0] <= '9' {
			n, err := strconv.ParseFloat(t.text, 64)
			if err != nil {
				return nil, fmt.Errorf("bad number %q", t.text)
			}
			return n, nil
		}
		var v any = p.ctx
		for _, k := range strings.Split(t.text, ".") {
			m, ok := v.(map[string]any)
			if !ok {
				return nil, nil
			}
			v = m[k]
		}
		return v, nil
	}
	return nil, fmt.Errorf("unexpected %q", t.text)
}

// ghFormat is GitHub's format: {N} is argument N as a string, and {{ and }}
// are literal braces.
func ghFormat(f string, args []any) (string, error) {
	var b strings.Builder
	for i := 0; i < len(f); i++ {
		switch {
		case strings.HasPrefix(f[i:], "{{"), strings.HasPrefix(f[i:], "}}"):
			b.WriteByte(f[i])
			i++
		case f[i] == '{':
			end := strings.IndexByte(f[i:], '}')
			if end < 0 {
				return "", fmt.Errorf("format(%q): unclosed {", f)
			}
			n, err := strconv.Atoi(f[i+1 : i+end])
			if err != nil || n < 0 || n >= len(args) {
				return "", fmt.Errorf("format(%q): bad index %q", f, f[i+1:i+end])
			}
			b.WriteString(ghString(args[n]))
			i += end
		case f[i] == '}':
			return "", fmt.Errorf("format(%q): unmatched }", f)
		default:
			b.WriteByte(f[i])
		}
	}
	return b.String(), nil
}

// ghTruthy is GitHub's truthiness: null, false, 0 and ” are falsy.
// ghString casts a value to a string as GitHub's string functions do.
func ghString(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case string:
		return x
	case bool:
		return strconv.FormatBool(x)
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	}
	return fmt.Sprint(v)
}

func ghTruthy(v any) bool {
	switch x := v.(type) {
	case nil:
		return false
	case bool:
		return x
	case float64:
		return x != 0
	case string:
		return x != ""
	}
	return true
}

// ghEqual is GitHub's ==: strings compare ignoring case, a string is cast to
// a number when the other side is one (github.run_attempt is a string), and
// null equals only null.
func ghEqual(a, b any) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	if as, ok := a.(string); ok {
		if bn, ok := b.(float64); ok {
			return ghNumber(as) == bn
		}
		bs, ok := b.(string)
		return ok && strings.EqualFold(as, bs)
	}
	if bs, ok := b.(string); ok {
		an, ok := a.(float64)
		return ok && an == ghNumber(bs)
	}
	switch a.(type) {
	case bool, float64:
		return a == b
	}
	return false
}

// ghNumber casts a string to a number: "" is 0, and a string that is no
// number is NaN, which equals nothing.
func ghNumber(s string) float64 {
	if s = strings.TrimSpace(s); s == "" {
		return 0
	}
	n, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return math.NaN()
	}
	return n
}

// ghEval evaluates a workflow value: a `${{ }}` expression against ctx, or
// a plain string as itself.
func ghEval(value string, ctx map[string]any) (any, error) {
	s := strings.TrimSpace(value)
	if !strings.HasPrefix(s, "${{") {
		return value, nil
	}
	if !strings.HasSuffix(s, "}}") {
		return nil, fmt.Errorf("unterminated expression %q", value)
	}
	toks, err := ghTokenize(s[3 : len(s)-2])
	if err != nil {
		return nil, err
	}
	p := &ghParser{toks: toks, ctx: ctx}
	v, err := p.or(true)
	if err == nil && p.pos != len(toks) {
		err = fmt.Errorf("trailing tokens in %q", value)
	}
	return v, err
}

func TestGHEval(t *testing.T) {
	ctx := map[string]any{"a": map[string]any{"b": "X"}, "e": ""}
	for _, c := range []struct {
		expr, want string
		ctx        map[string]any
	}{
		{"${{ a.b == 'x' }}", "true", nil},
		{"${{ a.c == null }}", "true", nil},
		{"${{ a.c == '' }}", "false", nil},
		{"${{ e || 'd' }}", `"d"`, nil},
		{"${{ a.b && 'y' }}", `"y"`, nil},
		{"${{ !a.b }}", "false", nil},
		{"${{ a.c && fromJSON('bad') || 'z' }}", `"z"`, nil},
		{"${{ fromJSON('[1, \"it''s\"]') }}", `[1,"it's"]`, nil},
		{"${{ n == 1 }}", "true", map[string]any{"n": "1"}},
		{"${{ 1 == n }}", "true", map[string]any{"n": "1"}},
		{"${{ n == 1 }}", "false", map[string]any{"n": "2"}},
		{"${{ n == 1 }}", "false", map[string]any{"n": "11"}},
		{"${{ n == 1 }}", "false", map[string]any{"n": "x"}},
		{"${{ n == 1 }}", "false", nil},
		{"${{ e == 0 }}", "true", nil},
		{"${{ n != 1 }}", "true", map[string]any{"n": "2"}},
		{"plain", `"plain"`, nil},
		{"${{ startsWith('pull_request_target', 'pull_request') }}", "true", nil},
		{"${{ startsWith('Pull_Request', 'pull_') }}", "true", nil},
		{"${{ startsWith('push', 'pull_request') }}", "false", nil},
		{"${{ !startsWith(a.b, 'y') }}", "true", nil},
		{"${{ a.c && startsWith(a.c, 'x') || 'z' }}", `"z"`, nil},
		{"${{ contains(fromJSON('[\"x\",\"y\"]'), a.b) }}", "true", nil},
		{"${{ contains(fromJSON('[\"xy\"]'), a.b) }}", "false", nil},
		{"${{ contains(fromJSON('[\"x\"]'), a.c) }}", "false", nil},
		{"${{ contains(fromJSON('[\"x\"]'), e) }}", "false", nil},
		{"${{ contains('wxyz', a.b) }}", "true", nil},
		{"${{ always() }}", "true", nil},
		{"${{ !cancelled() }}", "true", nil},
		{"${{ e && always() || !cancelled() }}", "true", nil},
		{"${{ !cancelled() }}", "false", map[string]any{"__cancelled": true}},
		{"${{ format('[\"{0}\",\"{1}\"]', a.b, 'y') }}", `"[\"X\",\"y\"]"`, nil},
		{"${{ format('{{{0}}}', a.b) }}", `"{X}"`, nil},
		{"${{ fromJSON(format('[\"{0}\"]', a.b)) }}", `["X"]`, nil},
	} {
		cx := ctx
		if c.ctx != nil {
			cx = c.ctx
		}
		v, err := ghEval(c.expr, cx)
		if err != nil {
			t.Errorf("%s: %v", c.expr, err)
			continue
		}
		if got, _ := json.Marshal(v); string(got) != c.want {
			t.Errorf("%s = %s, want %s", c.expr, got, c.want)
		}
	}
	for _, c := range []struct{ expr, want string }{
		{"${{ endsWith('ab', 'b') }}", "unsupported function endsWith"},
		{"${{ contains('ab') }}", "contains"},
		{"${{ startsWith('a') }}", "startsWith"},
		{"${{ fromJSON('1', '2') }}", "fromJSON"},
		{"${{ always(1) }}", "always"},
		{"${{ format() }}", "format"},
		{"${{ format('{1}', 'a') }}", "bad index"},
	} {
		_, err := ghEval(c.expr, ctx)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: want an error containing %q, got %v", c.expr, c.want, err)
		}
	}
}

// ghContext is the expression context of one ci.yml run. repository is
// o/r; for a pull request (pull_request or pull_request_target), head is the head repository's full name, and
// "" a head repository that is gone (null). vars starts empty, and the run is
// on its first attempt.
func ghContext(server, event, ref, head string) map[string]any {
	gh := map[string]any{"server_url": server, "event_name": event, "ref": ref, "repository": "o/r", "run_attempt": "1"}
	if strings.HasPrefix(event, "pull_request") {
		var repo any
		if head != "" {
			repo = map[string]any{"full_name": head}
		}
		gh["event"] = map[string]any{"pull_request": map[string]any{"head": map[string]any{"repo": repo}}}
	}
	return map[string]any{"github": gh, "vars": map[string]any{}, "secrets": map[string]any{"AGENT_TOKEN": "tok"}}
}

const (
	githubCom   = "https://github.com"
	forge       = "https://forge.example"
	bigdiskJSON = `["self-hosted","linux","x64","bigdisk"]`
	mainRef     = "refs/heads/main"
	prRef       = "refs/pull/1/merge"
)

// TestCIPreflightRunsOn: preflight takes the unit CI_LIGHT_RUNNER names
// (ci-template v1.95.0) under CI_RUNNER_POOL=balanced, for the first attempt
// of a pull request of this repository. The variable unset, empty or unknown,
// another pool, another event, a later attempt or a fork gives it the hosted
// runner. ci-gate takes the unit on the first attempt of a merge_group run
// alone, under every pool (v1.97.0). gitleaks and queue-sweep never take it,
// and CI_PREFLIGHT_RUNS_ON and the main and queue runner labels change nothing.
func TestCIPreflightRunsOn(t *testing.T) {
	const (
		queueRef   = "refs/heads/gh-readonly-queue/main/pr-1-0"
		hostedJSON = `"ubuntu-latest"`
	)
	body := readCI(t)
	eval := func(runsOn string, ctx map[string]any) string {
		t.Helper()
		v, err := ghEval(runsOn, ctx)
		if err != nil {
			t.Fatal(err)
		}
		got, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		return string(got)
	}
	events := []struct {
		name, event, ref, head string
		light                  bool // preflight may take a light unit on attempt 1
	}{
		{"push to main", "push", mainRef, "", false},
		{"push to another branch", "push", "refs/heads/feature", "", false},
		{"push of a tag", "push", "refs/tags/v1.0.0", "", false},
		{"merge_group", "merge_group", queueRef, "", false},
		{"pull request of this repository", "pull_request", prRef, "o/r", true},
		{"fork pull request", "pull_request", prRef, "fork/r", false},
		{"deleted fork's pull request", "pull_request", prRef, "", false},
		{"pull_request_target of this repository", "pull_request_target", mainRef, "o/r", false},
		{"workflow_dispatch on main", "workflow_dispatch", mainRef, "", false},
		{"schedule on main", "schedule", mainRef, "", false},
	}
	values := []struct {
		value any // CI_LIGHT_RUNNER; nil is unset
		list  string
	}{
		{nil, ""},
		{"", ""},
		{"codex", ""},
		{`light","codex`, ""},
		{"light", `["self-hosted","linux","x64","light","pr-tier"]`},
		{"bigdisk", `["self-hosted","linux","x64","bigdisk","pr-tier"]`},
		{"bigdisk-docker", `["self-hosted","linux","x64","bigdisk-docker","pr-tier"]`},
	}
	comments := map[string]string{"preflight": "v1.95.0", "gitleaks": "v1.89.1", "ci-gate": "v1.48", "queue-sweep": "v1.89.1"}
	for _, job := range slices.Sorted(maps.Keys(exactRunners)) {
		runsOn := mapValue(ciJobNode(body, job), "runs-on")
		if runsOn == nil || runsOn.Kind != yaml.ScalarNode {
			t.Fatalf("ci.yml's %s job has no scalar runs-on", job)
		}
		if !strings.Contains(runsOn.LineComment, comments[job]) || comments[job] == "" {
			t.Errorf("%s's runs-on comment is %q; want it to name %q", job, runsOn.LineComment, comments[job])
		}
		if runsOn.Value != exactRunners[job] {
			t.Errorf("%s runs on %q, want %q (ci-template v1.95.0)", job, runsOn.Value, exactRunners[job])
		}
		for _, pool := range []any{"balanced", "hosted", "self-hosted", nil} {
			for _, e := range events {
				for _, l := range values {
					for _, attempt := range []string{"1", "2", "11"} {
						want := hostedJSON
						if job == "preflight" && e.light && attempt == "1" && pool == "balanced" && l.list != "" {
							want = l.list
						}
						if job == "ci-gate" && e.event == "merge_group" && attempt == "1" && l.list != "" {
							want = l.list
						}
						// CI_QUEUE_RUNNER_LABEL, unset, empty or any label,
						// never moves these jobs (v1.89.1, #4318).
						for _, queue := range []any{"merge-queue", nil, "", "other"} {
							ctx := ghContext(githubCom, e.event, e.ref, e.head)
							ctx["github"].(map[string]any)["run_attempt"] = attempt
							vars := map[string]any{
								"CI_PREFLIGHT_RUNS_ON": bigdiskJSON,
								"CI_MAIN_RUNNER_LABEL": "main-l", "CI_MAIN_RUNNER_LABEL_DOCKER": "main-ld",
							}
							if pool != nil {
								vars["CI_RUNNER_POOL"] = pool
							}
							if l.value != nil {
								vars["CI_LIGHT_RUNNER"] = l.value
							}
							if queue != nil {
								vars["CI_QUEUE_RUNNER_LABEL"] = queue
							}
							ctx["vars"] = vars
							if got := eval(runsOn.Value, ctx); got != want {
								t.Errorf("%s, %s, attempt %s, pool %v, CI_LIGHT_RUNNER %v, CI_QUEUE_RUNNER_LABEL %v: runs on %s, want %s", job, e.name, attempt, pool, l.value, queue, got, want)
							}
						}
					}
				}
			}
		}
		// Off github.com the variable is not read: each job's own fallback.
		want := hostedJSON
		if job == "ci-gate" {
			want = `"ci-gate"`
		}
		for _, e := range []struct{ event, ref, head string }{
			{"pull_request", prRef, "o/r"},
			{"merge_group", queueRef, ""},
		} {
			ctx := ghContext(forge, e.event, e.ref, e.head)
			ctx["vars"] = map[string]any{"CI_RUNNER_POOL": "balanced", "CI_LIGHT_RUNNER": "light"}
			if got := eval(runsOn.Value, ctx); got != want {
				t.Errorf("%s off github.com, %s: runs on %s, want %s", job, e.event, got, want)
			}
		}
	}
	// On a pull request CI Gate takes the preflight output, whatever
	// CI_LIGHT_RUNNER holds.
	gate := mapValue(ciJobNode(body, "ci-gate"), "runs-on").Value
	for _, light := range []string{"", "light"} {
		ctx := ghContext(githubCom, "pull_request", prRef, "o/r")
		ctx["vars"] = map[string]any{"CI_RUNNER_POOL": "balanced", "CI_LIGHT_RUNNER": light}
		ctx["needs"] = map[string]any{"preflight": map[string]any{"outputs": map[string]any{"runner": bigdiskJSON}}}
		if got := eval(gate, ctx); got != bigdiskJSON {
			t.Errorf("ci-gate, a self-hosted preflight output, CI_LIGHT_RUNNER %q: runs on %s, want %s", light, got, bigdiskJSON)
		}
	}
}

// TestCodeReviewJobsRunHosted keeps code-review.yml's scope and gate jobs on
// ubuntu-latest. The workflow's triggers are pull_request_target and
// merge_group (code-review v5.14), neither of which the Dells' job hook
// accepts (#2427), so no bigdisk route can run there.
func TestCodeReviewJobsRunHosted(t *testing.T) {
	b, err := os.ReadFile(codeReviewWorkflowPath)
	if err != nil {
		t.Fatalf("read code-review.yml: %v", err)
	}
	var doc yaml.Node
	if err := yaml.Unmarshal(b, &doc); err != nil || len(doc.Content) == 0 {
		t.Fatalf("parse code-review.yml: %v", err)
	}
	on := mapValue(doc.Content[0], "on")
	if on == nil || on.Kind != yaml.MappingNode || len(on.Content) != 4 ||
		mapValue(on, "pull_request_target") == nil || mapValue(on, "merge_group") == nil {
		t.Fatal("code-review.yml's on: must have exactly pull_request_target and merge_group as its triggers; " +
			"a new trigger means the scope and gate routing must be reviewed against the events the Dells' job hook accepts")
	}
	type route struct{ event, ref, head string }
	routes := []route{
		{"pull_request_target", mainRef, "o/r"},
		{"pull_request_target", mainRef, "fork/r"},
		{"pull_request_target", mainRef, ""},
		{"merge_group", "refs/heads/gh-readonly-queue/main/pr-1-0", ""},
	}
	for _, job := range []string{"scope", "gate"} {
		runsOn := mapValue(mapValue(mapValue(doc.Content[0], "jobs"), job), "runs-on")
		if runsOn == nil || runsOn.Kind != yaml.ScalarNode {
			t.Fatalf("code-review.yml's %s job has no scalar runs-on", job)
		}
		for _, r := range routes {
			v, err := ghEval(runsOn.Value, ghContext(githubCom, r.event, r.ref, r.head))
			if err != nil {
				t.Fatalf("%s, %s, head %q: %v", job, r.event, r.head, err)
			}
			if got, _ := json.Marshal(v); string(got) != `"ubuntu-latest"` {
				t.Errorf("code-review.yml's %s runs on %s for a %s with head %q, want \"ubuntu-latest\"", job, got, r.event, r.head)
			}
		}
	}
}

func TestCIPreflightAgentToken(t *testing.T) {
	const guard = "Is a main push run of this workflow in flight?"
	steps := mapValue(ciJobNode(readCI(t), "preflight"), "steps")
	if steps == nil {
		t.Fatal("ci.yml's preflight job has no steps")
	}
	var bot *yaml.Node
	for _, s := range steps.Content {
		if n := mapValue(s, "name"); n != nil && n.Value == guard {
			bot = mapValue(mapValue(s, "env"), "BOT")
		}
	}
	if bot == nil {
		t.Fatalf("ci.yml's preflight step %q has no BOT env", guard)
	}
	for _, c := range []struct{ name, server, event, ref, want string }{
		{"github.com push to main", githubCom, "push", mainRef, `""`},
		{"github.com dispatch", githubCom, "workflow_dispatch", mainRef, `""`},
		{"off github.com push to main", forge, "push", mainRef, `"tok"`},
		{"off github.com pull request", forge, "pull_request", prRef, `""`},
	} {
		t.Run(c.name, func(t *testing.T) {
			v, err := ghEval(bot.Value, ghContext(c.server, c.event, c.ref, "o/r"))
			if err != nil {
				t.Fatal(err)
			}
			if got, _ := json.Marshal(v); string(got) != c.want {
				t.Errorf("BOT is %s, want %s", got, c.want)
			}
		})
	}
}

// inImageMemoryExpr8g and inImageMemoryExpr16g are IN_IMAGE_MEMORY on the jobs
// that run a stage in the toolchain image: a cap everywhere but a GitHub-hosted
// runner, keyed on the preflight runner_docker output (the runner context is
// not available in jobs.<id>.env). Lint and image take 16g, since
// golangci-lint is killed at 8g on a self-hosted runner (#2657), and so do
// lint-secure-analyzer and lint-vet, split out of lint (#3000); lint-gates
// and integration keep 8g. Since #2427 the unit shards and the unit-pass legs
// take 16g and coverage 8g; v1.80's unit-passes aggregator runs hosted with no
// cap.
const (
	inImageMemoryExpr8g  = `${{ (github.server_url != 'https://github.com' || needs.preflight.outputs.runner_docker != '"ubuntu-latest"') && '8g' || 'none' }}`
	inImageMemoryExpr16g = `${{ (github.server_url != 'https://github.com' || needs.preflight.outputs.runner_docker != '"ubuntu-latest"') && '16g' || 'none' }}`
)

// inImageMemoryJobs maps each job to its wanted IN_IMAGE_MEMORY expression:
// 16g on lint, lint-secure-analyzer, lint-vet, image, unit and unit-pass, 8g
// on lint-gates, integration-shards, integration and coverage.
var inImageMemoryJobs = map[string]string{
	"lint":                 inImageMemoryExpr16g,
	"lint-secure-analyzer": inImageMemoryExpr16g,
	"lint-vet":             inImageMemoryExpr16g,
	"image":                inImageMemoryExpr16g,
	"unit":                 inImageMemoryExpr16g,
	"unit-pass":            inImageMemoryExpr16g,
	"lint-gates":           inImageMemoryExpr8g,
	"integration-shards":   inImageMemoryExpr8g,
	"integration":          inImageMemoryExpr8g,
	"coverage":             inImageMemoryExpr8g,
}

// inImageMemoryCap is the cap a wanted expression sets on a self-hosted runner.
func inImageMemoryCap(expr string) string {
	if expr == inImageMemoryExpr16g {
		return "16g"
	}
	return "8g"
}

// ciJobNode is ci.yml's job <name>, or nil.
func ciJobNode(body []byte, name string) *yaml.Node {
	var doc yaml.Node
	if yaml.Unmarshal(body, &doc) != nil || len(doc.Content) == 0 {
		return nil
	}
	return mapValue(mapValue(doc.Content[0], "jobs"), name)
}

func inImageMemoryProblems(body []byte) []string {
	var problems []string
	for _, name := range slices.Sorted(maps.Keys(inImageMemoryJobs)) {
		want := inImageMemoryJobs[name]
		j := ciJobNode(body, name)
		if j == nil {
			problems = append(problems, "ci.yml has no job "+name)
			continue
		}
		switch v := mapValue(mapValue(j, "env"), "IN_IMAGE_MEMORY"); {
		case v == nil:
			problems = append(problems, "job "+name+" sets no env.IN_IMAGE_MEMORY")
		case v.Value != want:
			problems = append(problems, "job "+name+" sets IN_IMAGE_MEMORY to "+strconv.Quote(v.Value)+"; want "+strconv.Quote(want)+" ("+inImageMemoryCap(want)+" on every runner that is not GitHub-hosted)")
		}
	}
	return problems
}

// TestCIInImageMemory: an overflow stage on a Dell keeps its cap, 16g on lint,
// image, unit and unit-pass, 8g on lint-gates, integration and coverage.
func TestCIInImageMemory(t *testing.T) {
	for _, p := range inImageMemoryProblems(readCI(t)) {
		t.Error(p)
	}
}

// replaceInImageMemory is ci.yml body with job's IN_IMAGE_MEMORY value set to
// expr.
func replaceInImageMemory(t *testing.T, body, job, expr string) string {
	t.Helper()
	start := strings.Index(body, "\n  "+job+":\n")
	if start < 0 {
		t.Fatalf("ci.yml has no job %s", job)
	}
	i := strings.Index(body[start:], "      IN_IMAGE_MEMORY: ")
	if i < 0 {
		t.Fatalf("job %s has no IN_IMAGE_MEMORY line", job)
	}
	i += start
	end := strings.Index(body[i:], "\n") + i
	mutated := body[:i] + "      IN_IMAGE_MEMORY: " + expr + body[end:]
	if mutated == body {
		t.Fatal("the mutation changed nothing")
	}
	return mutated
}

// TestCIInImageMemory_Mutations: the server-only expression, which leaves an
// overflow stage on a Dell uncapped, is reported on every job, and the 8g
// expression is reported on a 16g job.
func TestCIInImageMemory_Mutations(t *testing.T) {
	body := string(readCI(t))
	const old = `${{ github.server_url != 'https://github.com' && '8g' || 'none' }}`
	for _, job := range slices.Sorted(maps.Keys(inImageMemoryJobs)) {
		t.Run(job, func(t *testing.T) {
			p := inImageMemoryProblems([]byte(replaceInImageMemory(t, body, job, old)))
			if len(p) != 1 || !strings.Contains(p[0], "job "+job+" sets IN_IMAGE_MEMORY") {
				t.Fatalf("want one problem for job %s, got %v", job, p)
			}
		})
		if inImageMemoryJobs[job] != inImageMemoryExpr16g {
			continue
		}
		t.Run(job+"-at-8g", func(t *testing.T) {
			p := inImageMemoryProblems([]byte(replaceInImageMemory(t, body, job, inImageMemoryExpr8g)))
			if len(p) != 1 || !strings.Contains(p[0], "job "+job+" sets IN_IMAGE_MEMORY") || !strings.Contains(p[0], "(16g on") {
				t.Fatalf("want one 16g problem for job %s, got %v", job, p)
			}
		})
	}
}

// selectorStepName is the preflight step that picks the hosted or the
// self-hosted pool (ci-template v1.54, ruling 1137).
const selectorStepName = "Balanced runner pool (ruling 1137)"

// selectorStep is the selector step's env and run body.
func selectorStep(t *testing.T) (map[string]string, string) {
	t.Helper()
	steps := mapValue(ciJobNode(readCI(t), "preflight"), "steps")
	if steps == nil {
		t.Fatal("ci.yml's preflight job has no steps")
	}
	for _, s := range steps.Content {
		if n := mapValue(s, "name"); n == nil || n.Value != selectorStepName {
			continue
		}
		env := map[string]string{}
		if e := mapValue(s, "env"); e != nil {
			for i := 0; i+1 < len(e.Content); i += 2 {
				env[e.Content[i].Value] = e.Content[i+1].Value
			}
		}
		run := mapValue(s, "run")
		if run == nil || run.Value == "" {
			t.Fatalf("step %q has no run body", selectorStepName)
		}
		return env, run.Value
	}
	t.Fatalf("ci.yml's preflight job has no step %q", selectorStepName)
	return nil, ""
}

// fakeCurl answers each URL from $FAKE_CURL_DIR: <key>.body goes to the -o
// file and <key>.code is printed for -w, where <key> is the URL with every
// character that is not a letter or digit made `_`. An unknown URL is a 404.
// Every URL is appended to $FAKE_CURL_CALLS. -H and its value are ignored.
const fakeCurl = `#!/usr/bin/env bash
out= url=
while [ $# -gt 0 ]; do
  case "$1" in
    -o) out=$2; shift 2 ;;
    -w|-H|--max-time) shift 2 ;;
    *) url=$1; shift ;;
  esac
done
printf '%s\n' "$url" >> "$FAKE_CURL_CALLS"
f="$FAKE_CURL_DIR/${url//[^A-Za-z0-9]/_}"
if [ -f "$f.code" ]; then
  cp "$f.body" "$out"
  printf '%s' "$(< "$f.code")"
else
  : > "$out"
  printf 404
fi
`

func fixtureKey(url string) string {
	return strings.Map(func(r rune) rune {
		if r < 128 && (r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9') {
			return r
		}
		return '_'
	}, url)
}

type apiReply struct {
	code int
	body string
}

// apiFixture is the Actions API the selector sees: URL → reply.
type apiFixture map[string]apiReply

const selectAPI = "https://api.github.com/repos/o/r/actions"

func runsURL(status string, page int) string {
	return selectAPI + "/runs?status=" + status + "&per_page=100&page=" + strconv.Itoa(page)
}

func jobsURL(run, page int) string {
	return selectAPI + "/runs/" + strconv.Itoa(run) + "/jobs?filter=latest&per_page=100&page=" + strconv.Itoa(page)
}

// list sets url's reply to a 200 page of <key> items of a listing of total.
func (f apiFixture) list(t *testing.T, url, key string, total int, items []any) {
	t.Helper()
	if items == nil {
		items = []any{}
	}
	b, err := json.Marshal(map[string]any{"total_count": total, key: items})
	if err != nil {
		t.Fatal(err)
	}
	f[url] = apiReply{200, string(b)}
}

// selJob is one job of the listing, created age ago.
func selJob(run int, status string, age time.Duration, labels ...string) map[string]any {
	return map[string]any{
		"run_id":     run,
		"status":     status,
		"labels":     labels,
		"created_at": time.Now().UTC().Add(-age).Format(time.RFC3339),
	}
}

func repeatJob(n int, j map[string]any) []map[string]any {
	out := make([]map[string]any, n)
	for i := range out {
		out[i] = j
	}
	return out
}

// loadFixture: no queued run, and one in-progress run per run_id of jobs.
func loadFixture(t *testing.T, jobs ...map[string]any) apiFixture {
	t.Helper()
	f := apiFixture{}
	f.list(t, runsURL("queued", 1), "workflow_runs", 0, nil)
	byRun := map[int][]any{}
	for _, j := range jobs {
		byRun[j["run_id"].(int)] = append(byRun[j["run_id"].(int)], j)
	}
	if len(byRun) == 0 {
		byRun[1] = nil
	}
	var runs []any
	for _, id := range slices.Sorted(maps.Keys(byRun)) {
		runs = append(runs, map[string]any{"id": id})
		f.list(t, jobsURL(id, 1), "jobs", len(byRun[id]), byRun[id])
	}
	f.list(t, runsURL("in_progress", 1), "workflow_runs", len(runs), runs)
	return f
}

type selectRun struct {
	output, stdout string
	calls          []string
	exit           int // the script's exit status (v1.86.1: 1 when preflight fails on a variable)
}

// runSelector runs the selector step's script with env against the fixture.
func runSelector(t *testing.T, env map[string]string, fix apiFixture) selectRun {
	t.Helper()
	for _, tool := range []string{"bash", "jq"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Fatalf("the selector script needs %s: %v", tool, err)
		}
	}
	stepEnv, run := selectorStep(t)
	dir := t.TempDir()
	binDir, fixDir := filepath.Join(dir, "bin"), filepath.Join(dir, "api")
	for _, d := range []string{binDir, fixDir, filepath.Join(dir, "tmp")} {
		if err := os.Mkdir(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	write := func(path, body string, mode os.FileMode) {
		if err := os.WriteFile(path, []byte(body), mode); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(binDir, "curl"), fakeCurl, 0o755)
	for url, r := range fix {
		k := filepath.Join(fixDir, fixtureKey(url))
		write(k+".body", r.body, 0o644)
		write(k+".code", strconv.Itoa(r.code), 0o644)
	}
	script, output, calls := filepath.Join(dir, "select.sh"), filepath.Join(dir, "output"), filepath.Join(dir, "calls")
	write(script, run, 0o644)
	write(output, "", 0o644)
	cmdEnv := []string{
		"PATH=" + binDir + string(os.PathListSeparator) + os.Getenv("PATH"),
		"GITHUB_OUTPUT=" + output,
		"RUNNER_TEMP=" + filepath.Join(dir, "tmp"),
		"FAKE_CURL_DIR=" + fixDir,
		"FAKE_CURL_CALLS=" + calls,
	}
	for _, k := range slices.Sorted(maps.Keys(stepEnv)) {
		v, ok := env[k]
		if !ok {
			t.Fatalf("step %q reads env %s, which the test does not set", selectorStepName, k)
		}
		cmdEnv = append(cmdEnv, k+"="+v)
	}
	cmd := exec.Command("bash", script)
	cmd.Dir = dir
	cmd.Env = cmdEnv
	out, err := cmd.CombinedOutput()
	exit := 0
	if err != nil {
		var ee *exec.ExitError
		if !errors.As(err, &ee) {
			t.Fatalf("the selector script did not run: %v\n%s", err, out)
		}
		exit = ee.ExitCode()
	}
	o, err := os.ReadFile(output)
	if err != nil {
		t.Fatal(err)
	}
	r := selectRun{output: string(o), stdout: string(out), exit: exit}
	if c, err := os.ReadFile(calls); err == nil {
		r.calls = strings.Fields(string(c))
	}
	return r
}

// TestRunnerSelect runs the selector step's script against a fake Actions API
// (ci-template v1.86.1, owner order 12-11, ruling 1959: CI_RUNNER_POOL is
// hosted, self-hosted or balanced; v1.90.0: balanced follows the measured
// queues). The base limits are HS=12 hosted, C1=4 bigdisk and C2=4
// bigdisk-docker.
func TestRunnerSelect(t *testing.T) {
	const (
		hs     = 12
		units  = 4
		runID  = 1000
		hosted = "ubuntu-latest"
	)
	hostedOut := "runner=\"ubuntu-latest\"\nrunner_docker=\"ubuntu-latest\"\n"
	overflowOut := "runner=[\"self-hosted\",\"linux\",\"x64\",\"bigdisk\"]\nrunner_docker=[\"self-hosted\",\"linux\",\"x64\",\"bigdisk-docker\"]\n"
	bigdisk := []string{"self-hosted", "linux", "x64", "bigdisk"}
	bigdiskDocker := []string{"self-hosted", "linux", "x64", "bigdisk-docker"}
	// h, s1, s2: n jobs with status st on hosted (run 1), bigdisk (run 2)
	// and bigdisk-docker (run 3).
	h := func(n int, st string) []map[string]any { return repeatJob(n, selJob(1, st, time.Minute, hosted)) }
	s1 := func(n int, st string) []map[string]any { return repeatJob(n, selJob(2, st, time.Minute, bigdisk...)) }
	s2 := func(n int, st string) []map[string]any {
		return repeatJob(n, selJob(3, st, time.Minute, bigdiskDocker...))
	}
	load := func(parts ...[]map[string]any) apiFixture { return loadFixture(t, slices.Concat(parts...)...) }
	baseEnv := map[string]string{
		"SERVER": "https://github.com", "API": selectAPI, "RUN_ID": strconv.Itoa(runID), "JOB_TOKEN": "job-token",
		"HS": strconv.Itoa(hs), "C1": strconv.Itoa(units), "C2": strconv.Itoa(units),
		"EVENT": "push", "REF": "refs/heads/main", "REPO": "o/r", "HEAD_REPO": "",
		// A repository that is not public goes hosted only below its share;
		// the cases of the shorter wait set PRIVATE=false.
		"PRIVATE": "true",
		// v1.63: with neither main-only label set, a push to main keeps the
		// v1.62 choice. v1.88.0: CI_PR_RUNNER_LABEL (PL) is unset too;
		// runner-select-tests.py part R holds the cases that set it.
		"ML": "", "MLD": "", "PL": "",
		// v1.64: only CI_RUNNER_POOL=balanced selects; the cases below run
		// under it unless they say otherwise.
		"POOL": "balanced",
	}
	// v1.86.1: the notices of CI_RUNNER_POOL hosted and self-hosted, and the
	// error of any other value.
	const (
		poolHosted  = "CI_RUNNER_POOL=hosted; every job of this run takes the GitHub-hosted default"
		poolSelf    = "CI_RUNNER_POOL=self-hosted; this run's jobs run on the self-hosted pools"
		poolInvalid = "is not hosted, self-hosted or balanced"
	)
	// v1.90.0: the four reasons of the measured choice.
	const (
		ownFree    = "own runners free (v1.90.0): no self-hosted job of this repository waits"
		hostedFree = "hosted free (v1.90.0): "
		shareUsed  = "hosted share used (v1.90.0): "
		bothWait   = "both pools wait (v1.90.0), the shorter wait: "
	)
	// #2427: the notice of an event the Dells' runner image refuses.
	const refused = "which the Dells' runner image refuses"
	// v1.94.0 (#4790): the notice of a merge queue run, hosted under every
	// value of CI_RUNNER_POOL.
	const queueHosted = "a merge_group run; every job of this run takes the GitHub-hosted default"
	const (
		toDells  = "this run's jobs run on the Dells"
		toHosted = "this run's jobs take the GitHub-hosted default"
	)

	// 150 in-progress runs over two pages; only run 150, on page 2, has jobs:
	// HS hosted ones, the whole hosted share.
	paged := apiFixture{}
	paged.list(t, runsURL("queued", 1), "workflow_runs", 0, nil)
	var page1, page2 []any
	for id := 1; id <= 150; id++ {
		var jobs []any
		if id == 150 {
			for range hs {
				jobs = append(jobs, selJob(150, "in_progress", time.Minute, hosted))
			}
		}
		paged.list(t, jobsURL(id, 1), "jobs", len(jobs), jobs)
		if id <= 100 {
			page1 = append(page1, map[string]any{"id": id})
		} else {
			page2 = append(page2, map[string]any{"id": id})
		}
	}
	paged.list(t, runsURL("in_progress", 1), "workflow_runs", 150, page1)
	paged.list(t, runsURL("in_progress", 2), "workflow_runs", 150, page2)

	short := apiFixture{}
	short.list(t, runsURL("queued", 1), "workflow_runs", 0, nil)
	short.list(t, runsURL("in_progress", 1), "workflow_runs", 150, page1)
	short.list(t, runsURL("in_progress", 2), "workflow_runs", 150, nil)
	for id := 1; id <= 100; id++ {
		short.list(t, jobsURL(id, 1), "jobs", 0, nil)
	}

	// v1.50 and v1.59: a short listing is a lower bound. Each fixture below
	// lists fewer entries than its total_count.
	shortRuns := func(base apiFixture, id int) apiFixture {
		f := maps.Clone(base)
		f.list(t, runsURL("in_progress", 1), "workflow_runs", 2, []any{map[string]any{"id": id}})
		f.list(t, runsURL("in_progress", 2), "workflow_runs", 2, nil)
		return f
	}
	shortRunsHostedFull := shortRuns(load(h(hs, "in_progress")), 1)
	shortRunsBelow := shortRuns(load(h(3, "in_progress")), 1)
	shortJobsHostedFull := load(h(hs, "in_progress"))
	var hsJobs []any
	for _, j := range h(hs, "in_progress") {
		hsJobs = append(hsJobs, j)
	}
	shortJobsHostedFull.list(t, jobsURL(1, 1), "jobs", hs+5, hsJobs)
	shortJobsHostedFull.list(t, jobsURL(1, 2), "jobs", hs+5, nil)

	hostedFull := load(h(hs, "in_progress"))
	notOK := load(h(hs, "in_progress"))
	notOK[runsURL("queued", 1)] = apiReply{502, ""}
	noTotal := load(h(hs, "in_progress"))
	noTotal[runsURL("queued", 1)] = apiReply{200, `{"workflow_runs":[]}`}

	for _, c := range []struct {
		name     string
		env      map[string]string
		fix      apiFixture
		overflow bool   // the Dells' labels; false for the hosted default
		warning  string // a ::warning:: line contains it; "" for no warning
		warning2 string // a ::warning:: line contains it too
		notice   string // a ::notice:: line contains it
		notice2  string // a ::notice:: line contains it too
		call     string // a called URL contains it
		notCall  string // no called URL contains it
		noCall   bool
		fail     string // v1.86.1: the script exits 1, writes no output, and an ::error:: line contains it
	}{
		// v1.90.0: no job of this repository waits for the own runners.
		{name: "an idle repository: own runners", fix: load(), overflow: true, notice: ownFree, notice2: "(hosted: 0 of 12, 0 queued); " + toDells},
		{name: "hosted below its share: own runners", fix: load(h(3, "in_progress")), overflow: true, notice: ownFree, notice2: "(hosted: 3 of 12, 0 queued)"},
		{name: "both kinds in use, none queued: own runners", fix: load(h(6, "in_progress"), s1(1, "in_progress"), s2(1, "in_progress")), overflow: true, notice: ownFree},
		{name: "bigdisk and bigdisk-docker over their caps, none queued: own runners, the caps do not decide", fix: load(h(1, "in_progress"), s1(units+1, "in_progress"), s2(units+1, "in_progress")), overflow: true, notice: ownFree, notice2: "(hosted: 1 of 12, 0 queued); " + toDells},
		{name: "the hosted share used, none queued: own runners", fix: hostedFull, overflow: true, notice: ownFree, notice2: "(hosted: 12 of 12, 0 queued)"},
		{name: "hosted jobs alone queued: own runners", fix: load(h(3, "queued")), overflow: true, notice: ownFree, notice2: "(hosted: 3 of 12, 3 queued)"},
		{name: "completed jobs are not counted", fix: load(h(hs, "completed"), s1(units, "completed")), overflow: true, notice: ownFree, notice2: "(hosted: 0 of 12, 0 queued)"},
		{name: "a queued self-hosted job off the two pools is not counted", fix: load(repeatJob(units, selJob(4, "queued", time.Minute, "self-hosted", "ci-gate"))), overflow: true, notice: ownFree},
		{name: "this run's own queued jobs are not counted", fix: load(repeatJob(units, selJob(runID, "queued", time.Hour, bigdisk...))), overflow: true, notice: ownFree, notCall: "/runs/1000/jobs"},
		// One job waits there and no hosted job is queued: hosted, which a
		// repository that is not public takes only below its share.
		{name: "a bigdisk job queued, no hosted one: hosted", fix: load(h(3, "in_progress"), s1(1, "queued")), notice: hostedFree + "1 self-hosted queued", notice2: toHosted},
		{name: "a bigdisk-docker job queued, no hosted one: hosted", fix: load(h(11, "in_progress"), s2(1, "queued")), notice: hostedFree + "1 self-hosted queued", notice2: toHosted},
		{name: "a private repository, own queued, hosted at its share: own runners", fix: load(h(hs, "in_progress"), s2(1, "queued")), overflow: true, notice: shareUsed, notice2: "hosted 12 of 12"},
		{name: "a private repository, hosted shorter but at its share: own runners", fix: load(h(hs-1, "in_progress"), h(1, "queued"), repeatJob(1, selJob(3, "queued", 5*time.Minute, bigdiskDocker...))), overflow: true, notice: shareUsed},
		{name: "a public repository, own queued, hosted over its share: hosted, the share does not decide", env: map[string]string{"PRIVATE": "false"}, fix: load(h(hs+5, "in_progress"), s2(1, "queued")), notice: hostedFree, notice2: toHosted},
		// Both wait: the pool whose oldest job waited less.
		{name: "both wait, hosted shorter: hosted", env: map[string]string{"PRIVATE": "false"}, fix: load(h(1, "queued"), repeatJob(1, selJob(3, "queued", 5*time.Minute, bigdiskDocker...))), notice: bothWait, notice2: toHosted},
		{name: "both wait, own runners shorter: own runners", env: map[string]string{"PRIVATE": "false"}, fix: load(repeatJob(1, selJob(1, "queued", 5*time.Minute, hosted)), s1(1, "queued")), overflow: true, notice: bothWait, notice2: toDells},
		{name: "both wait, the longer of the two own waits counts: hosted", env: map[string]string{"PRIVATE": "false"}, fix: load(repeatJob(1, selJob(1, "queued", 3*time.Minute, hosted)), s2(1, "queued"), repeatJob(1, selJob(2, "queued", 6*time.Minute, bigdisk...))), notice: bothWait, notice2: toHosted},
		{name: "both wait, the oldest job decides and not the number queued: own runners", env: map[string]string{"PRIVATE": "false"}, fix: load(repeatJob(1, selJob(1, "queued", 5*time.Minute, hosted)), s1(9, "queued")), overflow: true, notice: bothWait, notice2: "(9 queued)"},
		// The limits.
		{name: "CI_HOSTED_SHARE unset fails preflight (v1.86.1; it read as 12)", env: map[string]string{"HS": ""}, fix: hostedFull, fail: "needs CI_HOSTED_SHARE, a whole number above 0; it is ''", noCall: true},
		{name: "CI_HOSTED_SHARE with a leading zero is decimal", env: map[string]string{"HS": "08"}, fix: load(h(8, "in_progress"), s1(1, "queued")), overflow: true, notice: shareUsed, notice2: "hosted 8 of 8"},
		{name: "CI_HOSTED_SHARE over 6 digits fails preflight", env: map[string]string{"HS": "1234567"}, fix: hostedFull, fail: "needs CI_HOSTED_SHARE, a whole number above 0; it is '1234567'", noCall: true},
		{name: "CI_SELF_HOSTED_BIGDISK unset fails preflight", env: map[string]string{"C1": ""}, fix: hostedFull, fail: "needs CI_SELF_HOSTED_BIGDISK, a whole number above 0; it is ''", noCall: true},
		{name: "CI_SELF_HOSTED_BIGDISK not a number fails preflight", env: map[string]string{"C1": "four"}, fix: hostedFull, fail: "needs CI_SELF_HOSTED_BIGDISK, a whole number above 0; it is 'four'", noCall: true},
		{name: "CI_SELF_HOSTED_BIGDISK_DOCKER 0 fails preflight", env: map[string]string{"C2": "0"}, fix: hostedFull, fail: "needs CI_SELF_HOSTED_BIGDISK_DOCKER, a whole number above 0; it is '0'", noCall: true},
		// The listing.
		{name: "a run list over two pages", fix: paged, overflow: true, call: "page=2", notice: "(hosted: 12 of 12, 0 queued)"},
		// v1.59: a listing short of its total_count is a lower bound, named in a
		// ::notice, and the choice still uses it; only a failed call goes hosted.
		{name: "a run list short of its total_count is a lower bound", fix: short, overflow: true, notice: "runs?status=in_progress: 100 of 150 entries); the counts are a lower bound", notice2: ownFree},
		{name: "a short run list at the hosted share: own runners", fix: shortRunsHostedFull, overflow: true, notice: "runs?status=in_progress: 1 of 2 entries", notice2: "(hosted: 12 of 12, 0 queued); " + toDells},
		{name: "a short job list at the hosted share: own runners", fix: shortJobsHostedFull, overflow: true, notice: "runs/1/jobs?filter=latest: 12 of 17 entries", notice2: "(hosted: 12 of 12, 0 queued); " + toDells},
		{name: "a short run list below every limit still chooses", fix: shortRunsBelow, overflow: true, notice: "1 of 2 entries", notice2: "(hosted: 3 of 12, 0 queued); " + toDells},
		{name: "a reply that is not 200", fix: notOK, warning: "/runs?status=queued: 502"},
		{name: "a 200 with no total_count", fix: noTotal, warning: "200 with no total_count"},
		// No selection.
		{name: "not github.com", env: map[string]string{"SERVER": "https://gitea.example"}, fix: hostedFull, noCall: true},
		{name: "a fork pull request with the hosted pool full", env: map[string]string{"EVENT": "pull_request", "HEAD_REPO": "someone/r"}, fix: hostedFull, notice: "head repository is not this repository (a fork)", noCall: true},
		{name: "a deleted fork's pull request with the hosted pool full", env: map[string]string{"EVENT": "pull_request", "HEAD_REPO": ""}, fix: hostedFull, notice: "head repository is not this repository (a fork)", noCall: true},
		{name: "a same-repository pull request with the hosted pool full", env: map[string]string{"EVENT": "pull_request", "HEAD_REPO": "o/r"}, fix: hostedFull, overflow: true},
		{name: "a fork's pull_request_target with the hosted pool full", env: map[string]string{"EVENT": "pull_request_target", "HEAD_REPO": "someone/r"}, fix: hostedFull, notice: "head repository is not this repository (a fork)", noCall: true},
		{name: "a deleted fork's pull_request_target with the hosted pool full", env: map[string]string{"EVENT": "pull_request_target", "HEAD_REPO": ""}, fix: hostedFull, notice: "head repository is not this repository (a fork)", noCall: true},
		// #2427: only a push to main and a same-repository pull_request
		// reach the Dells; every
		// other event goes hosted, with a notice and no call.
		{name: "a same-repository pull_request_target with the hosted pool full", env: map[string]string{"EVENT": "pull_request_target", "HEAD_REPO": "o/r"}, fix: hostedFull, notice: "a pull_request_target event, " + refused, noCall: true},
		{name: "a workflow_dispatch with the hosted pool full", env: map[string]string{"EVENT": "workflow_dispatch"}, fix: hostedFull, notice: "a workflow_dispatch event, " + refused, noCall: true},
		{name: "a schedule run with the hosted pool full", env: map[string]string{"EVENT": "schedule"}, fix: hostedFull, notice: "a schedule event, " + refused, noCall: true},
		{name: "a push to another branch with the hosted pool full", env: map[string]string{"REF": "refs/heads/feature"}, fix: hostedFull, notice: "a push to refs/heads/feature, not to refs/heads/main, " + refused, noCall: true},
		{name: "a push of a tag with the hosted pool full", env: map[string]string{"REF": "refs/tags/v1.0.0"}, fix: hostedFull, notice: "a push to refs/tags/v1.0.0, not to refs/heads/main", noCall: true},
		{name: "a push to main with the hosted pool full", fix: hostedFull, overflow: true, notice: toDells},
		{name: "a merge_group without CI_QUEUE_RUNNER_LABEL, the hosted pool full: hosted", env: map[string]string{"EVENT": "merge_group", "REF": "refs/heads/gh-readonly-queue/main/pr-7-abc"}, fix: hostedFull, notice: queueHosted, noCall: true},
		// v1.86.1 (owner order 12-11, ruling 1959): CI_RUNNER_POOL is hosted,
		// self-hosted or balanced; any other value, unset or empty included,
		// fails preflight with an ::error:: and no call (v1.64 made it hosted).
		{name: "CI_RUNNER_POOL unset, a push to main: preflight fails", env: map[string]string{"POOL": ""}, fix: hostedFull, fail: "CI_RUNNER_POOL='' " + poolInvalid, noCall: true},
		{name: "CI_RUNNER_POOL unset, a same-repository pull request: preflight fails", env: map[string]string{"POOL": "", "EVENT": "pull_request", "HEAD_REPO": "o/r"}, fix: hostedFull, fail: poolInvalid, noCall: true},
		{name: "CI_RUNNER_POOL Balanced: preflight fails", env: map[string]string{"POOL": "Balanced"}, fix: hostedFull, fail: "CI_RUNNER_POOL='Balanced' " + poolInvalid, noCall: true},
		{name: "CI_RUNNER_POOL selfhosted: preflight fails", env: map[string]string{"POOL": "selfhosted"}, fix: hostedFull, fail: "CI_RUNNER_POOL='selfhosted' " + poolInvalid, noCall: true},
		{name: "CI_RUNNER_POOL unset, the main runner labels set: preflight fails, the labels unread", env: map[string]string{"POOL": "", "ML": "main-l", "MLD": "main-ld"}, fix: hostedFull, fail: poolInvalid, noCall: true},
		{name: "CI_RUNNER_POOL invalid on a fork's pull request: preflight fails", env: map[string]string{"POOL": "x", "EVENT": "pull_request", "HEAD_REPO": "someone/r"}, fix: hostedFull, fail: poolInvalid, noCall: true},
		{name: "CI_RUNNER_POOL hosted, a push to main with the hosted pool full: hosted, no call", env: map[string]string{"POOL": "hosted"}, fix: hostedFull, notice: poolHosted, noCall: true},
		{name: "CI_RUNNER_POOL hosted, CI_SELF_HOSTED_BIGDISK and CI_HOSTED_SHARE unset: hosted, no warning", env: map[string]string{"POOL": "hosted", "C1": "", "HS": ""}, fix: hostedFull, notice: poolHosted, noCall: true},
		{name: "CI_RUNNER_POOL hosted, the main runner labels set: hosted, unread", env: map[string]string{"POOL": "hosted", "ML": "main-l", "MLD": "main-ld"}, fix: hostedFull, notice: poolHosted, noCall: true},
		{name: "CI_RUNNER_POOL self-hosted, a push to main where balanced would pick hosted: the Dells, no call", env: map[string]string{"POOL": "self-hosted"}, fix: load(s1(1, "queued")), overflow: true, notice: poolSelf, noCall: true},
		{name: "CI_RUNNER_POOL self-hosted, a same-repository pull request, caps unset: the Dells, no call", env: map[string]string{"POOL": "self-hosted", "EVENT": "pull_request", "HEAD_REPO": "o/r", "C1": "", "C2": "", "HS": ""}, fix: load(), overflow: true, notice: poolSelf, noCall: true},
		{name: "CI_RUNNER_POOL self-hosted, a fork's pull request: hosted", env: map[string]string{"POOL": "self-hosted", "EVENT": "pull_request", "HEAD_REPO": "someone/r"}, fix: load(), notice: "head repository is not this repository (a fork)", noCall: true},
		{name: "CI_RUNNER_POOL self-hosted, a merge_group without CI_QUEUE_RUNNER_LABEL: hosted", env: map[string]string{"POOL": "self-hosted", "EVENT": "merge_group", "REF": "refs/heads/gh-readonly-queue/main/pr-7-abc"}, fix: load(), notice: queueHosted, noCall: true},
		// v1.94.0 (#4790): CI_QUEUE_RUNNER_LABEL is no longer read (v1.67 to
		// v1.89.0 appended it to a merge_group run's pool label): such a run
		// is hosted, and no other run changes.
		{name: "a same-repository pull request with CI_QUEUE_RUNNER_LABEL set", env: map[string]string{"EVENT": "pull_request", "HEAD_REPO": "o/r", "QL": "merge-queue"}, fix: hostedFull, overflow: true, notice: toDells},
		{name: "a merge_group with CI_QUEUE_RUNNER_LABEL set, the hosted pool full: hosted", env: map[string]string{"EVENT": "merge_group", "REF": "refs/heads/gh-readonly-queue/main/pr-7-abc", "QL": "merge-queue"}, fix: hostedFull, notice: queueHosted, noCall: true},
		{name: "a merge_group with CI_QUEUE_RUNNER_LABEL set, hosted below its share: hosted", env: map[string]string{"EVENT": "merge_group", "REF": "refs/heads/gh-readonly-queue/main/pr-7-abc", "QL": "merge-queue"}, fix: load(h(1, "in_progress"), s1(1, "in_progress")), notice: queueHosted, noCall: true},
		{name: "a merge_group with CI_QUEUE_RUNNER_LABEL set, a queue job waiting and no hosted one: hosted", env: map[string]string{"EVENT": "merge_group", "REF": "refs/heads/gh-readonly-queue/main/pr-7-abc", "QL": "merge-queue"}, fix: load(repeatJob(1, selJob(3, "queued", 2*time.Minute, append(slices.Clone(bigdiskDocker), "merge-queue")...))), notice: queueHosted, noCall: true},
		{name: "CI_RUNNER_POOL self-hosted, a merge_group with CI_QUEUE_RUNNER_LABEL set: hosted", env: map[string]string{"POOL": "self-hosted", "EVENT": "merge_group", "REF": "refs/heads/gh-readonly-queue/main/pr-7-abc", "QL": "merge-queue"}, fix: load(), notice: queueHosted, noCall: true},
		{name: "CI_RUNNER_POOL hosted, a merge_group with CI_QUEUE_RUNNER_LABEL set: hosted", env: map[string]string{"POOL": "hosted", "EVENT": "merge_group", "REF": "refs/heads/gh-readonly-queue/main/pr-7-abc", "QL": "merge-queue"}, fix: hostedFull, notice: queueHosted, noCall: true},
		{name: "CI_RUNNER_POOL self-hosted, a merge_group with an invalid CI_QUEUE_RUNNER_LABEL: hosted, no warning", env: map[string]string{"POOL": "self-hosted", "EVENT": "merge_group", "REF": "refs/heads/gh-readonly-queue/main/pr-7-abc", "QL": "Bad"}, fix: load(), notice: queueHosted, noCall: true},
		{name: "CI_RUNNER_POOL self-hosted, a merge_group on refs/heads/main with CI_QUEUE_RUNNER_LABEL set: hosted", env: map[string]string{"POOL": "self-hosted", "EVENT": "merge_group", "QL": "merge-queue"}, fix: load(), notice: queueHosted, noCall: true},
		{name: "a merge_group, CI_RUNNER_POOL unset: hosted, preflight does not fail", env: map[string]string{"POOL": "", "EVENT": "merge_group", "REF": "refs/heads/gh-readonly-queue/main/pr-7-abc"}, fix: load(), notice: queueHosted, noCall: true},
		{name: "a merge_group, CI_RUNNER_POOL unset, CI_QUEUE_RUNNER_LABEL set: hosted", env: map[string]string{"POOL": "", "EVENT": "merge_group", "REF": "refs/heads/gh-readonly-queue/main/pr-7-abc", "QL": "merge-queue"}, fix: load(), notice: queueHosted, noCall: true},
		{name: "a merge_group, CI_RUNNER_POOL invalid: hosted, preflight does not fail", env: map[string]string{"POOL": "Balanced", "EVENT": "merge_group", "REF": "refs/heads/gh-readonly-queue/main/pr-7-abc"}, fix: load(), notice: queueHosted, noCall: true},
		{name: "a merge_group, CI_RUNNER_POOL invalid, CI_QUEUE_RUNNER_LABEL set: hosted", env: map[string]string{"POOL": "Balanced", "EVENT": "merge_group", "REF": "refs/heads/gh-readonly-queue/main/pr-7-abc", "QL": "merge-queue"}, fix: load(), notice: queueHosted, noCall: true},
		{name: "CI_RUNNER_POOL hosted, a merge_group without CI_QUEUE_RUNNER_LABEL: hosted", env: map[string]string{"POOL": "hosted", "EVENT": "merge_group", "REF": "refs/heads/gh-readonly-queue/main/pr-7-abc"}, fix: load(), notice: queueHosted, noCall: true},
		{name: "CI_RUNNER_POOL self-hosted, a workflow_dispatch with CI_QUEUE_RUNNER_LABEL set: hosted", env: map[string]string{"POOL": "self-hosted", "EVENT": "workflow_dispatch", "QL": "merge-queue"}, fix: load(), notice: "a workflow_dispatch event, " + refused, noCall: true},
		{name: "a push to main hosted by the balance with CI_QUEUE_RUNNER_LABEL set", env: map[string]string{"QL": "merge-queue"}, fix: load(h(1, "in_progress"), s1(1, "queued")), notice: toHosted},
	} {
		t.Run(c.name, func(t *testing.T) {
			env := maps.Clone(baseEnv)
			maps.Copy(env, c.env)
			r := runSelector(t, env, c.fix)
			want := hostedOut
			if c.overflow {
				want = overflowOut
			}
			if c.fail != "" {
				want = ""
				if r.exit != 1 {
					t.Errorf("exit %d; want 1 (preflight fails)\n%s", r.exit, r.stdout)
				}
				if !slices.ContainsFunc(strings.Split(r.stdout, "\n"), func(l string) bool {
					return strings.HasPrefix(l, "::error::") && strings.Contains(l, c.fail)
				}) {
					t.Errorf("want an ::error:: containing %q, got\n%s", c.fail, r.stdout)
				}
			} else if r.exit != 0 {
				t.Errorf("exit %d; want 0\n%s", r.exit, r.stdout)
			}
			if r.output != want {
				t.Errorf("GITHUB_OUTPUT = %q; want %q\n%s", r.output, want, r.stdout)
			}
			lines := strings.Split(r.stdout, "\n")
			hasLine := func(prefix, text string) bool {
				return slices.ContainsFunc(lines, func(l string) bool { return strings.HasPrefix(l, prefix) && strings.Contains(l, text) })
			}
			if c.warning == "" && hasLine("::warning::", "") {
				t.Errorf("want no ::warning, got\n%s", r.stdout)
			}
			if c.warning != "" && !hasLine("::warning::", c.warning) {
				t.Errorf("want a ::warning containing %q, got\n%s", c.warning, r.stdout)
			}
			if c.warning2 != "" && !hasLine("::warning::", c.warning2) {
				t.Errorf("want a ::warning containing %q, got\n%s", c.warning2, r.stdout)
			}
			for _, n := range []string{c.notice, c.notice2} {
				if n != "" && !hasLine("::notice::", n) {
					t.Errorf("want a ::notice containing %q, got\n%s", n, r.stdout)
				}
			}
			if c.noCall && len(r.calls) != 0 {
				t.Errorf("want no API call, got %v", r.calls)
			}
			if !c.noCall && len(r.calls) == 0 {
				t.Errorf("want API calls, got none")
			}
			if c.call != "" && !slices.ContainsFunc(r.calls, func(u string) bool { return strings.Contains(u, c.call) }) {
				t.Errorf("want a call containing %q, got %v", c.call, r.calls)
			}
			if c.notCall != "" && slices.ContainsFunc(r.calls, func(u string) bool { return strings.Contains(u, c.notCall) }) {
				t.Errorf("want no call containing %q, got %v", c.notCall, r.calls)
			}
		})
	}
}

// TestRunnerSelect_ForkEnv: the selector reads where the pull request comes
// from out of the event, not out of anything the pull request controls.
func TestRunnerSelect_ForkEnv(t *testing.T) {
	env, _ := selectorStep(t)
	for k, want := range map[string]string{
		"EVENT":     "${{ github.event_name }}",
		"REF":       "${{ github.ref }}",
		"REPO":      "${{ github.repository }}",
		"HEAD_REPO": "${{ github.event.pull_request.head.repo.full_name }}",
	} {
		if env[k] != want {
			t.Errorf("step %q env %s = %q; want %q", selectorStepName, k, env[k], want)
		}
	}
}

// TestRunnerSelect_LimitVars: the balanced selector's limits are the
// repository variables the Infra Department sets (ci-template v1.54), and
// ci.yml no longer carries v1.48's HOSTED_* env.
func TestRunnerSelect_LimitVars(t *testing.T) {
	env, _ := selectorStep(t)
	for k, want := range map[string]string{
		"HS": "${{ vars.CI_HOSTED_SHARE }}",
		"C1": "${{ vars.CI_SELF_HOSTED_BIGDISK }}",
		"C2": "${{ vars.CI_SELF_HOSTED_BIGDISK_DOCKER }}",
	} {
		if env[k] != want {
			t.Errorf("step %q env %s = %q; want %q", selectorStepName, k, env[k], want)
		}
	}
	for _, k := range []string{"LIMIT", "GRACE"} {
		if _, ok := env[k]; ok {
			t.Errorf("step %q still reads env %s (removed in ci-template v1.54)", selectorStepName, k)
		}
	}
	var wf struct {
		Env map[string]any `yaml:"env"`
	}
	if err := yaml.Unmarshal(readCI(t), &wf); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"HOSTED_JOBS_PER_REPO", "HOSTED_QUEUE_GRACE_SECONDS"} {
		if _, ok := wf.Env[k]; ok {
			t.Errorf("ci.yml env still sets %s (removed in ci-template v1.54)", k)
		}
	}
}

// TestRunnerSelect_RuleVars: the selector reads its ci-template v1.62 to
// v1.88.0 inputs from the event and the repository variables: the
// repository's visibility, the main-only runner labels (v1.63), the pool
// switch (v1.64) and the pull request runner label (v1.88.0). The behavioural
// cases set these env names themselves, so only this test pins their sources.
// Since v1.94.0 (#4790) it reads neither the queue runner label nor a merge
// queue overflow wait.
func TestRunnerSelect_RuleVars(t *testing.T) {
	env, run := selectorStep(t)
	for k, want := range map[string]string{
		"PRIVATE": "${{ github.event.repository.private }}",
		"ML":      "${{ vars.CI_MAIN_RUNNER_LABEL }}",
		"MLD":     "${{ vars.CI_MAIN_RUNNER_LABEL_DOCKER }}",
		"POOL":    "${{ vars.CI_RUNNER_POOL }}",
		"PL":      "${{ vars.CI_PR_RUNNER_LABEL }}",
	} {
		if env[k] != want {
			t.Errorf("step %q env %s = %q; want %q", selectorStepName, k, env[k], want)
		}
	}
	for _, k := range slices.Sorted(maps.Keys(env)) {
		if k == "QL" || k == "OW" || strings.Contains(env[k], "CI_QUEUE_RUNNER_LABEL") {
			t.Errorf("step %q still sets env %s = %q (removed in ci-template v1.94.0)", selectorStepName, k, env[k])
		}
	}
	for _, gone := range []string{"CI_QUEUE_RUNNER_LABEL", "$QL", "${QL", "$OW", "$QW"} {
		if strings.Contains(run, gone) {
			t.Errorf("step %q still reads %s (removed in ci-template v1.94.0)", selectorStepName, gone)
		}
	}
}

// TestRunnerSelect_MeasuredChoice: ci-template v1.90.0 measures a full pool
// by a queued job. The two caps and this run's own job count decide nothing,
// and equal waits go to the own runners. The behavioural cases cannot hold
// two waits equal to the second, so the rule is pinned.
func TestRunnerSelect_MeasuredChoice(t *testing.T) {
	env, run := selectorStep(t)
	for _, want := range []string{
		"\n" + `if [ "$SQ" -eq 0 ]; then`,
		`elif [ "$HQ" -eq 0 ] && { [ "${PRIVATE:-}" = false ] || [ "$H" -lt "$HS" ]; }; then`,
		`elif [ "${PRIVATE:-}" != false ] && [ "$H" -ge "$HS" ]; then`,
		`[ "$OQ" -gt "$HW" ] || pick=self`,
	} {
		if strings.Count(run, want) != 1 {
			t.Errorf("step %q does not test exactly once %s (ci-template v1.90.0)", selectorStepName, want)
		}
	}
	for _, gone := range []string{"RUN_D", "WAIT_LIMIT", "hfull", "sfull", `-lt "$C1"`, `-ge "$C1"`, `-le "$C2"`, `-ge "$C2"`} {
		if strings.Contains(run, gone) {
			t.Errorf("step %q still has %s, which the measured choice does not use (ci-template v1.90.0)", selectorStepName, gone)
		}
	}
	if _, ok := env["RUN_D"]; ok {
		t.Errorf("step %q still reads env RUN_D (removed in ci-template v1.90.0)", selectorStepName)
	}
}

// TestCIHeaderNamesTemplateVersion: ci.yml's first line names the
// ci-template versions its rules follow, v1.95.0 first.
func TestCIHeaderNamesTemplateVersion(t *testing.T) {
	first, _, _ := strings.Cut(string(readCI(t)), "\n")
	const want = "# ci-template: v1.95.0 rules ("
	if !strings.HasPrefix(first, want) {
		t.Errorf("ci.yml's first line is %q; want it to start %q", first, want)
	}
	for _, older := range []string{") + v1.94.0 rules (", ") + v1.90.0 rules (", ") + v1.89.1 rules ("} {
		if !strings.Contains(first, older) {
			t.Errorf("ci.yml's first line is %q; want it to go on with %q", first, older)
		}
	}
}

// ciDownloadStep is one actions/download-artifact step of ci.yml: its first
// line number (1-based) and its lines.
type ciDownloadStep struct {
	line  int
	lines []string
}

// key returns the trimmed value of the step's top-level key k ("" if absent),
// with any trailing comment cut.
func (s ciDownloadStep) key(k string) string {
	for _, l := range s.lines {
		v, ok := strings.CutPrefix(strings.TrimPrefix(strings.TrimSpace(l), "- "), k+":")
		if ok {
			v, _, _ = strings.Cut(v, " #")
			return strings.TrimSpace(v)
		}
	}
	return ""
}

// ciDownloadSteps returns ci.yml's actions/download-artifact steps in order.
func ciDownloadSteps(t *testing.T) []ciDownloadStep {
	t.Helper()
	lines := strings.Split(string(readCI(t)), "\n")
	indent := func(l string) int { return len(l) - len(strings.TrimLeft(l, " ")) }
	var steps []ciDownloadStep
	for i, l := range lines {
		if !strings.Contains(l, "uses: actions/download-artifact@") {
			continue
		}
		start := i
		for start > 0 && !strings.HasPrefix(strings.TrimSpace(lines[start]), "- ") {
			start--
		}
		d := indent(lines[start])
		end := i + 1
		for end < len(lines) && (strings.TrimSpace(lines[end]) == "" || indent(lines[end]) > d) {
			end++
		}
		steps = append(steps, ciDownloadStep{line: start + 1, lines: lines[start:end]})
	}
	return steps
}

// TestCIDownloadStepsTimeOutAndRetryOnce: ci-template v1.86.2 gives every
// actions/download-artifact step timeout-minutes: 10, and v1.86.3 retries a
// failed or stalled first try once: the first try carries an id and
// continue-on-error: true, and the next download step is <id>_retry, run only
// when the first try did not succeed.
func TestCIDownloadStepsTimeOutAndRetryOnce(t *testing.T) {
	steps := ciDownloadSteps(t)
	if len(steps) == 0 {
		t.Fatal("ci.yml has no actions/download-artifact step")
	}
	for i, s := range steps {
		if got := s.key("timeout-minutes"); got != "10" {
			t.Errorf("ci.yml:%d: download step has timeout-minutes %q; want 10 (v1.86.2)", s.line, got)
		}
		id := s.key("id")
		if id == "" {
			t.Errorf("ci.yml:%d: download step has no id; its retry cannot test its outcome (v1.86.3)", s.line)
			continue
		}
		if strings.HasSuffix(id, "_retry") {
			if i == 0 || steps[i-1].key("id")+"_retry" != id {
				t.Errorf("ci.yml:%d: retry step %s does not follow its first try", s.line, id)
			}
			continue
		}
		if got := s.key("continue-on-error"); got != "true" {
			t.Errorf("ci.yml:%d: first try %s has continue-on-error %q; want true so it is retried (v1.86.3)", s.line, id, got)
		}
		if i+1 >= len(steps) || steps[i+1].key("id") != id+"_retry" {
			t.Errorf("ci.yml:%d: first try %s is not followed by its retry step %s_retry (v1.86.3)", s.line, id, id)
			continue
		}
		if cond := steps[i+1].key("if"); !strings.Contains(cond, "steps."+id+".outcome != 'success'") {
			t.Errorf("ci.yml:%d: retry %s_retry runs on %q; want it only when steps.%s.outcome != 'success'", steps[i+1].line, id, cond, id)
		}
	}
}

// TestCIDownloadNamesComeFromTheProducer (#4677): a download step takes the
// artifact name the producing job wrote to its outputs. A name built here
// from github.run_attempt is this job's attempt: after a re-run of the
// failed jobs alone it names an artifact no job of that attempt uploaded.
func TestCIDownloadNamesComeFromTheProducer(t *testing.T) {
	steps := ciDownloadSteps(t)
	if len(steps) == 0 {
		t.Fatal("ci.yml has no actions/download-artifact step")
	}
	for _, s := range steps {
		// The artifact's name (or pattern) is the key under with:, not the
		// step's own name.
		var name string
		for i, l := range s.lines {
			if strings.TrimSpace(l) == "with:" {
				with := ciDownloadStep{lines: s.lines[i+1:]}
				name = with.key("name")
				if name == "" {
					name = with.key("pattern")
				}
				break
			}
		}
		if name == "" {
			t.Errorf("ci.yml:%d: download step names no artifact or pattern under with:", s.line)
			continue
		}
		if strings.Contains(name, "github.run_attempt") {
			t.Errorf("ci.yml:%d: download step builds the artifact name %q from github.run_attempt; "+
				"take the producing job's output (needs.<job>.outputs.artifact) instead", s.line, name)
		}
	}
}

// TestCISourceImageNamesComeFromTheProducer (#4903): a step that takes an
// image another job built reads the image's name from that job's outputs. A
// name built here from github.run_attempt is this job's attempt: after a
// re-run of the failed jobs alone the handed-over archive holds no such image.
func TestCISourceImageNamesComeFromTheProducer(t *testing.T) {
	var wf struct {
		Jobs map[string]struct {
			Needs   any               `yaml:"needs"`
			Outputs map[string]string `yaml:"outputs"`
			Steps   []struct {
				Name string            `yaml:"name"`
				Env  map[string]string `yaml:"env"`
			} `yaml:"steps"`
		} `yaml:"jobs"`
	}
	if err := yaml.Unmarshal(readCI(t), &wf); err != nil {
		t.Fatalf("parse ci.yml: %v", err)
	}
	sourceImage := regexp.MustCompile(`^SRC_(\w+_)?IMAGE$`)
	checked := 0
	for name, j := range wf.Jobs {
		// An image-producing job hands on an output named image.
		if !slices.ContainsFunc(jobNeeds(releaseJob{Needs: j.Needs}), func(n string) bool {
			return wf.Jobs[n].Outputs["image"] != ""
		}) {
			continue
		}
		for _, s := range j.Steps {
			for k, v := range s.Env {
				if !sourceImage.MatchString(k) {
					continue
				}
				checked++
				if strings.Contains(v, "github.run_attempt") {
					t.Errorf("ci.yml job %s step %q builds %s %q from github.run_attempt; "+
						"take the producing job's output (needs.<job>.outputs.image) instead", name, s.Name, k, v)
				}
			}
		}
	}
	if checked == 0 {
		t.Error("no step of a job that needs an image-producing job sets a SRC_…IMAGE value")
	}
}
