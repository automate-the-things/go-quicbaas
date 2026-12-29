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

package iam_test

import (
	"context"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	dberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam/iamtest"
)

func TestTenantOwnerClaim_OneHolderAtATime(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	mem := iam.NewMemoryStorage()

	_, err := mem.ClaimTenantOwner(ctx, "acme", "provision:a", time.Minute)
	require.NoError(t, err)

	_, err = mem.ClaimTenantOwner(ctx, "acme", "provision:b", time.Minute)
	require.ErrorIs(t, err, iam.ErrTenantOwnerClaimed)

	other, err := mem.ClaimTenantOwner(ctx, "globex", "provision:b", time.Minute)
	require.NoError(t, err, "the claim is per tenant")
	require.NoError(t, other.Release(ctx))

	again, err := mem.ClaimTenantOwner(ctx, "acme", "provision:a", time.Minute)
	require.NoError(t, err, "the holder extends its own claim")
	require.NoError(t, again.Release(ctx))

	second, err := mem.ClaimTenantOwner(ctx, "acme", "provision:b", time.Minute)
	require.NoError(t, err, "a released claim is free")
	require.NoError(t, second.Release(ctx))
}

func TestTenantOwnerClaim_HandOverResumeAndGiveBack(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	mem := iam.NewMemoryStorage()
	invitee := iam.TenantOwnerInviteHolder(7)

	claim, err := mem.ClaimTenantOwner(ctx, "acme", "invite:a", time.Minute)
	require.NoError(t, err)
	require.NoError(t, claim.HandOver(ctx, invitee, time.Now().Add(time.Hour)))

	_, err = mem.ClaimTenantOwner(ctx, "acme", "provision:b", time.Minute)
	require.ErrorIs(t, err, iam.ErrTenantOwnerClaimed, "the invitee holds the claim")
	_, err = mem.ResumeTenantOwnerClaim(ctx, "acme", iam.TenantOwnerInviteHolder(8))
	require.ErrorIs(t, err, iam.ErrTenantOwnerClaimed, "another invitee cannot resume it")

	resumed, err := mem.ResumeTenantOwnerClaim(ctx, "acme", invitee)
	require.NoError(t, err)
	require.NoError(t, resumed.GiveBack(ctx))

	_, err = mem.ClaimTenantOwner(ctx, "acme", "provision:b", time.Minute)
	require.ErrorIs(t, err, iam.ErrTenantOwnerClaimed, "a given-back claim stays the invitee's")

	resumed, err = mem.ResumeTenantOwnerClaim(ctx, "acme", invitee)
	require.NoError(t, err, "the invitee resumes its claim again")
	require.NoError(t, resumed.Release(ctx))

	_, err = mem.ResumeTenantOwnerClaim(ctx, "acme", invitee)
	require.Error(t, err)
	assert.True(t, dberrors.IsNotFound(err), "a released claim cannot be resumed: %v", err)
}

func TestTenantOwnerClaim_ExpiredClaimIsFree(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	mem := iam.NewMemoryStorage()

	claim, err := mem.ClaimTenantOwner(ctx, "acme", "invite:a", time.Minute)
	require.NoError(t, err)
	require.NoError(t, claim.HandOver(ctx, iam.TenantOwnerInviteHolder(7), time.Now().Add(-time.Hour)))

	_, err = mem.ResumeTenantOwnerClaim(ctx, "acme", iam.TenantOwnerInviteHolder(7))
	require.Error(t, err)
	assert.True(t, dberrors.IsNotFound(err), "an expired claim is not live: %v", err)

	taken, err := mem.ClaimTenantOwner(ctx, "acme", "provision:b", time.Minute)
	require.NoError(t, err, "an expired claim can be taken")
	require.NoError(t, taken.Release(ctx))
}

// deletingDuringScanStorage deletes victim once, when the owner scan asks for
// its second page, as if another request deleted a user mid-scan.
type deletingDuringScanStorage struct {
	iam.UserStorage
	mu      sync.Mutex
	victim  uint64
	deleted bool
}

func (d *deletingDuringScanStorage) ListUsers(ctx context.Context, tenantID string, opts iam.ListOptions) ([]*iam.User, error) {
	d.mu.Lock()
	if opts.Offset > 0 && d.victim != 0 && !d.deleted {
		d.deleted = true
		d.mu.Unlock()
		if err := d.UserStorage.DeleteUser(ctx, tenantID, d.victim); err != nil {
			return nil, err
		}
	} else {
		d.mu.Unlock()
	}
	return d.UserStorage.ListUsers(ctx, tenantID, opts)
}

