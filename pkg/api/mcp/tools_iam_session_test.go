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
	"encoding/json"
	"errors"
	"testing"
	"time"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/auth"
	qberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	mcptransport "github.com/jeremyhahn/go-quicbaas/sdk/go/transport/mcp"
)

// =============================================================================
// Mock Session Manager
// =============================================================================

type mockSessionManager struct {
	createFn         func(ctx context.Context, session *iam.SessionExt) error
	listFn           func(ctx context.Context, userID uint64, tenantID string) ([]*iam.SessionExt, error)
	getFn            func(ctx context.Context, sessionID string) (*iam.SessionExt, error)
	revokeFn         func(ctx context.Context, sessionID string) error
	revokeAllFn      func(ctx context.Context, userID uint64, tenantID string) error
	updateActivityFn func(ctx context.Context, sessionID string) error
	revokeExceptFn   func(ctx context.Context, userID uint64, tenantID, exceptSessionID string) error
}

func (m *mockSessionManager) Create(ctx context.Context, session *iam.SessionExt) error {
	if m.createFn != nil {
		return m.createFn(ctx, session)
	}
	return nil
}

func (m *mockSessionManager) List(ctx context.Context, userID uint64, tenantID string) ([]*iam.SessionExt, error) {
	if m.listFn != nil {
		return m.listFn(ctx, userID, tenantID)
	}
	return []*iam.SessionExt{
		{ID: "sess-1", UserID: userID, TenantID: tenantID, Created: time.Now()},
	}, nil
}

// Lookup and ListAll answer as Get and List do.
func (m *mockSessionManager) Lookup(ctx context.Context, sessionID string) (*iam.SessionExt, error) {
	return m.Get(ctx, sessionID)
}

func (m *mockSessionManager) ListAll(ctx context.Context, userID uint64, tenantID string) ([]*iam.SessionExt, error) {
	return m.List(ctx, userID, tenantID)
}

func (m *mockSessionManager) Get(ctx context.Context, sessionID string) (*iam.SessionExt, error) {
	if m.getFn != nil {
		return m.getFn(ctx, sessionID)
	}
	// Like the real manager, an unknown id is not found.
	if !defaultSessionIDs[sessionID] {
		return nil, iam.ErrSessionNotFound
	}
	return &iam.SessionExt{
		ID:         sessionID,
		UserID:     10001,
		TenantID:   "tenant-1",
		Created:    time.Now().Add(-1 * time.Hour),
		LastActive: time.Now(),
		ExpiresAt:  time.Now().Add(time.Hour),
	}, nil
}

func (m *mockSessionManager) Revoke(ctx context.Context, sessionID string) error {
	if m.revokeFn != nil {
		return m.revokeFn(ctx, sessionID)
	}
	return nil
}

func (m *mockSessionManager) UpdateActivity(ctx context.Context, sessionID string) error {
	if m.updateActivityFn != nil {
		return m.updateActivityFn(ctx, sessionID)
	}
	return nil
}

func (m *mockSessionManager) RevokeAllForUser(ctx context.Context, userID uint64, tenantID string) error {
	if m.revokeAllFn != nil {
		return m.revokeAllFn(ctx, userID, tenantID)
	}
	return nil
}

func (m *mockSessionManager) RevokeAllExcept(ctx context.Context, userID uint64, tenantID, exceptSessionID string) error {
	if m.revokeExceptFn != nil {
		return m.revokeExceptFn(ctx, userID, tenantID, exceptSessionID)
	}
	return nil
}

var _ service.SessionManager = (*mockSessionManager)(nil)

// defaultSessionIDs are the ids the mock manager's default Get knows; it
// answers every other id as not found, as the real manager does.
var defaultSessionIDs = map[string]bool{"sess-1": true, "sess-123": true, "sess-keep": true}

// =============================================================================
// Session Mock Service
// =============================================================================

type sessionMockService struct {
	mockService
	sessionMgr service.SessionManager
	accounts   sessionCallerAccounts
}

// ResolveCallerAccount makes sessionMockService a service.CallerAccountResolver.
func (m *sessionMockService) ResolveCallerAccount(ctx context.Context, subject interfaces.Subject) (uint64, error) {
	return m.accounts.ResolveCallerAccount(ctx, subject)
}

// sessionCallerAccounts resolves a caller in the real resolver's order: a
// verified UserID wins, otherwise "tenant/subject" names the account, and a
// subject it cannot place is refused.
type sessionCallerAccounts map[string]uint64

func (f sessionCallerAccounts) ResolveCallerAccount(_ context.Context, subject interfaces.Subject) (uint64, error) {
	if subject.UserID != 0 {
		return subject.UserID, nil
	}
	if subject.IDKind != interfaces.SubjectIDUnresolved {
		if userID, ok := f[subject.TenantID+"/"+subject.ID]; ok {
			return userID, nil
		}
	}
	return 0, &qberrors.QBError{
		Code: qberrors.ErrForbidden,
		Op:   "fake.ResolveCallerAccount",
		Err:  &service.CallerAccountRefusedError{Reason: "the authenticated caller does not name a user account"},
	}
}

func (m *sessionMockService) GetSessionManager(_ context.Context) (service.SessionManager, error) {
	return m.sessionMgr, nil
}

