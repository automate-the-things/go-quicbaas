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
	"io"
	"net/http"
	"strconv"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
)

// SessionManager is a type alias for service.SessionManager to ensure type
// assertion compatibility when the REST layer retrieves the session manager
// from the service. This follows the same pattern used by MFAManager.
type SessionManager = service.SessionManager

// CreateSessionRequest represents the request body for creating a session.
type CreateSessionRequest struct {
	ID          string                 `json:"id,omitempty"`
	UserID      string                 `json:"user_id,omitempty"`
	TenantID    string                 `json:"tenant_id,omitempty"`
	TokenHash   string                 `json:"token_hash"`
	MFAVerified bool                   `json:"mfa_verified"`
	IPAddress   string                 `json:"ip_address,omitempty"`
	UserAgent   string                 `json:"user_agent,omitempty"`
	DeviceInfo  map[string]interface{} `json:"device_info,omitempty"`
	ExpiresAt   string                 `json:"expires_at,omitempty"`
}

// CreateSession handles POST /api/v1/tenants/{tenant_id}/users/{user_id}/sessions - Create a new session.
func (h *IAMHandler) CreateSession(w http.ResponseWriter, r *http.Request) {
	tenantID := chi.URLParam(r, "tenant_id")
	if tenantID == "" {
		RespondIAMError(w, r, http.StatusBadRequest,
			NewIAMAPIError(ErrBadRequest, "tenant ID is required"))
		return
	}
	// A session is the tenant's credential: the system admin may not create
	// one in another tenant.
	ctx, tenantID, ok := h.server.urlTenantDataOut(w, r, "rest.IAM", "tenant_id")
	if !ok {
		return
	}

	userID, ok := requireUserIDParam(w, r)
	if !ok {
		return
	}
	// An admin-created session carries mfa_verified, device trust and expiry
	// straight from the request body: it keeps the tenant-admin grant for
	// every caller, so the route's users:update alone, which a profile editor
	// holds, never creates one. The grant is tenants:delete, the one the tenant's
	// own admin holds in its tenant: tenants:create is cross-scope, held by no
	// tenant identity, and the system caller is refused above.
	if !h.server.authorizePermissionInTenant(w, r, tenantID, "tenants", "delete") {
		return
	}

	// Read request body
	body, err := io.ReadAll(r.Body)
	if err != nil {
		RespondIAMError(w, r, http.StatusBadRequest,
			NewIAMAPIError(ErrBadRequest, "failed to read request body"))
		return
	}
	defer r.Body.Close()

	var req CreateSessionRequest
	if err := json.Unmarshal(body, &req); err != nil {
		RespondIAMError(w, r, http.StatusBadRequest,
			NewIAMAPIError(ErrBadRequest, "invalid request body"))
		return
	}

	// Validate token hash is provided
	if req.TokenHash == "" {
		RespondIAMError(w, r, http.StatusBadRequest,
			NewIAMAPIError(ErrBadRequest, "token_hash is required"))
		return
	}

	// Get session manager from service
	sessionMgr, ok := h.server.service.(interface {
		GetSessionManager(ctx context.Context) (SessionManager, error)
	})
	if !ok {
		RespondIAMError(w, r, http.StatusInternalServerError,
			NewIAMAPIError(ErrInternalError, "session manager not available"))
		return
	}

	mgr, err := sessionMgr.GetSessionManager(ctx)
	if err != nil {
		h.server.handleServiceError(w, r, err)
		return
	}
	if mgr == nil {
		RespondIAMError(w, r, http.StatusInternalServerError,
			NewIAMAPIError(ErrInternalError, "session manager not initialized"))
		return
	}

	// Build session object
	sessionID := req.ID
	if sessionID == "" {
		sessionID = uuid.New().String()
	}

	now := time.Now()
	expiresAt := now.Add(24 * time.Hour) // Default 24 hours

	// Parse custom expiration if provided
	if req.ExpiresAt != "" {
		parsedExpiry, parseErr := time.Parse(time.RFC3339, req.ExpiresAt)
		if parseErr == nil {
			expiresAt = parsedExpiry
		}
	}

	// Build device info if provided
	var deviceInfo *iam.DeviceInfo
	if req.DeviceInfo != nil {
		deviceInfo = &iam.DeviceInfo{}
		if id, ok := req.DeviceInfo["id"].(string); ok {
			deviceInfo.ID = id
		}
		if name, ok := req.DeviceInfo["name"].(string); ok {
			deviceInfo.Name = name
		}
		if deviceType, ok := req.DeviceInfo["type"].(string); ok {
			deviceInfo.Type = deviceType
		}
		if fingerprint, ok := req.DeviceInfo["fingerprint"].(string); ok {
			deviceInfo.Fingerprint = fingerprint
		}
		if trusted, ok := req.DeviceInfo["trusted"].(bool); ok {
			deviceInfo.Trusted = trusted
		}
	}

	session := &iam.SessionExt{
		ID:          sessionID,
		UserID:      userID,
		TenantID:    tenantID,
		TokenHash:   req.TokenHash,
		MFAVerified: req.MFAVerified,
		IPAddress:   req.IPAddress,
		UserAgent:   req.UserAgent,
		DeviceInfo:  deviceInfo,
		Created:     now,
		LastActive:  now,
		ExpiresAt:   expiresAt,
	}

	// Create the session
	if err := mgr.Create(ctx, session); err != nil {
		h.server.handleServiceError(w, r, err)
		return
	}

	// Build response with device info as map
	var deviceInfoMap map[string]interface{}
	if session.DeviceInfo != nil {
		deviceInfoMap = map[string]interface{}{
			"id":          session.DeviceInfo.ID,
			"name":        session.DeviceInfo.Name,
			"type":        session.DeviceInfo.Type,
			"fingerprint": session.DeviceInfo.Fingerprint,
			"trusted":     session.DeviceInfo.Trusted,
		}
	}

	response := map[string]interface{}{
		"id":           session.ID,
		"user_id":      strconv.FormatUint(session.UserID, 10),
		"tenant_id":    session.TenantID,
		"mfa_verified": session.MFAVerified,
		"ip_address":   session.IPAddress,
		"user_agent":   session.UserAgent,
		"device_info":  deviceInfoMap,
		"created":      session.Created.Format(time.RFC3339),
		"last_active":  session.LastActive.Format(time.RFC3339),
		"expires_at":   session.ExpiresAt.Format(time.RFC3339),
	}

	RespondJSON(w, r, http.StatusCreated, response)
}

