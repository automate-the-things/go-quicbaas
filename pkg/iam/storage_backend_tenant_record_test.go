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

package iam

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// TestBackendStorage_TenantRecordReadFromTenantContext pins that a tenant
// record created without a tenant bound (as self-registration does) is found,
// and updated, from a context bound to that barrier-isolated tenant: tenant
// records live in the system store whatever tenant the caller is bound to.
func TestBackendStorage_TenantRecordReadFromTenantContext(t *testing.T) {
	kv := newRoutingTestKV()
	s := NewBackendStorage(kv)
	require.NoError(t, s.CreateTenant(context.Background(), &Tenant{ID: "selfreg", Name: "Self"}))
	kv.barrierTenant("selfreg")
	tctx := tenantctx.WithTenant(context.Background(), "selfreg")

	got, err := s.GetTenant(tctx, "selfreg")
	require.NoError(t, err, "the tenant record is found from its own tenant's context")
	require.Equal(t, "selfreg", got.ID)

	exists, err := s.TenantExists(tctx, "selfreg")
	require.NoError(t, err)
	require.True(t, exists)

	got.Name = "Renamed"
	require.NoError(t, s.UpdateTenant(tctx, got))
	reread, err := s.GetTenant(context.Background(), "selfreg")
	require.NoError(t, err)
	require.Equal(t, "Renamed", reread.Name, "the update lands on the system store's record")
}
