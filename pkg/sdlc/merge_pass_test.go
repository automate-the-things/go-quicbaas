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
	"reflect"
	"slices"
	"testing"
)

const (
	mergeGateHead    = "head-2"
	mergeGateOldHead = "head-1"
)

// greenMergeCandidate is an open, ready, mergeable pull request on main whose
// required "ci" check is green on its head and which carries one independent
// approval on that head: the one candidate the gate clears.
func greenMergeCandidate() MergeCandidate {
	return MergeCandidate{
		Repo:       RepoRef{Owner: "acme", Repo: "widgets"},
		MainBranch: "main",
		Pull: ForgePullRequest{
			Number:    7,
			State:     "open",
			HeadRef:   "feature",
			HeadSHA:   mergeGateHead,
			BaseRef:   "main",
			Author:    "worker-bot",
			Mergeable: true,
		},
		RequiredContexts: []string{"ci"},
		Checks: []CheckRecord{
			{Name: "ci", HeadSHA: mergeGateHead, Status: CheckSuccess},
		},
		CodeReview: true,
		Review: GateInput{
			Policy: ReviewPolicy{
				RequiredApprovals:          1,
				RequireIndependentReviewer: true,
				RequireGreenChecks:         true,
			},
			Reviews: []ReviewRecord{
				{Reviewer: "review-bot", ModelFamily: "gpt", Verdict: VerdictApprove, HeadSHA: mergeGateHead},
			},
			AuthorModelFamilies: []string{"claude"},
			AuthorLogin:         "worker-bot",
		},
	}
}

