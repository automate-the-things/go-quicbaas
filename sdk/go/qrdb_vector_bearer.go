// Copyright (c) 2025 Jeremy Hahn
// SPDX-License-Identifier: AGPL-3.0-only

package quicbaas

import (
	"context"

	qrdbtransport "github.com/jeremyhahn/go-qrdb/sdk/go/transport"
	"google.golang.org/grpc/metadata"
)

// qrdbVectorBearer adds the configured WithAuthToken bearer to every go-qrdb
// vector RPC over gRPC or Unix, as qrdbTimeSeriesBearer does for the
// time-series RPCs: go-qrdb's own gRPC and Unix transports install no bearer
// interceptor but forward outgoing-context metadata.
type qrdbVectorBearer struct {
	next  qrdbtransport.VectorClient
	token string
}

var _ qrdbtransport.VectorClient = (*qrdbVectorBearer)(nil)

func (b *qrdbVectorBearer) ctx(ctx context.Context) context.Context {
	return metadata.AppendToOutgoingContext(ctx, "authorization", "Bearer "+b.token)
}

func (b *qrdbVectorBearer) CreateNamespace(ctx context.Context, req *qrdbtransport.CreateNamespaceRequest) (*qrdbtransport.CreateNamespaceResponse, error) {
	return b.next.CreateNamespace(b.ctx(ctx), req)
}

func (b *qrdbVectorBearer) DeleteNamespace(ctx context.Context, req *qrdbtransport.DeleteNamespaceRequest) (*qrdbtransport.DeleteNamespaceResponse, error) {
	return b.next.DeleteNamespace(b.ctx(ctx), req)
}

func (b *qrdbVectorBearer) ListNamespaces(ctx context.Context, req *qrdbtransport.ListNamespacesRequest) (*qrdbtransport.ListNamespacesResponse, error) {
	return b.next.ListNamespaces(b.ctx(ctx), req)
}

func (b *qrdbVectorBearer) GetNamespaceInfo(ctx context.Context, req *qrdbtransport.GetNamespaceInfoRequest) (*qrdbtransport.GetNamespaceInfoResponse, error) {
	return b.next.GetNamespaceInfo(b.ctx(ctx), req)
}

func (b *qrdbVectorBearer) UpsertVector(ctx context.Context, req *qrdbtransport.UpsertVectorRequest) (*qrdbtransport.UpsertVectorResponse, error) {
	return b.next.UpsertVector(b.ctx(ctx), req)
}

func (b *qrdbVectorBearer) GetVector(ctx context.Context, req *qrdbtransport.GetVectorRequest) (*qrdbtransport.GetVectorResponse, error) {
	return b.next.GetVector(b.ctx(ctx), req)
}

func (b *qrdbVectorBearer) DeleteVector(ctx context.Context, req *qrdbtransport.DeleteVectorRequest) (*qrdbtransport.DeleteVectorResponse, error) {
	return b.next.DeleteVector(b.ctx(ctx), req)
}

func (b *qrdbVectorBearer) BatchUpsert(ctx context.Context, req *qrdbtransport.BatchUpsertRequest) (*qrdbtransport.BatchUpsertResponse, error) {
	return b.next.BatchUpsert(b.ctx(ctx), req)
}

func (b *qrdbVectorBearer) BatchDeleteVectors(ctx context.Context, req *qrdbtransport.BatchDeleteVectorsRequest) (*qrdbtransport.BatchDeleteVectorsResponse, error) {
	return b.next.BatchDeleteVectors(b.ctx(ctx), req)
}

func (b *qrdbVectorBearer) ListVectors(ctx context.Context, req *qrdbtransport.ListVectorsRequest) (*qrdbtransport.ListVectorsResponse, error) {
	return b.next.ListVectors(b.ctx(ctx), req)
}

func (b *qrdbVectorBearer) UpdateMetadata(ctx context.Context, req *qrdbtransport.UpdateVectorMetadataRequest) (*qrdbtransport.UpdateVectorMetadataResponse, error) {
	return b.next.UpdateMetadata(b.ctx(ctx), req)
}

func (b *qrdbVectorBearer) SearchSimilar(ctx context.Context, req *qrdbtransport.SearchSimilarRequest) (*qrdbtransport.SearchSimilarResponse, error) {
	return b.next.SearchSimilar(b.ctx(ctx), req)
}

func (b *qrdbVectorBearer) SearchByMetadata(ctx context.Context, req *qrdbtransport.SearchByMetadataRequest) (*qrdbtransport.SearchByMetadataResponse, error) {
	return b.next.SearchByMetadata(b.ctx(ctx), req)
}

func (b *qrdbVectorBearer) HybridSearch(ctx context.Context, req *qrdbtransport.HybridSearchRequest) (*qrdbtransport.HybridSearchResponse, error) {
	return b.next.HybridSearch(b.ctx(ctx), req)
}

func (b *qrdbVectorBearer) SearchByID(ctx context.Context, req *qrdbtransport.SearchByIDRequest) (*qrdbtransport.SearchByIDResponse, error) {
	return b.next.SearchByID(b.ctx(ctx), req)
}

func (b *qrdbVectorBearer) RebuildIndex(ctx context.Context, req *qrdbtransport.RebuildIndexRequest) (*qrdbtransport.RebuildIndexResponse, error) {
	return b.next.RebuildIndex(b.ctx(ctx), req)
}

func (b *qrdbVectorBearer) GetRebuildProgress(ctx context.Context, req *qrdbtransport.GetRebuildProgressRequest) (*qrdbtransport.GetRebuildProgressResponse, error) {
	return b.next.GetRebuildProgress(b.ctx(ctx), req)
}

func (b *qrdbVectorBearer) GetIndexStats(ctx context.Context, req *qrdbtransport.GetIndexStatsRequest) (*qrdbtransport.GetIndexStatsResponse, error) {
	return b.next.GetIndexStats(b.ctx(ctx), req)
}

func (b *qrdbVectorBearer) CompactNamespace(ctx context.Context, req *qrdbtransport.CompactNamespaceRequest) (*qrdbtransport.CompactNamespaceResponse, error) {
	return b.next.CompactNamespace(b.ctx(ctx), req)
}

func (b *qrdbVectorBearer) GetCompactionProgress(ctx context.Context, req *qrdbtransport.GetCompactionProgressRequest) (*qrdbtransport.GetCompactionProgressResponse, error) {
	return b.next.GetCompactionProgress(b.ctx(ctx), req)
}
