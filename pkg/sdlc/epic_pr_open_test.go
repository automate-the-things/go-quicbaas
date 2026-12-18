// Copyright (c) 2025 Jeremy Hahn
// Copyright (c) 2025 Automate The Things, LLC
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
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

var epicRepo = RepoRef{Owner: "acme", Repo: "widgets"}

// epicForge is a forge that answers only the calls EpicPR may make: any
// other call reaches the nil embedded ForgeBackend and panics, which proves
// EpicPR makes no branch, push, merge, label or close call.
type epicForge struct {
	ForgeBackend
	open    []ForgePullRequest
	created []PullRequestSpec
	next    int
}

func (f *epicForge) Type() ForgeType { return ForgeGitHub }

func (f *epicForge) ListOpenPullRequests(context.Context, RepoRef) ([]ForgePullRequest, error) {
	return append([]ForgePullRequest(nil), f.open...), nil
}

func (f *epicForge) GetPullRequest(_ context.Context, _ RepoRef, number int) (*ForgePullRequest, error) {
	for _, pr := range f.open {
		if pr.Number == number {
			return &pr, nil
		}
	}
	return nil, &NotFoundError{Entity: "pull request"}
}

func (f *epicForge) CreatePullRequest(_ context.Context, repo RepoRef, spec PullRequestSpec) (*ForgePullRequest, error) {
	f.created = append(f.created, spec)
	f.next++
	pr := ForgePullRequest{
		Number: 100 + f.next, Title: spec.Title, Body: spec.Body, State: "open",
		HeadRef: spec.HeadRef, BaseRef: spec.BaseRef, HeadRepo: repo, Draft: spec.Draft,
	}
	f.open = append(f.open, pr)
	return &pr, nil
}

// epicEditForge is an epicForge that can also edit a pull request.
type epicEditForge struct {
	*epicForge
	edits []int
}

func (f *epicEditForge) EditPullRequest(_ context.Context, _ RepoRef, number int, title, body string) (*ForgePullRequest, error) {
	f.edits = append(f.edits, number)
	for i := range f.open {
		if f.open[i].Number == number {
			if title != "" {
				f.open[i].Title = title
			}
			f.open[i].Body = body
			pr := f.open[i]
			return &pr, nil
		}
	}
	return nil, &NotFoundError{Entity: "pull request"}
}

func epicOpenInput() EpicPRInput {
	in := epicBodyInput()
	in.Base = "main"
	in.HeadSHA = "0123456789abcdef0123456789abcdef01234567"
	in.BackupSHA = in.HeadSHA
	return in
}

func TestSF_TR_01_EpicPROpensOnePR(t *testing.T) {
	ctx := context.Background()
	forge := &epicEditForge{epicForge: &epicForge{}}
	in := epicOpenInput()
	branch, err := EpicBranch(in.Epic)
	if err != nil {
		t.Fatalf("EpicBranch: %v", err)
	}

	first, err := EpicPR(ctx, forge, epicRepo, in)
	if err != nil {
		t.Fatalf("first EpicPR: %v", err)
	}
	if !first.Created || first.Updated {
		t.Fatalf("first call: created=%v updated=%v, want an opened pull request", first.Created, first.Updated)
	}
	if first.PullRequest.HeadRef != branch || !first.PullRequest.Draft {
		t.Fatalf("opened %+v, want a draft from %s", first.PullRequest, branch)
	}

	// The second lane's slice lands on the same branch: the same PR is
	// rewritten and nothing is opened.
	in.ChangedPaths = append(in.ChangedPaths, "pkg/sdlc/pr_cap.go", "docs/sdlc/merge-train.md")
	second, err := EpicPR(ctx, forge, epicRepo, in)
	if err != nil {
		t.Fatalf("second EpicPR: %v", err)
	}
	if second.Created || !second.Updated || second.PullRequest.Number != first.PullRequest.Number {
		t.Fatalf("second call: %+v, want PR #%d updated", second, first.PullRequest.Number)
	}
	if want := RenderEpicPRBody(in); second.PullRequest.Body != want {
		t.Errorf("updated body = %q, want %q", second.PullRequest.Body, want)
	}

	// Nothing changed: no write at all.
	third, err := EpicPR(ctx, forge, epicRepo, in)
	if err != nil {
		t.Fatalf("third EpicPR: %v", err)
	}
	if third.Created || third.Updated {
		t.Errorf("third call: created=%v updated=%v, want no write", third.Created, third.Updated)
	}

	if len(forge.created) != 1 || len(forge.edits) != 1 {
		t.Fatalf("creates=%d edits=%d, want 1 and 1", len(forge.created), len(forge.edits))
	}
	for _, spec := range forge.created {
		if strings.HasPrefix(spec.HeadRef, "train/") {
			t.Errorf("a train branch PR was opened: %s", spec.HeadRef)
		}
	}
}

