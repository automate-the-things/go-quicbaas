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
	"slices"
	"sync"
	"testing"
	"time"
)

// roleChangeWait is how long a test lets a concurrent role write run before it
// concludes the write is held back by the grant in progress.
const roleChangeWait = 200 * time.Millisecond

// widenDuringCheck wraps check: on its first call it starts a role update
// that widens roleID, from another IdentityStore over the same storage, and
// fails the test if that update commits while the grant being decided has not
// committed. The update's result is sent on the returned channel.
func widenDuringCheck(t *testing.T, mem *MemoryStorage, roleID string, check RoleGrantCheck) (RoleGrantCheck, <-chan error) {
	t.Helper()
	other := NewIdentityStore(IdentityStoreOptions{UserStorage: mem, RoleStorage: mem})
	updated := make(chan error, 1)
	var once sync.Once
	return func(role *Role) error {
		err := check(role)
		once.Do(func() {
			go func() {
				widened := []string{"kv:get", "users:delete"}
				_, uerr := other.UpdateRole(context.Background(), cascadeTenant, roleID, UpdateRoleOptions{Permissions: &widened})
				updated <- uerr
			}()
			select {
			case uerr := <-updated:
				t.Errorf("the role changed while a grant decided on it had not committed (update err = %v)", uerr)
				updated <- uerr
			case <-time.After(roleChangeWait):
			}
		})
		return err
	}, updated
}

func awaitRoleUpdate(t *testing.T, updated <-chan error) {
	t.Helper()
	select {
	case err := <-updated:
		if err != nil {
			t.Fatalf("role update after the grant: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the role update never ran after the grant committed")
	}
}

// #2963 review P1 4: a role change alone, with no competing user update,
// cannot land between the ceiling decision and the role-list write it
// gates; it lands after the grant committed.
func TestAssignRoleBounded_RoleChangeWaitsForGrant(t *testing.T) {
	ctx := context.Background()
	mem, store, role, uid := newBoundedFixture(t, []string{"kv:get"})
	a := &ceilingAuthorizer{held: map[string]bool{"kv:get": true}}
	check, updated := widenDuringCheck(t, mem, role.ID, RoleCeilingCheck(ctx, a, ceilingCaller, cascadeTenant))

	if err := store.AssignRoleBounded(ctx, cascadeTenant, uid, role.ID, check); err != nil {
		t.Fatalf("AssignRoleBounded: %v", err)
	}
	awaitRoleUpdate(t, updated)
	if got := storedRoles(t, mem, uid); len(got) != 1 || got[0] != role.ID {
		t.Fatalf("roles = %v, want [%s]", got, role.ID)
	}
	if slices.Contains(a.asked, "users:delete") {
		t.Fatalf("the widened definition was decided by the first grant: asked %v", a.asked)
	}
}

func TestAddUserRoleBindingBounded_RoleChangeWaitsForGrant(t *testing.T) {
	ctx := context.Background()
	mem, store, role, uid := newBoundedFixture(t, []string{"kv:get"})
	a := &ceilingAuthorizer{held: map[string]bool{"kv:get": true}}
	check, updated := widenDuringCheck(t, mem, role.ID, RoleCeilingCheck(ctx, a, ceilingCaller, cascadeTenant))

	if err := store.AddUserRoleBindingBounded(ctx, cascadeTenant, uid, bindingTo(role.ID), check); err != nil {
		t.Fatalf("AddUserRoleBindingBounded: %v", err)
	}
	awaitRoleUpdate(t, updated)
	if got := storedBindings(t, mem, uid); !bindsRole(got, role.ID) {
		t.Fatalf("bindings = %v, want %s bound", got, role.ID)
	}
}

// A grant decided outside the store (user create and update naming roles)
// holds the roles with HoldRoleGrants: no definition named is updated,
// deleted or recreated until it releases them. Naming a role twice, or two
// roles on one stripe, takes each stripe once.
func TestHoldRoleGrants_BlocksRoleWritesUntilReleased(t *testing.T) {
	ctx := context.Background()
	mem, store, role, _ := newBoundedFixture(t, []string{"kv:get"})

	release := HoldRoleGrants([]string{role.ID, "other", role.ID})
	done := make(chan error, 3)
	go func() {
		widened := []string{"*:*"}
		_, err := store.UpdateRole(ctx, cascadeTenant, role.ID, UpdateRoleOptions{Permissions: &widened})
		done <- err
	}()
	go func() { done <- store.DeleteRole(ctx, cascadeTenant, role.ID) }()
	go func() {
		_, err := store.CreateRole(ctx, cascadeTenant, CreateRoleOptions{ID: "other", Name: "Other"})
		done <- err
	}()
	select {
	case err := <-done:
		t.Fatalf("a role write committed while the role was held (err = %v)", err)
	case <-time.After(roleChangeWait):
	}

	release()
	for range 3 {
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Fatal("a role write never ran after the roles were released")
		}
	}
	if _, err := mem.GetRole(ctx, cascadeTenant, "other"); err != nil {
		t.Fatalf("created role: %v", err)
	}
}
