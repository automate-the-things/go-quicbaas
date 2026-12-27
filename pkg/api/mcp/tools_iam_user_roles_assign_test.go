//go:build mcp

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

package mcp

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
)

// TestExecuteIAMUserUpdate_RolesRequireRolesAssign pins that an MCP user
// update naming roles, even an empty list, takes roles:assign in the target
// tenant, and that an update naming no roles asks for nothing more.
func TestExecuteIAMUserUpdate_RolesRequireRolesAssign(t *testing.T) {
	identity := &qrdbsdk.Identity{Subject: "admin", TenantID: "t1"}
	update := func(authz *rolesAssignAuthorizer, args map[string]interface{}) (*rolesAssignAuthorizer, error) {
		reg := newIAMTestRegistry(&mockIAMService{})
		if authz != nil {
			reg.SetRoleAssignmentAuthorizer(resolveTo(authz))
		}
		_, err := reg.executeIAMUserUpdate(qrdbsdk.WithIdentity(context.Background(), identity), args)
		return authz, err
	}
	withRoles := func(roles []interface{}) map[string]interface{} {
		return map[string]interface{}{"tenant_id": "t1", "user_id": "30001", "roles": roles}
	}

	authz, err := update(&rolesAssignAuthorizer{}, withRoles([]interface{}{"admin"}))
	var denied *RoleAssignmentDeniedError
	require.ErrorAs(t, err, &denied)
	assert.Equal(t, []string{"roles:assign"}, authz.asked)

	_, err = update(&rolesAssignAuthorizer{}, withRoles([]interface{}{}))
	require.ErrorAs(t, err, &denied)

	_, err = update(nil, withRoles([]interface{}{"admin"}))
	require.ErrorAs(t, err, &denied)

	_, err = update(&rolesAssignAuthorizer{allow: true}, withRoles([]interface{}{"admin"}))
	require.NoError(t, err)

	authz, err = update(&rolesAssignAuthorizer{}, map[string]interface{}{"tenant_id": "t1", "user_id": "30001", "name": "N"})
	require.NoError(t, err)
	assert.Empty(t, authz.asked)
}
