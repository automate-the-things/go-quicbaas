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
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	iampb "github.com/jeremyhahn/go-quicbaas/api/proto/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/logger"
)

// mockSessionService implements SessionService for testing error paths.
type mockSessionService struct {
	listSessionsFunc func(ctx context.Context, tenantID string, userID uint64, limit, offset int) ([]*iam.Session, int, error)
	getSessionFunc   func(ctx context.Context, sessionID string) (*iam.Session, error)
}

func (m *mockSessionService) ListSessions(ctx context.Context, tenantID string, userID uint64, limit, offset int) ([]*iam.Session, int, error) {
	if m.listSessionsFunc != nil {
		return m.listSessionsFunc(ctx, tenantID, userID, limit, offset)
	}
	return nil, 0, nil
}

func (m *mockSessionService) GetSession(ctx context.Context, sessionID string) (*iam.Session, error) {
	if m.getSessionFunc != nil {
		return m.getSessionFunc(ctx, sessionID)
	}
	return nil, errors.New("not found")
}

func newMockSessionServer(t *testing.T, svc SessionService) *SessionServer {
	t.Helper()
	log, err := logger.New(logger.LogConfig{Level: "error", Format: "json", Output: "stderr"})
	require.NoError(t, err)
	return NewSessionServer(svc, userIDCallerAccounts{}, log).WithSessionEnder(&recordingSessionEnder{})
}

// sessionOwnedBy answers GetSession with a session of the given owner, so a
// call by that owner passes the ownership check and reaches the service.
func sessionOwnedBy(tenantID string, userID uint64) func(context.Context, string) (*iam.Session, error) {
	return func(_ context.Context, sessionID string) (*iam.Session, error) {
		return &iam.Session{ID: sessionID, TenantID: tenantID, UserID: userID}, nil
	}
}

func TestSessionServerErrors_ListSessions_ServiceError(t *testing.T) {
	svc := &mockSessionService{
		listSessionsFunc: func(_ context.Context, _ string, _ uint64, _, _ int) ([]*iam.Session, int, error) {
			return nil, 0, errors.New("database unavailable")
		},
	}
	srv := newMockSessionServer(t, svc)

	_, err := srv.ListSessions(sessionOwnerContext("tenant-1", 10001), &iampb.ListSessionsRequest{
		TenantId: "tenant-1",
	})
	require.Error(t, err)
	assert.Equal(t, codes.Internal, status.Code(err))
}

// newFailingEnderServer is a SessionServer whose session ender fails with err.
func newFailingEnderServer(t *testing.T, svc SessionService, err error) *SessionServer {
	t.Helper()
	return newMockSessionServer(t, svc).WithSessionEnder(&recordingSessionEnder{err: err})
}

func TestSessionServerErrors_RevokeSession_ServiceError(t *testing.T) {
	svc := &mockSessionService{getSessionFunc: sessionOwnedBy("tenant-1", 10001)}
	srv := newFailingEnderServer(t, svc, errors.New("revoke failed"))

	_, err := srv.RevokeSession(sessionOwnerContext("tenant-1", 10001), &iampb.RevokeSessionRequest{
		SessionId: "sess-1",
	})
	require.Error(t, err)
	assert.Equal(t, codes.Internal, status.Code(err))
}

func TestSessionServerErrors_RevokeAllSessions_ServiceError(t *testing.T) {
	srv := newFailingEnderServer(t, &mockSessionService{}, errors.New("revoke all failed"))

	_, err := srv.RevokeAllSessions(sessionOwnerContext("tenant-1", 10001), &iampb.RevokeAllSessionsRequest{
		TenantId: "tenant-1",
		UserId:   "10001",
	})
	require.Error(t, err)
	assert.Equal(t, codes.Internal, status.Code(err))
}

func TestSessionServerErrors_RevokeOtherSessions_ServiceError(t *testing.T) {
	svc := &mockSessionService{getSessionFunc: sessionOwnedBy("tenant-1", 10001)}
	srv := newFailingEnderServer(t, svc, errors.New("revoke other failed"))

	_, err := srv.RevokeOtherSessions(sessionOwnerContext("tenant-1", 10001), &iampb.RevokeOtherSessionsRequest{
		TenantId:      "tenant-1",
		KeepSessionId: "sess-keep",
	})
	require.Error(t, err)
	assert.Equal(t, codes.Internal, status.Code(err))
}
