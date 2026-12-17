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
	"testing"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
)

// seedGroupsClaimUser stores two named roles and a user bound to them, and
// returns the user. The account carries no group list; the `groups` claim has
// only the role bindings to come from.
func seedGroupsClaimUser(t *testing.T, storage *MemoryStorage) *User {
	t.Helper()
	ctx := context.Background()
	for _, r := range []*Role{
		{ID: "role-dev", TenantID: "acme", Name: "developers"},
		{ID: "role-lead", TenantID: "acme", Name: "team-leads"},
	} {
		if err := storage.CreateRole(ctx, r); err != nil {
			t.Fatalf("CreateRole: %v", err)
		}
	}
	user := &User{
		ID:        7001,
		TenantID:  "acme",
		Username:  "alice",
		Name:      "Alice",
		Email:     "alice@acme.test",
		Roles:     []string{"role-dev", "role-lead"},
		Lifecycle: LifecycleActive,
	}
	if err := storage.CreateUser(ctx, user); err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	return user
}

var wantGroupsClaim = []string{"developers", "team-leads"}

// TestGroupsClaim_CodeGrantDerivesFromRoleBindings pins go-quicbaas#1027 on the
// authorization-code path: the ID token and the access token (which userinfo
// answers from) state the names of the roles the user is bound to.
func TestGroupsClaim_CodeGrantDerivesFromRoleBindings(t *testing.T) {
	t.Parallel()
	provider, _, _, _, storage := createTestOIDCProvider(t)
	user := seedGroupsClaimUser(t, storage)
	ctx := context.Background()

	resp, err := provider.generateTokenResponse(ctx, user, "app_groups_client", []string{"openid"}, "", "", nil)
	if err != nil {
		t.Fatalf("generateTokenResponse: %v", err)
	}

	idClaims, err := provider.ValidateIDToken(ctx, resp.IDToken)
	if err != nil {
		t.Fatalf("ValidateIDToken: %v", err)
	}
	if !slices.Equal(idClaims.Groups, wantGroupsClaim) {
		t.Fatalf("ID token groups = %v, want the bound role names %v", idClaims.Groups, wantGroupsClaim)
	}

	access, err := provider.ValidateAccessToken(ctx, resp.AccessToken)
	if err != nil {
		t.Fatalf("ValidateAccessToken: %v", err)
	}
	if !slices.Equal(access.Groups, wantGroupsClaim) {
		t.Fatalf("access token groups = %v, want %v", access.Groups, wantGroupsClaim)
	}

	info, err := provider.UserInfo(ctx, resp.AccessToken)
	if err != nil {
		t.Fatalf("UserInfo: %v", err)
	}
	if !slices.Equal(info.Groups, wantGroupsClaim) {
		t.Fatalf("userinfo groups = %v, want %v", info.Groups, wantGroupsClaim)
	}
}

// TestGroupsClaim_HardwareLoginDerivesFromRoleBindings covers the hardware
// issuance path, which resolves the claim in the provider before minting.
func TestGroupsClaim_HardwareLoginDerivesFromRoleBindings(t *testing.T) {
	t.Parallel()
	provider, _, _, _, storage := createTestOIDCProvider(t)
	user := seedGroupsClaimUser(t, storage)
	ctx := context.Background()

	set, err := provider.IssueHardwareTokens(ctx, HardwareTokenOptions{
		User:     user,
		ClientID: "app_groups_client",
		AMR:      []string{"webauthn"},
	})
	if err != nil {
		t.Fatalf("IssueHardwareTokens: %v", err)
	}
	access, err := provider.ValidateAccessToken(ctx, set.AccessToken)
	if err != nil {
		t.Fatalf("ValidateAccessToken: %v", err)
	}
	if !slices.Equal(access.Groups, wantGroupsClaim) {
		t.Fatalf("hardware access token groups = %v, want %v", access.Groups, wantGroupsClaim)
	}
}

