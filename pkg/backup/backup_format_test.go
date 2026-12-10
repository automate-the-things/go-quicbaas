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
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/logger"
	"github.com/jeremyhahn/go-quicbaas/pkg/storage/memory"
)

const formatSecretValue = "format-secret-value-7f3a"

func formatTestKey() []byte {
	key := make([]byte, 32)
	for i := range key {
		key[i] = byte(i + 90)
	}
	return key
}

func newFormatTestManager(t *testing.T, backend string, encryption EncryptionType) (*BackupManager, *mockStorage) {
	t.Helper()

	memStorage := &mockStorage{MemoryStorage: memory.New(nil)}
	require.NoError(t, memStorage.Set([]byte("format-secret-key"), []byte(formatSecretValue)))

	log, err := logger.New(logger.LogConfig{
		Level:  "error",
		Format: "json",
		Output: "stdout",
	})
	require.NoError(t, err)

	config := &Config{
		StorageBackend:     backend,
		DefaultCompression: CompressionNone,
		DefaultEncryption:  encryption,
		WorkDir:            t.TempDir(),
		Timeout:            5 * time.Minute,
		StorageConfig: map[string]string{
			"path": t.TempDir(),
		},
	}
	if encryption != EncryptionNone {
		config.EncryptionKey = formatTestKey()
	}

	manager, err := NewBackupManager(config, memStorage, &mockRaftNode{shardCount: 1}, log)
	require.NoError(t, err)
	t.Cleanup(func() { _ = manager.Close() })

	return manager, memStorage
}

func readStoredMetadata(t *testing.T, m *BackupManager, id string) []byte {
	t.Helper()

	reader, err := m.backend.GetWithContext(context.Background(), m.metadataKey(id))
	require.NoError(t, err)
	raw, err := io.ReadAll(reader)
	require.NoError(t, err)
	require.NoError(t, reader.Close())
	return raw
}

func assertMetadataHoldsNoPayload(t *testing.T, metadata []byte, b *Backup, key []byte) {
	t.Helper()

	text := string(metadata)
	assert.NotContains(t, text, formatSecretValue)
	assert.NotContains(t, text, base64.StdEncoding.EncodeToString([]byte(formatSecretValue)))
	for _, shard := range b.Shards {
		if shard == nil || len(shard.Data) == 0 {
			continue
		}
		assert.NotContains(t, text, base64.StdEncoding.EncodeToString(shard.Data))
		assert.NotContains(t, text, string(shard.Data))
	}
	if key != nil {
		assert.NotContains(t, text, string(key))
		assert.NotContains(t, text, base64.StdEncoding.EncodeToString(key))
		assert.NotContains(t, text, hex.EncodeToString(key))
	}
	assert.NotContains(t, text, "\"data\"")

	var stored Backup
	require.NoError(t, json.Unmarshal(metadata, &stored))
	require.Len(t, stored.Shards, len(b.Shards))
	for id, shard := range stored.Shards {
		want := b.Shards[id]
		require.NotNil(t, want)
		require.NotNil(t, shard)
		assert.Empty(t, shard.Data)
		assert.Equal(t, want.ShardID, shard.ShardID)
		assert.Equal(t, want.Checksum, shard.Checksum)
		assert.Equal(t, want.Size, shard.Size)
	}
}

