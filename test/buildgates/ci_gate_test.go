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
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// repoRoot is the module root, relative to this package's directory, which is
// where `go test` runs it.
const repoRoot = "../.."

var (
	workflowsDir   = filepath.Join(repoRoot, ".github", "workflows")
	ciWorkflowPath = filepath.Join(workflowsDir, "ci.yml")
)

// gateJobName is the job branch protection requires, as
// `CI / CI Gate (pull_request)`.
const gateJobName = "ci-gate"

// fullTierExpr is the ci-template's (v1.67) full tier: every event but a
// workflow_dispatch off main and ci/deps-bump, and a pull request only when
// labelled ci:full. ci.yml's env.CI_FULL_TIER carries it and ci-gate's FULL_TIER reads
// that env value.
const fullTierExpr = `(github.event_name != 'workflow_dispatch' || github.ref == 'refs/heads/main' || github.ref == 'refs/heads/ci/deps-bump') && (github.event_name != 'pull_request' || contains(github.event.pull_request.labels.*.name, 'ci:full'))`

// fullTierIf is the job-level condition a full-tier job starts with (the
// ci-template's integration job): the full tier, never a draft, and only on
// the schedule guard's `run`.
const fullTierIf = `(github.event_name != 'pull_request' || contains(github.event.pull_request.labels.*.name, 'ci:full')) && !github.event.pull_request.draft && needs.preflight.outputs.verdict == 'run'`

var (
	jobHeaderRe = regexp.MustCompile(`^  ([a-z0-9][a-z0-9-]*):\s*$`)
	gateNeedsRe = regexp.MustCompile(`(?m)^    needs: \[([^\]]*)\]\s*$`)
	checkLineRe = regexp.MustCompile(`(?m)^\s+check\s+(\S+)\s+"[^"]*"\s*(\S*)\s*$`)
	jobIfRe     = regexp.MustCompile(`(?m)^    if:`)
)

// nonGatingJobs are the ci.yml jobs that run but deliberately do not gate
// CI Gate: they are in neither its needs nor a check line.
//
// Only publish-images is outside the gate, by the ci-template's design
// (v1.30): a registry fault must not turn main red, and every consumer falls
// back to a local build. Integration gates: CI Gate needs every shard of its
// matrix and checks it as `full` (ci-template v1.67).
var nonGatingJobs = map[string]bool{
	"publish-images": true,
}

// ci-template v1.81's failure-issue job is a reusable-workflow caller
// (`uses:`) that runs failure-issue.yml on a github.com schedule run, after
// every other job, CI Gate included. GitHub allows a caller job no runs-on
// and no timeout-minutes, and since it needs CI Gate it cannot be in CI
// Gate's needs or checks. Only this job, calling exactly
// failureIssueWorkflow, is exempt from the gate-needs, check-line, runner
// and timeout rules; failureIssueProblems holds it to its own.
const (
	failureIssueJob      = "failure-issue"
	failureIssueWorkflow = "./.github/workflows/failure-issue.yml"
	failureIssueIf       = "${{ always() && github.server_url == 'https://github.com' && github.event_name == 'schedule' }}"
	// failureIssueUsesLine is the caller's `uses:` line in ci.yml, which the
	// refusal cases mutate.
	failureIssueUsesLine = "    uses: " + failureIssueWorkflow + "\n"
)

var (
	jobUsesRe    = regexp.MustCompile(`(?m)^    uses:\s*(.*?)\s*$`)
	jobIfLineRe  = regexp.MustCompile(`(?m)^    if: (.*)$`)
	jobRunsOnRe  = regexp.MustCompile(`(?m)^    runs-on:`)
	jobTimeoutRe = regexp.MustCompile(`(?m)^    timeout-minutes:`)
)

// isFailureIssueCaller reports whether a job is ci-template v1.81's
// failure-issue job calling failure-issue.yml; no other job is exempt.
func isFailureIssueCaller(name, uses string) bool {
	return name == failureIssueJob && uses == failureIssueWorkflow
}

// jobUses returns a job body's one job-level `uses:` value, or "" when it
// has none or more than one.
func jobUses(body string) string {
	m := jobUsesRe.FindAllStringSubmatch(body, -1)
	if len(m) != 1 {
		return ""
	}
	return m[0][1]
}

// failureIssueProblems holds ci.yml's v1.81 failure-issue job to its rules:
// it calls exactly failure-issue.yml, runs on a github.com schedule run only
// (after every job, whatever they returned), carries no runs-on and no
// timeout-minutes, and needs every other job once, CI Gate included.
func failureIssueProblems(order []string, bodies map[string]string) []string {
	body, ok := bodies[failureIssueJob]
	if !ok {
		return []string{fmt.Sprintf("ci.yml has no %s job (ci-template v1.81): a failed schedule run would raise no issue", failureIssueJob)}
	}
	var bad []string
	if u := jobUses(body); u != failureIssueWorkflow {
		bad = append(bad, fmt.Sprintf("job %s calls %q; want exactly one job-level `uses: %s`", failureIssueJob, u, failureIssueWorkflow))
	}
	cond := ""
	if m := jobIfLineRe.FindStringSubmatch(body); m != nil {
		cond = m[1]
	}
	if cond != failureIssueIf {
		bad = append(bad, fmt.Sprintf("job %s: if is %q; want %s (a github.com schedule run only)", failureIssueJob, cond, failureIssueIf))
	}
	if jobRunsOnRe.MatchString(body) {
		bad = append(bad, fmt.Sprintf("job %s has a runs-on; a `uses:` caller takes none (failure-issue.yml's own job is hosted)", failureIssueJob))
	}
	if jobTimeoutRe.MatchString(body) {
		bad = append(bad, fmt.Sprintf("job %s has a timeout-minutes; a `uses:` caller takes none (failure-issue.yml's own job carries it)", failureIssueJob))
	}
	var others []string
	for _, j := range order {
		if j != failureIssueJob {
			others = append(others, j)
		}
	}
	sort.Strings(others)
	var needs []string
	if m := gateNeedsRe.FindAllStringSubmatch(body, -1); len(m) == 1 {
		needs = splitNeeds(m[0][1])
	}
	sort.Strings(needs)
	if !slices.Equal(needs, others) {
		bad = append(bad, fmt.Sprintf("job %s: needs %v; want every other job once, %s included: %v", failureIssueJob, needs, gateJobName, others))
	}
	return bad
}

// splitNeeds splits the inside of a `needs: [...]` list.
func splitNeeds(list string) []string {
	var needs []string
	for _, n := range strings.Split(list, ",") {
		if n = strings.TrimSpace(n); n != "" {
			needs = append(needs, n)
		}
	}
	return needs
}

// gateNeeds returns the jobs listed in the gate job's `needs: [...]` line.
func gateNeeds(t *testing.T, gate string) []string {
	t.Helper()
	m := gateNeedsRe.FindStringSubmatch(gate)
	if m == nil {
		t.Fatalf("%s has no `needs: [...]` line. A gate that depends on nothing "+
			"reports success the moment the workflow starts.", gateJobName)
	}
	return splitNeeds(m[1])
}

// readFile returns a file's contents or fails the test.
func readFile(t *testing.T, path string) string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return string(raw)
}

// ciJobs returns every top-level job in ci.yml, in file order, mapped to its
// body: the lines after the `  <id>:` header up to the next line indented two
// spaces or less. Ending at the first shallow line, rather than matching
// indentation with a regexp, keeps a job body from running into the next job
// across a blank line.
func ciJobs(t *testing.T, body string) ([]string, map[string]string) {
	t.Helper()
	order, bodies := parseCIJobs(body)
	if len(order) < 2 {
		t.Fatalf("found %d jobs in %s; discovery has broken and every assertion "+
			"below would pass over an empty set", len(order), ciWorkflowPath)
	}
	return order, bodies
}

