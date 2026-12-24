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
	"net/http"
	"strconv"
	"strings"
	"sync"
	"testing"
)

const (
	githubPullPath   = "/repos/acme/widgets/pulls/12"
	githubMergePath  = "PUT " + githubPullPath + "/merge"
	githubHeadBranch = "/repos/acme/widgets/branches/issue/41-retry-upload"
	githubHeadRef    = "/repos/acme/widgets/git/refs/heads/issue/41-retry-upload"
)

// githubPullAs loads a pull request fixture with fields replaced.
func githubPullAs(t *testing.T, stub *forgeStub, name string, fields map[string]any) map[string]any {
	t.Helper()
	var pull map[string]any
	if err := json.Unmarshal([]byte(stub.load(name)), &pull); err != nil {
		t.Fatalf("fixture %s: %v", name, err)
	}
	for key, value := range fields {
		pull[key] = value
	}
	return pull
}

// githubBranchAt is a branch read answering sha.
func githubBranchAt(name, sha string) map[string]any {
	return map[string]any{"name": name, "commit": map[string]string{"sha": sha}}
}

// squash is the merge most callers make.
var squash = MergeSpec{Method: "squash", CommitTitle: "Retry the flaky upload (#12)", CommitMessage: "Closes #41"}

// =============================================================================
// Tags and branches
// =============================================================================

// TestGitHubBackend_GetTag_PeelsAnAnnotatedTag proves a release check sees
// the commit, not the tag object.
func TestGitHubBackend_GetTag_PeelsAnAnnotatedTag(t *testing.T) {
	backend, stub := newGitHubStub(t)
	stub.json("GET /repos/acme/widgets/git/ref/tags/v1.2.0", http.StatusOK,
		map[string]any{"ref": "refs/tags/v1.2.0", "object": map[string]string{"sha": "aaa", "type": "tag"}})
	stub.json("GET /repos/acme/widgets/git/tags/aaa", http.StatusOK,
		map[string]any{"object": map[string]string{"sha": githubHeadSHA, "type": "commit"}})

	tag, err := backend.GetTag(context.Background(), githubRepo, "v1.2.0")
	if err != nil || tag.SHA != githubHeadSHA || tag.Name != "v1.2.0" {
		t.Fatalf("GetTag = %+v, %v", tag, err)
	}
}

// TestGitHubBackend_GetTag_Refusals covers an empty name, a missing tag, a
// tag object that cannot be read and a chain that never reaches a commit.
func TestGitHubBackend_GetTag_Refusals(t *testing.T) {
	backend, stub := newGitHubStub(t)
	if _, err := backend.GetTag(context.Background(), githubRepo, " "); !errors.Is(err, ErrInvalidInput) {
		t.Errorf("empty err = %v, want ErrInvalidInput", err)
	}
	if _, err := backend.GetTag(context.Background(), githubRepo, "v9"); !errors.Is(err, ErrNotFound) {
		t.Errorf("missing err = %v, want ErrNotFound", err)
	}

	stub.json("GET /repos/acme/widgets/git/ref/tags/v1.2.0", http.StatusOK,
		map[string]any{"object": map[string]string{"sha": "aaa", "type": "tag"}})
	if _, err := backend.GetTag(context.Background(), githubRepo, "v1.2.0"); !errors.Is(err, ErrNotFound) {
		t.Errorf("unreadable tag object err = %v, want ErrNotFound", err)
	}

	stub.json("GET /repos/acme/widgets/git/tags/aaa", http.StatusOK,
		map[string]any{"object": map[string]string{"sha": "aaa", "type": "tag"}})
	_, err := backend.GetTag(context.Background(), githubRepo, "v1.2.0")
	if !errors.Is(err, errGitHubTagChain) {
		t.Errorf("loop err = %v, want errGitHubTagChain", err)
	}
	if n := len(stub.requests("GET /repos/acme/widgets/git/tags/aaa")); n != 1+maxTagPeels {
		t.Errorf("peels = %d, want %d", n, 1+maxTagPeels)
	}
}

// TestGitHubBackend_CreateBranch resolves the source to a commit, creates
// the ref and reads it back.
func TestGitHubBackend_CreateBranch(t *testing.T) {
	backend, stub := newGitHubStub(t)
	stub.json("GET /repos/acme/widgets/commits/main", http.StatusOK, map[string]string{"sha": githubHeadSHA})
	stub.json("POST /repos/acme/widgets/git/refs", http.StatusCreated, nil)
	stub.json("GET "+githubHeadBranch, http.StatusOK, githubBranchAt("issue/41-retry-upload", githubHeadSHA))

	branch, err := backend.CreateBranch(context.Background(), githubRepo, "issue/41-retry-upload", "main")
	if err != nil || branch.SHA != githubHeadSHA {
		t.Fatalf("CreateBranch = %+v, %v", branch, err)
	}
	body := decodeBody(t, stub.requests("POST /repos/acme/widgets/git/refs")[0])
	if body["ref"] != "refs/heads/issue/41-retry-upload" || body["sha"] != githubHeadSHA {
		t.Errorf("body = %v", body)
	}
}

// TestGitHubBackend_CreateBranch_Refusals covers missing names, a source that
// does not resolve, a refused create and a branch that is not there after.
func TestGitHubBackend_CreateBranch_Refusals(t *testing.T) {
	backend, stub := newGitHubStub(t)
	if _, err := backend.CreateBranch(context.Background(), githubRepo, "", "main"); !errors.Is(err, ErrInvalidInput) {
		t.Errorf("no name err = %v", err)
	}
	if _, err := backend.CreateBranch(context.Background(), githubRepo, "b", ""); !errors.Is(err, ErrInvalidInput) {
		t.Errorf("no source err = %v", err)
	}
	if _, err := backend.CreateBranch(context.Background(), githubRepo, "b", "nowhere"); !errors.Is(err, ErrNotFound) {
		t.Errorf("unresolved source err = %v, want ErrNotFound", err)
	}

	stub.json("GET /repos/acme/widgets/commits/main", http.StatusOK, map[string]string{})
	if _, err := backend.CreateBranch(context.Background(), githubRepo, "b", "main"); !errors.Is(err, ErrIncompleteResponse) {
		t.Errorf("no sha err = %v, want ErrIncompleteResponse", err)
	}

	stub.json("GET /repos/acme/widgets/commits/main", http.StatusOK, map[string]string{"sha": githubHeadSHA})
	stub.json("POST /repos/acme/widgets/git/refs", http.StatusUnprocessableEntity, map[string]string{"message": "Reference already exists"})
	if _, err := backend.CreateBranch(context.Background(), githubRepo, "b", "main"); forgeStatusOf(err) != http.StatusUnprocessableEntity {
		t.Errorf("conflict err = %v, want the 422", err)
	}

	stub.json("POST /repos/acme/widgets/git/refs", http.StatusCreated, nil)
	if _, err := backend.CreateBranch(context.Background(), githubRepo, "b", "main"); !errors.Is(err, ErrForgeWriteNotApplied) {
		t.Errorf("absent after err = %v, want ErrForgeWriteNotApplied", err)
	}
	stub.json("GET /repos/acme/widgets/branches/b", http.StatusForbidden, nil)
	if _, err := backend.CreateBranch(context.Background(), githubRepo, "b", "main"); forgeStatusOf(err) != http.StatusForbidden {
		t.Errorf("read-back err = %v, want the 403", err)
	}
}

// TestGitHubBackend_DeleteBranch accepts a branch already gone, by either of
// GitHub's answers for it.
func TestGitHubBackend_DeleteBranch(t *testing.T) {
	for _, status := range []int{http.StatusNoContent, http.StatusNotFound, http.StatusUnprocessableEntity} {
		backend, stub := newGitHubStub(t)
		stub.json("DELETE "+githubHeadRef, status, nil)
		if err := backend.DeleteBranch(context.Background(), githubRepo, "issue/41-retry-upload"); err != nil {
			t.Errorf("delete answered %d: %v", status, err)
		}
	}
}

// TestGitHubBackend_DeleteBranch_Refusals covers a refused delete, a branch
// still present and a read-back that fails.
func TestGitHubBackend_DeleteBranch_Refusals(t *testing.T) {
	backend, stub := newGitHubStub(t)
	stub.json("DELETE "+githubHeadRef, http.StatusForbidden, nil)
	if err := backend.DeleteBranch(context.Background(), githubRepo, "issue/41-retry-upload"); forgeStatusOf(err) != http.StatusForbidden {
		t.Errorf("refused err = %v, want the 403", err)
	}

	stub.json("DELETE "+githubHeadRef, http.StatusNoContent, nil)
	stub.json("GET "+githubHeadBranch, http.StatusOK, githubBranchAt("issue/41-retry-upload", githubHeadSHA))
	if err := backend.DeleteBranch(context.Background(), githubRepo, "issue/41-retry-upload"); !errors.Is(err, ErrForgeWriteNotApplied) {
		t.Errorf("still present err = %v, want ErrForgeWriteNotApplied", err)
	}
	stub.json("GET "+githubHeadBranch, http.StatusUnauthorized, nil)
	if err := backend.DeleteBranch(context.Background(), githubRepo, "issue/41-retry-upload"); forgeStatusOf(err) != http.StatusUnauthorized {
		t.Errorf("read-back err = %v, want the 401", err)
	}
}

// =============================================================================
// Reading pull requests
// =============================================================================

