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
	"errors"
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

	t.Run("impersonation start in another tenant is refused", func(t *testing.T) {
		srv, svc := newTestIAMServer(t)
		_, err := srv.StartImpersonation(callerContext("t1"), &iampb.StartImpersonationRequest{
			TargetUserId: "30001", TenantId: "t2", Reason: "support",
		})
		denied(t, err)
		svc.AssertNotCalled(t, "StartImpersonation", mock.Anything, mock.Anything)
	})

	t.Run("an update with no tenant ids leaves the tenants unchanged", func(t *testing.T) {
		// A proto repeated field arrives nil when empty; nil is "no change"
		// in UpdateAdminAssignmentOptions, never "clear to system scope".
		srv, svc := newTestIAMServer(t)
		svc.On("GetAdminAssignment", mock.Anything, "own").Return(own, nil)
		svc.On("UpdateAdminAssignment", mock.Anything, "own", mock.MatchedBy(func(o iam.UpdateAdminAssignmentOptions) bool {
			return o.TenantIDs == nil
		})).Return(own, nil)
		_, err := srv.UpdateAdminAssignment(callerContext("t1"), &iampb.UpdateAdminAssignmentRequest{Id: "own", Active: true})
		require.NoError(t, err)
		svc.AssertCalled(t, "UpdateAdminAssignment", mock.Anything, "own", mock.Anything)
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

// The adapter reaches admin assignments through the AdminManager's
// caller-scoped methods, so the tenant check runs under the manager's lock
// with the write, not only in the handler before it (#2745).
func TestIAMServiceAdapter_AdminAssignmentTenantScope(t *testing.T) {
	writes := 0
	// A written assignment is read back as written, as in a real store: a
	// delete's look for a tenant copy finds the revocation marker.
	written := map[string]*iam.AdminAssignment{}
	storage := &adapter91MockAdminStorage{
		getAssignmentFunc: func(_ context.Context, id string) (*iam.AdminAssignment, error) {
			if a, ok := written[id]; ok {
				return a, nil
			}
			if id == "a1" {
				return &iam.AdminAssignment{ID: id, UserID: 30001, AdminRole: iam.AdminRoleTenantAdmin, TenantIDs: []string{"t1"}}, nil
			}
			return &iam.AdminAssignment{ID: id, UserID: 30002, AdminRole: iam.AdminRoleTenantAdmin, TenantIDs: []string{"t2"}}, nil
		},
		createAssignmentFunc: func(context.Context, *iam.AdminAssignment) error { writes++; return nil },
		updateAssignmentFunc: func(_ context.Context, a *iam.AdminAssignment) error { writes++; written[a.ID] = a; return nil },
		deleteAssignmentFunc: func(context.Context, string) error { writes++; return nil },
	}
	adminMgr, err := iam.NewAdminManager(iam.AdminManagerOptions{
		AdminStorage:         storage,
		ImpersonationStorage: &adapter91MockImpersonationStorage{},
	})
	require.NoError(t, err)
	adapter := NewIAMServiceAdapter(nil, nil, nil, nil, adminMgr, nil)
	t1 := callerContext("t1")

	_, err = adapter.GetAdminAssignment(t1, "a2")
	assert.ErrorIs(t, err, iam.ErrAdminAssignmentNotFound)
	_, err = adapter.UpdateAdminAssignment(t1, "a2", iam.UpdateAdminAssignmentOptions{})
	assert.ErrorIs(t, err, iam.ErrAdminAssignmentNotFound)
	assert.ErrorIs(t, adapter.DeleteAdminAssignment(t1, "a2"), iam.ErrAdminAssignmentNotFound)
	_, err = adapter.CreateAdminAssignment(t1, iam.CreateAdminAssignmentOptions{
		UserID: 30001, AdminRole: iam.AdminRoleTenantAdmin, GrantedBy: "admin1", TenantIDs: []string{"t2"},
	})
	require.Error(t, err)
	assert.Equal(t, codes.PermissionDenied, status.Code(convertIAMError(err)))
	_, err = adapter.GetAdminAssignment(context.Background(), "a2")
	require.Error(t, err, "a context with no tenant is refused")

	// Within the caller's own tenant, only the caller-scoped methods refuse
	// a role only the system may grant, on create and on update alike.
	_, err = adapter.CreateAdminAssignment(t1, iam.CreateAdminAssignmentOptions{
		UserID: 30001, AdminRole: iam.AdminRoleSuperAdmin, GrantedBy: "admin1", TenantIDs: []string{"t1"},
	})
	require.Error(t, err)
	assert.Equal(t, codes.PermissionDenied, status.Code(convertIAMError(err)))
	superAdmin := iam.AdminRoleSuperAdmin
	_, err = adapter.UpdateAdminAssignment(t1, "a1", iam.UpdateAdminAssignmentOptions{AdminRole: &superAdmin})
	require.Error(t, err)
	assert.Equal(t, codes.PermissionDenied, status.Code(convertIAMError(err)))
	assert.Zero(t, writes)

	t2 := callerContext("t2")
	_, err = adapter.GetAdminAssignment(t2, "a2")
	require.NoError(t, err)
	require.NoError(t, adapter.DeleteAdminAssignment(t2, "a2"))
	require.Len(t, written, 1, "the delete writes the caller's assignment alone")
	require.Contains(t, written, "a2")
	assert.NotNil(t, written["a2"].DeletedAt)
	assert.False(t, written["a2"].DeletePending)
	assert.Equal(t, 2, writes, "the marker and its settling")
	_, err = adapter.GetAdminAssignment(t2, "a2")
	assert.ErrorIs(t, err, iam.ErrAdminAssignmentNotFound)
}

// A tenant caller's listing pages the assignments wholly in its tenant, so an
// assignment shared with another tenant never shortens a page (#2745).
func TestIAMServiceAdapter_ListAdminAssignmentsPagesAfterTenantFilter(t *testing.T) {
	stored := []*iam.AdminAssignment{
		{ID: "shared", TenantIDs: []string{"t1", "t2"}},
		{ID: "a", TenantIDs: []string{"t1"}},
		{ID: "b", TenantIDs: []string{"t1"}},
		{ID: "c", TenantIDs: []string{"t1"}},
	}
	storage := &adapter91MockAdminStorage{
		listAssignmentsFunc: func(_ context.Context, opts iam.ListAdminAssignmentsOptions) ([]*iam.AdminAssignment, error) {
			// The manager lists the whole tenant and pages it itself; a
			// storage page here would show up as a short page below.
			if opts.Limit != 0 || opts.Offset != 0 {
				return nil, errors.New("storage paged a tenant caller's listing")
			}
			return append([]*iam.AdminAssignment(nil), stored...), nil
		},
	}
	adminMgr, err := iam.NewAdminManager(iam.AdminManagerOptions{
		AdminStorage:         storage,
		ImpersonationStorage: &adapter91MockImpersonationStorage{},
	})
	require.NoError(t, err)
	adapter := NewIAMServiceAdapter(nil, nil, nil, nil, adminMgr, nil)

	page, err := adapter.ListAdminAssignments(callerContext("t1"), iam.ListAdminAssignmentsOptions{Limit: 2})
	require.NoError(t, err)
	require.Len(t, page, 2)
	assert.Equal(t, "a", page[0].ID)
	assert.Equal(t, "b", page[1].ID)

	page, err = adapter.ListAdminAssignments(callerContext("t1"), iam.ListAdminAssignmentsOptions{Limit: 2, Offset: 2})
	require.NoError(t, err)
	require.Len(t, page, 1)
	assert.Equal(t, "c", page[0].ID)
}