// parseCIJobs is ciJobs without the test: the jobs in file order and their
// bodies, for checks that also run on a mutated ci.yml.
func parseCIJobs(body string) ([]string, map[string]string) {
	var order []string
	bodies := map[string]string{}
	inJobs := false
	current := ""
	var lines []string
	flush := func() {
		if current != "" {
			bodies[current] = strings.Join(lines, "\n") + "\n"
		}
		current, lines = "", nil
	}
	for _, line := range strings.Split(body, "\n") {
		if line == "jobs:" {
			inJobs = true
			continue
		}
		if !inJobs {
			continue
		}
		if strings.TrimSpace(line) == "" {
			lines = append(lines, line)
			continue
		}
		if !strings.HasPrefix(line, "   ") {
			flush()
			if m := jobHeaderRe.FindStringSubmatch(line); m != nil {
				current = m[1]
				order = append(order, current)
			}
			continue
		}
		if current != "" {
			lines = append(lines, line)
		}
	}
	flush()
	return order, bodies
}

// gateChecks returns each job the gate's `check` lines name, mapped to its
// tier tag (empty when the line carries none).
func gateChecks(gate string) map[string]string {
	tiers := map[string]string{}
	for _, c := range checkLineRe.FindAllStringSubmatch(gate, -1) {
		tiers[c[1]] = c[2]
	}
	return tiers
}

// TestCIGateDependsOnEveryJobAndChecksEveryDependency is the gate's own gate.
//
// Branch protection requires exactly ONE status context, so `CI Gate` speaks
// for the whole pipeline. Two ways that claim rots, both silent:
//
//   - a NEW JOB is added and not wired into `needs`. The gate goes green while
//     that job is red.
//   - a job IS in `needs` but has no `check` line. `needs` only orders
//     execution; the gate's `if:` runs it whatever a dependency did
//     (always() on a pull request, !cancelled() otherwise), so an unchecked
//     dependency is decorative.
func TestCIGateDependsOnEveryJobAndChecksEveryDependency(t *testing.T) {
	for _, p := range gateDependencyProblems(readFile(t, ciWorkflowPath)) {
		t.Error(p)
	}
}

// gateDependencyProblems is TestCIGateDependsOnEveryJobAndChecksEveryDependency's
// check on ci.yml's text. ci-template v1.81: the failure-issue caller of
// failure-issue.yml (isFailureIssueCaller) needs CI Gate, so it is the one
// job outside CI Gate's needs and checks besides nonGatingJobs, and
// failureIssueProblems holds it to its own rules.
func gateDependencyProblems(body string) []string {
	order, bodies := parseCIJobs(body)
	if len(order) < 2 {
		return []string{fmt.Sprintf("found %d jobs in %s; discovery has broken and every assertion "+
			"below would pass over an empty set", len(order), ciWorkflowPath)}
	}
	gate, ok := bodies[gateJobName]
	if !ok {
		return []string{fmt.Sprintf("ci.yml has no %q job. Branch protection requires the single "+
			"context it publishes (CI / CI Gate).", gateJobName)}
	}
	m := gateNeedsRe.FindStringSubmatch(gate)
	if m == nil {
		return []string{fmt.Sprintf("%s has no `needs: [...]` line. A gate that depends on nothing "+
			"reports success the moment the workflow starts.", gateJobName)}
	}
	needs := splitNeeds(m[1])
	checks := gateChecks(gate)

	var bad []string
	var substantive []string
	for _, j := range order {
		if isFailureIssueCaller(j, jobUses(bodies[j])) {
			if slices.Contains(needs, j) {
				bad = append(bad, fmt.Sprintf("job %s is in %s's needs; it needs %s itself (ci-template v1.81), so it must stay out", j, gateJobName, gateJobName))
			}
			if _, ok := checks[j]; ok {
				bad = append(bad, fmt.Sprintf("job %s has a check line in %s; it runs after %s (ci-template v1.81), so it must have none", j, gateJobName, gateJobName))
			}
			continue
		}
		if j != gateJobName && !nonGatingJobs[j] {
			substantive = append(substantive, j)
		}
	}

	var checked []string
	for j := range checks {
		checked = append(checked, j)
	}
	if len(checked) == 0 {
		bad = append(bad, "the CI Gate job runs no `check` lines at all; it passes unconditionally")
	}

	sort.Strings(substantive)
	sort.Strings(needs)
	sort.Strings(checked)

	if diff := missing(substantive, needs); len(diff) > 0 {
		bad = append(bad, fmt.Sprintf("jobs exist in ci.yml but are NOT in %s's needs: %v\n\n"+
			"The gate would report success while these are red. Add each to `needs` "+
			"AND to a `check` line.", gateJobName, diff))
	}
	if diff := missing(needs, checked); len(diff) > 0 {
		bad = append(bad, fmt.Sprintf("jobs are in %s's needs but have NO `check` line: %v\n\n"+
			"`needs` only orders execution. The gate's `if:` (always() on a pull request, "+
			"!cancelled() otherwise) runs it whatever the dependency did, so an unchecked "+
			"dependency gates nothing.", gateJobName, diff))
	}
	if diff := missing(checked, needs); len(diff) > 0 {
		bad = append(bad, fmt.Sprintf("jobs have a `check` line but are NOT in %s's needs: %v\n\n"+
			"`needs.<job>.result` is empty for a job that is not a dependency, so the "+
			"check never matches `success` and fails the gate permanently.", gateJobName, diff))
	}
	return append(bad, failureIssueProblems(order, bodies)...)
}

