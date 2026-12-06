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

package backup

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"math"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	dberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	"github.com/jeremyhahn/go-quicbaas/pkg/logger"
	"github.com/jeremyhahn/go-quicbaas/pkg/storage"
	"github.com/jeremyhahn/go-quicbaas/pkg/storage/memory"
	"github.com/jeremyhahn/go-quicbaas/pkg/util/conv"
)

// mockRaftNode implements interfaces.RaftNode for testing.
type mockRaftNode struct {
	shardCount int
}

func (m *mockRaftNode) ID() string          { return "mock-backup" }
func (m *mockRaftNode) RaftAddress() string { return "" }
func (m *mockRaftNode) ShardCount() int     { return m.shardCount }
func (m *mockRaftNode) HealthCheck() *interfaces.HealthStatus {
	return &interfaces.HealthStatus{Status: "ok"}
}
func (m *mockRaftNode) Drain() error     { return nil }
func (m *mockRaftNode) IsDraining() bool { return false }

func (m *mockRaftNode) SyncPropose(_ context.Context, _ uint64, _ []byte) (interfaces.Result, error) {
	return interfaces.Result{}, nil
}

func (m *mockRaftNode) ProposeWithMode(_ context.Context, _ uint64, _ []byte, _ interfaces.WriteMode) (interfaces.Result, error) {
	return interfaces.Result{}, nil
}

func (m *mockRaftNode) SyncRead(_ context.Context, _ uint64, _ interface{}) (interface{}, error) {
	return nil, nil
}

func (m *mockRaftNode) StaleRead(_ context.Context, _ uint64, _ interface{}) (interface{}, error) {
	return nil, nil
}

func (m *mockRaftNode) ReadWithConsistency(_ context.Context, _ uint64, _ interface{}, _ interfaces.ReadOptions) (interface{}, error) {
	return nil, nil
}

func (m *mockRaftNode) GetLeaderID(_ uint64) (uint64, bool, error) {
	return 1, true, nil
}

func (m *mockRaftNode) GetShardRaftState(_ uint64) (uint64, uint64, error) {
	// Return mock Raft state for testing
	return 100, 5, nil
}

func (m *mockRaftNode) GetNodeHostInfo(_ interfaces.NodeHostInfoOption) *interfaces.NodeHostInfo {
	// Return a mock NodeHostInfo structure
	shards := make([]interfaces.ShardInfo, m.shardCount)
	for i := 0; i < m.shardCount; i++ {
		shards[i] = interfaces.ShardInfo{
			ShardID: uint64(i + 1),
		}
	}

	return &interfaces.NodeHostInfo{
		ShardInfoList: shards,
	}
}

func (m *mockRaftNode) RequestAddNode(_ context.Context, _, _ uint64, _ string, _ uint64) (interfaces.RequestState, error) {
	return nil, nil
}

func (m *mockRaftNode) RequestRemoveNode(_ context.Context, _, _ uint64, _ uint64) (interfaces.RequestState, error) {
	return nil, nil
}

func (m *mockRaftNode) RequestSnapshot(_ context.Context, _ uint64) (interfaces.RequestState, error) {
	return nil, nil
}

func (m *mockRaftNode) StartShard(_ map[uint64]string, _ bool, _ interfaces.CreateFunc, _ interfaces.ShardConfig) error {
	return nil
}

func (m *mockRaftNode) StopShard(_ uint64) error {
	return nil
}

func (m *mockRaftNode) Close() error {
	return nil
}

// mockStorage implements interfaces.Storage for testing.
type mockStorage struct {
	*memory.MemoryStorage
}

func (m *mockStorage) Batch() storage.Batch {
	// Return a mock batch
	return &mockBatch{storage: m}
}

func (m *mockStorage) NewIterator(opts *storage.IteratorOptions) storage.Iterator {
	// Return a mock iterator
	snapshot := m.MemoryStorage.Snapshot()
	keys := make([]string, 0, len(snapshot))
	for k := range snapshot {
		keys = append(keys, k)
	}
	return &mockIterator{
		snapshot: snapshot,
		keys:     keys,
		index:    -1,
	}
}

func (m *mockStorage) Snapshot() (storage.Snapshot, error) {
	// Return a mock snapshot
	return &mockSnapshot{data: m.MemoryStorage.Snapshot()}, nil
}

func (m *mockStorage) Compact(start, end []byte) error {
	return nil
}

func (m *mockStorage) Flush() error {
	return nil
}

func (m *mockStorage) GetWithContext(ctx context.Context, key []byte) ([]byte, error) {
	return m.Get(key)
}

func (m *mockStorage) SetWithContext(ctx context.Context, key, value []byte) error {
	return m.Set(key, value)
}

// mockBatch implements storage.Batch.
type mockBatch struct {
	storage *mockStorage
	ops     []func() error
}

func (b *mockBatch) Set(key, value []byte) error {
	b.ops = append(b.ops, func() error {
		return b.storage.Set(key, value)
	})
	return nil
}

func (b *mockBatch) Delete(key []byte) error {
	b.ops = append(b.ops, func() error {
		return b.storage.Delete(key)
	})
	return nil
}

func (b *mockBatch) Commit() error {
	for _, op := range b.ops {
		if err := op(); err != nil {
			return err
		}
	}
	b.ops = nil
	return nil
}

func (b *mockBatch) Rollback() error {
	b.ops = nil
	return nil
}

func (b *mockBatch) Close() error {
	return nil
}

// mockIterator implements storage.Iterator.
type mockIterator struct {
	snapshot map[string][]byte
	keys     []string
	index    int
}

func (i *mockIterator) SeekToFirst() bool {
	i.index = 0
	return i.Valid()
}

func (i *mockIterator) Next() bool {
	i.index++
	return i.Valid()
}

func (i *mockIterator) Valid() bool {
	return i.index >= 0 && i.index < len(i.keys)
}

func (i *mockIterator) Prev() bool {
	i.index--
	return i.Valid()
}

func (i *mockIterator) SeekToLast() bool {
	if len(i.keys) == 0 {
		i.index = -1
	} else {
		i.index = len(i.keys) - 1
	}
	return i.Valid()
}

func (i *mockIterator) Seek(target []byte) bool {
	targetStr := string(target)
	for idx, key := range i.keys {
		if key >= targetStr {
			i.index = idx
			return i.Valid()
		}
	}
	i.index = len(i.keys)
	return false
}

func (i *mockIterator) Key() []byte {
	if !i.Valid() {
		return nil
	}
	return []byte(i.keys[i.index])
}

func (i *mockIterator) Value() []byte {
	if !i.Valid() {
		return nil
	}
	return i.snapshot[i.keys[i.index]]
}

func (i *mockIterator) Error() error {
	return nil
}

func (i *mockIterator) Close() error {
	return nil
}

// mockSnapshot implements storage.Snapshot.
type mockSnapshot struct {
	data map[string][]byte
}

func (s *mockSnapshot) Get(key []byte) ([]byte, error) {
	val, ok := s.data[string(key)]
	if !ok {
		return nil, &dberrors.MessageError{Message: "key not found"}
	}
	return val, nil
}

func (s *mockSnapshot) NewIterator(opts *storage.IteratorOptions) storage.Iterator {
	keys := make([]string, 0, len(s.data))
	for k := range s.data {
		keys = append(keys, k)
	}
	return &mockIterator{
		snapshot: s.data,
		keys:     keys,
		index:    -1,
	}
}

func (s *mockSnapshot) Close() error {
	return nil
}

// setupTestBackupManager creates a test backup manager.
func setupTestBackupManager(t *testing.T) (*BackupManager, *mockStorage, *MockStorage) {
	// Create in-memory storage
	memStorage := &mockStorage{
		MemoryStorage: memory.New(nil),
	}

	// Populate with test data
	require.NoError(t, memStorage.Set([]byte("key1"), []byte("value1")))
	require.NoError(t, memStorage.Set([]byte("key2"), []byte("value2")))
	require.NoError(t, memStorage.Set([]byte("key3"), []byte("value3")))

	// Create mock Raft node
	mockRaft := &mockRaftNode{shardCount: 1}

	// Create mock storage backend
	mockBackend := NewMockStorage()

	// Create logger
	log, err := logger.New(logger.LogConfig{
		Level:  "debug",
		Format: "json",
		Output: "stdout",
	})
	require.NoError(t, err)

	// Create backup manager config
	config := &Config{
		StorageBackend:     "mock",
		DefaultCompression: CompressionNone,
		DefaultEncryption:  EncryptionNone,
		WorkDir:            t.TempDir(),
		Timeout:            5 * time.Minute,
		StorageConfig: map[string]string{
			"path": t.TempDir(),
		},
	}

	// Create backup manager
	manager := &BackupManager{
		config:  config,
		storage: memStorage,
		raft:    mockRaft,
		backend: mockBackend,
		logger:  log.WithField("component", "backup-manager"),
		metrics: initBackupMetrics(),
	}

	return manager, memStorage, mockBackend
}

