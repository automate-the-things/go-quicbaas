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

package embedded

import (
	"context"
	"errors"
	"strconv"

	iamsdk "github.com/jeremyhahn/go-quicbaas/sdk/go/client/iam"
	sdkerrors "github.com/jeremyhahn/go-quicbaas/sdk/go/errors"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/auth"
	pkgerrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
)

// Session handlers (quicbaas.IAM.Session/*).
//
// The gRPC and REST transports have carried the Session service since it
// shipped; the embedded transport did not, which left an in-process host —
// the deployment shape a platform product runs — unable to list or revoke a
// user's sessions at all. These handlers close that gap against the same
// service.SessionManager the REST handlers use.
//
// The session surface is SELF-SCOPED: over REST every operation is bound to
// the authenticated Subject, and naming another user's session answers 403
// (see pkg/api/rest/iam_sessions.go). These handlers apply the same rule
// whenever the request context carries a caller, so putting the SDK behind an
// authenticated surface does not turn the embedded transport into a way to
// read or revoke a third party's sessions. The caller is the context's go-qrdb
// identity or its Subject; see sessionCaller. A context with neither is the
// host process calling its own service before any transport has run — the
// pre-existing contract for every embedded IAM handler. It may read and touch
// any session, and it may end none: the verbs that end one refuse a call
// without a caller; see endingSessionCaller.
//
// Every verb resolves the caller to its account through the service. The verbs
// that end a session (Revoke, RevokeAll, RevokeOthers and the quicbaas.Auth
// pair) end it with its access and refresh tokens; see sessionEnderFor. The
// verbs that read one (List, Get and the quicbaas.Auth pair) show the logins
// too, which keep no record; see sessionListerFor.
//
// An error of a store, of the account resolver or of a record lookup leaves a
// verb through sessionError, whose text names no store operation, no record or
// token id and no backend message.

const sessionServiceName = "quicbaas.IAM.Session"

// hiddenSessionCause is the cause of a session error. Its text says nothing of
// the original, which errors.Is and errors.As still reach.
type hiddenSessionCause struct{ err error }

func (e *hiddenSessionCause) Error() string { return "cause withheld" }

func (e *hiddenSessionCause) Unwrap() error { return e.err }

// sessionError turns an error of a session verb into the one its caller reads.
// This transport's own typed errors pass as they are. Each other known kind
// has its code and a fixed text, and any other error is CodeInternal. The
// original stays reachable as a hidden cause.
//
// A not-found or forbidden error of a store carries the same code as
// iam.ErrSessionNotFound and iam.ErrSessionExpired and so matches them with
// errors.Is. The session kinds are therefore recognised by the errors inside
// them.
func sessionError(err error, serviceName, method string) error {
	if err == nil {
		return nil
	}
	switch err.(type) {
	case *PermissionDeniedError, *ServiceNotConfiguredError:
		return err
	}
	code, message := sessionErrorKind(err)
	return sdkerrors.Wrap(&hiddenSessionCause{err: err}, code, serviceName+"/"+method, message)
}

// sessionErrorKind returns the code and the fixed text of err.
func sessionErrorKind(err error) (sdkerrors.ErrorCode, string) {
	var (
		ambiguous *iam.SessionEndAmbiguousError
		notFound  *iam.SessionEndNotFoundError
		endInput  *iam.SessionEndInputError
		listInput *iam.SessionListInputError
		invalid   *iam.IAMContextError
		coded     *pkgerrors.QBError
	)
	hasCode := errors.As(err, &coded)
	switch {
	case errors.As(err, &ambiguous):
		return sdkerrors.CodeConflict,
			"the session cannot be told apart from another login; ending all sessions ends it"
	case errors.As(err, &notFound), errors.Is(err, iam.ErrSessionNotFound.Err):
		return sdkerrors.CodeNotFound, "session not found"
	case iam.IsSessionExpired(err):
		return sdkerrors.CodeForbidden, "session expired"
	case errors.As(err, &endInput):
		return sdkerrors.CodeInternal, endInput.Error()
	case errors.As(err, &listInput):
		return sdkerrors.CodeInternal, listInput.Error()
	case errors.Is(err, context.Canceled), hasCode && coded.Code == pkgerrors.ErrCanceled:
		return sdkerrors.CodeCanceled, "the request was canceled"
	case errors.Is(err, context.DeadlineExceeded), hasCode && coded.Code == pkgerrors.ErrDeadlineExceeded:
		return sdkerrors.CodeTimeout, "the request ran out of time"
	case hasCode && coded.Code == iam.ErrSessionInvalid.Code && errors.As(coded.Err, &invalid):
		return serviceErrorCode(coded), "the session request is not valid"
	}
	return sdkerrors.CodeInternal, "the session request failed"
}

