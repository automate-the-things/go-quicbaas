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
// are ignored: the gate takes them from Pull and Checks. No approval by
// Pull.Author counts, whatever AuthorLogin records.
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
	// on the path or not, is held while a REQUEST_CHANGES or an errored
	// review stands on its head.
	CodeReview bool

	// ReviewContext is the project's required review status context
	// (ProjectBinding.RequiredReviewContext); empty takes
	// DefaultReviewStatusContext. See
	// MergeGateDecision.PublishReviewNotRequired.
	ReviewContext string

	Review GateInput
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
	// review policy requires on it, or with a review that errored.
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

	// PublishReviewNotRequired is the required review context the merge pass
	// publishes green on HeadSHA, as "no review required", before it arms the
	// pull request; empty when there is none to publish. It is set only on a
	// clear decision for a pull request off the code-review path whose head
	// has no run of that context: nobody requests a review there (SF-RV-01),
	// so the context would never report. Any run on the head, a skipped one
	// included, is judged like every other required check and is never
	// overwritten.
	PublishReviewNotRequired string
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
// stands. It never clears on a red, pending or missing check; the one context
// it does not wait for is the required review context of a pull request off
// the code-review path, which it names in PublishReviewNotRequired.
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
	publish := ""
	if !c.CodeReview && head != "" {
		missing, publish = setAsideUnrequestedReview(missing, c.Checks, head,
			cmp.Or(strings.TrimSpace(c.ReviewContext), DefaultReviewStatusContext))
	}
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

	if head != "" {
		// Off the code-review path no approval is required, but a standing
		// REQUEST_CHANGES or an errored review on the head still holds the
		// pull request.
		standing, refused := standingRefusals(c.Review, head)
		decision.Refusals = append(decision.Refusals, standing...)
		if c.CodeReview {
			if detail := approvalRefusal(c.Review, head, c.Pull.Author, refused); detail != "" {
				refuse(MergeBlockedApprovalNotOnHead, detail)
			}
		}
	}
	if decision.Clear() {
		decision.PublishReviewNotRequired = publish
	}
	return decision
}

// standingRefusals lists every binding request for changes standing on head,
// then every errored review, with the reviewers they came from. They are
// collected here because the review gate stops at the first it meets.
func standingRefusals(in GateInput, head string) (refusals []MergeGateRefusal, refused map[string]bool) {
	var changes, errored []MergeGateRefusal
	refused = map[string]bool{}
	for _, review := range latestVerdictsForHead(in.Advisory.Binding(in.Reviews), head) {
		switch review.Verdict {
		case VerdictRequestChanges:
			changes = append(changes, MergeGateRefusal{
				Reason: MergeBlockedChangesRequested, Detail: review.Reviewer + " requested changes",
			})
		case VerdictError:
			errored = append(errored, MergeGateRefusal{
				Reason: MergeBlockedApprovalNotOnHead,
				Detail: string(GateBlockedReviewErrored) + ": review by " + review.Reviewer +
					" could not be produced for this head",
			})
		default:
			continue
		}
		refused[review.Reviewer] = true
	}
	return slices.Concat(changes, errored), refused
}

// approvalRefusal is why the review gate does not find the approvals the
// policy requires on head, empty when it does. The reviewers in refused are
// set aside: standingRefusals reported them.
//
// author is the opener the forge reports, and approvals are judged against
// it. An opener recorded in the review input that differs can only add a
// refusal, never lift one.
func approvalRefusal(in GateInput, head, author string, refused map[string]bool) string {
	// The pull-request state, draft and checks are judged by the merge gate,
	// so the review gate sees them as passing and reports the approvals alone.
	in.Reviews = slices.DeleteFunc(slices.Clone(in.Reviews), func(r ReviewRecord) bool { return refused[r.Reviewer] })
	in.HeadSHA = head
	in.Draft = false
	in.PullRequestState = PullRequestOpen
	in.Checks = nil
	in.Policy.RequireGreenChecks = false
	decision := EvaluateReviewGate(in)
	if decision.Reason.Clear() && strings.TrimSpace(author) != "" {
		in.AuthorLogin = author
		decision = EvaluateReviewGate(in)
	}
	if decision.Reason.Clear() {
		return ""
	}
	return string(decision.Reason) + ": " + decision.Detail
}

// setAsideUnrequestedReview takes the review context out of the missing
// contexts when it has no run at all on head, and returns it as the context to
// publish. A skipped run is a run: it verified nothing, so the context stays
// missing and is never published.
func setAsideUnrequestedReview(missing []string, checks []CheckRecord, head, reviewContext string) (rest []string, publish string) {
	i := slices.IndexFunc(missing, func(name string) bool { return strings.EqualFold(name, reviewContext) })
	if i < 0 || slices.ContainsFunc(checks, func(check CheckRecord) bool {
		return check.HeadSHA == head && strings.EqualFold(strings.TrimSpace(check.Name), reviewContext)
	}) {
		return missing, ""
	}
	return slices.Delete(slices.Clone(missing), i, i+1), missing[i]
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
