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

package secrets

import (
	"context"
	"fmt"
	"strconv"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// readCurrent returns path's current record as a conditional caller read it.
func currentRecord(t *testing.T, b Backend, path string) ReadVersion {
	t.Helper()
	data, meta, err := b.Get(context.Background(), path)
	require.NoError(t, err)
	v, err := strconv.Atoi(meta["version"])
	require.NoError(t, err)
	return ReadVersion{Version: v, Data: data, Metadata: meta}
}

// listedVersions is every version number ListVersions reports.
func listedVersions(t *testing.T, b Backend, path string) []int {
	t.Helper()
	versions, err := b.ListVersions(context.Background(), path)
	require.NoError(t, err)
	out := make([]int, 0, len(versions))
	for _, v := range versions {
		out = append(out, v.Version)
	}
	return out
}

// TestPruneVersionsIfCurrent_RefusesANewerWrite: a prune computed from the
// record its caller wrote is refused once another write (a policy that keeps
// more versions) has landed, on every backend, and removes nothing.
func TestPruneVersionsIfCurrent_RefusesANewerWrite(t *testing.T) {
	t.Parallel()
	for name, b := range pruneBackends(t) {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			const path = "app/guarded"
			for i := 1; i <= 4; i++ {
				_, err := b.StoreVersion(ctx, path, map[string][]byte{"k": []byte(fmt.Sprintf("v%d", i))}, nil)
				require.NoError(t, err)
			}
			written := currentRecord(t, b, path)
			before := listedVersions(t, b, path)

			// Another node's policy change lands between the write and the prune.
			_, err := b.StoreVersionIfCurrent(ctx, path, written, written.Data, map[string]string{"rotation_retain_versions": "10"})
			require.NoError(t, err)

			pruner, ok := b.(ConditionalVersionPruner)
			require.True(t, ok)
			removed, err := pruner.PruneVersionsIfCurrent(ctx, path, written, 1)
			require.ErrorIs(t, err, ErrWriteConflict)
			assert.Zero(t, removed)
			assert.Equal(t, append(before, written.Version+1), listedVersions(t, b, path),
				"the newer write's history is untouched")

			// Pruning over the record that is current does prune.
			current := currentRecord(t, b, path)
			removed, err = pruner.PruneVersionsIfCurrent(ctx, path, current, 1)
			require.NoError(t, err)
			assert.Positive(t, removed)
		})
	}
}

// TestKVBackend_GuardedPruneLosesToAWriteBetweenCheckAndClaim: node B's
// policy change lands after node A's prune has checked the pointer but
// before it claims the doomed versions. A's claim is a compare-and-swap of
// the pointer it checked, so it fails and A removes nothing.
func TestKVBackend_GuardedPruneLosesToAWriteBetweenCheckAndClaim(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	store := &pruneHookKV{inMemKV: newInMemKV()}
	nodeA, nodeB := NewKVBackend(store), NewKVBackend(store)
	nodeA.writeLocks = new([32]sync.Mutex)
	nodeB.writeLocks = new([32]sync.Mutex)
	const path = "nodes/claim"
	for i := 1; i <= 4; i++ {
		_, err := nodeA.StoreVersion(ctx, path, map[string][]byte{"k": []byte(fmt.Sprintf("v%d", i))}, nil)
		require.NoError(t, err)
	}
	written := currentRecord(t, nodeA, path)

	store.onCompareAndSwapKey = currentKey(path)
	store.onCompareAndSwap = func() {
		_, err := nodeB.StoreVersionIfCurrent(ctx, path, written, written.Data, map[string]string{"rotation_retain_versions": "10"})
		require.NoError(t, err)
	}
	removed, err := nodeA.PruneVersionsIfCurrent(ctx, path, written, 1)
	require.ErrorIs(t, err, ErrWriteConflict)
	assert.Zero(t, removed)
	assert.Equal(t, []int{1, 2, 3, 4, 5}, listedVersions(t, nodeB, path))
	for v := 1; v <= 5; v++ {
		_, _, err := nodeB.GetVersion(ctx, path, v)
		require.NoError(t, err, "version %d is still readable", v)
	}
}


