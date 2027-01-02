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
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	qkvstore "github.com/jeremyhahn/go-qrdb/pkg/kvstore"
	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	qrdbtransport "github.com/jeremyhahn/go-qrdb/sdk/go/transport"

	dberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
)

// errParamStorage is the storage failure the parameter tests inject.
var errParamStorage = errors.New("raft unavailable")

// paramTransport is a client transport over go-qrdb's in-memory store. fail,
// when set, may refuse a call by its verb; refuse, when set, may refuse a
// write by the value written; lose, when set, may return an error for a write
// by its value after the store applied it. Parameters declare no index, so the index client
// is nil.
type paramTransport struct {
	qrdbtransport.IndexClient
	mem    *qkvstore.MemoryKVStore
	fail   func(verb string) error
	refuse func(value []byte) error
	lose   func(value []byte) error
}

// checkWrite applies fail to the verb and refuse to the value of a write.
func (p *paramTransport) checkWrite(verb string, value []byte) error {
	if err := p.check(verb); err != nil {
		return err
	}
	if p.refuse == nil {
		return nil
	}
	return p.refuse(value)
}

// answer is the store's answer to a write it applied: nil, or the error lose
// puts in its place.
func (p *paramTransport) answer(value []byte) error {
	if p.lose == nil {
		return nil
	}
	return p.lose(value)
}

// errorForParam returns cause for every write of the record of the parameter
// at path.
func errorForParam(path string, cause error) func([]byte) error {
	marker := []byte(`"path":"` + path + `"`)
	return func(value []byte) error {
		if bytes.Contains(value, marker) {
			return cause
		}
		return nil
	}
}

// refuseParam refuses every write of the record of the parameter at path, and
// marks the refusal as one that proves nothing was written.
func refuseParam(path string) func([]byte) error {
	return errorForParam(path, fmt.Errorf("%w: %w", errParamStorage, qkvstore.ErrNotApplied))
}

func (p *paramTransport) check(verb string) error {
	if p.fail == nil {
		return nil
	}
	return p.fail(verb)
}

func (p *paramTransport) Connect(context.Context) error                   { return nil }
func (p *paramTransport) Close() error                                    { return nil }
func (p *paramTransport) Healthy(context.Context) bool                    { return true }
func (p *paramTransport) Request(context.Context, string, any, any) error { return nil }

func (p *paramTransport) Get(ctx context.Context, key string, _ ...qrdbtransport.ReadOption) ([]byte, error) {
	if err := p.check("get"); err != nil {
		return nil, err
	}
	value, err := p.mem.Get(ctx, key)
	if err == nil && value == nil {
		return nil, &qrdbtransport.KeyNotFoundError{Key: key}
	}
	return value, err
}

func (p *paramTransport) Put(ctx context.Context, key string, value []byte, _ ...qrdbtransport.WriteOption) error {
	if err := p.checkWrite("put", value); err != nil {
		return err
	}
	if err := p.mem.Put(ctx, key, value); err != nil {
		return err
	}
	return p.answer(value)
}

func (p *paramTransport) Delete(ctx context.Context, key string, _ ...qrdbtransport.WriteOption) error {
	if err := p.check("delete"); err != nil {
		return err
	}
	return p.mem.Delete(ctx, key)
}

func (p *paramTransport) List(ctx context.Context, prefix string, _ ...qrdbtransport.ReadOption) ([]string, error) {
	return p.mem.List(ctx, prefix)
}

func (p *paramTransport) Scan(ctx context.Context, prefix string, _ ...qrdbtransport.ReadOption) (map[string][]byte, error) {
	if err := p.check("scan"); err != nil {
		return nil, err
	}
	out := make(map[string][]byte)
	err := p.mem.Scan(ctx, prefix, func(key string, value []byte) error {
		out[key] = value
		return nil
	})
	return out, err
}

func (p *paramTransport) Exists(ctx context.Context, key string, _ ...qrdbtransport.ReadOption) (bool, error) {
	return p.mem.Exists(ctx, key)
}