// TestGitHubBackend_GetPullRequest_OpenCarriesNoMergeSHA proves the test
// merge GitHub reports on an open pull request is never read as a landing.
func TestGitHubBackend_GetPullRequest_OpenCarriesNoMergeSHA(t *testing.T) {
	backend, stub := newGitHubStub(t)
	stub.fixture("GET "+githubPullPath, http.StatusOK, "pull_open.json")

	pull, err := backend.GetPullRequest(context.Background(), githubRepo, 12)
	if err != nil {
		t.Fatalf("GetPullRequest: %v", err)
	}
	if pull.MergeSHA != "" || pull.Merged || mergeLanded(pull) {
		t.Errorf("open pull = %+v, want no merge", pull)
	}
	if !pull.Mergeable || pull.HeadSHA != githubHeadSHA || pull.HeadRepo != githubRepo || pull.Author != "agent-widgets" {
		t.Errorf("pull = %+v", pull)
	}

	stub.fixture("GET "+githubPullPath, http.StatusOK, "pull_merged.json")
	merged, err := backend.GetPullRequest(context.Background(), githubRepo, 12)
	if err != nil || merged.MergeSHA != githubMergeSHA || !mergeLanded(merged) {
		t.Errorf("merged pull = %+v, %v", merged, err)
	}
}

// TestGitHubBackend_GetPullRequest_CarriesItsLabels proves a pull request
// reads back with its label names, which unparking matches against, and that a
// refused read is reported.
func TestGitHubBackend_GetPullRequest_CarriesItsLabels(t *testing.T) {
	backend, stub := newGitHubStub(t)
	labels := []map[string]any{{"name": "Factory:Parked"}, {"name": "bug"}}
	stub.json("GET "+githubPullPath, http.StatusOK, githubPullAs(t, stub, "pull_open.json", map[string]any{"labels": labels}))

	pull, err := backend.GetPullRequest(context.Background(), githubRepo, 12)
	if err != nil {
		t.Fatalf("GetPullRequest: %v", err)
	}
	if len(pull.Labels) != 2 || pull.Labels[0] != "Factory:Parked" || pull.Labels[1] != "bug" {
		t.Errorf("labels = %v, want Factory:Parked and bug", pull.Labels)
	}

	stub.json("GET "+githubPullPath, http.StatusNotFound, nil)
	if _, err := backend.GetPullRequest(context.Background(), githubRepo, 12); !errors.Is(err, ErrNotFound) {
		t.Errorf("err = %v, want ErrNotFound", err)
	}
}

// TestGitHubBackend_ListOpenPullRequests reads the listing, which reports a
// merge only by merged_at, and refuses a refused listing.
func TestGitHubBackend_ListOpenPullRequests(t *testing.T) {
	backend, stub := newGitHubStub(t)
	listed := githubPullAs(t, stub, "pull_merged.json", nil)
	delete(listed, "merged")
	stub.json("GET /repos/acme/widgets/pulls", http.StatusOK, []any{githubPullAs(t, stub, "pull_open.json", nil), listed})

	pulls, err := backend.ListOpenPullRequests(context.Background(), githubRepo)
	if err != nil || len(pulls) != 2 || pulls[0].Merged || !pulls[1].Merged {
		t.Fatalf("ListOpenPullRequests = %+v, %v", pulls, err)
	}
	if q := stub.requests("GET /repos/acme/widgets/pulls")[0].Query; !strings.Contains(q, "state=open") {
		t.Errorf("query = %q", q)
	}

	stub.json("GET /repos/acme/widgets/pulls", http.StatusForbidden, nil)
	if _, err := backend.ListOpenPullRequests(context.Background(), githubRepo); forgeStatusOf(err) != http.StatusForbidden {
		t.Errorf("err = %v, want the 403", err)
	}
}

// TestGitHubBackend_ListPullRequestFiles maps a changed file.
func TestGitHubBackend_ListPullRequestFiles(t *testing.T) {
	backend, stub := newGitHubStub(t)
	stub.json("GET "+githubPullPath+"/files", http.StatusOK, []map[string]any{
		{"filename": "b.go", "previous_filename": "a.go", "status": "Renamed", "additions": 3, "deletions": 1},
	})

	files, err := backend.ListPullRequestFiles(context.Background(), githubRepo, 12)
	if err != nil || len(files) != 1 {
		t.Fatalf("ListPullRequestFiles = %+v, %v", files, err)
	}
	if f := files[0]; f.Path != "b.go" || f.PreviousPath != "a.go" || f.Status != "renamed" || f.Additions != 3 || f.Deletions != 1 {
		t.Errorf("file = %+v", f)
	}

	stub.json("GET "+githubPullPath+"/files", http.StatusNotFound, nil)
	if _, err := backend.ListPullRequestFiles(context.Background(), githubRepo, 12); !errors.Is(err, ErrNotFound) {
		t.Errorf("err = %v, want ErrNotFound", err)
	}
}

// TestGitHubBackend_ListPullRequestFiles_ReportsTheCap proves a listing that
// reaches GitHub's 3,000-file cap is reported as truncated, and one file
// short of it is not.
func TestGitHubBackend_ListPullRequestFiles_ReportsTheCap(t *testing.T) {
	listing := func(n int) []map[string]any {
		page := make([]map[string]any, n)
		for i := range page {
			page[i] = map[string]any{"filename": "f" + strconv.Itoa(i) + ".go", "status": "added"}
		}
		return page
	}
	backend, stub := newGitHubStub(t)

	stub.json("GET "+githubPullPath+"/files", http.StatusOK, listing(githubMaxPullFiles))
	_, err := backend.ListPullRequestFiles(context.Background(), githubRepo, 12)
	var truncated *ChangedFilesTruncatedError
	if !errors.As(err, &truncated) || !errors.Is(err, ErrChangedFilesTruncated) {
		t.Fatalf("err = %v, want ErrChangedFilesTruncated", err)
	}
	if truncated.Type != ForgeGitHub || truncated.Listed != githubMaxPullFiles || truncated.Subject != "acme/widgets#12" {
		t.Errorf("truncated = %+v", truncated)
	}

	stub.json("GET "+githubPullPath+"/files", http.StatusOK, listing(githubMaxPullFiles-1))
	files, err := backend.ListPullRequestFiles(context.Background(), githubRepo, 12)
	if err != nil || len(files) != githubMaxPullFiles-1 {
		t.Errorf("one short of the cap = %d files, %v", len(files), err)
	}
}

// =============================================================================
// CreatePullRequest
// =============================================================================

var githubPullSpec = PullRequestSpec{
	Title: "Retry the flaky upload (#41)", Body: "Closes #41",
	HeadRef: "issue/41-retry-upload", BaseRef: "main",
}

// TestGitHubBackend_CreatePullRequest opens, reads back and labels.
func TestGitHubBackend_CreatePullRequest(t *testing.T) {
	backend, stub := newGitHubStub(t)
	stub.json("GET /repos/acme/widgets/pulls", http.StatusOK, []any{})
	stub.json("POST /repos/acme/widgets/pulls", http.StatusCreated, map[string]int{"number": 12})
	stub.fixture("GET "+githubPullPath, http.StatusOK, "pull_open.json")
	githubLabelsDefined(stub, "task:review")
	stub.json("PUT /repos/acme/widgets/issues/12/labels", http.StatusOK, nil)
	stub.json("GET /repos/acme/widgets/issues/12", http.StatusOK, githubIssueAt(12, "t", "open", "task:review"))

	spec := githubPullSpec
	spec.Labels = []string{"task:review"}
	pull, err := backend.CreatePullRequest(context.Background(), githubRepo, spec)
	if err != nil || pull.Number != 12 {
		t.Fatalf("CreatePullRequest = %+v, %v", pull, err)
	}
	body := decodeBody(t, stub.requests("POST /repos/acme/widgets/pulls")[0])
	if body["head"] != spec.HeadRef || body["base"] != "main" || body["draft"] != false {
		t.Errorf("body = %v", body)
	}
}

// TestGitHubBackend_CreatePullRequest_AdoptsTheOpenOne proves a pull request
// already open for the same refs is adopted, before the create and after a
// 422 duplicate refusal alike.
func TestGitHubBackend_CreatePullRequest_AdoptsTheOpenOne(t *testing.T) {
	backend, stub := newGitHubStub(t)
	open := githubPullAs(t, stub, "pull_open.json", nil)
	stub.json("GET /repos/acme/widgets/pulls", http.StatusOK, []any{open})
	stub.fixture("GET "+githubPullPath, http.StatusOK, "pull_open.json")

	pull, err := backend.CreatePullRequest(context.Background(), githubRepo, githubPullSpec)
	if err != nil || pull.Number != 12 || len(stub.writes()) != 0 {
		t.Fatalf("adopt before = %+v, %v with %d writes", pull, err, len(stub.writes()))
	}

	stub.sequence("GET /repos/acme/widgets/pulls", forgeJSON(http.StatusOK, []any{}), forgeJSON(http.StatusOK, []any{open}))
	stub.json("POST /repos/acme/widgets/pulls", http.StatusUnprocessableEntity,
		map[string]string{"message": "A pull request already exists"})
	pull, err = backend.CreatePullRequest(context.Background(), githubRepo, githubPullSpec)
	if err != nil || pull.Number != 12 {
		t.Fatalf("adopt after 422 = %+v, %v", pull, err)
	}
}

