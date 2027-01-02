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

	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/rbac"
)

// roleVerbsTimestamp is a nanosecond time no float64 holds, so a reply that
// passes through one anywhere between the service and the client is rounded.
const roleVerbsTimestamp int64 = 1_760_000_000_000_000_001

// roleVerbsService answers the role verbs and records what each one was
// asked for. err, when set, is the answer of every verb.
type roleVerbsService struct {
	mockService
	err     error
	created *service.AuthCreateRoleRequest
	deleted *service.AuthDeleteRoleRequest
	assign  *service.AssignRoleRequest
	revoke  *service.RevokeRoleRequest
	roles   []*service.RoleInfo
}

func (s *roleVerbsService) CreateAuthRole(_ context.Context, req *service.AuthCreateRoleRequest) (*service.AuthCreateRoleResponse, error) {
	s.created = req
	if s.err != nil {
		return nil, s.err
	}
	return &service.AuthCreateRoleResponse{RoleID: "role-7", Timestamp: roleVerbsTimestamp}, nil
}

func (s *roleVerbsService) DeleteAuthRole(_ context.Context, req *service.AuthDeleteRoleRequest) (*service.AuthDeleteRoleResponse, error) {
	s.deleted = req
	if s.err != nil {
		return nil, s.err
	}
	return &service.AuthDeleteRoleResponse{Success: true, Message: "role deleted"}, nil
}

func (s *roleVerbsService) ListAuthRoles(context.Context, *service.AuthListRolesRequest) (*service.AuthListRolesResponse, error) {
	if s.err != nil {
		return nil, s.err
	}
	return &service.AuthListRolesResponse{Roles: s.roles, TotalCount: uint64(len(s.roles))}, nil
}

func (s *roleVerbsService) AssignRole(_ context.Context, req *service.AssignRoleRequest) (*service.AssignRoleResponse, error) {
	s.assign = req
	if s.err != nil {
		return nil, s.err
	}
	return &service.AssignRoleResponse{Success: true, Message: "role assigned"}, nil
}

func (s *roleVerbsService) RevokeRole(_ context.Context, req *service.RevokeRoleRequest) (*service.RevokeRoleResponse, error) {
	s.revoke = req
	if s.err != nil {
		return nil, s.err
	}
	return &service.RevokeRoleResponse{Success: true, Message: "role revoked"}, nil
}

// roleVerbsClient returns an SDK role client that reaches svc through the
// real tools and the SDK MCP transport.
func roleVerbsClient(t *testing.T, svc *roleVerbsService) rbac.Client {
	t.Helper()
	reg := &ToolRegistry{service: svc, logger: newTestLogger(t)}
	return rbac.NewClient(registryMCPTransport(t, reg, nil,
		"qrdb_role_create", "qrdb_role_delete", "qrdb_role_list", "qrdb_role_assign", "quicbaas_role_revoke"))
}

func TestRoleVerbs_CreateRole(t *testing.T) {
	svc := &roleVerbsService{}
	resp, err := roleVerbsClient(t, svc).CreateRole(context.Background(), &rbac.CreateRoleRequest{
		RoleName: "readonly", Permissions: []string{"kv:read", "cluster:status"},
	})
	require.NoError(t, err)
	require.Equal(t, &service.AuthCreateRoleRequest{
		RoleName: "readonly", Permissions: []string{"kv:read", "cluster:status"},
	}, svc.created)
	require.Equal(t, &rbac.CreateRoleResponse{RoleID: "role-7", Timestamp: roleVerbsTimestamp}, resp)
}

func TestRoleVerbs_DeleteRole(t *testing.T) {
	svc := &roleVerbsService{}
	resp, err := roleVerbsClient(t, svc).DeleteRole(context.Background(), &rbac.DeleteRoleRequest{RoleName: "readonly"})
	require.NoError(t, err)
	require.Equal(t, &service.AuthDeleteRoleRequest{RoleName: "readonly"}, svc.deleted)
	require.Equal(t, &rbac.DeleteRoleResponse{Success: true, Message: "role deleted"}, resp)
}

func TestRoleVerbs_ListRoles(t *testing.T) {
	svc := &roleVerbsService{roles: []*service.RoleInfo{
		{RoleID: "role-1", RoleName: "admin", Permissions: []string{"*"}, CreatedAt: roleVerbsTimestamp},
		{RoleID: "role-2", RoleName: "empty"},
	}}
	resp, err := roleVerbsClient(t, svc).ListRoles(context.Background(), &rbac.ListRolesRequest{})
	require.NoError(t, err)
	require.Equal(t, &rbac.ListRolesResponse{
		Roles: []*rbac.RoleInfo{
			{RoleID: "role-1", RoleName: "admin", Permissions: []string{"*"}, CreatedAt: roleVerbsTimestamp},
			{RoleID: "role-2", RoleName: "empty"},
		},
		TotalCount: 2,
	}, resp)
}

func TestRoleVerbs_ListRoles_Empty(t *testing.T) {
	resp, err := roleVerbsClient(t, &roleVerbsService{}).ListRoles(context.Background(), &rbac.ListRolesRequest{})
	require.NoError(t, err)
	require.Empty(t, resp.Roles)
	require.Zero(t, resp.TotalCount)
}

func TestRoleVerbs_AssignRole(t *testing.T) {
	svc := &roleVerbsService{}
	resp, err := roleVerbsClient(t, svc).AssignRole(context.Background(), &rbac.AssignRoleRequest{
		Username: "alice", RoleName: "readonly",
	})
	require.NoError(t, err)
	require.Equal(t, &service.AssignRoleRequest{Username: "alice", RoleName: "readonly"}, svc.assign)
	require.Equal(t, &rbac.AssignRoleResponse{Success: true, Message: "role assigned"}, resp)
}

func TestRoleVerbs_RevokeRole(t *testing.T) {
	svc := &roleVerbsService{}
	resp, err := roleVerbsClient(t, svc).RevokeRole(context.Background(), &rbac.RevokeRoleRequest{
		Username: "alice", RoleName: "readonly",
	})
	require.NoError(t, err)
	require.Equal(t, &service.RevokeRoleRequest{Username: "alice", RoleName: "readonly"}, svc.revoke)
	require.Equal(t, &rbac.RevokeRoleResponse{Success: true, Message: "role revoked"}, resp)
}

func TestRoleVerbs_ServiceRefusal(t *testing.T) {
	client := roleVerbsClient(t, &roleVerbsService{err: errDriftServiceRefused})
	ctx := context.Background()
	calls := map[string]func() error{
		"CreateRole": func() error {
			_, err := client.CreateRole(ctx, &rbac.CreateRoleRequest{RoleName: "r"})
			return err
		},
		"DeleteRole": func() error {
			_, err := client.DeleteRole(ctx, &rbac.DeleteRoleRequest{RoleName: "r"})
			return err
		},
		"ListRoles": func() error {
			_, err := client.ListRoles(ctx, &rbac.ListRolesRequest{})
			return err
		},
		"AssignRole": func() error {
			_, err := client.AssignRole(ctx, &rbac.AssignRoleRequest{Username: "u", RoleName: "r"})
			return err
		},
		"RevokeRole": func() error {
			_, err := client.RevokeRole(ctx, &rbac.RevokeRoleRequest{Username: "u", RoleName: "r"})
			return err
		},
	}
	for name, call := range calls {
		t.Run(name, func(t *testing.T) { requireTypedError(t, call()) })
	}
}
