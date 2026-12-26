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

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	qrdbtransport "github.com/jeremyhahn/go-qrdb/sdk/go/transport"

	qbErrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// =============================================================================
// Mock Vector Storage for Unit Testing
// =============================================================================

// vecMockStorage implements interfaces.VectorStorage for testing vector service.
type vecMockStorage struct {
	getVectorFn          func(ctx context.Context, namespace string, id uint64) (*interfaces.VectorValue, error)
	batchDeleteVectorsFn func(ctx context.Context, namespace string, ids []uint64) error
	scanByMultiFiltersFn func(ctx context.Context, namespace string, filters []interfaces.VectorMetadataFilter, opts *interfaces.VectorScanOptions) ([]*interfaces.VectorValue, error)
	scanNamespaceFn      func(ctx context.Context, namespace string, opts *interfaces.VectorScanOptions) ([]*interfaces.VectorValue, error)
	listNamespacesFn     func(ctx context.Context) ([]interfaces.VectorNamespaceInfo, error)
	getNamespaceInfoFn   func(ctx context.Context, namespace string) (*interfaces.VectorNamespaceInfo, error)
	getStatsFn           func(ctx context.Context, namespace string) (*interfaces.VectorStorageStats, error)
	compactFn            func(ctx context.Context, namespace string) error
	closeFn              func() error
}

func newVecMockStorage() *vecMockStorage {
	return &vecMockStorage{}
}

func (m *vecMockStorage) GetVector(ctx context.Context, namespace string, id uint64) (*interfaces.VectorValue, error) {
	if m.getVectorFn != nil {
		return m.getVectorFn(ctx, namespace, id)
	}
	return nil, errors.New("not found")
}

func (m *vecMockStorage) BatchDeleteVectors(ctx context.Context, namespace string, ids []uint64) error {
	if m.batchDeleteVectorsFn != nil {
		return m.batchDeleteVectorsFn(ctx, namespace, ids)
	}
	return nil
}

func (m *vecMockStorage) ScanByMultipleFilters(ctx context.Context, namespace string, filters []interfaces.VectorMetadataFilter, opts *interfaces.VectorScanOptions) ([]*interfaces.VectorValue, error) {
	if m.scanByMultiFiltersFn != nil {
		return m.scanByMultiFiltersFn(ctx, namespace, filters, opts)
	}
	return nil, nil
}

func (m *vecMockStorage) ScanNamespace(ctx context.Context, namespace string, opts *interfaces.VectorScanOptions) ([]*interfaces.VectorValue, error) {
	if m.scanNamespaceFn != nil {
		return m.scanNamespaceFn(ctx, namespace, opts)
	}
	return nil, nil
}

func (m *vecMockStorage) ListNamespaces(ctx context.Context) ([]interfaces.VectorNamespaceInfo, error) {
	if m.listNamespacesFn != nil {
		return m.listNamespacesFn(ctx)
	}
	return []interfaces.VectorNamespaceInfo{}, nil
}

func (m *vecMockStorage) GetNamespaceInfo(ctx context.Context, namespace string) (*interfaces.VectorNamespaceInfo, error) {
	if m.getNamespaceInfoFn != nil {
		return m.getNamespaceInfoFn(ctx, namespace)
	}
	return nil, &qrdbtransport.NamespaceNotFoundError{Namespace: namespace}
}

func (m *vecMockStorage) GetStats(ctx context.Context, namespace string) (*interfaces.VectorStorageStats, error) {
	if m.getStatsFn != nil {
		return m.getStatsFn(ctx, namespace)
	}
	return &interfaces.VectorStorageStats{}, nil
}

func (m *vecMockStorage) Compact(ctx context.Context, namespace string) error {
	if m.compactFn != nil {
		return m.compactFn(ctx, namespace)
	}
	return nil
}

func (m *vecMockStorage) CreateNamespace(_ context.Context, _ *interfaces.VectorNamespaceInfo) error {
	return nil
}

func (m *vecMockStorage) DeleteNamespace(_ context.Context, _ string) error {
	return nil
}

func (m *vecMockStorage) UpsertVector(_ context.Context, _ string, _ *interfaces.VectorValue) error {
	return nil
}