// sessionListLimit reads the optional limit query parameter of the session
// lists, in parity with the gRPC ListSessions verb, whose request carries a
// limit. Zero or absent means unlimited. A non-numeric or negative value is a
// client error: it writes the 400 response and returns false.
func sessionListLimit(w http.ResponseWriter, r *http.Request) (int, bool) {
	rawLimit := r.URL.Query().Get("limit")
	if rawLimit == "" {
		return 0, true
	}
	limit, err := strconv.Atoi(rawLimit)
	if err != nil || limit < 0 {
		RespondIAMError(w, r, http.StatusBadRequest,
			NewIAMAPIError(ErrBadRequest, "invalid limit parameter"))
		return 0, false
	}
	return limit, true
}

// ListUserSessions handles GET /api/v1/tenants/{tenant_id}/users/{user_id}/sessions - List sessions for a user.
func (h *IAMHandler) ListUserSessions(w http.ResponseWriter, r *http.Request) {
	tenantID := chi.URLParam(r, "tenant_id")
	if tenantID == "" {
		RespondIAMError(w, r, http.StatusBadRequest,
			NewIAMAPIError(ErrBadRequest, "tenant ID is required"))
		return
	}
	ctx, tenantID, ok := h.server.urlTenantData(w, r, "rest.IAM", "tenant_id")
	if !ok {
		return
	}

	userID, ok := requireUserIDParam(w, r)
	if !ok {
		return
	}

	limit, ok := sessionListLimit(w, r)
	if !ok {
		return
	}

	// Get session manager from service
	sessionMgr, ok := h.server.service.(interface {
		GetSessionManager(ctx context.Context) (SessionManager, error)
	})
	if !ok {
		RespondIAMError(w, r, http.StatusInternalServerError,
			NewIAMAPIError(ErrInternalError, "session manager not available"))
		return
	}

	mgr, err := sessionMgr.GetSessionManager(ctx)
	if err != nil {
		h.server.handleServiceError(w, r, err)
		return
	}
	if mgr == nil {
		RespondIAMError(w, r, http.StatusInternalServerError,
			NewIAMAPIError(ErrInternalError, "session manager not initialized"))
		return
	}

	// List sessions for the target user named by the URL path.
	sessions, err := mgr.List(ctx, userID, tenantID)
	if err != nil {
		h.server.handleServiceError(w, r, err)
		return
	}
	if limit > 0 && len(sessions) > limit {
		sessions = sessions[:limit]
	}

	// Sanitize sessions (remove sensitive data)
	sanitizedSessions := make([]map[string]interface{}, len(sessions))
	for i, session := range sessions {
		var deviceInfoMap map[string]interface{}
		if session.DeviceInfo != nil {
			deviceInfoMap = map[string]interface{}{
				"id":          session.DeviceInfo.ID,
				"name":        session.DeviceInfo.Name,
				"type":        session.DeviceInfo.Type,
				"fingerprint": session.DeviceInfo.Fingerprint,
				"trusted":     session.DeviceInfo.Trusted,
			}
		}
		sanitizedSessions[i] = map[string]interface{}{
			"id":           session.ID,
			"created":      session.Created.Format(time.RFC3339),
			"last_active":  session.LastActive.Format(time.RFC3339),
			"expires_at":   session.ExpiresAt.Format(time.RFC3339),
			"mfa_verified": session.MFAVerified,
			"ip_address":   session.IPAddress,
			"user_agent":   session.UserAgent,
			"device_info":  deviceInfoMap,
		}
	}

	RespondJSON(w, r, http.StatusOK, map[string]interface{}{
		"sessions": sanitizedSessions,
	})
}

