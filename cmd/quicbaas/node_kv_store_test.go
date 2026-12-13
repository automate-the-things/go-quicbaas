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
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	qrdbtransport "github.com/jeremyhahn/go-qrdb/sdk/go/transport"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/config"
	"github.com/jeremyhahn/go-quicbaas/pkg/storage"
	quicbaas "github.com/jeremyhahn/go-quicbaas/sdk/go"
)

// The package's unit tests run the CLI's stores against a fake of the
// node's KV client, a fresh keyspace per open, so tests that open a source
// and a destination keep them apart without a running node. The real node
// is exercised by TestCLIStores_AreTheOneEmbeddedNode.
func init() {
	nodeKVClientFactory = func() (quicbaas.QRDBKVClient, error) { return newFakeNodeKV(), nil }
}

// fakeNodeKV is an in-memory qrdb KVClient for unit tests.
type fakeNodeKV struct {
	mu      sync.Mutex
	data    map[string][]byte
	scanErr error
}

func newFakeNodeKV() *fakeNodeKV { return &fakeNodeKV{data: map[string][]byte{}} }

func (f *fakeNodeKV) Put(_ context.Context, key string, value []byte, _ ...qrdbtransport.WriteOption) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.data[key] = append([]byte(nil), value...)
	return nil
}

func (f *fakeNodeKV) Get(_ context.Context, key string, _ ...qrdbtransport.ReadOption) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	v, ok := f.data[key]
	if !ok {
		return nil, &qrdbtransport.KeyNotFoundError{}
	}
	return append([]byte(nil), v...), nil
}

func (f *fakeNodeKV) Delete(_ context.Context, key string, _ ...qrdbtransport.WriteOption) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.data[key]; !ok {
		return &qrdbtransport.KeyNotFoundError{}
	}
	delete(f.data, key)
	return nil
}

func (f *fakeNodeKV) List(_ context.Context, prefix string, _ ...qrdbtransport.ReadOption) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var keys []string
	for k := range f.data {
		if strings.HasPrefix(k, prefix) {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	return keys, nil
}

func (f *fakeNodeKV) Scan(_ context.Context, prefix string, _ ...qrdbtransport.ReadOption) (map[string][]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.scanErr != nil {
		return nil, f.scanErr
	}
	out := map[string][]byte{}
	for k, v := range f.data {
		if strings.HasPrefix(k, prefix) {
			out[k] = append([]byte(nil), v...)
		}
	}
	return out, nil
}

func (f *fakeNodeKV) Exists(_ context.Context, key string, _ ...qrdbtransport.ReadOption) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	_, ok := f.data[key]
	return ok, nil
}

var _ qrdbtransport.KVClient = (*fakeNodeKV)(nil)

func collect(it storage.Iterator) []string {
	var keys []string
	for ok := it.SeekToFirst(); ok; ok = it.Next() {
		keys = append(keys, string(it.Key())+"="+string(it.Value()))
	}
	return keys
}

func TestNodeKVStore_PrefixScopesTheNodeKeyspace(t *testing.T) {
	kv := newFakeNodeKV()
	store := &nodeKVStore{kv: kv, prefix: "app/"}

	require.NoError(t, store.Set([]byte("a"), []byte("1")))
	require.NoError(t, store.SetWithContext(context.Background(), []byte("b"), []byte("2")))
	require.NoError(t, kv.Put(context.Background(), "other/c", []byte("3")))

	assert.Equal(t, []byte("1"), kv.data["app/a"], "a store key is the node key under the prefix")
	got, err := store.GetWithContext(context.Background(), []byte("b"))
	require.NoError(t, err)
	assert.Equal(t, "2", string(got))

	_, err = store.Get([]byte("c"))
	require.Error(t, err, "a key outside the prefix is not in the store")
	var nf *qrdbtransport.KeyNotFoundError
	assert.False(t, stderrors.As(err, &nf), "a missing key is the CLI's key-not-found error, not the transport's")
	assert.Contains(t, err.Error(), "not found")

	assert.Equal(t, []string{"a=1", "b=2"}, collect(store.NewIterator(nil)))

	require.NoError(t, store.Delete([]byte("a")))
	require.NoError(t, store.Delete([]byte("a")), "deleting a missing key is not an error")
	assert.Equal(t, []string{"b=2"}, collect(store.NewIterator(nil)))

	assert.NoError(t, store.Compact(nil, nil))
	assert.NoError(t, store.Flush())
	assert.NoError(t, store.Close())
}