func newSessionRegistry(t *testing.T, mgr service.SessionManager) *ToolRegistry {
	t.Helper()
	log := newTestLogger(t)
	provider, _ := newMCPEndProvider(t)
	svc := &sessionEndService{
		sessionMockService: sessionMockService{sessionMgr: mgr, accounts: sessionCallerAccounts{
			"tenant-1/alice":             10001,
			"tenant-1/alice@example.com": 10001,
		}},
		oidc: provider,
	}
	return &ToolRegistry{service: svc, logger: log}
}

// =============================================================================
// getSessionManager Tests
// =============================================================================

func TestGetSessionManager_ServiceDoesNotSupport(t *testing.T) {
	log := newTestLogger(t)
	reg := &ToolRegistry{service: &mockService{}, logger: log}

	_, err := reg.getSessionManager(context.Background())
	require.Error(t, err)
}

func TestGetSessionManager_NilManager(t *testing.T) {
	reg := newSessionRegistry(t, nil)

	_, err := reg.getSessionManager(context.Background())
	require.Error(t, err)
}

func TestGetSessionManager_Success(t *testing.T) {
	mgr := &mockSessionManager{}
	reg := newSessionRegistry(t, mgr)

	sm, err := reg.getSessionManager(context.Background())
	require.NoError(t, err)
	require.NotNil(t, sm)
}

// =============================================================================
// Self-service caller helpers
// =============================================================================

const (
	sessionCallerID     = "10001"
	sessionCallerTenant = "tenant-1"
)

// sessionCallerCtx binds the authenticated caller the self-service session
// tools act for; the mock manager's default sessions belong to this caller.
func sessionCallerCtx() context.Context {
	return auth.SubjectIntoContext(context.Background(), interfaces.Subject{
		ID:            sessionCallerID,
		TenantID:      sessionCallerTenant,
		UserID:        10001,
		Authenticated: true,
	})
}

// hashedSession is a stored session carrying both credential hashes, so a
// test can prove neither reaches a tool result.
func hashedSession(id string, userID uint64, tenantID string) *iam.SessionExt {
	return &iam.SessionExt{
		ID:          id,
		UserID:      userID,
		TenantID:    tenantID,
		TokenHash:   "token-hash-secret",
		RefreshHash: "refresh-hash-secret",
		Created:     time.Now().Add(-time.Hour),
		LastActive:  time.Now(),
		ExpiresAt:   time.Now().Add(time.Hour),
	}
}

// requireForbidden asserts err is the typed insufficient-permissions refusal.
func requireForbidden(t *testing.T, err error) {
	t.Helper()
	require.Error(t, err)
	var qbErr *qberrors.QBError
	require.ErrorAs(t, err, &qbErr)
	assert.Equal(t, qberrors.ErrForbidden, qbErr.Code)
}

// requireNoHashes asserts the JSON form of a tool result carries no token or
// refresh hash.
func requireNoHashes(t *testing.T, result interface{}) {
	t.Helper()
	raw, err := json.Marshal(result)
	require.NoError(t, err)
	assert.NotContains(t, string(raw), "token_hash")
	assert.NotContains(t, string(raw), "refresh_hash")
	assert.NotContains(t, string(raw), "hash-secret")
}

// noCallerContexts are the contexts a self-service tool must refuse: none,
// an unauthenticated subject, and an authenticated subject with no ID.
func noCallerContexts() map[string]context.Context {
	return map[string]context.Context{
		"no subject": context.Background(),
		"unauthenticated": auth.SubjectIntoContext(context.Background(), interfaces.Subject{
			ID: sessionCallerID, TenantID: sessionCallerTenant,
		}),
		"empty subject ID": auth.SubjectIntoContext(context.Background(), interfaces.Subject{
			TenantID: sessionCallerTenant, Authenticated: true,
		}),
	}
}

// =============================================================================
// Self-service grants
// =============================================================================

// TestSelfServiceSessionTools_AreCallerOwned pins the self-service tools and
// the sign-out to the caller-owned class, as their gRPC methods
// (callerOwnedMethods) and their REST routes (RouteAuthSession): an
// authenticated caller needs no permission, and no permission is mapped.
func TestSelfServiceSessionTools_AreCallerOwned(t *testing.T) {
	tools := []string{
		"quicbaas_iam_session_get",
		"quicbaas_iam_session_list",
		"quicbaas_iam_session_revoke",
		"quicbaas_iam_session_revoke_all",
		"quicbaas_iam_session_revoke_others",
		"quicbaas_logout",
	}
	for _, tool := range tools {
		assert.True(t, IsCallerOwnedTool(tool), "%s is not caller-owned", tool)
		assert.False(t, IsPublicTool(tool), "%s must require authentication", tool)
		resource, action, ok := getToolQRDBPermission(tool)
		assert.False(t, ok, "%s must have no mapping, has %s:%s", tool, resource, action)
	}
}

func TestSelfServiceSessionTools_AreTenantScoped(t *testing.T) {
	for _, tool := range []string{"quicbaas_iam_session_list", "quicbaas_iam_session_revoke_all", "quicbaas_iam_session_revoke_others"} {
		_, scoped := iamTenantScopedTools[tool]
		assert.True(t, scoped, "%s must check tenant scope", tool)
	}
}

// =============================================================================
// Session Get Tests
// =============================================================================

