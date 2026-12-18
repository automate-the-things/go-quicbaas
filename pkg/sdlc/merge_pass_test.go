package sdlc

import (
	"slices"
	"testing"
	"time"
)

const (
	mergeTestHead = "head2222"
	mergeTestOld  = "head1111"
	mergeTestMain = "main3333"
)

// greenMergeCandidate is a pull request every merge gate rule passes.
func greenMergeCandidate() MergeCandidate {
	at := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	return MergeCandidate{
		PullRequest: ForgePullRequest{
			Number: 7, State: "open", HeadSHA: mergeTestHead, BaseRef: "main", Mergeable: true, Author: "dave",
			Labels: []string{EpicCodeReviewLabel},
		},
		BaseSHA:    mergeTestMain,
		MainTipSHA: mergeTestMain,
		Protection: ForgeBranchProtection{
			Branch: "main", RequireStatusChecks: true, RequiredContexts: []string{"build", "test"},
		},
		Review: GateInput{
			Policy: ReviewPolicy{RequiredApprovals: 1, RequireGreenChecks: true},
			Reviews: []ReviewRecord{
				{Reviewer: "alice", Verdict: VerdictApprove, HeadSHA: mergeTestHead, SubmittedAt: at},
			},
			Checks: []CheckRecord{
				{Name: "build", HeadSHA: mergeTestHead, Status: CheckSuccess, FinishedAt: at},
				{Name: "test", HeadSHA: mergeTestHead, Status: CheckSuccess, FinishedAt: at},
			},
		},
	}
}

func mergeCodes(r MergeGateResult) []MergeRefusalCode {
	codes := make([]MergeRefusalCode, 0, len(r.Reasons))
	for _, reason := range r.Reasons {
		codes = append(codes, reason.Code)
	}
	return codes
}

