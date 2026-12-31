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
	"errors"
	"testing"

	"github.com/stretchr/testify/require"
)

// failingCompareDeleteKV fails the compare-and-delete of one key, as a
// prune interrupted between two of its record deletes.
type failingCompareDeleteKV struct {
	*inMemKV
	failKey string
}

var errPruneDeleteInjected = errors.New("injected prune delete failure")

func (f *failingCompareDeleteKV) CompareAndDelete(ctx context.Context, key string, expected []byte) (bool, error) {
	if key == f.failKey {
		return false, errPruneDeleteInjected
	}
	return f.inMemKV.CompareAndDelete(ctx, key, expected)
}

// An ordinary PruneVersions (the MaxVersions prune) publishes its floor
// before it reclaims a record: interrupted after deleting version 3 and
// before deleting the stranded reservation at version 2, it leaves version
// 2 unreadable, unlisted and no rollback target, though the chain from the
// pointer now ends at the missing version 3.
func TestKVBackend_InterruptedPruneNeverExposesAStrandedReservation(t *testing.T) {
	ctx := context.Background()
	const path = "app/pruned"
	base := newInMemKV()
	kv := &failingCompareDeleteKV{inMemKV: base}
	b := NewKVBackend(kv)

	require.NoError(t, b.Store(ctx, path, map[string][]byte{"k": []byte("v1")}, nil))
	pointerAtOne := mustRawGet(t, base, currentKey(path))
	// The losing writer: version 2 replaced version 1 but its pointer
	// never published, so its record is stranded.
	require.NoError(t, b.Store(ctx, path, map[string][]byte{"k": []byte("loser")}, nil))
	require.NoError(t, base.Put(ctx, currentKey(path), pointerAtOne))
	// Version 3 replaces version 1, and version 4 replaces version 3.
	require.NoError(t, b.Store(ctx, path, map[string][]byte{"k": []byte("v3")}, nil))
	require.NoError(t, b.Store(ctx, path, map[string][]byte{"k": []byte("v4")}, nil))

	kv.failKey = versionKey(path, 2)
	_, err := b.PruneVersions(ctx, path, 1)
	require.ErrorIs(t, err, errPruneDeleteInjected)

	_, _, err = b.GetVersion(ctx, path, 2)
	require.ErrorIs(t, err, ErrVersionNotFound, "the interrupted prune exposed the losing writer's version")
	versions, err := b.ListVersions(ctx, path)
	require.NoError(t, err)
	for _, v := range versions {
		require.NotEqual(t, 2, v.Version, "the interrupted prune listed the losing writer's version")
	}
	require.Error(t, b.Rollback(ctx, path, 2), "the interrupted prune left the losing writer's version a rollback target")
	data, _, err := b.Get(ctx, path)
	require.NoError(t, err)
	require.Equal(t, []byte("v4"), data["k"])
}

// pruneDuringScanKV runs a prune, once, when a version-history scan of path
// begins: the prune then lands between a reader's pointer load and its scan.
type pruneDuringScanKV struct {
	*failingCompareDeleteKV
	prefix string
	prune  func()
}

func (p *pruneDuringScanKV) Scan(ctx context.Context, prefix string, fn func(key string, value []byte) error) error {
	if prefix == p.prefix && p.prune != nil {
		prune := p.prune
		p.prune = nil
		prune()
	}
	return p.failingCompareDeleteKV.Scan(ctx, prefix, fn)
}

// A version read whose pointer a concurrent prune moves between the load
// and the history scan answers from the moved pointer: the prune reclaimed
// version 3, which was the only evidence that version 2 is a stranded
// reservation, so the read must not judge version 2 by the floor it loaded
// before the prune.
func TestKVBackend_VersionReadRevalidatesThePointerAfterAConcurrentPrune(t *testing.T) {
	reads := map[string]func(t *testing.T, b *KVBackend, path string){
		"GetVersion": func(t *testing.T, b *KVBackend, path string) {
			_, _, err := b.GetVersion(context.Background(), path, 2)
			require.ErrorIs(t, err, ErrVersionNotFound, "a read raced by a prune exposed the losing writer's version")
		},
		"ListVersions": func(t *testing.T, b *KVBackend, path string) {
			versions, err := b.ListVersions(context.Background(), path)
			require.NoError(t, err)
			for _, v := range versions {
				require.NotEqual(t, 2, v.Version, "a listing raced by a prune listed the losing writer's version")
			}
		},
	}
	for name, read := range reads {
		t.Run(name, func(t *testing.T) { versionReadRacedByPrune(t, read) })
	}
}

func versionReadRacedByPrune(t *testing.T, read func(t *testing.T, b *KVBackend, path string)) {
	ctx := context.Background()
	const path = "app/pruned-concurrently"
	base := newInMemKV()
	kv := &pruneDuringScanKV{failingCompareDeleteKV: &failingCompareDeleteKV{inMemKV: base}, prefix: kvBackendKeyPrefix + path + "/v/"}
	b := NewKVBackend(kv)

	require.NoError(t, b.Store(ctx, path, map[string][]byte{"k": []byte("v1")}, nil))
	pointerAtOne := mustRawGet(t, base, currentKey(path))
	require.NoError(t, b.Store(ctx, path, map[string][]byte{"k": []byte("loser")}, nil))
	require.NoError(t, base.Put(ctx, currentKey(path), pointerAtOne))
	require.NoError(t, b.Store(ctx, path, map[string][]byte{"k": []byte("v3")}, nil))
	require.NoError(t, b.Store(ctx, path, map[string][]byte{"k": []byte("v4")}, nil))

	pruner := NewKVBackend(kv)
	kv.prune = func() {
		kv.failKey = versionKey(path, 2)
		_, err := pruner.PruneVersions(ctx, path, 1)
		require.ErrorIs(t, err, errPruneDeleteInjected)
		kv.failKey = ""
	}
	read(t, b, path)
	require.Nil(t, kv.prune, "the prune did not run during the read's scan")
}
