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

package grpc

import (
	"context"
	"errors"
	"strconv"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	iampb "github.com/jeremyhahn/go-quicbaas/api/proto/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/auth"
	qberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/logger"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
)

// SessionServer implements the Session gRPC service.
//
// Every RPC acts only on the authenticated caller's own sessions, in the
// caller's own tenant, as the REST /api/v1/iam/sessions routes do: the
// session store keys a session by its ID alone, so the ownership check here
// is what keeps a caller who learns another user's session ID from reading
// or revoking it.
type SessionServer struct {
	iampb.UnimplementedSessionServiceServer
	sessionService SessionService
	callers        service.CallerAccountResolver
	ender          SessionEnder
	lister         SessionLister
	logger         *logger.Logger
}

// SessionEnder ends sessions of an account: every access and refresh token
// minted for them and their session records. *iam.SessionEnder implements it.
// It is the only path by which the session verbs end a session: a login keeps
// no session record, so deleting records alone leaves its tokens usable.
type SessionEnder interface {
	EndSession(ctx context.Context, tenantID string, uid uint64, sessionID string) error
	EndUserSessions(ctx context.Context, tenantID string, uid uint64) (int, error)
	EndOtherSessions(ctx context.Context, tenantID string, uid uint64, keepSessionID string) (int, error)
}

var _ SessionEnder = (*iam.SessionEnder)(nil)

// WithSessionEnder sets what ends the caller's sessions, and returns the
// server. Without one, the Revoke verbs refuse.
func (s *SessionServer) WithSessionEnder(e SessionEnder) *SessionServer {
	s.ender = e
	return s
}

// SessionLister reads the sessions of an account: its session records, and one
// entry for each login, which keeps none. *iam.SessionLister implements it.
type SessionLister interface {
	ListSessions(ctx context.Context, tenantID string, uid uint64) ([]*iam.SessionExt, error)
	GetSession(ctx context.Context, tenantID string, uid uint64, sessionID string) (*iam.SessionExt, error)
}

var _ SessionLister = (*iam.SessionLister)(nil)

// WithSessionLister sets what reads the caller's sessions, and returns the
// server. Without one, ListSessions and GetSession read the session service,
// which knows session records only.
func (s *SessionServer) WithSessionLister(l SessionLister) *SessionServer {
	s.lister = l
	return s
}

// sessionListError maps an error of the session lister to a gRPC status. The
// cause goes to the log; the client gets a fixed text. Only an absent or
// expired session is not found, so a client does not take an outage for a
// session that ended.
func (s *SessionServer) sessionListError(err error, logMsg, clientMsg string) error {
	var (
		input       *iam.SessionListInputError
		refused     *iam.SessionEndRefusedError
		notFound    *iam.SessionEndNotFoundError
		unavailable *iam.SessionListUnavailableError
	)
	switch {
	case errors.As(err, &input):
		return status.Error(codes.InvalidArgument, input.Field+" is required")
	case errors.As(err, &refused):
		return status.Error(codes.PermissionDenied, "access denied")
	case errors.As(err, &notFound), iam.IsSessionExpired(err):
		return status.Error(codes.NotFound, "session not found")
	case errors.As(err, &unavailable):
		return status.Error(codes.FailedPrecondition, "session listing is not available")
	}
	return s.hiddenCauseError(err, logMsg, clientMsg)
}

// sessionEndError maps an error of the session ender to a gRPC status. The
// cause goes to the log; the client gets a fixed text.
func (s *SessionServer) sessionEndError(err error, msg string) error {
	var (
		input       *iam.SessionEndInputError
		refused     *iam.SessionEndRefusedError
		notFound    *iam.SessionEndNotFoundError
		unavailable *iam.SessionEndUnavailableError
		ambiguous   *iam.SessionEndAmbiguousError
	)
	switch {
	case errors.As(err, &input):
		return status.Error(codes.InvalidArgument, input.Field+" is required")
	case errors.As(err, &refused):
		return status.Error(codes.PermissionDenied, "access denied")
	case errors.As(err, &notFound):
		return status.Error(codes.NotFound, "session not found")
	case errors.As(err, &unavailable):
		return status.Error(codes.FailedPrecondition, "session ending is not available")
	case errors.As(err, &ambiguous):
		return status.Error(codes.FailedPrecondition, "the session cannot be told apart from another login; ending all sessions ends it")
	}
	return s.hiddenCauseError(err, msg, "failed to end session")
}

