// Copyright (c) 2025 Jeremy Hahn
// SPDX-License-Identifier: AGPL-3.0-only

package mcp

import (
	"context"
	"math"
	"reflect"
	"strings"
	"testing"
	"time"

	qrdbservice "github.com/jeremyhahn/go-qrdb/pkg/service"
	qrdbtransport "github.com/jeremyhahn/go-qrdb/sdk/go/transport"

	"github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport"
)

// newQVecClient returns the vector client of a transport that authenticates to
// url with token.
func newQVecClient(t *testing.T, url, token string) qrdbtransport.VectorClient {
	t.Helper()
	tr, err := New(&transport.Config{Address: url, Timeout: 5 * time.Second}, WithAuthToken(token), WithInsecurePlaintextCredentials())
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() { _ = tr.Close() })
	return tr.QRDBVector()
}

// TestMCPQRDBVectorClientRoundTripsWithBearer drives every vector verb over
// MCP: the tool called, its arguments, the transport's token on the call, and
// the answer decoded from go-qrdb's own service type, which is what its server
// encodes. An answer that is not JSON and a nil request are errors.
func TestMCPQRDBVectorClientRoundTripsWithBearer(t *testing.T) {
	const token = "mcp-tok-1670"
	const big = uint64(math.MaxUint64)
	tests := []struct {
		name, tool string
		args       map[string]any
		reply      any
		want       any
		call       func(context.Context, qrdbtransport.VectorClient) (any, error)
		callNil    func(context.Context, qrdbtransport.VectorClient) error
	}{
		{
			name: "CreateNamespace", tool: "qrdb_vector_create_namespace",
			args:  map[string]any{"namespace": "n", "dimension": 3.0, "distance_metric": "cosine", "index_type": "hnsw", "index_config": `{"m":"16"}`, "shard_id": 2.0},
			reply: qrdbservice.CreateNamespaceResponse{Namespace: "n", Dimension: 3, Timestamp: 5, Success: true},
			want:  &qrdbtransport.CreateNamespaceResponse{Namespace: "n", Dimension: 3, Timestamp: 5, Success: true},
			call: func(ctx context.Context, c qrdbtransport.VectorClient) (any, error) {
				return c.CreateNamespace(ctx, &qrdbtransport.CreateNamespaceRequest{Namespace: "n", Dimension: 3, DistanceMetric: "cosine", IndexType: "hnsw", IndexConfig: map[string]string{"m": "16"}, ShardID: 2})
			},
			callNil: func(ctx context.Context, c qrdbtransport.VectorClient) error {
				_, err := c.CreateNamespace(ctx, nil)
				return err
			},
		},
		{
			name: "UpdateNamespace", tool: "qrdb_vector_update_namespace",
			args: map[string]any{
				"namespace": "n", "dimension": float64(3), "index_config": `{"ef_search":"128"}`, "metadata": `{"k":"v"}`,
			},
			reply: qrdbservice.UpdateNamespaceResponse{Namespace: "n", RequiresRebuild: true, Success: true},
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
			name: "DeleteNamespace", tool: "qrdb_vector_delete_namespace",
			args:  map[string]any{"namespace": "n"},
			reply: qrdbservice.DeleteNamespaceResponse{Success: true, VectorsDeleted: 4},
			want:  &qrdbtransport.DeleteNamespaceResponse{Success: true, VectorsDeleted: 4},
			call: func(ctx context.Context, c qrdbtransport.VectorClient) (any, error) {
				return c.DeleteNamespace(ctx, &qrdbtransport.DeleteNamespaceRequest{Namespace: "n"})
			},
			callNil: func(ctx context.Context, c qrdbtransport.VectorClient) error {
				_, err := c.DeleteNamespace(ctx, nil)
				return err
			},
		},
		{
			name: "ListNamespaces", tool: "qrdb_vector_list_namespaces",
			args:  map[string]any{},
			reply: qrdbservice.ListNamespacesResponse{Namespaces: []*qrdbservice.NamespaceInfo{{Namespace: "n", VectorCount: 2}}, TotalCount: 1},
			want:  &qrdbtransport.ListNamespacesResponse{Namespaces: []*qrdbtransport.NamespaceInfo{{Namespace: "n", VectorCount: 2}}, TotalCount: 1},
			call: func(ctx context.Context, c qrdbtransport.VectorClient) (any, error) {
				return c.ListNamespaces(ctx, &qrdbtransport.ListNamespacesRequest{})
			},
			callNil: func(ctx context.Context, c qrdbtransport.VectorClient) error {
				_, err := c.ListNamespaces(ctx, nil)
				return err
			},
		},
		{
			name: "GetNamespaceInfo", tool: "qrdb_vector_get_namespace_info",
			args:  map[string]any{"namespace": "n"},
			reply: qrdbservice.GetNamespaceInfoResponse{Namespace: "n", DistanceMetric: "cosine", IndexType: "hnsw"},
			want:  &qrdbtransport.GetNamespaceInfoResponse{Namespace: "n", DistanceMetric: "cosine", IndexType: "hnsw"},
			call: func(ctx context.Context, c qrdbtransport.VectorClient) (any, error) {
				return c.GetNamespaceInfo(ctx, &qrdbtransport.GetNamespaceInfoRequest{Namespace: "n"})
			},
			callNil: func(ctx context.Context, c qrdbtransport.VectorClient) error {
				_, err := c.GetNamespaceInfo(ctx, nil)
				return err
			},
		},
		{
			name: "UpsertVector", tool: "qrdb_vector_upsert",
			args:  map[string]any{"namespace": "n", "id": 7.0, "vector": "[1,0.5]", "metadata": `{"k":"v"}`},
			reply: qrdbservice.UpsertVectorResponse{ID: 7, Version: 2, Success: true},
			want:  &qrdbtransport.UpsertVectorResponse{ID: 7, Version: 2, Success: true},
			call: func(ctx context.Context, c qrdbtransport.VectorClient) (any, error) {
				return c.UpsertVector(ctx, &qrdbtransport.UpsertVectorRequest{Namespace: "n", ID: 7, Vector: []float32{1, 0.5}, Metadata: map[string]any{"k": "v"}})
			},
			callNil: func(ctx context.Context, c qrdbtransport.VectorClient) error {
				_, err := c.UpsertVector(ctx, nil)
				return err
			},
		},
		{
			name: "GetVector", tool: "qrdb_vector_get",
			args:  map[string]any{"namespace": "n", "id": 7.0, "consistency": "eventual"},
			reply: qrdbservice.GetVectorResponse{ID: 7, Vector: []float32{1}, CreatedAt: 3, Found: true},
			want:  &qrdbtransport.GetVectorResponse{ID: 7, Vector: []float32{1}, CreatedAt: 3, Found: true},
			call: func(ctx context.Context, c qrdbtransport.VectorClient) (any, error) {
				return c.GetVector(ctx, &qrdbtransport.GetVectorRequest{Namespace: "n", ID: 7, IncludeVector: true, Consistency: 2})
			},
			callNil: func(ctx context.Context, c qrdbtransport.VectorClient) error {
				_, err := c.GetVector(ctx, nil)
				return err
			},
		},
		{
			name: "DeleteVector", tool: "qrdb_vector_delete",
			args:  map[string]any{"namespace": "n", "id": 7.0},
			reply: qrdbservice.DeleteVectorResponse{Success: true, Timestamp: 9},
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
			name: "BatchUpsert", tool: "qrdb_vector_batch_upsert",
			args:  map[string]any{"namespace": "n", "vectors": `[{"id":18446744073709551615,"vector":[1]}]`},
			reply: qrdbservice.BatchUpsertResponse{IDs: []uint64{big}, Versions: []uint64{1}, InsertedCount: 1},
			want:  &qrdbtransport.BatchUpsertResponse{IDs: []uint64{big}, Versions: []uint64{1}, InsertedCount: 1},
			call: func(ctx context.Context, c qrdbtransport.VectorClient) (any, error) {
				return c.BatchUpsert(ctx, &qrdbtransport.BatchUpsertRequest{Namespace: "n", Vectors: []*qrdbtransport.VectorData{{ID: big, Vector: []float32{1}}}})
			},
			callNil: func(ctx context.Context, c qrdbtransport.VectorClient) error {
				_, err := c.BatchUpsert(ctx, nil)
				return err
			},
		},
		{
			name: "BatchDeleteVectors", tool: "qrdb_vector_batch_delete",
			args:  map[string]any{"namespace": "n", "ids": "[7,18446744073709551615]"},
			reply: qrdbservice.BatchDeleteVectorsResponse{DeletedCount: 1, FailedIDs: []uint64{big}},
			want:  &qrdbtransport.BatchDeleteVectorsResponse{DeletedCount: 1, FailedIDs: []uint64{big}},
			call: func(ctx context.Context, c qrdbtransport.VectorClient) (any, error) {
				return c.BatchDeleteVectors(ctx, &qrdbtransport.BatchDeleteVectorsRequest{Namespace: "n", IDs: []uint64{7, big}})
			},
			callNil: func(ctx context.Context, c qrdbtransport.VectorClient) error {
				_, err := c.BatchDeleteVectors(ctx, nil)
				return err
			},
		},
		{
			name: "ListVectors", tool: "qrdb_vector_list",
			args:  map[string]any{"namespace": "n", "limit": 5.0, "cursor": "c"},
			reply: qrdbservice.ListVectorsResponse{Vectors: []*qrdbservice.VectorData{{ID: big, UpdatedAt: 4}}, NextCursor: "d", TotalCount: 9},
			want:  &qrdbtransport.ListVectorsResponse{Vectors: []*qrdbtransport.VectorData{{ID: big, UpdatedAt: 4}}, NextCursor: "d", TotalCount: 9},
			call: func(ctx context.Context, c qrdbtransport.VectorClient) (any, error) {
				return c.ListVectors(ctx, &qrdbtransport.ListVectorsRequest{Namespace: "n", Limit: 5, Cursor: "c"})
			},
			callNil: func(ctx context.Context, c qrdbtransport.VectorClient) error {
				_, err := c.ListVectors(ctx, nil)
				return err
			},
		},
		{
			name: "UpdateMetadata", tool: "qrdb_vector_update_metadata",
			args:  map[string]any{"namespace": "n", "id": 7.0, "metadata": `{"k":"v"}`},
			reply: qrdbservice.UpdateVectorMetadataResponse{ID: 7, Version: 3, Success: true},
			want:  &qrdbtransport.UpdateVectorMetadataResponse{ID: 7, Version: 3, Success: true},
			call: func(ctx context.Context, c qrdbtransport.VectorClient) (any, error) {
				return c.UpdateMetadata(ctx, &qrdbtransport.UpdateVectorMetadataRequest{Namespace: "n", ID: 7, Metadata: map[string]any{"k": "v"}})
			},
			callNil: func(ctx context.Context, c qrdbtransport.VectorClient) error {
				_, err := c.UpdateMetadata(ctx, nil)
				return err
			},
		},
		{
			name: "SearchSimilar", tool: "qrdb_vector_search_similar",
			args:  map[string]any{"namespace": "n", "vector": "[1]", "k": 2.0, "ef_search": 64.0, "min_score": 0.5, "consistency": "linearizable"},
			reply: qrdbservice.SearchSimilarResponse{Results: []*qrdbservice.VectorSearchResult{{ID: big, Score: 0.5, Rank: 1}}, QueryDuration: 3},
			want:  &qrdbtransport.SearchSimilarResponse{Results: []*qrdbtransport.VectorSearchResult{{ID: big, Score: 0.5, Rank: 1}}, QueryDuration: 3},
			call: func(ctx context.Context, c qrdbtransport.VectorClient) (any, error) {
				return c.SearchSimilar(ctx, &qrdbtransport.SearchSimilarRequest{Namespace: "n", QueryVector: []float32{1}, K: 2, EfSearch: 64, MinScore: 0.5, Consistency: 1})
			},
			callNil: func(ctx context.Context, c qrdbtransport.VectorClient) error {
				_, err := c.SearchSimilar(ctx, nil)
				return err
			},
		},
		{
			name: "SearchByMetadata", tool: "qrdb_vector_search_by_metadata",
			args:  map[string]any{"namespace": "n", "filters": `{"k":"v"}`, "limit": 5.0, "offset": 1.0},
			reply: qrdbservice.SearchByMetadataResponse{Results: []*qrdbservice.VectorData{{ID: 7}}, TotalCount: 1, NextCursor: "c"},
			want:  &qrdbtransport.SearchByMetadataResponse{Results: []*qrdbtransport.VectorData{{ID: 7}}, TotalCount: 1, NextCursor: "c"},
			call: func(ctx context.Context, c qrdbtransport.VectorClient) (any, error) {
				return c.SearchByMetadata(ctx, &qrdbtransport.SearchByMetadataRequest{Namespace: "n", Filters: map[string]any{"k": "v"}, Limit: 5, Offset: 1})
			},
			callNil: func(ctx context.Context, c qrdbtransport.VectorClient) error {
				_, err := c.SearchByMetadata(ctx, nil)
				return err
			},
		},
		{
			name: "HybridSearch", tool: "qrdb_vector_hybrid_search",
			args:  map[string]any{"namespace": "n", "vector": "[1]", "k": 2.0, "metadata_filter": `{"k":"v"}`, "filter_operator": "AND", "reranking_algorithm": "rrf"},
			reply: qrdbservice.HybridSearchResponse{Results: []*qrdbservice.VectorSearchResult{{ID: 7}}, TotalCandidates: 4, TotalFiltered: 1},
			want:  &qrdbtransport.HybridSearchResponse{Results: []*qrdbtransport.VectorSearchResult{{ID: 7}}, TotalCandidates: 4, TotalFiltered: 1},
			call: func(ctx context.Context, c qrdbtransport.VectorClient) (any, error) {
				return c.HybridSearch(ctx, &qrdbtransport.HybridSearchRequest{Namespace: "n", QueryVector: []float32{1}, K: 2, MetadataFilter: map[string]any{"k": "v"}, FilterOperator: "AND", RerankingAlgorithm: "rrf"})
			},
			callNil: func(ctx context.Context, c qrdbtransport.VectorClient) error {
				_, err := c.HybridSearch(ctx, nil)
				return err
			},
		},
		{
			name: "SearchByID", tool: "qrdb_vector_search_by_id",
			args:  map[string]any{"namespace": "n", "id": 7.0, "k": 2.0},
			reply: qrdbservice.SearchByIDResponse{SourceID: 7, Results: []*qrdbservice.VectorSearchResult{{ID: 8}}},
			want:  &qrdbtransport.SearchByIDResponse{SourceID: 7, Results: []*qrdbtransport.VectorSearchResult{{ID: 8}}},
			call: func(ctx context.Context, c qrdbtransport.VectorClient) (any, error) {
				return c.SearchByID(ctx, &qrdbtransport.SearchByIDRequest{Namespace: "n", ID: 7, K: 2})
			},
			callNil: func(ctx context.Context, c qrdbtransport.VectorClient) error {
				_, err := c.SearchByID(ctx, nil)
				return err
			},
		},
		{
			name: "RebuildIndex", tool: "qrdb_vector_rebuild_index",
			args:  map[string]any{"namespace": "n"},
			reply: qrdbservice.RebuildIndexResponse{JobID: "j", Status: "running", EstimatedTimeRemaining: 6},
			want:  &qrdbtransport.RebuildIndexResponse{JobID: "j", Status: "running", EstimatedTimeRemaining: 6},
			call: func(ctx context.Context, c qrdbtransport.VectorClient) (any, error) {
				return c.RebuildIndex(ctx, &qrdbtransport.RebuildIndexRequest{Namespace: "n"})
			},
			callNil: func(ctx context.Context, c qrdbtransport.VectorClient) error {
				_, err := c.RebuildIndex(ctx, nil)
				return err
			},
		},
		{
			name: "GetRebuildProgress", tool: "qrdb_vector_get_rebuild_progress",
			args:  map[string]any{"namespace": "n", "job_id": "j"},
			reply: qrdbservice.GetRebuildProgressResponse{JobID: "j", ElapsedTimeMs: 8, PercentComplete: 50},
			want:  &qrdbtransport.GetRebuildProgressResponse{JobID: "j", ElapsedTimeMs: 8, PercentComplete: 50},
			call: func(ctx context.Context, c qrdbtransport.VectorClient) (any, error) {
				return c.GetRebuildProgress(ctx, &qrdbtransport.GetRebuildProgressRequest{Namespace: "n", JobID: "j"})
			},
			callNil: func(ctx context.Context, c qrdbtransport.VectorClient) error {
				_, err := c.GetRebuildProgress(ctx, nil)
				return err
			},
		},
		{
			name: "GetIndexStats", tool: "qrdb_vector_get_index_stats",
			args:  map[string]any{"namespace": "n"},
			reply: qrdbservice.GetIndexStatsResponse{Namespace: "n", IndexSizeBytes: 5, SearchPerformance: &qrdbservice.IndexPerformanceMetrics{TotalSearches: 4}},
			want:  &qrdbtransport.GetIndexStatsResponse{Namespace: "n", IndexSizeBytes: 5, SearchPerformance: &qrdbtransport.IndexPerformanceMetrics{TotalSearches: 4}},
			call: func(ctx context.Context, c qrdbtransport.VectorClient) (any, error) {
				return c.GetIndexStats(ctx, &qrdbtransport.GetIndexStatsRequest{Namespace: "n"})
			},
			callNil: func(ctx context.Context, c qrdbtransport.VectorClient) error {
				_, err := c.GetIndexStats(ctx, nil)
				return err
			},
		},
		{
			name: "CompactNamespace", tool: "qrdb_vector_compact_namespace",
			args:  map[string]any{"namespace": "n"},
			reply: qrdbservice.CompactNamespaceResponse{OperationID: "o", BytesCompacted: 3, Success: true},
			want:  &qrdbtransport.CompactNamespaceResponse{OperationID: "o", BytesCompacted: 3, Success: true},
			call: func(ctx context.Context, c qrdbtransport.VectorClient) (any, error) {
				return c.CompactNamespace(ctx, &qrdbtransport.CompactNamespaceRequest{Namespace: "n"})
			},
			callNil: func(ctx context.Context, c qrdbtransport.VectorClient) error {
				_, err := c.CompactNamespace(ctx, nil)
				return err
			},
		},
		{
			name: "GetCompactionProgress", tool: "qrdb_vector_get_compaction_progress",
			args:  map[string]any{"namespace": "n", "operation_id": "o"},
			reply: qrdbservice.GetCompactionProgressResponse{OperationID: "o", TotalBytes: 3, InProgress: true},
			want:  &qrdbtransport.GetCompactionProgressResponse{OperationID: "o", TotalBytes: 3, InProgress: true},
			call: func(ctx context.Context, c qrdbtransport.VectorClient) (any, error) {
				return c.GetCompactionProgress(ctx, &qrdbtransport.GetCompactionProgressRequest{Namespace: "n", OperationID: "o"})
			},
			callNil: func(ctx context.Context, c qrdbtransport.VectorClient) error {
				_, err := c.GetCompactionProgress(ctx, nil)
				return err
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := context.Background()
			url, calls := newQTSServer(t, []string{tt.tool}, func(string, map[string]interface{}) string {
				return string(mustMarshalJSON(tt.reply))
			})
			c := newQVecClient(t, url, token)
			got, err := tt.call(ctx, c)
			if err != nil {
				t.Fatalf("call: %v", err)
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("response: got %+v, want %+v", got, tt.want)
			}
			if err := tt.callNil(ctx, c); !errors.IsInvalidInput(err) {
				t.Errorf("nil request: got %v, want InvalidInput", err)
			}
			sent := calls()
			if len(sent) != 1 {
				t.Fatalf("calls: got %d, want 1", len(sent))
			}
			if sent[0].auth != "Bearer "+token {
				t.Errorf("Authorization: got %q, want the MCP token", sent[0].auth)
			}
			if len(sent[0].args) != len(tt.args) || (len(tt.args) > 0 && !reflect.DeepEqual(sent[0].args, tt.args)) {
				t.Errorf("arguments: got %v, want %v", sent[0].args, tt.args)
			}

			badURL, _ := newQTSServer(t, []string{tt.tool}, func(string, map[string]interface{}) string { return "not JSON" })
			if _, err := tt.call(ctx, newQVecClient(t, badURL, token)); err == nil {
				t.Error("an answer that is not JSON: want an error")
			}
		})
	}
}

