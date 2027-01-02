// Copyright (c) 2025 Jeremy Hahn
// SPDX-License-Identifier: AGPL-3.0-only

package mcp

import (
	"context"
	"encoding/json"
	"strconv"

	qrdbservice "github.com/jeremyhahn/go-qrdb/pkg/service"
	qrdbtransport "github.com/jeremyhahn/go-qrdb/sdk/go/transport"

	"github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
)

// qvecMaxExactID is the largest integer an MCP tool argument carries exactly.
// The server decodes a JSON number as a float64, so a larger one would name
// another vector.
const qvecMaxExactID = uint64(1) << 53

// QRDBVectorClient is go-qrdb's VectorClient served over this quicbaas MCP
// transport. It calls go-qrdb's native qrdb_vector_* tools through the
// transport's own MCP session, so it reuses the transport's MCP token or
// login credentials and opens no second session. Tool and argument names
// follow go-qrdb's own MCP transport (sdk/go/transport/mcp).
//
// go-qrdb's tools take fewer options than its other transports. A request
// that sets an option its tool cannot carry is refused before the call:
// dropping the option would return, or change, something other than what the
// caller asked for.
type QRDBVectorClient struct {
	t *Transport
}

var _ qrdbtransport.VectorClient = (*QRDBVectorClient)(nil)

// QRDBVector returns go-qrdb's VectorClient over this transport.
func (t *Transport) QRDBVector() *QRDBVectorClient {
	return &QRDBVectorClient{t: t}
}

// CreateNamespace calls qrdb_vector_create_namespace. The tool takes no
// namespace metadata.
func (c *QRDBVectorClient) CreateNamespace(ctx context.Context, req *qrdbtransport.CreateNamespaceRequest) (*qrdbtransport.CreateNamespaceResponse, error) {
	const op = "CreateNamespace"
	if req == nil {
		return nil, qvecNilRequest(op)
	}
	a := newQVecArgs(op, req.Namespace, req.ShardID)
	a.refuse("metadata", len(req.Metadata) > 0)
	a.args["dimension"] = req.Dimension
	a.args["distance_metric"] = req.DistanceMetric
	a.args["index_type"] = req.IndexType
	if len(req.IndexConfig) > 0 {
		a.json("index_config", req.IndexConfig)
	}
	raw, err := qvecCall[qrdbservice.CreateNamespaceResponse](ctx, c.t, "qrdb_vector_create_namespace", a)
	if err != nil {
		return nil, err
	}
	out := qrdbtransport.CreateNamespaceResponse(*raw)
	return &out, nil
}

// UpdateNamespace calls qrdb_vector_update_namespace, which merges the index
// parameters and the metadata over the stored ones and keeps every vector.
func (c *QRDBVectorClient) UpdateNamespace(ctx context.Context, req *qrdbtransport.UpdateNamespaceRequest) (*qrdbtransport.UpdateNamespaceResponse, error) {
	const op = "UpdateNamespace"
	if req == nil {
		return nil, qvecNilRequest(op)
	}
	a := newQVecArgs(op, req.Namespace, 0)
	a.int("dimension", int(req.Dimension))
	if len(req.IndexConfig) > 0 {
		a.json("index_config", req.IndexConfig)
	}
	if len(req.Metadata) > 0 {
		a.json("metadata", req.Metadata)
	}
	raw, err := qvecCall[qrdbservice.UpdateNamespaceResponse](ctx, c.t, "qrdb_vector_update_namespace", a)
	if err != nil {
		return nil, err
	}
	out := qrdbtransport.UpdateNamespaceResponse(*raw)
	return &out, nil
}

