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
	credentials    CredentialRevoker
	bearers        SessionBearerRevoker
	logger         *logger.Logger
}

// SessionBearerRevoker revokes the login bearer tokens owned by an account
// (its immutable uid) in a tenant, except those minted for keepSessionID
// (none kept when it is empty). It never selects by subject string.
type SessionBearerRevoker interface {
	RevokeOwnerBearers(ctx context.Context, tenantID string, uid uint64, keepSessionID string) (int, error)
}

// WithBearerRevoker sets the revoker that ends the caller's login bearers
// alongside their stored sessions.
func (s *SessionServer) WithBearerRevoker(r SessionBearerRevoker) *SessionServer {
	s.bearers = r
	return s
}

// revokeCallerBearers revokes the login bearers owned by the authenticated
// caller's account callerID in tenantID except those of keepSessionID.
func (s *SessionServer) revokeCallerBearers(ctx context.Context, tenantID string, callerID uint64, keepSessionID string) (int, error) {
	subject, ok := auth.SubjectFromContext(ctx)
	if !ok || !subject.Authenticated || subject.ID == "" {
		return 0, status.Error(codes.Unauthenticated, "caller is not authenticated")
	}
	count, err := s.bearers.RevokeOwnerBearers(ctx, tenantID, callerID, keepSessionID)
	if err != nil {
		s.logger.WithError(err).Error("Failed to revoke login bearers")
		return 0, status.Errorf(codes.Internal, "failed to revoke login bearers: %v", err)
	}
	return count, nil
}

// CredentialRevoker ends the login credentials a subject holds in a
// tenant. The OIDC provider implements it.
type CredentialRevoker interface {
	RevokeSubjectCredentials(ctx context.Context, tenantID string, uid uint64) (int, error)
}

// SessionService defines the interface for session operations.
type SessionService interface {
	ListSessions(ctx context.Context, tenantID string, userID uint64, limit, offset int) ([]*iam.Session, int, error)
	GetSession(ctx context.Context, sessionID string) (*iam.Session, error)
	RevokeSession(ctx context.Context, sessionID string) error
	RevokeAllSessions(ctx context.Context, tenantID string, userID uint64) (int, error)
	RevokeOtherSessions(ctx context.Context, tenantID, keepSessionID string) (int, error)
}

// NewSessionServer creates a new Session gRPC server.
func NewSessionServer(sessionService SessionService, callers service.CallerAccountResolver, log *logger.Logger) *SessionServer {
	return &SessionServer{
		sessionService: sessionService,
		callers:        callers,
		logger:         log.WithField("component", "session-grpc-server"),
	}
}