func TestBackupManager_CreateBackup(t *testing.T) {
	tests := []struct {
		name        string
		backupType  BackupType
		compression CompressionType
		encryption  EncryptionType
		wantErr     bool
	}{
		{
			name:        "full backup without compression or encryption",
			backupType:  BackupTypeFull,
			compression: CompressionNone,
			encryption:  EncryptionNone,
			wantErr:     false,
		},
		{
			name:        "full backup with gzip compression",
			backupType:  BackupTypeFull,
			compression: CompressionGzip,
			encryption:  EncryptionNone,
			wantErr:     false,
		},
		{
			name:        "full backup with zstd compression",
			backupType:  BackupTypeFull,
			compression: CompressionZstd,
			encryption:  EncryptionNone,
			wantErr:     false,
		},
		{
			name:        "incremental backup",
			backupType:  BackupTypeIncremental,
			compression: CompressionNone,
			encryption:  EncryptionNone,
			wantErr:     false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			manager, _, _ := setupTestBackupManager(t)
			manager.config.DefaultCompression = tt.compression
			manager.config.DefaultEncryption = tt.encryption

			ctx := context.Background()
			backup, err := manager.CreateBackup(ctx, tt.backupType)

			if tt.wantErr {
				assert.Error(t, err)
				return
			}

			require.NoError(t, err)
			assert.NotNil(t, backup)
			assert.NotEmpty(t, backup.ID)
			assert.Equal(t, tt.backupType, backup.Type)
			assert.Equal(t, tt.compression, backup.Compression)
			assert.Equal(t, tt.encryption, backup.Encryption)
			assert.NotEmpty(t, backup.Checksum)
			assert.Greater(t, backup.Size, int64(0))
			assert.NotNil(t, backup.Metadata)
			assert.NotEmpty(t, backup.Shards)
		})
	}
}

func TestBackupManager_CreateBackupWithEncryption(t *testing.T) {
	manager, _, _ := setupTestBackupManager(t)

	// Set encryption key
	key := make([]byte, 32)
	for i := range key {
		key[i] = byte(i)
	}
	manager.config.EncryptionKey = key
	manager.config.DefaultEncryption = EncryptionAES256GCM

	ctx := context.Background()
	backup, err := manager.CreateBackup(ctx, BackupTypeFull)

	require.NoError(t, err)
	assert.NotNil(t, backup)
	assert.Equal(t, EncryptionAES256GCM, backup.Encryption)
}

func TestBackupManager_RestoreBackup(t *testing.T) {
	manager, memStorage, _ := setupTestBackupManager(t)

	ctx := context.Background()

	// Create a backup
	backup, err := manager.CreateBackup(ctx, BackupTypeFull)
	require.NoError(t, err)

	// Clear storage
	require.NoError(t, memStorage.Delete([]byte("key1")))
	require.NoError(t, memStorage.Delete([]byte("key2")))
	require.NoError(t, memStorage.Delete([]byte("key3")))

	// Verify keys are deleted
	_, err = memStorage.Get([]byte("key1"))
	assert.Error(t, err)

	// Restore backup
	err = manager.RestoreBackup(ctx, backup.ID, &RestoreOptions{
		VerifyChecksum: true,
	})
	require.NoError(t, err)

	// Verify data is restored
	value, err := memStorage.Get([]byte("key1"))
	require.NoError(t, err)
	assert.Equal(t, []byte("value1"), value)

	value, err = memStorage.Get([]byte("key2"))
	require.NoError(t, err)
	assert.Equal(t, []byte("value2"), value)

	value, err = memStorage.Get([]byte("key3"))
	require.NoError(t, err)
	assert.Equal(t, []byte("value3"), value)
}

func TestBackupManager_RestoreBackupWithCompression(t *testing.T) {
	manager, memStorage, _ := setupTestBackupManager(t)
	manager.config.DefaultCompression = CompressionZstd

	ctx := context.Background()

	// Create compressed backup
	backup, err := manager.CreateBackup(ctx, BackupTypeFull)
	require.NoError(t, err)
	assert.Equal(t, CompressionZstd, backup.Compression)

	// Clear storage
	require.NoError(t, memStorage.Delete([]byte("key1")))

	// Restore backup
	err = manager.RestoreBackup(ctx, backup.ID, &RestoreOptions{
		VerifyChecksum: true,
	})
	require.NoError(t, err)

	// Verify data is restored
	value, err := memStorage.Get([]byte("key1"))
	require.NoError(t, err)
	assert.Equal(t, []byte("value1"), value)
}

func TestBackupManager_RestoreBackupWithEncryption(t *testing.T) {
	manager, memStorage, _ := setupTestBackupManager(t)

	// Set encryption key
	key := make([]byte, 32)
	for i := range key {
		key[i] = byte(i)
	}
	manager.config.EncryptionKey = key
	manager.config.DefaultEncryption = EncryptionAES256GCM

	ctx := context.Background()

	// Create encrypted backup
	backup, err := manager.CreateBackup(ctx, BackupTypeFull)
	require.NoError(t, err)
	assert.Equal(t, EncryptionAES256GCM, backup.Encryption)

	// Clear storage
	require.NoError(t, memStorage.Delete([]byte("key1")))

	// Restore backup
	err = manager.RestoreBackup(ctx, backup.ID, &RestoreOptions{
		VerifyChecksum: true,
	})
	require.NoError(t, err)

	// Verify data is restored
	value, err := memStorage.Get([]byte("key1"))
	require.NoError(t, err)
	assert.Equal(t, []byte("value1"), value)
}

func TestBackupManager_RestoreBackupSkipExisting(t *testing.T) {
	manager, memStorage, _ := setupTestBackupManager(t)

	ctx := context.Background()

	// Create backup
	backup, err := manager.CreateBackup(ctx, BackupTypeFull)
	require.NoError(t, err)

	// Modify one key
	require.NoError(t, memStorage.Set([]byte("key1"), []byte("modified")))

	// Restore with skip existing
	err = manager.RestoreBackup(ctx, backup.ID, &RestoreOptions{
		VerifyChecksum: true,
		SkipExisting:   true,
	})
	require.NoError(t, err)

	// Verify key1 is still modified
	value, err := memStorage.Get([]byte("key1"))
	require.NoError(t, err)
	assert.Equal(t, []byte("modified"), value)

	// Verify other keys are unchanged
	value, err = memStorage.Get([]byte("key2"))
	require.NoError(t, err)
	assert.Equal(t, []byte("value2"), value)
}

// TestBackupManager_ListBackups moved to manager_integration_test.go

func TestBackupManager_DeleteBackup(t *testing.T) {
	manager, _, mockBackend := setupTestBackupManager(t)

	ctx := context.Background()

	// Create backup
	backup, err := manager.CreateBackup(ctx, BackupTypeFull)
	require.NoError(t, err)

	// Verify backup exists using correct key format
	exists, err := mockBackend.Exists(ctx, backup.ID+"/metadata.json")
	require.NoError(t, err)
	require.True(t, exists, "backup metadata should exist after creation")

	// Delete backup
	err = manager.DeleteBackup(ctx, backup.ID)
	require.NoError(t, err)

	// Verify backup is deleted
	exists, err = mockBackend.Exists(ctx, backup.ID+"/metadata.json")
	require.NoError(t, err)
	assert.False(t, exists, "backup metadata should not exist after deletion")
}

// TestBackupManager_DeleteBackup_MetadataDeleteFailureKeepsBackup checks that a
// failed metadata delete fails the backup delete before the data is touched, so
// the backup stays listed and readable, and a later delete succeeds.
func TestBackupManager_DeleteBackup_MetadataDeleteFailureKeepsBackup(t *testing.T) {
	manager, _, mockBackend := setupTestBackupManagerWithErrors(t)
	ctx := context.Background()

	b, err := manager.CreateBackup(ctx, BackupTypeFull)
	require.NoError(t, err)

	mockBackend.SetPutError(nil, 0)
	mockBackend.SetDeleteError(errors.New("permission denied"))

	err = manager.DeleteBackup(ctx, b.ID)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "delete backup metadata")

	mockBackend.SetDeleteError(nil)

	_, err = manager.getBackup(ctx, b.ID)
	require.NoError(t, err, "backup must stay listed after a failed metadata delete")

	rc, err := mockBackend.GetWithContext(ctx, manager.dataKey(b.ID))
	require.NoError(t, err, "backup data must survive a failed metadata delete")
	require.NoError(t, rc.Close())

	require.NoError(t, manager.DeleteBackup(ctx, b.ID))

	_, err = manager.getBackup(ctx, b.ID)
	require.Error(t, err)
	var notFound *BackupNotFoundError
	assert.ErrorAs(t, err, &notFound)
}

