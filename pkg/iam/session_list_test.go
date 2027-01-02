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

package iam

import (
	"context"
	"encoding/json"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeListRecords is a list of session records.
type fakeListRecords struct {
	sessions []*SessionExt
	err      error
}

func (f *fakeListRecords) ActiveSessions(_ context.Context, tenantID string, uid uint64) ([]*SessionExt, error) {
	var active []*SessionExt
	for _, s := range f.sessions {
		if s.TenantID == tenantID && s.UserID == uid && !s.IsExpired() {
			active = append(active, s)
		}
	}
	return active, f.err
}

func (f *fakeListRecords) SessionByID(_ context.Context, id string) (*SessionExt, error) {
	for _, s := range f.sessions {
		if s.ID == id {
			return s, f.err
		}
	}
	return nil, f.err
}

// listFaultStorage fails the listing, the revocation check or the read of the
// account's generation, which it counts, or lists every
// token as not revoked, with the foreign tokens among them.
type listFaultStorage struct {
	*MemoryStorage
	listErr, checkErr, generationErr error
	generationReads                  atomic.Int32
	stale                            bool
	foreign                          []*Token
}

func (s *listFaultStorage) AccountRevocationGeneration(ctx context.Context, tenantID string, uid uint64) (uint64, error) {
	s.generationReads.Add(1)
	if s.generationErr != nil {
		return 0, s.generationErr
	}
	return s.MemoryStorage.AccountRevocationGeneration(ctx, tenantID, uid)
}

func (s *listFaultStorage) ListTokensByOwner(ctx context.Context, tenantID string, uid uint64) ([]*Token, error) {
	if s.listErr != nil {
		return nil, s.listErr
	}
	tokens, err := s.MemoryStorage.ListTokensByOwner(ctx, tenantID, uid)
	if !s.stale {
		return tokens, err
	}
	shown := make([]*Token, 0, len(tokens))
	for _, token := range tokens {
		old := *token
		old.Revoked = false
		shown = append(shown, &old)
	}
	return append(shown, s.foreign...), err
}

func (s *listFaultStorage) IsTokenRevoked(ctx context.Context, jti string) (bool, error) {
	if s.checkErr != nil {
		return false, s.checkErr
	}
	return s.MemoryStorage.IsTokenRevoked(ctx, jti)
}

func listedSessionIDs(t *testing.T, l *SessionLister) []string {
	t.Helper()
	sessions, err := l.ListSessions(context.Background(), "acme", refreshUserID)
	require.NoError(t, err)
	ids := make([]string, 0, len(sessions))
	for _, s := range sessions {
		ids = append(ids, s.ID)
	}
	return ids
}

func storeListToken(t *testing.T, storage *MemoryStorage, token Token) {
	t.Helper()
	require.NoError(t, storage.StoreToken(withTokenTenant(context.Background(), token.TenantID), &token))
}

func TestListSessions_LoginWithoutRecord(t *testing.T) {
	t.Parallel()
	provider, _ := newSessionRefreshProvider(t, 15*time.Minute, 7*24*time.Hour)
	_, refresh := endLogin(t, provider, "sid-a")
	_, err := provider.RefreshSession(context.Background(), SessionRefreshRequest{RefreshToken: refresh})
	require.NoError(t, err)
	lister := NewSessionLister(provider, &fakeListRecords{})

	sessions, err := lister.ListSessions(context.Background(), "acme", refreshUserID)
	require.NoError(t, err)
	require.Len(t, sessions, 1, "a renewed login is one entry")
	got := sessions[0]
	assert.Equal(t, "sid-a", got.ID)
	assert.Equal(t, "acme", got.TenantID)
	assert.Equal(t, uint64(refreshUserID), got.UserID)
	assert.False(t, got.Created.IsZero())
	assert.False(t, got.LastActive.Before(got.Created))
	assert.Greater(t, time.Until(got.ExpiresAt), 24*time.Hour, "it expires with its refresh token")
	assert.True(t, got.MFAVerified, "its refresh token says so")
	assert.Empty(t, got.TokenHash+got.RefreshHash+got.IPAddress+got.UserAgent)
	assert.Nil(t, got.DeviceInfo)

	read, err := lister.GetSession(context.Background(), "acme", refreshUserID, got.ID)
	require.NoError(t, err)
	assert.Equal(t, got, read, "the single read answers the entry of the list")
	_, err = lister.GetSession(context.Background(), "acme", refreshUserID, "acme.sid-a")
	require.NoError(t, err)

	require.NoError(t, NewSessionEnder(provider, newFakeSessionRecords()).EndSession(context.Background(), "acme", refreshUserID, got.ID))
	assert.Empty(t, listedSessionIDs(t, lister))
	var notFound *SessionEndNotFoundError
	_, err = lister.GetSession(context.Background(), "acme", refreshUserID, got.ID)
	require.ErrorAs(t, err, &notFound)
}

func TestListSessions_LoginWithRecordIsOneEntry(t *testing.T) {
	t.Parallel()
	provider, _ := newSessionRefreshProvider(t, 15*time.Minute, 7*24*time.Hour)
	endLogin(t, provider, "sid-a")
	now := time.Now()
	record := &SessionExt{ID: "acme.sid-a", TenantID: "acme", UserID: refreshUserID, IPAddress: "192.0.2.1", Created: now, ExpiresAt: now.Add(time.Hour)}
	lister := NewSessionLister(provider, &fakeListRecords{sessions: []*SessionExt{record}})

	assert.Equal(t, []string{"acme.sid-a"}, listedSessionIDs(t, lister))
	got, err := lister.GetSession(context.Background(), "acme", refreshUserID, "sid-a")
	require.NoError(t, err)
	assert.Equal(t, record, got)

	record.ExpiresAt = now.Add(-time.Minute)
	assert.Equal(t, []string{"sid-a"}, listedSessionIDs(t, lister), "the login outlives its expired record")
	got, err = lister.GetSession(context.Background(), "acme", refreshUserID, "sid-a")
	require.NoError(t, err)
	assert.Empty(t, got.IPAddress)
	require.NoError(t, NewSessionEnder(provider, newFakeSessionRecords()).EndSession(context.Background(), "acme", refreshUserID, "sid-a"))
	_, err = lister.GetSession(context.Background(), "acme", refreshUserID, "sid-a")
	require.ErrorIs(t, err, ErrSessionExpired)
}

// TestListSessions_RenewalChain: a login whose refresh token carries no session
// id shows a new one on every renewal; it is one entry, under the newest.
func TestListSessions_RenewalChain(t *testing.T) {
	t.Parallel()
	provider, storage := newSessionRefreshProvider(t, 15*time.Minute, 7*24*time.Hour)
	now := time.Now()
	token := func(jti, kind, sid, chain string, age time.Duration) Token {
		return Token{JTI: jti, TokenType: kind, TenantID: "acme", UserID: refreshUserID, SessionID: sid, RenewalChain: chain, Issued: now.Add(-age), Expires: now.Add(time.Hour)}
	}
	storeListToken(t, storage, token("root", TokenTypeRefresh, "", "", 3*time.Minute))
	storeListToken(t, storage, token("access-1", TokenTypeAccess, "sid-1", "root", 2*time.Minute))
	storeListToken(t, storage, token("access-2", TokenTypeAccess, "sid-2", "root", time.Minute))
	storeListToken(t, storage, token("refresh-2", TokenTypeRefresh, "", "root", time.Minute))
	storeListToken(t, storage, token("nameless", TokenTypeRefresh, "", "", 0))
	lister := NewSessionLister(provider, &fakeListRecords{})

	sessions, err := lister.ListSessions(context.Background(), "acme", refreshUserID)
	require.NoError(t, err)
	require.Len(t, sessions, 1, "the login without any session id has no id to end it by")
	assert.Equal(t, "sid-2", sessions[0].ID)
	assert.WithinDuration(t, now.Add(-3*time.Minute), sessions[0].Created, time.Second)
	assert.WithinDuration(t, now.Add(-time.Minute), sessions[0].LastActive, time.Second)
}

func TestListSessions_RevokedExpiredAndForeignAbsent(t *testing.T) {
	t.Parallel()
	provider, memory := newSessionRefreshProvider(t, 15*time.Minute, 7*24*time.Hour)
	endLogin(t, provider, "sid-live")
	endLogin(t, provider, "sid-revoked")
	require.NoError(t, NewSessionEnder(provider, newFakeSessionRecords()).EndSession(context.Background(), "acme", refreshUserID, "sid-revoked"))
	now := time.Now()
	var foreign []*Token
	for _, token := range []Token{
		{JTI: "other-account", SessionID: "sid-account", TenantID: "acme", UserID: refreshUserID + 1, Expires: now.Add(time.Hour)},
		{JTI: "other-tenant", SessionID: "sid-tenant", TenantID: "other", UserID: refreshUserID, Expires: now.Add(time.Hour)},
		{JTI: "expired", SessionID: "sid-expired", TenantID: "acme", UserID: refreshUserID, Expires: now.Add(-time.Minute)},
	} {
		token.TokenType, token.Issued = TokenTypeAccess, now.Add(-time.Hour)
		storeListToken(t, memory, token)
		if token.TenantID != "acme" || token.UserID != refreshUserID {
			foreign = append(foreign, &token)
		}
	}
	records := &fakeListRecords{sessions: []*SessionExt{{ID: "acme.sid-theirs", TenantID: "acme", UserID: refreshUserID + 1, ExpiresAt: now.Add(time.Hour)}}}
	// The listing shows the revoked tokens as not revoked.
	provider.tokenService.storage = &listFaultStorage{MemoryStorage: memory, stale: true, foreign: foreign}
	lister := NewSessionLister(provider, records)

	assert.Equal(t, []string{"sid-live"}, listedSessionIDs(t, lister))
	var notFound *SessionEndNotFoundError
	for _, id := range []string{"sid-revoked", "sid-account", "sid-tenant", "other.sid-tenant", "sid-expired"} {
		_, err := lister.GetSession(context.Background(), "acme", refreshUserID, id)
		require.ErrorAs(t, err, &notFound, id)
	}
	var refused *SessionEndRefusedError
	_, err := lister.GetSession(context.Background(), "acme", refreshUserID, "sid-theirs")
	require.ErrorAs(t, err, &refused)
}

// TestListSessions_OlderGenerationAbsent: a login whose tokens carry a
// generation from before the account's last logout-all is not shown, although
// nothing revoked them. One of the current generation is, and a session record
// is listed whatever its tokens are.
func TestListSessions_OlderGenerationAbsent(t *testing.T) {
	t.Parallel()
	provider, memory := newSessionRefreshProvider(t, 15*time.Minute, 7*24*time.Hour)
	ctx, now := context.Background(), time.Now()
	acme := withTokenTenant(ctx, "acme")
	older, err := memory.BumpAccountRevocationGeneration(acme, "acme", refreshUserID)
	require.NoError(t, err)
	current, err := memory.BumpAccountRevocationGeneration(acme, "acme", refreshUserID)
	require.NoError(t, err)
	for sid, generation := range map[string]*uint64{"older": &older, "none": nil, "current": &current, "recorded": &older} {
		for _, kind := range []string{TokenTypeAccess, TokenTypeRefresh} {
			storeListToken(t, memory, Token{JTI: sid + kind, TokenType: kind, TenantID: "acme", UserID: refreshUserID, SessionID: sid,
				RevocationGeneration: generation, Issued: now, Expires: now.Add(time.Hour)})
		}
	}
	storage := &listFaultStorage{MemoryStorage: memory}
	provider.tokenService.storage = storage
	lister := NewSessionLister(provider, &fakeListRecords{sessions: []*SessionExt{
		{ID: "acme.recorded", TenantID: "acme", UserID: refreshUserID, Created: now.Add(-time.Minute), ExpiresAt: now.Add(time.Hour)},
	}})

	assert.Equal(t, []string{"current", "acme.recorded"}, listedSessionIDs(t, lister))
	assert.Equal(t, int32(1), storage.generationReads.Load(), "the generation is read once for a list")
	for _, id := range []string{"current", "recorded"} {
		_, err = lister.GetSession(ctx, "acme", refreshUserID, id)
		require.NoError(t, err, id)
	}
	assert.Equal(t, int32(2), storage.generationReads.Load(), "and once for a single read of a login")
	var notFound *SessionEndNotFoundError
	for _, id := range []string{"older", "none"} {
		_, err = lister.GetSession(ctx, "acme", refreshUserID, id)
		require.ErrorAs(t, err, &notFound, id)
	}
}

// A record is found by its ID as given and by the ID without the tenant; one
// of another account under the ID as given does not hide the caller's own.
func TestListSessions_RecordIsFoundByEitherID(t *testing.T) {
	t.Parallel()
	provider, _ := newSessionRefreshProvider(t, 15*time.Minute, 7*24*time.Hour)
	expires := time.Now().Add(time.Hour)
	lister := NewSessionLister(provider, &fakeListRecords{sessions: []*SessionExt{
		{ID: "plain", TenantID: "acme", UserID: refreshUserID, ExpiresAt: expires},
		{ID: "acme.sid-a", TenantID: "acme", UserID: refreshUserID, ExpiresAt: expires},
		{ID: "sid-b", TenantID: "other", UserID: refreshUserID, ExpiresAt: expires},
		{ID: "acme.sid-b", TenantID: "acme", UserID: refreshUserID, ExpiresAt: expires},
		{ID: "ownerless"},
	}})
	for id, want := range map[string]string{
		"plain": "plain", "sid-a": "acme.sid-a", "acme.sid-a": "acme.sid-a", "sid-b": "acme.sid-b",
	} {
		got, err := lister.GetSession(context.Background(), "acme", refreshUserID, id)
		require.NoError(t, err, id)
		assert.Equal(t, want, got.ID, id)
	}
	var refused *SessionEndRefusedError
	_, err := lister.GetSession(context.Background(), "acme", refreshUserID, "ownerless")
	require.ErrorAs(t, err, &refused)
}

func TestListSessions_StoreErrorIsReturned(t *testing.T) {
	t.Parallel()
	down := errors.New("store down")
	for name, tc := range map[string]struct {
		records *fakeListRecords
		tokens  *listFaultStorage
	}{
		"records":          {records: &fakeListRecords{err: down}, tokens: &listFaultStorage{}},
		"token listing":    {records: &fakeListRecords{}, tokens: &listFaultStorage{listErr: down}},
		"revocation check": {records: &fakeListRecords{}, tokens: &listFaultStorage{checkErr: down}},
		"generation":       {records: &fakeListRecords{}, tokens: &listFaultStorage{generationErr: down}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			provider, memory := newSessionRefreshProvider(t, 15*time.Minute, 7*24*time.Hour)
			endLogin(t, provider, "sid-a")
			storage := tc.tokens
			storage.MemoryStorage = memory
			provider.tokenService.storage = storage
			lister := NewSessionLister(provider, tc.records)

			sessions, err := lister.ListSessions(context.Background(), "acme", refreshUserID)
			require.ErrorIs(t, err, down)
			var failed *SessionListError
			require.ErrorAs(t, err, &failed)
			assert.Nil(t, sessions)
			_, err = lister.GetSession(context.Background(), "acme", refreshUserID, "sid-a")
			require.ErrorIs(t, err, down)
		})
	}
}

