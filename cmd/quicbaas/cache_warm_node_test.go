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
	"encoding/json"
	stderrors "errors"
	"strings"
	"testing"

	qrdbtransport "github.com/jeremyhahn/go-qrdb/sdk/go/transport"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/cli"
	"github.com/jeremyhahn/go-quicbaas/pkg/config"
	"github.com/jeremyhahn/go-quicbaas/pkg/storage"
	"github.com/jeremyhahn/go-quicbaas/pkg/testutil"
	quicbaas "github.com/jeremyhahn/go-quicbaas/sdk/go"
)

// fakeWarmKV is a KV client over a map, standing in for the node's store.
type fakeWarmKV struct {
	data    map[string][]byte
	scanErr error
}

func (f *fakeWarmKV) Put(_ context.Context, key string, value []byte, _ ...qrdbtransport.WriteOption) error {
	f.data[key] = value
	return nil
}

func (f *fakeWarmKV) Get(_ context.Context, key string, _ ...qrdbtransport.ReadOption) ([]byte, error) {
	v, ok := f.data[key]
	if !ok {
		return nil, stderrors.New("key not found")
	}
	return v, nil
}

func (f *fakeWarmKV) Delete(_ context.Context, key string, _ ...qrdbtransport.WriteOption) error {
	delete(f.data, key)
	return nil
}

func (f *fakeWarmKV) List(_ context.Context, prefix string, _ ...qrdbtransport.ReadOption) ([]string, error) {
	var keys []string
	for k := range f.data {
		if strings.HasPrefix(k, prefix) {
			keys = append(keys, k)
		}
	}
	return keys, nil
}

func (f *fakeWarmKV) Scan(_ context.Context, prefix string, _ ...qrdbtransport.ReadOption) (map[string][]byte, error) {
	if f.scanErr != nil {
		return nil, f.scanErr
	}
	out := make(map[string][]byte)
	for k, v := range f.data {
		if strings.HasPrefix(k, prefix) {
			out[k] = v
		}
	}
	return out, nil
}

func (f *fakeWarmKV) Exists(_ context.Context, key string, _ ...qrdbtransport.ReadOption) (bool, error) {
	_, ok := f.data[key]
	return ok, nil
}

// fakeWarmData is a node data service whose only live accessor is KV.
type fakeWarmData struct {
	kv *fakeWarmKV
}

func (d *fakeWarmData) KV() quicbaas.QRDBKVClient                   { return d.kv }
func (d *fakeWarmData) Batch() quicbaas.QRDBBatchClient             { return nil }
func (d *fakeWarmData) Transaction() quicbaas.QRDBTransactionClient { return nil }
func (d *fakeWarmData) MVCC() quicbaas.QRDBMVCCClient               { return nil }
func (d *fakeWarmData) Collections() quicbaas.QRDBCollectionClient  { return nil }
func (d *fakeWarmData) Index() quicbaas.QRDBIndexClient             { return nil }

// warmTestClient is the CLI test client with a node data service over a map.
type warmTestClient struct {
	mockSDKClient
	data *fakeWarmData
}

func (c *warmTestClient) QRDBData() (quicbaas.QRDBDataService, error) { return c.data, nil }

// newWarmTestClient returns an SDK client whose node store holds kv.
func newWarmTestClient(t *testing.T, kv map[string][]byte) quicbaas.Client {
	t.Helper()
	if kv == nil {
		kv = map[string][]byte{}
	}
	return &warmTestClient{data: &fakeWarmData{kv: &fakeWarmKV{data: kv}}}
}

// useWarmTestClient points sdkClientFactory at c for the test.
func useWarmTestClient(t *testing.T, c quicbaas.Client) {
	t.Helper()
	orig := sdkClientFactory
	sdkClientFactory = func() (quicbaas.Client, error) { return c, nil }
	t.Cleanup(func() { sdkClientFactory = orig })
}

func TestNodeStoreReader_ScanBoundsAndOrder(t *testing.T) {
	kv := &fakeWarmKV{data: map[string][]byte{
		"a/2": []byte("2"),
		"a/1": []byte("1"),
		"a/3": []byte("3"),
		"b/1": []byte("x"),
	}}
	r := &nodeStoreReader{ctx: context.Background(), kv: kv}

	it := r.NewIterator(&storage.IteratorOptions{LowerBound: []byte("a/"), UpperBound: []byte("a/3")})
	defer it.Close()
	var keys []string
	for it.Next() {
		keys = append(keys, string(it.Key()))
	}
	require.NoError(t, it.Error())
	assert.Equal(t, []string{"a/1", "a/2"}, keys)

	all := r.NewIterator(nil)
	defer all.Close()
	n := 0
	for all.Next() {
		n++
	}
	assert.Equal(t, 4, n)

	v, err := r.Get([]byte("b/1"))
	require.NoError(t, err)
	assert.Equal(t, "x", string(v))
}

func TestNodeStoreReader_ScanErrorReachesIterator(t *testing.T) {
	scanErr := stderrors.New("scan refused")
	r := &nodeStoreReader{ctx: context.Background(), kv: &fakeWarmKV{data: map[string][]byte{}, scanErr: scanErr}}

	it := r.NewIterator(&storage.IteratorOptions{LowerBound: []byte("p/")})
	mi, ok := it.(*memoryIterator)
	require.True(t, ok)
	assert.ErrorIs(t, mi.err, scanErr)
	assert.False(t, it.Next())
	assert.ErrorIs(t, it.Error(), scanErr)
}

func TestOpenStorageForWarming_RefusesNilDataService(t *testing.T) {
	origCfg := cfg
	cfg = config.Default()
	t.Cleanup(func() { cfg = origCfg })
	useWarmTestClient(t, &mockSDKClient{})

	reader, release, err := openStorageForWarming(context.Background())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "node data service unavailable")
	assert.Nil(t, reader)
	assert.Nil(t, release)
}

func TestCacheWarm_ReadsNodeStore(t *testing.T) {
	es, err := getOrCreateEmbeddedServer()
	require.NoError(t, err)
	t.Cleanup(func() { _ = shutdownEmbeddedServer() })

	opt, err := embeddedQRDBOption(es)
	require.NoError(t, err)
	client, err := quicbaas.NewClient("embedded", quicbaas.WithEmbedded(testutil.NewMockQuicBaaS()), opt)
	require.NoError(t, err)

	data, err := client.QRDBData()
	require.NoError(t, err)
	require.NotNil(t, data)
	ctx := context.Background()
	for _, k := range []string{"row1652warm/a", "row1652warm/b", "row1652warm/c"} {
		require.NoError(t, data.KV().Put(ctx, k, []byte("v-"+k)))
	}

	useWarmTestClient(t, client)
	origCfg, origPrefixes, origFmt := cfg, cacheWarmPrefixes, cacheOutputFmt
	t.Cleanup(func() {
		cfg, cacheWarmPrefixes, cacheOutputFmt = origCfg, origPrefixes, origFmt
	})

	// The command's flags reset the warm globals, so set them after it.
	cmd := newCacheWarmCommand()
	cfg = config.Default()
	cacheWarmPrefixes = []string{"row1652warm/"}
	cacheOutputFmt = "json"
	var runErr error
	out := captureStdoutOutput(func() {
		runErr = cmd.RunE(cmd, nil)
	})
	require.NoError(t, runErr, out)

	var resp cli.CacheWarmResponse
	require.NoError(t, json.Unmarshal([]byte(out), &resp), out)
	assert.Equal(t, 3, int(resp.KeysWarmed))
	assert.True(t, resp.Success, resp.Message)
}
