//go:build codec_json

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
	"errors"
	"testing"
	"time"
)

// responseNow is the fixed instant the step is evaluated at: no test reads
// the clock.
var responseNow = time.Date(2026, 9, 14, 12, 0, 0, 0, time.UTC)

const (
	responseHead    = "1111111111111111111111111111111111111111"
	responseOldHead = "2222222222222222222222222222222222222222"
	responseHead2   = "3333333333333333333333333333333333333333"
)

// newResponseRig is one bound project with a counting reviewer and one open
// pull request, number 41, whose head is green.
func newResponseRig() (*fakeForge, *ProjectBinding) {
	binding := testBinding()
	binding.Reviewer = ReviewerConfig{Agent: testReviewerAgent, Login: fakeReviewerLogin, TokenSecretRef: "reviewer-tok"}
	forge := newFakeForge()
	forge.prs[41] = &ForgePullRequest{
		Number: 41, State: "open", HeadRef: "issue/41-thing", BaseRef: "main", HeadSHA: responseHead,
	}
	forge.checks[responseHead] = []ForgeCheckRun{greenRun("ci", responseHead)}
	return forge, binding
}

func failedRun(name, sha string, age time.Duration) ForgeCheckRun {
	return ForgeCheckRun{ID: name, Name: name, HeadSHA: sha, Status: "completed", Conclusion: "failure",
		Completed: responseNow.Add(-age)}
}

func changesRequested(id int64, reviewer, sha string, age time.Duration) ForgeReview {
	return ForgeReview{ID: id, Reviewer: reviewer, State: "REQUEST_CHANGES", HeadSHA: sha,
		Submitted: responseNow.Add(-age)}
}

func runResponseStep(t *testing.T, forge *fakeForge, binding *ProjectBinding) []PullResponseDue {
	t.Helper()
	got, err := ResponseDeadlineStep(context.Background(), testTenant, forge, binding, responseNow, specDeadlines)
	if err != nil {
		t.Fatalf("ResponseDeadlineStep: %v", err)
	}
	return got
}

func TestSF_CI_04_ResponseDeadlineStep_RedHead(t *testing.T) {
	t.Run("a failure 61 minutes old is overdue", func(t *testing.T) {
		forge, binding := newResponseRig()
		forge.checks[responseHead] = []ForgeCheckRun{
			greenRun("ci", responseHead), failedRun("lint", responseHead, 61*time.Minute),
		}
		got := runResponseStep(t, forge, binding)
		if len(got) != 1 {
			t.Fatalf("got %d answers due, want 1: %+v", len(got), got)
		}
		due := got[0]
		if due.Number != 41 || due.HeadRef != "issue/41-thing" || due.Repo != binding.Repo() {
			t.Fatalf("the answer names the wrong pull request: %+v", due)
		}
		if due.Due.Kind != ResponseDueRed || !due.Due.Overdue || due.Due.Defect || due.Due.HeadSHA != responseHead {
			t.Fatalf("Due = %+v, want an overdue red on the head", due.Due)
		}
		if !due.Due.Since.Equal(responseNow.Add(-61 * time.Minute)) {
			t.Fatalf("Since = %v, want the failure's finish", due.Due.Since)
		}
	})
	t.Run("a failure 59 minutes old is not yet due", func(t *testing.T) {
		forge, binding := newResponseRig()
		forge.checks[responseHead] = []ForgeCheckRun{failedRun("lint", responseHead, 59*time.Minute)}
		if got := runResponseStep(t, forge, binding); len(got) != 0 {
			t.Fatalf("got %+v, want nothing overdue", got)
		}
	})
	t.Run("a failed reviewer status is not a red head", func(t *testing.T) {
		forge, binding := newResponseRig()
		contexts := binding.ReviewerStatusContexts()
		if len(contexts) == 0 {
			t.Fatal("the binding names no reviewer status context")
		}
		forge.checks[responseHead] = []ForgeCheckRun{
			greenRun("ci", responseHead), failedRun(contexts[0], responseHead, 3*time.Hour),
		}
		if got := runResponseStep(t, forge, binding); len(got) != 0 {
			t.Fatalf("got %+v, want the reviewer's own status ignored", got)
		}
	})
	t.Run("a failure on an older head is not returned", func(t *testing.T) {
		forge, binding := newResponseRig()
		forge.checks[responseOldHead] = []ForgeCheckRun{failedRun("lint", responseOldHead, 3*time.Hour)}
		if got := runResponseStep(t, forge, binding); len(got) != 0 {
			t.Fatalf("got %+v, want an older head's failure ignored", got)
		}
	})
	t.Run("a pull request with no head is skipped", func(t *testing.T) {
		forge, binding := newResponseRig()
		forge.prs[41].HeadSHA = ""
		forge.checks[""] = []ForgeCheckRun{failedRun("lint", "", 3*time.Hour)}
		if got := runResponseStep(t, forge, binding); len(got) != 0 {
			t.Fatalf("got %+v, want a headless pull request passed over", got)
		}
		if got := forge.checkCalls(); got != 0 {
			t.Fatalf("read the checks of a headless pull request %d times", got)
		}
	})
}

