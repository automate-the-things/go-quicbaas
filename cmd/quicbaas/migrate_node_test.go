// Copyright (c) 2026 Jeremy Hahn
// Copyright (c) 2026 Automate The Things, LLC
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
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/config"
	"github.com/jeremyhahn/go-quicbaas/pkg/storage"
	"github.com/jeremyhahn/go-quicbaas/pkg/testutil"
	quicbaas "github.com/jeremyhahn/go-quicbaas/sdk/go"
)

// newEmbeddedNodeTestClient returns a CLI client on the process's one
// embedded go-qrdb node.
func newEmbeddedNodeTestClient(t *testing.T) quicbaas.Client {
	t.Helper()
	es, err := getOrCreateEmbeddedServer()
	require.NoError(t, err)
	t.Cleanup(func() { _ = shutdownEmbeddedServer() })

	opt, err := embeddedQRDBOption(es)
	require.NoError(t, err)
	client, err := quicbaas.NewClient("embedded", quicbaas.WithEmbedded(testutil.NewMockQuicBaaS()), opt)
	require.NoError(t, err)
	return client
}

func TestNodeMigrationStore_StripsPrefixAndBounds(t *testing.T) {
	kv := &fakeWarmKV{data: map[string][]byte{
		"src/b": []byte("2"),
		"src/a": []byte("1"),
		"src/c": []byte("3"),
		"dst/x": []byte("x"),
	}}
	s := &nodeMigrationStore{ctx: context.Background(), kv: kv, prefix: "src/"}

	it := s.NewIterator(&storage.IteratorOptions{LowerBound: []byte("b"), UpperBound: []byte("c")})
	defer it.Close()
	var keys []string
	for ok := it.SeekToFirst(); ok; ok = it.Next() {
		keys = append(keys, string(it.Key()))
	}
	require.NoError(t, it.Error())
	assert.Equal(t, []string{"b"}, keys)

	all := s.NewIterator(nil)
	defer all.Close()
	keys = nil
	for ok := all.SeekToFirst(); ok; ok = all.Next() {
		keys = append(keys, string(all.Key()))
	}
	assert.Equal(t, []string{"a", "b", "c"}, keys)

	d := &nodeMigrationStore{ctx: context.Background(), kv: kv, prefix: "dst/"}
	require.NoError(t, d.Set([]byte("a"), []byte("1")))
	assert.Equal(t, "1", string(kv.data["dst/a"]))
}

func TestMigrationManager_ScanErrorFailsMigration(t *testing.T) {
	scanErr := stderrors.New("scan refused")
	kv := &fakeWarmKV{data: map[string][]byte{}, scanErr: scanErr}
	src := &nodeMigrationStore{ctx: context.Background(), kv: kv, prefix: "src/"}
	dst := &nodeMigrationStore{ctx: context.Background(), kv: kv, prefix: "dst/"}

	mgr, err := NewMigrationManager(src, dst, &MigrationConfig{}, asInterfaceLogger(createTestLoggerForMigrate(t)))
	require.NoError(t, err)
	result, err := mgr.Migrate(context.Background())
	require.ErrorIs(t, err, scanErr)
	require.NotNil(t, result)
	assert.Equal(t, []string{"scan refused"}, result.Errors)
}

func TestOpenNodeMigrationStores_Refusals(t *testing.T) {
	t.Run("SameKeyspace", func(t *testing.T) {
		useWarmTestClient(t, newWarmTestClient(t, nil))
		_, _, release, err := openNodeMigrationStores(context.Background(), "node://a/", "node://a/")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "same keyspace")
		assert.Nil(t, release)
	})
	t.Run("NonNodeScheme", func(t *testing.T) {
		useWarmTestClient(t, newWarmTestClient(t, nil))
		_, _, _, err := openNodeMigrationStores(context.Background(), "memory://", "node://b/")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "unsupported storage scheme")
	})
	t.Run("NilDataService", func(t *testing.T) {
		useWarmTestClient(t, &mockSDKClient{})
		_, _, release, err := openNodeMigrationStores(context.Background(), "node://a/", "node://b/")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "node data service unavailable")
		assert.Nil(t, release)
	})
}

// TestOneStore_Composition: the CLI's data commands find one store. Keys put
// through the SDK's node data service, copied by the migrate store and read
// by the cache-warm reader are all on the one embedded go-qrdb node; and no
// production file of the CLI imports a storage backend of its own.
func TestOneStore_Composition(t *testing.T) {
	client := newEmbeddedNodeTestClient(t)
	data, err := client.QRDBData()
	require.NoError(t, err)
	require.NotNil(t, data)
	ctx := context.Background()
	require.NoError(t, data.KV().Put(ctx, "row1652one/src/k1", []byte("v1")))
	require.NoError(t, data.KV().Put(ctx, "row1652one/src/k2", []byte("v2")))

	useWarmTestClient(t, client)

	// migrate: copy src/ to dst/ on the node.
	src, dst, releaseMigrate, err := openNodeMigrationStores(ctx, "node://row1652one/src/", "node://row1652one/dst/")
	require.NoError(t, err)
	mgr, err := NewMigrationManager(src, dst, &MigrationConfig{}, asInterfaceLogger(createTestLoggerForMigrate(t)))
	require.NoError(t, err)
	result, err := mgr.Migrate(ctx)
	require.NoError(t, err)
	assert.Equal(t, int64(2), result.KeysProcessed)

	// cache warm: its reader sees what migrate wrote.
	origCfg := cfg
	t.Cleanup(func() { cfg = origCfg })
	cfg = config.Default()
	reader, releaseWarm, err := openStorageForWarming(ctx)
	require.NoError(t, err)
	v, err := reader.Get([]byte("row1652one/dst/k2"))
	require.NoError(t, err)
	assert.Equal(t, "v2", string(v))

	// the SDK's node data service sees it too.
	got, err := data.KV().Get(ctx, "row1652one/dst/k1")
	require.NoError(t, err)
	assert.Equal(t, "v1", string(got))

	// Each release closes the client and the node; both run once, at the end.
	releaseWarm()
	releaseMigrate()

	// No second store: the CLI's production files import no storage backend.
	fset := token.NewFileSet()
	files, err := filepath.Glob("*.go")
	require.NoError(t, err)
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		src, err := os.ReadFile(f)
		require.NoError(t, err)
		af, err := parser.ParseFile(fset, f, src, parser.ImportsOnly)
		require.NoError(t, err)
		for _, imp := range af.Imports {
			path, err := strconv.Unquote(imp.Path.Value)
			require.NoError(t, err)
			for _, backend := range []string{"pkg/storage/memory", "pkg/storage/file"} {
				assert.False(t, strings.HasSuffix(path, "/go-quicbaas/"+backend),
					"%s imports the storage backend %s: the CLI's one store is the embedded node", f, path)
			}
		}
	}
}
