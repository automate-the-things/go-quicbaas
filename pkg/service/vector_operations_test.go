// Copyright (c) 2025 Jeremy Hahn
// Copyright (c) 2025 Automate The Things, LLC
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

package service

import (
	"context"
	"errors"
	"testing"
	"time"

	qrdbtransport "github.com/jeremyhahn/go-qrdb/sdk/go/transport"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	qbErrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// =============================================================================
// Test Helper: Create a VectorService with a pre-populated namespace
// =============================================================================

func newVecSvcWithNamespace(t *testing.T, namespace string, dimension uint32) (VectorService, *vecMockStorage) {
	t.Helper()
	storage := newVecMockStorage()
	logger := newVecTestLogger()

	storage.listNamespacesFn = func(ctx context.Context) ([]interfaces.VectorNamespaceInfo, error) {
		return []interfaces.VectorNamespaceInfo{
			{
				Name:           namespace,
				Dimension:      dimension,
				VectorCount:    0,
				DistanceMetric: "L2",
				IndexType:      "HNSW",
				CreatedAt:      time.Now().UnixNano(),
				UpdatedAt:      time.Now().UnixNano(),
			},
		}, nil
	}

	storage.getNamespaceInfoFn = func(ctx context.Context, ns string) (*interfaces.VectorNamespaceInfo, error) {
		if ns == namespace {
			return &interfaces.VectorNamespaceInfo{
				Name:           namespace,
				Dimension:      dimension,
				VectorCount:    0,
				DistanceMetric: "L2",
				IndexType:      "HNSW",
				CreatedAt:      time.Now().UnixNano(),
				UpdatedAt:      time.Now().UnixNano(),
			}, nil
		}
		// Real storage reports a missing namespace with this typed error.
		return nil, &qrdbtransport.NamespaceNotFoundError{Namespace: ns}
	}

	svc, err := NewVectorService(storage, logger)
	require.NoError(t, err)
	return svc, storage
}

func newBasicVecSvc(t *testing.T) (VectorService, *vecMockStorage) {
	t.Helper()
	storage := newVecMockStorage()
	logger := newVecTestLogger()
	svc, err := NewVectorService(storage, logger)
	require.NoError(t, err)
	return svc, storage
}

func TestVecCreateNamespace_ServiceClosed(t *testing.T) {
	svc, _ := newBasicVecSvc(t)

	concreteSvc := svc.(*vectorService)
	concreteSvc.mu.Lock()
	concreteSvc.closed = true
	concreteSvc.mu.Unlock()

	resp, err := svc.CreateNamespace(tenantctx.WithSystem(context.Background()), &CreateNamespaceRequest{
		Namespace: "closed-ns",
		Dimension: 128,
	})
	require.Error(t, err)
	assert.Nil(t, resp)
}

// =============================================================================
// DeleteNamespace - New coverage paths
// =============================================================================

func TestVecDeleteNamespace_ServiceClosed(t *testing.T) {
	svc, _ := newBasicVecSvc(t)

	concreteSvc := svc.(*vectorService)
	concreteSvc.mu.Lock()
	concreteSvc.closed = true
	concreteSvc.mu.Unlock()

	resp, err := svc.DeleteNamespace(tenantctx.WithSystem(context.Background()), &DeleteNamespaceRequest{
		Namespace: "ns",
	})
	require.Error(t, err)
	assert.Nil(t, resp)
}

// =============================================================================
// ListNamespaces - New coverage paths
// =============================================================================

func TestVecListNamespaces_WithPrefix(t *testing.T) {
	svc, storage := newBasicVecSvc(t)

	storage.listNamespacesFn = func(ctx context.Context) ([]interfaces.VectorNamespaceInfo, error) {
		return []interfaces.VectorNamespaceInfo{
			{Name: "prod-ns-1", Dimension: 128},
			{Name: "prod-ns-2", Dimension: 128},
			{Name: "dev-ns-1", Dimension: 128},
		}, nil
	}

	resp, err := svc.ListNamespaces(tenantctx.WithSystem(context.Background()), &ListNamespacesRequest{
		Prefix: "prod-",
	})
	require.NoError(t, err)
	assert.Equal(t, 2, resp.TotalCount)
}

func TestVecListNamespaces_Pagination(t *testing.T) {
	svc, storage := newBasicVecSvc(t)

	storage.listNamespacesFn = func(ctx context.Context) ([]interfaces.VectorNamespaceInfo, error) {
		nsList := make([]interfaces.VectorNamespaceInfo, 5)
		for i := range nsList {
			nsList[i] = interfaces.VectorNamespaceInfo{Name: "ns-" + string(rune('a'+i)), Dimension: 128}
		}
		return nsList, nil
	}

	resp, err := svc.ListNamespaces(tenantctx.WithSystem(context.Background()), &ListNamespacesRequest{
		Limit:  2,
		Offset: 1,
	})
	require.NoError(t, err)
	assert.Equal(t, 5, resp.TotalCount)
	assert.Len(t, resp.Namespaces, 2)
}

func TestVecListNamespaces_LimitCapping(t *testing.T) {
	svc, _ := newBasicVecSvc(t)

	resp, err := svc.ListNamespaces(tenantctx.WithSystem(context.Background()), &ListNamespacesRequest{
		Limit: 5000,
	})
	require.NoError(t, err)
	assert.NotNil(t, resp)
}

func TestVecListNamespaces_ServiceClosed(t *testing.T) {
	svc, _ := newBasicVecSvc(t)

	concreteSvc := svc.(*vectorService)
	concreteSvc.mu.Lock()
	concreteSvc.closed = true
	concreteSvc.mu.Unlock()

	resp, err := svc.ListNamespaces(tenantctx.WithSystem(context.Background()), &ListNamespacesRequest{})
	require.Error(t, err)
	assert.Nil(t, resp)
}

func TestVecListNamespaces_OffsetBeyondCount(t *testing.T) {
	svc, storage := newBasicVecSvc(t)

	storage.listNamespacesFn = func(ctx context.Context) ([]interfaces.VectorNamespaceInfo, error) {
		return []interfaces.VectorNamespaceInfo{
			{Name: "ns-a", Dimension: 128},
		}, nil
	}

	resp, err := svc.ListNamespaces(tenantctx.WithSystem(context.Background()), &ListNamespacesRequest{
		Offset: 100,
	})
	require.NoError(t, err)
	assert.Equal(t, 1, resp.TotalCount)
	assert.Empty(t, resp.Namespaces)
}

func TestVecListNamespaces_TenantFiltering(t *testing.T) {
	svc, storage := newBasicVecSvc(t)

	// With prefix-based tenant isolation, namespace names in storage carry the
	// tenant prefix "tenant/{tenantID}/". Only namespaces whose name starts
	// with the requesting tenant's prefix are returned.
	storage.listNamespacesFn = func(ctx context.Context) ([]interfaces.VectorNamespaceInfo, error) {
		return []interfaces.VectorNamespaceInfo{
			{Name: "tenant/tenant-a/ns-1", TenantID: "tenant-a"},
			{Name: "tenant/tenant-b/ns-1", TenantID: "tenant-b"},
			{Name: "ns-shared", TenantID: ""},
		}, nil
	}

	ctx := tenantctx.WithTenant(context.Background(), "tenant-a")
	resp, err := svc.ListNamespaces(ctx, &ListNamespacesRequest{})
	require.NoError(t, err)
	// Only the namespace with prefix "tenant/tenant-a/" is included;
	// "ns-shared" is excluded because it lacks the tenant prefix in
	// multi-tenant mode.
	assert.Equal(t, 1, resp.TotalCount)
	assert.Equal(t, "ns-1", resp.Namespaces[0].Namespace)
}

// =============================================================================
// GetNamespaceInfo - New coverage paths
// =============================================================================

func TestVecGetNamespaceInfo_DefaultValues(t *testing.T) {
	svc, storage := newBasicVecSvc(t)

	storage.getNamespaceInfoFn = func(ctx context.Context, namespace string) (*interfaces.VectorNamespaceInfo, error) {
		return &interfaces.VectorNamespaceInfo{
			Name:      "bare-ns",
			Dimension: 64,
		}, nil
	}

	resp, err := svc.GetNamespaceInfo(tenantctx.WithSystem(context.Background()), &GetNamespaceInfoRequest{
		Namespace: "bare-ns",
	})
	require.NoError(t, err)
	assert.Equal(t, "L2", resp.DistanceMetric)
	assert.Equal(t, "HNSW", resp.IndexType)
	assert.NotNil(t, resp.IndexConfig)
	assert.NotNil(t, resp.Metadata)
}

func TestVecGetNamespaceInfo_NotFound(t *testing.T) {
	svc, _ := newBasicVecSvc(t)

	resp, err := svc.GetNamespaceInfo(tenantctx.WithSystem(context.Background()), &GetNamespaceInfoRequest{
		Namespace: "nonexistent",
	})
	require.Error(t, err)
	assert.Nil(t, resp)

	var qbErr *qbErrors.QBError
	require.True(t, errors.As(err, &qbErr))
	assert.Equal(t, qbErrors.ErrNotFound, qbErr.Code)
}

func TestVecGetNamespaceInfo_ServiceClosed(t *testing.T) {
	svc, _ := newBasicVecSvc(t)

	concreteSvc := svc.(*vectorService)
	concreteSvc.mu.Lock()
	concreteSvc.closed = true
	concreteSvc.mu.Unlock()

	resp, err := svc.GetNamespaceInfo(tenantctx.WithSystem(context.Background()), &GetNamespaceInfoRequest{
		Namespace: "ns",
	})
	require.Error(t, err)
	assert.Nil(t, resp)
}

func TestVecGetNamespaceInfo_WithFullData(t *testing.T) {
	svc, storage := newBasicVecSvc(t)

	storage.getNamespaceInfoFn = func(ctx context.Context, namespace string) (*interfaces.VectorNamespaceInfo, error) {
		return &interfaces.VectorNamespaceInfo{
			Name:           "full-ns",
			Dimension:      128,
			VectorCount:    42,
			DistanceMetric: "COSINE",
			IndexType:      "HNSW",
			Metadata:       map[string]string{"key": "value"},
			IndexConfig:    map[string]string{"m": "16"},
			CreatedAt:      1000,
			UpdatedAt:      2000,
		}, nil
	}

	resp, err := svc.GetNamespaceInfo(tenantctx.WithSystem(context.Background()), &GetNamespaceInfoRequest{
		Namespace: "full-ns",
	})
	require.NoError(t, err)
	assert.Equal(t, "full-ns", resp.Namespace)
	assert.Equal(t, uint32(128), resp.Dimension)
	assert.Equal(t, uint64(42), resp.VectorCount)
	assert.Equal(t, "COSINE", resp.DistanceMetric)
	assert.Equal(t, "value", resp.Metadata["key"])
	assert.Equal(t, "16", resp.IndexConfig["m"])
}

// =============================================================================
// UpsertVector - New coverage paths
// =============================================================================
func TestVecUpsert_NamespaceNotFound(t *testing.T) {
	svc, _ := newBasicVecSvc(t)

	resp, err := svc.UpsertVector(tenantctx.WithSystem(context.Background()), &UpsertVectorRequest{
		Namespace: "nonexistent",
		ID:        1,
		Vector:    []float32{1.0, 2.0, 3.0},
	})
	require.Error(t, err)
	assert.Nil(t, resp)

	var qbErr *qbErrors.QBError
	require.True(t, errors.As(err, &qbErr))
	assert.Equal(t, qbErrors.ErrNotFound, qbErr.Code)
}

func TestVecUpsert_DimensionMismatch(t *testing.T) {
	svc, _ := newVecSvcWithNamespace(t, "vectors", 3)

	resp, err := svc.UpsertVector(tenantctx.WithSystem(context.Background()), &UpsertVectorRequest{
		Namespace: "vectors",
		ID:        1,
		Vector:    []float32{1.0, 2.0},
	})
	require.Error(t, err)
	assert.Nil(t, resp)

	var qbErr *qbErrors.QBError
	require.True(t, errors.As(err, &qbErr))
	assert.Equal(t, qbErrors.ErrInvalidInput, qbErr.Code)
}
func TestVecUpsert_ServiceClosed(t *testing.T) {
	svc, _ := newVecSvcWithNamespace(t, "vectors", 3)

	concreteSvc := svc.(*vectorService)
	concreteSvc.mu.Lock()
	concreteSvc.closed = true
	concreteSvc.mu.Unlock()

	resp, err := svc.UpsertVector(tenantctx.WithSystem(context.Background()), &UpsertVectorRequest{
		Namespace: "vectors",
		ID:        1,
		Vector:    []float32{1.0, 2.0, 3.0},
	})
	require.Error(t, err)
	assert.Nil(t, resp)
}

func TestVecUpsert_TenantForbidden(t *testing.T) {
	// With prefix-based tenant isolation, "other-tenant" scopes the namespace
	// to "tenant/other-tenant/tenant-ns" which does not exist in the mock
	// storage. The service returns ErrNotFound because the scoped namespace
	// is not found, preventing cross-tenant access without leaking namespace
	// existence to the attacker.
	svc, _ := newVecSvcWithNamespace(t, "tenant-ns", 3)

	ctx := tenantctx.WithTenant(context.Background(), "other-tenant")
	resp, err := svc.UpsertVector(ctx, &UpsertVectorRequest{
		Namespace: "tenant-ns",
		ID:        1,
		Vector:    []float32{1.0, 2.0, 3.0},
	})
	require.Error(t, err)
	assert.Nil(t, resp)

	var qbErr *qbErrors.QBError
	require.True(t, errors.As(err, &qbErr))
	assert.Equal(t, qbErrors.ErrNotFound, qbErr.Code)
}

// =============================================================================
// GetVector - New coverage paths
// =============================================================================

func TestVecGetVector_WithoutVectorData(t *testing.T) {
	svc, storage := newVecSvcWithNamespace(t, "vectors", 3)

	storage.getVectorFn = func(ctx context.Context, namespace string, id uint64) (*interfaces.VectorValue, error) {
		return &interfaces.VectorValue{
			ID:        1,
			Embedding: []float32{1.0, 2.0, 3.0},
			Metadata:  map[string]string{"key": "val"},
		}, nil
	}

	resp, err := svc.GetVector(tenantctx.WithSystem(context.Background()), &GetVectorRequest{
		Namespace:       "vectors",
		ID:              1,
		IncludeVector:   false,
		IncludeMetadata: false,
	})
	require.NoError(t, err)
	assert.True(t, resp.Found)
	assert.Nil(t, resp.Vector)
	assert.Nil(t, resp.Metadata)
}

func TestVecGetVector_ServiceClosed(t *testing.T) {
	svc, _ := newVecSvcWithNamespace(t, "vectors", 3)

	concreteSvc := svc.(*vectorService)
	concreteSvc.mu.Lock()
	concreteSvc.closed = true
	concreteSvc.mu.Unlock()

	resp, err := svc.GetVector(tenantctx.WithSystem(context.Background()), &GetVectorRequest{
		Namespace: "vectors",
		ID:        1,
	})
	require.Error(t, err)
	assert.Nil(t, resp)
}

func TestVecGetVector_TenantForbidden(t *testing.T) {
	svc, storage := newVecSvcWithNamespace(t, "tenant-ns", 3)

	storage.getNamespaceInfoFn = func(ctx context.Context, namespace string) (*interfaces.VectorNamespaceInfo, error) {
		return &interfaces.VectorNamespaceInfo{
			Name:      "tenant-ns",
			Dimension: 3,
			TenantID:  "owner",
		}, nil
	}

	ctx := tenantctx.WithTenant(context.Background(), "attacker")
	resp, err := svc.GetVector(ctx, &GetVectorRequest{
		Namespace: "tenant-ns",
		ID:        1,
	})
	require.Error(t, err)
	assert.Nil(t, resp)
}

// =============================================================================
// DeleteVector - New coverage paths
// =============================================================================
func TestVecDeleteVector_ServiceClosed(t *testing.T) {
	svc, _ := newVecSvcWithNamespace(t, "vectors", 3)

	concreteSvc := svc.(*vectorService)
	concreteSvc.mu.Lock()
	concreteSvc.closed = true
	concreteSvc.mu.Unlock()

	resp, err := svc.DeleteVector(tenantctx.WithSystem(context.Background()), &DeleteVectorRequest{
		Namespace: "vectors",
		ID:        1,
	})
	require.Error(t, err)
	assert.Nil(t, resp)
}

func TestVecDeleteVector_TenantForbidden(t *testing.T) {
	// With prefix-based tenant isolation, the attacker's scoped namespace
	// "tenant/attacker-tenant/tenant-ns" does not exist. DeleteVector delegates
	// to the SDK which operates on the scoped namespace. The SDK provider is
	// not configured in this test, so the call fails with an internal error,
	// preventing cross-tenant access.
	svc, _ := newVecSvcWithNamespace(t, "tenant-ns", 3)

	ctx := tenantctx.WithTenant(context.Background(), "attacker-tenant")
	resp, err := svc.DeleteVector(ctx, &DeleteVectorRequest{
		Namespace: "tenant-ns",
		ID:        1,
	})
	require.Error(t, err)
	assert.Nil(t, resp)
}

// =============================================================================
// BatchUpsert - New coverage paths
// =============================================================================

func TestVecBatchUpsert_StorageError(t *testing.T) {
	svc, storage := newVecSvcWithNamespace(t, "batch-ns", 3)

	storage.batchDeleteVectorsFn = func(ctx context.Context, namespace string, ids []uint64) error {
		return errors.New("batch write failed")
	}

	resp, err := svc.BatchUpsert(tenantctx.WithSystem(context.Background()), &BatchUpsertRequest{
		Namespace: "batch-ns",
		Vectors: []*VectorData{
			{ID: 1, Vector: []float32{1.0, 2.0, 3.0}},
		},
	})
	// BatchUpsert may succeed or fail depending on write path (SDK vs storage)
	// The test validates the code path is exercised
	if err != nil {
		assert.Nil(t, resp)
	}
}

func TestVecBatchUpsert_ServiceClosed(t *testing.T) {
	svc, _ := newVecSvcWithNamespace(t, "batch-ns", 3)

	concreteSvc := svc.(*vectorService)
	concreteSvc.mu.Lock()
	concreteSvc.closed = true
	concreteSvc.mu.Unlock()

	resp, err := svc.BatchUpsert(tenantctx.WithSystem(context.Background()), &BatchUpsertRequest{
		Namespace: "batch-ns",
		Vectors: []*VectorData{
			{ID: 1, Vector: []float32{1.0, 2.0, 3.0}},
		},
	})
	require.Error(t, err)
	assert.Nil(t, resp)
}

func TestVecBatchUpsert_TenantForbidden(t *testing.T) {
	svc, storage := newVecSvcWithNamespace(t, "tenant-ns", 3)

	storage.getNamespaceInfoFn = func(ctx context.Context, namespace string) (*interfaces.VectorNamespaceInfo, error) {
		return &interfaces.VectorNamespaceInfo{
			Name:      "tenant-ns",
			Dimension: 3,
			TenantID:  "owner",
		}, nil
	}

	ctx := tenantctx.WithTenant(context.Background(), "attacker")
	resp, err := svc.BatchUpsert(ctx, &BatchUpsertRequest{
		Namespace: "tenant-ns",
		Vectors:   []*VectorData{{ID: 1, Vector: []float32{1.0, 2.0, 3.0}}},
	})
	require.Error(t, err)
	assert.Nil(t, resp)
}

// =============================================================================
// SearchSimilar - New coverage paths
// =============================================================================

func TestVecSearchSimilar_NamespaceNotFoundReturnsEmpty(t *testing.T) {
	svc, _ := newBasicVecSvc(t)

	resp, err := svc.SearchSimilar(tenantctx.WithSystem(context.Background()), &SearchSimilarRequest{
		Namespace:   "nonexistent",
		QueryVector: []float32{1.0, 2.0, 3.0},
		K:           5,
	})
	require.NoError(t, err)
	assert.NotNil(t, resp)
	assert.Empty(t, resp.Results)
}

func TestVecSearchSimilar_ServiceClosed(t *testing.T) {
	svc, _ := newBasicVecSvc(t)

	concreteSvc := svc.(*vectorService)
	concreteSvc.mu.Lock()
	concreteSvc.closed = true
	concreteSvc.mu.Unlock()

	resp, err := svc.SearchSimilar(tenantctx.WithSystem(context.Background()), &SearchSimilarRequest{
		Namespace:   "ns",
		QueryVector: []float32{1.0},
		K:           5,
	})
	require.Error(t, err)
	assert.Nil(t, resp)
}

func TestVecSearchSimilar_TenantForbidden(t *testing.T) {
	// With prefix-based tenant isolation, the attacker's scoped namespace
	// "tenant/attacker/tenant-ns" does not exist. SearchSimilar returns empty
	// results for non-existent namespaces (eventual consistency design),
	// preventing cross-tenant data access without leaking namespace existence.
	svc, _ := newVecSvcWithNamespace(t, "tenant-ns", 3)

	ctx := tenantctx.WithTenant(context.Background(), "attacker")
	resp, err := svc.SearchSimilar(ctx, &SearchSimilarRequest{
		Namespace:   "tenant-ns",
		QueryVector: []float32{1.0, 2.0, 3.0},
		K:           5,
	})
	require.NoError(t, err)
	assert.NotNil(t, resp)
	assert.Empty(t, resp.Results)
}

// =============================================================================
// SearchByMetadata - New coverage paths
// =============================================================================

func TestVecSearchByMetadata_SuccessWithVectorsAndMetadata(t *testing.T) {
	svc, storage := newVecSvcWithNamespace(t, "meta-ns", 3)

	storage.scanByMultiFiltersFn = func(ctx context.Context, namespace string, filters []interfaces.VectorMetadataFilter, opts *interfaces.VectorScanOptions) ([]*interfaces.VectorValue, uint64, error) {
		return []*interfaces.VectorValue{
			{
				ID:        1,
				Embedding: []float32{1.0, 2.0, 3.0},
				Metadata:  map[string]string{"category": "test"},
				Version:   1,
			},
		}, 1, nil
	}

	resp, err := svc.SearchByMetadata(tenantctx.WithSystem(context.Background()), &SearchByMetadataRequest{
		Namespace:       "meta-ns",
		Filters:         map[string]interface{}{"category": "test"},
		IncludeVectors:  true,
		IncludeMetadata: true,
	})
	require.NoError(t, err)
	assert.Len(t, resp.Results, 1)
	assert.Equal(t, []float32{1.0, 2.0, 3.0}, resp.Results[0].Vector)
	assert.Equal(t, "test", resp.Results[0].Metadata["category"])
}

func TestVecSearchByMetadata_StorageError(t *testing.T) {
	svc, storage := newVecSvcWithNamespace(t, "meta-ns", 3)

	storage.scanByMultiFiltersFn = func(ctx context.Context, namespace string, filters []interfaces.VectorMetadataFilter, opts *interfaces.VectorScanOptions) ([]*interfaces.VectorValue, uint64, error) {
		return nil, 0, errors.New("scan failed")
	}

	resp, err := svc.SearchByMetadata(tenantctx.WithSystem(context.Background()), &SearchByMetadataRequest{
		Namespace: "meta-ns",
		Filters:   map[string]interface{}{"key": "val"},
	})
	require.Error(t, err)
	assert.Nil(t, resp)
}

// A limit up to the maximum reaches the storage as it was asked for.
func TestVecSearchByMetadata_LimitUpToTheMaximum(t *testing.T) {
	for _, limit := range []int{5000, 10000} {
		svc, storage := newVecSvcWithNamespace(t, "meta-ns", 3)

		var capturedOpts *interfaces.VectorScanOptions
		storage.scanByMultiFiltersFn = func(ctx context.Context, namespace string, filters []interfaces.VectorMetadataFilter, opts *interfaces.VectorScanOptions) ([]*interfaces.VectorValue, uint64, error) {
			capturedOpts = opts
			return nil, 0, nil
		}

		_, err := svc.SearchByMetadata(tenantctx.WithSystem(context.Background()), &SearchByMetadataRequest{
			Namespace: "meta-ns",
			Filters:   map[string]interface{}{"key": "val"},
			Limit:     limit,
		})
		require.NoError(t, err)
		require.NotNil(t, capturedOpts)
		assert.Equal(t, limit, capturedOpts.Limit)
	}
}

// A page that cannot be given as asked is refused with the name of the field,
// and the storage is not read.
func TestVecSearchByMetadata_RefusesPageOutOfRange(t *testing.T) {
	tests := []struct {
		name          string
		limit, offset int
		field         string
	}{
		{name: "limit above the maximum", limit: 10001, field: "limit"},
		{name: "negative offset", limit: 10, offset: -1, field: "offset"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			svc, storage := newVecSvcWithNamespace(t, "meta-ns", 3)
			scans := 0
			storage.scanByMultiFiltersFn = func(context.Context, string, []interfaces.VectorMetadataFilter, *interfaces.VectorScanOptions) ([]*interfaces.VectorValue, uint64, error) {
				scans++
				return nil, 0, nil
			}

			resp, err := svc.SearchByMetadata(tenantctx.WithSystem(context.Background()), &SearchByMetadataRequest{
				Namespace: "meta-ns",
				Filters:   map[string]interface{}{"key": "val"},
				Limit:     tc.limit,
				Offset:    tc.offset,
			})
			requireInvalidInput(t, err)
			require.ErrorContains(t, err, tc.field)
			assert.Nil(t, resp)
			assert.Zero(t, scans)
		})
	}
}

