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

package grpc

import (
	"context"
	"testing"
	"time"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	iampb "github.com/jeremyhahn/go-quicbaas/api/proto/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/logger"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// newAdminAssignmentTenantServer serves the IAM gRPC verbs over an in-memory
// admin manager.
func newAdminAssignmentTenantServer(t *testing.T) *IAMServer {
	t.Helper()
	adminMgr, err := iam.NewAdminManager(iam.AdminManagerOptions{
		AdminStorage:         iam.NewMemoryAdminStorage(),
		ImpersonationStorage: iam.NewMemoryImpersonationStorage(),
		AuditLogger:          iam.NewNodeAuditLogger(qrdbsdk.NewAuditRingBuffer(1000)),
	})
	require.NoError(t, err)
	log, err := logger.New(logger.LogConfig{Level: "error", Format: "json", Output: "stdout"})
	require.NoError(t, err)
	return NewIAMServer(NewIAMServiceAdapter(nil, nil, nil, nil, adminMgr, nil), log)
}

// seedTenantAssignment creates a tenant admin assignment in tenant on a
// system context and returns its ID.
func seedTenantAssignment(t *testing.T, srv *IAMServer, userID, tenant string) string {
	t.Helper()
	a, err := srv.CreateAdminAssignment(tenantctx.WithSystem(context.Background()), &iampb.CreateAdminAssignmentRequest{
		UserId:    userID,
		AdminRole: iampb.AdminRole_ADMIN_ROLE_TENANT_ADMIN,
		TenantIds: []string{tenant},
		GrantedBy: "system",
	})
	require.NoError(t, err)
	require.NotEmpty(t, a.GetId())
	return a.GetId()
}

// requireCode asserts err is a gRPC status with code want.
func requireCode(t *testing.T, err error, want codes.Code) {
	t.Helper()
	require.Error(t, err)
	st, ok := status.FromError(err)
	require.True(t, ok, "not a gRPC status: %v", err)
	assert.Equal(t, want, st.Code(), "status: %v", err)
}

func TestIAMServerAdminAssignment_CrossTenantGetUpdateDeleteNotFound(t *testing.T) {
	srv := newAdminAssignmentTenantServer(t)
	idB := seedTenantAssignment(t, srv, "2", "tenant-b")
	ctxA := tenantctx.WithTenant(context.Background(), "tenant-a")

	got, err := srv.GetAdminAssignment(ctxA, &iampb.GetAdminAssignmentRequest{Id: idB})
	requireCode(t, err, codes.NotFound)
	assert.Nil(t, got)

	upd, err := srv.UpdateAdminAssignment(ctxA, &iampb.UpdateAdminAssignmentRequest{
		Id:        idB,
		AdminRole: iampb.AdminRole_ADMIN_ROLE_USER_ADMIN,
		Active:    proto.Bool(true),
	})
	requireCode(t, err, codes.NotFound)
	assert.Nil(t, upd)

	del, err := srv.DeleteAdminAssignment(ctxA, &iampb.DeleteAdminAssignmentRequest{Id: idB})
	requireCode(t, err, codes.NotFound)
	assert.Nil(t, del)

	stored, err := srv.GetAdminAssignment(tenantctx.WithSystem(context.Background()), &iampb.GetAdminAssignmentRequest{Id: idB})
	require.NoError(t, err)
	assert.Equal(t, idB, stored.GetId())
	assert.Equal(t, iampb.AdminRole_ADMIN_ROLE_TENANT_ADMIN, stored.GetAdminRole())
	assert.Equal(t, []string{"tenant-b"}, stored.GetTenantIds())
	assert.True(t, stored.GetActive())
}

func TestIAMServerAdminAssignment_SameTenantSucceeds(t *testing.T) {
	srv := newAdminAssignmentTenantServer(t)
	idA := seedTenantAssignment(t, srv, "1", "tenant-a")
	ctxA := tenantctx.WithTenant(context.Background(), "tenant-a")

	got, err := srv.GetAdminAssignment(ctxA, &iampb.GetAdminAssignmentRequest{Id: idA})
	require.NoError(t, err)
	assert.Equal(t, idA, got.GetId())

	upd, err := srv.UpdateAdminAssignment(ctxA, &iampb.UpdateAdminAssignmentRequest{
		Id:        idA,
		AdminRole: iampb.AdminRole_ADMIN_ROLE_USER_ADMIN,
		Active:    proto.Bool(true),
	})
	require.NoError(t, err)
	assert.Equal(t, iampb.AdminRole_ADMIN_ROLE_USER_ADMIN, upd.GetAdminRole())

	del, err := srv.DeleteAdminAssignment(ctxA, &iampb.DeleteAdminAssignmentRequest{Id: idA})
	require.NoError(t, err)
	assert.True(t, del.GetSuccess())

	_, err = srv.GetAdminAssignment(tenantctx.WithSystem(context.Background()), &iampb.GetAdminAssignmentRequest{Id: idA})
	requireCode(t, err, codes.NotFound)
}

func TestIAMServerAdminAssignment_OtherTenantIsPermissionDenied(t *testing.T) {
	srv := newAdminAssignmentTenantServer(t)
	idA := seedTenantAssignment(t, srv, "1", "tenant-a")
	ctxA := tenantctx.WithTenant(context.Background(), "tenant-a")
	sysCtx := tenantctx.WithSystem(context.Background())

	created, err := srv.CreateAdminAssignment(ctxA, &iampb.CreateAdminAssignmentRequest{
		UserId:    "3",
		AdminRole: iampb.AdminRole_ADMIN_ROLE_TENANT_ADMIN,
		TenantIds: []string{"tenant-b"},
		GrantedBy: "tenant-a-admin",
	})
	requireCode(t, err, codes.PermissionDenied)
	assert.Nil(t, created)

	upd, err := srv.UpdateAdminAssignment(ctxA, &iampb.UpdateAdminAssignmentRequest{
		Id:        idA,
		TenantIds: []string{"tenant-b"},
		Active:    proto.Bool(true),
	})
	requireCode(t, err, codes.PermissionDenied)
	assert.Nil(t, upd)

	list, err := srv.ListAdminAssignments(sysCtx, &iampb.ListAdminAssignmentsRequest{})
	require.NoError(t, err)
	require.Len(t, list.GetAssignments(), 1)
	assert.Equal(t, idA, list.GetAssignments()[0].GetId())

	stored, err := srv.GetAdminAssignment(sysCtx, &iampb.GetAdminAssignmentRequest{Id: idA})
	require.NoError(t, err)
	assert.Equal(t, []string{"tenant-a"}, stored.GetTenantIds())
}

// TestUpdateAdminAssignment_WithoutActiveKeepsState: an update that does not
// carry active leaves the state and the expiry the assignment has.
func TestUpdateAdminAssignment_WithoutActiveKeepsState(t *testing.T) {
	expiry := time.Now().Add(time.Hour).UTC().Truncate(time.Second)
	for _, tc := range []struct {
		name   string
		active bool
	}{
		{"suspended stays suspended", false},
		{"active stays active", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := newAdminAssignmentTenantServer(t)
			id := seedTenantAssignment(t, srv, "1", "tenant-a")
			sysCtx := tenantctx.WithSystem(context.Background())
			_, err := srv.iamService.UpdateAdminAssignment(sysCtx, id, iam.UpdateAdminAssignmentOptions{
				Active:    &tc.active,
				ExpiresAt: &expiry,
			})
			require.NoError(t, err)

			upd, err := srv.UpdateAdminAssignment(sysCtx, &iampb.UpdateAdminAssignmentRequest{
				Id:          id,
				Permissions: []string{"user:read"},
			})
			require.NoError(t, err)
			assert.Equal(t, []string{"user:read"}, upd.GetPermissions())

			stored, err := srv.GetAdminAssignment(sysCtx, &iampb.GetAdminAssignmentRequest{Id: id})
			require.NoError(t, err)
			assert.Equal(t, tc.active, stored.GetActive())
			assert.True(t, expiry.Equal(stored.GetExpiresAt().AsTime()))
		})
	}
}

