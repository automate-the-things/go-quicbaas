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

package security

import (
	"bytes"
	"context"
	"errors"
	"io"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/api"
	"github.com/jeremyhahn/go-quicbaas/pkg/objectstore"
)

// mockObjStore is a mock implementation of objectstore.Store for testing.
type mockObjStore struct {
	getFunc        func(key string) (io.ReadCloser, error)
	putFunc        func(key string, data io.Reader) error
	deleteFunc     func(key string) error
	listFunc       func(prefix string) ([]string, error)
	closeFunc      func() error
	implementClose bool
}

func (m *mockObjStore) PutWithContext(ctx context.Context, key string, data io.Reader) error {
	if m.putFunc != nil {
		return m.putFunc(key, data)
	}
	return nil
}

func (m *mockObjStore) GetWithContext(ctx context.Context, key string) (io.ReadCloser, error) {
	if m.getFunc != nil {
		return m.getFunc(key)
	}
	return nil, errors.New("not implemented")
}

func (m *mockObjStore) DeleteWithContext(ctx context.Context, key string) error {
	if m.deleteFunc != nil {
		return m.deleteFunc(key)
	}
	return nil
}

func (m *mockObjStore) ListWithContext(ctx context.Context, prefix string) ([]string, error) {
	if m.listFunc != nil {
		return m.listFunc(prefix)
	}
	return nil, nil
}

func (m *mockObjStore) Close() error {
	if m.implementClose && m.closeFunc != nil {
		return m.closeFunc()
	}
	return errors.New("close not implemented")
}

// closableReader wraps an io.Reader to implement io.ReadCloser.
type closableReader struct {
	*bytes.Reader
	closeFunc func() error
}

func (c *closableReader) Close() error {
	if c.closeFunc != nil {
		return c.closeFunc()
	}
	return nil
}

func TestNewObjStoreAdapter(t *testing.T) {
	mock := &mockObjStore{}
	adapter := NewObjStoreAdapter(mock)

	require.NotNil(t, adapter)
	assert.IsType(t, &ObjStoreAdapter{}, adapter)
}

func TestObjStoreAdapter_Get_Success(t *testing.T) {
	ctx := context.Background()
	testData := []byte("test-key-data")
	mock := &mockObjStore{
		getFunc: func(key string) (io.ReadCloser, error) {
			return &closableReader{Reader: bytes.NewReader(testData)}, nil
		},
	}

	adapter := NewObjStoreAdapter(mock)
	data, err := adapter.Get(ctx, "test-key")

	assert.NoError(t, err)
	assert.Equal(t, testData, data)
}

func TestObjStoreAdapter_Get_ObjStoreError(t *testing.T) {
	ctx := context.Background()
	expectedErr := errors.New("objstore get error")
	mock := &mockObjStore{
		getFunc: func(key string) (io.ReadCloser, error) {
			return nil, expectedErr
		},
	}

	adapter := NewObjStoreAdapter(mock)
	data, err := adapter.Get(ctx, "test-key")

	assert.Error(t, err)
	assert.Nil(t, data)
	assert.Equal(t, expectedErr, err)
}

func TestObjStoreAdapter_Get_ReadError(t *testing.T) {
	ctx := context.Background()
	readErr := errors.New("read error")
	mock := &mockObjStore{
		getFunc: func(key string) (io.ReadCloser, error) {
			return &closableReader{
				Reader: bytes.NewReader(nil),
				closeFunc: func() error {
					// Simulate a reader that fails on read
					return nil
				},
			}, nil
		},
	}

	// Create a failing reader
	failingReader := &failingReadCloser{err: readErr}
	mock.getFunc = func(key string) (io.ReadCloser, error) {
		return failingReader, nil
	}

	adapter := NewObjStoreAdapter(mock)
	data, err := adapter.Get(ctx, "test-key")

	assert.Error(t, err)
	assert.Nil(t, data)
	assert.Contains(t, err.Error(), "read data failed")
}

