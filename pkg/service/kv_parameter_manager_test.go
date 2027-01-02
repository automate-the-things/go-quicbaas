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

	dberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// errParamStorage is the storage failure the parameter tests inject.
var errParamStorage = errors.New("raft unavailable")

// paramStore is a parameter store over go-qrdb's in-memory store. fail, when
// set, may refuse a call by its verb; refuse, when set, may refuse a write by
// the value written. Like the node's store, it answers a missing key with a
// not-found error.
type paramStore struct {
	mem    *qkvstore.MemoryKVStore
	fail   func(verb string) error
	refuse func(value []byte) error
}

// checkWrite applies fail to the verb and refuse to the value of a write.
func (p *paramStore) checkWrite(verb string, value []byte) error {
	if err := p.check(verb); err != nil {
		return err
	}
	if p.refuse == nil {
		return nil
	}
	return p.refuse(value)
}

// refuseParam refuses every write of the record of the parameter at path.
func refuseParam(path string) func([]byte) error {
	marker := []byte(`"path":"` + path + `"`)
	return func(value []byte) error {
		if bytes.Contains(value, marker) {
			return errParamStorage
		}
		return nil
	}
}

func (p *paramStore) check(verb string) error {
	if p.fail == nil {
		return nil
	}
	return p.fail(verb)
}

func (p *paramStore) Get(ctx context.Context, key string) ([]byte, error) {
	if err := p.check("get"); err != nil {
		return nil, err
	}
	value, err := p.mem.Get(ctx, key)
	if err == nil && value == nil {
		return nil, &dberrors.QBError{Code: dberrors.ErrNotFound, Op: "paramStore.Get"}
	}
	return value, err
}

func (p *paramStore) Put(ctx context.Context, key string, value []byte) error {
	if err := p.checkWrite("put", value); err != nil {
		return err
	}
	return p.mem.Put(ctx, key, value)
}

func (p *paramStore) PutIfAbsent(ctx context.Context, key string, value []byte) (bool, error) {
	if err := p.checkWrite("putIfAbsent", value); err != nil {
		return false, err
	}
	return p.mem.PutIfAbsent(ctx, key, value)
}

func (p *paramStore) Delete(ctx context.Context, key string) error {
	if err := p.check("delete"); err != nil {
		return err
	}
	return p.mem.Delete(ctx, key)
}

func (p *paramStore) List(ctx context.Context, prefix string) ([]string, error) {
	if err := p.check("list"); err != nil {
		return nil, err
	}
	return p.mem.List(ctx, prefix)
}

func (p *paramStore) Scan(ctx context.Context, prefix string, fn func(key string, value []byte) error) error {
	if err := p.check("scan"); err != nil {
		return err
	}
	return p.mem.Scan(ctx, prefix, fn)
}

func (p *paramStore) Exists(ctx context.Context, key string) (bool, error) {
	if err := p.check("exists"); err != nil {
		return false, err
	}
	return p.mem.Exists(ctx, key)
}

// paramTestTenant is the tenant paramTestCtx's caller belongs to.
const paramTestTenant = "tenant-a"

// paramTestCtx is the context of an authenticated caller of paramTestTenant.
func paramTestCtx() context.Context {
	return paramCallerCtx(paramTestTenant)
}

// paramCallerCtx is the context of an authenticated caller of tenantID.
func paramCallerCtx(tenantID string) context.Context {
	return qrdbsdk.WithIdentity(tenantctx.WithTenant(context.Background(), tenantID),
		&qrdbsdk.Identity{UserID: 7, TenantID: tenantID})
}

// openParams returns a parameter manager over an empty in-memory store, and
// that store.
func openParams(t *testing.T) (*kvParameterManager, *paramStore) {
	t.Helper()
	store := &paramStore{mem: qkvstore.NewMemoryKVStore()}
	return newKVParameterManager(store, createTestLogger(t)), store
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
		require.NoError(t, pm.Store(paramTestCtx(), path, []byte(path), meta, false))
	}
}

// damage overwrites every stored parameter with bytes that are not a record.
func damage(t *testing.T, tr *paramStore) {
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
	ctx := paramTestCtx()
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
	ctx := paramTestCtx()
	require.NoError(t, pm.Store(ctx, "/a", []byte("v"), nil, false))
	_, meta, err := pm.Get(ctx, "/a", false)
	require.NoError(t, err)
	assert.Equal(t, "string", meta.Type)
	require.NoError(t, pm.Delete(ctx, "/a"))
	require.NoError(t, pm.Close())
}

func TestKVParameterManager_StoreRefusesAnEmptyPath(t *testing.T) {
	pm, _ := openParams(t)
	requireParamCode(t, pm.Store(paramTestCtx(), "", []byte("v"), nil, false), dberrors.NewParameterNotFoundError("").Code)
}

func TestKVParameterManager_StoreOverwriteDecidesAnExistingPath(t *testing.T) {
	pm, _ := openParams(t)
	ctx := paramTestCtx()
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
	ctx := paramTestCtx()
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
	ctx := paramTestCtx()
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

// Every operation refuses once the manager is closed, and reports a store it
// cannot open.
func TestKVParameterManager_RefusesWhenClosedOrWithoutAStore(t *testing.T) {
	ctx := paramTestCtx()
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

			noStore := newKVParameterManager(&paramStore{fail: func(string) error { return errParamStorage }}, createTestLogger(t))
			err := call(noStore)
			requireParamCode(t, err, dberrors.ErrInternal)
			assert.ErrorIs(t, err, errParamStorage)
		})
	}
}