// hiddenCauseError logs err under logMsg and answers clientMsg. A cause that
// carries a gRPC status keeps its code, never its text: the text names
// internals. A cause without one is Internal.
func (s *SessionServer) hiddenCauseError(err error, logMsg, clientMsg string) error {
	s.logger.WithError(err).Error(logMsg)
	code := codes.Internal
	// status.Error answers nil for OK, which would report a success.
	if st, ok := status.FromError(err); ok && st.Code() != codes.OK {
		code = st.Code()
	}
	return status.Error(code, clientMsg)
}

// SessionService defines the interface for session operations.
type SessionService interface {
	ListSessions(ctx context.Context, tenantID string, userID uint64, limit, offset int) ([]*iam.Session, int, error)
	GetSession(ctx context.Context, sessionID string) (*iam.Session, error)
}

// NewSessionServer creates a new Session gRPC server.
func NewSessionServer(sessionService SessionService, callers service.CallerAccountResolver, log *logger.Logger) *SessionServer {
	return &SessionServer{
		sessionService: sessionService,
		callers:        callers,
		logger:         log.WithField("component", "session-grpc-server"),
	}
}

// sessionCaller resolves the authenticated caller to its tenant and qrdb
// user id, the identity REST's session routes take from
// requireTenantUserSubject. A caller that is not a user account is refused.
func (s *SessionServer) sessionCaller(ctx context.Context) (string, uint64, error) {
	subject, ok := auth.SubjectFromContext(ctx)
	if !ok || !subject.Authenticated {
		return "", 0, status.Error(codes.Unauthenticated, "caller is not authenticated")
	}
	if qrdbsdk.IsSystemTenant(subject.TenantID) {
		return "", 0, status.Error(codes.InvalidArgument, "tenant_id is required: the caller carries no tenant binding")
	}
	// A service token names no account, whatever user its subject names.
	if auth.IsUnboundTokenSubject(qrdbsdk.IdentityFromContext(ctx)) {
		return "", 0, status.Error(codes.PermissionDenied, "caller is not a user")
	}
	if s.callers == nil {
		return "", 0, status.Error(codes.Internal, "caller account resolution not available")
	}
	userID, err := s.callers.ResolveCallerAccount(ctx, subject)
	if err != nil {
		if service.IsCallerAccountRefused(err) {
			return "", 0, status.Error(codes.PermissionDenied, "caller is not a user")
		}
		s.logger.WithError(err).Error("Failed to resolve the caller")
		code := status.Code(toProtoError(err))
		if code == codes.OK {
			code = codes.Internal
		}
		return "", 0, status.Error(code, "failed to resolve the caller")
	}
	return subject.TenantID, userID, nil
}

// callerSessionScope resolves the tenant and user a caller-scoped session verb
// (ListSessions, RevokeAllSessions) acts on. An omitted tenant_id is the
// caller's own tenant, so a client that knows only its credential can name its
// own sessions; a named tenant must be the caller's. The user is always the
// caller: user 0 never reaches the session service, where it would read as
// the whole tenant (#1842).
func (s *SessionServer) callerSessionScope(ctx context.Context, tenantID, requestedUser string) (string, uint64, error) {
	if tenantID != "" {
		if err := requireCallerTenant(ctx, "grpc.Session", tenantID); err != nil {
			return "", 0, err
		}
	}
	callerTenant, callerID, err := s.sessionCaller(ctx)
	if err != nil {
		return "", 0, err
	}
	if callerID == 0 {
		return "", 0, status.Error(codes.PermissionDenied, "caller is not a user")
	}
	if tenantID == "" {
		tenantID = callerTenant
	}
	userID, err := callerUserID(requestedUser, callerID)
	if err != nil {
		return "", 0, err
	}
	return tenantID, userID, nil
}

// ErrSessionScopeRequired is returned by a session service asked to list or
// revoke sessions with no tenant or with user 0. Neither is a wildcard: a
// session verb acts on one user's sessions in one tenant (#1842).
var ErrSessionScopeRequired = errors.New("session verbs need a tenant and a user: user 0 is not the whole tenant")

func requireSessionScope(tenantID string, userID uint64) error {
	if tenantID == "" || userID == 0 {
		return ErrSessionScopeRequired
	}
	return nil
}

// SessionPageError reports a negative limit or offset of a session list.
type SessionPageError struct {
	// Field is "limit" or "offset".
	Field string
}

func (e *SessionPageError) Error() string {
	return e.Field + " must not be negative"
}

func checkSessionPage(limit, offset int) error {
	if limit < 0 {
		return &SessionPageError{Field: "limit"}
	}
	if offset < 0 {
		return &SessionPageError{Field: "offset"}
	}
	return nil
}