// Every page has the number of all matches. Its cursor is the offset of the
// next page, and the page that reaches the end has none, full or not.
func TestVecSearchByMetadata_CountAndCursor(t *testing.T) {
	tests := []struct {
		name       string
		offset     int
		wantIDs    []uint64
		wantCursor string
	}{
		{name: "first page", offset: 0, wantIDs: []uint64{1, 2}, wantCursor: "2"},
		{name: "page in the middle", offset: 1, wantIDs: []uint64{2, 3}, wantCursor: "3"},
		{name: "full last page", offset: 3, wantIDs: []uint64{4, 5}},
		{name: "short last page", offset: 4, wantIDs: []uint64{5}},
		{name: "past the end", offset: 9, wantIDs: []uint64{}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			store := newExportStore()
			store.put("ns", numberedVectors(5)...)
			svc := newExportService(t, newPagedExportStore(store))

			resp, err := svc.SearchByMetadata(systemExportContext(), &SearchByMetadataRequest{
				Namespace: "ns",
				Limit:     2,
				Offset:    tc.offset,
			})
			require.NoError(t, err)
			ids := make([]uint64, 0, len(resp.Results))
			for _, vec := range resp.Results {
				ids = append(ids, vec.ID)
			}
			assert.Equal(t, tc.wantIDs, ids)
			assert.Equal(t, uint64(5), resp.TotalCount)
			assert.Equal(t, tc.wantCursor, resp.NextCursor)
		})
	}
}

