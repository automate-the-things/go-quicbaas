//go:build rest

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

package rest

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// TestGDPRByID_OtherTenantNotFound pins that a caller of gdprTenant, naming
// its own tenant and user in the path, gets for an export or deletion ID of
// another tenant exactly what an unknown ID gives, and that the other
// tenant's deletion stays pending.
func TestGDPRByID_OtherTenantNotFound(t *testing.T) {
	const otherTenant = "tenant-other"
	otherCtx := tenantctx.WithTenant(context.Background(), otherTenant)

	type fixture struct {
		handler    *IAMHandler
		manager    *iam.GDPRManager
		exportID   string
		deletionID string
	}
	setup := func(t *testing.T) fixture {
		handler, cleanup := setupGDPRHandler(t)
		t.Cleanup(cleanup)
		manager := handler.server.service.(*gdprMockService).manager
		export, err := manager.RequestExport(otherCtx, otherTenant, 71, 71, iam.DataExportFormatJSON, nil, nil)
		require.NoError(t, err)
		deletion, err := manager.RequestDeletion(otherCtx, otherTenant, 71, 71, "gdpr", nil, nil, 7)
		require.NoError(t, err)
		return fixture{handler: handler, manager: manager, exportID: export.ID, deletionID: deletion.ID}
	}
	call := func(t *testing.T, serve http.HandlerFunc, method, idParam, id string) (int, ErrorResponse) {
		t.Helper()
		w := httptest.NewRecorder()
		serve(w, gdprCallerRequest(t, method, nil,
			map[string]string{"tenant_id": gdprTenant, "user_id": gdprUser, idParam: id}, gdprCallerID))
		var body ErrorResponse
		require.NoError(t, json.NewDecoder(w.Body).Decode(&body), "body: %s", w.Body.String())
		return w.Code, body
	}
	requireLikeUnknown := func(t *testing.T, serve http.HandlerFunc, method, idParam, id string) {
		t.Helper()
		unknownCode, unknownBody := call(t, serve, method, idParam, "nonexistent")
		code, body := call(t, serve, method, idParam, id)
		assert.Equal(t, http.StatusNotFound, unknownCode)
		assert.Equal(t, http.StatusNotFound, code)
		assert.Equal(t, unknownBody.Code, body.Code)
		assert.Equal(t, unknownBody.Error, body.Error)
	}
	requireStillPending := func(t *testing.T, f fixture) {
		t.Helper()
		got, err := f.manager.GetDeletionStatus(otherCtx, f.deletionID)
		require.NoError(t, err)
		assert.Equal(t, iam.DeletionStatusPending, got.Status)
	}

	t.Run("export status", func(t *testing.T) {
		f := setup(t)
		requireLikeUnknown(t, f.handler.GetExportStatus, http.MethodGet, "export_id", f.exportID)
		requireStillPending(t, f)
	})

	t.Run("deletion cancel", func(t *testing.T) {
		f := setup(t)
		requireLikeUnknown(t, f.handler.CancelDeletion, http.MethodDelete, "deletion_id", f.deletionID)
		requireStillPending(t, f)
	})

	t.Run("deletion status", func(t *testing.T) {
		f := setup(t)
		requireLikeUnknown(t, f.handler.GetDeletionStatus, http.MethodGet, "deletion_id", f.deletionID)
		requireStillPending(t, f)
	})
}
