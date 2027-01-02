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
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync/atomic"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/iam"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport"
)

// iamListHandler serves total users, roles and tenants the way the server's
// list handlers do: limit and offset query parameters, a default limit of 100
// that also replaces one over 1000, and a reply with only the window. It
// counts the requests it answers.
func iamListHandler(total int, requests *atomic.Int32) http.Handler {
	keys := map[string]string{
		"/api/v1/tenants/t1/users": "users",
		"/api/v1/tenants/t1/roles": "roles",
		"/api/v1/tenants":          "tenants",
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		key, ok := keys[r.URL.Path]
		if !ok || r.Method != http.MethodGet {
			http.NotFound(w, r)
			return
		}
		limit := 100
		if l, err := strconv.Atoi(r.URL.Query().Get("limit")); err == nil && l > 0 && l <= 1000 {
			limit = l
		}
		offset := 0
		if o, err := strconv.Atoi(r.URL.Query().Get("offset")); err == nil && o >= 0 {
			offset = o
		}
		entries := []map[string]interface{}{}
		for i := offset; i < total && i < offset+limit; i++ {
			id := fmt.Sprintf("e-%03d", i)
			entries = append(entries, map[string]interface{}{"id": id, "name": id})
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]interface{}{key: entries, "limit": limit, "offset": offset})
	})
}

// iamPagedLists names the three lists and reads one page of each through its
// SDK client, returning the page's ids.
var iamPagedLists = []struct {
	name string
	list func(tr transport.Transport, pageSize int, token string) ([]string, iam.PaginationInfo, error)
}{
	{"users", func(tr transport.Transport, pageSize int, token string) ([]string, iam.PaginationInfo, error) {
		resp, err := iam.NewUserClient(tr).List(context.Background(), "t1", &iam.ListUsersRequest{PageSize: pageSize, PageToken: token})
		if err != nil {
			return nil, iam.PaginationInfo{}, err
		}
		ids := make([]string, 0, len(resp.Users))
		for _, u := range resp.Users {
			ids = append(ids, u.ID)
		}
		return ids, resp.Pagination, nil
	}},
	{"roles", func(tr transport.Transport, pageSize int, token string) ([]string, iam.PaginationInfo, error) {
		resp, err := iam.NewRoleClient(tr).List(context.Background(), "t1", &iam.ListRolesRequest{PageSize: pageSize, PageToken: token})
		if err != nil {
			return nil, iam.PaginationInfo{}, err
		}
		ids := make([]string, 0, len(resp.Roles))
		for _, r := range resp.Roles {
			ids = append(ids, r.ID)
		}
		return ids, resp.Pagination, nil
	}},
	{"tenants", func(tr transport.Transport, pageSize int, token string) ([]string, iam.PaginationInfo, error) {
		resp, err := iam.NewTenantClient(tr).List(context.Background(), &iam.ListTenantsRequest{PageSize: pageSize, PageToken: token})
		if err != nil {
			return nil, iam.PaginationInfo{}, err
		}
		ids := make([]string, 0, len(resp.Tenants))
		for _, tn := range resp.Tenants {
			ids = append(ids, tn.ID)
		}
		return ids, resp.Pagination, nil
	}},
}

// walkIAMList follows NextPageToken from the first page to the last and checks
// that wantPages pages hold each of the total entries once.
func walkIAMList(t *testing.T, list func(token string) ([]string, iam.PaginationInfo, error), pageSize, total, wantPages int) {
	t.Helper()
	const maxCalls = 10
	seen := map[string]bool{}
	token := ""
	pages := 0
	for {
		if pages == maxCalls {
			t.Fatalf("the list does not end after %d calls", maxCalls)
		}
		ids, pagination, err := list(token)
		if err != nil {
			t.Fatalf("List(token %q): %v", token, err)
		}
		pages++
		if len(ids) > pageSize {
			t.Fatalf("page %d holds %d entries, more than the requested %d", pages, len(ids), pageSize)
		}
		for _, id := range ids {
			if seen[id] {
				t.Fatalf("%s listed twice", id)
			}
			seen[id] = true
		}
		if pagination.PageSize != pageSize {
			t.Errorf("page %d: PageSize = %d, want %d", pages, pagination.PageSize, pageSize)
		}
		if want := pages < wantPages; pagination.HasMore != want {
			t.Errorf("page %d: HasMore = %v, want %v", pages, pagination.HasMore, want)
		}
		if pagination.NextPageToken == "" {
			break
		}
		token = pagination.NextPageToken
	}
	if pages != wantPages || len(seen) != total {
		t.Fatalf("walked %d pages and %d entries, want %d and %d", pages, len(seen), wantPages, total)
	}
	for i := 0; i < total; i++ {
		if id := fmt.Sprintf("e-%03d", i); !seen[id] {
			t.Fatalf("%s is missing from the walk", id)
		}
	}
}

