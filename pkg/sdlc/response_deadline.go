package sdlc

import "time"

const (
	// RedResponseDeadline is how long a red head may wait for an answer
	// (SF-CI-04: a red PR is answered within 1 hour).
	RedResponseDeadline = time.Hour

	// ChangesResponseDeadline is how long a request for changes may wait for
	// an answer (SF-RV-03: every REQUEST_CHANGES is answered within 2 hours).
	ChangesResponseDeadline = 2 * time.Hour

	// ChangesDefectDeadline is the age at which an unanswered request for
	// changes makes the PR a defect (SF-RV-03, SF-D-29).
	ChangesDefectDeadline = 24 * time.Hour
)

// ResponseDueKind names what a head owes an answer to.
type ResponseDueKind string

const (
	// ResponseDueRed is a failed check on the head.
	ResponseDueRed ResponseDueKind = "red"

	// ResponseDueChangesRequested is an outstanding request for changes on
	// the head.
	ResponseDueChangesRequested ResponseDueKind = "changes_requested"
)

// ResponseDue is one answer a head owes, from Since, with its deadline state.
type ResponseDue struct {
	Kind    ResponseDueKind
	HeadSHA string
	Since   time.Time
	// Overdue is set when the answer is strictly past its deadline.
	Overdue bool
	// Defect is set when a request for changes is strictly past
	// ChangesDefectDeadline.
	Defect bool
}

// EvaluateResponseDeadlines reports what headSHA owes an answer to at now:
// a red head first, then an outstanding request for changes. It is pure: no
// forge call and no clock read. A newer head is the answer, so records bound
// to any other head never count. Inputs are not modified.
func EvaluateResponseDeadlines(headSHA string, checks []CheckRecord, reviews []ReviewRecord, now time.Time) []ResponseDue {
	if headSHA == "" {
		return nil
	}
	var due []ResponseDue

	var redSince time.Time
	for _, check := range checks {
		if check.HeadSHA != headSHA || !responseCheckRed(check.Status) || check.FinishedAt.IsZero() {
			continue
		}
		if check.FinishedAt.After(redSince) {
			redSince = check.FinishedAt
		}
	}
	if !redSince.IsZero() {
		due = append(due, ResponseDue{
			Kind:    ResponseDueRed,
			HeadSHA: headSHA,
			Since:   redSince,
			Overdue: now.Sub(redSince) > RedResponseDeadline,
		})
	}

	var changesSince time.Time
	for _, review := range latestVerdictsForHead(reviews, headSHA) {
		if review.Verdict != VerdictRequestChanges || review.SubmittedAt.IsZero() {
			continue
		}
		if review.SubmittedAt.After(changesSince) {
			changesSince = review.SubmittedAt
		}
	}
	if !changesSince.IsZero() {
		age := now.Sub(changesSince)
		due = append(due, ResponseDue{
			Kind:    ResponseDueChangesRequested,
			HeadSHA: headSHA,
			Since:   changesSince,
			Overdue: age > ChangesResponseDeadline,
			Defect:  age > ChangesDefectDeadline,
		})
	}
	return due
}

// responseCheckRed is the failure rule for a finished check: neither success
// nor skipped. A cancelled check is void, not red, and an unfinished check
// has no verdict yet.
func responseCheckRed(status CheckStatus) bool {
	if !status.Finished() {
		return false
	}
	switch status {
	case CheckSuccess, CheckSkipped, CheckCancelled:
		return false
	default:
		return true
	}
}
