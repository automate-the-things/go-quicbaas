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

package iam

import (
	"context"
	"errors"
	"sync"
	"testing"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	qrdbtransport "github.com/jeremyhahn/go-qrdb/sdk/go/transport"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	dberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
)

// fieldRecordingUserStorage is a PartialUserUpdater over the mock store that
// records the field set of every partial write and refuses whole-record
// writes, so a test sees exactly which fields a call asked to change.
type fieldRecordingUserStorage struct {
	*mockUserStorage
	mu     sync.Mutex
	writes []UserFields
}

func (f *fieldRecordingUserStorage) UpdateUserFields(ctx context.Context, user *User, fields UserFields) (*User, error) {
	f.mu.Lock()
	f.writes = append(f.writes, fields)
	f.mu.Unlock()
	if err := f.mockUserStorage.UpdateUser(ctx, user); err != nil {
		return nil, err
	}
	return user, nil
}

func (f *fieldRecordingUserStorage) UpdateUser(context.Context, *User) error {
	return errors.New("whole-record write on a PartialUserUpdater store")
}

const rbTenant = "tenant1"

// newRoleBindingFixture returns a store over a recording user store, a user
// in rbTenant holding role "viewer" in its role list, and roles "viewer" and
// "editor" in rbTenant and "auditor" in "tenant2".
func newRoleBindingFixture(t *testing.T) (*IdentityStore, *fieldRecordingUserStorage, *User) {
	t.Helper()
	users := &fieldRecordingUserStorage{mockUserStorage: newMockUserStorage()}
	roles := newMockRoleStorage()
	store := NewIdentityStore(IdentityStoreOptions{
		UserStorage: users,
		RoleStorage: roles,
		Tenants:     &mockIdentityTenantManager{},
	})
	ctx := context.Background()
	for _, r := range []*Role{
		{ID: "viewer", Name: "viewer", TenantID: rbTenant},
		{ID: "editor", Name: "editor", TenantID: rbTenant},
		{ID: "auditor", Name: "auditor", TenantID: "tenant2"},
	} {
		require.NoError(t, roles.CreateRole(ctx, r))
	}
	user, err := store.CreateUser(ctx, rbTenant, CreateUserOptions{
		Email:    "rb@example.com",
		Username: "rbuser",
		Roles:    []string{"viewer"},
	})
	require.NoError(t, err)
	users.writes = nil
	return store, users, user
}

func TestUpdateUser_RoleBindings_WritesOnlyBindingField(t *testing.T) {
	store, users, user := newRoleBindingFixture(t)
	ctx := context.Background()

	bindings := []qrdbsdk.RoleBinding{{RoleID: "editor"}, {RoleID: "viewer", TenantID: rbTenant}}
	updated, err := store.UpdateUser(ctx, rbTenant, user.ID, UpdateUserOptions{RoleBindings: &bindings})
	require.NoError(t, err)

	require.Equal(t, []UserFields{UserFieldRoleBindings}, users.writes)
	assert.Equal(t, []qrdbsdk.RoleBinding{
		{RoleID: "editor", TenantID: rbTenant},
		{RoleID: "viewer", TenantID: rbTenant},
	}, updated.RoleBindings)
	assert.Equal(t, []string{"viewer"}, updated.Roles)
}

func TestUpdateUser_RoleBindings_EmptyClears(t *testing.T) {
	store, users, user := newRoleBindingFixture(t)
	ctx := context.Background()
	require.NoError(t, store.AddUserRoleBinding(ctx, rbTenant, user.ID, qrdbsdk.RoleBinding{RoleID: "editor"}))

	empty := []qrdbsdk.RoleBinding{}
	updated, err := store.UpdateUser(ctx, rbTenant, user.ID, UpdateUserOptions{RoleBindings: &empty})
	require.NoError(t, err)
	assert.Empty(t, updated.RoleBindings)
	assert.Equal(t, UserFieldRoleBindings, users.writes[len(users.writes)-1])
}

