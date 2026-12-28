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

package iam_test

import (
	"context"
	"errors"
	"testing"
	"time"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam/iamtest"
)

// newInviteTestStore returns an identity store over memory storage, with
// tenant "acme" created, wrapping its user storage with wrap if non-nil.
func newInviteTestStore(t *testing.T, wrap func(iam.UserStorage) iam.UserStorage) (*iam.IdentityStore, *iam.MemoryStorage) {
	t.Helper()
	mem := iam.NewMemoryStorage()
	tenants := iam.NewDefaultTenantManager(mem)
	_, err := tenants.CreateTenant(context.Background(), iam.CreateTenantOptions{ID: "acme", Name: "Acme"})
	require.NoError(t, err)

	var users iam.UserStorage = mem
	if wrap != nil {
		users = wrap(mem)
	}
	return iam.NewIdentityStore(iam.IdentityStoreOptions{
		UserStorage: users,
		RoleStorage: mem,
		Tenants:     tenants,
	}), mem
}

// failingCreateInviteStore refuses to issue invites.
type failingCreateInviteStore struct {
	iam.InviteStore
	err error
}

func (f *failingCreateInviteStore) Create(context.Context, string, uint64, time.Duration) (string, *iam.InviteRecord, error) {
	return "", nil, f.err
}

// recordingInviteStore remembers the last token it minted.
type recordingInviteStore struct {
	iam.InviteStore
	last string
}

func (r *recordingInviteStore) Create(ctx context.Context, tenantID string, userID uint64, ttl time.Duration) (string, *iam.InviteRecord, error) {
	token, rec, err := r.InviteStore.Create(ctx, tenantID, userID, ttl)
	r.last = token
	return token, rec, err
}

// failingUpdateStorage persists creates but fails every update.
type failingUpdateStorage struct {
	iam.UserStorage
	err error
}

func (f *failingUpdateStorage) UpdateUser(context.Context, *iam.User) error { return f.err }

// undeletableStorage fails updates and refuses to delete, so a rollback
// cannot complete.
type undeletableStorage struct {
	failingUpdateStorage
	markErr error
}

func (u *undeletableStorage) MarkUserDeleting(context.Context, string, uint64) error {
	return u.markErr
}

func TestCreateInvitedUser_PendingUserGetsRedeemableInvite(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	store, _ := newInviteTestStore(t, nil)
	invites := iamtest.NewMemoryInviteStore()

	user, token, record, err := store.CreateInvitedUser(ctx, "acme",
		iam.CreateUserOptions{Email: "bob@acme.com", Username: "bob"}, invites, 2*time.Hour)
	require.NoError(t, err)

	assert.Equal(t, iam.LifecyclePending, user.Lifecycle)
	require.NotEmpty(t, token)
	require.NotNil(t, record)
	assert.Equal(t, user.ID, record.UserID)
	assert.WithinDuration(t, time.Now().Add(2*time.Hour), record.ExpiresAt, time.Minute)

	redeemed, err := invites.Redeem(ctx, "acme", token)
	require.NoError(t, err)
	assert.Equal(t, user.ID, redeemed.UserID)
}

// activatingInviteStore mints the invite and then activates a second owner in
// the same tenant, as if an owner activated between the probe and the write.
type activatingInviteStore struct {
	iam.InviteStore
	store   *iam.IdentityStore
	ownerID string
	last    string
}

func (a *activatingInviteStore) Create(ctx context.Context, tenantID string, userID uint64, ttl time.Duration) (string, *iam.InviteRecord, error) {
	token, rec, err := a.InviteStore.Create(ctx, tenantID, userID, ttl)
	a.last = token
	if err != nil {
		return token, rec, err
	}
	if _, err := a.store.CreateUser(ctx, tenantID, iam.CreateUserOptions{
		Email: "racer@acme.com", Username: "racer", Roles: []string{a.ownerID}, Lifecycle: iam.LifecycleActive,
	}); err != nil {
		return "", nil, err
	}
	return token, rec, nil
}