// TestCIGateFailureIssue_RefusesWhatItMustRefuse shows the v1.81
// failure-issue exemption is that job's alone, calling failure-issue.yml,
// and that gateDependencyProblems and gateTierProblems refuse each way out
// of its rules.
func TestCIGateFailureIssue_RefusesWhatItMustRefuse(t *testing.T) {
	src := readFile(t, ciWorkflowPath)
	if p := gateDependencyProblems(src); len(p) != 0 {
		t.Fatalf("ci.yml itself has problems: %v", p)
	}
	const (
		gateNeedsLine = "    needs: [preflight, lint, image, unit, coverage, unit-pass, unit-passes, lint-gates, integration, gitleaks]\n"
		callerNeeds   = "    needs: [preflight, publish-images, lint, image, unit, coverage, unit-pass, unit-passes, lint-gates, integration, gitleaks, ci-gate]\n"
		callerUses    = "    uses: " + failureIssueWorkflow + "\n"
		callerIf      = "    if: " + failureIssueIf + "\n"
	)
	for _, c := range []struct{ name, old, new, want string }{
		{"gate needs failure-issue", gateNeedsLine, strings.Replace(gateNeedsLine, "gitleaks]", "gitleaks, failure-issue]", 1), "job failure-issue is in ci-gate's needs"},
		{"failure-issue does not need ci-gate", callerNeeds, strings.Replace(callerNeeds, ", ci-gate]", "]", 1), "job failure-issue: needs"},
		{"failure-issue misses a job", callerNeeds, strings.Replace(callerNeeds, " lint-gates,", "", 1), "job failure-issue: needs"},
		{"failure-issue needs a job twice", callerNeeds, strings.Replace(callerNeeds, ", ci-gate]", ", ci-gate, lint]", 1), "job failure-issue: needs"},
		{"failure-issue off the schedule", callerIf, "    if: ${{ always() }}\n", "job failure-issue: if"},
		{"failure-issue on any github.com event", callerIf, "    if: ${{ always() && github.server_url == 'https://github.com' }}\n", "job failure-issue: if"},
		{"failure-issue calls another workflow", callerUses, "    uses: ./.github/workflows/scans.yml\n", "NOT in ci-gate's needs: [failure-issue]"},
		{"failure-issue calls another workflow (own rule)", callerUses, "    uses: ./.github/workflows/scans.yml\n", "job failure-issue calls"},
		{"failure-issue calls it twice", callerUses, callerUses + callerUses, "NOT in ci-gate's needs: [failure-issue]"},
		{"failure-issue renamed", "\n  failure-issue:\n", "\n  failure-issue-x:\n", "NOT in ci-gate's needs: [failure-issue-x]"},
		{"failure-issue dropped", "\n  failure-issue:\n", "\n  failure-issue-x:\n", "has no failure-issue job"},
		{"failure-issue on a runner", callerUses, "    runs-on: ubuntu-latest\n" + callerUses, "job failure-issue has a runs-on"},
		{"failure-issue with a timeout", callerUses, "    timeout-minutes: 5\n" + callerUses, "job failure-issue has a timeout-minutes"},
	} {
		t.Run(c.name, func(t *testing.T) {
			if strings.Count(src, c.old) != 1 {
				t.Fatalf("ci.yml holds %q %d times, want once; update this case", c.old, strings.Count(src, c.old))
			}
			p := gateDependencyProblems(strings.Replace(src, c.old, c.new, 1))
			if !slices.ContainsFunc(p, func(s string) bool { return strings.Contains(s, c.want) }) {
				t.Fatalf("want a problem containing %q, got %v", c.want, p)
			}
		})
	}
	// The tier check exempts the same caller only.
	if p := gateTierProblems(src); len(p) != 0 {
		t.Fatalf("ci.yml itself has tier problems: %v", p)
	}
	for _, c := range []struct{ name, old, new string }{
		{"failure-issue calls another workflow", callerUses, "    uses: ./.github/workflows/scans.yml\n"},
		{"failure-issue renamed", "\n  failure-issue:\n", "\n  failure-issue-x:\n"},
	} {
		t.Run("tiers/"+c.name, func(t *testing.T) {
			p := gateTierProblems(strings.Replace(src, c.old, c.new, 1))
			if !slices.ContainsFunc(p, func(s string) bool { return strings.Contains(s, `check line in ci-gate has class ""`) }) {
				t.Fatalf("want the job's missing class reported, got %v", p)
			}
		})
	}
}

// TestNonGatingJobsCannotHideAJob proves nonGatingJobs exempts only real,
// deliberately ungated jobs: a stale or misspelled entry would silently exempt
// nothing, and an entry still in the gate's needs or checks contradicts itself.
func TestNonGatingJobsCannotHideAJob(t *testing.T) {
	_, bodies := ciJobs(t, readFile(t, ciWorkflowPath))
	gate, ok := bodies[gateJobName]
	if !ok {
		t.Fatalf("ci.yml has no %q job", gateJobName)
	}
	needs := gateNeeds(t, gate)
	checks := gateChecks(gate)

	for j := range nonGatingJobs {
		if j == gateJobName {
			t.Errorf("%s itself cannot be non-gating", gateJobName)
		}
		if _, ok := bodies[j]; !ok {
			t.Errorf("non-gating job %q does not exist in ci.yml; remove the stale entry", j)
		}
		if slices.Contains(needs, j) {
			t.Errorf("job %q is non-gating but is in %s's needs; remove it from "+
				"nonGatingJobs now that it gates", j, gateJobName)
		}
		if _, ok := checks[j]; ok {
			t.Errorf("job %q is non-gating but has a check line in %s", j, gateJobName)
		}
	}
}

// ciGateIf is CI Gate's job-level `if:` (ci-template v1.67; v1.53 plus
// merge_group, which runs on always() as a pull request does, and v1.67's
// pull request on !cancelled() when the repository variable CI_MERGE_QUEUE
// is `true`; v1.73: under that merge queue a draft pull request's held run
// skips CI Gate).
const ciGateIf = "${{ ((github.event_name == 'merge_group' || (startsWith(github.event_name, 'pull_request') && vars.CI_MERGE_QUEUE != 'true')) && always() || !cancelled()) && (github.event_name != 'schedule' || needs.preflight.outputs.verdict != 'busy') && !(github.event_name == 'pull_request' && vars.CI_MERGE_QUEUE == 'true' && needs.preflight.result == 'success' && needs.preflight.outputs.verdict == 'held' && startsWith(needs.preflight.outputs.hold, 'draft')) }}"