// pageSessions returns the page of sessions that limit and offset name, and how
// many sessions there are. A limit of 0 is no limit, and an offset past the end
// gives an empty page.
func pageSessions[T any](sessions []T, limit, offset int) ([]T, int, error) {
	if err := checkSessionPage(limit, offset); err != nil {
		return nil, 0, err
	}
	total := len(sessions)
	if offset >= total {
		return []T{}, total, nil
	}
	sessions = sessions[offset:]
	if limit > 0 && len(sessions) > limit {
		sessions = sessions[:limit]
	}
	return sessions, total, nil
}

// callerUserID checks an optional user_id against the caller: it may name
// only the caller, and an empty one means the caller.
func callerUserID(requested string, callerID uint64) (uint64, error) {
	userID, err := parseOptionalUserID("user_id", requested)
	if err != nil {
		return 0, err
	}
	if userID != 0 && userID != callerID {
		return 0, status.Error(codes.PermissionDenied, "access denied")
	}
	return callerID, nil
}

// ownedSession fetches a session and refuses it unless it belongs to the
// caller, in the caller's tenant. Only an absent session is not found: a store
// that fails is Internal, so a client does not take an outage for a session
// that ended.
func (s *SessionServer) ownedSession(ctx context.Context, sessionID string) (*iam.Session, error) {
	tenantID, callerID, err := s.sessionCaller(ctx)
	if err != nil {
		return nil, err
	}
	session, err := s.sessionService.GetSession(ctx, sessionID)
	if err != nil {
		if qberrors.IsNotFound(err) || status.Code(err) == codes.NotFound {
			return nil, status.Error(codes.NotFound, "session not found")
		}
		s.logger.WithError(err).Error("Failed to get session")
		return nil, status.Error(codes.Internal, "failed to get session")
	}
	if session.UserID != callerID || session.TenantID != tenantID {
		return nil, status.Error(codes.PermissionDenied, "access denied")
	}
	return session, nil
}

// listerSessions answers ListSessions from the session lister.
func (s *SessionServer) listerSessions(ctx context.Context, tenantID string, userID uint64, limit, offset int) (*iampb.ListSessionsResponse, error) {
	listed, err := s.lister.ListSessions(ctx, tenantID, userID)
	if err != nil {
		return nil, s.sessionListError(err, "Failed to list sessions", "failed to list sessions")
	}
	page, total, err := pageSessions(listed, limit, offset)
	if err != nil {
		return nil, status.Error(codes.InvalidArgument, err.Error())
	}
	pbSessions := make([]*iampb.Session, len(page))
	for i, sess := range page {
		pbSessions[i] = listedSessionToProto(sess)
	}
	return &iampb.ListSessionsResponse{Sessions: pbSessions, Total: int32(total)}, nil
}

// listerSession answers GetSession from the session lister, which refuses a
// session of another account or tenant.
func (s *SessionServer) listerSession(ctx context.Context, sessionID string) (*iampb.Session, error) {
	tenantID, callerID, err := s.sessionCaller(ctx)
	if err != nil {
		return nil, err
	}
	if callerID == 0 {
		return nil, status.Error(codes.PermissionDenied, "caller is not a user")
	}
	session, err := s.lister.GetSession(ctx, tenantID, callerID, sessionID)
	if err != nil {
		return nil, s.sessionListError(err, "Failed to get session", "failed to get session")
	}
	return listedSessionToProto(session), nil
}

// ListSessions lists the caller's sessions: its session records, and one entry
// for each login, whose id RevokeSession takes.
func (s *SessionServer) ListSessions(ctx context.Context, req *iampb.ListSessionsRequest) (*iampb.ListSessionsResponse, error) {
	tenantID, userID, err := s.callerSessionScope(ctx, req.TenantId, req.UserId)
	if err != nil {
		return nil, err
	}

	if err := checkSessionPage(int(req.Limit), int(req.Offset)); err != nil {
		return nil, status.Error(codes.InvalidArgument, err.Error())
	}

	if s.lister != nil {
		return s.listerSessions(ctx, tenantID, userID, int(req.Limit), int(req.Offset))
	}
	sessions, total, err := s.sessionService.ListSessions(ctx, tenantID, userID, int(req.Limit), int(req.Offset))
	if err != nil {
		s.logger.WithError(err).Error("Failed to list sessions")
		return nil, status.Error(codes.Internal, "failed to list sessions")
	}

	pbSessions := make([]*iampb.Session, len(sessions))
	for i, sess := range sessions {
		pbSessions[i] = sessionToProto(sess)
	}

	return &iampb.ListSessionsResponse{
		Sessions: pbSessions,
		Total:    int32(total),
	}, nil
}

