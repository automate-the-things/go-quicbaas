// Copyright (c) 2025 Jeremy Hahn
// SPDX-License-Identifier: AGPL-3.0-only

package quicbaas

import (
	"context"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	qrdbtransport "github.com/jeremyhahn/go-qrdb/sdk/go/transport"
	"google.golang.org/grpc/metadata"

	sdkerrors "github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
)

// qrdbVectorBound forwards every go-qrdb vector RPC after binding the call's
// context. Over gRPC and Unix it carries the configured WithAuthToken bearer
// (go-qrdb's own gRPC and Unix transports install no bearer interceptor but
// forward outgoing-context metadata); on the embedded transport it binds the
// tenant the call acts for. A bind that fails refuses the call before it
// reaches go-qrdb.
type qrdbVectorBound struct {
	next qrdbtransport.VectorClient
	bind func(context.Context) (context.Context, error)
}

var _ qrdbtransport.VectorClient = (*qrdbVectorBound)(nil)

// newQRDBVectorBearer sends token as the call's only authorization value.
func newQRDBVectorBearer(next qrdbtransport.VectorClient, token string) *qrdbVectorBound {
	bearer := "Bearer " + token
	return &qrdbVectorBound{next: next, bind: func(ctx context.Context) (context.Context, error) {
		return withSingleAuthorization(ctx, bearer), nil
	}}
}

// withSingleAuthorization returns a child of ctx whose outgoing metadata is a
// copy of ctx's with exactly one authorization value, bearer. An
// authorization value already on ctx (another session's bearer on a reused
// context) is replaced, never sent ahead of the configured one; every other
// key is kept, and ctx itself is left unchanged.
func withSingleAuthorization(ctx context.Context, bearer string) context.Context {
	md, _ := metadata.FromOutgoingContext(ctx)
	md = md.Copy()
	md.Set("authorization", bearer)
	return metadata.NewOutgoingContext(ctx, md)
}

// newQRDBVectorEmbedded binds the tenant an embedded vector call acts for,
// by the rules of the embedded tenant DEK client: the tenant the call's
// context binds (its go-qrdb tenant, its QuicBaaS SDK tenant from
// transport.ContextWithTenant, or its authenticated identity's tenant;
// sources that disagree are refused as forbidden), else tenant, the client's
// WithTenant default. An authenticated identity that carries no tenant is
// refused whatever else the context binds. A call with no tenant at all is
// refused with an invalid-input error.
func newQRDBVectorEmbedded(next qrdbtransport.VectorClient, tenant string) *qrdbVectorBound {
	if tenant != "" {
		tenant = qrdbsdk.NormalizeTenantID(tenant)
	}
	return &qrdbVectorBound{next: next, bind: func(ctx context.Context) (context.Context, error) {
		if identity := qrdbsdk.IdentityFromContext(ctx); identity != nil && identity.TenantID == "" {
			return nil, sdkerrors.NewForbidden("Search().QRDBVector",
				"the call's authenticated identity carries no tenant")
		}
		id, bound, err := qrdbCallTenant(ctx)
		if err != nil {
			return nil, err
		}
		if bound {
			return qrdbsdk.ContextWithTenant(ctx, qrdbsdk.NormalizeTenantID(id)), nil
		}
		if tenant != "" {
			return qrdbsdk.ContextWithTenant(ctx, tenant), nil
		}
		return nil, sdkerrors.NewInvalidInput("Search().QRDBVector",
			"an embedded vector call names no tenant; bind one with qrdbsdk.ContextWithTenant, transport.ContextWithTenant or WithTenant")
	}}
}

func (b *qrdbVectorBound) CreateNamespace(ctx context.Context, req *qrdbtransport.CreateNamespaceRequest) (*qrdbtransport.CreateNamespaceResponse, error) {
	ctx, err := b.bind(ctx)
	if err != nil {
		return nil, err
	}
	return b.next.CreateNamespace(ctx, req)
}

func (b *qrdbVectorBound) DeleteNamespace(ctx context.Context, req *qrdbtransport.DeleteNamespaceRequest) (*qrdbtransport.DeleteNamespaceResponse, error) {
	ctx, err := b.bind(ctx)
	if err != nil {
		return nil, err
	}
	return b.next.DeleteNamespace(ctx, req)
}

func (b *qrdbVectorBound) ListNamespaces(ctx context.Context, req *qrdbtransport.ListNamespacesRequest) (*qrdbtransport.ListNamespacesResponse, error) {
	ctx, err := b.bind(ctx)
	if err != nil {
		return nil, err
	}
	return b.next.ListNamespaces(ctx, req)
}

func (b *qrdbVectorBound) GetNamespaceInfo(ctx context.Context, req *qrdbtransport.GetNamespaceInfoRequest) (*qrdbtransport.GetNamespaceInfoResponse, error) {
	ctx, err := b.bind(ctx)
	if err != nil {
		return nil, err
	}
	return b.next.GetNamespaceInfo(ctx, req)
}

func (b *qrdbVectorBound) UpsertVector(ctx context.Context, req *qrdbtransport.UpsertVectorRequest) (*qrdbtransport.UpsertVectorResponse, error) {
	ctx, err := b.bind(ctx)
	if err != nil {
		return nil, err
	}
	return b.next.UpsertVector(ctx, req)
}