// DeleteNamespace calls qrdb_vector_delete_namespace.
func (c *QRDBVectorClient) DeleteNamespace(ctx context.Context, req *qrdbtransport.DeleteNamespaceRequest) (*qrdbtransport.DeleteNamespaceResponse, error) {
	const op = "DeleteNamespace"
	if req == nil {
		return nil, qvecNilRequest(op)
	}
	raw, err := qvecCall[qrdbservice.DeleteNamespaceResponse](ctx, c.t, "qrdb_vector_delete_namespace",
		newQVecArgs(op, req.Namespace, req.ShardID))
	if err != nil {
		return nil, err
	}
	out := qrdbtransport.DeleteNamespaceResponse(*raw)
	return &out, nil
}

// ListNamespaces calls qrdb_vector_list_namespaces.
func (c *QRDBVectorClient) ListNamespaces(ctx context.Context, req *qrdbtransport.ListNamespacesRequest) (*qrdbtransport.ListNamespacesResponse, error) {
	const op = "ListNamespaces"
	if req == nil {
		return nil, qvecNilRequest(op)
	}
	a := newQVecArgs(op, "", req.ShardID)
	delete(a.args, "namespace")
	raw, err := qvecCall[qrdbservice.ListNamespacesResponse](ctx, c.t, "qrdb_vector_list_namespaces", a)
	if err != nil {
		return nil, err
	}
	out := &qrdbtransport.ListNamespacesResponse{
		Namespaces: make([]*qrdbtransport.NamespaceInfo, 0, len(raw.Namespaces)),
		TotalCount: raw.TotalCount,
		Timestamp:  raw.Timestamp,
	}
	for _, n := range raw.Namespaces {
		if n != nil {
			info := qrdbtransport.NamespaceInfo(*n)
			out.Namespaces = append(out.Namespaces, &info)
		}
	}
	return out, nil
}

// GetNamespaceInfo calls qrdb_vector_get_namespace_info.
func (c *QRDBVectorClient) GetNamespaceInfo(ctx context.Context, req *qrdbtransport.GetNamespaceInfoRequest) (*qrdbtransport.GetNamespaceInfoResponse, error) {
	const op = "GetNamespaceInfo"
	if req == nil {
		return nil, qvecNilRequest(op)
	}
	raw, err := qvecCall[qrdbservice.GetNamespaceInfoResponse](ctx, c.t, "qrdb_vector_get_namespace_info",
		newQVecArgs(op, req.Namespace, req.ShardID))
	if err != nil {
		return nil, err
	}
	out := qrdbtransport.GetNamespaceInfoResponse(*raw)
	return &out, nil
}

// UpsertVector calls qrdb_vector_upsert.
func (c *QRDBVectorClient) UpsertVector(ctx context.Context, req *qrdbtransport.UpsertVectorRequest) (*qrdbtransport.UpsertVectorResponse, error) {
	const op = "UpsertVector"
	if req == nil {
		return nil, qvecNilRequest(op)
	}
	a := newQVecArgs(op, req.Namespace, req.ShardID)
	a.uint("id", req.ID)
	a.json("vector", req.Vector)
	if len(req.Metadata) > 0 {
		a.json("metadata", req.Metadata)
	}
	raw, err := qvecCall[qrdbservice.UpsertVectorResponse](ctx, c.t, "qrdb_vector_upsert", a)
	if err != nil {
		return nil, err
	}
	return &qrdbtransport.UpsertVectorResponse{
		ID:        raw.ID,
		Version:   raw.Version,
		Timestamp: raw.Timestamp,
		Success:   raw.Success,
	}, nil
}

// GetVector calls qrdb_vector_get. The tool always returns the vector and its
// metadata, so the include options are met whatever they say.
func (c *QRDBVectorClient) GetVector(ctx context.Context, req *qrdbtransport.GetVectorRequest) (*qrdbtransport.GetVectorResponse, error) {
	const op = "GetVector"
	if req == nil {
		return nil, qvecNilRequest(op)
	}
	a := newQVecArgs(op, req.Namespace, req.ShardID)
	a.uint("id", req.ID)
	a.consistency(req.Consistency)
	raw, err := qvecCall[qrdbservice.GetVectorResponse](ctx, c.t, "qrdb_vector_get", a)
	if err != nil {
		return nil, err
	}
	out := qrdbtransport.GetVectorResponse(*raw)
	// The tool answers with the embedding and the metadata whatever was
	// asked: drop each field the caller did not request, so a response
	// serialized onward never carries data its caller left out.
	if !req.IncludeVector {
		out.Vector = nil
	}
	if !req.IncludeMetadata {
		out.Metadata = nil
	}
	return &out, nil
}

