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

package catalog

import (
	"context"
	"errors"
)

// KV is the ordered key-value store the catalog's storage and indexes run on.
// Implementations must give Apply all-or-nothing semantics: a catalog entry
// and its index keys are written in one batch and must land together.
type KV interface {
	// Get returns the value stored under key. A missing key returns a
	// *KVKeyNotFoundError.
	Get(ctx context.Context, key []byte) ([]byte, error)

	// Scan calls fn for every key that starts with prefix, in ascending key
	// order, and stops as soon as fn returns false. The slices passed to fn
	// may be reused after fn returns; fn copies what it keeps.
	Scan(ctx context.Context, prefix []byte, fn func(key, value []byte) bool) error

	// ScanKeys is the paging read: keys only, no values. It returns up to
	// limit keys that start with prefix and sort strictly after `after` (a
	// nil or empty after starts at the first key), in ascending order. more
	// is true when at least one further such key exists. The returned
	// slices belong to the caller. A limit <= 0 is an error.
	ScanKeys(ctx context.Context, prefix, after []byte, limit int) (keys [][]byte, more bool, err error)

	// Apply commits every operation in batch, in order, or none of them.
	// When the batch carries conditions, Apply first checks them atomically
	// with the commit: if any does not hold it commits nothing and returns a
	// *KVConflictError.
	Apply(ctx context.Context, batch *KVBatch) error

	// Close releases the store.
	Close() error
}

// KVOp is one operation of a KVBatch. Exported for KV adapters.
type KVOp struct {
	Key    []byte
	Value  []byte
	Delete bool
}

// KVCondition is a precondition of a KVBatch: the value stored under Key is
// Value, or, when Absent is set, no value is stored under Key. Exported for
// KV adapters.
type KVCondition struct {
	Key    []byte
	Value  []byte
	Absent bool
}

// KVBatch is an ordered list of puts and deletes applied atomically by
// KV.Apply, guarded by its conditions. The zero value is an empty batch
// ready for use.
type KVBatch struct {
	ops   []KVOp
	conds []KVCondition
}

// expectValue makes the batch conditional on key holding value when it is
// applied; an empty value still requires the key to exist. Both slices are
// copied. Conditions are built only by catalog storage, so the constructors
// are package-private: a KV adapter reads them through Conditions.
func (b *KVBatch) expectValue(key, value []byte) {
	v := cloneBytes(value)
	if v == nil {
		v = []byte{}
	}
	b.conds = append(b.conds, KVCondition{Key: cloneBytes(key), Value: v})
}

// expectAbsent makes the batch conditional on no value being stored under
// key when it is applied. The slice is copied.
func (b *KVBatch) expectAbsent(key []byte) {
	b.conds = append(b.conds, KVCondition{Key: cloneBytes(key), Absent: true})
}

// Conditions returns the batch's conditions in the order they were recorded.
func (b *KVBatch) Conditions() []KVCondition { return b.conds }

// Set records a put of value under key. Both slices are copied.
func (b *KVBatch) Set(key, value []byte) {
	b.ops = append(b.ops, KVOp{Key: cloneBytes(key), Value: cloneBytes(value)})
}

// Delete records a delete of key. The slice is copied.
func (b *KVBatch) Delete(key []byte) {
	b.ops = append(b.ops, KVOp{Key: cloneBytes(key), Delete: true})
}

// Len returns the number of operations in the batch; conditions are not
// counted.
func (b *KVBatch) Len() int { return len(b.ops) }

// empty reports whether the batch has neither operations nor conditions. A
// batch of conditions only is not empty: applying it checks them.
func (b *KVBatch) empty() bool { return b == nil || (len(b.ops) == 0 && len(b.conds) == 0) }

// Ops returns the batch's operations in the order they were recorded.
func (b *KVBatch) Ops() []KVOp { return b.ops }

// KVKeyNotFoundError is returned by KV.Get when no value is stored under Key.
type KVKeyNotFoundError struct {
	Key string
}

// Error implements the error interface.
func (e *KVKeyNotFoundError) Error() string {
	return "catalog kv: key not found: " + e.Key
}

// KVConflictError is returned by KV.Apply when a condition of the batch does
// not hold: the store changed since the caller read it, and nothing of the
// batch was committed.
type KVConflictError struct {
	Key string
}

// Error implements the error interface.
func (e *KVConflictError) Error() string {
	return "catalog kv: condition failed: " + e.Key
}

// isKVConflict reports whether err is a failed-condition error from a KV.
func isKVConflict(err error) bool {
	var conflict *KVConflictError
	return errors.As(err, &conflict)
}

// isKVKeyNotFound reports whether err is a missing-key error from a KV.
func isKVKeyNotFound(err error) bool {
	var notFound *KVKeyNotFoundError
	return errors.As(err, &notFound)
}

func cloneBytes(b []byte) []byte {
	if b == nil {
		return nil
	}
	out := make([]byte, len(b))
	copy(out, b)
	return out
}
