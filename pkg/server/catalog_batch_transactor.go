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

package server

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"sync"

	"github.com/jeremyhahn/go-qrdb/sdk/go/transport"

	"github.com/jeremyhahn/go-quicbaas/pkg/cas"
	"github.com/jeremyhahn/go-quicbaas/pkg/catalog"
	dberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
)

// catalogKeyReader reads one key; transport.KVClient satisfies it.
type catalogKeyReader interface {
	Get(ctx context.Context, key string, opts ...transport.ReadOption) ([]byte, error)
}

// catalogBatchLock serializes every commit of the batch fallback in the
// process, so a request's compares and its batch are one step for every
// other catalog writer. It is taken through lockCatalogBatch, so that a
// stalled holder cannot hold a waiting request past its deadline.
var catalogBatchLock waitLock

// waitLock is a mutex whose waiters give up when their context ends. A
// waiter blocks on a channel that the holder's release closes, selecting
// on its context at the same time, so a waiter that gives up leaves
// nothing behind. Released waiters race for the lock, as sync.Mutex's do.
type waitLock struct {
	mu    sync.Mutex
	held  bool
	freed chan struct{} // closed and dropped by the next release
}

// lock takes l, or returns ctx's error when ctx ends first. The release it
// returns may be called more than once; only its first call releases.
func (l *waitLock) lock(ctx context.Context) (unlock func(), err error) {
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		l.mu.Lock()
		if !l.held {
			l.held = true
			l.mu.Unlock()
			var once sync.Once
			return func() { once.Do(l.release) }, nil
		}
		if l.freed == nil {
			l.freed = make(chan struct{})
		}
		freed := l.freed
		l.mu.Unlock()
		select {
		case <-freed:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

func (l *waitLock) release() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.held = false
	if l.freed != nil {
		close(l.freed)
		l.freed = nil
	}
}

// lockCatalogBatch takes catalogBatchLock, waiting no longer than ctx
// allows, and returns its release; it returns ctx's error when ctx ends
// first.
func lockCatalogBatch(ctx context.Context) (unlock func(), err error) {
	return catalogBatchLock.lock(ctx)
}

// catalogKeyPrefix is the object catalog's keyspace on the platform shard.
var catalogKeyPrefix = []byte(catalog.DefaultQRDBNamespace)

// lockCatalogKeys holds catalogBatchLock when any of keys is in the object
// catalog's keyspace and returns its release, or ctx's error when ctx ends
// before it is free. Every raw write to catalog keys outside
// catalogBatchTransactor (live restore) takes it, so no such write lands
// between the fallback's compares and its batch.
func lockCatalogKeys(ctx context.Context, keys ...[]byte) (unlock func(), err error) {
	for _, key := range keys {
		if bytes.HasPrefix(key, catalogKeyPrefix) {
			return lockCatalogBatch(ctx)
		}
	}
	return func() {}, nil
}

// catalogBatchTransactor commits the object catalog's batches through the
// qrdb batch plane.
//
// A standalone qrdb node may serve no transaction plane, but its batch plane
// applies a list of ops all together or not at all. cas.LocalTransactor
// writes op by op, so a failed batch through it can leave a catalog entry
// committed without its index keys.
//
// The batch plane checks no compares, so this single-node fallback checks
// them itself: under catalogBatchLock it reads each compared key, and applies
// the batch only if every compare holds, else it reports the transaction
// not succeeded and writes nothing. Every other raw write to the catalog
// keyspace of a standalone node, live restore through backupLiveStorage,
// takes the same lock (lockCatalogKeys), so holding it across the check and
// the batch makes them atomic for every catalog writer. The compares the catalog sends
// are supported: a value equal to the bytes read, version 0 for a key that
// must be absent, and version greater than 0 for a key that must exist (the
// guard of an expected empty value). Any other compare, and any failure
// branch, is refused rather than applied without its guard.
//
// A transaction that compares or writes a record kept beside the catalog's
// own keys (catalog.KVRecordStore: the state backend's write guards and
// locks, and the commit expectations that make a state write conditional on
// its guard) is refused (errRecordOnBatchFallback). The fallback checks its
// compares before the batch, and the batch it submits carries no condition
// the store enforces, so a guarded state write could not be one transaction
// with its guard check; state operations need the qrdb transaction plane.
type catalogBatchTransactor struct {
	batch transport.BatchClient
	kv    catalogKeyReader
}

var _ cas.Transactor = (*catalogBatchTransactor)(nil)

// ExecuteTransaction applies req.SuccessOps as one atomic batch when every
// compare of req holds.
func (c *catalogBatchTransactor) ExecuteTransaction(ctx context.Context, req *transport.TransactionRequest, opts ...transport.WriteOption) (*transport.TransactionResponse, error) {
	if req == nil {
		return nil, errors.New("object catalog: batch: nil transaction request")
	}
	if len(req.FailureOps) > 0 {
		return nil, errors.New("object catalog: batch: failure branches are not supported without the qrdb transaction plane")
	}
	for _, cmp := range req.Compares {
		if !catalogBatchCompareSupported(cmp) {
			return nil, fmt.Errorf("object catalog: batch: compare on %q is not supported without the qrdb transaction plane", cmp.Key)
		}
	}
	for _, cmp := range req.Compares {
		if isCatalogRecordKey(cmp.Key) {
			return nil, fmt.Errorf("object catalog: batch: compare on %q: %w", cmp.Key, errRecordOnBatchFallback)
		}
	}
	for _, op := range req.SuccessOps {
		if isCatalogRecordKey(op.Key) {
			return nil, fmt.Errorf("object catalog: batch: write of %q: %w", op.Key, errRecordOnBatchFallback)
		}
	}
	if len(req.Compares) > 0 && c.kv == nil {
		return nil, errors.New("object catalog: batch: conditional transaction without a key reader")
	}
	if len(req.SuccessOps) == 0 && len(req.Compares) == 0 {
		return &transport.TransactionResponse{Succeeded: true}, nil
	}

	unlock, err := lockCatalogBatch(ctx)
	if err != nil {
		return nil, fmt.Errorf("object catalog: batch: wait for the catalog lock: %w", err)
	}
	defer unlock()
	for _, cmp := range req.Compares {
		holds, err := c.compareHolds(ctx, cmp)
		if err != nil {
			return nil, err
		}
		if !holds {
			return &transport.TransactionResponse{Succeeded: false}, nil
		}
	}
	if len(req.SuccessOps) == 0 {
		return &transport.TransactionResponse{Succeeded: true}, nil
	}
	if _, err := c.batch.ExecuteBatch(ctx, req.SuccessOps, opts...); err != nil {
		return nil, fmt.Errorf("object catalog: batch: %w", err)
	}
	return &transport.TransactionResponse{Succeeded: true}, nil
}

// errRecordOnBatchFallback refuses a transaction on a record kept beside
// the catalog's own keys when only the batch fallback is available.
// It is an unavailable error: the operation needs a node with the plane.
var errRecordOnBatchFallback = &dberrors.QBError{
	Code: dberrors.ErrUnavailable,
	Op:   "object catalog: batch",
	Err:  errors.New("records beside the catalog, such as state guards and locks, need the qrdb transaction plane"),
}

// isCatalogRecordKey reports whether key is in the catalog's namespace but
// outside the catalog's own keys: a record of a catalog.KVRecordStore.
func isCatalogRecordKey(key []byte) bool {
	rest, ok := bytes.CutPrefix(key, catalogKeyPrefix)
	if !ok {
		return false
	}
	for _, p := range []string{catalog.PrefixCatalog, catalog.PrefixIndex, catalog.PrefixPendingDeletion} {
		if bytes.HasPrefix(rest, []byte(p)) {
			return false
		}
	}
	return true
}

// catalogBatchCompareSupported reports whether the fallback can check cmp:
// an equal value, a version equal to 0 (the key is absent), or a version
// greater than 0 (the key exists: the guard an expected empty value carries).
func catalogBatchCompareSupported(cmp transport.Compare) bool {
	switch cmp.Target {
	case transport.CompareValue:
		return cmp.Result == transport.CompareEqual
	case transport.CompareVersion:
		return cmp.Version == 0 && (cmp.Result == transport.CompareEqual || cmp.Result == transport.CompareGreater)
	default:
		return false
	}
}

// compareHolds reads cmp's key and checks cmp against it. A read error other
// than key-not-found is returned, never taken for absence.
func (c *catalogBatchTransactor) compareHolds(ctx context.Context, cmp transport.Compare) (bool, error) {
	value, err := c.kv.Get(ctx, string(cmp.Key))
	present := true
	if err != nil {
		var notFound *transport.KeyNotFoundError
		if !errors.As(err, &notFound) {
			return false, fmt.Errorf("object catalog: batch: read %q: %w", cmp.Key, err)
		}
		present = false
	}
	if cmp.Target == transport.CompareVersion {
		if cmp.Result == transport.CompareGreater {
			return present, nil
		}
		return !present, nil
	}
	return present && bytes.Equal(value, cmp.Value), nil
}