// DeleteVector calls qrdb_vector_delete.
func (c *QRDBVectorClient) DeleteVector(ctx context.Context, req *qrdbtransport.DeleteVectorRequest) (*qrdbtransport.DeleteVectorResponse, error) {
	const op = "DeleteVector"
	if req == nil {
		return nil, qvecNilRequest(op)
	}
	a := newQVecArgs(op, req.Namespace, req.ShardID)
	a.uint("id", req.ID)
	raw, err := qvecCall[qrdbservice.DeleteVectorResponse](ctx, c.t, "qrdb_vector_delete", a)
	if err != nil {
		return nil, err
	}
	out := qrdbtransport.DeleteVectorResponse(*raw)
	return &out, nil
}

// BatchUpsert calls qrdb_vector_batch_upsert. The vectors travel as one JSON
// string, which keeps every uint64 ID exact.
func (c *QRDBVectorClient) BatchUpsert(ctx context.Context, req *qrdbtransport.BatchUpsertRequest) (*qrdbtransport.BatchUpsertResponse, error) {
	const op = "BatchUpsert"
	if req == nil {
		return nil, qvecNilRequest(op)
	}
	type item struct {
		ID       uint64                 `json:"id"`
		Vector   []float32              `json:"vector"`
		Metadata map[string]interface{} `json:"metadata,omitempty"`
	}
	batch := make([]item, len(req.Vectors))
	for i, v := range req.Vectors {
		if v == nil {
			return nil, errors.NewInvalidInput("mcp."+op, "vector "+strconv.Itoa(i)+" is nil")
		}
		batch[i] = item{ID: v.ID, Vector: v.Vector, Metadata: v.Metadata}
	}
	a := newQVecArgs(op, req.Namespace, req.ShardID)
	a.json("vectors", batch)
	raw, err := qvecCall[qrdbservice.BatchUpsertResponse](ctx, c.t, "qrdb_vector_batch_upsert", a)
	if err != nil {
		return nil, err
	}
	out := qrdbtransport.BatchUpsertResponse(*raw)
	return &out, nil
}

// BatchDeleteVectors calls qrdb_vector_batch_delete. The IDs travel as one
// JSON string, which keeps every uint64 exact.
func (c *QRDBVectorClient) BatchDeleteVectors(ctx context.Context, req *qrdbtransport.BatchDeleteVectorsRequest) (*qrdbtransport.BatchDeleteVectorsResponse, error) {
	const op = "BatchDeleteVectors"
	if req == nil {
		return nil, qvecNilRequest(op)
	}
	a := newQVecArgs(op, req.Namespace, req.ShardID)
	a.json("ids", req.IDs)
	raw, err := qvecCall[qrdbservice.BatchDeleteVectorsResponse](ctx, c.t, "qrdb_vector_batch_delete", a)
	if err != nil {
		return nil, err
	}
	out := qrdbtransport.BatchDeleteVectorsResponse(*raw)
	return &out, nil
}