// TestGitHubBackend_CreatePullRequest_Refusals covers bad input, a refused
// create, a create naming no number and read-backs that disagree.
func TestGitHubBackend_CreatePullRequest_Refusals(t *testing.T) {
	ctx := context.Background()
	for name, spec := range map[string]PullRequestSpec{
		"no title": {HeadRef: "h", BaseRef: "b"},
		"no head":  {Title: "t", BaseRef: "b"},
		"no base":  {Title: "t", HeadRef: "h"},
	} {
		backend, _ := newGitHubStub(t)
		if _, err := backend.CreatePullRequest(ctx, githubRepo, spec); !errors.Is(err, ErrInvalidInput) {
			t.Errorf("%s err = %v, want ErrInvalidInput", name, err)
		}
	}

	backend, stub := newGitHubStub(t)
	stub.json("GET /repos/acme/widgets/pulls", http.StatusOK, []any{})
	stub.json("POST /repos/acme/widgets/pulls", http.StatusForbidden, nil)
	if _, err := backend.CreatePullRequest(ctx, githubRepo, githubPullSpec); forgeStatusOf(err) != http.StatusForbidden {
		t.Errorf("refused err = %v, want the 403", err)
	}

	stub.json("POST /repos/acme/widgets/pulls", http.StatusCreated, map[string]int{"number": 0})
	if _, err := backend.CreatePullRequest(ctx, githubRepo, githubPullSpec); !errors.Is(err, ErrForgeWriteNotApplied) {
		t.Errorf("no number err = %v, want ErrForgeWriteNotApplied", err)
	}

	stub.json("POST /repos/acme/widgets/pulls", http.StatusCreated, map[string]int{"number": 12})
	if _, err := backend.CreatePullRequest(ctx, githubRepo, githubPullSpec); !errors.Is(err, ErrNotFound) {
		t.Errorf("unreadable err = %v, want ErrNotFound", err)
	}

	stub.fixture("GET "+githubPullPath, http.StatusOK, "pull_open.json")
	draft := githubPullSpec
	draft.Draft = true
	if _, err := backend.CreatePullRequest(ctx, githubRepo, draft); !errors.Is(err, ErrForgeWriteNotApplied) {
		t.Errorf("not draft err = %v, want ErrForgeWriteNotApplied", err)
	}
	otherBase := githubPullSpec
	otherBase.BaseRef = "release"
	if _, err := backend.CreatePullRequest(ctx, githubRepo, otherBase); !errors.Is(err, ErrForgeWriteNotApplied) {
		t.Errorf("other refs err = %v, want ErrForgeWriteNotApplied", err)
	}
	labelled := githubPullSpec
	labelled.Labels = []string{"typo"}
	githubLabelsDefined(stub, "task:review")
	if _, err := backend.CreatePullRequest(ctx, githubRepo, labelled); !errors.Is(err, ErrInvalidInput) {
		t.Errorf("unknown label err = %v, want ErrInvalidInput", err)
	}
}

// TestGitHubBackend_CreatePullRequest_UnansweredIsUnconfirmed proves an
// unanswered create that never shows up is reported, not repeated forever.
func TestGitHubBackend_CreatePullRequest_UnansweredIsUnconfirmed(t *testing.T) {
	backend, stub := newGitHubStub(t)
	stub.json("GET /repos/acme/widgets/pulls", http.StatusOK, []any{})
	stub.json("POST /repos/acme/widgets/pulls", http.StatusBadGateway, nil)

	_, err := backend.CreatePullRequest(context.Background(), githubRepo, githubPullSpec)
	if !errors.Is(err, ErrForgeWriteUnconfirmed) {
		t.Fatalf("err = %v, want ErrForgeWriteUnconfirmed", err)
	}
}

// =============================================================================
// ClosePullRequest
// =============================================================================

// TestGitHubBackend_ClosePullRequest closes an open pull request and leaves a
// merged one alone.
func TestGitHubBackend_ClosePullRequest(t *testing.T) {
	backend, stub := newGitHubStub(t)
	stub.sequence("GET "+githubPullPath,
		forgeRaw(http.StatusOK, stub.load("pull_open.json")),
		forgeJSON(http.StatusOK, githubPullAs(t, stub, "pull_open.json", map[string]any{"state": "closed"})))
	stub.json("PATCH "+githubPullPath, http.StatusOK, nil)

	if err := backend.ClosePullRequest(context.Background(), githubRepo, 12); err != nil {
		t.Fatalf("ClosePullRequest: %v", err)
	}
	if body := decodeBody(t, stub.requests("PATCH " + githubPullPath)[0]); body["state"] != "closed" {
		t.Errorf("body = %v", body)
	}

	stub.fixture("GET "+githubPullPath, http.StatusOK, "pull_merged.json")
	if err := backend.ClosePullRequest(context.Background(), githubRepo, 12); err != nil {
		t.Fatalf("ClosePullRequest on a merged pull: %v", err)
	}
	if n := len(stub.requests("PATCH " + githubPullPath)); n != 1 {
		t.Errorf("patches = %d, want only the first", n)
	}
}

// TestGitHubBackend_ClosePullRequest_Refusals covers a bad number, an
// unreadable pull, a refused PATCH, a pull still open and a failed re-read.
func TestGitHubBackend_ClosePullRequest_Refusals(t *testing.T) {
	ctx := context.Background()
	backend, stub := newGitHubStub(t)
	if err := backend.ClosePullRequest(ctx, githubRepo, 0); !errors.Is(err, ErrInvalidInput) {
		t.Errorf("zero err = %v", err)
	}
	if err := backend.ClosePullRequest(ctx, githubRepo, 12); !errors.Is(err, ErrNotFound) {
		t.Errorf("missing err = %v", err)
	}

	stub.fixture("GET "+githubPullPath, http.StatusOK, "pull_open.json")
	stub.json("PATCH "+githubPullPath, http.StatusForbidden, nil)
	if err := backend.ClosePullRequest(ctx, githubRepo, 12); forgeStatusOf(err) != http.StatusForbidden {
		t.Errorf("refused err = %v", err)
	}
	stub.json("PATCH "+githubPullPath, http.StatusOK, nil)
	if err := backend.ClosePullRequest(ctx, githubRepo, 12); !errors.Is(err, ErrForgeWriteNotApplied) {
		t.Errorf("still open err = %v", err)
	}
	stub.sequence("GET "+githubPullPath,
		forgeRaw(http.StatusOK, stub.load("pull_open.json")), forgeJSON(http.StatusUnauthorized, nil))
	if err := backend.ClosePullRequest(ctx, githubRepo, 12); forgeStatusOf(err) != http.StatusUnauthorized {
		t.Errorf("re-read err = %v", err)
	}
}

// =============================================================================
// MergePullRequest
// =============================================================================

// TestGitHubBackend_MergePullRequest_SendsTheReviewedHead proves the merge
// carries the approved head as GitHub's sha guard, then deletes the merged
// source branch that still points at it.
func TestGitHubBackend_MergePullRequest_SendsTheReviewedHead(t *testing.T) {
	backend, stub := newGitHubStub(t)
	stub.sequence("GET "+githubPullPath,
		forgeRaw(http.StatusOK, stub.load("pull_open.json")),
		forgeRaw(http.StatusOK, stub.load("pull_merged.json")))
	stub.json(githubMergePath, http.StatusOK, map[string]any{"merged": true, "sha": githubMergeSHA})
	stub.sequence("GET "+githubHeadBranch,
		forgeJSON(http.StatusOK, githubBranchAt("issue/41-retry-upload", githubHeadSHA)),
		forgeJSON(http.StatusNotFound, nil))
	stub.json("DELETE "+githubHeadRef, http.StatusNoContent, nil)

	spec := squash
	spec.ExpectSourceDeleted = true
	if err := backend.MergePullRequest(context.Background(), githubRepo, 12, spec, githubHeadSHA); err != nil {
		t.Fatalf("MergePullRequest: %v", err)
	}
	body := decodeBody(t, stub.requests(githubMergePath)[0])
	if body["sha"] != githubHeadSHA || body["merge_method"] != "squash" ||
		body["commit_title"] != squash.CommitTitle || body["commit_message"] != squash.CommitMessage {
		t.Errorf("merge body = %v", body)
	}
	if n := len(stub.requests("DELETE " + githubHeadRef)); n != 1 {
		t.Errorf("branch deletes = %d, want 1", n)
	}
}

// TestGitHubBackend_MergePullRequest_HeadMovedBeforeTheMerge proves a head
// already past the review is refused without a merge being sent.
func TestGitHubBackend_MergePullRequest_HeadMovedBeforeTheMerge(t *testing.T) {
	backend, stub := newGitHubStub(t)
	stub.fixture("GET "+githubPullPath, http.StatusOK, "pull_open.json")

	err := backend.MergePullRequest(context.Background(), githubRepo, 12, squash, githubMovedSHA)
	var moved *HeadMovedError
	if !errors.As(err, &moved) || moved.Current != shortSHA(githubHeadSHA) {
		t.Fatalf("err = %v, want HeadMovedError naming the current head", err)
	}
	if len(stub.writes()) != 0 {
		t.Errorf("writes = %+v, want none", stub.writes())
	}
}

// TestGitHubBackend_MergePullRequest_409IsHeadMovedAndNeverRetried proves
// GitHub's own sha guard — the head moved between the read and the merge —
// is HeadMovedError naming both commits, sent once.
func TestGitHubBackend_MergePullRequest_409IsHeadMovedAndNeverRetried(t *testing.T) {
	backend, stub := newGitHubStub(t)
	stub.sequence("GET "+githubPullPath,
		forgeRaw(http.StatusOK, stub.load("pull_open.json")),
		forgeJSON(http.StatusOK, githubPullAs(t, stub, "pull_open.json", map[string]any{
			"head": map[string]any{"ref": "issue/41-retry-upload", "sha": githubMovedSHA},
		})))
	stub.json(githubMergePath, http.StatusConflict, map[string]string{"message": "Head branch was modified"})

	err := backend.MergePullRequest(context.Background(), githubRepo, 12, squash, githubHeadSHA)
	var moved *HeadMovedError
	if !errors.Is(err, ErrHeadMoved) || !errors.As(err, &moved) {
		t.Fatalf("err = %v, want HeadMovedError", err)
	}
	if moved.Reviewed != shortSHA(githubHeadSHA) || moved.Current != shortSHA(githubMovedSHA) {
		t.Errorf("moved = %+v, want both commits named", moved)
	}
	if n := len(stub.requests(githubMergePath)); n != 1 {
		t.Errorf("merges = %d, want 1", n)
	}

	stub.sequence("GET "+githubPullPath,
		forgeRaw(http.StatusOK, stub.load("pull_open.json")), forgeJSON(http.StatusBadRequest, nil))
	err = backend.MergePullRequest(context.Background(), githubRepo, 12, squash, githubHeadSHA)
	if !errors.As(err, &moved) || moved.Current != "" {
		t.Errorf("err = %v, want HeadMovedError naming only the reviewed head", err)
	}
}