func (p *paramTransport) PutIfAbsent(ctx context.Context, key string, value []byte) (bool, error) {
	if err := p.checkWrite("putIfAbsent", value); err != nil {
		return false, err
	}
	stored, err := p.mem.PutIfAbsent(ctx, key, value)
	if err != nil || !stored {
		return stored, err
	}
	if err := p.answer(value); err != nil {
		return false, err
	}
	return true, nil
}

func (p *paramTransport) CompareAndDelete(ctx context.Context, key string, expected []byte) (bool, error) {
	return p.mem.CompareAndDelete(ctx, key, expected)
}

func (p *paramTransport) CompareAndSwap(ctx context.Context, key string, expected, next []byte) (bool, error) {
	return p.mem.CompareAndSwap(ctx, key, expected, next)
}

// paramProvider serves one transport's client for every shard.
type paramProvider struct {
	transport qrdbtransport.Transport
	err       error
}

func (p *paramProvider) ForShard(uint64) (*qrdbsdk.Client, error) {
	if p.err != nil {
		return nil, p.err
	}
	return qrdbsdk.NewClient(p.transport)
}

func (p *paramProvider) Close() error { return nil }

// openParams returns a parameter manager over an empty in-memory store, and
// the transport that store is reached through.
func openParams(t *testing.T) (*kvParameterManager, *paramTransport) {
	t.Helper()
	tr := &paramTransport{mem: qkvstore.NewMemoryKVStore()}
	return newKVParameterManager(&paramProvider{transport: tr}, 1, createTestLogger(t)), tr
}

// failOn refuses the calls of one verb.
func failOn(verb string) func(string) error {
	return func(v string) error {
		if v == verb {
			return errParamStorage
		}
		return nil
	}
}

// storeParams stores each path with its own path as the value.
func storeParams(t *testing.T, pm *kvParameterManager, tags map[string]string, paths ...string) {
	t.Helper()
	for _, path := range paths {
		meta := &interfaces.ParameterMetadata{Type: "string", Tags: tags}
		require.NoError(t, pm.Store(context.Background(), path, []byte(path), meta, false))
	}
}

// damage overwrites every stored parameter with bytes that are not a record.
func damage(t *testing.T, tr *paramTransport) {
	t.Helper()
	keys, err := tr.mem.List(context.Background(), parameterEntityType)
	require.NoError(t, err)
	require.NotEmpty(t, keys)
	for _, key := range keys {
		require.NoError(t, tr.mem.Put(context.Background(), key, []byte("{not json")))
	}
}

func requireParamCode(t *testing.T, err error, code dberrors.ErrorCode) {
	t.Helper()
	var qbErr *dberrors.QBError
	require.ErrorAs(t, err, &qbErr)
	require.Equal(t, code, qbErr.Code, "%v", err)
}

func TestKVParameterManager_StoreThenGet(t *testing.T) {
	pm, _ := openParams(t)
	ctx := context.Background()
	meta := &interfaces.ParameterMetadata{
		Type:       "SecureString",
		Tags:       map[string]string{"env": "prod"},
		TTLSeconds: 3600,
	}
	require.NoError(t, pm.Store(ctx, "/app/secret", []byte("v"), meta, false))

	value, got, err := pm.Get(ctx, "/app/secret", false)
	require.NoError(t, err)
	assert.Equal(t, []byte("v"), value)
	assert.Equal(t, "SecureString", got.Type)
	assert.Equal(t, "prod", got.Tags["env"])
	assert.False(t, got.CreatedAt.IsZero())
	require.NotNil(t, got.ExpiresAt)
	assert.WithinDuration(t, time.Now().Add(time.Hour), *got.ExpiresAt, time.Minute)
}

