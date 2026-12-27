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
		name     string
		headSHA  string
		checks   []CheckRecord
		reviews  []ReviewRecord
		advisory AdvisoryReviewers
		want     []ResponseDue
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
			name:    "a cancelled check beside a genuine failure leaves the red owed",
			headSHA: head,
			checks: []CheckRecord{
				check("unit", head, CheckFailure, 2*time.Hour),
				check("integration", head, CheckCancelled, 90*time.Minute),
				check("lint", head, CheckSuccess, 3*time.Hour),
			},
			want: []ResponseDue{{Kind: responseRed, HeadSHA: head, Since: ago(90 * time.Minute), Overdue: true}},
		},
		{
			name:    "a skipped check finished at the poll does not move when the red settled",
			headSHA: head,
			checks: []CheckRecord{
				check("unit", head, CheckFailure, 2*time.Hour),
				check("manual-deploy", head, CheckSkipped, 0),
			},
			want: []ResponseDue{{Kind: responseRed, HeadSHA: head, Since: ago(2 * time.Hour), Overdue: true}},
		},
		{
			name:    "an advisory reviewer's refusal is owed nothing",
			headSHA: head,
			reviews: []ReviewRecord{
				review("alice", head, VerdictApprove, 1, 25*time.Hour),
				review("Advisor", head, VerdictRequestChanges, 1, 25*time.Hour),
			},
			advisory: AdvisoryReviewers{logins: map[string]bool{"advisor": true}},
		},
		{
			name:    "a binding refusal is owed beside an advisory one",
			headSHA: head,
			reviews: []ReviewRecord{
				review("advisor", head, VerdictRequestChanges, 1, 25*time.Hour),
				review("alice", head, VerdictRequestChanges, 1, 3*time.Hour),
			},
			advisory: AdvisoryReviewers{logins: map[string]bool{"advisor": true}},
			want:     []ResponseDue{{Kind: responseChanges, HeadSHA: head, Since: ago(3 * time.Hour), Overdue: true}},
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
			got := EvaluateResponseDeadlines(tc.headSHA, tc.checks, tc.reviews, reviewerContexts, tc.advisory, now, window)
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("EvaluateResponseDeadlines() = %+v, want %+v", got, tc.want)
			}
		})
	}
}

// TestEvaluateResponseDeadlines_RepeatedSnapshots polls one head again and
// again, each snapshot stamping a skipped check that never ran with the poll's
// own time, and holds the red's clock where the failure settled.
func TestEvaluateResponseDeadlines_RepeatedSnapshots(t *testing.T) {
	const head = "head-new"
	failedAt := time.Date(2026, 12, 18, 9, 0, 0, 0, time.UTC)
	for _, poll := range []time.Duration{20 * time.Minute, 50 * time.Minute, 70 * time.Minute, 3 * time.Hour} {
		now := failedAt.Add(poll)
		checks := []CheckRecord{
			{Name: "unit", HeadSHA: head, Status: CheckFailure, FinishedAt: failedAt},
			{Name: "manual-deploy", HeadSHA: head, Status: CheckSkipped, FinishedAt: now},
		}
		got := EvaluateResponseDeadlines(head, checks, nil, nil, AdvisoryReviewers{}, now, 10*time.Minute)
		want := []ResponseDue{{Kind: responseRed, HeadSHA: head, Since: failedAt, Overdue: poll >= time.Hour}}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("poll at +%v: EvaluateResponseDeadlines() = %+v, want %+v", poll, got, want)
		}
	}
}

