//go:build rest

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

package rest

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	iamsdk "github.com/jeremyhahn/go-quicbaas/sdk/go/client/iam"
)

// ListAuditEvents handles GET /api/v1/iam/audit - Query audit events with filters.
func (h *IAMHandler) ListAuditEvents(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	// Tenant scoping: the caller reads its own authenticated tenant's
	// chain, and ONLY that chain. An empty tenant_id query parameter
	// defaults to it; any different tenant_id — from a system-tenant
	// principal included — is rejected before ever reaching storage, so a
	// rejected query leaks no events (iam.ResolveRequestTenant states the
	// full rule).
	tenantID, err := iam.ResolveRequestTenant(ctx, r.URL.Query().Get("tenant_id"))
	if err != nil {
		RespondIAMError(w, r, http.StatusForbidden,
			NewIAMAPIError(ErrForbidden, err.Error()))
		return
	}

	// Build filter from query parameters
	filter := &iam.AuditFilter{
		TenantID: tenantID,
	}

	// Parse event types
	if eventTypes := r.URL.Query().Get("event_type"); eventTypes != "" {
		filter.EventTypes = []iam.AuditEventType{iam.AuditEventType(eventTypes)}
	}

	// Parse categories
	if category := r.URL.Query().Get("category"); category != "" {
		filter.Categories = []iam.AuditCategory{iam.AuditCategory(category)}
	}

	// Parse outcomes
	if outcome := r.URL.Query().Get("outcome"); outcome != "" {
		filter.Outcomes = []iam.AuditOutcome{iam.AuditOutcome(outcome)}
	}

	// Parse actor ID
	if actorID := r.URL.Query().Get("actor_id"); actorID != "" {
		filter.ActorID = actorID
	}

	// Parse resource ID
	if resourceID := r.URL.Query().Get("resource_id"); resourceID != "" {
		filter.ResourceID = resourceID
	}

	// Parse time range. A bound that cannot be read is refused: dropping it
	// would answer for more time than the caller asked about.
	if startTime := r.URL.Query().Get("start_time"); startTime != "" {
		t, err := time.Parse(time.RFC3339, startTime)
		if err != nil {
			RespondIAMError(w, r, http.StatusBadRequest,
				NewIAMAPIError(ErrBadRequest, "start_time must be an RFC 3339 timestamp"))
			return
		}
		filter.StartTime = &t
	}

	if endTime := r.URL.Query().Get("end_time"); endTime != "" {
		t, err := time.Parse(time.RFC3339, endTime)
		if err != nil {
			RespondIAMError(w, r, http.StatusBadRequest,
				NewIAMAPIError(ErrBadRequest, "end_time must be an RFC 3339 timestamp"))
			return
		}
		filter.EndTime = &t
	}

	// Parse pagination. An absent or empty value keeps its default; one that
	// cannot be read or is out of range is refused.
	limit := 100
	if limitStr := r.URL.Query().Get("limit"); limitStr != "" {
		l, err := strconv.Atoi(limitStr)
		if err != nil || l < 1 || l > 1000 {
			RespondIAMError(w, r, http.StatusBadRequest,
				NewIAMAPIError(ErrBadRequest, "limit must be a number from 1 to 1000"))
			return
		}
		limit = l
	}
	filter.Limit = limit

	offset := 0
	if offsetStr := r.URL.Query().Get("offset"); offsetStr != "" {
		o, err := strconv.Atoi(offsetStr)
		if err != nil || o < 0 {
			RespondIAMError(w, r, http.StatusBadRequest,
				NewIAMAPIError(ErrBadRequest, "offset must be a number of 0 or more"))
			return
		}
		offset = o
	}
	filter.Offset = offset

	// Get audit logger from service
	auditLogger, ok := h.server.service.(interface {
		GetAuditLogger(ctx context.Context) (iam.AuditLogger, error)
	})
	if !ok {
		RespondIAMError(w, r, http.StatusInternalServerError,
			NewIAMAPIError(ErrInternalError, "audit logger not available"))
		return
	}

	logger, err := auditLogger.GetAuditLogger(ctx)
	if err != nil {
		h.server.handleServiceError(w, r, err)
		return
	}
	if logger == nil {
		RespondIAMError(w, r, http.StatusInternalServerError,
			NewIAMAPIError(ErrInternalError, "audit logger not initialized"))
		return
	}

	// Query events
	events, total, err := logger.Query(ctx, filter)
	if err != nil {
		h.server.handleServiceError(w, r, err)
		return
	}

	// Build response
	resp := map[string]interface{}{
		"events": events,
		"total":  total,
		"limit":  limit,
		"offset": offset,
	}

	RespondJSON(w, r, http.StatusOK, resp)
}