func TestCreateFirstOwnerInvite(t *testing.T) {
	ctx := context.Background()
	const tenant = "acme"

	setup := func(t *testing.T) (*iam.IdentityStore, string) {
		t.Helper()
		store, _ := newInviteTestStore(t, nil)
		owner, err := store.CreateRole(ctx, tenant, iam.CreateRoleOptions{Name: string(iam.AdminRoleTenantAdmin)})
		require.NoError(t, err)
		return store, owner.ID
	}
	ownerOpts := func(roleID string) iam.CreateUserOptions {
		return iam.CreateUserOptions{Email: "first@acme.com", Username: "first", Roles: []string{roleID}}
	}
	countUsers := func(t *testing.T, store *iam.IdentityStore) int {
		t.Helper()
		users, err := store.ListUsers(ctx, tenant, iam.ListOptions{Limit: 100})
		require.NoError(t, err)
		return len(users)
	}

	t.Run("success", func(t *testing.T) {
		store, ownerID := setup(t)
		invites := iamtest.NewMemoryInviteStore()

		user, token, record, err := store.CreateFirstOwnerInvite(ctx, tenant, ownerOpts(ownerID), invites, time.Hour)
		require.NoError(t, err)
		require.NotEmpty(t, token)
		require.NotNil(t, record)
		assert.Equal(t, iam.LifecyclePending, user.Lifecycle)

		got, err := store.GetUser(ctx, tenant, user.ID)
		require.NoError(t, err)
		assert.Equal(t, iam.LifecyclePending, got.Lifecycle)
		assert.Contains(t, got.Roles, ownerID)
	})

	t.Run("already owned", func(t *testing.T) {
		store, ownerID := setup(t)
		_, err := store.CreateUser(ctx, tenant, iam.CreateUserOptions{
			Email: "owner@acme.com", Username: "owner", Roles: []string{ownerID}, Lifecycle: iam.LifecycleActive,
		})
		require.NoError(t, err)
		before := countUsers(t, store)

		_, token, _, err := store.CreateFirstOwnerInvite(ctx, tenant, ownerOpts(ownerID),
			iamtest.NewMemoryInviteStore(), time.Hour)
		require.Error(t, err)
		assert.True(t, errors.Is(err, iam.ErrTenantHasActiveOwner), "got %v", err)
		assert.Empty(t, token)
		assert.Equal(t, before, countUsers(t, store), "a refused invite writes no user")
	})

	t.Run("already owned through a role binding", func(t *testing.T) {
		store, ownerID := setup(t)
		user, err := store.CreateUser(ctx, tenant, iam.CreateUserOptions{
			Email: "bound@acme.com", Username: "bound", Lifecycle: iam.LifecycleActive,
		})
		require.NoError(t, err)
		has, err := store.HasActiveOwner(ctx, tenant)
		require.NoError(t, err)
		require.False(t, has, "a user with neither role nor binding is not an owner")

		bound, err := store.UpdateUser(ctx, tenant, user.ID, iam.UpdateUserOptions{
			RoleBindings: &[]qrdbsdk.RoleBinding{{RoleID: ownerID, TenantID: tenant}},
		})
		require.NoError(t, err)
		require.NotContains(t, bound.Roles, ownerID, "the owner holds the role by its binding only")
		before := countUsers(t, store)

		has, err = store.HasActiveOwner(ctx, tenant)
		require.NoError(t, err)
		assert.True(t, has, "an active binding-only administrator is an owner")
		_, token, _, err := store.CreateFirstOwnerInvite(ctx, tenant, ownerOpts(ownerID),
			iamtest.NewMemoryInviteStore(), time.Hour)
		require.ErrorIs(t, err, iam.ErrTenantHasActiveOwner)
		assert.Empty(t, token)
		assert.Equal(t, before, countUsers(t, store), "a refused invite writes no user")
	})

	t.Run("owner activates between probe and write", func(t *testing.T) {
		store, ownerID := setup(t)
		inner := iamtest.NewMemoryInviteStore()
		invites := &activatingInviteStore{InviteStore: inner, store: store, ownerID: ownerID}

		user, token, record, err := store.CreateFirstOwnerInvite(ctx, tenant, ownerOpts(ownerID), invites, time.Hour)
		require.Error(t, err)
		assert.True(t, errors.Is(err, iam.ErrTenantHasActiveOwner), "got %v", err)
		assert.Nil(t, user)
		assert.Empty(t, token)
		assert.Nil(t, record)

		users, err := store.ListUsers(ctx, tenant, iam.ListOptions{Limit: 100})
		require.NoError(t, err)
		require.Len(t, users, 1, "only the activated owner remains")
		assert.Equal(t, "racer", users[0].Username)

		require.NotEmpty(t, invites.last)
		_, err = inner.Redeem(ctx, tenant, invites.last)
		assert.Error(t, err, "the minted token was spent")
	})
}