func TestKVParameterManager_StoreWithoutMetadataUsesDefaults(t *testing.T) {
	pm, _ := openParams(t)
	pm.logger = nil // a manager without a logger works too
	ctx := context.Background()
	require.NoError(t, pm.Store(ctx, "/a", []byte("v"), nil, false))
	_, meta, err := pm.Get(ctx, "/a", false)
	require.NoError(t, err)
	assert.Equal(t, "string", meta.Type)
	require.NoError(t, pm.Delete(ctx, "/a"))
	require.NoError(t, pm.Close())
}

func TestKVParameterManager_StoreRefusesAnEmptyPath(t *testing.T) {
	pm, _ := openParams(t)
	requireParamCode(t, pm.Store(context.Background(), "", []byte("v"), nil, false), dberrors.NewParameterNotFoundError("").Code)
}

func TestKVParameterManager_StoreOverwriteDecidesAnExistingPath(t *testing.T) {
	pm, _ := openParams(t)
	ctx := context.Background()
	require.NoError(t, pm.Store(ctx, "/a", []byte("one"), nil, false))

	requireParamCode(t, pm.Store(ctx, "/a", []byte("two"), nil, false), dberrors.NewParameterExistsError("").Code)
	value, _, err := pm.Get(ctx, "/a", false)
	require.NoError(t, err)
	assert.Equal(t, []byte("one"), value, "the refused write changed the parameter")

	require.NoError(t, pm.Store(ctx, "/a", []byte("two"), nil, true))
	value, _, err = pm.Get(ctx, "/a", false)
	require.NoError(t, err)
	assert.Equal(t, []byte("two"), value)
}

// Of concurrent writers that may not overwrite, one stores its value and the
// others are told the parameter exists.
func TestKVParameterManager_ConcurrentCreateHasOneWinner(t *testing.T) {
	pm, _ := openParams(t)
	ctx := context.Background()
	var winner atomic.Value
	var wins atomic.Int32
	var wg sync.WaitGroup
	for i := range 16 {
		wg.Go(func() {
			value := fmt.Sprint(i)
			err := pm.Store(ctx, "/a", []byte(value), nil, false)
			if err == nil {
				wins.Add(1)
				winner.Store(value)
				return
			}
			var qbErr *dberrors.QBError
			if !errors.As(err, &qbErr) || qbErr.Code != dberrors.NewParameterExistsError("").Code {
				t.Errorf("Store = %v, want the parameter-exists refusal", err)
			}
		})
	}
	wg.Wait()
	require.Equal(t, int32(1), wins.Load())
	value, _, err := pm.Get(ctx, "/a", false)
	require.NoError(t, err)
	assert.Equal(t, winner.Load(), string(value))
}

// A storage failure is an internal error: never "not found", an empty listing
// or a write that goes ahead.
func TestKVParameterManager_StorageFailureIsReported(t *testing.T) {
	ctx := context.Background()
	calls := map[string]struct {
		verb string
		call func(pm *kvParameterManager) error
	}{
		"create": {"putIfAbsent", func(pm *kvParameterManager) error {
			return pm.Store(ctx, "/new", []byte("v"), nil, false)
		}},
		"overwrite, reading the holder": {"get", func(pm *kvParameterManager) error {
			return pm.Store(ctx, "/a", []byte("v"), nil, true)
		}},
		"overwrite, writing": {"put", func(pm *kvParameterManager) error {
			return pm.Store(ctx, "/a", []byte("v"), nil, true)
		}},
		"get": {"get", func(pm *kvParameterManager) error {
			_, _, err := pm.Get(ctx, "/a", false)
			return err
		}},
		"delete, reading": {"get", func(pm *kvParameterManager) error { return pm.Delete(ctx, "/a") }},
		"delete":          {"delete", func(pm *kvParameterManager) error { return pm.Delete(ctx, "/a") }},
		"list": {"scan", func(pm *kvParameterManager) error {
			_, _, err := pm.List(ctx, "", true, 10, "")
			return err
		}},
		"search": {"scan", func(pm *kvParameterManager) error {
			_, _, err := pm.SearchByTags(ctx, nil, "", 10, "")
			return err
		}},
	}
	for name, tc := range calls {
		t.Run(name, func(t *testing.T) {
			pm, tr := openParams(t)
			storeParams(t, pm, nil, "/a")
			tr.fail = failOn(tc.verb)
			err := tc.call(pm)
			requireParamCode(t, err, dberrors.ErrInternal)
			assert.ErrorIs(t, err, errParamStorage)

			tr.fail = nil
			value, _, err := pm.Get(ctx, "/a", false)
			require.NoError(t, err)
			assert.Equal(t, []byte("/a"), value, "the failed call changed the parameter")
		})
	}
}