func TestSF_TR_01_EpicPRIgnoresForkWithSameBranch(t *testing.T) {
	in := epicOpenInput()
	branch, _ := EpicBranch(in.Epic)
	forge := &epicEditForge{epicForge: &epicForge{open: []ForgePullRequest{
		{Number: 7, State: "open", HeadRef: branch, BaseRef: "main", HeadRepo: RepoRef{Owner: "mallory", Repo: "widgets"}},
		{Number: 8, State: "open", HeadRef: branch, BaseRef: "main"},
	}}}
	got, err := EpicPR(context.Background(), forge, epicRepo, in)
	if err != nil {
		t.Fatalf("EpicPR: %v", err)
	}
	if !got.Created || len(forge.edits) != 0 {
		t.Fatalf("result %+v, edits %v: want a new PR and the fork's left alone", got, forge.edits)
	}
}

func TestSF_TR_01_EpicPRRefusals(t *testing.T) {
	in := epicOpenInput()
	branch, _ := EpicBranch(in.Epic)
	ours := ForgePullRequest{Number: 9, State: "open", HeadRef: branch, BaseRef: "main", HeadRepo: RepoRef{Owner: "ACME", Repo: "Widgets"}, Title: "old", Body: "old"}

	noBackup := in
	noBackup.BackupSHA = ""
	otherBase := ours
	otherBase.BaseRef = "release"
	twin := ours
	twin.Number = 10

	cases := []struct {
		name  string
		forge ForgeBackend
		repo  RepoRef
		in    EpicPRInput
		want  any
	}{
		{"nil forge", nil, epicRepo, in, new(*InvalidInputError)},
		{"zero repo", &epicForge{}, RepoRef{}, in, new(*InvalidInputError)},
		{"no backup ref", &epicForge{}, epicRepo, noBackup, new(*InvalidInputError)},
		{"other base", &epicEditForge{epicForge: &epicForge{open: []ForgePullRequest{otherBase}}}, epicRepo, in, new(*InvalidInputError)},
		{"two epic PRs", &epicEditForge{epicForge: &epicForge{open: []ForgePullRequest{ours, twin}}}, epicRepo, in, new(*InvalidInputError)},
		{"forge cannot edit", &epicForge{open: []ForgePullRequest{ours}}, epicRepo, in, new(*ForgeUnsupportedError)},
	}
	for _, tc := range cases {
		got, err := EpicPR(context.Background(), tc.forge, tc.repo, tc.in)
		if got != nil || err == nil {
			t.Errorf("%s: got %+v, %v; want an error", tc.name, got, err)
			continue
		}
		switch target := tc.want.(type) {
		case **InvalidInputError:
			if !errors.As(err, target) {
				t.Errorf("%s: err = %v, want *InvalidInputError", tc.name, err)
			}
		case **ForgeUnsupportedError:
			if !errors.As(err, target) {
				t.Errorf("%s: err = %v, want *ForgeUnsupportedError", tc.name, err)
			}
		}
		var writes int
		switch f := tc.forge.(type) {
		case *epicForge:
			writes = len(f.created)
		case *epicEditForge:
			writes = len(f.created) + len(f.edits)
		}
		if writes != 0 {
			t.Errorf("%s: %d writes, want none", tc.name, writes)
		}
	}
}

