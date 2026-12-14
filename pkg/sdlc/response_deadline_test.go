package sdlc

import (
	"errors"
	"reflect"
	"testing"
	"time"
)

var deadlineNow = time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)

const (
	deadlineHead  = "head-new"
	deadlineOlder = "head-old"
)

func failedCheck(name, head string, age time.Duration) CheckRecord {
	return CheckRecord{Name: name, HeadSHA: head, Status: CheckFailure, FinishedAt: deadlineNow.Add(-age)}
}

func reviewAt(reviewer string, verdict ReviewVerdict, head string, age time.Duration) ReviewRecord {
	return ReviewRecord{Reviewer: reviewer, Verdict: verdict, HeadSHA: head, SubmittedAt: deadlineNow.Add(-age)}
}

// specDeadlines are the SPEC's values (SF-CI-04: 1h; SF-RV-03: 2h, and a
// defect at 24h), passed as a project's configuration.
var specDeadlines = ResponseDeadlines{Red: time.Hour, Changes: 2 * time.Hour, ChangesDefect: 24 * time.Hour}

// evaluate runs EvaluateResponseDeadlines with limits that must be valid.
func evaluate(t *testing.T, head string, checks []CheckRecord, reviews []ReviewRecord, limits ResponseDeadlines) []ResponseDue {
	t.Helper()
	got, err := EvaluateResponseDeadlines(head, checks, reviews, deadlineNow, limits)
	if err != nil {
		t.Fatalf("EvaluateResponseDeadlines: %v", err)
	}
	return got
}

// TestResponseDeadlines_AreConfiguration proves the deadlines are the
// caller's: a configured value moves each verdict.
func TestResponseDeadlines_AreConfiguration(t *testing.T) {
	checks := []CheckRecord{failedCheck("unit", deadlineHead, 20*time.Minute)}
	reviews := []ReviewRecord{reviewAt("bot", VerdictRequestChanges, deadlineHead, 3*time.Hour)}
	tight := ResponseDeadlines{Red: 10 * time.Minute, Changes: time.Hour, ChangesDefect: 2 * time.Hour}
	got := evaluate(t, deadlineHead, checks, reviews, tight)
	if len(got) != 2 || !got[0].Overdue || !got[1].Overdue || !got[1].Defect {
		t.Fatalf("tight deadlines = %+v, want the red head overdue and the request for changes a defect", got)
	}
	got = evaluate(t, deadlineHead, checks, reviews, specDeadlines)
	if len(got) != 2 || got[0].Overdue || !got[1].Overdue || got[1].Defect {
		t.Fatalf("SPEC deadlines = %+v, want only the request for changes overdue", got)
	}
}

// TestResponseDeadlines_UnconfiguredIsRefused proves there is no built-in
// value: a zero or negative field is an InvalidInputError naming it, even
// when nothing is due.
func TestResponseDeadlines_UnconfiguredIsRefused(t *testing.T) {
	cases := []struct {
		name   string
		limits ResponseDeadlines
		field  string
	}{
		{"none", ResponseDeadlines{}, "response_deadlines.red"},
		{"red zero", ResponseDeadlines{Changes: time.Hour, ChangesDefect: time.Hour}, "response_deadlines.red"},
		{"changes negative", ResponseDeadlines{Red: time.Hour, Changes: -time.Hour, ChangesDefect: time.Hour}, "response_deadlines.changes"},
		{"defect zero", ResponseDeadlines{Red: time.Hour, Changes: time.Hour}, "response_deadlines.changes_defect"},
	}
	checks := []CheckRecord{failedCheck("unit", deadlineHead, 20*time.Minute)}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			for _, head := range []string{deadlineHead, ""} {
				got, err := EvaluateResponseDeadlines(head, checks, nil, deadlineNow, tc.limits)
				var invalid *InvalidInputError
				if !errors.As(err, &invalid) || invalid.Field != tc.field {
					t.Fatalf("head %q: err = %v, want InvalidInputError on %s", head, err, tc.field)
				}
				if got != nil {
					t.Fatalf("head %q: got %+v with an error", head, got)
				}
			}
		})
	}
	if err := specDeadlines.Validate(); err != nil {
		t.Fatalf("SPEC deadlines refused: %v", err)
	}
}

