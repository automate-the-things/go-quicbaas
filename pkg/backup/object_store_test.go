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
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	dberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/logger"
	"github.com/jeremyhahn/go-quicbaas/pkg/objectstore"
	"github.com/jeremyhahn/go-quicbaas/pkg/storage/memory"
)

func newLocalObjectStore(t *testing.T) ObjectStore {
	t.Helper()
	store, err := NewStorageBackend(&Config{
		StorageBackend: "local",
		StorageConfig:  map[string]string{"path": t.TempDir()},
	})
	require.NoError(t, err)
	require.IsType(t, &objectstore.QrdbStore{}, store)
	t.Cleanup(func() { _ = store.(io.Closer).Close() })
	return store
}

func readAllAndClose(t *testing.T, rc io.ReadCloser) []byte {
	t.Helper()
	defer rc.Close()
	b, err := io.ReadAll(rc)
	require.NoError(t, err)
	return b
}

func TestQRDBObjectStore_RoundTrip(t *testing.T) {
	store := newLocalObjectStore(t)
	ctx := context.Background()

	data := []byte("backup payload")
	meta := []byte(`{"id":"b1"}`)
	require.NoError(t, store.PutWithContext(ctx, "backups/b1/data", bytes.NewReader(data)))
	require.NoError(t, store.PutWithContext(ctx, "backups/b1/metadata.json", bytes.NewReader(meta)))

	rc, err := store.GetWithContext(ctx, "backups/b1/data")
	require.NoError(t, err)
	assert.Equal(t, data, readAllAndClose(t, rc))

	rc, err = store.GetWithContext(ctx, "backups/b1/metadata.json")
	require.NoError(t, err)
	assert.Equal(t, meta, readAllAndClose(t, rc))

	keys, err := store.ListWithContext(ctx, "backups/")
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{"backups/b1/data", "backups/b1/metadata.json"}, keys)

	require.NoError(t, store.DeleteWithContext(ctx, "backups/b1/data"))
	require.NoError(t, store.DeleteWithContext(ctx, "backups/b1/metadata.json"))

	_, err = store.GetWithContext(ctx, "backups/b1/data")
	assert.Error(t, err)
	_, err = store.GetWithContext(ctx, "backups/b1/metadata.json")
	assert.Error(t, err)
}

func TestQRDBObjectStore_GetMissing(t *testing.T) {
	store := newLocalObjectStore(t)

	rc, err := store.GetWithContext(context.Background(), "backups/missing/data")
	require.Error(t, err)
	assert.Nil(t, rc)
	assert.True(t, dberrors.IsNotFound(err), "want not-found, got %v", err)
}