// TestSF_TR_05_EditPullRequestAdapters proves each adapter rewrites only the
// title and body, with the forge's own method and field names, and reports a
// write the forge did not apply.
func TestSF_TR_05_EditPullRequestAdapters(t *testing.T) {
	// seen is what the handler received; the handler writes it on the
	// server's goroutine, so it is guarded and read through snapshot.
	type seen struct {
		mu           sync.Mutex
		method, path string
		body         map[string]any
	}
	snapshot := func(got *seen) (method, path string, body map[string]any) {
		got.mu.Lock()
		defer got.mu.Unlock()
		return got.method, got.path, got.body
	}
	newServer := func(t *testing.T, gitlab, stale bool, got *seen) *httptest.Server {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			got.mu.Lock()
			defer got.mu.Unlock()
			got.method, got.path = r.Method, r.URL.Path
			got.body = map[string]any{}
			_ = json.NewDecoder(r.Body).Decode(&got.body)
			title, _ := got.body["title"].(string)
			text, _ := got.body["body"].(string)
			if gitlab {
				text, _ = got.body["description"].(string)
			}
			if stale {
				text = "old body"
			}
			w.Header().Set("Content-Type", "application/json")
			if gitlab {
				_ = json.NewEncoder(w).Encode(map[string]any{"iid": 7, "title": title, "description": text, "state": "opened"})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"number": 7, "title": title, "body": text, "state": "open"})
		}))
		t.Cleanup(srv.Close)
		return srv
	}
	build := func(t *testing.T, kind ForgeType, url string) PullRequestEditor {
		var (
			ed  PullRequestEditor
			err error
		)
		switch kind {
		case ForgeGitea:
			ed, err = NewGiteaBackend(GiteaConfig{BaseURL: url, Token: "t", Waiter: &immediateWaiter{}})
		case ForgeGitHub:
			ed, err = NewGitHubBackend(GitHubConfig{BaseURL: url, Token: "t", Waiter: &immediateWaiter{}})
		case ForgeGitLab:
			ed, err = NewGitLabBackend(GitLabConfig{BaseURL: url, Token: "t", Waiter: &immediateWaiter{}})
		}
		if err != nil {
			t.Fatalf("%s backend: %v", kind, err)
		}
		return ed
	}
	cases := []struct {
		kind       ForgeType
		method     string
		pathSuffix string
		bodyField  string
	}{
		{ForgeGitea, http.MethodPatch, "/pulls/7", "body"},
		{ForgeGitHub, http.MethodPatch, "/pulls/7", "body"},
		{ForgeGitLab, http.MethodPut, "/merge_requests/7", "description"},
	}
	for _, tc := range cases {
		t.Run(string(tc.kind), func(t *testing.T) {
			ctx := context.Background()
			var got seen
			ed := build(t, tc.kind, newServer(t, tc.kind == ForgeGitLab, false, &got).URL)
			pr, err := ed.EditPullRequest(ctx, epicRepo, 7, "Epic #1: x", "new body")
			if err != nil {
				t.Fatalf("EditPullRequest: %v", err)
			}
			if pr.Title != "Epic #1: x" || pr.Body != "new body" {
				t.Errorf("returned %q / %q", pr.Title, pr.Body)
			}
			method, path, body := snapshot(&got)
			if method != tc.method || !strings.HasSuffix(path, tc.pathSuffix) {
				t.Errorf("request %s %s, want %s ...%s", method, path, tc.method, tc.pathSuffix)
			}
			if len(body) != 2 || body["title"] != "Epic #1: x" || body[tc.bodyField] != "new body" {
				t.Errorf("request body %v, want only title and %s", body, tc.bodyField)
			}

			if _, err := ed.EditPullRequest(ctx, epicRepo, 0, "t", "b"); !errors.Is(err, ErrInvalidInput) {
				t.Errorf("number 0: err = %v, want ErrInvalidInput", err)
			}
			// An empty title is a body-only edit: the title is left out.
			if _, err := ed.EditPullRequest(ctx, epicRepo, 7, "", "b"); err != nil {
				t.Errorf("body-only edit: %v", err)
			}
			if _, _, body := snapshot(&got); len(body) != 1 || body[tc.bodyField] != "b" {
				t.Errorf("body-only request body %v, want only %s", body, tc.bodyField)
			}

			var staleSeen seen
			stale := build(t, tc.kind, newServer(t, tc.kind == ForgeGitLab, true, &staleSeen).URL)
			if _, err := stale.EditPullRequest(ctx, epicRepo, 7, "Epic #1: x", "new body"); !errors.Is(err, ErrForgeWriteNotApplied) {
				t.Errorf("stale forge: err = %v, want ErrForgeWriteNotApplied", err)
			}
		})
	}
}

