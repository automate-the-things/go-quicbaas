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
// configuration, never constants (plan 2360: caps and thresholds are
// configuration): the caller passes the project's values, and a zero field
// takes the SPEC's default from DefaultResponseDeadlines.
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

// DefaultResponseDeadlines are the SPEC's values: a red PR is answered
// within 1 hour (SF-CI-04), every REQUEST_CHANGES within 2 hours, and one
// unanswered for 24 hours is a defect (SF-RV-03, SF-D-29).
func DefaultResponseDeadlines() ResponseDeadlines {
	return ResponseDeadlines{Red: time.Hour, Changes: 2 * time.Hour, ChangesDefect: 24 * time.Hour}
}

// resolved fills every zero or negative field from the defaults.
func (d ResponseDeadlines) resolved() ResponseDeadlines {
	def := DefaultResponseDeadlines()
	if d.Red <= 0 {
		d.Red = def.Red
	}
	if d.Changes <= 0 {
		d.Changes = def.Changes
	}
	if d.ChangesDefect <= 0 {
		d.ChangesDefect = def.ChangesDefect
	}
	return d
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
// project's deadlines; a zero field takes its default.
func EvaluateResponseDeadlines(headSHA string, checks []CheckRecord, reviews []ReviewRecord, now time.Time, limits ResponseDeadlines) []ResponseDue {
	if headSHA == "" {
		return nil
	}
	limits = limits.resolved()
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
