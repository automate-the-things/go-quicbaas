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
	"errors"
	"net/http"
	"path"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"testing"
)

const (
	lostWorkBranch   = "row-12"
	lostWorkContents = "/repos/acme/widgets/contents"
	lostWorkFiles    = "GET /repos/acme/widgets/pulls/12/files"
	lostWorkHead     = "GET /repos/acme/widgets/branches/" + lostWorkBranch
)

// lostWorkTree is the tree of one commit: each file's path and object ID.
type lostWorkTree map[string]string

// lostWorkListing answers the contents route for dir, as GitHub and Gitea do:
// an array for a directory, an object for a file, 404 for a path or a commit
// that is not there.
func lostWorkListing(trees map[string]lostWorkTree, dir string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		tree, ok := trees[r.URL.Query().Get("ref")]
		if !ok {
			forgeJSON(http.StatusNotFound, map[string]string{"message": "No commit found"})(w, r)
			return
		}
		if id, isFile := tree[dir]; isFile {
			forgeJSON(http.StatusOK, map[string]string{"name": path.Base(dir), "path": dir, "type": "file", "sha": id})(w, r)
			return
		}
		prefix := ""
		if dir != "" {
			prefix = dir + "/"
		}
		entries := map[string]map[string]string{}
		for file, id := range tree {
			rest, under := strings.CutPrefix(file, prefix)
			if !under {
				continue
			}
			name, _, nested := strings.Cut(rest, "/")
			entry := map[string]string{"name": name, "path": prefix + name, "type": "file", "sha": id}
			if nested {
				entry["type"], entry["sha"] = "dir", "tree-of-"+name
			}
			entries[name] = entry
		}
		if len(entries) == 0 && dir != "" {
			forgeJSON(http.StatusNotFound, map[string]string{"message": "Not Found"})(w, r)
			return
		}
		names := make([]string, 0, len(entries))
		for name := range entries {
			names = append(names, name)
		}
		sort.Strings(names)
		listing := make([]map[string]string, 0, len(names))
		for _, name := range names {
			listing = append(listing, entries[name])
		}
		forgeJSON(http.StatusOK, listing)(w, r)
	}
}

// lostWorkDirs is every directory the trees name a path in, the root as "".
func lostWorkDirs(trees map[string]lostWorkTree) []string {
	seen := map[string]bool{"": true}
	for _, tree := range trees {
		for file := range tree {
			for dir := path.Dir(file); dir != "."; dir = path.Dir(dir) {
				seen[dir] = true
			}
		}
	}
	dirs := make([]string, 0, len(seen))
	for dir := range seen {
		dirs = append(dirs, dir)
	}
	return dirs
}

// lostWorkStub is a GitHub that merged pull request 12, whose tip and merge
// commit hold the given trees and whose branch still stands at the tip.
func lostWorkStub(t *testing.T, changed []map[string]any, tip, merge lostWorkTree) (*GitHubBackend, *forgeStub) {
	t.Helper()
	backend, stub := newGitHubStub(t)
	trees := map[string]lostWorkTree{githubHeadSHA: tip, githubMergeSHA: merge}
	for _, dir := range lostWorkDirs(trees) {
		route := lostWorkContents
		if dir != "" {
			route += "/" + dir
		}
		stub.handle("GET "+route, lostWorkListing(trees, dir))
	}
	stub.json(lostWorkFiles, http.StatusOK, changed)
	stub.json(lostWorkHead, http.StatusOK, map[string]any{
		"name": lostWorkBranch, "commit": map[string]string{"sha": githubHeadSHA},
	})
	t.Cleanup(func() {
		if writes := stub.writes(); len(writes) != 0 {
			t.Errorf("the check wrote to the forge: %+v", writes)
		}
	})
	return backend, stub
}

// lostWorkPull is the merged pull request lostWorkStub serves.
func lostWorkPull() *ForgePullRequest {
	return &ForgePullRequest{
		Number: 12, State: "closed", Merged: true, BaseRef: "main",
		HeadRef: lostWorkBranch, HeadSHA: githubHeadSHA, HeadRepo: githubRepo, MergeSHA: githubMergeSHA,
	}
}

// changedFile is one entry of GitHub's changed-file listing.
func changedFile(status, name string) map[string]any {
	return map[string]any{"filename": name, "status": status}
}

