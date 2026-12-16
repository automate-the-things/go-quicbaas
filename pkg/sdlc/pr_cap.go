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
	"fmt"
	"strings"
)

// OpenPRCapPolicy is a repository's cap on open, non-draft pull requests
// (SF-TR-01). The cap is a per-repository setting with no built-in default
// (owner brief F11): a Cap of zero or less is refused, and the gate fails
// closed. The repository's setting is ProjectBinding.OpenPRCap
// (`open_pr_cap`); ProjectBinding.OpenPRCapPolicy reads it.
type OpenPRCapPolicy struct {
	// Cap is the largest number of open, non-draft pull requests the
	// repository may hold. A new pull request opened at the cap stays draft.
	Cap int
}

// Validate refuses a cap of zero or less with *InvalidInputError on the
// binding's `open_pr_cap` field: the cap has no default to fall back to.
func (p OpenPRCapPolicy) Validate() error {
	if p.Cap <= 0 {
		return &InvalidInputError{
			Field:   "open_pr_cap",
			Message: fmt.Sprintf("is required and must be positive, got %d: the repository's cap on open non-draft pull requests has no default", p.Cap),
		}
	}
	return nil
}

// OpenPRCapPolicy is the binding's open-PR cap as the policy the gate reads.
func (b *ProjectBinding) OpenPRCapPolicy() OpenPRCapPolicy {
	if b == nil {
		return OpenPRCapPolicy{}
	}
	return OpenPRCapPolicy{Cap: b.OpenPRCap}
}

// countsAgainstOpenPRCap reports whether pr counts against the open-PR cap:
// an open, non-draft, unmerged pull request. Drafts never count (F11). The
// lane launch gate (SF-LN-03) counts the same pulls.
func countsAgainstOpenPRCap(pr ForgePullRequest) bool {
	return strings.EqualFold(pr.State, "open") && !pr.Draft && !pr.Merged
}

// CountOpenNonDraftPRs counts the open, non-draft, unmerged pull requests in
// pulls (SF-TR-01, F11). State is compared case-insensitively.
func CountOpenNonDraftPRs(pulls []ForgePullRequest) int {
	n := 0
	for _, pr := range pulls {
		if countsAgainstOpenPRCap(pr) {
			n++
		}
	}
	return n
}

// HoldDraftAtOpenPRCap reports whether a pull request must stay draft because
// the repository is at its open-PR cap (SF-TR-01): verified work waits in its
// branch until an open pull request merges or closes. promoting is the number
// of the pull request about to be opened or marked ready (zero for one not yet
// opened); it is not counted against itself. A cap of zero or less is refused
// with *InvalidInputError and the answer is to hold (fail closed, F11).
func HoldDraftAtOpenPRCap(policy OpenPRCapPolicy, pulls []ForgePullRequest, promoting int) (bool, error) {
	if err := policy.Validate(); err != nil {
		return true, err
	}
	n := 0
	for _, pr := range pulls {
		if promoting != 0 && pr.Number == promoting {
			continue
		}
		if countsAgainstOpenPRCap(pr) {
			n++
		}
	}
	return n >= policy.Cap, nil
}

// PlanBranchUpdate answers a pull request whose branch is behind main
// (behind) or conflicts with it (not Mergeable) with one StepBackMerge step
// that merges mainBranch into the pull request's head branch, never a rebase
// (SF-TR-07): the branch keeps its history and its reviewed commits. An up to
// date, mergeable pull request needs no step and gets nil. A closed or merged
// pull request, an empty mainBranch or HeadRef, and a head branch outside repo
// (a fork, another repository, or no head repository) are refused with
// *InvalidInputError: the factory only updates branches it owns. Repository
// names are compared case-insensitively. pr is not modified.
func PlanBranchUpdate(repo RepoRef, mainBranch string, pr ForgePullRequest, behind bool) (*Step, error) {
	if mainBranch == "" {
		return nil, &InvalidInputError{Field: "main_branch", Message: "main branch is empty"}
	}
	if pr.HeadRef == "" {
		return nil, &InvalidInputError{Field: "head_ref", Message: fmt.Sprintf("pull request #%d has no head branch", pr.Number)}
	}
	if pr.Merged || !strings.EqualFold(pr.State, "open") {
		return nil, &InvalidInputError{Field: "state", Message: fmt.Sprintf("pull request #%d is not open", pr.Number)}
	}
	if repo.Owner == "" || repo.Repo == "" ||
		!strings.EqualFold(pr.HeadRepo.Owner, repo.Owner) ||
		!strings.EqualFold(pr.HeadRepo.Repo, repo.Repo) {
		return nil, &InvalidInputError{
			Field: "head_repo",
			Message: fmt.Sprintf("pull request #%d head %s/%s is not in %s/%s",
				pr.Number, pr.HeadRepo.Owner, pr.HeadRepo.Repo, repo.Owner, repo.Repo),
		}
	}
	if !behind && pr.Mergeable {
		return nil, nil
	}
	return &Step{
		Kind:   StepBackMerge,
		Source: mainBranch,
		Target: pr.HeadRef,
		Title:  fmt.Sprintf("Merge %s into %s", mainBranch, pr.HeadRef),
		Body: fmt.Sprintf("Pull request #%d is behind or conflicts with %s: merge %s into %s (SF-TR-07, never a rebase).",
			pr.Number, mainBranch, mainBranch, pr.HeadRef),
	}, nil
}
