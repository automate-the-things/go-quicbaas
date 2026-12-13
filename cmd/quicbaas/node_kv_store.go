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
	"bytes"
	"context"
	stderrors "errors"
	"sort"
	"strings"

	qrdbtransport "github.com/jeremyhahn/go-qrdb/sdk/go/transport"

	"github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	"github.com/jeremyhahn/go-quicbaas/pkg/storage"
	quicbaas "github.com/jeremyhahn/go-quicbaas/sdk/go"
)

// nodeKVClientFactory returns the KV client of the one datastore, the
// embedded go-qrdb node, as the SDK client serves it through QRDBData().
// The CLI's cache warmer and migrate command read and write through it;
// the CLI builds no store of its own (SPEC row data-services, #1652).
var nodeKVClientFactory = defaultNodeKVClient

// defaultNodeKVClient resolves QRDBData().KV() on the CLI's SDK client.
func defaultNodeKVClient() (quicbaas.QRDBKVClient, error) {
	client, err := sdkClientFactory()
	if err != nil {
		return nil, errors.Wrapf(err, errors.ErrUnavailable, "node kv", "the SDK client is unavailable")
	}
	if client == nil {
		return nil, errors.New(errors.ErrUnavailable, "node kv", "the SDK client is unavailable")
	}
	data, err := client.QRDBData()
	if err != nil {
		return nil, errors.Wrapf(err, errors.ErrUnavailable, "node kv", "the node's data service is unavailable")
	}
	if data == nil {
		return nil, errors.New(errors.ErrUnavailable, "node kv", "the SDK client serves no node data service")
	}
	kv := data.KV()
	if kv == nil {
		return nil, errors.New(errors.ErrUnavailable, "node kv", "the node's data service serves no KV client")
	}
	return kv, nil
}

// nodeKVStore is interfaces.Storage (and cache.StorageReader) over the
// node's KV client, scoped to a key prefix: the store's keys are the node's
// keys under prefix, with the prefix stripped. Close releases nothing: the
// KV client belongs to the CLI's SDK client, which closeSDKClient closes.
type nodeKVStore struct {
	kv     quicbaas.QRDBKVClient
	prefix string
}

var _ interfaces.Storage = (*nodeKVStore)(nil)

// openNodeKVStore opens the node's KV keyspace under prefix.
func openNodeKVStore(prefix string) (*nodeKVStore, error) {
	kv, err := nodeKVClientFactory()
	if err != nil {
		return nil, err
	}
	return &nodeKVStore{kv: kv, prefix: prefix}, nil
}

func (s *nodeKVStore) nodeKey(key []byte) string { return s.prefix + string(key) }

// Get reads a key; a missing key is a key-not-found error.
func (s *nodeKVStore) Get(key []byte) ([]byte, error) {
	return s.GetWithContext(context.Background(), key)
}

// GetWithContext reads a key under ctx.
func (s *nodeKVStore) GetWithContext(ctx context.Context, key []byte) ([]byte, error) {
	v, err := s.kv.Get(ctx, s.nodeKey(key))
	if err != nil {
		var nf *qrdbtransport.KeyNotFoundError
		if stderrors.As(err, &nf) {
			return nil, NewKeyNotFoundError("node kv get")
		}
		return nil, err
	}
	return v, nil
}

// Set writes a key.
func (s *nodeKVStore) Set(key, value []byte) error {
	return s.SetWithContext(context.Background(), key, value)
}

// SetWithContext writes a key under ctx.
func (s *nodeKVStore) SetWithContext(ctx context.Context, key, value []byte) error {
	return s.kv.Put(ctx, s.nodeKey(key), value)
}

// Delete removes a key; a missing key is not an error.
func (s *nodeKVStore) Delete(key []byte) error {
	err := s.kv.Delete(context.Background(), s.nodeKey(key))
	var nf *qrdbtransport.KeyNotFoundError
	if stderrors.As(err, &nf) {
		return nil
	}
	return err
}

// Batch stages writes and applies them in order on Commit.
func (s *nodeKVStore) Batch() storage.Batch { return &nodeKVBatch{store: s} }

// NewIterator iterates the store's keys in [LowerBound, UpperBound).
func (s *nodeKVStore) NewIterator(opts *storage.IteratorOptions) storage.Iterator {
	return &kvRangeIterator{load: s.scan, opts: opts}
}

// Snapshot captures the store's keys at the time of the call.
func (s *nodeKVStore) Snapshot() (storage.Snapshot, error) {
	m, err := s.kv.Scan(context.Background(), s.prefix)
	if err != nil {
		return nil, err
	}
	data := make(map[string][]byte, len(m))
	for k, v := range m {
		data[strings.TrimPrefix(k, s.prefix)] = v
	}
	return &kvSnapshot{data: data}, nil
}

// Compact is the node's concern; nothing to do here.
func (s *nodeKVStore) Compact(start, end []byte) error { return nil }

// Flush is the node's concern: every Put is durable when it returns.
func (s *nodeKVStore) Flush() error { return nil }