func (m *vecMockStorage) DeleteVector(_ context.Context, _ string, _ uint64) error {
	return nil
}

func (m *vecMockStorage) BatchUpsertVectors(_ context.Context, _ string, _ []*interfaces.VectorValue) error {
	return nil
}

func (m *vecMockStorage) Close() error {
	if m.closeFn != nil {
		return m.closeFn()
	}
	return nil
}

// =============================================================================
// Mock Vector Logger (unique name to avoid collision)
// =============================================================================

type vecTestLogger struct{}

func newVecTestLogger() *vecTestLogger                                              { return &vecTestLogger{} }
func (l *vecTestLogger) Debug(msg string, args ...any)                              {}
func (l *vecTestLogger) Debugf(format string, args ...interface{})                  {}
func (l *vecTestLogger) Info(msg string, args ...any)                               {}
func (l *vecTestLogger) Infof(format string, args ...interface{})                   {}
func (l *vecTestLogger) Warn(msg string, args ...any)                               {}
func (l *vecTestLogger) Warnf(format string, args ...interface{})                   {}
func (l *vecTestLogger) Error(msg string, args ...any)                              {}
func (l *vecTestLogger) Errorf(format string, args ...interface{})                  {}
func (l *vecTestLogger) Fatal(msg string)                                           {}
func (l *vecTestLogger) Fatalf(format string, args ...interface{})                  {}
func (l *vecTestLogger) WithField(key string, value interface{}) interfaces.Logger  { return l }
func (l *vecTestLogger) WithFields(fields map[string]interface{}) interfaces.Logger { return l }
func (l *vecTestLogger) WithError(err error) interfaces.Logger                      { return l }

// =============================================================================
// NewVectorService Construction Tests
// =============================================================================

func TestNewVectorService_LoadNamespacesError(t *testing.T) {
	storage := newVecMockStorage()
	storage.listNamespacesFn = func(ctx context.Context) ([]interfaces.VectorNamespaceInfo, error) {
		return nil, errors.New("storage unavailable")
	}
	logger := newVecTestLogger()

	svc, err := NewVectorService(storage, logger)

	require.Error(t, err)
	assert.Nil(t, svc)

	var qbErr *qbErrors.QBError
	require.True(t, errors.As(err, &qbErr))
	assert.Equal(t, qbErrors.ErrInternal, qbErr.Code)
	assert.Contains(t, err.Error(), "load namespaces failed")
}

type vecServiceCtxKey struct{}

// TestNewVectorService_BootLoadRunsOnTheBoundContext pins that the boot load
// of the namespaces runs on the context the WithVectorServiceContext binder
// returns, derived from the system tenant's.
func TestNewVectorService_BootLoadRunsOnTheBoundContext(t *testing.T) {
	storage := newVecMockStorage()
	var loadCtx context.Context
	storage.listNamespacesFn = func(ctx context.Context) ([]interfaces.VectorNamespaceInfo, error) {
		loadCtx = ctx
		return nil, nil
	}
	binds := 0
	bind := func(ctx context.Context) (context.Context, error) {
		binds++
		return context.WithValue(ctx, vecServiceCtxKey{}, "service"), nil
	}

	svc, err := NewVectorService(storage, newVecTestLogger(), WithVectorServiceContext(bind))
	require.NoError(t, err)
	require.NotNil(t, svc)

	assert.Equal(t, 1, binds)
	require.NotNil(t, loadCtx, "the boot load must list the namespaces")
	assert.Equal(t, "service", loadCtx.Value(vecServiceCtxKey{}), "the load must run on the bound context")
	tenant, err := tenantctx.FromContext(loadCtx, "test")
	require.NoError(t, err)
	assert.True(t, tenantctx.IsSystem(tenant), "the bound context must keep the system tenant")
}

// TestNewVectorService_BootLoadBindErrorFails pins that a refused bind fails
// construction before storage is called.
func TestNewVectorService_BootLoadBindErrorFails(t *testing.T) {
	storage := newVecMockStorage()
	calls := 0
	storage.listNamespacesFn = func(ctx context.Context) ([]interfaces.VectorNamespaceInfo, error) {
		calls++
		return nil, nil
	}
	refused := errors.New("no service principal")
	bind := func(context.Context) (context.Context, error) { return nil, refused }

	svc, err := NewVectorService(storage, newVecTestLogger(), WithVectorServiceContext(bind))
	require.Error(t, err)
	assert.ErrorIs(t, err, refused)
	assert.Nil(t, svc)
	assert.Zero(t, calls, "storage must not be called when the bind is refused")
}

