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

package server

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/config"
)

// Every permission these tests declare is named for its own test: the
// registry is process-global, so a shared name would make one test's
// declaration another's conflict.

// A valid declaration is registered with its scope and its default grants.
func TestRegisterHostPermissions_RegistersScopeAndGrants(t *testing.T) {
	const p = "hostvocab_registers:read"
	require.NoError(t, registerHostPermissions([]PermissionDeclaration{{
		Permission: p,
		Scope:      PermissionScopeSelf,
		Roles:      []string{qrdbsdk.PermissionRoleOperator, qrdbsdk.PermissionRoleAdmin},
	}}))

	assert.True(t, qrdbsdk.IsPermissionRegistered(p))
	assert.True(t, qrdbsdk.HasPermissionRoleGrant(qrdbsdk.PermissionRoleOperator, p))
	assert.True(t, qrdbsdk.HasPermissionRoleGrant(qrdbsdk.PermissionRoleAdmin, p))
	assert.False(t, qrdbsdk.HasPermissionRoleGrant(qrdbsdk.PermissionRoleUser, p),
		"a role the declaration does not name must not be granted")
}

// Declaring the same definition again, with its roles in another order, is a
// no-op: a host that rebuilds its server in one process must not fail.
func TestRegisterHostPermissions_SameDefinitionIsIdempotent(t *testing.T) {
	const p = "hostvocab_idempotent:read"
	first := PermissionDeclaration{Permission: p, Scope: PermissionScopeTenantOnly,
		Roles: []string{qrdbsdk.PermissionRoleUser, qrdbsdk.PermissionRoleAuditor}}
	again := PermissionDeclaration{Permission: p, Scope: PermissionScopeTenantOnly,
		Roles: []string{qrdbsdk.PermissionRoleAuditor, qrdbsdk.PermissionRoleUser, qrdbsdk.PermissionRoleUser}}

	require.NoError(t, registerHostPermissions([]PermissionDeclaration{first}))
	require.NoError(t, registerHostPermissions([]PermissionDeclaration{again, again}))
}

// A permission another author owns, or one an earlier declaration defined
// otherwise, is refused: a host cannot re-scope or re-grant it.
func TestRegisterHostPermissions_Conflicts(t *testing.T) {
	const p = "hostvocab_conflict:read"
	require.NoError(t, registerHostPermissions([]PermissionDeclaration{{
		Permission: p, Scope: PermissionScopeSelf, Roles: []string{qrdbsdk.PermissionRoleOperator},
	}}))

	tests := []struct {
		name  string
		decls []PermissionDeclaration
		index int
	}{
		{
			name:  "go-qrdb's own permission",
			decls: []PermissionDeclaration{{Permission: string(qrdbsdk.PermissionAdminStatus), Scope: PermissionScopeSelf}},
		},
		{
			name: "earlier declaration with another scope",
			decls: []PermissionDeclaration{{Permission: p, Scope: PermissionScopeCross,
				Roles: []string{qrdbsdk.PermissionRoleOperator}}},
		},
		{
			name:  "earlier declaration with other roles",
			decls: []PermissionDeclaration{{Permission: p, Scope: PermissionScopeSelf}},
		},
		{
			name: "two definitions in one call",
			decls: []PermissionDeclaration{
				{Permission: "hostvocab_conflict:write", Scope: PermissionScopeSelf},
				{Permission: "hostvocab_conflict:write", Scope: PermissionScopeCross},
			},
			index: 1,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := registerHostPermissions(tt.decls)
			var conflict *PermissionDeclarationConflictError
			require.ErrorAs(t, err, &conflict)
			assert.Equal(t, tt.index, conflict.Index)
		})
	}
	assert.False(t, qrdbsdk.IsPermissionRegistered("hostvocab_conflict:write"),
		"a refused call must register nothing")
}

// Malformed declarations are refused with the offending index, and a refused
// call registers none of its declarations, valid ones included.
func TestRegisterHostPermissions_Invalid(t *testing.T) {
	tests := []struct {
		name string
		decl PermissionDeclaration
	}{
		{name: "empty", decl: PermissionDeclaration{Scope: PermissionScopeSelf}},
		{name: "no action", decl: PermissionDeclaration{Permission: "hostvocab_invalid", Scope: PermissionScopeSelf}},
		{name: "wildcard action", decl: PermissionDeclaration{Permission: "hostvocab_invalid:*", Scope: PermissionScopeSelf}},
		{name: "wildcard resource", decl: PermissionDeclaration{Permission: "*:read", Scope: PermissionScopeSelf}},
		{name: "whitespace", decl: PermissionDeclaration{Permission: " hostvocab_invalid:read", Scope: PermissionScopeSelf}},
		{name: "invalid scope", decl: PermissionDeclaration{Permission: "hostvocab_invalid:read", Scope: PermissionScope(99)}},
		{name: "security officer", decl: PermissionDeclaration{Permission: "hostvocab_invalid:read",
			Scope: PermissionScopeSelf, Roles: []string{qrdbsdk.PermissionRoleSO}}},
		{name: "unknown role", decl: PermissionDeclaration{Permission: "hostvocab_invalid:read",
			Scope: PermissionScopeSelf, Roles: []string{"fleet-operator"}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			valid := PermissionDeclaration{Permission: "hostvocab_invalid:list", Scope: PermissionScopeSelf}
			err := registerHostPermissions([]PermissionDeclaration{valid, tt.decl})
			var invalid *InvalidPermissionDeclarationError
			require.ErrorAs(t, err, &invalid)
			assert.Equal(t, 1, invalid.Index)
			assert.Equal(t, tt.decl.Permission, invalid.Permission)
			assert.False(t, qrdbsdk.IsPermissionRegistered("hostvocab_invalid:list"),
				"a refused call must register nothing")
		})
	}
}

// NewServer applies WithPermissions: a refused declaration fails construction
// with the typed error, and a valid one is registered by the time NewServer
// returns.
func TestNewServer_WithPermissions(t *testing.T) {
	_, err := NewServer(config.Default(), WithPermissions(PermissionDeclaration{Permission: "bad"}))
	var invalid *InvalidPermissionDeclarationError
	require.ErrorAs(t, err, &invalid)

	const p = "hostvocab_newserver:read"
	_, err = NewServer(config.Default(),
		WithPermissions(PermissionDeclaration{Permission: p, Scope: PermissionScopeSelf,
			Roles: []string{qrdbsdk.PermissionRoleOperator}}))
	require.NoError(t, err)
	assert.True(t, qrdbsdk.IsPermissionRegistered(p))
	assert.True(t, qrdbsdk.HasPermissionRoleGrant(qrdbsdk.PermissionRoleOperator, p))
}