// GetAuditEvent handles GET /api/v1/iam/audit/{id} - Get a specific audit event.
func (h *IAMHandler) GetAuditEvent(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	eventID := chi.URLParam(r, "id")
	if eventID == "" {
		RespondIAMError(w, r, http.StatusBadRequest,
			NewIAMAPIError(ErrBadRequest, "event ID is required"))
		return
	}

	// Tenant scoping mirrors ListAuditEvents (iam.ResolveRequestTenant):
	// the caller's own tenant only — no caller identity lifts it.
	tenantID, err := iam.ResolveRequestTenant(ctx, r.URL.Query().Get("tenant_id"))
	if err != nil {
		RespondIAMError(w, r, http.StatusForbidden,
			NewIAMAPIError(ErrForbidden, err.Error()))
		return
	}

	// Get audit logger from service
	auditLogger, ok := h.server.service.(interface {
		GetAuditLogger(ctx context.Context) (iam.AuditLogger, error)
	})
	if !ok {
		RespondIAMError(w, r, http.StatusInternalServerError,
			NewIAMAPIError(ErrInternalError, "audit logger not available"))
		return
	}

	logger, err := auditLogger.GetAuditLogger(ctx)
	if err != nil {
		h.server.handleServiceError(w, r, err)
		return
	}
	if logger == nil {
		RespondIAMError(w, r, http.StatusInternalServerError,
			NewIAMAPIError(ErrInternalError, "audit logger not initialized"))
		return
	}

	// Get event
	event, err := logger.GetEvent(ctx, tenantID, eventID)
	if err != nil {
		// coded-sentinel-ok: the CLASS is the intent. This bridge answers 404
		// for any not-found the audit lookup raises, which is the right status
		// whether the event, the tenant or the shard is the thing that is
		// absent. Only the message names the event.
		if errors.Is(err, iam.ErrAuditEventNotFound) {
			RespondIAMError(w, r, http.StatusNotFound,
				NewIAMAPIError(ErrNotFound, "audit event not found: "+eventID))
			return
		}
		h.server.handleServiceError(w, r, err)
		return
	}

	RespondJSON(w, r, http.StatusOK, event)
}

