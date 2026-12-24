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
	"testing"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	iampb "github.com/jeremyhahn/go-quicbaas/api/proto/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/auth"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/logger"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// Generating a user's backup codes and requesting a user's data export are a
// tenant's own (go-quicbaas#2945). On gRPC both methods hold no grant, so the
// authorization gate refuses every caller; the handlers still resolve the
// request's tenant_id as the tenant's own: the system administrator naming
// another tenant is PermissionDenied before the manager is reached, and the
// tenant's own caller is served.

func TestGRPCTenantDataOut_MethodsHoldNoGrant(t *testing.T) {
	for _, method := range []string{
		"/quicbaas.iam.v1.MFAService/GenerateBackupCodes",
		"/quicbaas.iam.v1.IAMService/RequestExport",
	} {
		_, mapped := grpcMethodPermissions[method]
		assert.False(t, mapped, "%s holds no gRPC grant: a tenant user is refused by the gate", method)
		perm, _, ok := grpcResourceAndAction(method)
		assert.False(t, ok && perm == "tenants", "%s must not ask for a tenants grant", method)
	}
}

func TestGRPCGenerateBackupCodes_SystemCallerInAnotherTenantIsRefused(t *testing.T) {
	mgr, err := iam.NewMFAManager(iam.WithMFAStorage(iam.NewMemoryMFAStorage()))
	require.NoError(t, err)
	srv := newTestMFAServer(NewMFAServiceAdapter(mgr))
	req := &iampb.GenerateBackupCodesRequest{TenantId: "acme", UserId: "20002"}

	resp, err := srv.GenerateBackupCodes(tenantctx.WithSystem(t.Context()), req)
	assert.Equal(t, codes.PermissionDenied, status.Code(err), "error: %v", err)
	assert.Nil(t, resp, "a refused caller receives no backup codes")

	// The tenant's own caller passes the tenant check and reaches the MFA
	// manager, which answers for the unenrolled user.
	_, err = srv.GenerateBackupCodes(tenantctx.WithTenant(t.Context(), "acme"), req)
	assert.Equal(t, codes.NotFound, status.Code(err), "error: %v", err)
}

func TestGRPCRequestExport_SystemCallerInAnotherTenantIsRefused(t *testing.T) {
	log, err := logger.New(logger.LogConfig{Level: "error", Format: "json", Output: "stdout"})
	require.NoError(t, err)
	srv := NewIAMServer(createTestIAMAdapter91(t), log)
	srv.SetCallerAccounts(userIDCallerAccounts{})
	req := &iampb.RequestExportRequest{
		TenantId: "tenant-1", UserId: "10001", RequestedBy: "30021",
		Format: iampb.DataExportFormat_DATA_EXPORT_FORMAT_JSON,
	}

	resp, err := srv.RequestExport(tenantctx.WithSystem(t.Context()), req)
	assert.Equal(t, codes.PermissionDenied, status.Code(err), "error: %v", err)
	assert.Nil(t, resp, "a refused caller receives no export record")

	resp, err = srv.RequestExport(sessionOwnerContext("tenant-1", 30021), req)
	require.NoError(t, err, "the tenant's own caller is served")
	assert.NotEmpty(t, resp.GetId())
}

// A service token carries no verified uid, so it names no account even when
// its subject equals a user's username: the export is refused rather than
// recorded under that user.
func TestGRPCRequestExport_UnboundServiceTokenIsNotAUser(t *testing.T) {
	log, err := logger.New(logger.LogConfig{Level: "error", Format: "json", Output: "stdout"})
	require.NoError(t, err)
	srv := NewIAMServer(createTestIAMAdapter91(t), log)
	srv.SetCallerAccounts(fakeCallerAccounts{"tenant-1/svc-export": 30021})
	ctx := qrdbsdk.WithIdentity(sessionCallerContext("tenant-1", "svc-export"),
		auth.MarkTokenSubject(&qrdbsdk.Identity{Subject: "svc-export", TenantID: "tenant-1"}, 0))

	resp, err := srv.RequestExport(ctx, &iampb.RequestExportRequest{
		TenantId: "tenant-1", UserId: "10001", RequestedBy: "30021",
		Format: iampb.DataExportFormat_DATA_EXPORT_FORMAT_JSON,
	})
	assert.Equal(t, codes.PermissionDenied, status.Code(err), "error: %v", err)
	assert.Nil(t, resp)
}