func TestBackupFormat_StoredMetadataHoldsNoPayload(t *testing.T) {
	tests := []struct {
		name       string
		backend    string
		encryption EncryptionType
	}{
		{name: "mock", backend: "mock", encryption: EncryptionNone},
		{name: "mock+aes", backend: "mock", encryption: EncryptionAES256GCM},
		{name: "local", backend: "local", encryption: EncryptionNone},
		{name: "local+aes", backend: "local", encryption: EncryptionAES256GCM},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := context.Background()
			manager, memStorage := newFormatTestManager(t, tt.backend, tt.encryption)

			backup, err := manager.CreateBackup(ctx, BackupTypeFull)
			require.NoError(t, err)
			require.NotEmpty(t, backup.Shards)

			hasData := false
			for _, shard := range backup.Shards {
				if shard != nil && len(shard.Data) > 0 {
					hasData = true
				}
			}
			require.True(t, hasData, "the returned backup keeps its shard data")

			var key []byte
			if tt.encryption != EncryptionNone {
				key = formatTestKey()
			}
			assertMetadataHoldsNoPayload(t, readStoredMetadata(t, manager, backup.ID), backup, key)

			// Restore reads the data object, not metadata.
			require.NoError(t, memStorage.Delete([]byte("format-secret-key")))
			require.NoError(t, manager.RestoreBackup(ctx, backup.ID, &RestoreOptions{VerifyChecksum: true}))
			value, err := memStorage.Get([]byte("format-secret-key"))
			require.NoError(t, err)
			assert.Equal(t, formatSecretValue, string(value))
		})
	}
}

func formatTestBackup() *Backup {
	return &Backup{
		ID: "backup-" + uuid.New().String(),
		Shards: map[uint64]*ShardSnapshot{
			1: {
				ShardID:  1,
				Index:    7,
				Term:     2,
				Data:     []byte(formatSecretValue),
				Checksum: "sum",
				Size:     int64(len(formatSecretValue)),
			},
		},
	}
}

func TestUploadBackup_MetadataCarriesNoShardData(t *testing.T) {
	ctx := context.Background()
	manager, _, mockBackend := setupTestBackupManager(t)

	b := formatTestBackup()
	require.NoError(t, manager.uploadBackup(ctx, b, bytes.NewReader([]byte("data"))))

	reader, err := mockBackend.Get(manager.metadataKey(b.ID))
	require.NoError(t, err)
	metadata, err := io.ReadAll(reader)
	require.NoError(t, err)
	require.NoError(t, reader.Close())

	assertMetadataHoldsNoPayload(t, metadata, b, nil)
	assert.Equal(t, []byte(formatSecretValue), b.Shards[1].Data)
}

func TestLocalStorage_MetadataCarriesNoShardData(t *testing.T) {
	ctx := context.Background()
	base := filepath.Join(t.TempDir(), "backups")
	store, err := NewLocalStorage(base)
	require.NoError(t, err)

	b := formatTestBackup()
	require.NoError(t, store.Upload(ctx, b, bytes.NewReader([]byte("data"))))

	metadata, err := os.ReadFile(filepath.Join(base, b.ID, "metadata.json"))
	require.NoError(t, err)

	assertMetadataHoldsNoPayload(t, metadata, b, nil)
	assert.Equal(t, []byte(formatSecretValue), b.Shards[1].Data)
}

func putStoredMetadata(t *testing.T, m *BackupManager, id string, raw []byte) {
	t.Helper()
	require.NoError(t, m.backend.PutWithContext(context.Background(), m.metadataKey(id), bytes.NewReader(raw)))
}

func TestRestoreBackup_RefusesEarlierBackupFormat(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(t *testing.T, b *Backup, current []byte) []byte
	}{
		{
			name: "shard data in metadata",
			mutate: func(t *testing.T, b *Backup, _ []byte) []byte {
				raw, err := json.Marshal(b)
				require.NoError(t, err)
				return raw
			},
		},
		{
			name: "key field in metadata",
			mutate: func(t *testing.T, _ *Backup, current []byte) []byte {
				var fields map[string]any
				require.NoError(t, json.Unmarshal(current, &fields))
				fields["encryption_key"] = base64.StdEncoding.EncodeToString(formatTestKey())
				raw, err := json.Marshal(fields)
				require.NoError(t, err)
				return raw
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := context.Background()
			manager, memStorage := newFormatTestManager(t, "mock", EncryptionNone)

			backup, err := manager.CreateBackup(ctx, BackupTypeFull)
			require.NoError(t, err)

			current := readStoredMetadata(t, manager, backup.ID)
			putStoredMetadata(t, manager, backup.ID, tt.mutate(t, backup, current))
			require.NoError(t, memStorage.Delete([]byte("format-secret-key")))

			err = manager.RestoreBackup(ctx, backup.ID, &RestoreOptions{VerifyChecksum: true})
			require.Error(t, err)
			var formatErr *UnsupportedBackupFormatError
			require.True(t, errors.As(err, &formatErr))
			assert.Equal(t, backup.ID, formatErr.BackupID)
			assert.Contains(t, err.Error(), "unsupported backup format")

			_, err = memStorage.Get([]byte("format-secret-key"))
			assert.Error(t, err, "nothing was restored")

			result, err := manager.VerifyBackup(ctx, backup.ID)
			require.NoError(t, err)
			assert.False(t, result.Valid)
			require.NotEmpty(t, result.Errors)
			assert.Contains(t, result.Errors[0], "unsupported backup format")
		})
	}
}