// DeleteOldAuditEvents handles DELETE /api/v1/iam/audit - Delete events older than timestamp (admin only).
func (h *IAMHandler) DeleteOldAuditEvents(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	// r.URL.Query() silently drops a malformed pair, so a malformed
	// "dry_run=%ZZ" would vanish and the delete would run. Every query read
	// below comes from this one strict parse, and a malformed query refuses
	// the whole request before any delete.
	query, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		RespondIAMError(w, r, http.StatusBadRequest,
			NewIAMAPIError(ErrBadRequest, "malformed query string: "+err.Error()))
		return
	}

	// A repeated single-valued parameter is ambiguous: refuse it rather than
	// let the first value win and run a delete the caller may not have meant.
	if err := refuseRepeatedAuditDeleteParams(query); err != nil {
		RespondIAMError(w, r, http.StatusBadRequest,
			NewIAMAPIError(ErrBadRequest, err.Error()))
		return
	}

	// DeleteOlderThan has no dry run and no event-type filter, so a request
	// asking for either is refused before the permission check and any
	// delete, as on MCP and embedded.
	if err := refuseAuditDeleteScope(query); err != nil {
		RespondIAMError(w, r, http.StatusBadRequest,
			NewIAMAPIError(ErrBadRequest, err.Error()))
		return
	}

	// Tenant scoping mirrors ListAuditEvents/GetAuditEvent
	// (iam.ResolveRequestTenant): the caller's own tenant only — no
	// caller identity lifts it. This runs BEFORE the audit_events:delete
	// permission check below so a caller targeting another tenant never
	// reaches storage, exactly like the read path.
	tenantID, err := iam.ResolveRequestTenant(ctx, query.Get("tenant_id"))
	if err != nil {
		RespondIAMError(w, r, http.StatusForbidden,
			NewIAMAPIError(ErrForbidden, err.Error()))
		return
	}

	beforeStr := query.Get("before")
	if beforeStr == "" {
		RespondIAMError(w, r, http.StatusBadRequest,
			NewIAMAPIError(ErrBadRequest, "before parameter is required (ISO8601 timestamp)"))
		return
	}

	before, err := time.Parse(time.RFC3339, beforeStr)
	if err != nil {
		RespondIAMError(w, r, http.StatusBadRequest,
			NewIAMAPIError(ErrBadRequest, "invalid before timestamp format (use ISO8601/RFC3339)"))
		return
	}

	// Authorization check - only admins with audit_events:delete permission can
	// delete audit events. The principal is the canonical Subject injected
	// by the authz middleware chain (injectPrincipal); the former
	// ContextKeyUser read had no producer on the production middleware
	// chain and failed closed even for properly-granted callers.
	subject, ok := requireSubject(w, r)
	if !ok {
		return
	}

	// Get admin manager to check permissions
	adminMgr, ok := h.server.service.(interface {
		GetAdminManager(ctx context.Context) (*iam.AdminManager, error)
	})
	if !ok {
		RespondIAMError(w, r, http.StatusInternalServerError,
			NewIAMAPIError(ErrInternalError, "admin manager not available"))
		return
	}

	manager, err := adminMgr.GetAdminManager(ctx)
	if err != nil {
		h.server.handleServiceError(w, r, err)
		return
	}
	if manager == nil {
		RespondIAMError(w, r, http.StatusInternalServerError,
			NewIAMAPIError(ErrInternalError, "admin manager not initialized"))
		return
	}

	// Check that the user holds audit_events:delete on the target tenant. The
	// route already requires audit_events:delete; this check against the resolved
	// tenant is defence in depth.
	checkResp, err := manager.CheckPermission(ctx, &iam.AdminCheckRequest{
		UserID:       subject.UserID,
		Permission:   iam.PermAuditDelete,
		TenantID:     tenantID,
		ResourceType: "audit",
	})
	if err != nil {
		h.server.handleServiceError(w, r, err)
		return
	}

	if !checkResp.Allowed {
		RespondIAMError(w, r, http.StatusForbidden,
			NewIAMAPIError(ErrForbidden, "insufficient permissions to delete audit events"))
		return
	}

	// Get audit logger from service
	auditLogger, ok := h.server.service.(interface {
		GetAuditLogger(ctx context.Context) (iam.AuditLogger, error)
	})
	if !ok {
		RespondIAMError(w, r, http.StatusInternalServerError,
			NewIAMAPIError(ErrInternalError, "audit logger not available"))
		return
	}

	logger, err := auditLogger.GetAuditLogger(ctx)
	if err != nil {
		h.server.handleServiceError(w, r, err)
		return
	}
	if logger == nil {
		RespondIAMError(w, r, http.StatusInternalServerError,
			NewIAMAPIError(ErrInternalError, "audit logger not initialized"))
		return
	}

	// The audit record is append-only (pkg/server/node_audit_logger.go
	// DeleteOlderThan is a no-op on the node's chain), so an authorized
	// delete removes nothing on every transport, whichever logger the
	// service provides: a logger that really deletes must not be reached
	// from here. Retention is the operator's storage policy, not an API verb.
	_ = logger
	resp := map[string]interface{}{
		"deleted_count": 0,
		"before":        before,
	}

	RespondJSON(w, r, http.StatusOK, resp)
}

// refuseAuditDeleteScope returns the shared SDK refusal when the request asks
// for a dry run or names event types. A dry_run value that does not parse as
// false counts as a dry run, so a malformed preview never deletes.
func refuseAuditDeleteScope(query url.Values) error {
	dryRun := false
	if query.Has("dry_run") {
		parsed, err := strconv.ParseBool(query.Get("dry_run"))
		dryRun = err != nil || parsed
	}
	eventTypeCount := 0
	for _, value := range query["event_types"] {
		if value != "" {
			eventTypeCount++
		}
	}
	return iamsdk.RefuseUnsupportedAuditDeleteScope(dryRun, eventTypeCount)
}