// GetSession retrieves a specific session.
func (s *SessionServer) GetSession(ctx context.Context, req *iampb.GetSessionRequest) (*iampb.Session, error) {
	if req.SessionId == "" {
		return nil, status.Error(codes.InvalidArgument, "session_id is required")
	}

	if s.lister != nil {
		return s.listerSession(ctx, req.SessionId)
	}
	session, err := s.ownedSession(ctx, req.SessionId)
	if err != nil {
		return nil, err
	}

	return sessionToProto(session), nil
}

// sessionEnderCaller resolves the caller a Revoke verb ends sessions of, and
// refuses when there is no ender. Account 0 never reaches the ender.
func (s *SessionServer) sessionEnderCaller(ctx context.Context) (string, uint64, error) {
	tenantID, callerID, err := s.sessionCaller(ctx)
	if err != nil {
		return "", 0, err
	}
	if callerID == 0 {
		return "", 0, status.Error(codes.PermissionDenied, "caller is not a user")
	}
	if s.ender == nil {
		return "", 0, status.Error(codes.FailedPrecondition, "session ending is not configured")
	}
	return tenantID, callerID, nil
}

// RevokeSession ends one session of the caller: every access and refresh
// token minted for it and its record. The id may be the raw id a token
// carries or the id the record is stored under. A session of another account
// or tenant is refused.
func (s *SessionServer) RevokeSession(ctx context.Context, req *iampb.RevokeSessionRequest) (*iampb.RevokeSessionResponse, error) {
	if req.SessionId == "" {
		return nil, status.Error(codes.InvalidArgument, "session_id is required")
	}
	tenantID, callerID, err := s.sessionEnderCaller(ctx)
	if err != nil {
		return nil, err
	}
	if err := s.ender.EndSession(ctx, tenantID, callerID, req.SessionId); err != nil {
		return nil, s.sessionEndError(err, "Failed to end session")
	}
	return &iampb.RevokeSessionResponse{Success: true}, nil
}

// RevokeAllSessions logs the caller out everywhere: it ends every access and
// refresh token of the caller's account in the tenant, then deletes the
// caller's session records. A failure to end a token leaves the records in
// place. Tokens are selected by the account's immutable uid, never by
// subject string. The reported count is the tokens and records ended.
func (s *SessionServer) RevokeAllSessions(ctx context.Context, req *iampb.RevokeAllSessionsRequest) (*iampb.RevokeAllSessionsResponse, error) {
	tenantID, userID, err := s.callerSessionScope(ctx, req.TenantId, req.UserId)
	if err != nil {
		return nil, err
	}
	if s.ender == nil {
		return nil, status.Error(codes.FailedPrecondition, "session ending is not configured")
	}
	count, err := s.ender.EndUserSessions(ctx, tenantID, userID)
	if err != nil {
		return nil, s.sessionEndError(err, "Failed to end all sessions")
	}
	return &iampb.RevokeAllSessionsResponse{RevokedCount: int32(count)}, nil
}

// RevokeOtherSessions ends every session of the caller except the kept one:
// their tokens, including tokens that carry no session id, and their records.
// The kept session must be the caller's, by a record or by a token of the
// caller that carries its id; an id that names neither is not found.
func (s *SessionServer) RevokeOtherSessions(ctx context.Context, req *iampb.RevokeOtherSessionsRequest) (*iampb.RevokeOtherSessionsResponse, error) {
	if req.TenantId == "" {
		return nil, status.Error(codes.InvalidArgument, "tenant_id is required")
	}
	if err := requireCallerTenant(ctx, "grpc.Session", req.TenantId); err != nil {
		return nil, err
	}
	if req.KeepSessionId == "" {
		return nil, status.Error(codes.InvalidArgument, "keep_session_id is required")
	}
	tenantID, callerID, err := s.sessionEnderCaller(ctx)
	if err != nil {
		return nil, err
	}
	count, err := s.ender.EndOtherSessions(ctx, tenantID, callerID, req.KeepSessionId)
	if err != nil {
		return nil, s.sessionEndError(err, "Failed to end other sessions")
	}
	return &iampb.RevokeOtherSessionsResponse{RevokedCount: int32(count)}, nil
}