func TestQRDBObjectStore_CanceledContext(t *testing.T) {
	store := newLocalObjectStore(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	assert.ErrorIs(t, store.PutWithContext(ctx, "k", bytes.NewReader([]byte("v"))), context.Canceled)
	_, err := store.GetWithContext(ctx, "k")
	assert.ErrorIs(t, err, context.Canceled)
	assert.ErrorIs(t, store.DeleteWithContext(ctx, "k"), context.Canceled)
	_, err = store.ListWithContext(ctx, "")
	assert.ErrorIs(t, err, context.Canceled)
}

// cancelOnRead cancels its context on the first Read, as a caller canceled
// while Put is still consuming its input.
type cancelOnRead struct {
	r      io.Reader
	cancel context.CancelFunc
}

func (c *cancelOnRead) Read(p []byte) (int, error) {
	c.cancel()
	return c.r.Read(p)
}

// TestQRDBObjectStore_PutCanceledDuringReadWritesNothing checks that a caller
// canceled while Put reads its input gets the cancellation and that no object
// is written.
func TestQRDBObjectStore_PutCanceledDuringReadWritesNothing(t *testing.T) {
	store := newLocalObjectStore(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	err := store.PutWithContext(ctx, "backups/c/data", &cancelOnRead{r: bytes.NewReader([]byte("payload")), cancel: cancel})
	assert.ErrorIs(t, err, context.Canceled)

	_, err = store.GetWithContext(context.Background(), "backups/c/data")
	assert.True(t, dberrors.IsNotFound(err), "a canceled put wrote its object: %v", err)
}

// Backups written by the earlier go-objstore backend stay readable: the
// go-qrdb object store uses the same provider, settings and object keys.
// testdata/legacy-local is the layout go-objstore's local backend wrote: the
// object at <path>/<key> and its metadata sidecar at
// <path>/<key>.metadata.json, which List must skip.
// qrdbWritesFormatMarker reports whether the pinned go-qrdb object-storage
// engine writes the v2 layout: it opens a fresh local store, puts one object
// and looks for the format marker on disk.
func qrdbWritesFormatMarker(t *testing.T) bool {
	t.Helper()
	dir := t.TempDir()
	store, err := NewStorageBackend(&Config{
		StorageBackend: "local",
		StorageConfig:  map[string]string{"path": dir},
	})
	require.NoError(t, err)
	require.NoError(t, store.PutWithContext(context.Background(), "probe", bytes.NewReader([]byte("p"))))
	require.NoError(t, store.(io.Closer).Close())
	_, statErr := os.Stat(filepath.Join(dir, qrdbObjstoreFormatMarker))
	if statErr != nil && !os.IsNotExist(statErr) {
		require.NoError(t, statErr, "stat the format marker")
	}
	return statErr == nil
}

// TestQRDBObjectStore_RefusesStoreWrittenByGoObjstore opens a store in the
// layout the earlier go-objstore local backend wrote (<path>/<key> plus a
// .metadata.json sidecar). go-qrdb's v2 engine refuses it, naming the missing
// format marker and saying there is no migration, and returns no store;
// go-quicbaas keeps no compatibility reader of its own (SPEC row
// backup-store-format).

func TestQRDBObjectStore_RefusesStoreWrittenByGoObjstore(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.CopyFS(dir, os.DirFS("testdata/legacy-local")))

	store, err := NewStorageBackend(&Config{
		StorageBackend: "local",
		StorageConfig:  map[string]string{"path": dir},
	})

	if !qrdbWritesFormatMarker(t) {
		// The pinned go-qrdb still writes the legacy layout (the v0.58.7 bump
		// is held under #1389): the store it opens is the one it wrote.
		require.NoError(t, err)
		t.Cleanup(func() { _ = store.(io.Closer).Close() })
		rc, getErr := store.GetWithContext(context.Background(), "backups/x/data")
		require.NoError(t, getErr)
		assert.Equal(t, []byte("written by go-objstore"), readAllAndClose(t, rc))
		return
	}

	require.Error(t, err, "a go-objstore layout store must be refused")
	assert.Nil(t, store, "no store is returned when the open is refused")
	assert.Contains(t, err.Error(), qrdbObjstoreFormatMarker)
	assert.Contains(t, err.Error(), "no migration")
}

func TestBackupManager_LocalBackendThroughQRDB(t *testing.T) {
	memStorage := &mockStorage{
		MemoryStorage: memory.New(nil),
	}
	require.NoError(t, memStorage.Set([]byte("key1"), []byte("value1")))
	require.NoError(t, memStorage.Set([]byte("key2"), []byte("value2")))

	log, err := logger.New(logger.LogConfig{
		Level:  "debug",
		Format: "json",
		Output: "stdout",
	})
	require.NoError(t, err)

	config := &Config{
		StorageBackend:     "local",
		DefaultCompression: CompressionNone,
		DefaultEncryption:  EncryptionNone,
		WorkDir:            t.TempDir(),
		Timeout:            5 * time.Minute,
		StorageConfig: map[string]string{
			"path": t.TempDir(),
		},
	}

	manager, err := NewBackupManager(config, memStorage, &mockRaftNode{shardCount: 1}, log)
	require.NoError(t, err)
	require.IsType(t, &objectstore.QrdbStore{}, manager.backend)
	t.Cleanup(func() { _ = manager.backend.(io.Closer).Close() })

	ctx := context.Background()
	backup, err := manager.CreateBackup(ctx, BackupTypeFull)
	require.NoError(t, err)

	list, err := manager.ListBackups(ctx, 0)
	require.NoError(t, err)
	ids := make([]string, 0, len(list.Backups))
	for _, b := range list.Backups {
		ids = append(ids, b.ID)
	}
	assert.Contains(t, ids, backup.ID)

	require.NoError(t, memStorage.Delete([]byte("key1")))
	require.NoError(t, memStorage.Delete([]byte("key2")))

	require.NoError(t, manager.RestoreBackup(ctx, backup.ID, &RestoreOptions{VerifyChecksum: true}))
	value, err := memStorage.Get([]byte("key1"))
	require.NoError(t, err)
	assert.Equal(t, []byte("value1"), value)
	value, err = memStorage.Get([]byte("key2"))
	require.NoError(t, err)
	assert.Equal(t, []byte("value2"), value)

	require.NoError(t, manager.DeleteBackup(ctx, backup.ID))
	list, err = manager.ListBackups(ctx, 0)
	require.NoError(t, err)
	for _, b := range list.Backups {
		assert.NotEqual(t, backup.ID, b.ID)
	}
}
