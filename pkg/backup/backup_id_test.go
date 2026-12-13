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
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/logger"
	"github.com/jeremyhahn/go-quicbaas/pkg/storage/memory"
)

func newBackupIDTestLogger(t *testing.T) *logger.Logger {
	t.Helper()
	log, err := logger.New(logger.LogConfig{
		Level:  "error",
		Format: "json",
		Output: "stdout",
	})
	require.NoError(t, err)
	return log
}

func newBackupIDTestConfig(t *testing.T, prefix string) *Config {
	t.Helper()
	cfg := map[string]string{"path": t.TempDir()}
	if prefix != "" {
		cfg["prefix"] = prefix
	}
	return &Config{
		StorageBackend:     "mock",
		DefaultCompression: CompressionNone,
		DefaultEncryption:  EncryptionNone,
		WorkDir:            t.TempDir(),
		Timeout:            5 * time.Minute,
		StorageConfig:      cfg,
	}
}

func newBackupIDTestManager(t *testing.T, prefix string) (*BackupManager, *MockStorage) {
	t.Helper()
	log := newBackupIDTestLogger(t)
	backend := NewMockStorage()
	manager := &BackupManager{
		config:  newBackupIDTestConfig(t, prefix),
		storage: &mockStorage{MemoryStorage: memory.New(nil)},
		raft:    &mockRaftNode{shardCount: 1},
		backend: backend,
		prefix:  prefix,
		logger:  log.WithField("component", "backup-manager"),
		metrics: initBackupMetrics(),
	}
	return manager, backend
}

func TestValidateBackupID(t *testing.T) {
	uuidID := "backup-" + uuid.New().String()
	accepted := []string{
		uuidID,
		"test-backup-001",
		"id",
		"bk.1",
		"a_b",
		"nonexistent",
		strings.Repeat("a", 128),
	}
	for _, id := range accepted {
		assert.NoError(t, ValidateBackupID(id), "ID %q", id)
	}

	refused := []string{
		"",
		".",
		"..",
		"../other",
		"x/../" + uuidID,
		"a/b",
		`a\b`,
		"/abs",
		"trailing/",
		".hidden",
		"a\x00b",
		"%2F",
		strings.Repeat("a", 129),
	}
	for _, id := range refused {
		err := ValidateBackupID(id)
		var invalid *InvalidBackupIDError
		require.Error(t, err, "ID %q", id)
		assert.True(t, errors.As(err, &invalid), "ID %q: %v", id, err)
	}
}

func TestValidateBackupPrefix(t *testing.T) {
	for _, prefix := range []string{"backups", "test-prefix", "qb/backups"} {
		assert.NoError(t, ValidateBackupPrefix(prefix), "prefix %q", prefix)
	}
	refused := []string{"", "/backups", "backups/", "a//b", "..", "../x", "a/../b", `a\b`, "a\x00b"}
	for _, prefix := range refused {
		err := ValidateBackupPrefix(prefix)
		var invalid *InvalidBackupPrefixError
		require.Error(t, err, "prefix %q", prefix)
		assert.True(t, errors.As(err, &invalid), "prefix %q: %v", prefix, err)
	}
}

func TestBackupManager_ValidatesBackupID(t *testing.T) {
	manager, backend := newBackupIDTestManager(t, "backups")
	ctx := context.Background()

	keys := []string{"other/metadata.json", "other/data", "backups/keep/metadata.json", "backups/keep/data"}
	for _, key := range keys {
		require.NoError(t, backend.Put(key, bytes.NewReader([]byte("content"))))
	}

	ids := []string{"..", "../other", "x/../keep", "/abs", `a\b`, "a\x00b", strings.Repeat("a", 129)}
	for _, id := range ids {
		var invalid *InvalidBackupIDError

		err := manager.DeleteBackup(ctx, id)
		require.Error(t, err, "DeleteBackup %q", id)
		assert.True(t, errors.As(err, &invalid), "DeleteBackup %q: %v", id, err)

		_, err = manager.VerifyBackup(ctx, id)
		require.Error(t, err, "VerifyBackup %q", id)
		assert.True(t, errors.As(err, &invalid), "VerifyBackup %q: %v", id, err)

		err = manager.RestoreBackup(ctx, id, nil)
		require.Error(t, err, "RestoreBackup %q", id)
		assert.True(t, errors.As(err, &invalid), "RestoreBackup %q: %v", id, err)
	}

	for _, key := range keys {
		rc, err := backend.Get(key)
		require.NoError(t, err, "key %q must still exist", key)
		require.NoError(t, rc.Close())
	}

	closed, _ := newBackupIDTestManager(t, "backups")
	closed.closed = true
	var closedErr *ManagerClosedError
	assert.True(t, errors.As(closed.DeleteBackup(ctx, ".."), &closedErr))
}