// TestEncryptedBackend_GuardedPruneLosesToAWriteBeforeItsSwap: another
// instance on the same store writes after this prune checked the record but
// before its compare-and-swap. The swap fails, and the conditional prune
// reports ErrWriteConflict, not a satisfied retention, and removes nothing.
func TestEncryptedBackend_GuardedPruneLosesToAWriteBeforeItsSwap(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	store := newGuardedMockKV()
	enc := newTestMockSecretsEncryptor()
	nodeA := newGuardedEncryptedBackend(t, store, enc)
	nodeB := newGuardedEncryptedBackend(t, store, enc)
	const path = "nodes/encrypted-claim"
	for i := 1; i <= 4; i++ {
		_, err := nodeA.StoreVersion(ctx, path, map[string][]byte{"k": []byte(fmt.Sprintf("v%d", i))}, nil)
		require.NoError(t, err)
	}
	written := currentRecord(t, nodeA, path)

	store.onCAS = func() {
		_, err := nodeB.StoreVersionIfCurrent(ctx, path, written, written.Data, map[string]string{"rotation_retain_versions": "10"})
		require.NoError(t, err)
	}
	removed, err := nodeA.PruneVersionsIfCurrent(ctx, path, written, 1)
	require.ErrorIs(t, err, ErrWriteConflict, "a lost conditional prune is a conflict")
	assert.Zero(t, removed)
	assert.Equal(t, []int{1, 2, 3, 4, 5}, listedVersions(t, nodeB, path), "the newer write's history is untouched")

	// Pruning over the record that is now current does prune.
	current := currentRecord(t, nodeA, path)
	removed, err = nodeA.PruneVersionsIfCurrent(ctx, path, current, 1)
	require.NoError(t, err)
	assert.Positive(t, removed)
}

// TestKVBackend_GuardedPruneClaimTakesEffectBeforeItsDeletes: once the
// prune's claim lands, the doomed versions read as absent on every node,
// and a write that follows the claim keeps them absent.
func TestKVBackend_GuardedPruneClaimTakesEffectBeforeItsDeletes(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	store := &pruneHookKV{inMemKV: newInMemKV()}
	nodeA, nodeB := NewKVBackend(store), NewKVBackend(store)
	nodeA.writeLocks = new([32]sync.Mutex)
	nodeB.writeLocks = new([32]sync.Mutex)
	const path = "nodes/claimed"
	for i := 1; i <= 4; i++ {
		_, err := nodeA.StoreVersion(ctx, path, map[string][]byte{"k": []byte(fmt.Sprintf("v%d", i))}, nil)
		require.NoError(t, err)
	}
	written := currentRecord(t, nodeA, path)

	store.onCompareAndDelete = func() {
		for _, v := range []int{2, 3} {
			_, _, err := nodeB.GetVersion(ctx, path, v)
			require.ErrorIs(t, err, ErrVersionNotFound, "claimed version %d is absent before its delete", v)
		}
		_, err := nodeB.StoreVersion(ctx, path, map[string][]byte{"k": []byte("v5")}, nil)
		require.NoError(t, err)
	}
	_, err := nodeA.PruneVersionsIfCurrent(ctx, path, written, 1)
	require.NoError(t, err)

	assert.Equal(t, []int{1, 4, 5}, listedVersions(t, nodeB, path),
		"the creation tombstone and the versions at or above the claim remain")
	for _, v := range []int{1, 2, 3} {
		_, _, err := nodeB.GetVersion(ctx, path, v)
		require.ErrorIs(t, err, ErrVersionNotFound, "version %d stays pruned after a later write", v)
	}
	require.ErrorIs(t, nodeB.Rollback(ctx, path, 2), ErrVersionNotFound)
}

// TestKVBackend_ListingOmitsAPendingReservation: node A reserves version 2
// and pauses before publishing its pointer; node B publishes version 3 over
// version 1. While A's record is still stored, the listing and explicit
// version reads show the committed history only: version 2 never became a
// version of the secret.
func TestKVBackend_ListingOmitsAPendingReservation(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	store := &pruneHookKV{inMemKV: newInMemKV()}
	nodeA, nodeB := NewKVBackend(store), NewKVBackend(store)
	nodeA.writeLocks = new([32]sync.Mutex)
	nodeB.writeLocks = new([32]sync.Mutex)
	const path = "nodes/pending-listing"
	require.NoError(t, nodeA.Store(ctx, path, map[string][]byte{"k": []byte("seed")}, nil))

	store.onCompareAndSwapKey = currentKey(path)
	store.onCompareAndSwap = func() {
		v, err := nodeB.StoreVersion(ctx, path, map[string][]byte{"k": []byte("b")}, nil)
		require.NoError(t, err)
		require.Equal(t, 3, v)
		raw, err := store.inMemKV.Get(ctx, versionKey(path, 2))
		require.NoError(t, err)
		require.NotNil(t, raw, "A's reservation is still stored")

		assert.Equal(t, []int{1, 3}, listedVersions(t, nodeB, path))
		_, _, err = nodeB.GetVersion(ctx, path, 2)
		require.ErrorIs(t, err, ErrVersionNotFound)
		require.ErrorIs(t, nodeB.Rollback(ctx, path, 2), ErrVersionNotFound)
	}
	_, err := nodeA.StoreVersion(ctx, path, map[string][]byte{"k": []byte("a")}, nil)
	require.ErrorIs(t, err, ErrWriteConflict)
	assert.Equal(t, []int{1, 3}, listedVersions(t, nodeA, path))
}