// TestMCPQRDBVectorClient_LargeIDIsExactOrRefused pins that a vector ID MCP
// cannot carry exactly never names another vector: 2^53 arrives as it is, and
// a larger one is refused before the call.
func TestMCPQRDBVectorClient_LargeIDIsExactOrRefused(t *testing.T) {
	const largest = uint64(1) << 53
	ctx := context.Background()
	url, calls := newQTSServer(t,
		[]string{"qrdb_vector_upsert", "qrdb_vector_get", "qrdb_vector_delete", "qrdb_vector_update_metadata", "qrdb_vector_search_by_id"},
		func(string, map[string]interface{}) string { return "{}" })
	c := newQVecClient(t, url, "t")
	for name, call := range map[string]func(id uint64) error{
		"UpsertVector": func(id uint64) error {
			_, err := c.UpsertVector(ctx, &qrdbtransport.UpsertVectorRequest{Namespace: "n", ID: id, Vector: []float32{1}})
			return err
		},
		"GetVector": func(id uint64) error {
			_, err := c.GetVector(ctx, &qrdbtransport.GetVectorRequest{Namespace: "n", ID: id})
			return err
		},
		"DeleteVector": func(id uint64) error {
			_, err := c.DeleteVector(ctx, &qrdbtransport.DeleteVectorRequest{Namespace: "n", ID: id})
			return err
		},
		"UpdateMetadata": func(id uint64) error {
			_, err := c.UpdateMetadata(ctx, &qrdbtransport.UpdateVectorMetadataRequest{Namespace: "n", ID: id, Metadata: map[string]any{"k": "v"}})
			return err
		},
		"SearchByID": func(id uint64) error {
			_, err := c.SearchByID(ctx, &qrdbtransport.SearchByIDRequest{Namespace: "n", ID: id, K: 1})
			return err
		},
	} {
		before := len(calls())
		if err := call(largest); err != nil {
			t.Errorf("%s of 2^53: %v", name, err)
		}
		sent := calls()[before:]
		if len(sent) != 1 || sent[0].args["id"] != float64(largest) {
			t.Errorf("%s of 2^53 sent %+v, want the exact ID", name, sent)
		}
		for _, id := range []uint64{largest + 1, math.MaxUint64} {
			if err := call(id); !errors.IsInvalidInput(err) {
				t.Errorf("%s of %d: got %v, want InvalidInput", name, id, err)
			}
		}
		if n := len(calls()) - before; n != 1 {
			t.Errorf("%s: %d calls reached the server, want the exact one only", name, n)
		}
	}
}

