// Copyright (c) 2025 Jeremy Hahn
// SPDX-License-Identifier: AGPL-3.0-only

package rest

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"

	qrdbtransport "github.com/jeremyhahn/go-qrdb/sdk/go/transport"

	"github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
)

// qrdbVectorComponent names this adapter in the errors it returns.
const qrdbVectorComponent = "rest.QRDBVectorClient"

// QRDBVectorClient serves go-qrdb's vector verbs over the SDK's own REST
// transport, so every request carries the headers the transport was built
// with, the platform bearer set by WithAuthToken among them. go-qrdb's REST
// sub-client has no way to add an Authorization header.
//
// Each method keeps the HTTP method, path, query, request body and response
// shape of the matching method in go-qrdb sdk/go transport/rest.
type QRDBVectorClient struct {
	t *Transport
}

var _ qrdbtransport.VectorClient = (*QRDBVectorClient)(nil)

// QRDBVector returns the qrdb vector client bound to this transport.
func (t *Transport) QRDBVector() *QRDBVectorClient {
	return &QRDBVectorClient{t: t}
}

// CreateNamespace creates a vector namespace.
func (c *QRDBVectorClient) CreateNamespace(ctx context.Context, req *qrdbtransport.CreateNamespaceRequest) (*qrdbtransport.CreateNamespaceResponse, error) {
	return qrdbVectorPost[qrdbtransport.CreateNamespaceResponse](ctx, c.t, "CreateNamespace", "/vector/namespace", req)
}

// UpdateNamespace changes a namespace's index parameters and metadata in place,
// keeping every vector.
func (c *QRDBVectorClient) UpdateNamespace(ctx context.Context, req *qrdbtransport.UpdateNamespaceRequest) (*qrdbtransport.UpdateNamespaceResponse, error) {
	return qrdbVectorPost[qrdbtransport.UpdateNamespaceResponse](ctx, c.t, "UpdateNamespace", "/vector/namespace/update", req)
}

// DeleteNamespace deletes a namespace and every vector in it.
func (c *QRDBVectorClient) DeleteNamespace(ctx context.Context, req *qrdbtransport.DeleteNamespaceRequest) (*qrdbtransport.DeleteNamespaceResponse, error) {
	return qrdbVectorPost[qrdbtransport.DeleteNamespaceResponse](ctx, c.t, "DeleteNamespace", "/vector/namespace/delete", req)
}

// UpsertVector inserts or replaces one vector.
func (c *QRDBVectorClient) UpsertVector(ctx context.Context, req *qrdbtransport.UpsertVectorRequest) (*qrdbtransport.UpsertVectorResponse, error) {
	return qrdbVectorPost[qrdbtransport.UpsertVectorResponse](ctx, c.t, "UpsertVector", "/vector/upsert", req)
}

// DeleteVector deletes one vector.
func (c *QRDBVectorClient) DeleteVector(ctx context.Context, req *qrdbtransport.DeleteVectorRequest) (*qrdbtransport.DeleteVectorResponse, error) {
	return qrdbVectorPost[qrdbtransport.DeleteVectorResponse](ctx, c.t, "DeleteVector", "/vector/delete", req)
}

// BatchUpsert inserts or replaces many vectors in one request.
func (c *QRDBVectorClient) BatchUpsert(ctx context.Context, req *qrdbtransport.BatchUpsertRequest) (*qrdbtransport.BatchUpsertResponse, error) {
	return qrdbVectorPost[qrdbtransport.BatchUpsertResponse](ctx, c.t, "BatchUpsert", "/vector/batch/upsert", req)
}

// BatchDeleteVectors deletes many vectors in one request.
func (c *QRDBVectorClient) BatchDeleteVectors(ctx context.Context, req *qrdbtransport.BatchDeleteVectorsRequest) (*qrdbtransport.BatchDeleteVectorsResponse, error) {
	return qrdbVectorPost[qrdbtransport.BatchDeleteVectorsResponse](ctx, c.t, "BatchDeleteVectors", "/vector/batch/delete", req)
}

// UpdateMetadata changes the metadata of a stored vector.
func (c *QRDBVectorClient) UpdateMetadata(ctx context.Context, req *qrdbtransport.UpdateVectorMetadataRequest) (*qrdbtransport.UpdateVectorMetadataResponse, error) {
	return qrdbVectorPost[qrdbtransport.UpdateVectorMetadataResponse](ctx, c.t, "UpdateMetadata", "/vector/metadata", req)
}

// SearchSimilar finds the vectors nearest to a query vector.
func (c *QRDBVectorClient) SearchSimilar(ctx context.Context, req *qrdbtransport.SearchSimilarRequest) (*qrdbtransport.SearchSimilarResponse, error) {
	return qrdbVectorPost[qrdbtransport.SearchSimilarResponse](ctx, c.t, "SearchSimilar", "/vector/search/similar", req)
}