// TestGitHubBackend_MergePullRequest_405IsNotReady proves a pull request
// GitHub will not merge yet is ForgeNotReadyError for the bounded retry.
func TestGitHubBackend_MergePullRequest_405IsNotReady(t *testing.T) {
	backend, stub := newGitHubStub(t)
	stub.fixture("GET "+githubPullPath, http.StatusOK, "pull_open.json")
	stub.json(githubMergePath, http.StatusMethodNotAllowed, map[string]string{"message": "Pull Request is not mergeable"})

	err := backend.MergePullRequest(context.Background(), githubRepo, 12, squash, githubHeadSHA)
	if !errors.Is(err, ErrForgeNotReady) {
		t.Fatalf("err = %v, want ErrForgeNotReady", err)
	}
}

// TestGitHubBackend_MergePullRequest_Reconciles proves an answer that says
// nothing is settled by reading the pull request: landed is success, still
// open and mergeable is not-ready, and the merge is never sent twice.
func TestGitHubBackend_MergePullRequest_Reconciles(t *testing.T) {
	cases := []struct {
		name  string
		merge int
		after string
		want  error
	}{
		{name: "500 then landed", merge: http.StatusInternalServerError, after: "pull_merged.json"},
		{name: "502 then open", merge: http.StatusBadGateway, after: "pull_open.json", want: ErrForgeNotReady},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			backend, stub := newGitHubStub(t)
			stub.sequence("GET "+githubPullPath,
				forgeRaw(http.StatusOK, stub.load("pull_open.json")),
				forgeRaw(http.StatusOK, stub.load(tc.after)))
			stub.json(githubMergePath, tc.merge, nil)

			err := backend.MergePullRequest(context.Background(), githubRepo, 12, squash, githubHeadSHA)
			if !errors.Is(err, tc.want) || (tc.want == nil && err != nil) {
				t.Fatalf("err = %v, want %v", err, tc.want)
			}
			if n := len(stub.requests(githubMergePath)); n != 1 {
				t.Errorf("merges = %d, want 1", n)
			}
		})
	}
}

// TestGitHubBackend_MergePullRequest_AlreadyLanded proves a merge that landed
// under an earlier attempt is success without a second merge.
func TestGitHubBackend_MergePullRequest_AlreadyLanded(t *testing.T) {
	backend, stub := newGitHubStub(t)
	stub.fixture("GET "+githubPullPath, http.StatusOK, "pull_merged.json")

	if err := backend.MergePullRequest(context.Background(), githubRepo, 12, squash, githubHeadSHA); err != nil {
		t.Fatalf("MergePullRequest: %v", err)
	}
	if len(stub.writes()) != 0 {
		t.Errorf("writes = %+v, want none", stub.writes())
	}
}

// TestGitHubBackend_MergePullRequest_Refusals covers a merge method GitHub
// lacks, no reviewed head, an unreadable pull, another refusal, and a merge
// the read-back says did not happen.
func TestGitHubBackend_MergePullRequest_Refusals(t *testing.T) {
	ctx := context.Background()
	backend, stub := newGitHubStub(t)
	if err := backend.MergePullRequest(ctx, githubRepo, 12, MergeSpec{Method: "fast-forward-only"}, githubHeadSHA); !errors.Is(err, ErrForgeUnsupported) {
		t.Errorf("method err = %v, want ErrForgeUnsupported", err)
	}
	if err := backend.MergePullRequest(ctx, githubRepo, 12, squash, ""); !errors.Is(err, ErrInvalidInput) {
		t.Errorf("no head err = %v, want ErrInvalidInput", err)
	}
	if err := backend.MergePullRequest(ctx, githubRepo, 12, squash, githubHeadSHA); !errors.Is(err, ErrNotFound) {
		t.Errorf("missing pull err = %v, want ErrNotFound", err)
	}

	stub.fixture("GET "+githubPullPath, http.StatusOK, "pull_open.json")
	stub.json(githubMergePath, http.StatusForbidden, nil)
	if err := backend.MergePullRequest(ctx, githubRepo, 12, squash, githubHeadSHA); forgeStatusOf(err) != http.StatusForbidden {
		t.Errorf("refused err = %v, want the 403", err)
	}

	stub.json(githubMergePath, http.StatusOK, nil)
	if err := backend.MergePullRequest(ctx, githubRepo, 12, squash, githubHeadSHA); !errors.Is(err, ErrForgeWriteNotApplied) {
		t.Errorf("not merged err = %v, want ErrForgeWriteNotApplied", err)
	}
	stub.sequence("GET "+githubPullPath,
		forgeRaw(http.StatusOK, stub.load("pull_open.json")), forgeJSON(http.StatusUnauthorized, nil))
	if err := backend.MergePullRequest(ctx, githubRepo, 12, squash, githubHeadSHA); forgeStatusOf(err) != http.StatusUnauthorized {
		t.Errorf("read-back err = %v, want the 401", err)
	}
}

// =============================================================================
// ArmMerge and DisarmMerge (plan #2364 S3)
// =============================================================================

// githubGraphQLKey is where the stub serves GitHub's GraphQL: the adapter's
// base URL ends in /api/v3, so its GraphQL lives at the host's /api/graphql.
const githubGraphQLKey = "POST /api/graphql"

// githubGraphQLFake answers the adapter's GraphQL calls from a little state:
// the pull request, the merge queue on its base, and what is armed on it.
type githubGraphQLFake struct {
	mu sync.Mutex
	// noViewer omits the viewer from a read; noActor answers an arming
	// with no actor, as a partial GraphQL answer can.
	noViewer, noActor bool
	state             string // OPEN, CLOSED or MERGED
	head              string
	queueMethod       string // the base's queue merge method; empty is no queue
	autoMerge         bool
	queued            bool

	// autoMergeBy and autoMergeMethod are who enabled the auto-merge and by
	// which method; empty is the factory's identity and SQUASH.
	autoMergeBy     string
	autoMergeMethod string
	// autoMergeByType is the enabling actor's GraphQL type; empty is Bot
	// for the factory's login and User for any other.
	autoMergeByType string
	// queuedBy and queuedByType are who queued the pull request; empty is
	// the factory's identity as a Bot.
	queuedBy     string
	queuedByType string

	// failMutations answers every mutation with a GraphQL error.
	failMutations bool
	// mutationAnswer, when set, is the raw body every mutation is answered
	// with instead of its confirming field; mutationNoEffect makes every
	// mutation change nothing.
	mutationAnswer   *string
	mutationNoEffect bool
	// queueAnswer, when set, is the raw body the merge queue read gets.
	queueAnswer *string
	// failReads answers every read with a GraphQL error.
	failReads bool
	// notFound answers every read with GitHub's NOT_FOUND GraphQL error.
	notFound bool

	// baseRef is the base branch's protection as the pull request read
	// reports it; nil is a classic rule that requires one approval and
	// dismisses stale reviews, the guard ArmMerge needs.
	baseRef map[string]any
}

// githubClassicGuard is a classic protection rule that requires one
// approval, dismisses stale reviews, binds administrators and grants no
// bypass.
func githubClassicGuard() map[string]any {
	return map[string]any{
		"branchProtectionRule": map[string]any{
			"requiresApprovingReviews": true, "requiredApprovingReviewCount": 1,
			"dismissesStaleReviews": true, "requireLastPushApproval": false,
			"isAdminEnforced": true, "bypassPullRequestAllowances": map[string]any{"totalCount": 0},
		},
		"rules": map[string]any{"nodes": []any{}},
	}
}

// githubGraphQLRequest is a decoded GraphQL request body.
type githubGraphQLRequest struct {
	Query     string         `json:"query"`
	Variables map[string]any `json:"variables"`
}

