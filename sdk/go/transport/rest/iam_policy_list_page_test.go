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
	"testing"

	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/iam"
)

// policyPagingServer serves a tenant of total policies the way the server's
// ListPolicies handler does: limit and offset query parameters, default
// limit 100, and a reply carrying only the window.
func policyPagingServer(t *testing.T, total int) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/tenants/t1/policies" {
			http.NotFound(w, r)
			return
		}
		limit := 100
		if l, err := strconv.Atoi(r.URL.Query().Get("limit")); err == nil && l > 0 && l <= 1000 {
			limit = l
		}
		offset, _ := strconv.Atoi(r.URL.Query().Get("offset"))
		policies := []map[string]interface{}{}
		for i := offset; i < total && i < offset+limit; i++ {
			policies = append(policies, map[string]interface{}{"name": fmt.Sprintf("p-%03d", i), "effect": "allow"})
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]interface{}{"policies": policies, "limit": limit, "offset": offset})
	}))
	t.Cleanup(srv.Close)
	return srv
}

// TestIAMPolicyList_REST_WalksPages pins review finding 19: the normal SDK
// policy client over REST honours the requested limit and cursor and walks a
// listing larger than one page, every policy once.
func TestIAMPolicyList_REST_WalksPages(t *testing.T) {
	const total = 250
	tr := newTestTransport(t, policyPagingServer(t, total))
	client := iam.NewPolicyClient(tr)

	seen := map[string]bool{}
	cursor := ""
	pages := 0
	for {
		resp, err := client.List(context.Background(), "t1", &iam.ListPoliciesRequest{Limit: 100, Cursor: cursor})
		if err != nil {
			t.Fatalf("List(cursor %q): %v", cursor, err)
		}
		pages++
		if len(resp.Policies) > 100 {
			t.Fatalf("page %d holds %d policies, more than the requested 100", pages, len(resp.Policies))
		}
		for _, p := range resp.Policies {
			if seen[p.Name] {
				t.Fatalf("policy %s listed twice", p.Name)
			}
			seen[p.Name] = true
		}
		if !resp.HasMore {
			break
		}
		if resp.NextCursor == "" {
			t.Fatal("a page with more to come returned no cursor")
		}
		cursor = resp.NextCursor
		if pages > 10 {
			t.Fatal("the listing does not end")
		}
	}
	if pages != 3 || len(seen) != total {
		t.Fatalf("walked %d pages and %d policies, want 3 and %d", pages, len(seen), total)
	}
}
