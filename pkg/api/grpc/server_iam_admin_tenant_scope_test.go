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
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	iampb "github.com/jeremyhahn/go-quicbaas/api/proto/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// TestIAMServer_AdminTenantScope pins that a tenant caller reaches only the
// delegated-admin records of its own tenant over gRPC, as over REST (#2745).
func TestIAMServer_AdminTenantScope(t *testing.T) {
	own := &iam.AdminAssignment{ID: "own", UserID: 30001, TenantIDs: []string{"t1"}}
	other := &iam.AdminAssignment{ID: "other", UserID: 30002, TenantIDs: []string{"t2"}}
	system := &iam.AdminAssignment{ID: "sys", UserID: 30003}

	denied := func(t *testing.T, err error) {
		t.Helper()
		require.Error(t, err)
		assert.Equal(t, codes.PermissionDenied, status.Code(err))
	}
	notFound := func(t *testing.T, err error) {
		t.Helper()
		require.Error(t, err)
		assert.Equal(t, codes.NotFound, status.Code(err))
	}

	t.Run("create naming another tenant or system scope is refused", func(t *testing.T) {
		for _, tenants := range [][]string{{"t2"}, {"t1", "t2"}, nil} {
			srv, svc := newTestIAMServer(t)
			_, err := srv.CreateAdminAssignment(callerContext("t1"), &iampb.CreateAdminAssignmentRequest{
				UserId: "30001", AdminRole: iampb.AdminRole_ADMIN_ROLE_TENANT_ADMIN,
				GrantedBy: "admin1", TenantIds: tenants,
			})
			denied(t, err)
			svc.AssertNotCalled(t, "CreateAdminAssignment", mock.Anything, mock.Anything)
		}
	})

	t.Run("create with no caller tenant is refused", func(t *testing.T) {
		srv, svc := newTestIAMServer(t)
		_, err := srv.CreateAdminAssignment(context.Background(), &iampb.CreateAdminAssignmentRequest{
			UserId: "30001", AdminRole: iampb.AdminRole_ADMIN_ROLE_TENANT_ADMIN,
			GrantedBy: "admin1", TenantIds: []string{"t1"},
		})
		denied(t, err)
		svc.AssertNotCalled(t, "CreateAdminAssignment", mock.Anything, mock.Anything)
	})

	t.Run("a system caller creates in any tenant", func(t *testing.T) {
		srv, svc := newTestIAMServer(t)
		svc.On("CreateAdminAssignment", mock.Anything, mock.Anything).Return(other, nil)
		resp, err := srv.CreateAdminAssignment(tenantctx.WithSystem(context.Background()), &iampb.CreateAdminAssignmentRequest{
			UserId: "30002", AdminRole: iampb.AdminRole_ADMIN_ROLE_TENANT_ADMIN,
			GrantedBy: "admin1", TenantIds: []string{"t2"},
		})
		require.NoError(t, err)
		assert.Equal(t, "other", resp.Id)
	})

	t.Run("get of another tenant's or a system assignment answers not found", func(t *testing.T) {
		for _, a := range []*iam.AdminAssignment{other, system} {
			srv, svc := newTestIAMServer(t)
			svc.On("GetAdminAssignment", mock.Anything, a.ID).Return(a, nil)
			_, err := srv.GetAdminAssignment(callerContext("t1"), &iampb.GetAdminAssignmentRequest{Id: a.ID})
			notFound(t, err)
		}
	})

	t.Run("update and delete of another tenant's assignment answer not found", func(t *testing.T) {
		srv, svc := newTestIAMServer(t)
		svc.On("GetAdminAssignment", mock.Anything, "other").Return(other, nil)
		_, err := srv.UpdateAdminAssignment(callerContext("t1"), &iampb.UpdateAdminAssignmentRequest{Id: "other", Active: true})
		notFound(t, err)
		_, err = srv.DeleteAdminAssignment(callerContext("t1"), &iampb.DeleteAdminAssignmentRequest{Id: "other"})
		notFound(t, err)
		svc.AssertNotCalled(t, "UpdateAdminAssignment", mock.Anything, mock.Anything, mock.Anything)
		svc.AssertNotCalled(t, "DeleteAdminAssignment", mock.Anything, mock.Anything)
	})

	t.Run("moving an own assignment into another tenant is refused", func(t *testing.T) {
		srv, svc := newTestIAMServer(t)
		svc.On("GetAdminAssignment", mock.Anything, "own").Return(own, nil)
		_, err := srv.UpdateAdminAssignment(callerContext("t1"), &iampb.UpdateAdminAssignmentRequest{
			Id: "own", TenantIds: []string{"t1", "t2"}, Active: true,
		})
		denied(t, err)
		svc.AssertNotCalled(t, "UpdateAdminAssignment", mock.Anything, mock.Anything, mock.Anything)
	})

	t.Run("list is confined to the caller's tenant", func(t *testing.T) {
		srv, svc := newTestIAMServer(t)
		_, err := srv.ListAdminAssignments(callerContext("t1"), &iampb.ListAdminAssignmentsRequest{TenantId: "t2"})
		denied(t, err)
		svc.AssertNotCalled(t, "ListAdminAssignments", mock.Anything, mock.Anything)

		svc.On("ListAdminAssignments", mock.Anything, mock.MatchedBy(func(o iam.ListAdminAssignmentsOptions) bool {
			return o.TenantID == "t1"
		})).Return([]*iam.AdminAssignment{own, other, system}, nil)
		resp, err := srv.ListAdminAssignments(callerContext("t1"), &iampb.ListAdminAssignmentsRequest{})
		require.NoError(t, err)
		require.Len(t, resp.Assignments, 1)
		assert.Equal(t, "own", resp.Assignments[0].Id)
		assert.Equal(t, int32(1), resp.Total)
	})

	t.Run("check-permission in another tenant is refused", func(t *testing.T) {
		srv, svc := newTestIAMServer(t)
		_, err := srv.CheckAdminPermission(callerContext("t1"), &iampb.CheckAdminPermissionRequest{
			UserId: "30001", Permission: "manage_users", TenantId: "t2",
		})
		denied(t, err)
		svc.AssertNotCalled(t, "CheckAdminPermission", mock.Anything, mock.Anything)
	})

	t.Run("active impersonations are confined to the caller's tenant", func(t *testing.T) {
		srv, svc := newTestIAMServer(t)
		svc.On("GetActiveImpersonations", mock.Anything, uint64(30021)).Return([]*iam.ImpersonationSession{
			{ID: "s1", AdminUserID: 30021, TenantID: "t1"},
			{ID: "s2", AdminUserID: 30021, TenantID: "t2"},
		}, nil)
		resp, err := srv.GetActiveImpersonations(callerContext("t1"), &iampb.GetActiveImpersonationsRequest{AdminUserId: "30021"})
		require.NoError(t, err)
		require.Len(t, resp.Sessions, 1)
		assert.Equal(t, "s1", resp.Sessions[0].Id)
	})
}

// TestIAMServiceAdapter_EndImpersonationTenantScope pins that a tenant caller
// cannot end an impersonation session of another tenant, which answers not
// found (#2745).
func TestIAMServiceAdapter_EndImpersonationTenantScope(t *testing.T) {
	ended := 0
	sessions := &adapter91MockImpersonationStorage{
		getFunc: func(_ context.Context, id string) (*iam.ImpersonationSession, error) {
			return &iam.ImpersonationSession{ID: id, TenantID: "t2"}, nil
		},
		endFunc: func(context.Context, string) error {
			ended++
			return nil
		},
	}
	adminMgr, err := iam.NewAdminManager(iam.AdminManagerOptions{
		AdminStorage:         &adapter91MockAdminStorage{},
		ImpersonationStorage: sessions,
	})
	require.NoError(t, err)
	adapter := NewIAMServiceAdapter(nil, nil, nil, nil, adminMgr, nil)

	err = adapter.EndImpersonation(callerContext("t1"), "s2")
	require.Error(t, err)
	assert.Equal(t, codes.NotFound, status.Code(convertIAMError(err)))
	assert.Zero(t, ended)

	require.NoError(t, adapter.EndImpersonation(callerContext("t2"), "s2"))
	assert.Equal(t, 1, ended)
}
