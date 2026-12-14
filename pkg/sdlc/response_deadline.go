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

import "time"

// ResponseDeadlines are how long a head may wait for an answer. They are
// configuration, never constants: the caller passes the project's values,
// and every field is required (a zero or negative field is refused by
// Validate, never replaced by a built-in value).
type ResponseDeadlines struct {
	// Red is how long a red head may wait for an answer (SF-CI-04).
	Red time.Duration
	// Changes is how long a request for changes may wait for an answer
	// (SF-RV-03).
	Changes time.Duration
	// ChangesDefect is the age at which an unanswered request for changes
	// makes the PR a defect (SF-RV-03, SF-D-29).
	ChangesDefect time.Duration
}

// Validate refuses a deadline that is not configured: every field must be
// positive.
func (d ResponseDeadlines) Validate() error {
	for _, field := range []struct {
		name  string
		value time.Duration
	}{
		{"response_deadlines.red", d.Red},
		{"response_deadlines.changes", d.Changes},
		{"response_deadlines.changes_defect", d.ChangesDefect},
	} {
		if field.value <= 0 {
			return &InvalidInputError{Field: field.name, Message: "a positive deadline must be configured"}
		}
	}
	return nil
}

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
	// Defect is set when a request for changes is strictly past the
	// ChangesDefect deadline.
	Defect bool
}

// EvaluateResponseDeadlines reports what headSHA owes an answer to at now:
// a red head first, then an outstanding request for changes. It is pure: no
// forge call and no clock read. A newer head is the answer, so records bound
// to any other head never count. Inputs are not modified. limits are the
// project's deadlines; limits that fail Validate are refused.
func EvaluateResponseDeadlines(headSHA string, checks []CheckRecord, reviews []ReviewRecord, now time.Time, limits ResponseDeadlines) ([]ResponseDue, error) {
	if err := limits.Validate(); err != nil {
		return nil, err
	}
	if headSHA == "" {
		return nil, nil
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
			Overdue: now.Sub(redSince) > limits.Red,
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
			Overdue: age > limits.Changes,
			Defect:  age > limits.ChangesDefect,
		})
	}
	return due, nil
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