type sessionManagerProvider interface {
	GetSessionManager(ctx context.Context) (service.SessionManager, error)
}

// sessionManagerFor resolves the session manager through the same structural
// type assertion the rest of the embedded IAM dispatch uses, so callers never
// depend on the concrete service implementation.
func sessionManagerFor(ctx context.Context, svc service.QuicBaaS, serviceName, method string) (service.SessionManager, error) {
	p, ok := svc.(sessionManagerProvider)
	if !ok {
		return nil, NewServiceNotConfiguredError("IAM.Session")
	}
	mgr, err := p.GetSessionManager(ctx)
	if err != nil {
		return nil, sessionError(err, serviceName, method)
	}
	if mgr == nil {
		return nil, NewServiceNotConfiguredError("IAM.Session")
	}
	return mgr, nil
}

// sessionCaller answers who calls a session verb: the account holder the
// context's go-qrdb identity names, otherwise the context's Subject, otherwise
// the host process (bound is false). Every session verb asks it, so a caller
// that carries only an identity is never taken for the host. An identity and a
// Subject that do not name the same tenant and ID are refused, as is a Subject
// that is not authenticated.
func sessionCaller(ctx context.Context, serviceName, method string) (caller interfaces.Subject, bound bool, err error) {
	subject, hasSubject := auth.SubjectFromContext(ctx)
	if identity := qrdbsdk.IdentityFromContext(ctx); identity != nil {
		caller = auth.SubjectFromIdentity(identity)
		if hasSubject && (subject.TenantID != caller.TenantID || subject.ID != caller.ID) {
			return interfaces.Subject{}, false, NewPermissionDeniedError(serviceName, method,
				"the identity and the subject name different callers")
		}
		return caller, true, nil
	}
	if !hasSubject {
		return interfaces.Subject{}, false, nil
	}
	if !subject.Authenticated {
		return interfaces.Subject{}, false, NewPermissionDeniedError(serviceName, method, "access denied")
	}
	return subject, true, nil
}

// sessionOwner is the account whose sessions an ending verb acts on.
type sessionOwner struct {
	userID   uint64
	tenantID string
}

// sessionEnderFor builds the iam.SessionEnder every ending verb goes through:
// a login keeps no session record and its tokens carry the session id, so
// deleting records alone would leave the tokens working. Without an OIDC
// provider no token can be ended, and the call is refused.
func sessionEnderFor(ctx context.Context, svc service.QuicBaaS, serviceName, method string) (*iam.SessionEnder, service.SessionManager, error) {
	mgr, provider, err := sessionStoresFor(ctx, svc, serviceName, method)
	if err != nil {
		return nil, nil, err
	}
	return iam.NewSessionEnder(provider, iam.SessionManagerRecords(mgr)), mgr, nil
}

// sessionListerFor builds the iam.SessionLister that the reading verbs use: the
// session records, and the logins, which keep none. Without an OIDC provider a
// list would be short, and the call is refused.
func sessionListerFor(ctx context.Context, svc service.QuicBaaS, serviceName, method string) (*iam.SessionLister, service.SessionManager, error) {
	mgr, provider, err := sessionStoresFor(ctx, svc, serviceName, method)
	if err != nil {
		return nil, nil, err
	}
	return iam.NewSessionLister(provider, iam.SessionManagerListRecords(mgr)), mgr, nil
}

