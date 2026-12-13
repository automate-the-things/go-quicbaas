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

package main

import (
	"context"
	stderrors "errors"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/config"
	"github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/storage"
)

// TestOneDatastore_NoSecondStoreInTheComposition walks every non-test Go
// file of the composition (cmd, pkg, internal, sdk) and finds one store:
// nothing outside QuicBaaS's own store packages imports them, so the only
// datastore any binary composes is the embedded go-qrdb node (#1652).
func TestOneDatastore_NoSecondStoreInTheComposition(t *testing.T) {
	root := filepath.Join("..", "..")
	secondStores := []string{
		"github.com/jeremyhahn/go-quicbaas/pkg/storage/memory",
		"github.com/jeremyhahn/go-quicbaas/pkg/storage/file",
	}
	ownDir := func(rel string) bool {
		for _, imp := range secondStores {
			dir := strings.TrimPrefix(imp, "github.com/jeremyhahn/go-quicbaas/")
			if rel == dir || strings.HasPrefix(rel, dir+"/") {
				return true
			}
		}
		return false
	}

	var offenders []string
	fset := token.NewFileSet()
	for _, top := range []string{"cmd", "pkg", "internal", "sdk"} {
		err := filepath.WalkDir(filepath.Join(root, top), func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				if name := d.Name(); name == "testdata" || name == "node_modules" || name == "vendor" {
					return filepath.SkipDir
				}
				return nil
			}
			if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return nil
			}
			rel, _ := filepath.Rel(root, filepath.Dir(path))
			if ownDir(filepath.ToSlash(rel)) {
				return nil
			}
			f, perr := parser.ParseFile(fset, path, nil, parser.ImportsOnly)
			if perr != nil {
				return perr
			}
			for _, spec := range f.Imports {
				imp, _ := strconv.Unquote(spec.Path.Value)
				for _, store := range secondStores {
					if imp == store {
						offenders = append(offenders, path+" imports "+imp)
					}
				}
			}
			return nil
		})
		require.NoError(t, err)
	}
	assert.Empty(t, offenders, "a store beside the embedded go-qrdb node")
}

func TestCreateStorageFromURL_OpensTheNodeOnly(t *testing.T) {
	store, err := createStorageFromURL("qrdb://app/")
	require.NoError(t, err)
	ns, ok := store.(*nodeStore)
	require.True(t, ok, "qrdb:// is the node store")
	assert.Equal(t, "app/", ns.prefix)

	for _, url := range []string{"memory://", "pebble:///tmp/x", "file:///tmp/x"} {
		_, err := createStorageFromURL(url)
		assert.Error(t, err, url+" would be a second store")
	}
}

func TestCreateStorageFromURL_OpenError(t *testing.T) {
	want := stderrors.New("no node")
	prev := openNodeKV
	openNodeKV = func() (nodeKVService, error) { return nil, want }
	t.Cleanup(func() { openNodeKV = prev })

	_, err := createStorageFromURL("qrdb://")
	assert.ErrorIs(t, err, want)

	openNodeKV = func() (nodeKVService, error) { return nil, nil }
	_, err = createStorageFromURL("qrdb://")
	assert.Error(t, err)
}

func TestNodeStore_KeysLiveOnTheNodeUnderThePrefix(t *testing.T) {
	node := newFakeNodeKV()
	installFakeNode(t, node)

	store, err := openNodeStore("app/")
	require.NoError(t, err)
	defer store.Close()

	require.NoError(t, store.Set([]byte("a"), []byte("1")))
	require.NoError(t, store.SetWithContext(context.Background(), []byte("b"), []byte("2")))
	assert.Equal(t, []byte("1"), node.data["app/a"], "the write reached the node")

	v, err := store.Get([]byte("b"))
	require.NoError(t, err)
	assert.Equal(t, []byte("2"), v)

	_, err = store.Get([]byte("missing"))
	assert.True(t, errors.IsNotFound(err), "missing key is NotFound: %v", err)

	require.NoError(t, store.Delete([]byte("a")))
	_, ok := node.data["app/a"]
	assert.False(t, ok)

	for _, e := range []error{store.Set(nil, nil), store.Delete(nil)} {
		assert.Error(t, e)
	}
	_, err = store.Get(nil)
	assert.Error(t, err)
	assert.NoError(t, store.Compact(nil, nil))
	assert.NoError(t, store.Flush())

	node.getErr = stderrors.New("down")
	_, err = store.Get([]byte("b"))
	assert.ErrorIs(t, err, node.getErr)
}

func TestNodeStore_IteratorStripsPrefixAndHonoursBounds(t *testing.T) {
	node := newFakeNodeKV()
	installFakeNode(t, node)
	node.data["app/c"] = []byte("3")
	node.data["app/a"] = []byte("1")
	node.data["app/b"] = []byte("2")
	node.data["other/a"] = []byte("x")

	store, err := openNodeStore("app/")
	require.NoError(t, err)

	it := store.NewIterator(nil)
	var keys []string
	for ok := it.SeekToFirst(); ok; ok = it.Next() {
		keys = append(keys, string(it.Key()))
	}
	assert.Equal(t, []string{"a", "b", "c"}, keys)
	require.NoError(t, it.Close())

	it = store.NewIterator(&storage.IteratorOptions{LowerBound: []byte("b"), UpperBound: []byte("c"), OnlyKeys: true})
	require.True(t, it.SeekToFirst())
	assert.Equal(t, []byte("b"), it.Key())
	assert.Nil(t, it.Value())
	assert.False(t, it.Next())

	node.scanErr = stderrors.New("scan failed")
	it = store.NewIterator(nil)
	assert.False(t, it.SeekToFirst())
	assert.ErrorIs(t, it.Error(), node.scanErr)
	_, err = store.Snapshot()
	assert.ErrorIs(t, err, node.scanErr)
}