func TestBackupManager_ChecksumValidation(t *testing.T) {
	manager, _, mockBackend := setupTestBackupManager(t)

	ctx := context.Background()

	// Create backup
	backup, err := manager.CreateBackup(ctx, BackupTypeFull)
	require.NoError(t, err)

	// Corrupt the backup data using correct key format
	mockBackend.data[backup.ID+"/data"] = []byte("corrupted data")

	// Attempt to restore - should fail checksum validation
	err = manager.RestoreBackup(ctx, backup.ID, &RestoreOptions{
		VerifyChecksum: true,
	})
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "checksum")
}

func TestBackupManager_ConcurrentBackups(t *testing.T) {
	manager, _, _ := setupTestBackupManager(t)

	ctx := context.Background()
	numBackups := 5

	// Create backups concurrently
	errChan := make(chan error, numBackups)
	for i := 0; i < numBackups; i++ {
		go func() {
			_, err := manager.CreateBackup(ctx, BackupTypeFull)
			errChan <- err
		}()
	}

	// Wait for all backups to complete
	for i := 0; i < numBackups; i++ {
		err := <-errChan
		assert.NoError(t, err)
	}

	// Verify all backups created
	list, err := manager.ListBackups(ctx, 100)
	require.NoError(t, err)
	assert.Len(t, list.Backups, numBackups)
}

func TestCompressionTypes(t *testing.T) {
	tests := []struct {
		name            string
		compressionType CompressionType
		testData        string
	}{
		{
			name:            "no compression",
			compressionType: CompressionNone,
			testData:        "test data without compression",
		},
		{
			name:            "gzip compression",
			compressionType: CompressionGzip,
			testData:        "test data with gzip compression",
		},
		{
			name:            "zstd compression",
			compressionType: CompressionZstd,
			testData:        "test data with zstd compression",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			compressor, err := NewCompressor(tt.compressionType)
			require.NoError(t, err)

			// Compress data
			var compressed bytes.Buffer
			writer, err := compressor.Compress(&compressed)
			require.NoError(t, err)

			_, err = writer.Write([]byte(tt.testData))
			require.NoError(t, err)

			err = writer.Close()
			require.NoError(t, err)

			// Decompress data
			reader, err := compressor.Decompress(&compressed)
			require.NoError(t, err)

			decompressed, err := io.ReadAll(reader)
			require.NoError(t, err)

			assert.Equal(t, tt.testData, string(decompressed))
		})
	}
}

func TestEncryptionTypes(t *testing.T) {
	tests := []struct {
		name           string
		encryptionType EncryptionType
		key            []byte
		testData       string
		wantErr        bool
	}{
		{
			name:           "no encryption",
			encryptionType: EncryptionNone,
			key:            nil,
			testData:       "test data without encryption",
			wantErr:        false,
		},
		{
			name:           "AES-256-GCM encryption",
			encryptionType: EncryptionAES256GCM,
			key:            make([]byte, 32),
			testData:       "test data with AES-256-GCM encryption",
			wantErr:        false,
		},
		{
			name:           "AES-256-GCM with invalid key size",
			encryptionType: EncryptionAES256GCM,
			key:            make([]byte, 16),
			testData:       "test data",
			wantErr:        true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			encryptor, err := NewEncryptor(tt.encryptionType, tt.key)
			if tt.wantErr {
				assert.Error(t, err)
				return
			}
			require.NoError(t, err)

			// Encrypt data
			var encrypted bytes.Buffer
			writer, err := encryptor.Encrypt(&encrypted)
			require.NoError(t, err)

			_, err = writer.Write([]byte(tt.testData))
			require.NoError(t, err)

			err = writer.Close()
			require.NoError(t, err)

			// Decrypt data
			reader, err := encryptor.Decrypt(&encrypted)
			require.NoError(t, err)

			decrypted, err := io.ReadAll(reader)
			require.NoError(t, err)

			assert.Equal(t, tt.testData, string(decrypted))
		})
	}
}

func TestBackupManager_Close(t *testing.T) {
	manager, _, _ := setupTestBackupManager(t)

	err := manager.Close()
	require.NoError(t, err)

	// Verify manager is closed
	ctx := context.Background()
	_, err = manager.CreateBackup(ctx, BackupTypeFull)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "closed")
}

func TestBackupManager_DoubleClose(t *testing.T) {
	manager, _, _ := setupTestBackupManager(t)

	err := manager.Close()
	require.NoError(t, err)

	// Close again - should be idempotent
	err = manager.Close()
	require.NoError(t, err)
}

func TestBackupManager_ClosedOperations(t *testing.T) {
	manager, _, _ := setupTestBackupManager(t)

	err := manager.Close()
	require.NoError(t, err)

	ctx := context.Background()

	// All operations should fail when closed
	_, err = manager.CreateBackup(ctx, BackupTypeFull)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "closed")

	err = manager.RestoreBackup(ctx, "backup-id", nil)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "closed")

	_, err = manager.ListBackups(ctx, 10)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "closed")

	err = manager.DeleteBackup(ctx, "backup-id")
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "closed")
}

func TestNewBackupManager_Validation(t *testing.T) {
	log, err := logger.New(logger.LogConfig{
		Level:  "debug",
		Format: "json",
		Output: "stdout",
	})
	require.NoError(t, err)

	memStorage := &mockStorage{
		MemoryStorage: memory.New(nil),
	}

	mockRaft := &mockRaftNode{shardCount: 1}

	tests := []struct {
		name        string
		config      *Config
		storage     interfaces.Storage
		raft        interfaces.RaftNode
		logger      *logger.Logger
		wantErr     bool
		errContains string
	}{
		{
			name:        "nil config",
			config:      nil,
			storage:     memStorage,
			raft:        mockRaft,
			logger:      log,
			wantErr:     true,
			errContains: "config is required",
		},
		{
			name: "nil storage",
			config: &Config{
				StorageBackend: "mock",
				WorkDir:        t.TempDir(),
				StorageConfig:  map[string]string{"path": t.TempDir()},
			},
			storage:     nil,
			raft:        mockRaft,
			logger:      log,
			wantErr:     true,
			errContains: "storage is required",
		},
		{
			// nil raft is accepted: on the qrdb-node path the backup manager
			// does not require a standalone raft node. The backup will have
			// zero shards but construction must succeed.
			name: "nil raft accepted",
			config: &Config{
				StorageBackend: "mock",
				WorkDir:        t.TempDir(),
				StorageConfig:  map[string]string{"path": t.TempDir()},
			},
			storage:     memStorage,
			raft:        nil,
			logger:      log,
			wantErr:     false,
			errContains: "",
		},
		{
			name: "nil logger",
			config: &Config{
				StorageBackend: "mock",
				WorkDir:        t.TempDir(),
				StorageConfig:  map[string]string{"path": t.TempDir()},
			},
			storage:     memStorage,
			raft:        mockRaft,
			logger:      nil,
			wantErr:     true,
			errContains: "logger is required",
		},
		{
			name: "invalid config",
			config: &Config{
				StorageBackend: "invalid",
				WorkDir:        t.TempDir(),
			},
			storage:     memStorage,
			raft:        mockRaft,
			logger:      log,
			wantErr:     true,
			errContains: "unsupported storage backend",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			manager, err := NewBackupManager(tt.config, tt.storage, tt.raft, tt.logger)
			if tt.wantErr {
				assert.Error(t, err)
				if tt.errContains != "" {
					assert.Contains(t, err.Error(), tt.errContains)
				}
				assert.Nil(t, manager)
				return
			}
			require.NoError(t, err)
			assert.NotNil(t, manager)
			manager.Close()
		})
	}
}

func TestBackupManager_EmptyStorage(t *testing.T) {
	manager, _, _ := setupTestBackupManager(t)

	// Clear all data
	memStorage := &mockStorage{
		MemoryStorage: memory.New(nil),
	}
	manager.storage = memStorage

	ctx := context.Background()
	backup, err := manager.CreateBackup(ctx, BackupTypeFull)
	require.NoError(t, err)

	assert.NotNil(t, backup)
	assert.NotEmpty(t, backup.ID)

	// Backup of empty storage should work
	for _, shard := range backup.Shards {
		assert.NotNil(t, shard)
	}
}

