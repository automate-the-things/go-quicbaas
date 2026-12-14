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

package file

import (
	"context"
	"fmt"
	"path/filepath"
	"sync"
	"testing"

	xkmssdk "github.com/jeremyhahn/go-xkms/sdk/go"
	"github.com/stretchr/testify/require"
)

// TestStore_ListDuringConcurrentWrites lists the store while writers put
// records into the directories the walk reads; no listing may fail on a temp
// file a writer renamed away (#3462).
func TestStore_ListDuringConcurrentWrites(t *testing.T) {
	const writers, puts, lists = 8, 40, 200

	ctx := context.Background()
	dir := filepath.Join(t.TempDir(), "keys")
	writeStore, err := New(dir)
	require.NoError(t, err)
	listStore, err := New(dir) // a second Store over the same directory shares its lock
	require.NoError(t, err)

	var wg sync.WaitGroup
	for w := 0; w < writers; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			for i := 0; i < puts; i++ {
				_ = writeStore.Put(ctx, fmt.Sprintf("keys/rec-%d/%d", w, i), []byte("v"))
			}
		}(w)
	}

	listErrs := make(chan error, lists)
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < lists; i++ {
			if _, err := listStore.List(ctx, "keys/"); err != nil {
				listErrs <- err
				return
			}
		}
	}()
	wg.Wait()
	close(listErrs)
	for err := range listErrs {
		require.NoError(t, err)
	}

	keys, err := listStore.List(ctx, "keys/")
	require.NoError(t, err)
	require.Len(t, keys, writers*puts)
}

// TestStore_ScanCallbackMayWrite scans the store while the callback writes
// and deletes in it: Scan holds no lock while it calls fn, and skips a key
// deleted after the listing.
func TestStore_ScanCallbackMayWrite(t *testing.T) {
	ctx := context.Background()
	store, err := New(filepath.Join(t.TempDir(), "keys"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = store.Close() })

	for _, k := range []string{"a/1", "a/2", "a/3"} {
		require.NoError(t, store.Put(ctx, k, []byte(k)))
	}

	seen := map[string]string{}
	err = store.Scan(ctx, "a/", func(key string, value []byte) error {
		seen[key] = string(value)
		if key == "a/1" {
			require.NoError(t, store.Delete(ctx, "a/2"))
			require.NoError(t, store.Put(ctx, "b/1", []byte("x")))
		}
		return nil
	})
	require.NoError(t, err)
	require.Equal(t, map[string]string{"a/1": "a/1", "a/3": "a/3"}, seen)

	stop := fmt.Errorf("stop")
	err = store.Scan(ctx, "", func(string, []byte) error { return stop })
	require.ErrorIs(t, err, stop)
}

// TestStore_GuardedWrites passes the guarded verbs through to go-xkms.
func TestStore_GuardedWrites(t *testing.T) {
	ctx := context.Background()
	backend, err := New(filepath.Join(t.TempDir(), "keys"))
	require.NoError(t, err)
	store := backend.(*Store)

	ok, err := store.PutIfAbsent(ctx, "k", []byte("1"))
	require.NoError(t, err)
	require.True(t, ok)
	ok, err = store.PutIfAbsent(ctx, "k", []byte("2"))
	require.NoError(t, err)
	require.False(t, ok)

	swapped, _, err := store.CompareAndSwap(ctx, "k", []byte("1"), []byte("3"))
	require.NoError(t, err)
	require.True(t, swapped)

	ok, err = store.PutIfAllAbsent(ctx, "f", []byte("1"), "k")
	require.NoError(t, err)
	require.False(t, ok, "fence k is stored")

	deleted, err := store.CompareAndDelete(ctx, "k", []byte("3"))
	require.NoError(t, err)
	require.True(t, deleted)

	exists, err := store.Exists(ctx, "k")
	require.NoError(t, err)
	require.False(t, exists)
	_, err = store.Get(ctx, "k")
	require.ErrorIs(t, err, xkmssdk.ErrStorageNotFound)
}