// TestVectorService_CallerListDoesNotUseTheBinder pins that a call made for
// a caller keeps the caller's own context: only the boot load binds.
func TestVectorService_CallerListDoesNotUseTheBinder(t *testing.T) {
	storage := newVecMockStorage()
	var ctxs []context.Context
	storage.listNamespacesFn = func(ctx context.Context) ([]interfaces.VectorNamespaceInfo, error) {
		ctxs = append(ctxs, ctx)
		return nil, nil
	}
	binds := 0
	bind := func(ctx context.Context) (context.Context, error) {
		binds++
		return context.WithValue(ctx, vecServiceCtxKey{}, "service"), nil
	}

	svc, err := NewVectorService(storage, newVecTestLogger(), WithVectorServiceContext(bind))
	require.NoError(t, err)
	require.Equal(t, 1, binds)

	_, err = svc.ListNamespaces(tenantctx.WithSystem(context.Background()), &ListNamespacesRequest{})
	require.NoError(t, err)

	assert.Equal(t, 1, binds, "a caller's call must not go through the binder")
	require.Len(t, ctxs, 2)
	assert.Nil(t, ctxs[1].Value(vecServiceCtxKey{}), "a caller's call must run on the caller's context")
}

// =============================================================================
// Functional Options Tests
// =============================================================================

func TestWithVectorShardID_Option(t *testing.T) {
	storage := newVecMockStorage()
	logger := newVecTestLogger()

	svc, err := NewVectorService(storage, logger, WithVectorShardID(42))

	require.NoError(t, err)
	require.NotNil(t, svc)
}

func TestNewVectorService_AllOptions(t *testing.T) {
	storage := newVecMockStorage()
	logger := newVecTestLogger()

	svc, err := NewVectorService(
		storage,
		logger,
		WithVectorShardID(3),
	)

	require.NoError(t, err)
	require.NotNil(t, svc)
}

// =============================================================================
// Namespace Operation Tests - Unique Tests Only
// =============================================================================

func TestVectorService_CreateNamespace_WithIndexType(t *testing.T) {
	storage := newVecMockStorage()
	storage.getNamespaceInfoFn = func(ctx context.Context, namespace string) (*interfaces.VectorNamespaceInfo, error) {
		return nil, errors.New("not found")
	}
	logger := newVecTestLogger()

	svc, err := NewVectorService(storage, logger)
	require.NoError(t, err)

	req := &CreateNamespaceRequest{
		Namespace: "test-ns",
		Dimension: 128,
		IndexType: "FLAT",
	}

	// With FLAT index type, may succeed or fall through to HNSW creation
	// The test validates the code path reaches past validation
	resp, err := svc.CreateNamespace(tenantctx.WithSystem(context.Background()), req)
	if err != nil {
		// Expected: HNSW stub fails without vector build tag
		var qbErr *qbErrors.QBError
		require.True(t, errors.As(err, &qbErr))
	} else {
		require.NotNil(t, resp)
		assert.Equal(t, "test-ns", resp.Namespace)
	}
}

func TestVectorService_CreateNamespace_EmptyName(t *testing.T) {
	storage := newVecMockStorage()
	logger := newVecTestLogger()

	svc, err := NewVectorService(storage, logger)
	require.NoError(t, err)

	req := &CreateNamespaceRequest{
		Namespace: "",
		Dimension: 128,
	}

	resp, err := svc.CreateNamespace(tenantctx.WithSystem(context.Background()), req)

	require.Error(t, err)
	assert.Nil(t, resp)

	var qbErr *qbErrors.QBError
	require.True(t, errors.As(err, &qbErr))
	assert.Equal(t, qbErrors.ErrInvalidInput, qbErr.Code)
}

