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
)

func (s *endTokenStorage) ListTokensByOwner(ctx context.Context, tenantID string, uid uint64) ([]*iam.Token, error) {
	if s.listErr != nil {
		return nil, s.listErr
	}
	return s.MemoryStorage.ListTokensByOwner(ctx, tenantID, uid)
}

// list returns the IDs of the sessions the caller is shown.
func (f *endFixture) list() []string {
	f.t.Helper()
	resp, err := f.server.ListSessions(endCaller(), &iampb.ListSessionsRequest{})
	require.NoError(f.t, err)
	ids := make([]string, 0, len(resp.GetSessions()))
	for _, session := range resp.GetSessions() {
		ids = append(ids, session.GetId())
	}
	return ids
}

// A session that only a login created is listed, read by the ID from the list
// and ended by it; an ended one and another account's are not listed.
func TestSessionList_LoginWithoutRecord(t *testing.T) {
	f := newEndFixture(t)
	access, refresh := f.login(endSubject, endUserID, "sid-a")
	f.login(endOtherSubject, endOtherUserID, "sid-o")

	ids := f.list()
	require.Len(t, ids, 1)
	got, err := f.server.GetSession(endCaller(), &iampb.GetSessionRequest{SessionId: ids[0]})
	require.NoError(t, err)
	assert.Equal(t, ids[0], got.GetId())
	assert.NotNil(t, got.GetExpiresAt())
	refresh = f.requireLive("listed session", access, refresh)

	ids = f.list()
	require.Len(t, ids, 1, "a renewed login is one session")
	_, err = f.server.RevokeSession(endCaller(), &iampb.RevokeSessionRequest{SessionId: ids[0]})
	require.NoError(t, err)
	f.requireEnded("session ended by its listed ID", access, refresh)
	assert.Empty(t, f.list())
}

// Another account's login is not found by the single read.
func TestSessionList_AnotherAccountsLoginNotFound(t *testing.T) {
	f := newEndFixture(t)
	f.login(endOtherSubject, endOtherUserID, "sid-o")
	got, err := f.server.GetSession(endCaller(), &iampb.GetSessionRequest{SessionId: "sid-o"})
	assert.Nil(t, got)
	assert.Equal(t, codes.NotFound, status.Code(err), "%v", err)
}

// A token store that fails is an error with no cause in it, not a short list.
func TestSessionList_StoreErrorFails(t *testing.T) {
	f := newEndFixture(t)
	f.record(endTenant+".sid-r", endTenant, endUserID)
	f.tokens.listErr = errors.New("shard-9 down")
	resp, err := f.server.ListSessions(endCaller(), &iampb.ListSessionsRequest{})
	assert.Nil(t, resp)
	require.Error(t, err)
	assert.Equal(t, codes.Internal, status.Code(err), "%v", err)
	assert.NotContains(t, err.Error(), "shard-9")
}
