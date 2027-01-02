//go:build mcp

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

package mcp

import (
	"context"
	"testing"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	mcptransport "github.com/jeremyhahn/go-quicbaas/sdk/go/transport/mcp"
)

// =============================================================================
// GDPR Error Type Tests
// =============================================================================

func TestGDPRServiceUnavailableError(t *testing.T) {
	err := &GDPRServiceUnavailableError{Reason: "not configured"}
	assert.Contains(t, err.Error(), "GDPR service unavailable")
	assert.Contains(t, err.Error(), "not configured")
}

// =============================================================================
// GDPR Export - Extended Success Tests
// =============================================================================

func TestExecuteIAMGDPRExportRequest_WithCategories(t *testing.T) {
	log := newTestLogger(t)
	mock := newGDPRMockWithManager(t)
	reg := &ToolRegistry{service: mock, logger: log}

	result, err := reg.executeIAMGDPRExportRequest(gdprCallerContext(50100), map[string]interface{}{
		"tenant_id":          "t1",
		"user_id":            "30001",
		"requested_by":       "50100",
		"format":             "json",
		"include_categories": []interface{}{"profile", "sessions"},
		"exclude_categories": []interface{}{"audit_logs"},
	})
	require.NoError(t, err)
	require.NotNil(t, result)
}

// The export generator writes JSON only, so the tool refuses CSV and XML with
// MCP's invalid-input code (#1724).
func TestExecuteIAMGDPRExportRequest_RefusesNonJSONFormats(t *testing.T) {
	for _, format := range []string{"csv", "xml"} {
		t.Run(format, func(t *testing.T) {
			reg := &ToolRegistry{service: newGDPRMockWithManager(t), logger: newTestLogger(t)}

			result, err := reg.executeIAMGDPRExportRequest(gdprCallerContext(50100), map[string]interface{}{
				"tenant_id":    "t1",
				"user_id":      "30001",
				"requested_by": "50100",
				"format":       format,
			})
			require.Error(t, err)
			assert.Nil(t, result)
			assert.Equal(t, mcptransport.MCPInvalidInput, toolErrorCode(err), "error: %v", err)
		})
	}
}

func TestIAMGDPRExportRequestSchema_OffersJSONOnly(t *testing.T) {
	reg := &ToolRegistry{service: newGDPRMockWithManager(t), logger: newTestLogger(t)}
	reg.registerGDPRTools()
	for _, tool := range reg.ListTools() {
		if tool.Name != "quicbaas_iam_gdpr_export_request" {
			continue
		}
		properties, ok := tool.InputSchema["properties"].(map[string]interface{})
		require.True(t, ok)
		format, ok := properties["format"].(map[string]interface{})
		require.True(t, ok)
		assert.Equal(t, []string{"json"}, format["enum"])
		return
	}
	t.Fatal("quicbaas_iam_gdpr_export_request tool not registered")
}

func TestExecuteIAMGDPRExportRequest_DefaultFormat(t *testing.T) {
	log := newTestLogger(t)
	mock := newGDPRMockWithManager(t)
	reg := &ToolRegistry{service: mock, logger: log}

	// When format is empty, defaults to "json"
	result, err := reg.executeIAMGDPRExportRequest(gdprCallerContext(50100), map[string]interface{}{
		"tenant_id":    "t1",
		"user_id":      "30001",
		"requested_by": "50100",
	})
	require.NoError(t, err)
	require.NotNil(t, result)
}

func TestExecuteIAMGDPRExportStatus_Success(t *testing.T) {
	log := newTestLogger(t)
	mock := newGDPRMockWithManager(t)
	reg := &ToolRegistry{service: mock, logger: log}

	// First create an export request to get an ID
	exportResult, err := reg.executeIAMGDPRExportRequest(gdprCallerContext(50100), map[string]interface{}{
		"tenant_id":    "t1",
		"user_id":      "30001",
		"requested_by": "50100",
	})
	require.NoError(t, err)

	exportMap, ok := exportResult.(map[string]interface{})
	require.True(t, ok)
	exportID, ok := exportMap["id"].(string)
	require.True(t, ok)

	reg.SetRoleAssignmentAuthorizer(resolveTo(&grantAuthorizer{grants: map[string]bool{"tenants:read": true}}))

	// Check status
	result, err := reg.executeIAMGDPRExportStatus(gdprCallerContext(50100), map[string]interface{}{
		"export_id": exportID,
	})
	require.NoError(t, err)
	require.NotNil(t, result)
}