// RevokeAllUserSessions handles
// DELETE /api/v1/tenants/{tenant_id}/users/{user_id}/sessions - Revoke all
// sessions of the user named by the URL path.
//
// This is the path-scoped admin counterpart of RevokeAllSessions and the REST
// projection of the parameterized SDK Session RevokeAll verb (gRPC:
// SessionService/RevokeAllSessions). The TARGET identity comes from the URL
// path — never from query parameters — while the CALLER identity and
// authorization are enforced by the authz middleware chain on the
// /api/v1/tenants surface (PEP-mapped to users:update).
func (h *IAMHandler) RevokeAllUserSessions(w http.ResponseWriter, r *http.Request) {
	tenantID := chi.URLParam(r, "tenant_id")
	if tenantID == "" {
		RespondIAMError(w, r, http.StatusBadRequest,
			NewIAMAPIError(ErrBadRequest, "tenant ID is required"))
		return
	}
	ctx, tenantID, ok := h.server.urlTenantData(w, r, "rest.IAM", "tenant_id")
	if !ok {
		return
	}

	userID, ok := requireUserIDParam(w, r)
	if !ok {
		return
	}

	// Get session manager from service
	sessionMgr, ok := h.server.service.(interface {
		GetSessionManager(ctx context.Context) (SessionManager, error)
	})
	if !ok {
		RespondIAMError(w, r, http.StatusInternalServerError,
			NewIAMAPIError(ErrInternalError, "session manager not available"))
		return
	}

	mgr, err := sessionMgr.GetSessionManager(ctx)
	if err != nil {
		h.server.handleServiceError(w, r, err)
		return
	}
	if mgr == nil {
		RespondIAMError(w, r, http.StatusInternalServerError,
			NewIAMAPIError(ErrInternalError, "session manager not initialized"))
		return
	}

	if err := mgr.RevokeAllForUser(ctx, userID, tenantID); err != nil {
		h.server.handleServiceError(w, r, err)
		return
	}

	RespondNoContent(w, r)
}

