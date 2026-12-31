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

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	iampb "github.com/jeremyhahn/go-quicbaas/api/proto/iam"
)

// TestIAMServer_GDPRByID_OtherTenantNotFound pins that a t2 caller gets for
// a t1 export or deletion ID exactly what an unknown ID gives, and that the
// t1 record is left as it was: t1 still reads both and can cancel.
func TestIAMServer_GDPRByID_OtherTenantNotFound(t *testing.T) {
	owner := func() (*IAMServer, string, string) {
		srv := newGDPRDeletionServer(t)
		export, err := srv.RequestExport(deletionCallerContext("t1", 30021), &iampb.RequestExportRequest{
			TenantId:    "t1",
			UserId:      "30001",
			RequestedBy: "30021",
			Format:      iampb.DataExportFormat_DATA_EXPORT_FORMAT_JSON,
		})
		require.NoError(t, err)
		deletion, err := srv.RequestDeletion(deletionCallerContext("t1", 30021), deletionRequest(7))
		require.NoError(t, err)
		return srv, export.Id, deletion.Id
	}
	requireNotFoundLikeUnknown := func(t *testing.T, err, unknownErr error) {
		t.Helper()
		require.Error(t, err)
		require.Error(t, unknownErr)
		assert.Equal(t, codes.NotFound, status.Code(err))
		assert.Equal(t, codes.NotFound, status.Code(unknownErr))
		assert.Equal(t, status.Convert(unknownErr).Message(), status.Convert(err).Message())
	}
	requireOwnerStillHolds := func(t *testing.T, srv *IAMServer, exportID, deletionID string) {
		t.Helper()
		ownerCtx := deletionCallerContext("t1", 30021)
		export, err := srv.GetExportStatus(ownerCtx, &iampb.GetExportStatusRequest{ExportId: exportID})
		require.NoError(t, err)
		assert.Equal(t, exportID, export.Id)
		deletion, err := srv.GetDeletionStatus(ownerCtx, &iampb.GetDeletionStatusRequest{DeletionId: deletionID})
		require.NoError(t, err)
		assert.Equal(t, "DELETION_STATUS_PENDING", deletion.Status.String())
		_, err = srv.CancelDeletion(ownerCtx, &iampb.CancelDeletionRequest{DeletionId: deletionID, CancelledBy: "30021"})
		require.NoError(t, err)
	}
	other := deletionCallerContext("t2", 30022)

	t.Run("GetExportStatus", func(t *testing.T) {
		srv, exportID, deletionID := owner()
		_, unknownErr := srv.GetExportStatus(other, &iampb.GetExportStatusRequest{ExportId: "nonexistent"})
		_, err := srv.GetExportStatus(other, &iampb.GetExportStatusRequest{ExportId: exportID})
		requireNotFoundLikeUnknown(t, err, unknownErr)
		requireOwnerStillHolds(t, srv, exportID, deletionID)
	})

	t.Run("CancelDeletion", func(t *testing.T) {
		srv, exportID, deletionID := owner()
		_, unknownErr := srv.CancelDeletion(other, &iampb.CancelDeletionRequest{DeletionId: "nonexistent", CancelledBy: "30022"})
		_, err := srv.CancelDeletion(other, &iampb.CancelDeletionRequest{DeletionId: deletionID, CancelledBy: "30022"})
		requireNotFoundLikeUnknown(t, err, unknownErr)
		requireOwnerStillHolds(t, srv, exportID, deletionID)
	})

	t.Run("GetDeletionStatus", func(t *testing.T) {
		srv, exportID, deletionID := owner()
		_, unknownErr := srv.GetDeletionStatus(other, &iampb.GetDeletionStatusRequest{DeletionId: "nonexistent"})
		_, err := srv.GetDeletionStatus(other, &iampb.GetDeletionStatusRequest{DeletionId: deletionID})
		requireNotFoundLikeUnknown(t, err, unknownErr)
		requireOwnerStillHolds(t, srv, exportID, deletionID)
	})
}