func TestCreateInvitedUser_NonPendingUserGetsNoInvite(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	store, _ := newInviteTestStore(t, nil)

	// No invite store at all: a user that is not pending must not need one.
	user, token, record, err := store.CreateInvitedUser(ctx, "acme",
		iam.CreateUserOptions{Email: "ann@acme.com", Username: "ann", Lifecycle: iam.LifecycleActive}, nil, 0)
	require.NoError(t, err)

	assert.Equal(t, iam.LifecycleActive, user.Lifecycle)
	assert.Empty(t, token)
	assert.Nil(t, record)
}

func TestCreateInvitedUser_NoInviteStoreRefusesBeforeWriting(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	store, mem := newInviteTestStore(t, nil)

	_, _, _, err := store.CreateInvitedUser(ctx, "acme",
		iam.CreateUserOptions{Email: "cy@acme.com", Username: "cyd"}, nil, 0)
	require.ErrorIs(t, err, iam.ErrInviteStoreUnavailable)

	_, getErr := mem.GetUserByEmail(ctx, "acme", "cy@acme.com")
	assert.Error(t, getErr, "a pending user was written with no invite to activate it")
}

func TestCreateInvitedUser_InviteFailureRollsBackUser(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	store, mem := newInviteTestStore(t, nil)
	cause := errors.New("invite store unreachable")

	_, token, _, err := store.CreateInvitedUser(ctx, "acme",
		iam.CreateUserOptions{Email: "dee@acme.com", Username: "dee"}, &failingCreateInviteStore{err: cause}, 0)
	require.ErrorIs(t, err, cause)
	assert.Empty(t, token)

	_, getErr := mem.GetUserByEmail(ctx, "acme", "dee@acme.com")
	assert.Error(t, getErr, "the user survived a create whose invite could not be issued")
}

func TestCreateInvitedUser_AttachFailureSpendsTokenAndRollsBackUser(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	cause := errors.New("user store unavailable")
	store, mem := newInviteTestStore(t, func(u iam.UserStorage) iam.UserStorage {
		return &failingUpdateStorage{UserStorage: u, err: cause}
	})
	invites := &recordingInviteStore{InviteStore: iamtest.NewMemoryInviteStore()}

	_, _, _, err := store.CreateInvitedUser(ctx, "acme",
		iam.CreateUserOptions{Email: "eve@acme.com", Username: "eve"}, invites, 0)
	require.ErrorIs(t, err, cause)

	_, getErr := mem.GetUserByEmail(ctx, "acme", "eve@acme.com")
	assert.Error(t, getErr, "the user survived a create whose invite could not be attached")

	require.NotEmpty(t, invites.last, "the fixture never minted an invite")
	_, redeemErr := invites.Redeem(ctx, "acme", invites.last)
	assert.Error(t, redeemErr, "the minted invite outlived the rolled-back user")
}

func TestCreateInvitedUser_RollbackSurvivesCancellation(t *testing.T) {
	t.Parallel()
	store, mem := newInviteTestStore(t, nil)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// The invite store cancels the caller's context as it fails, the case where
	// a rollback bound to that context would be cancelled with it.
	invites := &cancellingInviteStore{cancel: cancel, err: errors.New("deadline")}
	_, _, _, err := store.CreateInvitedUser(ctx, "acme",
		iam.CreateUserOptions{Email: "fay@acme.com", Username: "fay"}, invites, 0)
	require.Error(t, err)
	require.Error(t, ctx.Err())

	_, getErr := mem.GetUserByEmail(context.Background(), "acme", "fay@acme.com")
	assert.Error(t, getErr, "the rollback was cancelled along with the request")
}

// cancellingInviteStore cancels the caller's context, then fails.
type cancellingInviteStore struct {
	iam.InviteStore
	cancel context.CancelFunc
	err    error
}

func (c *cancellingInviteStore) Create(context.Context, string, uint64, time.Duration) (string, *iam.InviteRecord, error) {
	c.cancel()
	return "", nil, c.err
}

