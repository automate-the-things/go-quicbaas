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
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	qrdbtransport "github.com/jeremyhahn/go-qrdb/sdk/go/transport"

	dberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// =============================================================================
// Mock KV Transport for kvParameterManager tests
// =============================================================================

// mockKVTransport is a parameter store whose verbs a test replaces.
type mockKVTransport struct {
	getFn    func(ctx context.Context, key string) ([]byte, error)
	putFn    func(ctx context.Context, key string, value []byte) error
	deleteFn func(ctx context.Context, key string) error
	scanFn   func(ctx context.Context, prefix string) (map[string][]byte, error)
}

func (m *mockKVTransport) Get(ctx context.Context, key string) ([]byte, error) {
	if m.getFn != nil {
		return m.getFn(ctx, key)
	}
	return nil, &qrdbtransport.KeyNotFoundError{Key: key}
}

func (m *mockKVTransport) Put(ctx context.Context, key string, value []byte) error {
	if m.putFn != nil {
		return m.putFn(ctx, key, value)
	}
	return nil
}

func (m *mockKVTransport) PutIfAbsent(ctx context.Context, key string, value []byte) (bool, error) {
	if err := m.Put(ctx, key, value); err != nil {
		return false, err
	}
	return true, nil
}

func (m *mockKVTransport) Delete(ctx context.Context, key string) error {
	if m.deleteFn != nil {
		return m.deleteFn(ctx, key)
	}
	return nil
}

func (m *mockKVTransport) Scan(ctx context.Context, prefix string, fn func(key string, value []byte) error) error {
	if m.scanFn == nil {
		return nil
	}
	pairs, err := m.scanFn(ctx, prefix)
	if err != nil {
		return err
	}
	for k, v := range pairs {
		if err := fn(k, v); err != nil {
			return err
		}
	}
	return nil
}

func (m *mockKVTransport) List(ctx context.Context, prefix string) ([]string, error) {
	var keys []string
	err := m.Scan(ctx, prefix, func(key string, _ []byte) error {
		keys = append(keys, key)
		return nil
	})
	return keys, err
}

func (m *mockKVTransport) Exists(ctx context.Context, key string) (bool, error) {
	data, err := m.Get(ctx, key)
	return data != nil, err
}

// mockParamClientProvider names the store a test's manager is built over; a
// set forShardErr is a store that cannot be opened.
type mockParamClientProvider struct {
	transport   *mockKVTransport
	forShardErr error
}

// store returns the store the manager is built over.
func (p *mockParamClientProvider) store() ParameterKVStore {
	if p.forShardErr == nil {
		return p.transport
	}
	return &mockKVTransport{
		getFn:    func(context.Context, string) ([]byte, error) { return nil, p.forShardErr },
		putFn:    func(context.Context, string, []byte) error { return p.forShardErr },
		deleteFn: func(context.Context, string) error { return p.forShardErr },
		scanFn:   func(context.Context, string) (map[string][]byte, error) { return nil, p.forShardErr },
	}
}

// =============================================================================
// Test Helpers for kvParameterManager
// =============================================================================

// paramTestTenant is the tenant paramTestCtx's caller belongs to.
const paramTestTenant = "tenant-a"

// paramTestCtx is the context of an authenticated caller of paramTestTenant.
func paramTestCtx() context.Context {
	return paramCallerCtx(paramTestTenant)
}

// paramCallerCtx is the context of an authenticated caller of tenantID.
func paramCallerCtx(tenantID string) context.Context {
	return qrdbsdk.WithIdentity(tenantctx.WithTenant(context.Background(), tenantID),
		&qrdbsdk.Identity{UserID: 7, TenantID: tenantID})
}

func newTestKVParameterManager(t *testing.T, provider *mockParamClientProvider) *kvParameterManager {
	t.Helper()
	return newKVParameterManager(provider.store(), createTestLogger(t))
}

func newTestKVParamManagerNoLogger(provider *mockParamClientProvider) *kvParameterManager {
	return newKVParameterManager(provider.store(), nil)
}

func newMockProvider(transport *mockKVTransport) *mockParamClientProvider {
	return &mockParamClientProvider{transport: transport}
}