// serve answers from the body the stub recorded: the stub has already read
// the request's own body by the time a handler runs.
func (f *githubGraphQLFake) serve(t *testing.T, stub *forgeStub) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		calls := stub.requests(githubGraphQLKey)
		var req githubGraphQLRequest
		if len(calls) == 0 {
			t.Errorf("graphql call not recorded")
		} else if err := json.Unmarshal([]byte(calls[len(calls)-1].Body), &req); err != nil {
			t.Errorf("graphql body: %v", err)
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		failed := map[string]any{"data": nil, "errors": []map[string]string{{"message": "something went wrong"}}}
		if strings.HasPrefix(strings.TrimSpace(req.Query), "mutation") {
			if f.failMutations {
				forgeJSON(http.StatusOK, failed)(w, r)
				return
			}
			var field string
			effect := func(apply func()) {
				if !f.mutationNoEffect {
					apply()
				}
			}
			switch {
			case strings.Contains(req.Query, "enqueuePullRequest("):
				field = "enqueuePullRequest"
				effect(func() { f.queued, f.queuedBy, f.queuedByType = true, "", "" })
			case strings.Contains(req.Query, "enablePullRequestAutoMerge("):
				field = "enablePullRequestAutoMerge"
				effect(func() { f.autoMerge, f.autoMergeBy, f.autoMergeByType = true, "", "" })
			case strings.Contains(req.Query, "dequeuePullRequest("):
				field = "dequeuePullRequest"
				effect(func() { f.queued = false })
			case strings.Contains(req.Query, "disablePullRequestAutoMerge("):
				field = "disablePullRequestAutoMerge"
				effect(func() { f.autoMerge = false })
			default:
				t.Errorf("unexpected mutation %q", req.Query)
			}
			if f.mutationAnswer != nil {
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(*f.mutationAnswer))
				return
			}
			forgeJSON(http.StatusOK, map[string]any{"data": map[string]any{field: map[string]any{"clientMutationId": nil}}})(w, r)
			return
		}
		if f.failReads {
			forgeJSON(http.StatusOK, map[string]any{"errors": []map[string]string{{"message": "Could not resolve to a PullRequest"}}})(w, r)
			return
		}
		if f.notFound {
			forgeJSON(http.StatusOK, map[string]any{"data": map[string]any{"repository": map[string]any{"pullRequest": nil}},
				"errors": []map[string]string{{"type": "NOT_FOUND", "message": "Could not resolve to a PullRequest with the number of 12."}}})(w, r)
			return
		}
		if strings.Contains(req.Query, "mergeQueue(") && f.queueAnswer != nil {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(*f.queueAnswer))
			return
		}
		if strings.Contains(req.Query, "mergeQueue(") {
			var queue any
			if f.queueMethod != "" {
				queue = map[string]any{"id": "MQ_1", "configuration": map[string]any{"mergeMethod": f.queueMethod}}
			}
			forgeJSON(http.StatusOK, map[string]any{"data": map[string]any{"repository": map[string]any{"mergeQueue": queue}}})(w, r)
			return
		}
		pull := map[string]any{
			"id": "PR_12", "state": f.state, "headRefOid": f.head, "baseRefName": "main",
			"autoMergeRequest": nil, "mergeQueueEntry": nil, "baseRef": githubClassicGuard(),
		}
		if f.baseRef != nil {
			pull["baseRef"] = f.baseRef
		}
		if f.autoMerge {
			by, method := githubFactoryLogin, "SQUASH"
			if f.autoMergeBy != "" {
				by = f.autoMergeBy
			}
			if f.autoMergeMethod != "" {
				method = f.autoMergeMethod
			}
			pull["autoMergeRequest"] = map[string]any{"enabledAt": "2026-12-09T00:00:00Z", "mergeMethod": method,
				"enabledBy": map[string]any{"__typename": githubActorType(by, f.autoMergeByType), "login": by}}
		}
		if f.queued {
			by := githubFactoryLogin
			if f.queuedBy != "" {
				by = f.queuedBy
			}
			pull["mergeQueueEntry"] = map[string]any{"id": "MQE_1",
				"enqueuer": map[string]any{"__typename": githubActorType(by, f.queuedByType), "login": by}}
		}
		if f.noActor {
			if f.autoMerge {
				pull["autoMergeRequest"].(map[string]any)["enabledBy"] = nil
			}
			if f.queued {
				pull["mergeQueueEntry"].(map[string]any)["enqueuer"] = nil
			}
		}
		data := map[string]any{"repository": map[string]any{"pullRequest": pull}}
		if !f.noViewer {
			data["viewer"] = map[string]any{"login": githubFactoryLogin + "[bot]"}
		}
		forgeJSON(http.StatusOK, map[string]any{"data": data})(w, r)
	}
}

// githubFactoryLogin is the bot login the fake's token acts as; GraphQL
// reports it with "[bot]" as the viewer and without it as an actor.
const githubFactoryLogin = "factory-app"

// githubActorType is the GraphQL type the fake reports for an actor: typ
// when set, else Bot for the factory's login and User for any other.
func githubActorType(login, typ string) string {
	switch {
	case typ != "":
		return typ
	case login == githubFactoryLogin:
		return "Bot"
	default:
		return "User"
	}
}

// githubMutations returns the GraphQL requests that were mutations naming
// the given field.
func githubMutations(t *testing.T, stub *forgeStub, field string) []githubGraphQLRequest {
	t.Helper()
	var matched []githubGraphQLRequest
	for _, call := range stub.requests(githubGraphQLKey) {
		var req githubGraphQLRequest
		if err := json.Unmarshal([]byte(call.Body), &req); err != nil {
			t.Fatalf("graphql body %q: %v", call.Body, err)
		}
		if strings.HasPrefix(strings.TrimSpace(req.Query), "mutation") &&
			(field == "" || strings.Contains(req.Query, field+"(")) {
			matched = append(matched, req)
		}
	}
	return matched
}

// githubMutationInput is the input object a mutation sent.
func githubMutationInput(t *testing.T, req githubGraphQLRequest) map[string]any {
	t.Helper()
	input, ok := req.Variables["input"].(map[string]any)
	if !ok {
		t.Fatalf("mutation variables = %v, want an input object", req.Variables)
	}
	return input
}

// newGitHubArmStub is a GitHub stub whose GraphQL is served by fake.
func newGitHubArmStub(t *testing.T, fake *githubGraphQLFake) (*GitHubBackend, *forgeStub) {
	t.Helper()
	backend, stub := newGitHubStub(t)
	stub.handle(githubGraphQLKey, fake.serve(t, stub))
	return backend, stub
}

// TestGitHubGraphQLEndpoint maps the REST root to GitHub's GraphQL route on
// github.com and on GitHub Enterprise alike.
func TestGitHubGraphQLEndpoint(t *testing.T) {
	for base, want := range map[string]string{
		"https://api.github.com":              "https://api.github.com/graphql",
		"https://api.github.com/":             "https://api.github.com/graphql",
		"https://ghe.example.com/api/v3":      "https://ghe.example.com/api/graphql",
		"https://ghe.example.com/api/v3/":     "https://ghe.example.com/api/graphql",
		"http://127.0.0.1:8080/prefix/api/v3": "http://127.0.0.1:8080/prefix/api/graphql",
	} {
		if got := githubGraphQLEndpoint(base); got != want {
			t.Errorf("githubGraphQLEndpoint(%q) = %q, want %q", base, got, want)
		}
	}
}

// TestGitHubArmMerge_AutoMergeWhenNoQueue proves a base without a merge queue
// has auto-merge enabled, pinned to the reviewed head with the squash method,
// and that a merged pull arms nothing and a closed one is refused.
func TestGitHubArmMerge_AutoMergeWhenNoQueue(t *testing.T) {
	fake := &githubGraphQLFake{state: "OPEN", head: githubHeadSHA}
	backend, stub := newGitHubArmStub(t, fake)

	if err := backend.ArmMerge(context.Background(), githubRepo, 12, squash, githubHeadSHA); err != nil {
		t.Fatalf("ArmMerge: %v", err)
	}
	if n := len(githubMutations(t, stub, "enqueuePullRequest")); n != 0 {
		t.Errorf("enqueues = %d, want none without a queue", n)
	}
	enabled := githubMutations(t, stub, "enablePullRequestAutoMerge")
	if len(enabled) != 1 {
		t.Fatalf("auto-merge enables = %d, want 1", len(enabled))
	}
	input := githubMutationInput(t, enabled[0])
	if input["expectedHeadOid"] != githubHeadSHA || input["mergeMethod"] != "SQUASH" || input["pullRequestId"] != "PR_12" {
		t.Errorf("input = %v, want the pinned head and SQUASH", input)
	}
	if input["commitHeadline"] != squash.CommitTitle {
		t.Errorf("commitHeadline = %v, want %q", input["commitHeadline"], squash.CommitTitle)
	}
	if len(stub.requests("PUT "+githubPullPath+"/merge")) != 0 || len(stub.requests("DELETE "+githubHeadRef)) != 0 {
		t.Error("ArmMerge merged or deleted the branch")
	}

	merged, mergedStub := newGitHubArmStub(t, &githubGraphQLFake{state: "MERGED", head: githubHeadSHA})
	if err := merged.ArmMerge(context.Background(), githubRepo, 12, squash, githubHeadSHA); err != nil {
		t.Errorf("merged pull: %v, want nil", err)
	}
	if n := len(githubMutations(t, mergedStub, "")); n != 0 {
		t.Errorf("merged pull mutations = %d, want none", n)
	}
	closed, closedStub := newGitHubArmStub(t, &githubGraphQLFake{state: "CLOSED", head: githubHeadSHA})
	if err := closed.ArmMerge(context.Background(), githubRepo, 12, squash, githubHeadSHA); !errors.Is(err, ErrInvalidInput) {
		t.Errorf("closed pull err = %v, want ErrInvalidInput", err)
	}
	if n := len(githubMutations(t, closedStub, "")); n != 0 {
		t.Errorf("closed pull mutations = %d, want none", n)
	}
}

// TestGitHubArmMerge_EnqueueOnQueuedBase proves a base with a merge queue
// has the pull request enqueued, pinned to the reviewed head.
func TestGitHubArmMerge_EnqueueOnQueuedBase(t *testing.T) {
	fake := &githubGraphQLFake{state: "OPEN", head: githubHeadSHA, queueMethod: "SQUASH"}
	backend, stub := newGitHubArmStub(t, fake)

	if err := backend.ArmMerge(context.Background(), githubRepo, 12, squash, githubHeadSHA); err != nil {
		t.Fatalf("ArmMerge: %v", err)
	}
	if n := len(githubMutations(t, stub, "enablePullRequestAutoMerge")); n != 0 {
		t.Errorf("auto-merge enables = %d, want none on a queued base", n)
	}
	enqueued := githubMutations(t, stub, "enqueuePullRequest")
	if len(enqueued) != 1 {
		t.Fatalf("enqueues = %d, want 1", len(enqueued))
	}
	input := githubMutationInput(t, enqueued[0])
	if input["expectedHeadOid"] != githubHeadSHA || input["pullRequestId"] != "PR_12" {
		t.Errorf("input = %v, want the pinned head", input)
	}
}

