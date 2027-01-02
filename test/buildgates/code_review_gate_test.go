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
	"context"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"gopkg.in/yaml.v3"
)

var codeReviewWorkflowPath = filepath.Join(repoRoot, ".github", "workflows", "code-review.yml")

const (
	codexGateName = "Code Review (codex)"
	gateStepName  = "Require a Codex approval of the head, or a no-review change"
	gateGroup     = "${{ format('code-review-gate-{0}-{1}', github.event.pull_request.number, github.event.pull_request.head.sha) }}"
	gateHeadSHA   = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	gateBaseSHA   = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	gateRunID     = 77
	gateReviewer  = "codex-reviewer[bot]"
	// A row branch in this repository: code there is reviewed (ROW_BRANCH).
	gateHeadRef = "row/7-gate"
	// gateNameExpr and gateIfExpr are the gate's name and if as the
	// workflow's folded scalars read. v5.12.9: they are its draft clause,
	// so a skipped (draft) gate never posts the required context.
	// v5.13.0: on GitHub a fork head only (the review job carries the name
	// for a head in this repository); v5.14.0: never on merge_group (the
	// queue job carries it there). v5.15.2: on every `unlabeled` event too
	// (v5.14.7 skipped every removal but `needs-owner`, so the newest suite
	// lost the required check). The name's condition is the if's without
	// always(). v5.20.0 (B2): and on the Claude route, where this gate
	// carries the required check.
	// v5.20.5: the gate also carries every GitHub event that is not a round or carry; the review job runs only on one.
	// v5.26.0: on GitHub `opened` and `reopened` are round events, as `synchronize` is.
	gateCond     = "github.event_name != 'merge_group' && github.event.pull_request.draft != true && (github.server_url != 'https://github.com' || github.event.pull_request.head.repo.full_name != github.repository || needs.runner.outputs.route == 'claude' || !(github.event.action == 'ready_for_review' || github.event.action == 'synchronize' || github.event.action == 'opened' || github.event.action == 'reopened' || (github.event.action == 'labeled' && github.event.label.name == 'code-review') || (github.event.action == 'unlabeled' && github.event.label.name == 'needs-owner')))"
	gateNameExpr = "${{ " + gateCond + " && '" + codexGateName + "' || 'Code Review (not requested)' }}"
	gateIfExpr   = "always() && " + gateCond
	// reviewNameExpr is the review job's name (v5.13.0): the required name
	// on GitHub for a non-draft head in this repository, the complement of
	// the gate's there; reviewIfPrefix makes that job run on every such
	// event that is not cancelled. v5.15.2: every `unlabeled` event too, in
	// both (only the guard step's if keeps v5.14.7's removal clause).
	// v5.19.0: both only while the probe does not read the codex runner
	// absent; v5.20.0: only off the Claude route (the runner job's route,
	// chosen or the runner absent), where the gate carries the name.
	reviewNameExpr = "${{ github.server_url == 'https://github.com' && github.event.pull_request.draft != true && github.event.pull_request.head.repo.full_name == github.repository && needs.runner.outputs.route != 'claude' && (github.event.action == 'ready_for_review' || github.event.action == 'synchronize' || github.event.action == 'opened' || github.event.action == 'reopened' || (github.event.action == 'labeled' && github.event.label.name == 'code-review') || (github.event.action == 'unlabeled' && github.event.label.name == 'needs-owner')) && '" + codexGateName + "' || 'Codex review' }}"
	reviewIfPrefix = "!cancelled() && github.event.pull_request.draft != true && github.event.pull_request.head.repo.full_name == github.repository && (needs.runner.outputs.route != 'claude' || (needs.scope.outputs.code == 'false' && needs.runner.outputs.codex_runner != 'absent')) && (github.server_url != 'https://github.com' || github.event.action == 'ready_for_review' || github.event.action == 'synchronize' || github.event.action == 'opened' || github.event.action == 'reopened' || (github.event.action == 'labeled' && github.event.label.name == 'code-review') || (github.event.action == 'unlabeled' && github.event.label.name == 'needs-owner')) && (github.server_url == 'https://github.com' || "
	// queueNameExpr and queueIf are the queue job's (v5.14.0): the required
	// name on merge_group alone, and the job runs exactly then.
	queueNameExpr = "${{ github.event_name == 'merge_group' && '" + codexGateName + "' || 'Code Review (merge queue only)' }}"
	queueIf       = "github.event_name == 'merge_group'"
	// norunnerCond is the norunner job's condition: on GitHub, not
	// merge_group, a non-draft head in this repository, on the Claude route
	// (v5.20.0; v5.19.0 read the codex runner absent). Since v5.20.0 the
	// job starts the Claude review and never carries the required name
	// (the gate does on that route), so its name is the literal
	// norunnerName.
	norunnerCond   = "github.server_url == 'https://github.com' && github.event_name != 'merge_group' && github.event.pull_request.draft != true && github.event.pull_request.head.repo.full_name == github.repository && needs.runner.outputs.route == 'claude'"
	norunnerName   = "Code Review (claude route)"
	norunnerIfExpr = "!cancelled() && " + norunnerCond
)

