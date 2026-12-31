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

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/auth"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
)

// otherTenantGDPRCaller is an authenticated caller of tenant t2, built as
// gdprCallerContext builds a caller of t1.
func otherTenantGDPRCaller() context.Context {
	ctx := qrdbsdk.WithIdentity(context.Background(), &qrdbsdk.Identity{Subject: "50200", TenantID: "t2"})
	return auth.SubjectIntoContext(ctx, interfaces.Subject{
		ID:            "50200",
		TenantID:      "t2",
		Authenticated: true,
	})
}

// TestExecuteIAMGDPRByID_OtherTenantNotFound pins that a t2 caller gets for a
// t1 export or deletion ID exactly what an unknown ID gives, and that the t1
// deletion stays pending.
func TestExecuteIAMGDPRByID_OtherTenantNotFound(t *testing.T) {
	type fixture struct {
		reg        *ToolRegistry
		svc        *gdprMockQuicBaaS
		exportID   string
		deletionID string
	}
	setup := func(t *testing.T) fixture {
		reg, svc := newGDPRDeletionRegistry(t)
		owner := gdprCallerContext(50100)
		export, err := svc.gdprMgr.RequestExport(owner, "t1", 50100, 50100, iam.DataExportFormatJSON, nil, nil)
		require.NoError(t, err)
		deletion, err := svc.gdprMgr.RequestDeletion(owner, "t1", 50100, 50100, "gdpr", nil, nil, 7)
		require.NoError(t, err)
		return fixture{reg: reg, svc: svc, exportID: export.ID, deletionID: deletion.ID}
	}
	requireLikeUnknown := func(t *testing.T, err, unknownErr error) {
		t.Helper()
		require.Error(t, err)
		require.Error(t, unknownErr)
		assert.Equal(t, toolErrorCode(unknownErr), toolErrorCode(err))
		assert.Equal(t, unknownErr.Error(), err.Error())
	}
	requireStillPending := func(t *testing.T, f fixture) {
		t.Helper()
		got, err := f.svc.gdprMgr.GetDeletionStatus(gdprCallerContext(50100), f.deletionID)
		require.NoError(t, err)
		assert.Equal(t, iam.DeletionStatusPending, got.Status)
	}
	other := otherTenantGDPRCaller()

	t.Run("export status", func(t *testing.T) {
		f := setup(t)
		f.reg.SetRoleAssignmentAuthorizer(resolveTo(&grantAuthorizer{grants: map[string]bool{"tenants:read": true}}))
		_, unknownErr := f.reg.executeIAMGDPRExportStatus(other, map[string]interface{}{"export_id": "nonexistent"})
		_, err := f.reg.executeIAMGDPRExportStatus(other, map[string]interface{}{"export_id": f.exportID})
		requireLikeUnknown(t, err, unknownErr)
		requireStillPending(t, f)
	})

	t.Run("deletion cancel", func(t *testing.T) {
		f := setup(t)
		_, unknownErr := f.reg.executeIAMGDPRDeletionCancel(other, map[string]interface{}{"deletion_id": "nonexistent", "cancelled_by": "50200"})
		_, err := f.reg.executeIAMGDPRDeletionCancel(other, map[string]interface{}{"deletion_id": f.deletionID, "cancelled_by": "50200"})
		requireLikeUnknown(t, err, unknownErr)
		requireStillPending(t, f)
	})

	t.Run("deletion status", func(t *testing.T) {
		f := setup(t)
		_, unknownErr := f.reg.executeIAMGDPRDeletionStatus(other, map[string]interface{}{"deletion_id": "nonexistent"})
		_, err := f.reg.executeIAMGDPRDeletionStatus(other, map[string]interface{}{"deletion_id": f.deletionID})
		requireLikeUnknown(t, err, unknownErr)
		requireStillPending(t, f)
	})
}
