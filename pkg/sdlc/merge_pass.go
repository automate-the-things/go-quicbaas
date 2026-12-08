package sdlc

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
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

	// MergeRefusedApprovalNotOnHead is a head without the approvals the
	// review policy needs: none given, given to an earlier head, or given
	// by a reviewer who is not independent of the author.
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

	// ReverifyCost is what re-verifying this pull request would cost if an
	// earlier merge moved the main tip under it. The caller supplies it;
	// the gate and the order never compute it.
	ReverifyCost int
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
// The review part is the review gate's (EvaluateReviewGate) on the forge's
// current head; the check part is judged per required context of the branch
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

// reviewRefusals runs the review gate on the forge's current head and turns
// its answer into merge refusals. The review gate stops at the first
// request for changes, so each requesting reviewer is set aside and the gate
// asked again, until it answers with something else: every standing
// request is listed, and so is the approval count behind them.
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

	var refusals []MergeRefusal
	reviews := in.Reviews
	for range len(in.Reviews) + 1 {
		in.Reviews = reviews
		decision := EvaluateReviewGate(in)
		switch decision.Reason {
		case GateClear:
			return decision.Approvals, refusals
		case GateBlockedChangesRequested:
			reviewer := changesRequestedBy(in)
			refusals = append(refusals, MergeRefusal{Code: MergeRefusedChangesRequested,
				Gate: decision.Reason, Detail: decision.Detail})
			reviews = slices.DeleteFunc(slices.Clone(reviews), func(r ReviewRecord) bool {
				return r.Reviewer == reviewer
			})
		case GateBlockedInsufficientApprovals, GateBlockedReviewerNotIndependent, GateBlockedSelfApproval:
			return decision.Approvals, append(refusals, MergeRefusal{Code: MergeRefusedApprovalNotOnHead,
				Gate: decision.Reason, Detail: decision.Detail})
		default:
			return decision.Approvals, append(refusals, MergeRefusal{Code: MergeRefusedReview,
				Gate: decision.Reason, Detail: decision.Detail})
		}
	}
	// Unreachable: each round removes one reviewer. Fail closed regardless.
	return 0, append(refusals, MergeRefusal{Code: MergeRefusedReview,
		Gate: GateBlockedChangesRequested, Detail: "requests for changes could not be resolved"})
}

// changesRequestedBy names the reviewer whose request for changes the
// review gate reported: the first, in the gate's own order, of the binding
// verdicts on the head.
func changesRequestedBy(in GateInput) string {
	for _, review := range latestVerdictsForHead(in.Advisory.Binding(in.Reviews), in.HeadSHA) {
		if review.Verdict == VerdictRequestChanges {
			return review.Reviewer
		}
	}
	return ""
}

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

// OrderByReverifyCost returns the candidates in merge order: the cheapest to
// re-verify first, so a merge that moves the main tip invalidates the
// least verification behind it. Equal costs keep pull request number order.
// It is pure: the input slice is not reordered, and the cost is the caller's
// ReverifyCost, never computed here.
func OrderByReverifyCost(candidates []MergeCandidate) []MergeCandidate {
	ordered := slices.Clone(candidates)
	slices.SortStableFunc(ordered, func(a, b MergeCandidate) int {
		return cmp.Or(
			cmp.Compare(a.ReverifyCost, b.ReverifyCost),
			cmp.Compare(a.PullRequest.Number, b.PullRequest.Number),
		)
	})
	return ordered
}

// MergePassPlan is the dry run of one merge pass: which pull request would
// merge, against which head, how, and why every other one would not. It is
// a plan only; nothing has been merged.
type MergePassPlan struct {
	// Selected is true when a pull request passed the gate and its merge
	// was composed. At most one is selected per pass.
	Selected bool

	// PullRequest is the selected pull request's number, zero when none.
	PullRequest int

	// ExpectedHead is the head the gate passed. A merge made from this plan
	// must pin it, so a head pushed after the gate cannot land unverified.
	ExpectedHead string

	// Spec is the strategy's merge for the selected pull request.
	Spec MergeSpec

	// Closes are the issues the selected pull request's body closes, in
	// ascending order.
	Closes []int

	// Refused is the gate's answer for every candidate it refused, in merge
	// order. A mergeable candidate after the selected one is not refused;
	// it waits for a later pass, judged again against the new main tip.
	Refused []MergeGateResult
}

