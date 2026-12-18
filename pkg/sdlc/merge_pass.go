package sdlc

import (
	"cmp"
	"slices"
	"strings"
)

// MergeRefusalCode names one reason the factory merge gate refuses a pull
// request.
type MergeRefusalCode string

const (
	// MergeRefusedDraft is a pull request its author marked unfinished.
	MergeRefusedDraft MergeRefusalCode = "draft"

	// MergeRefusedNotMergeable is a pull request the forge cannot merge
	// cleanly: a conflict with its base, or a mergeability it has not
	// computed.
	MergeRefusedNotMergeable MergeRefusalCode = "not_mergeable"

	// MergeRefusedBaseNotMainTip is a head built on something other than
	// the current tip of the protected branch, so what was verified is not
	// what would land.
	MergeRefusedBaseNotMainTip MergeRefusalCode = "base_not_main_tip"

	// MergeRefusedNoRequiredChecks is a branch protection that names no
	// required check, so nothing would verify the head.
	MergeRefusedNoRequiredChecks MergeRefusalCode = "no_required_checks"

	// MergeRefusedCheckMissing is a required check with no run on the head.
	MergeRefusedCheckMissing MergeRefusalCode = "check_missing"

	// MergeRefusedCheckPending is a required check still running on the
	// head.
	MergeRefusedCheckPending MergeRefusalCode = "check_pending"

	// MergeRefusedCheckFailed is a required check that finished red on the
	// head.
	MergeRefusedCheckFailed MergeRefusalCode = "check_failed"

	// MergeRefusedApprovalNotOnHead is a code-review pull request whose
	// head lacks the approvals the review policy needs: none given, given
	// to an earlier head, or given by a reviewer who is not independent of
	// the author. A pull request without the code-review label needs no
	// approval and is never refused for one.
	MergeRefusedApprovalNotOnHead MergeRefusalCode = "approval_not_on_head"

	// MergeRefusedChangesRequested is a reviewer's standing request for
	// changes on the head.
	MergeRefusedChangesRequested MergeRefusalCode = "changes_requested"

	// MergeRefusedReview is any other refusal of the review gate (a closed
	// pull request, an unknown head, an errored review, an invalid policy,
	// an unknown author); Gate carries which.
	MergeRefusedReview MergeRefusalCode = "review"
)

// MergeRefusal is one reason a pull request may not merge.
type MergeRefusal struct {
	Code MergeRefusalCode

	// Context is the required check context the refusal is about, for the
	// check refusals.
	Context string

	// Gate is the review gate's reason, for the review refusals.
	Gate GateBlockReason

	Detail string
}

// MergeCandidate is everything the merge gate judges about one pull request.
// It is plain data the caller reads from the forge and the delivery record;
// the gate reads nothing itself.
type MergeCandidate struct {
	// PullRequest is the forge's view of the pull request. Its HeadSHA,
	// Draft, State and Merged override the same facts in Review, and so
	// does its Author when the forge names one, so a verdict is always
	// judged against the head and opener the forge reports now.
	PullRequest ForgePullRequest

	// BaseSHA is the commit the pull request's head is built on.
	BaseSHA string

	// MainTipSHA is the tip of the protected branch when the gate runs.
	MainTipSHA string

	// Protection is the protected branch's rule; its RequiredContexts are
	// the checks that must be green on the head.
	Protection ForgeBranchProtection

	// Review carries the review policy, the recorded verdicts and checks,
	// the author's model families and the advisory reviewers.
	Review GateInput

	// RowIssue is the issue of the SPEC row the pull request delivers, as
	// the forge reports it; nil when the pull request names no row. Its
	// priority labels, release-blocker label and milestone place the pull
	// request in the queue order.
	RowIssue *ForgeIssue

	// Priority is the row's project priority inputs (sdlc.Ranker's Inputs
	// for the project's binding): the blast radius and the project default
	// the row issue's rank is computed from. The caller supplies it; the
	// order never reads a binding.
	Priority PriorityInputs
}

// MergeGateResult is the merge gate's answer: Mergeable only when Reasons is
// empty, and otherwise every reason the pull request may not merge.
type MergeGateResult struct {
	// PullRequest is the number of the pull request judged.
	PullRequest int
	Mergeable   bool
	HeadSHA     string
	Approvals   int
	Reasons     []MergeRefusal
}