func TestExecuteIAMSessionGet_Success(t *testing.T) {
	mgr := &mockSessionManager{
		getFn: func(_ context.Context, sessionID string) (*iam.SessionExt, error) {
			return hashedSession(sessionID, 10001, sessionCallerTenant), nil
		},
	}
	reg := newSessionRegistry(t, mgr)

	result, err := reg.executeIAMSessionGet(sessionCallerCtx(), map[string]interface{}{
		"session_id": "sess-123",
	})
	require.NoError(t, err)
	resultMap, ok := result.(map[string]interface{})
	require.True(t, ok)
	assert.Equal(t, "sess-123", resultMap["id"])
	requireNoHashes(t, result)
}

func TestExecuteIAMSessionGet_Error(t *testing.T) {
	mgr := &mockSessionManager{
		getFn: func(_ context.Context, _ string) (*iam.SessionExt, error) {
			return nil, errors.New("session not found")
		},
	}
	reg := newSessionRegistry(t, mgr)

	_, err := reg.executeIAMSessionGet(sessionCallerCtx(), map[string]interface{}{
		"session_id": "nonexistent",
	})
	require.Error(t, err)
}

func TestExecuteIAMSessionGet_RefusesForeignSession(t *testing.T) {
	foreign := map[string]*iam.SessionExt{
		"other user":   hashedSession("sess-x", 20002, sessionCallerTenant),
		"other tenant": hashedSession("sess-x", 10001, "tenant-2"),
		"nil session":  nil,
	}
	for name, session := range foreign {
		t.Run(name, func(t *testing.T) {
			mgr := &mockSessionManager{
				getFn: func(_ context.Context, _ string) (*iam.SessionExt, error) {
					return session, nil
				},
			}
			reg := newSessionRegistry(t, mgr)

			result, err := reg.executeIAMSessionGet(sessionCallerCtx(), map[string]interface{}{
				"session_id": "sess-x",
			})
			requireForbidden(t, err)
			assert.Nil(t, result)
		})
	}
}

func TestExecuteIAMSessionGet_RefusesNoCaller(t *testing.T) {
	for name, ctx := range noCallerContexts() {
		t.Run(name, func(t *testing.T) {
			mgr := &mockSessionManager{
				getFn: func(_ context.Context, _ string) (*iam.SessionExt, error) {
					t.Fatal("a call with no caller must be refused before any lookup")
					return nil, nil
				},
			}
			reg := newSessionRegistry(t, mgr)

			_, err := reg.executeIAMSessionGet(ctx, map[string]interface{}{
				"session_id": "sess-123",
			})
			requireForbidden(t, err)
		})
	}
}

// =============================================================================
// Session List Tests
// =============================================================================

func TestExecuteIAMSessionList_ActsOnCaller(t *testing.T) {
	argSets := map[string]map[string]interface{}{
		"no arguments":     {},
		"caller's own IDs": {"tenant_id": sessionCallerTenant, "user_id": sessionCallerID},
	}
	for name, args := range argSets {
		t.Run(name, func(t *testing.T) {
			var gotUser uint64
			var gotTenant string
			mgr := &mockSessionManager{
				listFn: func(_ context.Context, userID uint64, tenantID string) ([]*iam.SessionExt, error) {
					gotUser, gotTenant = userID, tenantID
					return []*iam.SessionExt{hashedSession("sess-1", userID, tenantID), nil}, nil
				},
			}
			reg := newSessionRegistry(t, mgr)

			result, err := reg.executeIAMSessionList(sessionCallerCtx(), args)
			require.NoError(t, err)
			assert.Equal(t, uint64(10001), gotUser)
			assert.Equal(t, sessionCallerTenant, gotTenant)

			resultMap, ok := result.(map[string]interface{})
			require.True(t, ok)
			sessions, ok := resultMap["sessions"].([]interface{})
			require.True(t, ok)
			assert.Len(t, sessions, 1, "a nil stored session is dropped")
			requireNoHashes(t, result)
		})
	}
}

func TestExecuteIAMSessionList_RefusesForeignOwner(t *testing.T) {
	argSets := map[string]map[string]interface{}{
		"other user_id":   {"user_id": "20002"},
		"empty user_id":   {"user_id": ""},
		"other tenant_id": {"tenant_id": "tenant-2"},
	}
	for name, args := range argSets {
		t.Run(name, func(t *testing.T) {
			mgr := &mockSessionManager{
				listFn: func(_ context.Context, _ uint64, _ string) ([]*iam.SessionExt, error) {
					t.Fatal("a foreign owner must be refused before any lookup")
					return nil, nil
				},
			}
			reg := newSessionRegistry(t, mgr)

			_, err := reg.executeIAMSessionList(sessionCallerCtx(), args)
			requireForbidden(t, err)
		})
	}
}

func TestExecuteIAMSessionList_RefusesNoCaller(t *testing.T) {
	for name, ctx := range noCallerContexts() {
		t.Run(name, func(t *testing.T) {
			reg := newSessionRegistry(t, &mockSessionManager{})

			_, err := reg.executeIAMSessionList(ctx, map[string]interface{}{})
			requireForbidden(t, err)
		})
	}
}

func TestExecuteIAMSessionList_RefusesUnresolvedSubject(t *testing.T) {
	reg := newSessionRegistry(t, &mockSessionManager{})
	ctx := auth.SubjectIntoContext(context.Background(), interfaces.Subject{
		ID: "alice", TenantID: sessionCallerTenant, Authenticated: true,
	})

	_, err := reg.executeIAMSessionList(ctx, map[string]interface{}{})
	requireForbidden(t, err)
}