func TestUpdateUser_RoleBindings_UnknownRoleRefusedBeforeWrite(t *testing.T) {
	store, users, user := newRoleBindingFixture(t)
	ctx := context.Background()

	// "auditor" exists only in tenant2, so a blank tenant (the user's own)
	// names a role that does not exist.
	bindings := []qrdbsdk.RoleBinding{{RoleID: "editor"}, {RoleID: "auditor"}}
	_, err := store.UpdateUser(ctx, rbTenant, user.ID, UpdateUserOptions{RoleBindings: &bindings})
	require.Error(t, err)
	assert.Empty(t, users.writes)

	got, err := store.ListUserRoleBindings(ctx, rbTenant, user.ID)
	require.NoError(t, err)
	assert.Empty(t, got)
}

func TestRoleBinding_ListAddRemove(t *testing.T) {
	store, users, user := newRoleBindingFixture(t)
	ctx := context.Background()
	lifecycle := user.Lifecycle

	got, err := store.ListUserRoleBindings(ctx, rbTenant, user.ID)
	require.NoError(t, err)
	assert.Empty(t, got)

	require.NoError(t, store.AddUserRoleBinding(ctx, rbTenant, user.ID, qrdbsdk.RoleBinding{RoleID: "editor"}))
	require.NoError(t, store.AddUserRoleBinding(ctx, rbTenant, user.ID, qrdbsdk.RoleBinding{RoleID: "viewer", TenantID: rbTenant}))

	got, err = store.ListUserRoleBindings(ctx, rbTenant, user.ID)
	require.NoError(t, err)
	assert.Equal(t, []qrdbsdk.RoleBinding{
		{RoleID: "editor", TenantID: rbTenant},
		{RoleID: "viewer", TenantID: rbTenant},
	}, got)

	require.NoError(t, store.RemoveUserRoleBinding(ctx, rbTenant, user.ID, qrdbsdk.RoleBinding{RoleID: "editor", TenantID: rbTenant}))
	got, err = store.ListUserRoleBindings(ctx, rbTenant, user.ID)
	require.NoError(t, err)
	assert.Equal(t, []qrdbsdk.RoleBinding{{RoleID: "viewer", TenantID: rbTenant}}, got)

	// Every write named the binding field alone, and the role list and
	// lifecycle are as they were.
	assert.Equal(t, []UserFields{UserFieldRoleBindings, UserFieldRoleBindings, UserFieldRoleBindings}, users.writes)
	stored, err := store.GetUser(ctx, rbTenant, user.ID)
	require.NoError(t, err)
	assert.Equal(t, []string{"viewer"}, stored.Roles)
	assert.Equal(t, lifecycle, stored.Lifecycle)
}

func TestRoleBinding_ListIsACopy(t *testing.T) {
	store, _, user := newRoleBindingFixture(t)
	ctx := context.Background()
	require.NoError(t, store.AddUserRoleBinding(ctx, rbTenant, user.ID, qrdbsdk.RoleBinding{RoleID: "editor"}))

	got, err := store.ListUserRoleBindings(ctx, rbTenant, user.ID)
	require.NoError(t, err)
	got[0].RoleID = "mutated"

	again, err := store.ListUserRoleBindings(ctx, rbTenant, user.ID)
	require.NoError(t, err)
	assert.Equal(t, "editor", again[0].RoleID)
}

func TestRoleBinding_AddDuplicate(t *testing.T) {
	store, users, user := newRoleBindingFixture(t)
	ctx := context.Background()
	require.NoError(t, store.AddUserRoleBinding(ctx, rbTenant, user.ID, qrdbsdk.RoleBinding{RoleID: "editor"}))

	// The same binding, named with the tenant spelled out, is a duplicate.
	err := store.AddUserRoleBinding(ctx, rbTenant, user.ID, qrdbsdk.RoleBinding{RoleID: "editor", TenantID: rbTenant})
	require.ErrorIs(t, err, ErrRoleBindingAlreadyBound)
	assert.Len(t, users.writes, 1)
}

func TestRoleBinding_RemoveAbsent(t *testing.T) {
	store, users, user := newRoleBindingFixture(t)
	ctx := context.Background()

	err := store.RemoveUserRoleBinding(ctx, rbTenant, user.ID, qrdbsdk.RoleBinding{RoleID: "editor"})
	require.ErrorIs(t, err, ErrRoleBindingNotBound)

	// A role in the user's role list is not a binding.
	err = store.RemoveUserRoleBinding(ctx, rbTenant, user.ID, qrdbsdk.RoleBinding{RoleID: "viewer"})
	require.ErrorIs(t, err, ErrRoleBindingNotBound)
	assert.Empty(t, users.writes)
}