func TestSF_MR_01_MergeGate(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*MergeCandidate)
		want   []MergeGateReason
	}{
		{
			name:   "green",
			mutate: func(*MergeCandidate) {},
			want:   nil,
		},
		{
			name:   "closed",
			mutate: func(c *MergeCandidate) { c.Pull.State = "closed" },
			want:   []MergeGateReason{MergeBlockedNotOpen},
		},
		{
			name:   "state is matched case-insensitively",
			mutate: func(c *MergeCandidate) { c.Pull.State = "OPEN" },
			want:   nil,
		},
		{
			name:   "merged",
			mutate: func(c *MergeCandidate) { c.Pull.Merged = true },
			want:   []MergeGateReason{MergeBlockedNotOpen},
		},
		{
			name:   "draft",
			mutate: func(c *MergeCandidate) { c.Pull.Draft = true },
			want:   []MergeGateReason{MergeBlockedDraft},
		},
		{
			name:   "not mergeable",
			mutate: func(c *MergeCandidate) { c.Pull.Mergeable = false },
			want:   []MergeGateReason{MergeBlockedNotMergeable},
		},
		{
			name:   "base not main",
			mutate: func(c *MergeCandidate) { c.Pull.BaseRef = "release" },
			want:   []MergeGateReason{MergeBlockedBaseNotMain},
		},
		{
			name:   "empty main branch",
			mutate: func(c *MergeCandidate) { c.MainBranch = " " },
			want:   []MergeGateReason{MergeBlockedBaseNotMain},
		},
		{
			name: "head unknown",
			mutate: func(c *MergeCandidate) {
				c.Pull.HeadSHA = ""
			},
			want: []MergeGateReason{MergeBlockedHeadUnknown, MergeBlockedCheckMissing},
		},
		{
			name:   "no required checks",
			mutate: func(c *MergeCandidate) { c.RequiredContexts = []string{" ", ""} },
			want:   []MergeGateReason{MergeBlockedNoRequiredChecks},
		},
		{
			name:   "required check missing",
			mutate: func(c *MergeCandidate) { c.RequiredContexts = []string{"ci", "security"} },
			want:   []MergeGateReason{MergeBlockedCheckMissing},
		},
		{
			name: "required check green only on an older head",
			mutate: func(c *MergeCandidate) {
				c.Checks = []CheckRecord{{Name: "ci", HeadSHA: mergeGateOldHead, Status: CheckSuccess}}
			},
			want: []MergeGateReason{MergeBlockedCheckMissing},
		},
		{
			name: "required check only skipped",
			mutate: func(c *MergeCandidate) {
				c.Checks = []CheckRecord{{Name: "ci", HeadSHA: mergeGateHead, Status: CheckSkipped}}
			},
			want: []MergeGateReason{MergeBlockedCheckMissing},
		},
		{
			name: "required check pending",
			mutate: func(c *MergeCandidate) {
				c.Checks = []CheckRecord{{Name: "ci", HeadSHA: mergeGateHead, Status: CheckPending}}
			},
			want: []MergeGateReason{MergeBlockedCheckPending},
		},
		{
			name: "required check red",
			mutate: func(c *MergeCandidate) {
				c.Checks = []CheckRecord{{Name: "ci", HeadSHA: mergeGateHead, Status: CheckFailure}}
			},
			want: []MergeGateReason{MergeBlockedCheckRed},
		},
		{
			name: "required check cancelled is red",
			mutate: func(c *MergeCandidate) {
				c.Checks = []CheckRecord{{Name: "ci", HeadSHA: mergeGateHead, Status: CheckCancelled}}
			},
			want: []MergeGateReason{MergeBlockedCheckRed},
		},
		{
			name: "context names match case-insensitively",
			mutate: func(c *MergeCandidate) {
				c.RequiredContexts = []string{" CI "}
				c.Checks = []CheckRecord{{Name: "Ci", HeadSHA: mergeGateHead, Status: CheckSuccess}}
			},
			want: nil,
		},
		{
			name: "a duplicated context is judged once",
			mutate: func(c *MergeCandidate) {
				c.RequiredContexts = []string{"ci", "CI"}
				c.Checks = []CheckRecord{{Name: "ci", HeadSHA: mergeGateHead, Status: CheckFailure}}
			},
			want: []MergeGateReason{MergeBlockedCheckRed},
		},
		{
			name: "unrequired red check does not block",
			mutate: func(c *MergeCandidate) {
				c.Checks = append(c.Checks, CheckRecord{Name: "lint", HeadSHA: mergeGateHead, Status: CheckFailure})
			},
			want: nil,
		},
		{
			name: "approval on an older head",
			mutate: func(c *MergeCandidate) {
				c.Review.Reviews[0].HeadSHA = mergeGateOldHead
			},
			want: []MergeGateReason{MergeBlockedApprovalNotOnHead},
		},
		{
			name: "no approval",
			mutate: func(c *MergeCandidate) {
				c.Review.Reviews = nil
			},
			want: []MergeGateReason{MergeBlockedApprovalNotOnHead},
		},
		{
			name: "self approval",
			mutate: func(c *MergeCandidate) {
				c.Review.Reviews[0].Reviewer = "worker-bot"
			},
			want: []MergeGateReason{MergeBlockedApprovalNotOnHead},
		},
		{
			name: "request changes on the head",
			mutate: func(c *MergeCandidate) {
				c.Review.Reviews = append(c.Review.Reviews, ReviewRecord{
					Reviewer: "other-bot", ModelFamily: "gemini", Verdict: VerdictRequestChanges, HeadSHA: mergeGateHead,
				})
			},
			want: []MergeGateReason{MergeBlockedChangesRequested},
		},
		{
			name: "request changes on an older head no longer stands",
			mutate: func(c *MergeCandidate) {
				c.Review.Reviews = append(c.Review.Reviews, ReviewRecord{
					Reviewer: "other-bot", ModelFamily: "gemini", Verdict: VerdictRequestChanges, HeadSHA: mergeGateOldHead,
				})
			},
			want: nil,
		},
		{
			name: "an ordinary pull request off the code-review path needs no approval",
			mutate: func(c *MergeCandidate) {
				c.CodeReview = false
				c.Review.Reviews = nil
			},
			want: nil,
		},
		{
			name: "an ordinary pull request with a standing request for changes is held",
			mutate: func(c *MergeCandidate) {
				c.CodeReview = false
				c.Review.Reviews = []ReviewRecord{{
					Reviewer: "maintainer", Verdict: VerdictRequestChanges, HeadSHA: mergeGateHead,
				}}
			},
			want: []MergeGateReason{MergeBlockedChangesRequested},
		},
		{
			name: "a code-review pull request with no approval is held",
			mutate: func(c *MergeCandidate) {
				c.Review.Reviews = nil
			},
			want: []MergeGateReason{MergeBlockedApprovalNotOnHead},
		},
		{
			name: "draft plus a red check returns both in order",
			mutate: func(c *MergeCandidate) {
				c.Pull.Draft = true
				c.Checks = []CheckRecord{{Name: "ci", HeadSHA: mergeGateHead, Status: CheckFailure}}
			},
			want: []MergeGateReason{MergeBlockedDraft, MergeBlockedCheckRed},
		},
		{
			name: "every gate half reported together",
			mutate: func(c *MergeCandidate) {
				c.Pull.Mergeable = false
				c.Pull.BaseRef = "develop"
				c.RequiredContexts = []string{"ci", "security", "e2e"}
				c.Checks = []CheckRecord{
					{Name: "ci", HeadSHA: mergeGateHead, Status: CheckFailure},
					{Name: "e2e", HeadSHA: mergeGateHead, Status: CheckPending},
				}
				c.Review.Reviews = nil
			},
			want: []MergeGateReason{
				MergeBlockedNotMergeable,
				MergeBlockedBaseNotMain,
				MergeBlockedCheckMissing,
				MergeBlockedCheckPending,
				MergeBlockedCheckRed,
				MergeBlockedApprovalNotOnHead,
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := greenMergeCandidate()
			tc.mutate(&c)
			got := EvaluateMergeGate(c)
			if !slices.Equal(got.Reasons(), tc.want) {
				t.Fatalf("reasons = %v, want %v (refusals %+v)", got.Reasons(), tc.want, got.Refusals)
			}
			if got.Clear() != (len(tc.want) == 0) {
				t.Fatalf("Clear() = %v with reasons %v", got.Clear(), got.Reasons())
			}
			if got.HeadSHA != c.Pull.HeadSHA {
				t.Fatalf("HeadSHA = %q, want %q", got.HeadSHA, c.Pull.HeadSHA)
			}
			for _, r := range got.Refusals {
				if r.Detail == "" {
					t.Fatalf("refusal %q carries no detail", r.Reason)
				}
			}
		})
	}
}