// =============================================================================
// Store Tests
// =============================================================================

func TestKVParameterManager_Store_Success(t *testing.T) {
	transport := &mockKVTransport{
		getFn: func(_ context.Context, _ string) ([]byte, error) {
			return nil, &qrdbtransport.KeyNotFoundError{Key: "test"}
		},
		putFn: func(_ context.Context, _ string, _ []byte) error {
			return nil
		},
	}
	pm := newTestKVParameterManager(t, newMockProvider(transport))
	ctx := paramTestCtx()

	err := pm.Store(ctx, "/app/db-host", []byte("localhost"), nil, false)
	require.NoError(t, err)
}

func TestKVParameterManager_Store_ClosedManager(t *testing.T) {
	pm := newTestKVParameterManager(t, newMockProvider(&mockKVTransport{}))
	pm.closed.Store(true)

	err := pm.Store(paramTestCtx(), "/app/key", []byte("val"), nil, false)
	require.Error(t, err)

	var dErr *dberrors.QBError
	require.True(t, dberrors.As(err, &dErr))
	assert.Equal(t, dberrors.ErrUnavailable, dErr.Code)
}

func TestKVParameterManager_StoreWithOptions_EmptyPath(t *testing.T) {
	pm := newTestKVParameterManager(t, newMockProvider(&mockKVTransport{}))

	err := pm.StoreWithOptions(paramTestCtx(), "", []byte("val"), nil, false, nil)
	require.Error(t, err)
}

func TestKVParameterManager_StoreWithOptions_AlreadyExists(t *testing.T) {
	transport := &mockKVTransport{
		getFn: func(_ context.Context, _ string) ([]byte, error) {
			return []byte("existing"), nil // exists
		},
	}
	pm := newTestKVParameterManager(t, newMockProvider(transport))

	err := pm.StoreWithOptions(paramTestCtx(), "/app/key", []byte("val"), nil, false, nil)
	require.Error(t, err)
}

func TestKVParameterManager_StoreWithOptions_OverwriteExisting(t *testing.T) {
	transport := &mockKVTransport{
		getFn: func(_ context.Context, _ string) ([]byte, error) {
			return []byte("existing"), nil
		},
		putFn: func(_ context.Context, _ string, _ []byte) error {
			return nil
		},
	}
	pm := newTestKVParameterManager(t, newMockProvider(transport))

	err := pm.StoreWithOptions(paramTestCtx(), "/app/key", []byte("new-val"), nil, true, nil)
	require.NoError(t, err)
}

func TestKVParameterManager_StoreWithOptions_WithMetadata(t *testing.T) {
	transport := &mockKVTransport{
		getFn: func(_ context.Context, _ string) ([]byte, error) {
			return nil, &qrdbtransport.KeyNotFoundError{Key: "test"}
		},
		putFn: func(_ context.Context, _ string, _ []byte) error {
			return nil
		},
	}
	pm := newTestKVParameterManager(t, newMockProvider(transport))
	ctx := paramTestCtx()

	meta := &interfaces.ParameterMetadata{
		Type:       "SecureString",
		Tags:       map[string]string{"env": "prod"},
		TTLSeconds: 3600,
	}

	err := pm.StoreWithOptions(ctx, "/app/secret", []byte("secret-val"), meta, false, nil)
	require.NoError(t, err)
}

func TestKVParameterManager_StoreWithOptions_PutFails(t *testing.T) {
	transport := &mockKVTransport{
		getFn: func(_ context.Context, _ string) ([]byte, error) {
			return nil, &qrdbtransport.KeyNotFoundError{Key: "test"}
		},
		putFn: func(_ context.Context, _ string, _ []byte) error {
			return errors.New("raft unavailable")
		},
	}
	pm := newTestKVParameterManager(t, newMockProvider(transport))

	err := pm.StoreWithOptions(paramTestCtx(), "/app/key", []byte("val"), nil, false, nil)
	require.Error(t, err)

	var dErr *dberrors.QBError
	require.True(t, dberrors.As(err, &dErr))
	assert.Equal(t, dberrors.ErrInternal, dErr.Code)
}