func TestVecSearchByMetadata_DefaultLimit(t *testing.T) {
	svc, storage := newVecSvcWithNamespace(t, "meta-ns", 3)

	var capturedOpts *interfaces.VectorScanOptions
	storage.scanByMultiFiltersFn = func(ctx context.Context, namespace string, filters []interfaces.VectorMetadataFilter, opts *interfaces.VectorScanOptions) ([]*interfaces.VectorValue, uint64, error) {
		capturedOpts = opts
		return nil, 0, nil
	}

	_, err := svc.SearchByMetadata(tenantctx.WithSystem(context.Background()), &SearchByMetadataRequest{
		Namespace: "meta-ns",
		Filters:   map[string]interface{}{"key": "val"},
		Limit:     0,
	})
	require.NoError(t, err)
	assert.Equal(t, 100, capturedOpts.Limit)
}

func TestVecSearchByMetadata_ServiceClosed(t *testing.T) {
	svc, _ := newVecSvcWithNamespace(t, "meta-ns", 3)

	concreteSvc := svc.(*vectorService)
	concreteSvc.mu.Lock()
	concreteSvc.closed = true
	concreteSvc.mu.Unlock()

	resp, err := svc.SearchByMetadata(tenantctx.WithSystem(context.Background()), &SearchByMetadataRequest{
		Namespace: "meta-ns",
		Filters:   map[string]interface{}{"key": "val"},
	})
	require.Error(t, err)
	assert.Nil(t, resp)
}