func TestSF_MR_01_EvaluateMergeGate(t *testing.T) {
	later := time.Date(2026, 12, 1, 11, 0, 0, 0, time.UTC)
	cases := []struct {
		name   string
		mutate func(c *MergeCandidate)
		want   []MergeRefusalCode
	}{
		{name: "green", mutate: func(*MergeCandidate) {}, want: nil},
		{name: "draft", mutate: func(c *MergeCandidate) { c.PullRequest.Draft = true },
			want: []MergeRefusalCode{MergeRefusedDraft}},
		{name: "conflict", mutate: func(c *MergeCandidate) { c.PullRequest.Mergeable = false },
			want: []MergeRefusalCode{MergeRefusedNotMergeable}},
		{name: "base behind main tip", mutate: func(c *MergeCandidate) { c.BaseSHA = "old0000" },
			want: []MergeRefusalCode{MergeRefusedBaseNotMainTip}},
		{name: "main tip unknown", mutate: func(c *MergeCandidate) { c.MainTipSHA = "" },
			want: []MergeRefusalCode{MergeRefusedBaseNotMainTip}},
		{name: "targets another branch", mutate: func(c *MergeCandidate) { c.PullRequest.BaseRef = "release" },
			want: []MergeRefusalCode{MergeRefusedBaseNotMainTip}},
		{name: "required check pending", mutate: func(c *MergeCandidate) {
			c.Review.Checks = append(c.Review.Checks, CheckRecord{Name: "test", HeadSHA: mergeTestHead, Status: CheckPending})
		}, want: []MergeRefusalCode{MergeRefusedCheckPending}},
		{name: "required check red", mutate: func(c *MergeCandidate) {
			c.Review.Checks[1].Status = CheckFailure
		}, want: []MergeRefusalCode{MergeRefusedCheckFailed}},
		{name: "required check red then green rerun", mutate: func(c *MergeCandidate) {
			c.Review.Checks[1].Status = CheckFailure
			c.Review.Checks = append(c.Review.Checks, CheckRecord{Name: "test", HeadSHA: mergeTestHead, Status: CheckSuccess, FinishedAt: later})
		}, want: nil},
		{name: "required check missing", mutate: func(c *MergeCandidate) {
			c.Review.Checks = c.Review.Checks[:1]
		}, want: []MergeRefusalCode{MergeRefusedCheckMissing}},
		{name: "required check only skipped", mutate: func(c *MergeCandidate) {
			c.Review.Checks[1].Status = CheckSkipped
		}, want: []MergeRefusalCode{MergeRefusedCheckMissing}},
		{name: "no required checks", mutate: func(c *MergeCandidate) { c.Protection.RequiredContexts = nil },
			want: []MergeRefusalCode{MergeRefusedNoRequiredChecks}},
		{name: "approval on an earlier head", mutate: func(c *MergeCandidate) {
			c.Review.Reviews[0].HeadSHA = mergeTestOld
		}, want: []MergeRefusalCode{MergeRefusedApprovalNotOnHead}},
		{name: "standing request for changes", mutate: func(c *MergeCandidate) {
			c.Review.Reviews = append(c.Review.Reviews, ReviewRecord{Reviewer: "bob", Verdict: VerdictRequestChanges,
				HeadSHA: mergeTestHead, SubmittedAt: later})
		}, want: []MergeRefusalCode{MergeRefusedChangesRequested}},
		{name: "two requests for changes and no approval", mutate: func(c *MergeCandidate) {
			c.Review.Reviews = []ReviewRecord{
				{Reviewer: "bob", Verdict: VerdictRequestChanges, HeadSHA: mergeTestHead, SubmittedAt: later},
				{Reviewer: "carol", Verdict: VerdictRequestChanges, HeadSHA: mergeTestHead, SubmittedAt: later},
			}
		}, want: []MergeRefusalCode{MergeRefusedChangesRequested, MergeRefusedChangesRequested, MergeRefusedApprovalNotOnHead}},
		{name: "errored review beside a request for changes", mutate: func(c *MergeCandidate) {
			c.Review.Reviews = append(c.Review.Reviews,
				ReviewRecord{Reviewer: "bob", Verdict: VerdictError, HeadSHA: mergeTestHead, SubmittedAt: later},
				ReviewRecord{Reviewer: "carol", Verdict: VerdictRequestChanges, HeadSHA: mergeTestHead, SubmittedAt: later})
		}, want: []MergeRefusalCode{MergeRefusedReview, MergeRefusedChangesRequested}},
		{name: "errored review, requests for changes and no approval", mutate: func(c *MergeCandidate) {
			c.Review.Reviews = []ReviewRecord{
				{Reviewer: "carol", Verdict: VerdictRequestChanges, HeadSHA: mergeTestHead, SubmittedAt: later},
				{Reviewer: "bob", Verdict: VerdictError, HeadSHA: mergeTestHead, SubmittedAt: later},
				{Reviewer: "erin", Verdict: VerdictRequestChanges, HeadSHA: mergeTestHead, SubmittedAt: later},
			}
		}, want: []MergeRefusalCode{MergeRefusedReview, MergeRefusedChangesRequested, MergeRefusedChangesRequested,
			MergeRefusedApprovalNotOnHead}},
		{name: "ordinary pull request needs no approval", mutate: func(c *MergeCandidate) {
			c.PullRequest.Labels = []string{"bug"}
			c.Review.Reviews = nil
		}, want: nil},
		{name: "ordinary pull request with an approval on an earlier head", mutate: func(c *MergeCandidate) {
			c.PullRequest.Labels = nil
			c.Review.Reviews[0].HeadSHA = mergeTestOld
		}, want: nil},
		{name: "code-review label matched case-insensitively", mutate: func(c *MergeCandidate) {
			c.PullRequest.Labels = []string{" Code-Review "}
			c.Review.Reviews = nil
		}, want: []MergeRefusalCode{MergeRefusedApprovalNotOnHead}},
		{name: "ordinary pull request keeps a standing request for changes and an errored review", mutate: func(c *MergeCandidate) {
			c.PullRequest.Labels = nil
			c.Review.Reviews = []ReviewRecord{
				{Reviewer: "bob", Verdict: VerdictError, HeadSHA: mergeTestHead, SubmittedAt: later},
				{Reviewer: "carol", Verdict: VerdictRequestChanges, HeadSHA: mergeTestHead, SubmittedAt: later},
			}
		}, want: []MergeRefusalCode{MergeRefusedReview, MergeRefusedChangesRequested}},
		{name: "ordinary pull request closed", mutate: func(c *MergeCandidate) {
			c.PullRequest.Labels = nil
			c.PullRequest.State = "closed"
		}, want: []MergeRefusalCode{MergeRefusedReview}},
		{name: "ordinary pull request with no head", mutate: func(c *MergeCandidate) {
			c.PullRequest.Labels = nil
			c.PullRequest.HeadSHA = ""
		}, want: []MergeRefusalCode{MergeRefusedCheckMissing, MergeRefusedCheckMissing, MergeRefusedReview}},
		{name: "opener unknown", mutate: func(c *MergeCandidate) { c.PullRequest.Author = "" },
			want: []MergeRefusalCode{MergeRefusedReview}},
		{name: "opener from the review input", mutate: func(c *MergeCandidate) {
			c.PullRequest.Author = ""
			c.Review.AuthorLogin = "dave"
		}, want: nil},
		{name: "approval by the opener", mutate: func(c *MergeCandidate) { c.PullRequest.Author = "alice" },
			want: []MergeRefusalCode{MergeRefusedApprovalNotOnHead}},
		{name: "closed pull request", mutate: func(c *MergeCandidate) { c.PullRequest.State = "closed" },
			want: []MergeRefusalCode{MergeRefusedReview}},
		{name: "head moved after approval and checks", mutate: func(c *MergeCandidate) {
			c.PullRequest.HeadSHA = "head9999"
		}, want: []MergeRefusalCode{MergeRefusedCheckMissing, MergeRefusedCheckMissing, MergeRefusedApprovalNotOnHead}},
		{name: "every reason at once", mutate: func(c *MergeCandidate) {
			c.PullRequest.Draft = true
			c.PullRequest.Mergeable = false
			c.BaseSHA = "old0000"
			c.Review.Checks = []CheckRecord{
				{Name: "build", HeadSHA: mergeTestHead, Status: CheckPending},
				{Name: "other", HeadSHA: mergeTestHead, Status: CheckSuccess, FinishedAt: later},
			}
			c.Review.Reviews = []ReviewRecord{
				{Reviewer: "alice", Verdict: VerdictApprove, HeadSHA: mergeTestOld, SubmittedAt: later},
				{Reviewer: "bob", Verdict: VerdictRequestChanges, HeadSHA: mergeTestHead, SubmittedAt: later},
			}
		}, want: []MergeRefusalCode{MergeRefusedDraft, MergeRefusedNotMergeable, MergeRefusedBaseNotMainTip,
			MergeRefusedCheckPending, MergeRefusedCheckMissing, MergeRefusedChangesRequested, MergeRefusedApprovalNotOnHead}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := greenMergeCandidate()
			tc.mutate(&c)
			got := EvaluateMergeGate(c)
			if codes := mergeCodes(got); !slices.Equal(codes, tc.want) {
				t.Fatalf("refusals = %v, want %v (%+v)", codes, tc.want, got.Reasons)
			}
			if got.Mergeable != (len(tc.want) == 0) {
				t.Fatalf("Mergeable = %v with refusals %v", got.Mergeable, tc.want)
			}
			if got.HeadSHA != c.PullRequest.HeadSHA {
				t.Fatalf("HeadSHA = %q, want %q", got.HeadSHA, c.PullRequest.HeadSHA)
			}
			for _, r := range got.Reasons {
				if r.Detail == "" {
					t.Fatalf("refusal %s has no detail", r.Code)
				}
			}
		})
	}
}

