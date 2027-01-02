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
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	iampb "github.com/jeremyhahn/go-quicbaas/api/proto/iam"
	qberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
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

// A negative limit or offset is an invalid argument, and the service is not
// asked.
func TestSessionServerErrors_ListSessions_NegativePage(t *testing.T) {
	srv := newMockSessionServer(t, &mockSessionService{
		listSessionsFunc: func(_ context.Context, _ string, _ uint64, _, _ int) ([]*iam.Session, int, error) {
			t.Error("the service was asked for a negative page")
			return nil, 0, nil
		},
	})
	for field, req := range map[string]*iampb.ListSessionsRequest{
		"limit":  {Limit: -1},
		"offset": {Limit: 10, Offset: -1},
	} {
		_, err := srv.ListSessions(sessionOwnerContext("tenant-1", 10001), req)
		assert.Equal(t, codes.InvalidArgument, status.Code(err), "%s: %v", field, err)
		assert.ErrorContains(t, err, field+" must not be negative")
	}
}

// Both session services refuse a negative page with a typed error.
func TestSessionServices_NegativePage(t *testing.T) {
	for name, svc := range map[string]SessionService{
		"adapter": NewSessionServiceAdapter(iam.NewMemorySessionStorage()),
		"memory":  NewMemorySessionService(),
	} {
		for field, page := range map[string][2]int{"limit": {-1, 0}, "offset": {0, -1}} {
			_, _, err := svc.ListSessions(context.Background(), "tenant-1", 10001, page[0], page[1])
			var pageErr *SessionPageError
			require.ErrorAs(t, err, &pageErr, "%s %s", name, field)
			assert.Equal(t, field, pageErr.Field, name)
		}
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

// storeFailures are the shapes a failing session store answers with, each
// with the same cause.
func storeFailures() map[string]error {
	return map[string]error{
		"plain":          errors.New("disk on fire"),
		"bare status":    status.Error(codes.Unavailable, "disk on fire"),
		"wrapped status": fmt.Errorf("shard 9: %w", status.Error(codes.Unavailable, "disk on fire")),
		"coded":          &qberrors.QBError{Code: qberrors.ErrStorage, Op: "kv.get", Err: errors.New("disk on fire")},
	}
}

// A failing store is internal, with no cause in the answer.
func TestSessionServerErrors_ListSessions_HidesTheCause(t *testing.T) {
	for name, cause := range storeFailures() {
		t.Run(name, func(t *testing.T) {
			srv := newMockSessionServer(t, &mockSessionService{
				listSessionsFunc: func(context.Context, string, uint64, int, int) ([]*iam.Session, int, error) {
					return nil, 0, cause
				},
			})
			_, err := srv.ListSessions(sessionOwnerContext("tenant-1", 10001), &iampb.ListSessionsRequest{})
			assert.Equal(t, codes.Internal, status.Code(err))
			assert.Equal(t, "failed to list sessions", status.Convert(err).Message())
		})
	}
}

// A failing store never reads as a session that is not there.
func TestSessionServerErrors_GetSession_FailingStoreIsNotNotFound(t *testing.T) {
	for name, cause := range storeFailures() {
		t.Run(name, func(t *testing.T) {
			srv := newMockSessionServer(t, &mockSessionService{
				getSessionFunc: func(context.Context, string) (*iam.Session, error) { return nil, cause },
			})
			_, err := srv.GetSession(sessionOwnerContext("tenant-1", 10001), &iampb.GetSessionRequest{SessionId: "sess-1"})
			assert.Equal(t, codes.Internal, status.Code(err))
			assert.Equal(t, "failed to get session", status.Convert(err).Message())
		})
	}
}

func TestSessionServerErrors_GetSession_NotFoundHidesTheCause(t *testing.T) {
	for name, cause := range map[string]error{
		"session manager": fmt.Errorf("shard 9: %w", iam.ErrSessionNotFound),
		"session storage": iam.NewIAMError(iam.ErrUserNotFound, "shard 9", "session not found", nil),
		"status":          status.Error(codes.NotFound, "shard 9"),
	} {
		t.Run(name, func(t *testing.T) {
			srv := newMockSessionServer(t, &mockSessionService{
				getSessionFunc: func(context.Context, string) (*iam.Session, error) { return nil, cause },
			})
			_, err := srv.GetSession(sessionOwnerContext("tenant-1", 10001), &iampb.GetSessionRequest{SessionId: "sess-1"})
			assert.Equal(t, codes.NotFound, status.Code(err))
			assert.Equal(t, "session not found", status.Convert(err).Message())
		})
	}
}

// failingCallerAccounts cannot resolve any caller.
type failingCallerAccounts struct{ err error }

func (f failingCallerAccounts) ResolveCallerAccount(context.Context, interfaces.Subject) (uint64, error) {
	return 0, f.err
}

// A caller whose account cannot be read keeps the code of the failure; the
// cause stays out of the answer.
func TestSessionServerErrors_CallerResolutionHidesTheCause(t *testing.T) {
	want := map[string]codes.Code{
		"plain": codes.Internal, "bare status": codes.Unavailable, "wrapped status": codes.Unavailable,
		"coded": status.Code(toProtoError(storeFailures()["coded"])),
	}
	for name, cause := range storeFailures() {
		t.Run(name, func(t *testing.T) {
			srv := newMockSessionServer(t, &mockSessionService{})
			srv.callers = failingCallerAccounts{err: cause}
			_, err := srv.ListSessions(sessionOwnerContext("tenant-1", 10001), &iampb.ListSessionsRequest{})
			assert.Equal(t, want[name], status.Code(err))
			assert.Equal(t, "failed to resolve the caller", status.Convert(err).Message())
		})
	}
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
