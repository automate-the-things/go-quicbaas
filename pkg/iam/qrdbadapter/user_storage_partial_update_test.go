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

package qrdbadapter

import (
	"context"
	"testing"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
)

// staleReadStorage runs afterGet once, right after the identity store has read
// the user, so a test can change the stored record between that read and the
// write that follows it: the window a concurrent revoke lands in.
type staleReadStorage struct {
	*QRDBUserStorage
	afterGet func()
}

func (s *staleReadStorage) GetUser(ctx context.Context, tenantID string, userID uint64) (*iam.User, error) {
	u, err := s.QRDBUserStorage.GetUser(ctx, tenantID, userID)
	if s.afterGet != nil {
		f := s.afterGet
		s.afterGet = nil
		f()
	}
	return u, err
}

func TestIdentityStore_UpdateUser_DoesNotRestoreAConcurrentRevoke(t *testing.T) {
	ctx := context.Background()
	fake := newFakeUserServicer()
	storage := newTestUserStorage(t, fake)

	user := newTestUser()
	if len(user.Roles) == 0 {
		user.Roles = []string{"role-admin"}
	}
	if err := storage.CreateUser(ctx, user); err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	id := user.ID

	wrapped := &staleReadStorage{QRDBUserStorage: storage}
	wrapped.afterGet = func() {
		stored := fake.users[id]
		stored.RoleIDs = nil
		stored.Lifecycle = qrdbsdk.LifecycleDisabled
	}
	store := iam.NewIdentityStore(iam.IdentityStoreOptions{
		UserStorage: wrapped,
		RoleStorage: iam.NewMemoryStorage(),
	})

	newName := "Alice Renamed"
	returned, err := store.UpdateUser(ctx, testTenant, id, iam.UpdateUserOptions{Name: &newName})
	if err != nil {
		t.Fatalf("UpdateUser: %v", err)
	}
	// The caller is answered with the committed record, not the pre-write
	// snapshot that still held the revoked role and the enabled lifecycle.
	if len(returned.Roles) != 0 {
		t.Errorf("returned Roles = %v, want the concurrently revoked roles absent", returned.Roles)
	}
	if string(returned.Lifecycle) != string(qrdbsdk.LifecycleDisabled) {
		t.Errorf("returned Lifecycle = %q, want %q", returned.Lifecycle, qrdbsdk.LifecycleDisabled)
	}
	if returned.Name != newName {
		t.Errorf("returned Name = %q, want %q", returned.Name, newName)
	}

	got := fake.users[id]
	if len(got.RoleIDs) != 0 {
		t.Errorf("RoleIDs = %v, want the concurrently revoked roles to stay revoked", got.RoleIDs)
	}
	if got.Lifecycle != qrdbsdk.LifecycleDisabled {
		t.Errorf("Lifecycle = %q, want %q to survive the rename", got.Lifecycle, qrdbsdk.LifecycleDisabled)
	}
	if got.Name != newName {
		t.Errorf("Name = %q, want %q", got.Name, newName)
	}
	req := fake.lastUpdate
	if req == nil {
		t.Fatal("no UpdateUser request reached the store")
	}
	if req.RoleIDs != nil {
		t.Errorf("request RoleIDs = %v, want nil", req.RoleIDs)
	}
	if req.Lifecycle != "" {
		t.Errorf("request Lifecycle = %q, want empty", req.Lifecycle)
	}
	if req.CertBindings != nil {
		t.Errorf("request CertBindings = %v, want nil", req.CertBindings)
	}
}

// TestIdentityStore_RoleChange_DoesNotUndoAConcurrentDisable pins that
// AssignRole and RevokeRole write only the role list: a disable stored
// between their read and their write stays.
func TestIdentityStore_RoleChange_DoesNotUndoAConcurrentDisable(t *testing.T) {
	cases := []struct {
		name string
		// change returns the user the store answered with, or nil when the
		// operation returns none.
		change    func(ctx context.Context, store *iam.IdentityStore, id uint64) (*iam.User, error)
		wantRoles []string
	}{
		{
			name: "assign",
			change: func(ctx context.Context, store *iam.IdentityStore, id uint64) (*iam.User, error) {
				return nil, store.AssignRole(ctx, testTenant, id, "role-ops")
			},
			wantRoles: []string{"role-admin", "role-ops"},
		},
		{
			name: "revoke",
			change: func(ctx context.Context, store *iam.IdentityStore, id uint64) (*iam.User, error) {
				return nil, store.RevokeRole(ctx, testTenant, id, "role-admin")
			},
			wantRoles: nil,
		},
		{
			name: "update roles",
			change: func(ctx context.Context, store *iam.IdentityStore, id uint64) (*iam.User, error) {
				roles := []string{"role-ops"}
				return store.UpdateUser(ctx, testTenant, id, iam.UpdateUserOptions{Roles: &roles})
			},
			wantRoles: []string{"role-ops"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			fake := newFakeUserServicer()
			storage := newTestUserStorage(t, fake)

			user := newTestUser()
			user.Roles = []string{"role-admin"}
			if err := storage.CreateUser(ctx, user); err != nil {
				t.Fatalf("CreateUser: %v", err)
			}
			id := user.ID

			roles := iam.NewMemoryStorage()
			wrapped := &staleReadStorage{QRDBUserStorage: storage}
			store := iam.NewIdentityStore(iam.IdentityStoreOptions{UserStorage: wrapped, RoleStorage: roles})
			if _, err := store.CreateRole(ctx, testTenant, iam.CreateRoleOptions{ID: "role-ops", Name: "Ops"}); err != nil {
				t.Fatalf("CreateRole: %v", err)
			}
			wrapped.afterGet = func() {
				fake.users[id].Lifecycle = qrdbsdk.LifecycleDisabled
			}

			returned, err := tc.change(ctx, store, id)
			if err != nil {
				t.Fatalf("role change: %v", err)
			}
			if returned != nil && string(returned.Lifecycle) != string(qrdbsdk.LifecycleDisabled) {
				t.Errorf("returned Lifecycle = %q, want the concurrent disable %q", returned.Lifecycle, qrdbsdk.LifecycleDisabled)
			}

			got := fake.users[id]
			if got.Lifecycle != qrdbsdk.LifecycleDisabled {
				t.Errorf("Lifecycle = %q, want %q to survive the role change", got.Lifecycle, qrdbsdk.LifecycleDisabled)
			}
			if len(got.RoleIDs) != len(tc.wantRoles) {
				t.Fatalf("RoleIDs = %v, want %v", got.RoleIDs, tc.wantRoles)
			}
			for i, r := range tc.wantRoles {
				if got.RoleIDs[i] != r {
					t.Errorf("RoleIDs = %v, want %v", got.RoleIDs, tc.wantRoles)
				}
			}
		})
	}
}

