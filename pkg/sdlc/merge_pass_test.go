package sdlc

import (
	"context"
	"errors"
	"fmt"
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

func TestSF_MR_04_OrderByReverifyCost(t *testing.T) {
	candidate := func(number, cost int) MergeCandidate {
		return MergeCandidate{PullRequest: ForgePullRequest{Number: number}, ReverifyCost: cost}
	}
	numbers := func(cs []MergeCandidate) []int {
		out := make([]int, 0, len(cs))
		for _, c := range cs {
			out = append(out, c.PullRequest.Number)
		}
		return out
	}
	cases := []struct {
		name string
		in   []MergeCandidate
		want []int
	}{
		{name: "empty", in: nil, want: []int{}},
		{name: "differing costs", in: []MergeCandidate{candidate(1, 30), candidate(2, 10), candidate(3, 20)},
			want: []int{2, 3, 1}},
		{name: "ties by pull request number", in: []MergeCandidate{candidate(9, 5), candidate(4, 5), candidate(6, 1), candidate(2, 5)},
			want: []int{6, 2, 4, 9}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			before := numbers(tc.in)
			got := numbers(OrderByReverifyCost(tc.in))
			if !slices.Equal(got, tc.want) {
				t.Fatalf("order = %v, want %v", got, tc.want)
			}
			if after := numbers(tc.in); !slices.Equal(before, after) {
				t.Fatalf("input reordered: %v, was %v", after, before)
			}
		})
	}
}

// recordingMergeStrategy composes a merge from the pull request it is given
// and records every call, so a test sees what the pass asked it.
type recordingMergeStrategy struct {
	calls []PullRequestRef
	err   error
}

func (s *recordingMergeStrategy) Name() string { return "recording" }

func (s *recordingMergeStrategy) PlanBranch(IssueRef) (BranchPlan, error) { return BranchPlan{}, nil }

func (s *recordingMergeStrategy) PlanMerge(pr PullRequestRef) (MergeSpec, error) {
	s.calls = append(s.calls, pr)
	if s.err != nil {
		return MergeSpec{}, s.err
	}
	return MergeSpec{Method: "squash", CommitTitle: fmt.Sprintf("%s (#%d)", pr.Title, pr.Number)}, nil
}

func (s *recordingMergeStrategy) PostMerge(MergedRef) ([]Step, error) { return nil, nil }

func planCandidate(number, cost int, head string, mergeable bool) MergeCandidate {
	c := greenMergeCandidate()
	c.PullRequest.Number = number
	c.PullRequest.Title = fmt.Sprintf("change %d", number)
	c.PullRequest.HeadRef = fmt.Sprintf("row/%d", number)
	c.PullRequest.Body = fmt.Sprintf("Closes #%d\n\nRefs #1", number+100)
	c.PullRequest.Mergeable = mergeable
	c.ReverifyCost = cost
	if head != mergeTestHead {
		c.PullRequest.HeadSHA = head
		for i := range c.Review.Reviews {
			c.Review.Reviews[i].HeadSHA = head
		}
		for i := range c.Review.Checks {
			c.Review.Checks[i].HeadSHA = head
		}
	}
	return c
}

