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

// RevokeOtherSessions with a kept id that has no record hands the caller's
// account, not its subject, and the kept id to the ender, and reports its
// count.
func TestRevokeOtherSessions_NotFoundEndsOtherSessions(t *testing.T) {
	srv, svc := newTestSessionServer(t)
	svc.CreateTestSession("tenant-1", 10001)
	ender := &recordingSessionEnder{count: 3}
	srv = srv.WithSessionEnder(ender)

	resp, err := srv.RevokeOtherSessions(sessionOwnerContext("tenant-1", 10001), &iampb.RevokeOtherSessionsRequest{
		TenantId:      "tenant-1",
		KeepSessionId: "sid-of-the-current-bearer",
	})
	require.NoError(t, err)
	assert.Equal(t, []endCall{{verb: "EndOtherSessions", tenantID: "tenant-1", uid: 10001, sessionID: "sid-of-the-current-bearer"}}, ender.calls,
		"the pass is scoped to the caller's account, not its subject")
	assert.Equal(t, int32(3), resp.RevokedCount)
}

func TestRevokeOtherSessions_FoundEndsOtherSessions(t *testing.T) {
	srv, svc := newTestSessionServer(t)
	keep := svc.CreateTestSession("tenant-1", 10001)
	ender := &recordingSessionEnder{count: 2}
	srv = srv.WithSessionEnder(ender)

	resp, err := srv.RevokeOtherSessions(sessionOwnerContext("tenant-1", 10001), &iampb.RevokeOtherSessionsRequest{
		TenantId:      "tenant-1",
		KeepSessionId: keep.ID,
	})
	require.NoError(t, err)
	assert.Equal(t, []endCall{{verb: "EndOtherSessions", tenantID: "tenant-1", uid: 10001, sessionID: keep.ID}}, ender.calls)
	assert.Equal(t, int32(2), resp.RevokedCount)
}

// Logout-all ends the sessions of the caller's account in one call and makes
// no subject-wide pass: a subject string can name another account or
// principal (review finding 2). It reports the ender's count.
func TestRevokeAllSessions_MakesNoSubjectBearerPass(t *testing.T) {
	srv, svc := newTestSessionServer(t)
	svc.CreateTestSession("tenant-1", 10001)
	ender := &recordingSessionEnder{count: 6}
	srv = srv.WithSessionEnder(ender)

	resp, err := srv.RevokeAllSessions(sessionOwnerContext("tenant-1", 10001), &iampb.RevokeAllSessionsRequest{
		TenantId: "tenant-1",
	})
	require.NoError(t, err)
	assert.Equal(t, []endCall{{verb: "EndUserSessions", tenantID: "tenant-1", uid: 10001}}, ender.calls,
		"logout-all must not sweep sessions outside the owner pass")
	assert.Equal(t, int32(6), resp.RevokedCount)
}

// A failed owner pass is reported, and the caller's session records stay in
// place.
func TestRevokeAllSessions_CredentialFailureKeepsSessionRecords(t *testing.T) {
	srv, svc := newTestSessionServer(t)
	kept := svc.CreateTestSession("tenant-1", 10001)
	srv = srv.WithSessionEnder(&recordingSessionEnder{err: errors.New("token store down")})

	_, err := srv.RevokeAllSessions(sessionOwnerContext("tenant-1", 10001), &iampb.RevokeAllSessionsRequest{
		TenantId: "tenant-1",
	})
	require.Equal(t, codes.Internal, status.Code(err), "err = %v", err)
	_, err = svc.GetSession(context.Background(), kept.ID)
	require.NoError(t, err, "a failed credential revocation must leave the session records")
}

// Without a session ender, logout-all refuses and deletes nothing.
func TestRevokeAllSessions_NoEnderRefuses(t *testing.T) {
	svc := NewMemorySessionService()
	kept := svc.CreateTestSession("tenant-1", 10001)
	srv := NewSessionServer(svc, userIDCallerAccounts{}, newTestSessionLogger())

	_, err := srv.RevokeAllSessions(sessionOwnerContext("tenant-1", 10001), &iampb.RevokeAllSessionsRequest{TenantId: "tenant-1"})
	assert.Equal(t, codes.FailedPrecondition, status.Code(err), "err = %v", err)
	_, err = svc.GetSession(context.Background(), kept.ID)
	require.NoError(t, err)
}

func TestRevokeOtherSessions_NoEnderRefuses(t *testing.T) {
	svc := NewMemorySessionService()
	kept := svc.CreateTestSession("tenant-1", 10001)
	srv := NewSessionServer(svc, userIDCallerAccounts{}, newTestSessionLogger())

	resp, err := srv.RevokeOtherSessions(sessionOwnerContext("tenant-1", 10001), &iampb.RevokeOtherSessionsRequest{
		TenantId:      "tenant-1",
		KeepSessionId: "sid-of-the-current-bearer",
	})
	require.Error(t, err)
	assert.Nil(t, resp)
	assert.Equal(t, codes.FailedPrecondition, status.Code(err))
	_, err = svc.GetSession(context.Background(), kept.ID)
	require.NoError(t, err)
}
