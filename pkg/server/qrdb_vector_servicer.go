package server

import (
	"context"

	qrdbservice "github.com/jeremyhahn/go-qrdb/pkg/service"
	"github.com/jeremyhahn/go-qrdb/pkg/tenant"
)

// QRDBVectorServicer returns a vector servicer for the embedded transport
// composer. It resolves the caller's (tenant, database) scope from each call's
// context through the node's scoped service registry, as QRDBTimeSeriesServicer
// does, so a servicer captured before Unseal comes online once the node is
// unsealed. An SDK tenant named with transport.ContextWithTenant is bound under
// go-qrdb's key before the scope resolves; an existing binding wins.
func (s *Server) QRDBVectorServicer() qrdbservice.VectorServicer {
	return newQRDBVectorServicerProxy(s)
}

// qrdbVectorServicerProxy resolves the scoped vector servicer per call. It
// fails closed with QRDBUserServiceUnavailableError{Surface: "vector"} while
// the node is absent or sealed.
type qrdbVectorServicerProxy struct {
	registry *qrdbScopedRegistryHolder
}

var _ qrdbservice.VectorServicer = (*qrdbVectorServicerProxy)(nil)

func newQRDBVectorServicerProxy(s *Server) *qrdbVectorServicerProxy {
	return &qrdbVectorServicerProxy{registry: &qrdbScopedRegistryHolder{s: s}}
}

func (p *qrdbVectorServicerProxy) servicer(ctx context.Context) (context.Context, qrdbservice.VectorServicer, error) {
	ctx = qrdbScopedCallContext(ctx)
	svc, err := p.registry.vectorService(tenant.FromContext(ctx), tenant.DatabaseFromContext(ctx))
	return ctx, svc, err
}

// CreateNamespace implements qrdbservice.VectorServicer.
func (p *qrdbVectorServicerProxy) CreateNamespace(ctx context.Context, req *qrdbservice.CreateNamespaceRequest) (*qrdbservice.CreateNamespaceResponse, error) {
	ctx, svc, err := p.servicer(ctx)
	if err != nil {
		return nil, err
	}
	return svc.CreateNamespace(ctx, req)
}

// DeleteNamespace implements qrdbservice.VectorServicer.
func (p *qrdbVectorServicerProxy) DeleteNamespace(ctx context.Context, req *qrdbservice.DeleteNamespaceRequest) (*qrdbservice.DeleteNamespaceResponse, error) {
	ctx, svc, err := p.servicer(ctx)
	if err != nil {
		return nil, err
	}
	return svc.DeleteNamespace(ctx, req)
}

// ListNamespaces implements qrdbservice.VectorServicer.
func (p *qrdbVectorServicerProxy) ListNamespaces(ctx context.Context, req *qrdbservice.ListNamespacesRequest) (*qrdbservice.ListNamespacesResponse, error) {
	ctx, svc, err := p.servicer(ctx)
	if err != nil {
		return nil, err
	}
	return svc.ListNamespaces(ctx, req)
}

// GetNamespaceInfo implements qrdbservice.VectorServicer.
func (p *qrdbVectorServicerProxy) GetNamespaceInfo(ctx context.Context, req *qrdbservice.GetNamespaceInfoRequest) (*qrdbservice.GetNamespaceInfoResponse, error) {
	ctx, svc, err := p.servicer(ctx)
	if err != nil {
		return nil, err
	}
	return svc.GetNamespaceInfo(ctx, req)
}

// UpsertVector implements qrdbservice.VectorServicer.
func (p *qrdbVectorServicerProxy) UpsertVector(ctx context.Context, req *qrdbservice.UpsertVectorRequest) (*qrdbservice.UpsertVectorResponse, error) {
	ctx, svc, err := p.servicer(ctx)
	if err != nil {
		return nil, err
	}
	return svc.UpsertVector(ctx, req)
}

// GetVector implements qrdbservice.VectorServicer.
func (p *qrdbVectorServicerProxy) GetVector(ctx context.Context, req *qrdbservice.GetVectorRequest) (*qrdbservice.GetVectorResponse, error) {
	ctx, svc, err := p.servicer(ctx)
	if err != nil {
		return nil, err
	}
	return svc.GetVector(ctx, req)
}

// DeleteVector implements qrdbservice.VectorServicer.
func (p *qrdbVectorServicerProxy) DeleteVector(ctx context.Context, req *qrdbservice.DeleteVectorRequest) (*qrdbservice.DeleteVectorResponse, error) {
	ctx, svc, err := p.servicer(ctx)
	if err != nil {
		return nil, err
	}
	return svc.DeleteVector(ctx, req)
}

// BatchUpsert implements qrdbservice.VectorServicer.
func (p *qrdbVectorServicerProxy) BatchUpsert(ctx context.Context, req *qrdbservice.BatchUpsertRequest) (*qrdbservice.BatchUpsertResponse, error) {
	ctx, svc, err := p.servicer(ctx)
	if err != nil {
		return nil, err
	}
	return svc.BatchUpsert(ctx, req)
}