func TestExecuteIAMSessionList_Error(t *testing.T) {
	mgr := &mockSessionManager{
		listFn: func(_ context.Context, _ uint64, _ string) ([]*iam.SessionExt, error) {
			return nil, errors.New("list failed")
		},
	}
	reg := newSessionRegistry(t, mgr)

	_, err := reg.executeIAMSessionList(sessionCallerCtx(), map[string]interface{}{})
	require.Error(t, err)
}

// =============================================================================
// Session Revoke Tests
// =============================================================================

func TestExecuteIAMSessionRevoke_Success(t *testing.T) {
	var revokedID string
	mgr := &mockSessionManager{
		revokeFn: func(_ context.Context, sessionID string) error {
			revokedID = sessionID
			return nil
		},
	}
	reg := newSessionRegistry(t, mgr)

	result, err := reg.executeIAMSessionRevoke(sessionCallerCtx(), map[string]interface{}{
		"session_id": "sess-123",
	})
	require.NoError(t, err)
	assert.Equal(t, "sess-123", revokedID)

	resultMap, ok := result.(map[string]interface{})
	require.True(t, ok)
	assert.Equal(t, true, resultMap["revoked"])
	requireNoHashes(t, result)
}

func TestExecuteIAMSessionRevoke_RefusesForeignSession(t *testing.T) {
	foreign := map[string]*iam.SessionExt{
		"other user":   hashedSession("sess-x", 20002, sessionCallerTenant),
		"other tenant": hashedSession("sess-x", 10001, "tenant-2"),
	}
	for name, session := range foreign {
		t.Run(name, func(t *testing.T) {
			mgr := &mockSessionManager{
				getFn: func(_ context.Context, _ string) (*iam.SessionExt, error) {
					return session, nil
				},
				revokeFn: func(_ context.Context, _ string) error {
					t.Fatal("another user's session must never be revoked")
					return nil
				},
			}
			reg := newSessionRegistry(t, mgr)

			_, err := reg.executeIAMSessionRevoke(sessionCallerCtx(), map[string]interface{}{
				"session_id": "sess-x",
			})
			requireForbidden(t, err)
		})
	}
}

func TestExecuteIAMSessionRevoke_RefusesNoCaller(t *testing.T) {
	for name, ctx := range noCallerContexts() {
		t.Run(name, func(t *testing.T) {
			mgr := &mockSessionManager{
				revokeFn: func(_ context.Context, _ string) error {
					t.Fatal("a call with no caller must never revoke")
					return nil
				},
			}
			reg := newSessionRegistry(t, mgr)

			_, err := reg.executeIAMSessionRevoke(ctx, map[string]interface{}{
				"session_id": "sess-123",
			})
			requireForbidden(t, err)
		})
	}
}

func TestExecuteIAMSessionRevoke_GetError(t *testing.T) {
	mgr := &mockSessionManager{
		getFn: func(_ context.Context, _ string) (*iam.SessionExt, error) {
			return nil, iam.ErrSessionNotFound
		},
	}
	reg := newSessionRegistry(t, mgr)

	_, err := reg.executeIAMSessionRevoke(sessionCallerCtx(), map[string]interface{}{
		"session_id": "nonexistent",
	})
	require.Error(t, err)
	requireErrorCode(t, err, qberrors.ErrNotFound)
}

func TestExecuteIAMSessionRevoke_RevokeError(t *testing.T) {
	mgr := &mockSessionManager{
		revokeFn: func(_ context.Context, _ string) error {
			return errors.New("revoke failed")
		},
	}
	reg := newSessionRegistry(t, mgr)

	_, err := reg.executeIAMSessionRevoke(sessionCallerCtx(), map[string]interface{}{
		"session_id": "sess-123",
	})
	require.Error(t, err)
	assert.NotContains(t, err.Error(), "revoke failed")
	requireErrorCode(t, err, qberrors.ErrInternal)
}

// A session that cannot be told apart from another login is a conflict, and
// the tool answers with the advice and not with the cause.
func TestSessionEndError_AmbiguousSessionConflicts(t *testing.T) {
	reg := newSessionRegistry(t, &mockSessionManager{})
	ambiguous := &iam.SessionEndAmbiguousError{SessionID: "secret-sid"}
	for name, cause := range map[string]error{
		"bare":    ambiguous,
		"wrapped": errors.Join(errors.New("shard-9"), ambiguous),
	} {
		t.Run(name, func(t *testing.T) {
			err := reg.sessionEndError(cause, "mcp.iam.session.revoke", "sess-123")
			requireErrorCode(t, err, qberrors.ErrConflict)
			text := toolErrorMessage(reg.logger, "quicbaas_iam_session_revoke", err)
			assert.Contains(t, text, "the session cannot be told apart from another login; ending all sessions ends it")
			assert.NotContains(t, text, "secret-sid")
			assert.NotContains(t, text, "shard-9")
		})
	}
}

// signOutFailureError has a fixed text over a hidden cause, as the error the
// sign-out of the service answers with.
type signOutFailureError struct {
	message string
	cause   error
}

func (e *signOutFailureError) Error() string { return e.message }

func (e *signOutFailureError) Unwrap() error { return e.cause }

