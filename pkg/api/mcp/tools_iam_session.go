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
	"errors"
	"strconv"
	"time"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	api "github.com/jeremyhahn/go-quicbaas/pkg/api"
	"github.com/jeremyhahn/go-quicbaas/pkg/auth"
	qberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
)

// =============================================================================
// Session Manager Access
// =============================================================================

// sessionManagerAccessor provides access to the session manager from the QuicBaaS service.
type sessionManagerAccessor interface {
	GetSessionManager(ctx context.Context) (service.SessionManager, error)
}

// getSessionManager retrieves the session manager from the QuicBaaS service.
func (r *ToolRegistry) getSessionManager(ctx context.Context) (service.SessionManager, error) {
	accessor, ok := r.service.(sessionManagerAccessor)
	if !ok {
		return nil, api.NewServiceUnavailableError("session")
	}
	mgr, err := accessor.GetSessionManager(ctx)
	if err != nil {
		return nil, api.NewOperationFailedError("get session manager", err)
	}
	if mgr == nil {
		return nil, api.NewServiceUnavailableError("session")
	}
	return mgr, nil
}

// sessionSubject returns the authenticated caller a self-service session tool
// acts for. It fails closed when no authenticated subject is bound.
func sessionSubject(ctx context.Context, op string) (interfaces.Subject, error) {
	subject, ok := auth.SubjectFromContext(ctx)
	if !ok || !subject.Authenticated || subject.ID == "" {
		return subject, api.NewInsufficientPermissionsError(op)
	}
	return subject, nil
}

// callerAccount returns the caller's resolved account ID and tenant. The
// account is resolved through service.CallerAccountResolver, never read from
// subject.ID: that is the login name, and a username may be all digits.
func (r *ToolRegistry) callerAccount(ctx context.Context, op string) (uint64, string, error) {
	subject, err := sessionSubject(ctx, op)
	if err != nil {
		return 0, "", err
	}
	// A service token names no account, whatever user its subject names.
	if auth.IsUnboundTokenSubject(qrdbsdk.IdentityFromContext(ctx)) {
		return 0, "", api.NewInsufficientPermissionsError(op)
	}
	resolver, ok := r.service.(service.CallerAccountResolver)
	if !ok {
		return 0, "", api.NewServiceUnavailableError("session")
	}
	userID, err := resolver.ResolveCallerAccount(ctx, subject)
	if err != nil {
		if service.IsCallerAccountRefused(err) {
			return 0, "", api.NewInsufficientPermissionsError(op)
		}
		return 0, "", err
	}
	return userID, subject.TenantID, nil
}

// sessionOwner resolves the user and tenant a list or revoke-all call acts
// on: always the caller's resolved account. A user_id or tenant_id naming
// anyone else is refused, never honoured.
func (r *ToolRegistry) sessionOwner(ctx context.Context, args map[string]interface{}, op string) (uint64, string, error) {
	userID, tenantID, err := r.callerAccount(ctx, op)
	if err != nil {
		return 0, "", err
	}
	if _, named := args["user_id"]; named && getString(args, "user_id") != strconv.FormatUint(userID, 10) {
		return 0, "", api.NewInsufficientPermissionsError(op)
	}
	if argTenant := getString(args, "tenant_id"); argTenant != "" && argTenant != tenantID {
		return 0, "", api.NewInsufficientPermissionsError(op)
	}
	return userID, tenantID, nil
}

