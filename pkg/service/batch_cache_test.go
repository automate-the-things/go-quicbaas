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

package service

import (
	"context"
	stderrors "errors"
	"strings"
	"testing"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	"github.com/jeremyhahn/go-qrdb/sdk/go/transport"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

const (
	cachedOldValue = `{"v":"old"}`
	cachedNewValue = `{"v":"new"}`
)

var errCommitReplyLost = stderrors.New("commit reply lost")

// lostReplyTransport applies every write to the map, but reports the batch
// call numbered failBatch (counted from 1) as failed: the caller cannot tell
// whether that write was committed.
type lostReplyTransport struct {
	*kvMapTransport
	failBatch  int
	batchCalls int
	failTx     bool
	failKV     bool
}

// Put stores the value and, with failKV set, reports the write as failed.
func (t *lostReplyTransport) Put(_ context.Context, key string, value []byte, _ ...transport.WriteOption) error {
	t.storeMu.Lock()
	defer t.storeMu.Unlock()
	t.store[key] = value
	if t.failKV {
		return errCommitReplyLost
	}
	return nil
}

// Delete removes the value and, with failKV set, reports the write as failed.
func (t *lostReplyTransport) Delete(_ context.Context, key string, _ ...transport.WriteOption) error {
	t.storeMu.Lock()
	defer t.storeMu.Unlock()
	delete(t.store, key)
	if t.failKV {
		return errCommitReplyLost
	}
	return nil
}

func (t *lostReplyTransport) ExecuteBatch(ctx context.Context, ops []transport.Op, opts ...transport.WriteOption) (*transport.BatchResponse, error) {
	resp, err := t.kvMapTransport.ExecuteBatch(ctx, ops, opts...)
	t.batchCalls++
	if t.batchCalls == t.failBatch {
		return nil, errCommitReplyLost
	}
	return resp, err
}

// ExecuteTransaction applies the transaction and, with failTx set, reports it
// as failed.
func (t *lostReplyTransport) ExecuteTransaction(ctx context.Context, req *transport.TransactionRequest, opts ...transport.WriteOption) (*transport.TransactionResponse, error) {
	resp, err := t.kvMapTransport.ExecuteTransaction(ctx, req, opts...)
	if t.failTx {
		return nil, errCommitReplyLost
	}
	return resp, err
}

// cachedKVFixture is a service with a cache over an in-memory store.
type cachedKVFixture struct {
	svc   QuicBaaS
	kv    *lostReplyTransport
	cache *kvAuthCacheMock
	ctx   context.Context
}

func newCachedKVFixture(t *testing.T) *cachedKVFixture {
	t.Helper()
	kv := &lostReplyTransport{kvMapTransport: newKVMapTransport()}
	client, err := qrdbsdk.NewClient(kv)
	require.NoError(t, err)
	provider := &svcBoostMockQRDBProvider{client: client, transport: kv.svcBoostMockTransport}
	svc := createTestService(t, withQRDBClientProvider(provider))
	t.Cleanup(func() { svc.Close() })
	cache := newKVAuthCacheMock()
	svc.(*quicBaaS).cacheManager = cache
	return &cachedKVFixture{
		svc:   svc,
		kv:    kv,
		cache: cache,
		ctx:   tenantctx.WithTenant(context.Background(), "tenant-a"),
	}
}

// key is the storage key of user id in the fixture's tenant.
func (f *cachedKVFixture) key(t *testing.T, id uint64) []byte {
	t.Helper()
	key, err := f.svc.(*quicBaaS).keyspaceResolver.BuildKey(f.ctx, "user", id)
	require.NoError(t, err)
	return key
}

// read returns user id as an eventually consistent read sees it.
func (f *cachedKVFixture) read(shardID, id uint64) (*GetResponse, error) {
	return f.svc.Get(f.ctx, &GetRequest{EntityType: "user", ID: id, ShardID: shardID, Consistency: ConsistencyLevelEventual})
}

// seed stores the old value of user id and reads it once, so it is cached.
func (f *cachedKVFixture) seed(t *testing.T, shardID, id uint64) {
	t.Helper()
	key := f.key(t, id)
	f.kv.storeMu.Lock()
	f.kv.store[string(key)] = []byte(cachedOldValue)
	f.kv.storeMu.Unlock()
	f.requireValue(t, shardID, id, cachedOldValue)
	require.Contains(t, f.cache.data, kvCacheKey(shardID, key), "the read must have filled the cache")
}

func (f *cachedKVFixture) requireValue(t *testing.T, shardID, id uint64, want string) {
	t.Helper()
	resp, err := f.read(shardID, id)
	require.NoError(t, err)
	require.Equal(t, want, string(resp.Data), "user %d on shard %d", id, shardID)
}

func (f *cachedKVFixture) requireDeleted(t *testing.T, shardID, id uint64) {
	t.Helper()
	_, err := f.read(shardID, id)
	var qbErr *errors.QBError
	require.ErrorAs(t, err, &qbErr, "user %d on shard %d is still readable", id, shardID)
	require.Equal(t, errors.ErrNotFound, qbErr.Code)
}

func TestBatchPut_EventualReadSeesNewValue(t *testing.T) {
	f := newCachedKVFixture(t)
	f.seed(t, 1, 1)
	f.seed(t, 2, 2)

	_, err := f.svc.BatchPut(f.ctx, &BatchPutRequest{Requests: []*PutRequest{
		{EntityType: "user", ID: 1, Data: []byte(cachedNewValue)},
		{EntityType: "user", ID: 2, ShardID: 2, Data: []byte(cachedNewValue)},
	}})
	require.NoError(t, err)

	f.requireValue(t, 1, 1, cachedNewValue)
	f.requireValue(t, 2, 2, cachedNewValue)
}

func TestBatchDelete_EventualReadSeesDelete(t *testing.T) {
	f := newCachedKVFixture(t)
	f.seed(t, 1, 1)
	f.seed(t, 2, 2)

	_, err := f.svc.BatchDelete(f.ctx, &BatchDeleteRequest{Requests: []*DeleteRequest{
		{EntityType: "user", ID: 1},
		{EntityType: "user", ID: 2, ShardID: 2},
	}})
	require.NoError(t, err)

	f.requireDeleted(t, 1, 1)
	f.requireDeleted(t, 2, 2)
}

// A batch whose second shard group fails has committed the first group, and
// may have committed the second: neither may be served from the cache. The
// third group was never sent, so its cached value stays.
func TestBatchPut_SecondGroupFails_EventualReadSeesNewValue(t *testing.T) {
	f := newCachedKVFixture(t)
	f.seed(t, 1, 1)
	f.seed(t, 2, 2)
	f.seed(t, 3, 3)
	f.kv.failBatch = 2

	_, err := f.svc.BatchPut(f.ctx, &BatchPutRequest{Requests: []*PutRequest{
		{EntityType: "user", ID: 1, ShardID: 1, Data: []byte(cachedNewValue)},
		{EntityType: "user", ID: 2, ShardID: 2, Data: []byte(cachedNewValue)},
		{EntityType: "user", ID: 3, ShardID: 3, Data: []byte(cachedNewValue)},
	}})
	require.ErrorIs(t, err, errCommitReplyLost)

	f.requireValue(t, 1, 1, cachedNewValue)
	f.requireValue(t, 2, 2, cachedNewValue)
	require.Contains(t, f.cache.data, kvCacheKey(3, f.key(t, 3)))
}

func TestBatchDelete_SecondGroupFails_EventualReadSeesDelete(t *testing.T) {
	f := newCachedKVFixture(t)
	f.seed(t, 1, 1)
	f.seed(t, 2, 2)
	f.kv.failBatch = 2

	_, err := f.svc.BatchDelete(f.ctx, &BatchDeleteRequest{Requests: []*DeleteRequest{
		{EntityType: "user", ID: 1, ShardID: 1},
		{EntityType: "user", ID: 2, ShardID: 2},
	}})
	require.ErrorIs(t, err, errCommitReplyLost)

	f.requireDeleted(t, 1, 1)
	f.requireDeleted(t, 2, 2)
}

// A BatchExecute that reports a failure may still have been committed.
func TestBatchExecute_CommitFails_EventualReadSeesNewValue(t *testing.T) {
	f := newCachedKVFixture(t)
	f.seed(t, 1, 1)
	f.seed(t, 1, 2)
	f.kv.failBatch = 1
	prefix, err := f.svc.(*quicBaaS).keyspaceResolver.BuildPrefix(f.ctx, "user")
	require.NoError(t, err)
	itemKey := func(id uint64) string { return strings.TrimPrefix(string(f.key(t, id)), string(prefix)) }

	_, err = f.svc.BatchExecute(f.ctx, &BatchExecuteRequest{Operations: []*BatchExecuteOperation{
		{Type: BatchExecutePut, EntityType: "user", Key: itemKey(1), Value: []byte(cachedNewValue)},
		{Type: BatchExecuteDelete, EntityType: "user", Key: itemKey(2)},
	}})
	require.ErrorIs(t, err, errCommitReplyLost)

	f.requireValue(t, 1, 1, cachedNewValue)
	f.requireDeleted(t, 1, 2)
}

// branchTransaction puts user 1 and deletes user 2 when user guard exists, and
// otherwise puts user 3 and deletes user 4.
func branchTransaction(guard uint64) *TransactionRequest {
	branch := func(put, del uint64) []*TransactionOp {
		return []*TransactionOp{
			{OpType: TransactionOpTypePut, EntityType: "user", ID: put, Data: []byte(cachedNewValue)},
			{OpType: TransactionOpTypeDelete, EntityType: "user", ID: del},
		}
	}
	return &TransactionRequest{
		Compare: []*CompareCondition{
			{EntityType: "user", ID: guard, Target: CompareTargetExists, Operator: CompareOperatorEqual},
		},
		Success: branch(1, 2),
		Failure: branch(3, 4),
	}
}

// The keys of the branch that ran are read from the store again; those of the
// other branch were not written and stay cached.
func TestTransaction_EventualReadSeesBranchThatRan(t *testing.T) {
	const absentUser = 99
	tests := []struct {
		name         string
		guard        uint64
		succeeded    bool
		put, deleted uint64
		untouched    []uint64
	}{
		{name: "success branch", guard: 1, succeeded: true, put: 1, deleted: 2, untouched: []uint64{3, 4}},
		{name: "failure branch", guard: absentUser, succeeded: false, put: 3, deleted: 4, untouched: []uint64{1, 2}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newCachedKVFixture(t)
			for id := uint64(1); id <= 4; id++ {
				f.seed(t, 1, id)
			}

			resp, err := f.svc.Transaction(f.ctx, branchTransaction(tt.guard))
			require.NoError(t, err)
			require.Equal(t, tt.succeeded, resp.Succeeded)

			f.requireValue(t, 1, tt.put, cachedNewValue)
			f.requireDeleted(t, 1, tt.deleted)
			for _, id := range tt.untouched {
				require.Contains(t, f.cache.data, kvCacheKey(1, f.key(t, id)))
			}
		})
	}
}