func TestSF_RV_03_ResponseDeadlineStep_ChangesRequested(t *testing.T) {
	for name, tc := range map[string]struct {
		age        time.Duration
		wantDue    bool
		wantDefect bool
	}{
		"2h01m is overdue":             {age: 2*time.Hour + time.Minute, wantDue: true},
		"24h01m is overdue and defect": {age: 24*time.Hour + time.Minute, wantDue: true, wantDefect: true},
		"1h59m is not yet due":         {age: time.Hour + 59*time.Minute},
	} {
		t.Run(name, func(t *testing.T) {
			forge, binding := newResponseRig()
			forge.reviews[41] = []ForgeReview{changesRequested(7, fakeReviewerLogin, responseHead, tc.age)}
			got := runResponseStep(t, forge, binding)
			if !tc.wantDue {
				if len(got) != 0 {
					t.Fatalf("got %+v, want nothing overdue", got)
				}
				return
			}
			if len(got) != 1 {
				t.Fatalf("got %d answers due, want 1: %+v", len(got), got)
			}
			due := got[0].Due
			if got[0].Number != 41 || due.Kind != ResponseDueChangesRequested || !due.Overdue || due.Defect != tc.wantDefect {
				t.Fatalf("got %+v, want an overdue request for changes (defect %v)", got[0], tc.wantDefect)
			}
		})
	}

	t.Run("an advisory reviewer's request for changes owes nothing", func(t *testing.T) {
		forge, binding := newResponseRig()
		binding.Reviewers = []ReviewerConfig{qwenAlternate()}
		forge.reviews[41] = []ForgeReview{changesRequested(8, qwenLogin, responseHead, 3*time.Hour)}
		if got := runResponseStep(t, forge, binding); len(got) != 0 {
			t.Fatalf("got %+v, want an advisory request for changes ignored", got)
		}
	})
	t.Run("a request for changes on an older head is answered", func(t *testing.T) {
		forge, binding := newResponseRig()
		forge.reviews[41] = []ForgeReview{changesRequested(7, fakeReviewerLogin, responseOldHead, 3*time.Hour)}
		if got := runResponseStep(t, forge, binding); len(got) != 0 {
			t.Fatalf("got %+v, want an older head's request for changes ignored", got)
		}
	})
}

func TestResponseDeadlineStep_OrdersByNumberThenKind(t *testing.T) {
	forge, binding := newResponseRig()
	forge.prs[17] = &ForgePullRequest{
		Number: 17, State: "open", HeadRef: "issue/17-other", BaseRef: "main", HeadSHA: responseHead2,
	}
	forge.checks[responseHead] = []ForgeCheckRun{failedRun("ci", responseHead, 2*time.Hour)}
	forge.checks[responseHead2] = []ForgeCheckRun{failedRun("ci", responseHead2, 2*time.Hour)}
	forge.reviews[41] = []ForgeReview{changesRequested(7, fakeReviewerLogin, responseHead, 3*time.Hour)}
	forge.reviews[17] = []ForgeReview{changesRequested(9, fakeReviewerLogin, responseHead2, 3*time.Hour)}

	got := runResponseStep(t, forge, binding)
	want := []struct {
		number int
		kind   ResponseDueKind
	}{
		{17, ResponseDueRed}, {17, ResponseDueChangesRequested},
		{41, ResponseDueRed}, {41, ResponseDueChangesRequested},
	}
	if len(got) != len(want) {
		t.Fatalf("got %d answers due, want %d: %+v", len(got), len(want), got)
	}
	for i, w := range want {
		if got[i].Number != w.number || got[i].Due.Kind != w.kind {
			t.Fatalf("answer %d = #%d %s, want #%d %s", i, got[i].Number, got[i].Due.Kind, w.number, w.kind)
		}
	}
}

