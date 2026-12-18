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

	// TargetBranch is the protected branch the pull request must target:
	// the branch the caller read Protection for (the binding's protected
	// branch). It is carried apart from Protection.Branch, which is the
	// rule's name and may be a pattern ("release/*", "main*") rather than a
	// branch. Empty refuses the pull request: an unrecorded target verifies
	// nothing.
	TargetBranch string

	// Protection is the protected branch's rule; its RequiredContexts are
	// the checks that must be green on the head.
	Protection ForgeBranchProtection

	// ReviewContext is the project's required review status context
	// (ProjectBinding.RequiredReviewContext); empty takes
	// DefaultReviewStatusContext. On a pull request without the code-review
	// label no review is ever requested (SF-RV-01), so this context is not
	// waited for there: see MergeGateResult.PublishReviewNotRequired.
	ReviewContext string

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

	// PublishReviewNotRequired is the required review context the merge
	// pass must publish green on HeadSHA (ReviewNotRequiredStatus) before it
	// arms the pull request; empty when there is none to publish. It is set
	// only on a pull request without the code-review label whose head has
	// no run of the required review context: the branch protection keeps
	// requiring the context, and the factory satisfies it with a status
	// that says no review is required rather than with a review nobody
	// requested. A pending or red run of the context on the head is judged
	// like any other required check and is never overwritten.
	PublishReviewNotRequired string
}

// ReviewNotRequiredDescription is the description of the status the merge
// pass publishes under the required review context on the head of a pull
// request that needs no review.
const ReviewNotRequiredDescription = "no review required: the pull request does not carry the code-review label"

// ReviewNotRequiredStatus is the commit status the merge pass publishes on
// the gated head of a pull request that needs no review, when the gate
// names a context in PublishReviewNotRequired. It is empty otherwise.
func (r MergeGateResult) ReviewNotRequiredStatus() (CommitStatus, bool) {
	if r.PublishReviewNotRequired == "" || !r.Mergeable {
		return CommitStatus{}, false
	}
	return CommitStatus{Context: r.PublishReviewNotRequired, Status: CheckSuccess,
		Description: ReviewNotRequiredDescription}, true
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
	case c.TargetBranch == "":
		refuse(MergeRefusal{Code: MergeRefusedBaseNotMainTip,
			Detail: "the protected branch the pull request must target is not recorded"})
	case pr.BaseRef != c.TargetBranch:
		refuse(MergeRefusal{Code: MergeRefusedBaseNotMainTip,
			Detail: "the pull request targets " + pr.BaseRef + ", not the protected branch " + c.TargetBranch})
	case c.MainTipSHA == "" || c.BaseSHA == "":
		refuse(MergeRefusal{Code: MergeRefusedBaseNotMainTip,
			Detail: "the head's base or the main tip is not recorded"})
	case c.BaseSHA != c.MainTipSHA:
		refuse(MergeRefusal{Code: MergeRefusedBaseNotMainTip,
			Detail: "the head is built on " + c.BaseSHA + ", the main tip is " + c.MainTipSHA})
	}

	// A pull request without the code-review label waits for no review
	// (SF-RV-01), so a required review context with no run on its head is
	// not a missing check: the pass publishes it green instead.
	exempt := ""
	if !requiresApproval(pr.Labels) {
		exempt = cmp.Or(strings.TrimSpace(c.ReviewContext), DefaultReviewStatusContext)
	}
	checkRefusals, publish := requiredCheckRefusals(c.Protection, c.Review.Checks, pr.HeadSHA, exempt)
	for _, r := range checkRefusals {
		refuse(r)
	}
	if r, ok := greenChecksRefusal(c.Review, c.Protection, pr.HeadSHA); ok {
		refuse(r)
	}

	approvals, reviewRefusals := reviewRefusals(c.Review, pr)
	result.Approvals = approvals
	for _, r := range reviewRefusals {
		refuse(r)
	}

	result.Mergeable = len(result.Reasons) == 0
	if result.Mergeable {
		result.PublishReviewNotRequired = publish
	}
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

