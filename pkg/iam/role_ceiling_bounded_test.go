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

// Finding 5 (#2963 review): a lost swap re-reads the user and decides the
// ceiling again on the retried write. A role change cannot interleave in
// this process (role_grant_lock.go; TestAddUserRoleBindingBounded_
// RoleChangeWaitsForGrant), so the competing write here is a user write.
func TestAddUserRoleBindingBounded_RetryDecidesAgain(t *testing.T) {
	ctx := context.Background()
	mem := NewMemoryStorage()
	users := &interleavingBindingSwapStorage{MemoryStorage: mem}
	store, a, b := newBindingRaceFixture(t, mem, users)
	uid := createBindingRaceUser(t, mem, 0)

	authz := &ceilingAuthorizer{held: map[string]bool{}}
	other := NewIdentityStore(IdentityStoreOptions{UserStorage: mem, RoleStorage: mem})
	users.between = func() {
		if err := other.AddUserRoleBinding(ctx, cascadeTenant, uid, bindingTo(a.ID)); err != nil {
			t.Errorf("interleaved AddUserRoleBinding: %v", err)
		}
	}
	ceiling := RoleCeilingCheck(ctx, authz, ceilingCaller, cascadeTenant)
	decided := 0
	check := func(role *Role) error {
		decided++
		return ceiling(role)
	}
	if err := store.AddUserRoleBindingBounded(ctx, cascadeTenant, uid, bindingTo(b.ID), check); err != nil {
		t.Fatalf("AddUserRoleBindingBounded: %v", err)
	}
	if got := storedBindings(t, mem, uid); !bindsRole(got, b.ID) || !bindsRole(got, a.ID) {
		t.Fatalf("bindings = %v, want %s kept and %s bound", got, a.ID, b.ID)
	}
	if n := users.swaps.Load(); n != 2 {
		t.Fatalf("swaps = %d, want 2 (the lost one and the retry)", n)
	}
	if decided != 2 {
		t.Fatalf("ceiling decided %d times, want 2 (once per attempt)", decided)
	}
}

// globalRoleLookup looks every role up in owner, ignoring the tenant asked,
// as role storage keyed by the global role ID does.
type globalRoleLookup struct {
	*MemoryStorage
	owner string
}

func (g globalRoleLookup) GetRole(ctx context.Context, _ string, roleID string) (*Role, error) {
	return g.MemoryStorage.GetRole(ctx, g.owner, roleID)
}

// #2963 review P0 2: UpdateRole writes only a role the named tenant owns; a
// role another tenant owns is not found and is left as it was.
func TestUpdateRole_ForeignTenantRoleNotFound(t *testing.T) {
	ctx := context.Background()
	mem := NewMemoryStorage()
	if err := mem.CreateRole(ctx, &Role{ID: "r-foreign", TenantID: "t2", Name: "other", Permissions: []string{"kv:get"}}); err != nil {
		t.Fatalf("CreateRole: %v", err)
	}
	store := NewIdentityStore(IdentityStoreOptions{UserStorage: mem, RoleStorage: globalRoleLookup{MemoryStorage: mem, owner: "t2"}})
	widened := []string{"*:*"}
	if _, err := store.UpdateRole(ctx, "t1", "r-foreign", UpdateRoleOptions{Permissions: &widened}); !errors.Is(err, ErrRoleNotFound) {
		t.Fatalf("foreign role: err = %v, want ErrRoleNotFound", err)
	}
	got, err := mem.GetRole(ctx, "t2", "r-foreign")
	if err != nil {
		t.Fatalf("GetRole: %v", err)
	}
	if len(got.Permissions) != 1 || got.Permissions[0] != "kv:get" {
		t.Fatalf("foreign role permissions = %v, want [kv:get] unchanged", got.Permissions)
	}
	if _, err := store.UpdateRole(ctx, "t2", "r-foreign", UpdateRoleOptions{Permissions: &widened}); err != nil {
		t.Fatalf("owner tenant update: %v", err)
	}
}

// #2963 review P0 1: the ceiling a transport binds to the context is decided
// by the shared write; nothing bound refuses any role that grants a
// permission and asks nothing of a role that grants none.
func TestRoleCeilingCheckFromContext(t *testing.T) {
	ctx := context.Background()
	role := &Role{TenantID: "t1", Permissions: []string{"kv:get"}}
	if err := RoleCeilingCheckFromContext(ctx, "t1")(role); !errors.As(err, new(*RoleCeilingUnavailableError)) {
		t.Fatalf("nothing bound: err = %v, want *RoleCeilingUnavailableError", err)
	}
	if err := RoleCeilingCheckFromContext(ctx, "t1")(&Role{TenantID: "t1"}); err != nil {
		t.Fatalf("empty role, nothing bound: %v", err)
	}
	a := &ceilingAuthorizer{held: map[string]bool{}}
	bound := ContextWithRoleCeiling(ctx, a, nil)
	if err := RoleCeilingCheckFromContext(bound, "t1")(role); !errors.As(err, new(*RoleCeilingUnauthenticatedError)) {
		t.Fatalf("no identity: err = %v, want *RoleCeilingUnauthenticatedError", err)
	}
	bound = ContextWithRoleCeiling(ctx, a, ceilingCaller)
	if err := RoleCeilingCheckFromContext(bound, "t1")(role); !errors.As(err, new(*RoleCeilingError)) {
		t.Fatalf("not held: err = %v, want *RoleCeilingError", err)
	}
	a.held["kv:get"] = true
	if err := RoleCeilingCheckFromContext(bound, "t1")(role); err != nil {
		t.Fatalf("held: %v", err)
	}
}
