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
			f.open[i].Title, f.open[i].Body = title, body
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
	type seen struct {
		method, path string
		body         map[string]any
	}
	newServer := func(t *testing.T, gitlab, stale bool, got *seen) *httptest.Server {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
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
			if got.method != tc.method || !strings.HasSuffix(got.path, tc.pathSuffix) {
				t.Errorf("request %s %s, want %s ...%s", got.method, got.path, tc.method, tc.pathSuffix)
			}
			if len(got.body) != 2 || got.body["title"] != "Epic #1: x" || got.body[tc.bodyField] != "new body" {
				t.Errorf("request body %v, want only title and %s", got.body, tc.bodyField)
			}

			if _, err := ed.EditPullRequest(ctx, epicRepo, 0, "t", "b"); !errors.Is(err, ErrInvalidInput) {
				t.Errorf("number 0: err = %v, want ErrInvalidInput", err)
			}
			if _, err := ed.EditPullRequest(ctx, epicRepo, 7, "", "b"); !errors.Is(err, ErrInvalidInput) {
				t.Errorf("empty title: err = %v, want ErrInvalidInput", err)
			}

			var staleSeen seen
			stale := build(t, tc.kind, newServer(t, tc.kind == ForgeGitLab, true, &staleSeen).URL)
			if _, err := stale.EditPullRequest(ctx, epicRepo, 7, "Epic #1: x", "new body"); !errors.Is(err, ErrForgeWriteNotApplied) {
				t.Errorf("stale forge: err = %v, want ErrForgeWriteNotApplied", err)
			}
		})
	}
}