// prefixDraftServer is a Gitea or GitLab server holding one open pull request
// from the epic branch. Like the real forges, it has no draft field: a pull
// request is draft while its title starts with one of the forge's prefixes,
// matched without regard to case, so an edit that drops the prefix marks it
// ready.
//
// The handler runs on the server's goroutines, so its state is guarded by mu
// and a test reads it through state.
type prefixDraftServer struct {
	kind   ForgeType
	branch string
	// prefixes, when set, are the only draft prefixes the server recognises
	// (an operator's PULL_REQUEST_WORK_IN_PROGRESS_PREFIXES).
	prefixes []string

	mu    sync.Mutex
	title string
	body  string
	edits int
	// afterList, when set, runs under mu once a listing has been served: it
	// stands for someone changing the pull request before the refresh writes.
	afterList func(s *prefixDraftServer)
	// sent are the request bodies of the edits.
	sent []map[string]string
}

// prefixDraftState is a locked snapshot of a prefixDraftServer.
type prefixDraftState struct {
	title, body string
	edits       int
	draft       bool
}

// state returns a snapshot of the server's pull request, taken under mu.
func (s *prefixDraftServer) state() prefixDraftState {
	s.mu.Lock()
	defer s.mu.Unlock()
	return prefixDraftState{title: s.title, body: s.body, edits: s.edits, draft: s.draft()}
}

// draft reports whether the title marks the pull request draft; the caller
// holds mu.
func (s *prefixDraftServer) draft() bool {
	prefixes := []string{"WIP:", "[WIP]"}
	if s.kind == ForgeGitLab {
		prefixes = []string{"Draft:", "[Draft]", "(Draft)"}
	}
	if s.prefixes != nil {
		prefixes = s.prefixes
	}
	for _, prefix := range prefixes {
		if strings.HasPrefix(strings.ToUpper(s.title), strings.ToUpper(prefix)) {
			return true
		}
	}
	return false
}

func (s *prefixDraftServer) pull() map[string]any {
	if s.kind == ForgeGitLab {
		return map[string]any{
			"iid": 7, "title": s.title, "description": s.body, "state": "opened",
			"source_branch": s.branch, "target_branch": "main", "draft": s.draft(),
			"source_project_id": 1, "target_project_id": 1,
		}
	}
	return map[string]any{
		"number": 7, "title": s.title, "body": s.body, "state": "open", "draft": s.draft(),
		"head": map[string]any{"ref": s.branch, "repo": map[string]any{"name": epicRepo.Repo, "owner": map[string]any{"login": epicRepo.Owner}}},
		"base": map[string]any{"ref": "main"},
	}
}

func (s *prefixDraftServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	switch r.Method {
	case http.MethodGet:
		if strings.HasSuffix(r.URL.Path, "/7") {
			_ = json.NewEncoder(w).Encode(s.pull())
			return
		}
		_ = json.NewEncoder(w).Encode([]map[string]any{s.pull()})
		if s.afterList != nil {
			s.afterList(s)
			s.afterList = nil
		}
	case http.MethodPatch, http.MethodPut:
		var in map[string]string
		_ = json.NewDecoder(r.Body).Decode(&in)
		s.edits++
		s.sent = append(s.sent, in)
		if title, ok := in["title"]; ok {
			s.title = title
		}
		if s.kind == ForgeGitLab {
			s.body = in["description"]
		} else {
			s.body = in["body"]
		}
		_ = json.NewEncoder(w).Encode(s.pull())
	default:
		http.Error(w, "unexpected "+r.Method, http.StatusMethodNotAllowed)
	}
}