// requiredCheckRefusals judges each required context of the protection on
// the head: missing when no run of it covers the head (a skipped run
// verified nothing), pending when a run has not finished, failed when the
// newest finished run is not a success.
//
// The exempt context (the required review context of a pull request that
// needs no review; empty for none) is judged the same way except that no
// run of it at all is not a refusal: it is returned as the context to
// publish green. A skipped run is a run, so a context that only skipped on
// the head is missing, never published (SF-MR-01). Contexts compare case-insensitively after trimming, as the forge's
// do (ForgeBranchProtection.RequiresContext).
func requiredCheckRefusals(p ForgeBranchProtection, checks []CheckRecord, headSHA, exempt string) ([]MergeRefusal, string) {
	if !p.RequireStatusChecks || len(p.RequiredContexts) == 0 {
		return []MergeRefusal{{Code: MergeRefusedNoRequiredChecks,
			Detail: "the branch protection requires no status check, so nothing verifies the head"}}, ""
	}
	var refusals []MergeRefusal
	publish := ""
	for _, context := range p.RequiredContexts {
		var newest *CheckRecord
		pending := false
		// ran is any run of the context on the head, a skipped one
		// included: only a context that never ran may be published green
		// (SF-MR-01); a skipped run verified nothing and is missing.
		ran := false
		for i := range checks {
			check := &checks[i]
			if !sameContext(check.Name, context) || check.HeadSHA != headSHA || headSHA == "" {
				continue
			}
			ran = true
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
		case newest == nil && !ran && exempt != "" && sameContext(context, exempt):
			publish = context
		case newest == nil:
			refusals = append(refusals, MergeRefusal{Code: MergeRefusedCheckMissing, Context: context,
				Detail: context + " is required and did not run on the head"})
		case newest.Status != CheckSuccess:
			refusals = append(refusals, MergeRefusal{Code: MergeRefusedCheckFailed, Context: context,
				Detail: context + " finished " + newest.Status.String() + " on the head"})
		}
	}
	return refusals, publish
}

// sameContext compares two status contexts the way the forge does:
// case-insensitively after trimming.
// greenChecksRefusal keeps the binding's own verification requirement
// (ReviewPolicy.RequireGreenChecks: every check on the head finished and
// succeeded) in the merge gate, beside the branch protection's required
// contexts: a project that requires green CI through its binding is never
// mergeable on a red, unfinished or absent pipeline just because its
// branch protection names fewer contexts. It is judged by evaluateChecks,
// the one definition of green the review gate and the review dispatch use,
// on the binding checks (advisory reviewers' contexts set aside). It
// reports nothing when the policy does not require green checks or the
// head is unknown (refused on its own by the review part). The
// protection's required contexts are set aside, judged per context by
// requiredCheckRefusals; with none (itself a refusal), an absent pipeline
// is refused as missing.
func greenChecksRefusal(in GateInput, p ForgeBranchProtection, headSHA string) (MergeRefusal, bool) {
	if !in.Policy.RequireGreenChecks || headSHA == "" {
		return MergeRefusal{}, false
	}
	// The protection's required contexts are judged per context above
	// (requiredCheckRefusals); judging them again here would only repeat
	// their refusal, so only the other checks on the head are read.
	required := p.RequireStatusChecks && len(p.RequiredContexts) > 0
	others := slices.DeleteFunc(in.Advisory.BindingChecks(in.Checks), func(check CheckRecord) bool {
		return required && slices.ContainsFunc(p.RequiredContexts, func(context string) bool {
			return sameContext(check.Name, context)
		})
	})
	reason, detail := evaluateChecks(others, headSHA)
	code := MergeRefusedReview
	switch reason {
	case GateClear:
		return MergeRefusal{}, false
	case GateBlockedChecksIncomplete:
		code = MergeRefusedCheckPending
	case GateBlockedChecksFailed:
		code = MergeRefusedCheckFailed
	case GateBlockedNoChecks:
		// With required contexts, each is a check on the head that is
		// either green or refused on its own, so the pipeline is not
		// absent.
		if required {
			return MergeRefusal{}, false
		}
		code = MergeRefusedCheckMissing
	}
	return MergeRefusal{Code: code, Gate: reason, Detail: detail}, true
}

func sameContext(a, b string) bool {
	return strings.EqualFold(strings.TrimSpace(a), strings.TrimSpace(b))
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
