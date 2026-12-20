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

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
)

// Finding 2 (#2963 review): the PDP decides on the account's stored roles,
// not the token, so a scoped token is bounded by its scope first: a
// permission outside the scope is refused and the PDP is never asked it.
func TestRoleCeiling_TokenScopeBoundsDelegation(t *testing.T) {
	a := &ceilingAuthorizer{held: map[string]bool{"kv:get": true}}
	scoped := &qrdbsdk.Identity{Subject: "alice", TenantID: "home", ScopePermissions: []string{"users:*", "roles:*"}}
	err := AuthorizeRoleCeiling(context.Background(), a, scoped, "t1", []string{"kv:get"})
	var ce *RoleCeilingError
	if !errors.As(err, &ce) {
		t.Fatalf("expected *RoleCeilingError, got %T %v", err, err)
	}
	if RoleCeilingUndecided(err) {
		t.Fatalf("a scope refusal is a decision, not an outage: %v", err)
	}
	if len(a.asked) != 0 {
		t.Fatalf("authorizer asked %v for a permission outside the token scope", a.asked)
	}

	scoped.ScopePermissions = append(scoped.ScopePermissions, "kv:*")
	if err := AuthorizeRoleCeiling(context.Background(), a, scoped, "t1", []string{"kv:get"}); err != nil {
		t.Fatalf("within the token scope and held: expected nil, got %v", err)
	}
}

// Finding 8 (#2963 review): only an authorizer error that is not a denial
// leaves the ceiling undecided.
func TestRoleCeiling_Undecided(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want bool
	}{
		{"outage", &RoleCeilingError{Err: errors.New("lookup failed")}, true},
		{"permission denied", &RoleCeilingError{Err: &qrdbsdk.PermissionDeniedError{}}, false},
		{"abac denied", &RoleCeilingError{Err: &qrdbsdk.ABACPolicyDeniedError{}}, false},
		{"no cause", &RoleCeilingError{}, false},
		{"not a ceiling error", errors.New("other"), false},
		{"nil", nil, false},
	}
	for _, c := range cases {
		if got := RoleCeilingUndecided(c.err); got != c.want {
			t.Errorf("%s: RoleCeilingUndecided = %v, want %v", c.name, got, c.want)
		}
	}
}

// Finding 4 (#2963 review): a lookup that yields no role, or a role of
// another tenant, is not skipped as granting nothing.
func TestRoleCeiling_RolePermissionsRefusesMissingAndForeign(t *testing.T) {
	roles := map[string]*Role{
		"nil":     nil,
		"foreign": {ID: "foreign", TenantID: "t2", Permissions: []string{"users:delete"}},
	}
	lookup := func(_ context.Context, _ string, id string) (*Role, error) { return roles[id], nil }
	for _, id := range []string{"nil", "foreign"} {
		if _, err := RolePermissions(context.Background(), lookup, "t1", []string{id}); !errors.Is(err, ErrRoleNotFound) {
			t.Fatalf("role %q: err = %v, want ErrRoleNotFound", id, err)
		}
	}
}

func newBoundedFixture(t *testing.T, perms []string) (*MemoryStorage, *IdentityStore, *Role, uint64) {
	t.Helper()
	mem := NewMemoryStorage()
	store := NewIdentityStore(IdentityStoreOptions{UserStorage: mem, RoleStorage: mem})
	role, err := store.CreateRole(context.Background(), cascadeTenant, CreateRoleOptions{Name: "Bounded", Permissions: perms})
	if err != nil {
		t.Fatalf("CreateRole: %v", err)
	}
	return mem, store, role, createBindingRaceUser(t, mem, 0)
}