// TestSF_TR_05_EpicPRRefreshKeepsDraftOnPrefixForges proves that on Gitea and
// GitLab, which mark a draft by a title prefix, refreshing an unlabelled epic
// PR leaves it draft (SF-TR-05, SF-D-25): the rewrite keeps the prefix (on
// Gitea, whose prefixes are the server's, the whole title), and a
// second call with the same body sees the prefixed title as current and
// writes nothing.
func TestSF_TR_05_EpicPRRefreshKeepsDraftOnPrefixForges(t *testing.T) {
	in := epicOpenInput()
	spec, err := EpicPullRequestSpec(in)
	if err != nil {
		t.Fatalf("EpicPullRequestSpec: %v", err)
	}
	cases := []struct {
		kind  ForgeType
		title string // the title the forge holds, as the PR was opened
		want  string // the title the refresh writes
	}{
		{ForgeGitea, "WIP: " + spec.Title, "WIP: " + spec.Title},
		{ForgeGitea, "[wip] old title", "[wip] old title"},
		{ForgeGitLab, "Draft: " + spec.Title, "Draft: " + spec.Title},
		{ForgeGitLab, "(Draft) old title", "(Draft) " + spec.Title},
	}
	for _, tc := range cases {
		t.Run(string(tc.kind)+"/"+tc.title, func(t *testing.T) {
			ctx := context.Background()
			srv := &prefixDraftServer{kind: tc.kind, branch: spec.HeadRef, title: tc.title, body: "old body"}
			ts := httptest.NewServer(srv)
			t.Cleanup(ts.Close)
			var (
				forge ForgeBackend
				err   error
			)
			if tc.kind == ForgeGitLab {
				forge, err = NewGitLabBackend(GitLabConfig{BaseURL: ts.URL, Token: "t", Waiter: &immediateWaiter{}})
			} else {
				forge, err = NewGiteaBackend(GiteaConfig{BaseURL: ts.URL, Token: "t", Waiter: &immediateWaiter{}})
			}
			if err != nil {
				t.Fatalf("%s backend: %v", tc.kind, err)
			}

			first, err := EpicPR(ctx, forge, epicRepo, in)
			if err != nil {
				t.Fatalf("first EpicPR: %v", err)
			}
			got := srv.state()
			if !first.Updated || !first.PullRequest.Draft || !got.draft {
				t.Fatalf("first call: updated=%v draft=%v, forge draft=%v; want an update that stays draft",
					first.Updated, first.PullRequest.Draft, got.draft)
			}
			if got.title != tc.want || got.body != spec.Body {
				t.Errorf("forge holds %q, want %q and the rendered body", got.title, tc.want)
			}

			second, err := EpicPR(ctx, forge, epicRepo, in)
			if err != nil {
				t.Fatalf("second EpicPR: %v", err)
			}
			got = srv.state()
			if second.Created || second.Updated || got.edits != 1 || !got.draft {
				t.Errorf("second call: %+v, edits=%d, forge draft=%v; want no write and the PR still draft",
					second, got.edits, got.draft)
			}
		})
	}
}

// TestSF_TR_05_EpicPRRefreshKeepsACustomPrefixDraft proves that on a Gitea
// server configured to recognise only a custom draft prefix, a refresh leaves
// the draft's title as it is and so leaves it draft (SF-TR-05, SF-D-25): the
// marker is unknown, and the shipped default would not keep it draft.
func TestSF_TR_05_EpicPRRefreshKeepsACustomPrefixDraft(t *testing.T) {
	in := epicOpenInput()
	spec, err := EpicPullRequestSpec(in)
	if err != nil {
		t.Fatalf("EpicPullRequestSpec: %v", err)
	}
	const title = "[DO NOT MERGE] old title"
	srv := &prefixDraftServer{
		kind: ForgeGitea, branch: spec.HeadRef, prefixes: []string{"[DO NOT MERGE]"},
		title: title, body: "old body",
	}
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)
	forge, err := NewGiteaBackend(GiteaConfig{BaseURL: ts.URL, Token: "t", Waiter: &immediateWaiter{}})
	if err != nil {
		t.Fatalf("gitea backend: %v", err)
	}

	got, err := EpicPR(context.Background(), forge, epicRepo, in)
	if err != nil {
		t.Fatalf("EpicPR: %v", err)
	}
	state := srv.state()
	if !got.Updated || !got.PullRequest.Draft || !state.draft {
		t.Fatalf("updated=%v draft=%v, forge draft=%v; want an update that stays draft",
			got.Updated, got.PullRequest.Draft, state.draft)
	}
	if state.title != title || state.body != spec.Body {
		t.Errorf("forge holds %q, want the title untouched (%q) and the rendered body", state.title, title)
	}
}

