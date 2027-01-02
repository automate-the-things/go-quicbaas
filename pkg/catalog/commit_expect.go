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
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
)

// ErrCommitExpectationFailed is returned by a catalog write whose commit
// expectation (WithCommitExpectation) no longer held when it committed:
// nothing was written.
var ErrCommitExpectationFailed = errors.New("catalog: commit expectation no longer holds")

// commitExpectation is a record of the catalog's KV, outside the catalog's
// own keys, that a write must find holding value when it commits.
type commitExpectation struct {
	key   []byte
	value []byte
}

type commitExpectationKey struct{}

// WithCommitExpectation attaches to ctx a record that every catalog write
// made with ctx must find unchanged: key, a record of the catalog's KV kept
// through a KVRecordStore, must hold value. The check is a condition of the
// write's own KV transaction, so a record changed or removed at any moment
// before the commit, on any node, makes the write commit nothing and return
// ErrCommitExpectationFailed.
func WithCommitExpectation(ctx context.Context, key string, value []byte) context.Context {
	prev := commitExpectations(ctx)
	all := make([]commitExpectation, 0, len(prev)+1)
	all = append(all, prev...)
	all = append(all, commitExpectation{key: []byte(key), value: cloneBytes(value)})
	return context.WithValue(ctx, commitExpectationKey{}, all)
}

type createOnlyKey struct{}

// WithCreateOnly makes every Put of an entry made with ctx create the entry
// or change nothing. The absence of the key is a condition of the write's own
// KV transaction, so of several writers on any node one creates the entry and
// each other gets the error IsEntryExists reports.
func WithCreateOnly(ctx context.Context) context.Context {
	return context.WithValue(ctx, createOnlyKey{}, true)
}

// isCreateOnly reports whether ctx was marked by WithCreateOnly.
func isCreateOnly(ctx context.Context) bool {
	v, _ := ctx.Value(createOnlyKey{}).(bool)
	return v
}

// commitExpectations returns the commit expectations attached to ctx.
func commitExpectations(ctx context.Context) []commitExpectation {
	all, _ := ctx.Value(commitExpectationKey{}).([]commitExpectation)
	return all
}

// addCommitExpectations makes batch conditional on ctx's expectations.
func addCommitExpectations(ctx context.Context, batch *KVBatch) {
	for _, e := range commitExpectations(ctx) {
		batch.expectValue(e.key, e.value)
	}
}

// failedCommitExpectation returns ErrCommitExpectationFailed, wrapped with
// the record's key, when one of ctx's expectations no longer holds, so a
// conflict it caused ends the write instead of being retried; nil when they
// all hold.
func (s *kvStorage) failedCommitExpectation(ctx context.Context) error {
	return failedCommitExpectation(ctx, s.kv)
}

// failedCommitExpectation checks ctx's expectations against kv.
func failedCommitExpectation(ctx context.Context, kv KV) error {
	for _, e := range commitExpectations(ctx) {
		cur, err := kv.Get(ctx, e.key)
		if err != nil {
			if isKVKeyNotFound(err) {
				return fmt.Errorf("%w: %s removed", ErrCommitExpectationFailed, e.key)
			}
			return NewStorageError("commit_expectation", err)
		}
		if !bytes.Equal(cur, e.value) {
			return fmt.Errorf("%w: %s changed", ErrCommitExpectationFailed, e.key)
		}
	}
	return nil
}

// KVRecordStore keeps compare-and-swap records in a catalog's KV, beside
// the catalog's entries, so a catalog write can be made conditional on one
// of them (WithCommitExpectation). Its keys must not start with a prefix
// the catalog owns.
type KVRecordStore struct {
	kv KV
}

// NewKVRecordStore returns a record store over kv, the KV a catalog's
// storage runs on.
func NewKVRecordStore(kv KV) (*KVRecordStore, error) {
	if kv == nil {
		return nil, NewInvalidEntryError("kv", "KV store is required")
	}
	return &KVRecordStore{kv: kv}, nil
}

// recordKey refuses a key the catalog owns.
func recordKey(key string) ([]byte, error) {
	if key == "" {
		return nil, NewKeyEmptyError()
	}
	for _, p := range []string{PrefixCatalog, PrefixIndex, PrefixPendingDeletion} {
		if strings.HasPrefix(key, p) {
			return nil, NewKeyInvalidError(key, "the key is in a namespace the catalog owns")
		}
	}
	return []byte(key), nil
}

// Get returns the record stored under key; a missing record is a
// *KVKeyNotFoundError.
func (r *KVRecordStore) Get(ctx context.Context, key string) ([]byte, error) {
	k, err := recordKey(key)
	if err != nil {
		return nil, err
	}
	return r.kv.Get(ctx, k)
}

// PutIfAbsent stores value under key when no record is stored there, and
// reports whether it did. Like a catalog write, it is conditional on ctx's
// commit expectations (WithCommitExpectation): when one no longer holds it
// stores nothing and returns ErrCommitExpectationFailed.
func (r *KVRecordStore) PutIfAbsent(ctx context.Context, key string, value []byte) (bool, error) {
	k, err := recordKey(key)
	if err != nil {
		return false, err
	}
	batch := &KVBatch{}
	batch.expectAbsent(k)
	batch.Set(k, value)
	return applyRecord(ctx, r.kv, batch)
}

// CompareAndDelete removes the record under key when it holds expected, and
// reports whether it did. Like a catalog write, it is conditional on ctx's
// commit expectations (WithCommitExpectation): when one no longer holds it
// removes nothing and returns ErrCommitExpectationFailed.
func (r *KVRecordStore) CompareAndDelete(ctx context.Context, key string, expected []byte) (bool, error) {
	k, err := recordKey(key)
	if err != nil {
		return false, err
	}
	batch := &KVBatch{}
	batch.expectValue(k, expected)
	batch.Delete(k)
	return applyRecord(ctx, r.kv, batch)
}

// applyRecord applies a conditional record batch, made conditional on ctx's
// commit expectations too. A failed condition on the record is false, not
// an error; a failed commit expectation is ErrCommitExpectationFailed.
func applyRecord(ctx context.Context, kv KV, batch *KVBatch) (bool, error) {
	addCommitExpectations(ctx, batch)
	if err := kv.Apply(ctx, batch); err != nil {
		if isKVConflict(err) {
			if expErr := failedCommitExpectation(ctx, kv); expErr != nil {
				return false, expErr
			}
			return false, nil
		}
		return false, err
	}
	return true, nil
}