func TestObjStoreAdapter_Put_Success(t *testing.T) {
	ctx := context.Background()
	testValue := []byte("test-value")
	var capturedKey string
	var capturedData []byte

	mock := &mockObjStore{
		putFunc: func(key string, data io.Reader) error {
			capturedKey = key
			capturedData, _ = io.ReadAll(data)
			return nil
		},
	}

	adapter := NewObjStoreAdapter(mock)
	err := adapter.Put(ctx, "test-key", testValue)

	assert.NoError(t, err)
	assert.Equal(t, "test-key", capturedKey)
	assert.Equal(t, testValue, capturedData)
}

func TestObjStoreAdapter_Put_LargeValue(t *testing.T) {
	ctx := context.Background()
	// Test putting a large value to verify the adapter handles it correctly
	testValue := bytes.Repeat([]byte("a"), 4096)

	mock := &mockObjStore{
		putFunc: func(key string, data io.Reader) error {
			return nil
		},
	}

	adapter := NewObjStoreAdapter(mock)
	err := adapter.Put(ctx, "test-key", testValue)

	assert.NoError(t, err)
}

func TestObjStoreAdapter_Put_Error(t *testing.T) {
	ctx := context.Background()
	expectedErr := errors.New("put error")
	mock := &mockObjStore{
		putFunc: func(key string, data io.Reader) error {
			return expectedErr
		},
	}

	adapter := NewObjStoreAdapter(mock)
	err := adapter.Put(ctx, "test-key", []byte("value"))

	assert.Error(t, err)
	assert.Equal(t, expectedErr, err)
}

func TestObjStoreAdapter_Delete_Success(t *testing.T) {
	ctx := context.Background()
	var deletedKey string
	mock := &mockObjStore{
		deleteFunc: func(key string) error {
			deletedKey = key
			return nil
		},
	}

	adapter := NewObjStoreAdapter(mock)
	err := adapter.Delete(ctx, "test-key")

	assert.NoError(t, err)
	assert.Equal(t, "test-key", deletedKey)
}

func TestObjStoreAdapter_Delete_Error(t *testing.T) {
	ctx := context.Background()
	expectedErr := errors.New("delete error")
	mock := &mockObjStore{
		deleteFunc: func(key string) error {
			return expectedErr
		},
	}

	adapter := NewObjStoreAdapter(mock)
	err := adapter.Delete(ctx, "test-key")

	assert.Error(t, err)
	assert.Equal(t, expectedErr, err)
}

func TestObjStoreAdapter_List_Success(t *testing.T) {
	ctx := context.Background()
	expectedKeys := []string{"key1", "key2", "key3"}
	var capturedPrefix string

	mock := &mockObjStore{
		listFunc: func(prefix string) ([]string, error) {
			capturedPrefix = prefix
			return expectedKeys, nil
		},
	}

	adapter := NewObjStoreAdapter(mock)
	keys, err := adapter.List(ctx, "test-prefix")

	assert.NoError(t, err)
	assert.Equal(t, "test-prefix", capturedPrefix)
	assert.Equal(t, expectedKeys, keys)
}

func TestObjStoreAdapter_List_Error(t *testing.T) {
	ctx := context.Background()
	expectedErr := errors.New("list error")
	mock := &mockObjStore{
		listFunc: func(prefix string) ([]string, error) {
			return nil, expectedErr
		},
	}

	adapter := NewObjStoreAdapter(mock)
	keys, err := adapter.List(ctx, "prefix")

	assert.Error(t, err)
	assert.Nil(t, keys)
	assert.Equal(t, expectedErr, err)
}

func TestObjStoreAdapter_List_EmptyResult(t *testing.T) {
	ctx := context.Background()
	mock := &mockObjStore{
		listFunc: func(prefix string) ([]string, error) {
			return []string{}, nil
		},
	}

	adapter := NewObjStoreAdapter(mock)
	keys, err := adapter.List(ctx, "prefix")

	assert.NoError(t, err)
	assert.Empty(t, keys)
}

