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

package config

import (
	"bytes"
	"context"
	"errors"
	"io"
	"strings"
	"testing"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/api"
	"github.com/jeremyhahn/go-quicbaas/pkg/objectstore"
)

// TestGetStorageBackend tests the GetStorageBackend function.
func TestGetStorageBackend(t *testing.T) {
	tests := []struct {
		name        string
		backendName string
		config      *Config
		wantErr     bool
		errContains string
	}{
		{
			name:        "empty backend name",
			backendName: "",
			config:      &Config{},
			wantErr:     true,
			errContains: "backend name is required",
		},
		{
			name:        "named backend exists",
			backendName: "test-backend",
			config: &Config{
				ObjectStorage: ObjectStorageConfig{
					Backends: map[string]*StorageBackendConfig{
						"test-backend": {
							Type:   "memory",
							Config: map[string]string{},
						},
					},
				},
			},
			wantErr: false,
		},
		{
			name:        "backward compatibility - type as name",
			backendName: "memory",
			config: &Config{
				ObjectStorage: ObjectStorageConfig{
					Backends: nil,
				},
			},
			wantErr: false,
		},
		{
			name:        "unsupported backend type",
			backendName: "invalid-type",
			config: &Config{
				ObjectStorage: ObjectStorageConfig{
					Backends: nil,
				},
			},
			wantErr:     true,
			errContains: "unsupported storage backend",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			storage, err := GetStorageBackend(tt.backendName, tt.config)

			if tt.wantErr {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tt.errContains)
				assert.Nil(t, storage)
			} else {
				require.NoError(t, err)
				require.NotNil(t, storage)
				// Close if it's MemoryStorage
				if ms, ok := storage.(*MemoryStorage); ok {
					ms.Close()
				}
			}
		})
	}
}

// TestCreateStorageBackend tests the CreateStorageBackend function.
func TestCreateStorageBackend(t *testing.T) {
	tests := []struct {
		name        string
		config      *StorageBackendConfig
		wantErr     bool
		errContains string
	}{
		{
			name:        "nil config",
			config:      nil,
			wantErr:     true,
			errContains: "configuration is nil",
		},
		{
			name: "valid memory backend",
			config: &StorageBackendConfig{
				Type:   "memory",
				Config: map[string]string{},
			},
			wantErr: false,
		},
		{
			name: "unsupported backend type",
			config: &StorageBackendConfig{
				Type:   "redis",
				Config: map[string]string{},
			},
			wantErr:     true,
			errContains: "unsupported storage backend",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			storage, err := CreateStorageBackend(tt.config)

			if tt.wantErr {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tt.errContains)
				assert.Nil(t, storage)
			} else {
				require.NoError(t, err)
				require.NotNil(t, storage)
				if ms, ok := storage.(*MemoryStorage); ok {
					ms.Close()
				}
			}
		})
	}
}

// TestCreateStorageBackendByType tests the CreateStorageBackendByType function.
// cloudBackendErr is the error CreateStorageBackendByType returns for a cloud
// provider given no settings: an unsupported backend when the provider's
// storage tag is not compiled into this build, else a failed creation.
func cloudBackendErr(t *testing.T, provider string) string {
	t.Helper()
	engine, err := qrdbsdk.NewObjStoreStorage(provider, nil)
	if err == nil {
		_ = engine.Close()
		t.Fatalf("%s with no settings opened a store", provider)
	}
	var unsupported *qrdbsdk.ObjStoreUnsupportedProviderError
	if errors.As(err, &unsupported) {
		return "unsupported storage backend"
	}
	return "create storage backend failed"
}

// A local backend built by CreateStorageBackendByType is go-qrdb's object
// store and round-trips a key.
func TestCreateStorageBackendByType_LocalRoundTrip(t *testing.T) {
	ctx := context.Background()
	store, err := CreateStorageBackendByType("local", map[string]string{"path": t.TempDir()})
	require.NoError(t, err)
	require.IsType(t, &objectstore.QrdbStore{}, store)
	defer store.(*objectstore.QrdbStore).Close()

	require.NoError(t, store.PutWithContext(ctx, "dir/key", bytes.NewReader([]byte("value"))))
	rc, err := store.GetWithContext(ctx, "dir/key")
	require.NoError(t, err)
	got, err := io.ReadAll(rc)
	require.NoError(t, err)
	require.NoError(t, rc.Close())
	assert.Equal(t, "value", string(got))

	keys, err := store.ListWithContext(ctx, "dir/")
	require.NoError(t, err)
	assert.Equal(t, []string{"dir/key"}, keys)

	require.NoError(t, store.DeleteWithContext(ctx, "dir/key"))
	_, err = store.GetWithContext(ctx, "dir/key")
	assert.Error(t, err)
}

