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
	"sync/atomic"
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

// churningScanStorage removes the tenant's oldest user and adds a new one
// before every list that starts past the first user, so the membership keeps
// its size while each user moves one place forward: an owner on a page
// boundary is on neither page. It counts those lists and records the window
// of the last one.
type churningScanStorage struct {
	iam.UserStorage
	mu          sync.Mutex
	churn       func() error
	offsetLists int
	limit       int
}

func (c *churningScanStorage) ListUsers(ctx context.Context, tenantID string, opts iam.ListOptions) ([]*iam.User, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.limit = opts.Limit
	if opts.Offset > 0 && c.churn != nil {
		c.offsetLists++
		if err := c.churn(); err != nil {
			return nil, err
		}
	}
	return c.UserStorage.ListUsers(ctx, tenantID, opts)
}

func TestHasActiveOwner_ChurnDuringScanDoesNotHideTheOwner(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	const tenant = "acme"
	var wrapped *churningScanStorage
	store, mem := newInviteTestStore(t, func(u iam.UserStorage) iam.UserStorage {
		wrapped = &churningScanStorage{UserStorage: u}
		return wrapped
	})
	ownerRole, err := store.CreateRole(ctx, tenant, iam.CreateRoleOptions{Name: string(iam.AdminRoleTenantAdmin)})
	require.NoError(t, err)

	var plain []uint64
	addPlain := func() error {
		name := "user" + strconv.Itoa(len(plain))
		user := &iam.User{ID: uint64(len(plain) + 1), TenantID: tenant, Email: name + "@acme.com", Username: name, Lifecycle: iam.LifecycleActive}
		plain = append(plain, user.ID)
		return mem.CreateUser(ctx, user)
	}
	for range 100 {
		require.NoError(t, addPlain())
	}
	require.NoError(t, mem.CreateUser(ctx, &iam.User{
		ID: 1000, TenantID: tenant, Email: "owner@acme.com", Username: "owner",
		Roles: []string{ownerRole.ID}, Lifecycle: iam.LifecycleActive,
	}))
	for range 150 {
		require.NoError(t, addPlain())
	}
	wrapped.mu.Lock()
	removed := 0
	wrapped.churn = func() error {
		victim := plain[removed]
		removed++
		if err := mem.DeleteUser(ctx, tenant, victim); err != nil {
			return err
		}
		return addPlain()
	}
	wrapped.mu.Unlock()

	has, err := store.HasActiveOwner(ctx, tenant)
	require.NoError(t, err)
	assert.True(t, has, "the owner is found although the membership churned")
	wrapped.mu.Lock()
	defer wrapped.mu.Unlock()
	assert.Zero(t, wrapped.offsetLists, "the ownership decision reads one window, never offset pages")
	assert.Greater(t, wrapped.limit, len(plain), "the window holds the whole tenant")
}

// vanishingUserStorage answers the first missing lists with user not found,
// as a backend does that lists the membership and then reads a user deleted
// in between.
type vanishingUserStorage struct {
	iam.UserStorage
	missing atomic.Int64
	lists   atomic.Int64
}

func (v *vanishingUserStorage) ListUsers(ctx context.Context, tenantID string, opts iam.ListOptions) ([]*iam.User, error) {
	v.lists.Add(1)
	if v.missing.Add(-1) >= 0 {
		return nil, iam.ErrUserNotFound
	}
	return v.UserStorage.ListUsers(ctx, tenantID, opts)
}

func TestHasActiveOwner_UserDeletedDuringTheList(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	const tenant = "acme"
	setup := func(t *testing.T) (*iam.IdentityStore, *vanishingUserStorage) {
		t.Helper()
		var wrapped *vanishingUserStorage
		store, _ := newInviteTestStore(t, func(u iam.UserStorage) iam.UserStorage {
			wrapped = &vanishingUserStorage{UserStorage: u}
			return wrapped
		})
		role, err := store.CreateRole(ctx, tenant, iam.CreateRoleOptions{Name: string(iam.AdminRoleTenantAdmin)})
		require.NoError(t, err)
		_, err = store.CreateUser(ctx, tenant, iam.CreateUserOptions{
			Email: "owner@acme.com", Username: "owner", Roles: []string{role.ID}, Lifecycle: iam.LifecycleActive,
		})
		require.NoError(t, err)
		return store, wrapped
	}

	t.Run("the list is taken again", func(t *testing.T) {
		t.Parallel()
		store, wrapped := setup(t)
		wrapped.missing.Store(2)
		has, err := store.HasActiveOwner(ctx, tenant)
		require.NoError(t, err)
		assert.True(t, has)
	})

	t.Run("a list that never settles is an error and not an ownerless tenant", func(t *testing.T) {
		t.Parallel()
		store, wrapped := setup(t)
		wrapped.missing.Store(1 << 30)
		wrapped.lists.Store(0)
		has, err := store.HasActiveOwner(ctx, tenant)
		require.Error(t, err)
		assert.False(t, has)
		assert.LessOrEqual(t, wrapped.lists.Load(), int64(10), "the retries are bounded")

		_, token, _, err := store.CreateFirstOwnerInvite(ctx, tenant, iam.CreateUserOptions{
			Email: "second@acme.com", Username: "second",
		}, iamtest.NewMemoryInviteStore(), time.Hour)
		require.Error(t, err, "no invite is issued on an unread ownership")
		assert.Empty(t, token)
	})
}

