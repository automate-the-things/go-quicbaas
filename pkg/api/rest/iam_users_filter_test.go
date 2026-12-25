//go:build rest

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
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
)

// TestListUsers_EmailAndUsernameFilter covers the email and username filters of
// the user list: a filter answers the one matching user of the tenant or an
// empty list, and never the unfiltered list.
func TestListUsers_EmailAndUsernameFilter(t *testing.T) {
	_, _, memStorage, handler, cleanup := setupIAMTestServer(t)
	defer cleanup()

	ctx := context.Background()
	require.NoError(t, memStorage.CreateTenant(ctx, &iam.Tenant{ID: "tenant1", Name: "Tenant 1"}))
	require.NoError(t, memStorage.CreateTenant(ctx, &iam.Tenant{ID: "tenant2", Name: "Tenant 2"}))
	for _, u := range []*iam.User{
		{TenantID: "tenant1", Email: "alice@example.com", Username: "alice", Name: "Alice"},
		{TenantID: "tenant1", Email: "bob@example.com", Username: "bob", Name: "Bob"},
		{TenantID: "tenant1", Email: "carol+ops@example.com", Username: "carol", Name: "Carol"},
		{TenantID: "tenant2", Email: "dave@example.com", Username: "dave", Name: "Dave"},
	} {
		require.NoError(t, memStorage.CreateUser(ctx, u))
	}

	list := func(t *testing.T, query url.Values) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "/api/v1/tenants/tenant1/users?"+query.Encode(), nil)
		req = withChiParams(req, map[string]string{"tenant_id": "tenant1"})
		w := httptest.NewRecorder()
		handler.ListUsers(w, req)
		return w
	}

	all := []string{"alice", "bob", "carol"}
	answered := []struct {
		name       string
		query      url.Values
		want       []string
		wantLimit  int
		wantOffset int
	}{
		{"email", url.Values{"email": {"bob@example.com"}}, []string{"bob"}, 100, 0},
		{"email in upper case", url.Values{"email": {"BOB@EXAMPLE.COM"}}, []string{"bob"}, 100, 0},
		{"email with a plus", url.Values{"email": {"carol+ops@example.com"}}, []string{"carol"}, 100, 0},
		{"username", url.Values{"username": {"bob"}}, []string{"bob"}, 100, 0},
		{"absent email", url.Values{"email": {"nobody@example.com"}}, nil, 100, 0},
		{"absent username", url.Values{"username": {"nobody"}}, nil, 100, 0},
		{"email of another tenant", url.Values{"email": {"dave@example.com"}}, nil, 100, 0},
		{"username of another tenant", url.Values{"username": {"dave"}}, nil, 100, 0},
		{"email past the offset", url.Values{"email": {"bob@example.com"}, "offset": {"1"}}, nil, 100, 1},
		{"username past the offset", url.Values{"username": {"bob"}, "offset": {"1"}}, nil, 100, 1},
		{"no filter", url.Values{}, all, 100, 0},
		{"no filter with a limit", url.Values{"limit": {"50"}, "offset": {"0"}}, all, 50, 0},
	}
	for _, tt := range answered {
		t.Run(tt.name, func(t *testing.T) {
			w := list(t, tt.query)
			require.Equal(t, http.StatusOK, w.Code, "body: %s", w.Body.String())

			var resp struct {
				Users  []iam.User `json:"users"`
				Limit  int        `json:"limit"`
				Offset int        `json:"offset"`
			}
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
			var got []string
			for _, u := range resp.Users {
				assert.Equal(t, "tenant1", u.TenantID)
				got = append(got, u.Username)
			}
			assert.ElementsMatch(t, tt.want, got)
			assert.Equal(t, tt.wantLimit, resp.Limit)
			assert.Equal(t, tt.wantOffset, resp.Offset)
			if tt.want == nil {
				assert.Regexp(t, `"users":\s*\[\]`, w.Body.String(), "an empty list, not null")
			}
		})
	}

	refused := []struct {
		name  string
		query url.Values
	}{
		{"empty email", url.Values{"email": {""}}},
		{"empty username", url.Values{"username": {""}}},
		{"email without an at sign", url.Values{"email": {"bob"}}},
		{"both filters", url.Values{"email": {"bob@example.com"}, "username": {"bob"}}},
		{"both filters, one empty", url.Values{"email": {"bob@example.com"}, "username": {""}}},
	}
	for _, tt := range refused {
		t.Run(tt.name, func(t *testing.T) {
			w := list(t, tt.query)
			assert.Equal(t, http.StatusBadRequest, w.Code, "body: %s", w.Body.String())
			assert.NotContains(t, w.Body.String(), `"users"`)
			assert.NotContains(t, w.Body.String(), "@example.com")
		})
	}
}
