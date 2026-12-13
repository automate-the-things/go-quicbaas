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

// nodeStoreScheme is the storage URL scheme of the one datastore, the
// embedded go-qrdb node: `qrdb://<key prefix>`. The CLI builds no store of
// its own; cache warming, migration and node replacement read and write the
// node's KV through the SDK's QRDBData().
const nodeStoreScheme = "qrdb"

// nodeKVService is the part of the SDK's QRDBData() service the CLI's
// node store uses: the KV client and the atomic batch client.
type nodeKVService interface {
	KV() quicbaas.QRDBKVClient
	Batch() quicbaas.QRDBBatchClient
}

// openNodeKV opens the embedded go-qrdb node's data service through the
// CLI's SDK client. Tests replace it with a fake node.
var openNodeKV = func() (nodeKVService, error) {
	client, err := createSDKClient()
	if err != nil {
		return nil, err
	}
	data, err := client.QRDBData()
	if err != nil {
		return nil, err
	}
	return data, nil
}

// nodeReplacementKeyPrefix is the node-store key prefix of the node
// replacement manager's state.
const nodeReplacementKeyPrefix = "quicbaas/node-replacement/"

// openNodeStore opens the node's KV as an interfaces.Storage whose keys are
// relative to prefix.
func openNodeStore(prefix string) (*nodeStore, error) {
	svc, err := openNodeKV()
	if err != nil {
		return nil, err
	}
	if svc == nil {
		return nil, errors.Internal("openNodeStore", "node data service unavailable")
	}
	return &nodeStore{kv: svc.KV(), batch: svc.Batch(), prefix: prefix}, nil
}

// nodeStore is interfaces.Storage over the embedded go-qrdb node's KV. Keys
// are relative to prefix. Close releases nothing: the SDK client owns the
// connection.
type nodeStore struct {
	kv     quicbaas.QRDBKVClient
	batch  quicbaas.QRDBBatchClient
	prefix string
}

var _ interfaces.Storage = (*nodeStore)(nil)

func (n *nodeStore) key(k []byte) string { return n.prefix + string(k) }

// Get retrieves the value for key; a missing key is a NotFound error.
func (n *nodeStore) Get(key []byte) ([]byte, error) {
	return n.GetWithContext(context.Background(), key)
}

// GetWithContext retrieves the value for key.
func (n *nodeStore) GetWithContext(ctx context.Context, key []byte) ([]byte, error) {
	if len(key) == 0 {
		return nil, errors.InvalidInput("nodeStore.Get", "key cannot be empty")
	}
	v, err := n.kv.Get(ctx, n.key(key))
	if err != nil {
		var nf *qrdbtransport.KeyNotFoundError
		if stderrors.As(err, &nf) {
			return nil, errors.NotFound("nodeStore.Get", "key")
		}
		return nil, err
	}
	return v, nil
}

// Set writes key through the node's Raft log.
func (n *nodeStore) Set(key, value []byte) error {
	return n.SetWithContext(context.Background(), key, value)
}

// SetWithContext writes key through the node's Raft log.
func (n *nodeStore) SetWithContext(ctx context.Context, key, value []byte) error {
	if len(key) == 0 {
		return errors.InvalidInput("nodeStore.Set", "key cannot be empty")
	}
	return n.kv.Put(ctx, n.key(key), value)
}

// Delete removes key.
func (n *nodeStore) Delete(key []byte) error {
	if len(key) == 0 {
		return errors.InvalidInput("nodeStore.Delete", "key cannot be empty")
	}
	return n.kv.Delete(context.Background(), n.key(key))
}

// Batch stages writes that Commit applies atomically through the node's
// batch service.
func (n *nodeStore) Batch() storage.Batch { return &nodeBatch{store: n} }

// NewIterator returns a sorted iterator over the keys under the store's
// prefix, bounded by opts.
func (n *nodeStore) NewIterator(opts *storage.IteratorOptions) storage.Iterator {
	pairs, err := n.scan(context.Background())
	if err != nil {
		return &nodeKVIterator{err: err, pos: -1}
	}
	return newNodeKVIterator(pairs, opts)
}

// Snapshot reads the prefix once; reads and iterators on the snapshot see
// that read.
func (n *nodeStore) Snapshot() (storage.Snapshot, error) {
	pairs, err := n.scan(context.Background())
	if err != nil {
		return nil, err
	}
	return &nodeSnapshot{pairs: pairs}, nil
}

// Compact is the node's concern; the CLI asks nothing of it.
func (n *nodeStore) Compact(start, end []byte) error { return nil }

// Flush is a no-op: every write is committed through the node's Raft log.
func (n *nodeStore) Flush() error { return nil }

// Close releases nothing: the SDK client owns the connection.
func (n *nodeStore) Close() error { return nil }

// scan returns the key-value pairs under the prefix, keys relative to it,
// sorted by key.
func (n *nodeStore) scan(ctx context.Context) ([][2][]byte, error) {
	m, err := n.kv.Scan(ctx, n.prefix)
	if err != nil {
		return nil, err
	}
	pairs := make([][2][]byte, 0, len(m))
	for k, v := range m {
		if !strings.HasPrefix(k, n.prefix) {
			continue
		}
		pairs = append(pairs, [2][]byte{[]byte(strings.TrimPrefix(k, n.prefix)), v})
	}
	sort.Slice(pairs, func(i, j int) bool { return bytes.Compare(pairs[i][0], pairs[j][0]) < 0 })
	return pairs, nil
}

// nodeBatch stages writes for one atomic ExecuteBatch on the node.
type nodeBatch struct {
	store *nodeStore
	ops   []qrdbtransport.Op
	done  bool
}