// Every operation refuses once the manager is closed, and reports a client it
// cannot get.
func TestKVParameterManager_RefusesWhenClosedOrWithoutAClient(t *testing.T) {
	ctx := context.Background()
	calls := map[string]func(pm *kvParameterManager) error{
		"store":  func(pm *kvParameterManager) error { return pm.Store(ctx, "/a", nil, nil, false) },
		"delete": func(pm *kvParameterManager) error { return pm.Delete(ctx, "/a") },
		"get": func(pm *kvParameterManager) error {
			_, _, err := pm.Get(ctx, "/a", false)
			return err
		},
		"list": func(pm *kvParameterManager) error {
			_, _, err := pm.List(ctx, "", true, 10, "")
			return err
		},
		"search": func(pm *kvParameterManager) error {
			_, _, err := pm.SearchByTags(ctx, nil, "", 10, "")
			return err
		},
	}
	for name, call := range calls {
		t.Run(name, func(t *testing.T) {
			pm, _ := openParams(t)
			require.NoError(t, pm.Close())
			require.NoError(t, pm.Close(), "a second Close is harmless")
			requireParamCode(t, call(pm), dberrors.ErrUnavailable)

			noClient := newKVParameterManager(&paramProvider{err: errParamStorage}, 1, createTestLogger(t))
			err := call(noClient)
			requireParamCode(t, err, dberrors.ErrInternal)
			assert.ErrorIs(t, err, errParamStorage)
		})
	}
}

func TestKVParameterManager_MissingParameterIsNotFound(t *testing.T) {
	pm, _ := openParams(t)
	ctx := context.Background()
	want := dberrors.NewParameterNotFoundError("").Code
	_, _, err := pm.Get(ctx, "/missing", false)
	requireParamCode(t, err, want)
	requireParamCode(t, pm.Delete(ctx, "/missing"), want)

	storeParams(t, pm, nil, "/a")
	require.NoError(t, pm.Delete(ctx, "/a"))
	_, _, err = pm.Get(ctx, "/a", false)
	requireParamCode(t, err, want)
}

func TestKVParameterManager_ExpiredParameterIsRefusedAndNotFoundByTag(t *testing.T) {
	pm, _ := openParams(t)
	ctx := context.Background()
	past := time.Now().Add(-time.Hour)
	meta := &interfaces.ParameterMetadata{Tags: map[string]string{"env": "prod"}, ExpiresAt: &past}
	require.NoError(t, pm.Store(ctx, "/old", []byte("v"), meta, false))
	storeParams(t, pm, map[string]string{"env": "prod"}, "/new")

	_, _, err := pm.Get(ctx, "/old", false)
	requireParamCode(t, err, dberrors.NewParameterExpiredError("", past).Code)
	paths, _, err := pm.SearchByTags(ctx, map[string]string{"env": "prod"}, "", 10, "")
	require.NoError(t, err)
	assert.Equal(t, []string{"/new"}, paths)
}

// A damaged record is an error to read, and it does not take the readable
// ones out of a listing.
func TestKVParameterManager_DamagedRecord(t *testing.T) {
	pm, tr := openParams(t)
	ctx := context.Background()
	storeParams(t, pm, nil, "/bad")
	damage(t, tr)
	storeParams(t, pm, nil, "/good")

	_, _, err := pm.Get(ctx, "/bad", false)
	requireParamCode(t, err, dberrors.ErrInternal)
	paths, _, err := pm.List(ctx, "", true, 10, "")
	require.NoError(t, err)
	assert.Equal(t, []string{"/good"}, paths)
}