// PlanMergePass is the dry run of a merge pass. It orders the candidates by
// re-verification cost, gates each, selects the first mergeable one and has
// the strategy compose its merge. It is pure: it reads only its arguments,
// calls no forge and does not change the candidates.
func PlanMergePass(repo RepoRef, repoURL string, strategy Strategy, candidates []MergeCandidate) (MergePassPlan, error) {
	if strategy == nil {
		return MergePassPlan{}, errors.New("plan merge pass: no strategy")
	}
	var plan MergePassPlan
	var selected *ForgePullRequest
	for _, c := range OrderByReverifyCost(candidates) {
		result := EvaluateMergeGate(c)
		switch {
		case !result.Mergeable:
			plan.Refused = append(plan.Refused, result)
		case selected == nil:
			pr := c.PullRequest
			selected = &pr
			plan.ExpectedHead = result.HeadSHA
		}
	}
	if selected == nil {
		return plan, nil
	}

	closes := ClosingIssueNumbers(repo, repoURL, selected.Body)
	ref := PullRequestRef{Number: selected.Number, Title: selected.Title, SourceBranch: selected.HeadRef}
	if len(closes) > 0 {
		ref.IssueNumber = closes[0]
	}
	spec, err := strategy.PlanMerge(ref)
	if err != nil {
		return MergePassPlan{Refused: plan.Refused},
			fmt.Errorf("plan merge pass: compose the merge of pull request #%d: %w", selected.Number, err)
	}
	plan.Selected = true
	plan.PullRequest = selected.Number
	plan.Spec = spec
	plan.Closes = closes
	return plan, nil
}

// PullRequestMerger is the one forge call a merge pass makes. ForgeBackend
// satisfies it; the pass needs nothing else from the forge.
type PullRequestMerger interface {
	MergePullRequest(ctx context.Context, repo RepoRef, number int, spec MergeSpec, expectedHead string) error
}

// MergePassResult is what one merge pass did.
type MergePassResult struct {
	// Plan is the dry run the pass acted on.
	Plan MergePassPlan

	// Merged is true only when the forge accepted the merge.
	Merged bool

	// PullRequest is the pull request the pass tried to merge, zero when the
	// plan selected none.
	PullRequest int

	// Head is the head the merge was pinned to, empty when none was tried.
	Head string
}

// RunMergePass makes at most one merge: it runs the dry run (gate, order,
// PlanMergePass) and, when a pull request was selected, asks the forge to
// squash it exactly once, pinned to the head the gate passed. A red or
// pending gate selects nothing and makes no forge call. When the forge
// refuses (the head moved after the gate, or any other error) the pass
// reports Merged false with the error wrapped, so errors.Is(err,
// ErrHeadMoved) holds, and does not try the next candidate: that one is
// judged again in a later pass against the new main tip. The factory merges
// itself; this never arms forge auto-merge.
func RunMergePass(ctx context.Context, merger PullRequestMerger, repo RepoRef, repoURL string, strategy Strategy, candidates []MergeCandidate) (MergePassResult, error) {
	if merger == nil {
		return MergePassResult{}, errors.New("run merge pass: no merger")
	}
	plan, err := PlanMergePass(repo, repoURL, strategy, candidates)
	result := MergePassResult{Plan: plan}
	if err != nil {
		return result, fmt.Errorf("run merge pass: %w", err)
	}
	if !plan.Selected {
		return result, nil
	}
	if plan.ExpectedHead == "" {
		return result, fmt.Errorf("run merge pass: pull request #%d has no gated head to pin the merge to", plan.PullRequest)
	}
	result.PullRequest = plan.PullRequest
	result.Head = plan.ExpectedHead
	if err := merger.MergePullRequest(ctx, repo, plan.PullRequest, plan.Spec, plan.ExpectedHead); err != nil {
		return result, fmt.Errorf("run merge pass: merge pull request #%d at %s: %w", plan.PullRequest, plan.ExpectedHead, err)
	}
	result.Merged = true
	return result, nil
}