// TestListSessions_OrderIsStable: records and logins are listed newest first,
// those of one moment by id, and the same way on every call.
func TestListSessions_OrderIsStable(t *testing.T) {
	t.Parallel()
	provider, storage := newSessionRefreshProvider(t, 15*time.Minute, 7*24*time.Hour)
	now := time.Now()
	for sid, age := range map[string]time.Duration{"c": time.Minute, "b": time.Minute, "e": 3 * time.Minute, "a": 0} {
		storeListToken(t, storage, Token{JTI: "jti-" + sid, TokenType: TokenTypeAccess, TenantID: "acme", UserID: refreshUserID, SessionID: sid, Issued: now.Add(-age), Expires: now.Add(time.Hour)})
	}
	lister := NewSessionLister(provider, &fakeListRecords{sessions: []*SessionExt{
		{ID: "acme.d", TenantID: "acme", UserID: refreshUserID, Created: now.Add(-2 * time.Minute), ExpiresAt: now.Add(time.Hour)},
	}})
	for range 20 {
		first, second := listedSessionIDs(t, lister)[:3], listedSessionIDs(t, lister)[3:]
		require.Equal(t, []string{"a", "b", "c"}, first)
		require.Equal(t, []string{"acme.d", "e"}, second)
	}
}

func TestListSessions_InputAndUnavailable(t *testing.T) {
	t.Parallel()
	provider, _ := newSessionRefreshProvider(t, 15*time.Minute, 7*24*time.Hour)
	lister := NewSessionLister(provider, &fakeListRecords{})
	var input *SessionListInputError
	_, err := lister.ListSessions(context.Background(), "", refreshUserID)
	require.ErrorAs(t, err, &input)
	assert.Equal(t, "tenant_id", input.Field)
	_, err = lister.ListSessions(context.Background(), "acme", 0)
	require.ErrorAs(t, err, &input)
	assert.Equal(t, "uid", input.Field)
	_, err = lister.GetSession(context.Background(), "acme", refreshUserID, "acme.")
	require.ErrorAs(t, err, &input)
	assert.Equal(t, "session_id", input.Field)

	var unavailable *SessionListUnavailableError
	for _, l := range []*SessionLister{nil, NewSessionLister(nil, &fakeListRecords{}), NewSessionLister(provider, SessionManagerListRecords(nil)), NewSessionLister(provider, SessionStorageListRecords(nil))} {
		_, err = l.ListSessions(context.Background(), "acme", refreshUserID)
		require.ErrorAs(t, err, &unavailable)
		_, err = l.GetSession(context.Background(), "acme", refreshUserID, "sid-a")
		require.ErrorAs(t, err, &unavailable)
	}
}