// ListVectors calls qrdb_vector_list. The tool takes a limit and a cursor
// only.
func (c *QRDBVectorClient) ListVectors(ctx context.Context, req *qrdbtransport.ListVectorsRequest) (*qrdbtransport.ListVectorsResponse, error) {
	const op = "ListVectors"
	if req == nil {
		return nil, qvecNilRequest(op)
	}
	a := newQVecArgs(op, req.Namespace, req.ShardID)
	a.refuse("id_prefix", req.IDPrefix != "")
	a.refuse("include_vectors", req.IncludeVectors)
	a.refuse("include_metadata", req.IncludeMetadata)
	a.refuse("consistency", req.Consistency != 0)
	a.int("limit", req.Limit)
	a.string("cursor", req.Cursor)
	raw, err := qvecCall[qrdbservice.ListVectorsResponse](ctx, c.t, "qrdb_vector_list", a)
	if err != nil {
		return nil, err
	}
	return &qrdbtransport.ListVectorsResponse{
		Vectors:    qvecData(raw.Vectors),
		NextCursor: raw.NextCursor,
		TotalCount: raw.TotalCount,
		Timestamp:  raw.Timestamp,
	}, nil
}

// UpdateMetadata calls qrdb_vector_update_metadata, which replaces the stored
// metadata. The tool can neither merge nor delete single keys.
func (c *QRDBVectorClient) UpdateMetadata(ctx context.Context, req *qrdbtransport.UpdateVectorMetadataRequest) (*qrdbtransport.UpdateVectorMetadataResponse, error) {
	const op = "UpdateMetadata"
	if req == nil {
		return nil, qvecNilRequest(op)
	}
	a := newQVecArgs(op, req.Namespace, req.ShardID)
	a.refuse("merge_metadata", req.MergeMetadata)
	a.refuse("delete_keys", len(req.DeleteKeys) > 0)
	a.uint("id", req.ID)
	a.json("metadata", req.Metadata)
	raw, err := qvecCall[qrdbservice.UpdateVectorMetadataResponse](ctx, c.t, "qrdb_vector_update_metadata", a)
	if err != nil {
		return nil, err
	}
	out := qrdbtransport.UpdateVectorMetadataResponse(*raw)
	return &out, nil
}

// SearchSimilar calls qrdb_vector_search_similar. A filtered search is
// HybridSearch over MCP.
func (c *QRDBVectorClient) SearchSimilar(ctx context.Context, req *qrdbtransport.SearchSimilarRequest) (*qrdbtransport.SearchSimilarResponse, error) {
	const op = "SearchSimilar"
	if req == nil {
		return nil, qvecNilRequest(op)
	}
	a := newQVecArgs(op, req.Namespace, req.ShardID)
	a.refuse("include_vectors", req.IncludeVectors)
	a.refuse("include_metadata", req.IncludeMetadata)
	a.refuse("metadata_filter", len(req.MetadataFilter) > 0)
	a.json("vector", req.QueryVector)
	a.args["k"] = req.K
	a.int("ef_search", req.EfSearch)
	a.minScore(req.MinScore)
	a.consistency(req.Consistency)
	raw, err := qvecCall[qrdbservice.SearchSimilarResponse](ctx, c.t, "qrdb_vector_search_similar", a)
	if err != nil {
		return nil, err
	}
	return &qrdbtransport.SearchSimilarResponse{
		Results:       qvecResults(raw.Results),
		Timestamp:     raw.Timestamp,
		QueryDuration: raw.QueryDuration,
	}, nil
}

// SearchByMetadata calls qrdb_vector_search_by_metadata.
func (c *QRDBVectorClient) SearchByMetadata(ctx context.Context, req *qrdbtransport.SearchByMetadataRequest) (*qrdbtransport.SearchByMetadataResponse, error) {
	const op = "SearchByMetadata"
	if req == nil {
		return nil, qvecNilRequest(op)
	}
	a := newQVecArgs(op, req.Namespace, req.ShardID)
	a.refuse("filter_operator", req.FilterOperator != "")
	a.refuse("include_vectors", req.IncludeVectors)
	a.refuse("include_metadata", req.IncludeMetadata)
	a.json("filters", req.Filters)
	a.int("limit", req.Limit)
	a.int("offset", req.Offset)
	a.consistency(req.Consistency)
	raw, err := qvecCall[qrdbservice.SearchByMetadataResponse](ctx, c.t, "qrdb_vector_search_by_metadata", a)
	if err != nil {
		return nil, err
	}
	return &qrdbtransport.SearchByMetadataResponse{
		Results:    qvecData(raw.Results),
		TotalCount: raw.TotalCount,
		Timestamp:  raw.Timestamp,
		NextCursor: raw.NextCursor,
	}, nil
}

