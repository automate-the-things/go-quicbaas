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
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/kms"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// newKMSListPagesService returns a service whose manager holds keyIDs, listed
// in the order given.
func newKMSListPagesService(keyIDs ...string) *kmsServiceImpl {
	mgr := newMockKMSManager()
	mgr.listKeysFn = func(context.Context, string) ([]interface{}, error) {
		keys := make([]interface{}, 0, len(keyIDs))
		for _, id := range keyIDs {
			keys = append(keys, &kms.KeyMetadata{
				KeyID:     id,
				Algorithm: "AES-256-GCM",
				Version:   1,
				State:     kms.KeyStateEnabled,
				Created:   time.Now(),
			})
		}
		return keys, nil
	}
	return newKMSService(mgr, newMockLogger())
}

func kmsListPageIDs(resp *ListKeysResponse) []string {
	ids := make([]string, 0, len(resp.Keys))
	for _, key := range resp.Keys {
		ids = append(ids, key.KeyID)
	}
	return ids
}

// walkKMSListPages follows NextCursor from the first page to the last and
// returns the key IDs of each page.
func walkKMSListPages(ctx context.Context, t *testing.T, svc *kmsServiceImpl, limit, total int) [][]string {
	t.Helper()
	var pages [][]string
	cursor := ""
	for range total + 1 {
		resp, err := svc.ListKeys(ctx, &ListKeysRequest{Limit: limit, Cursor: cursor})
		require.NoError(t, err)
		assert.Equal(t, total, resp.TotalCount)
		pages = append(pages, kmsListPageIDs(resp))
		if !resp.HasMore {
			assert.Empty(t, resp.NextCursor, "the last page has no cursor")
			return pages
		}
		require.NotEmpty(t, resp.NextCursor, "a page with more after it has a cursor")
		cursor = resp.NextCursor
	}
	require.Fail(t, "the listing did not end", "pages: %v", pages)
	return nil
}

func TestKMSService_ListKeys_WalkReturnsEachKeyOnce(t *testing.T) {
	svc := newKMSListPagesService("key-d", "key-a", "key-e", "key-c", "key-b")

	pages := walkKMSListPages(systemTenantCtx(), t, svc, 2, 5)

	assert.Equal(t, [][]string{{"key-a", "key-b"}, {"key-c", "key-d"}, {"key-e"}}, pages)
}

func TestKMSService_ListKeys_TenantWalkHidesPrefix(t *testing.T) {
	const tenant = "acme"
	svc := newKMSListPagesService(
		tenantScopedKeyID(tenant, "key-c"),
		tenantScopedKeyID(tenant, "key-a"),
		tenantScopedKeyID(tenant, "key-b"),
	)
	ctx := tenantctx.WithTenant(context.Background(), tenant)

	first, err := svc.ListKeys(ctx, &ListKeysRequest{Limit: 1})
	require.NoError(t, err)
	assert.Equal(t, "key-a", first.NextCursor, "the cursor has no tenant prefix")

	assert.Equal(t, [][]string{{"key-a"}, {"key-b"}, {"key-c"}}, walkKMSListPages(ctx, t, svc, 1, 3))
}

func TestKMSService_ListKeys_ExactlyLimitKeysIsOnePage(t *testing.T) {
	svc := newKMSListPagesService("key-b", "key-a")

	resp, err := svc.ListKeys(systemTenantCtx(), &ListKeysRequest{Limit: 2})

	require.NoError(t, err)
	assert.Equal(t, []string{"key-a", "key-b"}, kmsListPageIDs(resp))
	assert.False(t, resp.HasMore)
	assert.Empty(t, resp.NextCursor)
}

func TestKMSService_ListKeys_CursorOfDeletedKeyContinues(t *testing.T) {
	svc := newKMSListPagesService("key-d", "key-a", "key-c")

	resp, err := svc.ListKeys(systemTenantCtx(), &ListKeysRequest{Limit: 2, Cursor: "key-b"})

	require.NoError(t, err)
	assert.Equal(t, []string{"key-c", "key-d"}, kmsListPageIDs(resp))
	assert.False(t, resp.HasMore)
}

func TestKMSService_ListKeys_NilRequestReturnsFirstPage(t *testing.T) {
	svc := newKMSListPagesService("key-b", "key-a")

	resp, err := svc.ListKeys(systemTenantCtx(), nil)

	require.NoError(t, err)
	assert.Equal(t, []string{"key-a", "key-b"}, kmsListPageIDs(resp))
	assert.False(t, resp.HasMore)
}