// TestExecuteLogout_SessionEndFailures: the sign-out tool answers each failure
// of the session ender under its own code and never names the cause.
func TestExecuteLogout_SessionEndFailures(t *testing.T) {
	const advice = "the session cannot be told apart from another login; ending all sessions ends it"
	for name, tc := range map[string]struct {
		code     qberrors.ErrorCode
		toolCode int
		message  string
		cause    error
		want     string
	}{
		"unavailable ender": {
			code: qberrors.ErrUnavailable, toolCode: mcptransport.MCPServiceUnavailable,
			message: "session ending is not available", cause: &iam.SessionEndUnavailableError{},
			want: qberrors.ServerFailureMessage,
		},
		"ambiguous session": {
			code: qberrors.ErrConflict, toolCode: mcptransport.MCPResourceConflict,
			message: advice, cause: &iam.SessionEndAmbiguousError{SessionID: "secret-sid"},
			want: advice,
		},
	} {
		t.Run(name, func(t *testing.T) {
			var got string
			mock := &mockService{logoutFunc: func(_ context.Context, req *service.LogoutRequest) (*service.LogoutResponse, error) {
				got = req.AccessToken
				return &service.LogoutResponse{Success: false, Message: tc.message}, &qberrors.QBError{
					Code: tc.code, Op: "service.Logout",
					Err: &signOutFailureError{message: tc.message, cause: errors.Join(errors.New("shard-9"), tc.cause)},
				}
			}}
			reg := NewToolRegistry(mock, newTestLogger(t))

			result, err := reg.executeLogout(context.Background(), map[string]interface{}{"accessToken": "bearer-1"})
			require.Nil(t, result, "a failed sign-out must not answer a result")
			requireErrorCode(t, err, tc.code)
			assert.Equal(t, "bearer-1", got)
			assert.Equal(t, tc.toolCode, toolErrorCode(err))

			text := toolErrorMessage(reg.logger, "quicbaas_logout", err)
			assert.Contains(t, text, tc.want)
			assert.NotContains(t, text, "secret-sid")
			assert.NotContains(t, text, "shard-9")
		})
	}
}

// =============================================================================
// Session Revoke All Tests
// =============================================================================

func TestExecuteIAMSessionRevokeAll_ActsOnCaller(t *testing.T) {
	argSets := map[string]map[string]interface{}{
		"no arguments":     {},
		"caller's own IDs": {"tenant_id": sessionCallerTenant, "user_id": sessionCallerID},
	}
	for name, args := range argSets {
		t.Run(name, func(t *testing.T) {
			var gotUser uint64
			var gotTenant string
			var revoked []string
			mgr := &mockSessionManager{
				listFn: func(_ context.Context, userID uint64, tenantID string) ([]*iam.SessionExt, error) {
					gotUser, gotTenant = userID, tenantID
					return []*iam.SessionExt{hashedSession("sess-1", userID, tenantID)}, nil
				},
				revokeFn: func(_ context.Context, sessionID string) error {
					revoked = append(revoked, sessionID)
					return nil
				},
			}
			reg := newSessionRegistry(t, mgr)

			result, err := reg.executeIAMSessionRevokeAll(sessionCallerCtx(), args)
			require.NoError(t, err)
			assert.Equal(t, uint64(10001), gotUser)
			assert.Equal(t, sessionCallerTenant, gotTenant)
			assert.Equal(t, []string{"sess-1"}, revoked)

			resultMap, ok := result.(map[string]interface{})
			require.True(t, ok)
			assert.Equal(t, true, resultMap["revoked"])
		})
	}
}

func TestExecuteIAMSessionRevokeAll_RefusesForeignOwner(t *testing.T) {
	argSets := map[string]map[string]interface{}{
		"other user_id":   {"tenant_id": sessionCallerTenant, "user_id": "30001"},
		"other tenant_id": {"tenant_id": "t1", "user_id": sessionCallerID},
	}
	for name, args := range argSets {
		t.Run(name, func(t *testing.T) {
			mgr := &mockSessionManager{
				revokeAllFn: func(_ context.Context, _ uint64, _ string) error {
					t.Fatal("another user's sessions must never be revoked")
					return nil
				},
				listFn: func(_ context.Context, _ uint64, _ string) ([]*iam.SessionExt, error) {
					t.Fatal("another user's sessions must never be listed for revoking")
					return nil, nil
				},
				revokeFn: func(_ context.Context, _ string) error {
					t.Fatal("another user's sessions must never be revoked")
					return nil
				},
			}
			reg := newSessionRegistry(t, mgr)

			_, err := reg.executeIAMSessionRevokeAll(sessionCallerCtx(), args)
			requireForbidden(t, err)
		})
	}
}

func TestExecuteIAMSessionRevokeAll_RefusesNoCaller(t *testing.T) {
	for name, ctx := range noCallerContexts() {
		t.Run(name, func(t *testing.T) {
			mgr := &mockSessionManager{
				revokeAllFn: func(_ context.Context, _ uint64, _ string) error {
					t.Fatal("a call with no caller must never revoke")
					return nil
				},
				listFn: func(_ context.Context, _ uint64, _ string) ([]*iam.SessionExt, error) {
					t.Fatal("a call with no caller must never list sessions for revoking")
					return nil, nil
				},
				revokeFn: func(_ context.Context, _ string) error {
					t.Fatal("a call with no caller must never revoke")
					return nil
				},
			}
			reg := newSessionRegistry(t, mgr)

			_, err := reg.executeIAMSessionRevokeAll(ctx, map[string]interface{}{})
			requireForbidden(t, err)
		})
	}
}