// workflowJobs parses a workflow and returns its `jobs` mapping.
func workflowJobs(body []byte) (*yaml.Node, error) {
	var doc yaml.Node
	if err := yaml.Unmarshal(body, &doc); err != nil {
		return nil, err
	}
	if len(doc.Content) == 0 {
		return nil, errors.New("empty workflow")
	}
	jobs := mapValue(doc.Content[0], "jobs")
	if jobs == nil || jobs.Kind != yaml.MappingNode {
		return nil, errors.New("workflow has no jobs mapping")
	}
	return jobs, nil
}

// gateStep returns the run text of the gate job's approval step and the env
// it runs with: the workflow's env, then the gate job's over it. A value
// that is an expression is left out; the caller sets those.
func gateStep(t *testing.T) (string, map[string]string) {
	t.Helper()
	body := []byte(readFile(t, codeReviewWorkflowPath))
	jobs, err := workflowJobs(body)
	if err != nil {
		t.Fatalf("parse %s: %v", codeReviewWorkflowPath, err)
	}
	gate := mapValue(jobs, "gate")
	if gate == nil {
		t.Fatal("code-review.yml has no gate job")
	}
	// The step reads the workflow's env (NON_CODE_PATHS, ROW_BRANCH,
	// FIX_BRANCH, TRUSTED_PR) as well as the gate job's own.
	var root yaml.Node
	if err := yaml.Unmarshal([]byte(readFile(t, codeReviewWorkflowPath)), &root); err != nil || len(root.Content) == 0 {
		t.Fatalf("parse %s: %v", codeReviewWorkflowPath, err)
	}
	env := map[string]string{}
	for _, e := range []*yaml.Node{mapValue(root.Content[0], "env"), mapValue(gate, "env")} {
		if e == nil {
			continue
		}
		for i := 0; i+1 < len(e.Content); i += 2 {
			if v := e.Content[i+1].Value; !strings.Contains(v, "${{") {
				env[e.Content[i].Value] = v
			}
		}
	}
	steps := mapValue(gate, "steps")
	if steps == nil {
		t.Fatal("gate job has no steps")
	}
	for _, s := range steps.Content {
		if n := mapValue(s, "name"); n != nil && n.Value == gateStepName {
			run := mapValue(s, "run")
			if run == nil || run.Value == "" {
				t.Fatalf("gate step %q has no run text", gateStepName)
			}
			return run.Value, env
		}
	}
	t.Fatalf("gate job has no step %q", gateStepName)
	return "", nil
}

// gateTwin is another run of the workflow on the head.
type gateTwin struct {
	id           int
	runStatus    string // the status the runs listing files it under
	reviewStatus string // the status of its `Codex review` job
	title        string // its run-name, or "" for this PR's into main
}

// gateReview is one review by the reviewer on the head.
type gateReview struct {
	state     string
	at        string // submitted_at
	dismissed bool
}

// gateCase is the fake API's state for one gate run.
type gateCase struct {
	twins   []gateTwin
	review  string          // the reviewer's state on the head, or "" for none
	later   []gateReview    // reviews after review, in the listing's order
	baseRef string          // the live PR's base, or "" for main
	fail    map[string]bool // route -> answer HTTP 500
}

