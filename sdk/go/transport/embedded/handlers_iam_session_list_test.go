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
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	iamsdk "github.com/jeremyhahn/go-quicbaas/sdk/go/client/iam"
)

func (s *endTokenStorage) ListTokensByOwner(ctx context.Context, tenantID string, uid uint64) ([]*iam.Token, error) {
	if s.listErr != nil {
		return nil, s.listErr
	}
	return s.MemoryStorage.ListTokensByOwner(ctx, tenantID, uid)
}

// loginListFixture is the session surface behind a Transport, with no session
// record.
type loginListFixture struct {
	*sessionEndFixture
	transport *Transport
}

func newLoginListFixture(t *testing.T) *loginListFixture {
	t.Helper()
	f := newSessionEndFixture(t)
	tr, err := New(f.svc)
	require.NoError(t, err)
	return &loginListFixture{sessionEndFixture: f, transport: tr}
}

func (f *loginListFixture) request(method string, req interface{}) (interface{}, error) {
	return f.transport.Request(identityContext("alice", endTenant), sessionServiceName, method, req)
}

func (f *loginListFixture) requestList() (interface{}, error) {
	return f.request("List", &embeddedListSessionsEnvelope{
		Request: &iamsdk.ListSessionsRequest{TenantID: endTenant, UserID: "10001"},
	})
}

// list returns the IDs of the sessions the caller is shown.
func (f *loginListFixture) list() []string {
	f.t.Helper()
	out, err := f.requestList()
	require.NoError(f.t, err)
	resp, ok := out.(*iamsdk.ListSessionsResponse)
	require.True(f.t, ok, "%T", out)
	ids := make([]string, 0, len(resp.Sessions))
	for _, session := range resp.Sessions {
		ids = append(ids, session.ID)
	}
	return ids
}

// A session that only a login created is listed, read by the ID from the list
// and ended by it; an ended one and another account's are not listed.
func TestEmbeddedSessionList_LoginWithoutRecord(t *testing.T) {
	f := newLoginListFixture(t)
	tokens := f.login(endUserID, "sid-a")
	f.login(10002, "sid-o")

	ids := f.list()
	require.Len(t, ids, 1)
	out, err := f.request("Get", &embeddedSessionIDEnvelope{SessionID: ids[0]})
	require.NoError(t, err)
	got, ok := out.(*iamsdk.Session)
	require.True(t, ok, "%T", out)
	assert.Equal(t, ids[0], got.ID)
	f.requireLive("listed session", tokens)

	ids = f.list()
	require.Len(t, ids, 1, "a renewed login is one session")
	_, err = f.request("Revoke", &embeddedSessionIDEnvelope{SessionID: ids[0]})
	require.NoError(t, err)
	f.requireEnded("session ended by its listed ID", tokens)
	assert.Empty(t, f.list())
}

// Another account's login is not found by the single read.
func TestEmbeddedSessionList_AnotherAccountsLoginNotFound(t *testing.T) {
	f := newLoginListFixture(t)
	f.login(10002, "sid-o")
	_, err := f.request("Get", &embeddedSessionIDEnvelope{SessionID: "sid-o"})
	var notFound *iam.SessionEndNotFoundError
	require.ErrorAs(t, err, &notFound)
}

// A token store that fails is an error, not a short list.
func TestEmbeddedSessionList_StoreErrorFails(t *testing.T) {
	f := newLoginListFixture(t)
	f.record(callerOwnID, endTenant, endUserID)
	f.tokens.listErr = errEndTokenStore
	out, err := f.requestList()
	assert.Nil(t, out)
	require.ErrorIs(t, err, errEndTokenStore)
}