func TestNodeKVStore_IteratorBoundsSeekAndReverseWalk(t *testing.T) {
	store := &nodeKVStore{kv: newFakeNodeKV()}
	for _, k := range []string{"d", "a", "c", "b", "e"} {
		require.NoError(t, store.Set([]byte(k), []byte(strings.ToUpper(k))))
	}

	it := store.NewIterator(&storage.IteratorOptions{LowerBound: []byte("b"), UpperBound: []byte("e")})
	assert.False(t, it.Valid(), "an iterator is unpositioned until a seek")
	assert.Equal(t, []string{"b=B", "c=C", "d=D"}, collect(it))
	assert.False(t, it.Valid(), "walking past the last key leaves the iterator invalid")
	assert.Nil(t, it.Key())
	assert.Nil(t, it.Value())

	require.True(t, it.SeekToLast())
	assert.Equal(t, "d", string(it.Key()))
	require.True(t, it.Prev())
	assert.Equal(t, "c", string(it.Key()))
	require.True(t, it.Prev())
	assert.False(t, it.Prev())
	assert.False(t, it.Valid())

	require.True(t, it.Seek([]byte("c")))
	assert.Equal(t, "c", string(it.Key()))
	require.True(t, it.Seek([]byte("a")), "a seek below the lower bound lands on the lower bound")
	assert.Equal(t, "b", string(it.Key()))
	assert.False(t, it.Seek([]byte("e")), "a seek at the upper bound finds nothing")
	assert.NoError(t, it.Error())
	assert.NoError(t, it.Close())
}

func TestNodeKVStore_ScanErrorReachesTheIterator(t *testing.T) {
	kv := newFakeNodeKV()
	kv.scanErr = stderrors.New("node unavailable")
	store := &nodeKVStore{kv: kv}

	it := store.NewIterator(nil)
	assert.False(t, it.SeekToFirst())
	assert.EqualError(t, it.Error(), "node unavailable")

	_, err := store.Snapshot()
	assert.EqualError(t, err, "node unavailable")
}

func TestNodeKVStore_BatchAppliesOnCommitOnly(t *testing.T) {
	store := &nodeKVStore{kv: newFakeNodeKV(), prefix: "p/"}
	require.NoError(t, store.Set([]byte("gone"), []byte("x")))

	b := store.Batch()
	key := []byte("k")
	require.NoError(t, b.Set(key, []byte("v")))
	key[0] = 'z' // the batch keeps its own copy
	require.NoError(t, b.Delete([]byte("gone")))
	assert.Equal(t, []string{"gone=x"}, collect(store.NewIterator(nil)), "nothing lands before Commit")
	require.NoError(t, b.Commit())
	assert.Equal(t, []string{"k=v"}, collect(store.NewIterator(nil)))

	rb := store.Batch()
	require.NoError(t, rb.Set([]byte("r"), []byte("v")))
	require.NoError(t, rb.Rollback())
	require.NoError(t, rb.Commit())
	require.NoError(t, rb.Close())
	assert.Equal(t, []string{"k=v"}, collect(store.NewIterator(nil)), "a rolled-back batch writes nothing")
}

func TestNodeKVStore_SnapshotIsPointInTime(t *testing.T) {
	store := &nodeKVStore{kv: newFakeNodeKV(), prefix: "s/"}
	require.NoError(t, store.Set([]byte("b"), []byte("2")))
	require.NoError(t, store.Set([]byte("a"), []byte("1")))

	snap, err := store.Snapshot()
	require.NoError(t, err)
	require.NoError(t, store.Set([]byte("c"), []byte("3")))

	got, err := snap.Get([]byte("a"))
	require.NoError(t, err)
	assert.Equal(t, "1", string(got))
	_, err = snap.Get([]byte("c"))
	assert.Error(t, err, "a write after the snapshot is not in it")
	assert.Equal(t, []string{"a=1", "b=2"}, collect(snap.NewIterator(nil)), "the snapshot iterates in key order")
	assert.Equal(t, []string{"b=2"}, collect(snap.NewIterator(&storage.IteratorOptions{LowerBound: []byte("b")})))
	assert.NoError(t, snap.Close())
}

func TestCreateStorageFromURL_OnlyTheNodeKeyspace(t *testing.T) {
	st, err := createStorageFromURL("qrdb://app/")
	require.NoError(t, err)
	node, ok := st.(*nodeKVStore)
	require.True(t, ok, "qrdb:// opens the node's keyspace, got %T", st)
	assert.Equal(t, "app/", node.prefix)

	_, err = createStorageFromURL("memory://")
	assert.Error(t, err, "the CLI builds no in-memory store beside the node")
}