// TestMCPQRDBVectorClient_UnsupportedOptionRefused pins that an option
// go-qrdb's tool does not take, or a value it cannot be sent, is refused by
// name before the call and never dropped.
func TestMCPQRDBVectorClient_UnsupportedOptionRefused(t *testing.T) {
	ctx := context.Background()
	// Nothing listens here: a call that got through would not be InvalidInput.
	c := newQVecClient(t, "http://127.0.0.1:1", "t")
	for _, tc := range []struct {
		name, want string
		call       func() error
	}{
		{"CreateNamespace", "metadata", func() error {
			_, err := c.CreateNamespace(ctx, &qrdbtransport.CreateNamespaceRequest{Namespace: "n", Metadata: map[string]any{"k": "v"}})
			return err
		}},
		{"ListVectors", "id_prefix", func() error {
			_, err := c.ListVectors(ctx, &qrdbtransport.ListVectorsRequest{Namespace: "n", IDPrefix: "1"})
			return err
		}},
		{"ListVectors", "include_vectors", func() error {
			_, err := c.ListVectors(ctx, &qrdbtransport.ListVectorsRequest{Namespace: "n", IncludeVectors: true})
			return err
		}},
		{"ListVectors", "include_metadata", func() error {
			_, err := c.ListVectors(ctx, &qrdbtransport.ListVectorsRequest{Namespace: "n", IncludeMetadata: true})
			return err
		}},
		{"ListVectors", "consistency", func() error {
			_, err := c.ListVectors(ctx, &qrdbtransport.ListVectorsRequest{Namespace: "n", Consistency: 2})
			return err
		}},
		{"UpdateMetadata", "merge_metadata", func() error {
			_, err := c.UpdateMetadata(ctx, &qrdbtransport.UpdateVectorMetadataRequest{Namespace: "n", ID: 7, MergeMetadata: true})
			return err
		}},
		{"UpdateMetadata", "delete_keys", func() error {
			_, err := c.UpdateMetadata(ctx, &qrdbtransport.UpdateVectorMetadataRequest{Namespace: "n", ID: 7, DeleteKeys: []string{"k"}})
			return err
		}},
		{"SearchSimilar", "metadata_filter", func() error {
			_, err := c.SearchSimilar(ctx, &qrdbtransport.SearchSimilarRequest{Namespace: "n", K: 1, MetadataFilter: map[string]any{"k": "v"}})
			return err
		}},
		{"SearchSimilar", "include_vectors", func() error {
			_, err := c.SearchSimilar(ctx, &qrdbtransport.SearchSimilarRequest{Namespace: "n", K: 1, IncludeVectors: true})
			return err
		}},
		{"SearchSimilar", "include_metadata", func() error {
			_, err := c.SearchSimilar(ctx, &qrdbtransport.SearchSimilarRequest{Namespace: "n", K: 1, IncludeMetadata: true})
			return err
		}},
		{"SearchSimilar", "consistency level 9", func() error {
			_, err := c.SearchSimilar(ctx, &qrdbtransport.SearchSimilarRequest{Namespace: "n", K: 1, Consistency: 9})
			return err
		}},
		{"SearchByMetadata", "filter_operator", func() error {
			_, err := c.SearchByMetadata(ctx, &qrdbtransport.SearchByMetadataRequest{Namespace: "n", FilterOperator: "OR"})
			return err
		}},
		{"SearchByMetadata", "include_vectors", func() error {
			_, err := c.SearchByMetadata(ctx, &qrdbtransport.SearchByMetadataRequest{Namespace: "n", IncludeVectors: true})
			return err
		}},
		{"SearchByMetadata", "include_metadata", func() error {
			_, err := c.SearchByMetadata(ctx, &qrdbtransport.SearchByMetadataRequest{Namespace: "n", IncludeMetadata: true})
			return err
		}},
		{"HybridSearch", "include_vectors", func() error {
			_, err := c.HybridSearch(ctx, &qrdbtransport.HybridSearchRequest{Namespace: "n", K: 1, IncludeVectors: true})
			return err
		}},
		{"HybridSearch", "include_metadata", func() error {
			_, err := c.HybridSearch(ctx, &qrdbtransport.HybridSearchRequest{Namespace: "n", K: 1, IncludeMetadata: true})
			return err
		}},
		{"SearchByID", "ef_search", func() error {
			_, err := c.SearchByID(ctx, &qrdbtransport.SearchByIDRequest{Namespace: "n", ID: 7, K: 1, EfSearch: 9})
			return err
		}},
		{"SearchByID", "min_score", func() error {
			_, err := c.SearchByID(ctx, &qrdbtransport.SearchByIDRequest{Namespace: "n", ID: 7, K: 1, MinScore: 0.5})
			return err
		}},
		{"SearchByID", "include_vectors", func() error {
			_, err := c.SearchByID(ctx, &qrdbtransport.SearchByIDRequest{Namespace: "n", ID: 7, K: 1, IncludeVectors: true})
			return err
		}},
		{"SearchByID", "include_metadata", func() error {
			_, err := c.SearchByID(ctx, &qrdbtransport.SearchByIDRequest{Namespace: "n", ID: 7, K: 1, IncludeMetadata: true})
			return err
		}},
		{"SearchByID", "metadata_filter", func() error {
			_, err := c.SearchByID(ctx, &qrdbtransport.SearchByIDRequest{Namespace: "n", ID: 7, K: 1, MetadataFilter: map[string]any{"k": "v"}})
			return err
		}},
		{"SearchByID", "exclude_self", func() error {
			_, err := c.SearchByID(ctx, &qrdbtransport.SearchByIDRequest{Namespace: "n", ID: 7, K: 1, ExcludeSelf: true})
			return err
		}},
		{"RebuildIndex", "index_config", func() error {
			_, err := c.RebuildIndex(ctx, &qrdbtransport.RebuildIndexRequest{Namespace: "n", IndexConfig: map[string]string{"m": "16"}})
			return err
		}},
		{"RebuildIndex", "async", func() error {
			_, err := c.RebuildIndex(ctx, &qrdbtransport.RebuildIndexRequest{Namespace: "n", Async: true})
			return err
		}},
		{"CompactNamespace", "async", func() error {
			_, err := c.CompactNamespace(ctx, &qrdbtransport.CompactNamespaceRequest{Namespace: "n", Async: true})
			return err
		}},
		{"CompactNamespace", "timeout_ms", func() error {
			_, err := c.CompactNamespace(ctx, &qrdbtransport.CompactNamespaceRequest{Namespace: "n", TimeoutMs: 5})
			return err
		}},
		{"BatchUpsert", "vector 0 is nil", func() error {
			_, err := c.BatchUpsert(ctx, &qrdbtransport.BatchUpsertRequest{Namespace: "n", Vectors: []*qrdbtransport.VectorData{nil}})
			return err
		}},
		{"UpsertVector", "encode", func() error {
			_, err := c.UpsertVector(ctx, &qrdbtransport.UpsertVectorRequest{Namespace: "n", ID: 7, Vector: []float32{float32(math.NaN())}})
			return err
		}},
	} {
		err := tc.call()
		if !errors.IsInvalidInput(err) || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s with %s: got %v, want InvalidInput naming it", tc.name, tc.want, err)
		}
	}
}