func TestKVParameterManager_List(t *testing.T) {
	pm, _ := openParams(t)
	ctx := context.Background()
	storeParams(t, pm, nil, "/app/c", "/app/a", "/app/b", "/app/sub/d", "/other/e")
	for name, tc := range map[string]struct {
		prefix     string
		recursive  bool
		limit      int
		cursor     string
		want       []string
		nextCursor string
	}{
		"prefix":            {"/app/", true, 10, "", []string{"/app/a", "/app/b", "/app/c", "/app/sub/d"}, ""},
		"everything":        {"", true, 0, "", []string{"/app/a", "/app/b", "/app/c", "/app/sub/d", "/other/e"}, ""},
		"direct children":   {"/app/", false, 10, "", []string{"/app/a", "/app/b", "/app/c"}, ""},
		"first page":        {"/app/", true, 2, "", []string{"/app/a", "/app/b"}, "/app/b"},
		"last page":         {"/app/", true, 2, "/app/b", []string{"/app/c", "/app/sub/d"}, ""},
		"cursor since gone": {"/app/", true, 10, "/app/bb", []string{"/app/c", "/app/sub/d"}, ""},
		"no match":          {"/none/", true, 10, "", nil, ""},
	} {
		t.Run(name, func(t *testing.T) {
			paths, next, err := pm.List(ctx, tc.prefix, tc.recursive, tc.limit, tc.cursor)
			require.NoError(t, err)
			assert.ElementsMatch(t, tc.want, paths)
			assert.IsIncreasing(t, append([]string{""}, append(paths, "~")...))
			assert.Equal(t, tc.nextCursor, next)
		})
	}
}

// Two tenants' parameters of one name are two records, and a listing under
// one tenant's prefix holds none of the other's.
func TestKVParameterManager_TenantsAreSeparate(t *testing.T) {
	pm, _ := openParams(t)
	ctx := context.Background()
	acme, acme2 := paramTenantScopedPath("acme", "/db"), paramTenantScopedPath("acme2", "/db")
	storeParams(t, pm, nil, acme, acme2)

	paths, _, err := pm.List(ctx, paramTenantListPrefix("acme"), true, 10, "")
	require.NoError(t, err)
	assert.Equal(t, []string{acme}, paths)
	require.NoError(t, pm.Delete(ctx, acme))
	value, _, err := pm.Get(ctx, acme2, false)
	require.NoError(t, err)
	assert.Equal(t, acme2, string(value))
}

func TestKVParameterManager_Batches(t *testing.T) {
	pm, tr := openParams(t)
	ctx := context.Background()
	entries := []*interfaces.ParameterEntry{
		{Path: "/a", Value: []byte("1")},
		{Path: "/b", Value: []byte("2")},
	}
	outcomes, err := pm.StoreBatch(ctx, entries, false, nil)
	require.NoError(t, err)
	assert.Equal(t, []interfaces.StoreBatchOutcome{
		{Status: interfaces.StoreBatchStored, Created: true},
		{Status: interfaces.StoreBatchStored, Created: true},
	}, outcomes)

	results, errs, err := pm.GetBatch(ctx, []string{"/a", "/b", "/missing"}, false)
	require.NoError(t, err)
	assert.Len(t, results, 2)
	assert.Equal(t, []byte("2"), results["/b"].Value)
	assert.Len(t, errs, 1)
	assert.Contains(t, errs, "/missing")

	deleted, errs, err := pm.DeleteBatch(ctx, []string{"/a", "/missing"})
	require.NoError(t, err)
	assert.Equal(t, map[string]bool{"/a": true, "/missing": false}, deleted)
	assert.Len(t, errs, 1)

	tr.fail = failOn("putIfAbsent")
	_, err = pm.StoreBatch(ctx, entries, false, nil)
	require.ErrorIs(t, err, errParamStorage)
}