func TestKVParameterManager_MissingParameterIsNotFound(t *testing.T) {
	pm, _ := openParams(t)
	ctx := paramTestCtx()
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
	ctx := paramTestCtx()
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
	ctx := paramTestCtx()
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
	ctx := paramTestCtx()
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
	ctx := paramTestCtx()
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
	ctx := paramTestCtx()
	entries := []*interfaces.ParameterEntry{
		{Path: "/a", Value: []byte("1")},
		{Path: "/b", Value: []byte("2")},
	}
	outcomes, err := pm.StoreBatch(ctx, entries, false, nil)
	require.NoError(t, err)
	assert.Equal(t, []interfaces.StoreBatchOutcome{{Status: interfaces.StoreBatchStored}, {Status: interfaces.StoreBatchStored}}, outcomes)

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
	ctx := paramTestCtx()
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
	ctx := paramTestCtx()
	entries := []*interfaces.ParameterEntry{
		{Path: "/a", Value: []byte("first")},
		{Path: "/a", Value: []byte("second")},
	}

	outcomes, err := pm.StoreBatch(ctx, entries, true, nil)
	require.NoError(t, err)
	assert.Equal(t, []interfaces.StoreBatchOutcome{{Status: interfaces.StoreBatchStored}, {Status: interfaces.StoreBatchStored}}, outcomes)
	value, _, err := pm.Get(ctx, "/a", false)
	require.NoError(t, err)
	assert.Equal(t, []byte("second"), value)
}

func TestKVParameterManager_SearchByTags(t *testing.T) {
	pm, _ := openParams(t)
	ctx := paramTestCtx()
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

// Two callers' tenants share one store: each reads, lists, searches and deletes
// its own record of a path only, a tenant whose ID extends the other's
// included, and the paths it gets back do not name the tenant.
func TestKVParameterManager_CallersTenantBoundsEveryVerb(t *testing.T) {
	pm, _ := openParams(t)
	tags := map[string]string{"env": "prod"}
	tenants := []string{"acme", "acme2"}
	for _, tenantID := range tenants {
		meta := &interfaces.ParameterMetadata{Tags: tags}
		require.NoError(t, pm.Store(paramCallerCtx(tenantID), "/db", []byte(tenantID), meta, false))
	}
	for _, tenantID := range tenants {
		ctx := paramCallerCtx(tenantID)
		value, _, err := pm.Get(ctx, "/db", false)
		require.NoError(t, err)
		assert.Equal(t, tenantID, string(value))
		listed, _, err := pm.List(ctx, "", true, 10, "")
		require.NoError(t, err)
		assert.Equal(t, []string{"/db"}, listed)
		found, _, err := pm.SearchByTags(ctx, tags, "", 10, "")
		require.NoError(t, err)
		assert.Equal(t, []string{"/db"}, found)
	}
	require.NoError(t, pm.Delete(paramCallerCtx("acme"), "/db"))
	_, _, err := pm.Get(paramCallerCtx("acme2"), "/db", false)
	require.NoError(t, err, "a delete reaches the caller's own record only")
}

// A call without an authenticated caller, or without a tenant, is refused
// before the store is reached.
func TestKVParameterManager_RefusesACallWithoutCallerOrTenant(t *testing.T) {
	for name, tc := range map[string]struct {
		ctx  context.Context
		code dberrors.ErrorCode
	}{
		"no caller": {tenantctx.WithTenant(context.Background(), paramTestTenant), dberrors.ErrUnauthorized},
		"no tenant": {qrdbsdk.WithIdentity(context.Background(), &qrdbsdk.Identity{UserID: 7}), dberrors.ErrForbidden},
	} {
		t.Run(name, func(t *testing.T) {
			pm, store := openParams(t)
			store.fail = func(verb string) error {
				t.Errorf("the store was reached: %s", verb)
				return errParamStorage
			}
			_, _, getErr := pm.Get(tc.ctx, "/a", false)
			_, _, listErr := pm.List(tc.ctx, "", true, 10, "")
			_, _, searchErr := pm.SearchByTags(tc.ctx, nil, "", 10, "")
			for _, err := range []error{
				pm.Store(tc.ctx, "/a", nil, nil, false), pm.Store(tc.ctx, "/a", nil, nil, true),
				pm.Delete(tc.ctx, "/a"), getErr, listErr, searchErr,
			} {
				requireParamCode(t, err, tc.code)
			}
		})
	}
}

// A store failure keeps the code of its typed cause, and a sealed tenant's
// store is unavailable.
func TestKVParameterManager_StoreFailureKeepsItsCode(t *testing.T) {
	refused := &dberrors.QBError{Code: dberrors.ErrForbidden, Op: "store"}
	for cause, code := range map[error]dberrors.ErrorCode{
		qrdbsdk.ErrTenantStoreSealed: dberrors.ErrUnavailable,
		refused:                      dberrors.ErrForbidden,
	} {
		pm, store := openParams(t)
		store.fail = func(string) error { return cause }
		ctx := paramTestCtx()
		_, _, getErr := pm.Get(ctx, "/a", false)
		_, _, listErr := pm.List(ctx, "", true, 10, "")
		for _, err := range []error{
			pm.Store(ctx, "/a", nil, nil, false), pm.Store(ctx, "/a", nil, nil, true),
			pm.Delete(ctx, "/a"), getErr, listErr,
		} {
			requireParamCode(t, err, code)
			assert.ErrorIs(t, err, cause)
		}
	}
}