func TestVectorService_CreateNamespace_AlreadyExists(t *testing.T) {
	storage := newVecMockStorage()
	storage.getNamespaceInfoFn = func(ctx context.Context, namespace string) (*interfaces.VectorNamespaceInfo, error) {
		return &interfaces.VectorNamespaceInfo{
			Name:      namespace,
			Dimension: 128,
		}, nil
	}
	logger := newVecTestLogger()

	svc, err := NewVectorService(storage, logger)
	require.NoError(t, err)

	req := &CreateNamespaceRequest{
		Namespace: "existing-ns",
		Dimension: 128,
	}

	resp, err := svc.CreateNamespace(tenantctx.WithSystem(context.Background()), req)

	require.Error(t, err)
	assert.Nil(t, resp)

	var qbErr *qbErrors.QBError
	require.True(t, errors.As(err, &qbErr))
	assert.Equal(t, qbErrors.ErrAlreadyExists, qbErr.Code)
}

func TestVectorService_DeleteNamespace_EmptyNamespace(t *testing.T) {
	storage := newVecMockStorage()
	logger := newVecTestLogger()

	svc, err := NewVectorService(storage, logger)
	require.NoError(t, err)

	req := &DeleteNamespaceRequest{
		Namespace: "",
	}

	resp, err := svc.DeleteNamespace(tenantctx.WithSystem(context.Background()), req)

	require.Error(t, err)
	assert.Nil(t, resp)
}

func TestVectorService_ListNamespaces_EmptyRequest(t *testing.T) {
	storage := newVecMockStorage()
	calls := 0
	storage.listNamespacesFn = func(ctx context.Context) ([]interfaces.VectorNamespaceInfo, error) {
		calls++
		return []interfaces.VectorNamespaceInfo{}, nil
	}
	logger := newVecTestLogger()

	svc, err := NewVectorService(storage, logger)
	require.NoError(t, err)

	resp, err := svc.ListNamespaces(tenantctx.WithSystem(context.Background()), &ListNamespacesRequest{})

	require.NoError(t, err)
	require.NotNil(t, resp)
	assert.Empty(t, resp.Namespaces)
}

func TestVectorService_ListNamespaces_StorageError(t *testing.T) {
	storage := newVecMockStorage()
	calls := 0
	storage.listNamespacesFn = func(ctx context.Context) ([]interfaces.VectorNamespaceInfo, error) {
		calls++
		if calls == 1 {
			return []interfaces.VectorNamespaceInfo{}, nil
		}
		return nil, errors.New("storage unavailable")
	}
	logger := newVecTestLogger()

	svc, err := NewVectorService(storage, logger)
	require.NoError(t, err)

	resp, err := svc.ListNamespaces(tenantctx.WithSystem(context.Background()), &ListNamespacesRequest{})

	require.Error(t, err)
	assert.Nil(t, resp)
}

func TestVectorService_GetNamespaceInfo_EmptyNamespace(t *testing.T) {
	storage := newVecMockStorage()
	logger := newVecTestLogger()

	svc, err := NewVectorService(storage, logger)
	require.NoError(t, err)

	resp, err := svc.GetNamespaceInfo(tenantctx.WithSystem(context.Background()), &GetNamespaceInfoRequest{
		Namespace: "",
	})

	require.Error(t, err)
	assert.Nil(t, resp)
}

func TestVectorService_GetNamespaceInfo_ClassifiesStorageErrors(t *testing.T) {
	for _, tc := range []struct {
		name     string
		storeErr error
		notFound bool
	}{
		{"go-qrdb namespace not found", &qrdbtransport.NamespaceNotFoundError{Namespace: "docs"}, true},
		{"typed not found", &qbErrors.QBError{Code: qbErrors.ErrNotFound, Op: "storage", Err: errors.New("missing")}, true},
		{"storage failure", errors.New("read shard: i/o error"), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			storage := newVecMockStorage()
			storage.getNamespaceInfoFn = func(context.Context, string) (*interfaces.VectorNamespaceInfo, error) {
				return nil, tc.storeErr
			}
			svc, err := NewVectorService(storage, newVecTestLogger())
			require.NoError(t, err)

			_, err = svc.GetNamespaceInfo(tenantctx.WithSystem(context.Background()), &GetNamespaceInfoRequest{Namespace: "docs"})
			require.Error(t, err)
			assert.Equal(t, tc.notFound, qbErrors.IsNotFound(err))
			if !tc.notFound {
				var qe *qbErrors.QBError
				require.True(t, errors.As(err, &qe))
				assert.Equal(t, qbErrors.ErrInternal, qe.Code)
				assert.ErrorIs(t, err, tc.storeErr)
			}
		})
	}
}

