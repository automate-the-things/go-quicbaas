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

package permission

import (
	"testing"

	qrdbperm "github.com/jeremyhahn/go-qrdb/pkg/permission"
	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDeclare_RegistersScopeAndRoleGrants(t *testing.T) {
	require.NoError(t, Declare(Declaration{
		Permission: "declaretest_device:read",
		Scope:      qrdbsdk.PermissionScopeTenantOnly,
		Roles:      []string{qrdbsdk.PermissionRoleAdmin, qrdbsdk.PermissionRoleOperator},
	}))
	p := qrdbsdk.Permission("declaretest_device:read")

	assert.True(t, qrdbsdk.IsPermissionRegistered(p))
	scope, err := qrdbperm.LookupScope(p)
	require.NoError(t, err)
	assert.Equal(t, qrdbsdk.PermissionScopeTenantOnly, scope)
	assert.True(t, qrdbsdk.HasPermissionRoleGrant(qrdbsdk.PermissionRoleAdmin, p))
	assert.True(t, qrdbsdk.HasPermissionRoleGrant(qrdbsdk.PermissionRoleOperator, p))
	assert.False(t, qrdbsdk.HasPermissionRoleGrant(qrdbsdk.PermissionRoleUser, p))

	// Declaring it again with the same scope is a no-op that may add grants.
	require.NoError(t, Declare(Declaration{
		Permission: "declaretest_device:read",
		Scope:      qrdbsdk.PermissionScopeTenantOnly,
		Roles:      []string{qrdbsdk.PermissionRoleAuditor},
	}))
	assert.True(t, qrdbsdk.HasPermissionRoleGrant(qrdbsdk.PermissionRoleAuditor, p))
}

func TestDeclare_RefusesInvalidDeclarations(t *testing.T) {
	require.NoError(t, Declare(Declaration{
		Permission: "declaretest_scoped:read", Scope: qrdbsdk.PermissionScopeSelf,
	}))
	cases := map[string]Declaration{
		"no colon":          {Permission: "declaretest_nocolon"},
		"empty action":      {Permission: "declaretest_x:"},
		"wildcard action":   {Permission: "declaretest_x:*"},
		"wildcard resource": {Permission: "*:read"},
		"whitespace":        {Permission: "declaretest x:read"},
		"invalid scope":     {Permission: "declaretest_x:read", Scope: qrdbsdk.PermissionScope(99)},
		"scope change":      {Permission: "declaretest_scoped:read", Scope: qrdbsdk.PermissionScopeCross},
		"security officer":  {Permission: "declaretest_x:read", Roles: []string{qrdbsdk.PermissionRoleSO}},
		"unknown role":      {Permission: "declaretest_x:read", Roles: []string{"owner-ish"}},
	}
	for name, d := range cases {
		t.Run(name, func(t *testing.T) {
			err := Declare(d)
			var invalid *InvalidDeclarationError
			require.ErrorAs(t, err, &invalid)
			assert.Equal(t, d.Permission, invalid.Permission)
			assert.Contains(t, err.Error(), d.Permission)
		})
	}
	scope, err := qrdbperm.LookupScope("declaretest_scoped:read")
	require.NoError(t, err)
	assert.Equal(t, qrdbsdk.PermissionScopeSelf, scope, "a refused scope change leaves the scope as declared")
}

func TestDeclare_RegistersNothingWhenAnyDeclarationIsInvalid(t *testing.T) {
	err := Declare(
		Declaration{Permission: "declaretest_atomic:read", Scope: qrdbsdk.PermissionScopeSelf},
		Declaration{Permission: "declaretest_atomic:*"},
	)
	require.Error(t, err)
	assert.False(t, qrdbsdk.IsPermissionRegistered("declaretest_atomic:read"))
}