// TestGitHubArmMerge_QueueMethodMismatchUnsupported proves a queue that would
// land the pull request by another method than the spec's is refused, not
// joined.
func TestGitHubArmMerge_QueueMethodMismatchUnsupported(t *testing.T) {
	fake := &githubGraphQLFake{state: "OPEN", head: githubHeadSHA, queueMethod: "MERGE"}
	backend, stub := newGitHubArmStub(t, fake)

	err := backend.ArmMerge(context.Background(), githubRepo, 12, squash, githubHeadSHA)
	if !errors.Is(err, ErrForgeUnsupported) {
		t.Fatalf("err = %v, want ErrForgeUnsupported", err)
	}
	if n := len(githubMutations(t, stub, "")); n != 0 {
		t.Errorf("mutations = %d, want none", n)
	}
}

// TestGitHubArmMerge_MovedHeadArmsNothing proves a head past the reviewed one
// is HeadMovedError with no mutation sent, and that a mutation GitHub refuses
// is HeadMovedError when the head has moved since the read.
func TestGitHubArmMerge_MovedHeadArmsNothing(t *testing.T) {
	fake := &githubGraphQLFake{state: "OPEN", head: githubMovedSHA}
	backend, stub := newGitHubArmStub(t, fake)

	err := backend.ArmMerge(context.Background(), githubRepo, 12, squash, githubHeadSHA)
	var moved *HeadMovedError
	if !errors.As(err, &moved) || moved.Current != shortSHA(githubMovedSHA) || moved.Reviewed != shortSHA(githubHeadSHA) {
		t.Fatalf("err = %v, want HeadMovedError naming both commits", err)
	}
	if n := len(githubMutations(t, stub, "")); n != 0 {
		t.Errorf("mutations = %d, want none", n)
	}

	refused := &githubGraphQLFake{state: "OPEN", head: githubHeadSHA, failMutations: true}
	backend, stub = newGitHubArmStub(t, refused)
	stub.json("GET "+githubPullPath, http.StatusOK, githubPullAs(t, stub, "pull_open.json", map[string]any{
		"head": map[string]any{"ref": "issue/41-retry-upload", "sha": githubMovedSHA},
	}))
	err = backend.ArmMerge(context.Background(), githubRepo, 12, squash, githubHeadSHA)
	if !errors.As(err, &moved) || moved.Current != shortSHA(githubMovedSHA) {
		t.Errorf("refused mutation on a moved head err = %v, want HeadMovedError", err)
	}
}

// TestGitHubArmMerge_RefusesBeforeAnyRequest proves an unknown merge method
// and an empty head are refused before GitHub is asked anything.
func TestGitHubArmMerge_RefusesBeforeAnyRequest(t *testing.T) {
	backend, stub := newGitHubArmStub(t, &githubGraphQLFake{state: "OPEN", head: githubHeadSHA})
	ctx := context.Background()
	if err := backend.ArmMerge(ctx, githubRepo, 12, MergeSpec{Method: "fast-forward-only"}, githubHeadSHA); !errors.Is(err, ErrForgeUnsupported) {
		t.Errorf("method err = %v, want ErrForgeUnsupported", err)
	}
	if err := backend.ArmMerge(ctx, githubRepo, 12, squash, ""); !errors.Is(err, ErrInvalidInput) {
		t.Errorf("no head err = %v, want ErrInvalidInput", err)
	}
	if n := len(stub.requests(githubGraphQLKey)) + len(stub.writes()); n != 0 {
		t.Errorf("requests = %d, want none", n)
	}
}

// TestGitHubArmMerge_GraphQLErrorsAreErrors proves a 200 carrying GraphQL
// errors is an error that names the messages and never the token, on a read
// and on a mutation against an unmoved head.
func TestGitHubArmMerge_GraphQLErrorsAreErrors(t *testing.T) {
	backend, _ := newGitHubArmStub(t, &githubGraphQLFake{failReads: true})
	err := backend.ArmMerge(context.Background(), githubRepo, 12, squash, githubHeadSHA)
	if err == nil || !strings.Contains(err.Error(), "Could not resolve to a PullRequest") {
		t.Fatalf("read err = %v, want the GraphQL message", err)
	}
	if strings.Contains(err.Error(), githubTestToken) {
		t.Errorf("err carries the token: %v", err)
	}

	backend, stub := newGitHubArmStub(t, &githubGraphQLFake{state: "OPEN", head: githubHeadSHA, failMutations: true})
	stub.fixture("GET "+githubPullPath, http.StatusOK, "pull_open.json")
	err = backend.ArmMerge(context.Background(), githubRepo, 12, squash, githubHeadSHA)
	var moved *HeadMovedError
	if err == nil || errors.As(err, &moved) || !strings.Contains(err.Error(), "something went wrong") {
		t.Errorf("mutation err = %v, want the GraphQL message", err)
	}
}

// TestGitHubDisarmMerge_Idempotent proves disarming twice dequeues or
// disables once, and that a pull with nothing armed is left alone.
func TestGitHubDisarmMerge_Idempotent(t *testing.T) {
	ctx := context.Background()
	backend, stub := newGitHubArmStub(t, &githubGraphQLFake{state: "OPEN", head: githubHeadSHA, autoMerge: true})
	for range 2 {
		if err := backend.DisarmMerge(ctx, githubRepo, 12); err != nil {
			t.Fatalf("DisarmMerge: %v", err)
		}
	}
	disabled := githubMutations(t, stub, "disablePullRequestAutoMerge")
	if len(disabled) != 1 || len(githubMutations(t, stub, "")) != 1 {
		t.Fatalf("mutations = %d disables of %d, want one disable", len(disabled), len(githubMutations(t, stub, "")))
	}
	if input := githubMutationInput(t, disabled[0]); input["pullRequestId"] != "PR_12" {
		t.Errorf("disable input = %v", input)
	}

	backend, stub = newGitHubArmStub(t, &githubGraphQLFake{state: "OPEN", head: githubHeadSHA, queued: true})
	for range 2 {
		if err := backend.DisarmMerge(ctx, githubRepo, 12); err != nil {
			t.Fatalf("DisarmMerge queued: %v", err)
		}
	}
	dequeued := githubMutations(t, stub, "dequeuePullRequest")
	if len(dequeued) != 1 || len(githubMutations(t, stub, "")) != 1 {
		t.Fatalf("dequeues = %d, want one mutation", len(dequeued))
	}
	if input := githubMutationInput(t, dequeued[0]); input["id"] != "PR_12" {
		t.Errorf("dequeue input = %v", input)
	}

	backend, stub = newGitHubArmStub(t, &githubGraphQLFake{state: "OPEN", head: githubHeadSHA})
	if err := backend.DisarmMerge(ctx, githubRepo, 12); err != nil || len(githubMutations(t, stub, "")) != 0 {
		t.Errorf("nothing armed: %v with %d mutations", err, len(githubMutations(t, stub, "")))
	}
}

// TestGitHubArmMerge_RefusesABaseThatKeepsStaleApprovals proves nothing is
// armed on a base whose protection, classic or ruleset, does not require an
// approval that a push withdraws, and that a ruleset that does is enough.
func TestGitHubArmMerge_RefusesABaseThatKeepsStaleApprovals(t *testing.T) {
	classicWith := func(requires bool, count int, dismiss, lastPush, adminEnforced bool, bypass int) map[string]any {
		return map[string]any{
			"branchProtectionRule": map[string]any{
				"requiresApprovingReviews": requires, "requiredApprovingReviewCount": count,
				"dismissesStaleReviews": dismiss, "requireLastPushApproval": lastPush,
				"isAdminEnforced": adminEnforced, "bypassPullRequestAllowances": map[string]any{"totalCount": bypass},
			},
			"rules": map[string]any{"nodes": []any{}},
		}
	}
	classic := func(requires bool, count int, dismiss, lastPush bool) map[string]any {
		return classicWith(requires, count, dismiss, lastPush, true, 0)
	}
	rulesetWith := func(count int, dismiss, lastPush bool, set any) map[string]any {
		return map[string]any{
			"branchProtectionRule": nil,
			"rules": map[string]any{"nodes": []any{
				map[string]any{"type": "REQUIRED_SIGNATURES", "parameters": nil},
				map[string]any{"type": "PULL_REQUEST", "parameters": map[string]any{
					"requiredApprovingReviewCount": count, "dismissStaleReviewsOnPush": dismiss, "requireLastPushApproval": lastPush,
				}, "repositoryRuleset": set},
			}},
		}
	}
	enforced := func(enforcement string, bypass int) map[string]any {
		return map[string]any{"enforcement": enforcement, "bypassActors": map[string]any{"totalCount": bypass}}
	}
	ruleset := func(count int, dismiss, lastPush bool) map[string]any {
		return rulesetWith(count, dismiss, lastPush, enforced("ACTIVE", 0))
	}
	cases := map[string]struct {
		baseRef map[string]any
		armed   bool
	}{
		"no protection":                       {map[string]any{"branchProtectionRule": nil, "rules": map[string]any{"nodes": []any{}}}, false},
		"no base ref reported":                {map[string]any{}, false},
		"classic rule keeps stale approvals":  {classic(true, 1, false, false), false},
		"classic rule requires no approval":   {classic(false, 0, true, true), false},
		"classic rule requires last push":     {classic(true, 1, false, true), true},
		"ruleset keeps stale approvals":       {ruleset(1, false, false), false},
		"ruleset requires no approval":        {ruleset(0, true, true), false},
		"ruleset dismisses stale approvals":   {ruleset(2, true, false), true},
		"ruleset requires last push approval": {ruleset(1, false, true), true},
		// A rule someone may bypass guards nothing: the factory's own
		// identity could be among them.
		"classic rule not enforced on admins": {classicWith(true, 1, true, false, false, 0), false},
		"classic rule grants a bypass":        {classicWith(true, 1, true, false, true, 1), false},
		"ruleset only evaluated":              {rulesetWith(1, true, false, enforced("EVALUATE", 0)), false},
		"ruleset disabled":                    {rulesetWith(1, true, false, enforced("DISABLED", 0)), false},
		"ruleset lists a bypass actor":        {rulesetWith(1, true, false, enforced("ACTIVE", 1)), false},
		"ruleset not reported":                {rulesetWith(1, true, false, nil), false},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			backend, stub := newGitHubArmStub(t, &githubGraphQLFake{state: "OPEN", head: githubHeadSHA, baseRef: tc.baseRef})
			err := backend.ArmMerge(context.Background(), githubRepo, 12, squash, githubHeadSHA)
			mutations := len(githubMutations(t, stub, ""))
			if tc.armed {
				if err != nil || mutations != 1 {
					t.Fatalf("err = %v with %d mutations, want armed once", err, mutations)
				}
				return
			}
			if !errors.Is(err, ErrForgeUnsupported) || !strings.Contains(err.Error(), "main") {
				t.Errorf("err = %v, want ErrForgeUnsupported naming the base", err)
			}
			if mutations != 0 {
				t.Errorf("mutations = %d, want none", mutations)
			}
		})
	}
}

