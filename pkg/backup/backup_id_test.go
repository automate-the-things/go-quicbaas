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
	"errors"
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