func TestCreateStorageBackendByType(t *testing.T) {
	tempDir := t.TempDir()

	tests := []struct {
		name        string
		backendType string
		config      map[string]string
		wantErr     bool
		errContains string
	}{
		{
			name:        "memory backend",
			backendType: "memory",
			config:      nil,
			wantErr:     false,
		},
		{
			name:        "unsupported backend",
			backendType: "cassandra",
			config:      nil,
			wantErr:     true,
			errContains: "unsupported storage backend",
		},
		{
			name:        "case insensitivity",
			backendType: "MEMORY",
			config:      nil,
			wantErr:     false,
		},
		{
			name:        "local backend with valid path",
			backendType: "local",
			config:      map[string]string{"path": tempDir},
			wantErr:     false,
		},
		{
			name:        "file is not a valid backend type",
			backendType: "file",
			config:      map[string]string{"path": tempDir},
			wantErr:     true,
			errContains: "unsupported storage backend",
		},
		{
			name:        "s3 backend - invalid without credentials",
			backendType: "s3",
			config:      nil,
			wantErr:     true,
			errContains: cloudBackendErr(t, "s3"),
		},
		{
			name:        "gcs backend - invalid without credentials",
			backendType: "gcs",
			config:      nil,
			wantErr:     true,
			errContains: cloudBackendErr(t, "gcs"),
		},
		{
			name:        "azure backend - invalid without credentials",
			backendType: "azure",
			config:      nil,
			wantErr:     true,
			errContains: cloudBackendErr(t, "azure"),
		},
		{
			name:        "minio is an unknown backend and the error names s3 with endpoint",
			backendType: "minio",
			config:      map[string]string{"endpoint": "localhost:9000", "bucket": "b"},
			wantErr:     true,
			errContains: "unsupported storage backend: minio (supported: local, s3, gcs, azure, memory); " + api.S3CompatibleHint,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			storage, err := CreateStorageBackendByType(tt.backendType, tt.config)

			if tt.wantErr {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tt.errContains)
				assert.Nil(t, storage)
			} else {
				require.NoError(t, err)
				require.NotNil(t, storage)
				if ms, ok := storage.(*MemoryStorage); ok {
					ms.Close()
				}
			}
		})
	}
}

// TestResolveBackupStorageBackend tests backup storage backend resolution.
func TestResolveBackupStorageBackend(t *testing.T) {
	tests := []struct {
		name        string
		config      *Config
		wantErr     bool
		errContains string
	}{
		{
			name: "backup not enabled",
			config: &Config{
				Backup: BackupConfig{
					Enabled: false,
				},
			},
			wantErr:     true,
			errContains: "backup is not enabled",
		},
		{
			name: "backup enabled but no storage backend",
			config: &Config{
				Backup: BackupConfig{
					Enabled:        true,
					StorageBackend: "",
				},
			},
			wantErr:     true,
			errContains: "backup storage backend is required",
		},
		{
			name: "backup enabled with valid backend",
			config: &Config{
				Backup: BackupConfig{
					Enabled:        true,
					StorageBackend: "backup-storage",
				},
				ObjectStorage: ObjectStorageConfig{
					Backends: map[string]*StorageBackendConfig{
						"backup-storage": {
							Type:   "memory",
							Config: map[string]string{},
						},
					},
				},
			},
			wantErr: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			storage, err := ResolveBackupStorageBackend(tt.config)

			if tt.wantErr {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tt.errContains)
				assert.Nil(t, storage)
			} else {
				require.NoError(t, err)
				require.NotNil(t, storage)
				if ms, ok := storage.(*MemoryStorage); ok {
					ms.Close()
				}
			}
		})
	}
}