// Set stages a put.
func (b *nodeBatch) Set(key, value []byte) error {
	if b.done {
		return errors.Internal("nodeBatch.Set", "batch already committed or rolled back")
	}
	if len(key) == 0 {
		return errors.InvalidInput("nodeBatch.Set", "key cannot be empty")
	}
	b.ops = append(b.ops, qrdbtransport.Op{Type: qrdbtransport.OpPut, Key: []byte(b.store.key(key)), Value: value})
	return nil
}

// Delete stages a delete.
func (b *nodeBatch) Delete(key []byte) error {
	if b.done {
		return errors.Internal("nodeBatch.Delete", "batch already committed or rolled back")
	}
	if len(key) == 0 {
		return errors.InvalidInput("nodeBatch.Delete", "key cannot be empty")
	}
	b.ops = append(b.ops, qrdbtransport.Op{Type: qrdbtransport.OpDelete, Key: []byte(b.store.key(key))})
	return nil
}

// Commit applies the staged writes atomically.
func (b *nodeBatch) Commit() error {
	if b.done {
		return errors.Internal("nodeBatch.Commit", "batch already committed or rolled back")
	}
	b.done = true
	if len(b.ops) == 0 {
		return nil
	}
	_, err := b.store.batch.ExecuteBatch(context.Background(), b.ops)
	b.ops = nil
	return err
}

// Rollback discards the staged writes.
func (b *nodeBatch) Rollback() error {
	b.done = true
	b.ops = nil
	return nil
}

// Close discards anything not committed.
func (b *nodeBatch) Close() error { return b.Rollback() }

// nodeSnapshot is one read of the store's prefix.
type nodeSnapshot struct {
	pairs [][2][]byte
}

// Get returns the value read for key.
func (s *nodeSnapshot) Get(key []byte) ([]byte, error) {
	i := sort.Search(len(s.pairs), func(i int) bool { return bytes.Compare(s.pairs[i][0], key) >= 0 })
	if i < len(s.pairs) && bytes.Equal(s.pairs[i][0], key) {
		return s.pairs[i][1], nil
	}
	return nil, errors.NotFound("nodeSnapshot.Get", "key")
}

// NewIterator iterates the snapshot within opts.
func (s *nodeSnapshot) NewIterator(opts *storage.IteratorOptions) storage.Iterator {
	return newNodeKVIterator(s.pairs, opts)
}

// Close releases the snapshot.
func (s *nodeSnapshot) Close() error {
	s.pairs = nil
	return nil
}

// newNodeKVIterator bounds and orders sorted pairs by opts.
func newNodeKVIterator(sorted [][2][]byte, opts *storage.IteratorOptions) *nodeKVIterator {
	pairs := make([][2][]byte, 0, len(sorted))
	for _, p := range sorted {
		if opts != nil && opts.LowerBound != nil && bytes.Compare(p[0], opts.LowerBound) < 0 {
			continue
		}
		if opts != nil && opts.UpperBound != nil && bytes.Compare(p[0], opts.UpperBound) >= 0 {
			continue
		}
		if opts != nil && opts.OnlyKeys {
			p = [2][]byte{p[0], nil}
		}
		pairs = append(pairs, p)
	}
	return &nodeKVIterator{pairs: pairs, pos: -1}
}

// nodeKVIterator implements storage.Iterator over a sorted slice of key-value pairs.
type nodeKVIterator struct {
	pairs [][2][]byte
	pos   int
	err   error
}

// SeekToFirst positions the iterator at the first key.
func (it *nodeKVIterator) SeekToFirst() bool {
	if it.err != nil || len(it.pairs) == 0 {
		return false
	}
	it.pos = 0
	return true
}

// SeekToLast positions the iterator at the last key.
func (it *nodeKVIterator) SeekToLast() bool {
	if it.err != nil || len(it.pairs) == 0 {
		return false
	}
	it.pos = len(it.pairs) - 1
	return true
}

// Seek positions the iterator at the first key >= target.
func (it *nodeKVIterator) Seek(target []byte) bool {
	if it.err != nil || len(it.pairs) == 0 {
		return false
	}
	idx := sort.Search(len(it.pairs), func(i int) bool {
		return bytes.Compare(it.pairs[i][0], target) >= 0
	})
	if idx >= len(it.pairs) {
		it.pos = len(it.pairs)
		return false
	}
	it.pos = idx
	return true
}

// Next advances the iterator to the next key-value pair.
func (it *nodeKVIterator) Next() bool {
	if it.err != nil {
		return false
	}
	it.pos++
	return it.pos < len(it.pairs)
}

// Prev moves the iterator to the previous key-value pair.
func (it *nodeKVIterator) Prev() bool {
	if it.err != nil {
		return false
	}
	it.pos--
	return it.pos >= 0
}

// Valid reports whether the iterator is positioned at a valid entry.
func (it *nodeKVIterator) Valid() bool {
	return it.err == nil && it.pos >= 0 && it.pos < len(it.pairs)
}

// Key returns the key at the current iterator position.
func (it *nodeKVIterator) Key() []byte {
	if !it.Valid() {
		return nil
	}
	return it.pairs[it.pos][0]
}

// Value returns the value at the current iterator position.
func (it *nodeKVIterator) Value() []byte {
	if !it.Valid() {
		return nil
	}
	return it.pairs[it.pos][1]
}

// Error returns any accumulated error encountered during iteration.
func (it *nodeKVIterator) Error() error {
	return it.err
}

// Close releases all resources held by the iterator.
func (it *nodeKVIterator) Close() error {
	it.pairs = nil
	return nil
}