func TestExecuteIAMSessionRevokeAll_Error(t *testing.T) {
	mgr := &mockSessionManager{
		revokeFn: func(_ context.Context, _ string) error {
			return errors.New("revoke all failed")
		},
	}
	reg := newSessionRegistry(t, mgr)

	_, err := reg.executeIAMSessionRevokeAll(sessionCallerCtx(), map[string]interface{}{})
	require.Error(t, err)
	assert.NotContains(t, err.Error(), "revoke all failed")
	requireErrorCode(t, err, qberrors.ErrInternal)
}

// =============================================================================
// Session Revoke Others Tests
// =============================================================================

// ownSessionGetter returns the caller's own session for every id the
// default Get knows, and answers any other id as not found.
func ownSessionGetter(_ context.Context, id string) (*iam.SessionExt, error) {
	if !defaultSessionIDs[id] {
		return nil, iam.ErrSessionNotFound
	}
	return hashedSession(id, 10001, sessionCallerTenant), nil
}

func TestExecuteIAMSessionRevokeOthers_Success(t *testing.T) {
	argSets := map[string]map[string]interface{}{
		// The SDK sends only tenant_id and keep_session_id.
		"SDK request":      {"tenant_id": sessionCallerTenant, "keep_session_id": "sess-keep"},
		"keep only":        {"keep_session_id": "sess-keep"},
		"caller's own IDs": {"tenant_id": sessionCallerTenant, "user_id": sessionCallerID, "keep_session_id": "sess-keep"},
	}
	for name, args := range argSets {
		t.Run(name, func(t *testing.T) {
			var gotUser uint64
			var gotTenant string
			var looked, revoked []string
			mgr := &mockSessionManager{
				getFn: func(ctx context.Context, id string) (*iam.SessionExt, error) {
					looked = append(looked, id)
					return ownSessionGetter(ctx, id)
				},
				listFn: func(_ context.Context, userID uint64, tenantID string) ([]*iam.SessionExt, error) {
					gotUser, gotTenant = userID, tenantID
					return []*iam.SessionExt{
						hashedSession("sess-keep", userID, tenantID),
						hashedSession("sess-1", userID, tenantID),
					}, nil
				},
				revokeFn: func(_ context.Context, sessionID string) error {
					revoked = append(revoked, sessionID)
					return nil
				},
			}
			reg := newSessionRegistry(t, mgr)

			result, err := reg.executeIAMSessionRevokeOthers(sessionCallerCtx(), args)
			require.NoError(t, err)
			assert.Equal(t, uint64(10001), gotUser)
			assert.Equal(t, sessionCallerTenant, gotTenant)
			assert.Contains(t, looked, "sess-keep")
			assert.Equal(t, []string{"sess-1"}, revoked)

			resultMap, ok := result.(map[string]interface{})
			require.True(t, ok)
			assert.Equal(t, true, resultMap["revoked"])
		})
	}
}

func TestExecuteIAMSessionRevokeOthers_RefusesForeignOwner(t *testing.T) {
	argSets := map[string]map[string]interface{}{
		"other user_id":   {"tenant_id": sessionCallerTenant, "user_id": "30001", "keep_session_id": "sess-keep"},
		"other tenant_id": {"tenant_id": "t1", "user_id": sessionCallerID, "keep_session_id": "sess-keep"},
	}
	for name, args := range argSets {
		t.Run(name, func(t *testing.T) {
			mgr := &mockSessionManager{
				getFn: ownSessionGetter,
				revokeExceptFn: func(_ context.Context, _ uint64, _, _ string) error {
					t.Fatal("another user's sessions must never be revoked")
					return nil
				},
				revokeFn: func(_ context.Context, _ string) error {
					t.Fatal("another user's sessions must never be revoked")
					return nil
				},
			}
			reg := newSessionRegistry(t, mgr)

			_, err := reg.executeIAMSessionRevokeOthers(sessionCallerCtx(), args)
			requireForbidden(t, err)
		})
	}
}

func TestExecuteIAMSessionRevokeOthers_RefusesForeignKeepSession(t *testing.T) {
	mgr := &mockSessionManager{
		getFn: func(_ context.Context, id string) (*iam.SessionExt, error) {
			return hashedSession(id, 20002, sessionCallerTenant), nil
		},
		revokeExceptFn: func(_ context.Context, _ uint64, _, _ string) error {
			t.Fatal("a foreign keep session must never drive a revoke")
			return nil
		},
		revokeFn: func(_ context.Context, _ string) error {
			t.Fatal("a foreign keep session must never drive a revoke")
			return nil
		},
	}
	reg := newSessionRegistry(t, mgr)

	_, err := reg.executeIAMSessionRevokeOthers(sessionCallerCtx(), map[string]interface{}{
		"keep_session_id": "sess-x",
	})
	requireForbidden(t, err)
}

func TestExecuteIAMSessionRevokeOthers_RefusesNoCaller(t *testing.T) {
	for name, ctx := range noCallerContexts() {
		t.Run(name, func(t *testing.T) {
			mgr := &mockSessionManager{
				getFn: ownSessionGetter,
				revokeExceptFn: func(_ context.Context, _ uint64, _, _ string) error {
					t.Fatal("a call with no caller must never revoke")
					return nil
				},
				revokeFn: func(_ context.Context, _ string) error {
					t.Fatal("a call with no caller must never revoke")
					return nil
				},
			}
			reg := newSessionRegistry(t, mgr)

			_, err := reg.executeIAMSessionRevokeOthers(ctx, map[string]interface{}{
				"tenant_id": "t1", "user_id": "30001", "keep_session_id": "sess-keep",
			})
			requireForbidden(t, err)
		})
	}
}