func TestBackupManager_ValidatesListPrefix(t *testing.T) {
	ctx := context.Background()
	for _, prefix := range []string{"../other", "a/../b"} {
		manager, _ := newBackupIDTestManager(t, prefix)
		_, err := manager.ListBackups(ctx, 10)
		var invalid *InvalidBackupPrefixError
		require.Error(t, err, "prefix %q", prefix)
		assert.True(t, errors.As(err, &invalid), "prefix %q: %v", prefix, err)
	}

	config := newBackupIDTestConfig(t, "../x")
	manager, err := NewBackupManager(config, &mockStorage{MemoryStorage: memory.New(nil)}, &mockRaftNode{shardCount: 1}, newBackupIDTestLogger(t))
	require.Error(t, err)
	assert.Nil(t, manager)
	var invalid *InvalidBackupPrefixError
	assert.True(t, errors.As(err, &invalid), "NewBackupManager: %v", err)
}

func TestLocalStorage_ValidatesBackupID(t *testing.T) {
	ctx := context.Background()
	base := filepath.Join(t.TempDir(), "backups")
	sibling := filepath.Join(filepath.Dir(base), "sibling.txt")
	require.NoError(t, os.WriteFile(sibling, []byte("sibling"), 0o600))

	store, err := NewLocalStorage(base)
	require.NoError(t, err)
	require.NoError(t, store.Upload(ctx, &Backup{ID: "keep"}, bytes.NewReader([]byte("data"))))

	ids := []string{"..", "keep/..", "x/../keep", "/abs", `a\b`, "a\x00b", "", strings.Repeat("a", 129)}
	for _, id := range ids {
		var invalid *InvalidBackupIDError

		err := store.Delete(ctx, id)
		require.Error(t, err, "Delete %q", id)
		if id != "" {
			assert.True(t, errors.As(err, &invalid), "Delete %q: %v", id, err)
		}

		_, err = store.Download(ctx, id)
		require.Error(t, err, "Download %q", id)
		assert.True(t, errors.As(err, &invalid), "Download %q: %v", id, err)

		_, err = store.GetMetadata(ctx, id)
		require.Error(t, err, "GetMetadata %q", id)
		assert.True(t, errors.As(err, &invalid), "GetMetadata %q: %v", id, err)
	}

	err = store.Upload(ctx, &Backup{ID: ".."}, bytes.NewReader([]byte("data")))
	var invalid *InvalidBackupIDError
	require.Error(t, err)
	assert.True(t, errors.As(err, &invalid), "Upload: %v", err)

	for _, p := range []string{base, sibling, filepath.Join(base, "keep", "metadata.json")} {
		_, err := os.Stat(p)
		assert.NoError(t, err, "%s must still exist", p)
	}
}

func TestLocalStorage_ConfinesSymlinkedBackupDir(t *testing.T) {
	ctx := context.Background()
	base := filepath.Join(t.TempDir(), "backups")
	store, err := NewLocalStorage(base)
	require.NoError(t, err)

	outside := t.TempDir()
	metaBytes, err := json.Marshal(&Backup{ID: "link"})
	require.NoError(t, err)
	dataBytes := []byte("outside-data")
	require.NoError(t, os.WriteFile(filepath.Join(outside, "metadata.json"), metaBytes, 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(outside, "data"), dataBytes, 0o600))
	require.NoError(t, os.Symlink(outside, filepath.Join(base, "link")))

	var pathErr *BackupPathError

	_, err = store.GetMetadata(ctx, "link")
	require.Error(t, err)
	assert.True(t, errors.As(err, &pathErr), "GetMetadata: %v", err)

	rc, err := store.Download(ctx, "link")
	if rc != nil {
		_ = rc.Close()
	}
	require.Error(t, err)
	assert.True(t, errors.As(err, &pathErr), "Download: %v", err)

	err = store.Delete(ctx, "link")
	require.Error(t, err)
	assert.True(t, errors.As(err, &pathErr), "Delete: %v", err)

	err = store.Upload(ctx, &Backup{ID: "link"}, bytes.NewReader([]byte("new-data")))
	require.Error(t, err)
	assert.True(t, errors.As(err, &pathErr), "Upload: %v", err)

	list, err := store.List(ctx, 0, "")
	require.NoError(t, err)
	for _, b := range list.Backups {
		assert.NotEqual(t, "link", b.ID)
	}

	gotMeta, err := os.ReadFile(filepath.Join(outside, "metadata.json"))
	require.NoError(t, err)
	assert.Equal(t, metaBytes, gotMeta)
	gotData, err := os.ReadFile(filepath.Join(outside, "data"))
	require.NoError(t, err)
	assert.Equal(t, dataBytes, gotData)
}

