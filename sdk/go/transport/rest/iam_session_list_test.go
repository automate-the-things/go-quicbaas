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

package rest

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"sync"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/iam"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
)

const (
	selfSessionsRoute = "/api/v1/iam/sessions"
	userSessionsRoute = "/api/v1/tenants/t1/users/u1/sessions"
)

// sessionListAnswer is what a route of sessionListServer answers.
type sessionListAnswer struct {
	status int
	body   string
}

// sessionListServer answers each path as told and records the calls in order.
type sessionListServer struct {
	*httptest.Server
	mu    sync.Mutex
	calls []string
}

func newSessionListServer(t *testing.T, answers map[string]sessionListAnswer) *sessionListServer {
	t.Helper()
	rec := &sessionListServer{}
	rec.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec.mu.Lock()
		rec.calls = append(rec.calls, r.Method+" "+r.URL.RequestURI())
		rec.mu.Unlock()
		answer, ok := answers[r.URL.Path]
		if !ok {
			t.Errorf("unexpected call of %s", r.URL.Path)
			answer.status = http.StatusTeapot
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(answer.status)
		if _, err := io.WriteString(w, answer.body); err != nil {
			t.Errorf("write answer: %v", err)
		}
	}))
	t.Cleanup(rec.Close)
	return rec
}

func (s *sessionListServer) got() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.calls...)
}

const oneSessionBody = `{"sessions":[{"id":"s1","created":"2025-01-15T10:30:00Z",` +
	`"last_active":"2025-01-15T14:22:00Z","expires_at":"2025-01-15T18:30:00Z",` +
	`"mfa_verified":true,"ip_address":"203.0.113.100","user_agent":"ua"}]}`

// TestIAMSessionList_RouteOrder: List asks the route for the caller's own
// sessions, which needs no permission. Only a refusal as forbidden leads to
// the route for a named user, whose answer is then the result.
func TestIAMSessionList_RouteOrder(t *testing.T) {
	const (
		selfCall = "GET " + selfSessionsRoute + "?limit=5&tenant_id=t1&user_id=u1"
		userCall = "GET " + userSessionsRoute + "?limit=5"
	)
	sessions := sessionListAnswer{http.StatusOK, oneSessionBody}
	refused := sessionListAnswer{http.StatusForbidden, `{"error":"refused"}`}

	for _, tc := range []struct {
		name      string
		answers   map[string]sessionListAnswer
		wantCalls []string
		wantCode  errors.ErrorCode
		wantErr   bool
	}{
		{name: "own sessions take one call",
			answers:   map[string]sessionListAnswer{selfSessionsRoute: sessions},
			wantCalls: []string{selfCall}},
		{name: "an administrator lists another user's",
			answers:   map[string]sessionListAnswer{selfSessionsRoute: refused, userSessionsRoute: sessions},
			wantCalls: []string{selfCall, userCall}},
		{name: "refused twice",
			answers:   map[string]sessionListAnswer{selfSessionsRoute: refused, userSessionsRoute: refused},
			wantCalls: []string{selfCall, userCall}, wantErr: true, wantCode: errors.CodeForbidden},
		{name: "the second call's error is returned",
			answers: map[string]sessionListAnswer{selfSessionsRoute: refused,
				userSessionsRoute: {http.StatusNotFound, `{"error":"no user"}`}},
			wantCalls: []string{selfCall, userCall}, wantErr: true, wantCode: errors.CodeNotFound},
		{name: "bad request",
			answers:   map[string]sessionListAnswer{selfSessionsRoute: {http.StatusBadRequest, `{"error":"bad"}`}},
			wantCalls: []string{selfCall}, wantErr: true, wantCode: errors.CodeInvalidInput},
		{name: "unauthorized",
			answers:   map[string]sessionListAnswer{selfSessionsRoute: {http.StatusUnauthorized, `{"error":"no login"}`}},
			wantCalls: []string{selfCall}, wantErr: true, wantCode: errors.CodeUnauthorized},
		{name: "not found",
			answers:   map[string]sessionListAnswer{selfSessionsRoute: {http.StatusNotFound, `{"error":"no route"}`}},
			wantCalls: []string{selfCall}, wantErr: true, wantCode: errors.CodeNotFound},
		{name: "internal error",
			answers:   map[string]sessionListAnswer{selfSessionsRoute: {http.StatusInternalServerError, `{"error":"failed"}`}},
			wantCalls: []string{selfCall}, wantErr: true, wantCode: errors.CodeInternal},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := newSessionListServer(t, tc.answers)
			client := iam.NewSessionClient(newTestTransport(t, srv.Server))

			resp, err := client.List(context.Background(),
				&iam.ListSessionsRequest{TenantID: "t1", UserID: "u1", Limit: 5})

			if calls := srv.got(); !reflect.DeepEqual(calls, tc.wantCalls) {
				t.Errorf("calls: want %v, got %v", tc.wantCalls, calls)
			}
			if tc.wantErr {
				if err == nil || errors.Code(err) != tc.wantCode {
					t.Fatalf("error: want code %v, got %v", tc.wantCode, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if len(resp.Sessions) != 1 || resp.Sessions[0].ID != "s1" || !resp.Sessions[0].MFAVerified {
				t.Errorf("sessions: got %+v", resp.Sessions)
			}
		})
	}
}

// TestIAMSessionList_EscapesTheIdentity: a tenant or a user cannot add a
// query parameter of its own.
func TestIAMSessionList_EscapesTheIdentity(t *testing.T) {
	tenantID, userID := "t 1&user_id=other", "al+ice/b?c#d%2F=é"
	srv := newSessionListServer(t, map[string]sessionListAnswer{
		selfSessionsRoute: {http.StatusOK, `{"sessions":[]}`}})

	_, err := iam.NewSessionClient(newTestTransport(t, srv.Server)).List(context.Background(),
		&iam.ListSessionsRequest{TenantID: tenantID, UserID: userID, Limit: 5})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	calls := srv.got()
	if len(calls) != 1 {
		t.Fatalf("calls: want one, got %v", calls)
	}
	got, err := url.ParseRequestURI(calls[0][len("GET "):])
	if err != nil {
		t.Fatalf("parse %q: %v", calls[0], err)
	}
	want := url.Values{"tenant_id": {tenantID}, "user_id": {userID}, "limit": {"5"}}
	if query := got.Query(); !reflect.DeepEqual(query, want) {
		t.Errorf("query: want %v, got %v", want, query)
	}
}