// TestExecuteIAMGDPRExportStatus_NeedsTenantsRead pins that the tool refuses a
// caller without tenants:read, and one no authorizer can decide on, before the
// export is looked up: an unknown export answers the same refusal.
func TestExecuteIAMGDPRExportStatus_NeedsTenantsRead(t *testing.T) {
	svc := newGDPRMockWithManager(t)
	ctx := gdprCallerContext(50100)
	export, err := svc.gdprMgr.RequestExport(ctx, "t1", 50100, 50100, iam.DataExportFormatJSON, nil, nil)
	require.NoError(t, err)

	usersOnly := &grantAuthorizer{grants: map[string]bool{"users:read": true}}
	for name, authz := range map[string]func() qrdbsdk.Authorizer{
		"users:read only": resolveTo(usersOnly),
		"no authorizer":   nil,
	} {
		t.Run(name, func(t *testing.T) {
			reg := &ToolRegistry{service: svc, logger: newTestLogger(t)}
			reg.SetRoleAssignmentAuthorizer(authz)
			for _, id := range []string{export.ID, "nonexistent"} {
				result, err := reg.executeIAMGDPRExportStatus(ctx, map[string]interface{}{"export_id": id})
				var denied *RoleAssignmentDeniedError
				require.ErrorAs(t, err, &denied)
				assert.Equal(t, "tenants:read", denied.Permission)
				assert.Nil(t, result)
			}
		})
	}
	assert.Equal(t, []string{"tenants:read", "tenants:read"}, usersOnly.asked)
}

func TestExecuteIAMGDPRExportGenerate_Success(t *testing.T) {
	log := newTestLogger(t)
	// Create manager with a pre-populated user
	userStore := newMockUserStorage()
	createErr := userStore.CreateUser(context.Background(), &iam.User{
		ID: 30001, TenantID: "t1", Email: "user@test.com",
	})
	require.NoError(t, createErr)

	mgr, err := iam.NewGDPRManager(iam.GDPRManagerDependencies{
		ConsentStorage:    iam.NewMemoryConsentStorage(),
		DataExportStorage: iam.NewMemoryDataExportStorage(),
		DeletionStorage:   iam.NewMemoryDeletionStorage(),
		UserStorage:       userStore,
	})
	require.NoError(t, err)
	mock := &gdprMockQuicBaaS{gdprMgr: mgr}
	reg := &ToolRegistry{service: mock, logger: log}

	// Create export request
	exportResult, exportErr := reg.executeIAMGDPRExportRequest(gdprCallerContext(50100), map[string]interface{}{
		"tenant_id":    "t1",
		"user_id":      "30001",
		"requested_by": "50100",
	})
	require.NoError(t, exportErr)

	exportMap, ok := exportResult.(map[string]interface{})
	require.True(t, ok)
	exportID, ok := exportMap["id"].(string)
	require.True(t, ok)

	// Generate export
	result, genErr := reg.executeIAMGDPRExportGenerate(context.Background(), map[string]interface{}{
		"export_id": exportID,
	})
	require.NoError(t, genErr)
	require.NotNil(t, result)
}

// =============================================================================
// GDPR Deletion - Extended Success Tests
// =============================================================================

func TestExecuteIAMGDPRDeletionRequest_WithCategories(t *testing.T) {
	log := newTestLogger(t)
	mock := newGDPRMockWithManager(t)
	reg := &ToolRegistry{service: mock, logger: log, grantAuthorizer: &deletionGrantAuthorizer{allow: true}}

	result, err := reg.executeIAMGDPRDeletionRequest(gdprCallerContext(50100), map[string]interface{}{
		"tenant_id":           "t1",
		"user_id":             "30001",
		"requested_by":        "50100",
		"reason":              "GDPR request",
		"grace_period_days":   float64(14),
		"delete_categories":   []interface{}{"profile", "sessions"},
		"preserve_categories": []interface{}{"audit_logs"},
	})
	require.NoError(t, err)
	require.NotNil(t, result)
}

