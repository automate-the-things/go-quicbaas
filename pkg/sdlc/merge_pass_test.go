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