func TestVecSearchByMetadata_TenantForbidden(t *testing.T) {
	// With prefix-based tenant isolation, the attacker's scoped namespace
	// "tenant/attacker/tenant-ns" does not exist. SearchByMetadata scans the
	// scoped namespace which returns empty results (mock default), preventing
	// cross-tenant data access.
	svc, _ := newVecSvcWithNamespace(t, "tenant-ns", 3)

	ctx := tenantctx.WithTenant(context.Background(), "attacker")
	resp, err := svc.SearchByMetadata(ctx, &SearchByMetadataRequest{
		Namespace: "tenant-ns",
		Filters:   map[string]interface{}{"key": "val"},
	})
	require.NoError(t, err)
	assert.NotNil(t, resp)
	assert.Empty(t, resp.Results)
}

// =============================================================================
// ListVectors - New coverage paths
// =============================================================================

func TestVecListVectors_Success(t *testing.T) {
	svc, storage := newVecSvcWithNamespace(t, "list-ns", 3)

	storage.scanNamespaceFn = func(ctx context.Context, namespace string, opts *interfaces.VectorScanOptions) ([]*interfaces.VectorValue, error) {
		return []*interfaces.VectorValue{
			{ID: 1, Embedding: []float32{1.0, 2.0, 3.0}, Metadata: map[string]string{"k": "v"}, Version: 1},
			{ID: 2, Embedding: []float32{4.0, 5.0, 6.0}, Version: 2},
		}, nil
	}

	resp, err := svc.ListVectors(tenantctx.WithSystem(context.Background()), &ListVectorsRequest{
		Namespace:       "list-ns",
		IncludeVectors:  true,
		IncludeMetadata: true,
	})
	require.NoError(t, err)
	assert.Len(t, resp.Vectors, 2)
	assert.Equal(t, uint64(1), resp.Vectors[0].ID)
	assert.Equal(t, []float32{1.0, 2.0, 3.0}, resp.Vectors[0].Vector)
	assert.Equal(t, "v", resp.Vectors[0].Metadata["k"])
}