func TestBackupManager_MultipleShards(t *testing.T) {
	memStorage := &mockStorage{
		MemoryStorage: memory.New(nil),
	}

	require.NoError(t, memStorage.Set([]byte("key1"), []byte("value1")))

	mockRaft := &mockRaftNode{shardCount: 5}

	log, err := logger.New(logger.LogConfig{
		Level:  "debug",
		Format: "json",
		Output: "stdout",
	})
	require.NoError(t, err)

	config := &Config{
		StorageBackend:     "mock",
		DefaultCompression: CompressionNone,
		DefaultEncryption:  EncryptionNone,
		WorkDir:            t.TempDir(),
		Timeout:            5 * time.Minute,
		StorageConfig: map[string]string{
			"path": t.TempDir(),
		},
	}

	manager := &BackupManager{
		config:  config,
		storage: memStorage,
		raft:    mockRaft,
		backend: NewMockStorage(),
		logger:  log.WithField("component", "backup-manager"),
		metrics: initBackupMetrics(),
	}

	ctx := context.Background()
	backup, err := manager.CreateBackup(ctx, BackupTypeFull)
	require.NoError(t, err)

	// Should have 5 shards
	assert.Len(t, backup.Shards, 5)
	assert.Equal(t, 5, backup.Metadata.NumShards)

	manager.Close()
}

func TestBackupManager_RestoreWithTargetShards(t *testing.T) {
	manager, memStorage, _ := setupTestBackupManager(t)

	ctx := context.Background()

	// Create backup
	backup, err := manager.CreateBackup(ctx, BackupTypeFull)
	require.NoError(t, err)

	// Clear storage
	require.NoError(t, memStorage.Delete([]byte("key1")))
	require.NoError(t, memStorage.Delete([]byte("key2")))
	require.NoError(t, memStorage.Delete([]byte("key3")))

	// Restore only shard 1
	err = manager.RestoreBackup(ctx, backup.ID, &RestoreOptions{
		VerifyChecksum: true,
		TargetShards:   []uint64{1},
	})
	require.NoError(t, err)

	// Data should be restored
	value, err := memStorage.Get([]byte("key1"))
	require.NoError(t, err)
	assert.Equal(t, []byte("value1"), value)
}

func TestBackupManager_RestoreNilOptions(t *testing.T) {
	manager, memStorage, _ := setupTestBackupManager(t)

	ctx := context.Background()

	// Create backup
	backup, err := manager.CreateBackup(ctx, BackupTypeFull)
	require.NoError(t, err)

	// Clear storage
	require.NoError(t, memStorage.Delete([]byte("key1")))

	// Restore with nil options (should use defaults)
	err = manager.RestoreBackup(ctx, backup.ID, nil)
	require.NoError(t, err)

	// Data should be restored
	value, err := memStorage.Get([]byte("key1"))
	require.NoError(t, err)
	assert.Equal(t, []byte("value1"), value)
}

func TestBackupManager_RestoreBackupNotFound(t *testing.T) {
	manager, _, _ := setupTestBackupManager(t)

	ctx := context.Background()

	err := manager.RestoreBackup(ctx, "nonexistent-backup", &RestoreOptions{
		VerifyChecksum: true,
	})
	assert.Error(t, err)
}

func TestBackupManager_RestoreChecksumDisabled(t *testing.T) {
	manager, memStorage, _ := setupTestBackupManager(t)

	ctx := context.Background()

	// Create backup
	backup, err := manager.CreateBackup(ctx, BackupTypeFull)
	require.NoError(t, err)

	// Clear storage
	require.NoError(t, memStorage.Delete([]byte("key1")))

	// Restore with checksum verification disabled
	err = manager.RestoreBackup(ctx, backup.ID, &RestoreOptions{
		VerifyChecksum: false,
	})
	require.NoError(t, err)

	// Data should be restored
	value, err := memStorage.Get([]byte("key1"))
	require.NoError(t, err)
	assert.Equal(t, []byte("value1"), value)
}

// TestBackupManager_ApplyRetentionPolicy moved to manager_integration_test.go
// TestBackupManager_ApplyRetentionPolicyMaxAge moved to manager_integration_test.go

func TestBackupManager_ApplyRetentionPolicyNilSchedule(t *testing.T) {
	manager, _, _ := setupTestBackupManager(t)

	ctx := context.Background()

	// No schedule configured
	manager.config.Schedule = nil

	// Should return without error
	err := manager.ApplyRetentionPolicy(ctx)
	require.NoError(t, err)
}

func TestBackupManager_ApplyRetentionPolicyNilRetentionPolicy(t *testing.T) {
	manager, _, _ := setupTestBackupManager(t)

	ctx := context.Background()

	// Schedule but no retention policy
	manager.config.Schedule = &ScheduleConfig{
		RetentionPolicy: nil,
	}

	// Should return without error
	err := manager.ApplyRetentionPolicy(ctx)
	require.NoError(t, err)
}

func TestBackupManager_CreateBackupAllCompressionTypes(t *testing.T) {
	compressionTypes := []CompressionType{
		CompressionNone,
		CompressionGzip,
		CompressionZstd,
	}

	for _, compression := range compressionTypes {
		t.Run(string(compression), func(t *testing.T) {
			manager, _, _ := setupTestBackupManager(t)
			manager.config.DefaultCompression = compression

			ctx := context.Background()
			backup, err := manager.CreateBackup(ctx, BackupTypeFull)
			require.NoError(t, err)
			assert.Equal(t, compression, backup.Compression)

			// Verify can restore
			err = manager.RestoreBackup(ctx, backup.ID, &RestoreOptions{
				VerifyChecksum: true,
			})
			require.NoError(t, err)
		})
	}
}

func TestBackupManager_CreateBackupWithSnappyCompression(t *testing.T) {
	manager, _, _ := setupTestBackupManager(t)
	manager.config.DefaultCompression = CompressionType("snappy")

	ctx := context.Background()
	_, err := manager.CreateBackup(ctx, BackupTypeFull)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "unsupported compression type")
}

// TestBackupManager_LargeBackup moved to manager_integration_test.go

func TestBackupManager_ContextCancellation(t *testing.T) {
	manager, _, _ := setupTestBackupManager(t)

	ctx, cancel := context.WithCancel(context.Background())
	cancel() // Cancel immediately

	_, err := manager.CreateBackup(ctx, BackupTypeFull)
	// Backup might succeed if it completes before context check
	// This test mainly ensures no panic occurs
	_ = err
}

func TestBackupManager_IncrementalBackupType(t *testing.T) {
	manager, _, _ := setupTestBackupManager(t)

	ctx := context.Background()
	backup, err := manager.CreateBackup(ctx, BackupTypeIncremental)
	require.NoError(t, err)

	assert.Equal(t, BackupTypeIncremental, backup.Type)
}

func TestBackupManager_BackupMetrics(t *testing.T) {
	manager, _, _ := setupTestBackupManager(t)

	ctx := context.Background()

	// Create backup
	_, err := manager.CreateBackup(ctx, BackupTypeFull)
	require.NoError(t, err)

	// Metrics should be updated
	assert.NotNil(t, manager.metrics)
	assert.NotNil(t, manager.metrics.backupsTotal)
	assert.NotNil(t, manager.metrics.backupDuration)
	assert.NotNil(t, manager.metrics.backupSize)
}

func TestKeyValueSerializationHelpers(t *testing.T) {
	var buf bytes.Buffer

	// Write key-value pairs
	err := writeKeyValue(&buf, []byte("key1"), []byte("value1"))
	require.NoError(t, err)

	err = writeKeyValue(&buf, []byte("key2"), []byte("value2"))
	require.NoError(t, err)

	// Read them back
	reader := bytes.NewReader(buf.Bytes())

	key, value, err := readKeyValue(reader)
	require.NoError(t, err)
	assert.Equal(t, []byte("key1"), key)
	assert.Equal(t, []byte("value1"), value)

	key, value, err = readKeyValue(reader)
	require.NoError(t, err)
	assert.Equal(t, []byte("key2"), key)
	assert.Equal(t, []byte("value2"), value)

	// Should be EOF now
	_, _, err = readKeyValue(reader)
	assert.Equal(t, io.EOF, err)
}

func TestKeyValueSerialization_EmptyKeyValue(t *testing.T) {
	var buf bytes.Buffer

	// Write empty key and value
	err := writeKeyValue(&buf, []byte{}, []byte{})
	require.NoError(t, err)

	// Read back
	reader := bytes.NewReader(buf.Bytes())
	key, value, err := readKeyValue(reader)
	require.NoError(t, err)
	assert.Empty(t, key)
	assert.Empty(t, value)
}