// BatchDeleteVectors implements qrdbservice.VectorServicer.
func (p *qrdbVectorServicerProxy) BatchDeleteVectors(ctx context.Context, req *qrdbservice.BatchDeleteVectorsRequest) (*qrdbservice.BatchDeleteVectorsResponse, error) {
	ctx, svc, err := p.servicer(ctx)
	if err != nil {
		return nil, err
	}
	return svc.BatchDeleteVectors(ctx, req)
}

// ListVectors implements qrdbservice.VectorServicer.
func (p *qrdbVectorServicerProxy) ListVectors(ctx context.Context, req *qrdbservice.ListVectorsRequest) (*qrdbservice.ListVectorsResponse, error) {
	ctx, svc, err := p.servicer(ctx)
	if err != nil {
		return nil, err
	}
	return svc.ListVectors(ctx, req)
}

// UpdateMetadata implements qrdbservice.VectorServicer.
func (p *qrdbVectorServicerProxy) UpdateMetadata(ctx context.Context, req *qrdbservice.UpdateVectorMetadataRequest) (*qrdbservice.UpdateVectorMetadataResponse, error) {
	ctx, svc, err := p.servicer(ctx)
	if err != nil {
		return nil, err
	}
	return svc.UpdateMetadata(ctx, req)
}

// SearchSimilar implements qrdbservice.VectorServicer.
func (p *qrdbVectorServicerProxy) SearchSimilar(ctx context.Context, req *qrdbservice.SearchSimilarRequest) (*qrdbservice.SearchSimilarResponse, error) {
	ctx, svc, err := p.servicer(ctx)
	if err != nil {
		return nil, err
	}
	return svc.SearchSimilar(ctx, req)
}

// SearchByMetadata implements qrdbservice.VectorServicer.
func (p *qrdbVectorServicerProxy) SearchByMetadata(ctx context.Context, req *qrdbservice.SearchByMetadataRequest) (*qrdbservice.SearchByMetadataResponse, error) {
	ctx, svc, err := p.servicer(ctx)
	if err != nil {
		return nil, err
	}
	return svc.SearchByMetadata(ctx, req)
}

// HybridSearch implements qrdbservice.VectorServicer.
func (p *qrdbVectorServicerProxy) HybridSearch(ctx context.Context, req *qrdbservice.HybridSearchRequest) (*qrdbservice.HybridSearchResponse, error) {
	ctx, svc, err := p.servicer(ctx)
	if err != nil {
		return nil, err
	}
	return svc.HybridSearch(ctx, req)
}

// SearchByID implements qrdbservice.VectorServicer.
func (p *qrdbVectorServicerProxy) SearchByID(ctx context.Context, req *qrdbservice.SearchByIDRequest) (*qrdbservice.SearchByIDResponse, error) {
	ctx, svc, err := p.servicer(ctx)
	if err != nil {
		return nil, err
	}
	return svc.SearchByID(ctx, req)
}

// RebuildIndex implements qrdbservice.VectorServicer.
func (p *qrdbVectorServicerProxy) RebuildIndex(ctx context.Context, req *qrdbservice.RebuildIndexRequest) (*qrdbservice.RebuildIndexResponse, error) {
	ctx, svc, err := p.servicer(ctx)
	if err != nil {
		return nil, err
	}
	return svc.RebuildIndex(ctx, req)
}

// GetRebuildProgress implements qrdbservice.VectorServicer.
func (p *qrdbVectorServicerProxy) GetRebuildProgress(ctx context.Context, req *qrdbservice.GetRebuildProgressRequest) (*qrdbservice.GetRebuildProgressResponse, error) {
	ctx, svc, err := p.servicer(ctx)
	if err != nil {
		return nil, err
	}
	return svc.GetRebuildProgress(ctx, req)
}

// GetIndexStats implements qrdbservice.VectorServicer.
func (p *qrdbVectorServicerProxy) GetIndexStats(ctx context.Context, req *qrdbservice.GetIndexStatsRequest) (*qrdbservice.GetIndexStatsResponse, error) {
	ctx, svc, err := p.servicer(ctx)
	if err != nil {
		return nil, err
	}
	return svc.GetIndexStats(ctx, req)
}

// CompactNamespace implements qrdbservice.VectorServicer.
func (p *qrdbVectorServicerProxy) CompactNamespace(ctx context.Context, req *qrdbservice.CompactNamespaceRequest) (*qrdbservice.CompactNamespaceResponse, error) {
	ctx, svc, err := p.servicer(ctx)
	if err != nil {
		return nil, err
	}
	return svc.CompactNamespace(ctx, req)
}

// GetCompactionProgress implements qrdbservice.VectorServicer.
func (p *qrdbVectorServicerProxy) GetCompactionProgress(ctx context.Context, req *qrdbservice.GetCompactionProgressRequest) (*qrdbservice.GetCompactionProgressResponse, error) {
	ctx, svc, err := p.servicer(ctx)
	if err != nil {
		return nil, err
	}
	return svc.GetCompactionProgress(ctx, req)
}