func sessionStoresFor(ctx context.Context, svc service.QuicBaaS, serviceName, method string) (service.SessionManager, *iam.OIDCProvider, error) {
	mgr, err := sessionManagerFor(ctx, svc, serviceName, method)
	if err != nil {
		return nil, nil, err
	}
	provider, err := oidcProviderFor(ctx, svc)
	if err != nil {
		return nil, nil, sessionError(err, serviceName, method)
	}
	return mgr, provider, nil
}

// sessionListError maps an error of the iam.SessionLister to the transport's
// typed errors, and every other error with sessionError. A caller can still
// test for iam.ErrSessionNotFound.
func sessionListError(err error, serviceName, method string) error {
	var refused *iam.SessionEndRefusedError
	var unavailable *iam.SessionListUnavailableError
	switch {
	case errors.As(err, &refused):
		return NewPermissionDeniedError(serviceName, method, "access denied")
	case errors.As(err, &unavailable):
		return NewServiceNotConfiguredError("IAM.Session")
	}
	return sessionError(err, serviceName, method)
}

// subjectSessionOwner resolves the authenticated subject to its account
// through service.CallerAccountResolver. The account is never read from
// subject.ID: that may be a username, and a username may be all digits. A
// subject that is not authenticated is refused.
func subjectSessionOwner(ctx context.Context, svc service.QuicBaaS, subject interfaces.Subject, serviceName, method string) (sessionOwner, error) {
	if !subject.Authenticated {
		return sessionOwner{}, NewPermissionDeniedError(serviceName, method, "access denied")
	}
	// A service token names no account, whatever user its subject names.
	if auth.IsUnboundTokenSubject(qrdbsdk.IdentityFromContext(ctx)) {
		return sessionOwner{}, NewPermissionDeniedError(serviceName, method, "access denied")
	}
	resolver, ok := svc.(service.CallerAccountResolver)
	if !ok {
		return sessionOwner{}, NewServiceNotConfiguredError("IAM.Session")
	}
	userID, err := resolver.ResolveCallerAccount(ctx, subject)
	if err != nil {
		if service.IsCallerAccountRefused(err) {
			return sessionOwner{}, NewPermissionDeniedError(serviceName, method, "access denied")
		}
		return sessionOwner{}, sessionError(err, serviceName, method)
	}
	return sessionOwner{userID: userID, tenantID: subject.TenantID}, nil
}

// callerSessionOwner returns the caller's account. bound is false for the host
// process, which has none.
func callerSessionOwner(ctx context.Context, svc service.QuicBaaS, serviceName, method string) (owner sessionOwner, bound bool, err error) {
	subject, bound, err := sessionCaller(ctx, serviceName, method)
	if err != nil || !bound {
		return sessionOwner{}, false, err
	}
	owner, err = subjectSessionOwner(ctx, svc, subject, serviceName, method)
	return owner, err == nil, err
}

// requireOwnSession refuses a caller whose account does not own the session.
// It reads the record with Lookup, so a refused call leaves an expired record
// where it is. The host process passes.
func requireOwnSession(ctx context.Context, svc service.QuicBaaS, mgr service.SessionManager, sessionID, serviceName, method string) error {
	owner, bound, err := callerSessionOwner(ctx, svc, serviceName, method)
	if err != nil || !bound {
		return err
	}
	record, err := mgr.Lookup(ctx, sessionID)
	if err != nil {
		return sessionError(err, serviceName, method)
	}
	if record.UserID != owner.userID || record.TenantID != owner.tenantID {
		return NewPermissionDeniedError(serviceName, method, "access denied")
	}
	return nil
}

// endingSessionCaller returns the caller of a verb that ends sessions. A call
// without one is refused: nobody then answers for the sign-out, and the account
// it would sign out is only the one that the request or a record names.
func endingSessionCaller(ctx context.Context, serviceName, method string) (interfaces.Subject, error) {
	subject, bound, err := sessionCaller(ctx, serviceName, method)
	if err != nil {
		return interfaces.Subject{}, err
	}
	if !bound {
		return interfaces.Subject{}, NewPermissionDeniedError(serviceName, method, "no authenticated subject")
	}
	return subject, nil
}