// TestSF_TR_05_EpicPRRefreshKeepsAPRMarkedReadySinceTheListing proves that a
// refresh does not return to draft a Gitea or GitLab PR someone marked ready
// after EpicPR listed it (SF-TR-05): a body-only edit sends no title, and a
// title change reads the PR again and takes the title from its state then.
// TestSF_TR_05_EpicPRRefreshKeepsACustomPrefixThatStartsWithADefault proves
// that on a Gitea server whose only draft prefix is a custom marker beginning
// with a shipped default (`WIP: HOLD`), a refresh leaves the draft's title as
// it is and so leaves it draft (SF-TR-05, SF-D-25): keeping only the default
// `WIP: ` would write `WIP: Epic #…`, which this server holds as ready.
func TestSF_TR_05_EpicPRRefreshKeepsACustomPrefixThatStartsWithADefault(t *testing.T) {
	in := epicOpenInput()
	spec, err := EpicPullRequestSpec(in)
	if err != nil {
		t.Fatalf("EpicPullRequestSpec: %v", err)
	}
	const title = "WIP: HOLD old title"
	srv := &prefixDraftServer{
		kind: ForgeGitea, branch: spec.HeadRef, prefixes: []string{"WIP: HOLD"},
		title: title, body: "old body",
	}
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)
	forge, err := NewGiteaBackend(GiteaConfig{BaseURL: ts.URL, Token: "t", Waiter: &immediateWaiter{}})
	if err != nil {
		t.Fatalf("gitea backend: %v", err)
	}

	got, err := EpicPR(context.Background(), forge, epicRepo, in)
	if err != nil {
		t.Fatalf("EpicPR: %v", err)
	}
	srv.mu.Lock()
	sent := append([]map[string]string(nil), srv.sent...)
	srv.mu.Unlock()
	state := srv.state()
	if !got.Updated || !got.PullRequest.Draft || !state.draft {
		t.Fatalf("updated=%v draft=%v, forge draft=%v; want an update that stays draft",
			got.Updated, got.PullRequest.Draft, state.draft)
	}
	if state.title != title || state.body != spec.Body {
		t.Errorf("forge holds %q, want the title untouched (%q) and the rendered body", state.title, title)
	}
	if len(sent) != 1 {
		t.Fatalf("%d edits, want 1", len(sent))
	}
	if _, titled := sent[0]["title"]; titled {
		t.Errorf("edit %v sends a title, want a body-only edit", sent[0])
	}
}

func TestSF_TR_05_EpicPRRefreshKeepsAPRMarkedReadySinceTheListing(t *testing.T) {
	in := epicOpenInput()
	spec, err := EpicPullRequestSpec(in)
	if err != nil {
		t.Fatalf("EpicPullRequestSpec: %v", err)
	}
	cases := []struct {
		name   string
		kind   ForgeType
		listed string // the title the listing shows, draft
		ready  string // the title once marked ready, before the write
		want   string // the title the forge holds after the refresh
		titled bool   // whether the edit sends a title
	}{
		{"gitea/body-only", ForgeGitea, "WIP: " + spec.Title, spec.Title, spec.Title, false},
		{"gitea/draft-title", ForgeGitea, "WIP: old title", "old title", "old title", false},
		{"gitlab/body-only", ForgeGitLab, "Draft: " + spec.Title, spec.Title, spec.Title, false},
		{"gitlab/title", ForgeGitLab, "Draft: old title", "old title", spec.Title, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ready := tc.ready
			srv := &prefixDraftServer{
				kind: tc.kind, branch: spec.HeadRef, title: tc.listed, body: "old body",
				afterList: func(s *prefixDraftServer) { s.title = ready },
			}
			ts := httptest.NewServer(srv)
			t.Cleanup(ts.Close)
			var forge ForgeBackend
			if tc.kind == ForgeGitLab {
				forge, err = NewGitLabBackend(GitLabConfig{BaseURL: ts.URL, Token: "t", Waiter: &immediateWaiter{}})
			} else {
				forge, err = NewGiteaBackend(GiteaConfig{BaseURL: ts.URL, Token: "t", Waiter: &immediateWaiter{}})
			}
			if err != nil {
				t.Fatalf("%s backend: %v", tc.kind, err)
			}

			got, err := EpicPR(context.Background(), forge, epicRepo, in)
			if err != nil {
				t.Fatalf("EpicPR: %v", err)
			}
			srv.mu.Lock()
			sent := append([]map[string]string(nil), srv.sent...)
			srv.mu.Unlock()
			state := srv.state()
			if !got.Updated || state.draft || got.PullRequest.Draft {
				t.Fatalf("updated=%v draft=%v, forge draft=%v; want an update that leaves the PR ready",
					got.Updated, got.PullRequest.Draft, state.draft)
			}
			if state.title != tc.want || state.body != spec.Body {
				t.Errorf("forge holds %q, want %q and the rendered body", state.title, tc.want)
			}
			if len(sent) != 1 {
				t.Fatalf("%d edits, want 1", len(sent))
			}
			if _, titled := sent[0]["title"]; titled != tc.titled {
				t.Errorf("edit %v: sends a title = %v, want %v", sent[0], titled, tc.titled)
			}
		})
	}
}

