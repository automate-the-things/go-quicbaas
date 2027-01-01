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
	"path"
	"strconv"
)

// ErrLostWorkUndecided indicates the lost-work check could not tell whether a
// merge holds everything its branch held.
var ErrLostWorkUndecided = errors.New("sdlc: the lost-work check cannot tell")

// LostWorkUndecidedError reports why the check could not judge a branch. The
// caller keeps the branch.
type LostWorkUndecidedError struct {
	// Subject names the pull request, as owner/repo#number.
	Subject string

	// Reason is what the check could not settle.
	Reason string
}

// Error implements the error interface.
func (e *LostWorkUndecidedError) Error() string {
	return ErrLostWorkUndecided.Error() + ": " + e.Subject + ": " + e.Reason
}

// Unwrap returns the sentinel for errors.Is support.
func (e *LostWorkUndecidedError) Unwrap() error { return ErrLostWorkUndecided }

// LostWorkKind is how a path of a merged branch differs in the merge commit.
type LostWorkKind string

const (
	// LostWorkMissing is a path the branch holds and the merge commit lacks.
	LostWorkMissing LostWorkKind = "missing"

	// LostWorkDiffers is a path both hold, with other content.
	LostWorkDiffers LostWorkKind = "differs"

	// LostWorkNotDeleted is a path the branch deleted, or renamed away, that
	// the merge commit still holds.
	LostWorkNotDeleted LostWorkKind = "not_deleted"
)

// LostWork is one path of a merged branch that its merge commit does not hold
// as the branch left it.
type LostWork struct {
	Path string       `json:"path"`
	Kind LostWorkKind `json:"kind"`

	// BranchID and MergeID are the path's git object IDs at the tip of the
	// branch and in the merge commit, empty where the path is absent.
	BranchID string `json:"branch_id,omitempty"`
	MergeID  string `json:"merge_id,omitempty"`
}

// lostWorkReads is what the check reads. It names no write, so the check
// cannot make one.
type lostWorkReads interface {
	ListPullRequestFiles(ctx context.Context, repo RepoRef, number int) ([]ForgeChangedFile, error)
	RepoFiles(ctx context.Context, repo RepoRef, ref, dir string) ([]ForgeFile, error)
	GetBranch(ctx context.Context, repo RepoRef, name string) (*ForgeBranch, error)
}

// CheckLostWork compares every path a merged pull request changed at the tip of
// its branch with the same path in the merge commit, and returns the paths the
// merge does not hold as the branch left them. No finds and no error means
// that nothing on the branch was lost.
//
// Paths are compared by git object ID, so a squash, and a merge that landed
// beside others, are judged by what they hold. A path that another pull
// request also changed is a find. The IDs carry content, not mode: a merge
// that dropped only an executable bit is not seen.
//
// WHERE IT CANNOT TELL, IT IS AN ERROR, and the caller keeps the branch: a
// listing the forge cut short, a path the listings contradict each other on, a
// branch that has moved since the merge or lives in a fork. It only reads.
func CheckLostWork(ctx context.Context, forge lostWorkReads, repo RepoRef, pull *ForgePullRequest) ([]LostWork, error) {
	if pull == nil {
		return nil, &InvalidInputError{Field: "pull_request", Message: "the lost-work check judges a merged pull request"}
	}
	subject := repo.String() + "#" + strconv.Itoa(pull.Number)
	undecided := func(reason string) error {
		return &LostWorkUndecidedError{Subject: subject, Reason: reason}
	}
	switch {
	case !pull.Merged:
		return nil, undecided("it is not merged")
	case pull.MergeSHA == "":
		return nil, undecided("the forge names no merge commit")
	case pull.HeadSHA == "" || pull.HeadRef == "":
		return nil, undecided("the forge names no head")
	case !sameRepo(pull.HeadRepo, repo):
		return nil, undecided("its branch is not in this repository")
	}

	changed, err := forge.ListPullRequestFiles(ctx, repo, pull.Number)
	if err != nil {
		return nil, err
	}
	if len(changed) == 0 {
		return nil, undecided("the forge lists no changed file")
	}

	tip := &lostWorkCommit{forge: forge, repo: repo, sha: pull.HeadSHA, dirs: map[string][]ForgeFile{}}
	merge := &lostWorkCommit{forge: forge, repo: repo, sha: pull.MergeSHA, dirs: map[string][]ForgeFile{}}
	var finds []LostWork
	for _, judged := range lostWorkPaths(changed) {
		if judged.path == "" {
			return nil, undecided("the forge lists a changed file with no path")
		}
		left, err := tip.entry(ctx, subject, judged.path)
		if err != nil {
			return nil, err
		}
		if (left == nil) != judged.gone {
			return nil, undecided("the changed files and the tip disagree on whether the branch holds " + judged.path)
		}
		landed, err := merge.entry(ctx, subject, judged.path)
		if err != nil {
			return nil, err
		}
		if find := compareLostWork(judged.path, left, landed); find != nil {
			finds = append(finds, *find)
		}
	}

	// Last, so that a push made while the trees were read is seen.
	branch, err := forge.GetBranch(ctx, repo, pull.HeadRef)
	if err != nil {
		return nil, err
	}
	if branch.SHA != pull.HeadSHA {
		return nil, undecided("its branch is at " + shortSHA(branch.SHA) + ", not at the merged head " + shortSHA(pull.HeadSHA))
	}
	return finds, nil
}