// TestCIGateRunsEvenWhenADependencyFails pins the gate's `if:` and the
// fail-closed comparison.
//
// On a pull request (pull_request or pull_request_target) the gate runs on
// always(): a skipped required check counts as passed, so a failed or
// cancelled PR run must still post a failing gate. v1.67: when the
// repository variable CI_MERGE_QUEUE is `true` the merge queue's merge_group
// run guards main, so a pull request's gate runs on !cancelled() and a
// cancelled PR run posts none. On every other event it runs on !cancelled():
// a main run that a newer one superseded posts a skipped gate, not a red
// one. A schedule run whose guard read main as busy skips the gate, as before.
func TestCIGateRunsEvenWhenADependencyFails(t *testing.T) {
	_, bodies := ciJobs(t, readFile(t, ciWorkflowPath))
	gate := bodies[gateJobName]
	if gate == "" {
		t.Fatalf("could not isolate the %s job body", gateJobName)
	}
	// always() on a pull request, !cancelled() on other events, and the
	// schedule busy guard.
	if !strings.Contains(gate, "\n    if: "+ciGateIf+"\n") {
		t.Errorf("%s is missing the ci-template's `if:` %s:\n%s", gateJobName, ciGateIf, gate)
	}
	for _, c := range []struct {
		event, verdict string
		cancelled      bool
		want           bool
		mergeQueue     string // vars.CI_MERGE_QUEUE; "" is unset
	}{
		{"pull_request", "run", false, true, ""},
		{"pull_request", "run", true, true, ""},
		{"pull_request", "busy", false, true, ""},
		{"pull_request", "busy", true, true, ""},
		{"pull_request_target", "run", false, true, ""},
		{"pull_request_target", "run", true, true, ""},
		{"pull_request_target", "busy", false, true, ""},
		{"pull_request_target", "busy", true, true, ""},
		// v1.64: the merge queue waits on the gate, so it runs on always().
		{"merge_group", "run", false, true, ""},
		{"merge_group", "run", true, true, ""},
		{"merge_group", "busy", true, true, ""},
		{"push", "run", false, true, ""},
		{"push", "run", true, false, ""},
		{"workflow_dispatch", "run", false, true, ""},
		{"workflow_dispatch", "run", true, false, ""},
		{"schedule", "run", false, true, ""},
		{"schedule", "run", true, false, ""},
		{"schedule", "busy", false, false, ""},
		// v1.67: CI_MERGE_QUEUE `true` puts a pull request on !cancelled();
		// merge_group keeps always(); any other value changes nothing.
		{"pull_request", "run", false, true, "true"},
		{"pull_request", "run", true, false, "true"},
		{"pull_request", "held", false, true, "true"},
		{"pull_request_target", "run", true, false, "true"},
		{"merge_group", "run", true, true, "true"},
		{"push", "run", true, false, "true"},
		{"pull_request", "run", true, true, "false"},
	} {
		ctx := map[string]any{
			"github":      map[string]any{"event_name": c.event},
			"needs":       map[string]any{"preflight": map[string]any{"outputs": map[string]any{"verdict": c.verdict}}},
			"__cancelled": c.cancelled,
		}
		if c.mergeQueue != "" {
			ctx["vars"] = map[string]any{"CI_MERGE_QUEUE": c.mergeQueue}
		}
		v, err := ghEval(ciGateIf, ctx)
		if err != nil {
			t.Errorf("%s, verdict %s, cancelled %v, CI_MERGE_QUEUE %q: %v", c.event, c.verdict, c.cancelled, c.mergeQueue, err)
			continue
		}
		if got, ok := v.(bool); !ok || got != c.want {
			t.Errorf("%s, verdict %s, cancelled %v, CI_MERGE_QUEUE %q: the gate's if = %v, want %v", c.event, c.verdict, c.cancelled, c.mergeQueue, v, c.want)
		}
	}
	// v1.73: under the merge queue a draft's held pull_request run skips CI
	// Gate (whether or not the run was cancelled); with no merge queue it
	// still runs it, and a held run that is not a draft, a draft reason from
	// a failed preflight, an unheld run and a merge_group run all run it.
	for _, c := range []struct {
		event, verdict, hold, result, mergeQueue string
		cancelled, want                          bool
	}{
		{"pull_request", "held", "draft", "success", "true", false, false},
		{"pull_request", "held", "draft", "success", "true", true, false},
		{"pull_request", "held", "draft, label needs-owner", "success", "true", false, false},
		{"pull_request", "held", "draft", "success", "", false, true},
		{"pull_request", "held", "draft", "success", "", true, true},
		{"pull_request", "held", "label needs-owner", "success", "true", false, true},
		{"pull_request", "held", "draft", "failure", "true", false, true},
		{"pull_request", "run", "draft", "success", "true", false, true},
		{"merge_group", "held", "draft", "success", "true", false, true},
	} {
		ctx := map[string]any{
			"github": map[string]any{"event_name": c.event},
			"needs": map[string]any{"preflight": map[string]any{
				"result":  c.result,
				"outputs": map[string]any{"verdict": c.verdict, "hold": c.hold},
			}},
			"__cancelled": c.cancelled,
		}
		if c.mergeQueue != "" {
			ctx["vars"] = map[string]any{"CI_MERGE_QUEUE": c.mergeQueue}
		}
		v, err := ghEval(ciGateIf, ctx)
		if err != nil {
			t.Errorf("v1.73 %s, verdict %s, hold %q, preflight %s, cancelled %v, CI_MERGE_QUEUE %q: %v", c.event, c.verdict, c.hold, c.result, c.cancelled, c.mergeQueue, err)
			continue
		}
		if got, ok := v.(bool); !ok || got != c.want {
			t.Errorf("v1.73 %s, verdict %s, hold %q, preflight %s, cancelled %v, CI_MERGE_QUEUE %q: the gate's if = %v, want %v", c.event, c.verdict, c.hold, c.result, c.cancelled, c.mergeQueue, v, c.want)
		}
	}
	// The ci-template's check(): only success passes, a skip passes only for
	// its class's reason (a proven tree, a docs-only PR for `code`, no
	// lint-gates path for `scoped`, below the full tier for `full`, off the
	// nightly for `nightly`), and every other result fails. A draft fails.
	for _, line := range []string{
		"            case \"$2\" in\n              success) echo \"OK   $1\";;\n              skipped)\n",
		"                elif [ \"$3\" = code ] && [ \"${DOCS_ONLY}\" = true ]; then\n",
		"                elif [ \"$3\" = scoped ] && [ \"${LINT_GATES_SEL}\" != true ]; then\n",
		// v1.76: a ci:full pull request whose diff misses INTEGRATION_PATTERN.
		"                elif [ \"$3\" = full ] && [ \"${PULL}\" = true ] && [ \"${INTEGRATION_SEL}\" != true ]; then\n",
		"                elif [ \"$3\" = full ] && [ \"${FULL_TIER}\" != true ]; then\n",
		"                  echo \"FAIL $1 (skipped)\"; BAD=1\n",
		"          if [ \"${DRAFT}\" = true ]; then\n",
		"          if [ \"${SCHEDULE_GUARD}\" = refused ]; then\n",
		"              *) echo \"FAIL $1 ($2)\"; BAD=1;;\n",
		"          exit $BAD\n",
		// v1.70: a held pull request run is the `Report a held run (v1.70)`
		// step's, which passes only under CI_MERGE_QUEUE `true`; the fail-closed
		// step runs only when it skipped.
		"      - name: Report a held run (v1.70)\n        id: held\n        if: ${{ github.event_name == 'pull_request' && needs.preflight.result == 'success' && needs.preflight.outputs.verdict == 'held' }}\n",
		"          HOLD_REASON: ${{ needs.preflight.outputs.hold }}\n          MERGE_QUEUE: ${{ vars.CI_MERGE_QUEUE }}\n",
		"          if [ \"${MERGE_QUEUE}\" = true ]; then\n",
		"          exit 1\n\n      - name: Fail closed on any non-success\n        if: ${{ steps.held.outcome == 'skipped' }}   # v1.70\n",
	} {
		if !strings.Contains(gate, line) {
			t.Errorf("%s's check differs from the ci-template; it lacks:\n%s", gateJobName, line)
		}
	}
	// v1.67: preflight's hold step, the guard's `held` verdict and the
	// output CI Gate reads; v1.69: needs-owner is the only hold label.
	body := readFile(t, ciWorkflowPath)
	if strings.Contains(gate, "= held ] && [") {
		t.Errorf("%s's fail-closed step still passes a held verdict; v1.70 moved it to `Report a held run (v1.70)`", gateJobName)
	}
	for _, want := range []string{
		"      - name: Hold a pull request run (v1.67)\n        id: hold\n        if: ${{ github.event_name == 'pull_request' }}\n",
		"          HOLD_LABELS: 'needs-owner'   # v1.69: needs-owner only\n",
		"          HOLD: ${{ steps.hold.outputs.reason }}   # v1.67\n",
		"          elif [ \"$EVENT\" = pull_request ] && [ -n \"$HOLD\" ]; then\n            # v1.67: held (the hold step's reason); every job skips and CI Gate passes as HELD.\n            verdict=held\n",
		"      hold: ${{ steps.hold.outputs.reason }}     # v1.67: why a run is held\n",
		"      pull-requests: read     # v1.67: the hold step reads the live PR\n",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("ci.yml lacks the ci-template v1.67 held-run text:\n%s", want)
		}
	}
}

// TestCIGateTiersMatchTheJobs pins the ci-template's job classes to the gate.
//
// ci-gate passes a skipped job only for its class's reason. A job whose
// job-level `if:` does not match its class would be excused in a run that
// should have executed it, or fail the gate on an event that rightly skips it.
//   - pr: runs on every event; its `if:` may test only the draft flag and the
//     schedule guard's verdict.
//   - code: skips on a docs-only pull request, and only on the guard's `run`.
//   - scoped: lint-gates, skipped when no changed file matches its pattern.
//   - full: the ci-template's full-tier `if:` (fullTierIf).
//   - nightly: schedule and workflow_dispatch only.
//   - diff: pull_request only (ci-template v1.80, the gitleaks job).
func TestCIGateTiersMatchTheJobs(t *testing.T) {
	for _, p := range gateTierProblems(readFile(t, ciWorkflowPath)) {
		t.Error(p)
	}
}

