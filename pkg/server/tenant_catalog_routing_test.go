//go:build !integration

// Copyright (c) 2026 Jeremy Hahn
// Copyright (c) 2026 Automate The Things, LLC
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
	"context"
	"testing"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// TestTenantCatalog_SelfRegisteredBarrierTenantReadByItsAdmin checks that a
// barrier-isolated tenant's catalog record is readable wherever it was
// written from: self-registration creates the tenant from an anonymous
// (unbound) context, and the new tenant's admin then reads it from a context
// bound to that tenant.
func TestTenantCatalog_SelfRegisteredBarrierTenantReadByItsAdmin(t *testing.T) {
	t.Run("self-registration creates from an unbound context", func(t *testing.T) {
		const id = "tenant-1796158222727460754"
		// The catalog create is a guarded create, so the system store must be one that can decide it, as production's is.
		r := newFakeStoreResolver(qrdbsdk.NewMemoryKVStore())
		r.barrierTenant(id)
		bs := iam.NewBackendStorage(newTenantRoutingKVStore(r))
		tm := iam.NewDefaultTenantManager(bs)

		_, err := tm.CreateTenant(context.Background(), iam.CreateTenantOptions{ID: id, Name: "Founder Co"})
		require.NoError(t, err)

		got, err := tm.GetTenant(tenantctx.WithTenant(context.Background(), id), id)
		require.NoError(t, err, "the tenant's admin reads its own tenant")
		require.Equal(t, id, got.ID)

		got, err = tm.GetTenant(tenantctx.WithSystem(context.Background()), id)
		require.NoError(t, err, "the operator reads the tenant")
		require.Equal(t, id, got.ID)
	})

	t.Run("operator creates from the system context", func(t *testing.T) {
		const id = "tenant-operator-barrier"
		r := newFakeStoreResolver(qrdbsdk.NewMemoryKVStore())
		r.barrierTenant(id)
		bs := iam.NewBackendStorage(newTenantRoutingKVStore(r))
		tm := iam.NewDefaultTenantManager(bs)

		_, err := tm.CreateTenant(tenantctx.WithSystem(context.Background()), iam.CreateTenantOptions{ID: id, Name: "Operator Co"})
		require.NoError(t, err)

		got, err := tm.GetTenant(tenantctx.WithTenant(context.Background(), id), id)
		require.NoError(t, err, "the tenant's admin reads its own tenant")
		require.Equal(t, id, got.ID)
	})
}

func TestTenantCatalog_DeletedTenantLeavesNoCatalogRecord(t *testing.T) {
	cases := []struct {
		name string
		ctx  func(id string) context.Context
	}{
		{"deleted from its own tenant context", func(id string) context.Context {
			return tenantctx.WithTenant(context.Background(), id)
		}},
		{"deleted from the system context", func(string) context.Context {
			return tenantctx.WithSystem(context.Background())
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			const id = "tenant-delete-barrier"
			r := newFakeStoreResolver(qrdbsdk.NewMemoryKVStore())
			r.barrierTenant(id)
			bs := iam.NewBackendStorage(newTenantRoutingKVStore(r))
			tm := iam.NewDefaultTenantManager(bs)

			_, err := tm.CreateTenant(context.Background(), iam.CreateTenantOptions{ID: id, Name: "Delete Co"})
			require.NoError(t, err)

			require.NoError(t, bs.DeleteTenant(tc.ctx(id), id), "the tenant record is found and deleted")

			_, err = tm.GetTenant(tenantctx.WithSystem(context.Background()), id)
			require.Error(t, err, "no tenant record is left in the catalog")
		})
	}
}