// TestEvaluateResponseDeadlines_UndatedRedIsOverdue holds that a failure with
// no finish time is owed at once and overdue, and that a pending check beside
// it still owes nothing.
func TestEvaluateResponseDeadlines_UndatedRedIsOverdue(t *testing.T) {
	const head = "head-new"
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	cases := []struct {
		name   string
		checks []CheckRecord
		want   []ResponseDue
	}{
		{
			name:   "undated failure is owed and overdue",
			checks: []CheckRecord{{Name: "unit", HeadSHA: head, Status: CheckFailure}},
			want:   []ResponseDue{{Kind: responseRed, HeadSHA: head, Overdue: true}},
		},
		{
			name: "undated failure beside a pending check owes nothing",
			checks: []CheckRecord{
				{Name: "unit", HeadSHA: head, Status: CheckFailure},
				{Name: "lint", HeadSHA: head, Status: CheckPending},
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

// TestEvaluateResponseDeadlines_UndatedSiblingDoesNotHideRed holds that a
// dated failure is still owed when a finished sibling has no finish time, and
// that the known finish bounds the red's age: the settle window and the hour
// run from it, so a provably recent red is neither owed early nor overdue.
func TestEvaluateResponseDeadlines_UndatedSiblingDoesNotHideRed(t *testing.T) {
	const head = "head-new"
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	cases := []struct {
		name     string
		failedAt time.Time
		want     []ResponseDue
	}{
		{
			name:     "inside the settle window owes nothing yet",
			failedAt: now.Add(-5 * time.Minute),
			want:     nil,
		},
		{
			name:     "past the window and under the hour is owed, not overdue",
			failedAt: now.Add(-30 * time.Minute),
			want:     []ResponseDue{{Kind: responseRed, HeadSHA: head, Since: now.Add(-30 * time.Minute)}},
		},
		{
			name:     "at the hour is overdue",
			failedAt: now.Add(-time.Hour),
			want:     []ResponseDue{{Kind: responseRed, HeadSHA: head, Since: now.Add(-time.Hour), Overdue: true}},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			checks := []CheckRecord{
				{Name: "unit", HeadSHA: head, Status: CheckFailure, FinishedAt: tc.failedAt},
				{Name: "lint", HeadSHA: head, Status: CheckSuccess},
			}
			got := EvaluateResponseDeadlines(head, checks, nil, nil, AdvisoryReviewers{}, now, 10*time.Minute)
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("EvaluateResponseDeadlines() = %+v, want %+v", got, tc.want)
			}
		})
	}
}

// TestEvaluateResponseDeadlines_UndatedCancelledOnlyIsVoid holds that a red
// whose only failure is an undated cancellation is void, as a dated one is.
func TestEvaluateResponseDeadlines_UndatedCancelledOnlyIsVoid(t *testing.T) {
	const head = "head-new"
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	cases := []struct {
		name   string
		checks []CheckRecord
		want   []ResponseDue
	}{
		{
			name:   "undated cancellation alone",
			checks: []CheckRecord{{Name: "unit", HeadSHA: head, Status: CheckCancelled}},
			want:   nil,
		},
		{
			name: "undated cancellation beside a dated success",
			checks: []CheckRecord{
				{Name: "unit", HeadSHA: head, Status: CheckCancelled},
				{Name: "lint", HeadSHA: head, Status: CheckSuccess, FinishedAt: now.Add(-2 * time.Hour)},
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

// TestEvaluateResponseDeadlines_ForgeSnapshotsKeepUndatedRed polls one head
// again and again through the forge-record conversion, the forge reporting no
// completion time on a finished run, and holds that the red is owed on every
// poll: the gate's checkRecordsFor would restamp the missing time with each
// poll's own and never let it settle. A known finish dates the red, so it is
// overdue an hour after that finish; with none known it is overdue at once.
func TestEvaluateResponseDeadlines_ForgeSnapshotsKeepUndatedRed(t *testing.T) {
	const head = "head-new"
	start := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	failedAt := start.Add(-30 * time.Minute)
	cases := []struct {
		name string
		runs []ForgeCheckRun
		want func(now time.Time) []ResponseDue
	}{
		{
			name: "undated failure",
			runs: []ForgeCheckRun{
				{ID: "1", Name: "unit", HeadSHA: head, Status: "completed", Conclusion: "failure"},
				{ID: "2", Name: "lint", HeadSHA: head, Status: "completed", Conclusion: "success", Completed: failedAt},
			},
			want: func(now time.Time) []ResponseDue {
				return []ResponseDue{{Kind: responseRed, HeadSHA: head, Since: failedAt, Overdue: now.Sub(failedAt) >= time.Hour}}
			},
		},
		{
			name: "dated failure beside an undated success",
			runs: []ForgeCheckRun{
				{ID: "1", Name: "unit", HeadSHA: head, Status: "completed", Conclusion: "failure", Completed: failedAt},
				{ID: "2", Name: "lint", HeadSHA: head, Status: "completed", Conclusion: "success"},
			},
			want: func(now time.Time) []ResponseDue {
				return []ResponseDue{{Kind: responseRed, HeadSHA: head, Since: failedAt, Overdue: now.Sub(failedAt) >= time.Hour}}
			},
		},
		{
			name: "every run undated",
			runs: []ForgeCheckRun{
				{ID: "1", Name: "unit", HeadSHA: head, Status: "completed", Conclusion: "failure"},
				{ID: "2", Name: "lint", HeadSHA: head, Status: "completed", Conclusion: "success"},
			},
			want: func(time.Time) []ResponseDue { return []ResponseDue{{Kind: responseRed, HeadSHA: head, Overdue: true}} },
		},
		{
			name: "undated failure beside a running check",
			runs: []ForgeCheckRun{
				{ID: "1", Name: "unit", HeadSHA: head, Status: "completed", Conclusion: "failure"},
				{ID: "2", Name: "lint", HeadSHA: head, Status: "in_progress"},
			},
			want: func(time.Time) []ResponseDue { return nil },
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			for _, poll := range []time.Duration{0, 5 * time.Minute, 20 * time.Minute, 2 * time.Hour} {
				now := start.Add(poll)
				got := EvaluateResponseDeadlines(head, reportedCheckRecordsFor(tc.runs, head), nil, nil, AdvisoryReviewers{}, now, 10*time.Minute)
				if want := tc.want(now); !reflect.DeepEqual(got, want) {
					t.Fatalf("poll at +%v: EvaluateResponseDeadlines() = %+v, want %+v", poll, got, want)
				}
			}
		})
	}
}
