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

//go:build integration
// +build integration

package iam_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	iampb "github.com/jeremyhahn/go-quicbaas/api/proto/iam"
)

// TestIAMGDPRByIDCrossTenant files an export and a deletion in tenant A and
// checks that tenant B's admin gets not found for both IDs over REST and
// gRPC, while A's admin still reads them and cancels the deletion over gRPC.
func TestIAMGDPRByIDCrossTenant(t *testing.T) {
	base := setupTestCluster(t)
	t.Cleanup(base.Close)
	admin := base.asSystemAdmin()

	tenantA := sharedGDPRTenantID(t, admin)
	tenantB := provisionSharedTenant(t, base.httpEndpoint, "gdpr-other", generateUniqueTenantID).id
	userID := createTestUser(t, admin, tenantA, generateGDPRUserID())

	// File the export and the deletion in tenant A. Writes run as the
	// system admin, reads as A's admin.
	callerA := base.asGDPRCaller(t, tenantA)
	userURL := base.httpEndpoint + "/api/v1/tenants/" + tenantA + "/users/" + userID + "/gdpr"

	body, err := json.Marshal(ExportRequest{Format: "json"})
	require.NoError(t, err)
	resp, err := callerA.rawPost(userURL+"/export", "application/json", bytes.NewReader(body))
	require.NoError(t, err)
	var export ExportResponse
	require.Equal(t, http.StatusAccepted, resp.StatusCode)
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&export))
	resp.Body.Close()
	exportID := export.ID
	require.NotEmpty(t, exportID)

	body, err = json.Marshal(DeletionRequest{Reason: "cross-tenant check", GracePeriodDays: 0})
	require.NoError(t, err)
	resp, err = callerA.rawPost(userURL+"/deletion", "application/json", bytes.NewReader(body))
	require.NoError(t, err)
	var deletion DeletionResponse
	require.Equal(t, http.StatusAccepted, resp.StatusCode)
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&deletion))
	resp.Body.Close()
	deletionID := deletion.ID
	require.NotEmpty(t, deletionID)
	require.Equal(t, "pending", deletion.Status)

	// REST: B's admin names A's IDs under B's own path.
	adminB := base.asTenantAdmin(t, tenantB)
	otherURL := base.httpEndpoint + "/api/v1/tenants/" + tenantB + "/users/" + userID + "/gdpr"

	resp, err = adminB.rawGet(otherURL + "/export/" + exportID)
	require.NoError(t, err)
	resp.Body.Close()
	require.Equal(t, http.StatusNotFound, resp.StatusCode, "export status of another tenant's export")

	resp, err = adminB.rawGet(otherURL + "/deletion/" + deletionID)
	require.NoError(t, err)
	resp.Body.Close()
	require.Equal(t, http.StatusNotFound, resp.StatusCode, "deletion status of another tenant's deletion")

	req, err := http.NewRequest(http.MethodDelete, otherURL+"/deletion/"+deletionID, nil)
	require.NoError(t, err)
	resp, err = adminB.rawDo(req)
	require.NoError(t, err)
	resp.Body.Close()
	require.Equal(t, http.StatusNotFound, resp.StatusCode, "cancel of another tenant's deletion")

	// gRPC: the same three calls with B's admin bearer.
	client := iampb.NewIAMServiceClient(base.grpcConn)
	ctxB := bearerContext(t, adminB)

	// cancelled_by is required, but the server records the authenticated
	// caller instead of it.
	const cancelledBy = "1"

	_, err = client.GetExportStatus(ctxB, &iampb.GetExportStatusRequest{ExportId: exportID})
	require.Equal(t, codes.NotFound, status.Code(err), "gRPC export status of another tenant's export: %v", err)

	_, err = client.GetDeletionStatus(ctxB, &iampb.GetDeletionStatusRequest{DeletionId: deletionID})
	require.Equal(t, codes.NotFound, status.Code(err), "gRPC deletion status of another tenant's deletion: %v", err)

	_, err = client.CancelDeletion(ctxB, &iampb.CancelDeletionRequest{DeletionId: deletionID, CancelledBy: cancelledBy})
	require.Equal(t, codes.NotFound, status.Code(err), "gRPC cancel of another tenant's deletion: %v", err)

	// A's admin still reads both records and cancels its deletion over gRPC.
	// The export is worked on in the background, so only its ID is checked.
	ctxA := bearerContext(t, base.asTenantAdmin(t, tenantA))

	gotExport, err := client.GetExportStatus(ctxA, &iampb.GetExportStatusRequest{ExportId: exportID})
	require.NoError(t, err)
	require.Equal(t, exportID, gotExport.GetId())

	gotDeletion, err := client.GetDeletionStatus(ctxA, &iampb.GetDeletionStatusRequest{DeletionId: deletionID})
	require.NoError(t, err)
	require.Equal(t, deletionID, gotDeletion.GetId())
	require.Equal(t, iampb.DeletionStatus_DELETION_STATUS_PENDING, gotDeletion.GetStatus(),
		"B's refused cancel left A's deletion pending")

	_, err = client.CancelDeletion(ctxA, &iampb.CancelDeletionRequest{DeletionId: deletionID, CancelledBy: cancelledBy})
	require.NoError(t, err)

	gotDeletion, err = client.GetDeletionStatus(ctxA, &iampb.GetDeletionStatusRequest{DeletionId: deletionID})
	require.NoError(t, err)
	require.Equal(t, iampb.DeletionStatus_DELETION_STATUS_CANCELLED, gotDeletion.GetStatus())
	require.NotContains(t, []string{"", cancelledBy}, gotDeletion.GetCancelledBy(),
		"the cancellation records the authenticated caller, not the request field")
}

// bearerContext returns a context whose outgoing gRPC metadata carries the
// bearer of view.
func bearerContext(t *testing.T, view *testCluster) context.Context {
	t.Helper()
	bearer, err := view.bearer(context.Background())
	require.NoError(t, err)
	return metadata.AppendToOutgoingContext(context.Background(), "authorization", "Bearer "+bearer)
}