// SearchByMetadata finds vectors by their metadata.
func (c *QRDBVectorClient) SearchByMetadata(ctx context.Context, req *qrdbtransport.SearchByMetadataRequest) (*qrdbtransport.SearchByMetadataResponse, error) {
	return qrdbVectorPost[qrdbtransport.SearchByMetadataResponse](ctx, c.t, "SearchByMetadata", "/vector/search/metadata", req)
}

// HybridSearch searches by similarity and metadata together.
func (c *QRDBVectorClient) HybridSearch(ctx context.Context, req *qrdbtransport.HybridSearchRequest) (*qrdbtransport.HybridSearchResponse, error) {
	return qrdbVectorPost[qrdbtransport.HybridSearchResponse](ctx, c.t, "HybridSearch", "/vector/search/hybrid", req)
}

// SearchByID finds the vectors nearest to a stored one.
func (c *QRDBVectorClient) SearchByID(ctx context.Context, req *qrdbtransport.SearchByIDRequest) (*qrdbtransport.SearchByIDResponse, error) {
	return qrdbVectorPost[qrdbtransport.SearchByIDResponse](ctx, c.t, "SearchByID", "/vector/search/by-id", req)
}

// RebuildIndex rebuilds the index of a namespace.
func (c *QRDBVectorClient) RebuildIndex(ctx context.Context, req *qrdbtransport.RebuildIndexRequest) (*qrdbtransport.RebuildIndexResponse, error) {
	return qrdbVectorPost[qrdbtransport.RebuildIndexResponse](ctx, c.t, "RebuildIndex", "/vector/index/rebuild", req)
}

// CompactNamespace reclaims the storage of deleted vectors.
func (c *QRDBVectorClient) CompactNamespace(ctx context.Context, req *qrdbtransport.CompactNamespaceRequest) (*qrdbtransport.CompactNamespaceResponse, error) {
	return qrdbVectorPost[qrdbtransport.CompactNamespaceResponse](ctx, c.t, "CompactNamespace", "/vector/compact", req)
}

// ListNamespaces lists the vector namespaces.
func (c *QRDBVectorClient) ListNamespaces(ctx context.Context, req *qrdbtransport.ListNamespacesRequest) (*qrdbtransport.ListNamespacesResponse, error) {
	if req == nil {
		return nil, qrdbVectorNilRequest("ListNamespaces")
	}
	q := url.Values{}
	qrdbVectorSetUint(q, "shard_id", req.ShardID)
	return qrdbVectorDo[qrdbtransport.ListNamespacesResponse](ctx, c.t, http.MethodGet, "/vector/namespaces?"+q.Encode(), nil)
}

// GetNamespaceInfo describes one namespace.
func (c *QRDBVectorClient) GetNamespaceInfo(ctx context.Context, req *qrdbtransport.GetNamespaceInfoRequest) (*qrdbtransport.GetNamespaceInfoResponse, error) {
	if req == nil {
		return nil, qrdbVectorNilRequest("GetNamespaceInfo")
	}
	q := url.Values{}
	q.Set("namespace", req.Namespace)
	qrdbVectorSetUint(q, "shard_id", req.ShardID)
	return qrdbVectorDo[qrdbtransport.GetNamespaceInfoResponse](ctx, c.t, http.MethodGet, "/vector/namespace/info?"+q.Encode(), nil)
}

// GetVector reads one vector.
func (c *QRDBVectorClient) GetVector(ctx context.Context, req *qrdbtransport.GetVectorRequest) (*qrdbtransport.GetVectorResponse, error) {
	if req == nil {
		return nil, qrdbVectorNilRequest("GetVector")
	}
	q := url.Values{}
	q.Set("namespace", req.Namespace)
	q.Set("id", strconv.FormatUint(req.ID, 10))
	qrdbVectorSetBool(q, "include_vector", req.IncludeVector)
	qrdbVectorSetBool(q, "include_metadata", req.IncludeMetadata)
	qrdbVectorSetUint(q, "consistency", uint64(req.Consistency))
	qrdbVectorSetUint(q, "shard_id", req.ShardID)
	return qrdbVectorDo[qrdbtransport.GetVectorResponse](ctx, c.t, http.MethodGet, "/vector/get?"+q.Encode(), nil)
}

// ListVectors lists the vectors of a namespace page by page.
func (c *QRDBVectorClient) ListVectors(ctx context.Context, req *qrdbtransport.ListVectorsRequest) (*qrdbtransport.ListVectorsResponse, error) {
	if req == nil {
		return nil, qrdbVectorNilRequest("ListVectors")
	}
	q := url.Values{}
	q.Set("namespace", req.Namespace)
	if req.Limit > 0 {
		q.Set("limit", strconv.Itoa(req.Limit))
	}
	qrdbVectorSetString(q, "cursor", req.Cursor)
	qrdbVectorSetString(q, "id_prefix", req.IDPrefix)
	qrdbVectorSetBool(q, "include_vectors", req.IncludeVectors)
	qrdbVectorSetBool(q, "include_metadata", req.IncludeMetadata)
	qrdbVectorSetUint(q, "consistency", uint64(req.Consistency))
	qrdbVectorSetUint(q, "shard_id", req.ShardID)
	return qrdbVectorDo[qrdbtransport.ListVectorsResponse](ctx, c.t, http.MethodGet, "/vector/list?"+q.Encode(), nil)
}