// renamedFile is a rename as GitHub lists it.
func renamedFile(from, to string) map[string]any {
	return map[string]any{"filename": to, "previous_filename": from, "status": "renamed"}
}

// wantLostWork runs the check and compares its finds, in order.
func wantLostWork(t *testing.T, backend *GitHubBackend, want ...LostWork) {
	t.Helper()
	finds, err := CheckLostWork(context.Background(), backend, githubRepo, lostWorkPull())
	if err != nil {
		t.Fatalf("CheckLostWork: %v", err)
	}
	if len(finds) != len(want) || (len(want) > 0 && !reflect.DeepEqual(finds, want)) {
		t.Fatalf("finds = %+v, want %+v", finds, want)
	}
}

func TestSF_MR_05_CheckLostWork_CleanSquash(t *testing.T) {
	tree := lostWorkTree{"README.md": "r1", "pkg/a.go": "a2", "pkg/new/b.go": "b1"}
	backend, stub := lostWorkStub(t, []map[string]any{
		changedFile("modified", "pkg/a.go"),
		changedFile("added", "pkg/new/b.go"),
		changedFile("modified", "README.md"),
	}, tree, tree)

	wantLostWork(t, backend)
	// Clean is what the trees said, not what was never asked.
	for _, dir := range []string{"", "/pkg", "/pkg/new"} {
		if calls := stub.requests("GET " + lostWorkContents + dir); len(calls) != 2 {
			t.Errorf("%q was listed %d times, want once at the tip and once at the merge commit", dir, len(calls))
		}
	}
}

// TestSF_MR_05_CheckLostWork_BesideOtherMerges: the merge commit also holds
// what other pull requests merged since the branch left main.
func TestSF_MR_05_CheckLostWork_BesideOtherMerges(t *testing.T) {
	tip := lostWorkTree{"README.md": "r1", "pkg/a.go": "a2", "pkg/other.go": "o1", "pkg/dropped.go": "d1"}
	merge := lostWorkTree{"README.md": "r9", "pkg/a.go": "a2", "pkg/other.go": "o2", "cmd/main.go": "m1"}

	backend, _ := lostWorkStub(t, []map[string]any{changedFile("modified", "pkg/a.go")}, tip, merge)
	wantLostWork(t, backend)

	// A path both changed is a find: a person reads the report.
	backend, _ = lostWorkStub(t, []map[string]any{
		changedFile("modified", "pkg/a.go"), changedFile("modified", "pkg/other.go"),
	}, tip, merge)
	wantLostWork(t, backend, LostWork{Path: "pkg/other.go", Kind: LostWorkDiffers, BranchID: "o1", MergeID: "o2"})
}

func TestSF_MR_05_CheckLostWork_MissingPathIsAFind(t *testing.T) {
	tip := lostWorkTree{"README.md": "r1", "pkg/a.go": "a2", "pkg/gone.go": "g1", "pkg/new/deep/b.go": "b1"}
	merge := lostWorkTree{"README.md": "r1", "pkg/a.go": "a2"}
	backend, _ := lostWorkStub(t, []map[string]any{
		changedFile("modified", "pkg/a.go"),
		changedFile("added", "pkg/gone.go"),
		changedFile("added", "pkg/new/deep/b.go"),
	}, tip, merge)

	wantLostWork(t, backend,
		LostWork{Path: "pkg/gone.go", Kind: LostWorkMissing, BranchID: "g1"},
		LostWork{Path: "pkg/new/deep/b.go", Kind: LostWorkMissing, BranchID: "b1"},
	)
}

func TestSF_MR_05_CheckLostWork_DifferentContentIsAFind(t *testing.T) {
	tip := lostWorkTree{"pkg/a.go": "a2", "pkg/b.go": "b2", "pkg/node": "n1"}
	merge := lostWorkTree{"pkg/a.go": "a1", "pkg/b.go": "b2", "pkg/node/x.go": "x1"}
	backend, _ := lostWorkStub(t, []map[string]any{
		changedFile("modified", "pkg/a.go"),
		changedFile("modified", "pkg/b.go"),
		changedFile("added", "pkg/node"),
	}, tip, merge)

	wantLostWork(t, backend,
		LostWork{Path: "pkg/a.go", Kind: LostWorkDiffers, BranchID: "a2", MergeID: "a1"},
		LostWork{Path: "pkg/node", Kind: LostWorkDiffers, BranchID: "n1", MergeID: "tree-of-node"},
	)
}

