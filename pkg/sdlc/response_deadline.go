package sdlc

import (
	"sort"
	"time"
)

// responseKind names what a head owes a response to.
type responseKind string

const (
	// responseRed is a settled red check run on the head (SF-CI-04).
	responseRed responseKind = "red"

	// responseChanges is an outstanding request for changes on the head
	// (SF-RV-03).
	responseChanges responseKind = "changes_requested"
)

const (
	// redOverdueAfter is how long a settled red may stand unanswered.
	redOverdueAfter = time.Hour

	// changesOverdueAfter is how long a request for changes may stand
	// unanswered before it is overdue.
	changesOverdueAfter = 2 * time.Hour

	// changesDefectAfter is how long a request for changes may stand
	// unanswered before the silence is a defect.
	changesDefectAfter = 24 * time.Hour
)

// ResponseDue is one response a head owes: what it answers, since when the
// clock runs, and how late it is.
type ResponseDue struct {
	// Kind is what is owed an answer: a settled red, or a request for
	// changes.
	Kind responseKind

	// HeadSHA is the head that owes the response.
	HeadSHA string

	// Since is when the clock started.
	Since time.Time

	// Overdue reports that the deadline for the kind has passed.
	Overdue bool

	// Defect reports that a request for changes has stood unanswered long
	// enough to be a defect. It is never set for a red.
	Defect bool
}

// EvaluateResponseDeadlines reports the responses headSHA owes at now: a
// settled red first, then an outstanding request for changes. It returns nil
// when nothing is owed.
//
// A newer head is the response: only records bound to headSHA count, so a
// push answers both kinds at once.
//
// The red applies the gate's settlement rules before it is owed: a pending
// check on the head means no red is owed yet, a red younger than
// settleWindow is not owed, and the clock starts when the red settled. A red
// whose failed checks were all cancelled is void, not red: a cancellation is
// an act from outside the tests and never their verdict on the change.
//
// A newer request for changes never resets the deadline of an older one that
// is still unanswered: the clock starts at the oldest outstanding request on
// the head. A reviewer's request is outstanding while their operative verdict
// on the head is still a request for changes, and it dates from the first
// submission of their unbroken run of requests for changes on the head.
//
// The evaluator is pure: it calls no forge, reads no store and no clock.
func EvaluateResponseDeadlines(headSHA string, checks []CheckRecord, reviews []ReviewRecord, now time.Time, settleWindow time.Duration) []ResponseDue {
	if headSHA == "" {
		return nil
	}
	var due []ResponseDue
	if since, ok := redSince(headSHA, checks, now, settleWindow); ok {
		due = append(due, ResponseDue{
			Kind:    responseRed,
			HeadSHA: headSHA,
			Since:   since,
			Overdue: now.Sub(since) > redOverdueAfter,
		})
	}
	if since, ok := changesSince(headSHA, reviews); ok {
		waited := now.Sub(since)
		due = append(due, ResponseDue{
			Kind:    responseChanges,
			HeadSHA: headSHA,
			Since:   since,
			Overdue: waited > changesOverdueAfter,
			Defect:  waited > changesDefectAfter,
		})
	}
	return due
}

// redSince reports when the settled, non-void red on headSHA settled.
func redSince(headSHA string, checks []CheckRecord, now time.Time, settleWindow time.Duration) (time.Time, bool) {
	failure, settled := evaluateChecksFailure(checks, headSHA, now, settleWindow)
	if !settled {
		return time.Time{}, false
	}
	for _, check := range failure.Failed {
		if check.Status != CheckCancelled {
			return failure.SettledAt, true
		}
	}
	return time.Time{}, false
}

// changesSince reports when the oldest outstanding request for changes on
// headSHA was first submitted.
func changesSince(headSHA string, reviews []ReviewRecord) (time.Time, bool) {
	var oldest time.Time
	for _, verdict := range latestVerdictsForHead(reviews, headSHA) {
		if verdict.Verdict != VerdictRequestChanges {
			continue
		}
		since := requestRunStart(headSHA, verdict.Reviewer, reviews)
		if oldest.IsZero() || since.Before(oldest) {
			oldest = since
		}
	}
	return oldest, !oldest.IsZero()
}

// requestRunStart returns the earliest submission of reviewer's unbroken run
// of requests for changes on headSHA, ending at their operative verdict.
func requestRunStart(headSHA, reviewer string, reviews []ReviewRecord) time.Time {
	var own []ReviewRecord
	for _, review := range reviews {
		if review.Reviewer == reviewer && review.AppliesTo(headSHA) {
			own = append(own, review)
		}
	}
	// Oldest first, in the order the gate supersedes verdicts.
	sort.SliceStable(own, func(i, j int) bool { return reviewSupersedes(own[j], own[i]) })
	var start time.Time
	for i := len(own) - 1; i >= 0; i-- {
		if own[i].Verdict != VerdictRequestChanges {
			break
		}
		if start.IsZero() || own[i].SubmittedAt.Before(start) {
			start = own[i].SubmittedAt
		}
	}
	return start
}