// gateTierProblems is TestCIGateTiersMatchTheJobs's check on ci.yml's text.
// ci-template v1.81: the failure-issue caller of failure-issue.yml has no
// check line and so no class; gateDependencyProblems holds it to its rules.
func gateTierProblems(body string) []string {
	order, bodies := parseCIJobs(body)
	if len(order) < 2 {
		return []string{fmt.Sprintf("found %d jobs in %s; discovery has broken", len(order), ciWorkflowPath)}
	}
	gate := bodies[gateJobName]
	var bad []string

	if !strings.Contains(body, "\n  CI_FULL_TIER: ${{ "+fullTierExpr+" }}\n") {
		bad = append(bad, fmt.Sprintf("ci.yml's env.CI_FULL_TIER is not the ci-template's full tier %q", fullTierExpr))
	}
	if !strings.Contains(gate, "FULL_TIER: ${{ env.CI_FULL_TIER }}") {
		bad = append(bad, fmt.Sprintf("%s's FULL_TIER does not read env.CI_FULL_TIER", gateJobName))
	}

	const verdictRun = "needs.preflight.outputs.verdict == 'run'"
	tiers := gateChecks(gate)
	for _, j := range order {
		if j == gateJobName || nonGatingJobs[j] || isFailureIssueCaller(j, jobUses(bodies[j])) {
			continue
		}
		cond := ""
		if m := jobIfLineRe.FindStringSubmatch(bodies[j]); m != nil {
			cond = m[1]
		}
		switch tiers[j] {
		case "pr":
			for _, term := range []string{"docs_only", "lint_gates", "event_name"} {
				if strings.Contains(cond, term) {
					bad = append(bad, fmt.Sprintf("job %q is PR tier but its `if:` tests %s (if: %s); a PR-tier "+
						"job runs on every event, and %s fails it when skipped", j, term, cond, gateJobName))
				}
			}
		case "code":
			if !strings.Contains(cond, "needs.preflight.outputs.docs_only != 'true'") || !strings.Contains(cond, verdictRun) {
				bad = append(bad, fmt.Sprintf("job %q is tagged code but its `if:` (%s) does not skip it on a "+
					"docs-only pull request and on any verdict but run", j, cond))
			}
		case "scoped":
			if !strings.Contains(cond, "needs.preflight.outputs.lint_gates != 'false'") || !strings.Contains(cond, verdictRun) {
				bad = append(bad, fmt.Sprintf("job %q is tagged scoped but its `if:` (%s) is not the lint-gates scope", j, cond))
			}
		case "full":
			if !strings.Contains(cond, fullTierIf) {
				bad = append(bad, fmt.Sprintf("job %q is tagged full in %s but its `if:` lacks %s", j, gateJobName, fullTierIf))
			}
		case "nightly":
			if !strings.Contains(cond, "(github.event_name == 'schedule' || github.event_name == 'workflow_dispatch')") {
				bad = append(bad, fmt.Sprintf("job %q is tagged nightly but its `if:` (%s) is not schedule and dispatch only", j, cond))
			}
		case "diff":
			if !strings.Contains(cond, "github.event_name == 'pull_request'") {
				bad = append(bad, fmt.Sprintf("job %q is tagged diff but its `if:` (%s) does not run it on pull_request only", j, cond))
			}
		default:
			bad = append(bad, fmt.Sprintf("job %q's check line in %s has class %q; want pr, code, scoped, full, nightly or diff",
				j, gateJobName, tiers[j]))
		}
	}
	return bad
}

// TestCIIgnoresLabelChanges pins ci.yml's pull_request types without
// `labeled` (#1445). Gitea maps every label add and remove to `labeled`, so
// with it each code-review or task:* change starts a run that cancels the
// PR's run in flight.
func TestCIIgnoresLabelChanges(t *testing.T) {
	body := readFile(t, ciWorkflowPath)
	// The ci-template's pull_request trigger lists its types, with no
	// `labeled`, so a label change starts no run. v1.35.3 added
	// `ready_for_review`, so a draft marked ready gets its run.
	const trigger = "\n  pull_request:\n    branches: [main]\n"
	const types = "\n    types: [opened, synchronize, reopened, ready_for_review]\n"
	if !strings.Contains(body, trigger) || !strings.Contains(body, types) {
		t.Errorf("ci.yml's pull_request trigger is not the ci-template's:%s%s", trigger, types)
	}
	// v1.64: the merge queue's trigger, after the pull_request types.
	const mergeGroup = "\n  merge_group:\n    types: [checks_requested]\n"
	if i, j := strings.Index(body, types), strings.Index(body, mergeGroup); j < 0 || strings.Count(body, mergeGroup) != 1 {
		t.Errorf("ci.yml's on: lacks the ci-template's merge_group trigger, once:%s", mergeGroup)
	} else if i < 0 || j < i {
		t.Errorf("ci.yml's merge_group trigger is not after the pull_request types")
	}
	if regexp.MustCompile(`(?m)^\s*types:.*\blabeled\b`).MatchString(body) {
		t.Errorf("ci.yml's triggers carry `labeled`; a label change must not start CI")
	}
}

// TestPullRequestWorkflowsCancelSupersededRuns asserts that every workflow
// triggered on `pull_request` cancels its superseded runs through a ref-keyed
// group (devops.md §9b). The ref keeps one pull request from cancelling
// another. `pull_request_target` is out of scope: its github.ref is the base
// branch, so a ref-keyed group there would span every pull request.
// cancelsInProgress matches a concurrency key, not a comment, that cancels
// in-progress runs.
var cancelsInProgress = regexp.MustCompile(`(?m)^\s*cancel-in-progress:\s*true\s*$`)

// mainRunKey is the group-key term that gives each main commit of the other
// workflows its own group, so a literal cancel-in-progress never cancels a
// main run. ci.yml's ci-template v1.61 group gives a push to main its own
// group, main-push-{sha} (ciMainPushKey), so no push run cancels another; a
// workflow_dispatch run on main keeps main-{event} (ciMainRunKey), and a
// schedule run keeps schedule-{repository}.
const (
	mainRunKey    = "github.ref == 'refs/heads/main' && github.sha"
	ciMainPushKey = "github.ref == 'refs/heads/main' && github.event_name == 'push' && format('main-push-{0}', github.sha)"
	ciMainRunKey  = "github.ref == 'refs/heads/main' && format('main-{0}', github.event_name)"
	// ciCancelInProgress is ci.yml's cancel-in-progress since ci-template
	// v1.81: true on a pull request only, so a superseded pull request run is
	// cancelled and a push, merge_group or schedule run never is. v1.80's
	// literal true is refused in ci.yml.
	ciCancelInProgress = "${{ github.event_name != 'push' && github.event_name != 'merge_group' && github.event_name != 'schedule' }}"
	// ciConcurrencyBlock is ci.yml's canonical block: the v1.61 group (one
	// per push to main, one per other main event, one per schedule
	// repository, one per other ref) and v1.81's cancel-in-progress.
	ciConcurrencyBlock = "concurrency:\n" +
		"  group: ${{ github.workflow }}-${{ github.event_name == 'schedule' && format('schedule-{0}', github.repository) || " + ciMainPushKey + " || " + ciMainRunKey + " || github.ref }}\n" +
		"  cancel-in-progress: " + ciCancelInProgress + "\n"
)

// ciConcurrencyProblems checks ci.yml's text for ciConcurrencyBlock and the
// v1.61 order of its main keys.
func ciConcurrencyProblems(body string) []string {
	var bad []string
	if !strings.Contains(body, "\n"+ciConcurrencyBlock) {
		bad = append(bad, fmt.Sprintf("%s lacks the ci-template's (v1.61 group, v1.81 cancel-in-progress) concurrency block:\n%s", ciWorkflowPath, ciConcurrencyBlock))
	}
	if _, rest, ok := strings.Cut(body, "\nconcurrency:\n"); ok {
		group, _, _ := strings.Cut(rest, "\n")
		push, event := strings.Index(group, ciMainPushKey), strings.Index(group, ciMainRunKey)
		if push < 0 || event < 0 || push >= event {
			bad = append(bad, fmt.Sprintf("%s's main concurrency group must give a push to main main-push-{sha} before main-{event} (ci-template v1.61): %s", ciWorkflowPath, group))
		}
	}
	return bad
}

