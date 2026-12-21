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
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// TestDeleteObject_DeadlineMidDeleteLeavesNoDanglingEntry: the request's
// deadline hits after the first of DeleteObject's two steps, removing the
// catalog entry and removing the blob, so the second fails. Whichever step
// that is, the catalog never keeps an entry whose blob is gone.
func TestDeleteObject_DeadlineMidDeleteLeavesNoDanglingEntry(t *testing.T) {
	svc, catalogMgr, _, storage := createObjstoreTestService(t)
	tenant := tenantctx.WithTenant(context.Background(), "tenant1")
	_, err := svc.PutObject(tenant, &PutObjectRequest{Key: "docs:a", Value: []byte("blob"), TenantID: "tenant1"})
	require.NoError(t, err)
	scoped := osTenantScopedKey("tenant1", "docs:a")
	entry, err := catalogMgr.Get(context.Background(), scoped)
	require.NoError(t, err)
	ref := entry.PrimaryStore.ObjectRef

	ctx, cancel := context.WithCancel(tenant)
	defer cancel()
	// Each step fails once the deadline has passed, and the deadline passes
	// as soon as one step is done.
	catalogMgr.deleteFn = func(ctx context.Context, key string) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		catalogMgr.mu.Lock()
		delete(catalogMgr.entries, key)
		catalogMgr.mu.Unlock()
		cancel()
		return nil
	}
	storage.deleteWithContextFn = func(ctx context.Context, key string) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		storage.mu.Lock()
		delete(storage.objects, key)
		storage.mu.Unlock()
		cancel()
		return nil
	}

	_, _ = svc.DeleteObject(ctx, &DeleteObjectRequest{Key: "docs:a", TenantID: "tenant1"})

	_, err = catalogMgr.Get(context.Background(), scoped)
	if err == nil {
		blob, existsErr := storage.Exists(context.Background(), ref)
		require.NoError(t, existsErr)
		require.True(t, blob, "the catalog keeps an entry for a deleted blob")
	}
}
