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
)

// appPagingServer serves a tenant of total clients the way the server's
// ListApps handler does: limit and offset query parameters, default limit
// 100, limit at most 1000, and a reply carrying the window and no total.
type appPagingServer struct {
	total        int
	ignoreWindow bool // always reply with the first 1000 clients
	failFrom     int  // fail every request from this one on; 0 never fails
	requests     atomic.Int32
}

func (s *appPagingServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/api/v1/tenants/t1/apps" {
		http.NotFound(w, r)
		return
	}
	n := int(s.requests.Add(1))
	if s.failFrom > 0 && n >= s.failFrom {
		http.Error(w, `{"error":"boom"}`, http.StatusInternalServerError)
		return
	}
	limit, offset := 100, 0
	if l, err := strconv.Atoi(r.URL.Query().Get("limit")); err == nil && l > 0 && l <= 1000 {
		limit = l
	}
	if o, err := strconv.Atoi(r.URL.Query().Get("offset")); err == nil && o >= 0 {
		offset = o
	}
	if s.ignoreWindow {
		limit, offset = 1000, 0
	}
	apps := []map[string]interface{}{}
	for i := offset; i < s.total && i < offset+limit; i++ {
		apps = append(apps, map[string]interface{}{"client_id": fmt.Sprintf("c-%04d", i), "name": fmt.Sprintf("app-%04d", i)})
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]interface{}{"applications": apps, "apps": apps, "limit": limit, "offset": offset})
}

func (s *appPagingServer) client(t *testing.T) iam.AppClient {
	t.Helper()
	srv := httptest.NewServer(s)
	t.Cleanup(srv.Close)
	return iam.NewAppClient(newTestTransport(t, srv))
}

// requireClientsOnce fails unless resp holds clients c-0000 to c-<total-1>,
// each once, and reports that number as its total.
func requireClientsOnce(t *testing.T, resp *iam.ListAppsResponse, total int) {
	t.Helper()
	if len(resp.Applications) != total {
		t.Fatalf("listed %d clients, want %d", len(resp.Applications), total)
	}
	if resp.TotalCount != total {
		t.Errorf("TotalCount = %d, want %d", resp.TotalCount, total)
	}
	seen := make(map[string]bool, total)
	for _, app := range resp.Applications {
		if seen[app.ClientID] {
			t.Fatalf("client %s listed twice", app.ClientID)
		}
		seen[app.ClientID] = true
	}
	for i := 0; i < total; i++ {
		if id := fmt.Sprintf("c-%04d", i); !seen[id] {
			t.Fatalf("client %s is missing", id)
		}
	}
}

// TestIAMAppList_REST_ReturnsEveryClient checks that List, which has no
// paging parameter, returns the whole list and not the server's first page.
func TestIAMAppList_REST_ReturnsEveryClient(t *testing.T) {
	for _, total := range []int{0, 1, 100, 250, 1000, 2300} {
		t.Run(strconv.Itoa(total), func(t *testing.T) {
			resp, err := (&appPagingServer{total: total}).client(t).List(context.Background(), "t1")
			if err != nil {
				t.Fatalf("List: %v", err)
			}
			requireClientsOnce(t, resp, total)
		})
	}
}

// TestIAMAppList_REST_EndsWhenWindowIgnored checks that a server repeating
// the same full page does not keep List requesting forever.
func TestIAMAppList_REST_EndsWhenWindowIgnored(t *testing.T) {
	srv := &appPagingServer{total: 1000, ignoreWindow: true}
	resp, err := srv.client(t).List(context.Background(), "t1")
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	requireClientsOnce(t, resp, 1000)
	if got := srv.requests.Load(); got != 2 {
		t.Errorf("sent %d requests, want 2", got)
	}
}

// TestIAMAppList_REST_PageErrorReturnsNoList checks that a failure on a later
// page is returned and the clients already read are not passed off as a list.
func TestIAMAppList_REST_PageErrorReturnsNoList(t *testing.T) {
	srv := &appPagingServer{total: 2300, failFrom: 2}
	resp, err := srv.client(t).List(context.Background(), "t1")
	if err == nil {
		t.Fatal("List returned no error for a failed second page")
	}
	if resp != nil {
		t.Errorf("List returned %d clients with the error, want none", len(resp.Applications))
	}
}