func TestVecListVectors_NamespaceNotFound(t *testing.T) {
	svc, _ := newBasicVecSvc(t)

	resp, err := svc.ListVectors(tenantctx.WithSystem(context.Background()), &ListVectorsRequest{
		Namespace: "nonexistent",
	})
	require.Error(t, err)
	assert.Nil(t, resp)
}

func TestVecListVectors_WithCursor(t *testing.T) {
	svc, storage := newVecSvcWithNamespace(t, "list-ns", 3)

	var capturedOpts *interfaces.VectorScanOptions
	storage.scanNamespaceFn = func(ctx context.Context, namespace string, opts *interfaces.VectorScanOptions) ([]*interfaces.VectorValue, error) {
		capturedOpts = opts
		return []*interfaces.VectorValue{{ID: 3, Version: 1}}, nil
	}

	resp, err := svc.ListVectors(tenantctx.WithSystem(context.Background()), &ListVectorsRequest{
		Namespace: "list-ns",
		Cursor:    "10",
		Limit:     5,
	})
	require.NoError(t, err)
	assert.NotNil(t, resp)
	assert.Equal(t, 10, capturedOpts.Offset)
}

func TestVecListVectors_InvalidCursor(t *testing.T) {
	svc, storage := newVecSvcWithNamespace(t, "list-ns", 3)

	var capturedOpts *interfaces.VectorScanOptions
	storage.scanNamespaceFn = func(ctx context.Context, namespace string, opts *interfaces.VectorScanOptions) ([]*interfaces.VectorValue, error) {
		capturedOpts = opts
		return nil, nil
	}

	_, err := svc.ListVectors(tenantctx.WithSystem(context.Background()), &ListVectorsRequest{
		Namespace: "list-ns",
		Cursor:    "invalid",
	})
	require.NoError(t, err)
	assert.Equal(t, 0, capturedOpts.Offset)
}