func TestKVParameterManager_StoreWithOptions_NilLogger(t *testing.T) {
	transport := &mockKVTransport{
		getFn: func(_ context.Context, _ string) ([]byte, error) {
			return nil, &qrdbtransport.KeyNotFoundError{Key: "test"}
		},
		putFn: func(_ context.Context, _ string, _ []byte) error {
			return nil
		},
	}
	pm := newTestKVParamManagerNoLogger(newMockProvider(transport))

	// Should not panic with nil logger
	err := pm.StoreWithOptions(paramTestCtx(), "/app/key", []byte("val"), nil, false, nil)
	require.NoError(t, err)
}

func TestKVParameterManager_StoreWithOptions_ClientProviderError(t *testing.T) {
	provider := &mockParamClientProvider{
		transport:   &mockKVTransport{},
		forShardErr: errors.New("provider unavailable"),
	}
	pm := newTestKVParameterManager(t, provider)

	err := pm.StoreWithOptions(paramTestCtx(), "/app/key", []byte("val"), nil, false, nil)
	require.Error(t, err)

	var dErr *dberrors.QBError
	require.True(t, dberrors.As(err, &dErr))
	assert.Equal(t, dberrors.ErrInternal, dErr.Code)
}

// =============================================================================
// Get Tests
// =============================================================================

func TestKVParameterManager_Get_Success(t *testing.T) {
	stored := &storedParameter{
		Value: []byte("test-value"),
		Metadata: &interfaces.ParameterMetadata{
			Type:      "string",
			Tags:      map[string]string{"env": "test"},
			CreatedAt: time.Now(),
			UpdatedAt: time.Now(),
		},
	}
	data, err := json.Marshal(stored)
	require.NoError(t, err)

	transport := &mockKVTransport{
		getFn: func(_ context.Context, _ string) ([]byte, error) {
			return data, nil
		},
	}
	pm := newTestKVParameterManager(t, newMockProvider(transport))

	value, meta, err := pm.Get(paramTestCtx(), "/app/key", false)
	require.NoError(t, err)
	assert.Equal(t, []byte("test-value"), value)
	assert.Equal(t, "string", meta.Type)
}

func TestKVParameterManager_Get_ClosedManager(t *testing.T) {
	pm := newTestKVParameterManager(t, newMockProvider(&mockKVTransport{}))
	pm.closed.Store(true)

	_, _, err := pm.Get(paramTestCtx(), "/app/key", false)
	require.Error(t, err)

	var dErr *dberrors.QBError
	require.True(t, dberrors.As(err, &dErr))
	assert.Equal(t, dberrors.ErrUnavailable, dErr.Code)
}

func TestKVParameterManager_Get_NotFound(t *testing.T) {
	transport := &mockKVTransport{
		getFn: func(_ context.Context, key string) ([]byte, error) {
			return nil, &qrdbtransport.KeyNotFoundError{Key: key}
		},
	}
	pm := newTestKVParameterManager(t, newMockProvider(transport))

	_, _, err := pm.Get(paramTestCtx(), "/app/missing", false)
	require.Error(t, err)
}

func TestKVParameterManager_Get_ClientProviderError(t *testing.T) {
	provider := &mockParamClientProvider{
		transport:   &mockKVTransport{},
		forShardErr: errors.New("provider unavailable"),
	}
	pm := newTestKVParameterManager(t, provider)

	_, _, err := pm.Get(paramTestCtx(), "/app/key", false)
	require.Error(t, err)

	var dErr *dberrors.QBError
	require.True(t, dberrors.As(err, &dErr))
	assert.Equal(t, dberrors.ErrInternal, dErr.Code)
}

func TestKVParameterManager_Get_InvalidJSON(t *testing.T) {
	transport := &mockKVTransport{
		getFn: func(_ context.Context, _ string) ([]byte, error) {
			return []byte("not-valid-json"), nil
		},
	}
	pm := newTestKVParameterManager(t, newMockProvider(transport))

	_, _, err := pm.Get(paramTestCtx(), "/app/key", false)
	require.Error(t, err)

	var dErr *dberrors.QBError
	require.True(t, dberrors.As(err, &dErr))
	assert.Equal(t, dberrors.ErrInternal, dErr.Code)
}