func TestVectorService_UpsertVector_EmptyNamespace(t *testing.T) {
	storage := newVecMockStorage()
	logger := newVecTestLogger()

	svc, err := NewVectorService(storage, logger)
	require.NoError(t, err)

	req := &UpsertVectorRequest{
		Namespace: "",
		Vector:    []float32{0.1, 0.2, 0.3},
	}

	resp, err := svc.UpsertVector(tenantctx.WithSystem(context.Background()), req)

	require.Error(t, err)
	assert.Nil(t, resp)
}

// =============================================================================
// GetVector Tests - Unique Tests Only
// =============================================================================

func TestVectorService_GetVector_EmptyNamespace(t *testing.T) {
	storage := newVecMockStorage()
	logger := newVecTestLogger()

	svc, err := NewVectorService(storage, logger)
	require.NoError(t, err)

	req := &GetVectorRequest{
		Namespace: "",
		ID:        1,
	}

	resp, err := svc.GetVector(tenantctx.WithSystem(context.Background()), req)

	require.Error(t, err)
	assert.Nil(t, resp)
}

// =============================================================================
// DeleteVector Tests - Unique Tests Only
// =============================================================================

func TestVectorService_DeleteVector_EmptyNamespace(t *testing.T) {
	storage := newVecMockStorage()
	logger := newVecTestLogger()

	svc, err := NewVectorService(storage, logger)
	require.NoError(t, err)

	req := &DeleteVectorRequest{
		Namespace: "",
		ID:        1,
	}

	resp, err := svc.DeleteVector(tenantctx.WithSystem(context.Background()), req)

	require.Error(t, err)
	assert.Nil(t, resp)
}

// =============================================================================
// Search Validation Tests - Unique Tests Only
// =============================================================================

func TestVectorService_SearchSimilar_EmptyNamespace(t *testing.T) {
	storage := newVecMockStorage()
	logger := newVecTestLogger()

	svc, err := NewVectorService(storage, logger)
	require.NoError(t, err)

	req := &SearchSimilarRequest{
		Namespace:   "",
		QueryVector: []float32{0.1, 0.2},
		K:           10,
	}

	resp, err := svc.SearchSimilar(tenantctx.WithSystem(context.Background()), req)

	require.Error(t, err)
	assert.Nil(t, resp)
}

func TestVectorService_SearchSimilar_EmptyVector(t *testing.T) {
	storage := newVecMockStorage()
	logger := newVecTestLogger()

	svc, err := NewVectorService(storage, logger)
	require.NoError(t, err)

	req := &SearchSimilarRequest{
		Namespace:   "test-ns",
		QueryVector: []float32{},
		K:           10,
	}

	resp, err := svc.SearchSimilar(tenantctx.WithSystem(context.Background()), req)

	require.Error(t, err)
	assert.Nil(t, resp)
}

func TestVectorService_SearchSimilar_ZeroTopK(t *testing.T) {
	storage := newVecMockStorage()
	logger := newVecTestLogger()

	svc, err := NewVectorService(storage, logger)
	require.NoError(t, err)

	req := &SearchSimilarRequest{
		Namespace:   "test-ns",
		QueryVector: []float32{0.1, 0.2},
		K:           0,
	}

	resp, err := svc.SearchSimilar(tenantctx.WithSystem(context.Background()), req)

	require.Error(t, err)
	assert.Nil(t, resp)
}

// =============================================================================
// Batch Operation Validation Tests - Unique Tests Only
// =============================================================================

func TestVectorService_BatchUpsert_EmptyNamespace(t *testing.T) {
	storage := newVecMockStorage()
	logger := newVecTestLogger()

	svc, err := NewVectorService(storage, logger)
	require.NoError(t, err)

	req := &BatchUpsertRequest{
		Namespace: "",
		Vectors: []*VectorData{
			{Vector: []float32{0.1, 0.2}},
		},
	}

	resp, err := svc.BatchUpsert(tenantctx.WithSystem(context.Background()), req)

	require.Error(t, err)
	assert.Nil(t, resp)
}