// EvaluateMergeGate decides whether a pull request may merge, listing every
// reason it may not rather than the first. It is pure: it reads only the
// candidate and calls nothing.
//
// The review part lists every standing request for changes and errored
// review on the forge's current head, then, for a code-review pull request
// only, the review gate's (EvaluateReviewGate) approval answer; the check part is judged per required context of the branch
// protection, because a required check that never reported is a refusal of
// its own that a count of the checks present cannot see.
func EvaluateMergeGate(c MergeCandidate) MergeGateResult {
	pr := c.PullRequest
	result := MergeGateResult{PullRequest: pr.Number, HeadSHA: pr.HeadSHA}
	refuse := func(r MergeRefusal) { result.Reasons = append(result.Reasons, r) }

	if pr.Draft {
		refuse(MergeRefusal{Code: MergeRefusedDraft, Detail: "the author marked this pull request a draft"})
	}
	if !pr.Mergeable {
		refuse(MergeRefusal{Code: MergeRefusedNotMergeable,
			Detail: "the forge reports the pull request cannot merge cleanly into " + pr.BaseRef})
	}
	switch {
	case c.Protection.Branch != "" && pr.BaseRef != c.Protection.Branch:
		refuse(MergeRefusal{Code: MergeRefusedBaseNotMainTip,
			Detail: "the pull request targets " + pr.BaseRef + ", not the protected branch " + c.Protection.Branch})
	case c.MainTipSHA == "" || c.BaseSHA == "":
		refuse(MergeRefusal{Code: MergeRefusedBaseNotMainTip,
			Detail: "the head's base or the main tip is not recorded"})
	case c.BaseSHA != c.MainTipSHA:
		refuse(MergeRefusal{Code: MergeRefusedBaseNotMainTip,
			Detail: "the head is built on " + c.BaseSHA + ", the main tip is " + c.MainTipSHA})
	}

	for _, r := range requiredCheckRefusals(c.Protection, c.Review.Checks, pr.HeadSHA) {
		refuse(r)
	}

	approvals, reviewRefusals := reviewRefusals(c.Review, pr)
	result.Approvals = approvals
	for _, r := range reviewRefusals {
		refuse(r)
	}

	result.Mergeable = len(result.Reasons) == 0
	return result
}

// reviewRefusals judges the review on the forge's current head and turns it
// into merge refusals: every standing binding request for changes and
// every errored review on the head, each on its own, then the review gate's
// answer on what remains (the approvals, the state, the head).
func reviewRefusals(in GateInput, pr ForgePullRequest) (int, []MergeRefusal) {
	in.HeadSHA = pr.HeadSHA
	if pr.Author != "" {
		in.AuthorLogin = pr.Author
	}
	in.PullRequestState = PullRequestState(pr.State)
	if pr.Merged {
		in.PullRequestState = PullRequestMerged
	}
	// The draft and the checks are judged by the merge gate itself: the
	// draft so it does not hide the review's own answer, the checks per
	// required context.
	in.Draft = false
	in.Policy.RequireGreenChecks = false
	in.Checks = nil

	// Every standing binding verdict on the head is a refusal of its own,
	// collected here rather than read from the review gate, which stops at
	// the first: an errored review would otherwise hide a request for
	// changes beside it.
	var refusals []MergeRefusal
	standing := map[string]bool{}
	for _, review := range latestVerdictsForHead(in.Advisory.Binding(in.Reviews), in.HeadSHA) {
		switch review.Verdict {
		case VerdictError:
			refusals = append(refusals, MergeRefusal{Code: MergeRefusedReview, Gate: GateBlockedReviewErrored,
				Detail: "review by " + review.Reviewer + " could not be produced for this head"})
		case VerdictRequestChanges:
			refusals = append(refusals, MergeRefusal{Code: MergeRefusedChangesRequested, Gate: GateBlockedChangesRequested,
				Detail: review.Reviewer + " requested changes"})
		default:
			continue
		}
		standing[review.Reviewer] = true
	}

	// ONLY A code-review PULL REQUEST WAITS FOR AN APPROVAL (SF-MR-01,
	// SF-D-33). The factory requests a review only for that class
	// (SF-RV-01), so any other pull request would wait for a review that
	// never comes. Its standing refusals above still hold; past them only
	// the state and the head are judged.
	if !requiresApproval(pr.Labels) {
		switch {
		case in.PullRequestState != PullRequestOpen:
			refusals = append(refusals, MergeRefusal{Code: MergeRefusedReview, Gate: GateBlockedPullRequestNotOpen,
				Detail: "pull request is " + in.PullRequestState.String()})
		case in.HeadSHA == "":
			refusals = append(refusals, MergeRefusal{Code: MergeRefusedReview, Gate: GateBlockedHeadUnknown,
				Detail: "no head commit recorded, so no verdict can bind to it"})
		}
		return 0, refusals
	}

	// The review gate then judges the rest (the state, the head, the
	// approvals) with the reviewers already refused set aside, so its
	// answer is about what is left and not a repeat of them.
	in.Reviews = slices.DeleteFunc(slices.Clone(in.Reviews), func(r ReviewRecord) bool {
		return standing[r.Reviewer]
	})
	decision := EvaluateReviewGate(in)
	switch decision.Reason {
	case GateClear:
	case GateBlockedInsufficientApprovals, GateBlockedReviewerNotIndependent, GateBlockedSelfApproval:
		refusals = append(refusals, MergeRefusal{Code: MergeRefusedApprovalNotOnHead,
			Gate: decision.Reason, Detail: decision.Detail})
	default:
		refusals = append(refusals, MergeRefusal{Code: MergeRefusedReview,
			Gate: decision.Reason, Detail: decision.Detail})
	}
	return decision.Approvals, refusals
}