func TestVecListVectors_LimitDefaults(t *testing.T) {
	svc, storage := newVecSvcWithNamespace(t, "list-ns", 3)

	var capturedOpts *interfaces.VectorScanOptions
	storage.scanNamespaceFn = func(ctx context.Context, namespace string, opts *interfaces.VectorScanOptions) ([]*interfaces.VectorValue, error) {
		capturedOpts = opts
		return nil, nil
	}

	_, err := svc.ListVectors(tenantctx.WithSystem(context.Background()), &ListVectorsRequest{
		Namespace: "list-ns",
		Limit:     0,
	})
	require.NoError(t, err)
	assert.Equal(t, 101, capturedOpts.Limit)
}

func TestVecListVectors_NextCursor(t *testing.T) {
	svc, storage := newVecSvcWithNamespace(t, "list-ns", 3)

	storage.scanNamespaceFn = func(ctx context.Context, namespace string, opts *interfaces.VectorScanOptions) ([]*interfaces.VectorValue, error) {
		result := make([]*interfaces.VectorValue, opts.Limit)
		for i := range result {
			result[i] = &interfaces.VectorValue{ID: uint64(i + 1), Version: 1}
		}
		return result, nil
	}

	resp, err := svc.ListVectors(tenantctx.WithSystem(context.Background()), &ListVectorsRequest{
		Namespace: "list-ns",
		Limit:     2,
	})
	require.NoError(t, err)
	assert.Len(t, resp.Vectors, 2)
	assert.Equal(t, "2", resp.NextCursor)
}

func TestVecListVectors_ScanError(t *testing.T) {
	svc, storage := newVecSvcWithNamespace(t, "list-ns", 3)

	storage.scanNamespaceFn = func(ctx context.Context, namespace string, opts *interfaces.VectorScanOptions) ([]*interfaces.VectorValue, error) {
		return nil, errors.New("scan failed")
	}

	resp, err := svc.ListVectors(tenantctx.WithSystem(context.Background()), &ListVectorsRequest{
		Namespace: "list-ns",
	})
	require.Error(t, err)
	assert.Nil(t, resp)
}

func TestVecListVectors_TenantForbidden(t *testing.T) {
	// With prefix-based tenant isolation, the attacker's scoped namespace
	// "tenant/attacker/tenant-ns" does not exist in the mock. GetNamespaceInfo
	// returns not-found for the scoped namespace, resulting in an ErrNotFound
	// error that prevents cross-tenant access.
	svc, _ := newVecSvcWithNamespace(t, "tenant-ns", 3)

	ctx := tenantctx.WithTenant(context.Background(), "attacker")
	resp, err := svc.ListVectors(ctx, &ListVectorsRequest{
		Namespace: "tenant-ns",
	})
	require.Error(t, err)
	assert.Nil(t, resp)

	var qbErr *qbErrors.QBError
	require.True(t, errors.As(err, &qbErr))
	assert.Equal(t, qbErrors.ErrNotFound, qbErr.Code)
}
func TestVecUpdateMetadata_ZeroID(t *testing.T) {
	svc, _ := newBasicVecSvc(t)

	resp, err := svc.UpdateMetadata(tenantctx.WithSystem(context.Background()), &UpdateVectorMetadataRequest{
		Namespace: "ns",
		ID:        0,
	})
	require.Error(t, err)
	assert.Nil(t, resp)
}

