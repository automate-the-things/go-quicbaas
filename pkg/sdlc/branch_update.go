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

// BranchUpdateResult is what one UpdateBehindBranch call did.
type BranchUpdateResult struct {
	// PullRequest is the number of the pull request whose branch was updated.
	PullRequest int
	// Updated is true when main was merged into the head branch and pushed.
	Updated bool
	// HeadSHA is the head branch's head after the merge; empty when not
	// Updated.
	HeadSHA string
	// Refusal says why the merge was refused; nil when it was not tried or
	// it went through.
	Refusal *FoldRefusal
	// NeedsFixLane is true when main conflicts with the head branch: the
	// per-tick pass wakes a fix lane on that branch (SF-TR-04).
	NeedsFixLane bool
}

// UpdateBehindBranch executes PlanBranchUpdate's StepBackMerge on an epic or
// member pull request's head branch (SF-TR-07, SF-D-27): when the branch is
// behind main or conflicts with it, mainBranch at mainHead is merged into the
// head branch through merger (signed and no-fast-forward, never a rebase or a
// force-push) and the branch is pushed with a plain push. An up to date,
// mergeable branch needs no step: the result is not Updated and nothing is
// written.
//
// The signature and attribution checks of branchMerger apply to main's
// incoming commits unchanged. A refused merge (main moved past mainHead, a
// commit is unsigned or attributed, or the merge conflicts) pushes nothing;
// a conflict sets NeedsFixLane (SF-TR-04). It refuses with
// *InvalidInputError, without a write: every PlanBranchUpdate refusal (a
// closed or merged pull request, an empty head branch, a head outside repo),
// an empty mainHead, and a merger that is not on the pull request's head
// branch.
func UpdateBehindBranch(ctx context.Context, repo RepoRef, mainBranch, mainHead string, pr ForgePullRequest, behind bool, merger foldMerger) (*BranchUpdateResult, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if merger == nil {
		return nil, &InvalidInputError{Field: "merger", Message: "a branch update needs a merger on the head branch"}
	}
	if strings.TrimSpace(mainHead) == "" {
		return nil, &InvalidInputError{Field: "main_head", Message: "a branch update needs main's head commit"}
	}
	step, err := PlanBranchUpdate(repo, mainBranch, pr, behind)
	if err != nil {
		return nil, err
	}
	if got := merger.Target(); got != pr.HeadRef {
		return nil, &InvalidInputError{Field: "merger", Message: fmt.Sprintf("the merger is on %s, not the head branch %s of pull request #%d", got, pr.HeadRef, pr.Number)}
	}
	result := &BranchUpdateResult{PullRequest: pr.Number}
	if step == nil {
		return result, nil
	}
	sha, refusal, err := merger.Merge(mergeSource{PullRequest: pr.Number, Title: step.Title, Branch: step.Source, HeadSHA: mainHead})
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
	result.Updated = true
	result.HeadSHA = sha
	return result, nil
}