// requiresApproval reports whether a pull request's labels put it in the
// review class: the code-review label, matched like the forge's labels are
// elsewhere, case-insensitively after trimming.
func requiresApproval(labels []string) bool {
	return slices.ContainsFunc(labels, func(label string) bool {
		return strings.EqualFold(strings.TrimSpace(label), EpicCodeReviewLabel)
	})
}

// changesRequestedBy names the reviewer whose request for changes the
// review gate reported: the first, in the gate's own order, of the binding
// verdicts on the head.
// requiredCheckRefusals judges each required context of the protection on
// the head: missing when no run of it covers the head (a skipped run
// verified nothing), pending when a run has not finished, failed when the
// newest finished run is not a success.
func requiredCheckRefusals(p ForgeBranchProtection, checks []CheckRecord, headSHA string) []MergeRefusal {
	if !p.RequireStatusChecks || len(p.RequiredContexts) == 0 {
		return []MergeRefusal{{Code: MergeRefusedNoRequiredChecks,
			Detail: "the branch protection requires no status check, so nothing verifies the head"}}
	}
	var refusals []MergeRefusal
	for _, context := range p.RequiredContexts {
		var newest *CheckRecord
		pending := false
		for i := range checks {
			check := &checks[i]
			if check.Name != context || check.HeadSHA != headSHA || headSHA == "" {
				continue
			}
			if !check.Status.Finished() {
				pending = true
				continue
			}
			if check.Status == CheckSkipped {
				continue
			}
			// Newest finished run wins; on a tie the non-success wins.
			if newest == nil || check.FinishedAt.After(newest.FinishedAt) ||
				(check.FinishedAt.Equal(newest.FinishedAt) && check.Status != CheckSuccess) {
				newest = check
			}
		}
		switch {
		case pending:
			refusals = append(refusals, MergeRefusal{Code: MergeRefusedCheckPending, Context: context,
				Detail: context + " has not finished on the head"})
		case newest == nil:
			refusals = append(refusals, MergeRefusal{Code: MergeRefusedCheckMissing, Context: context,
				Detail: context + " is required and did not run on the head"})
		case newest.Status != CheckSuccess:
			refusals = append(refusals, MergeRefusal{Code: MergeRefusedCheckFailed, Context: context,
				Detail: context + " finished " + newest.Status.String() + " on the head"})
		}
	}
	return refusals
}

// OrderForQueue returns the candidates in the order they enter the merge
// queue (SF-MR-04): critical-path rows first, by the descending rank of the
// pull request's row issue (QueueRank), then by ascending pull request
// number. It is pure: the input slice is not reordered, and the rank is
// computed only from the candidate's own RowIssue and Priority.
func OrderForQueue(candidates []MergeCandidate) []MergeCandidate {
	ordered := slices.Clone(candidates)
	slices.SortStableFunc(ordered, func(a, b MergeCandidate) int {
		return cmp.Or(
			cmp.Compare(b.QueueRank(), a.QueueRank()),
			cmp.Compare(a.PullRequest.Number, b.PullRequest.Number),
		)
	})
	return ordered
}

// QueueRank is the candidate's critical-path rank: its row issue's priority
// computed from its project's priority inputs (PriorityInputs.
// ComputedForIssue), so a release blocker or a priority:critical row ranks
// above an unlabelled one. A candidate with no row issue ranks at its
// project's computed priority.
func (c MergeCandidate) QueueRank() int {
	return c.Priority.ComputedForIssue(c.RowIssue)
}