func TestOverlappingKeyspaces(t *testing.T) {
	assert.True(t, overlappingKeyspaces("qrdb://", "qrdb://dst/"), "the whole keyspace contains every prefix")
	assert.True(t, overlappingKeyspaces("qrdb://app/", "qrdb://app/v2/"))
	assert.True(t, overlappingKeyspaces("qrdb://a/", "qrdb://a/"))
	assert.False(t, overlappingKeyspaces("qrdb://src/", "qrdb://dst/"))
	assert.False(t, overlappingKeyspaces("invalid", "qrdb://"))
}

func TestRunMigrateStart_RefusesOverlappingKeyspaces(t *testing.T) {
	savedSrc, savedDst := migrateSourceURL, migrateDestURL
	t.Cleanup(func() { migrateSourceURL, migrateDestURL = savedSrc, savedDst })
	cmd := newMigrateStartCommand() // binding the flags resets the URLs
	migrateSourceURL, migrateDestURL = "qrdb://app/", "qrdb://app/copy/"

	err := runMigrateStart(cmd, nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "overlaps")
}

func TestDefaultNodeKVClient_NeedsTheSDKClientsDataService(t *testing.T) {
	saved := sdkClientFactory
	t.Cleanup(func() { sdkClientFactory = saved })

	sdkClientFactory = func() (quicbaas.Client, error) { return nil, stderrors.New("no server") }
	_, err := defaultNodeKVClient()
	assert.ErrorContains(t, err, "SDK client is unavailable")

	sdkClientFactory = func() (quicbaas.Client, error) { return nil, nil }
	_, err = defaultNodeKVClient()
	assert.ErrorContains(t, err, "SDK client is unavailable")

	// The CLI's mock SDK client serves no data service.
	sdkClientFactory = func() (quicbaas.Client, error) { return &mockClient{}, nil }
	_, err = defaultNodeKVClient()
	assert.ErrorContains(t, err, "no node data service")
}

// TestCLIStores_AreTheOneEmbeddedNode is the one-store composition test
// (SPEC row data-services, plan slice 6): on a real embedded node, a key
// written through the SDK's QRDBData().KV() is what the cache warmer reads,
// and what migrate copies lands in the node's keyspace that the server's
// network data RPCs serve. Before this change the cache warmer and migrate
// each built their own in-memory store and saw none of it.
func TestCLIStores_AreTheOneEmbeddedNode(t *testing.T) {
	savedKV, savedSDK := nodeKVClientFactory, sdkClientFactory
	savedTransport, savedAddress, savedTimeout, savedCfg := transport, address, globalTimeout, cfg
	require.NoError(t, closeSDKClient())
	t.Cleanup(func() {
		_ = closeSDKClient()
		nodeKVClientFactory, sdkClientFactory = savedKV, savedSDK
		transport, address, globalTimeout, cfg = savedTransport, savedAddress, savedTimeout, savedCfg
	})
	nodeKVClientFactory, sdkClientFactory = defaultNodeKVClient, createSDKClient
	transport, address, globalTimeout = "embedded", "embedded", 60*time.Second
	cfg = &config.Config{}

	client, err := createSDKClient()
	require.NoError(t, err)
	data, err := client.QRDBData()
	require.NoError(t, err)
	ctx := context.Background()
	require.NoError(t, data.KV().Put(ctx, "row1652/one-store/k", []byte("node")))

	reader, err := openStorageForWarming()
	require.NoError(t, err)
	got, err := reader.Get([]byte("row1652/one-store/k"))
	require.NoError(t, err, "the cache warmer reads the node")
	assert.Equal(t, "node", string(got))

	src, err := createStorageFromURL("qrdb://row1652/one-store/")
	require.NoError(t, err)
	dst, err := createStorageFromURL("qrdb://row1652/one-store-copy/")
	require.NoError(t, err)
	mgr, err := NewMigrationManager(src, dst, &MigrationConfig{BatchSize: 10, Concurrency: 1}, asInterfaceLogger(createTestLoggerForMigrate(t)))
	require.NoError(t, err)
	_, err = mgr.Migrate(ctx)
	require.NoError(t, err)

	es := embeddedServerHolder.Load()
	require.NotNil(t, es)
	dc, err := es.server.QRDBDataClient()
	require.NoError(t, err)
	got, err = dc.KV().Get(ctx, "row1652/one-store-copy/k")
	require.NoError(t, err, "what migrate writes lands in the node's data keyspace")
	assert.Equal(t, "node", string(got))
}