func TestHasActiveOwner_DeletionDuringScanDoesNotHideTheOwner(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	const tenant = "acme"
	var wrapped *deletingDuringScanStorage
	store, _ := newInviteTestStore(t, func(u iam.UserStorage) iam.UserStorage {
		wrapped = &deletingDuringScanStorage{UserStorage: u}
		return wrapped
	})
	ownerRole, err := store.CreateRole(ctx, tenant, iam.CreateRoleOptions{Name: string(iam.AdminRoleTenantAdmin)})
	require.NoError(t, err)

	// One full page of users that are not owners, then the owner, first on
	// the second page.
	var firstUser uint64
	for i := range 100 {
		user, err := store.CreateUser(ctx, tenant, iam.CreateUserOptions{
			Email: "user" + strconv.Itoa(i) + "@acme.com", Username: "user" + strconv.Itoa(i),
			Lifecycle: iam.LifecycleActive,
		})
		require.NoError(t, err)
		if i == 0 {
			firstUser = user.ID
		}
	}
	_, err = store.CreateUser(ctx, tenant, iam.CreateUserOptions{
		Email: "owner@acme.com", Username: "owner", Roles: []string{ownerRole.ID}, Lifecycle: iam.LifecycleActive,
	})
	require.NoError(t, err)

	// A user of the first page is deleted when the scan reaches the second
	// page, so the owner moves onto the page the scan has already read.
	wrapped.mu.Lock()
	wrapped.victim = firstUser
	wrapped.mu.Unlock()

	has, err := store.HasActiveOwner(ctx, tenant)
	require.NoError(t, err)
	assert.True(t, has, "the owner is found although a user was deleted during the scan")
	wrapped.mu.Lock()
	assert.True(t, wrapped.deleted, "the deletion ran during the scan")
	wrapped.mu.Unlock()
}