// namedSessionOwner returns the account a named session is read for: the
// caller's, which the lister then requires to own the session. The host process
// has none, so the owner is read from the session's record, with Lookup:
// SessionManager.Get deletes an expired record.
func namedSessionOwner(ctx context.Context, svc service.QuicBaaS, mgr service.SessionManager, sessionID, serviceName, method string) (sessionOwner, error) {
	owner, bound, err := callerSessionOwner(ctx, svc, serviceName, method)
	if err != nil || bound {
		return owner, err
	}
	record, err := mgr.Lookup(ctx, sessionID)
	if err != nil {
		return sessionOwner{}, sessionError(err, serviceName, method)
	}
	return sessionOwner{userID: record.UserID, tenantID: record.TenantID}, nil
}

// endOneSession ends the caller's named session with its access and refresh
// tokens. The ender requires the caller's account to own the session.
func endOneSession(ctx context.Context, svc service.QuicBaaS, sessionID, serviceName, method string) error {
	subject, err := endingSessionCaller(ctx, serviceName, method)
	if err != nil {
		return err
	}
	ender, _, err := sessionEnderFor(ctx, svc, serviceName, method)
	if err != nil {
		return err
	}
	owner, err := subjectSessionOwner(ctx, svc, subject, serviceName, method)
	if err != nil {
		return err
	}
	return sessionEndError(ender.EndSession(ctx, owner.tenantID, owner.userID, sessionID), serviceName, method)
}

// sessionEndError maps an error of the iam.SessionEnder to the transport's
// typed errors, and every other error with sessionError. An ambiguous session
// is a conflict that still unwraps to its *iam.SessionEndAmbiguousError, and a
// caller can still test for iam.ErrSessionNotFound.
func sessionEndError(err error, serviceName, method string) error {
	var refused *iam.SessionEndRefusedError
	var unavailable *iam.SessionEndUnavailableError
	switch {
	case errors.As(err, &refused):
		return NewPermissionDeniedError(serviceName, method, "access denied")
	case errors.As(err, &unavailable):
		return NewServiceNotConfiguredError("IAM.Session")
	}
	return sessionError(err, serviceName, method)
}

// handleIAMSessionGet reads one session. The host process has no account, so it
// reads a session by its record; see namedSessionOwner.
func handleIAMSessionGet(ctx context.Context, svc service.QuicBaaS, req interface{}) (interface{}, error) {
	lister, mgr, err := sessionListerFor(ctx, svc, sessionServiceName, "Get")
	if err != nil {
		return nil, err
	}
	id, ok := iamRequestField(req, "SessionID")
	if !ok {
		return nil, NewInvalidRequestTypeError("quicbaas.IAM.Session", "Get",
			"struct with SessionID field", typeNameOf(req))
	}
	owner, err := namedSessionOwner(ctx, svc, mgr, id, sessionServiceName, "Get")
	if err != nil {
		return nil, err
	}
	s, err := lister.GetSession(ctx, owner.tenantID, owner.userID, id)
	if err != nil {
		return nil, sessionListError(err, sessionServiceName, "Get")
	}
	return sessionToSDK(s), nil
}