func TestKVParameterManager_Get_Expired(t *testing.T) {
	pastTime := time.Now().Add(-1 * time.Hour)
	stored := &storedParameter{
		Value: []byte("expired-value"),
		Metadata: &interfaces.ParameterMetadata{
			Type:      "string",
			Tags:      map[string]string{},
			ExpiresAt: &pastTime,
			CreatedAt: time.Now().Add(-2 * time.Hour),
			UpdatedAt: time.Now().Add(-2 * time.Hour),
		},
	}
	data, err := json.Marshal(stored)
	require.NoError(t, err)

	transport := &mockKVTransport{
		getFn: func(_ context.Context, _ string) ([]byte, error) {
			return data, nil
		},
	}
	pm := newTestKVParameterManager(t, newMockProvider(transport))

	_, _, err = pm.Get(paramTestCtx(), "/app/expired-key", false)
	require.Error(t, err)
}

// =============================================================================
// Delete Tests
// =============================================================================

func TestKVParameterManager_Delete_Success(t *testing.T) {
	transport := &mockKVTransport{
		getFn: func(_ context.Context, _ string) ([]byte, error) {
			return []byte("exists"), nil
		},
		deleteFn: func(_ context.Context, _ string) error {
			return nil
		},
	}
	pm := newTestKVParameterManager(t, newMockProvider(transport))

	err := pm.Delete(paramTestCtx(), "/app/key")
	require.NoError(t, err)
}

func TestKVParameterManager_Delete_ClosedManager(t *testing.T) {
	pm := newTestKVParameterManager(t, newMockProvider(&mockKVTransport{}))
	pm.closed.Store(true)

	err := pm.Delete(paramTestCtx(), "/app/key")
	require.Error(t, err)

	var dErr *dberrors.QBError
	require.True(t, dberrors.As(err, &dErr))
	assert.Equal(t, dberrors.ErrUnavailable, dErr.Code)
}

func TestKVParameterManager_Delete_NotFound(t *testing.T) {
	transport := &mockKVTransport{
		getFn: func(_ context.Context, key string) ([]byte, error) {
			return nil, &qrdbtransport.KeyNotFoundError{Key: key}
		},
	}
	pm := newTestKVParameterManager(t, newMockProvider(transport))

	err := pm.Delete(paramTestCtx(), "/app/missing")
	require.Error(t, err)
}

func TestKVParameterManager_Delete_DeleteFails(t *testing.T) {
	transport := &mockKVTransport{
		getFn: func(_ context.Context, _ string) ([]byte, error) {
			return []byte("exists"), nil
		},
		deleteFn: func(_ context.Context, _ string) error {
			return errors.New("raft error")
		},
	}
	pm := newTestKVParameterManager(t, newMockProvider(transport))

	err := pm.Delete(paramTestCtx(), "/app/key")
	require.Error(t, err)

	var dErr *dberrors.QBError
	require.True(t, dberrors.As(err, &dErr))
	assert.Equal(t, dberrors.ErrInternal, dErr.Code)
}

func TestKVParameterManager_Delete_NilLogger(t *testing.T) {
	transport := &mockKVTransport{
		getFn: func(_ context.Context, _ string) ([]byte, error) {
			return []byte("exists"), nil
		},
		deleteFn: func(_ context.Context, _ string) error {
			return nil
		},
	}
	pm := newTestKVParamManagerNoLogger(newMockProvider(transport))

	err := pm.Delete(paramTestCtx(), "/app/key")
	require.NoError(t, err)
}

func TestKVParameterManager_Delete_ClientProviderError(t *testing.T) {
	provider := &mockParamClientProvider{
		transport:   &mockKVTransport{},
		forShardErr: errors.New("provider unavailable"),
	}
	pm := newTestKVParameterManager(t, provider)

	err := pm.Delete(paramTestCtx(), "/app/key")
	require.Error(t, err)

	var dErr *dberrors.QBError
	require.True(t, dberrors.As(err, &dErr))
	assert.Equal(t, dberrors.ErrInternal, dErr.Code)
}

