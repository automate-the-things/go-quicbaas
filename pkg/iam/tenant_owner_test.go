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
	"errors"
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

// foreignRoleStorage answers a role lookup by name with foreign, or fails
// with err.
type foreignRoleStorage struct {
	RoleStorage
	foreign *Role
	err     error
}

func (s *foreignRoleStorage) GetRoleByName(context.Context, string, string) (*Role, error) {
	return s.foreign, s.err
}

func TestIdentityStore_TenantOwnerRoleIDs(t *testing.T) {
	ctx := context.Background()
	const tenant = "acme"
	newStore := func(roles RoleStorage) *IdentityStore {
		return NewIdentityStore(IdentityStoreOptions{
			UserStorage: newMockUserStorage(), RoleStorage: roles, Tenants: &mockIdentityTenantManager{},
		})
	}

	t.Run("only the tenant's administrator role", func(t *testing.T) {
		store := newStore(newMockRoleStorage())
		owner, err := store.CreateRole(ctx, tenant, CreateRoleOptions{Name: string(AdminRoleTenantAdmin)})
		require.NoError(t, err)
		_, err = store.CreateRole(ctx, tenant, CreateRoleOptions{Name: "reader"})
		require.NoError(t, err)

		ids, err := store.TenantOwnerRoleIDs(ctx, tenant)
		require.NoError(t, err)
		require.Equal(t, []string{owner.ID}, ids)
	})

	t.Run("another tenant's role is left out", func(t *testing.T) {
		store := newStore(&foreignRoleStorage{
			RoleStorage: newMockRoleStorage(),
			foreign:     &Role{ID: "role-globex", Name: string(AdminRoleTenantAdmin), TenantID: "globex"},
		})
		ids, err := store.TenantOwnerRoleIDs(ctx, tenant)
		require.NoError(t, err)
		require.Empty(t, ids)
	})

	t.Run("a failed lookup is an error", func(t *testing.T) {
		cause := errors.New("role store unavailable")
		store := newStore(&foreignRoleStorage{RoleStorage: newMockRoleStorage(), err: cause})
		_, err := store.TenantOwnerRoleIDs(ctx, tenant)
		require.ErrorIs(t, err, cause)
		_, err = store.HasActiveOwner(ctx, tenant)
		require.ErrorIs(t, err, cause, "ownership that cannot be read is not reported as absent")
	})
}