func handleIAMSessionList(ctx context.Context, svc service.QuicBaaS, req interface{}) (interface{}, error) {
	lister, _, err := sessionListerFor(ctx, svc, sessionServiceName, "List")
	if err != nil {
		return nil, err
	}
	r, ok := iamRequestPayload[iamsdk.ListSessionsRequest](req, "Request")
	if !ok {
		return nil, NewInvalidRequestTypeError("quicbaas.IAM.Session", "List",
			"*iam.ListSessionsRequest", typeNameOf(req))
	}

	owner, err := requestedSessionOwner(ctx, svc, r.UserID, r.TenantID, "List")
	if err != nil {
		return nil, err
	}
	if r.Limit < 0 {
		return nil, sdkerrors.NewInvalidInput(sessionServiceName+"/List", "limit must not be negative")
	}
	if r.Offset < 0 {
		return nil, sdkerrors.NewInvalidInput(sessionServiceName+"/List", "offset must not be negative")
	}

	// The lister returns active sessions only, so IncludeExpired cannot widen
	// the result here any more than it can over REST or gRPC.
	sessions, err := lister.ListSessions(ctx, owner.tenantID, owner.userID)
	if err != nil {
		return nil, sessionListError(err, sessionServiceName, "List")
	}

	out := make([]iamsdk.Session, 0, len(sessions))
	for _, s := range sessions {
		if s == nil {
			continue
		}
		out = append(out, *sessionToSDK(s))
	}

	total := len(out)
	out = applySessionWindow(out, r.Offset, r.Limit)

	return &iamsdk.ListSessionsResponse{
		Sessions:   out,
		TotalCount: total,
		HasMore:    r.Offset+len(out) < total,
	}, nil
}

// applySessionWindow applies the request's offset and limit to an already
// filtered session slice. An offset past the end yields an empty page rather
// than an error: paging off the end of a shrinking list is normal, not a
// client mistake.
func applySessionWindow(sessions []iamsdk.Session, offset, limit int) []iamsdk.Session {
	if offset > 0 {
		if offset >= len(sessions) {
			return []iamsdk.Session{}
		}
		sessions = sessions[offset:]
	}
	if limit > 0 && len(sessions) > limit {
		sessions = sessions[:limit]
	}
	return sessions
}

func handleIAMSessionRevoke(ctx context.Context, svc service.QuicBaaS, req interface{}) (interface{}, error) {
	id, ok := iamRequestField(req, "SessionID")
	if !ok {
		return nil, NewInvalidRequestTypeError(sessionServiceName, "Revoke",
			"struct with SessionID field", typeNameOf(req))
	}
	return nil, endOneSession(ctx, svc, id, sessionServiceName, "Revoke")
}

// handleIAMSessionTouch records activity on a session through
// SessionManager.UpdateActivity, which stamps server time: the client's
// Timestamp field is not carried. Touch is a void operation, so success
// returns nil.
func handleIAMSessionTouch(ctx context.Context, svc service.QuicBaaS, req interface{}) (interface{}, error) {
	id, ok := iamRequestField(req, "SessionID")
	if !ok {
		return nil, NewInvalidRequestTypeError("quicbaas.IAM.Session", "Touch",
			"struct with SessionID field", typeNameOf(req))
	}
	mgr, err := sessionManagerFor(ctx, svc, sessionServiceName, "Touch")
	if err != nil {
		return nil, err
	}
	if err := requireOwnSession(ctx, svc, mgr, id, sessionServiceName, "Touch"); err != nil {
		return nil, err
	}
	if err := mgr.UpdateActivity(ctx, id); err != nil {
		return nil, sessionError(err, sessionServiceName, "Touch")
	}
	return nil, nil
}

func handleIAMSessionRevokeAll(ctx context.Context, svc service.QuicBaaS, req interface{}) (interface{}, error) {
	tenantID, hasTenant := iamRequestField(req, "TenantID")
	userID, hasUser := iamRequestField(req, "UserID")
	if !hasTenant || !hasUser {
		return nil, NewInvalidRequestTypeError(sessionServiceName, "RevokeAll",
			"struct with TenantID and UserID fields", typeNameOf(req))
	}
	if _, err := endingSessionCaller(ctx, sessionServiceName, "RevokeAll"); err != nil {
		return nil, err
	}
	ender, _, err := sessionEnderFor(ctx, svc, sessionServiceName, "RevokeAll")
	if err != nil {
		return nil, err
	}
	owner, err := requestedSessionOwner(ctx, svc, userID, tenantID, "RevokeAll")
	if err != nil {
		return nil, err
	}
	_, err = ender.EndUserSessions(ctx, owner.tenantID, owner.userID)
	return nil, sessionEndError(err, sessionServiceName, "RevokeAll")
}

