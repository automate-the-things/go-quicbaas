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
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/logger"
	"github.com/jeremyhahn/go-quicbaas/pkg/storage/memory"
)

// pipelineTestKey returns a fixed 32-byte AES-256 key.
func pipelineTestKey() []byte {
	key := make([]byte, 32)
	for i := range key {
		key[i] = byte(i + 50)
	}
	return key
}

// newPipelineTestManager builds a manager over memStorage that writes
// backups with the given compression and encryption.
func newPipelineTestManager(t *testing.T, memStorage *mockStorage, compression CompressionType, encryption EncryptionType) *BackupManager {
	t.Helper()

	log, err := logger.New(logger.LogConfig{
		Level:  "error",
		Format: "json",
		Output: "stdout",
	})
	require.NoError(t, err)

	config := &Config{
		StorageBackend:     "mock",
		DefaultCompression: compression,
		DefaultEncryption:  encryption,
		WorkDir:            t.TempDir(),
		Timeout:            5 * time.Minute,
		StorageConfig: map[string]string{
			"path": t.TempDir(),
		},
	}
	if encryption != EncryptionNone {
		config.EncryptionKey = pipelineTestKey()
	}

	manager, err := NewBackupManager(config, memStorage, &mockRaftNode{shardCount: 1}, log)
	require.NoError(t, err)
	t.Cleanup(func() { _ = manager.Close() })
	return manager
}

func TestBackupPipeline_RoundTripsEveryOption(t *testing.T) {
	cases := []struct {
		name        string
		compression CompressionType
		encryption  EncryptionType
		seed        bool
	}{
		{"none", CompressionNone, EncryptionNone, true},
		{"gzip", CompressionGzip, EncryptionNone, true},
		{"zstd", CompressionZstd, EncryptionNone, true},
		{"aes", CompressionNone, EncryptionAES256GCM, true},
		{"gzip+aes", CompressionGzip, EncryptionAES256GCM, true},
		{"zstd+aes", CompressionZstd, EncryptionAES256GCM, true},
		{"empty store gzip+aes", CompressionGzip, EncryptionAES256GCM, false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			memStorage := &mockStorage{MemoryStorage: memory.New(nil)}
			if tc.seed {
				require.NoError(t, memStorage.Set([]byte("pipeline-key"), []byte("pipeline-value")))
			}

			manager := newPipelineTestManager(t, memStorage, tc.compression, tc.encryption)

			backup, err := manager.CreateBackup(ctx, BackupTypeFull)
			require.NoError(t, err)
			assert.Equal(t, tc.compression, backup.Compression)
			assert.Equal(t, tc.encryption, backup.Encryption)

			result, err := manager.VerifyBackup(ctx, backup.ID)
			require.NoError(t, err)
			assert.True(t, result.Valid, "%v", result.Errors)

			if tc.seed {
				require.NoError(t, memStorage.Delete([]byte("pipeline-key")))
			}

			err = manager.RestoreBackup(ctx, backup.ID, &RestoreOptions{VerifyChecksum: true})
			require.NoError(t, err)

			if tc.seed {
				val, err := memStorage.Get([]byte("pipeline-key"))
				require.NoError(t, err)
				assert.Equal(t, []byte("pipeline-value"), val)
			}
		})
	}
}

func TestCreateBackup_EncryptsTheCompressedPayload(t *testing.T) {
	ctx := context.Background()
	memStorage := &mockStorage{MemoryStorage: memory.New(nil)}
	require.NoError(t, memStorage.Set([]byte("pipeline-key"), []byte("pipeline-value")))

	manager := newPipelineTestManager(t, memStorage, CompressionGzip, EncryptionAES256GCM)

	backup, err := manager.CreateBackup(ctx, BackupTypeFull)
	require.NoError(t, err)

	reader, err := manager.downloadBackup(ctx, backup.ID)
	require.NoError(t, err)
	data, err := io.ReadAll(reader)
	require.NoError(t, err)
	require.NoError(t, reader.Close())

	enc, err := NewEncryptor(EncryptionAES256GCM, pipelineTestKey())
	require.NoError(t, err)
	dr, err := enc.Decrypt(bytes.NewReader(data))
	require.NoError(t, err)
	plain, err := io.ReadAll(dr)
	require.NoError(t, err)
	assert.True(t, bytes.HasPrefix(plain, []byte{0x1f, 0x8b}), "decrypted object is gzip")

	gz, _ := NewCompressor(CompressionGzip)
	r, err := gz.Decompress(bytes.NewReader(plain))
	require.NoError(t, err)
	var decoded Backup
	require.NoError(t, json.NewDecoder(r).Decode(&decoded))
	assert.Equal(t, backup.ID, decoded.ID)
}