// callerSession loads sessionID and refuses it unless the caller's resolved
// account owns it, as the embedded transport's requireSessionOwner does. The
// caller's own expired session answers iam.ErrSessionExpired. The order and
// the answers are those of the REST GetSession handler.
func (r *ToolRegistry) callerSession(ctx context.Context, sessionMgr service.SessionManager, sessionID, op string) (*iam.SessionExt, error) {
	userID, tenantID, err := r.callerAccount(ctx, op)
	if err != nil {
		return nil, err
	}
	// Lookup only reads. Get also deletes an expired record, and at this
	// point nobody has checked whose record it is.
	session, err := sessionMgr.Lookup(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	if !session.OwnedBy(strconv.FormatUint(userID, 10), tenantID) {
		return nil, api.NewInsufficientPermissionsError(op)
	}
	if session.IsExpired() {
		return nil, iam.ErrSessionExpired
	}
	return session, nil
}

// =============================================================================
// Session Tools Registration
// =============================================================================

func (r *ToolRegistry) registerSessionTools() {
	r.addTool(ToolDefinition{
		Name:        "quicbaas_iam_session_get",
		Description: "Retrieve one of the authenticated caller's own sessions by ID",
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"session_id": map[string]interface{}{
					"type":        "string",
					"description": "Session ID to retrieve",
				},
			},
			"required": []string{"session_id"},
		},
	})

	r.addTool(ToolDefinition{
		Name:        "quicbaas_iam_session_list",
		Description: "List the authenticated caller's own sessions",
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"tenant_id": map[string]interface{}{
					"type":        "string",
					"description": "Optional; must be the caller's own tenant ID",
				},
				"user_id": map[string]interface{}{
					"type":        "string",
					"description": "Optional; must be the caller's own user ID",
				},
			},
		},
	})

	r.addTool(ToolDefinition{
		Name:        "quicbaas_iam_session_revoke",
		Description: "Revoke one of the authenticated caller's own sessions",
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"session_id": map[string]interface{}{
					"type":        "string",
					"description": "Session ID to revoke",
				},
			},
			"required": []string{"session_id"},
		},
	})

	r.addTool(ToolDefinition{
		Name:        "quicbaas_iam_session_revoke_all",
		Description: "Revoke all of the authenticated caller's own sessions",
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"tenant_id": map[string]interface{}{
					"type":        "string",
					"description": "Optional; must be the caller's own tenant ID",
				},
				"user_id": map[string]interface{}{
					"type":        "string",
					"description": "Optional; must be the caller's own user ID",
				},
			},
		},
	})

	r.addTool(ToolDefinition{
		Name:        "quicbaas_iam_session_revoke_others",
		Description: "Revoke all sessions except the specified one",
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
				"keep_session_id": map[string]interface{}{
					"type":        "string",
					"description": "Session ID to keep active",
				},
			},
			"required": []string{"keep_session_id"},
		},
	})

	r.addTool(ToolDefinition{
		Name:        "quicbaas_iam_session_touch",
		Description: "Update the last active timestamp for a session",
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"session_id": map[string]interface{}{
					"type":        "string",
					"description": "Session ID to touch",
				},
			},
			"required": []string{"session_id"},
		},
	})
}

// =============================================================================
// Session Execution Handlers
// =============================================================================

func (r *ToolRegistry) executeIAMSessionGet(ctx context.Context, args map[string]interface{}) (interface{}, error) {
	const op = "mcp.iam.session.get"
	userID, tenantID, err := r.callerAccount(ctx, op)
	if err != nil {
		return nil, err
	}
	lister, err := r.sessionLister(ctx)
	if err != nil {
		return nil, err
	}
	// The lister refuses a session of another account or tenant. It only
	// reads: an expired record stays where it is.
	sessionID := getString(args, "session_id")
	session, err := lister.GetSession(ctx, tenantID, userID, sessionID)
	if err != nil {
		return nil, r.sessionListError(err, op, sessionID)
	}
	return marshalResult(session.View())
}

func (r *ToolRegistry) executeIAMSessionList(ctx context.Context, args map[string]interface{}) (interface{}, error) {
	const op = "mcp.iam.session.list"
	userID, tenantID, err := r.sessionOwner(ctx, args, op)
	if err != nil {
		return nil, err
	}
	lister, err := r.sessionLister(ctx)
	if err != nil {
		return nil, err
	}

	sessions, err := lister.ListSessions(ctx, tenantID, userID)
	if err != nil {
		return nil, r.sessionListError(err, op, "")
	}
	views := make([]*iam.SessionView, 0, len(sessions))
	for _, s := range sessions {
		if s != nil {
			views = append(views, s.View())
		}
	}
	return marshalResult(map[string]interface{}{
		"sessions":  views,
		"timestamp": time.Now(),
	})
}

