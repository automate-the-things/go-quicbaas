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
	"cmp"
	"slices"
	"strings"
)

// MergeCandidate is everything the merge gate reads about one open pull
// request (SF-MR-01, SF-D-33; plan #2364 S1): the pull request as the forge
// reports it, the repository's main branch, the contexts its branch
// protection requires, the check runs recorded for it and the review half of
// the binding.
//
// Review carries the binding's Policy, the Reviews, AuthorModelFamilies,
// AuthorLogin and Advisory. Its HeadSHA, Draft, PullRequestState and Checks
// are ignored: the gate takes them from Pull and Checks.
type MergeCandidate struct {
	Repo       RepoRef
	MainBranch string
	Pull       ForgePullRequest

	// RequiredContexts are the check names the branch protection requires
	// green (ForgeBranchProtection.RequiredContexts). Empty refuses: nothing
	// would protect the head.
	RequiredContexts []string

	Checks []CheckRecord

	// CodeReview is true when the pull request is on the code-review path
	// (it carries the code-review label). Only then does the gate require a
	// current approval on the head (SF-MR-01, SF-D-33); every pull request,
	// on the path or not, is held while a REQUEST_CHANGES stands on its head.
	CodeReview bool
	Review     GateInput
}

// MergeGateReason names one ground on which the merge gate refuses a
// candidate. The constants are declared in the order the gate reports them.
type MergeGateReason string

const (
	// MergeBlockedNotOpen is a pull request that is closed or merged.
	MergeBlockedNotOpen MergeGateReason = "not_open"
	// MergeBlockedDraft is a pull request its author marked unfinished.
	MergeBlockedDraft MergeGateReason = "draft"
	// MergeBlockedNotMergeable is a conflict, or a mergeability the forge
	// has not computed yet.
	MergeBlockedNotMergeable MergeGateReason = "not_mergeable"
	// MergeBlockedBaseNotMain is a pull request based on another branch, or
	// a candidate that names no main branch.
	MergeBlockedBaseNotMain MergeGateReason = "base_not_main"
	// MergeBlockedHeadUnknown is a pull request with no head commit, to
	// which no check and no approval can bind.
	MergeBlockedHeadUnknown MergeGateReason = "head_unknown"
	// MergeBlockedNoRequiredChecks is a branch protection that requires no
	// check: the gate fails closed.
	MergeBlockedNoRequiredChecks MergeGateReason = "no_required_checks"
	// MergeBlockedCheckMissing is a required context with no run on the
	// head, or only skipped runs.
	MergeBlockedCheckMissing MergeGateReason = "required_check_missing"
	// MergeBlockedCheckPending is a required context still running on the
	// head.
	MergeBlockedCheckPending MergeGateReason = "required_check_pending"
	// MergeBlockedCheckRed is a required context that finished on the head
	// without success.
	MergeBlockedCheckRed MergeGateReason = "required_check_red"
	// MergeBlockedChangesRequested is a REQUEST_CHANGES standing on the head.
	MergeBlockedChangesRequested MergeGateReason = "changes_requested"
	// MergeBlockedApprovalNotOnHead is a head without the approvals the
	// review policy requires on it.
	MergeBlockedApprovalNotOnHead MergeGateReason = "approval_not_on_head"
)

// MergeGateRefusal is one reason the gate refused, with what it saw.
type MergeGateRefusal struct {
	Reason MergeGateReason
	Detail string
}

// MergeGateDecision is the merge gate's verdict on one head: every refusal,
// in the declaration order of the MergeGateReason constants. No refusal is a
// candidate the factory may arm.
type MergeGateDecision struct {
	HeadSHA  string
	Refusals []MergeGateRefusal
}

// Clear reports that nothing refuses the candidate.
func (d MergeGateDecision) Clear() bool { return len(d.Refusals) == 0 }

// Reasons lists the refusal reasons in the order they were found; nil when
// the decision is clear.
func (d MergeGateDecision) Reasons() []MergeGateReason {
	if len(d.Refusals) == 0 {
		return nil
	}
	reasons := make([]MergeGateReason, 0, len(d.Refusals))
	for _, r := range d.Refusals {
		reasons = append(reasons, r.Reason)
	}
	return reasons
}