// gateResult is what one run of the gate step did.
type gateResult struct {
	code     int
	output   string
	slept    bool
	requests []string
	elapsed  time.Duration
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

// runGate runs the gate step's script from code-review.yml against a fake
// forge API.
func runGate(t *testing.T, tc gateCase) gateResult {
	t.Helper()
	for _, tool := range []string{"bash", "curl", "jq"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Fatalf("the gate step needs %s on PATH: %v", tool, err)
		}
	}
	script, env := gateStep(t)

	var mu sync.Mutex
	var requests []string
	title := fmt.Sprintf("Code Review: PR #7 into main at %s", gateHeadSHA)
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		requests = append(requests, r.URL.RequestURI())
		mu.Unlock()
		p, q := r.URL.Path, r.URL.Query()
		route := ""
		switch {
		case p == "/compare/"+gateBaseSHA+"..."+gateHeadSHA:
			route = "compare"
		case p == fmt.Sprintf("/actions/runs/%d", gateRunID):
			route = "run"
		case p == "/actions/workflows/5/runs":
			route = "runs"
		case strings.HasPrefix(p, "/actions/runs/") && strings.HasSuffix(p, "/jobs"):
			route = "jobs"
		case p == "/pulls/7":
			route = "pull"
		case p == "/pulls/7/reviews":
			route = "reviews"
		case p == "/pulls/7/files":
			route = "files"
		default:
			http.NotFound(w, r)
			return
		}
		if tc.fail[route] {
			http.Error(w, `{"message":"boom"}`, http.StatusInternalServerError)
			return
		}
		switch route {
		case "compare":
			writeJSON(w, map[string]any{"files": []map[string]any{{"filename": "pkg/x.go", "status": "modified"}}})
		case "run":
			writeJSON(w, map[string]any{"id": gateRunID, "workflow_id": 5})
		case "runs":
			st := q.Get("status")
			runs := []map[string]any{{"id": gateRunID, "name": title, "display_title": title, "status": st}}
			for _, tw := range tc.twins {
				if tw.runStatus == st {
					tt := tw.title
					if tt == "" {
						tt = title
					}
					runs = append(runs, map[string]any{"id": tw.id, "name": tt, "display_title": tt, "status": st})
				}
			}
			writeJSON(w, map[string]any{"total_count": len(runs), "workflow_runs": runs})
		case "jobs":
			id := strings.TrimSuffix(strings.TrimPrefix(p, "/actions/runs/"), "/jobs")
			review := "completed"
			for _, tw := range tc.twins {
				if fmt.Sprint(tw.id) == id {
					review = tw.reviewStatus
				}
			}
			writeJSON(w, map[string]any{"jobs": []map[string]any{
				{"name": "scope", "status": "completed", "conclusion": "success"},
				{"name": "Codex review", "status": review},
			}})
		case "pull":
			base := tc.baseRef
			if base == "" {
				base = "main"
			}
			writeJSON(w, map[string]any{
				"number":        7,
				"user":          map[string]any{"login": "go-quicbaas-agent[bot]"},
				"head":          map[string]any{"sha": gateHeadSHA, "ref": gateHeadRef, "repo": map[string]any{"full_name": "o/r"}},
				"base":          map[string]any{"sha": gateBaseSHA, "ref": base, "repo": map[string]any{"full_name": "o/r"}},
				"labels":        []map[string]any{{"name": "code-review"}},
				"changed_files": 1,
			})
		case "reviews":
			reviews := []map[string]any{}
			if q.Get("page") == "1" {
				all := tc.later
				if tc.review != "" {
					all = append([]gateReview{{state: tc.review, at: "2026-11-01T00:00:00Z"}}, all...)
				}
				for i, rv := range all {
					reviews = append(reviews, map[string]any{
						"id":           i + 1,
						"user":         map[string]any{"login": gateReviewer},
						"commit_id":    gateHeadSHA,
						"state":        rv.state,
						"submitted_at": rv.at,
						"dismissed":    rv.dismissed,
					})
				}
			}
			writeJSON(w, reviews)
		case "files":
			// v5.19.0 reads every changed path from the live PR's file
			// listing, counted against its changed_files: the compare's
			// one file, on the first page.
			files := []map[string]any{}
			if q.Get("page") == "1" {
				files = append(files, map[string]any{"filename": "pkg/x.go", "status": "modified"})
			}
			writeJSON(w, files)
		}
	}))
	defer srv.Close()

	dir := t.TempDir()
	bin := filepath.Join(dir, "bin")
	work := filepath.Join(dir, "work")
	for _, d := range []string{bin, work} {
		if err := os.Mkdir(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	marker := filepath.Join(dir, "slept")
	// The gate's curls are https-only (--proto '=https'), so the fake serves TLS.
	caFile := filepath.Join(dir, "ca.pem")
	if err := os.WriteFile(caFile, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw}), 0o600); err != nil {
		t.Fatal(err)
	}
	fakeSleep := fmt.Sprintf("#!/bin/sh\necho \"$*\" >> '%s'\nexit 99\n", marker)
	if err := os.WriteFile(filepath.Join(bin, "sleep"), []byte(fakeSleep), 0o755); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "bash", "-c", script)
	cmd.Dir = work
	// The workflow's own values first (NON_CODE_PATHS, ROW_BRANCH, ...);
	// the event's values below override them.
	cmd.Env = nil
	for k, v := range env {
		cmd.Env = append(cmd.Env, k+"="+v)
	}
	cmd.Env = append(cmd.Env,
		"PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"),
		"HOME="+dir,
		"FORGE=github",
		"REVIEWER="+gateReviewer,
		"REPO_API="+srv.URL,
		"CURL_CA_BUNDLE="+caFile,
		"GH_API_TOKEN=x",
		"PR_NUM=7",
		"EVENT_SHA="+gateHeadSHA,
		"BASE_SHA="+gateBaseSHA,
		"BASE_REF=main",
		// v5.19.0: the repository's default branch, whose
		// .github/sensitive-paths the step reads (the fake API has none: 404).
		"CR_DEFAULT_BRANCH=main",
		fmt.Sprintf("GITHUB_RUN_ID=%d", gateRunID),
		"HEAD_REF="+gateHeadRef,
		// The workflow's env above carries NON_CODE_PATHS, ROW_BRANCH,
		// FIX_BRANCH and TRUSTED_PR; no author is trusted here, so the
		// gate decides on the Codex review.
		"TRUSTED_AUTHORS=",
		"SCOPE_SKIP=false",
		"SCOPE_RESULT=success",
		"REVIEW_RESULT=skipped",
	)
	start := time.Now()
	out, err := cmd.CombinedOutput()
	res := gateResult{output: string(out), elapsed: time.Since(start)}
	if ctx.Err() != nil {
		t.Fatalf("the gate step ran past 60 s:\n%s", out)
	}
	var exitErr *exec.ExitError
	switch {
	case err == nil:
	case errors.As(err, &exitErr):
		res.code = exitErr.ExitCode()
	default:
		t.Fatalf("run the gate step: %v", err)
	}
	if _, err := os.Stat(marker); err == nil {
		res.slept = true
	}
	mu.Lock()
	res.requests = append([]string(nil), requests...)
	mu.Unlock()
	return res
}

