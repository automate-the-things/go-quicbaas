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
	"fmt"
	"strconv"
	"time"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	api "github.com/jeremyhahn/go-quicbaas/pkg/api"
	"github.com/jeremyhahn/go-quicbaas/pkg/auth"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// =============================================================================
// GDPR Manager Access
// =============================================================================

// gdprManagerAccessor provides access to the GDPR manager from the QuicBaaS service.
type gdprManagerAccessor interface {
	GetGDPRManager(ctx context.Context) (*iam.GDPRManager, error)
}

// GDPRServiceUnavailableError indicates the GDPR service is not available.
type GDPRServiceUnavailableError struct {
	Reason string
}

// Error returns the error message.
func (e *GDPRServiceUnavailableError) Error() string {
	return fmt.Sprintf("GDPR service unavailable: %s", e.Reason)
}

// getGDPRManager retrieves the GDPR manager from the QuicBaaS service.
func (r *ToolRegistry) getGDPRManager(ctx context.Context) (*iam.GDPRManager, error) {
	accessor, ok := r.service.(gdprManagerAccessor)
	if !ok {
		return nil, api.NewServiceUnavailableError("GDPR")
	}
	mgr, err := accessor.GetGDPRManager(ctx)
	if err != nil {
		return nil, api.NewOperationFailedError("get GDPR manager", err)
	}
	if mgr == nil {
		return nil, api.NewServiceUnavailableError("GDPR")
	}
	return mgr, nil
}

// gdprCallerAccountID returns the qrdb account id of the authenticated
// caller, the id a deletion request or cancellation is recorded under in
// place of any id the arguments name. It fails closed: no authenticated
// subject is refused as unauthenticated, a subject that names no user
// account as forbidden, and a service that cannot resolve accounts as
// unavailable.
func (r *ToolRegistry) gdprCallerAccountID(ctx context.Context, op string) (uint64, error) {
	subject, ok := auth.SubjectFromContext(ctx)
	if !ok || !subject.Authenticated || subject.ID == "" {
		return 0, api.NewTokenRequiredError(op)
	}
	// A service token names no account: its subject may equal a username or
	// email in the tenant, and resolving it would record that user as the
	// actor of what the service did.
	if auth.IsUnboundTokenSubject(qrdbsdk.IdentityFromContext(ctx)) {
		return 0, api.NewInsufficientPermissionsError(op)
	}
	resolver, ok := r.service.(service.CallerAccountResolver)
	if !ok {
		return 0, api.NewServiceUnavailableError("caller account resolution")
	}
	userID, err := resolver.ResolveCallerAccount(ctx, subject)
	if err != nil {
		if service.IsCallerAccountRefused(err) {
			return 0, api.NewInsufficientPermissionsError(op)
		}
		return 0, err
	}
	return userID, nil
}

// =============================================================================
// GDPR Tools Registration
// =============================================================================