func (r *ToolRegistry) executeIAMSessionRevoke(ctx context.Context, args map[string]interface{}) (interface{}, error) {
	const op = "mcp.iam.session.revoke"
	// The caller is resolved before the session manager is asked: a refused
	// caller must not be able to end a session it was never allowed to see.
	userID, tenantID, err := r.callerAccount(ctx, op)
	if err != nil {
		return nil, err
	}
	sessionID := getString(args, "session_id")
	ender, err := r.sessionEnder(ctx)
	if err != nil {
		return nil, err
	}
	if err := ender.EndSession(ctx, tenantID, userID, sessionID); err != nil {
		return nil, r.sessionEndError(err, op, sessionID)
	}
	return marshalResult(map[string]interface{}{
		"revoked":   true,
		"timestamp": time.Now(),
	})
}

func (r *ToolRegistry) executeIAMSessionRevokeAll(ctx context.Context, args map[string]interface{}) (interface{}, error) {
	const op = "mcp.iam.session.revoke_all"
	userID, tenantID, err := r.sessionOwner(ctx, args, op)
	if err != nil {
		return nil, err
	}
	ender, err := r.sessionEnder(ctx)
	if err != nil {
		return nil, err
	}
	if _, err := ender.EndUserSessions(ctx, tenantID, userID); err != nil {
		return nil, r.sessionEndError(err, op, "")
	}
	return marshalResult(map[string]interface{}{
		"revoked":   true,
		"timestamp": time.Now(),
	})
}

func (r *ToolRegistry) executeIAMSessionRevokeOthers(ctx context.Context, args map[string]interface{}) (interface{}, error) {
	const op = "mcp.iam.session.revoke_others"
	userID, tenantID, err := r.sessionOwner(ctx, args, op)
	if err != nil {
		return nil, err
	}
	keepID := getString(args, "keep_session_id")
	ender, err := r.sessionEnder(ctx)
	if err != nil {
		return nil, err
	}
	if _, err := ender.EndOtherSessions(ctx, tenantID, userID, keepID); err != nil {
		return nil, r.sessionEndError(err, op, keepID)
	}
	return marshalResult(map[string]interface{}{
		"revoked":   true,
		"timestamp": time.Now(),
	})
}

// oidcProviderAccessor provides the OIDC provider that issued the caller's
// tokens.
type oidcProviderAccessor interface {
	GetOIDCProvider(ctx context.Context) (*iam.OIDCProvider, error)
}

// sessionEnder builds the iam.SessionEnder over the OIDC provider and the
// session manager's records. Without either, no session can be ended with
// its tokens, so the session service is unavailable.
func (r *ToolRegistry) sessionEnder(ctx context.Context) (*iam.SessionEnder, error) {
	mgr, provider, err := r.sessionStores(ctx)
	if err != nil {
		return nil, err
	}
	return iam.NewSessionEnder(provider, iam.SessionManagerRecords(mgr)), nil
}

// sessionLister builds the iam.SessionLister over the same two stores. Without
// either, a list would be short, so the session service is unavailable.
func (r *ToolRegistry) sessionLister(ctx context.Context) (*iam.SessionLister, error) {
	mgr, provider, err := r.sessionStores(ctx)
	if err != nil {
		return nil, err
	}
	return iam.NewSessionLister(provider, iam.SessionManagerListRecords(mgr)), nil
}

// sessionStores returns the session manager and the OIDC provider.
func (r *ToolRegistry) sessionStores(ctx context.Context) (service.SessionManager, *iam.OIDCProvider, error) {
	mgr, err := r.getSessionManager(ctx)
	if err != nil {
		return nil, nil, err
	}
	accessor, ok := r.service.(oidcProviderAccessor)
	if !ok {
		return nil, nil, api.NewServiceUnavailableError("session")
	}
	provider, err := accessor.GetOIDCProvider(ctx)
	if err != nil || provider == nil {
		return nil, nil, api.NewServiceUnavailableError("session")
	}
	return mgr, provider, nil
}