func TestExecuteIAMGDPRDeletionCancel_Success(t *testing.T) {
	log := newTestLogger(t)
	mock := newGDPRMockWithManager(t)
	reg := &ToolRegistry{service: mock, logger: log, grantAuthorizer: &deletionGrantAuthorizer{allow: true}}

	// Create deletion request
	delResult, err := reg.executeIAMGDPRDeletionRequest(gdprCallerContext(50100), map[string]interface{}{
		"tenant_id":    "t1",
		"user_id":      "30001",
		"requested_by": "50100",
	})
	require.NoError(t, err)

	delMap, ok := delResult.(map[string]interface{})
	require.True(t, ok)
	delID, ok := delMap["id"].(string)
	require.True(t, ok)

	// Cancel it
	result, cancelErr := reg.executeIAMGDPRDeletionCancel(gdprCallerContext(50100), map[string]interface{}{
		"deletion_id":  delID,
		"cancelled_by": "admin",
	})
	require.NoError(t, cancelErr)
	require.NotNil(t, result)

	resultMap, ok := result.(map[string]interface{})
	require.True(t, ok)
	assert.Equal(t, true, resultMap["cancelled"])
}

func TestExecuteIAMGDPRDeletionProcess_GracePeriodActive(t *testing.T) {
	log := newTestLogger(t)
	mock := newGDPRMockWithManager(t)
	reg := &ToolRegistry{service: mock, logger: log, grantAuthorizer: &deletionGrantAuthorizer{allow: true}}

	// Create a deletion request (default 30-day grace period)
	delResult, err := reg.executeIAMGDPRDeletionRequest(gdprCallerContext(50100), map[string]interface{}{
		"tenant_id":    "t1",
		"user_id":      "30001",
		"requested_by": "50100",
	})
	require.NoError(t, err)

	delMap, ok := delResult.(map[string]interface{})
	require.True(t, ok)
	delID, ok := delMap["id"].(string)
	require.True(t, ok)

	// Attempting to process during grace period should return an error
	_, processErr := reg.executeIAMGDPRDeletionProcess(context.Background(), map[string]interface{}{
		"deletion_id": delID,
	})
	require.Error(t, processErr)
	assert.Contains(t, processErr.Error(), "grace period")
}

func TestExecuteIAMGDPRDeletionStatus_Success(t *testing.T) {
	log := newTestLogger(t)
	mock := newGDPRMockWithManager(t)
	reg := &ToolRegistry{service: mock, logger: log, grantAuthorizer: &deletionGrantAuthorizer{allow: true}}

	// Create deletion request
	delResult, err := reg.executeIAMGDPRDeletionRequest(gdprCallerContext(50100), map[string]interface{}{
		"tenant_id":    "t1",
		"user_id":      "30001",
		"requested_by": "50100",
	})
	require.NoError(t, err)

	delMap, ok := delResult.(map[string]interface{})
	require.True(t, ok)
	delID, ok := delMap["id"].(string)
	require.True(t, ok)

	// Check status
	result, statusErr := reg.executeIAMGDPRDeletionStatus(gdprCallerContext(50100), map[string]interface{}{
		"deletion_id": delID,
	})
	require.NoError(t, statusErr)
	require.NotNil(t, result)
}

// =============================================================================
// GDPR Consent - Extended Tests
// =============================================================================

func TestExecuteIAMGDPRConsentGrant_WithExpiration(t *testing.T) {
	log := newTestLogger(t)
	mock := newGDPRMockWithManager(t)
	reg := &ToolRegistry{service: mock, logger: log}

	result, err := reg.executeIAMGDPRConsentGrant(context.Background(), map[string]interface{}{
		"tenant_id":  "t1",
		"user_id":    "30001",
		"purpose":    "analytics",
		"version":    "2.0",
		"expires_at": "2030-12-31T23:59:59Z",
		"ip_address": "192.0.2.1",
		"user_agent": "Mozilla/5.0",
	})
	require.NoError(t, err)
	require.NotNil(t, result)
}

func TestExecuteIAMGDPRConsentWithdraw_NotFound(t *testing.T) {
	log := newTestLogger(t)
	mock := newGDPRMockWithManager(t)
	reg := &ToolRegistry{service: mock, logger: log}

	// Withdraw consent that was never granted
	_, err := reg.executeIAMGDPRConsentWithdraw(context.Background(), map[string]interface{}{
		"tenant_id":  "t1",
		"user_id":    "30001",
		"purpose":    "marketing",
		"ip_address": "10.0.0.1",
	})
	require.Error(t, err)
}