func TestCodeReviewGateTwin(t *testing.T) {
	twinText := "runs in run 88"
	noApproval := "no " + gateReviewer + " approval"
	cases := map[string]struct {
		tc       gateCase
		wantCode int
		wantText string
		notText  string
	}{
		"queued twin, no review": {
			tc:       gateCase{twins: []gateTwin{{id: 88, runStatus: "queued", reviewStatus: "queued"}}},
			wantCode: 3, wantText: twinText,
		},
		"running twin, no review": {
			tc:       gateCase{twins: []gateTwin{{id: 88, runStatus: "in_progress", reviewStatus: "in_progress"}}},
			wantCode: 3, wantText: twinText,
		},
		"twin, changes requested": {
			tc: gateCase{
				twins:  []gateTwin{{id: 88, runStatus: "in_progress", reviewStatus: "in_progress"}},
				review: "CHANGES_REQUESTED",
			},
			wantCode: 3, wantText: twinText,
		},
		// v5.12.12 (ruling 1084): a twin reviewing the head is a requested
		// re-review, so an earlier approval does not pass here either.
		"twin, approved": {
			tc: gateCase{
				twins:  []gateTwin{{id: 88, runStatus: "queued", reviewStatus: "queued"}},
				review: "APPROVED",
			},
			wantCode: 3, wantText: twinText + "; that run's gate posts this head's check (verdict here: APPROVED",
		},
		"running twin, approved": {
			tc: gateCase{
				twins:  []gateTwin{{id: 88, runStatus: "in_progress", reviewStatus: "in_progress"}},
				review: "APPROVED",
			},
			wantCode: 3, wantText: twinText, notText: gateReviewer + " approved",
		},
		"run of another PR, approved": {
			tc: gateCase{
				twins:  []gateTwin{{id: 88, runStatus: "queued", reviewStatus: "queued", title: "Code Review: PR #8 into main at " + gateHeadSHA}},
				review: "APPROVED",
			},
			wantCode: 0, wantText: gateReviewer + " approved " + gateHeadSHA, notText: twinText,
		},
		"run into another base, approved": {
			tc: gateCase{
				twins:  []gateTwin{{id: 88, runStatus: "in_progress", reviewStatus: "in_progress", title: "Code Review: PR #7 into release at " + gateHeadSHA}},
				review: "APPROVED",
			},
			wantCode: 0, wantText: gateReviewer + " approved " + gateHeadSHA, notText: twinText,
		},
		"approved, then changes requested": {
			tc: gateCase{
				review: "APPROVED",
				later:  []gateReview{{state: "CHANGES_REQUESTED", at: "2026-11-02T00:00:00Z"}},
			},
			wantCode: 3, wantText: gateReviewer + " requested changes on " + gateHeadSHA,
		},
		"changes requested, then approved": {
			tc: gateCase{
				review: "CHANGES_REQUESTED",
				later:  []gateReview{{state: "APPROVED", at: "2026-11-02T00:00:00Z"}},
			},
			wantCode: 0, wantText: gateReviewer + " approved " + gateHeadSHA,
		},
		"approved, then a dismissed changes requested": {
			tc: gateCase{
				review: "APPROVED",
				later:  []gateReview{{state: "CHANGES_REQUESTED", at: "2026-11-02T00:00:00Z", dismissed: true}},
			},
			// code-review v5.16.0 (handbook suite case 22b): the
			// same login's later dismissed review revives no earlier approval.
			wantCode: 3, wantText: "no " + gateReviewer + " approval of " + gateHeadSHA, notText: gateReviewer + " approved",
		},
		"changes requested, then a dismissed approval": {
			tc: gateCase{
				review: "CHANGES_REQUESTED",
				later:  []gateReview{{state: "APPROVED", at: "2026-11-02T00:00:00Z", dismissed: true}},
			},
			// code-review v5.16.0: the login's latest decisive
			// review is the dismissed one, so no change request stands and no
			// approval counts; the gate fails for want of an approval.
			wantCode: 3, wantText: "no " + gateReviewer + " approval of " + gateHeadSHA, notText: gateReviewer + " approved",
		},
		"approved, then commented": {
			tc: gateCase{
				review: "APPROVED",
				later:  []gateReview{{state: "COMMENTED", at: "2026-11-02T00:00:00Z"}},
			},
			wantCode: 0, wantText: gateReviewer + " approved " + gateHeadSHA,
		},
		"PR retargeted, approved": {
			tc:       gateCase{review: "APPROVED", baseRef: "release"},
			wantCode: 3, wantText: "PR 7 was retargeted from main to release",
			notText: gateReviewer + " approved",
		},
		"no twin, approved": {
			tc:       gateCase{review: "APPROVED"},
			wantCode: 0, wantText: gateReviewer + " approved " + gateHeadSHA,
		},
		"no twin, no review": {
			tc:       gateCase{},
			wantCode: 3, wantText: noApproval,
		},
		"twin whose review is completed, no review": {
			tc:       gateCase{twins: []gateTwin{{id: 88, runStatus: "in_progress", reviewStatus: "completed"}}},
			wantCode: 3, wantText: noApproval, notText: twinText,
		},
		"runs listing fails, approved": {
			tc:       gateCase{review: "APPROVED", fail: map[string]bool{"runs": true}},
			wantCode: 3, wantText: "cannot list the",
		},
		"twin jobs fail, approved": {
			tc: gateCase{
				twins:  []gateTwin{{id: 88, runStatus: "queued", reviewStatus: "queued"}},
				review: "APPROVED",
				fail:   map[string]bool{"jobs": true},
			},
			wantCode: 3, wantText: "cannot read the jobs of run 88",
		},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			res := runGate(t, c.tc)
			if res.code != c.wantCode {
				t.Errorf("exit %d, want %d", res.code, c.wantCode)
			}
			if !strings.Contains(res.output, c.wantText) {
				t.Errorf("output does not contain %q", c.wantText)
			}
			if c.notText != "" && strings.Contains(res.output, c.notText) {
				t.Errorf("output contains %q", c.notText)
			}
			if res.slept {
				t.Error("the gate step ran sleep")
			}
			if len(c.tc.fail) == 0 && res.elapsed > 30*time.Second {
				t.Errorf("the gate step took %s", res.elapsed)
			}
			if t.Failed() {
				t.Logf("output:\n%s\nrequests:\n%s", res.output, strings.Join(res.requests, "\n"))
			}
		})
	}
}