func TestVectorService_SearchByMetadata_EmptyNamespace(t *testing.T) {
	storage := newVecMockStorage()
	logger := newVecTestLogger()

	svc, err := NewVectorService(storage, logger)
	require.NoError(t, err)

	req := &SearchByMetadataRequest{
		Namespace: "",
		Filters:   map[string]interface{}{"key": "value"},
	}

	resp, err := svc.SearchByMetadata(tenantctx.WithSystem(context.Background()), req)

	require.Error(t, err)
	assert.Nil(t, resp)
}

func TestVectorService_SearchByMetadata_NoFilters(t *testing.T) {
	storage := newVecMockStorage()
	logger := newVecTestLogger()

	svc, err := NewVectorService(storage, logger)
	require.NoError(t, err)

	req := &SearchByMetadataRequest{
		Namespace: "test-ns",
		Filters:   map[string]interface{}{},
	}

	resp, err := svc.SearchByMetadata(tenantctx.WithSystem(context.Background()), req)

	// Empty filters returns empty results, not an error
	require.NoError(t, err)
	require.NotNil(t, resp)
}

// =============================================================================
// Index and Compaction Validation Tests - Unique Tests Only
// =============================================================================

func TestVectorService_RebuildIndex_EmptyNamespace(t *testing.T) {
	storage := newVecMockStorage()
	logger := newVecTestLogger()

	svc, err := NewVectorService(storage, logger)
	require.NoError(t, err)

	req := &RebuildIndexRequest{
		Namespace: "",
	}

	resp, err := svc.RebuildIndex(tenantctx.WithSystem(context.Background()), req)

	require.Error(t, err)
	assert.Nil(t, resp)
}

func TestVectorService_GetRebuildProgress_EmptyJobID(t *testing.T) {
	storage := newVecMockStorage()
	logger := newVecTestLogger()

	svc, err := NewVectorService(storage, logger)
	require.NoError(t, err)

	req := &GetRebuildProgressRequest{
		JobID: "",
	}

	resp, err := svc.GetRebuildProgress(tenantctx.WithSystem(context.Background()), req)

	require.Error(t, err)
	assert.Nil(t, resp)
}

func TestVectorService_GetIndexStats_EmptyNamespace(t *testing.T) {
	storage := newVecMockStorage()
	logger := newVecTestLogger()

	svc, err := NewVectorService(storage, logger)
	require.NoError(t, err)

	req := &GetIndexStatsRequest{
		Namespace: "",
	}

	resp, err := svc.GetIndexStats(tenantctx.WithSystem(context.Background()), req)

	require.Error(t, err)
	assert.Nil(t, resp)
}

func TestVectorService_BatchDeleteVectors_EmptyNamespace(t *testing.T) {
	storage := newVecMockStorage()
	logger := newVecTestLogger()

	svc, err := NewVectorService(storage, logger)
	require.NoError(t, err)

	req := &BatchDeleteVectorsRequest{
		Namespace: "",
		IDs:       []uint64{1, 2},
	}

	resp, err := svc.BatchDeleteVectors(tenantctx.WithSystem(context.Background()), req)

	require.Error(t, err)
	assert.Nil(t, resp)
}

func TestVectorService_BatchDeleteVectors_EmptyIDs(t *testing.T) {
	storage := newVecMockStorage()
	logger := newVecTestLogger()

	svc, err := NewVectorService(storage, logger)
	require.NoError(t, err)

	req := &BatchDeleteVectorsRequest{
		Namespace: "test-ns",
		IDs:       []uint64{},
	}

	resp, err := svc.BatchDeleteVectors(tenantctx.WithSystem(context.Background()), req)

	require.Error(t, err)
	assert.Nil(t, resp)
}

func TestVectorService_ListVectors_EmptyNamespace(t *testing.T) {
	storage := newVecMockStorage()
	logger := newVecTestLogger()

	svc, err := NewVectorService(storage, logger)
	require.NoError(t, err)

	req := &ListVectorsRequest{
		Namespace: "",
	}

	resp, err := svc.ListVectors(tenantctx.WithSystem(context.Background()), req)

	require.Error(t, err)
	assert.Nil(t, resp)
}