func (r *ToolRegistry) registerGDPRTools() {
	// Consent Management Tools
	r.addTool(ToolDefinition{
		Name:        "quicbaas_iam_gdpr_consent_grant",
		Description: "Grant user consent for a specific purpose",
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"tenant_id": map[string]interface{}{
					"type":        "string",
					"description": "Tenant ID",
				},
				"user_id": map[string]interface{}{
					"type":        "string",
					"description": "User ID granting consent",
				},
				"purpose": map[string]interface{}{
					"type":        "string",
					"description": "Purpose for consent (marketing, analytics, personalization, third_party, data_processing, data_retention, functional)",
					"enum":        []string{"marketing", "analytics", "personalization", "third_party", "data_processing", "data_retention", "functional"},
				},
				"version": map[string]interface{}{
					"type":        "string",
					"description": "Version of the consent policy being agreed to",
				},
				"expires_at": map[string]interface{}{
					"type":        "string",
					"description": "When consent expires in RFC3339 format (optional)",
					"format":      "date-time",
				},
				"ip_address": map[string]interface{}{
					"type":        "string",
					"description": "IP address of the user granting consent (for audit)",
				},
				"user_agent": map[string]interface{}{
					"type":        "string",
					"description": "User agent string (for audit)",
				},
			},
			"required": []string{"tenant_id", "user_id", "purpose", "version"},
		},
	})

	r.addTool(ToolDefinition{
		Name:        "quicbaas_iam_gdpr_consent_withdraw",
		Description: "Withdraw previously granted consent",
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"tenant_id": map[string]interface{}{
					"type":        "string",
					"description": "Tenant ID",
				},
				"user_id": map[string]interface{}{
					"type":        "string",
					"description": "User ID withdrawing consent",
				},
				"purpose": map[string]interface{}{
					"type":        "string",
					"description": "Purpose for which consent is being withdrawn",
					"enum":        []string{"marketing", "analytics", "personalization", "third_party", "data_processing", "data_retention", "functional"},
				},
				"ip_address": map[string]interface{}{
					"type":        "string",
					"description": "IP address of the user withdrawing consent (for audit)",
				},
				"user_agent": map[string]interface{}{
					"type":        "string",
					"description": "User agent string (for audit)",
				},
			},
			"required": []string{"tenant_id", "user_id", "purpose"},
		},
	})

	r.addTool(ToolDefinition{
		Name:        "quicbaas_iam_gdpr_consent_get",
		Description: "Get consent status for a specific purpose",
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"tenant_id": map[string]interface{}{
					"type":        "string",
					"description": "Tenant ID",
				},
				"user_id": map[string]interface{}{
					"type":        "string",
					"description": "User ID",
				},
				"purpose": map[string]interface{}{
					"type":        "string",
					"description": "Consent purpose to retrieve",
					"enum":        []string{"marketing", "analytics", "personalization", "third_party", "data_processing", "data_retention", "functional"},
				},
			},
			"required": []string{"tenant_id", "user_id", "purpose"},
		},
	})

	r.addTool(ToolDefinition{
		Name:        "quicbaas_iam_gdpr_consent_list",
		Description: "List all consents for a user",
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"tenant_id": map[string]interface{}{
					"type":        "string",
					"description": "Tenant ID",
				},
				"user_id": map[string]interface{}{
					"type":        "string",
					"description": "User ID to list consents for",
				},
			},
			"required": []string{"tenant_id", "user_id"},
		},
	})

	// Data Export Tools
	r.addTool(ToolDefinition{
		Name:        "quicbaas_iam_gdpr_export_request",
		Description: "Request a data export for a user (GDPR Article 20 - Right to Data Portability)",
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"tenant_id": map[string]interface{}{
					"type":        "string",
					"description": "Tenant ID",
				},
				"user_id": map[string]interface{}{
					"type":        "string",
					"description": "User ID whose data to export",
				},
				"requested_by": map[string]interface{}{
					"type":        "string",
					"description": "ID of user or admin requesting the export",
				},
				"format": map[string]interface{}{
					"type":        "string",
					"description": "Export format; the export is JSON only",
					"enum":        []string{"json"},
					"default":     "json",
				},
				"include_categories": map[string]interface{}{
					"type":        "array",
					"description": "Data categories to include (empty means all)",
					"items": map[string]interface{}{
						"type": "string",
						"enum": []string{"profile", "sessions", "consents", "roles", "audit_logs", "credentials", "mfa"},
					},
				},
				"exclude_categories": map[string]interface{}{
					"type":        "array",
					"description": "Data categories to exclude",
					"items": map[string]interface{}{
						"type": "string",
						"enum": []string{"profile", "sessions", "consents", "roles", "audit_logs", "credentials", "mfa"},
					},
				},
			},
			"required": []string{"tenant_id", "user_id", "requested_by"},
		},
	})

	r.addTool(ToolDefinition{
		Name:        "quicbaas_iam_gdpr_export_status",
		Description: "Get the status of a data export request",
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"export_id": map[string]interface{}{
					"type":        "string",
					"description": "Export request ID",
				},
			},
			"required": []string{"export_id"},
		},
	})

	r.addTool(ToolDefinition{
		Name:        "quicbaas_iam_gdpr_export_generate",
		Description: "Generate the export data (processes a pending export request)",
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"export_id": map[string]interface{}{
					"type":        "string",
					"description": "Export request ID to process",
				},
			},
			"required": []string{"export_id"},
		},
	})

	// Data Deletion Tools
	r.addTool(ToolDefinition{
		Name:        "quicbaas_iam_gdpr_deletion_request",
		Description: "Request data deletion for a user (GDPR Article 17 - Right to Erasure)",
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"tenant_id": map[string]interface{}{
					"type":        "string",
					"description": "Tenant ID",
				},
				"user_id": map[string]interface{}{
					"type":        "string",
					"description": "User ID whose data to delete",
				},
				"requested_by": map[string]interface{}{
					"type":        "string",
					"description": "ID of the user requesting the deletion; the request is always recorded under the authenticated caller's own account",
				},
				"reason": map[string]interface{}{
					"type":        "string",
					"description": "Reason for the deletion request",
				},
				"delete_categories": map[string]interface{}{
					"type":        "array",
					"description": "Data categories to delete (empty means complete deletion)",
					"items": map[string]interface{}{
						"type": "string",
						"enum": []string{"profile", "sessions", "consents", "roles", "audit_logs", "credentials", "mfa"},
					},
				},
				"preserve_categories": map[string]interface{}{
					"type":        "array",
					"description": "Data categories to preserve (for legal holds or compliance)",
					"items": map[string]interface{}{
						"type": "string",
						"enum": []string{"profile", "sessions", "consents", "roles", "audit_logs", "credentials", "mfa"},
					},
				},
				"grace_period_days": map[string]interface{}{
					"type":        "integer",
					"description": "Grace period in days before deletion may begin; omitted or 0 takes the server default (30 days unless configured), above the maximum is refused",
					"minimum":     0,
					"maximum":     iam.MaxGracePeriodDays,
				},
			},
			"required": []string{"tenant_id", "user_id", "requested_by"},
		},
	})

	r.addTool(ToolDefinition{
		Name:        "quicbaas_iam_gdpr_deletion_cancel",
		Description: "Cancel a pending deletion request during grace period",
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"deletion_id": map[string]interface{}{
					"type":        "string",
					"description": "Deletion request ID to cancel",
				},
				"cancelled_by": map[string]interface{}{
					"type":        "string",
					"description": "ID of the user cancelling the request; the cancellation is always recorded under the authenticated caller's own account",
				},
			},
			"required": []string{"deletion_id", "cancelled_by"},
		},
	})

	r.addTool(ToolDefinition{
		Name:        "quicbaas_iam_gdpr_deletion_process",
		Description: "Process a deletion request (executes the deletion after grace period)",
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"deletion_id": map[string]interface{}{
					"type":        "string",
					"description": "Deletion request ID to process",
				},
			},
			"required": []string{"deletion_id"},
		},
	})

	r.addTool(ToolDefinition{
		Name:        "quicbaas_iam_gdpr_deletion_status",
		Description: "Get the status of a deletion request",
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"deletion_id": map[string]interface{}{
					"type":        "string",
					"description": "Deletion request ID",
				},
			},
			"required": []string{"deletion_id"},
		},
	})
}