// TestListSessions_RecordStores: the records of a session manager and of a
// session storage are listed and read alike.
func TestListSessions_RecordStores(t *testing.T) {
	t.Parallel()
	provider, _ := newSessionRefreshProvider(t, 15*time.Minute, 7*24*time.Hour)
	ctx, now := context.Background(), time.Now()
	manager, err := NewSessionManager()
	require.NoError(t, err)
	require.NoError(t, manager.Create(ctx, &SessionExt{ID: "acme.sid-r", TenantID: "acme", UserID: refreshUserID, TokenHash: "hash", ExpiresAt: now.Add(time.Hour)}))
	storage := NewMemorySessionStorage()
	require.NoError(t, storage.CreateSession(ctx, &Session{ID: "acme.sid-r", TenantID: "acme", UserID: refreshUserID, AuthMethod: "fido2", Created: now, LastActivity: now, Expires: now.Add(time.Hour), IdleTimeout: time.Hour}))

	for name, records := range map[string]SessionListRecords{"manager": SessionManagerListRecords(manager), "storage": SessionStorageListRecords(storage)} {
		lister := NewSessionLister(provider, records)
		assert.Equal(t, []string{"acme.sid-r"}, listedSessionIDs(t, lister), name)
		got, err := lister.GetSession(ctx, "acme", refreshUserID, "sid-r")
		require.NoError(t, err, name)
		shown, err := json.Marshal(got.View())
		require.NoError(t, err)
		assert.NotContains(t, string(shown), "hash", name)
		var notFound *SessionEndNotFoundError
		_, err = lister.GetSession(ctx, "acme", refreshUserID, "sid-unknown")
		require.ErrorAs(t, err, &notFound, name)
	}
}