func TestKeyValueSerialization_LargeValues(t *testing.T) {
	var buf bytes.Buffer

	largeKey := make([]byte, 10000)
	largeValue := make([]byte, 100000)

	for i := range largeKey {
		largeKey[i] = byte(i % 256)
	}
	for i := range largeValue {
		largeValue[i] = byte(i % 256)
	}

	err := writeKeyValue(&buf, largeKey, largeValue)
	require.NoError(t, err)

	reader := bytes.NewReader(buf.Bytes())
	key, value, err := readKeyValue(reader)
	require.NoError(t, err)
	assert.Equal(t, largeKey, key)
	assert.Equal(t, largeValue, value)
}

// TestNewBackupManager_WithSchedule moved to manager_integration_test.go

func TestNewBackupManager_WorkDirCreation(t *testing.T) {
	memStorage := &mockStorage{
		MemoryStorage: memory.New(nil),
	}

	mockRaft := &mockRaftNode{shardCount: 1}

	log, err := logger.New(logger.LogConfig{
		Level:  "debug",
		Format: "json",
		Output: "stdout",
	})
	require.NoError(t, err)

	workDir := filepath.Join(t.TempDir(), "backup-workdir")

	config := &Config{
		StorageBackend:     "mock",
		DefaultCompression: CompressionNone,
		DefaultEncryption:  EncryptionNone,
		WorkDir:            workDir,
		Timeout:            5 * time.Minute,
		StorageConfig: map[string]string{
			"path": t.TempDir(),
		},
	}

	manager, err := NewBackupManager(config, memStorage, mockRaft, log)
	require.NoError(t, err)

	// Verify work directory was created
	info, err := os.Stat(workDir)
	require.NoError(t, err)
	assert.True(t, info.IsDir())

	err = manager.Close()
	require.NoError(t, err)
}

func TestBackupManager_CreateBackupNoShardsFails(t *testing.T) {
	memStorage := &mockStorage{
		MemoryStorage: memory.New(nil),
	}

	// Mock raft with no shards
	mockRaft := &mockRaftNode{shardCount: 0}

	log, err := logger.New(logger.LogConfig{
		Level:  "debug",
		Format: "json",
		Output: "stdout",
	})
	require.NoError(t, err)

	config := &Config{
		StorageBackend:     "mock",
		DefaultCompression: CompressionNone,
		DefaultEncryption:  EncryptionNone,
		WorkDir:            t.TempDir(),
		Timeout:            5 * time.Minute,
		StorageConfig: map[string]string{
			"path": t.TempDir(),
		},
	}

	manager := &BackupManager{
		config:  config,
		storage: memStorage,
		raft:    mockRaft,
		backend: NewMockStorage(),
		logger:  log.WithField("component", "backup-manager"),
		metrics: initBackupMetrics(),
	}

	// A raft node that reports no shards must not produce a backup: an
	// empty backup would upload and later restore nothing.
	ctx := context.Background()
	backup, err := manager.CreateBackup(ctx, BackupTypeFull)
	require.Error(t, err)
	assert.Nil(t, backup)
	var noShards *NoShardsError
	require.True(t, errors.As(err, &noShards), "expected *NoShardsError, got %T: %v", err, err)
	assert.Equal(t, "backup.CreateBackup", noShards.Op)

	// Nothing was uploaded.
	list, err := manager.ListBackups(ctx, 100)
	require.NoError(t, err)
	assert.Empty(t, list.Backups)

	manager.Close()
}

// TestBackupManager_RestoreRefusesZeroShardBackup stores a backup whose
// Shards map is empty, in the same format CreateBackup writes, and asserts
// that RestoreBackup fails instead of restoring nothing and reporting success.
func TestBackupManager_RestoreRefusesZeroShardBackup(t *testing.T) {
	manager, memStorage, _ := setupTestBackupManager(t)
	defer manager.Close()
	ctx := context.Background()

	backup := &Backup{
		ID:          "zero-shard-backup",
		Type:        BackupTypeFull,
		Timestamp:   time.Now(),
		Compression: CompressionNone,
		Encryption:  EncryptionNone,
		Shards:      map[uint64]*ShardSnapshot{},
		Metadata: &BackupMetadata{
			Tags: make(map[string]string),
		},
	}

	var buf bytes.Buffer
	require.NoError(t, json.NewEncoder(&buf).Encode(backup))
	backup.Checksum = ComputeChecksum(buf.Bytes())
	backup.Size = int64(buf.Len())
	require.NoError(t, manager.uploadBackup(ctx, backup, bytes.NewReader(buf.Bytes())))

	err := manager.RestoreBackup(ctx, backup.ID, nil)
	require.Error(t, err)
	var noShards *NoShardsError
	require.True(t, errors.As(err, &noShards), "expected *NoShardsError, got %T: %v", err, err)
	assert.Equal(t, "backup.RestoreBackup", noShards.Op)
	assert.Equal(t, backup.ID, noShards.BackupID)

	// The live store is untouched.
	val, err := memStorage.Get([]byte("key1"))
	require.NoError(t, err)
	assert.Equal(t, []byte("value1"), val)
}

func TestWriteUint32(t *testing.T) {
	tests := []struct {
		name  string
		value uint32
	}{
		{"zero", 0},
		{"max", 0xFFFFFFFF},
		{"mid", 0x12345678},
		{"one", 1},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var buf bytes.Buffer
			err := writeUint32(&buf, tt.value)
			require.NoError(t, err)

			assert.Equal(t, 4, buf.Len())

			// Read back
			result, err := readUint32(&buf)
			require.NoError(t, err)
			assert.Equal(t, tt.value, result)
		})
	}
}

func TestWriteLength(t *testing.T) {
	var buf bytes.Buffer
	require.NoError(t, writeLength(&buf, math.MaxUint32))
	result, err := readUint32(&buf)
	require.NoError(t, err)
	assert.Equal(t, uint32(math.MaxUint32), result)
}

func TestWriteLength_RefusesLengthBeyondPrefix(t *testing.T) {
	var buf bytes.Buffer
	err := writeLength(&buf, math.MaxUint32+1)

	var overflow *conv.ConversionOverflowError
	require.ErrorAs(t, err, &overflow)
	assert.Zero(t, buf.Len(), "nothing may be written for a refused length")
}

func TestReadUint32_InsufficientData(t *testing.T) {
	// Test with less than 4 bytes
	buf := bytes.NewReader([]byte{0x01, 0x02})
	_, err := readUint32(buf)
	assert.Error(t, err)
}

func TestReadKeyValue_TruncatedKey(t *testing.T) {
	var buf bytes.Buffer

	// Write a key length but no key data
	err := writeUint32(&buf, 10)
	require.NoError(t, err)

	reader := bytes.NewReader(buf.Bytes())
	_, _, err = readKeyValue(reader)
	assert.Error(t, err)
}

func TestReadKeyValue_TruncatedValue(t *testing.T) {
	var buf bytes.Buffer

	// Write key
	err := writeUint32(&buf, 4)
	require.NoError(t, err)
	buf.Write([]byte("test"))

	// Write value length but no value data
	err = writeUint32(&buf, 100)
	require.NoError(t, err)

	reader := bytes.NewReader(buf.Bytes())
	_, _, err = readKeyValue(reader)
	assert.Error(t, err)
}

// TestBackupManager_ListBackupsLimit moved to manager_integration_test.go

func TestBackupManager_RunScheduledBackups(t *testing.T) {
	manager, _, _ := setupTestBackupManager(t)

	// This function is a placeholder, just call it to increase coverage
	manager.runScheduledBackups()

	// Close manager
	err := manager.Close()
	require.NoError(t, err)
}

func TestNoneEncryptor_ReturnReadCloser(t *testing.T) {
	encryptor := &noneEncryptor{}

	// Test decrypt with io.ReadCloser
	data := []byte("test")
	rc := io.NopCloser(bytes.NewReader(data))

	result, err := encryptor.Decrypt(rc)
	require.NoError(t, err)
	assert.Equal(t, rc, result)
}

