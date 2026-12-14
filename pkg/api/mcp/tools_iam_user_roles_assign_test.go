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

// withRolesAssignGrant wires an authorizer that grants roles:assign and
// binds an authenticated identity, so a tool that names roles may run.
func withRolesAssignGrant(reg *ToolRegistry, ctx context.Context) context.Context {
	reg.grantAuthorizer = &grantRecordingAuthorizer{grantRolesAssign: true}
	return qrdbsdk.WithIdentity(ctx, &qrdbsdk.Identity{Subject: "admin", TenantID: "t1"})
}

// TestExecuteIAMUserUpdate_RolesRequireRolesAssign pins that an MCP user
// update naming roles, even an empty list, takes roles:assign in the target
// tenant, and that an update naming no roles asks for nothing more (#2745).
func TestExecuteIAMUserUpdate_RolesRequireRolesAssign(t *testing.T) {
	identity := &qrdbsdk.Identity{Subject: "admin", TenantID: "t1"}
	update := func(authz *grantRecordingAuthorizer, args map[string]interface{}) (*grantRecordingAuthorizer, error) {
		reg := newIAMTestRegistry(&mockIAMService{})
		if authz != nil {
			reg.grantAuthorizer = authz
		}
		_, err := reg.executeIAMUserUpdate(qrdbsdk.WithIdentity(context.Background(), identity), args)
		return authz, err
	}
	withRoles := func(roles []interface{}) map[string]interface{} {
		return map[string]interface{}{"tenant_id": "t1", "user_id": "30001", "roles": roles}
	}

	authz, err := update(&grantRecordingAuthorizer{}, withRoles([]interface{}{"admin"}))
	var denied *CallerGrantDeniedError
	require.ErrorAs(t, err, &denied)
	assert.Equal(t, []grantDecision{{resource: "roles", action: "assign", tenant: "t1"}}, authz.made())

	_, err = update(&grantRecordingAuthorizer{}, withRoles([]interface{}{}))
	require.ErrorAs(t, err, &denied)

	_, err = update(nil, withRoles([]interface{}{"admin"}))
	var unavailable *CallerGrantAuthorizerUnavailableError
	require.ErrorAs(t, err, &unavailable)

	_, err = update(&grantRecordingAuthorizer{grantRolesAssign: true}, withRoles([]interface{}{"admin"}))
	require.NoError(t, err)

	authz, err = update(&grantRecordingAuthorizer{}, map[string]interface{}{"tenant_id": "t1", "user_id": "30001", "name": "N"})
	require.NoError(t, err)
	assert.Empty(t, authz.made())
}