// A transaction that reports a failure may still have been committed, and the
// caller does not learn which branch ran.
func TestTransaction_CommitFails_EventualReadSeesNewValue(t *testing.T) {
	const absentUser = 99
	for name, tt := range map[string]struct{ guard, put, deleted uint64 }{
		"success branch": {guard: 1, put: 1, deleted: 2},
		"failure branch": {guard: absentUser, put: 3, deleted: 4},
	} {
		t.Run(name, func(t *testing.T) {
			f := newCachedKVFixture(t)
			for id := uint64(1); id <= 4; id++ {
				f.seed(t, 1, id)
			}
			f.kv.failTx = true

			_, err := f.svc.Transaction(f.ctx, branchTransaction(tt.guard))
			require.ErrorIs(t, err, errCommitReplyLost)

			f.requireValue(t, 1, tt.put, cachedNewValue)
			f.requireDeleted(t, 1, tt.deleted)
		})
	}
}

// A put or a delete that reports a failure may still have been committed, so
// the cached value is dropped on every error the store returns.
func TestPutDelete_CommitFails_EventualReadSeesNewValue(t *testing.T) {
	stored := uint64(1)
	for name, expected := range map[string]*uint64{"unconditional": nil, "expected version": &stored} {
		t.Run(name, func(t *testing.T) {
			f := newCachedKVFixture(t)
			f.seed(t, 1, 1)
			f.seed(t, 1, 2)
			f.kv.failKV, f.kv.failTx = true, true

			_, err := f.svc.Put(f.ctx, &PutRequest{EntityType: "user", ID: 1, Data: []byte(cachedNewValue), ExpectedVersion: expected})
			require.ErrorIs(t, err, errCommitReplyLost)
			_, err = f.svc.Delete(f.ctx, &DeleteRequest{EntityType: "user", ID: 2, ExpectedVersion: expected})
			require.ErrorIs(t, err, errCommitReplyLost)

			f.requireValue(t, 1, 1, cachedNewValue)
			f.requireDeleted(t, 1, 2)
		})
	}
}