// HybridSearch calls qrdb_vector_hybrid_search.
func (c *QRDBVectorClient) HybridSearch(ctx context.Context, req *qrdbtransport.HybridSearchRequest) (*qrdbtransport.HybridSearchResponse, error) {
	const op = "HybridSearch"
	if req == nil {
		return nil, qvecNilRequest(op)
	}
	a := newQVecArgs(op, req.Namespace, req.ShardID)
	a.refuse("include_vectors", req.IncludeVectors)
	a.refuse("include_metadata", req.IncludeMetadata)
	a.json("vector", req.QueryVector)
	a.json("metadata_filter", req.MetadataFilter)
	a.args["k"] = req.K
	a.int("ef_search", req.EfSearch)
	a.minScore(req.MinScore)
	a.string("filter_operator", req.FilterOperator)
	a.string("reranking_algorithm", req.RerankingAlgorithm)
	a.consistency(req.Consistency)
	raw, err := qvecCall[qrdbservice.HybridSearchResponse](ctx, c.t, "qrdb_vector_hybrid_search", a)
	if err != nil {
		return nil, err
	}
	return &qrdbtransport.HybridSearchResponse{
		Results:         qvecResults(raw.Results),
		TotalCandidates: raw.TotalCandidates,
		TotalFiltered:   raw.TotalFiltered,
		Timestamp:       raw.Timestamp,
		QueryDuration:   raw.QueryDuration,
	}, nil
}

// SearchByID calls qrdb_vector_search_by_id, which takes the ID and k only.
func (c *QRDBVectorClient) SearchByID(ctx context.Context, req *qrdbtransport.SearchByIDRequest) (*qrdbtransport.SearchByIDResponse, error) {
	const op = "SearchByID"
	if req == nil {
		return nil, qvecNilRequest(op)
	}
	a := newQVecArgs(op, req.Namespace, req.ShardID)
	a.refuse("ef_search", req.EfSearch != 0)
	a.refuse("min_score", req.MinScore != 0)
	a.refuse("include_vectors", req.IncludeVectors)
	a.refuse("include_metadata", req.IncludeMetadata)
	a.refuse("metadata_filter", len(req.MetadataFilter) > 0)
	a.refuse("exclude_self", req.ExcludeSelf)
	a.uint("id", req.ID)
	a.args["k"] = req.K
	a.consistency(req.Consistency)
	raw, err := qvecCall[qrdbservice.SearchByIDResponse](ctx, c.t, "qrdb_vector_search_by_id", a)
	if err != nil {
		return nil, err
	}
	return &qrdbtransport.SearchByIDResponse{
		SourceID:      raw.SourceID,
		Results:       qvecResults(raw.Results),
		Timestamp:     raw.Timestamp,
		QueryDuration: raw.QueryDuration,
	}, nil
}

// RebuildIndex calls qrdb_vector_rebuild_index, which rebuilds with the
// stored index configuration.
func (c *QRDBVectorClient) RebuildIndex(ctx context.Context, req *qrdbtransport.RebuildIndexRequest) (*qrdbtransport.RebuildIndexResponse, error) {
	const op = "RebuildIndex"
	if req == nil {
		return nil, qvecNilRequest(op)
	}
	a := newQVecArgs(op, req.Namespace, req.ShardID)
	a.refuse("index_config", len(req.IndexConfig) > 0)
	a.refuse("async", req.Async)
	raw, err := qvecCall[qrdbservice.RebuildIndexResponse](ctx, c.t, "qrdb_vector_rebuild_index", a)
	if err != nil {
		return nil, err
	}
	out := qrdbtransport.RebuildIndexResponse(*raw)
	return &out, nil
}