// =============================================================================
// Consent Execution Handlers
// =============================================================================

func (r *ToolRegistry) executeIAMGDPRConsentGrant(ctx context.Context, args map[string]interface{}) (interface{}, error) {
	gdprMgr, err := r.getGDPRManager(ctx)
	if err != nil {
		return nil, err
	}

	// Parse optional expiration
	var expiresAt *time.Time
	if expiresStr := getString(args, "expires_at"); expiresStr != "" {
		t, parseErr := time.Parse(time.RFC3339, expiresStr)
		if parseErr != nil {
			return nil, api.NewInvalidFormatError("expires_at", parseErr)
		}
		expiresAt = &t
	}

	userID, err := getUserID(args)
	if err != nil {
		return nil, err
	}
	consent, err := gdprMgr.GrantConsent(ctx,
		getString(args, "tenant_id"),
		userID,
		iam.ConsentPurpose(getString(args, "purpose")),
		getString(args, "version"),
		expiresAt,
		getString(args, "ip_address"),
		getString(args, "user_agent"),
	)
	if err != nil {
		return nil, err
	}
	return marshalResult(consent)
}

func (r *ToolRegistry) executeIAMGDPRConsentWithdraw(ctx context.Context, args map[string]interface{}) (interface{}, error) {
	gdprMgr, err := r.getGDPRManager(ctx)
	if err != nil {
		return nil, err
	}

	userID, err := getUserID(args)
	if err != nil {
		return nil, err
	}
	err = gdprMgr.WithdrawConsent(ctx,
		getString(args, "tenant_id"),
		userID,
		iam.ConsentPurpose(getString(args, "purpose")),
		getString(args, "ip_address"),
		getString(args, "user_agent"),
	)
	if err != nil {
		return nil, err
	}
	return marshalResult(map[string]interface{}{
		"withdrawn": true,
		"timestamp": time.Now(),
	})
}

func (r *ToolRegistry) executeIAMGDPRConsentGet(ctx context.Context, args map[string]interface{}) (interface{}, error) {
	gdprMgr, err := r.getGDPRManager(ctx)
	if err != nil {
		return nil, err
	}

	userID, err := getUserID(args)
	if err != nil {
		return nil, err
	}
	consent, err := gdprMgr.GetConsent(ctx,
		getString(args, "tenant_id"),
		userID,
		iam.ConsentPurpose(getString(args, "purpose")),
	)
	if err != nil {
		return nil, err
	}
	return marshalResult(consent)
}

