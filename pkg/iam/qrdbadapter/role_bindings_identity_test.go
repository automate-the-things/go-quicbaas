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

package qrdbadapter

import (
	"context"
	"slices"
	"testing"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
)

// newRoleBindingIdentityStore returns an IdentityStore over the adapter and
// its fake, a stored user holding role "role-admin" in its role list, and
// role "role-binder" in testTenant.
func newRoleBindingIdentityStore(t *testing.T) (*iam.IdentityStore, *fakeUserServicer, *iam.User) {
	t.Helper()
	ctx := context.Background()
	fake := newFakeUserServicer()
	storage := newTestUserStorage(t, fake)

	user := newTestUser()
	user.Roles = []string{"role-admin"}
	if err := storage.CreateUser(ctx, user); err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	roles := iam.NewMemoryStorage()
	if err := roles.CreateRole(ctx, &iam.Role{ID: "role-binder", Name: "binder", TenantID: testTenant}); err != nil {
		t.Fatalf("CreateRole: %v", err)
	}
	store := iam.NewIdentityStore(iam.IdentityStoreOptions{UserStorage: storage, RoleStorage: roles})
	fake.lastUpdate = nil
	return store, fake, user
}

// assertOnlyRoleBindings fails unless req changes the role bindings to want
// and nothing else: no role list, lifecycle, auth method, attribute or cert
// binding change rides along with a binding change.
func assertOnlyRoleBindings(t *testing.T, req *qrdbsdk.UpdateUserRequest, want []qrdbsdk.RoleBinding) {
	t.Helper()
	if req == nil {
		t.Fatal("no UpdateUser request reached the store")
	}
	if req.RoleBindings == nil || !slices.Equal(req.RoleBindings, want) {
		t.Errorf("request RoleBindings = %#v, want %#v", req.RoleBindings, want)
	}
	if req.RoleIDs != nil {
		t.Errorf("request RoleIDs = %#v, want nil (role list untouched)", req.RoleIDs)
	}
	if req.Lifecycle != "" {
		t.Errorf("request Lifecycle = %q, want none", req.Lifecycle)
	}
	if req.AuthMethods != nil || req.Attributes != nil || req.CertBindings != nil {
		t.Errorf("request carries other fields: auth=%v attrs=%v certs=%v", req.AuthMethods, req.Attributes, req.CertBindings)
	}
}

func TestIdentityStore_AddUserRoleBinding_WritesOnlyBindingField(t *testing.T) {
	ctx := context.Background()
	store, fake, user := newRoleBindingIdentityStore(t)
	before := fake.users[user.ID].Lifecycle

	if err := store.AddUserRoleBinding(ctx, testTenant, user.ID, qrdbsdk.RoleBinding{RoleID: "role-binder"}); err != nil {
		t.Fatalf("AddUserRoleBinding: %v", err)
	}
	want := []qrdbsdk.RoleBinding{{RoleID: "role-binder", TenantID: testTenant}}
	assertOnlyRoleBindings(t, fake.lastUpdate, want)

	stored := fake.users[user.ID]
	if !slices.Equal(stored.RoleBindings, want) {
		t.Errorf("stored RoleBindings = %#v, want %#v", stored.RoleBindings, want)
	}
	if !slices.Equal(stored.RoleIDs, []string{"role-admin"}) {
		t.Errorf("stored RoleIDs = %v, want [role-admin]", stored.RoleIDs)
	}
	if stored.Lifecycle != before {
		t.Errorf("stored Lifecycle = %q, want %q", stored.Lifecycle, before)
	}

	got, err := store.ListUserRoleBindings(ctx, testTenant, user.ID)
	if err != nil {
		t.Fatalf("ListUserRoleBindings: %v", err)
	}
	if !slices.Equal(got, want) {
		t.Errorf("ListUserRoleBindings = %#v, want %#v", got, want)
	}
}

func TestIdentityStore_RemoveUserRoleBinding_WritesOnlyBindingField(t *testing.T) {
	ctx := context.Background()
	store, fake, user := newRoleBindingIdentityStore(t)
	if err := store.AddUserRoleBinding(ctx, testTenant, user.ID, qrdbsdk.RoleBinding{RoleID: "role-binder"}); err != nil {
		t.Fatalf("AddUserRoleBinding: %v", err)
	}
	fake.lastUpdate = nil

	if err := store.RemoveUserRoleBinding(ctx, testTenant, user.ID, qrdbsdk.RoleBinding{RoleID: "role-binder"}); err != nil {
		t.Fatalf("RemoveUserRoleBinding: %v", err)
	}
	// Clearing the last binding sends an empty, non-nil set.
	assertOnlyRoleBindings(t, fake.lastUpdate, []qrdbsdk.RoleBinding{})
	if got := fake.users[user.ID].RoleBindings; len(got) != 0 {
		t.Errorf("stored RoleBindings = %#v, want none", got)
	}
	if got := fake.users[user.ID].RoleIDs; !slices.Equal(got, []string{"role-admin"}) {
		t.Errorf("stored RoleIDs = %v, want [role-admin]", got)
	}
}