func TestVectorService_UpdateMetadata_EmptyNamespace(t *testing.T) {
	storage := newVecMockStorage()
	logger := newVecTestLogger()

	svc, err := NewVectorService(storage, logger)
	require.NoError(t, err)

	req := &UpdateVectorMetadataRequest{
		Namespace: "",
		ID:        1,
		Metadata:  map[string]interface{}{"key": "value"},
	}

	resp, err := svc.UpdateMetadata(tenantctx.WithSystem(context.Background()), req)

	require.Error(t, err)
	assert.Nil(t, resp)
}

func TestVectorService_SearchByID_EmptyNamespace(t *testing.T) {
	storage := newVecMockStorage()
	logger := newVecTestLogger()

	svc, err := NewVectorService(storage, logger)
	require.NoError(t, err)

	req := &SearchByIDRequest{
		Namespace: "",
		ID:        1,
		K:         10,
	}

	resp, err := svc.SearchByID(tenantctx.WithSystem(context.Background()), req)

	require.Error(t, err)
	assert.Nil(t, resp)
}

func TestVectorService_HybridSearch_EmptyRequest(t *testing.T) {
	storage := newVecMockStorage()
	logger := newVecTestLogger()

	svc, err := NewVectorService(storage, logger)
	require.NoError(t, err)

	req := &HybridSearchRequest{
		Namespace:   "test-ns",
		QueryVector: []float32{0.1, 0.2},
		K:           0,
	}

	resp, err := svc.HybridSearch(tenantctx.WithSystem(context.Background()), req)

	require.Error(t, err)
	assert.Nil(t, resp)
}

func TestVectorService_HybridSearch_EmptyNamespace(t *testing.T) {
	storage := newVecMockStorage()
	logger := newVecTestLogger()

	svc, err := NewVectorService(storage, logger)
	require.NoError(t, err)

	req := &HybridSearchRequest{
		Namespace:   "",
		QueryVector: []float32{0.1, 0.2},
		K:           10,
	}

	resp, err := svc.HybridSearch(tenantctx.WithSystem(context.Background()), req)

	require.Error(t, err)
	assert.Nil(t, resp)
}

func TestVectorService_GetCompactionProgress_EmptyOperationID(t *testing.T) {
	storage := newVecMockStorage()
	logger := newVecTestLogger()

	svc, err := NewVectorService(storage, logger)
	require.NoError(t, err)

	req := &GetCompactionProgressRequest{
		OperationID: "",
	}

	resp, err := svc.GetCompactionProgress(tenantctx.WithSystem(context.Background()), req)

	require.Error(t, err)
	assert.Nil(t, resp)
}

// =============================================================================
// RebuildJobState and CompactionJobState Struct Tests
// =============================================================================

func TestRebuildJobState_Fields(t *testing.T) {
	now := time.Now()
	completed := now.Add(time.Minute)

	state := &RebuildJobState{
		JobID:            "rebuild-123",
		Namespace:        "test-ns",
		InProgress:       true,
		VectorsProcessed: 500,
		TotalVectors:     1000,
		StartedAt:        now,
		CompletedAt:      &completed,
		Error:            nil,
	}

	assert.Equal(t, "rebuild-123", state.JobID)
	assert.Equal(t, "test-ns", state.Namespace)
	assert.True(t, state.InProgress)
	assert.Equal(t, uint64(500), state.VectorsProcessed)
	assert.Equal(t, uint64(1000), state.TotalVectors)
}

func TestCompactionJobState_Fields(t *testing.T) {
	now := time.Now()

	state := &CompactionJobState{
		OperationID:    "compact-456",
		Namespace:      "test-ns",
		InProgress:     false,
		BytesCompacted: 1024,
		TotalBytes:     2048,
		StartedAt:      now,
		Error:          errors.New("compaction failed"),
	}

	assert.Equal(t, "compact-456", state.OperationID)
	assert.False(t, state.InProgress)
	assert.Equal(t, int64(1024), state.BytesCompacted)
	assert.Error(t, state.Error)
}