func TestSF_MR_02_PlanMergePassSelectsCheapestMergeable(t *testing.T) {
	repo := RepoRef{Owner: "acme", Repo: "api"}
	candidates := []MergeCandidate{
		planCandidate(11, 30, "head0011", true),
		planCandidate(12, 5, "head0012", false),
		planCandidate(13, 10, "head0013", true),
		planCandidate(14, 20, "head0014", true),
	}
	strategy := &recordingMergeStrategy{}
	plan, err := PlanMergePass(repo, "", strategy, candidates)
	if err != nil {
		t.Fatalf("PlanMergePass: %v", err)
	}
	if !plan.Selected || plan.PullRequest != 13 {
		t.Fatalf("selected %v #%d, want #13", plan.Selected, plan.PullRequest)
	}
	if plan.ExpectedHead != "head0013" {
		t.Fatalf("ExpectedHead = %q, want the gated head head0013", plan.ExpectedHead)
	}
	if len(strategy.calls) != 1 {
		t.Fatalf("PlanMerge called %d times, want once: one merge per pass", len(strategy.calls))
	}
	want := PullRequestRef{Number: 13, Title: "change 13", IssueNumber: 113, SourceBranch: "row/13"}
	if strategy.calls[0] != want {
		t.Fatalf("PlanMerge got %+v, want %+v", strategy.calls[0], want)
	}
	if plan.Spec.CommitTitle != "change 13 (#13)" || plan.Spec.Method != "squash" {
		t.Fatalf("Spec = %+v, want the strategy's merge", plan.Spec)
	}
	if !slices.Equal(plan.Closes, []int{113}) {
		t.Fatalf("Closes = %v, want [113]", plan.Closes)
	}
	if len(plan.Refused) != 1 || plan.Refused[0].PullRequest != 12 ||
		!slices.Equal(mergeCodes(plan.Refused[0]), []MergeRefusalCode{MergeRefusedNotMergeable}) {
		t.Fatalf("Refused = %+v, want only #12 not mergeable", plan.Refused)
	}
}

func TestSF_MR_02_PlanMergePassAllRefusedSelectsNone(t *testing.T) {
	candidates := []MergeCandidate{
		planCandidate(21, 2, "head0021", false),
		planCandidate(22, 1, "head0022", false),
	}
	strategy := &recordingMergeStrategy{}
	plan, err := PlanMergePass(RepoRef{Owner: "acme", Repo: "api"}, "", strategy, candidates)
	if err != nil {
		t.Fatalf("PlanMergePass: %v", err)
	}
	if plan.Selected || plan.PullRequest != 0 || plan.ExpectedHead != "" || plan.Closes != nil {
		t.Fatalf("plan selected something: %+v", plan)
	}
	if len(strategy.calls) != 0 {
		t.Fatalf("PlanMerge called %d times with nothing mergeable", len(strategy.calls))
	}
	if len(plan.Refused) != 2 || plan.Refused[0].PullRequest != 22 || plan.Refused[1].PullRequest != 21 {
		t.Fatalf("Refused = %+v, want #22 then #21", plan.Refused)
	}
}

func TestSF_MR_02_PlanMergePassNoCandidates(t *testing.T) {
	plan, err := PlanMergePass(RepoRef{Owner: "acme", Repo: "api"}, "", &recordingMergeStrategy{}, nil)
	if err != nil || plan.Selected || len(plan.Refused) != 0 {
		t.Fatalf("plan = %+v, err = %v; want an empty plan", plan, err)
	}
}

func TestSF_MR_02_PlanMergePassClosesNoIssue(t *testing.T) {
	c := planCandidate(31, 1, "head0031", true)
	c.PullRequest.Body = "Refs #2"
	strategy := &recordingMergeStrategy{}
	plan, err := PlanMergePass(RepoRef{Owner: "acme", Repo: "api"}, "", strategy, []MergeCandidate{c})
	if err != nil {
		t.Fatalf("PlanMergePass: %v", err)
	}
	if !plan.Selected || len(plan.Closes) != 0 || strategy.calls[0].IssueNumber != 0 {
		t.Fatalf("plan = %+v, calls = %+v; want selected, closing no issue", plan, strategy.calls)
	}
}

func TestSF_MR_02_PlanMergePassNilStrategy(t *testing.T) {
	plan, err := PlanMergePass(RepoRef{Owner: "acme", Repo: "api"}, "", nil,
		[]MergeCandidate{planCandidate(41, 1, "head0041", true)})
	if err == nil {
		t.Fatal("PlanMergePass with no strategy: want an error")
	}
	if plan.Selected {
		t.Fatalf("plan selected #%d with no strategy", plan.PullRequest)
	}
}