// ListSessions handles GET /api/v1/iam/sessions - List the authenticated
// caller's active sessions.
func (h *IAMHandler) ListSessions(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	// Identity comes exclusively from the authenticated Subject injected by
	// the authz middleware chain (injectPrincipal). The legacy
	// query-parameter identity fallback was an authentication bypass and has
	// been removed; explicit user_id / tenant_id parameters from direct HTTP
	// callers are validated against the principal instead. Cross-user
	// listing is the admin surface: ListUserSessions. The Go SDK REST
	// transport names the requested identity here first, and calls the admin
	// surface only when this route refuses it with 403.
	//
	// This route serves no session to a system-tenant caller. One that names
	// an identity is refused as forbidden, so that the SDK goes on to the
	// admin surface, which decides with users:read.
	subject, ok := requireSubject(w, r)
	if !ok {
		return
	}
	query := r.URL.Query()
	if qrdbsdk.IsSystemTenant(subject.TenantID) && (query.Get("tenant_id") != "" || query.Get("user_id") != "") {
		RespondIAMError(w, r, http.StatusForbidden,
			NewIAMAPIError(ErrForbidden, "this route lists only the sessions of a tenant's own user"))
		return
	}
	subject, callerID, ok := h.server.requireTenantUserSubject(w, r)
	if !ok {
		return
	}
	if !sessionQueryMatches(w, r, subject, callerID) {
		return
	}
	limit, ok := sessionListLimit(w, r)
	if !ok {
		return
	}

	lister, ok := h.sessionLister(w, r)
	if !ok {
		return
	}
	// List sessions scoped to the authenticated caller: its session records,
	// and its logins, which keep none.
	sessions, err := lister.ListSessions(ctx, subject.TenantID, callerID)
	if err != nil {
		h.respondSessionListError(w, r, err)
		return
	}
	if limit > 0 && len(sessions) > limit {
		sessions = sessions[:limit]
	}

	// Sanitize sessions (remove sensitive data)
	sanitizedSessions := make([]map[string]interface{}, len(sessions))
	for i, session := range sessions {
		var deviceInfoMap map[string]interface{}
		if session.DeviceInfo != nil {
			deviceInfoMap = map[string]interface{}{
				"id":          session.DeviceInfo.ID,
				"name":        session.DeviceInfo.Name,
				"type":        session.DeviceInfo.Type,
				"fingerprint": session.DeviceInfo.Fingerprint,
				"trusted":     session.DeviceInfo.Trusted,
			}
		}
		sanitizedSessions[i] = map[string]interface{}{
			"id":           session.ID,
			"created":      session.Created.Format(time.RFC3339),
			"last_active":  session.LastActive.Format(time.RFC3339),
			"expires_at":   session.ExpiresAt.Format(time.RFC3339),
			"mfa_verified": session.MFAVerified,
			"ip_address":   session.IPAddress,
			"user_agent":   session.UserAgent,
			"device_info":  deviceInfoMap,
		}
	}

	RespondJSON(w, r, http.StatusOK, map[string]interface{}{
		"sessions": sanitizedSessions,
	})
}