func TestBackupManager_CreateBackupErrorPaths(t *testing.T) {
	t.Run("nil node host info fails with no shards", func(t *testing.T) {
		// nil GetNodeHostInfo reports zero shards, and a backup with no
		// shards is refused instead of uploading an empty backup.
		memStorage := &mockStorage{MemoryStorage: memory.New(nil)}
		mockRaft := &mockRaftNodeNilInfo{}

		log, err := logger.New(logger.LogConfig{
			Level:  "debug",
			Format: "json",
			Output: "stdout",
		})
		require.NoError(t, err)

		config := &Config{
			StorageBackend:     "mock",
			DefaultCompression: CompressionNone,
			DefaultEncryption:  EncryptionNone,
			WorkDir:            t.TempDir(),
			StorageConfig: map[string]string{
				"path": t.TempDir(),
			},
		}

		manager := &BackupManager{
			config:  config,
			storage: memStorage,
			raft:    mockRaft,
			backend: NewMockStorage(),
			logger:  log.WithField("component", "backup-manager"),
			metrics: initBackupMetrics(),
		}

		ctx := context.Background()
		backup, err := manager.CreateBackup(ctx, BackupTypeFull)
		require.Error(t, err, "nil NodeHostInfo must fail: a zero-shard backup restores nothing")
		assert.Nil(t, backup)
		var noShards *NoShardsError
		require.True(t, errors.As(err, &noShards), "expected *NoShardsError, got %T: %v", err, err)

		list, err := manager.ListBackups(ctx, 100)
		require.NoError(t, err)
		assert.Empty(t, list.Backups, "no backup may be uploaded")
	})
}

// mockRaftNodeNilInfo returns nil for GetNodeHostInfo.
type mockRaftNodeNilInfo struct{}

func (m *mockRaftNodeNilInfo) ID() string          { return "mock-nil-info" }
func (m *mockRaftNodeNilInfo) RaftAddress() string { return "" }
func (m *mockRaftNodeNilInfo) ShardCount() int     { return 0 }
func (m *mockRaftNodeNilInfo) HealthCheck() *interfaces.HealthStatus {
	return &interfaces.HealthStatus{Status: "unhealthy"}
}
func (m *mockRaftNodeNilInfo) Drain() error     { return nil }
func (m *mockRaftNodeNilInfo) IsDraining() bool { return false }

func (m *mockRaftNodeNilInfo) SyncPropose(_ context.Context, _ uint64, _ []byte) (interfaces.Result, error) {
	return interfaces.Result{}, nil
}

func (m *mockRaftNodeNilInfo) ProposeWithMode(_ context.Context, _ uint64, _ []byte, _ interfaces.WriteMode) (interfaces.Result, error) {
	return interfaces.Result{}, nil
}

func (m *mockRaftNodeNilInfo) SyncRead(_ context.Context, _ uint64, _ interface{}) (interface{}, error) {
	return nil, nil
}

func (m *mockRaftNodeNilInfo) StaleRead(_ context.Context, _ uint64, _ interface{}) (interface{}, error) {
	return nil, nil
}

func (m *mockRaftNodeNilInfo) ReadWithConsistency(_ context.Context, _ uint64, _ interface{}, _ interfaces.ReadOptions) (interface{}, error) {
	return nil, nil
}

func (m *mockRaftNodeNilInfo) GetLeaderID(_ uint64) (uint64, bool, error) {
	return 1, true, nil
}

func (m *mockRaftNodeNilInfo) GetShardRaftState(_ uint64) (uint64, uint64, error) {
	return 0, 0, &dberrors.MessageError{Message: "shard not found"}
}

func (m *mockRaftNodeNilInfo) GetNodeHostInfo(_ interfaces.NodeHostInfoOption) *interfaces.NodeHostInfo {
	return nil
}

func (m *mockRaftNodeNilInfo) RequestAddNode(_ context.Context, _, _ uint64, _ string, _ uint64) (interfaces.RequestState, error) {
	return nil, nil
}

func (m *mockRaftNodeNilInfo) RequestRemoveNode(_ context.Context, _, _ uint64, _ uint64) (interfaces.RequestState, error) {
	return nil, nil
}

func (m *mockRaftNodeNilInfo) RequestSnapshot(_ context.Context, _ uint64) (interfaces.RequestState, error) {
	return nil, nil
}

func (m *mockRaftNodeNilInfo) StartShard(_ map[uint64]string, _ bool, _ interfaces.CreateFunc, _ interfaces.ShardConfig) error {
	return nil
}

func (m *mockRaftNodeNilInfo) StopShard(_ uint64) error {
	return nil
}

func (m *mockRaftNodeNilInfo) Close() error {
	return nil
}

func TestZstdCompressor_CompressDecompressRoundTrip(t *testing.T) {
	compressor, err := NewCompressor(CompressionZstd)
	require.NoError(t, err)

	original := []byte("zstd compressible data for backup testing")

	// Compress
	var compressed bytes.Buffer
	writer, err := compressor.Compress(&compressed)
	require.NoError(t, err)

	_, err = writer.Write(original)
	require.NoError(t, err)
	err = writer.Close()
	require.NoError(t, err)

	// Decompress
	reader, err := compressor.Decompress(bytes.NewReader(compressed.Bytes()))
	require.NoError(t, err)
	defer reader.Close()

	decompressed, err := io.ReadAll(reader)
	require.NoError(t, err)
	assert.Equal(t, original, decompressed)
}

// TestGzipCompressor_CompressDecompressRoundTrip tests gzip compress/decompress cycle.
func TestGzipCompressor_CompressDecompressRoundTrip(t *testing.T) {
	compressor, err := NewCompressor(CompressionGzip)
	require.NoError(t, err)

	original := []byte("gzip compressible data for backup testing round-trip")

	// Compress
	var compressed bytes.Buffer
	writer, err := compressor.Compress(&compressed)
	require.NoError(t, err)

	_, err = writer.Write(original)
	require.NoError(t, err)
	err = writer.Close()
	require.NoError(t, err)

	// Decompress
	reader, err := compressor.Decompress(bytes.NewReader(compressed.Bytes()))
	require.NoError(t, err)
	defer reader.Close()

	decompressed, err := io.ReadAll(reader)
	require.NoError(t, err)
	assert.Equal(t, original, decompressed)
}

// TestAES256GCM_DecryptTruncatedData tests decrypting truncated ciphertext.
func TestAES256GCM_DecryptTruncatedData(t *testing.T) {
	key := make([]byte, 32)
	for i := range key {
		key[i] = byte(i)
	}

	encryptor, err := NewAES256GCMEncryptor(key)
	require.NoError(t, err)

	// Truncated data too short for nonce
	_, err = encryptor.Decrypt(bytes.NewReader([]byte{0x01, 0x02}))
	assert.Error(t, err)
}

// TestAES256GCM_EncryptEmptyData tests encrypting empty data.
func TestAES256GCM_EncryptEmptyData(t *testing.T) {
	key := make([]byte, 32)
	for i := range key {
		key[i] = byte(i)
	}

	encryptor, err := NewAES256GCMEncryptor(key)
	require.NoError(t, err)

	// Encrypt empty data
	var encrypted bytes.Buffer
	writer, err := encryptor.Encrypt(&encrypted)
	require.NoError(t, err)

	err = writer.Close()
	require.NoError(t, err)

	// Decrypt empty encrypted data
	reader, err := encryptor.Decrypt(bytes.NewReader(encrypted.Bytes()))
	require.NoError(t, err)
	defer reader.Close()

	decrypted, err := io.ReadAll(reader)
	require.NoError(t, err)
	assert.Empty(t, decrypted)
}

// TestNewStorageBackend_MockType90 tests NewStorageBackend with mock type.
func TestNewStorageBackend_MockType90(t *testing.T) {
	cfg := &Config{
		StorageBackend: "mock",
	}

	storage, err := NewStorageBackend(cfg)
	require.NoError(t, err)
	assert.NotNil(t, storage)
}

// TestMockStorage_PutAndGetCoverage tests MockStorage put and get operations.
func TestMockStorage_PutAndGetCoverage(t *testing.T) {
	storage := NewMockStorage()

	data := bytes.NewReader([]byte("test payload"))
	err := storage.Put("put-get-key", data)
	require.NoError(t, err)

	// Get the stored data
	reader, err := storage.Get("put-get-key")
	require.NoError(t, err)
	defer reader.Close()

	result, err := io.ReadAll(reader)
	require.NoError(t, err)
	assert.Equal(t, []byte("test payload"), result)
}

// TestBackupManager_GetNextScheduledBackup_NoCron tests GetNextScheduledBackup
// when scheduler is nil by using setupTestBackupManager.
func TestBackupManager_GetNextScheduledBackup_NoCron(t *testing.T) {
	mgr, _, _ := setupTestBackupManager(t)
	defer mgr.Close()

	nextTime, ok := mgr.GetNextScheduledBackup()
	assert.False(t, ok)
	assert.True(t, nextTime.IsZero())
}