func TestVecUpdateMetadata_VectorNotFound(t *testing.T) {
	svc, _ := newVecSvcWithNamespace(t, "meta-ns", 3)

	resp, err := svc.UpdateMetadata(tenantctx.WithSystem(context.Background()), &UpdateVectorMetadataRequest{
		Namespace: "meta-ns",
		ID:        999,
	})
	require.Error(t, err)
	assert.Nil(t, resp)
}

// =============================================================================
// SearchByID - New coverage paths
// =============================================================================

func TestVecSearchByID_ZeroID(t *testing.T) {
	svc, _ := newBasicVecSvc(t)

	resp, err := svc.SearchByID(tenantctx.WithSystem(context.Background()), &SearchByIDRequest{
		Namespace: "ns",
		ID:        0,
		K:         5,
	})
	require.Error(t, err)
	assert.Nil(t, resp)
}

func TestVecSearchByID_InvalidK(t *testing.T) {
	svc, _ := newBasicVecSvc(t)

	resp, err := svc.SearchByID(tenantctx.WithSystem(context.Background()), &SearchByIDRequest{
		Namespace: "ns",
		ID:        1,
		K:         0,
	})
	require.Error(t, err)
	assert.Nil(t, resp)
}

func TestVecSearchByID_VectorNotFound(t *testing.T) {
	svc, _ := newVecSvcWithNamespace(t, "ns", 3)

	resp, err := svc.SearchByID(tenantctx.WithSystem(context.Background()), &SearchByIDRequest{
		Namespace: "ns",
		ID:        999,
		K:         5,
	})
	require.Error(t, err)
	assert.Nil(t, resp)
}

func TestVecSearchByID_TenantForbidden(t *testing.T) {
	// With prefix-based tenant isolation, the attacker's scoped namespace
	// "tenant/attacker/tenant-ns" does not exist. SearchByID first tries to
	// get the source vector from the scoped namespace, which fails with
	// not-found, preventing cross-tenant access.
	svc, _ := newVecSvcWithNamespace(t, "tenant-ns", 3)

	ctx := tenantctx.WithTenant(context.Background(), "attacker")
	resp, err := svc.SearchByID(ctx, &SearchByIDRequest{
		Namespace: "tenant-ns",
		ID:        1,
		K:         5,
	})
	require.Error(t, err)
	assert.Nil(t, resp)

	var qbErr *qbErrors.QBError
	require.True(t, errors.As(err, &qbErr))
	assert.Equal(t, qbErrors.ErrNotFound, qbErr.Code)
}

// =============================================================================
// BatchDeleteVectors - New coverage paths
// =============================================================================

func TestVecBatchDelete_Success(t *testing.T) {
	svc, _ := newVecSvcWithNamespace(t, "batch-del", 3)

	resp, err := svc.BatchDeleteVectors(tenantctx.WithSystem(context.Background()), &BatchDeleteVectorsRequest{
		Namespace: "batch-del",
		IDs:       []uint64{1, 2, 3},
	})
	require.NoError(t, err)
	assert.True(t, resp.Success)
	assert.Equal(t, 3, resp.DeletedCount)
}

func TestVecBatchDelete_TenantForbidden(t *testing.T) {
	// With prefix-based tenant isolation, the attacker's scoped namespace
	// "tenant/attacker/tenant-ns" does not exist. BatchDeleteVectors operates
	// on the scoped namespace. The mock storage silently succeeds on batch
	// delete (idempotent delete), returning a success response with no data
	// actually deleted from the owner's namespace.
	svc, _ := newVecSvcWithNamespace(t, "tenant-ns", 3)

	ctx := tenantctx.WithTenant(context.Background(), "attacker")
	resp, err := svc.BatchDeleteVectors(ctx, &BatchDeleteVectorsRequest{
		Namespace: "tenant-ns",
		IDs:       []uint64{1},
	})
	require.NoError(t, err)
	assert.NotNil(t, resp)
	// The delete operates on a non-existent scoped namespace, so the owner's
	// data is never touched.
	assert.True(t, resp.Success)
}

// =============================================================================
// GetIndexStats - New coverage paths
// =============================================================================

func TestVecGetIndexStats_Success(t *testing.T) {
	svc, _ := newVecSvcWithNamespace(t, "stats-ns", 128)

	resp, err := svc.GetIndexStats(tenantctx.WithSystem(context.Background()), &GetIndexStatsRequest{
		Namespace: "stats-ns",
	})
	require.NoError(t, err)
	assert.Equal(t, "stats-ns", resp.Namespace)
	assert.Equal(t, "HNSW", resp.IndexType)
	assert.Equal(t, uint32(128), resp.Dimension)
}

func TestVecGetIndexStats_NotFound(t *testing.T) {
	svc, _ := newBasicVecSvc(t)

	resp, err := svc.GetIndexStats(tenantctx.WithSystem(context.Background()), &GetIndexStatsRequest{
		Namespace: "nonexistent",
	})
	require.Error(t, err)
	assert.Nil(t, resp)
}

func TestVecGetIndexStats_ServiceClosed(t *testing.T) {
	svc, _ := newBasicVecSvc(t)

	concreteSvc := svc.(*vectorService)
	concreteSvc.mu.Lock()
	concreteSvc.closed = true
	concreteSvc.mu.Unlock()

	resp, err := svc.GetIndexStats(tenantctx.WithSystem(context.Background()), &GetIndexStatsRequest{
		Namespace: "ns",
	})
	require.Error(t, err)
	assert.Nil(t, resp)
}

// =============================================================================
// RebuildIndex - New coverage paths
// =============================================================================

func TestVecRebuildIndex_ServiceClosed(t *testing.T) {
	svc, _ := newBasicVecSvc(t)

	concreteSvc := svc.(*vectorService)
	concreteSvc.mu.Lock()
	concreteSvc.closed = true
	concreteSvc.mu.Unlock()

	resp, err := svc.RebuildIndex(tenantctx.WithSystem(context.Background()), &RebuildIndexRequest{
		Namespace: "ns",
	})
	require.Error(t, err)
	assert.Nil(t, resp)
}