func TestRoleBinding_AddUnknownRole(t *testing.T) {
	store, users, user := newRoleBindingFixture(t)
	ctx := context.Background()

	for _, b := range []qrdbsdk.RoleBinding{
		{RoleID: "missing"},
		{RoleID: "auditor"},                     // exists only in tenant2
		{RoleID: "editor", TenantID: "tenant2"}, // exists only in tenant1
	} {
		err := store.AddUserRoleBinding(ctx, rbTenant, user.ID, b)
		require.Error(t, err, "binding %+v", b)
	}
	assert.Empty(t, users.writes)
}

func TestRoleBinding_InvalidInput(t *testing.T) {
	store, _, user := newRoleBindingFixture(t)
	ctx := context.Background()

	require.Error(t, store.AddUserRoleBinding(ctx, "", user.ID, qrdbsdk.RoleBinding{RoleID: "editor"}))
	require.Error(t, store.AddUserRoleBinding(ctx, rbTenant, 0, qrdbsdk.RoleBinding{RoleID: "editor"}))
	require.Error(t, store.AddUserRoleBinding(ctx, rbTenant, user.ID, qrdbsdk.RoleBinding{}))
	require.Error(t, store.RemoveUserRoleBinding(ctx, rbTenant, user.ID, qrdbsdk.RoleBinding{}))
	_, err := store.ListUserRoleBindings(ctx, rbTenant, 0)
	require.Error(t, err)
	_, err = store.ListUserRoleBindings(ctx, rbTenant, user.ID+1)
	require.Error(t, err)
}

func TestRoleBinding_WholeRecordStore(t *testing.T) {
	// A store without PartialUserUpdater gets the whole record.
	store := newTestIdentityStore()
	ctx := context.Background()
	require.NoError(t, store.roleStorage.CreateRole(ctx, &Role{ID: "editor", Name: "editor", TenantID: rbTenant}))
	user, err := store.CreateUser(ctx, rbTenant, CreateUserOptions{Email: "whole@example.com", Username: "whole"})
	require.NoError(t, err)

	require.NoError(t, store.AddUserRoleBinding(ctx, rbTenant, user.ID, qrdbsdk.RoleBinding{RoleID: "editor"}))
	got, err := store.ListUserRoleBindings(ctx, rbTenant, user.ID)
	require.NoError(t, err)
	assert.Equal(t, []qrdbsdk.RoleBinding{{RoleID: "editor", TenantID: rbTenant}}, got)

	require.NoError(t, store.RemoveUserRoleBinding(ctx, rbTenant, user.ID, qrdbsdk.RoleBinding{RoleID: "editor"}))
	got, err = store.ListUserRoleBindings(ctx, rbTenant, user.ID)
	require.NoError(t, err)
	assert.Empty(t, got)
}

// TestRoleBinding_RoleOfAnotherTenantIsRefused_QRDBRoleStorage drives the
// production role adapter, which looks a role up by its global ID: a role
// that exists only in tenant2 must not be bindable in the user's tenant,
// through either the single add or the bulk update, and nothing is written.
func TestRoleBinding_RoleOfAnotherTenantIsRefused_QRDBRoleStorage(t *testing.T) {
	ctx := context.Background()
	users := &fieldRecordingUserStorage{mockUserStorage: newMockUserStorage()}
	fc := &fakeRoleClient{getResp: &qrdbtransport.Role{ID: "other-role", Name: "other", TenantID: "tenant2"}}
	store := NewIdentityStore(IdentityStoreOptions{
		UserStorage: users,
		RoleStorage: NewQRDBRoleStorage(&fakeRoleResolver{client: fc}),
		Tenants:     &mockIdentityTenantManager{},
	})
	user, err := store.CreateUser(ctx, rbTenant, CreateUserOptions{Email: "xt@example.com", Username: "xtuser"})
	require.NoError(t, err)
	users.writes = nil

	err = store.AddUserRoleBinding(ctx, rbTenant, user.ID, qrdbsdk.RoleBinding{RoleID: "other-role"})
	require.Error(t, err)
	assert.True(t, errors.Is(err, ErrRoleNotFound), "want ErrRoleNotFound, got %v", err)
	assert.Equal(t, "other-role", fc.gotGet)

	bindings := []qrdbsdk.RoleBinding{{RoleID: "other-role"}}
	_, err = store.UpdateUser(ctx, rbTenant, user.ID, UpdateUserOptions{RoleBindings: &bindings})
	require.Error(t, err)
	assert.True(t, errors.Is(err, ErrRoleNotFound), "want ErrRoleNotFound, got %v", err)

	assert.Empty(t, users.writes)
	got, err := store.ListUserRoleBindings(ctx, rbTenant, user.ID)
	require.NoError(t, err)
	assert.Empty(t, got)

	// The same role named in its own tenant is refused as a cross-tenant
	// binding before the role is looked up, so the refusal says nothing of
	// whether the role exists there.
	fc.gotGet = ""
	err = store.AddUserRoleBinding(ctx, rbTenant, user.ID, qrdbsdk.RoleBinding{RoleID: "other-role", TenantID: "tenant2"})
	assert.True(t, errors.Is(err, ErrRoleBindingCrossTenant), "want ErrRoleBindingCrossTenant, got %v", err)
	assert.Empty(t, fc.gotGet, "a cross-tenant binding must not probe the role store")
	assert.Empty(t, users.writes)
}