// GetRebuildProgress reports how far an index rebuild has got.
func (c *QRDBVectorClient) GetRebuildProgress(ctx context.Context, req *qrdbtransport.GetRebuildProgressRequest) (*qrdbtransport.GetRebuildProgressResponse, error) {
	if req == nil {
		return nil, qrdbVectorNilRequest("GetRebuildProgress")
	}
	q := url.Values{}
	q.Set("namespace", req.Namespace)
	qrdbVectorSetString(q, "job_id", req.JobID)
	return qrdbVectorDo[qrdbtransport.GetRebuildProgressResponse](ctx, c.t, http.MethodGet, "/vector/index/rebuild/progress?"+q.Encode(), nil)
}

// GetIndexStats reports the index statistics of a namespace.
func (c *QRDBVectorClient) GetIndexStats(ctx context.Context, req *qrdbtransport.GetIndexStatsRequest) (*qrdbtransport.GetIndexStatsResponse, error) {
	if req == nil {
		return nil, qrdbVectorNilRequest("GetIndexStats")
	}
	q := url.Values{}
	q.Set("namespace", req.Namespace)
	qrdbVectorSetUint(q, "shard_id", req.ShardID)
	return qrdbVectorDo[qrdbtransport.GetIndexStatsResponse](ctx, c.t, http.MethodGet, "/vector/index/stats?"+q.Encode(), nil)
}

// GetCompactionProgress reports how far a compaction has got.
func (c *QRDBVectorClient) GetCompactionProgress(ctx context.Context, req *qrdbtransport.GetCompactionProgressRequest) (*qrdbtransport.GetCompactionProgressResponse, error) {
	if req == nil {
		return nil, qrdbVectorNilRequest("GetCompactionProgress")
	}
	q := url.Values{}
	q.Set("namespace", req.Namespace)
	q.Set("operation_id", req.OperationID)
	qrdbVectorSetUint(q, "shard_id", req.ShardID)
	return qrdbVectorDo[qrdbtransport.GetCompactionProgressResponse](ctx, c.t, http.MethodGet, "/vector/compact/progress?"+q.Encode(), nil)
}

// qrdbVectorPost sends req as the JSON body of a POST and decodes the answer.
func qrdbVectorPost[Resp, Req any](ctx context.Context, t *Transport, op, path string, req *Req) (*Resp, error) {
	if req == nil {
		return nil, qrdbVectorNilRequest(op)
	}
	body, err := json.Marshal(req)
	if err != nil {
		return nil, errors.Wrap(err, errors.CodeInvalidInput, qrdbVectorComponent,
			op+": failed to encode request body")
	}
	return qrdbVectorDo[Resp](ctx, t, http.MethodPost, path, body)
}

// qrdbVectorDo sends one request and decodes its JSON answer. An empty answer
// is an error: every vector verb answers with a body.
func qrdbVectorDo[Resp any](ctx context.Context, t *Transport, method, path string, body []byte) (*Resp, error) {
	resp, err := t.doRawRequest(ctx, method, path, body, nil)
	if err != nil {
		return nil, err
	}
	if len(resp.Body) == 0 {
		return nil, errors.New(errors.CodeInternal, qrdbVectorComponent, "empty response from "+path)
	}
	out := new(Resp)
	if err := json.Unmarshal(resp.Body, out); err != nil {
		return nil, errors.Wrap(err, errors.CodeInternal, qrdbVectorComponent, "failed to decode response")
	}
	return out, nil
}

// qrdbVectorNilRequest is the typed refusal of a nil request.
func qrdbVectorNilRequest(op string) error {
	return errors.New(errors.CodeInvalidInput, qrdbVectorComponent, op+": request is required")
}

// qrdbVectorSetUint sets a numeric parameter; zero is the server's default
// and is left out.
func qrdbVectorSetUint(q url.Values, key string, v uint64) {
	if v > 0 {
		q.Set(key, strconv.FormatUint(v, 10))
	}
}

// qrdbVectorSetBool sets a flag that is on; an absent flag is off.
func qrdbVectorSetBool(q url.Values, key string, v bool) {
	if v {
		q.Set(key, "true")
	}
}

// qrdbVectorSetString sets a parameter that is not empty.
func qrdbVectorSetString(q url.Values, key, v string) {
	if v != "" {
		q.Set(key, v)
	}
}
