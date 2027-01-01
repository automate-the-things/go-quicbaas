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

package rest

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/iam"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
)

// lookupUser is one user of the lookup test server.
type lookupUser struct {
	ID       string `json:"id"`
	Email    string `json:"email"`
	Username string `json:"username"`
	TenantID string `json:"tenant_id"`
}

// userLookupServer answers the user list in the server's shape and keeps the
// last query it received.
type userLookupServer struct {
	users         []lookupUser
	ignoreFilters bool // an older server, which answers every user
	omitUsers     bool // a reply without a users list
	gotQuery      url.Values
}

func (s *userLookupServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet || r.URL.Path != "/api/v1/tenants/t1/users" {
		http.NotFound(w, r)
		return
	}
	query := r.URL.Query()
	s.gotQuery = query
	reply := map[string]interface{}{"limit": 100, "offset": 0}
	if !s.omitUsers {
		users := []lookupUser{}
		for _, u := range s.users {
			if !s.ignoreFilters {
				if query.Has("email") && !strings.EqualFold(u.Email, query.Get("email")) {
					continue
				}
				if query.Has("username") && u.Username != query.Get("username") {
					continue
				}
			}
			users = append(users, u)
		}
		reply["users"] = users
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(reply)
}

// TestUserLookup_RealListReply looks a user up by email and by username against
// the server's list reply: the matching user comes back, or an error does, and
// never another user or an empty one.
func TestUserLookup_RealListReply(t *testing.T) {
	const byEmail, byUsername = "email", "username"
	users := []lookupUser{
		{ID: "11", Email: "alice@example.com", Username: "alice", TenantID: "t1"},
		{ID: "12", Email: "bob@example.com", Username: "bob", TenantID: "t1"},
		{ID: "13", Email: "carol+ops@example.com", Username: "carol+a&b c", TenantID: "t1"},
	}
	isNotFound := errors.IsNotFound
	isOther := func(err error) bool { return err != nil && !errors.IsNotFound(err) }

	tests := []struct {
		name      string
		server    userLookupServer
		by        string
		value     string
		wantQuery string // the value the server receives; empty means value
		wantID    string
		wantErr   func(error) bool
	}{
		{name: "present email", by: byEmail, value: "bob@example.com", wantID: "12"},
		{name: "present username", by: byUsername, value: "bob", wantID: "12"},
		{name: "email in another case", by: byEmail, value: "Bob@Example.COM", wantID: "12"},
		{name: "email with spaces around it", by: byEmail, value: " bob@example.com ", wantQuery: "bob@example.com", wantID: "12"},
		{name: "email with a plus", by: byEmail, value: "carol+ops@example.com", wantID: "13"},
		{name: "username with reserved characters", by: byUsername, value: "carol+a&b c", wantID: "13"},
		{name: "absent email", by: byEmail, value: "nobody@example.com", wantErr: isNotFound},
		{name: "absent username", by: byUsername, value: "nobody", wantErr: isNotFound},
		{name: "username in another case, filter ignored", server: userLookupServer{ignoreFilters: true},
			by: byUsername, value: "BOB", wantErr: isOther},
		{name: "email, filter ignored, other users", server: userLookupServer{ignoreFilters: true},
			by: byEmail, value: "nobody@example.com", wantErr: isOther},
		{name: "username, filter ignored, other users", server: userLookupServer{ignoreFilters: true},
			by: byUsername, value: "nobody", wantErr: isOther},
		{name: "email, filter ignored, user is second", server: userLookupServer{ignoreFilters: true},
			by: byEmail, value: "bob@example.com", wantID: "12"},
		{name: "username, filter ignored, user is second", server: userLookupServer{ignoreFilters: true},
			by: byUsername, value: "bob", wantID: "12"},
		{name: "email, reply without users", server: userLookupServer{omitUsers: true},
			by: byEmail, value: "bob@example.com", wantErr: isOther},
		{name: "username, reply without users", server: userLookupServer{omitUsers: true},
			by: byUsername, value: "bob", wantErr: isOther},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			handler := tt.server
			handler.users = users
			server := httptest.NewServer(&handler)
			defer server.Close()
			client := iam.NewUserClient(newTestTransport(t, server))

			var user *iam.User
			var err error
			if tt.by == byEmail {
				user, err = client.GetByEmail(context.Background(), "t1", tt.value)
			} else {
				user, err = client.FindByUsername(context.Background(), "t1", tt.value)
			}

			wantQuery := tt.wantQuery
			if wantQuery == "" {
				wantQuery = tt.value
			}
			if got := handler.gotQuery[tt.by]; len(got) != 1 || got[0] != wantQuery {
				t.Errorf("the server received %s = %q, want %q", tt.by, got, wantQuery)
			}
			if tt.wantErr != nil {
				if !tt.wantErr(err) || user != nil {
					t.Fatalf("lookup = %+v, %v, want no user and the error of this case", user, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("lookup: %v", err)
			}
			if user == nil || user.ID != tt.wantID {
				t.Fatalf("user = %+v, want id %s", user, tt.wantID)
			}
		})
	}
}
