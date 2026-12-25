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
	"reflect"
	"strconv"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/vector"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
)

// newPagedVectorServer answers the list route as the REST server does: it
// reads limit (default 100, at most 1000) and offset only, and its next token
// is the offset of the next page while a page is full.
func newPagedVectorServer(t *testing.T, count int) *httptest.Server {
	t.Helper()
	type item struct {
		ID string `json:"id"`
	}
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		limit, offset := 100, 0
		if n, err := strconv.Atoi(r.URL.Query().Get("limit")); err == nil && n > 0 {
			limit = min(n, 1000)
		}
		if n, err := strconv.Atoi(r.URL.Query().Get("offset")); err == nil && n >= 0 {
			offset = n
		}
		items := []item{}
		for i := offset + 1; i <= count && len(items) < limit; i++ {
			items = append(items, item{ID: strconv.Itoa(i)})
		}
		next := ""
		if len(items) >= limit {
			next = strconv.Itoa(offset + limit)
		}
		w.Header().Set("Content-Type", "application/json")
		if err := json.NewEncoder(w).Encode(map[string]interface{}{
			"vectors":    items,
			"pagination": map[string]interface{}{"next_page_token": next},
		}); err != nil {
			t.Errorf("encode page: %v", err)
		}
	}))
}

// TestVectorHandler_List_FollowsPages checks that following NextPageToken
// reads every vector once and then ends.
func TestVectorHandler_List_FollowsPages(t *testing.T) {
	const count = 150
	for _, tc := range []struct {
		name     string
		pageSize int32
		pages    int
	}{
		{"page size 60", 60, 3},
		{"default page size", 0, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := newPagedVectorServer(t, count)
			defer server.Close()
			tr := newTestTransport(t, server)
			defer tr.Close()

			seen := make(map[string]struct{}, count)
			token, pages := "", 0
			for {
				if pages == 10 {
					t.Fatalf("the list did not end after %d pages; %d different IDs read", pages, len(seen))
				}
				result, err := tr.Request(context.Background(), "quicbaas.Vector", "List", &vector.ListVectorsRequest{
					Namespace: "docs",
					PageSize:  tc.pageSize,
					PageToken: token,
				})
				if err != nil {
					t.Fatalf("List failed: %v", err)
				}
				pages++
				resp := result.(*vector.ListVectorsResponse)
				for _, v := range resp.Vectors {
					if _, dup := seen[v.ID]; dup {
						t.Errorf("page %d repeats vector %s", pages, v.ID)
					}
					seen[v.ID] = struct{}{}
				}
				token = resp.NextPageToken
				if token == "" {
					break
				}
			}
			if pages != tc.pages {
				t.Errorf("read %d pages, want %d", pages, tc.pages)
			}
			if len(seen) != count {
				t.Errorf("read %d different IDs, want %d", len(seen), count)
			}
		})
	}
}

// TestVectorHandler_List_RefusesBadPageToken checks that a token the server
// did not return is refused before anything is sent.
func TestVectorHandler_List_RefusesBadPageToken(t *testing.T) {
	for _, token := range []string{"abc", "-1", "1&limit=5"} {
		t.Run(token, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				t.Errorf("the server was reached: %s", r.URL)
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"vectors":[],"pagination":{}}`))
			}))
			defer server.Close()
			tr := newTestTransport(t, server)
			defer tr.Close()

			_, err := tr.Request(context.Background(), "quicbaas.Vector", "List", &vector.ListVectorsRequest{
				Namespace: "docs",
				PageToken: token,
			})
			if !errors.IsInvalidInput(err) {
				t.Errorf("page token %q gave %v, want an invalid input error", token, err)
			}
		})
	}
}

// TestVectorHandler_List_ReturnsVectors checks that the include flags reach
// the server and that the values it answers reach the caller.
func TestVectorHandler_List_ReturnsVectors(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		for _, name := range []string{"include_vectors", "include_metadata"} {
			if got := r.URL.Query().Get(name); got != "true" {
				t.Errorf("%s = %q, want true", name, got)
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"vectors":[{"id":"1","vector":[0.5,0.25],"metadata":{"k":"v"}}],"pagination":{}}`))
	}))
	defer server.Close()
	tr := newTestTransport(t, server)
	defer tr.Close()

	result, err := tr.Request(context.Background(), "quicbaas.Vector", "List", &vector.ListVectorsRequest{
		Namespace:       "docs",
		IncludeVectors:  true,
		IncludeMetadata: true,
	})
	if err != nil {
		t.Fatalf("List failed: %v", err)
	}
	resp := result.(*vector.ListVectorsResponse)
	if len(resp.Vectors) != 1 {
		t.Fatalf("got %d vectors, want 1", len(resp.Vectors))
	}
	if got, want := resp.Vectors[0].Vector, []float32{0.5, 0.25}; !reflect.DeepEqual(got, want) {
		t.Errorf("Vector = %v, want %v", got, want)
	}
	if got := resp.Vectors[0].Metadata["k"]; got != "v" {
		t.Errorf("Metadata[k] = %q, want v", got)
	}
}
