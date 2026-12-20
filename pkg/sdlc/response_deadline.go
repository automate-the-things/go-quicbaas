package sdlc

import (
	"sort"
	"strings"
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
// when nothing is owed. A deadline is met at its instant: a red is overdue at
// 1h, a request for changes overdue at 2h and a defect at 24h.
//
// A newer head is the response: only records bound to headSHA count, so a
// push answers both kinds at once.
//
// The red applies the gate's settlement rules before it is owed: a pending
// check on the head means no red is owed yet, a red younger than
// settleWindow is not owed, and the clock starts when the red settled. A red
// whose failed checks were all cancelled is void, not red: a cancellation is
// an act from outside the tests and never their verdict on the change. The
// statuses reviewers publish (reviewerContexts, the binding's
// ReviewerStatusContexts) are not CI: a request for changes posts a failed
// status, and it is owed the review deadline, never the red one. A skipped
// check never ran, so its finish time (which a forge may omit and the poll
// then fills in afresh) never moves when the red settled. A red with a
// finished check that has no finish time settled no earlier than the newest
// known finish: Since is that finish, and the settle window and the deadline
// run from it, so a red a known finish shows to be recent is neither owed
// before the window nor overdue before the hour. A red with no known finish
// at all has an unknown age: it is owed at once and overdue, and Since is
// zero.
//
// A newer request for changes never resets the deadline of an older one that
// is still unanswered: the clock starts at the oldest outstanding request on
// the head. A reviewer's request is outstanding while their operative verdict
// on the head is still a request for changes, and it dates from the first
// submission of their unbroken run of requests for changes on the head;
// verdicts tied on round and submission collapse to the one that blocks
// harder, as the gate collapses them. Only the verdicts the gate counts
// are owed a response: an advisory reviewer's (advisory, the binding's
// AdvisoryReviewers) never is. An outstanding request with no
// submission time has an unknown age: it is still owed, it is overdue, and
// it is never a defect on its own, since only a known age makes one. Since
// is then the oldest dated request, or zero when none is dated.
//
// A finished check with no finish time must reach the evaluator with a zero
// FinishedAt, as reportedCheckRecordsFor converts the forge's runs: the
// gate's checkRecordsFor stamps it with the poll's time, which moves on every
// poll and would keep such a red inside the settle window for good.
//
// The evaluator is pure: it calls no forge, reads no store and no clock.
func EvaluateResponseDeadlines(headSHA string, checks []CheckRecord, reviews []ReviewRecord, reviewerContexts []string, advisory AdvisoryReviewers, now time.Time, settleWindow time.Duration) []ResponseDue {
	if headSHA == "" {
		return nil
	}
	var due []ResponseDue
	if red, ok := redSince(headSHA, checksExcludingContexts(checks, reviewerContexts), now, settleWindow); ok {
		due = append(due, ResponseDue{
			Kind:    responseRed,
			HeadSHA: headSHA,
			Since:   red.since,
			Overdue: red.undated || now.Sub(red.since) >= redOverdueAfter,
		})
	}
	if request, ok := outstandingRequest(headSHA, advisory.Binding(reviews)); ok {
		owed := ResponseDue{Kind: responseChanges, HeadSHA: headSHA, Since: request.since, Overdue: request.undated}
		if !request.since.IsZero() {
			waited := now.Sub(request.since)
			owed.Overdue = owed.Overdue || waited >= changesOverdueAfter
			owed.Defect = waited >= changesDefectAfter
		}
		due = append(due, owed)
	}
	return due
}

// checksExcludingContexts drops the checks published under contexts, matched
// as runsExcludingContexts matches them: trimmed and case-insensitive.
func checksExcludingContexts(checks []CheckRecord, contexts []string) []CheckRecord {
	excluded := make(map[string]bool, len(contexts))
	for _, context := range contexts {
		if name := strings.ToLower(strings.TrimSpace(context)); name != "" {
			excluded[name] = true
		}
	}
	if len(excluded) == 0 {
		return checks
	}
	kept := make([]CheckRecord, 0, len(checks))
	for _, check := range checks {
		if !excluded[strings.ToLower(strings.TrimSpace(check.Name))] {
			kept = append(kept, check)
		}
	}
	return kept
}

// redSince reports when the settled, non-void red on headSHA settled. When
// every finished check on the head has a finish time it applies the gate's
// settlement rules, settle window included, and since is when the red settled.
// When a finished check has no finish time a pending check still means
// nothing is owed and a red whose failed checks were all cancelled is still
// void; the red settled no earlier than the newest known finish, so since is
// that finish and the settle window runs from it. With no known finish at all
// the red is undated: owed at once, with a zero since.
func redSince(headSHA string, checks []CheckRecord, now time.Time, settleWindow time.Duration) (redAge, bool) {
	ran := make([]CheckRecord, 0, len(checks))
	for _, check := range checks {
		if check.Status != CheckSkipped {
			ran = append(ran, check)
		}
	}
	var newest time.Time
	undated := false
	for _, check := range ran {
		if check.HeadSHA != headSHA {
			continue
		}
		if !check.Status.Finished() {
			return redAge{}, false
		}
		if check.FinishedAt.IsZero() {
			undated = true
		} else if check.FinishedAt.After(newest) {
			newest = check.FinishedAt
		}
	}
	if undated {
		owed := false
		for _, check := range ran {
			if check.HeadSHA == headSHA && checkFailed(check.Status) && check.Status != CheckCancelled {
				owed = true
				break
			}
		}
		if !owed {
			return redAge{}, false
		}
		if newest.IsZero() {
			return redAge{undated: true}, true
		}
		if now.Sub(newest) < settleWindow {
			return redAge{}, false
		}
		return redAge{since: newest}, true
	}
	failure, settled := evaluateChecksFailure(ran, headSHA, now, settleWindow)
	if !settled {
		return redAge{}, false
	}
	for _, check := range failure.Failed {
		if check.Status != CheckCancelled {
			return redAge{since: failure.SettledAt}, true
		}
	}
	return redAge{}, false
}

// requestAge is when the outstanding requests for changes on a head began:
// since is the oldest dated submission (zero when none is dated) and undated
// reports that one of them has no submission time.
type requestAge struct {
	since   time.Time
	undated bool
}

// redAge is when the settled red on a head settled, or no earlier than: since
// is the newest known finish, and undated reports that no finished check on
// the head has a finish time, so since is zero and the age unknown.
type redAge struct {
	since   time.Time
	undated bool
}

// outstandingRequest reports the age of the outstanding requests for
// changes on headSHA, and whether there is any.
func outstandingRequest(headSHA string, reviews []ReviewRecord) (requestAge, bool) {
	var age requestAge
	outstanding := false
	for _, verdict := range latestVerdictsForHead(reviews, headSHA) {
		if verdict.Verdict != VerdictRequestChanges {
			continue
		}
		outstanding = true
		run := requestRunStart(headSHA, verdict.Reviewer, reviews)
		age.undated = age.undated || run.undated
		if !run.since.IsZero() && (age.since.IsZero() || run.since.Before(age.since)) {
			age.since = run.since
		}
	}
	return age, outstanding
}

// requestRunStart returns when reviewer's unbroken run of requests for
// changes on headSHA, ending at their operative verdict, began.
func requestRunStart(headSHA, reviewer string, reviews []ReviewRecord) requestAge {
	var own []ReviewRecord
	for _, review := range reviews {
		if review.Reviewer == reviewer && review.AppliesTo(headSHA) {
			own = append(own, review)
		}
	}
	// Oldest first, in the order the gate supersedes verdicts, so within a
	// tie on round and submission the verdict that blocks harder sorts last.
	sort.SliceStable(own, func(i, j int) bool { return reviewSupersedes(own[j], own[i]) })
	var age requestAge
	for i := len(own) - 1; i >= 0; i-- {
		if i < len(own)-1 && reviewsTied(own[i], own[i+1]) {
			// own[i+1] already stands for this tie.
			continue
		}
		if own[i].Verdict != VerdictRequestChanges {
			break
		}
		if own[i].SubmittedAt.IsZero() {
			age.undated = true
			continue
		}
		if age.since.IsZero() || own[i].SubmittedAt.Before(age.since) {
			age.since = own[i].SubmittedAt
		}
	}
	return age
}

// reviewsTied reports whether neither verdict supersedes the other on round
// or submission time, so the gate decides between them on severity alone.
func reviewsTied(a, b ReviewRecord) bool {
	return a.Round == b.Round && a.SubmittedAt.Equal(b.SubmittedAt)
}