// TestCIConcurrency_RefusesWhatItMustRefuse: ci.yml's v1.81 cancel is the
// one accepted; v1.80's literal true, which cancels a merge_group or
// schedule run, and any expression that drops an event are refused.
func TestCIConcurrency_RefusesWhatItMustRefuse(t *testing.T) {
	src := readFile(t, ciWorkflowPath)
	if p := ciConcurrencyProblems(src); len(p) != 0 {
		t.Fatalf("ci.yml itself has problems: %v", p)
	}
	const cancel = "  cancel-in-progress: " + ciCancelInProgress + "\n"
	for _, c := range []struct{ name, new string }{
		{"v1.80 literal true", "  cancel-in-progress: true\n"},
		{"cancels a schedule run", "  cancel-in-progress: ${{ github.event_name != 'push' && github.event_name != 'merge_group' }}\n"},
		{"cancels a merge_group run", "  cancel-in-progress: ${{ github.event_name != 'push' && github.event_name != 'schedule' }}\n"},
		{"cancels a push run", "  cancel-in-progress: ${{ github.event_name != 'merge_group' && github.event_name != 'schedule' }}\n"},
		{"never cancels", "  cancel-in-progress: false\n"},
	} {
		t.Run(c.name, func(t *testing.T) {
			if strings.Count(src, cancel) != 1 {
				t.Fatalf("ci.yml holds %q %d times, want once; update this case", cancel, strings.Count(src, cancel))
			}
			if p := ciConcurrencyProblems(strings.Replace(src, cancel, c.new, 1)); len(p) == 0 {
				t.Fatal("no problem; want a refusal")
			}
		})
	}
}

func TestPullRequestWorkflowsCancelSupersededRuns(t *testing.T) {
	// The DS-3161 block: Gitea does not evaluate an expression in
	// cancel-in-progress, so it is a literal true. A PR ref shares one group,
	// so its newer run cancels the older; a main commit has a group of its own.
	const want = "concurrency:\n" +
		"  group: ${{ github.workflow }}-${{ github.ref }}-${{ " + mainRunKey + " || 'latest' }}\n" +
		"  cancel-in-progress: true\n"
	for _, path := range workflowFiles(t) {
		body := readFile(t, path)
		if path == ciWorkflowPath {
			// ci.yml carries ciConcurrencyBlock (ci-template v1.61 group,
			// v1.81 cancel-in-progress).
			for _, p := range ciConcurrencyProblems(body) {
				t.Error(p)
			}
			continue
		}
		if strings.Contains(body, "\n  push:\n") && cancelsInProgress.MatchString(body) && !strings.Contains(body, mainRunKey) {
			t.Errorf("%s runs on push and sets `cancel-in-progress: true` without a per-commit main group, which cancels main runs", path)
		}
		if !strings.Contains(body, "\n  pull_request:\n") {
			continue
		}
		if !strings.Contains(body, "\n"+want) {
			t.Errorf("%s runs on pull_request but lacks the concurrency block:\n%s", path, want)
		}
	}
}

// TestMakeBuildHonoursGoBuildTags proves that the ci-template's GO_BUILD_TAGS,
// which the workflow passes to make build, reaches every go build line on top
// of the repository's own tags, and that an empty value adds nothing (#1580).
func TestMakeBuildHonoursGoBuildTags(t *testing.T) {
	probes := []string{"gobuildtagsprobea", "gobuildtagsprobeb"}
	cases := []struct {
		name string
		arg  string
		want bool
	}{
		{name: "space separated list", arg: "GO_BUILD_TAGS=" + strings.Join(probes, " "), want: true},
		{name: "empty", arg: "GO_BUILD_TAGS=", want: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			for _, tags := range makeBuildTagSets(t, tc.arg) {
				if !tags["gms_pure_go"] {
					t.Errorf("go build line lost the repository tag gms_pure_go: %v", tags)
				}
				for _, probe := range probes {
					if tags[probe] != tc.want {
						t.Errorf("%s: tag %s present=%v, want %v", tc.arg, probe, tags[probe], tc.want)
					}
				}
			}
		})
	}
}

// makeBuildTagSets dry-runs make build with arg and returns the -tags set of
// every go build line it prints. It fails the test when there is none.
func makeBuildTagSets(t *testing.T, arg string) []map[string]bool {
	t.Helper()
	out, err := exec.Command("make", "-n", "--no-print-directory", "-C", repoRoot, "build", arg).CombinedOutput()
	if err != nil {
		t.Fatalf("make -n build %s: %v\n%s", arg, err, out)
	}
	var sets []map[string]bool
	for _, line := range strings.Split(string(out), "\n") {
		if !strings.Contains(line, "go build ") {
			continue
		}
		_, rest, found := strings.Cut(line, "-tags '")
		if !found {
			t.Errorf("go build line carries no -tags: %s", line)
			continue
		}
		list, _, _ := strings.Cut(rest, "'")
		set := map[string]bool{}
		for _, tag := range strings.FieldsFunc(list, func(r rune) bool { return r == ' ' || r == ',' }) {
			set[tag] = true
		}
		sets = append(sets, set)
	}
	if len(sets) == 0 {
		t.Fatalf("make -n build %s printed no go build line:\n%s", arg, out)
	}
	return sets
}

// makeRepoTagLines dry-runs make target with arg and returns every printed
// line carrying the repository tag hashicorpmetrics. It fails the test when
// there is none.
// stageInvocation is one tool invocation in a CI stage's recipe that must
// build with the repository tags. cmd finds the invocation whether or not it
// still carries its tag argument, so an invocation that loses that argument
// is reported, not skipped; tags captures the invocation's own tag list.
type stageInvocation struct {
	role  string
	count int
	cmd   *regexp.Regexp
	tags  *regexp.Regexp
}

var (
	singleQuotedTags = regexp.MustCompile(`\s-tags '([^']*)'`)
	golangciTags     = regexp.MustCompile(`\s--build-tags '([^']*)'`)
	gosecTags        = regexp.MustCompile(`\s-tags "\$\(echo '([^']*)'`)
	secureTags       = regexp.MustCompile(`secure-analyzer\.sh \S+ '([^']*)'`)
	selfTestTags     = regexp.MustCompile(`SECURE_ANALYZER_SELFTEST_TAGS='([^']*)'`)
)

