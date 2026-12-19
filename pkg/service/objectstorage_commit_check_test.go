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
	"errors"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/catalog"
	"github.com/jeremyhahn/go-quicbaas/pkg/internal/objectscope"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

var errFenceLost = errors.New("fence lost")

// TestPutObject_CommitCheckRunsAfterTheBlobWrite: a commit check that fails
// once the blob is written stores no catalog entry, discards the blob, keeps
// the entry it would have replaced, and returns the check's error (#3759).
func TestPutObject_CommitCheckRunsAfterTheBlobWrite(t *testing.T) {
	svc, catalogMgr, _, storage := createObjstoreTestService(t)
	tenant := tenantctx.WithTenant(context.Background(), "tenant1")
	_, err := svc.PutObject(tenant, &PutObjectRequest{Key: "docs:a", Value: []byte("old"), TenantID: "tenant1"})
	require.NoError(t, err)
	scoped := osTenantScopedKey("tenant1", "docs:a")
	before, err := catalogMgr.Get(context.Background(), scoped)
	require.NoError(t, err)

	blobsAtCheck := -1
	ctx := objectscope.WithCommitCheck(tenant, func(context.Context) error {
		storage.mu.Lock()
		blobsAtCheck = len(storage.objects)
		storage.mu.Unlock()
		return errFenceLost
	})
	_, err = svc.PutObject(ctx, &PutObjectRequest{Key: "docs:a", Value: []byte("new"), TenantID: "tenant1"})
	require.ErrorIs(t, err, errFenceLost)
	require.Equal(t, 2, blobsAtCheck, "the check ran before the new blob was written")

	after, err := catalogMgr.Get(context.Background(), scoped)
	require.NoError(t, err)
	require.Equal(t, before.PrimaryStore.ObjectRef, after.PrimaryStore.ObjectRef, "a refused put replaced the entry")
	storage.mu.Lock()
	defer storage.mu.Unlock()
	require.Len(t, storage.objects, 1, "the refused put's blob was not discarded")
}

// TestPutObject_CommitCheckRefusalDiscardsBlobOnDoneContext: a commit check
// refused because the request's context is done still discards the blob,
// on a context that is not done (#3766).
func TestPutObject_CommitCheckRefusalDiscardsBlobOnDoneContext(t *testing.T) {
	svc, _, _, storage := createObjstoreTestService(t)
	tenant := tenantctx.WithTenant(context.Background(), "tenant1")
	_, err := svc.PutObject(tenant, &PutObjectRequest{Key: "docs:a", Value: []byte("old"), TenantID: "tenant1"})
	require.NoError(t, err)
	storage.mu.Lock()
	kept := make([]string, 0, len(storage.objects))
	for k := range storage.objects {
		kept = append(kept, k)
	}
	storage.mu.Unlock()
	require.Len(t, kept, 1)

	deleteCalled := false
	var deleteCtxErr error
	storage.deleteWithContextFn = func(ctx context.Context, key string) error {
		deleteCalled = true
		deleteCtxErr = ctx.Err()
		if deleteCtxErr != nil {
			return deleteCtxErr
		}
		storage.mu.Lock()
		defer storage.mu.Unlock()
		delete(storage.objects, key)
		return nil
	}

	reqCtx, cancel := context.WithCancel(tenant)
	defer cancel()
	ctx := objectscope.WithCommitCheck(reqCtx, func(ctx context.Context) error {
		cancel()
		return ctx.Err()
	})
	_, err = svc.PutObject(ctx, &PutObjectRequest{Key: "docs:a", Value: []byte("new"), TenantID: "tenant1"})
	require.ErrorIs(t, err, context.Canceled)
	require.True(t, deleteCalled, "the refused put's blob was not discarded")
	require.NoError(t, deleteCtxErr, "the discard ran on the request's done context")

	storage.mu.Lock()
	defer storage.mu.Unlock()
	require.Len(t, storage.objects, 1, "the refused put's blob was not discarded")
	require.Contains(t, storage.objects, kept[0], "the earlier put's blob was removed")
}

// TestDeleteObject_CommitCheckGuardsTheCatalogRemoval: a commit check that
// fails leaves the catalog entry and its blob in place (#3759).
func TestDeleteObject_CommitCheckGuardsTheCatalogRemoval(t *testing.T) {
	svc, catalogMgr, _, storage := createObjstoreTestService(t)
	tenant := tenantctx.WithTenant(context.Background(), "tenant1")
	_, err := svc.PutObject(tenant, &PutObjectRequest{Key: "docs:a", Value: []byte("blob"), TenantID: "tenant1"})
	require.NoError(t, err)

	ctx := objectscope.WithCommitCheck(tenant, func(context.Context) error { return errFenceLost })
	_, err = svc.DeleteObject(ctx, &DeleteObjectRequest{Key: "docs:a", TenantID: "tenant1"})
	require.ErrorIs(t, err, errFenceLost)

	_, err = catalogMgr.Get(context.Background(), osTenantScopedKey("tenant1", "docs:a"))
	require.NoError(t, err, "a refused delete removed the catalog entry")
	storage.mu.Lock()
	defer storage.mu.Unlock()
	require.Len(t, storage.objects, 1, "a refused delete removed the blob")
}

