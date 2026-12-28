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
	"sync/atomic"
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

// searchCase drives one vector search method against the server's messages.
type searchCase struct {
	name    string
	method  string
	request interface{}
	// filterKey is the body member that holds the filter map; it is empty for
	// a search without filters.
	filterKey string
}

// filteredSearchCases returns both filtered searches with the given filters.
func filteredSearchCases(combine string, filters ...*vector.MetadataFilter) []searchCase {
	return []searchCase{
		{"HybridSearch", "HybridSearch", &vector.HybridSearchRequest{
			Namespace:       "docs",
			QueryVector:     []float32{0.5, 0.25},
			K:               1,
			MetadataFilters: filters,
			FilterOperator:  combine,
		}, "metadata_filters"},
		{"SearchByMetadata", "SearchByMetadata", &vector.SearchByMetadataRequest{
			Namespace:       "docs",
			MetadataFilters: filters,
			FilterOperator:  combine,
		}, "filters"},
	}
}

// checkSearchVector checks the one vector the test server answers.
func checkSearchVector(t *testing.T, v *vector.VectorEntity) {
	t.Helper()
	if v == nil {
		t.Fatal("the result has no vector")
	}
	if v.ID != "v1" || v.Namespace != "docs" {
		t.Errorf("got ID %q in namespace %q, want v1 in docs", v.ID, v.Namespace)
	}
	if want := []float32{0.5, 0.25}; !reflect.DeepEqual(v.Vector, want) {
		t.Errorf("Vector = %v, want %v", v.Vector, want)
	}
	if want := map[string]string{"k": "v"}; !reflect.DeepEqual(v.Metadata, want) {
		t.Errorf("Metadata = %v, want %v", v.Metadata, want)
	}
}

// checkSearchFilters decodes the filter map as the server does.
func checkSearchFilters(t *testing.T, body map[string]json.RawMessage, filterKey string) {
	t.Helper()
	var filters map[string]string
	if err := json.Unmarshal(body[filterKey], &filters); err != nil {
		t.Errorf("%s is not the server's filter map: %v", filterKey, err)
	}
	if want := map[string]string{"k": "v", "lang": "en"}; !reflect.DeepEqual(filters, want) {
		t.Errorf("%s = %v, want %v", filterKey, filters, want)
	}
	if got := string(body["filter_operator"]); got != `"AND"` {
		t.Errorf(`filter_operator = %s, want "AND"`, got)
	}
}

// TestVectorSearch_ServerShapes checks that every search sends the message
// the server reads and returns the flat results the server answers.
func TestVectorSearch_ServerShapes(t *testing.T) {
	cases := append([]searchCase{
		{"SearchSimilar", "SearchSimilar", &vector.SearchSimilarRequest{
			Namespace: "docs", QueryVector: []float32{0.5, 0.25}, K: 1,
		}, ""},
		{"SearchByID", "SearchByID", &vector.SearchByIDRequest{Namespace: "docs", ID: "v1", K: 1}, ""},
	}, filteredSearchCases("AND",
		&vector.MetadataFilter{Key: "k", Operator: vector.FilterOperatorEquals, Value: "v"},
		&vector.MetadataFilter{Key: "lang", Operator: vector.FilterOperatorEquals, Value: "en"},
	)...)
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var body map[string]json.RawMessage
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Errorf("decode request: %v", err)
				}
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"results":[{"id":"v1","vector":[0.5,0.25],"metadata":{"k":"v"},"score":0.9,"rank":1}]}`))
			}))
			defer server.Close()
			tr := newTestTransport(t, server)
			defer tr.Close()

			result, err := tr.Request(context.Background(), "quicbaas.Vector", tc.method, tc.request)
			if err != nil {
				t.Fatalf("%s failed: %v", tc.method, err)
			}
			if tc.filterKey != "" {
				checkSearchFilters(t, body, tc.filterKey)
			}

			var hits []*vector.SearchResult
			switch resp := result.(type) {
			case *vector.SearchSimilarResponse:
				hits = resp.Results
			case *vector.SearchByIDResponse:
				hits = resp.Results
			case *vector.HybridSearchResponse:
				hits = resp.Results
			case *vector.SearchByMetadataResponse:
				if len(resp.Results) != 1 {
					t.Fatalf("got %d results, want 1", len(resp.Results))
				}
				checkSearchVector(t, resp.Results[0])
				return
			default:
				t.Fatalf("unexpected response type %T", result)
			}
			if len(hits) != 1 {
				t.Fatalf("got %d results, want 1", len(hits))
			}
			if hits[0].Score != 0.9 || hits[0].Rank != 1 {
				t.Errorf("Score = %v and Rank = %d, want 0.9 and 1", hits[0].Score, hits[0].Rank)
			}
			checkSearchVector(t, hits[0].Vector)
		})
	}
}

// TestVectorSearch_RefusesFiltersTheServerCannotExpress checks that filters
// the server cannot match as asked are refused before anything is sent.
func TestVectorSearch_RefusesFiltersTheServerCannotExpress(t *testing.T) {
	equals := func(key, value string) *vector.MetadataFilter {
		return &vector.MetadataFilter{Key: key, Operator: vector.FilterOperatorEquals, Value: value}
	}
	for _, tc := range []struct {
		name    string
		combine string
		filters []*vector.MetadataFilter
		sent    bool
	}{
		{"nil filter", "", []*vector.MetadataFilter{nil}, false},
		{"not equals", "", []*vector.MetadataFilter{{Key: "k", Operator: vector.FilterOperatorNotEquals, Value: "v"}}, false},
		{"empty operator", "", []*vector.MetadataFilter{{Key: "k", Value: "v"}}, false},
		{"one key with two values", "", []*vector.MetadataFilter{equals("k", "a"), equals("k", "b")}, false},
		{"OR with two filters", "OR", []*vector.MetadataFilter{equals("k", "v"), equals("lang", "en")}, false},
		{"OR with one filter", "OR", []*vector.MetadataFilter{equals("k", "v")}, true},
	} {
		for _, search := range filteredSearchCases(tc.combine, tc.filters...) {
			t.Run(tc.name+"/"+search.name, func(t *testing.T) {
				// A nil filter must come back as an error, not as a panic.
				defer func() {
					if p := recover(); p != nil {
						t.Errorf("%s panicked: %v", search.method, p)
					}
				}()
				var reached atomic.Bool
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
					reached.Store(true)
					w.Header().Set("Content-Type", "application/json")
					_, _ = w.Write([]byte(`{"results":[]}`))
				}))
				defer server.Close()
				tr := newTestTransport(t, server)
				defer tr.Close()

				_, err := tr.Request(context.Background(), "quicbaas.Vector", search.method, search.request)
				if tc.sent {
					if err != nil {
						t.Errorf("%s failed: %v", search.method, err)
					}
				} else if !errors.IsInvalidInput(err) {
					t.Errorf("%s gave %v, want an invalid input error", search.method, err)
				}
				if reached.Load() != tc.sent {
					t.Errorf("server reached = %t, want %t", reached.Load(), tc.sent)
				}
			})
		}
	}
}
