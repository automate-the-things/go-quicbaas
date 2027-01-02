// Copyright (c) 2025 Jeremy Hahn
// SPDX-License-Identifier: AGPL-3.0-only

package rest

import (
	"context"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sync"
	"testing"

	qrdbtransport "github.com/jeremyhahn/go-qrdb/sdk/go/transport"

	"github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport"
)

// TestQRDBVectorClient_EveryMethodKeepsTheWire pins the adapter to go-qrdb's
// own vector REST contract: per verb the HTTP method, path, query, request
// body and decoded response, and the platform bearer on every request. A
// server refusal, an empty answer, an answer that is not JSON and a nil
// request are errors on every verb.
func TestQRDBVectorClient_EveryMethodKeepsTheWire(t *testing.T) {
	const token = "t-1670"
	const big = uint64(math.MaxUint64)
	tests := []struct {
		name, method, path, query, body, reply string
		want                                   any
		call                                   func(context.Context, qrdbtransport.VectorClient) (any, error)
		callNil                                func(context.Context, qrdbtransport.VectorClient) error
	}{
		{
			name: "CreateNamespace", method: http.MethodPost, path: "/vector/namespace",
			query: "",
			body:  `{"namespace":"n","dimension":3,"distance_metric":"cosine","index_type":"hnsw","index_config":{"m":"16"}}`,
			reply: `{"namespace":"n","dimension":3,"timestamp":5,"success":true}`,
			want:  &qrdbtransport.CreateNamespaceResponse{Namespace: "n", Dimension: 3, Timestamp: 5, Success: true},
			call: func(ctx context.Context, c qrdbtransport.VectorClient) (any, error) {
				return c.CreateNamespace(ctx, &qrdbtransport.CreateNamespaceRequest{Namespace: "n", Dimension: 3, DistanceMetric: "cosine", IndexType: "hnsw", IndexConfig: map[string]string{"m": "16"}})
			},
			callNil: func(ctx context.Context, c qrdbtransport.VectorClient) error {
				_, err := c.CreateNamespace(ctx, nil)
				return err
			},
		},
		{
			name: "UpdateNamespace", method: http.MethodPost, path: "/vector/namespace/update",
			query: "",
			body:  `{"namespace":"n","dimension":3,"index_config":{"ef_search":"128"},"metadata":{"k":"v"}}`,
			reply: `{"namespace":"n","requires_rebuild":true,"success":true}`,
			want:  &qrdbtransport.UpdateNamespaceResponse{Namespace: "n", RequiresRebuild: true, Success: true},
			call: func(ctx context.Context, c qrdbtransport.VectorClient) (any, error) {
				return c.UpdateNamespace(ctx, &qrdbtransport.UpdateNamespaceRequest{
					Namespace: "n", Dimension: 3, IndexConfig: map[string]string{"ef_search": "128"}, Metadata: map[string]any{"k": "v"},
				})
			},
			callNil: func(ctx context.Context, c qrdbtransport.VectorClient) error {
				_, err := c.UpdateNamespace(ctx, nil)
				return err
			},
		},
		{
			name: "DeleteNamespace", method: http.MethodPost, path: "/vector/namespace/delete",
			query: "",
			body:  `{"namespace":"n","shard_id":2}`,
			reply: `{"success":true,"vectors_deleted":4}`,
			want:  &qrdbtransport.DeleteNamespaceResponse{Success: true, VectorsDeleted: 4},
			call: func(ctx context.Context, c qrdbtransport.VectorClient) (any, error) {
				return c.DeleteNamespace(ctx, &qrdbtransport.DeleteNamespaceRequest{Namespace: "n", ShardID: 2})
			},
			callNil: func(ctx context.Context, c qrdbtransport.VectorClient) error {
				_, err := c.DeleteNamespace(ctx, nil)
				return err
			},
		},
		{
			name: "UpsertVector", method: http.MethodPost, path: "/vector/upsert",
			query: "",
			body:  `{"namespace":"n","id":18446744073709551615,"vector":[1,0.5],"metadata":{"k":"v"}}`,
			reply: `{"id":18446744073709551615,"version":2,"success":true}`,
			want:  &qrdbtransport.UpsertVectorResponse{ID: big, Version: 2, Success: true},
			call: func(ctx context.Context, c qrdbtransport.VectorClient) (any, error) {
				return c.UpsertVector(ctx, &qrdbtransport.UpsertVectorRequest{Namespace: "n", ID: big, Vector: []float32{1, 0.5}, Metadata: map[string]any{"k": "v"}})
			},
			callNil: func(ctx context.Context, c qrdbtransport.VectorClient) error {
				_, err := c.UpsertVector(ctx, nil)
				return err
			},
		},
		{
			name: "DeleteVector", method: http.MethodPost, path: "/vector/delete",
			query: "",
			body:  `{"namespace":"n","id":7}`,
			reply: `{"success":true,"timestamp":9}`,
			want:  &qrdbtransport.DeleteVectorResponse{Success: true, Timestamp: 9},
			call: func(ctx context.Context, c qrdbtransport.VectorClient) (any, error) {
				return c.DeleteVector(ctx, &qrdbtransport.DeleteVectorRequest{Namespace: "n", ID: 7})
			},
			callNil: func(ctx context.Context, c qrdbtransport.VectorClient) error {
				_, err := c.DeleteVector(ctx, nil)
				return err
			},
		},
		{
			name: "BatchUpsert", method: http.MethodPost, path: "/vector/batch/upsert",
			query: "",
			body:  `{"namespace":"n","vectors":[{"id":7,"vector":[1],"version":0,"created_at":0,"updated_at":0}]}`,
			reply: `{"ids":[7],"versions":[1],"success":true,"inserted_count":1}`,
			want:  &qrdbtransport.BatchUpsertResponse{IDs: []uint64{7}, Versions: []uint64{1}, Success: true, InsertedCount: 1},
			call: func(ctx context.Context, c qrdbtransport.VectorClient) (any, error) {
				return c.BatchUpsert(ctx, &qrdbtransport.BatchUpsertRequest{Namespace: "n", Vectors: []*qrdbtransport.VectorData{{ID: 7, Vector: []float32{1}}}})
			},
			callNil: func(ctx context.Context, c qrdbtransport.VectorClient) error {
				_, err := c.BatchUpsert(ctx, nil)
				return err
			},
		},
		{
			name: "BatchDeleteVectors", method: http.MethodPost, path: "/vector/batch/delete",
			query: "",
			body:  `{"namespace":"n","ids":[7,8]}`,
			reply: `{"deleted_count":1,"failed_ids":[8]}`,
			want:  &qrdbtransport.BatchDeleteVectorsResponse{DeletedCount: 1, FailedIDs: []uint64{8}},
			call: func(ctx context.Context, c qrdbtransport.VectorClient) (any, error) {
				return c.BatchDeleteVectors(ctx, &qrdbtransport.BatchDeleteVectorsRequest{Namespace: "n", IDs: []uint64{7, 8}})
			},
			callNil: func(ctx context.Context, c qrdbtransport.VectorClient) error {
				_, err := c.BatchDeleteVectors(ctx, nil)
				return err
			},
		},
		{
			name: "UpdateMetadata", method: http.MethodPost, path: "/vector/metadata",
			query: "",
			body:  `{"namespace":"n","id":7,"metadata":{"k":"v"},"merge_metadata":true,"delete_keys":["old"]}`,
			reply: `{"id":7,"version":3,"success":true}`,
			want:  &qrdbtransport.UpdateVectorMetadataResponse{ID: 7, Version: 3, Success: true},
			call: func(ctx context.Context, c qrdbtransport.VectorClient) (any, error) {
				return c.UpdateMetadata(ctx, &qrdbtransport.UpdateVectorMetadataRequest{Namespace: "n", ID: 7, Metadata: map[string]any{"k": "v"}, MergeMetadata: true, DeleteKeys: []string{"old"}})
			},
			callNil: func(ctx context.Context, c qrdbtransport.VectorClient) error {
				_, err := c.UpdateMetadata(ctx, nil)
				return err
			},
		},
		{
			name: "SearchSimilar", method: http.MethodPost, path: "/vector/search/similar",
			query: "",
			body:  `{"namespace":"n","query_vector":[1],"k":2,"ef_search":64,"include_metadata":true}`,
			reply: `{"results":[{"id":7,"score":0.5,"rank":1}],"query_duration":3}`,
			want:  &qrdbtransport.SearchSimilarResponse{Results: []*qrdbtransport.VectorSearchResult{{ID: 7, Score: 0.5, Rank: 1}}, QueryDuration: 3},
			call: func(ctx context.Context, c qrdbtransport.VectorClient) (any, error) {
				return c.SearchSimilar(ctx, &qrdbtransport.SearchSimilarRequest{Namespace: "n", QueryVector: []float32{1}, K: 2, EfSearch: 64, IncludeMetadata: true})
			},
			callNil: func(ctx context.Context, c qrdbtransport.VectorClient) error {
				_, err := c.SearchSimilar(ctx, nil)
				return err
			},
		},
		{
			name: "SearchByMetadata", method: http.MethodPost, path: "/vector/search/metadata",
			query: "",
			body:  `{"namespace":"n","filters":{"k":"v"},"filter_operator":"AND","limit":5}`,
			reply: `{"results":[{"id":7}],"total_count":1,"next_cursor":"c"}`,
			want:  &qrdbtransport.SearchByMetadataResponse{Results: []*qrdbtransport.VectorData{{ID: 7}}, TotalCount: 1, NextCursor: "c"},
			call: func(ctx context.Context, c qrdbtransport.VectorClient) (any, error) {
				return c.SearchByMetadata(ctx, &qrdbtransport.SearchByMetadataRequest{Namespace: "n", Filters: map[string]any{"k": "v"}, FilterOperator: "AND", Limit: 5})
			},
			callNil: func(ctx context.Context, c qrdbtransport.VectorClient) error {
				_, err := c.SearchByMetadata(ctx, nil)
				return err
			},
		},
		{
			name: "HybridSearch", method: http.MethodPost, path: "/vector/search/hybrid",
			query: "",
			body:  `{"namespace":"n","query_vector":[1],"k":2,"metadata_filter":{"k":"v"},"reranking_algorithm":"rrf"}`,
			reply: `{"results":[{"id":7}],"total_candidates":4,"total_filtered":1}`,
			want:  &qrdbtransport.HybridSearchResponse{Results: []*qrdbtransport.VectorSearchResult{{ID: 7}}, TotalCandidates: 4, TotalFiltered: 1},
			call: func(ctx context.Context, c qrdbtransport.VectorClient) (any, error) {
				return c.HybridSearch(ctx, &qrdbtransport.HybridSearchRequest{Namespace: "n", QueryVector: []float32{1}, K: 2, MetadataFilter: map[string]any{"k": "v"}, RerankingAlgorithm: "rrf"})
			},
			callNil: func(ctx context.Context, c qrdbtransport.VectorClient) error {
				_, err := c.HybridSearch(ctx, nil)
				return err
			},
		},
		{
			name: "SearchByID", method: http.MethodPost, path: "/vector/search/by-id",
			query: "",
			body:  `{"namespace":"n","id":7,"k":2,"exclude_self":true}`,
			reply: `{"source_id":7,"results":[{"id":8}]}`,
			want:  &qrdbtransport.SearchByIDResponse{SourceID: 7, Results: []*qrdbtransport.VectorSearchResult{{ID: 8}}},
			call: func(ctx context.Context, c qrdbtransport.VectorClient) (any, error) {
				return c.SearchByID(ctx, &qrdbtransport.SearchByIDRequest{Namespace: "n", ID: 7, K: 2, ExcludeSelf: true})
			},
			callNil: func(ctx context.Context, c qrdbtransport.VectorClient) error {
				_, err := c.SearchByID(ctx, nil)
				return err
			},
		},
		{
			name: "RebuildIndex", method: http.MethodPost, path: "/vector/index/rebuild",
			query: "",
			body:  `{"namespace":"n","async":true}`,
			reply: `{"job_id":"j","status":"running"}`,
			want:  &qrdbtransport.RebuildIndexResponse{JobID: "j", Status: "running"},
			call: func(ctx context.Context, c qrdbtransport.VectorClient) (any, error) {
				return c.RebuildIndex(ctx, &qrdbtransport.RebuildIndexRequest{Namespace: "n", Async: true})
			},
			callNil: func(ctx context.Context, c qrdbtransport.VectorClient) error {
				_, err := c.RebuildIndex(ctx, nil)
				return err
			},
		},
		{
			name: "CompactNamespace", method: http.MethodPost, path: "/vector/compact",
			query: "",
			body:  `{"namespace":"n","timeout_ms":10}`,
			reply: `{"operation_id":"o","success":true}`,
			want:  &qrdbtransport.CompactNamespaceResponse{OperationID: "o", Success: true},
			call: func(ctx context.Context, c qrdbtransport.VectorClient) (any, error) {
				return c.CompactNamespace(ctx, &qrdbtransport.CompactNamespaceRequest{Namespace: "n", TimeoutMs: 10})
			},
			callNil: func(ctx context.Context, c qrdbtransport.VectorClient) error {
				_, err := c.CompactNamespace(ctx, nil)
				return err
			},
		},
		{
			name: "ListNamespaces", method: http.MethodGet, path: "/vector/namespaces",
			query: "shard_id=2",
			body:  ``,
			reply: `{"namespaces":[{"namespace":"n","dimension":3}],"total_count":1}`,
			want:  &qrdbtransport.ListNamespacesResponse{Namespaces: []*qrdbtransport.NamespaceInfo{{Namespace: "n", Dimension: 3}}, TotalCount: 1},
			call: func(ctx context.Context, c qrdbtransport.VectorClient) (any, error) {
				return c.ListNamespaces(ctx, &qrdbtransport.ListNamespacesRequest{ShardID: 2})
			},
			callNil: func(ctx context.Context, c qrdbtransport.VectorClient) error {
				_, err := c.ListNamespaces(ctx, nil)
				return err
			},
		},
		{
			name: "GetNamespaceInfo", method: http.MethodGet, path: "/vector/namespace/info",
			query: "namespace=a+b",
			body:  ``,
			reply: `{"namespace":"a b","vector_count":2}`,
			want:  &qrdbtransport.GetNamespaceInfoResponse{Namespace: "a b", VectorCount: 2},
			call: func(ctx context.Context, c qrdbtransport.VectorClient) (any, error) {
				return c.GetNamespaceInfo(ctx, &qrdbtransport.GetNamespaceInfoRequest{Namespace: "a b"})
			},
			callNil: func(ctx context.Context, c qrdbtransport.VectorClient) error {
				_, err := c.GetNamespaceInfo(ctx, nil)
				return err
			},
		},
		{
			name: "GetVector", method: http.MethodGet, path: "/vector/get",
			query: "consistency=2&id=18446744073709551615&include_metadata=true&include_vector=true&namespace=n&shard_id=3",
			body:  ``,
			reply: `{"id":18446744073709551615,"vector":[1],"found":true}`,
			want:  &qrdbtransport.GetVectorResponse{ID: big, Vector: []float32{1}, Found: true},
			call: func(ctx context.Context, c qrdbtransport.VectorClient) (any, error) {
				return c.GetVector(ctx, &qrdbtransport.GetVectorRequest{Namespace: "n", ID: big, IncludeVector: true, IncludeMetadata: true, Consistency: 2, ShardID: 3})
			},
			callNil: func(ctx context.Context, c qrdbtransport.VectorClient) error {
				_, err := c.GetVector(ctx, nil)
				return err
			},
		},
		{
			name: "ListVectors", method: http.MethodGet, path: "/vector/list",
			query: "consistency=2&cursor=c&id_prefix=1&include_metadata=true&include_vectors=true&limit=5&namespace=n&shard_id=3",
			body:  ``,
			reply: `{"vectors":[{"id":7}],"next_cursor":"d","total_count":9}`,
			want:  &qrdbtransport.ListVectorsResponse{Vectors: []*qrdbtransport.VectorData{{ID: 7}}, NextCursor: "d", TotalCount: 9},
			call: func(ctx context.Context, c qrdbtransport.VectorClient) (any, error) {
				return c.ListVectors(ctx, &qrdbtransport.ListVectorsRequest{Namespace: "n", Limit: 5, Cursor: "c", IDPrefix: "1", IncludeVectors: true, IncludeMetadata: true, Consistency: 2, ShardID: 3})
			},
			callNil: func(ctx context.Context, c qrdbtransport.VectorClient) error {
				_, err := c.ListVectors(ctx, nil)
				return err
			},
		},
		{
			name: "GetRebuildProgress", method: http.MethodGet, path: "/vector/index/rebuild/progress",
			query: "job_id=j&namespace=n",
			body:  ``,
			reply: `{"job_id":"j","percent_complete":50}`,
			want:  &qrdbtransport.GetRebuildProgressResponse{JobID: "j", PercentComplete: 50},
			call: func(ctx context.Context, c qrdbtransport.VectorClient) (any, error) {
				return c.GetRebuildProgress(ctx, &qrdbtransport.GetRebuildProgressRequest{Namespace: "n", JobID: "j"})
			},
			callNil: func(ctx context.Context, c qrdbtransport.VectorClient) error {
				_, err := c.GetRebuildProgress(ctx, nil)
				return err
			},
		},
		{
			name: "GetIndexStats", method: http.MethodGet, path: "/vector/index/stats",
			query: "namespace=n",
			body:  ``,
			reply: `{"namespace":"n","search_performance":{"total_searches":4}}`,
			want:  &qrdbtransport.GetIndexStatsResponse{Namespace: "n", SearchPerformance: &qrdbtransport.IndexPerformanceMetrics{TotalSearches: 4}},
			call: func(ctx context.Context, c qrdbtransport.VectorClient) (any, error) {
				return c.GetIndexStats(ctx, &qrdbtransport.GetIndexStatsRequest{Namespace: "n"})
			},
			callNil: func(ctx context.Context, c qrdbtransport.VectorClient) error {
				_, err := c.GetIndexStats(ctx, nil)
				return err
			},
		},
		{
			name: "GetCompactionProgress", method: http.MethodGet, path: "/vector/compact/progress",
			query: "namespace=n&operation_id=o&shard_id=3",
			body:  ``,
			reply: `{"operation_id":"o","in_progress":true}`,
			want:  &qrdbtransport.GetCompactionProgressResponse{OperationID: "o", InProgress: true},
			call: func(ctx context.Context, c qrdbtransport.VectorClient) (any, error) {
				return c.GetCompactionProgress(ctx, &qrdbtransport.GetCompactionProgressRequest{Namespace: "n", OperationID: "o", ShardID: 3})
			},
			callNil: func(ctx context.Context, c qrdbtransport.VectorClient) error {
				_, err := c.GetCompactionProgress(ctx, nil)
				return err
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var (
				mu     sync.Mutex
				calls  []tsWireCall
				status = http.StatusOK
				reply  = tt.reply
			)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body, err := io.ReadAll(r.Body)
				if err != nil {
					t.Errorf("read request body: %v", err)
				}
				mu.Lock()
				defer mu.Unlock()
				calls = append(calls, tsWireCall{
					method: r.Method, path: r.URL.EscapedPath(), query: r.URL.RawQuery,
					body: string(body), auth: r.Header.Get("Authorization"),
				})
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(status)
				_, _ = w.Write([]byte(reply))
			}))
			t.Cleanup(srv.Close)
			tr, err := New(&transport.Config{Address: srv.URL, MaxRetries: 0}, WithAuthToken(token), WithInsecurePlaintextCredentials())
			if err != nil {
				t.Fatalf("New: %v", err)
			}
			t.Cleanup(func() { _ = tr.Close() })
			ctx, c := context.Background(), tr.QRDBVector()

			got, err := tt.call(ctx, c)
			if err != nil {
				t.Fatalf("call: %v", err)
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("response: got %#v, want %#v", got, tt.want)
			}
			mu.Lock()
			sent := append([]tsWireCall(nil), calls...)
			mu.Unlock()
			if len(sent) != 1 {
				t.Fatalf("requests: got %d, want 1", len(sent))
			}
			if sent[0].method != tt.method || sent[0].path != tt.path || sent[0].query != tt.query {
				t.Errorf("request: got %s %s ?%s, want %s %s ?%s", sent[0].method, sent[0].path, sent[0].query, tt.method, tt.path, tt.query)
			}
			if sent[0].auth != "Bearer "+token {
				t.Errorf("Authorization: got %q, want the platform bearer", sent[0].auth)
			}
			assertJSONBody(t, sent[0].body, tt.body)

			for _, bad := range []struct {
				name, reply string
				status      int
			}{
				{"refused", `{"error":"no"}`, http.StatusForbidden},
				{"empty", "", http.StatusOK},
				{"not JSON", "<html>", http.StatusOK},
			} {
				mu.Lock()
				status, reply = bad.status, bad.reply
				mu.Unlock()
				if _, err := tt.call(ctx, c); err == nil {
					t.Errorf("%s answer: want an error", bad.name)
				}
			}

			mu.Lock()
			before := len(calls)
			mu.Unlock()
			if err := tt.callNil(ctx, c); !errors.IsInvalidInput(err) {
				t.Errorf("nil request: got %v, want InvalidInput", err)
			}
			mu.Lock()
			defer mu.Unlock()
			if len(calls) != before {
				t.Error("a nil request reached the server")
			}
		})
	}
}