func (r *ToolRegistry) executeIAMGDPRConsentList(ctx context.Context, args map[string]interface{}) (interface{}, error) {
	gdprMgr, err := r.getGDPRManager(ctx)
	if err != nil {
		return nil, err
	}

	userID, err := getUserID(args)
	if err != nil {
		return nil, err
	}
	consents, err := gdprMgr.ListUserConsents(ctx,
		getString(args, "tenant_id"),
		userID,
	)
	if err != nil {
		return nil, err
	}
	return marshalResult(map[string]interface{}{
		"consents":  consents,
		"timestamp": time.Now(),
	})
}

// =============================================================================
// Export Execution Handlers
// =============================================================================

func (r *ToolRegistry) executeIAMGDPRExportRequest(ctx context.Context, args map[string]interface{}) (interface{}, error) {
	gdprMgr, err := r.getGDPRManager(ctx)
	if err != nil {
		return nil, err
	}

	format := getString(args, "format")
	if format == "" {
		format = "json"
	}

	// Parse include categories
	var includeCategories []string
	if categoriesRaw, ok := args["include_categories"].([]interface{}); ok {
		includeCategories = make([]string, len(categoriesRaw))
		for i, cat := range categoriesRaw {
			if str, ok := cat.(string); ok {
				includeCategories[i] = str
			}
		}
	}

	// Parse exclude categories
	var excludeCategories []string
	if categoriesRaw, ok := args["exclude_categories"].([]interface{}); ok {
		excludeCategories = make([]string, len(categoriesRaw))
		for i, cat := range categoriesRaw {
			if str, ok := cat.(string); ok {
				excludeCategories[i] = str
			}
		}
	}

	userID, err := getUserID(args)
	if err != nil {
		return nil, err
	}
	// A requested_by argument is not the requester: that is the
	// authenticated caller, recorded as the actor of the export's audit
	// events whatever the arguments name. The argument must still be a user id.
	if _, err := getUserIDArg(args, "requested_by"); err != nil {
		return nil, err
	}
	requestedBy, err := r.gdprCallerAccountID(ctx, "mcp.iam.gdpr.export_request")
	if err != nil {
		return nil, err
	}
	exportReq, err := gdprMgr.RequestExport(ctx,
		getString(args, "tenant_id"),
		userID,
		requestedBy,
		iam.DataExportFormat(format),
		includeCategories,
		excludeCategories,
	)
	if err != nil {
		return nil, err
	}
	return marshalResult(exportReq)
}

// executeIAMGDPRExportStatus reads one export of the caller's tenant. The tool
// takes users:read; the handler also asks tenants:read on every call, before
// anything is looked up, because the export may be another user's and MCP has
// no exemption for the account's owner.
func (r *ToolRegistry) executeIAMGDPRExportStatus(ctx context.Context, args map[string]interface{}) (interface{}, error) {
	gdprMgr, err := r.getGDPRManager(ctx)
	if err != nil {
		return nil, err
	}

	tenantID, err := tenantctx.FromContext(ctx, "mcp.iam.export.status")
	if err != nil {
		return nil, err
	}
	if err := r.authorizeUserWrite(ctx, tenantID, "tenants", "read"); err != nil {
		return nil, err
	}

	exportReq, err := gdprMgr.GetExportStatus(ctx, getString(args, "export_id"))
	if err != nil {
		return nil, err
	}
	return marshalResult(exportReq)
}

func (r *ToolRegistry) executeIAMGDPRExportGenerate(ctx context.Context, args map[string]interface{}) (interface{}, error) {
	gdprMgr, err := r.getGDPRManager(ctx)
	if err != nil {
		return nil, err
	}

	export, err := gdprMgr.GenerateExport(ctx, getString(args, "export_id"))
	if err != nil {
		return nil, err
	}
	return marshalResult(export)
}

// =============================================================================
// Deletion Execution Handlers
// =============================================================================

// deletionGracePeriodDaysArg reads grace_period_days for a deletion request
// as the gRPC handler does: a negative value is refused as invalid input,
// and an omitted or explicit 0 is returned as 0, so the GDPR manager applies
// its configured default grace period and a request never schedules the
// erasure to run at once.
func deletionGracePeriodDaysArg(args map[string]interface{}) (int, error) {
	switch v := args["grace_period_days"].(type) {
	case float64:
		if v < 0 {
			return 0, api.NewInvalidInputError("grace_period_days must not be negative")
		}
	case int:
		if v < 0 {
			return 0, api.NewInvalidInputError("grace_period_days must not be negative")
		}
	case int64:
		if v < 0 {
			return 0, api.NewInvalidInputError("grace_period_days must not be negative")
		}
	}
	ints := newIntArgReader(args)
	days := ints.Int("grace_period_days")
	if err := ints.Err(); err != nil {
		return 0, err
	}
	if days < 0 {
		return 0, api.NewInvalidInputError("grace_period_days must not be negative")
	}
	return days, nil
}