// sessionListError maps an error of the iam.SessionLister to the error of a
// tool. An expired session keeps its error, so that a caller can test for
// iam.ErrSessionExpired; the cause of a failure is logged, never returned.
func (r *ToolRegistry) sessionListError(err error, op, sessionID string) error {
	var inputErr *iam.SessionListInputError
	var refusedErr *iam.SessionEndRefusedError
	var notFoundErr *iam.SessionEndNotFoundError
	var unavailableErr *iam.SessionListUnavailableError
	switch {
	case errors.As(err, &inputErr):
		return api.NewRequiredFieldError(inputErr.Field)
	case errors.As(err, &refusedErr):
		return api.NewInsufficientPermissionsError(op)
	case errors.As(err, &notFoundErr):
		return api.NewNotFoundError("session", sessionID)
	case errors.As(err, &unavailableErr):
		return api.NewServiceUnavailableError("session")
	case iam.IsSessionExpired(err):
		return err
	}
	r.logger.WithFields(map[string]interface{}{
		"op":    op,
		"error": err.Error(),
	}).Error("failed to read sessions")
	return &qberrors.QBError{Code: qberrors.ErrInternal, Op: op, Err: &sessionReadFailedError{}}
}

// sessionReadFailedError is the error a client is given when reading sessions
// failed for a reason of the server. Its text is fixed: the cause is logged,
// never returned.
type sessionReadFailedError struct{}

func (e *sessionReadFailedError) Error() string {
	return "failed to read sessions"
}

// sessionEndFailedError is the error a client is given when ending a session
// failed for a reason of the server. Its text is fixed: the cause is logged,
// never returned.
type sessionEndFailedError struct{}

func (e *sessionEndFailedError) Error() string {
	return "failed to end session"
}

// sessionEndError maps an error of the iam.SessionEnder to the error of a
// tool. A missing input names its argument (session_id, keep_session_id).
func (r *ToolRegistry) sessionEndError(err error, op, sessionID string) error {
	var inputErr *iam.SessionEndInputError
	var refusedErr *iam.SessionEndRefusedError
	var notFoundErr *iam.SessionEndNotFoundError
	var unavailableErr *iam.SessionEndUnavailableError
	var ambiguousErr *iam.SessionEndAmbiguousError
	switch {
	case errors.As(err, &inputErr):
		return api.NewRequiredFieldError(inputErr.Field)
	case errors.As(err, &refusedErr):
		return api.NewInsufficientPermissionsError(op)
	case errors.As(err, &notFoundErr):
		return api.NewNotFoundError("session", sessionID)
	case errors.As(err, &unavailableErr):
		return api.NewServiceUnavailableError("session")
	case errors.As(err, &ambiguousErr):
		return qberrors.New(qberrors.ErrConflict, op,
			"the session cannot be told apart from another login; ending all sessions ends it")
	}
	r.logger.WithFields(map[string]interface{}{
		"op":    op,
		"error": err.Error(),
	}).Error("failed to end session")
	return &qberrors.QBError{Code: qberrors.ErrInternal, Op: op, Err: &sessionEndFailedError{}}
}

func (r *ToolRegistry) executeIAMSessionTouch(ctx context.Context, args map[string]interface{}) (interface{}, error) {
	sessionID := getString(args, "session_id")
	if sessionID == "" {
		return nil, api.NewRequiredFieldError("session_id")
	}

	sessionMgr, err := r.getSessionManager(ctx)
	if err != nil {
		return nil, err
	}

	// Ownership is checked before the touch, as for get and revoke: a caller
	// must not keep alive a session it was never allowed to see.
	session, err := r.callerSession(ctx, sessionMgr, sessionID, "mcp.iam.session.touch")
	if err != nil {
		return nil, err
	}

	// UpdateActivity stamps server time; it refuses and removes the caller's
	// session when it expired since the check, and its error is returned
	// unchanged.
	if err := sessionMgr.UpdateActivity(ctx, session.ID); err != nil {
		return nil, err
	}

	return marshalResult(map[string]interface{}{
		"touched":   true,
		"timestamp": time.Now(),
	})
}