// A batch whose second parameter the store refuses stores the first, reports
// the second failed and the third not tried, and leaves both unstored.
func TestKVParameterManager_StoreBatchStopsAtFirstFailure(t *testing.T) {
	pm, tr := openParams(t)
	ctx := context.Background()
	tr.refuse = refuseParam("/b")
	entries := []*interfaces.ParameterEntry{
		{Path: "/a", Value: []byte("1")},
		{Path: "/b", Value: []byte("2")},
		{Path: "/c", Value: []byte("3")},
	}

	outcomes, err := pm.StoreBatch(ctx, entries, true, nil)
	require.ErrorIs(t, err, errParamStorage)
	require.Len(t, outcomes, 3)
	assert.Equal(t, interfaces.StoreBatchStored, outcomes[0].Status)
	assert.NoError(t, outcomes[0].Err)
	assert.Equal(t, interfaces.StoreBatchFailed, outcomes[1].Status)
	assert.ErrorIs(t, outcomes[1].Err, errParamStorage)
	assert.Equal(t, interfaces.StoreBatchOutcome{Status: interfaces.StoreBatchNotTried}, outcomes[2])

	value, _, err := pm.Get(ctx, "/a", false)
	require.NoError(t, err)
	assert.Equal(t, []byte("1"), value)
	for _, path := range []string{"/b", "/c"} {
		_, _, err := pm.Get(ctx, path, false)
		requireParamCode(t, err, dberrors.ErrNotFound)
	}
}

// A path that occurs twice in one batch has an outcome at each position.
func TestKVParameterManager_StoreBatchSamePathTwice(t *testing.T) {
	pm, _ := openParams(t)
	ctx := context.Background()
	entries := []*interfaces.ParameterEntry{
		{Path: "/a", Value: []byte("first")},
		{Path: "/a", Value: []byte("second")},
	}

	outcomes, err := pm.StoreBatch(ctx, entries, true, nil)
	require.NoError(t, err)
	assert.Equal(t, []interfaces.StoreBatchOutcome{
		{Status: interfaces.StoreBatchStored, Created: true},
		{Status: interfaces.StoreBatchStored, Created: false},
	}, outcomes)
	value, _, err := pm.Get(ctx, "/a", false)
	require.NoError(t, err)
	assert.Equal(t, []byte("second"), value)
}

// An error of the write itself leaves the parameter unconfirmed, whether the
// write creates it or replaces one: here the store holds the value.
func TestKVParameterManager_StoreBatchLostAnswerIsUnconfirmed(t *testing.T) {
	for name, cause := range map[string]error{
		"deadline":  context.DeadlineExceeded,
		"cancelled": context.Canceled,
		"storage":   errParamStorage,
		"timeout":   &dberrors.QBError{Code: dberrors.ErrTimeout, Op: "raft.Propose"},
	} {
		for _, replaces := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s replaces=%t", name, replaces), func(t *testing.T) {
				pm, tr := openParams(t)
				ctx := context.Background()
				if replaces {
					storeParams(t, pm, nil, "/b")
				}
				tr.lose = errorForParam("/b", cause)
				outcomes, err := pm.StoreBatch(ctx, []*interfaces.ParameterEntry{
					{Path: "/a", Value: []byte("1")},
					{Path: "/b", Value: []byte("2")},
					{Path: "/c", Value: []byte("3")},
				}, true, nil)
				require.ErrorIs(t, err, cause)
				require.Len(t, outcomes, 3)
				assert.Equal(t, interfaces.StoreBatchStored, outcomes[0].Status)
				assert.Equal(t, interfaces.StoreBatchUnconfirmed, outcomes[1].Status)
				assert.ErrorIs(t, outcomes[1].Err, cause)
				assert.Equal(t, interfaces.StoreBatchNotTried, outcomes[2].Status)

				value, _, err := pm.Get(ctx, "/b", false)
				require.NoError(t, err)
				assert.Equal(t, []byte("2"), value, "the store applied the write")
			})
		}
	}
}