func TestSF_MR_01_MergeGateDoesNotModifyInput(t *testing.T) {
	c := greenMergeCandidate()
	c.Pull.Draft = true
	c.RequiredContexts = []string{"ci", " CI", "security"}
	c.Checks = []CheckRecord{
		{Name: "ci", HeadSHA: mergeGateHead, Status: CheckFailure},
		{Name: "ci", HeadSHA: mergeGateOldHead, Status: CheckSuccess},
	}
	c.Review.Reviews = append(c.Review.Reviews, ReviewRecord{
		Reviewer: "other-bot", ModelFamily: "gemini", Verdict: VerdictRequestChanges, HeadSHA: mergeGateHead,
	})
	want := greenMergeCandidate()
	want.Pull.Draft = true
	want.RequiredContexts = []string{"ci", " CI", "security"}
	want.Checks = []CheckRecord{
		{Name: "ci", HeadSHA: mergeGateHead, Status: CheckFailure},
		{Name: "ci", HeadSHA: mergeGateOldHead, Status: CheckSuccess},
	}
	want.Review.Reviews = append(want.Review.Reviews, ReviewRecord{
		Reviewer: "other-bot", ModelFamily: "gemini", Verdict: VerdictRequestChanges, HeadSHA: mergeGateHead,
	})

	first := EvaluateMergeGate(c)
	if !reflect.DeepEqual(c, want) {
		t.Fatalf("EvaluateMergeGate modified its input:\n got %+v\nwant %+v", c, want)
	}
	second := EvaluateMergeGate(c)
	if !reflect.DeepEqual(first, second) {
		t.Fatalf("EvaluateMergeGate is not repeatable: %+v then %+v", first, second)
	}
	if !c.Review.Policy.RequireGreenChecks || c.Review.HeadSHA != "" || c.Review.Draft || c.Review.Checks != nil {
		t.Fatalf("the review half wrote through to the candidate: %+v", c.Review)
	}
}