func TestSF_MR_02_PlanMergePassStrategyError(t *testing.T) {
	boom := errors.New("strategy refuses")
	candidates := []MergeCandidate{
		planCandidate(51, 1, "head0051", true),
		planCandidate(52, 2, "head0052", false),
	}
	plan, err := PlanMergePass(RepoRef{Owner: "acme", Repo: "api"}, "", &recordingMergeStrategy{err: boom}, candidates)
	if !errors.Is(err, boom) {
		t.Fatalf("err = %v, want the strategy's error", err)
	}
	if plan.Selected || plan.ExpectedHead != "" {
		t.Fatalf("plan = %+v; want nothing selected when the merge cannot be composed", plan)
	}
	if len(plan.Refused) != 1 || plan.Refused[0].PullRequest != 52 {
		t.Fatalf("Refused = %+v, want #52", plan.Refused)
	}
}

func TestSF_MR_02_PlanMergePassLeavesInputUnchanged(t *testing.T) {
	candidates := []MergeCandidate{
		planCandidate(61, 9, "head0061", true),
		planCandidate(62, 1, "head0062", true),
	}
	candidates[0].Review.Reviews = append(candidates[0].Review.Reviews,
		ReviewRecord{Reviewer: "bob", Verdict: VerdictRequestChanges, HeadSHA: "head0061"})
	reviews := slices.Clone(candidates[0].Review.Reviews)
	if _, err := PlanMergePass(RepoRef{Owner: "acme", Repo: "api"}, "", &recordingMergeStrategy{}, candidates); err != nil {
		t.Fatalf("PlanMergePass: %v", err)
	}
	if candidates[0].PullRequest.Number != 61 || candidates[1].PullRequest.Number != 62 {
		t.Fatalf("candidates reordered: #%d, #%d", candidates[0].PullRequest.Number, candidates[1].PullRequest.Number)
	}
	if len(candidates[0].Review.Reviews) != len(reviews) || candidates[0].Review.Reviews[1].Reviewer != "bob" {
		t.Fatalf("reviews changed: %+v", candidates[0].Review.Reviews)
	}
}

// Every forge backend is a merger: the pass needs nothing else.
var _ PullRequestMerger = ForgeBackend(nil)

type recordedMerge struct {
	repo   RepoRef
	number int
	spec   MergeSpec
	head   string
}

// recordingMerger records each MergePullRequest call and answers err.
type recordingMerger struct {
	calls []recordedMerge
	err   error
}

func (m *recordingMerger) MergePullRequest(_ context.Context, repo RepoRef, number int, spec MergeSpec, expectedHead string) error {
	m.calls = append(m.calls, recordedMerge{repo: repo, number: number, spec: spec, head: expectedHead})
	return m.err
}

func TestSF_MR_02_RunMergePassOneSquashPinnedToGatedHead(t *testing.T) {
	repo := RepoRef{Owner: "acme", Repo: "api"}
	candidates := []MergeCandidate{
		planCandidate(11, 30, "head0011", true),
		planCandidate(12, 5, "head0012", false),
		planCandidate(13, 10, "head0013", true),
	}
	merger := &recordingMerger{}
	result, err := RunMergePass(context.Background(), merger, repo, "", &recordingMergeStrategy{}, candidates)
	if err != nil {
		t.Fatalf("RunMergePass: %v", err)
	}
	if len(merger.calls) != 1 {
		t.Fatalf("MergePullRequest called %d times, want once per pass", len(merger.calls))
	}
	call := merger.calls[0]
	if call.repo != repo || call.number != 13 {
		t.Fatalf("merged %+v #%d, want acme/api #13, the cheaper mergeable", call.repo, call.number)
	}
	if call.head != "head0013" {
		t.Fatalf("expectedHead = %q, want the gated head head0013", call.head)
	}
	if call.spec != result.Plan.Spec || call.spec.Method != "squash" || call.spec.CommitTitle != "change 13 (#13)" {
		t.Fatalf("spec = %+v, want the strategy's squash %+v unchanged", call.spec, result.Plan.Spec)
	}
	if !result.Merged || result.PullRequest != 13 || result.Head != "head0013" {
		t.Fatalf("result = %+v, want merged #13 at head0013", result)
	}
}