// applyHookKV runs hook once, before the next batch it applies.
type applyHookKV struct {
	catalog.KV
	hook func()
}

func (h *applyHookKV) Apply(ctx context.Context, batch *catalog.KVBatch) error {
	if hook := h.hook; hook != nil {
		h.hook = nil
		hook()
	}
	return h.KV.Apply(ctx, batch)
}

// newGuardedCatalogService returns an object service over a real catalog
// whose KV also holds a write guard record, as the state backend's
// catalog lock store keeps it, and the hook point of the catalog's commits.
func newGuardedCatalogService(t *testing.T) (ObjectStorageService, catalog.CatalogManager, *catalog.KVRecordStore, *applyHookKV, *objstoreMockStorage) {
	t.Helper()
	base := catalog.NewMemoryKV()
	hooked := &applyHookKV{KV: base}
	st, err := catalog.NewKVStorage(hooked)
	require.NoError(t, err)
	logger := newObjstoreMockLogger()
	catalogMgr, err := catalog.NewCatalogManager(&catalog.ManagerConfig{Storage: st, Logger: logger})
	require.NoError(t, err)
	backendMgr := newObjstoreMockBackendManager()
	storage := newObjstoreMockStorage()
	backendMgr.AddBackend("local", storage, &catalog.BackendConfig{Type: "local", Enabled: true, Default: true, Tier: catalog.TierHot})
	svc, err := NewObjectStorageService(catalogMgr, backendMgr, newObjstoreMockConfigResolver(), nil, logger)
	require.NoError(t, err)
	records, err := catalog.NewKVRecordStore(base)
	require.NoError(t, err)
	return svc, catalogMgr, records, hooked, storage
}

const testGuardKey = "statebackend/guard/tenant1/s"

// TestPutObject_GuardLostDuringTheCatalogTransactionDoesNotCommit: the
// write guard passes every check before the commit and is cleared by
// another node while the catalog transaction is in flight. The guard's
// record is a condition of that transaction, so nothing is committed, the
// blob is discarded, and the put fails (#3766).
func TestPutObject_GuardLostDuringTheCatalogTransactionDoesNotCommit(t *testing.T) {
	svc, catalogMgr, records, hooked, storage := newGuardedCatalogService(t)
	bg := context.Background()
	record := []byte(`{"Token":"holder"}`)
	ok, err := records.PutIfAbsent(bg, testGuardKey, record)
	require.NoError(t, err)
	require.True(t, ok)

	hooked.hook = func() {
		cleared, err := records.CompareAndDelete(bg, testGuardKey, record)
		require.NoError(t, err)
		require.True(t, cleared)
	}
	ctx := catalog.WithCommitExpectation(tenantctx.WithTenant(bg, "tenant1"), testGuardKey, record)
	_, err = svc.PutObject(ctx, &PutObjectRequest{Key: "docs:a", Value: []byte("new"), TenantID: "tenant1"})
	require.ErrorIs(t, err, catalog.ErrCommitExpectationFailed)

	_, err = catalogMgr.Get(bg, osTenantScopedKey("tenant1", "docs:a"))
	require.True(t, catalog.IsNotFound(err), "a put whose guard was lost committed: %v", err)
	storage.mu.Lock()
	defer storage.mu.Unlock()
	require.Empty(t, storage.objects, "the uncommitted put's blob was not discarded")
}

// TestDeleteObject_GuardLostDuringTheCatalogTransactionDoesNotCommit: a
// delete whose guard is cleared while its catalog transaction is in flight
// removes nothing (#3766).
func TestDeleteObject_GuardLostDuringTheCatalogTransactionDoesNotCommit(t *testing.T) {
	svc, catalogMgr, records, hooked, storage := newGuardedCatalogService(t)
	bg := context.Background()
	tenant := tenantctx.WithTenant(bg, "tenant1")
	_, err := svc.PutObject(tenant, &PutObjectRequest{Key: "docs:a", Value: []byte("blob"), TenantID: "tenant1"})
	require.NoError(t, err)
	record := []byte(`{"Token":"holder"}`)
	ok, err := records.PutIfAbsent(bg, testGuardKey, record)
	require.NoError(t, err)
	require.True(t, ok)

	hooked.hook = func() {
		_, err := records.CompareAndDelete(bg, testGuardKey, record)
		require.NoError(t, err)
	}
	_, err = svc.DeleteObject(catalog.WithCommitExpectation(tenant, testGuardKey, record), &DeleteObjectRequest{Key: "docs:a", TenantID: "tenant1"})
	require.ErrorIs(t, err, catalog.ErrCommitExpectationFailed)

	_, err = catalogMgr.Get(bg, osTenantScopedKey("tenant1", "docs:a"))
	require.NoError(t, err, "a delete whose guard was lost removed the catalog entry")
	storage.mu.Lock()
	defer storage.mu.Unlock()
	require.Len(t, storage.objects, 1, "a delete whose guard was lost removed the blob")
}