// GetRebuildProgress calls qrdb_vector_get_rebuild_progress.
func (c *QRDBVectorClient) GetRebuildProgress(ctx context.Context, req *qrdbtransport.GetRebuildProgressRequest) (*qrdbtransport.GetRebuildProgressResponse, error) {
	const op = "GetRebuildProgress"
	if req == nil {
		return nil, qvecNilRequest(op)
	}
	a := newQVecArgs(op, req.Namespace, 0)
	a.args["job_id"] = req.JobID
	raw, err := qvecCall[qrdbservice.GetRebuildProgressResponse](ctx, c.t, "qrdb_vector_get_rebuild_progress", a)
	if err != nil {
		return nil, err
	}
	out := qrdbtransport.GetRebuildProgressResponse(*raw)
	return &out, nil
}

// GetIndexStats calls qrdb_vector_get_index_stats.
func (c *QRDBVectorClient) GetIndexStats(ctx context.Context, req *qrdbtransport.GetIndexStatsRequest) (*qrdbtransport.GetIndexStatsResponse, error) {
	const op = "GetIndexStats"
	if req == nil {
		return nil, qvecNilRequest(op)
	}
	raw, err := qvecCall[qrdbservice.GetIndexStatsResponse](ctx, c.t, "qrdb_vector_get_index_stats",
		newQVecArgs(op, req.Namespace, req.ShardID))
	if err != nil {
		return nil, err
	}
	out := &qrdbtransport.GetIndexStatsResponse{
		Namespace:        raw.Namespace,
		IndexType:        raw.IndexType,
		VectorCount:      raw.VectorCount,
		Dimension:        raw.Dimension,
		IndexSizeBytes:   raw.IndexSizeBytes,
		MemoryUsageBytes: raw.MemoryUsageBytes,
		IndexConfig:      raw.IndexConfig,
		Timestamp:        raw.Timestamp,
	}
	if raw.SearchPerformance != nil {
		perf := qrdbtransport.IndexPerformanceMetrics(*raw.SearchPerformance)
		out.SearchPerformance = &perf
	}
	return out, nil
}

// CompactNamespace calls qrdb_vector_compact_namespace.
func (c *QRDBVectorClient) CompactNamespace(ctx context.Context, req *qrdbtransport.CompactNamespaceRequest) (*qrdbtransport.CompactNamespaceResponse, error) {
	const op = "CompactNamespace"
	if req == nil {
		return nil, qvecNilRequest(op)
	}
	a := newQVecArgs(op, req.Namespace, req.ShardID)
	a.refuse("async", req.Async)
	a.refuse("timeout_ms", req.TimeoutMs != 0)
	raw, err := qvecCall[qrdbservice.CompactNamespaceResponse](ctx, c.t, "qrdb_vector_compact_namespace", a)
	if err != nil {
		return nil, err
	}
	out := qrdbtransport.CompactNamespaceResponse(*raw)
	return &out, nil
}

// GetCompactionProgress calls qrdb_vector_get_compaction_progress.
func (c *QRDBVectorClient) GetCompactionProgress(ctx context.Context, req *qrdbtransport.GetCompactionProgressRequest) (*qrdbtransport.GetCompactionProgressResponse, error) {
	const op = "GetCompactionProgress"
	if req == nil {
		return nil, qvecNilRequest(op)
	}
	a := newQVecArgs(op, req.Namespace, req.ShardID)
	a.args["operation_id"] = req.OperationID
	raw, err := qvecCall[qrdbservice.GetCompactionProgressResponse](ctx, c.t, "qrdb_vector_get_compaction_progress", a)
	if err != nil {
		return nil, err
	}
	out := qrdbtransport.GetCompactionProgressResponse(*raw)
	return &out, nil
}