// stageInvocations lists, per make target a CI stage runs, every invocation
// that builds with the repository tags. Targets run in this order.
var stageInvocations = []struct {
	target      string
	invocations []stageInvocation
}{
	{target: "coverage", invocations: []stageInvocation{
		{role: "package discovery go list", count: 1, cmd: regexp.MustCompile(`^pkgs=\$\(go list .*\./pkg/\.\.\. \./cmd/\.\.\.( \./internal/\.\.\.)?\)`), tags: singleQuotedTags},
		{role: "coverage go test", count: 1, cmd: regexp.MustCompile(`\bgo test -race .*-coverprofile=`), tags: singleQuotedTags},
		{role: "tag-pass go test", count: 3, cmd: regexp.MustCompile(`^GOMAXPROCS=[0-9]+ go test -p [0-9]+ -parallel [0-9]+ .*\./pkg/\.\.\. \./cmd/\.\.\.( \./internal/\.\.\.)?$`), tags: singleQuotedTags},
		{role: "tooling go test", count: 1, cmd: regexp.MustCompile(`^GOMAXPROCS=[0-9]+ go test -p [0-9]+ -parallel [0-9]+ .*\./scripts/\.\.\. \./test/buildgates/\.\.\.$`), tags: singleQuotedTags},
	}},
	// The CI unit-passes tag legs (#3001): the package filter and the
	// filtered go test both take the leg's tag set.
	{target: "unit-pass-minimal", invocations: []stageInvocation{
		{role: "tag-pass package filter", count: 1, cmd: regexp.MustCompile(`go run \./scripts/tagpasspkgs `), tags: singleQuotedTags},
		{role: "tag-pass go test", count: 1, cmd: regexp.MustCompile(`^else GOMAXPROCS=[0-9]+ go test -p [0-9]+ -parallel [0-9]+ .*\$pkgs$`), tags: singleQuotedTags},
	}},
	{target: "unit-pass-standard", invocations: []stageInvocation{
		{role: "tag-pass package filter", count: 1, cmd: regexp.MustCompile(`go run \./scripts/tagpasspkgs `), tags: singleQuotedTags},
		{role: "tag-pass go test", count: 1, cmd: regexp.MustCompile(`^else GOMAXPROCS=[0-9]+ go test -p [0-9]+ -parallel [0-9]+ .*\$pkgs$`), tags: singleQuotedTags},
	}},
	{target: "unit-pass-lean", invocations: []stageInvocation{
		{role: "tag-pass package filter", count: 1, cmd: regexp.MustCompile(`go run \./scripts/tagpasspkgs `), tags: singleQuotedTags},
		{role: "tag-pass go test", count: 1, cmd: regexp.MustCompile(`^else GOMAXPROCS=[0-9]+ go test -p [0-9]+ -parallel [0-9]+ .*\$pkgs$`), tags: singleQuotedTags},
	}},
	{target: "lint", invocations: []stageInvocation{
		{role: "go vet integration tree", count: 1, cmd: regexp.MustCompile(`^go vet .*\./test/\.\.\.$`), tags: singleQuotedTags},
		{role: "go vet integration-tagged", count: 1, cmd: regexp.MustCompile(`^go vet .*\$scope$`), tags: singleQuotedTags},
		{role: "go vet hardware unit", count: 1, cmd: regexp.MustCompile(`^go vet .*\$unit `), tags: singleQuotedTags},
		{role: "go vet hardware integration", count: 1, cmd: regexp.MustCompile(`^go vet .*\$integ$`), tags: singleQuotedTags},
		{role: "secure-analyzer maximal", count: 1, cmd: regexp.MustCompile(`secure-analyzer\.sh maximal `), tags: secureTags},
		{role: "secure-analyzer standard", count: 1, cmd: regexp.MustCompile(`secure-analyzer\.sh standard `), tags: secureTags},
		{role: "secure-analyzer lean", count: 1, cmd: regexp.MustCompile(`secure-analyzer\.sh lean `), tags: secureTags},
		{role: "secure-analyzer minimal", count: 1, cmd: regexp.MustCompile(`secure-analyzer\.sh minimal `), tags: secureTags},
		{role: "secure-analyzer desktop", count: 1, cmd: regexp.MustCompile(`secure-analyzer\.sh desktop `), tags: secureTags},
		{role: "secure-analyzer integration-test", count: 1, cmd: regexp.MustCompile(`secure-analyzer\.sh integration-test `), tags: secureTags},
		{role: "secure-analyzer integration-tagged", count: 1, cmd: regexp.MustCompile(`secure-analyzer\.sh integration-tagged `), tags: secureTags},
		{role: "secure-analyzer hardware-unit", count: 1, cmd: regexp.MustCompile(`secure-analyzer\.sh hardware-unit `), tags: secureTags},
		{role: "secure-analyzer hardware-integration", count: 1, cmd: regexp.MustCompile(`secure-analyzer\.sh hardware-integration `), tags: secureTags},
		{role: "secure-analyzer self-test", count: 1, cmd: regexp.MustCompile(`scripts/secure-analyzer_test\.sh `), tags: selfTestTags},
		{role: "golangci-lint run", count: 1, cmd: regexp.MustCompile(`golangci-lint run `), tags: golangciTags},
	}},
	{target: "gosec", invocations: []stageInvocation{
		{role: "gosec scan", count: 1, cmd: regexp.MustCompile(`^\$GOSEC_BIN `), tags: gosecTags},
	}},
}

// makeDryRun prints target's commands from makefile without running them.
// TEST_CHECKS is emptied: those checks run scripts even under -n and carry
// none of the invocations stageInvocations names. MAKE carries makefile into
// the recursive makes, so a scratch copy reaches their recipes too.
func makeDryRun(t *testing.T, makefile, target, arg string) string {
	t.Helper()
	makefile, err := filepath.Abs(makefile)
	if err != nil {
		t.Fatalf("resolve %s: %v", makefile, err)
	}
	out, err := exec.Command("make", "-n", "--no-print-directory", "-C", repoRoot, "-f", makefile, target, arg, "TEST_CHECKS=", "MAKE=make -f "+makefile).CombinedOutput()
	if err != nil {
		t.Fatalf("make -n %s %s: %v\n%s", target, arg, err, out)
	}
	return string(out)
}

// shellCommands splits make -n output into simple commands: continuation
// lines are joined and the result is cut at newlines and semicolons, so each
// command holds one tool invocation and the arguments it was given.
func shellCommands(out string) []string {
	joined := strings.ReplaceAll(out, "\\\n", " ")
	var commands []string
	for _, line := range strings.Split(joined, "\n") {
		for _, command := range strings.Split(line, ";") {
			if command = strings.TrimSpace(command); command != "" {
				commands = append(commands, command)
			}
		}
	}
	return commands
}

// stageTagFindings checks every invocation of target in out. Each one must be
// present count times and its own tag list must hold every probe (want) or
// none of them (!want); a finding names the target and the invocation's role.
func stageTagFindings(target string, invocations []stageInvocation, out string, probes []string, want bool) []string {
	commands := shellCommands(out)
	var findings []string
	for _, inv := range invocations {
		found := 0
		for _, command := range commands {
			if !inv.cmd.MatchString(command) {
				continue
			}
			found++
			match := inv.tags.FindStringSubmatch(command)
			if match == nil {
				findings = append(findings, target+" "+inv.role+": no tag argument in "+command)
				continue
			}
			tags := strings.FieldsFunc(match[1], func(r rune) bool { return r == ' ' || r == ',' })
			for _, probe := range probes {
				if slices.Contains(tags, probe) != want {
					findings = append(findings, target+" "+inv.role+": tag list "+match[1]+" carries probe "+probe+" = "+strconv.FormatBool(!want)+", want "+strconv.FormatBool(want))
				}
			}
		}
		if found != inv.count {
			findings = append(findings, target+" "+inv.role+": found "+strconv.Itoa(found)+" invocations, want "+strconv.Itoa(inv.count))
		}
	}
	return findings
}

// TestMakeStagesHonourGoBuildTags proves the ci-template v1.21 contract for the
// non-build stages: a GO_BUILD_TAGS value passed as a make variable reaches the
// go build/go test invocations of make coverage, lint and gosec (#1580).
func TestMakeStagesHonourGoBuildTags(t *testing.T) {
	probes := []string{"gobuildtagsprobea", "gobuildtagsprobeb"}
	cases := []struct {
		name string
		arg  string
		want bool
	}{
		{name: "space separated list", arg: "GO_BUILD_TAGS=" + strings.Join(probes, " "), want: true},
		{name: "empty", arg: "GO_BUILD_TAGS=", want: false},
	}
	for _, stage := range stageInvocations {
		for _, tc := range cases {
			t.Run(stage.target+"/"+tc.name, func(t *testing.T) {
				t.Parallel()
				out := makeDryRun(t, makefilePath, stage.target, tc.arg)
				for _, finding := range stageTagFindings(stage.target, stage.invocations, out, probes, tc.want) {
					t.Error(finding)
				}
			})
		}
	}
}

