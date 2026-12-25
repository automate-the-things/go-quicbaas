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
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/catalog"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// TestObjectStorage_CatalogLookupFailureIsNotNotFound checks that GET and
// DELETE answer NotFound only for a confirmed catalog miss: a failed lookup,
// wrapped or not, is a server error, and DELETE removes nothing.
func TestObjectStorage_CatalogLookupFailureIsNotNotFound(t *testing.T) {
	svc, catalogMgr, _, storage := createObjstoreTestService(t)
	ctx := tenantctx.WithTenant(context.Background(), "tenant1")

	_, err := svc.PutObject(ctx, &PutObjectRequest{Key: "docs:k", Value: []byte("v"), TenantID: "tenant1"})
	require.NoError(t, err)
	stored := backendObjectCount(storage)

	_, err = svc.GetObject(ctx, &GetObjectRequest{Key: "docs:absent", TenantID: "tenant1"})
	require.True(t, IsNotFound(err), "a catalog miss is NotFound: %v", err)
	_, err = svc.DeleteObject(ctx, &DeleteObjectRequest{Key: "docs:absent", TenantID: "tenant1"})
	require.True(t, IsNotFound(err), "a catalog miss is NotFound: %v", err)

	cause := errors.New("catalog unavailable")
	for name, lookupErr := range map[string]error{
		"plain":   cause,
		"wrapped": fmt.Errorf("read entry: %w", cause),
	} {
		t.Run(name, func(t *testing.T) {
			catalogMgr.getFn = func(context.Context, string) (*catalog.CatalogEntry, error) {
				return nil, lookupErr
			}
			defer func() { catalogMgr.getFn = nil }()

			_, err := svc.GetObject(ctx, &GetObjectRequest{Key: "docs:k", TenantID: "tenant1"})
			require.Error(t, err)
			require.False(t, IsNotFound(err), "GET reported a failed lookup as NotFound: %v", err)
			require.ErrorIs(t, err, cause)

			_, err = svc.DeleteObject(ctx, &DeleteObjectRequest{Key: "docs:k", TenantID: "tenant1"})
			require.Error(t, err)
			require.False(t, IsNotFound(err), "DELETE reported a failed lookup as NotFound: %v", err)
			require.ErrorIs(t, err, cause)
			require.Equal(t, stored, backendObjectCount(storage))
		})
	}
}