func TestCodeReviewGateTimeout(t *testing.T) {
	jobs, err := workflowJobs([]byte(readFile(t, codeReviewWorkflowPath)))
	if err != nil {
		t.Fatal(err)
	}
	tm := mapValue(mapValue(jobs, "gate"), "timeout-minutes")
	if tm == nil {
		t.Error("gate has no timeout-minutes, want 25")
	} else if tm.Value != "25" {
		t.Errorf("gate timeout-minutes is %s, want 25", tm.Value)
	}
	script, _ := gateStep(t)
	for _, s := range []string{"sleep", "4500"} {
		if strings.Contains(script, s) {
			t.Errorf("the gate step contains %q: no twin wait is left", s)
		}
	}
}

// gateHandoffProblems lists what breaks the gate's handoff to a twin run: the
// twin's gate must post the newest check of the same static name on the
// head, after its review ends, and newer gates must cancel older ones.
func gateHandoffProblems(body []byte) []string {
	jobs, err := workflowJobs(body)
	if err != nil {
		return []string{"parse: " + err.Error()}
	}
	var problems []string
	var named []string
	for i := 0; i+1 < len(jobs.Content); i += 2 {
		if n := mapValue(jobs.Content[i+1], "name"); n != nil && strings.Contains(n.Value, codexGateName) {
			named = append(named, jobs.Content[i].Value)
		}
	}
	// v5.13.0 and v5.14.0: review, gate and queue each carry the name under
	// a condition the others' exclude (checked below); v5.19.0's norunner
	// no longer does (v5.20.0); no other job does.
	if !slices.Equal(named, []string{"review", "gate", "queue"}) {
		problems = append(problems, fmt.Sprintf("jobs named %q are %v, want only review, gate and queue", codexGateName, named))
	}
	norunner := mapValue(jobs, "norunner")
	if norunner == nil {
		problems = append(problems, "no norunner job")
	} else {
		if n := mapValue(norunner, "name"); n == nil || n.Value != norunnerName {
			problems = append(problems, "norunner name is not "+norunnerName)
		}
		if n := mapValue(norunner, "if"); n == nil || strings.Join(strings.Fields(n.Value), " ") != norunnerIfExpr {
			problems = append(problems, "norunner if is not its clause after !cancelled(): on GitHub, not merge_group, a non-draft head in this repository, on the Claude route")
		}
	}
	queue := mapValue(jobs, "queue")
	if queue == nil {
		problems = append(problems, "no queue job")
	} else {
		if n := mapValue(queue, "name"); n == nil || strings.Join(strings.Fields(n.Value), " ") != queueNameExpr {
			problems = append(problems, "queue name is not its merge_group clause")
		}
		if n := mapValue(queue, "if"); n == nil || n.Value != queueIf {
			problems = append(problems, "queue if is not "+queueIf)
		}
	}
	gate := mapValue(jobs, "gate")
	if gate == nil {
		return append(problems, "no gate job")
	}
	// The name is the literal, or the expression that yields it for every
	// PR that is not a draft and another name for a draft: never a name
	// per run.
	if n := mapValue(gate, "name"); n == nil || (n.Value != codexGateName && strings.Join(strings.Fields(n.Value), " ") != gateNameExpr) {
		problems = append(problems, fmt.Sprintf("gate name is neither the literal %q nor its draft clause", codexGateName))
	}
	needsReview := false
	if needs := mapValue(gate, "needs"); needs != nil {
		if needs.Kind == yaml.ScalarNode {
			needsReview = needs.Value == "review"
		}
		for _, n := range needs.Content {
			needsReview = needsReview || n.Value == "review"
		}
	}
	if !needsReview {
		problems = append(problems, "gate needs does not include review")
	}
	if n := mapValue(gate, "if"); n == nil || (n.Value != "always()" && strings.Join(strings.Fields(n.Value), " ") != gateIfExpr) {
		problems = append(problems, "gate if is not always() (and not a draft)")
	}
	if mapValue(gate, "continue-on-error") != nil {
		problems = append(problems, "gate sets continue-on-error")
	}
	conc := mapValue(gate, "concurrency")
	if g := mapValue(conc, "group"); g == nil || g.Value != gateGroup {
		problems = append(problems, "gate concurrency group is not "+gateGroup)
	}
	if c := mapValue(conc, "cancel-in-progress"); c == nil || c.Value != "true" {
		problems = append(problems, "gate cancel-in-progress is not true")
	}
	review := mapValue(jobs, "review")
	if review == nil {
		return append(problems, "no review job")
	}
	if n := mapValue(review, "name"); n == nil || strings.Join(strings.Fields(n.Value), " ") != reviewNameExpr {
		problems = append(problems, "review job name is not Codex review or, on GitHub for a head in this repository off the Claude route, "+codexGateName)
	}
	if n := mapValue(review, "if"); n == nil || !strings.HasPrefix(strings.Join(strings.Fields(n.Value), " "), reviewIfPrefix) {
		problems = append(problems, "review if does not run the job on every non-draft GitHub event of a head in this repository off the Claude route")
	}
	g := mapValue(mapValue(review, "concurrency"), "group")
	if g == nil || !strings.Contains(g.Value, "github.event.pull_request.number") ||
		!strings.Contains(g.Value, "github.event.pull_request.head.sha") {
		problems = append(problems, "review concurrency group is not keyed by PR number and head sha")
	}
	return problems
}