// TestNewMemoryStorage tests memory storage creation.
func TestNewMemoryStorage(t *testing.T) {
	storage := NewMemoryStorage()
	require.NotNil(t, storage)
	assert.NotNil(t, storage.data)
	storage.Close()
}

// TestMemoryStorage_Configure tests memory storage configuration.
func TestMemoryStorage_Configure(t *testing.T) {
	storage := NewMemoryStorage()
	defer storage.Close()

	err := storage.Configure(map[string]string{"key": "value"})
	assert.NoError(t, err)
}

// TestMemoryStorage_PutAndGet tests put and get operations.
func TestMemoryStorage_PutAndGet(t *testing.T) {
	storage := NewMemoryStorage()
	defer storage.Close()

	testData := []byte("test data")
	key := "test-key"

	// Test Put
	err := storage.Put(key, bytes.NewReader(testData))
	require.NoError(t, err)

	// Test Get
	reader, err := storage.Get(key)
	require.NoError(t, err)
	require.NotNil(t, reader)
	defer reader.Close()

	// Verify data
	buf := new(bytes.Buffer)
	_, err = buf.ReadFrom(reader)
	require.NoError(t, err)
	assert.Equal(t, string(testData), buf.String())
}

// TestMemoryStorage_GetNonExistent tests getting a non-existent key.
func TestMemoryStorage_GetNonExistent(t *testing.T) {
	storage := NewMemoryStorage()
	defer storage.Close()

	reader, err := storage.Get("non-existent")
	assert.Error(t, err)
	assert.Nil(t, reader)
	assert.Contains(t, err.Error(), "key not found")
}

// TestMemoryStorage_PutWithContext tests put with context.
func TestMemoryStorage_PutWithContext(t *testing.T) {
	storage := NewMemoryStorage()
	defer storage.Close()

	testData := []byte("context test data")
	key := "context-key"

	ctx := context.Background()
	err := storage.PutWithContext(ctx, key, bytes.NewReader(testData))
	require.NoError(t, err)

	// Verify with GetWithContext
	reader, err := storage.GetWithContext(ctx, key)
	require.NoError(t, err)
	require.NotNil(t, reader)
	defer reader.Close()

	buf := new(bytes.Buffer)
	_, err = buf.ReadFrom(reader)
	require.NoError(t, err)
	assert.Equal(t, string(testData), buf.String())
}

// TestMemoryStorage_Delete tests delete operation.
func TestMemoryStorage_Delete(t *testing.T) {
	storage := NewMemoryStorage()
	defer storage.Close()

	key := "delete-key"

	// Put data
	err := storage.Put(key, strings.NewReader("data to delete"))
	require.NoError(t, err)

	// Verify exists
	_, err = storage.Get(key)
	require.NoError(t, err)

	// Delete
	err = storage.Delete(key)
	require.NoError(t, err)

	// Verify deleted
	_, err = storage.Get(key)
	assert.Error(t, err)
}

// TestMemoryStorage_DeleteWithContext tests delete with context.
func TestMemoryStorage_DeleteWithContext(t *testing.T) {
	storage := NewMemoryStorage()
	defer storage.Close()

	ctx := context.Background()
	key := "delete-ctx-key"

	// Put data
	err := storage.PutWithContext(ctx, key, strings.NewReader("data"))
	require.NoError(t, err)

	// Delete with context
	err = storage.DeleteWithContext(ctx, key)
	require.NoError(t, err)

	// Verify deleted
	_, err = storage.Get(key)
	assert.Error(t, err)
}

// TestMemoryStorage_Exists tests exists check.
func TestMemoryStorage_Exists(t *testing.T) {
	storage := NewMemoryStorage()
	defer storage.Close()

	ctx := context.Background()
	key := "exists-key"

	// Check non-existent key
	exists, err := storage.Exists(ctx, "non-existent")
	require.NoError(t, err)
	assert.False(t, exists)

	// Put data
	err = storage.Put(key, strings.NewReader("data"))
	require.NoError(t, err)

	// Check existent key
	exists, err = storage.Exists(ctx, key)
	require.NoError(t, err)
	assert.True(t, exists)
}

