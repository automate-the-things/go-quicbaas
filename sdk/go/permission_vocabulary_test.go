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

package quicbaas

import (
	"errors"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	qrdbpermission "github.com/jeremyhahn/go-qrdb/pkg/permission"
	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
)

// The permission registry is process-global, so every test here names
// permissions no other test (or layer) uses.

func TestDeclarePermissions_RegistersScopeAndDefaultGrants(t *testing.T) {
	const p Permission = "declvocab-device:read"
	require.False(t, qrdbsdk.IsPermissionRegistered(p))

	require.NoError(t, DeclarePermissions(PermissionScopeTenantOnly,
		[]string{PermissionRoleAdmin, PermissionRoleOperator}, p))

	assert.True(t, qrdbsdk.IsPermissionRegistered(p))
	scope, err := qrdbpermission.LookupScope(p)
	require.NoError(t, err, "a declared permission must have a scope")
	assert.Equal(t, PermissionScopeTenantOnly, scope)
	assert.True(t, slices.Contains(qrdbsdk.PermissionsForRole(PermissionRoleAdmin), p))
	assert.True(t, slices.Contains(qrdbsdk.PermissionsForRole(PermissionRoleOperator), p))
	assert.False(t, slices.Contains(qrdbsdk.PermissionsForRole(PermissionRoleUser), p),
		"a role not named must not receive the grant")
}

func TestDeclarePermissions_RepeatIsIdempotent(t *testing.T) {
	const p Permission = "declvocab-repeat:read"
	require.NoError(t, DeclarePermissions(PermissionScopeSelf, nil, p))
	require.NoError(t, DeclarePermissions(PermissionScopeSelf, []string{PermissionRoleAuditor}, p),
		"an identical scope must be accepted again, and may add a default grant")
	assert.True(t, slices.Contains(qrdbsdk.PermissionsForRole(PermissionRoleAuditor), p))
}

func TestDeclarePermissions_ScopeConflictRefused(t *testing.T) {
	const p Permission = "declvocab-conflict:read"
	require.NoError(t, DeclarePermissions(PermissionScopeSelf, nil, p))

	err := DeclarePermissions(PermissionScopeCross, nil, p)
	var conflict *PermissionScopeConflictError
	require.True(t, errors.As(err, &conflict), "got %v", err)
	assert.Equal(t, p, conflict.Permission)

	scope, err := qrdbpermission.LookupScope(p)
	require.NoError(t, err)
	assert.Equal(t, PermissionScopeSelf, scope, "the refused declaration must not overwrite the scope")
}

func TestDeclarePermissions_PlatformPermissionRefused(t *testing.T) {
	before, err := qrdbpermission.LookupScope(qrdbsdk.PermissionAdminStatus)
	require.NoError(t, err)

	err = DeclarePermissions(PermissionScopeSelf, nil, qrdbsdk.PermissionAdminStatus)
	var already *PermissionAlreadyDeclaredError
	require.True(t, errors.As(err, &already), "got %v", err)

	after, err := qrdbpermission.LookupScope(qrdbsdk.PermissionAdminStatus)
	require.NoError(t, err)
	assert.Equal(t, before, after, "a platform permission's scope must not change")
}

func TestDeclarePermissions_FailedDeclarationRegistersNothing(t *testing.T) {
	const fresh Permission = "declvocab-atomic:read"
	err := DeclarePermissions(PermissionScopeSelf, nil, fresh, qrdbsdk.PermissionAdminStatus)
	require.Error(t, err)
	assert.False(t, qrdbsdk.IsPermissionRegistered(fresh),
		"a declaration refused for one permission must register none of them")
}

func TestDeclarePermissions_InvalidDeclarations(t *testing.T) {
	tests := []struct {
		name  string
		scope PermissionScope
		roles []string
		perms []Permission
	}{
		{name: "no permissions", scope: PermissionScopeSelf},
		{name: "no colon", scope: PermissionScopeSelf, perms: []Permission{"declvocab-bad"}},
		{name: "empty action", scope: PermissionScopeSelf, perms: []Permission{"declvocab-bad:"}},
		{name: "wildcard action", scope: PermissionScopeSelf, perms: []Permission{"declvocab-bad:*"}},
		{name: "wildcard resource", scope: PermissionScopeSelf, perms: []Permission{"*:read"}},
		{name: "identity-gated sentinel", scope: PermissionScopeSelf, perms: []Permission{PermissionIdentityGated}},
		{name: "unknown scope", scope: PermissionScope(99), perms: []Permission{"declvocab-badscope:read"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := DeclarePermissions(tt.scope, tt.roles, tt.perms...)
			var invalid *InvalidPermissionDeclarationError
			require.True(t, errors.As(err, &invalid), "got %v", err)
			assert.NotEmpty(t, invalid.Error())
			for _, p := range tt.perms {
				assert.False(t, qrdbsdk.IsPermissionRegistered(p))
			}
		})
	}
}

func TestDeclarePermissions_UngrantableRoleRefused(t *testing.T) {
	for _, r := range []string{qrdbsdk.PermissionRoleSO, "custom-role", ""} {
		const p Permission = "declvocab-role:read"
		err := DeclarePermissions(PermissionScopeSelf, []string{r}, p)
		var ungrantable *UngrantablePermissionRoleError
		require.True(t, errors.As(err, &ungrantable), "role %q: got %v", r, err)
		assert.Contains(t, ungrantable.Error(), PermissionRoleAdmin)
		assert.False(t, qrdbsdk.IsPermissionRegistered(p))
	}
}

func TestPermissionDeclarationErrors_Messages(t *testing.T) {
	assert.Contains(t, (&InvalidPermissionDeclarationError{Reason: "no permissions"}).Error(), "no permissions")
	assert.Contains(t, (&PermissionAlreadyDeclaredError{Permission: "a:b"}).Error(), "a:b")
	assert.Contains(t, (&PermissionScopeConflictError{
		Permission: "a:b", Declared: PermissionScopeSelf, Requested: PermissionScopeCross,
	}).Error(), "a:b")
}
