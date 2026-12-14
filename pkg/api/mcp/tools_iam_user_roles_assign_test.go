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
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
)

// withRolesAssignGrant wires an authorizer that grants roles:assign into
// reg and returns a context carrying a tenant t1 caller, for tests whose
// subject is not the roles:assign check itself.
func withRolesAssignGrant(reg *ToolRegistry) context.Context {
	reg.grantAuthorizer = &grantRecordingAuthorizer{grantRolesAssign: true}
	return qrdbsdk.WithIdentity(context.Background(), &qrdbsdk.Identity{Subject: "admin", TenantID: "t1"})
}

// rolesAssignAsked reports whether authz was asked roles:assign in t1.
func rolesAssignAsked(authz *grantRecordingAuthorizer) bool {
	for _, d := range authz.made() {
		if d.resource == "roles" && d.action == "assign" && d.tenant == "t1" {
			return true
		}
	}
	return false
}

// TestExecuteIAMUser_RolesChangeNeedsRolesAssign pins that the MCP user
// create naming roles, and the MCP user update naming roles or attributes,
// reach the IAM service only when the caller holds roles:assign in the
// user's tenant, as over REST and gRPC; that a missing authorizer refuses;
// and that a request naming neither never asks.
func TestExecuteIAMUser_RolesChangeNeedsRolesAssign(t *testing.T) {
	type call func(reg *ToolRegistry, ctx context.Context) error
	create := func(extra map[string]interface{}) call {
		return func(reg *ToolRegistry, ctx context.Context) error {
			args := map[string]interface{}{"tenant_id": "t1", "email": "u@example.com", "name": "U"}
			for k, v := range extra {
				args[k] = v
			}
			_, err := reg.executeIAMUserCreate(ctx, args)
			return err
		}
	}
	update := func(extra map[string]interface{}) call {
		return func(reg *ToolRegistry, ctx context.Context) error {
			args := map[string]interface{}{"tenant_id": "t1", "user_id": "30001"}
			for k, v := range extra {
				args[k] = v
			}
			_, err := reg.executeIAMUserUpdate(ctx, args)
			return err
		}
	}
	roles := map[string]interface{}{"roles": []interface{}{"role-admin"}}
	cleared := map[string]interface{}{"roles": []interface{}{}}
	attrs := map[string]interface{}{"attributes": map[string]interface{}{"department": "finance"}}
	rename := map[string]interface{}{"name": "Renamed"}

	cases := []struct {
		name   string
		call   call
		guards bool
	}{
		{"create naming roles", create(roles), true},
		{"create naming no roles", create(nil), false},
		{"update naming roles", update(roles), true},
		{"update clearing roles", update(cleared), true},
		{"update naming attributes", update(attrs), true},
		{"update naming neither", update(rename), false},
	}
	for _, tc := range cases {
		for _, mode := range []string{"granted", "denied", "no authorizer"} {
			t.Run(tc.name+", "+mode, func(t *testing.T) {
				reached := false
				mock := &mockIAMService{
					createUserFunc: func(_ context.Context, req *service.IAMCreateUserRequest) (*service.IAMCreateUserResponse, error) {
						reached = true
						return &service.IAMCreateUserResponse{User: &iam.User{ID: 30001, TenantID: req.TenantID}, Timestamp: time.Now()}, nil
					},
					updateUserFunc: func(_ context.Context, req *service.IAMUpdateUserRequest) (*service.IAMUpdateUserResponse, error) {
						reached = true
						return &service.IAMUpdateUserResponse{User: &iam.User{ID: req.UserID, TenantID: req.TenantID}, Timestamp: time.Now()}, nil
					},
				}
				reg := newIAMTestRegistry(mock)
				var authz *grantRecordingAuthorizer
				switch mode {
				case "granted":
					authz = &grantRecordingAuthorizer{grantRolesAssign: true}
				case "denied":
					authz = &grantRecordingAuthorizer{}
				}
				if authz != nil {
					reg.grantAuthorizer = authz
				}
				ctx := qrdbsdk.WithIdentity(context.Background(), &qrdbsdk.Identity{Subject: "admin", TenantID: "t1"})

				err := tc.call(reg, ctx)

				if tc.guards && mode != "granted" {
					require.Error(t, err)
					assert.False(t, reached, "a refused request reached the IAM service")
				} else {
					require.NoError(t, err)
					assert.True(t, reached)
				}
				if authz != nil {
					assert.Equal(t, tc.guards, rolesAssignAsked(authz))
				}
			})
		}
	}
}