func TestExecuteIAMSessionRevokeOthers_Error(t *testing.T) {
	mgr := &mockSessionManager{
		getFn: ownSessionGetter,
		revokeFn: func(_ context.Context, _ string) error {
			return errors.New("revoke others failed")
		},
	}
	reg := newSessionRegistry(t, mgr)

	_, err := reg.executeIAMSessionRevokeOthers(sessionCallerCtx(), map[string]interface{}{
		"keep_session_id": "sess-keep",
	})
	require.Error(t, err)
	assert.NotContains(t, err.Error(), "revoke others failed")
	requireErrorCode(t, err, qberrors.ErrInternal)
}

func TestExecuteIAMSessionRevokeOthers_RequiresOnlyKeepSession(t *testing.T) {
	reg := newSessionRegistry(t, &mockSessionManager{})
	reg.registerSessionTools()
	for _, tool := range reg.tools {
		if tool.Name == "quicbaas_iam_session_revoke_others" {
			assert.Equal(t, []string{"keep_session_id"}, tool.InputSchema["required"])
			return
		}
	}
	t.Fatal("quicbaas_iam_session_revoke_others is not registered")
}

// =============================================================================
// Session Touch Tests
// =============================================================================

func TestExecuteIAMSessionTouch_Success(t *testing.T) {
	var touchedID string
	mgr := &mockSessionManager{
		updateActivityFn: func(_ context.Context, sessionID string) error {
			touchedID = sessionID
			return nil
		},
		createFn: func(_ context.Context, _ *iam.SessionExt) error {
			t.Fatal("Touch must not call Create")
			return nil
		},
	}
	reg := newSessionRegistry(t, mgr)

	result, err := reg.executeIAMSessionTouch(sessionCallerCtx(), map[string]interface{}{
		"session_id": "sess-123",
	})
	require.NoError(t, err)
	require.NotNil(t, result)
	assert.Equal(t, "sess-123", touchedID)

	resultMap, ok := result.(map[string]interface{})
	require.True(t, ok)
	assert.Equal(t, true, resultMap["touched"])
	assert.Contains(t, resultMap, "timestamp")
}

func TestExecuteIAMSessionTouch_EmptySessionID(t *testing.T) {
	mgr := &mockSessionManager{
		updateActivityFn: func(_ context.Context, _ string) error {
			t.Fatal("an empty session_id must be refused before any service call")
			return nil
		},
	}
	reg := newSessionRegistry(t, mgr)

	_, err := reg.executeIAMSessionTouch(context.Background(), map[string]interface{}{})
	require.Error(t, err)
	var qbErr *qberrors.QBError
	require.ErrorAs(t, err, &qbErr)
	assert.Equal(t, qberrors.ErrInvalidInput, qbErr.Code)
}

func TestExecuteIAMSessionTouch_UpdateActivityError(t *testing.T) {
	mgr := &mockSessionManager{
		updateActivityFn: func(_ context.Context, _ string) error {
			return iam.ErrSessionExpired
		},
	}
	reg := newSessionRegistry(t, mgr)

	_, err := reg.executeIAMSessionTouch(sessionCallerCtx(), map[string]interface{}{
		"session_id": "sess-123",
	})
	assert.ErrorIs(t, err, iam.ErrSessionExpired)
}

// Touch checks owner and tenant like get and revoke: a caller cannot keep
// another principal's session alive (go-quicbaas#1633).
func TestExecuteIAMSessionTouch_RefusesForeignSession(t *testing.T) {
	foreign := map[string]*iam.SessionExt{
		"other user":   hashedSession("sess-x", 20002, sessionCallerTenant),
		"other tenant": hashedSession("sess-x", 10001, "tenant-2"),
	}
	for name, session := range foreign {
		t.Run(name, func(t *testing.T) {
			mgr := &mockSessionManager{
				getFn: func(_ context.Context, _ string) (*iam.SessionExt, error) {
					return session, nil
				},
				updateActivityFn: func(_ context.Context, _ string) error {
					t.Fatal("another principal's session must never be touched")
					return nil
				},
			}
			reg := newSessionRegistry(t, mgr)

			_, err := reg.executeIAMSessionTouch(sessionCallerCtx(), map[string]interface{}{
				"session_id": "sess-x",
			})
			requireForbidden(t, err)
		})
	}
}

func TestExecuteIAMSessionTouch_RefusesNoCaller(t *testing.T) {
	mgr := &mockSessionManager{
		updateActivityFn: func(_ context.Context, _ string) error {
			t.Fatal("an anonymous caller must never touch a session")
			return nil
		},
	}
	reg := newSessionRegistry(t, mgr)

	_, err := reg.executeIAMSessionTouch(context.Background(), map[string]interface{}{
		"session_id": "sess-123",
	})
	require.Error(t, err)
}

// sessionCalls records what the session manager was asked to do.
type sessionCalls struct {
	listed     []uint64
	revoked    []string
	revokedAll []uint64
}