// =============================================================================
// List Tests
// =============================================================================

func TestKVParameterManager_List_ClosedManager(t *testing.T) {
	pm := newTestKVParameterManager(t, newMockProvider(&mockKVTransport{}))
	pm.closed.Store(true)

	_, _, err := pm.List(paramTestCtx(), "", true, 100, "")
	require.Error(t, err)

	var dErr *dberrors.QBError
	require.True(t, dberrors.As(err, &dErr))
	assert.Equal(t, dberrors.ErrUnavailable, dErr.Code)
}

func TestKVParameterManager_List_EmptyResult(t *testing.T) {
	transport := &mockKVTransport{
		scanFn: func(_ context.Context, _ string) (map[string][]byte, error) {
			return nil, nil
		},
	}
	pm := newTestKVParameterManager(t, newMockProvider(transport))

	paths, cursor, err := pm.List(paramTestCtx(), "", true, 100, "")
	require.NoError(t, err)
	assert.Empty(t, paths)
	assert.Empty(t, cursor)
}

func TestKVParameterManager_List_WithResults(t *testing.T) {
	transport := &mockKVTransport{
		scanFn: func(_ context.Context, _ string) (map[string][]byte, error) {
			return map[string][]byte{
				"_qb/parameters/tenant-a//app/db-host": []byte("val1"),
				"_qb/parameters/tenant-a//app/db-port": []byte("val2"),
			}, nil
		},
	}
	pm := newTestKVParameterManager(t, newMockProvider(transport))

	paths, _, err := pm.List(paramTestCtx(), "/app/", true, 100, "")
	require.NoError(t, err)
	assert.Len(t, paths, 2)
	assert.Contains(t, paths, "/app/db-host")
	assert.Contains(t, paths, "/app/db-port")
}

func TestKVParameterManager_List_WithLimit(t *testing.T) {
	transport := &mockKVTransport{
		scanFn: func(_ context.Context, _ string) (map[string][]byte, error) {
			return map[string][]byte{
				"_qb/parameters/tenant-a//a": []byte("v1"),
				"_qb/parameters/tenant-a//b": []byte("v2"),
				"_qb/parameters/tenant-a//c": []byte("v3"),
			}, nil
		},
	}
	pm := newTestKVParameterManager(t, newMockProvider(transport))

	paths, cursor, err := pm.List(paramTestCtx(), "/", true, 2, "")
	require.NoError(t, err)
	assert.Len(t, paths, 2)
	assert.NotEmpty(t, cursor)
}

func TestKVParameterManager_List_WithCursor(t *testing.T) {
	transport := &mockKVTransport{
		scanFn: func(_ context.Context, _ string) (map[string][]byte, error) {
			return map[string][]byte{
				"_qb/parameters/tenant-a//a": []byte("v1"),
				"_qb/parameters/tenant-a//b": []byte("v2"),
				"_qb/parameters/tenant-a//c": []byte("v3"),
			}, nil
		},
	}
	pm := newTestKVParameterManager(t, newMockProvider(transport))

	paths, _, err := pm.List(paramTestCtx(), "/", true, 100, "/b")
	require.NoError(t, err)
	// Only /c should be returned (paths after cursor "/b")
	assert.Len(t, paths, 1)
	assert.Equal(t, "/c", paths[0])
}

func TestKVParameterManager_List_NonRecursive(t *testing.T) {
	transport := &mockKVTransport{
		scanFn: func(_ context.Context, _ string) (map[string][]byte, error) {
			return map[string][]byte{
				"_qb/parameters/tenant-a//app/key1":     []byte("v1"),
				"_qb/parameters/tenant-a//app/sub/key2": []byte("v2"),
			}, nil
		},
	}
	pm := newTestKVParameterManager(t, newMockProvider(transport))

	paths, _, err := pm.List(paramTestCtx(), "/app/", false, 100, "")
	require.NoError(t, err)
	// Non-recursive: should exclude nested /app/sub/key2
	assert.Len(t, paths, 1)
	assert.Equal(t, "/app/key1", paths[0])
}