// GetSession handles GET /api/v1/iam/sessions/{id} - Get session details.
func (h *IAMHandler) GetSession(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	sessionID := chi.URLParam(r, "id")
	if sessionID == "" {
		RespondIAMError(w, r, http.StatusBadRequest,
			NewIAMAPIError(ErrBadRequest, "session ID is required"))
		return
	}

	// Identity comes exclusively from the authenticated Subject injected by
	// the authz middleware chain.
	subject, callerID, ok := h.server.requireTenantUserSubject(w, r)
	if !ok {
		return
	}

	lister, ok := h.sessionLister(w, r)
	if !ok {
		return
	}
	// The lister refuses a session of another account or tenant. It only
	// reads: an expired record stays where it is.
	session, err := lister.GetSession(ctx, subject.TenantID, callerID, sessionID)
	if err != nil {
		h.respondSessionListError(w, r, err)
		return
	}

	// Build device info map
	var deviceInfoMap map[string]interface{}
	if session.DeviceInfo != nil {
		deviceInfoMap = map[string]interface{}{
			"id":          session.DeviceInfo.ID,
			"name":        session.DeviceInfo.Name,
			"type":        session.DeviceInfo.Type,
			"fingerprint": session.DeviceInfo.Fingerprint,
			"trusted":     session.DeviceInfo.Trusted,
		}
	}

	// Sanitize session
	sanitizedSession := map[string]interface{}{
		"id":           session.ID,
		"created":      session.Created.Format(time.RFC3339),
		"last_active":  session.LastActive.Format(time.RFC3339),
		"expires_at":   session.ExpiresAt.Format(time.RFC3339),
		"mfa_verified": session.MFAVerified,
		"ip_address":   session.IPAddress,
		"user_agent":   session.UserAgent,
		"device_info":  deviceInfoMap,
	}

	RespondJSON(w, r, http.StatusOK, sanitizedSession)
}

// RevokeSession handles DELETE /api/v1/iam/sessions/{id} - Revoke specific session.
func (h *IAMHandler) RevokeSession(w http.ResponseWriter, r *http.Request) {
	sessionID := chi.URLParam(r, "id")
	if sessionID == "" {
		RespondIAMError(w, r, http.StatusBadRequest,
			NewIAMAPIError(ErrBadRequest, "session ID is required"))
		return
	}

	// Identity comes exclusively from the authenticated Subject injected by
	// the authz middleware chain.
	subject, callerID, ok := h.server.requireTenantUserSubject(w, r)
	if !ok {
		return
	}

	ender, ok := h.sessionEnder(w, r)
	if !ok {
		return
	}
	// The ender refuses a session of another account or tenant, and ends a
	// session without a record by the id its tokens carry.
	if err := ender.EndSession(r.Context(), subject.TenantID, callerID, sessionID); err != nil {
		h.respondSessionEndError(w, r, err)
		return
	}

	RespondNoContent(w, r)
}

// sessionEnder returns what ends the caller's sessions: their session
// records through the session manager and every access and refresh token
// minted for them through the OIDC provider. It writes the error response
// and returns false when either is unavailable: a session verb that cannot
// end a session's tokens must not report success.
func (h *IAMHandler) sessionEnder(w http.ResponseWriter, r *http.Request) (*iam.SessionEnder, bool) {
	mgr, provider, ok := h.sessionStores(w, r, "credential revocation not available")
	if !ok {
		return nil, false
	}
	return iam.NewSessionEnder(provider, iam.SessionManagerRecords(mgr)), true
}

// sessionLister returns what reads the caller's sessions: the records of the
// session manager, and the logins the OIDC provider's tokens tell of. It writes
// the error response and returns false when either is unavailable: a list
// without the logins would be short.
func (h *IAMHandler) sessionLister(w http.ResponseWriter, r *http.Request) (*iam.SessionLister, bool) {
	mgr, provider, ok := h.sessionStores(w, r, sessionListingUnavailable)
	if !ok {
		return nil, false
	}
	return iam.NewSessionLister(provider, iam.SessionManagerListRecords(mgr)), true
}

// sessionListingUnavailable is the 503 text of the session reads.
const sessionListingUnavailable = "session listing not available"