// sessionToProto converts an iam.Session to a proto Session.
func sessionToProto(s *iam.Session) *iampb.Session {
	if s == nil {
		return nil
	}

	return &iampb.Session{
		Id:          s.ID,
		UserId:      formatUserID(s.UserID),
		TenantId:    s.TenantID,
		CreatedAt:   timestamppb.New(s.Created),
		LastActive:  timestamppb.New(s.LastActivity),
		ExpiresAt:   timestamppb.New(s.Expires),
		MfaVerified: s.MFAVerified,
		IpAddress:   s.IPAddress,
		UserAgent:   s.UserAgent,
		DeviceInfo:  s.AuthMethod, // Map AuthMethod to DeviceInfo for client display
	}
}

// listedSessionToProto converts a session of the session lister to a proto
// Session.
func listedSessionToProto(s *iam.SessionExt) *iampb.Session {
	if s == nil {
		return nil
	}
	return &iampb.Session{
		Id:          s.ID,
		UserId:      formatUserID(s.UserID),
		TenantId:    s.TenantID,
		CreatedAt:   timestamppb.New(s.Created),
		LastActive:  timestamppb.New(s.LastActive),
		ExpiresAt:   timestamppb.New(s.ExpiresAt),
		MfaVerified: s.MFAVerified,
		IpAddress:   s.IPAddress,
		UserAgent:   s.UserAgent,
		DeviceInfo:  s.Metadata["auth_method"], // as sessionToProto shows it
	}
}

// SessionServiceAdapter adapts iam components to SessionService interface.
type SessionServiceAdapter struct {
	sessionStorage iam.SessionStorage
}

// NewSessionServiceAdapter creates a new session service adapter.
func NewSessionServiceAdapter(sessionStorage iam.SessionStorage) *SessionServiceAdapter {
	return &SessionServiceAdapter{
		sessionStorage: sessionStorage,
	}
}

// ListSessions lists sessions for a tenant/user.
func (a *SessionServiceAdapter) ListSessions(ctx context.Context, tenantID string, userID uint64, limit, offset int) ([]*iam.Session, int, error) {
	if err := requireSessionScope(tenantID, userID); err != nil {
		return nil, 0, err
	}
	sessions, err := a.sessionStorage.GetSessionsByUser(ctx, tenantID, userID)
	if err != nil {
		return nil, 0, err
	}
	return pageSessions(sessions, limit, offset)
}

// GetSession retrieves a specific session.
func (a *SessionServiceAdapter) GetSession(ctx context.Context, sessionID string) (*iam.Session, error) {
	return a.sessionStorage.GetSession(ctx, sessionID)
}

// Compile-time check that SessionServiceAdapter implements SessionService.
var _ SessionService = (*SessionServiceAdapter)(nil)

// MemorySessionService is an in-memory implementation for testing.
type MemorySessionService struct {
	sessions map[string]*iam.Session
}

// NewMemorySessionService creates a new in-memory session service.
func NewMemorySessionService() *MemorySessionService {
	return &MemorySessionService{
		sessions: make(map[string]*iam.Session),
	}
}

// ListSessions lists all sessions.
func (m *MemorySessionService) ListSessions(ctx context.Context, tenantID string, userID uint64, limit, offset int) ([]*iam.Session, int, error) {
	if err := requireSessionScope(tenantID, userID); err != nil {
		return nil, 0, err
	}
	var result []*iam.Session
	for _, s := range m.sessions {
		if s.TenantID == tenantID && s.UserID == userID {
			result = append(result, s)
		}
	}
	return pageSessions(result, limit, offset)
}

// GetSession gets a session by ID.
func (m *MemorySessionService) GetSession(ctx context.Context, sessionID string) (*iam.Session, error) {
	s, ok := m.sessions[sessionID]
	if !ok {
		return nil, status.Error(codes.NotFound, "session not found")
	}
	return s, nil
}

// AddSession adds a session for testing.
func (m *MemorySessionService) AddSession(s *iam.Session) {
	m.sessions[s.ID] = s
}

// CreateTestSession creates a test session.
func (m *MemorySessionService) CreateTestSession(tenantID string, userID uint64) *iam.Session {
	now := time.Now()
	s := &iam.Session{
		ID:           "sess-" + tenantID + "-" + strconv.FormatUint(userID, 10),
		UserID:       userID,
		TenantID:     tenantID,
		Created:      now,
		LastActivity: now,
		Expires:      now.Add(24 * time.Hour),
		MFAVerified:  false,
		IPAddress:    "127.0.0.1",
		UserAgent:    "test-agent",
		AuthMethod:   "password",
	}
	m.sessions[s.ID] = s
	return s
}

// Compile-time check that MemorySessionService implements SessionService.
var _ SessionService = (*MemorySessionService)(nil)