// TestMemoryStorage_List tests list operation.
func TestMemoryStorage_List(t *testing.T) {
	storage := NewMemoryStorage()
	defer storage.Close()

	// Put multiple keys with different prefixes
	testKeys := map[string]string{
		"prefix/key1": "data1",
		"prefix/key2": "data2",
		"other/key3":  "data3",
	}

	for key, data := range testKeys {
		err := storage.Put(key, strings.NewReader(data))
		require.NoError(t, err)
	}

	// List with prefix
	keys, err := storage.List("prefix/")
	require.NoError(t, err)
	assert.Len(t, keys, 2)
	assert.Contains(t, keys, "prefix/key1")
	assert.Contains(t, keys, "prefix/key2")

	// List all
	keys, err = storage.List("")
	require.NoError(t, err)
	assert.Len(t, keys, 3)
}

// TestMemoryStorage_ListWithContext tests list with context.
func TestMemoryStorage_ListWithContext(t *testing.T) {
	storage := NewMemoryStorage()
	defer storage.Close()

	ctx := context.Background()

	// Put data
	err := storage.Put("ctx/key1", strings.NewReader("data1"))
	require.NoError(t, err)
	err = storage.Put("ctx/key2", strings.NewReader("data2"))
	require.NoError(t, err)

	// List with context
	keys, err := storage.ListWithContext(ctx, "ctx/")
	require.NoError(t, err)
	assert.Len(t, keys, 2)
}

// TestMemoryStorage_Close tests close operation.
func TestMemoryStorage_Close(t *testing.T) {
	storage := NewMemoryStorage()

	// Put some data
	err := storage.Put("key", strings.NewReader("data"))
	require.NoError(t, err)

	// Close
	err = storage.Close()
	assert.NoError(t, err)

	// Verify data is cleared
	assert.Nil(t, storage.data)
}

// TestMemoryStorage_CompleteWorkflow tests a complete workflow.
func TestMemoryStorage_CompleteWorkflow(t *testing.T) {
	storage := NewMemoryStorage()
	defer storage.Close()

	ctx := context.Background()

	// 1. Put data
	key := "workflow/test"
	data := []byte("workflow test data")

	err := storage.PutWithContext(ctx, key, bytes.NewReader(data))
	require.NoError(t, err)

	// 2. Verify exists
	exists, err := storage.Exists(ctx, key)
	require.NoError(t, err)
	assert.True(t, exists)

	// 3. Get data
	reader, err := storage.GetWithContext(ctx, key)
	require.NoError(t, err)
	defer reader.Close()

	buf := new(bytes.Buffer)
	_, err = buf.ReadFrom(reader)
	require.NoError(t, err)
	assert.Equal(t, string(data), buf.String())

	// 4. Get the same key again: a read does not consume the object
	again, err := storage.Get(key)
	require.NoError(t, err)
	defer again.Close()
	buf.Reset()
	_, err = buf.ReadFrom(again)
	require.NoError(t, err)
	assert.Equal(t, string(data), buf.String())

	// 5. List keys
	keys, err := storage.ListWithContext(ctx, "workflow/")
	require.NoError(t, err)
	assert.Contains(t, keys, key)

	// 6. Delete
	err = storage.DeleteWithContext(ctx, key)
	require.NoError(t, err)

	// 7. Verify deleted
	exists, err = storage.Exists(ctx, key)
	require.NoError(t, err)
	assert.False(t, exists)
}

// BenchmarkMemoryStorage_Put benchmarks put operation.
func BenchmarkMemoryStorage_Put(b *testing.B) {
	storage := NewMemoryStorage()
	defer storage.Close()

	data := []byte("benchmark test data")

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		key := string(rune(i))
		_ = storage.Put(key, bytes.NewReader(data))
	}
}

// BenchmarkMemoryStorage_Get benchmarks get operation.
func BenchmarkMemoryStorage_Get(b *testing.B) {
	storage := NewMemoryStorage()
	defer storage.Close()

	// Setup: put data
	data := []byte("benchmark test data")
	for i := 0; i < 1000; i++ {
		key := string(rune(i))
		_ = storage.Put(key, bytes.NewReader(data))
	}

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		key := string(rune(i % 1000))
		reader, _ := storage.Get(key)
		if reader != nil {
			reader.Close()
		}
	}
}