// TestGroupsClaim_UnresolvableRolesRefuseIssuance pins that a failed role
// lookup stops issuance rather than minting a token whose groups claim
// silently under-states the account.
func TestGroupsClaim_UnresolvableRolesRefuseIssuance(t *testing.T) {
	t.Parallel()
	provider, _, _, _, _ := createTestOIDCProvider(t)
	ctx := context.Background()

	// No tenant: the role lookup fails validation, which is the shape of any
	// store failure other than not-found.
	user := &User{ID: 7002, Roles: []string{"role-dev"}, Lifecycle: LifecycleActive}

	if _, err := provider.generateTokenResponse(ctx, user, "app_groups_client", []string{"openid"}, "", "", nil); err == nil {
		t.Fatal("generateTokenResponse must refuse when the bound roles cannot be read")
	}
	if _, err := provider.IssueHardwareTokens(ctx, HardwareTokenOptions{User: user, ClientID: "app_groups_client"}); err == nil {
		t.Fatal("IssueHardwareTokens must refuse when the bound roles cannot be read")
	}
}

// seedBindingOnlyUser stores the two named roles and a user with no legacy
// role list who holds both through role bindings in their own tenant.
func seedBindingOnlyUser(t *testing.T, storage *MemoryStorage) *User {
	t.Helper()
	ctx := context.Background()
	user := seedGroupsClaimUser(t, storage)
	user.Roles = nil
	user.RoleBindings = []qrdbsdk.RoleBinding{{RoleID: "role-dev", TenantID: "acme"}, {RoleID: "role-lead"}}
	if err := storage.UpdateUser(ctx, user); err != nil {
		t.Fatalf("UpdateUser: %v", err)
	}
	stored, err := storage.GetUser(ctx, "acme", user.ID)
	if err != nil {
		t.Fatalf("GetUser: %v", err)
	}
	return stored
}

// TestGroupsClaim_IncludesBindingOnlyRoles: roles held only through bindings
// reach the groups claim of the ID token, access token and userinfo, and the
// access token's roles claim.
func TestGroupsClaim_IncludesBindingOnlyRoles(t *testing.T) {
	provider, _, _, _, storage := createTestOIDCProvider(t)
	user := seedBindingOnlyUser(t, storage)
	ctx := context.Background()

	resp, err := provider.generateTokenResponse(ctx, user, "app_groups_client", []string{"openid"}, "", "", nil)
	if err != nil {
		t.Fatalf("generateTokenResponse: %v", err)
	}
	idClaims, err := provider.ValidateIDToken(ctx, resp.IDToken)
	if err != nil {
		t.Fatalf("ValidateIDToken: %v", err)
	}
	if !slices.Equal(idClaims.Groups, wantGroupsClaim) {
		t.Fatalf("ID token groups = %v, want %v", idClaims.Groups, wantGroupsClaim)
	}
	access, err := provider.ValidateAccessToken(ctx, resp.AccessToken)
	if err != nil {
		t.Fatalf("ValidateAccessToken: %v", err)
	}
	if !slices.Equal(access.Groups, wantGroupsClaim) {
		t.Fatalf("access token groups = %v, want %v", access.Groups, wantGroupsClaim)
	}
	if want := []string{"role-dev", "role-lead"}; !slices.Equal(access.Roles, want) {
		t.Fatalf("access token roles = %v, want %v", access.Roles, want)
	}
	info, err := provider.UserInfo(ctx, resp.AccessToken)
	if err != nil {
		t.Fatalf("UserInfo: %v", err)
	}
	if !slices.Equal(info.Groups, wantGroupsClaim) {
		t.Fatalf("userinfo groups = %v, want %v", info.Groups, wantGroupsClaim)
	}
}