// metadataDeleteFailStorage refuses every delete of a metadata.json key and passes every other call to MockStorage.
type metadataDeleteFailStorage struct {
	*MockStorage
}

func (s *metadataDeleteFailStorage) DeleteWithContext(ctx context.Context, key string) error {
	if strings.HasSuffix(key, "/metadata.json") {
		return errors.New("metadata delete refused")
	}
	return s.MockStorage.DeleteWithContext(ctx, key)
}

// newDeleteTestManager builds a manager over backend and a store seeded
// with "keep-key", writing uncompressed, unencrypted backups.
func newDeleteTestManager(t *testing.T, backend *metadataDeleteFailStorage) (*BackupManager, *mockStorage) {
	t.Helper()

	memStorage := &mockStorage{MemoryStorage: memory.New(nil)}
	require.NoError(t, memStorage.Set([]byte("keep-key"), []byte("keep-value")))

	log, err := logger.New(logger.LogConfig{
		Level:  "error",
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
		raft:    &mockRaftNode{shardCount: 1},
		backend: backend,
		prefix:  "backups",
		logger:  log.WithField("component", "backup-manager"),
		metrics: initBackupMetrics(),
	}
	return manager, memStorage
}

func TestDeleteBackup_MetadataDeleteFailureKeepsBackup(t *testing.T) {
	ctx := context.Background()
	backend := &metadataDeleteFailStorage{MockStorage: NewMockStorage()}
	manager, memStorage := newDeleteTestManager(t, backend)

	backup, err := manager.CreateBackup(ctx, BackupTypeFull)
	require.NoError(t, err)

	require.Error(t, manager.DeleteBackup(ctx, backup.ID))
	err = manager.deleteBackup(ctx, backup.ID)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "delete backup metadata failed")

	dataReader, err := backend.GetWithContext(ctx, manager.dataKey(backup.ID))
	require.NoError(t, err, "backup data must survive a failed metadata delete")
	require.NoError(t, dataReader.Close())
	metaReader, err := backend.GetWithContext(ctx, manager.metadataKey(backup.ID))
	require.NoError(t, err)
	require.NoError(t, metaReader.Close())

	list, err := manager.ListBackups(ctx, 10)
	require.NoError(t, err)
	found := false
	for _, b := range list.Backups {
		if b.ID == backup.ID {
			found = true
		}
	}
	assert.True(t, found, "backup still lists")

	result, err := manager.VerifyBackup(ctx, backup.ID)
	require.NoError(t, err)
	assert.True(t, result.Valid, "%v", result.Errors)

	require.NoError(t, memStorage.Delete([]byte("keep-key")))
	require.NoError(t, manager.RestoreBackup(ctx, backup.ID, &RestoreOptions{VerifyChecksum: true}))
	val, err := memStorage.Get([]byte("keep-key"))
	require.NoError(t, err)
	assert.Equal(t, []byte("keep-value"), val)
}

func TestDeleteBackup_MissingMetadataStillDeletesData(t *testing.T) {
	ctx := context.Background()
	backend := &metadataDeleteFailStorage{MockStorage: NewMockStorage()}
	manager, _ := newDeleteTestManager(t, backend)

	backup, err := manager.CreateBackup(ctx, BackupTypeFull)
	require.NoError(t, err)

	require.NoError(t, backend.MockStorage.DeleteWithContext(ctx, manager.metadataKey(backup.ID)))
	require.NoError(t, manager.DeleteBackup(ctx, backup.ID))

	_, err = backend.GetWithContext(ctx, manager.dataKey(backup.ID))
	assert.Error(t, err, "backup data is deleted once the metadata is gone")
}