// TestSF_TR_05_EpicPRReportsADraftTheEditMadeReady proves EpicPR reports an
// edit after which the forge holds the draft as ready for review.
func TestSF_TR_05_EpicPRReportsADraftTheEditMadeReady(t *testing.T) {
	in := epicOpenInput()
	branch, _ := EpicBranch(in.Epic)
	forge := &readyingEditForge{epicEditForge: &epicEditForge{epicForge: &epicForge{open: []ForgePullRequest{
		{Number: 9, State: "open", HeadRef: branch, BaseRef: "main", HeadRepo: epicRepo, Title: "old", Body: "old", Draft: true},
	}}}}
	if got, err := EpicPR(context.Background(), forge, epicRepo, in); got != nil || !errors.Is(err, ErrForgeWriteNotApplied) {
		t.Fatalf("got %+v, %v; want ErrForgeWriteNotApplied", got, err)
	}
}

// readyingEditForge is an epicEditForge whose edit takes the PR out of draft.
type readyingEditForge struct{ *epicEditForge }

func (f *readyingEditForge) EditPullRequest(ctx context.Context, repo RepoRef, number int, title, body string) (*ForgePullRequest, error) {
	pr, err := f.epicEditForge.EditPullRequest(ctx, repo, number, title, body)
	if err != nil {
		return nil, err
	}
	pr.Draft = false
	return pr, nil
}

func TestKeepDraftTitle(t *testing.T) {
	cases := []struct {
		kind    ForgeType
		current ForgePullRequest
		title   string
		want    string
	}{
		{ForgeGitHub, ForgePullRequest{Draft: true, Title: "WIP: old"}, "new", "new"},
		{ForgeGitea, ForgePullRequest{Draft: false, Title: "old"}, "new", "new"},
		{ForgeGitea, ForgePullRequest{Draft: true, Title: "WIP: old"}, "new", "WIP: old"},
		{ForgeGitea, ForgePullRequest{Draft: true, Title: "WIP: HOLD old"}, "new", "WIP: HOLD old"},
		{ForgeGitea, ForgePullRequest{Draft: true, Title: "[WIP] old"}, "new", "[WIP] old"},
		{ForgeGitLab, ForgePullRequest{Draft: true, Title: "draft:old"}, "new", "draft:new"},
		{ForgeGitLab, ForgePullRequest{Draft: true, Title: "Draft: old"}, "Draft: new", "Draft: new"},
		{ForgeGitea, ForgePullRequest{Draft: true, Title: "custom old"}, "new", "custom old"},
		{ForgeGitea, ForgePullRequest{Draft: true, Title: "custom old"}, "WIP: new", "custom old"},
		{ForgeGitLab, ForgePullRequest{Draft: true, Title: "Draft: old"}, "new", "Draft: new"},
		{ForgeGitLab, ForgePullRequest{Draft: true, Title: "[Draft] old"}, "new", "[Draft] new"},
		{ForgeGitLab, ForgePullRequest{Draft: true, Title: "old"}, "new", "old"},
	}
	for _, tc := range cases {
		if got := keepDraftTitle(tc.kind, tc.current, tc.title); got != tc.want {
			t.Errorf("keepDraftTitle(%s, %q draft=%v, %q) = %q, want %q",
				tc.kind, tc.current.Title, tc.current.Draft, tc.title, got, tc.want)
		}
	}
}