// TestGroupsClaim_RemovedBindingLeavesTheClaims: once a binding is removed, a
// newly issued token no longer names its role.
func TestGroupsClaim_RemovedBindingLeavesTheClaims(t *testing.T) {
	provider, _, _, _, storage := createTestOIDCProvider(t)
	user := seedBindingOnlyUser(t, storage)
	ctx := context.Background()
	store := NewIdentityStore(IdentityStoreOptions{UserStorage: storage, RoleStorage: storage})
	if err := store.RemoveUserRoleBinding(ctx, "acme", user.ID, qrdbsdk.RoleBinding{RoleID: "role-lead"}); err != nil {
		t.Fatalf("RemoveUserRoleBinding: %v", err)
	}
	user, err := storage.GetUser(ctx, "acme", user.ID)
	if err != nil {
		t.Fatalf("GetUser: %v", err)
	}

	resp, err := provider.generateTokenResponse(ctx, user, "app_groups_client", []string{"openid"}, "", "", nil)
	if err != nil {
		t.Fatalf("generateTokenResponse: %v", err)
	}
	access, err := provider.ValidateAccessToken(ctx, resp.AccessToken)
	if err != nil {
		t.Fatalf("ValidateAccessToken: %v", err)
	}
	if want := []string{"developers"}; !slices.Equal(access.Groups, want) {
		t.Fatalf("access token groups = %v, want %v", access.Groups, want)
	}
	if want := []string{"role-dev"}; !slices.Equal(access.Roles, want) {
		t.Fatalf("access token roles = %v, want %v", access.Roles, want)
	}
}

// TestGroupsClaim_HardwareLoginIncludesBindingOnlyRoles covers the hardware
// issuance path for roles held only through bindings.
func TestGroupsClaim_HardwareLoginIncludesBindingOnlyRoles(t *testing.T) {
	provider, _, _, _, storage := createTestOIDCProvider(t)
	user := seedBindingOnlyUser(t, storage)
	ctx := context.Background()

	set, err := provider.IssueHardwareTokens(ctx, HardwareTokenOptions{
		User:     user,
		ClientID: "app_groups_client",
		AMR:      []string{"webauthn"},
	})
	if err != nil {
		t.Fatalf("IssueHardwareTokens: %v", err)
	}
	access, err := provider.ValidateAccessToken(ctx, set.AccessToken)
	if err != nil {
		t.Fatalf("ValidateAccessToken: %v", err)
	}
	if !slices.Equal(access.Groups, wantGroupsClaim) {
		t.Fatalf("hardware access token groups = %v, want %v", access.Groups, wantGroupsClaim)
	}
	if want := []string{"role-dev", "role-lead"}; !slices.Equal(access.Roles, want) {
		t.Fatalf("hardware access token roles = %v, want %v", access.Roles, want)
	}
}

func TestEffectiveRoleIDs(t *testing.T) {
	tests := []struct {
		name string
		user *User
		want []string
	}{
		{name: "nil user", user: nil, want: nil},
		{name: "legacy only", user: &User{TenantID: "acme", Roles: []string{"a", "b"}}, want: []string{"a", "b"}},
		{name: "bindings only", user: &User{TenantID: "acme", RoleBindings: []qrdbsdk.RoleBinding{{RoleID: "a"}, {RoleID: "b", TenantID: "ACME"}}}, want: []string{"a", "b"}},
		{name: "duplicate across both", user: &User{TenantID: "acme", Roles: []string{"a"}, RoleBindings: []qrdbsdk.RoleBinding{{RoleID: "b"}, {RoleID: "a", TenantID: "acme"}}}, want: []string{"a", "b"}},
		{name: "binding into another tenant left out", user: &User{TenantID: "acme", RoleBindings: []qrdbsdk.RoleBinding{{RoleID: "x", TenantID: "other"}, {RoleID: "a"}}}, want: []string{"a"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := EffectiveRoleIDs(tc.user); !slices.Equal(got, tc.want) {
				t.Fatalf("EffectiveRoleIDs = %v, want %v", got, tc.want)
			}
		})
	}
}
