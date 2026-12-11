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
	"fmt"
	"strings"
)

// FoldRefusal is why a member pull request was not folded into its epic.
type FoldRefusal struct {
	// Reason is head_moved, conflict, unsigned or attribution.
	Reason string
	// Detail names the commit, the branch or the conflicted files.
	Detail string
}

// FoldResult is what one FoldMemberPR call did.
type FoldResult struct {
	// Member and Epic are the two pull requests' numbers.
	Member int
	Epic   int
	// Folded is true when this call merged the member's branch into the epic
	// branch, posted the pointer and closed the member pull request.
	Folded bool
	// MergeSHA is the epic branch's head after the merge.
	MergeSHA string
	// Refusal says why the member was not folded; nil when it was, or when
	// it was already closed.
	Refusal *FoldRefusal
	// NeedsFixLane is true when the merge conflicts: the per-tick pass wakes
	// a fix lane on the epic branch (SF-TR-04).
	NeedsFixLane bool
}

// foldMerger is the git half of a fold: branchMerger, checked out on the
// epic branch.
type foldMerger interface {
	Target() string
	Merge(src mergeSource) (string, *mergeRefusal, error)
	Push() (string, error)
}

// FoldMemberPR folds a member pull request found beside its epic's pull
// request into the epic, in one pass: the member's branch is merged into the
// epic branch, signed and no-fast-forward (plan #2362 Q3 (b): a merge, never a
// cherry-pick or a rebase, SF-TR-03 and SF-TR-07), the epic branch is pushed
// with a plain push, a comment on the member pull request points to the epic's,
// and the member pull request is closed.
//
// The member is read from the forge first: one that is already closed or
// merged is a no-op, so a second call after a fold changes nothing. A merge
// that is refused (the member's head moved, a commit is unsigned or carries an
// AI attribution trailer, or the merge conflicts) pushes, comments on and
// closes nothing; a conflict sets NeedsFixLane (SF-TR-04). It refuses, without
// a write: an epic pull request that is not open or not from repo; a merger
// that is not on the epic branch; a member that is the epic itself, comes
// from a fork, or comes from the epic branch.
func FoldMemberPR(ctx context.Context, forge ForgeBackend, repo RepoRef, epic ForgePullRequest, member int, merger foldMerger) (*FoldResult, error) {
	if forge == nil {
		return nil, &InvalidInputError{Field: "forge", Message: "a fold needs a forge"}
	}
	if merger == nil {
		return nil, &InvalidInputError{Field: "merger", Message: "a fold needs a merger on the epic branch"}
	}
	if strings.TrimSpace(repo.Owner) == "" || strings.TrimSpace(repo.Repo) == "" {
		return nil, &InvalidInputError{Field: "repo", Message: "a fold needs its repository"}
	}
	if epic.HeadRef == "" || !isEpicPull(repo, epic.HeadRef, epic) {
		return nil, &InvalidInputError{Field: "epic", Message: fmt.Sprintf("pull request #%d is not an open pull request from a branch of %s/%s", epic.Number, repo.Owner, repo.Repo)}
	}
	if member == epic.Number {
		return nil, &InvalidInputError{Field: "member", Message: fmt.Sprintf("pull request #%d is the epic's own", member)}
	}
	if got := merger.Target(); got != epic.HeadRef {
		return nil, &InvalidInputError{Field: "merger", Message: fmt.Sprintf("the merger is on %s, not the epic branch %s", got, epic.HeadRef)}
	}
	pr, err := forge.GetPullRequest(ctx, repo, member)
	if err != nil {
		return nil, err
	}
	result := &FoldResult{Member: member, Epic: epic.Number}
	if pr.Merged || !strings.EqualFold(pr.State, "open") {
		return result, nil
	}
	if !strings.EqualFold(pr.HeadRepo.Owner, repo.Owner) || !strings.EqualFold(pr.HeadRepo.Repo, repo.Repo) {
		return nil, &InvalidInputError{Field: "member", Message: fmt.Sprintf("pull request #%d head %s/%s is not in %s/%s", member, pr.HeadRepo.Owner, pr.HeadRepo.Repo, repo.Owner, repo.Repo)}
	}
	if pr.HeadRef == "" || pr.HeadRef == epic.HeadRef {
		return nil, &InvalidInputError{Field: "member", Message: fmt.Sprintf("pull request #%d does not come from a member branch", member)}
	}
	sha, refusal, err := merger.Merge(mergeSource{PullRequest: pr.Number, Title: pr.Title, Branch: pr.HeadRef, HeadSHA: pr.HeadSHA})
	if err != nil {
		return nil, err
	}
	if refusal != nil {
		result.Refusal = &FoldRefusal{Reason: string(refusal.Reason), Detail: refusal.Detail}
		result.NeedsFixLane = refusal.Reason == mergeRefusedConflict
		return result, nil
	}
	if _, err := merger.Push(); err != nil {
		return nil, err
	}
	result.MergeSHA = sha
	if _, err := forge.CommentOnPullRequest(ctx, repo, member, foldPointer(epic, pr, sha)); err != nil {
		return nil, err
	}
	if err := forge.ClosePullRequest(ctx, repo, member); err != nil {
		return nil, err
	}
	result.Folded = true
	return result, nil
}

// foldPointer is the comment a folded member pull request is closed with.
func foldPointer(epic ForgePullRequest, member *ForgePullRequest, sha string) string {
	target := fmt.Sprintf("#%d", epic.Number)
	if epic.URL != "" {
		target += " (" + epic.URL + ")"
	}
	return fmt.Sprintf("Folded into the epic pull request %s: `%s` was merged into `%s` at `%s`, signed and no-fast-forward. "+
		"This pull request is closed; its work lands with %s.",
		target, member.HeadRef, epic.HeadRef, shortSHA(sha), fmt.Sprintf("#%d", epic.Number))
}