// TestGitHubArmMerge_AlreadyArmedIsNil proves a pull request whose auto-merge
// is already enabled on the reviewed head is nil with no second enable,
// which GitHub would refuse.
func TestGitHubArmMerge_AlreadyArmedIsNil(t *testing.T) {
	backend, stub := newGitHubArmStub(t, &githubGraphQLFake{state: "OPEN", head: githubHeadSHA, autoMerge: true})
	if err := backend.ArmMerge(context.Background(), githubRepo, 12, squash, githubHeadSHA); err != nil {
		t.Fatalf("ArmMerge: %v, want nil", err)
	}
	if n := len(githubMutations(t, stub, "")); n != 0 {
		t.Errorf("mutations = %d, want none", n)
	}
}

// TestGitHubArmMerge_AnotherActorsAutoMergeIsNotArmed proves an auto-merge
// someone else enabled, or one enabled by another method, is neither
// counted as this arming nor taken over: ArmMerge refuses and sends no
// mutation.
func TestGitHubArmMerge_AnotherActorsAutoMergeIsNotArmed(t *testing.T) {
	for name, fake := range map[string]*githubGraphQLFake{
		"enabled by a person":       {state: "OPEN", head: githubHeadSHA, autoMerge: true, autoMergeBy: "octocat"},
		"enabled by another method": {state: "OPEN", head: githubHeadSHA, autoMerge: true, autoMergeMethod: "MERGE"},
		"enabled by a person whose login is the App's slug": {state: "OPEN", head: githubHeadSHA, autoMerge: true,
			autoMergeBy: githubFactoryLogin, autoMergeByType: "User"},
	} {
		t.Run(name, func(t *testing.T) {
			backend, stub := newGitHubArmStub(t, fake)
			err := backend.ArmMerge(context.Background(), githubRepo, 12, squash, githubHeadSHA)
			if !errors.Is(err, ErrForgeUnsupported) {
				t.Fatalf("ArmMerge: %v, want ErrForgeUnsupported", err)
			}
			if n := len(githubMutations(t, stub, "")); n != 0 {
				t.Errorf("mutations = %d, want none", n)
			}
		})
	}
}

// TestGitHubArmMerge_QueueEntry proves a pull request already in the merge
// queue is this arming only when the factory's own identity queued it: an
// entry a person queued, or a person whose login is the App's slug, is
// refused with no mutation, so the caller never records it as its own.
func TestGitHubArmMerge_QueueEntry(t *testing.T) {
	t.Run("queued by the factory", func(t *testing.T) {
		backend, stub := newGitHubArmStub(t, &githubGraphQLFake{state: "OPEN", head: githubHeadSHA, queueMethod: "SQUASH", queued: true})
		if err := backend.ArmMerge(context.Background(), githubRepo, 12, squash, githubHeadSHA); err != nil {
			t.Fatalf("ArmMerge: %v, want nil", err)
		}
		if n := len(githubMutations(t, stub, "")); n != 0 {
			t.Errorf("mutations = %d, want none", n)
		}
	})
	for name, fake := range map[string]*githubGraphQLFake{
		"queued by a person": {state: "OPEN", head: githubHeadSHA, queueMethod: "SQUASH", queued: true, queuedBy: "octocat"},
		"queued by a person whose login is the App's slug": {state: "OPEN", head: githubHeadSHA, queueMethod: "SQUASH", queued: true,
			queuedBy: githubFactoryLogin, queuedByType: "User"},
	} {
		t.Run(name, func(t *testing.T) {
			backend, stub := newGitHubArmStub(t, fake)
			err := backend.ArmMerge(context.Background(), githubRepo, 12, squash, githubHeadSHA)
			if !errors.Is(err, ErrForgeUnsupported) || !strings.Contains(err.Error(), "merge queue entry") {
				t.Fatalf("ArmMerge: %v, want ErrForgeUnsupported naming the queue entry", err)
			}
			if n := len(githubMutations(t, stub, "")); n != 0 {
				t.Errorf("mutations = %d, want none", n)
			}
		})
	}
}

// TestGitHubGraphQL_UnknownOperationIsRefused proves a GraphQL request under
// a name with no write policy of its own is refused before it is sent,
// never sent under the replayable read policy.
func TestGitHubGraphQL_UnknownOperationIsRefused(t *testing.T) {
	backend, stub := newGitHubArmStub(t, &githubGraphQLFake{state: "OPEN", head: githubHeadSHA})
	err := backend.githubGraphQL(context.Background(), "MergeBranch", githubDequeueMutation, map[string]any{}, "dequeuePullRequest", nil)
	var invalid *InvalidInputError
	if !errors.As(err, &invalid) {
		t.Fatalf("err = %v, want InvalidInputError", err)
	}
	if n := len(stub.requests(githubGraphQLKey)); n != 0 {
		t.Errorf("requests = %d, want none sent", n)
	}
}

// TestGitHubGraphQL_IncompleteAnswerIsNotConfirmation proves an empty body,
// an empty object, null data or data without the mutation's own field never
// counts as an arm or disarm GitHub confirmed: the write is reconciled by
// reading the pull request again, so one that did not take effect is an
// IncompleteResponseError and one that did is nil.
func TestGitHubGraphQL_IncompleteAnswerIsNotConfirmation(t *testing.T) {
	ctx := context.Background()
	for _, answer := range []string{"", "{}", `{"data":null}`, `{"data":{}}`, `{"data":{"enqueuePullRequest":null,"disablePullRequestAutoMerge":null}}`} {
		for _, noEffect := range []bool{true, false} {
			name := "answer " + strconv.Quote(answer) + ", took effect " + strconv.FormatBool(!noEffect)
			t.Run("arm on a queue: "+name, func(t *testing.T) {
				a := answer
				backend, _ := newGitHubArmStub(t, &githubGraphQLFake{state: "OPEN", head: githubHeadSHA, queueMethod: "SQUASH",
					mutationAnswer: &a, mutationNoEffect: noEffect})
				err := backend.ArmMerge(ctx, githubRepo, 12, squash, githubHeadSHA)
				if noEffect && !errors.Is(err, ErrIncompleteResponse) {
					t.Fatalf("ArmMerge = %v, want ErrIncompleteResponse", err)
				}
				if !noEffect && err != nil {
					t.Fatalf("ArmMerge = %v, want nil once the re-read shows the factory's entry", err)
				}
			})
			t.Run("disarm an auto-merge: "+name, func(t *testing.T) {
				a := answer
				backend, _ := newGitHubArmStub(t, &githubGraphQLFake{state: "OPEN", head: githubHeadSHA, autoMerge: true,
					mutationAnswer: &a, mutationNoEffect: noEffect})
				err := backend.DisarmMerge(ctx, githubRepo, 12)
				if noEffect && !errors.Is(err, ErrIncompleteResponse) {
					t.Fatalf("DisarmMerge = %v, want ErrIncompleteResponse", err)
				}
				if !noEffect && err != nil {
					t.Fatalf("DisarmMerge = %v, want nil once the re-read shows no auto-merge", err)
				}
			})
		}
	}
	for _, answer := range []string{"", "{}", `{"data":null}`, `{"data":{"repository":null}}`} {
		t.Run("a queue lookup answered "+strconv.Quote(answer)+" is not no queue", func(t *testing.T) {
			a := answer
			backend, stub := newGitHubArmStub(t, &githubGraphQLFake{state: "OPEN", head: githubHeadSHA, queueAnswer: &a})
			err := backend.ArmMerge(ctx, githubRepo, 12, squash, githubHeadSHA)
			if !errors.Is(err, ErrIncompleteResponse) {
				t.Fatalf("ArmMerge = %v, want ErrIncompleteResponse", err)
			}
			if n := len(githubMutations(t, stub, "")); n != 0 {
				t.Errorf("mutations = %d, want none", n)
			}
		})
	}
}