func TestLocalStorage_RefusesSymlinkedBackupFiles(t *testing.T) {
	ctx := context.Background()
	base := filepath.Join(t.TempDir(), "backups")
	store, err := NewLocalStorage(base)
	require.NoError(t, err)

	outside := t.TempDir()
	metaBytes, err := json.Marshal(&Backup{ID: "files"})
	require.NoError(t, err)
	dataBytes := []byte("outside-data")
	outsideMeta := filepath.Join(outside, "outside-metadata.json")
	outsideData := filepath.Join(outside, "outside-data")
	require.NoError(t, os.WriteFile(outsideMeta, metaBytes, 0o600))
	require.NoError(t, os.WriteFile(outsideData, dataBytes, 0o600))

	dir := filepath.Join(base, "files")
	require.NoError(t, os.MkdirAll(dir, 0o750))
	require.NoError(t, os.Symlink(outsideMeta, filepath.Join(dir, "metadata.json")))
	require.NoError(t, os.Symlink(outsideData, filepath.Join(dir, "data")))

	var pathErr *BackupPathError

	_, err = store.GetMetadata(ctx, "files")
	require.Error(t, err)
	assert.True(t, errors.As(err, &pathErr), "GetMetadata: %v", err)

	rc, err := store.Download(ctx, "files")
	if rc != nil {
		_ = rc.Close()
	}
	require.Error(t, err)
	assert.True(t, errors.As(err, &pathErr), "Download: %v", err)

	err = store.Upload(ctx, &Backup{ID: "files"}, bytes.NewReader([]byte("new-data")))
	require.Error(t, err)
	assert.True(t, errors.As(err, &pathErr), "Upload: %v", err)

	list, err := store.List(ctx, 0, "")
	require.NoError(t, err)
	for _, b := range list.Backups {
		assert.NotEqual(t, "files", b.ID)
	}

	gotMeta, err := os.ReadFile(outsideMeta)
	require.NoError(t, err)
	assert.Equal(t, metaBytes, gotMeta)
	gotData, err := os.ReadFile(outsideData)
	require.NoError(t, err)
	assert.Equal(t, dataBytes, gotData)
}

func TestLocalStorage_RefusesNonRegularMetadata(t *testing.T) {
	ctx := context.Background()
	base := filepath.Join(t.TempDir(), "backups")
	store, err := NewLocalStorage(base)
	require.NoError(t, err)

	require.NoError(t, os.MkdirAll(filepath.Join(base, "dirmeta", "metadata.json"), 0o750))

	_, err = store.GetMetadata(ctx, "dirmeta")
	require.Error(t, err)
	var pathErr *BackupPathError
	assert.True(t, errors.As(err, &pathErr), "GetMetadata: %v", err)
}

const shardPayloadMarker = "shard-payload-marker"

func newShardBackup(id string) *Backup {
	return &Backup{
		ID: id,
		Shards: map[uint64]*ShardSnapshot{
			1: {ShardID: 1, Index: 7, Term: 2, Data: []byte(shardPayloadMarker), Checksum: "sum", Size: int64(len(shardPayloadMarker))},
		},
	}
}

func assertMetadataCarriesNoShardData(t *testing.T, metadata []byte, caller *Backup) {
	t.Helper()
	encoded := base64.StdEncoding.EncodeToString([]byte(shardPayloadMarker))
	assert.NotContains(t, string(metadata), encoded)
	assert.NotContains(t, string(metadata), shardPayloadMarker)

	var stored Backup
	require.NoError(t, json.Unmarshal(metadata, &stored))
	require.NotNil(t, stored.Shards[1])
	assert.Nil(t, stored.Shards[1].Data)
	assert.Equal(t, uint64(1), stored.Shards[1].ShardID)
	assert.Equal(t, uint64(7), stored.Shards[1].Index)
	assert.Equal(t, "sum", stored.Shards[1].Checksum)

	assert.Equal(t, []byte(shardPayloadMarker), caller.Shards[1].Data, "the caller's backup keeps its shard data")
}

func TestUploadBackup_MetadataCarriesNoShardData(t *testing.T) {
	manager, backend := newBackupIDTestManager(t, "backups")
	b := newShardBackup("backup-" + uuid.New().String())

	require.NoError(t, manager.uploadBackup(context.Background(), b, bytes.NewReader([]byte("data"))))

	rc, err := backend.Get(manager.metadataKey(b.ID))
	require.NoError(t, err)
	metadata, err := io.ReadAll(rc)
	require.NoError(t, rc.Close())
	require.NoError(t, err)

	assertMetadataCarriesNoShardData(t, metadata, b)
}

func TestLocalStorage_MetadataCarriesNoShardData(t *testing.T) {
	base := filepath.Join(t.TempDir(), "backups")
	store, err := NewLocalStorage(base)
	require.NoError(t, err)
	b := newShardBackup("backup-" + uuid.New().String())

	require.NoError(t, store.Upload(context.Background(), b, bytes.NewReader([]byte("data"))))

	metadata, err := os.ReadFile(filepath.Join(base, b.ID, "metadata.json"))
	require.NoError(t, err)

	assertMetadataCarriesNoShardData(t, metadata, b)
}