func TestObjStoreAdapter_Exists_True(t *testing.T) {
	ctx := context.Background()
	mock := &mockObjStore{
		getFunc: func(key string) (io.ReadCloser, error) {
			return io.NopCloser(bytes.NewReader([]byte("data"))), nil
		},
	}

	adapter := NewObjStoreAdapter(mock)
	exists, err := adapter.Exists(ctx, "test-key")

	assert.NoError(t, err)
	assert.True(t, exists)
}

func TestObjStoreAdapter_Exists_False(t *testing.T) {
	ctx := context.Background()
	mock := &mockObjStore{
		getFunc: func(key string) (io.ReadCloser, error) {
			return nil, api.NewNotFoundError("key", key)
		},
	}

	adapter := NewObjStoreAdapter(mock)
	exists, err := adapter.Exists(ctx, "test-key")

	assert.NoError(t, err)
	assert.False(t, exists)
}

func TestObjStoreAdapter_Exists_StorageKeyNotFound(t *testing.T) {
	ctx := context.Background()
	puts := 0
	mock := &mockObjStore{
		getFunc: func(key string) (io.ReadCloser, error) {
			return nil, api.NewStorageKeyNotFoundError("test", key)
		},
		putFunc: func(key string, data io.Reader) error {
			puts++
			return nil
		},
	}

	adapter := NewObjStoreAdapter(mock)
	exists, err := adapter.Exists(ctx, "missing-key")
	require.NoError(t, err)
	assert.False(t, exists)

	stored, err := adapter.PutIfAbsent(ctx, "missing-key", []byte("v"))
	require.NoError(t, err)
	assert.True(t, stored)
	assert.Equal(t, 1, puts)
}

func TestObjStoreAdapter_PutIfAbsent_LocalProvider(t *testing.T) {
	ctx := context.Background()
	store, err := objectstore.New("local", map[string]string{"path": t.TempDir()})
	require.NoError(t, err)
	t.Cleanup(func() { _ = store.Close() })

	adapter := NewObjStoreAdapter(store)
	stored, err := adapter.PutIfAbsent(ctx, "new-key", []byte("first"))
	require.NoError(t, err)
	assert.True(t, stored)

	got, err := adapter.Get(ctx, "new-key")
	require.NoError(t, err)
	assert.Equal(t, []byte("first"), got)

	stored, err = adapter.PutIfAbsent(ctx, "new-key", []byte("second"))
	require.NoError(t, err)
	assert.False(t, stored)

	got, err = adapter.Get(ctx, "new-key")
	require.NoError(t, err)
	assert.Equal(t, []byte("first"), got)
}

func TestObjStoreAdapter_Exists_Error(t *testing.T) {
	ctx := context.Background()
	expectedErr := errors.New("exists error")
	mock := &mockObjStore{
		getFunc: func(key string) (io.ReadCloser, error) {
			return nil, expectedErr
		},
	}

	adapter := NewObjStoreAdapter(mock)
	exists, err := adapter.Exists(ctx, "test-key")

	assert.Error(t, err)
	assert.False(t, exists)
	assert.Equal(t, expectedErr, err)
}

func TestObjStoreAdapter_Exists_MemoryStore(t *testing.T) {
	ctx := context.Background()
	store, err := objectstore.New("memory", nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = store.Close() })

	adapter := NewObjStoreAdapter(store)

	exists, err := adapter.Exists(ctx, "missing-key")
	require.NoError(t, err)
	assert.False(t, exists)

	require.NoError(t, store.PutWithContext(ctx, "present-key", bytes.NewReader([]byte("value"))))

	exists, err = adapter.Exists(ctx, "present-key")
	require.NoError(t, err)
	assert.True(t, exists)
}