func TestResponseDeadlineStep_ANonSweptProjectCostsNoForgeCall(t *testing.T) {
	forge, binding := newResponseRig()
	binding.Discovery = DiscoveryWebhook
	forge.checks[responseHead] = []ForgeCheckRun{failedRun("ci", responseHead, 2*time.Hour)}
	if got := runResponseStep(t, forge, binding); len(got) != 0 {
		t.Fatalf("got %+v, want nothing from a project that is not swept", got)
	}
	if got := forge.listOpenPRCalls(); got != 0 {
		t.Fatalf("made %d forge listings, want 0", got)
	}
}

func TestResponseDeadlineStep_ForgeFailuresAreTypedAndNameTheCall(t *testing.T) {
	boom := errors.New("boom")
	for name, tc := range map[string]struct {
		arrange func(*fakeForge)
		wantOp  string
	}{
		"the open listing fails":         {arrange: func(f *fakeForge) { f.listOpenPRsErr = boom }, wantOp: "ListOpenPullRequests"},
		"a head's checks cannot be read": {arrange: func(f *fakeForge) { f.listChecksErr = boom }, wantOp: "ListCheckRuns"},
		"the reviews cannot be read":     {arrange: func(f *fakeForge) { f.listReviewsErr = boom }, wantOp: "ListReviews"},
	} {
		t.Run(name, func(t *testing.T) {
			forge, binding := newResponseRig()
			tc.arrange(forge)
			_, err := ResponseDeadlineStep(context.Background(), testTenant, forge, binding, responseNow, specDeadlines)
			var sweepErr *ReviewSweepError
			if !errors.As(err, &sweepErr) {
				t.Fatalf("want a ReviewSweepError, got %v", err)
			}
			if sweepErr.Op != tc.wantOp {
				t.Fatalf("Op = %q, want %q", sweepErr.Op, tc.wantOp)
			}
			if sweepErr.TenantID != testTenant || sweepErr.ProjectID != binding.ProjectID {
				t.Fatalf("the failure does not name the project: %+v", sweepErr)
			}
			if !errors.Is(err, boom) {
				t.Fatalf("the cause is not reachable: %v", err)
			}
		})
	}
}

func TestResponseDeadlineStep_RefusesAMissingForgeOrBinding(t *testing.T) {
	forge, binding := newResponseRig()
	for name, call := range map[string]func() error{
		"nil forge": func() error {
			_, err := ResponseDeadlineStep(context.Background(), testTenant, nil, binding, responseNow, specDeadlines)
			return err
		},
		"nil binding": func() error {
			_, err := ResponseDeadlineStep(context.Background(), testTenant, forge, nil, responseNow, specDeadlines)
			return err
		},
	} {
		t.Run(name, func(t *testing.T) {
			var invalid *InvalidInputError
			if err := call(); !errors.As(err, &invalid) {
				t.Fatalf("want an InvalidInputError, got %v", err)
			}
		})
	}
}

// TestResponseDeadlineStep_RefusesUnconfiguredDeadlines proves a project
// without configured deadlines is refused before any forge call: a listing
// that would fail is never reached.
func TestResponseDeadlineStep_RefusesUnconfiguredDeadlines(t *testing.T) {
	forge, binding := newResponseRig()
	forge.listOpenPRsErr = errors.New("the forge was called")
	_, err := ResponseDeadlineStep(context.Background(), testTenant, forge, binding, responseNow, ResponseDeadlines{Red: time.Hour, Changes: time.Hour})
	var invalid *InvalidInputError
	if !errors.As(err, &invalid) || invalid.Field != "response_deadlines.changes_defect" {
		t.Fatalf("want an InvalidInputError on response_deadlines.changes_defect, got %v", err)
	}
}

func TestResponseDeadlineStep_ACancelledContextStops(t *testing.T) {
	forge, binding := newResponseRig()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := ResponseDeadlineStep(ctx, testTenant, forge, binding, responseNow, specDeadlines); !errors.Is(err, context.Canceled) {
		t.Fatalf("want context.Canceled, got %v", err)
	}
}