// newIAMListTransport returns a REST transport to a server of total users,
// roles and tenants, and the count of the requests the server sees.
func newIAMListTransport(t *testing.T, total int) (*Transport, *atomic.Int32) {
	t.Helper()
	requests := &atomic.Int32{}
	srv := httptest.NewServer(iamListHandler(total, requests))
	t.Cleanup(srv.Close)
	return newTestTransport(t, srv), requests
}

// TestIAMList_REST_WalksEveryPage pins #2335: a user, role or tenant list
// longer than one page is walked to its end, every entry once.
func TestIAMList_REST_WalksEveryPage(t *testing.T) {
	for _, tt := range iamPagedLists {
		t.Run(tt.name, func(t *testing.T) {
			tr, _ := newIAMListTransport(t, 250)
			walkIAMList(t, func(token string) ([]string, iam.PaginationInfo, error) {
				return tt.list(tr, 100, token)
			}, 100, 250, 3)
		})
	}
}

// TestIAMList_REST_ExactPageHasNoNext covers a list that ends with its page:
// the page names no next one.
func TestIAMList_REST_ExactPageHasNoNext(t *testing.T) {
	for _, tt := range iamPagedLists {
		t.Run(tt.name, func(t *testing.T) {
			tr, _ := newIAMListTransport(t, 100)
			ids, pagination, err := tt.list(tr, 100, "")
			if err != nil {
				t.Fatalf("List: %v", err)
			}
			if len(ids) != 100 {
				t.Fatalf("listed %d entries, want 100", len(ids))
			}
			if pagination.NextPageToken != "" || pagination.HasMore {
				t.Fatalf("pagination = %+v, want no next page", pagination)
			}
		})
	}
}

// TestIAMList_REST_RejectsBadToken covers a malformed token: the list is
// refused before any request is sent.
func TestIAMList_REST_RejectsBadToken(t *testing.T) {
	for _, tt := range iamPagedLists {
		t.Run(tt.name, func(t *testing.T) {
			tr, requests := newIAMListTransport(t, 5)
			if _, _, err := tt.list(tr, 2, "x"); !errors.IsInvalidInput(err) {
				t.Fatalf("error = %v, want an invalid input error", err)
			}
			if n := requests.Load(); n != 0 {
				t.Fatalf("the server saw %d requests, want none", n)
			}
		})
	}
}

// TestIAMTenantList_REST_KeepsTheProvisioningState covers an unfinished tenant
// in the server's reply: its state reaches the client, and a finished tenant
// has none.
func TestIAMTenantList_REST_KeepsTheProvisioningState(t *testing.T) {
	rec := newIAMRecorder(t)
	rec.respBody = `{"tenants":[{"id":"t1","provisioning":{"state":"rolling-back"}},{"id":"t2"}]}`

	resp, err := iam.NewTenantClient(newTestTransport(t, rec.server)).List(context.Background(), &iam.ListTenantsRequest{})
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(resp.Tenants) != 2 {
		t.Fatalf("listed %d tenants, want 2", len(resp.Tenants))
	}
	if got := resp.Tenants[0].Provisioning; got == nil || got.State != iam.TenantProvisioningRollingBack {
		t.Errorf("provisioning of t1 = %+v, want state %q", got, iam.TenantProvisioningRollingBack)
	}
	if got := resp.Tenants[1].Provisioning; got != nil {
		t.Errorf("provisioning of t2 = %+v, want nil", got)
	}
}