// TestRoleBinding_CrossTenantRefused proves a write in tenant A cannot bind
// the user into tenant B, through every IdentityStore entry point, even when
// the role exists in B; and that B's role is not probed. A binding tenant
// that is the user's own, in any case, is accepted.
func TestRoleBinding_CrossTenantRefused(t *testing.T) {
	ctx := context.Background()
	store, users, user := newRoleBindingFixture(t)

	err := store.AddUserRoleBinding(ctx, rbTenant, user.ID, qrdbsdk.RoleBinding{RoleID: "auditor", TenantID: "tenant2"})
	assert.True(t, errors.Is(err, ErrRoleBindingCrossTenant), "add: want ErrRoleBindingCrossTenant, got %v", err)
	assert.Equal(t, dberrors.ErrCrossTenantAccess, err.(*dberrors.QBError).Code)

	// A role that does not exist in B gives the same refusal: no probe.
	err = store.AddUserRoleBinding(ctx, rbTenant, user.ID, qrdbsdk.RoleBinding{RoleID: "missing", TenantID: "tenant2"})
	assert.True(t, errors.Is(err, ErrRoleBindingCrossTenant), "add absent: want ErrRoleBindingCrossTenant, got %v", err)

	err = store.RemoveUserRoleBinding(ctx, rbTenant, user.ID, qrdbsdk.RoleBinding{RoleID: "auditor", TenantID: "tenant2"})
	assert.True(t, errors.Is(err, ErrRoleBindingCrossTenant), "remove: want ErrRoleBindingCrossTenant, got %v", err)

	bindings := []qrdbsdk.RoleBinding{{RoleID: "viewer"}, {RoleID: "auditor", TenantID: "tenant2"}}
	_, err = store.UpdateUser(ctx, rbTenant, user.ID, UpdateUserOptions{RoleBindings: &bindings})
	assert.True(t, errors.Is(err, ErrRoleBindingCrossTenant), "update: want ErrRoleBindingCrossTenant, got %v", err)

	assert.Empty(t, users.writes)
	got, err := store.ListUserRoleBindings(ctx, rbTenant, user.ID)
	require.NoError(t, err)
	assert.Empty(t, got)

	require.NoError(t, store.AddUserRoleBinding(ctx, rbTenant, user.ID, qrdbsdk.RoleBinding{RoleID: "editor", TenantID: rbTenant}))
	require.NoError(t, store.RemoveUserRoleBinding(ctx, rbTenant, user.ID, qrdbsdk.RoleBinding{RoleID: "editor", TenantID: rbTenant}))
}

func TestCheckRoleBindingTenant(t *testing.T) {
	assert.NoError(t, CheckRoleBindingTenant("t1", ""))
	assert.NoError(t, CheckRoleBindingTenant("t1", "  "))
	assert.NoError(t, CheckRoleBindingTenant("t1", "T1"))
	assert.ErrorIs(t, CheckRoleBindingTenant("t1", "t2"), ErrRoleBindingCrossTenant)
	assert.ErrorIs(t, CheckRoleBindingTenant(SystemTenantID, "t2"), ErrRoleBindingCrossTenant)
}