// WithCredentialRevoker sets what RevokeAllSessions uses to end the caller's
// access and refresh credentials, and returns the server.
func (s *SessionServer) WithCredentialRevoker(r CredentialRevoker) *SessionServer {
	s.credentials = r
	return s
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
		return "", 0, toProtoError(err)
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
// caller, in the caller's tenant.
func (s *SessionServer) ownedSession(ctx context.Context, sessionID string) (*iam.Session, error) {
	tenantID, callerID, err := s.sessionCaller(ctx)
	if err != nil {
		return nil, err
	}
	session, err := s.sessionService.GetSession(ctx, sessionID)
	if err != nil {
		s.logger.WithError(err).Error("Failed to get session")
		return nil, status.Errorf(codes.NotFound, "session not found: %v", err)
	}
	if session.UserID != callerID || session.TenantID != tenantID {
		return nil, status.Error(codes.PermissionDenied, "access denied")
	}
	return session, nil
}

// ListSessions lists sessions for a tenant/user.
func (s *SessionServer) ListSessions(ctx context.Context, req *iampb.ListSessionsRequest) (*iampb.ListSessionsResponse, error) {
	tenantID, userID, err := s.callerSessionScope(ctx, req.TenantId, req.UserId)
	if err != nil {
		return nil, err
	}

	sessions, total, err := s.sessionService.ListSessions(ctx, tenantID, userID, int(req.Limit), int(req.Offset))
	if err != nil {
		s.logger.WithError(err).Error("Failed to list sessions")
		return nil, status.Errorf(codes.Internal, "failed to list sessions: %v", err)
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

	session, err := s.ownedSession(ctx, req.SessionId)
	if err != nil {
		return nil, err
	}

	return sessionToProto(session), nil
}

// RevokeSession revokes a specific session.
func (s *SessionServer) RevokeSession(ctx context.Context, req *iampb.RevokeSessionRequest) (*iampb.RevokeSessionResponse, error) {
	if req.SessionId == "" {
		return nil, status.Error(codes.InvalidArgument, "session_id is required")
	}

	session, err := s.ownedSession(ctx, req.SessionId)
	if err != nil {
		return nil, err
	}

	// Revoke the stored record: a token's raw sid resolves to the
	// tenant-encoded ID the session was stored under.
	err = s.sessionService.RevokeSession(ctx, session.ID)
	if err != nil {
		s.logger.WithError(err).Error("Failed to revoke session")
		return nil, status.Errorf(codes.Internal, "failed to revoke session: %v", err)
	}

	return &iampb.RevokeSessionResponse{Success: true}, nil
}

// RevokeAllSessions logs the caller out everywhere: it ends the caller's
// access and refresh credentials in the tenant, then deletes the caller's
// session records. A login keeps no session record, so deleting the records
// alone would leave its bearer and refresh credential usable. Without a
// credential revoker it refuses, rather than report a logout that left
// credentials usable, and a revocation failure leaves the records in place.
// The credential revoker ends the tokens owned by the caller's account
// (Token.UserID); no pass selects by subject string, which can name another
// account or principal. The reported count is the credentials ended plus the
// session records deleted.
func (s *SessionServer) RevokeAllSessions(ctx context.Context, req *iampb.RevokeAllSessionsRequest) (*iampb.RevokeAllSessionsResponse, error) {
	tenantID, userID, err := s.callerSessionScope(ctx, req.TenantId, req.UserId)
	if err != nil {
		return nil, err
	}

	if s.credentials == nil {
		return nil, status.Error(codes.FailedPrecondition, "credential revocation is not configured")
	}
	// callerSessionScope already refused an unauthenticated caller, and the
	// scope it resolved is the caller's own tenant and account. Credentials
	// are owned by the account's immutable uid, which callerSessionScope
	// resolved: the subject string differs by login method and can name
	// another account.
	count, err := s.credentials.RevokeSubjectCredentials(ctx, tenantID, userID)
	if err != nil {
		s.logger.WithError(err).Error("Failed to revoke login credentials")
		return nil, status.Error(codes.Internal, "failed to revoke login credentials")
	}
	revoked, err := s.sessionService.RevokeAllSessions(ctx, tenantID, userID)
	if err != nil {
		s.logger.WithError(err).Error("Failed to revoke all sessions")
		return nil, status.Errorf(codes.Internal, "failed to revoke all sessions: %v", err)
	}
	count += revoked

	return &iampb.RevokeAllSessionsResponse{RevokedCount: int32(count)}, nil
}

// RevokeOtherSessions revokes all sessions except the specified one.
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
	// The kept session names whose sessions are revoked, so it must be the
	// caller's own. A kept ID with no stored record is the caller's current
	// token session, which login does not store: revoke every stored session
	// of the caller, which keeps it.
	tenantID, callerID, err := s.sessionCaller(ctx)
	if err != nil {
		return nil, err
	}
	kept, err := s.sessionService.GetSession(ctx, req.KeepSessionId)
	var count int
	switch {
	case err == nil:
		if kept.UserID != callerID || kept.TenantID != tenantID {
			return nil, status.Error(codes.PermissionDenied, "access denied")
		}
		count, err = s.sessionService.RevokeOtherSessions(ctx, req.TenantId, req.KeepSessionId)
	case qberrors.IsNotFound(err) || status.Code(err) == codes.NotFound:
		if s.bearers == nil {
			return nil, status.Error(codes.FailedPrecondition, "login bearer revocation not available")
		}
		count, err = s.sessionService.RevokeAllSessions(ctx, tenantID, callerID)
	default:
		s.logger.WithError(err).Error("Failed to get session")
		return nil, status.Errorf(codes.Internal, "failed to get session: %v", err)
	}
	if err != nil {
		s.logger.WithError(err).Error("Failed to revoke other sessions")
		return nil, status.Errorf(codes.Internal, "failed to revoke other sessions: %v", err)
	}
	if s.bearers != nil {
		bearers, err := s.revokeCallerBearers(ctx, tenantID, callerID, req.KeepSessionId)
		if err != nil {
			return nil, err
		}
		count += bearers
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

	// Apply pagination
	total := len(sessions)
	if offset >= len(sessions) {
		return []*iam.Session{}, total, nil
	}
	sessions = sessions[offset:]
	if limit > 0 && len(sessions) > limit {
		sessions = sessions[:limit]
	}

	return sessions, total, nil
}

// GetSession retrieves a specific session.
func (a *SessionServiceAdapter) GetSession(ctx context.Context, sessionID string) (*iam.Session, error) {
	return a.sessionStorage.GetSession(ctx, sessionID)
}

// RevokeSession revokes a specific session.
func (a *SessionServiceAdapter) RevokeSession(ctx context.Context, sessionID string) error {
	return a.sessionStorage.DeleteSession(ctx, sessionID)
}

// RevokeAllSessions revokes all sessions for a user/tenant.
func (a *SessionServiceAdapter) RevokeAllSessions(ctx context.Context, tenantID string, userID uint64) (int, error) {
	if err := requireSessionScope(tenantID, userID); err != nil {
		return 0, err
	}
	sessions, err := a.sessionStorage.GetSessionsByUser(ctx, tenantID, userID)
	if err != nil {
		return 0, err
	}

	count := 0
	for _, s := range sessions {
		if err := a.sessionStorage.DeleteSession(ctx, s.ID); err == nil {
			count++
		}
	}

	return count, nil
}

// RevokeOtherSessions revokes all sessions except the specified one.
func (a *SessionServiceAdapter) RevokeOtherSessions(ctx context.Context, tenantID, keepSessionID string) (int, error) {
	// The kept session's stored ID is canonical: the caller may name it by the token's raw sid.
	keepSession, err := a.sessionStorage.GetSession(ctx, keepSessionID)
	if err != nil {
		return 0, err
	}

	sessions, err := a.sessionStorage.GetSessionsByUser(ctx, tenantID, keepSession.UserID)
	if err != nil {
		return 0, err
	}

	count := 0
	for _, s := range sessions {
		if s.ID != keepSession.ID {
			if err := a.sessionStorage.DeleteSession(ctx, s.ID); err == nil {
				count++
			}
		}
	}

	return count, nil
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

	total := len(result)
	if offset >= len(result) {
		return []*iam.Session{}, total, nil
	}
	result = result[offset:]
	if limit > 0 && len(result) > limit {
		result = result[:limit]
	}

	return result, total, nil
}

// GetSession gets a session by ID.
func (m *MemorySessionService) GetSession(ctx context.Context, sessionID string) (*iam.Session, error) {
	s, ok := m.sessions[sessionID]
	if !ok {
		return nil, status.Error(codes.NotFound, "session not found")
	}
	return s, nil
}

// RevokeSession revokes a session.
func (m *MemorySessionService) RevokeSession(ctx context.Context, sessionID string) error {
	delete(m.sessions, sessionID)
	return nil
}

// RevokeAllSessions revokes all sessions for a tenant/user.
func (m *MemorySessionService) RevokeAllSessions(ctx context.Context, tenantID string, userID uint64) (int, error) {
	if err := requireSessionScope(tenantID, userID); err != nil {
		return 0, err
	}
	count := 0
	for id, s := range m.sessions {
		if s.TenantID == tenantID && s.UserID == userID {
			delete(m.sessions, id)
			count++
		}
	}
	return count, nil
}

// RevokeOtherSessions revokes all sessions except the kept one.
func (m *MemorySessionService) RevokeOtherSessions(ctx context.Context, tenantID, keepSessionID string) (int, error) {
	count := 0
	for id, s := range m.sessions {
		if id != keepSessionID && (tenantID == "" || s.TenantID == tenantID) {
			delete(m.sessions, id)
			count++
		}
	}
	return count, nil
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