// recordingSessionManager serves session "s-1", owned by 10001 in tenant-1,
// and records every list, revoke and revoke-all call.
func recordingSessionManager(t *testing.T, calls *sessionCalls) *mockSessionManager {
	return &mockSessionManager{
		listFn: func(_ context.Context, userID uint64, tenantID string) ([]*iam.SessionExt, error) {
			assert.Equal(t, sessionCallerTenant, tenantID)
			calls.listed = append(calls.listed, userID)
			return []*iam.SessionExt{hashedSession("s-own", userID, tenantID)}, nil
		},
		getFn: func(_ context.Context, sessionID string) (*iam.SessionExt, error) {
			// Like the real manager, an unknown id is not found.
			if sessionID != "s-1" && sessionID != "s-own" {
				return nil, iam.ErrSessionNotFound
			}
			return hashedSession(sessionID, 10001, sessionCallerTenant), nil
		},
		revokeFn: func(_ context.Context, sessionID string) error {
			calls.revoked = append(calls.revoked, sessionID)
			return nil
		},
		revokeAllFn: func(_ context.Context, userID uint64, tenantID string) error {
			assert.Equal(t, sessionCallerTenant, tenantID)
			calls.revokedAll = append(calls.revokedAll, userID)
			return nil
		},
	}
}

// TestSessionTools_ResolveVerifiedAccount drives callers built the way
// upstreamToolContext builds them, where Subject.ID is the login name, and
// checks every tool acts on the resolved account, never on that name.
func TestSessionTools_ResolveVerifiedAccount(t *testing.T) {
	callerCtx := func(name string, marked bool, uid uint64) context.Context {
		identity := &qrdbsdk.Identity{Subject: name, TenantID: sessionCallerTenant}
		if marked {
			identity = auth.MarkTokenSubject(identity, uid)
		}
		return upstreamToolContext(qrdbsdk.WithIdentity(context.Background(), identity))
	}
	session := map[string]interface{}{"session_id": "s-1"}
	ownAccount := map[string]interface{}{"user_id": "10001"}

	allowed := map[string]context.Context{
		"alice":                   callerCtx("alice", false, 0),
		"alice token":             callerCtx("alice", true, 10001),
		"alice@example.com":       callerCtx("alice@example.com", false, 0),
		"alice@example.com token": callerCtx("alice@example.com", true, 10001),
	}
	for name, ctx := range allowed {
		t.Run("allowed "+name, func(t *testing.T) {
			calls := &sessionCalls{}
			reg := newSessionRegistry(t, recordingSessionManager(t, calls))

			_, err := reg.executeIAMSessionList(ctx, map[string]interface{}{})
			require.NoError(t, err)
			_, err = reg.executeIAMSessionList(ctx, ownAccount)
			require.NoError(t, err)
			_, err = reg.executeIAMSessionGet(ctx, session)
			require.NoError(t, err)
			_, err = reg.executeIAMSessionRevoke(ctx, session)
			require.NoError(t, err)
			_, err = reg.executeIAMSessionRevokeAll(ctx, map[string]interface{}{})
			require.NoError(t, err)
			_, err = reg.executeIAMSessionRevokeAll(ctx, ownAccount)
			require.NoError(t, err)

			// The two list calls, then the record listing of each revoke-all:
			// every one is the resolved account's.
			assert.Equal(t, []uint64{10001, 10001, 10001, 10001}, calls.listed)
			assert.Equal(t, []string{"s-1", "s-own", "s-own"}, calls.revoked)
			// Revoke-all ends the account's sessions one by one through the
			// session ender, never through RevokeAllForUser.
			assert.Empty(t, calls.revokedAll)
		})
	}

	t.Run("denied numeric name of another account", func(t *testing.T) {
		ctx := callerCtx("10001", true, 20002)
		calls := &sessionCalls{}
		reg := newSessionRegistry(t, recordingSessionManager(t, calls))

		_, err := reg.executeIAMSessionList(ctx, map[string]interface{}{})
		require.NoError(t, err)
		_, err = reg.executeIAMSessionList(ctx, ownAccount)
		requireForbidden(t, err)
		_, err = reg.executeIAMSessionRevokeAll(ctx, ownAccount)
		requireForbidden(t, err)
		_, err = reg.executeIAMSessionGet(ctx, session)
		requireForbidden(t, err)
		_, err = reg.executeIAMSessionRevoke(ctx, session)
		requireForbidden(t, err)

		assert.Equal(t, []uint64{20002}, calls.listed)
		assert.Empty(t, calls.revoked)
		assert.Empty(t, calls.revokedAll)
	})

	t.Run("denied unmapped numeric name", func(t *testing.T) {
		ctx := callerCtx("10001", false, 0)
		calls := &sessionCalls{}
		reg := newSessionRegistry(t, recordingSessionManager(t, calls))

		_, err := reg.executeIAMSessionList(ctx, map[string]interface{}{})
		requireForbidden(t, err)
		_, err = reg.executeIAMSessionGet(ctx, session)
		requireForbidden(t, err)
		_, err = reg.executeIAMSessionRevoke(ctx, session)
		requireForbidden(t, err)
		_, err = reg.executeIAMSessionRevokeAll(ctx, map[string]interface{}{})
		requireForbidden(t, err)

		assert.Empty(t, calls.listed)
		assert.Empty(t, calls.revoked)
		assert.Empty(t, calls.revokedAll)
	})
}