// TestBackupManager_IsSchedulerRunning_NotStarted tests IsSchedulerRunning
// when scheduler has not been started.
func TestBackupManager_IsSchedulerRunning_NotStarted(t *testing.T) {
	mgr, _, _ := setupTestBackupManager(t)
	defer mgr.Close()

	assert.False(t, mgr.IsSchedulerRunning())
}

// TestBackupManager_ApplyRetentionPolicy_NilSchedule tests ApplyRetentionPolicy
// when schedule is nil.
func TestBackupManager_ApplyRetentionPolicy_NilSchedule(t *testing.T) {
	mgr, _, _ := setupTestBackupManager(t)
	defer mgr.Close()

	// The default test config has no schedule
	mgr.config.Schedule = nil

	err := mgr.ApplyRetentionPolicy(context.Background())
	require.NoError(t, err)
}

// TestBackupManager_ApplyRetentionPolicy_NilRetention tests ApplyRetentionPolicy
// when retention policy is nil.
func TestBackupManager_ApplyRetentionPolicy_NilRetention(t *testing.T) {
	mgr, _, _ := setupTestBackupManager(t)
	defer mgr.Close()

	mgr.config.Schedule = &ScheduleConfig{
		CronExpression:  "0 0 * * *",
		RetentionPolicy: nil,
	}

	err := mgr.ApplyRetentionPolicy(context.Background())
	require.NoError(t, err)
}

// TestAES256GCM_LargeData tests encrypt/decrypt with larger payload.
func TestAES256GCM_LargeData(t *testing.T) {
	key := make([]byte, 32)
	for i := range key {
		key[i] = byte(i)
	}

	encryptor, err := NewAES256GCMEncryptor(key)
	require.NoError(t, err)

	// Create a larger payload
	original := bytes.Repeat([]byte("encrypt this large block of data "), 100)

	var encrypted bytes.Buffer
	writer, err := encryptor.Encrypt(&encrypted)
	require.NoError(t, err)

	_, err = writer.Write(original)
	require.NoError(t, err)
	err = writer.Close()
	require.NoError(t, err)

	reader, err := encryptor.Decrypt(bytes.NewReader(encrypted.Bytes()))
	require.NoError(t, err)
	defer reader.Close()

	decrypted, err := io.ReadAll(reader)
	require.NoError(t, err)
	assert.Equal(t, original, decrypted)
}

// TestMockStorage_PutWithContextCoverage tests MockStorage PutWithContext.
func TestMockStorage_PutWithContextCoverage(t *testing.T) {
	storage := NewMockStorage()
	ctx := context.Background()

	data := bytes.NewReader([]byte("context-payload"))
	err := storage.PutWithContext(ctx, "ctx-key", data)
	require.NoError(t, err)

	reader, err := storage.GetWithContext(ctx, "ctx-key")
	require.NoError(t, err)
	defer reader.Close()

	result, err := io.ReadAll(reader)
	require.NoError(t, err)
	assert.Equal(t, []byte("context-payload"), result)
}

// TestMockStorage_DeleteCoverage tests MockStorage Delete.
func TestMockStorage_DeleteCoverage(t *testing.T) {
	storage := NewMockStorage()

	// Put then delete
	err := storage.Put("del-key", bytes.NewReader([]byte("value")))
	require.NoError(t, err)

	err = storage.Delete("del-key")
	require.NoError(t, err)

	// Get should fail after delete
	_, err = storage.Get("del-key")
	assert.Error(t, err)
}

// TestBackupManager_GetBackup pins the direct metadata lookup: a missing
// backup is BackupNotFoundError, and a metadata read or decode failure is
// returned as itself, never as not found.
func TestBackupManager_GetBackup(t *testing.T) {
	t.Run("found", func(t *testing.T) {
		manager, _, _ := setupTestBackupManager(t)
		defer manager.Close()
		ctx := context.Background()

		created, err := manager.CreateBackup(ctx, BackupTypeFull)
		require.NoError(t, err)

		got, err := manager.getBackup(ctx, created.ID)
		require.NoError(t, err)
		require.NotNil(t, got)
		assert.Equal(t, created.ID, got.ID)
	})

	t.Run("missing", func(t *testing.T) {
		manager, _, _ := setupTestBackupManager(t)
		defer manager.Close()

		got, err := manager.getBackup(context.Background(), "nonexistent-backup")
		assert.Nil(t, got)
		var notFound *BackupNotFoundError
		require.True(t, errors.As(err, &notFound), "expected *BackupNotFoundError, got %T: %v", err, err)
		assert.Equal(t, "nonexistent-backup", notFound.ID)
	})

	t.Run("unreadable", func(t *testing.T) {
		manager, _, _ := setupTestBackupManager(t)
		defer manager.Close()
		ctx := context.Background()

		const id = "corrupt-backup"
		require.NoError(t, manager.backend.PutWithContext(ctx, manager.metadataKey(id), bytes.NewReader([]byte("{not json"))))

		got, err := manager.getBackup(ctx, id)
		require.Error(t, err)
		assert.Nil(t, got)
		var notFound *BackupNotFoundError
		assert.False(t, errors.As(err, &notFound), "corrupt metadata must not read as not found: %v", err)

		// The list keeps skipping a backup whose metadata cannot be read.
		list, err := manager.ListBackups(ctx, 0)
		require.NoError(t, err)
		for _, b := range list.Backups {
			assert.NotEqual(t, id, b.ID)
		}
	})

	t.Run("read failure", func(t *testing.T) {
		manager, _, _ := setupTestBackupManager(t)
		defer manager.Close()
		ctx := context.Background()

		created, err := manager.CreateBackup(ctx, BackupTypeFull)
		require.NoError(t, err)

		failing := &MockStorageWithErrors{MockStorage: NewMockStorage()}
		require.NoError(t, failing.PutWithContext(ctx, manager.metadataKey(created.ID), bytes.NewReader([]byte("{}"))))
		readErr := errors.New("metadata read refused")
		failing.SetGetError(readErr)
		manager.backend = failing

		got, err := manager.getBackup(ctx, created.ID)
		assert.Nil(t, got)
		require.ErrorIs(t, err, readErr)
		var notFound *BackupNotFoundError
		assert.False(t, errors.As(err, &notFound), "a read failure must not read as not found: %v", err)

		list, err := manager.ListBackups(ctx, 0)
		require.NoError(t, err)
		assert.Empty(t, list.Backups, "the list skips a backup whose metadata cannot be read")
	})
}

// TestValidateBackupID pins that only a single path component is a backup ID.
func TestValidateBackupID(t *testing.T) {
	for _, tc := range []struct {
		id string
		ok bool
	}{
		{"backup-20260101-000000", true},
		{"bk.1", true},
		{"", false},
		{".", false},
		{"..", false},
		{"../other", false},
		{"a/b", false},
		{`a\b`, false},
		{"/abs", false},
		{"trailing/", false},
		{"..\\x", false},
	} {
		err := ValidateBackupID(tc.id)
		if tc.ok {
			assert.NoError(t, err, "id %q", tc.id)
			continue
		}
		var invalid *InvalidBackupIDError
		assert.True(t, errors.As(err, &invalid), "id %q: got %v", tc.id, err)
	}
}

func newLocalTestManager(t *testing.T, workDir, storagePath string) *BackupManager {
	t.Helper()
	log, err := logger.New(logger.LogConfig{Level: "error", Format: "json", Output: "stdout"})
	require.NoError(t, err)
	memStorage := &mockStorage{MemoryStorage: memory.New(nil)}
	require.NoError(t, memStorage.Set([]byte("key1"), []byte("value1")))
	mgr, err := NewBackupManager(&Config{
		StorageBackend:     "local",
		DefaultCompression: CompressionNone,
		DefaultEncryption:  EncryptionNone,
		WorkDir:            workDir,
		Timeout:            time.Minute,
		StorageConfig:      map[string]string{"path": storagePath},
	}, memStorage, &mockRaftNode{shardCount: 1}, log)
	require.NoError(t, err)
	return mgr
}