func TestSF_MR_02_RunMergePassRedOrPendingGateNoMerge(t *testing.T) {
	red := greenMergeCandidate()
	red.Review.Checks[1].Status = CheckFailure
	pending := greenMergeCandidate()
	pending.Review.Checks[1].Status = CheckPending
	cases := []struct {
		name       string
		candidates []MergeCandidate
	}{
		{"all refused", []MergeCandidate{planCandidate(11, 1, "head0011", false), planCandidate(12, 2, "head0012", false)}},
		{"red required check", []MergeCandidate{red}},
		{"pending required check", []MergeCandidate{pending}},
		{"no candidates", nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			merger := &recordingMerger{}
			result, err := RunMergePass(context.Background(), merger, RepoRef{Owner: "acme", Repo: "api"}, "", &recordingMergeStrategy{}, tc.candidates)
			if err != nil {
				t.Fatalf("RunMergePass: %v", err)
			}
			if len(merger.calls) != 0 {
				t.Fatalf("MergePullRequest called %d times, want none", len(merger.calls))
			}
			if result.Merged || result.Plan.Selected || result.PullRequest != 0 || result.Head != "" {
				t.Fatalf("result = %+v, want nothing selected or merged", result)
			}
			if len(result.Plan.Refused) != len(tc.candidates) {
				t.Fatalf("Refused = %d, want every candidate (%d)", len(result.Plan.Refused), len(tc.candidates))
			}
		})
	}
}

func TestSF_MR_02_RunMergePassHeadMovedStopsThePass(t *testing.T) {
	candidates := []MergeCandidate{
		planCandidate(11, 30, "head0011", true),
		planCandidate(13, 10, "head0013", true),
	}
	merger := &recordingMerger{err: &HeadMovedError{Subject: "pull request #13", Reviewed: "head0013", Current: "pushed"}}
	result, err := RunMergePass(context.Background(), merger, RepoRef{Owner: "acme", Repo: "api"}, "", &recordingMergeStrategy{}, candidates)
	if !errors.Is(err, ErrHeadMoved) {
		t.Fatalf("err = %v, want ErrHeadMoved", err)
	}
	var moved *HeadMovedError
	if !errors.As(err, &moved) || moved.Current != "pushed" {
		t.Fatalf("err = %v, want the forge's *HeadMovedError", err)
	}
	if result.Merged {
		t.Fatal("Merged = true after the forge refused a moved head")
	}
	if len(merger.calls) != 1 || merger.calls[0].number != 13 {
		t.Fatalf("calls = %+v, want one call for #13 and no try of #11", merger.calls)
	}
	if result.PullRequest != 13 || result.Head != "head0013" {
		t.Fatalf("result = %+v, want the tried #13 at head0013", result)
	}
}

func TestSF_MR_02_RunMergePassNoMergerOrStrategyNoCall(t *testing.T) {
	candidates := []MergeCandidate{planCandidate(13, 10, "head0013", true)}
	repo := RepoRef{Owner: "acme", Repo: "api"}

	if _, err := RunMergePass(context.Background(), nil, repo, "", &recordingMergeStrategy{}, candidates); err == nil {
		t.Fatal("nil merger: want an error")
	}

	merger := &recordingMerger{}
	if _, err := RunMergePass(context.Background(), merger, repo, "", nil, candidates); err == nil {
		t.Fatal("nil strategy: want an error")
	}
	planErr := errors.New("no title")
	result, err := RunMergePass(context.Background(), merger, repo, "", &recordingMergeStrategy{err: planErr}, candidates)
	if !errors.Is(err, planErr) {
		t.Fatalf("strategy error: err = %v, want it wrapped", err)
	}
	if result.Merged || result.PullRequest != 0 {
		t.Fatalf("strategy error: result = %+v, want nothing tried", result)
	}
	if len(merger.calls) != 0 {
		t.Fatalf("MergePullRequest called %d times, want none", len(merger.calls))
	}
}