// lostAnswerKV commits the next batch it applies and then answers a
// deadline error, as a transaction whose response was lost does.
type lostAnswerKV struct {
	catalog.KV
	lose bool
}

func (l *lostAnswerKV) Apply(ctx context.Context, batch *catalog.KVBatch) error {
	if err := l.KV.Apply(ctx, batch); err != nil {
		return err
	}
	if l.lose {
		l.lose = false
		return context.DeadlineExceeded
	}
	return nil
}

// TestPutObject_CommittedCatalogPutWithLostAnswerKeepsTheBlob: a catalog
// transaction that commits and answers a deadline error leaves the blob
// its committed entry references in place: the put fails, but the object
// stays readable (#3734).
func TestPutObject_CommittedCatalogPutWithLostAnswerKeepsTheBlob(t *testing.T) {
	kv := &lostAnswerKV{KV: catalog.NewMemoryKV()}
	st, err := catalog.NewKVStorage(kv)
	require.NoError(t, err)
	logger := newObjstoreMockLogger()
	catalogMgr, err := catalog.NewCatalogManager(&catalog.ManagerConfig{Storage: st, Logger: logger})
	require.NoError(t, err)
	backendMgr := newObjstoreMockBackendManager()
	storage := newObjstoreMockStorage()
	backendMgr.AddBackend("local", storage, &catalog.BackendConfig{Type: "local", Enabled: true, Default: true, Tier: catalog.TierHot})
	svc, err := NewObjectStorageService(catalogMgr, backendMgr, newObjstoreMockConfigResolver(), nil, logger)
	require.NoError(t, err)

	ctx := tenantctx.WithTenant(context.Background(), "tenant1")
	kv.lose = true
	_, err = svc.PutObject(ctx, &PutObjectRequest{Key: "docs:a", Value: []byte("state"), TenantID: "tenant1"})
	require.Error(t, err)
	require.False(t, kv.lose, "the catalog put never reached the KV")

	entry, err := catalogMgr.Get(context.Background(), osTenantScopedKey("tenant1", "docs:a"))
	require.NoError(t, err, "the transaction did not commit")
	storage.mu.Lock()
	_, kept := storage.objects[entry.PrimaryStore.ObjectRef]
	storage.mu.Unlock()
	require.True(t, kept, "the blob of a committed catalog entry was discarded")

	got, err := svc.GetObject(ctx, &GetObjectRequest{Key: "docs:a", TenantID: "tenant1"})
	require.NoError(t, err)
	require.Equal(t, []byte("state"), got.Value)
}

// lateCommitKV holds the next batch it is given, answers a deadline error
// without committing it, and commits it when land is called: a transaction
// whose answer was lost and which commits after the caller gave up on it.
type lateCommitKV struct {
	catalog.KV
	hold    bool
	pending *catalog.KVBatch
}

func (l *lateCommitKV) Apply(ctx context.Context, batch *catalog.KVBatch) error {
	if l.hold {
		l.hold = false
		l.pending = batch
		return context.DeadlineExceeded
	}
	return l.KV.Apply(ctx, batch)
}

func (l *lateCommitKV) land(t *testing.T) {
	t.Helper()
	require.NotNil(t, l.pending, "no batch is in flight")
	require.NoError(t, l.KV.Apply(context.Background(), l.pending))
	l.pending = nil
}

// TestPutObject_CatalogPutCommittingAfterItsErrorKeepsTheBlob: a catalog
// transaction that answers a deadline error and commits only after the put
// has returned, when a read-back would still see no entry, finds its blob
// in place: the object is readable once the commit lands (#3734).
func TestPutObject_CatalogPutCommittingAfterItsErrorKeepsTheBlob(t *testing.T) {
	kv := &lateCommitKV{KV: catalog.NewMemoryKV()}
	st, err := catalog.NewKVStorage(kv)
	require.NoError(t, err)
	logger := newObjstoreMockLogger()
	catalogMgr, err := catalog.NewCatalogManager(&catalog.ManagerConfig{Storage: st, Logger: logger})
	require.NoError(t, err)
	backendMgr := newObjstoreMockBackendManager()
	storage := newObjstoreMockStorage()
	backendMgr.AddBackend("local", storage, &catalog.BackendConfig{Type: "local", Enabled: true, Default: true, Tier: catalog.TierHot})
	svc, err := NewObjectStorageService(catalogMgr, backendMgr, newObjstoreMockConfigResolver(), nil, logger)
	require.NoError(t, err)

	ctx := tenantctx.WithTenant(context.Background(), "tenant1")
	kv.hold = true
	_, err = svc.PutObject(ctx, &PutObjectRequest{Key: "docs:a", Value: []byte("state"), TenantID: "tenant1"})
	require.Error(t, err)
	_, err = catalogMgr.Get(context.Background(), osTenantScopedKey("tenant1", "docs:a"))
	require.True(t, catalog.IsNotFound(err), "the entry is visible before its transaction landed: %v", err)

	kv.land(t)
	got, err := svc.GetObject(ctx, &GetObjectRequest{Key: "docs:a", TenantID: "tenant1"})
	require.NoError(t, err, "the committed entry's blob was discarded")
	require.Equal(t, []byte("state"), got.Value)
}