// =============================================================================
// GetBatch Tests
// =============================================================================

func TestKVParameterManager_GetBatch_Success(t *testing.T) {
	stored := &storedParameter{
		Value: []byte("val1"),
		Metadata: &interfaces.ParameterMetadata{
			Type:      "string",
			Tags:      map[string]string{},
			CreatedAt: time.Now(),
			UpdatedAt: time.Now(),
		},
	}
	data, err := json.Marshal(stored)
	require.NoError(t, err)

	transport := &mockKVTransport{
		getFn: func(_ context.Context, key string) ([]byte, error) {
			if key == "_qb/parameters/tenant-a//app/key1" {
				return data, nil
			}
			return nil, &qrdbtransport.KeyNotFoundError{Key: key}
		},
	}
	pm := newTestKVParameterManager(t, newMockProvider(transport))

	results, errs, err := pm.GetBatch(paramTestCtx(), []string{"/app/key1", "/app/missing"}, false)
	require.NoError(t, err)
	assert.Len(t, results, 1)
	assert.Len(t, errs, 1)
	assert.Contains(t, results, "/app/key1")
	assert.Contains(t, errs, "/app/missing")
}

func TestKVParameterManager_GetBatch_AllNotFound(t *testing.T) {
	transport := &mockKVTransport{
		getFn: func(_ context.Context, key string) ([]byte, error) {
			return nil, &qrdbtransport.KeyNotFoundError{Key: key}
		},
	}
	pm := newTestKVParameterManager(t, newMockProvider(transport))

	results, errs, err := pm.GetBatch(paramTestCtx(), []string{"/a", "/b"}, false)
	require.NoError(t, err)
	assert.Empty(t, results)
	assert.Len(t, errs, 2)
}

// =============================================================================
// StoreBatch Tests
// =============================================================================

func TestKVParameterManager_StoreBatch_Success(t *testing.T) {
	transport := &mockKVTransport{
		getFn: func(_ context.Context, key string) ([]byte, error) {
			return nil, &qrdbtransport.KeyNotFoundError{Key: key}
		},
		putFn: func(_ context.Context, _ string, _ []byte) error {
			return nil
		},
	}
	pm := newTestKVParameterManager(t, newMockProvider(transport))

	entries := []*interfaces.ParameterEntry{
		{Path: "/app/key1", Value: []byte("val1")},
		{Path: "/app/key2", Value: []byte("val2")},
	}

	err := pm.StoreBatch(paramTestCtx(), entries, false, nil)
	require.NoError(t, err)
}

func TestKVParameterManager_StoreBatch_PartialFailure(t *testing.T) {
	callCount := 0
	transport := &mockKVTransport{
		getFn: func(_ context.Context, key string) ([]byte, error) {
			return nil, &qrdbtransport.KeyNotFoundError{Key: key}
		},
		putFn: func(_ context.Context, _ string, _ []byte) error {
			callCount++
			if callCount > 1 {
				return errors.New("raft error")
			}
			return nil
		},
	}
	pm := newTestKVParameterManager(t, newMockProvider(transport))

	entries := []*interfaces.ParameterEntry{
		{Path: "/app/key1", Value: []byte("val1")},
		{Path: "/app/key2", Value: []byte("val2")},
	}

	err := pm.StoreBatch(paramTestCtx(), entries, false, nil)
	require.Error(t, err)
}

// =============================================================================
// DeleteBatch Tests
// =============================================================================

func TestKVParameterManager_DeleteBatch_Success(t *testing.T) {
	transport := &mockKVTransport{
		getFn: func(_ context.Context, _ string) ([]byte, error) {
			return []byte("exists"), nil
		},
		deleteFn: func(_ context.Context, _ string) error {
			return nil
		},
	}
	pm := newTestKVParameterManager(t, newMockProvider(transport))

	results, errs, err := pm.DeleteBatch(paramTestCtx(), []string{"/app/key1", "/app/key2"})
	require.NoError(t, err)
	assert.Len(t, results, 2)
	assert.True(t, results["/app/key1"])
	assert.True(t, results["/app/key2"])
	assert.Empty(t, errs)
}