func TestNodeStore_BatchCommitsAtomicallyOnTheNode(t *testing.T) {
	node := newFakeNodeKV()
	installFakeNode(t, node)
	node.data["app/gone"] = []byte("x")

	store, err := openNodeStore("app/")
	require.NoError(t, err)

	b := store.Batch()
	require.NoError(t, b.Set([]byte("k"), []byte("v")))
	require.NoError(t, b.Delete([]byte("gone")))
	assert.Error(t, b.Set(nil, nil))
	assert.Error(t, b.Delete(nil))
	assert.Empty(t, node.data["app/k"], "nothing written before Commit")
	require.NoError(t, b.Commit())
	assert.Equal(t, 1, node.batches, "one atomic batch")
	assert.Equal(t, []byte("v"), node.data["app/k"])
	_, ok := node.data["app/gone"]
	assert.False(t, ok)
	assert.Error(t, b.Commit(), "a committed batch is spent")
	assert.Error(t, b.Set([]byte("k"), nil))
	assert.Error(t, b.Delete([]byte("k")))

	rb := store.Batch()
	require.NoError(t, rb.Set([]byte("r"), []byte("v")))
	require.NoError(t, rb.Close())
	_, ok = node.data["app/r"]
	assert.False(t, ok, "a rolled back batch writes nothing")

	empty := store.Batch()
	require.NoError(t, empty.Commit())
	assert.Equal(t, 1, node.batches)
}

func TestNodeStore_SnapshotIsOneRead(t *testing.T) {
	node := newFakeNodeKV()
	installFakeNode(t, node)
	node.data["app/a"] = []byte("1")

	store, err := openNodeStore("app/")
	require.NoError(t, err)
	snap, err := store.Snapshot()
	require.NoError(t, err)
	node.data["app/b"] = []byte("2")

	v, err := snap.Get([]byte("a"))
	require.NoError(t, err)
	assert.Equal(t, []byte("1"), v)
	_, err = snap.Get([]byte("b"))
	assert.True(t, errors.IsNotFound(err))

	it := snap.NewIterator(nil)
	require.True(t, it.SeekToFirst())
	assert.False(t, it.Next())
	require.NoError(t, snap.Close())
}

// TestCacheWarm_ReadsTheNode: cache warming reads the keys on the node,
// not a store of its own.
func TestCacheWarm_ReadsTheNode(t *testing.T) {
	origCfg := cfg
	t.Cleanup(func() { cfg = origCfg })
	cfg = &config.Config{}

	node := newFakeNodeKV()
	installFakeNode(t, node)
	node.data["user:1"] = []byte("alice")

	reader, err := openStorageForWarming()
	require.NoError(t, err)
	v, err := reader.Get([]byte("user:1"))
	require.NoError(t, err)
	assert.Equal(t, []byte("alice"), v)

	want := stderrors.New("no node")
	openNodeKV = func() (nodeKVService, error) { return nil, want }
	_, err = openStorageForWarming()
	assert.ErrorIs(t, err, want)
}

// TestMigrate_MovesKeysBetweenPrefixesOfTheOneNode: source and destination
// are two prefixes of the same node.
func TestMigrate_MovesKeysBetweenPrefixesOfTheOneNode(t *testing.T) {
	node := newFakeNodeKV()
	installFakeNode(t, node)
	node.data["app/v1/a"] = []byte("1")
	node.data["app/v1/b"] = []byte("2")

	source, err := createStorageFromURL("qrdb://app/v1/")
	require.NoError(t, err)
	dest, err := createStorageFromURL("qrdb://app/v2/")
	require.NoError(t, err)

	mgr, err := NewMigrationManager(source, dest, &MigrationConfig{BatchSize: 10, Concurrency: 1, CheckpointInterval: time.Second}, asInterfaceLogger(log))
	require.NoError(t, err)
	result, err := mgr.Migrate(context.Background())
	require.NoError(t, err)
	assert.EqualValues(t, 2, result.KeysProcessed)
	assert.Equal(t, []byte("1"), node.data["app/v2/a"])
	assert.Equal(t, []byte("2"), node.data["app/v2/b"])
}

// TestOpenNodeKV_UsesTheSDKClient: the production opener goes through the
// CLI's SDK client, so without a server address it opens nothing.
func TestOpenNodeKV_UsesTheSDKClient(t *testing.T) {
	origAddr := address
	t.Cleanup(func() {
		address = origAddr
		resetSDKClient()
	})
	resetSDKClient()
	address = ""

	_, err := realOpenNodeKV()
	assert.ErrorIs(t, err, ErrEmptyAddress)
}