// TestMakeStageTagCheckCatchesALostTagArgument deletes one invocation's tag
// argument from a copy of the Makefile and requires the check to name it.
func TestMakeStageTagCheckCatchesALostTagArgument(t *testing.T) {
	makefile := readFile(t, makefilePath)
	probes := []string{"gobuildtagsprobea"}
	cases := []struct {
		target string
		role   string
		from   string
		to     string
	}{
		{target: "coverage", role: "package discovery go list", from: "$(call go_packages,-tags '$(TEST_TAGS)' $(COVER_PKGS),", to: "$(call go_packages,$(COVER_PKGS),"},
		{target: "coverage", role: "coverage go test", from: "-timeout=$(RACE_TIMEOUT) -tags '$(TEST_TAGS)' -coverprofile=", to: "-timeout=$(RACE_TIMEOUT) -coverprofile="},
		{target: "coverage", role: "tag-pass go test", from: "$(TEST_CPU_FLAGS) -tags '$(MINIMAL_TEST_TAGS)' -timeout=$(TAG_PASS_TIMEOUT)", to: "$(TEST_CPU_FLAGS) -timeout=$(TAG_PASS_TIMEOUT)"},
		{target: "coverage", role: "tooling go test", from: "$(TEST_CPU_FLAGS) -tags '$(TEST_TAGS)' -timeout=10m ./scripts/...", to: "$(TEST_CPU_FLAGS) -timeout=10m ./scripts/..."},
		{target: "unit-pass-minimal", role: "tag-pass package filter", from: "-tags '$(1)' $(COVER_PKGS)", to: "$(COVER_PKGS)"},
		{target: "unit-pass-minimal", role: "tag-pass go test", from: "-timeout=$(TAG_PASS_TIMEOUT) -tags '$(MINIMAL_TEST_TAGS)' $$pkgs", to: "-timeout=$(TAG_PASS_TIMEOUT) $$pkgs"},
		{target: "unit-pass-standard", role: "tag-pass go test", from: "-timeout=$(TAG_PASS_TIMEOUT) -tags '$(STANDARD_TEST_TAGS)' $$pkgs", to: "-timeout=$(TAG_PASS_TIMEOUT) $$pkgs"},
		{target: "unit-pass-lean", role: "tag-pass go test", from: "-timeout=$(TAG_PASS_TIMEOUT) -tags '$(LEAN_TEST_TAGS)' $$pkgs", to: "-timeout=$(TAG_PASS_TIMEOUT) $$pkgs"},
		{target: "lint", role: "go vet integration tree", from: "vet -tags '$(INTEGRATION_VET_TAGS)' ./test/...", to: "vet ./test/..."},
		{target: "lint", role: "go vet integration-tagged", from: "vet -tags '$(INTEGRATION_VET_TAGS)' $$scope", to: "vet $$scope"},
		{target: "lint", role: "go vet hardware unit", from: "vet -tags '$(TEST_TAGS) $(HARDWARE_VET_TAGS)' $$unit", to: "vet $$unit"},
		{target: "lint", role: "go vet hardware integration", from: "vet -tags '$(INTEGRATION_VET_TAGS) $(HARDWARE_VET_TAGS)' $$integ", to: "vet $$integ"},
		{target: "lint", role: "secure-analyzer maximal", from: "secure-analyzer.sh $* '$(SECURE_ANALYZER_TAGS_$*)' ", to: "secure-analyzer.sh $* "},
		{target: "lint", role: "secure-analyzer integration-test", from: "secure-analyzer.sh integration-test '$(INTEGRATION_VET_TAGS)' ", to: "secure-analyzer.sh integration-test "},
		{target: "lint", role: "secure-analyzer integration-tagged", from: "secure-analyzer.sh integration-tagged '$(INTEGRATION_VET_TAGS)' ", to: "secure-analyzer.sh integration-tagged "},
		{target: "lint", role: "secure-analyzer hardware-unit", from: "secure-analyzer.sh hardware-unit '$(TEST_TAGS) $(HARDWARE_VET_TAGS)' ", to: "secure-analyzer.sh hardware-unit "},
		{target: "lint", role: "secure-analyzer hardware-integration", from: "secure-analyzer.sh hardware-integration '$(INTEGRATION_VET_TAGS) $(HARDWARE_VET_TAGS)' ", to: "secure-analyzer.sh hardware-integration "},
		{target: "lint", role: "secure-analyzer self-test", from: "SECURE_ANALYZER_SELFTEST_TAGS='$(TEST_TAGS)' ", to: ""},
		{target: "lint", role: "golangci-lint run", from: "--build-tags '$(LINT_BUILD_TAGS)' ", to: ""},
		{target: "gosec", role: "gosec scan", from: "-tags \"$$(echo '$(LINT_BUILD_TAGS)' | tr ' ' ',')\" ", to: ""},
	}
	invocations := map[string][]stageInvocation{}
	for _, stage := range stageInvocations {
		invocations[stage.target] = stage.invocations
	}
	for _, tc := range cases {
		t.Run(tc.target+"/"+tc.role, func(t *testing.T) {
			t.Parallel()
			if strings.Count(makefile, tc.from) != 1 {
				t.Fatalf("Makefile holds %q %d times, want once", tc.from, strings.Count(makefile, tc.from))
			}
			scratch := filepath.Join(t.TempDir(), "Makefile")
			if err := os.WriteFile(scratch, []byte(strings.Replace(makefile, tc.from, tc.to, 1)), 0o600); err != nil {
				t.Fatalf("write scratch Makefile: %v", err)
			}
			out := makeDryRun(t, scratch, tc.target, "GO_BUILD_TAGS="+probes[0])
			want := tc.target + " " + tc.role + ": no tag argument"
			findings := stageTagFindings(tc.target, invocations[tc.target], out, probes, true)
			if !slices.ContainsFunc(findings, func(f string) bool { return strings.HasPrefix(f, want) }) {
				t.Errorf("deleting %q: findings %q do not report %q", tc.from, findings, want)
			}
		})
	}
}

// scheduleExempt names the workflows that may carry a `schedule:` trigger.
// worker-image.yml keeps its nightly build and publish of the worker image, an
// owner exception (owner
// ruling 2026-10-15, go-quicbaas#1385).
// nightly.yml runs on a daily schedule at 04:05 UTC by the owner order of
// 2026-11-22, which supersedes the 2026-10-11 rule for that workflow only.
// scans.yml runs the security scans nightly on main (ci-template v1.80,
// #3009): they read advisory databases and the module proxy, so they are off
// the pull request pipeline.
var scheduleExempt = map[string]bool{"worker-image.yml": true, "nightly.yml": true, "scans.yml": true}

// TestNoWorkflowRunsOnASchedule pins the owner ruling of 2026-10-11: the
// coordinator dispatches the nightly full tier, no workflow schedules itself,
// except the ones scheduleExempt names.
func TestNoWorkflowRunsOnASchedule(t *testing.T) {
	scheduleRe := regexp.MustCompile(`(?m)^  schedule:`)
	for _, path := range workflowFiles(t) {
		if scheduleExempt[filepath.Base(path)] {
			continue
		}
		if scheduleRe.MatchString(readFile(t, path)) {
			t.Errorf("%s carries a `schedule:` trigger; dispatch it instead", path)
		}
	}
}

// workflowFiles returns every workflow file, failing when there are none so
// the loops above cannot pass over an empty set.
func workflowFiles(t *testing.T) []string {
	t.Helper()
	paths, err := filepath.Glob(filepath.Join(workflowsDir, "*.yml"))
	if err != nil {
		t.Fatalf("glob %s: %v", workflowsDir, err)
	}
	if len(paths) < 2 {
		t.Fatalf("found %d workflows in %s; discovery has broken", len(paths), workflowsDir)
	}
	return paths
}

// missing returns the elements of want that are absent from got.
func missing(want, got []string) []string {
	have := make(map[string]bool, len(got))
	for _, g := range got {
		have[g] = true
	}
	var out []string
	for _, w := range want {
		if !have[w] {
			out = append(out, w)
		}
	}
	return out
}