// executeIAMGDPRDeletionRequest files a deletion request. grace_period_days
// is read by deletionGracePeriodDaysArg (0 takes the GDPR manager's
// configured default), and the GDPR manager refuses a
// value above iam.MaxGracePeriodDays. requested_by is still parsed, but the
// request is always recorded under the authenticated caller's own account.
func (r *ToolRegistry) executeIAMGDPRDeletionRequest(ctx context.Context, args map[string]interface{}) (interface{}, error) {
	gdprMgr, err := r.getGDPRManager(ctx)
	if err != nil {
		return nil, err
	}

	gracePeriodDays, err := deletionGracePeriodDaysArg(args)
	if err != nil {
		return nil, err
	}

	// Parse delete categories
	var deleteCategories []string
	if categoriesRaw, ok := args["delete_categories"].([]interface{}); ok {
		deleteCategories = make([]string, len(categoriesRaw))
		for i, cat := range categoriesRaw {
			if str, ok := cat.(string); ok {
				deleteCategories[i] = str
			}
		}
	}

	// Parse preserve categories
	var preserveCategories []string
	if categoriesRaw, ok := args["preserve_categories"].([]interface{}); ok {
		preserveCategories = make([]string, len(categoriesRaw))
		for i, cat := range categoriesRaw {
			if str, ok := cat.(string); ok {
				preserveCategories[i] = str
			}
		}
	}

	userID, err := getUserID(args)
	if err != nil {
		return nil, err
	}
	if _, err := getUserIDArg(args, "requested_by"); err != nil {
		return nil, err
	}
	requestedBy, err := r.gdprCallerAccountID(ctx, "mcp.iam.gdpr.deletion_request")
	if err != nil {
		return nil, err
	}
	// The GDPR manager decides tenants:delete itself for an erasure of any
	// account but the caller's own, in the request's tenant, with the
	// decider bound here.
	ctx = iam.WithCallerGrantDecider(ctx, r.tenantGrantDecider(getString(args, "tenant_id")))
	deletionReq, err := gdprMgr.RequestDeletion(ctx,
		getString(args, "tenant_id"),
		userID,
		requestedBy,
		getString(args, "reason"),
		deleteCategories,
		preserveCategories,
		gracePeriodDays,
	)
	if err != nil {
		return nil, err
	}
	return marshalResult(deletionReq)
}

// executeIAMGDPRDeletionCancel cancels a pending deletion request. The
// cancellation is always recorded under the authenticated caller's own
// account, whatever cancelled_by names.
func (r *ToolRegistry) executeIAMGDPRDeletionCancel(ctx context.Context, args map[string]interface{}) (interface{}, error) {
	gdprMgr, err := r.getGDPRManager(ctx)
	if err != nil {
		return nil, err
	}

	callerID, err := r.gdprCallerAccountID(ctx, "mcp.iam.gdpr.deletion_cancel")
	if err != nil {
		return nil, err
	}
	err = gdprMgr.CancelDeletion(ctx,
		getString(args, "deletion_id"),
		strconv.FormatUint(callerID, 10),
	)
	if err != nil {
		return nil, err
	}
	return marshalResult(map[string]interface{}{
		"cancelled": true,
		"timestamp": time.Now(),
	})
}

func (r *ToolRegistry) executeIAMGDPRDeletionProcess(ctx context.Context, args map[string]interface{}) (interface{}, error) {
	gdprMgr, err := r.getGDPRManager(ctx)
	if err != nil {
		return nil, err
	}

	summary, err := gdprMgr.ProcessDeletion(ctx, getString(args, "deletion_id"))
	if err != nil {
		return nil, err
	}
	return marshalResult(summary)
}

func (r *ToolRegistry) executeIAMGDPRDeletionStatus(ctx context.Context, args map[string]interface{}) (interface{}, error) {
	gdprMgr, err := r.getGDPRManager(ctx)
	if err != nil {
		return nil, err
	}

	deletionReq, err := gdprMgr.GetDeletionStatus(ctx, getString(args, "deletion_id"))
	if err != nil {
		return nil, err
	}
	return marshalResult(deletionReq)
}