// Findings 1 and 5 (#2963 review): the bounded grant decides the ceiling on
// the role it writes and writes nothing when refused.
func TestAssignRoleBounded_Ceiling(t *testing.T) {
	ctx := context.Background()
	mem, store, role, uid := newBoundedFixture(t, []string{"kv:get", "users:delete"})

	a := &ceilingAuthorizer{held: map[string]bool{"kv:get": true}}
	err := store.AssignRoleBounded(ctx, cascadeTenant, uid, role.ID, RoleCeilingCheck(ctx, a, ceilingCaller, cascadeTenant))
	var ce *RoleCeilingError
	if !errors.As(err, &ce) {
		t.Fatalf("above the ceiling: expected *RoleCeilingError, got %T %v", err, err)
	}
	if got := storedRoles(t, mem, uid); len(got) != 0 {
		t.Fatalf("refused assign wrote roles %v", got)
	}
	if err := store.AssignRoleBounded(ctx, cascadeTenant, uid, role.ID, nil); !errors.As(err, new(*RoleCeilingUnavailableError)) {
		t.Fatalf("nil check: err = %v, want *RoleCeilingUnavailableError", err)
	}
	if err := store.AssignRoleBounded(ctx, cascadeTenant, uid, "missing", RoleCeilingCheck(ctx, a, ceilingCaller, cascadeTenant)); !errors.Is(err, ErrRoleNotFound) {
		t.Fatalf("missing role: err = %v, want ErrRoleNotFound", err)
	}

	a.held["users:delete"] = true
	if err := store.AssignRoleBounded(ctx, cascadeTenant, uid, role.ID, RoleCeilingCheck(ctx, a, ceilingCaller, cascadeTenant)); err != nil {
		t.Fatalf("within the ceiling: %v", err)
	}
	if got := storedRoles(t, mem, uid); len(got) != 1 || got[0] != role.ID {
		t.Fatalf("roles = %v, want [%s]", got, role.ID)
	}
}

func TestAddUserRoleBindingBounded_Ceiling(t *testing.T) {
	ctx := context.Background()
	mem, store, role, uid := newBoundedFixture(t, []string{"kv:get", "users:delete"})

	a := &ceilingAuthorizer{held: map[string]bool{"kv:get": true}}
	err := store.AddUserRoleBindingBounded(ctx, cascadeTenant, uid, bindingTo(role.ID), RoleCeilingCheck(ctx, a, ceilingCaller, cascadeTenant))
	var ce *RoleCeilingError
	if !errors.As(err, &ce) {
		t.Fatalf("above the ceiling: expected *RoleCeilingError, got %T %v", err, err)
	}
	if got := storedBindings(t, mem, uid); len(got) != 0 {
		t.Fatalf("refused bind wrote bindings %v", got)
	}
	if err := store.AddUserRoleBindingBounded(ctx, cascadeTenant, uid, bindingTo(role.ID), nil); !errors.As(err, new(*RoleCeilingUnavailableError)) {
		t.Fatalf("nil check: err = %v, want *RoleCeilingUnavailableError", err)
	}

	a.held["users:delete"] = true
	if err := store.AddUserRoleBindingBounded(ctx, cascadeTenant, uid, bindingTo(role.ID), RoleCeilingCheck(ctx, a, ceilingCaller, cascadeTenant)); err != nil {
		t.Fatalf("within the ceiling: %v", err)
	}
	if got := storedBindings(t, mem, uid); !bindsRole(got, role.ID) {
		t.Fatalf("bindings = %v, want %s bound", got, role.ID)
	}
}

// Finding 5 (#2963 review): a role widened after the first read is decided
// again on the retried write, so the widened role is not bound.
func TestAddUserRoleBindingBounded_RoleWidenedBeforeRetry(t *testing.T) {
	ctx := context.Background()
	mem := NewMemoryStorage()
	users := &interleavingBindingSwapStorage{MemoryStorage: mem}
	store, a, b := newBindingRaceFixture(t, mem, users)
	uid := createBindingRaceUser(t, mem, 0)

	authz := &ceilingAuthorizer{held: map[string]bool{}}
	other := NewIdentityStore(IdentityStoreOptions{UserStorage: mem, RoleStorage: mem})
	users.between = func() {
		widened := []string{"users:delete"}
		if _, err := other.UpdateRole(ctx, cascadeTenant, b.ID, UpdateRoleOptions{Permissions: &widened}); err != nil {
			t.Errorf("interleaved UpdateRole: %v", err)
		}
		if err := other.AddUserRoleBinding(ctx, cascadeTenant, uid, bindingTo(a.ID)); err != nil {
			t.Errorf("interleaved AddUserRoleBinding: %v", err)
		}
	}
	err := store.AddUserRoleBindingBounded(ctx, cascadeTenant, uid, bindingTo(b.ID), RoleCeilingCheck(ctx, authz, ceilingCaller, cascadeTenant))
	var ce *RoleCeilingError
	if !errors.As(err, &ce) {
		t.Fatalf("expected *RoleCeilingError on the retry, got %T %v", err, err)
	}
	if got := storedBindings(t, mem, uid); bindsRole(got, b.ID) || !bindsRole(got, a.ID) {
		t.Fatalf("bindings = %v, want %s kept and %s not bound", got, a.ID, b.ID)
	}
	if n := users.swaps.Load(); n != 1 {
		t.Fatalf("swaps = %d, want 1 (the lost one; the retry is refused before a swap)", n)
	}
}