// TestMCPQRDBVectorClient_GetVectorOmitsUnrequestedFields pins that GetVector
// returns the embedding only when IncludeVector is set and the metadata only
// when IncludeMetadata is set, whatever the tool answers.
func TestMCPQRDBVectorClient_GetVectorOmitsUnrequestedFields(t *testing.T) {
	reply := qrdbservice.GetVectorResponse{ID: 7, Vector: []float32{1, 0.5}, Metadata: map[string]any{"k": "v"}, Version: 2, CreatedAt: 3, UpdatedAt: 4, Found: true}
	url, _ := newQTSServer(t, []string{"qrdb_vector_get"}, func(string, map[string]interface{}) string {
		return string(mustMarshalJSON(reply))
	})
	c := newQVecClient(t, url, "t")
	for _, tc := range []struct {
		name                           string
		includeVector, includeMetadata bool
		wantVector                     []float32
		wantMetadata                   map[string]any
	}{
		{"neither", false, false, nil, nil},
		{"vector only", true, false, []float32{1, 0.5}, nil},
		{"metadata only", false, true, nil, map[string]any{"k": "v"}},
		{"both", true, true, []float32{1, 0.5}, map[string]any{"k": "v"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := c.GetVector(context.Background(), &qrdbtransport.GetVectorRequest{
				Namespace: "n", ID: 7, IncludeVector: tc.includeVector, IncludeMetadata: tc.includeMetadata,
			})
			if err != nil {
				t.Fatalf("GetVector: %v", err)
			}
			want := &qrdbtransport.GetVectorResponse{ID: 7, Vector: tc.wantVector, Metadata: tc.wantMetadata, Version: 2, CreatedAt: 3, UpdatedAt: 4, Found: true}
			if !reflect.DeepEqual(got, want) {
				t.Errorf("response: got %+v, want %+v", got, want)
			}
		})
	}
}