// EvaluateMergeGate judges whether the factory may arm a merge of the
// candidate (SF-MR-01, SF-D-33; plan #2364 S1): the pull request is open, not
// a draft, mergeable and based on main; every required context is green on
// its head; the approval is current on that head and no REQUEST_CHANGES
// stands. It never clears on a red, pending or missing check.
//
// Every refusal is returned, not only the first, in the declaration order of
// the MergeGateReason constants. The function is pure: no forge, store or
// clock, and the candidate (its slices included) is never modified.
func EvaluateMergeGate(c MergeCandidate) MergeGateDecision {
	head := strings.TrimSpace(c.Pull.HeadSHA)
	decision := MergeGateDecision{HeadSHA: c.Pull.HeadSHA}
	refuse := func(reason MergeGateReason, detail string) {
		decision.Refusals = append(decision.Refusals, MergeGateRefusal{Reason: reason, Detail: detail})
	}

	if c.Pull.Merged || !strings.EqualFold(strings.TrimSpace(c.Pull.State), string(PullRequestOpen)) {
		state := strings.TrimSpace(c.Pull.State)
		if c.Pull.Merged {
			state = string(PullRequestMerged)
		}
		refuse(MergeBlockedNotOpen, "pull request is "+quoteOrEmpty(state))
	}
	if c.Pull.Draft {
		refuse(MergeBlockedDraft, "the author marked this pull request a draft")
	}
	if !c.Pull.Mergeable {
		refuse(MergeBlockedNotMergeable, "the forge does not report the branch mergeable (conflict or not yet computed)")
	}
	mainBranch := strings.TrimSpace(c.MainBranch)
	if base := strings.TrimSpace(c.Pull.BaseRef); mainBranch == "" || base != mainBranch {
		refuse(MergeBlockedBaseNotMain, "base "+quoteOrEmpty(base)+" is not the main branch "+quoteOrEmpty(mainBranch))
	}
	if head == "" {
		refuse(MergeBlockedHeadUnknown, "no head commit is recorded, so no check or approval can bind to it")
	}

	missing, pending, red, anyRequired := judgeRequiredChecks(c.RequiredContexts, c.Checks, head)
	if !anyRequired {
		refuse(MergeBlockedNoRequiredChecks, "the branch protection requires no check, so nothing protects the head")
	}
	for _, name := range missing {
		refuse(MergeBlockedCheckMissing, "required check "+name+" has no run on the head")
	}
	for _, name := range pending {
		refuse(MergeBlockedCheckPending, "required check "+name+" has not finished on the head")
	}
	for _, name := range red {
		refuse(MergeBlockedCheckRed, "required check "+name+" did not succeed on the head")
	}

	if head != "" && !c.CodeReview {
		// Off the code-review path no approval is required, but a standing
		// REQUEST_CHANGES on the head still holds the pull request.
		for _, review := range latestVerdictsForHead(c.Review.Advisory.Binding(c.Review.Reviews), head) {
			if review.Verdict == VerdictRequestChanges {
				refuse(MergeBlockedChangesRequested, review.Reviewer+" requested changes")
			}
		}
	}
	if head != "" && c.CodeReview {
		// The pull-request state, draft and checks are judged above, so the
		// review gate sees them as passing and reports the review half alone.
		in := c.Review
		in.HeadSHA = head
		in.Draft = false
		in.PullRequestState = PullRequestOpen
		in.Checks = nil
		in.Policy.RequireGreenChecks = false
		review := EvaluateReviewGate(in)
		switch {
		case review.Reason.Clear():
		case review.Reason == GateBlockedChangesRequested:
			refuse(MergeBlockedChangesRequested, review.Detail)
		default:
			refuse(MergeBlockedApprovalNotOnHead, string(review.Reason)+": "+review.Detail)
		}
	}
	return decision
}

// OrderForQueue returns the merge candidates in the order they enter the
// merge queue (SF-MR-04, SF-D-33, plan #2364 S2): the rank of each PR's row
// issue first, higher before lower, where the rank is
// inputs.ComputedForIssue(rowIssues[c.Pull.Number]) over the repository's
// priority inputs (release-blocker, priority label, milestone and blast
// radius). A candidate with no row issue (an absent key or a nil value; a nil
// map is valid) ranks as inputs.Computed(), the same as an unlabelled issue.
// Equal ranks go by ascending PR number, and equal numbers keep their input
// order.
//
// It is pure and deterministic: it reads no context, forge, store or clock,
// and modifies neither the candidates, the map nor the issues. The result is
// a new slice; an empty or nil input returns nil.
func OrderForQueue(candidates []MergeCandidate, inputs PriorityInputs, rowIssues map[int]*ForgeIssue) []MergeCandidate {
	if len(candidates) == 0 {
		return nil
	}
	type ranked struct {
		rank      int
		candidate MergeCandidate
	}
	order := make([]ranked, len(candidates))
	for i, c := range candidates {
		order[i] = ranked{rank: inputs.ComputedForIssue(rowIssues[c.Pull.Number]), candidate: c}
	}
	slices.SortStableFunc(order, func(a, b ranked) int {
		if byRank := cmp.Compare(b.rank, a.rank); byRank != 0 {
			return byRank
		}
		return cmp.Compare(a.candidate.Pull.Number, b.candidate.Pull.Number)
	})
	out := make([]MergeCandidate, len(order))
	for i, r := range order {
		out[i] = r.candidate
	}
	return out
}

// judgeRequiredChecks sorts the required contexts by their state on head:
// missing (no run, or only skipped runs), pending (a run not finished) or red
// (a finished run that did not succeed). Names match case-insensitively
// after trimming, and a context listed twice is judged once. anyRequired reports
// whether a non-empty context was required at all.
func judgeRequiredChecks(required []string, checks []CheckRecord, head string) (missing, pending, red []string, anyRequired bool) {
	seen := make(map[string]bool, len(required))
	for _, raw := range required {
		name := strings.TrimSpace(raw)
		if name == "" {
			continue
		}
		key := strings.ToLower(name)
		if seen[key] {
			continue
		}
		seen[key] = true
		anyRequired = true

		counted, unfinished, failed := 0, false, false
		for _, check := range checks {
			if head == "" || check.HeadSHA != head || !strings.EqualFold(strings.TrimSpace(check.Name), name) {
				continue
			}
			if check.Status == CheckSkipped {
				continue
			}
			counted++
			switch {
			case !check.Status.Finished():
				unfinished = true
			case check.Status != CheckSuccess:
				failed = true
			}
		}
		switch {
		case counted == 0:
			missing = append(missing, name)
		case unfinished:
			pending = append(pending, name)
		case failed:
			red = append(red, name)
		}
	}
	return missing, pending, red, anyRequired
}

// quoteOrEmpty renders s quoted, or "(empty)" when it is blank.
func quoteOrEmpty(s string) string {
	if s == "" {
		return "(empty)"
	}
	return `"` + s + `"`
}