// lostWorkPath is one path to judge, and whether the branch did away with it.
type lostWorkPath struct {
	path string
	gone bool
}

// lostWorkPaths is every path the changed files name, once each: a deleted
// path and the source of a rename as gone, unless the branch put another file
// there. The source of a copy is not a change.
func lostWorkPaths(changed []ForgeChangedFile) []lostWorkPath {
	seen := make(map[string]bool, len(changed))
	paths := make([]lostWorkPath, 0, len(changed))
	add := func(path string, gone bool) {
		if !seen[path] {
			seen[path] = true
			paths = append(paths, lostWorkPath{path: path, gone: gone})
		}
	}
	for _, file := range changed {
		// GitHub says removed where Gitea and GitLab say deleted.
		add(file.Path, file.Status == "removed" || file.Status == "deleted")
	}
	for _, file := range changed {
		if file.PreviousPath != "" && file.Status != "copied" {
			add(file.PreviousPath, true)
		}
	}
	return paths
}

// compareLostWork is the find a path's two entries make, nil when they agree.
func compareLostWork(path string, left, landed *ForgeFile) *LostWork {
	switch {
	case left == nil && landed == nil:
		return nil
	case left == nil:
		return &LostWork{Path: path, Kind: LostWorkNotDeleted, MergeID: landed.ID}
	case landed == nil:
		return &LostWork{Path: path, Kind: LostWorkMissing, BranchID: left.ID}
	case left.ID != landed.ID:
		return &LostWork{Path: path, Kind: LostWorkDiffers, BranchID: left.ID, MergeID: landed.ID}
	}
	return nil
}

// lostWorkCommit reads the tree of one commit, each directory once.
type lostWorkCommit struct {
	forge lostWorkReads
	repo  RepoRef
	sha   string
	dirs  map[string][]ForgeFile
}

// entry is what the commit holds at file, nil when it holds nothing there.
//
// A forge answers an absent directory, and a commit it cannot read, with the
// same empty listing. An empty one is therefore believed only when the
// directory above does not list the directory, up to a root that lists
// something.
func (c *lostWorkCommit) entry(ctx context.Context, subject, file string) (*ForgeFile, error) {
	undecided := func(reason string) error {
		return &LostWorkUndecidedError{Subject: subject, Reason: reason + " at " + shortSHA(c.sha)}
	}
	dir := path.Dir(file)
	if dir == "." {
		dir = ""
	}
	entries, listed := c.dirs[dir]
	if !listed {
		var err error
		if entries, err = c.forge.RepoFiles(ctx, c.repo, c.sha, dir); err != nil {
			return nil, err
		}
		c.dirs[dir] = entries
	}
	for i := range entries {
		if entries[i].Path != file {
			continue
		}
		if entries[i].ID == "" {
			return nil, undecided("the forge gives no object ID for " + file)
		}
		return &entries[i], nil
	}
	if len(entries) > 0 {
		return nil, nil
	}
	if dir == "" {
		return nil, undecided("the forge lists no file")
	}
	above, err := c.entry(ctx, subject, dir)
	if err != nil {
		return nil, err
	}
	if above != nil && above.IsDir {
		return nil, undecided("the forge lists no file in " + dir)
	}
	return nil, nil
}