func TestObjStoreAdapter_Close_WithCloser(t *testing.T) {
	closeCalled := false
	mock := &mockObjStore{
		implementClose: true,
		closeFunc: func() error {
			closeCalled = true
			return nil
		},
	}

	adapter := NewObjStoreAdapter(mock)
	err := adapter.Close()

	assert.NoError(t, err)
	assert.True(t, closeCalled)
}

func TestObjStoreAdapter_Close_WithCloserError(t *testing.T) {
	expectedErr := errors.New("close error")
	mock := &mockObjStore{
		implementClose: true,
		closeFunc: func() error {
			return expectedErr
		},
	}

	adapter := NewObjStoreAdapter(mock)
	err := adapter.Close()

	assert.Error(t, err)
	assert.Equal(t, expectedErr, err)
}

// failingReadCloser simulates an io.ReadCloser that fails on Read.
type failingReadCloser struct {
	err error
}

func (f *failingReadCloser) Read(p []byte) (int, error) {
	return 0, f.err
}

func (f *failingReadCloser) Close() error {
	return nil
}

func TestObjStoreAdapter_Integration(t *testing.T) {
	ctx := context.Background()

	// Test a complete workflow: Put -> Exists -> Get -> Delete
	store := make(map[string][]byte)

	mock := &mockObjStore{
		putFunc: func(key string, data io.Reader) error {
			byteData, err := io.ReadAll(data)
			if err != nil {
				return err
			}
			store[key] = byteData
			return nil
		},
		getFunc: func(key string) (io.ReadCloser, error) {
			data, ok := store[key]
			if !ok {
				return nil, api.NewNotFoundError("key", key)
			}
			return &closableReader{Reader: bytes.NewReader(data)}, nil
		},
		deleteFunc: func(key string) error {
			delete(store, key)
			return nil
		},
		listFunc: func(prefix string) ([]string, error) {
			var keys []string
			for k := range store {
				if len(prefix) == 0 || bytes.HasPrefix([]byte(k), []byte(prefix)) {
					keys = append(keys, k)
				}
			}
			return keys, nil
		},
	}

	adapter := NewObjStoreAdapter(mock)

	// Put a value
	testKey := "integration/test"
	testValue := []byte("integration-test-value")
	err := adapter.Put(ctx, testKey, testValue)
	require.NoError(t, err)

	// Check it exists
	exists, err := adapter.Exists(ctx, testKey)
	require.NoError(t, err)
	assert.True(t, exists)

	// Get the value
	retrieved, err := adapter.Get(ctx, testKey)
	require.NoError(t, err)
	assert.Equal(t, testValue, retrieved)

	// List with prefix
	keys, err := adapter.List(ctx, "integration/")
	require.NoError(t, err)
	assert.Contains(t, keys, testKey)

	// Delete the value
	err = adapter.Delete(ctx, testKey)
	require.NoError(t, err)

	// Verify it no longer exists
	exists, err = adapter.Exists(ctx, testKey)
	require.NoError(t, err)
	assert.False(t, exists)
}

// mockObjStoreWithoutClose wraps mockObjStore but doesn't expose Close method
type mockObjStoreWithoutClose struct {
	*mockObjStore
}

// Override to not implement Close at all - we need to remove it from the interface
// Since we can't remove it, we'll test that the implementClose flag works
func TestObjStoreAdapter_Close_WithoutCloser_Corrected(t *testing.T) {
	// When implementClose is false, mock.Close() returns an error
	// but the adapter code checks type assertion which will succeed
	// because Close() method exists on the struct
	// This is expected behavior - we're testing that when the assertion succeeds
	// but implementation returns error, we get that error

	mock := &mockObjStore{
		implementClose: false,
	}

	adapter := NewObjStoreAdapter(mock)
	err := adapter.Close()

	// When storage implements Close() but returns error, adapter should return that error
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "close not implemented")
}