// respondSessionListError answers an error of the session lister.
func (h *IAMHandler) respondSessionListError(w http.ResponseWriter, r *http.Request, err error) {
	var (
		input       *iam.SessionListInputError
		refused     *iam.SessionEndRefusedError
		unavailable *iam.SessionListUnavailableError
	)
	switch {
	case errors.As(err, &input):
		RespondIAMError(w, r, http.StatusBadRequest,
			NewIAMAPIError(ErrBadRequest, input.Field+" is required"))
	case errors.As(err, &refused):
		RespondIAMError(w, r, http.StatusForbidden,
			NewIAMAPIError(ErrForbidden, "access denied"))
	case errors.As(err, &unavailable):
		RespondIAMError(w, r, http.StatusServiceUnavailable,
			NewIAMAPIError(ErrTemporarilyUnavailable, sessionListingUnavailable))
	default:
		h.server.handleServiceError(w, r, err)
	}
}

// sessionStores returns the session manager and the OIDC provider. It writes
// the error response and returns false when either is missing; noProvider is
// the 503 text for a missing provider.
func (h *IAMHandler) sessionStores(w http.ResponseWriter, r *http.Request, noProvider string) (SessionManager, *iam.OIDCProvider, bool) {
	ctx := r.Context()
	sessionMgr, ok := h.server.service.(interface {
		GetSessionManager(ctx context.Context) (SessionManager, error)
	})
	if !ok {
		RespondIAMError(w, r, http.StatusInternalServerError,
			NewIAMAPIError(ErrInternalError, "session manager not available"))
		return nil, nil, false
	}
	mgr, err := sessionMgr.GetSessionManager(ctx)
	if err != nil {
		h.server.handleServiceError(w, r, err)
		return nil, nil, false
	}
	if mgr == nil {
		RespondIAMError(w, r, http.StatusInternalServerError,
			NewIAMAPIError(ErrInternalError, "session manager not initialized"))
		return nil, nil, false
	}

	oidcProvider, ok := h.server.service.(interface {
		GetOIDCProvider(ctx context.Context) (*iam.OIDCProvider, error)
	})
	if !ok {
		RespondIAMError(w, r, http.StatusServiceUnavailable,
			NewIAMAPIError(ErrTemporarilyUnavailable, noProvider))
		return nil, nil, false
	}
	provider, err := oidcProvider.GetOIDCProvider(ctx)
	if err != nil || provider == nil {
		RespondIAMError(w, r, http.StatusServiceUnavailable,
			NewIAMAPIError(ErrTemporarilyUnavailable, noProvider))
		return nil, nil, false
	}
	return mgr, provider, true
}

// respondSessionEndError answers an error of the session ender. The cause
// goes to the log; the client gets a fixed text.
func (h *IAMHandler) respondSessionEndError(w http.ResponseWriter, r *http.Request, err error) {
	var (
		input       *iam.SessionEndInputError
		refused     *iam.SessionEndRefusedError
		notFound    *iam.SessionEndNotFoundError
		unavailable *iam.SessionEndUnavailableError
		ambiguous   *iam.SessionEndAmbiguousError
	)
	switch {
	case errors.As(err, &input):
		RespondIAMError(w, r, http.StatusBadRequest,
			NewIAMAPIError(ErrBadRequest, input.Field+" is required"))
	case errors.As(err, &refused):
		RespondIAMError(w, r, http.StatusForbidden,
			NewIAMAPIError(ErrForbidden, "access denied"))
	case errors.As(err, &notFound):
		RespondIAMError(w, r, http.StatusNotFound,
			NewIAMAPIError(ErrNotFound, "session not found"))
	case errors.As(err, &unavailable):
		RespondIAMError(w, r, http.StatusServiceUnavailable,
			NewIAMAPIError(ErrTemporarilyUnavailable, "credential revocation not available"))
	case errors.As(err, &ambiguous):
		RespondIAMError(w, r, http.StatusConflict,
			NewIAMAPIError(ErrConflict, "the session cannot be told apart from another login; ending all sessions ends it"))
	default:
		h.server.logger.WithError(err).Error("iam.sessions: failed to end session")
		RespondIAMError(w, r, http.StatusInternalServerError,
			NewIAMAPIError(ErrInternalError, "failed to end session"))
	}
}