func TestKVParameterManager_DeleteBatch_PartialFailure(t *testing.T) {
	transport := &mockKVTransport{
		getFn: func(_ context.Context, key string) ([]byte, error) {
			if key == "_qb/parameters/tenant-a//app/key1" {
				return []byte("exists"), nil
			}
			return nil, &qrdbtransport.KeyNotFoundError{Key: key}
		},
		deleteFn: func(_ context.Context, _ string) error {
			return nil
		},
	}
	pm := newTestKVParameterManager(t, newMockProvider(transport))

	results, errs, err := pm.DeleteBatch(paramTestCtx(), []string{"/app/key1", "/app/missing"})
	require.NoError(t, err)
	assert.True(t, results["/app/key1"])
	assert.False(t, results["/app/missing"])
	assert.Len(t, errs, 1)
}

// =============================================================================
// SearchByTags Tests
// =============================================================================

func TestKVParameterManager_SearchByTags_ClosedManager(t *testing.T) {
	pm := newTestKVParameterManager(t, newMockProvider(&mockKVTransport{}))
	pm.closed.Store(true)

	_, _, err := pm.SearchByTags(paramTestCtx(), map[string]string{"env": "prod"}, "", 100, "")
	require.Error(t, err)

	var dErr *dberrors.QBError
	require.True(t, dberrors.As(err, &dErr))
	assert.Equal(t, dberrors.ErrUnavailable, dErr.Code)
}

func TestKVParameterManager_SearchByTags_NoMatches(t *testing.T) {
	transport := &mockKVTransport{
		scanFn: func(_ context.Context, _ string) (map[string][]byte, error) {
			return nil, nil
		},
	}
	pm := newTestKVParameterManager(t, newMockProvider(transport))

	paths, _, err := pm.SearchByTags(paramTestCtx(), map[string]string{"env": "prod"}, "", 100, "")
	require.NoError(t, err)
	assert.Empty(t, paths)
}

// =============================================================================
// GetBackendType Tests
// =============================================================================

func TestKVParameterManager_GetBackendType(t *testing.T) {
	pm := newTestKVParameterManager(t, newMockProvider(&mockKVTransport{}))
	assert.Equal(t, "kv", pm.GetBackendType())
}

func TestKVParameterManager_GetBackendType_IsConsistent(t *testing.T) {
	pm := newTestKVParameterManager(t, newMockProvider(&mockKVTransport{}))
	first := pm.GetBackendType()
	second := pm.GetBackendType()
	assert.Equal(t, first, second)
}

// =============================================================================
// Close Tests
// =============================================================================

func TestKVParameterManager_Close_Success(t *testing.T) {
	pm := newTestKVParameterManager(t, newMockProvider(&mockKVTransport{}))
	err := pm.Close()
	require.NoError(t, err)
	assert.True(t, pm.closed.Load())
}

func TestKVParameterManager_Close_Idempotent(t *testing.T) {
	pm := newTestKVParameterManager(t, newMockProvider(&mockKVTransport{}))
	err := pm.Close()
	require.NoError(t, err)

	err = pm.Close()
	require.NoError(t, err)
}

func TestKVParameterManager_Close_NilLogger(t *testing.T) {
	pm := newTestKVParamManagerNoLogger(newMockProvider(&mockKVTransport{}))
	err := pm.Close()
	require.NoError(t, err)
}

// =============================================================================
// ScanKeys Tests
// =============================================================================

func TestKVParameterManager_List_StoreErrorIsReturned(t *testing.T) {
	transport := &mockKVTransport{
		scanFn: func(_ context.Context, _ string) (map[string][]byte, error) {
			return nil, errors.New("scan failed")
		},
	}
	pm := newTestKVParameterManager(t, newMockProvider(transport))

	_, _, err := pm.List(paramTestCtx(), "", true, 0, "")
	var qe *dberrors.QBError
	require.ErrorAs(t, err, &qe)
	assert.Equal(t, dberrors.ErrInternal, qe.Code)
}