// An error that proves nothing was written is a failure, not an unconfirmed
// write.
func TestKVParameterManager_StoreBatchRefusalIsFailed(t *testing.T) {
	entries := func(path string) []*interfaces.ParameterEntry {
		return []*interfaces.ParameterEntry{{Path: path, Value: []byte("new")}}
	}
	requireFailed := func(t *testing.T, outcomes []interfaces.StoreBatchOutcome, err error) {
		t.Helper()
		require.Error(t, err)
		require.Len(t, outcomes, 1)
		assert.Equal(t, interfaces.StoreBatchFailed, outcomes[0].Status)
	}
	for name, cause := range map[string]error{
		"not applied":  qkvstore.ErrNotApplied,
		"forbidden":    &dberrors.QBError{Code: dberrors.ErrForbidden, Op: "tenant.guard"},
		"unauthorized": &dberrors.QBError{Code: dberrors.ErrUnauthorized, Op: "auth"},
		"cross tenant": &dberrors.QBError{Code: dberrors.ErrCrossTenantAccess, Op: "tenant.guard"},
		"validation":   &dberrors.QBError{Code: dberrors.ErrValidation, Op: "kv.Put"},
	} {
		t.Run(name, func(t *testing.T) {
			pm, tr := openParams(t)
			tr.refuse = errorForParam("/a", cause)
			outcomes, err := pm.StoreBatch(context.Background(), entries("/a"), true, nil)
			requireFailed(t, outcomes, err)
		})
	}
	t.Run("the parameter exists", func(t *testing.T) {
		pm, _ := openParams(t)
		storeParams(t, pm, nil, "/a")
		outcomes, err := pm.StoreBatch(context.Background(), entries("/a"), false, nil)
		requireFailed(t, outcomes, err)
		requireParamCode(t, err, dberrors.ErrAlreadyExists)
	})
	t.Run("no path", func(t *testing.T) {
		pm, _ := openParams(t)
		outcomes, err := pm.StoreBatch(context.Background(), entries(""), true, nil)
		requireFailed(t, outcomes, err)
	})
	t.Run("closed manager", func(t *testing.T) {
		pm, _ := openParams(t)
		require.NoError(t, pm.Close())
		outcomes, err := pm.StoreBatch(context.Background(), entries("/a"), true, nil)
		requireFailed(t, outcomes, err)
	})
}

func TestKVParameterManager_SearchByTags(t *testing.T) {
	pm, _ := openParams(t)
	ctx := context.Background()
	storeParams(t, pm, map[string]string{"env": "prod", "tier": "db"}, "/app/a", "/app/b")
	storeParams(t, pm, map[string]string{"env": "prod", "tier": "web"}, "/app/c", "/other/d")
	storeParams(t, pm, map[string]string{"env": "dev"}, "/app/e")
	for name, tc := range map[string]struct {
		tags       map[string]string
		limit      int
		cursor     string
		want       string
		nextCursor string
	}{
		"one tag":     {map[string]string{"env": "prod"}, 10, "", "/app/a /app/b /app/c", ""},
		"every tag":   {map[string]string{"env": "prod", "tier": "db"}, 10, "", "/app/a /app/b", ""},
		"no tags":     {nil, 10, "", "/app/a /app/b /app/c /app/e", ""},
		"no match":    {map[string]string{"env": "test"}, 10, "", "", ""},
		"first page":  {map[string]string{"env": "prod"}, 2, "", "/app/a /app/b", "/app/b"},
		"second page": {map[string]string{"env": "prod"}, 2, "/app/b", "/app/c", ""},
	} {
		t.Run(name, func(t *testing.T) {
			paths, next, err := pm.SearchByTags(ctx, tc.tags, "/app/", tc.limit, tc.cursor)
			require.NoError(t, err)
			assert.Equal(t, tc.want, strings.Join(paths, " "))
			assert.Equal(t, tc.nextCursor, next)
		})
	}
}

func TestKVParameterManager_GetBackendType(t *testing.T) {
	pm, _ := openParams(t)
	assert.Equal(t, "kv", pm.GetBackendType())
}