// qvecArgs collects the arguments of one tool call and the first reason not
// to make it.
type qvecArgs struct {
	op   string
	args map[string]interface{}
	err  error
}

// newQVecArgs starts the arguments every vector tool shares.
func newQVecArgs(op, namespace string, shardID uint64) *qvecArgs {
	a := &qvecArgs{op: op, args: map[string]interface{}{"namespace": namespace}}
	if shardID != 0 {
		a.uint("shard_id", shardID)
	}
	return a
}

func (a *qvecArgs) fail(err error) {
	if a.err == nil {
		a.err = err
	}
}

// refuse fails the call when an option the tool cannot carry is set.
func (a *qvecArgs) refuse(option string, set bool) {
	if set {
		a.fail(errors.NewInvalidInput("mcp."+a.op, option+" is not supported by go-qrdb's MCP tool: use another transport"))
	}
}

// uint sets an integer argument, or fails the call when MCP cannot carry it
// exactly.
func (a *qvecArgs) uint(key string, v uint64) {
	if v > qvecMaxExactID {
		a.fail(errors.NewInvalidInput("mcp."+a.op, key+" is above 2^53, which MCP cannot carry exactly: use another transport"))
		return
	}
	a.args[key] = v
}

// int sets a positive integer; zero is the server's default and is left out.
func (a *qvecArgs) int(key string, v int) {
	if v > 0 {
		a.args[key] = v
	}
}

func (a *qvecArgs) string(key, v string) {
	if v != "" {
		a.args[key] = v
	}
}

func (a *qvecArgs) minScore(v float32) {
	if v != 0 {
		a.args["min_score"] = v
	}
}

// json sets an argument the tool takes as a JSON string.
func (a *qvecArgs) json(key string, v interface{}) {
	data, err := json.Marshal(v)
	if err != nil {
		a.fail(qtsEncodeErr(a.op, err))
		return
	}
	a.args[key] = string(data)
}

// consistency sets the read level by the name the tools take. The default,
// strong, is left out.
func (a *qvecArgs) consistency(level uint8) {
	switch qrdbservice.ConsistencyLevel(level) {
	case qrdbservice.ConsistencyStrong:
	case qrdbservice.ConsistencyLinearizable:
		a.args["consistency"] = "linearizable"
	case qrdbservice.ConsistencyEventual:
		a.args["consistency"] = "eventual"
	default:
		a.fail(errors.NewInvalidInput("mcp."+a.op, "unknown consistency level "+strconv.Itoa(int(level))))
	}
}

// qvecCall calls one tool and decodes its text into go-qrdb's service type,
// the type the server encoded it from.
func qvecCall[Resp any](ctx context.Context, t *Transport, tool string, a *qvecArgs) (*Resp, error) {
	if a.err != nil {
		return nil, a.err
	}
	text, err := t.callQRDBTool(ctx, tool, a.args)
	if err != nil {
		return nil, err
	}
	out := new(Resp)
	if err := json.Unmarshal([]byte(text), out); err != nil {
		return nil, qtsDecodeErr(a.op, err)
	}
	return out, nil
}

func qvecNilRequest(op string) error {
	return errors.NewInvalidInput("mcp."+op, "request is required")
}

func qvecData(in []*qrdbservice.VectorData) []*qrdbtransport.VectorData {
	out := make([]*qrdbtransport.VectorData, 0, len(in))
	for _, v := range in {
		if v != nil {
			d := qrdbtransport.VectorData(*v)
			out = append(out, &d)
		}
	}
	return out
}

func qvecResults(in []*qrdbservice.VectorSearchResult) []*qrdbtransport.VectorSearchResult {
	out := make([]*qrdbtransport.VectorSearchResult, 0, len(in))
	for _, v := range in {
		if v != nil {
			r := qrdbtransport.VectorSearchResult(*v)
			out = append(out, &r)
		}
	}
	return out
}
