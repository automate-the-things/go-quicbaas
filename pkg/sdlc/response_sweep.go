// Copyright (c) 2026 Jeremy Hahn
// Copyright (c) 2026 Automate The Things, LLC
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
	"context"
	"sort"
	"time"
)

// PullResponseDue is one overdue answer an open pull request owes: its
// head is red past its Red deadline (SF-CI-04), or a request for changes on
// it is past its Changes deadline, and a defect past its ChangesDefect
// deadline (SF-RV-03, SF-D-29).
type PullResponseDue struct {
	Repo    RepoRef
	Number  int
	HeadRef string
	Due     ResponseDue
}

// ResponseDeadlineStep reads each open pull request's head checks and
// reviews from the forge, evaluates them with EvaluateResponseDeadlines at
// now, and returns every overdue answer (SF-CI-04, SF-RV-03, SF-D-29),
// ordered by pull request number and then as the evaluator gives them.
//
// It only reads: no label, no comment, no worker woken. The #1694 per-tick
// pass calls it and acts on the result. A project whose discovery does not
// admit sweeps costs no forge call. A reviewer's own status context is not
// a red head (its request for changes is counted from the reviews), and an
// advisory reviewer's request for changes owes nothing. limits are the
// project's deadlines; limits that fail Validate are refused before any
// forge call.
func ResponseDeadlineStep(ctx context.Context, tenantID string, forge ForgeBackend, binding *ProjectBinding, now time.Time, limits ResponseDeadlines) ([]PullResponseDue, error) {
	if forge == nil {
		return nil, &InvalidInputError{Field: "forge", Message: "a forge backend is required"}
	}
	if binding == nil {
		return nil, &InvalidInputError{Field: "binding", Message: "a project binding is required"}
	}
	if err := limits.Validate(); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if !binding.Discovery.Admits(DiscoveryPathSweep) {
		return nil, nil
	}
	fail := func(op string, cause error) error {
		return &ReviewSweepError{TenantID: tenantID, ProjectID: binding.ProjectID, Op: op, Cause: cause}
	}

	repo := binding.Repo()
	prs, err := forge.ListOpenPullRequests(ctx, repo)
	if err != nil {
		return nil, fail("ListOpenPullRequests", err)
	}
	prs = append([]ForgePullRequest(nil), prs...)
	sort.SliceStable(prs, func(i, j int) bool { return prs[i].Number < prs[j].Number })

	reviewerContexts := binding.ReviewerStatusContexts()
	advisory := binding.AdvisoryReviewers()
	var due []PullResponseDue
	for _, pr := range prs {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if pr.HeadSHA == "" {
			continue
		}
		runs, err := forge.ListCheckRuns(ctx, repo, pr.HeadSHA)
		if err != nil {
			return nil, fail("ListCheckRuns", err)
		}
		checks := checkRecordsFor(runsExcludingContexts(runs, reviewerContexts), pr.HeadSHA, now)

		forgeReviews, err := forge.ListReviews(ctx, repo, pr.Number)
		if err != nil {
			return nil, fail("ListReviews", err)
		}
		reviews := make([]ReviewRecord, 0, len(forgeReviews))
		for _, review := range forgeReviews {
			if record, ok := reviewRecordFor(review, binding.Review, 0); ok {
				reviews = append(reviews, record)
			}
		}
		reviews = advisory.Binding(reviews)

		answers, err := EvaluateResponseDeadlines(pr.HeadSHA, checks, reviews, now, limits)
		if err != nil {
			return nil, err
		}
		for _, answer := range answers {
			if !answer.Overdue {
				continue
			}
			due = append(due, PullResponseDue{Repo: repo, Number: pr.Number, HeadRef: pr.HeadRef, Due: answer})
		}
	}
	return due, nil
}
