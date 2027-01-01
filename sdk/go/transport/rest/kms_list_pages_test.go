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
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/service"
)

// newKMSListPagesServer serves two pages of keys: the first without a cursor,
// the second with one. It stores the raw query of the last request in rawQuery.
func newKMSListPagesServer(t *testing.T, rawQuery *string) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/api/v1/kms/keys" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		}
		*rawQuery = r.URL.RawQuery
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Query().Get("cursor") == "" {
			_, _ = w.Write([]byte(`{"keys":[{"key_id":"app/key a&b","version":1}],"next_cursor":"app/key a&b","has_more":true,"total_count":2}`))
			return
		}
		_, _ = w.Write([]byte(`{"keys":[{"key_id":"app/key-c","version":1}],"has_more":false,"total_count":2}`))
	}))
	t.Cleanup(server.Close)
	return server
}

func listKMSPage(t *testing.T, tr *Transport, req interface{}) *service.ListKeysResponse {
	t.Helper()
	resp, err := tr.Request(context.Background(), "KMS", "ListKeys", req)
	if err != nil {
		t.Fatalf("list keys: %v", err)
	}
	page, ok := resp.(*service.ListKeysResponse)
	if !ok {
		t.Fatalf("unexpected response type %T", resp)
	}
	return page
}

func TestKMSListKeys_SendsPageRequest(t *testing.T) {
	tests := []struct {
		name string
		req  interface{}
		want url.Values
	}{
		{
			"limit, cursor and prefix",
			&service.ListKeysRequest{Limit: 2, Cursor: "app/key a&b=1+2%", Filter: map[string]string{"prefix": "app/"}},
			url.Values{"limit": {"2"}, "cursor": {"app/key a&b=1+2%"}, "prefix": {"app/"}},
		},
		{"limit above the server's maximum", &service.ListKeysRequest{Limit: 5000}, url.Values{"limit": {"1000"}}},
		{"empty request", &service.ListKeysRequest{}, url.Values{}},
		{"nil request", (*service.ListKeysRequest)(nil), url.Values{}},
		{"other request type", &kmsKeyIDReq{}, url.Values{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var rawQuery string
			tr := newTestTransport(t, newKMSListPagesServer(t, &rawQuery))

			listKMSPage(t, tr, tt.req)

			got, err := url.ParseQuery(rawQuery)
			if err != nil {
				t.Fatalf("query %q: %v", rawQuery, err)
			}
			if got.Encode() != tt.want.Encode() {
				t.Errorf("query = %q, want %q", got.Encode(), tt.want.Encode())
			}
		})
	}
}

func TestKMSListKeys_FollowsCursor(t *testing.T) {
	var rawQuery string
	tr := newTestTransport(t, newKMSListPagesServer(t, &rawQuery))

	first := listKMSPage(t, tr, &service.ListKeysRequest{Limit: 1})
	if !first.HasMore || first.NextCursor != "app/key a&b" {
		t.Fatalf("first page: has more %v, cursor %q", first.HasMore, first.NextCursor)
	}

	second := listKMSPage(t, tr, &service.ListKeysRequest{Limit: 1, Cursor: first.NextCursor})
	if len(second.Keys) != 1 || second.Keys[0].KeyID != "app/key-c" {
		t.Errorf("second page keys: %+v", second.Keys)
	}
	if second.HasMore || second.NextCursor != "" {
		t.Errorf("last page: has more %v, cursor %q", second.HasMore, second.NextCursor)
	}
}