func TestIAMServerAdminAssignment_ListOnlyCallerTenant(t *testing.T) {
	srv := newAdminAssignmentTenantServer(t)
	idA := seedTenantAssignment(t, srv, "1", "tenant-a")
	seedTenantAssignment(t, srv, "2", "tenant-b")
	ctxA := tenantctx.WithTenant(context.Background(), "tenant-a")

	list, err := srv.ListAdminAssignments(ctxA, &iampb.ListAdminAssignmentsRequest{})
	require.NoError(t, err)
	require.Len(t, list.GetAssignments(), 1)
	assert.Equal(t, idA, list.GetAssignments()[0].GetId())
	assert.Equal(t, int32(1), list.GetTotal())

	other, err := srv.ListAdminAssignments(ctxA, &iampb.ListAdminAssignmentsRequest{TenantId: "tenant-b"})
	requireCode(t, err, codes.PermissionDenied)
	assert.Nil(t, other)
}

func TestIAMServerAdminAssignment_UnboundTenantFailsClosed(t *testing.T) {
	srv := newAdminAssignmentTenantServer(t)
	idA := seedTenantAssignment(t, srv, "1", "tenant-a")

	got, err := srv.GetAdminAssignment(context.Background(), &iampb.GetAdminAssignmentRequest{Id: idA})
	require.Error(t, err)
	assert.Nil(t, got)
}