func TestSF_MR_05_CheckLostWork_DeletedAndRenamedPaths(t *testing.T) {
	for _, tc := range []struct {
		name       string
		changed    []map[string]any
		tip, merge lostWorkTree
		want       []LostWork
	}{
		{
			name:    "both landed",
			changed: []map[string]any{changedFile("removed", "pkg/old.go"), renamedFile("pkg/from.go", "pkg/to.go")},
			tip:     lostWorkTree{"pkg/to.go": "t1"},
			merge:   lostWorkTree{"pkg/to.go": "t1", "pkg/other.go": "o1"},
		},
		{
			name:    "the last files of a directory are deleted",
			changed: []map[string]any{changedFile("removed", "old/deep/x.go")},
			tip:     lostWorkTree{"README.md": "r1"},
			merge:   lostWorkTree{"README.md": "r1"},
		},
		{
			name:    "a file takes the place of the directory",
			changed: []map[string]any{changedFile("removed", "node/x.go"), changedFile("added", "node")},
			tip:     lostWorkTree{"node": "n1"},
			merge:   lostWorkTree{"node": "n1"},
		},
		{
			name:    "the deleted path is still there",
			changed: []map[string]any{changedFile("removed", "pkg/old.go")},
			tip:     lostWorkTree{"pkg/a.go": "a1"},
			merge:   lostWorkTree{"pkg/a.go": "a1", "pkg/old.go": "x1"},
			want:    []LostWork{{Path: "pkg/old.go", Kind: LostWorkNotDeleted, MergeID: "x1"}},
		},
		{
			name:    "the renamed path is at both names",
			changed: []map[string]any{renamedFile("pkg/from.go", "pkg/to.go")},
			tip:     lostWorkTree{"pkg/to.go": "t1"},
			merge:   lostWorkTree{"pkg/to.go": "t1", "pkg/from.go": "t1"},
			want:    []LostWork{{Path: "pkg/from.go", Kind: LostWorkNotDeleted, MergeID: "t1"}},
		},
		{
			name:    "the rename did not land",
			changed: []map[string]any{renamedFile("pkg/from.go", "pkg/to.go")},
			tip:     lostWorkTree{"pkg/to.go": "t1"},
			merge:   lostWorkTree{"pkg/from.go": "t1"},
			want: []LostWork{
				{Path: "pkg/to.go", Kind: LostWorkMissing, BranchID: "t1"},
				{Path: "pkg/from.go", Kind: LostWorkNotDeleted, MergeID: "t1"},
			},
		},
		{
			name:    "a new file stands at the name renamed away",
			changed: []map[string]any{renamedFile("pkg/from.go", "pkg/to.go"), changedFile("added", "pkg/from.go")},
			tip:     lostWorkTree{"pkg/to.go": "t1", "pkg/from.go": "n1"},
			merge:   lostWorkTree{"pkg/to.go": "t1", "pkg/from.go": "n1"},
		},
		{
			name: "the source of a copy stays",
			changed: []map[string]any{
				{"filename": "pkg/copy.go", "previous_filename": "pkg/a.go", "status": "copied"},
			},
			tip:   lostWorkTree{"pkg/a.go": "a1", "pkg/copy.go": "a1"},
			merge: lostWorkTree{"pkg/a.go": "a1", "pkg/copy.go": "a1"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			backend, _ := lostWorkStub(t, tc.changed, tc.tip, tc.merge)
			wantLostWork(t, backend, tc.want...)
		})
	}

	// Gitea and GitLab say deleted where GitHub says removed.
	t.Run("on Gitea", func(t *testing.T) {
		backend, fixture := newGiteaFixture(t)
		const root = "GET /api/v1/repos/jeremyhahn/go-quicbaas"
		trees := map[string]lostWorkTree{
			githubHeadSHA:  {"pkg/to.go": "t1"},
			githubMergeSHA: {"pkg/to.go": "t1", "pkg/old.go": "x1"},
		}
		for _, dir := range lostWorkDirs(trees) {
			fixture.handlers[root+"/contents/"+dir] = lostWorkListing(trees, dir)
		}
		fixture.respondJSON(root+"/pulls/12/files", http.StatusOK, []map[string]any{
			changedFile("deleted", "pkg/old.go"), renamedFile("pkg/from.go", "pkg/to.go"),
		})
		fixture.respondJSON(root+"/branches/"+lostWorkBranch, http.StatusOK, map[string]any{
			"name": lostWorkBranch, "commit": map[string]string{"id": githubHeadSHA},
		})
		pull := lostWorkPull()
		pull.HeadRepo = testRepo

		finds, err := CheckLostWork(context.Background(), backend, testRepo, pull)
		want := []LostWork{{Path: "pkg/old.go", Kind: LostWorkNotDeleted, MergeID: "x1"}}
		if err != nil || !reflect.DeepEqual(finds, want) {
			t.Fatalf("finds = %+v, %v, want %+v", finds, err, want)
		}
	})
}