// TestBackupManager_CloseKeepsBackupsInSharedTree pins that a work directory
// sharing a tree with the local storage path (the layout older releases used)
// is accepted, and that Close leaves the backups in it: a new manager on the
// same config lists and restores them.
func TestBackupManager_CloseKeepsBackupsInSharedTree(t *testing.T) {
	log, err := logger.New(logger.LogConfig{Level: "error", Format: "json", Output: "stdout"})
	require.NoError(t, err)
	root := t.TempDir()
	cases := []struct {
		name    string
		workDir string
		path    string
	}{
		{"storage path is the work dir", filepath.Join(root, "a"), filepath.Join(root, "a")},
		{"work dir inside storage path", filepath.Join(root, "b", "work"), filepath.Join(root, "b")},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			memStorage := &mockStorage{MemoryStorage: memory.New(nil)}
			require.NoError(t, memStorage.Set([]byte("key1"), []byte("value1")))
			newConfig := func() *Config {
				return &Config{
					StorageBackend:     "local",
					DefaultCompression: CompressionNone,
					DefaultEncryption:  EncryptionNone,
					WorkDir:            tc.workDir,
					Timeout:            time.Minute,
					StorageConfig:      map[string]string{"path": tc.path, "prefix": "backups"},
				}
			}

			mgr, err := NewBackupManager(newConfig(), memStorage, &mockRaftNode{shardCount: 1}, log)
			require.NoError(t, err)
			b, err := mgr.CreateBackup(ctx, BackupTypeFull)
			require.NoError(t, err)
			require.NoError(t, mgr.Close())

			mgr2, err := NewBackupManager(newConfig(), memStorage, &mockRaftNode{shardCount: 1}, log)
			require.NoError(t, err)
			t.Cleanup(func() { _ = mgr2.Close() })
			list, err := mgr2.ListBackups(ctx, 0)
			require.NoError(t, err)
			ids := make([]string, 0, len(list.Backups))
			for _, item := range list.Backups {
				ids = append(ids, item.ID)
			}
			require.Contains(t, ids, b.ID)

			require.NoError(t, memStorage.Set([]byte("key1"), []byte("changed")))
			require.NoError(t, mgr2.RestoreBackup(ctx, b.ID, nil))
			got, err := memStorage.Get([]byte("key1"))
			require.NoError(t, err)
			assert.Equal(t, "value1", string(got))
		})
	}
}

// TestBackupManager_CloseKeepsWorkDirContents pins that Close removes only
// the manager's scratch subdirectory: a file an earlier release left in the
// work directory survives.
func TestBackupManager_CloseKeepsWorkDirContents(t *testing.T) {
	workDir := t.TempDir()
	old := filepath.Join(workDir, "old-backup", "data")
	require.NoError(t, os.MkdirAll(filepath.Dir(old), 0o750))
	require.NoError(t, os.WriteFile(old, []byte("kept"), 0o600))

	mgr := newLocalTestManager(t, workDir, t.TempDir())
	require.NotEmpty(t, mgr.scratchDir)
	_, err := os.Stat(mgr.scratchDir)
	require.NoError(t, err)

	require.NoError(t, mgr.Close())
	_, err = os.Stat(old)
	assert.NoError(t, err, "a file in the work directory must survive Close")
	_, err = os.Stat(mgr.scratchDir)
	assert.True(t, os.IsNotExist(err), "the scratch directory must be gone: %v", err)
}

// TestBackupManager_CloseKeepsBackupsBehindSymlink pins that a storage path
// reaching into the work directory through a symlink keeps its backups when
// the manager closes.
func TestBackupManager_CloseKeepsBackupsBehindSymlink(t *testing.T) {
	workDir := t.TempDir()
	target := filepath.Join(workDir, "store")
	require.NoError(t, os.MkdirAll(target, 0o750))
	link := filepath.Join(t.TempDir(), "store-link")
	require.NoError(t, os.Symlink(target, link))

	mgr := newLocalTestManager(t, workDir, link)
	b, err := mgr.CreateBackup(context.Background(), BackupTypeFull)
	require.NoError(t, err)
	require.NoError(t, mgr.Close())

	var files []string
	require.NoError(t, filepath.WalkDir(target, func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			files = append(files, filepath.Base(p))
		}
		return err
	}))
	assert.Contains(t, files, "data")
	assert.Contains(t, files, "metadata.json")

	reopened := newLocalTestManager(t, workDir, link)
	defer reopened.Close()
	got, err := reopened.getBackup(context.Background(), b.ID)
	require.NoError(t, err)
	assert.Equal(t, b.ID, got.ID)
	has, err := reopened.hasBackupData(context.Background(), b.ID)
	require.NoError(t, err)
	assert.True(t, has)
}

// TestBackupManager_Persistent pins that only the mock backend is not durable.
func TestBackupManager_Persistent(t *testing.T) {
	mock, _, _ := setupTestBackupManager(t)
	assert.False(t, mock.persistent())
	assert.False(t, (*BackupManager)(nil).persistent())

	local := newLocalTestManager(t, t.TempDir(), t.TempDir())
	defer local.Close()
	assert.True(t, local.persistent())
}

// cancelOnDataPutStorage cancels the caller's context during the data Put,
// fails the metadata Put with context.Canceled, and honours a canceled
// context on Delete, as a real provider does.
type cancelOnDataPutStorage struct {
	*MockStorage
	cancel  context.CancelFunc
	metaKey string
}

func (s *cancelOnDataPutStorage) PutWithContext(ctx context.Context, key string, r io.Reader) error {
	if key == s.metaKey {
		return context.Canceled
	}
	err := s.MockStorage.PutWithContext(ctx, key, r)
	s.cancel()
	return err
}

func (s *cancelOnDataPutStorage) DeleteWithContext(ctx context.Context, key string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return s.MockStorage.DeleteWithContext(ctx, key)
}

// TestUploadBackup_CanceledMetadataPutCleansUpData pins that a metadata Put
// failed by a canceled caller still removes the data object it uploaded.
func TestUploadBackup_CanceledMetadataPutCleansUpData(t *testing.T) {
	manager, _, _ := setupTestBackupManager(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	store := &cancelOnDataPutStorage{MockStorage: NewMockStorage(), cancel: cancel}
	manager.backend = store

	b := &Backup{ID: "bk-cancel"}
	store.metaKey = manager.metadataKey(b.ID)
	err := manager.uploadBackup(ctx, b, bytes.NewReader([]byte("payload")))
	require.Error(t, err)
	exists, err := store.Exists(context.Background(), manager.dataKey(b.ID))
	require.NoError(t, err)
	assert.False(t, exists, "the data object must be cleaned up after a failed metadata Put")
}

// TestVerifyBackup_ZeroShardBackupIsInvalid pins that verification reports a
// backup with no shards as invalid, as RestoreBackup refuses it.
func TestVerifyBackup_ZeroShardBackupIsInvalid(t *testing.T) {
	manager, _, store := setupTestBackupManager(t)
	ctx := context.Background()

	b := &Backup{
		ID:          "bk-empty",
		Shards:      map[uint64]*ShardSnapshot{},
		Compression: CompressionNone,
		Encryption:  EncryptionNone,
	}
	data, err := json.Marshal(b)
	require.NoError(t, err)
	b.Checksum = ComputeChecksum(data)
	meta, err := json.Marshal(b)
	require.NoError(t, err)
	require.NoError(t, store.PutWithContext(ctx, manager.dataKey(b.ID), bytes.NewReader(data)))
	require.NoError(t, store.PutWithContext(ctx, manager.metadataKey(b.ID), bytes.NewReader(meta)))

	vr, err := manager.VerifyBackup(ctx, b.ID)
	require.NoError(t, err)
	assert.False(t, vr.Valid)
	assert.True(t, vr.ChecksumValid, "the object checksum matched")
	assert.Contains(t, vr.Errors, "backup holds no shards")

	err = manager.RestoreBackup(ctx, b.ID, nil)
	assert.True(t, errors.As(err, new(*NoShardsError)), "restore: got %v", err)
}

// TestVerifyBackup_StorageFailureSetsStorageError pins that a backup that
// cannot be read reports the storage failure in StorageError.
func TestVerifyBackup_StorageFailureSetsStorageError(t *testing.T) {
	manager, _, _ := setupTestBackupManager(t)
	ctx := context.Background()

	// The metadata is there but the data object is not: a download failure.
	store := NewMockStorageWithErrors()
	manager.backend = store
	meta, err := json.Marshal(&Backup{ID: "bk-nodata", Checksum: "c"})
	require.NoError(t, err)
	require.NoError(t, store.PutWithContext(ctx, manager.metadataKey("bk-nodata"), bytes.NewReader(meta)))
	vr, err := manager.VerifyBackup(ctx, "bk-nodata")
	require.NoError(t, err)
	assert.False(t, vr.Valid)
	assert.Error(t, vr.StorageError, "a download failure sets StorageError")

	// Every read fails.
	store.SetGetError(errors.New("access denied"))
	vr, err = manager.VerifyBackup(ctx, "bk-nodata")
	require.NoError(t, err)
	assert.False(t, vr.Valid)
	assert.Error(t, vr.StorageError)
}