func TestCreateFirstOwnerInvite_SharesTheTenantClaim(t *testing.T) {
	ctx := context.Background()
	const tenant = "acme"

	setup := func(t *testing.T) (*iam.IdentityStore, *iam.MemoryStorage, string) {
		t.Helper()
		store, mem := newInviteTestStore(t, nil)
		owner, err := store.CreateRole(ctx, tenant, iam.CreateRoleOptions{Name: string(iam.AdminRoleTenantAdmin)})
		require.NoError(t, err)
		return store, mem, owner.ID
	}
	opts := func(roleID, name string) iam.CreateUserOptions {
		return iam.CreateUserOptions{Email: name + "@acme.com", Username: name, Roles: []string{roleID}}
	}
	countUsers := func(t *testing.T, store *iam.IdentityStore) int {
		t.Helper()
		users, err := store.ListUsers(ctx, tenant, iam.ListOptions{Limit: 100})
		require.NoError(t, err)
		return len(users)
	}

	t.Run("refused while another transition holds the claim", func(t *testing.T) {
		store, _, ownerID := setup(t)
		held, err := store.ClaimTenantOwner(ctx, tenant, "provision:other", time.Minute)
		require.NoError(t, err)
		before := countUsers(t, store)

		_, token, _, err := store.CreateFirstOwnerInvite(ctx, tenant, opts(ownerID, "first"),
			iamtest.NewMemoryInviteStore(), time.Hour)
		require.ErrorIs(t, err, iam.ErrTenantOwnerClaimed)
		assert.Empty(t, token)
		assert.Equal(t, before, countUsers(t, store), "a refused invite writes no user")

		require.NoError(t, held.Release(ctx))
		_, token, _, err = store.CreateFirstOwnerInvite(ctx, tenant, opts(ownerID, "first"),
			iamtest.NewMemoryInviteStore(), time.Hour)
		require.NoError(t, err, "a released claim lets the invite through")
		assert.NotEmpty(t, token)
	})

	t.Run("a failed invite gives the claim back", func(t *testing.T) {
		store, _, ownerID := setup(t)
		failing := &failingCreateInviteStore{InviteStore: iamtest.NewMemoryInviteStore(), err: assert.AnError}

		_, _, _, err := store.CreateFirstOwnerInvite(ctx, tenant, opts(ownerID, "first"), failing, time.Hour)
		require.Error(t, err)

		claim, err := store.ClaimTenantOwner(ctx, tenant, "provision:next", time.Minute)
		require.NoError(t, err, "the failed invite left the tenant free")
		require.NoError(t, claim.Release(ctx))
	})

	t.Run("concurrent invites issue one", func(t *testing.T) {
		store, _, ownerID := setup(t)
		invites := iamtest.NewMemoryInviteStore()
		const callers = 8
		errs := make([]error, callers)
		var wg sync.WaitGroup
		for i := range callers {
			wg.Add(1)
			go func() {
				defer wg.Done()
				_, _, _, errs[i] = store.CreateFirstOwnerInvite(ctx, tenant,
					opts(ownerID, "first"+strconv.Itoa(i)), invites, time.Hour)
			}()
		}
		wg.Wait()

		issued := 0
		for _, err := range errs {
			if err == nil {
				issued++
				continue
			}
			assert.ErrorIs(t, err, iam.ErrTenantOwnerClaimed)
		}
		assert.Equal(t, 1, issued, "exactly one first-owner invite is issued")
		assert.Equal(t, 1, countUsers(t, store), "only the invited user is written")
	})

	t.Run("second invite while the first is outstanding and after it is active", func(t *testing.T) {
		store, mem, ownerID := setup(t)
		invites := iamtest.NewMemoryInviteStore()

		first, _, _, err := store.CreateFirstOwnerInvite(ctx, tenant, opts(ownerID, "first"), invites, time.Hour)
		require.NoError(t, err)

		_, token, _, err := store.CreateFirstOwnerInvite(ctx, tenant, opts(ownerID, "second"), invites, time.Hour)
		require.ErrorIs(t, err, iam.ErrTenantOwnerClaimed, "the outstanding invite holds the tenant")
		assert.Empty(t, token)

		// The invitee activates: its activation resumes the invite's claim
		// and releases it once the user is active.
		claim, err := store.HoldOwnerActivation(ctx, tenant, first.ID)
		require.NoError(t, err)
		require.NotNil(t, claim)
		user, err := mem.GetUser(ctx, tenant, first.ID)
		require.NoError(t, err)
		user.Lifecycle = iam.LifecycleActive
		require.NoError(t, mem.UpdateUser(ctx, user))
		iam.EndTenantOwnerClaim(ctx, claim, true)

		_, token, _, err = store.CreateFirstOwnerInvite(ctx, tenant, opts(ownerID, "second"), invites, time.Hour)
		require.ErrorIs(t, err, iam.ErrTenantHasActiveOwner)
		assert.Empty(t, token)
		assert.Equal(t, 1, countUsers(t, store), "the refused invite writes no user")
	})

	t.Run("activation of another administrator is refused while an invite is outstanding", func(t *testing.T) {
		store, _, ownerID := setup(t)
		invites := iamtest.NewMemoryInviteStore()
		_, _, _, err := store.CreateFirstOwnerInvite(ctx, tenant, opts(ownerID, "first"), invites, time.Hour)
		require.NoError(t, err)
		other, err := store.CreateUser(ctx, tenant, iam.CreateUserOptions{
			Email: "other@acme.com", Username: "other", Roles: []string{ownerID}, Lifecycle: iam.LifecyclePending,
		})
		require.NoError(t, err)

		claim, err := store.HoldOwnerActivation(ctx, tenant, other.ID)
		require.ErrorIs(t, err, iam.ErrTenantOwnerClaimed)
		assert.Nil(t, claim)
	})

	t.Run("activation of a user without an administrator role takes no claim", func(t *testing.T) {
		store, _, _ := setup(t)
		plain, err := store.CreateUser(ctx, tenant, iam.CreateUserOptions{
			Email: "plain@acme.com", Username: "plain", Lifecycle: iam.LifecyclePending,
		})
		require.NoError(t, err)
		held, err := store.ClaimTenantOwner(ctx, tenant, "provision:other", time.Minute)
		require.NoError(t, err)
		defer func() { require.NoError(t, held.Release(ctx)) }()

		claim, err := store.HoldOwnerActivation(ctx, tenant, plain.ID)
		require.NoError(t, err)
		assert.Nil(t, claim)
	})
}