// Close releases nothing; the SDK client owns the KV client.
func (s *nodeKVStore) Close() error { return nil }

// scan reads the store's pairs in [lower, upper), sorted by key.
func (s *nodeKVStore) scan(lower, upper []byte) ([][2][]byte, error) {
	m, err := s.kv.Scan(context.Background(), s.prefix)
	if err != nil {
		return nil, err
	}
	data := make(map[string][]byte, len(m))
	for k, v := range m {
		data[strings.TrimPrefix(k, s.prefix)] = v
	}
	return sortedRange(data, lower, upper), nil
}

// sortedRange returns the pairs of data in [lower, upper), sorted by key.
// A nil bound is open.
func sortedRange(data map[string][]byte, lower, upper []byte) [][2][]byte {
	out := make([][2][]byte, 0, len(data))
	for k, v := range data {
		kb := []byte(k)
		if lower != nil && bytes.Compare(kb, lower) < 0 {
			continue
		}
		if upper != nil && bytes.Compare(kb, upper) >= 0 {
			continue
		}
		out = append(out, [2][]byte{kb, v})
	}
	sort.Slice(out, func(i, j int) bool { return bytes.Compare(out[i][0], out[j][0]) < 0 })
	return out
}

// nodeKVBatch stages writes to the node and applies them in order on Commit.
type nodeKVBatch struct {
	store *nodeKVStore
	ops   []func() error
}

func (b *nodeKVBatch) Set(key, value []byte) error {
	k, v := bytes.Clone(key), bytes.Clone(value)
	b.ops = append(b.ops, func() error { return b.store.Set(k, v) })
	return nil
}

func (b *nodeKVBatch) Delete(key []byte) error {
	k := bytes.Clone(key)
	b.ops = append(b.ops, func() error { return b.store.Delete(k) })
	return nil
}

func (b *nodeKVBatch) Commit() error {
	for _, op := range b.ops {
		if err := op(); err != nil {
			return err
		}
	}
	b.ops = nil
	return nil
}

func (b *nodeKVBatch) Rollback() error {
	b.ops = nil
	return nil
}

func (b *nodeKVBatch) Close() error { return b.Rollback() }

// kvSnapshot is a point-in-time copy of a store's keys.
type kvSnapshot struct {
	data map[string][]byte
}

func (s *kvSnapshot) Get(key []byte) ([]byte, error) {
	if v, ok := s.data[string(key)]; ok {
		return bytes.Clone(v), nil
	}
	return nil, NewKeyNotFoundError("snapshot.Get")
}

func (s *kvSnapshot) NewIterator(opts *storage.IteratorOptions) storage.Iterator {
	data := s.data
	return &kvRangeIterator{opts: opts, load: func(lower, upper []byte) ([][2][]byte, error) {
		return sortedRange(data, lower, upper), nil
	}}
}

func (s *kvSnapshot) Close() error {
	s.data = nil
	return nil
}

// kvRangeIterator walks the sorted pairs load returns. It is positioned by
// SeekToFirst, SeekToLast or Seek, each of which reloads the range.
type kvRangeIterator struct {
	load    func(lower, upper []byte) ([][2][]byte, error)
	opts    *storage.IteratorOptions
	results [][2][]byte
	index   int
	err     error
}

func (it *kvRangeIterator) bounds() (lower, upper []byte) {
	if it.opts != nil {
		return it.opts.LowerBound, it.opts.UpperBound
	}
	return nil, nil
}

func (it *kvRangeIterator) reload(lower, upper []byte) {
	it.results, it.err = it.load(lower, upper)
	it.index = 0
}

func (it *kvRangeIterator) SeekToFirst() bool {
	it.reload(it.bounds())
	return it.Valid()
}

func (it *kvRangeIterator) SeekToLast() bool {
	it.reload(it.bounds())
	it.index = len(it.results) - 1
	return it.Valid()
}

func (it *kvRangeIterator) Seek(target []byte) bool {
	lower, upper := it.bounds()
	if lower == nil || bytes.Compare(target, lower) > 0 {
		lower = target
	}
	it.reload(lower, upper)
	return it.Valid()
}

func (it *kvRangeIterator) Next() bool {
	if it.index+1 < len(it.results) {
		it.index++
		return true
	}
	it.index = len(it.results)
	return false
}

func (it *kvRangeIterator) Prev() bool {
	if it.index > 0 {
		it.index--
		return true
	}
	it.index = -1
	return false
}

func (it *kvRangeIterator) Valid() bool {
	return it.index >= 0 && it.index < len(it.results)
}

func (it *kvRangeIterator) Key() []byte {
	if it.Valid() {
		return it.results[it.index][0]
	}
	return nil
}

func (it *kvRangeIterator) Value() []byte {
	if it.Valid() {
		return it.results[it.index][1]
	}
	return nil
}

func (it *kvRangeIterator) Error() error { return it.err }

func (it *kvRangeIterator) Close() error {
	it.results = nil
	return nil
}