// queueCandidate is a merge candidate told apart by its PR number and head.
// TestSF_MR_01_MergeGateReviewNotRequired: off the code-review path nobody
// requests a review (SF-RV-01), so a required review context that never ran on
// the head is named for the merge pass to publish instead of being missing.
// Any run of it on the head is judged like every other required check.
func TestSF_MR_01_MergeGateReviewNotRequired(t *testing.T) {
	review := func(name, head string, status CheckStatus) CheckRecord {
		return CheckRecord{Name: name, HeadSHA: head, Status: status}
	}
	cases := []struct {
		name    string
		mutate  func(*MergeCandidate)
		want    []MergeGateReason
		publish string
	}{
		{
			name:    "no run of the default review context",
			mutate:  func(*MergeCandidate) {},
			publish: DefaultReviewStatusContext,
		},
		{
			name: "a run on an older head is no run on this one",
			mutate: func(c *MergeCandidate) {
				c.Checks = append(c.Checks, review(DefaultReviewStatusContext, mergeGateOldHead, CheckFailure))
			},
			publish: DefaultReviewStatusContext,
		},
		{
			name: "the project's own context, matched without case and space",
			mutate: func(c *MergeCandidate) {
				c.ReviewContext = " Acme/Review "
				c.RequiredContexts = []string{"ci", "acme/review"}
			},
			publish: "acme/review",
		},
		{
			name: "the default context is an ordinary check when the project names another",
			mutate: func(c *MergeCandidate) {
				c.ReviewContext = "acme/review"
			},
			want: []MergeGateReason{MergeBlockedCheckMissing},
		},
		{
			name: "a green run needs no publishing",
			mutate: func(c *MergeCandidate) {
				c.Checks = append(c.Checks, review(DefaultReviewStatusContext, mergeGateHead, CheckSuccess))
			},
		},
		{
			name: "a pending run is waited for",
			mutate: func(c *MergeCandidate) {
				c.Checks = append(c.Checks, review(DefaultReviewStatusContext, mergeGateHead, CheckPending))
			},
			want: []MergeGateReason{MergeBlockedCheckPending},
		},
		{
			name: "a red run refuses",
			mutate: func(c *MergeCandidate) {
				c.Checks = append(c.Checks, review(DefaultReviewStatusContext, mergeGateHead, CheckFailure))
			},
			want: []MergeGateReason{MergeBlockedCheckRed},
		},
		{
			name: "a skipped run is missing",
			mutate: func(c *MergeCandidate) {
				c.Checks = append(c.Checks, review("QuicBaaS/Review ", mergeGateHead, CheckSkipped))
			},
			want: []MergeGateReason{MergeBlockedCheckMissing},
		},
		{
			name:   "a code-review pull request waits for its review",
			mutate: func(c *MergeCandidate) { c.CodeReview = true },
			want:   []MergeGateReason{MergeBlockedCheckMissing, MergeBlockedApprovalNotOnHead},
		},
		{
			name: "a context the protection does not require is not published",
			mutate: func(c *MergeCandidate) {
				c.RequiredContexts = []string{"ci"}
			},
		},
		{
			name:   "a refused pull request publishes nothing",
			mutate: func(c *MergeCandidate) { c.Pull.Draft = true },
			want:   []MergeGateReason{MergeBlockedDraft},
		},
		{
			name:   "an unknown head publishes nothing",
			mutate: func(c *MergeCandidate) { c.Pull.HeadSHA = "" },
			want:   []MergeGateReason{MergeBlockedHeadUnknown, MergeBlockedCheckMissing, MergeBlockedCheckMissing},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := greenMergeCandidate()
			c.CodeReview = false
			c.Review.Reviews = nil
			c.RequiredContexts = []string{"ci", DefaultReviewStatusContext}
			tc.mutate(&c)
			got := EvaluateMergeGate(c)
			if !slices.Equal(got.Reasons(), tc.want) {
				t.Fatalf("reasons = %v, want %v (refusals %+v)", got.Reasons(), tc.want, got.Refusals)
			}
			if got.PublishReviewNotRequired != tc.publish {
				t.Fatalf("PublishReviewNotRequired = %q, want %q", got.PublishReviewNotRequired, tc.publish)
			}
		})
	}
}