func TestRestoreBackup_AcceptsCurrentBackupFormat(t *testing.T) {
	tests := []struct {
		name   string
		stored func(t *testing.T, b *Backup, current []byte) []byte
	}{
		{
			name: "stored metadata unchanged",
			stored: func(_ *testing.T, _ *Backup, current []byte) []byte {
				return current
			},
		},
		{
			name: "metadata re-marshalled from the metadata-only copy",
			stored: func(t *testing.T, b *Backup, _ []byte) []byte {
				raw, err := json.Marshal(backupMetadataOnly(b))
				require.NoError(t, err)
				return raw
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := context.Background()
			manager, memStorage := newFormatTestManager(t, "mock", EncryptionNone)

			backup, err := manager.CreateBackup(ctx, BackupTypeFull)
			require.NoError(t, err)

			current := readStoredMetadata(t, manager, backup.ID)
			putStoredMetadata(t, manager, backup.ID, tt.stored(t, backup, current))
			require.NoError(t, memStorage.Delete([]byte("format-secret-key")))

			require.NoError(t, manager.RestoreBackup(ctx, backup.ID, &RestoreOptions{VerifyChecksum: true}))
			value, err := memStorage.Get([]byte("format-secret-key"))
			require.NoError(t, err)
			assert.Equal(t, formatSecretValue, string(value))
		})
	}
}

func TestCheckStoredMetadataFormat(t *testing.T) {
	tests := []struct {
		name       string
		raw        string
		wantErr    bool
		wantReason string
		wantCause  bool
	}{
		{
			name: "current format",
			raw:  `{"id":"b","shards":{"1":{"shard_id":1,"checksum":"c","size":0}}}`,
		},
		{
			name: "null data",
			raw:  `{"id":"b","shards":{"1":{"shard_id":1,"data":null,"checksum":"c","size":0}}}`,
		},
		{
			name: "empty data",
			raw:  `{"id":"b","shards":{"1":{"shard_id":1,"data":"","checksum":"c","size":0}}}`,
		},
		{
			name:       "shard data",
			raw:        `{"id":"b","shards":{"1":{"shard_id":1,"data":"c2VjcmV0","checksum":"c","size":0}}}`,
			wantErr:    true,
			wantReason: "metadata carries shard data",
		},
		{
			name:       "key field",
			raw:        `{"id":"b","encryption_key":"x"}`,
			wantErr:    true,
			wantReason: "metadata has a field the backup format does not define",
			wantCause:  true,
		},
		{
			name:       "undefined metadata field",
			raw:        `{"id":"b","metadata":{"key":"x"}}`,
			wantErr:    true,
			wantReason: "metadata has a field the backup format does not define",
			wantCause:  true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := checkStoredMetadataFormat("b", []byte(tt.raw))
			if !tt.wantErr {
				assert.NoError(t, err)
				return
			}
			var formatErr *UnsupportedBackupFormatError
			require.True(t, errors.As(err, &formatErr))
			assert.Equal(t, "b", formatErr.BackupID)
			assert.Equal(t, tt.wantReason, formatErr.Reason)
			if tt.wantCause {
				assert.Error(t, formatErr.Cause)
			}
		})
	}
}