func TestQRDBUserStorage_UpdateUserFields_SendsOnlyNamedFields(t *testing.T) {
	ctx := context.Background()
	fake := newFakeUserServicer()
	storage := newTestUserStorage(t, fake)

	user := newTestUser()
	if err := storage.CreateUser(ctx, user); err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	user.Roles = []string{"role-admin", "role-viewer"}

	if _, err := storage.UpdateUserFields(ctx, user, iam.UserFieldRoles); err != nil {
		t.Fatalf("UpdateUserFields: %v", err)
	}

	req := fake.lastUpdate
	if req == nil {
		t.Fatal("no UpdateUser request reached the store")
	}
	if len(req.RoleIDs) != 2 {
		t.Errorf("request RoleIDs = %v, want the two named roles", req.RoleIDs)
	}
	if req.Username != "" || req.Email != "" || req.Name != "" || req.Lifecycle != "" {
		t.Errorf("request carries unnamed fields: username=%q email=%q name=%q lifecycle=%q",
			req.Username, req.Email, req.Name, req.Lifecycle)
	}
	if req.Attributes != nil || req.AuthMethods != nil || req.CertBindings != nil {
		t.Errorf("request carries unnamed collections: attributes=%v authMethods=%v certBindings=%v",
			req.Attributes, req.AuthMethods, req.CertBindings)
	}
	if req.LastAuth != nil {
		t.Errorf("request LastAuth = %v, want nil", req.LastAuth)
	}
}

// An explicit empty roles list is a change that removes every role, so the
// field-scoped write must send it as an empty, non-nil list rather than as
// "roles unchanged".
func TestIdentityStore_UpdateUser_EmptyRolesClearsThem(t *testing.T) {
	ctx := context.Background()
	fake := newFakeUserServicer()
	storage := newTestUserStorage(t, fake)

	user := newTestUser()
	if len(user.Roles) == 0 {
		user.Roles = []string{"role-admin"}
	}
	if err := storage.CreateUser(ctx, user); err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	store := iam.NewIdentityStore(iam.IdentityStoreOptions{
		UserStorage: storage,
		RoleStorage: iam.NewMemoryStorage(),
	})

	empty := []string{}
	if _, err := store.UpdateUser(ctx, testTenant, user.ID, iam.UpdateUserOptions{Roles: &empty}); err != nil {
		t.Fatalf("UpdateUser: %v", err)
	}

	req := fake.lastUpdate
	if req == nil {
		t.Fatal("no UpdateUser request reached the store")
	}
	if req.RoleIDs == nil || len(req.RoleIDs) != 0 {
		t.Errorf("request RoleIDs = %#v, want an empty non-nil list", req.RoleIDs)
	}
	if got := fake.users[user.ID].RoleIDs; len(got) != 0 {
		t.Errorf("stored RoleIDs = %v, want none after clearing", got)
	}
}

// An update that names no field writes nothing, so it cannot write back a
// stale copy.
func TestIdentityStore_UpdateUser_NoChangeWritesNothing(t *testing.T) {
	ctx := context.Background()
	fake := newFakeUserServicer()
	storage := newTestUserStorage(t, fake)

	user := newTestUser()
	if len(user.Roles) == 0 {
		user.Roles = []string{"role-admin"}
	}
	if err := storage.CreateUser(ctx, user); err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	created := append([]string(nil), fake.users[user.ID].RoleIDs...)
	store := iam.NewIdentityStore(iam.IdentityStoreOptions{
		UserStorage: storage,
		RoleStorage: iam.NewMemoryStorage(),
	})

	fake.lastUpdate = nil
	if _, err := store.UpdateUser(ctx, testTenant, user.ID, iam.UpdateUserOptions{}); err != nil {
		t.Fatalf("UpdateUser: %v", err)
	}

	if fake.lastUpdate != nil {
		t.Errorf("an update naming no field sent %+v to the store", fake.lastUpdate)
	}
	got := fake.users[user.ID].RoleIDs
	if len(got) != len(created) {
		t.Fatalf("stored RoleIDs = %v, want %v unchanged", got, created)
	}
	for i := range created {
		if got[i] != created[i] {
			t.Errorf("stored RoleIDs = %v, want %v unchanged", got, created)
			break
		}
	}
}