// TestSF_MR_01_MergeGateListsEveryVerdict: every
// standing request for changes and every errored review on the head is a
// refusal of its own, and on
// the code-review path the approvals are still judged beside them.
func TestSF_MR_01_MergeGateListsEveryVerdict(t *testing.T) {
	c := greenMergeCandidate()
	verdict := func(reviewer string, v ReviewVerdict, head string) ReviewRecord {
		return ReviewRecord{Reviewer: reviewer, ModelFamily: "gemini", Verdict: v, HeadSHA: head}
	}
	c.Review.Reviews = []ReviewRecord{
		verdict("err-a", VerdictError, mergeGateHead),
		verdict("req-a", VerdictRequestChanges, mergeGateHead),
		verdict("err-b", VerdictError, mergeGateHead),
		verdict("req-b", VerdictRequestChanges, mergeGateHead),
		verdict("old", VerdictRequestChanges, mergeGateOldHead),
	}
	noApproval := EvaluateMergeGate(c)
	want := []MergeGateRefusal{
		{MergeBlockedChangesRequested, "req-a requested changes"},
		{MergeBlockedChangesRequested, "req-b requested changes"},
		{MergeBlockedApprovalNotOnHead, string(GateBlockedReviewErrored) + ": review by err-a could not be produced for this head"},
		{MergeBlockedApprovalNotOnHead, string(GateBlockedReviewErrored) + ": review by err-b could not be produced for this head"},
		{MergeBlockedApprovalNotOnHead, string(GateBlockedInsufficientApprovals) + ": 0 of 1 required approvals"},
	}
	if !slices.Equal(noApproval.Refusals, want) {
		t.Fatalf("refusals = %+v\nwant %+v", noApproval.Refusals, want)
	}

	c.Review.Reviews = append(c.Review.Reviews, verdict("review-bot", VerdictApprove, mergeGateHead))
	if got := EvaluateMergeGate(c); !slices.Equal(got.Refusals, want[:4]) {
		t.Fatalf("beside an approval: refusals = %+v\nwant %+v", got.Refusals, want[:4])
	}

	// Off the code-review path no approval is asked for, and what stands on
	// the head still refuses.
	c.CodeReview = false
	if got := EvaluateMergeGate(c); !slices.Equal(got.Refusals, want[:4]) {
		t.Fatalf("off the code-review path: refusals = %+v\nwant %+v", got.Refusals, want[:4])
	}
}