func TestSF_MR_01_EvaluateMergeGateDoesNotMutateReviews(t *testing.T) {
	c := greenMergeCandidate()
	c.Review.Reviews = append(c.Review.Reviews, ReviewRecord{Reviewer: "bob", Verdict: VerdictRequestChanges, HeadSHA: mergeTestHead})
	before := slices.Clone(c.Review.Reviews)
	EvaluateMergeGate(c)
	if !slices.EqualFunc(before, c.Review.Reviews, func(a, b ReviewRecord) bool {
		return a.Reviewer == b.Reviewer && a.Verdict == b.Verdict
	}) {
		t.Fatalf("reviews mutated: %+v", c.Review.Reviews)
	}
}

func TestSF_MR_04_OrderForQueue(t *testing.T) {
	candidate := func(number int, labels ...string) MergeCandidate {
		c := MergeCandidate{PullRequest: ForgePullRequest{Number: number}}
		if labels != nil {
			c.RowIssue = &ForgeIssue{Number: 1000 + number, Labels: labels}
		}
		return c
	}
	numbers := func(cs []MergeCandidate) []int {
		out := make([]int, 0, len(cs))
		for _, c := range cs {
			out = append(out, c.PullRequest.Number)
		}
		return out
	}
	milestoned := candidate(5, "bug")
	milestoned.RowIssue.Milestone = "v1.0"
	wideBlast := candidate(8, "bug")
	wideBlast.Priority = PriorityInputs{BlastRadius: 3}
	cases := []struct {
		name string
		in   []MergeCandidate
		want []int
	}{
		{name: "empty", in: nil, want: []int{}},
		{name: "equal ranks by pull request number",
			in:   []MergeCandidate{candidate(9, "bug"), candidate(4), candidate(6, "bug"), candidate(2)},
			want: []int{2, 4, 6, 9}},
		{name: "release blocker and critical before unlabelled",
			in: []MergeCandidate{candidate(1), candidate(2, "priority:low"), candidate(3, "priority:critical"),
				candidate(4, "release-blocker"), candidate(5, "priority:high")},
			want: []int{4, 3, 5, 1, 2}},
		{name: "release blocker outranks critical with a lower number",
			in:   []MergeCandidate{candidate(2, "priority:critical"), candidate(7, "release-blocker", "priority:low")},
			want: []int{7, 2}},
		{name: "milestone and blast radius lift a row",
			in:   []MergeCandidate{candidate(1, "bug"), wideBlast, milestoned},
			want: []int{5, 8, 1}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			before := numbers(tc.in)
			got := numbers(OrderForQueue(tc.in))
			if !slices.Equal(got, tc.want) {
				t.Fatalf("order = %v, want %v", got, tc.want)
			}
			if after := numbers(tc.in); !slices.Equal(before, after) {
				t.Fatalf("input reordered: %v, was %v", after, before)
			}
		})
	}
}
