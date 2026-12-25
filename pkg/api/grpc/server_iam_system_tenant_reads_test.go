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

package grpc

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	iampb "github.com/jeremyhahn/go-quicbaas/api/proto/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// TestGRPC_SystemCallerIsRefusedTenantDataReads pins that the system
// principal reads no tenant's IAM data over IAMService, which the Unix socket
// serves too: every read naming another tenant is refused before the store,
// while that tenant's own caller reads it.
func TestGRPC_SystemCallerIsRefusedTenantDataReads(t *testing.T) {
	srv, _ := newRealIAMGRPCStack(t)

	reads := map[string]func(context.Context) error{
		"ListUsers": func(ctx context.Context) error {
			_, err := srv.ListUsers(ctx, &iampb.ListUsersRequest{TenantId: "acme"})
			return err
		},
		"GetUser": func(ctx context.Context) error {
			_, err := srv.GetUser(ctx, &iampb.GetUserRequest{TenantId: "acme", UserId: "1"})
			return err
		},
		"ListRoles": func(ctx context.Context) error {
			_, err := srv.ListRoles(ctx, &iampb.ListRolesRequest{TenantId: "acme"})
			return err
		},
		"GetRole": func(ctx context.Context) error {
			_, err := srv.GetRole(ctx, &iampb.GetRoleRequest{TenantId: "acme", RoleId: "r1"})
			return err
		},
		"ListPolicies": func(ctx context.Context) error {
			_, err := srv.ListPolicies(ctx, &iampb.ListPoliciesRequest{TenantId: "acme"})
			return err
		},
		"GetPolicy": func(ctx context.Context) error {
			_, err := srv.GetPolicy(ctx, &iampb.GetPolicyRequest{TenantId: "acme", PolicyName: "p1"})
			return err
		},
		"ListApps": func(ctx context.Context) error {
			_, err := srv.ListApps(ctx, &iampb.ListAppsRequest{TenantId: "acme"})
			return err
		},
		"GetApp": func(ctx context.Context) error {
			_, err := srv.GetApp(ctx, &iampb.GetAppRequest{TenantId: "acme", ClientId: "c1"})
			return err
		},
	}

	for name, read := range reads {
		t.Run(name, func(t *testing.T) {
			err := read(tenantctx.WithSystem(context.Background()))
			require.Error(t, err)
			assert.Equal(t, codes.PermissionDenied, status.Code(err), "error: %v", err)
		})
	}

	t.Run("the tenant's own caller lists its users", func(t *testing.T) {
		_, err := srv.ListUsers(callerContext("acme"), &iampb.ListUsersRequest{TenantId: "acme"})
		require.NoError(t, err)
	})
}