// TestSF_MR_01_MergeGateReadsTheForgesPull: the head, the draft state and the
// author are the forge's, and a stale review input never clears a candidate.
func TestSF_MR_01_MergeGateReadsTheForgesPull(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*MergeCandidate)
		want   []MergeGateReason
	}{
		{
			name: "a stale head and draft in the review input are ignored",
			mutate: func(c *MergeCandidate) {
				c.Review.HeadSHA = mergeGateOldHead
				c.Review.Draft = true
			},
		},
		{
			name: "an approval by the forge's author is a self approval whatever is recorded",
			mutate: func(c *MergeCandidate) {
				c.Pull.Author = "Review-Bot"
				c.Review.AuthorLogin = "worker-bot"
			},
			want: []MergeGateReason{MergeBlockedApprovalNotOnHead},
		},
		{
			name: "an approval by the recorded author still does not count",
			mutate: func(c *MergeCandidate) {
				c.Review.AuthorLogin = "review-bot"
			},
			want: []MergeGateReason{MergeBlockedApprovalNotOnHead},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := greenMergeCandidate()
			tc.mutate(&c)
			if got := EvaluateMergeGate(c); !slices.Equal(got.Reasons(), tc.want) {
				t.Fatalf("reasons = %v, want %v (refusals %+v)", got.Reasons(), tc.want, got.Refusals)
			}
		})
	}
}

func queueCandidate(number int, head string) MergeCandidate {
	c := greenMergeCandidate()
	c.Pull.Number = number
	c.Pull.HeadSHA = head
	return c
}

// queueOrder is the PR number and head of each candidate, in order.
func queueOrder(cs []MergeCandidate) []string {
	if cs == nil {
		return nil
	}
	out := make([]string, 0, len(cs))
	for _, c := range cs {
		out = append(out, c.Pull.HeadSHA)
	}
	return out
}

// TestOrderForQueue covers SF-MR-04 (plan #2364 S2): the row issue's rank
// first, then ascending PR number, stable on equal numbers.
func TestOrderForQueue(t *testing.T) {
	inputs := PriorityInputs{BlastRadius: 2, ProjectDefault: 100}
	plain := &ForgeIssue{Number: 900, Title: "plain row"}
	cases := []struct {
		name       string
		candidates []MergeCandidate
		inputs     PriorityInputs
		rowIssues  map[int]*ForgeIssue
		want       []string
	}{
		{name: "nil input", candidates: nil, inputs: inputs, want: nil},
		{name: "empty non-nil input", candidates: []MergeCandidate{}, inputs: inputs, want: nil},
		{
			name:       "one candidate",
			candidates: []MergeCandidate{queueCandidate(5, "pr5")},
			inputs:     inputs,
			rowIssues:  map[int]*ForgeIssue{5: plain},
			want:       []string{"pr5"},
		},
		{
			name:       "release-blocker row before an unlabelled one with a lower PR number",
			candidates: []MergeCandidate{queueCandidate(3, "pr3"), queueCandidate(9, "pr9")},
			inputs:     inputs,
			rowIssues: map[int]*ForgeIssue{
				3: plain,
				9: {Number: 901, Labels: []string{"release-blocker"}},
			},
			want: []string{"pr9", "pr3"},
		},
		{
			name:       "priority:critical row before an unlabelled one",
			candidates: []MergeCandidate{queueCandidate(2, "pr2"), queueCandidate(8, "pr8")},
			inputs:     inputs,
			rowIssues: map[int]*ForgeIssue{
				2: plain,
				8: {Number: 902, Labels: []string{"priority:critical"}},
			},
			want: []string{"pr8", "pr2"},
		},
		{
			name:       "priority:low after unlabelled",
			candidates: []MergeCandidate{queueCandidate(1, "pr1"), queueCandidate(4, "pr4")},
			inputs:     inputs,
			rowIssues: map[int]*ForgeIssue{
				1: {Number: 903, Labels: []string{"priority:low"}},
				4: plain,
			},
			want: []string{"pr4", "pr1"},
		},
		{
			name:       "milestone row before an unlabelled one in the same tier",
			candidates: []MergeCandidate{queueCandidate(1, "pr1"), queueCandidate(6, "pr6")},
			inputs:     inputs,
			rowIssues: map[int]*ForgeIssue{
				1: plain,
				6: {Number: 904, Milestone: "v1.0"},
			},
			want: []string{"pr6", "pr1"},
		},
		{
			name: "equal ranks by ascending PR number",
			candidates: []MergeCandidate{
				queueCandidate(12, "pr12"), queueCandidate(3, "pr3"), queueCandidate(7, "pr7"),
			},
			inputs:    inputs,
			rowIssues: map[int]*ForgeIssue{12: plain, 3: plain, 7: plain},
			want:      []string{"pr3", "pr7", "pr12"},
		},
		{
			name: "a candidate with no row issue ranks as unlabelled",
			candidates: []MergeCandidate{
				queueCandidate(10, "pr10"), queueCandidate(4, "pr4"), queueCandidate(2, "pr2"), queueCandidate(1, "pr1"),
			},
			inputs: inputs,
			rowIssues: map[int]*ForgeIssue{
				10: {Number: 905, Labels: []string{"priority:critical"}},
				4:  plain,
				2:  nil,
				1:  {Number: 906, Labels: []string{"priority:low"}},
			},
			want: []string{"pr10", "pr2", "pr4", "pr1"},
		},
		{
			name: "a nil map orders by PR number",
			candidates: []MergeCandidate{
				queueCandidate(30, "pr30"), queueCandidate(10, "pr10"), queueCandidate(20, "pr20"),
			},
			inputs:    inputs,
			rowIssues: nil,
			want:      []string{"pr10", "pr20", "pr30"},
		},
		{
			name: "same number and rank keep input order",
			candidates: []MergeCandidate{
				queueCandidate(5, "second-head"), queueCandidate(5, "first-head"), queueCandidate(4, "pr4"),
			},
			inputs:    inputs,
			rowIssues: map[int]*ForgeIssue{5: plain, 4: plain},
			want:      []string{"pr4", "second-head", "first-head"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := queueOrder(OrderForQueue(tc.candidates, tc.inputs, tc.rowIssues))
			if !slices.Equal(got, tc.want) || (got == nil) != (tc.want == nil) {
				t.Fatalf("OrderForQueue order = %q, want %q", got, tc.want)
			}
			again := queueOrder(OrderForQueue(tc.candidates, tc.inputs, tc.rowIssues))
			if !slices.Equal(got, again) {
				t.Fatalf("OrderForQueue is not deterministic: %q then %q", got, again)
			}
		})
	}
}