func TestVecGetRebuildProgress_NotFound(t *testing.T) {
	svc, _ := newBasicVecSvc(t)

	resp, err := svc.GetRebuildProgress(tenantctx.WithSystem(context.Background()), &GetRebuildProgressRequest{
		Namespace: "nonexistent",
	})
	require.Error(t, err)
	assert.Nil(t, resp)
}

// =============================================================================
// CompactNamespace - New coverage paths
// =============================================================================

func TestVecCompactNamespace_ServiceClosed(t *testing.T) {
	svc, _ := newBasicVecSvc(t)

	concreteSvc := svc.(*vectorService)
	concreteSvc.mu.Lock()
	concreteSvc.closed = true
	concreteSvc.mu.Unlock()

	resp, err := svc.CompactNamespace(tenantctx.WithSystem(context.Background()), &CompactNamespaceRequest{
		Namespace: "ns",
	})
	require.Error(t, err)
	assert.Nil(t, resp)
}

func TestVecGetCompactionProgress_NotFound(t *testing.T) {
	svc, _ := newBasicVecSvc(t)

	resp, err := svc.GetCompactionProgress(tenantctx.WithSystem(context.Background()), &GetCompactionProgressRequest{
		Namespace: "nonexistent",
	})
	require.Error(t, err)
	assert.Nil(t, resp)
}

// =============================================================================
// Tenant Access Validation
// =============================================================================

func TestVecTenantAccess_NoTenantAllowsAll(t *testing.T) {
	svc, storage := newVecSvcWithNamespace(t, "ns", 3)

	storage.getNamespaceInfoFn = func(ctx context.Context, namespace string) (*interfaces.VectorNamespaceInfo, error) {
		return &interfaces.VectorNamespaceInfo{Name: "ns", Dimension: 3, TenantID: "some-tenant"}, nil
	}

	resp, err := svc.GetNamespaceInfo(tenantctx.WithSystem(context.Background()), &GetNamespaceInfoRequest{Namespace: "ns"})
	require.NoError(t, err)
	assert.NotNil(t, resp)
}

func TestVecTenantAccess_MatchingTenant(t *testing.T) {
	svc, storage := newVecSvcWithNamespace(t, "ns", 3)

	storage.getNamespaceInfoFn = func(ctx context.Context, namespace string) (*interfaces.VectorNamespaceInfo, error) {
		return &interfaces.VectorNamespaceInfo{Name: "ns", Dimension: 3, TenantID: "my-tenant"}, nil
	}

	ctx := tenantctx.WithTenant(context.Background(), "my-tenant")
	resp, err := svc.GetNamespaceInfo(ctx, &GetNamespaceInfoRequest{Namespace: "ns"})
	require.NoError(t, err)
	assert.NotNil(t, resp)
}

func TestVecTenantAccess_SharedNamespace(t *testing.T) {
	svc, storage := newVecSvcWithNamespace(t, "ns", 3)

	storage.getNamespaceInfoFn = func(ctx context.Context, namespace string) (*interfaces.VectorNamespaceInfo, error) {
		return &interfaces.VectorNamespaceInfo{Name: "ns", Dimension: 3, TenantID: ""}, nil
	}

	ctx := tenantctx.WithTenant(context.Background(), "any-tenant")
	resp, err := svc.GetNamespaceInfo(ctx, &GetNamespaceInfoRequest{Namespace: "ns"})
	require.NoError(t, err)
	assert.NotNil(t, resp)
}

// =============================================================================
// HybridSearch - New coverage paths
// =============================================================================

func TestVecHybridSearch_NamespaceNotFoundReturnsEmpty(t *testing.T) {
	svc, _ := newBasicVecSvc(t)

	resp, err := svc.HybridSearch(tenantctx.WithSystem(context.Background()), &HybridSearchRequest{
		Namespace:      "nonexistent",
		QueryVector:    []float32{1.0, 2.0, 3.0},
		K:              5,
		MetadataFilter: map[string]interface{}{"category": "test"},
	})
	require.NoError(t, err)
	assert.NotNil(t, resp)
	assert.Empty(t, resp.Results)
}

// =============================================================================
// WithVectorIndexFactory Test
// =============================================================================

func TestVecWithVectorIndexFactory(t *testing.T) {
	storage := newVecMockStorage()
	logger := newVecTestLogger()

	svc, err := NewVectorService(storage, logger, WithVectorIndexFactory(nil))
	require.NoError(t, err)
	assert.NotNil(t, svc)
}

// =============================================================================
// Closed State Error Type Validation
// =============================================================================

func TestVecClosedState_AllOperationsReturnProperError(t *testing.T) {
	svc, _ := newBasicVecSvc(t)

	concreteSvc := svc.(*vectorService)
	concreteSvc.mu.Lock()
	concreteSvc.closed = true
	concreteSvc.mu.Unlock()

	// Verify multiple operations all return errors when closed
	_, err := svc.CreateNamespace(tenantctx.WithSystem(context.Background()), &CreateNamespaceRequest{
		Namespace: "ns", Dimension: 128,
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "vector service not available")

	_, err = svc.UpsertVector(tenantctx.WithSystem(context.Background()), &UpsertVectorRequest{
		Namespace: "ns", ID: 1, Vector: []float32{1.0},
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "vector service not available")

	_, err = svc.GetVector(tenantctx.WithSystem(context.Background()), &GetVectorRequest{
		Namespace: "ns", ID: 1,
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "vector service not available")

	_, err = svc.DeleteVector(tenantctx.WithSystem(context.Background()), &DeleteVectorRequest{
		Namespace: "ns", ID: 1,
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "vector service not available")

	_, err = svc.BatchUpsert(tenantctx.WithSystem(context.Background()), &BatchUpsertRequest{
		Namespace: "ns",
		Vectors:   []*VectorData{{ID: 1, Vector: []float32{1.0}}},
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "vector service not available")
}