func (b *qrdbVectorBound) GetVector(ctx context.Context, req *qrdbtransport.GetVectorRequest) (*qrdbtransport.GetVectorResponse, error) {
	ctx, err := b.bind(ctx)
	if err != nil {
		return nil, err
	}
	return b.next.GetVector(ctx, req)
}

func (b *qrdbVectorBound) DeleteVector(ctx context.Context, req *qrdbtransport.DeleteVectorRequest) (*qrdbtransport.DeleteVectorResponse, error) {
	ctx, err := b.bind(ctx)
	if err != nil {
		return nil, err
	}
	return b.next.DeleteVector(ctx, req)
}

func (b *qrdbVectorBound) BatchUpsert(ctx context.Context, req *qrdbtransport.BatchUpsertRequest) (*qrdbtransport.BatchUpsertResponse, error) {
	ctx, err := b.bind(ctx)
	if err != nil {
		return nil, err
	}
	return b.next.BatchUpsert(ctx, req)
}

func (b *qrdbVectorBound) BatchDeleteVectors(ctx context.Context, req *qrdbtransport.BatchDeleteVectorsRequest) (*qrdbtransport.BatchDeleteVectorsResponse, error) {
	ctx, err := b.bind(ctx)
	if err != nil {
		return nil, err
	}
	return b.next.BatchDeleteVectors(ctx, req)
}

func (b *qrdbVectorBound) ListVectors(ctx context.Context, req *qrdbtransport.ListVectorsRequest) (*qrdbtransport.ListVectorsResponse, error) {
	ctx, err := b.bind(ctx)
	if err != nil {
		return nil, err
	}
	return b.next.ListVectors(ctx, req)
}

func (b *qrdbVectorBound) UpdateMetadata(ctx context.Context, req *qrdbtransport.UpdateVectorMetadataRequest) (*qrdbtransport.UpdateVectorMetadataResponse, error) {
	ctx, err := b.bind(ctx)
	if err != nil {
		return nil, err
	}
	return b.next.UpdateMetadata(ctx, req)
}

func (b *qrdbVectorBound) SearchSimilar(ctx context.Context, req *qrdbtransport.SearchSimilarRequest) (*qrdbtransport.SearchSimilarResponse, error) {
	ctx, err := b.bind(ctx)
	if err != nil {
		return nil, err
	}
	return b.next.SearchSimilar(ctx, req)
}

func (b *qrdbVectorBound) SearchByMetadata(ctx context.Context, req *qrdbtransport.SearchByMetadataRequest) (*qrdbtransport.SearchByMetadataResponse, error) {
	ctx, err := b.bind(ctx)
	if err != nil {
		return nil, err
	}
	return b.next.SearchByMetadata(ctx, req)
}

func (b *qrdbVectorBound) HybridSearch(ctx context.Context, req *qrdbtransport.HybridSearchRequest) (*qrdbtransport.HybridSearchResponse, error) {
	ctx, err := b.bind(ctx)
	if err != nil {
		return nil, err
	}
	return b.next.HybridSearch(ctx, req)
}

func (b *qrdbVectorBound) SearchByID(ctx context.Context, req *qrdbtransport.SearchByIDRequest) (*qrdbtransport.SearchByIDResponse, error) {
	ctx, err := b.bind(ctx)
	if err != nil {
		return nil, err
	}
	return b.next.SearchByID(ctx, req)
}

func (b *qrdbVectorBound) RebuildIndex(ctx context.Context, req *qrdbtransport.RebuildIndexRequest) (*qrdbtransport.RebuildIndexResponse, error) {
	ctx, err := b.bind(ctx)
	if err != nil {
		return nil, err
	}
	return b.next.RebuildIndex(ctx, req)
}

func (b *qrdbVectorBound) GetRebuildProgress(ctx context.Context, req *qrdbtransport.GetRebuildProgressRequest) (*qrdbtransport.GetRebuildProgressResponse, error) {
	ctx, err := b.bind(ctx)
	if err != nil {
		return nil, err
	}
	return b.next.GetRebuildProgress(ctx, req)
}

func (b *qrdbVectorBound) GetIndexStats(ctx context.Context, req *qrdbtransport.GetIndexStatsRequest) (*qrdbtransport.GetIndexStatsResponse, error) {
	ctx, err := b.bind(ctx)
	if err != nil {
		return nil, err
	}
	return b.next.GetIndexStats(ctx, req)
}

func (b *qrdbVectorBound) CompactNamespace(ctx context.Context, req *qrdbtransport.CompactNamespaceRequest) (*qrdbtransport.CompactNamespaceResponse, error) {
	ctx, err := b.bind(ctx)
	if err != nil {
		return nil, err
	}
	return b.next.CompactNamespace(ctx, req)
}

func (b *qrdbVectorBound) GetCompactionProgress(ctx context.Context, req *qrdbtransport.GetCompactionProgressRequest) (*qrdbtransport.GetCompactionProgressResponse, error) {
	ctx, err := b.bind(ctx)
	if err != nil {
		return nil, err
	}
	return b.next.GetCompactionProgress(ctx, req)
}