func TestSF_MR_05_CheckLostWork_MovedTipKeepsTheBranch(t *testing.T) {
	tree := lostWorkTree{"pkg/a.go": "a2"}
	changed := []map[string]any{changedFile("modified", "pkg/a.go")}
	branchAt := func(sha string) http.HandlerFunc {
		return forgeJSON(http.StatusOK, map[string]any{"name": lostWorkBranch, "commit": map[string]string{"sha": sha}})
	}

	t.Run("pushed to after the merge", func(t *testing.T) {
		backend, stub := lostWorkStub(t, changed, tree, tree)
		stub.handle(lostWorkHead, branchAt(githubMovedSHA))
		finds, err := CheckLostWork(context.Background(), backend, githubRepo, lostWorkPull())
		if !errors.Is(err, ErrLostWorkUndecided) || finds != nil {
			t.Fatalf("CheckLostWork = %+v, %v, want ErrLostWorkUndecided", finds, err)
		}
	})

	t.Run("pushed to while the check reads", func(t *testing.T) {
		backend, stub := lostWorkStub(t, changed, tree, tree)
		trees := map[string]lostWorkTree{githubHeadSHA: tree, githubMergeSHA: tree}
		stub.handle("GET "+lostWorkContents+"/pkg", func(w http.ResponseWriter, r *http.Request) {
			stub.handle(lostWorkHead, branchAt(githubMovedSHA))
			lostWorkListing(trees, "pkg")(w, r)
		})
		if finds, err := CheckLostWork(context.Background(), backend, githubRepo, lostWorkPull()); !errors.Is(err, ErrLostWorkUndecided) {
			t.Fatalf("CheckLostWork = %+v, %v, want ErrLostWorkUndecided", finds, err)
		}
	})

	t.Run("the branch is gone", func(t *testing.T) {
		backend, stub := lostWorkStub(t, changed, tree, tree)
		stub.json(lostWorkHead, http.StatusNotFound, map[string]string{"message": "Branch not found"})
		if finds, err := CheckLostWork(context.Background(), backend, githubRepo, lostWorkPull()); !errors.Is(err, ErrNotFound) {
			t.Fatalf("CheckLostWork = %+v, %v, want ErrNotFound", finds, err)
		}
	})
}

func TestSF_MR_05_CheckLostWork_TruncatedListIsAnError(t *testing.T) {
	tree := lostWorkTree{"pkg/a.go": "a2"}

	t.Run("the changed files", func(t *testing.T) {
		changed := make([]map[string]any, githubMaxPullFiles)
		for i := range changed {
			changed[i] = changedFile("modified", "pkg/a.go")
		}
		backend, _ := lostWorkStub(t, changed, tree, tree)
		finds, err := CheckLostWork(context.Background(), backend, githubRepo, lostWorkPull())
		if !errors.Is(err, ErrChangedFilesTruncated) || finds != nil {
			t.Fatalf("CheckLostWork = %+v, %v, want ErrChangedFilesTruncated", finds, err)
		}
	})

	t.Run("a directory of the merge commit", func(t *testing.T) {
		merge := lostWorkTree{}
		for i := range githubMaxDirEntries {
			merge["pkg/f"+strconv.Itoa(i)] = "f1"
		}
		backend, _ := lostWorkStub(t, []map[string]any{changedFile("modified", "pkg/a.go")}, tree, merge)
		finds, err := CheckLostWork(context.Background(), backend, githubRepo, lostWorkPull())
		if !errors.Is(err, ErrIncompleteResponse) || finds != nil {
			t.Fatalf("CheckLostWork = %+v, %v, want ErrIncompleteResponse", finds, err)
		}
	})
}

