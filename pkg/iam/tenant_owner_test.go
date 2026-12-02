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
)

func TestIdentityStore_HasActiveOwner(t *testing.T) {
	ctx := context.Background()
	const tenant = "acme"
	store := newTestIdentityStore()

	owner, err := store.CreateRole(ctx, tenant, CreateRoleOptions{Name: string(AdminRoleTenantAdmin)})
	require.NoError(t, err)
	reader, err := store.CreateRole(ctx, tenant, CreateRoleOptions{Name: "reader"})
	require.NoError(t, err)

	has, err := store.HasActiveOwner(ctx, tenant)
	require.NoError(t, err)
	require.False(t, has, "a tenant with no users has no owner")

	_, err = store.CreateUser(ctx, tenant, CreateUserOptions{
		Email: "reader@acme.test", Username: "reader", Roles: []string{reader.ID}, Lifecycle: LifecycleActive,
	})
	require.NoError(t, err)
	_, err = store.CreateUser(ctx, tenant, CreateUserOptions{
		Email: "invitee@acme.test", Username: "invitee", Roles: []string{owner.ID}, Lifecycle: LifecyclePending,
	})
	require.NoError(t, err)

	has, err = store.HasActiveOwner(ctx, tenant)
	require.NoError(t, err)
	require.False(t, has, "a non-admin and a pending invitee are not owners")

	_, err = store.CreateUser(ctx, tenant, CreateUserOptions{
		Email: "owner@acme.test", Username: "owner", Roles: []string{owner.ID}, Lifecycle: LifecycleActive,
	})
	require.NoError(t, err)

	has, err = store.HasActiveOwner(ctx, tenant)
	require.NoError(t, err)
	require.True(t, has, "an active user holding tenant_admin is an owner")
}