// failingMarkTenants refuses every claim but the tenant's own first-owner
// claim.
type failingMarkTenants struct {
	*iam.DefaultTenantManager
	tenant string
}

func (f *failingMarkTenants) ClaimTenantOwner(ctx context.Context, scope, holder string, ttl time.Duration) (*iam.TenantOwnerClaim, error) {
	if scope != f.tenant {
		return nil, assert.AnError
	}
	return f.DefaultTenantManager.ClaimTenantOwner(ctx, scope, holder, ttl)
}

func TestHoldOwnerActivation_ChecksOwnershipUnderTheClaim(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	const tenant = "acme"

	// activate runs the activation of userID as the services do.
	activate := func(t *testing.T, store *iam.IdentityStore, userID uint64) {
		t.Helper()
		claim, err := store.HoldOwnerActivation(ctx, tenant, userID)
		require.NoError(t, err)
		active := iam.LifecycleActive
		_, err = store.UpdateUser(ctx, tenant, userID, iam.UpdateUserOptions{Lifecycle: &active})
		require.NoError(t, err)
		iam.EndTenantOwnerClaim(ctx, claim, true)
	}
	setup := func(t *testing.T) (*iam.IdentityStore, func(name string) iam.CreateUserOptions) {
		t.Helper()
		store, _ := newInviteTestStore(t, nil)
		role, err := store.CreateRole(ctx, tenant, iam.CreateRoleOptions{Name: string(iam.AdminRoleTenantAdmin)})
		require.NoError(t, err)
		return store, func(name string) iam.CreateUserOptions {
			return iam.CreateUserOptions{
				Email: name + "@acme.com", Username: name, Roles: []string{role.ID}, Lifecycle: iam.LifecyclePending,
			}
		}
	}

	t.Run("the second of two outstanding first-owner invites is refused", func(t *testing.T) {
		t.Parallel()
		store, opts := setup(t)
		// Invites of a release that recorded no issuer.
		first, err := store.CreateUser(ctx, tenant, opts("first"))
		require.NoError(t, err)
		second, err := store.CreateUser(ctx, tenant, opts("second"))
		require.NoError(t, err)

		activate(t, store, first.ID)
		claim, err := store.HoldOwnerActivation(ctx, tenant, second.ID)
		require.ErrorIs(t, err, iam.ErrTenantHasActiveOwner)
		assert.Nil(t, claim)

		free, err := store.ClaimTenantOwner(ctx, tenant, "provision:next", time.Minute)
		require.NoError(t, err, "the refused activation frees the tenant's claim")
		require.NoError(t, free.Release(ctx))
	})

	t.Run("an administrator the tenant invited activates beside the owner", func(t *testing.T) {
		t.Parallel()
		store, opts := setup(t)
		owner, err := store.CreateUser(ctx, tenant, opts("owner"))
		require.NoError(t, err)
		activate(t, store, owner.ID)

		invited, token, _, err := store.CreateInvitedUser(ctx, tenant, opts("colleague"),
			iamtest.NewMemoryInviteStore(), time.Hour)
		require.NoError(t, err)
		require.NotEmpty(t, token)
		activate(t, store, invited.ID)
	})

	t.Run("an invite whose issuer cannot be recorded is not issued", func(t *testing.T) {
		t.Parallel()
		mem := iam.NewMemoryStorage()
		tenants := iam.NewDefaultTenantManager(mem)
		_, err := tenants.CreateTenant(ctx, iam.CreateTenantOptions{ID: tenant, Name: "Acme"})
		require.NoError(t, err)
		store := iam.NewIdentityStore(iam.IdentityStoreOptions{
			UserStorage: mem, RoleStorage: mem,
			Tenants: &failingMarkTenants{DefaultTenantManager: tenants, tenant: tenant},
		})
		_, token, _, err := store.CreateInvitedUser(ctx, tenant, iam.CreateUserOptions{
			Email: "colleague@acme.com", Username: "colleague", Lifecycle: iam.LifecyclePending,
		}, iamtest.NewMemoryInviteStore(), time.Hour)
		require.ErrorIs(t, err, assert.AnError)
		assert.Empty(t, token)
		users, err := store.ListUsers(ctx, tenant, iam.ListOptions{Limit: 10})
		require.NoError(t, err)
		assert.Empty(t, users, "the user is rolled back")
	})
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
