package sdlc

import (
	"reflect"
	"testing"
	"time"
)

func TestEvaluateResponseDeadlines(t *testing.T) {
	const (
		head   = "head-new"
		older  = "head-old"
		window = 10 * time.Minute
	)
	reviewerContexts := []string{DefaultReviewStatusContext, "advisory-review"}
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	ago := func(d time.Duration) time.Time { return now.Add(-d) }
	check := func(name, sha string, status CheckStatus, finished time.Duration) CheckRecord {
		record := CheckRecord{Name: name, HeadSHA: sha, Status: status}
		if status != CheckPending {
			record.FinishedAt = ago(finished)
		}
		return record
	}
	review := func(reviewer, sha string, verdict ReviewVerdict, round int, submitted time.Duration) ReviewRecord {
		return ReviewRecord{Reviewer: reviewer, HeadSHA: sha, Verdict: verdict, Round: round, SubmittedAt: ago(submitted)}
	}

	cases := []struct {
		name    string
		headSHA string
		checks  []CheckRecord
		reviews []ReviewRecord
		want    []ResponseDue
	}{
		{
			name:    "empty head",
			headSHA: "",
			checks:  []CheckRecord{check("unit", "", CheckFailure, 3*time.Hour)},
			reviews: []ReviewRecord{review("alice", "", VerdictRequestChanges, 1, 3*time.Hour)},
		},
		{
			name:    "no records",
			headSHA: head,
		},
		{
			name:    "red within settle window",
			headSHA: head,
			checks: []CheckRecord{
				check("lint", head, CheckSuccess, 30*time.Minute),
				check("unit", head, CheckFailure, 5*time.Minute),
			},
		},
		{
			name:    "red with a pending check on the head",
			headSHA: head,
			checks: []CheckRecord{
				check("unit", head, CheckFailure, 3*time.Hour),
				check("integration", head, CheckPending, 0),
			},
		},
		{
			name:    "settled red at 59m",
			headSHA: head,
			checks: []CheckRecord{
				check("lint", head, CheckSuccess, 70*time.Minute),
				check("unit", head, CheckFailure, 59*time.Minute),
			},
			want: []ResponseDue{{Kind: responseRed, HeadSHA: head, Since: ago(59 * time.Minute)}},
		},
		{
			name:    "settled red at 61m",
			headSHA: head,
			checks: []CheckRecord{
				check("unit", head, CheckFailure, 61*time.Minute),
				check("lint", head, CheckSuccess, 70*time.Minute),
			},
			want: []ResponseDue{{Kind: responseRed, HeadSHA: head, Since: ago(61 * time.Minute), Overdue: true}},
		},
		{
			name:    "cancelled-only red is void",
			headSHA: head,
			checks: []CheckRecord{
				check("unit", head, CheckCancelled, 3*time.Hour),
				check("lint", head, CheckSuccess, 3*time.Hour),
			},
		},
		{
			name:    "red on another head",
			headSHA: head,
			checks: []CheckRecord{
				check("unit", older, CheckFailure, 3*time.Hour),
				check("unit", head, CheckSuccess, 2*time.Hour),
			},
		},
		{
			name:    "request for changes at 1h59m",
			headSHA: head,
			reviews: []ReviewRecord{review("alice", head, VerdictRequestChanges, 1, 119*time.Minute)},
			want:    []ResponseDue{{Kind: responseChanges, HeadSHA: head, Since: ago(119 * time.Minute)}},
		},
		{
			name:    "request for changes at 2h01m",
			headSHA: head,
			reviews: []ReviewRecord{review("alice", head, VerdictRequestChanges, 1, 121*time.Minute)},
			want:    []ResponseDue{{Kind: responseChanges, HeadSHA: head, Since: ago(121 * time.Minute), Overdue: true}},
		},
		{
			name:    "request for changes at 24h01m is a defect",
			headSHA: head,
			reviews: []ReviewRecord{review("alice", head, VerdictRequestChanges, 1, 24*time.Hour+time.Minute)},
			want: []ResponseDue{{
				Kind: responseChanges, HeadSHA: head, Since: ago(24*time.Hour + time.Minute), Overdue: true, Defect: true,
			}},
		},
		{
			name:    "a newer request does not move the clock off an older one",
			headSHA: head,
			reviews: []ReviewRecord{
				review("bob", head, VerdictRequestChanges, 1, 10*time.Minute),
				review("alice", head, VerdictRequestChanges, 1, 3*time.Hour),
				review("alice", head, VerdictRequestChanges, 2, 20*time.Minute),
			},
			want: []ResponseDue{{Kind: responseChanges, HeadSHA: head, Since: ago(3 * time.Hour), Overdue: true}},
		},
		{
			name:    "a later approval on the head clears that reviewer's request",
			headSHA: head,
			reviews: []ReviewRecord{
				review("alice", head, VerdictRequestChanges, 1, 5*time.Hour),
				review("alice", head, VerdictApprove, 2, time.Hour),
				review("bob", head, VerdictRequestChanges, 1, 30*time.Minute),
			},
			want: []ResponseDue{{Kind: responseChanges, HeadSHA: head, Since: ago(30 * time.Minute)}},
		},
		{
			name:    "request on an older head",
			headSHA: head,
			reviews: []ReviewRecord{review("alice", older, VerdictRequestChanges, 1, 30*time.Hour)},
		},
		{
			name:    "a reviewer's failed status is not a red",
			headSHA: head,
			checks: []CheckRecord{
				check("unit", head, CheckSuccess, 2*time.Hour),
				check(DefaultReviewStatusContext, head, CheckFailure, 90*time.Minute),
				check(" Advisory-Review ", head, CheckFailure, 90*time.Minute),
			},
			reviews: []ReviewRecord{review("alice", head, VerdictRequestChanges, 1, 90*time.Minute)},
			want:    []ResponseDue{{Kind: responseChanges, HeadSHA: head, Since: ago(90 * time.Minute)}},
		},
		{
			name:    "settled red at exactly 1h is overdue",
			headSHA: head,
			checks:  []CheckRecord{check("unit", head, CheckFailure, time.Hour)},
			want:    []ResponseDue{{Kind: responseRed, HeadSHA: head, Since: ago(time.Hour), Overdue: true}},
		},
		{
			name:    "request for changes at exactly 2h is overdue",
			headSHA: head,
			reviews: []ReviewRecord{review("alice", head, VerdictRequestChanges, 1, 2*time.Hour)},
			want:    []ResponseDue{{Kind: responseChanges, HeadSHA: head, Since: ago(2 * time.Hour), Overdue: true}},
		},
		{
			name:    "request for changes at exactly 24h is a defect",
			headSHA: head,
			reviews: []ReviewRecord{review("alice", head, VerdictRequestChanges, 1, 24*time.Hour)},
			want: []ResponseDue{{
				Kind: responseChanges, HeadSHA: head, Since: ago(24 * time.Hour), Overdue: true, Defect: true,
			}},
		},
		{
			name:    "an undated request does not erase a dated overdue one",
			headSHA: head,
			reviews: []ReviewRecord{
				review("alice", head, VerdictRequestChanges, 1, 25*time.Hour),
				{Reviewer: "bob", HeadSHA: head, Verdict: VerdictRequestChanges, Round: 1},
			},
			want: []ResponseDue{{
				Kind: responseChanges, HeadSHA: head, Since: ago(25 * time.Hour), Overdue: true, Defect: true,
			}},
		},
		{
			name:    "an undated request alone is owed and overdue",
			headSHA: head,
			reviews: []ReviewRecord{{Reviewer: "bob", HeadSHA: head, Verdict: VerdictRequestChanges, Round: 1}},
			want:    []ResponseDue{{Kind: responseChanges, HeadSHA: head, Overdue: true}},
		},
		{
			name:    "a tied approval does not reset a standing request",
			headSHA: head,
			reviews: []ReviewRecord{
				review("alice", head, VerdictRequestChanges, 1, 5*time.Hour),
				review("alice", head, VerdictRequestChanges, 2, 30*time.Minute),
				review("alice", head, VerdictApprove, 2, 30*time.Minute),
			},
			want: []ResponseDue{{Kind: responseChanges, HeadSHA: head, Since: ago(5 * time.Hour), Overdue: true}},
		},
		{
			name:    "red and changes both owed, red first",
			headSHA: head,
			checks:  []CheckRecord{check("unit", head, CheckFailure, 90*time.Minute)},
			reviews: []ReviewRecord{review("alice", head, VerdictRequestChanges, 1, 3*time.Hour)},
			want: []ResponseDue{
				{Kind: responseRed, HeadSHA: head, Since: ago(90 * time.Minute), Overdue: true},
				{Kind: responseChanges, HeadSHA: head, Since: ago(3 * time.Hour), Overdue: true},
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := EvaluateResponseDeadlines(tc.headSHA, tc.checks, tc.reviews, reviewerContexts, AdvisoryReviewers{}, now, window)
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("EvaluateResponseDeadlines() = %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestEvaluateResponseDeadlines_AdvisoryRequestIsNotOwed(t *testing.T) {
	const head = "head-new"
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	advisory := AdvisoryReviewers{logins: map[string]bool{"qwen-review": true}}
	review := func(reviewer string, verdict ReviewVerdict, submitted time.Duration) ReviewRecord {
		return ReviewRecord{Reviewer: reviewer, HeadSHA: head, Verdict: verdict, Round: 1, SubmittedAt: now.Add(-submitted)}
	}
	cases := []struct {
		name     string
		advisory AdvisoryReviewers
		reviews  []ReviewRecord
		want     []ResponseDue
	}{
		{
			name:     "advisory request alone is owed nothing",
			advisory: advisory,
			reviews:  []ReviewRecord{review("qwen-review", VerdictRequestChanges, 25*time.Hour)},
			want:     nil,
		},
		{
			name:     "advisory login matched trimmed and case-insensitive",
			advisory: advisory,
			reviews:  []ReviewRecord{review(" Qwen-Review ", VerdictRequestChanges, 25*time.Hour)},
			want:     nil,
		},
		{
			name:     "binding request beside an advisory one keeps its own age",
			advisory: advisory,
			reviews: []ReviewRecord{
				review("qwen-review", VerdictRequestChanges, 25*time.Hour),
				review("alice", VerdictRequestChanges, 30*time.Minute),
			},
			want: []ResponseDue{{Kind: responseChanges, HeadSHA: head, Since: now.Add(-30 * time.Minute)}},
		},
		{
			name:     "zero value makes nothing advisory",
			advisory: AdvisoryReviewers{},
			reviews:  []ReviewRecord{review("qwen-review", VerdictRequestChanges, 25*time.Hour)},
			want:     []ResponseDue{{Kind: responseChanges, HeadSHA: head, Since: now.Add(-25 * time.Hour), Overdue: true, Defect: true}},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := EvaluateResponseDeadlines(head, nil, tc.reviews, nil, tc.advisory, now, 10*time.Minute)
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("EvaluateResponseDeadlines() = %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestEvaluateResponseDeadlines_CancelledBesideAGenuineFailureIsRed(t *testing.T) {
	const head = "head-new"
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	check := func(name string, status CheckStatus, finished time.Duration) CheckRecord {
		return CheckRecord{Name: name, HeadSHA: head, Status: status, FinishedAt: now.Add(-finished)}
	}
	cases := []struct {
		name   string
		checks []CheckRecord
		want   []ResponseDue
	}{
		{
			// The clock runs from the newest finish, the cancellation's.
			name: "cancelled sorted first, failure later",
			checks: []CheckRecord{
				check("a-cancelled", CheckCancelled, 40*time.Minute),
				check("unit", CheckFailure, 70*time.Minute),
				check("lint", CheckSuccess, 90*time.Minute),
			},
			want: []ResponseDue{{Kind: responseRed, HeadSHA: head, Since: now.Add(-40 * time.Minute)}},
		},
		{
			name: "failure sorted first, cancelled later",
			checks: []CheckRecord{
				check("integration", CheckFailure, 90*time.Minute),
				check("zz-cancelled", CheckCancelled, 65*time.Minute),
			},
			want: []ResponseDue{{Kind: responseRed, HeadSHA: head, Since: now.Add(-65 * time.Minute), Overdue: true}},
		},
		{
			name: "two cancelled beside one failure",
			checks: []CheckRecord{
				check("a-cancelled", CheckCancelled, 2*time.Hour),
				check("b-failed", CheckFailure, 2*time.Hour),
				check("c-cancelled", CheckCancelled, 2*time.Hour),
			},
			want: []ResponseDue{{Kind: responseRed, HeadSHA: head, Since: now.Add(-2 * time.Hour), Overdue: true}},
		},
		{
			name: "cancelled beside a success stays void",
			checks: []CheckRecord{
				check("a-cancelled", CheckCancelled, 2*time.Hour),
				check("unit", CheckSuccess, 2*time.Hour),
			},
			want: nil,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := EvaluateResponseDeadlines(head, tc.checks, nil, nil, AdvisoryReviewers{}, now, 10*time.Minute)
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("EvaluateResponseDeadlines() = %+v, want %+v", got, tc.want)
			}
		})
	}
}
