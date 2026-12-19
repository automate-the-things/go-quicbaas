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

//go:build !integration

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
)

// fakeBearerRevoker records the call it receives and answers with count.
type fakeBearerRevoker struct {
	calls   int
	tenant  string
	subject string
	keep    string
	count   int
	err     error
}

func (f *fakeBearerRevoker) RevokeSubjectBearers(_ context.Context, tenantID, subject, keepSessionID string) (int, error) {
	f.calls++
	f.tenant, f.subject, f.keep = tenantID, subject, keepSessionID
	return f.count, f.err
}

func TestRevokeOtherSessions_NotFoundRevokesOtherBearers(t *testing.T) {
	srv, svc := newTestSessionServer(t)
	svc.CreateTestSession("tenant-1", 10001)
	revoker := &fakeBearerRevoker{count: 3}
	srv = srv.WithBearerRevoker(revoker)

	resp, err := srv.RevokeOtherSessions(sessionOwnerContext("tenant-1", 10001), &iampb.RevokeOtherSessionsRequest{
		TenantId:      "tenant-1",
		KeepSessionId: "sid-of-the-current-bearer",
	})
	require.NoError(t, err)
	assert.Equal(t, 1, revoker.calls)
	assert.Equal(t, "tenant-1", revoker.tenant)
	assert.Equal(t, "10001", revoker.subject)
	assert.Equal(t, "sid-of-the-current-bearer", revoker.keep)
	assert.Equal(t, int32(1+3), resp.RevokedCount)
}

func TestRevokeOtherSessions_FoundRevokesOtherBearers(t *testing.T) {
	srv, svc := newTestSessionServer(t)
	keep := svc.CreateTestSession("tenant-1", 10001)
	revoker := &fakeBearerRevoker{count: 2}
	srv = srv.WithBearerRevoker(revoker)

	resp, err := srv.RevokeOtherSessions(sessionOwnerContext("tenant-1", 10001), &iampb.RevokeOtherSessionsRequest{
		TenantId:      "tenant-1",
		KeepSessionId: keep.ID,
	})
	require.NoError(t, err)
	assert.Equal(t, 1, revoker.calls)
	assert.Equal(t, keep.ID, revoker.keep)
	assert.Equal(t, int32(2), resp.RevokedCount)
}

// Logout-all ends the tokens the caller's account owns, then sweeps the
// caller's bearers by subject, keeping none, so a token issued before tokens
// recorded their owner is ended too. It reports both passes plus the session
// records it deleted.
func TestRevokeAllSessions_SweepsTheCallersBearersBySubject(t *testing.T) {
	srv, svc := newTestSessionServer(t)
	svc.CreateTestSession("tenant-1", 10001)
	credentials := &recordingCredentialRevoker{count: 5}
	bearers := &fakeBearerRevoker{count: 7}
	srv = srv.WithCredentialRevoker(credentials).WithBearerRevoker(bearers)

	resp, err := srv.RevokeAllSessions(sessionOwnerContext("tenant-1", 10001), &iampb.RevokeAllSessionsRequest{
		TenantId: "tenant-1",
	})
	require.NoError(t, err)
	assert.Equal(t, []revokeCall{{tenantID: "tenant-1", uid: 10001}}, credentials.calls)
	assert.Equal(t, 1, bearers.calls, "logout-all sweeps the caller's bearers by subject")
	assert.Equal(t, "tenant-1", bearers.tenant)
	assert.Equal(t, "10001", bearers.subject)
	assert.Empty(t, bearers.keep, "logout-all keeps no bearer")
	assert.Equal(t, int32(5+7+1), resp.RevokedCount)
}

// A failed subject-wide bearer pass is reported, and the caller's session
// records stay in place.
func TestRevokeAllSessions_BearerSweepFailureKeepsSessionRecords(t *testing.T) {
	srv, svc := newTestSessionServer(t)
	kept := svc.CreateTestSession("tenant-1", 10001)
	srv = srv.WithCredentialRevoker(&recordingCredentialRevoker{}).
		WithBearerRevoker(&fakeBearerRevoker{err: errors.New("token store down")})

	_, err := srv.RevokeAllSessions(sessionOwnerContext("tenant-1", 10001), &iampb.RevokeAllSessionsRequest{
		TenantId: "tenant-1",
	})
	require.Equal(t, codes.Internal, status.Code(err), "err = %v", err)
	_, err = svc.GetSession(context.Background(), kept.ID)
	require.NoError(t, err, "a failed bearer sweep must leave the session records")
}

// Without a credential revoker, logout-all refuses even when a bearer
// revoker is configured: a bearer pass alone leaves refresh credentials.
func TestRevokeAllSessions_BearerRevokerAloneRefuses(t *testing.T) {
	svc := NewMemorySessionService()
	svc.CreateTestSession("tenant-1", 10001)
	srv := NewSessionServer(svc, userIDCallerAccounts{}, newTestSessionLogger()).WithBearerRevoker(&fakeBearerRevoker{})

	_, err := srv.RevokeAllSessions(sessionOwnerContext("tenant-1", 10001), &iampb.RevokeAllSessionsRequest{TenantId: "tenant-1"})
	assert.Equal(t, codes.FailedPrecondition, status.Code(err), "err = %v", err)
}

func TestRevokeOtherSessions_NoBearerRevokerRefuses(t *testing.T) {
	srv, svc := newTestSessionServer(t)
	svc.CreateTestSession("tenant-1", 10001)

	resp, err := srv.RevokeOtherSessions(sessionOwnerContext("tenant-1", 10001), &iampb.RevokeOtherSessionsRequest{
		TenantId:      "tenant-1",
		KeepSessionId: "sid-of-the-current-bearer",
	})
	require.Error(t, err)
	assert.Nil(t, resp)
	assert.Equal(t, codes.FailedPrecondition, status.Code(err))
}