// RevokeAllSessions handles DELETE /api/v1/iam/sessions - Revoke all of the
// authenticated caller's sessions (logout everywhere).
//
// It ends the caller's access and refresh tokens in its tenant and then its
// session records; with ?except= it ends every session but the kept one. It
// refuses (503) when it cannot end tokens, and a token that could not be
// ended (500) leaves the session records in place.
func (h *IAMHandler) RevokeAllSessions(w http.ResponseWriter, r *http.Request) {
	// Identity comes exclusively from the authenticated Subject injected by
	// the authz middleware chain (injectPrincipal). The legacy
	// query-parameter identity fallback was an authentication bypass and has
	// been removed; explicit user_id / tenant_id parameters from direct HTTP
	// callers are validated against the principal instead. Cross-user
	// revocation is the admin surface: RevokeAllUserSessions. The Go SDK
	// REST transport routes its Session/RevokeAll verb here and always sends
	// both parameters, so a call that names another account is refused.
	subject, callerID, ok := h.server.requireTenantUserSubject(w, r)
	if !ok {
		return
	}
	if !sessionQueryMatches(w, r, subject, callerID) {
		return
	}

	// Check query parameter for "except" to keep current session
	exceptSessionID := r.URL.Query().Get("except")

	ender, ok := h.sessionEnder(w, r)
	if !ok {
		return
	}
	var err error
	if exceptSessionID != "" {
		// The ender refuses a kept session of another account or tenant.
		_, err = ender.EndOtherSessions(r.Context(), subject.TenantID, callerID, exceptSessionID)
	} else {
		_, err = ender.EndUserSessions(r.Context(), subject.TenantID, callerID)
	}
	if err != nil {
		h.respondSessionEndError(w, r, err)
		return
	}

	RespondNoContent(w, r)
}

// RevokeOtherSessions handles POST /api/v1/iam/sessions/revoke-others -
// Revoke all of the authenticated caller's sessions except the one named in
// the request body. The body may name the tenant too: one that is not the
// caller's is refused, because the caller's own sessions would be another
// answer than the one asked for.
func (h *IAMHandler) RevokeOtherSessions(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	// Identity comes exclusively from the authenticated Subject injected by
	// the authz middleware chain.
	subject, callerID, ok := h.server.requireTenantUserSubject(w, r)
	if !ok {
		return
	}

	// The session to keep comes from the request body. The former untyped
	// "session_id" context read had no producer anywhere in the transport
	// stack and was removed.
	body, err := io.ReadAll(r.Body)
	if err != nil {
		RespondIAMError(w, r, http.StatusBadRequest,
			NewIAMAPIError(ErrBadRequest, "failed to read request body"))
		return
	}
	defer r.Body.Close()

	var currentSessionID, tenantID string
	if len(body) > 0 {
		var req struct {
			KeepSessionID string `json:"keep_session_id,omitempty"`
			TenantID      string `json:"tenant_id,omitempty"`
		}

		if err := json.Unmarshal(body, &req); err == nil {
			currentSessionID = req.KeepSessionID
			tenantID = req.TenantID
		}
	}
	if tenantID != "" && tenantID != subject.TenantID {
		RespondIAMError(w, r, http.StatusForbidden,
			NewIAMAPIError(ErrForbidden, "tenant_id does not match authenticated tenant"))
		return
	}
	if currentSessionID == "" {
		RespondIAMError(w, r, http.StatusBadRequest,
			NewIAMAPIError(ErrBadRequest, "current session ID is required"))
		return
	}

	ender, ok := h.sessionEnder(w, r)
	if !ok {
		return
	}
	// The ender refuses a kept session of another account or tenant.
	if _, err := ender.EndOtherSessions(ctx, subject.TenantID, callerID, currentSessionID); err != nil {
		h.respondSessionEndError(w, r, err)
		return
	}

	RespondJSON(w, r, http.StatusOK, map[string]interface{}{
		"message":         "other sessions revoked successfully",
		"kept_session_id": currentSessionID,
	})
}