// mockObjStoreNoClose is a storage implementation without Close method
type mockObjStoreNoClose struct {
	mockObjStore
}

// We need to create a type that truly doesn't have Close method
// Since Go uses structural typing, we can embed and shadow
func TestObjStoreAdapter_Close_StorageWithoutCloseMethod(t *testing.T) {
	// Create an adapter using a type that doesn't really implement Close interface
	// We can't truly remove the Close method from mockObjStore, so we need a different approach
	// Instead, let's verify the behavior when Close succeeds (implementClose=true)
	// and returns nil (no-op case)

	mock := &mockObjStore{
		implementClose: true,
		closeFunc: func() error {
			return nil // No-op close
		},
	}

	adapter := NewObjStoreAdapter(mock)
	err := adapter.Close()

	assert.NoError(t, err)
}

// storageWithoutCloser is a minimal storage implementation without Close
// We use an interface to hide the Close method
type storageWithoutCloser interface {
	objectstore.Store
}

type minimalStorage struct {
	getFunc    func(key string) (io.ReadCloser, error)
	putFunc    func(key string, data io.Reader) error
	deleteFunc func(key string) error
}

func (m *minimalStorage) PutWithContext(ctx context.Context, key string, data io.Reader) error {
	if m.putFunc != nil {
		return m.putFunc(key, data)
	}
	return nil
}
func (m *minimalStorage) GetWithContext(ctx context.Context, key string) (io.ReadCloser, error) {
	if m.getFunc != nil {
		return m.getFunc(key)
	}
	return nil, errors.New("not implemented")
}
func (m *minimalStorage) DeleteWithContext(ctx context.Context, key string) error {
	if m.deleteFunc != nil {
		return m.deleteFunc(key)
	}
	return nil
}
func (m *minimalStorage) ListWithContext(ctx context.Context, prefix string) ([]string, error) {
	return nil, nil
}

// Note: No Close() method

func TestObjStoreAdapter_Close_TrueWithoutCloser(t *testing.T) {
	// Create a storage that doesn't have Close method
	minimal := &minimalStorage{}

	adapter := NewObjStoreAdapter(minimal)
	err := adapter.Close()

	// Should return nil when storage doesn't implement Close
	assert.NoError(t, err)
}

// Additional edge case tests for completeness
func TestObjStoreAdapter_Get_EmptyData(t *testing.T) {
	ctx := context.Background()
	// Test getting empty data
	mock := &mockObjStore{
		getFunc: func(key string) (io.ReadCloser, error) {
			return &closableReader{Reader: bytes.NewReader([]byte{})}, nil
		},
	}

	adapter := NewObjStoreAdapter(mock)
	data, err := adapter.Get(ctx, "empty-key")

	assert.NoError(t, err)
	assert.Empty(t, data)
}

func TestObjStoreAdapter_Put_EmptyValue(t *testing.T) {
	ctx := context.Background()
	// Test putting empty value
	var capturedData []byte
	mock := &mockObjStore{
		putFunc: func(key string, data io.Reader) error {
			capturedData, _ = io.ReadAll(data)
			return nil
		},
	}

	adapter := NewObjStoreAdapter(mock)
	err := adapter.Put(ctx, "empty-key", []byte{})

	assert.NoError(t, err)
	assert.Empty(t, capturedData)
}

func TestObjStoreAdapter_List_WithEmptyPrefix(t *testing.T) {
	ctx := context.Background()
	// Test listing with empty prefix
	expectedKeys := []string{"key1", "key2", "key3"}
	mock := &mockObjStore{
		listFunc: func(prefix string) ([]string, error) {
			assert.Empty(t, prefix)
			return expectedKeys, nil
		},
	}

	adapter := NewObjStoreAdapter(mock)
	keys, err := adapter.List(ctx, "")

	assert.NoError(t, err)
	assert.Equal(t, expectedKeys, keys)
}