// TestGitHubGraphQL_ErrorEnvelopeIsScrubbed proves a GraphQL error GitHub
// answers with HTTP 200 never carries the credential the request sent into
// the error, for the adapter's token and for one a TokenFunc resolved.
func TestGitHubGraphQL_ErrorEnvelopeIsScrubbed(t *testing.T) {
	const resolved = "ghs_resolvedTestCredential0123456789"
	echo := func(token string) http.HandlerFunc {
		return forgeJSON(http.StatusOK, map[string]any{"data": nil,
			"errors": []map[string]string{{"message": "bad credentials: Bearer " + token}}})
	}
	t.Run("adapter token", func(t *testing.T) {
		backend, stub := newGitHubStub(t)
		stub.handle(githubGraphQLKey, echo(githubTestToken))
		err := backend.DisarmMerge(context.Background(), githubRepo, 12)
		if err == nil || strings.Contains(err.Error(), githubTestToken) || !strings.Contains(err.Error(), "[redacted]") {
			t.Fatalf("DisarmMerge = %v, want a GraphQL error with the token redacted", err)
		}
	})
	t.Run("resolved token", func(t *testing.T) {
		stub := newForgeStub(t, githubAPIRoot, "github")
		backend, err := NewGitHubBackend(GitHubConfig{
			BaseURL:   stub.api(),
			TokenFunc: func(context.Context) (string, error) { return resolved, nil },
			Waiter:    &immediateWaiter{},
		})
		if err != nil {
			t.Fatalf("NewGitHubBackend: %v", err)
		}
		stub.handle(githubGraphQLKey, echo(resolved))
		err = backend.DisarmMerge(context.Background(), githubRepo, 12)
		if err == nil || strings.Contains(err.Error(), resolved) || !strings.Contains(err.Error(), "[redacted]") {
			t.Fatalf("DisarmMerge = %v, want a GraphQL error with the resolved token redacted", err)
		}
	})
}

// TestGitHubDisarmMerge_UnknownOwnershipIsIncomplete proves a read that
// omits the viewer, or an arming's actor, is reported incomplete and sends
// no mutation, rather than reading as "nothing of ours is armed", which
// would let the caller drop the record of an arming still active.
func TestGitHubDisarmMerge_UnknownOwnershipIsIncomplete(t *testing.T) {
	ctx := context.Background()
	for name, fake := range map[string]*githubGraphQLFake{
		"no viewer, auto-merge":     {state: "OPEN", head: githubHeadSHA, autoMerge: true, noViewer: true},
		"no viewer, queued":         {state: "OPEN", head: githubHeadSHA, queued: true, noViewer: true},
		"no viewer, nothing armed":  {state: "OPEN", head: githubHeadSHA, noViewer: true},
		"auto-merge with no actor":  {state: "OPEN", head: githubHeadSHA, autoMerge: true, noActor: true},
		"queue entry with no actor": {state: "OPEN", head: githubHeadSHA, queued: true, noActor: true},
	} {
		t.Run(name, func(t *testing.T) {
			backend, stub := newGitHubArmStub(t, fake)
			if err := backend.DisarmMerge(ctx, githubRepo, 12); !errors.Is(err, ErrIncompleteResponse) {
				t.Fatalf("DisarmMerge = %v, want ErrIncompleteResponse", err)
			}
			if n := len(githubMutations(t, stub, "")); n != 0 {
				t.Errorf("mutations = %d, want none", n)
			}
		})
	}
}

// TestGitHubDisarmMerge_LeavesAnotherActorsArming proves DisarmMerge
// cancels only what the factory's own identity armed: a queue entry or an
// auto-merge a person set, or a person whose login is the App's slug, is
// left in place with no mutation, while the factory's own is cancelled.
func TestGitHubDisarmMerge_LeavesAnotherActorsArming(t *testing.T) {
	ctx := context.Background()
	for name, fake := range map[string]*githubGraphQLFake{
		"queued by a person":          {state: "OPEN", head: githubHeadSHA, queued: true, queuedBy: "octocat"},
		"queued by a slug-named user": {state: "OPEN", head: githubHeadSHA, queued: true, queuedBy: githubFactoryLogin, queuedByType: "User"},
		"auto-merge by a person":      {state: "OPEN", head: githubHeadSHA, autoMerge: true, autoMergeBy: "octocat"},
		"auto-merge by a slug-named user": {state: "OPEN", head: githubHeadSHA, autoMerge: true,
			autoMergeBy: githubFactoryLogin, autoMergeByType: "User"},
	} {
		t.Run(name, func(t *testing.T) {
			queued, autoMerge := fake.queued, fake.autoMerge
			backend, stub := newGitHubArmStub(t, fake)
			if err := backend.DisarmMerge(ctx, githubRepo, 12); err != nil {
				t.Fatalf("DisarmMerge = %v, want nil", err)
			}
			if n := len(githubMutations(t, stub, "")); n != 0 {
				t.Errorf("mutations = %d, want none", n)
			}
			if fake.queued != queued || fake.autoMerge != autoMerge {
				t.Errorf("arming changed: queued %v auto-merge %v", fake.queued, fake.autoMerge)
			}
		})
	}
	for name, fake := range map[string]*githubGraphQLFake{
		"the factory's queue entry": {state: "OPEN", head: githubHeadSHA, queued: true},
		"the factory's auto-merge":  {state: "OPEN", head: githubHeadSHA, autoMerge: true},
	} {
		t.Run(name+" is cancelled", func(t *testing.T) {
			backend, stub := newGitHubArmStub(t, fake)
			if err := backend.DisarmMerge(ctx, githubRepo, 12); err != nil {
				t.Fatalf("DisarmMerge = %v, want nil", err)
			}
			if n := len(githubMutations(t, stub, "")); n != 1 || fake.queued || fake.autoMerge {
				t.Errorf("mutations = %d, queued %v, auto-merge %v; want one cancel", n, fake.queued, fake.autoMerge)
			}
		})
	}
}

// TestGitHubArmMerge_UnguardedBaseIsHeld pins the refusal a consumer of
// NativeMergeQueue holds on: an unguarded base is ErrForgeUnsupported that
// names the base and the missing protection, and the adapter neither arms
// nor merges the pull request another way.
func TestGitHubArmMerge_UnguardedBaseIsHeld(t *testing.T) {
	unguarded := githubClassicGuard()
	unguarded["branchProtectionRule"].(map[string]any)["dismissesStaleReviews"] = false
	backend, stub := newGitHubArmStub(t, &githubGraphQLFake{state: "OPEN", head: githubHeadSHA, baseRef: unguarded})
	err := backend.ArmMerge(context.Background(), githubRepo, 12, squash, githubHeadSHA)
	if !errors.Is(err, ErrForgeUnsupported) || !strings.Contains(err.Error(), "main") ||
		!strings.Contains(err.Error(), "approval that a push withdraws") {
		t.Fatalf("ArmMerge = %v, want ErrForgeUnsupported naming the base and the missing protection", err)
	}
	if n := len(githubMutations(t, stub, "")); n != 0 {
		t.Errorf("mutations = %d, want none", n)
	}
	if n := len(stub.requests(githubMergePath)); n != 0 {
		t.Errorf("REST merges = %d, want none", n)
	}
}

// TestGitHubArmMerge_UnresolvablePullIsNotFound proves GitHub's NOT_FOUND
// GraphQL error is ErrNotFound for ArmMerge and DisarmMerge alike, so the
// webhook's disarm treats a vanished pull request as nothing to undo, and
// that any other GraphQL error is not.
func TestGitHubArmMerge_UnresolvablePullIsNotFound(t *testing.T) {
	ctx := context.Background()
	backend, stub := newGitHubArmStub(t, &githubGraphQLFake{notFound: true})
	if err := backend.DisarmMerge(ctx, githubRepo, 12); !errors.Is(err, ErrNotFound) {
		t.Errorf("DisarmMerge err = %v, want ErrNotFound", err)
	}
	if err := backend.ArmMerge(ctx, githubRepo, 12, squash, githubHeadSHA); !errors.Is(err, ErrNotFound) {
		t.Errorf("ArmMerge err = %v, want ErrNotFound", err)
	}
	if n := len(githubMutations(t, stub, "")); n != 0 {
		t.Errorf("mutations = %d, want none", n)
	}
	backend, _ = newGitHubArmStub(t, &githubGraphQLFake{failReads: true})
	if err := backend.DisarmMerge(ctx, githubRepo, 12); err == nil || errors.Is(err, ErrNotFound) {
		t.Errorf("untyped GraphQL error = %v, want an error that is not ErrNotFound", err)
	}
}

// TestGitHubBackend_DeleteMergedSource_KeepsWorkNobodyMerged proves the
// source branch survives when it moved after the merge, belongs to a fork, or
// is already gone — and that a failed branch read is reported.
func TestGitHubBackend_DeleteMergedSource_KeepsWorkNobodyMerged(t *testing.T) {
	ctx := context.Background()
	spec := squash
	spec.ExpectSourceDeleted = true

	backend, stub := newGitHubStub(t)
	stub.fixture("GET "+githubPullPath, http.StatusOK, "pull_merged.json")
	if err := backend.MergePullRequest(ctx, githubRepo, 12, spec, githubHeadSHA); err != nil {
		t.Fatalf("branch already gone: %v", err)
	}
	stub.json("GET "+githubHeadBranch, http.StatusOK, githubBranchAt("issue/41-retry-upload", githubMovedSHA))
	if err := backend.MergePullRequest(ctx, githubRepo, 12, spec, githubHeadSHA); err != nil {
		t.Fatalf("branch moved: %v", err)
	}
	stub.json("GET "+githubHeadBranch, http.StatusForbidden, nil)
	if err := backend.MergePullRequest(ctx, githubRepo, 12, spec, githubHeadSHA); forgeStatusOf(err) != http.StatusForbidden {
		t.Errorf("unreadable branch err = %v, want the 403", err)
	}

	stub.json("GET "+githubPullPath, http.StatusOK, githubPullAs(t, stub, "pull_merged.json", map[string]any{
		"head": map[string]any{"ref": "issue/41-retry-upload", "sha": githubHeadSHA,
			"repo": map[string]any{"name": "widgets", "owner": map[string]string{"login": "contributor"}}},
	}))
	if err := backend.MergePullRequest(ctx, githubRepo, 12, spec, githubHeadSHA); err != nil {
		t.Fatalf("fork branch: %v", err)
	}
	if n := len(stub.requests("DELETE " + githubHeadRef)); n != 0 {
		t.Errorf("branch deletes = %d, want none", n)
	}
}