// TestSF_MR_05_CheckLostWork_DoubtIsAnError: where the check cannot tell, it
// never answers clean.
func TestSF_MR_05_CheckLostWork_DoubtIsAnError(t *testing.T) {
	tree := lostWorkTree{"README.md": "r1", "pkg/a.go": "a2"}
	modified := []map[string]any{changedFile("modified", "pkg/a.go")}
	for _, tc := range []struct {
		name    string
		changed []map[string]any
		tip     lostWorkTree
		merge   lostWorkTree
		stage   func(stub *forgeStub, pull *ForgePullRequest)
		want    error
	}{
		{name: "not merged", stage: func(_ *forgeStub, pull *ForgePullRequest) { pull.Merged = false }},
		{name: "no merge commit", stage: func(_ *forgeStub, pull *ForgePullRequest) { pull.MergeSHA = "" }},
		{name: "no head commit", stage: func(_ *forgeStub, pull *ForgePullRequest) { pull.HeadSHA = "" }},
		{name: "no branch", stage: func(_ *forgeStub, pull *ForgePullRequest) { pull.HeadRef = "" }},
		{name: "the branch of a fork", stage: func(_ *forgeStub, pull *ForgePullRequest) { pull.HeadRepo.Owner = "someone" }},
		{name: "the fork is gone", stage: func(_ *forgeStub, pull *ForgePullRequest) { pull.HeadRepo = RepoRef{} }},
		{name: "no changed file listed", changed: []map[string]any{}},
		{name: "a changed file with no path", changed: []map[string]any{changedFile("modified", "")}},
		{name: "the tip lacks a changed path", tip: lostWorkTree{"README.md": "r1", "pkg/b.go": "b1"}},
		{name: "the tip holds a deleted path", changed: []map[string]any{changedFile("removed", "pkg/a.go")}},
		{name: "the tip holds the source of a rename", changed: []map[string]any{renamedFile("README.md", "pkg/a.go")}},
		{name: "an entry with no ID", tip: lostWorkTree{"pkg/a.go": ""}, merge: lostWorkTree{"pkg/a.go": ""}},
		{
			// Every listing of a commit the forge cannot read is empty, which
			// is also how a path deleted with its directory looks.
			name:    "the merge commit cannot be read",
			changed: []map[string]any{changedFile("removed", "old/x.go")},
			stage:   func(_ *forgeStub, pull *ForgePullRequest) { pull.MergeSHA = githubMovedSHA },
		},
		{
			name:    "a directory its parent lists cannot be read",
			changed: []map[string]any{changedFile("removed", "pkg/old.go")},
			stage: func(stub *forgeStub, _ *ForgePullRequest) {
				stub.json("GET "+lostWorkContents+"/pkg", http.StatusNotFound, map[string]string{"message": "Not Found"})
			},
		},
		{
			name: "a read is refused",
			stage: func(stub *forgeStub, _ *ForgePullRequest) {
				stub.json("GET "+lostWorkContents+"/pkg", http.StatusForbidden, map[string]string{"message": "forbidden"})
			},
			want: ErrBackend,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			changed, tip, merge, want := tc.changed, tc.tip, tc.merge, tc.want
			if changed == nil {
				changed = modified
			}
			if tip == nil {
				tip = tree
			}
			if merge == nil {
				merge = tree
			}
			if want == nil {
				want = ErrLostWorkUndecided
			}
			backend, stub := lostWorkStub(t, changed, tip, merge)
			pull := lostWorkPull()
			if tc.stage != nil {
				tc.stage(stub, pull)
			}
			finds, err := CheckLostWork(context.Background(), backend, githubRepo, pull)
			if !errors.Is(err, want) || finds != nil {
				t.Fatalf("CheckLostWork = %+v, %v, want %v", finds, err, want)
			}
		})
	}

	t.Run("no pull request", func(t *testing.T) {
		backend, _ := lostWorkStub(t, modified, tree, tree)
		if _, err := CheckLostWork(context.Background(), backend, githubRepo, nil); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("err = %v, want ErrInvalidInput", err)
		}
	})
}