// auditDeleteSingleValuedParams are the audit-delete query parameters that
// take exactly one value. url.Values.Get reads only the first of repeated
// values, so "dry_run=false&dry_run=true" would read as false and delete
// although the caller also asked for a preview.
var auditDeleteSingleValuedParams = []string{"dry_run", "tenant_id", "before"}

// AuditDeleteRepeatedParamError reports an audit-delete query that repeats a
// single-valued parameter, whose meaning is then ambiguous.
type AuditDeleteRepeatedParamError struct {
	Name string
}

func (e *AuditDeleteRepeatedParamError) Error() string {
	return "iam.audit.delete: query parameter " + e.Name + " must not be repeated"
}

// refuseRepeatedAuditDeleteParams returns an AuditDeleteRepeatedParamError
// for the first single-valued parameter the query carries more than once.
func refuseRepeatedAuditDeleteParams(query url.Values) error {
	for _, name := range auditDeleteSingleValuedParams {
		if len(query[name]) > 1 {
			return &AuditDeleteRepeatedParamError{Name: name}
		}
	}
	return nil
}

// RegisterAuditRoutes registers audit-related routes with the router.
func RegisterAuditRoutes(r chi.Router, handler *IAMHandler) {
	r.Get("/api/v1/iam/audit", handler.ListAuditEvents)
	r.Get("/api/v1/iam/audit/{id}", handler.GetAuditEvent)
	r.Post("/api/v1/iam/audit", handler.RecordAuditEvent)
	r.Delete("/api/v1/iam/audit", handler.DeleteOldAuditEvents)
}

// recordAuditEventRequest is the POST /api/v1/iam/audit body: tenant_id is
// optional (defaults to the caller's own authenticated tenant), event is
// the iam.AuditEvent to record (TP-specific extra fields ride in
// event.details — no schema addition beyond this endpoint), and async
// selects Log (false, synchronous, event_id populated in the response) vs
// LogAsync (true, fire-and-forget, event_id empty).
type recordAuditEventRequest struct {
	TenantID string          `json:"tenant_id,omitempty"`
	Event    *iam.AuditEvent `json:"event"`
	Async    bool            `json:"async,omitempty"`
}

// RecordAuditEvent handles POST /api/v1/iam/audit - record (emit) a new
// audit event onto the platform audit chain. This is the remote-write
// counterpart to ListAuditEvents/GetAuditEvent.
func (h *IAMHandler) RecordAuditEvent(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	var req recordAuditEventRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		RespondIAMError(w, r, http.StatusBadRequest,
			NewIAMAPIError(ErrBadRequest, "invalid request body: "+err.Error()))
		return
	}
	if req.Event == nil {
		RespondIAMError(w, r, http.StatusBadRequest,
			NewIAMAPIError(ErrBadRequest, "event is required"))
		return
	}

	tenantID, err := iam.ResolveRequestTenant(ctx, req.TenantID)
	if err != nil {
		RespondIAMError(w, r, http.StatusForbidden,
			NewIAMAPIError(ErrForbidden, err.Error()))
		return
	}
	req.Event.TenantID = tenantID

	auditLogger, ok := h.server.service.(interface {
		GetAuditLogger(ctx context.Context) (iam.AuditLogger, error)
	})
	if !ok {
		RespondIAMError(w, r, http.StatusInternalServerError,
			NewIAMAPIError(ErrInternalError, "audit logger not available"))
		return
	}
	logger, err := auditLogger.GetAuditLogger(ctx)
	if err != nil {
		h.server.handleServiceError(w, r, err)
		return
	}
	if logger == nil {
		RespondIAMError(w, r, http.StatusInternalServerError,
			NewIAMAPIError(ErrInternalError, "audit logger not initialized"))
		return
	}

	if req.Async {
		logger.LogAsync(req.Event)
		RespondJSON(w, r, http.StatusAccepted, map[string]interface{}{"event_id": ""})
		return
	}
	if err := logger.Log(ctx, req.Event); err != nil {
		h.server.handleServiceError(w, r, err)
		return
	}
	RespondJSON(w, r, http.StatusCreated, map[string]interface{}{"event_id": req.Event.ID})
}