func TestSF_CI_04_RedHeadDeadline(t *testing.T) {
	cases := []struct {
		name   string
		head   string
		checks []CheckRecord
		want   []ResponseDue
	}{
		{name: "no records", head: deadlineHead, want: nil},
		{name: "empty head", head: "", checks: []CheckRecord{failedCheck("unit", "", 2*time.Hour)}, want: nil},
		{
			name:   "failed 59 minutes ago is due, not overdue",
			head:   deadlineHead,
			checks: []CheckRecord{failedCheck("unit", deadlineHead, 59*time.Minute)},
			want:   []ResponseDue{{Kind: ResponseDueRed, HeadSHA: deadlineHead, Since: deadlineNow.Add(-59 * time.Minute)}},
		},
		{
			name:   "failed exactly one hour ago is not yet overdue",
			head:   deadlineHead,
			checks: []CheckRecord{failedCheck("unit", deadlineHead, time.Hour)},
			want:   []ResponseDue{{Kind: ResponseDueRed, HeadSHA: deadlineHead, Since: deadlineNow.Add(-time.Hour)}},
		},
		{
			name:   "failed 61 minutes ago is overdue",
			head:   deadlineHead,
			checks: []CheckRecord{failedCheck("unit", deadlineHead, 61*time.Minute)},
			want:   []ResponseDue{{Kind: ResponseDueRed, HeadSHA: deadlineHead, Since: deadlineNow.Add(-61 * time.Minute), Overdue: true}},
		},
		{
			name: "cancelled, skipped, pending and success are never red",
			head: deadlineHead,
			checks: []CheckRecord{
				{Name: "a", HeadSHA: deadlineHead, Status: CheckCancelled, FinishedAt: deadlineNow.Add(-3 * time.Hour)},
				{Name: "b", HeadSHA: deadlineHead, Status: CheckSkipped, FinishedAt: deadlineNow.Add(-3 * time.Hour)},
				{Name: "c", HeadSHA: deadlineHead, Status: CheckPending},
				{Name: "d", HeadSHA: deadlineHead, Status: CheckSuccess, FinishedAt: deadlineNow.Add(-3 * time.Hour)},
			},
			want: nil,
		},
		{
			name:   "failure on another head is ignored",
			head:   deadlineHead,
			checks: []CheckRecord{failedCheck("unit", deadlineOlder, 3*time.Hour)},
			want:   nil,
		},
		{
			name: "latest failure is Since",
			head: deadlineHead,
			checks: []CheckRecord{
				failedCheck("lint", deadlineHead, 90*time.Minute),
				failedCheck("unit", deadlineHead, 20*time.Minute),
				failedCheck("e2e", deadlineHead, 50*time.Minute),
			},
			want: []ResponseDue{{Kind: ResponseDueRed, HeadSHA: deadlineHead, Since: deadlineNow.Add(-20 * time.Minute)}},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := evaluate(t, tc.head, tc.checks, nil, specDeadlines)
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("EvaluateResponseDeadlines = %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestSF_RV_03_RequestChangesDeadlines(t *testing.T) {
	changes := func(age time.Duration, overdue, defect bool) []ResponseDue {
		return []ResponseDue{{Kind: ResponseDueChangesRequested, HeadSHA: deadlineHead, Since: deadlineNow.Add(-age), Overdue: overdue, Defect: defect}}
	}
	cases := []struct {
		name    string
		head    string
		reviews []ReviewRecord
		want    []ResponseDue
	}{
		{name: "no records", head: deadlineHead, want: nil},
		{name: "empty head", head: "", reviews: []ReviewRecord{reviewAt("r1", VerdictRequestChanges, "", 3*time.Hour)}, want: nil},
		{
			name:    "1h59m is due",
			head:    deadlineHead,
			reviews: []ReviewRecord{reviewAt("r1", VerdictRequestChanges, deadlineHead, 119*time.Minute)},
			want:    changes(119*time.Minute, false, false),
		},
		{
			name:    "2h01m is overdue",
			head:    deadlineHead,
			reviews: []ReviewRecord{reviewAt("r1", VerdictRequestChanges, deadlineHead, 121*time.Minute)},
			want:    changes(121*time.Minute, true, false),
		},
		{
			name:    "exactly 24h is overdue, not yet a defect",
			head:    deadlineHead,
			reviews: []ReviewRecord{reviewAt("r1", VerdictRequestChanges, deadlineHead, 24*time.Hour)},
			want:    changes(24*time.Hour, true, false),
		},
		{
			name:    "24h01m is overdue and a defect",
			head:    deadlineHead,
			reviews: []ReviewRecord{reviewAt("r1", VerdictRequestChanges, deadlineHead, 24*time.Hour+time.Minute)},
			want:    changes(24*time.Hour+time.Minute, true, true),
		},
		{
			name: "later approval on the head owes nothing",
			head: deadlineHead,
			reviews: []ReviewRecord{
				reviewAt("r1", VerdictRequestChanges, deadlineHead, 5*time.Hour),
				reviewAt("r1", VerdictApprove, deadlineHead, time.Hour),
			},
			want: nil,
		},
		{
			name:    "request on an older head is ignored",
			head:    deadlineHead,
			reviews: []ReviewRecord{reviewAt("r1", VerdictRequestChanges, deadlineOlder, 30*time.Hour)},
			want:    nil,
		},
		{
			name: "latest outstanding request is Since",
			head: deadlineHead,
			reviews: []ReviewRecord{
				reviewAt("r1", VerdictRequestChanges, deadlineHead, 5*time.Hour),
				reviewAt("r2", VerdictRequestChanges, deadlineHead, 30*time.Minute),
				reviewAt("r3", VerdictApprove, deadlineHead, 10*time.Minute),
			},
			want: changes(30*time.Minute, false, false),
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := evaluate(t, tc.head, nil, tc.reviews, specDeadlines)
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("EvaluateResponseDeadlines = %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestSF_RV_03_RedComesFirstAndInputsUntouched(t *testing.T) {
	checks := []CheckRecord{
		failedCheck("unit", deadlineHead, 2*time.Hour),
		failedCheck("lint", deadlineOlder, 4*time.Hour),
	}
	reviews := []ReviewRecord{
		reviewAt("r2", VerdictRequestChanges, deadlineHead, 3*time.Hour),
		reviewAt("r1", VerdictApprove, deadlineHead, time.Hour),
	}
	checksBefore := append([]CheckRecord(nil), checks...)
	reviewsBefore := append([]ReviewRecord(nil), reviews...)

	got := evaluate(t, deadlineHead, checks, reviews, specDeadlines)
	want := []ResponseDue{
		{Kind: ResponseDueRed, HeadSHA: deadlineHead, Since: deadlineNow.Add(-2 * time.Hour), Overdue: true},
		{Kind: ResponseDueChangesRequested, HeadSHA: deadlineHead, Since: deadlineNow.Add(-3 * time.Hour), Overdue: true},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("EvaluateResponseDeadlines = %+v, want %+v", got, want)
	}
	if !reflect.DeepEqual(checks, checksBefore) {
		t.Fatalf("checks modified: %+v", checks)
	}
	if !reflect.DeepEqual(reviews, reviewsBefore) {
		t.Fatalf("reviews modified: %+v", reviews)
	}
}