func TestCreateInvitedUser_FailedRollbackIsTyped(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	cause := errors.New("user store unavailable")
	store, _ := newInviteTestStore(t, func(u iam.UserStorage) iam.UserStorage {
		return &undeletableStorage{
			failingUpdateStorage: failingUpdateStorage{UserStorage: u, err: cause},
			markErr:              errors.New("mark refused"),
		}
	})

	_, _, _, err := store.CreateInvitedUser(ctx, "acme",
		iam.CreateUserOptions{Email: "gus@acme.com", Username: "gus"}, iamtest.NewMemoryInviteStore(), 0)

	var rollbackErr *iam.UserRollbackError
	require.ErrorAs(t, err, &rollbackErr)
	assert.NotEmpty(t, rollbackErr.UserID)
	assert.ErrorIs(t, err, cause, "the create's own failure must stay visible")
}

// userReaderFunc adapts a function to UserReader.
type userReaderFunc func(ctx context.Context, tenantID string, userID uint64) (*iam.User, error)

func (f userReaderFunc) GetUser(ctx context.Context, tenantID string, userID uint64) (*iam.User, error) {
	return f(ctx, tenantID, userID)
}

func TestRereadUserAfterFailedWrite_DetachesFromCancellation(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	reader := userReaderFunc(func(ctx context.Context, tenantID string, userID uint64) (*iam.User, error) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if _, ok := ctx.Deadline(); !ok {
			t.Error("re-read context has no deadline, want it bounded")
		}
		return &iam.User{ID: userID, TenantID: tenantID, Lifecycle: iam.LifecycleActive}, nil
	})

	user, err := iam.RereadUserAfterFailedWrite(ctx, reader, "t1", 30001)
	if err != nil {
		t.Fatalf("RereadUserAfterFailedWrite = %v, want the read to outlive the canceled request", err)
	}
	if user.ID != 30001 || user.Lifecycle != iam.LifecycleActive {
		t.Fatalf("user = %+v, want the persisted user", user)
	}
}

func TestRereadUserAfterFailedWrite_ReturnsReadError(t *testing.T) {
	t.Parallel()
	readErr := errors.New("read failed")
	reader := userReaderFunc(func(context.Context, string, uint64) (*iam.User, error) {
		return nil, readErr
	})

	if _, err := iam.RereadUserAfterFailedWrite(context.Background(), reader, "t1", 30001); !errors.Is(err, readErr) {
		t.Fatalf("RereadUserAfterFailedWrite = %v, want the read error", err)
	}
}

func TestCreateInvitedUser_InvalidInputWritesNothing(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	store, _ := newInviteTestStore(t, nil)
	invites := &recordingInviteStore{InviteStore: iamtest.NewMemoryInviteStore()}

	_, _, _, err := store.CreateInvitedUser(ctx, "acme",
		iam.CreateUserOptions{Email: "not-an-email"}, invites, 0)
	require.Error(t, err)
	assert.Empty(t, invites.last, "an invite was minted for a rejected create")
}

func TestCreateUserOptions_EffectiveLifecycle(t *testing.T) {
	t.Parallel()
	disabled, enabled := false, true
	tests := []struct {
		name string
		opts iam.CreateUserOptions
		want iam.Lifecycle
	}{
		{"default is pending", iam.CreateUserOptions{}, iam.LifecyclePending},
		{"enabled stays pending", iam.CreateUserOptions{Enabled: &enabled}, iam.LifecyclePending},
		{"enabled false disables", iam.CreateUserOptions{Enabled: &disabled}, iam.LifecycleDisabled},
		{"explicit lifecycle wins", iam.CreateUserOptions{Enabled: &disabled, Lifecycle: iam.LifecyclePending}, iam.LifecyclePending},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tt.want, tt.opts.EffectiveLifecycle())
		})
	}
}

func TestClampInviteTTL(t *testing.T) {
	t.Parallel()
	assert.Equal(t, iam.DefaultInviteTTL, iam.ClampInviteTTL(0))
	assert.Equal(t, iam.DefaultInviteTTL, iam.ClampInviteTTL(-time.Hour))
	assert.Equal(t, 3*time.Hour, iam.ClampInviteTTL(3*time.Hour))
	assert.Equal(t, iam.MaxInviteTTL, iam.ClampInviteTTL(iam.MaxInviteTTL+time.Hour))
}

func TestInviteURL(t *testing.T) {
	t.Parallel()
	assert.Equal(t, "https://id.example.com/ui/#/invite/acme/tok",
		iam.InviteURL("https://id.example.com/", "acme", "tok"))
	// Path separators in either segment must not change the route.
	assert.Equal(t, "https://id.example.com/ui/#/invite/a%2Fb/t%2Fk",
		iam.InviteURL("https://id.example.com", "a/b", "t/k"))
}
