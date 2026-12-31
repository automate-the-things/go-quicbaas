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
)

// catalogKeyReader reads one key; transport.KVClient satisfies it.
type catalogKeyReader interface {
	Get(ctx context.Context, key string, opts ...transport.ReadOption) ([]byte, error)
}

// catalogBatchMu serializes every commit of the batch fallback in the
// process, so a request's compares and its batch are one step for every
// other catalog writer.
var catalogBatchMu sync.Mutex

// catalogKeyPrefix is the object catalog's keyspace on the platform shard.
var catalogKeyPrefix = []byte(catalog.DefaultQRDBNamespace)

// lockCatalogKeys holds catalogBatchMu when any of keys is in the object
// catalog's keyspace and returns its release. Every raw write to catalog
// keys outside catalogBatchTransactor (live restore) takes it, so no such
// write lands between the fallback's compares and its batch.
func lockCatalogKeys(keys ...[]byte) (unlock func()) {
	for _, key := range keys {
		if bytes.HasPrefix(key, catalogKeyPrefix) {
			catalogBatchMu.Lock()
			return catalogBatchMu.Unlock
		}
	}
	return func() {}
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
// them itself: under catalogBatchMu it reads each compared key, and applies
// the batch only if every compare holds, else it reports the transaction
// not succeeded and writes nothing. Every other raw write to the catalog
// keyspace of a standalone node, live restore through backupLiveStorage,
// takes the same lock (lockCatalogKeys), so holding it across the check and
// the batch makes them atomic for every catalog writer. The compares the catalog sends
// are supported: a value equal to the bytes read, version 0 for a key that
// must be absent, and version greater than 0 for a key that must exist (the
// guard of an expected empty value). Any other compare, and any failure
// branch, is refused rather than applied without its guard.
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
	if len(req.Compares) > 0 && c.kv == nil {
		return nil, errors.New("object catalog: batch: conditional transaction without a key reader")
	}
	if len(req.SuccessOps) == 0 && len(req.Compares) == 0 {
		return &transport.TransactionResponse{Succeeded: true}, nil
	}

	catalogBatchMu.Lock()
	defer catalogBatchMu.Unlock()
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