// requestedSessionOwner returns the account a verb over all sessions of an
// account acts on: the caller's own, or the one the host names, which only List
// lets through. A host that names no user or no tenant is refused by the
// lister. An explicit user or
// tenant that is not the caller's is refused, because substituting the caller's
// own would answer another question than the one asked. A user that parses as an
// account id is compared with the caller's account alone, because a subject may
// be the digits of another account's id; any other is compared with the subject.
func requestedSessionOwner(ctx context.Context, svc service.QuicBaaS, userID, tenantID, method string) (sessionOwner, error) {
	subject, bound, err := sessionCaller(ctx, sessionServiceName, method)
	if err != nil {
		return sessionOwner{}, err
	}
	if !bound {
		owner := sessionOwner{tenantID: tenantID}
		if userID == "" {
			return owner, nil
		}
		owner.userID, err = parseIAMUserID(sessionServiceName, method, userID)
		return owner, err
	}
	mismatch := NewPermissionDeniedError(sessionServiceName, method,
		"requested identity does not match the authenticated subject")
	if tenantID != "" && tenantID != subject.TenantID {
		return sessionOwner{}, mismatch
	}
	owner, err := subjectSessionOwner(ctx, svc, subject, sessionServiceName, method)
	if err != nil {
		return sessionOwner{}, err
	}
	if userID == "" {
		return owner, nil
	}
	matched := userID == subject.ID
	if accountID, err := strconv.ParseUint(userID, 10, 64); err == nil && accountID != 0 {
		matched = accountID == owner.userID
	}
	if !matched {
		return sessionOwner{}, mismatch
	}
	return owner, nil
}

func handleIAMSessionRevokeOthers(ctx context.Context, svc service.QuicBaaS, req interface{}) (interface{}, error) {
	keepID, ok := iamRequestField(req, "KeepSessionID")
	if !ok {
		return nil, NewInvalidRequestTypeError(sessionServiceName, "RevokeOthers",
			"struct with KeepSessionID field", typeNameOf(req))
	}
	// A request type without the field names no tenant, as an empty one does.
	tenantID, _ := iamRequestField(req, "TenantID")
	subject, err := endingSessionCaller(ctx, sessionServiceName, "RevokeOthers")
	if err != nil {
		return nil, err
	}
	if tenantID != "" && tenantID != subject.TenantID {
		return nil, NewPermissionDeniedError(sessionServiceName, "RevokeOthers",
			"requested identity does not match the authenticated subject")
	}
	ender, _, err := sessionEnderFor(ctx, svc, sessionServiceName, "RevokeOthers")
	if err != nil {
		return nil, err
	}
	owner, err := subjectSessionOwner(ctx, svc, subject, sessionServiceName, "RevokeOthers")
	if err != nil {
		return nil, err
	}
	_, err = ender.EndOtherSessions(ctx, owner.tenantID, owner.userID, keepID)
	return nil, sessionEndError(err, sessionServiceName, "RevokeOthers")
}

// sessionToSDK converts the domain session record to the SDK's session type.
// DeviceInfo collapses to its human-readable name because the SDK models it
// as a single display string.
func sessionToSDK(s *iam.SessionExt) *iamsdk.Session {
	if s == nil {
		return nil
	}
	out := &iamsdk.Session{
		ID:          s.ID,
		UserID:      strconv.FormatUint(s.UserID, 10),
		TenantID:    s.TenantID,
		CreatedAt:   s.Created,
		Created:     s.Created,
		LastActive:  s.LastActive,
		ExpiresAt:   s.ExpiresAt,
		MFAVerified: s.MFAVerified,
		IPAddress:   s.IPAddress,
		UserAgent:   s.UserAgent,
	}
	if s.DeviceInfo != nil {
		out.DeviceInfo = s.DeviceInfo.Name
	}
	if s.Metadata != nil {
		out.AuthMethod = s.Metadata["auth_method"]
	}
	return out
}