// TestOrderForQueueDoesNotModifyInput: OrderForQueue is pure (SF-MR-04).
func TestOrderForQueueDoesNotModifyInput(t *testing.T) {
	build := func() ([]MergeCandidate, map[int]*ForgeIssue) {
		cs := []MergeCandidate{queueCandidate(9, "pr9"), queueCandidate(3, "pr3"), queueCandidate(5, "pr5")}
		issues := map[int]*ForgeIssue{
			9: {Number: 909, Labels: []string{"priority:low"}},
			3: {Number: 903, Labels: []string{"release-blocker", "priority:high"}, Milestone: "v2"},
			5: nil,
		}
		return cs, issues
	}
	cs, issues := build()
	wantCs, wantIssues := build()
	inputs := PriorityInputs{BlastRadius: 1, ProjectDefault: 50}

	got := OrderForQueue(cs, inputs, issues)
	if !reflect.DeepEqual(cs, wantCs) {
		t.Fatalf("OrderForQueue modified its candidates:\n got %+v\nwant %+v", cs, wantCs)
	}
	if !reflect.DeepEqual(issues, wantIssues) {
		t.Fatalf("OrderForQueue modified the row issues:\n got %+v\nwant %+v", issues, wantIssues)
	}
	if want := []string{"pr3", "pr5", "pr9"}; !slices.Equal(queueOrder(got), want) {
		t.Fatalf("OrderForQueue order = %q, want %q", queueOrder(got), want)
	}
	if len(got) == 0 || &got[0] == &cs[0] {
		t.Fatalf("OrderForQueue result aliases the input's backing array")
	}
	got[0].Pull.Number = 99
	if !reflect.DeepEqual(cs, wantCs) {
		t.Fatalf("a write to the result reached the input: %+v", cs)
	}
}
