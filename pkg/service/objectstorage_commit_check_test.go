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