func TestCodeReviewGateHandsOffToTheTwin(t *testing.T) {
	if p := gateHandoffProblems([]byte(readFile(t, codeReviewWorkflowPath))); len(p) > 0 {
		t.Errorf("code-review.yml breaks the gate's handoff to a twin run:\n%s", strings.Join(p, "\n"))
	}
}

func TestCodeReviewGateHandsOffToTheTwin_Mutations(t *testing.T) {
	body := readFile(t, codeReviewWorkflowPath)
	// unlabeled is v5.14.7's removal clause, gone from these jobs in v5.15.2.
	unlabeled := "      && (github.event.action != 'unlabeled' || github.event.label.name == 'needs-owner')\n"
	draftLine := "      && github.event.pull_request.draft != true\n"
	gateName := "    name: >-\n      ${{ github.event_name != 'merge_group'\n      && github.event.pull_request.draft != true\n" +
		"      && (github.server_url != 'https://github.com'\n      || github.event.pull_request.head.repo.full_name != github.repository\n" +
		"      || needs.runner.outputs.route == 'claude'\n" +
		"      || !(github.event.action == 'ready_for_review' || github.event.action == 'synchronize'\n" +
		"      || github.event.action == 'opened' || github.event.action == 'reopened'\n" +
		"      || (github.event.action == 'labeled' && github.event.label.name == 'code-review')\n" +
		"      || (github.event.action == 'unlabeled' && github.event.label.name == 'needs-owner')))\n" +
		"      && 'Code Review (codex)' || 'Code Review (not requested)' }}\n"
	needs := "    # On the Claude route too, so the required check is this gate's rules exactly.\n" +
		"    # norunner too: a re-run of it re-runs this gate.\n    needs: [scope, review, runner, norunner]\n" +
		"    # Every `unlabeled` event too: a removal that ran no gate would leave the required check missing.\n"
	gateIf := "    if: >-\n      always() && github.event_name != 'merge_group'\n      && github.event.pull_request.draft != true\n" +
		"      && (github.server_url != 'https://github.com'\n      || github.event.pull_request.head.repo.full_name != github.repository\n" +
		"      || needs.runner.outputs.route == 'claude'\n" +
		"      || !(github.event.action == 'ready_for_review' || github.event.action == 'synchronize'\n" +
		"      || github.event.action == 'opened' || github.event.action == 'reopened'\n" +
		"      || (github.event.action == 'labeled' && github.event.label.name == 'code-review')\n" +
		"      || (github.event.action == 'unlabeled' && github.event.label.name == 'needs-owner')))\n"
	gateHead := gateName + needs + gateIf
	cancel := gateGroup + "\n      cancel-in-progress: true\n"
	// v5.20.0: the review's name and if hold off the Claude route (v5.19.0:
	// while the codex runner was not absent); norunner runs on it.
	runnerPresent := "      && needs.runner.outputs.route != 'claude'\n"
	runnerAbsent := "      && needs.runner.outputs.route == 'claude'\n"
	reviewName := "      && github.event.pull_request.head.repo.full_name == github.repository\n" + runnerPresent +
		"      && (github.event.action == 'ready_for_review' || github.event.action == 'synchronize'\n" +
		"      || github.event.action == 'opened' || github.event.action == 'reopened'\n" +
		"      || (github.event.action == 'labeled' && github.event.label.name == 'code-review')\n" +
		"      || (github.event.action == 'unlabeled' && github.event.label.name == 'needs-owner'))\n" +
		"      && 'Code Review (codex)' || 'Codex review' }}\n"
	// v5.21.0: and on the Claude route, a head with no code while the codex runner is present.
	reviewRoute := "      && (needs.runner.outputs.route != 'claude'\n      || (needs.scope.outputs.code == 'false' && needs.runner.outputs.codex_runner != 'absent'))\n"
	reviewIf := "    if: >-\n      !cancelled()\n      && github.event.pull_request.draft != true\n      && github.event.pull_request.head.repo.full_name == github.repository\n" + reviewRoute
	norunnerClause := "      && github.server_url == 'https://github.com'\n      && github.event_name != 'merge_group'\n" +
		"      && github.event.pull_request.draft != true\n      && github.event.pull_request.head.repo.full_name == github.repository\n" + runnerAbsent
	norunnerHead := "    name: " + norunnerName + "\n    needs: [runner, scope]\n"
	norunnerIf := norunnerHead + "    if: >-\n      !cancelled()\n" + norunnerClause
	queueHead := "      && 'Code Review (codex)' || 'Code Review (merge queue only)' }}\n    if: github.event_name == 'merge_group'\n"
	nameAs := func(old, new string) string { return strings.Replace(gateName, old, new, 1) }
	cases := map[string]struct {
		old, new string
		want     string
	}{
		"needs scope only": {
			old: gateHead, new: gateName + "    needs: [scope]\n" + gateIf,
			want: "gate needs does not include review",
		},
		"if success": {
			old: gateHead, new: gateName + needs + "    if: success()\n",
			want: "gate if is not always()",
		},
		"if success and not a draft": {
			old: gateHead, new: gateName + needs + strings.Replace(gateIf, "always()", "success()", 1),
			want: "gate if is not always()",
		},
		"if without always": {
			old: gateHead, new: gateName + needs + strings.Replace(gateIf, "always() && ", "", 1),
			want: "gate if is not always()",
		},
		"if on merge_group": {
			old: gateHead, new: gateName + needs + strings.Replace(gateIf, "always() && github.event_name != 'merge_group'\n      && ", "always() && ", 1),
			want: "gate if is not always()",
		},
		"name per run": {
			old: gateHead, new: "    name: Code Review (codex) ${{ github.run_id }}\n" + needs + gateIf,
			want: "gate name is neither the literal",
		},
		"name expression per run": {
			old: gateHead, new: nameAs("'Code Review (codex)'", "format('Code Review (codex) {0}', github.run_id)") + needs + gateIf,
			want: "gate name is neither the literal",
		},
		"name for a draft too": {
			old: gateHead, new: nameAs("draft != true", "draft != false") + needs + gateIf,
			want: "gate name is neither the literal",
		},
		"name for drafts only": {
			old: gateHead, new: nameAs("draft != true", "draft == true") + needs + gateIf,
			want: "gate name is neither the literal",
		},
		"name on merge_group": {
			old: gateHead, new: nameAs("github.event_name != 'merge_group'\n      && ", "") + needs + gateIf,
			want: "gate name is neither the literal",
		},
		"name for a head in this repository": {
			old: gateHead, new: nameAs("full_name != github.repository", "full_name == github.repository") + needs + gateIf,
			want: "gate name is neither the literal",
		},
		// v5.15.2: every label removal keeps the required check, so
		// v5.14.7's removal clause back in any of these drops it.
		"name skips label removals": {
			old: gateHead, new: nameAs(draftLine, draftLine+unlabeled) + needs + gateIf,
			want: "gate name is neither the literal",
		},
		"if skips label removals": {
			old: gateHead, new: gateName + needs + strings.Replace(gateIf, draftLine, draftLine+unlabeled, 1),
			want: "gate if is not always()",
		},
		"review not named on label removals": {
			old: reviewName, new: strings.Replace(reviewName, "github.repository\n", "github.repository\n"+unlabeled, 1),
			want: "review job name is not Codex review",
		},
		"review skips label removals": {
			old: reviewIf, new: reviewIf + unlabeled,
			want: "review if does not run the job",
		},
		"second job of the name": {
			old: "\n  gate:\n", new: "\n  gate2:\n    name: Code Review (codex)\n    runs-on: ubuntu-latest\n    steps:\n      - run: 'true'\n  gate:\n",
			want: "want only review, gate and queue",
		},
		"continue on error": {
			old: gateHead, new: gateHead + "    continue-on-error: true\n",
			want: "gate sets continue-on-error",
		},
		"no cancel in progress": {
			old: cancel, new: gateGroup + "\n      cancel-in-progress: false\n",
			want: "gate cancel-in-progress is not true",
		},
		"review job renamed": {
			old: reviewName, new: strings.Replace(reviewName, "'Codex review'", "'Codex review job'", 1),
			want: "review job name is not Codex review",
		},
		"review named for a fork head": {
			old: reviewName, new: strings.Replace(reviewName, "full_name == github.repository", "full_name != github.repository", 1),
			want: "review job name is not Codex review",
		},
		"review never named the gate": {
			old: reviewName, new: strings.Replace(reviewName, "'Code Review (codex)'", "'Codex review'", 1),
			want: "jobs named",
		},
		"review if success": {
			old: reviewIf, new: strings.Replace(reviewIf, "!cancelled()", "success()", 1),
			want: "review if does not run the job",
		},
		"review named while the runner is absent": {
			old: reviewName, new: strings.Replace(reviewName, runnerPresent, "", 1),
			want: "review job name is not Codex review",
		},
		"review runs while the runner is absent": {
			old: reviewIf, new: strings.Replace(reviewIf, reviewRoute, "", 1),
			want: "review if does not run the job",
		},
		"norunner renamed": {
			old: norunnerHead, new: strings.Replace(norunnerHead, norunnerName, "Code Review (claude)", 1),
			want: "norunner name is not",
		},
		// v5.20.0: on the Claude route the gate carries the required name;
		// norunner carrying it too would post a second required check.
		"norunner named the gate": {
			old: norunnerHead, new: strings.Replace(norunnerHead, norunnerName, codexGateName, 1),
			want: "jobs named",
		},
		"norunner runs while the runner is present": {
			old: norunnerIf, new: strings.Replace(norunnerIf, runnerAbsent, runnerPresent, 1),
			want: "norunner if is not",
		},
		"norunner runs on merge_group": {
			old: norunnerIf, new: strings.Replace(norunnerIf, "      && github.event_name != 'merge_group'\n", "", 1),
			want: "norunner if is not",
		},
		"norunner if success": {
			old: norunnerIf, new: strings.Replace(norunnerIf, "!cancelled()", "success()", 1),
			want: "norunner if is not",
		},
		"queue on every event": {
			old: queueHead, new: "      && 'Code Review (codex)' || 'Code Review (merge queue only)' }}\n    if: always()\n",
			want: "queue if is not",
		},
		"queue named on pull requests": {
			old: queueHead, new: "      && 'Code Review (codex)' || 'Code Review (codex)' }}\n    if: github.event_name == 'merge_group'\n",
			want: "queue name is not its merge_group clause",
		},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			if strings.Count(body, c.old) != 1 {
				t.Fatalf("code-review.yml holds %q %d times, want once", c.old, strings.Count(body, c.old))
			}
			p := gateHandoffProblems([]byte(strings.Replace(body, c.old, c.new, 1)))
			if !strings.Contains(strings.Join(p, "\n"), c.want) {
				t.Errorf("problems %v do not name %q", p, c.want)
			}
		})
	}
}
