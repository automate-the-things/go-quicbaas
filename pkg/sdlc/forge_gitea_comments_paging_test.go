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
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"testing"
	"time"
)

// giteaCommentsHandler serves an issue thread the way Gitea's per-issue comment
// route ACTUALLY behaves, which is the whole point of this file.
//
// MEASURED against Gitea 1.24 on go-luks2#3 (2026-09-14):
//
//	?limit=10  -> 50 comments      ?page=1 -> ids 2328..21565
//	?limit=200 -> 50 comments      ?page=2 -> ids 2328..21565  (identical)
//	?since=<t> -> only comments at or after t
//
// `page` and `limit` belong to the REPO-level /issues/comments route; this one
// has only `since` and `before`, and ignores the other two in silence. A stub
// that honours page would let the old, broken adapter pass.
func giteaCommentsHandler(total int, cap int) func(http.ResponseWriter, *http.Request) {
	base := time.Date(2026, 9, 1, 12, 0, 0, 0, time.UTC)
	return func(w http.ResponseWriter, r *http.Request) {
		var since time.Time
		if raw := r.URL.Query().Get("since"); raw != "" {
			parsed, err := time.Parse(time.RFC3339, raw)
			if err != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			since = parsed
		}
		out := make([]giteaComment, 0, cap)
		for i := 0; i < total; i++ {
			// Whole-second granularity, as Gitea stores it.
			created := base.Add(time.Duration(i) * time.Second)
			if !since.IsZero() && created.Before(since) {
				continue
			}
			out = append(out, giteaComment{
				ID:        int64(1000 + i),
				Body:      "comment " + strconv.Itoa(i),
				User:      &giteaUser{Login: "alice"},
				CreatedAt: created,
			})
			if len(out) == cap {
				break // the server's hard response cap, whatever limit asked for
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(out)
	}
}

// TestListIssueComments_ShortThreadIsOneRequest: the common case must not pay
// for the fix. A thread inside the cap is read in a single call.
func TestListIssueComments_ShortThreadIsOneRequest(t *testing.T) {
	t.Parallel()
	backend, fixture := newGiteaFixture(t)
	fixture.handlers["GET /api/v1/repos/o/r/issues/7/comments"] = giteaCommentsHandler(3, 50)

	got, err := backend.ListIssueComments(context.Background(), RepoRef{Owner: "o", Repo: "r"}, 7)
	if err != nil {
		t.Fatalf("ListIssueComments: %v", err)
	}
	if len(got) != 3 {
		t.Fatalf("read %d, want 3", len(got))
	}
	// TWO REQUESTS, NOT ONE, AND THAT IS THE FLOOR. This route has no
	// end-of-list signal — no page count, no next link, and `limit` is ignored
	// — so the only way to learn a thread has ended is to ask again from the
	// last comment and be told nothing new. One extra request per thread is the
	// price of never truncating a discussion.
	if n := len(fixture.requests); n != 2 {
		t.Errorf("made %d requests for a 3-comment thread, want 2", n)
	}
}

// TestListIssueComments_EmptyThread: no comments is not an error and costs one
// request.
func TestListIssueComments_EmptyThread(t *testing.T) {
	t.Parallel()
	backend, fixture := newGiteaFixture(t)
	fixture.handlers["GET /api/v1/repos/o/r/issues/9/comments"] = giteaCommentsHandler(0, 50)

	got, err := backend.ListIssueComments(context.Background(), RepoRef{Owner: "o", Repo: "r"}, 9)
	if err != nil {
		t.Fatalf("ListIssueComments: %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("read %d comments from an empty thread", len(got))
	}
}

// editableCommentThread builds total comments a second apart, numbered from 1.
// Those whose index is in edited were changed an hour after the newest one was
// created; the others were last changed when they were created.
func editableCommentThread(total int, edited func(i int) bool) []map[string]any {
	base := time.Date(2026, 9, 1, 12, 0, 0, 0, time.UTC)
	afterNewest := base.Add(time.Duration(total)*time.Second + time.Hour)
	out := make([]map[string]any, 0, total)
	for i := 0; i < total; i++ {
		created := base.Add(time.Duration(i) * time.Second)
		updated := created
		if edited(i) {
			updated = afterNewest
		}
		out = append(out, map[string]any{
			"id":         1 + i,
			"body":       "comment " + strconv.Itoa(1+i),
			"user":       map[string]any{"login": "alice"},
			"created_at": created.Format(time.RFC3339),
			"updated_at": updated.Format(time.RFC3339),
		})
	}
	return out
}

// giteaEditedCommentsHandler serves thread, which is in creation order, and
// filters `since` on the UPDATE time as Gitea does: an edited comment comes
// back for a cursor it was created before. A comment with no update time is
// filtered on its creation time. No more than 50 come back at once.
func giteaEditedCommentsHandler(thread []map[string]any) func(http.ResponseWriter, *http.Request) {
	return func(w http.ResponseWriter, r *http.Request) {
		var since time.Time
		if raw := r.URL.Query().Get("since"); raw != "" {
			parsed, err := time.Parse(time.RFC3339, raw)
			if err != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			since = parsed
		}
		out := make([]map[string]any, 0, giteaDefaultPageSize)
		for _, c := range thread {
			stamp, ok := c["updated_at"].(string)
			if !ok {
				stamp, _ = c["created_at"].(string)
			}
			changed, err := time.Parse(time.RFC3339, stamp)
			if err != nil {
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			if !since.IsZero() && changed.Before(since) {
				continue
			}
			out = append(out, c)
			if len(out) == giteaDefaultPageSize {
				break
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(out)
	}
}

// requireWholeThread asserts that got holds comments 1..total, each once and in
// creation order.
func requireWholeThread(t *testing.T, got []ForgeComment, total int) {
	t.Helper()
	if len(got) != total {
		t.Fatalf("read %d comments, want %d", len(got), total)
	}
	for i, c := range got {
		if c.ID != int64(1+i) {
			t.Fatalf("comment at %d has id %d, want %d: each once, in creation order", i, c.ID, 1+i)
		}
	}
}

// TestListIssueComments_EditedOlderCommentIsNotAnIgnoredCursor: an edited
// comment comes back for a cursor it was created before, and that is a correct
// answer from the server.
func TestListIssueComments_EditedOlderCommentIsNotAnIgnoredCursor(t *testing.T) {
	t.Parallel()
	backend, fixture := newGiteaFixture(t)
	fixture.handlers["GET /api/v1/repos/o/r/issues/7/comments"] = giteaEditedCommentsHandler(
		editableCommentThread(2, func(i int) bool { return i == 0 }))

	got, err := backend.ListIssueComments(context.Background(), RepoRef{Owner: "o", Repo: "r"}, 7)
	if err != nil {
		t.Fatalf("ListIssueComments: %v", err)
	}
	requireWholeThread(t, got, 2)
}

// TestListIssueComments_EditedCommentInALongThread: the edited comment comes
// back in every later page and does not end the list early.
func TestListIssueComments_EditedCommentInALongThread(t *testing.T) {
	t.Parallel()
	const total = giteaDefaultPageSize + 10
	backend, fixture := newGiteaFixture(t)
	fixture.handlers["GET /api/v1/repos/o/r/issues/7/comments"] = giteaEditedCommentsHandler(
		editableCommentThread(total, func(i int) bool { return i == 2 }))

	got, err := backend.ListIssueComments(context.Background(), RepoRef{Owner: "o", Repo: "r"}, 7)
	if err != nil {
		t.Fatalf("ListIssueComments: %v", err)
	}
	requireWholeThread(t, got, total)
}

// TestListIssueComments_AFullPageOfEditedCommentsIsAFault: fifty edited
// comments fill every later page, so the ten after them are never seen. The
// list must be refused, not returned short.
func TestListIssueComments_AFullPageOfEditedCommentsIsAFault(t *testing.T) {
	t.Parallel()
	const total = giteaDefaultPageSize + 10
	backend, fixture := newGiteaFixture(t)
	fixture.handlers["GET /api/v1/repos/o/r/issues/7/comments"] = giteaEditedCommentsHandler(
		editableCommentThread(total, func(i int) bool { return i < giteaDefaultPageSize }))

	got, err := backend.ListIssueComments(context.Background(), RepoRef{Owner: "o", Repo: "r"}, 7)
	if !errors.Is(err, ErrBackend) {
		t.Fatalf("error = %v, want ErrBackend", err)
	}
	if got != nil {
		t.Errorf("read %d comments beside the error, want none", len(got))
	}
}
