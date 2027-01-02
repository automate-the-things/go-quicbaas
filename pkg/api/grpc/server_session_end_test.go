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

package grpc

import (
	"context"
	cryptorand "crypto/rand"
	"crypto/rsa"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	iampb "github.com/jeremyhahn/go-quicbaas/api/proto/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
)

const (
	endTenant       = "t1"
	endOtherTenant  = "t2"
	endSubject      = "user-42"
	endUserID       = uint64(71)
	endOtherSubject = "user-43"
	endOtherUserID  = uint64(72)
	endIssuer       = "https://session-end.example.com"
)

// endTokenStorage is the provider's token store. While fail is set, every
// revocation fails, so a call that ends a session cannot end its tokens.
type endTokenStorage struct {
	*iam.MemoryStorage
	mu   sync.Mutex
	fail bool
	// listErr, when set, fails every listing of an account's tokens.
	listErr error
}

func (s *endTokenStorage) failing() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.fail
}

func (s *endTokenStorage) setFail(fail bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.fail = fail
}

func (s *endTokenStorage) RevokeToken(ctx context.Context, jti string) error {
	if s.failing() {
		return errors.New("token store down")
	}
	return s.MemoryStorage.RevokeToken(ctx, jti)
}

func (s *endTokenStorage) RevokeTokenIfLive(ctx context.Context, jti string) (bool, error) {
	if s.failing() {
		return false, errors.New("token store down")
	}
	return s.MemoryStorage.RevokeTokenIfLive(ctx, jti)
}

// endFixture is a SessionServer over a real OIDC provider with memory stores.
// The caller is endSubject (account endUserID) in endTenant.
type endFixture struct {
	t        *testing.T
	provider *iam.OIDCProvider
	tokens   *endTokenStorage
	records  *iam.MemorySessionStorage
	server   *SessionServer
}

// newEndProvider is a real OIDC provider over memory stores, with the
// accounts endUserID and endOtherUserID in endTenant.
func newEndProvider(t *testing.T) (*iam.OIDCProvider, *endTokenStorage) {
	t.Helper()
	ctx := context.Background()
	key, err := rsa.GenerateKey(cryptorand.Reader, 2048)
	require.NoError(t, err)
	keys, err := iam.NewSigningKeyManagerFromSigner(key, "RS256")
	require.NoError(t, err)

	tokens := &endTokenStorage{MemoryStorage: iam.NewMemoryStorage()}
	for _, user := range []*iam.User{
		{ID: endUserID, TenantID: endTenant, Username: endSubject, Name: "End User", Email: "user42@example.com", Lifecycle: iam.LifecycleActive},
		{ID: endOtherUserID, TenantID: endTenant, Username: endOtherSubject, Name: "Other User", Email: "user43@example.com", Lifecycle: iam.LifecycleActive},
	} {
		require.NoError(t, tokens.CreateUser(ctx, user))
	}
	provider, err := iam.NewOIDCProvider(&iam.OIDCConfig{
		Issuer:            endIssuer,
		SigningAlgorithm:  "RS256",
		SigningKeyManager: keys,
		AccessTokenTTL:    15 * time.Minute,
		RefreshTokenTTL:   24 * time.Hour,
		IDTokenTTL:        time.Hour,
		AuthCodeTTL:       10 * time.Minute,
	}, iam.OIDCDependencies{
		IdentityStore: iam.NewIdentityStore(iam.IdentityStoreOptions{UserStorage: tokens, RoleStorage: tokens}),
		AppStorage:    tokens.MemoryStorage,
		TokenStorage:  tokens,
	})
	require.NoError(t, err)
	return provider, tokens
}

func newEndFixture(t *testing.T) *endFixture {
	t.Helper()
	provider, tokens := newEndProvider(t)
	records := iam.NewMemorySessionStorage()
	callers := fakeCallerAccounts{
		endTenant + "/" + endSubject:      endUserID,
		endTenant + "/" + endOtherSubject: endOtherUserID,
	}
	server := NewSessionServer(NewSessionServiceAdapter(records), callers, newTestSessionLogger()).
		WithSessionEnder(iam.NewSessionEnder(provider, iam.SessionStorageRecords(records))).
		WithSessionLister(iam.NewSessionLister(provider, iam.SessionStorageListRecords(records)))
	return &endFixture{t: t, provider: provider, tokens: tokens, records: records, server: server}
}

// login mints an access and a refresh token of session sid for the account,
// as a login does: no session record is stored.
func (f *endFixture) login(subject string, uid uint64, sid string) (string, string) {
	f.t.Helper()
	ctx := context.Background()
	refresh, _, err := f.provider.IssueSessionRefresh(ctx, iam.SessionRefreshOptions{
		Subject:  subject,
		TenantID: endTenant,
		Scopes:   []string{"openid"},
		Session: iam.TokenSessionContext{
			UserID:     uid,
			Audience:   []string{endIssuer},
			AuthMethod: "fido2",
			SessionID:  sid,
		},
	})
	require.NoError(f.t, err)
	renewed, err := f.provider.RefreshSession(ctx, iam.SessionRefreshRequest{RefreshToken: refresh})
	require.NoError(f.t, err)
	return renewed.AccessToken, renewed.RefreshToken
}

// record stores a session record under id for the account in tenantID.
func (f *endFixture) record(id, tenantID string, uid uint64) {
	f.t.Helper()
	now := time.Now()
	require.NoError(f.t, f.records.CreateSession(context.Background(), &iam.Session{
		ID:           id,
		TenantID:     tenantID,
		UserID:       uid,
		Created:      now,
		LastActivity: now,
		Expires:      now.Add(time.Hour),
	}))
}

func (f *endFixture) requireEnded(what, access, refresh string) {
	f.t.Helper()
	_, err := f.provider.ValidateAccessToken(context.Background(), access)
	require.Error(f.t, err, "%s: the access token still validates", what)
	_, err = f.provider.RefreshSession(context.Background(), iam.SessionRefreshRequest{RefreshToken: refresh})
	require.Error(f.t, err, "%s: the refresh token still renews", what)
}

// requireLive checks that the access token validates and the refresh token
// renews, and returns the renewed refresh token, since renewing spends the
// presented one.
func (f *endFixture) requireLive(what, access, refresh string) string {
	f.t.Helper()
	_, err := f.provider.ValidateAccessToken(context.Background(), access)
	require.NoError(f.t, err, "%s: the access token no longer validates", what)
	renewed, err := f.provider.RefreshSession(context.Background(), iam.SessionRefreshRequest{RefreshToken: refresh})
	require.NoError(f.t, err, "%s: the refresh token no longer renews", what)
	return renewed.RefreshToken
}

func (f *endFixture) requireRecordGone(id string) {
	f.t.Helper()
	_, err := f.records.GetSession(context.Background(), id)
	require.Error(f.t, err, "session record %s is still stored", id)
}

func endCaller() context.Context { return sessionCallerContext(endTenant, endSubject) }

// RevokeSession ends the named session's access and refresh token and its
// record; a session without a record is ended by its tokens' id; the other
// sessions go on.
func TestSessionEnd_RevokeSessionEndsItsTokens(t *testing.T) {
	f := newEndFixture(t)
	accessA, refreshA := f.login(endSubject, endUserID, "sid-a")
	f.record(endTenant+".sid-a", endTenant, endUserID)
	accessB, refreshB := f.login(endSubject, endUserID, "sid-b")
	accessC, refreshC := f.login(endSubject, endUserID, "sid-c")

	resp, err := f.server.RevokeSession(endCaller(), &iampb.RevokeSessionRequest{SessionId: "sid-a"})
	require.NoError(t, err)
	require.True(t, resp.GetSuccess())
	f.requireEnded("revoked session with a record", accessA, refreshA)
	f.requireRecordGone(endTenant + ".sid-a")
	refreshB = f.requireLive("other session", accessB, refreshB)

	resp, err = f.server.RevokeSession(endCaller(), &iampb.RevokeSessionRequest{SessionId: "sid-c"})
	require.NoError(t, err, "a session without a record is ended by its tokens' id")
	require.True(t, resp.GetSuccess())
	f.requireEnded("revoked session without a record", accessC, refreshC)
	f.requireLive("other session", accessB, refreshB)
}

// RevokeOtherSessions ends every other session of the caller, with or
// without a record, and the kept session goes on.
func TestSessionEnd_RevokeOtherSessionsKeepsTheKeptSession(t *testing.T) {
	f := newEndFixture(t)
	accessKeep, refreshKeep := f.login(endSubject, endUserID, "sid-keep")
	accessB, refreshB := f.login(endSubject, endUserID, "sid-b")
	f.record(endTenant+".sid-b", endTenant, endUserID)
	accessC, refreshC := f.login(endSubject, endUserID, "sid-c")
	accessO, refreshO := f.login(endOtherSubject, endOtherUserID, "sid-o")

	resp, err := f.server.RevokeOtherSessions(endCaller(), &iampb.RevokeOtherSessionsRequest{
		TenantId:      endTenant,
		KeepSessionId: "sid-keep",
	})
	require.NoError(t, err)
	require.Positive(t, resp.GetRevokedCount())
	f.requireEnded("other session with a record", accessB, refreshB)
	f.requireRecordGone(endTenant + ".sid-b")
	f.requireEnded("other session without a record", accessC, refreshC)
	f.requireLive("kept session", accessKeep, refreshKeep)
	f.requireLive("another account's session", accessO, refreshO)
}

// RevokeAllSessions ends every session of the caller, tokens and records;
// another account's session goes on.
func TestSessionEnd_RevokeAllSessionsEndsEveryToken(t *testing.T) {
	f := newEndFixture(t)
	accessA, refreshA := f.login(endSubject, endUserID, "sid-a")
	f.record(endTenant+".sid-a", endTenant, endUserID)
	accessB, refreshB := f.login(endSubject, endUserID, "sid-b")
	accessO, refreshO := f.login(endOtherSubject, endOtherUserID, "sid-o")

	resp, err := f.server.RevokeAllSessions(endCaller(), &iampb.RevokeAllSessionsRequest{})
	require.NoError(t, err)
	require.Positive(t, resp.GetRevokedCount())
	f.requireEnded("session with a record", accessA, refreshA)
	f.requireRecordGone(endTenant + ".sid-a")
	f.requireEnded("session without a record", accessB, refreshB)
	f.requireLive("another account's session", accessO, refreshO)
}

// A session of another account or another tenant is refused, and nothing of
// it or of the caller ends.
func TestSessionEnd_AnotherAccountOrTenantRefused(t *testing.T) {
	f := newEndFixture(t)
	accessMine, refreshMine := f.login(endSubject, endUserID, "sid-mine")
	accessO, refreshO := f.login(endOtherSubject, endOtherUserID, "sid-o")
	f.record(endTenant+".sid-o", endTenant, endOtherUserID)
	accessP, refreshP := f.login(endOtherSubject, endOtherUserID, "sid-p")
	f.record(endOtherTenant+".sid-x", endOtherTenant, endUserID)

	_, err := f.server.RevokeSession(endCaller(), &iampb.RevokeSessionRequest{SessionId: "sid-o"})
	require.Equal(t, codes.PermissionDenied, status.Code(err), "another account's record: err = %v", err)
	_, err = f.server.RevokeSession(endCaller(), &iampb.RevokeSessionRequest{SessionId: endOtherTenant + ".sid-x"})
	require.Equal(t, codes.PermissionDenied, status.Code(err), "another tenant's record: err = %v", err)
	_, err = f.server.RevokeSession(endCaller(), &iampb.RevokeSessionRequest{SessionId: "sid-p"})
	require.Equal(t, codes.NotFound, status.Code(err), "another account's session without a record: err = %v", err)
	_, err = f.server.RevokeOtherSessions(endCaller(), &iampb.RevokeOtherSessionsRequest{TenantId: endTenant, KeepSessionId: "sid-o"})
	require.Equal(t, codes.PermissionDenied, status.Code(err), "keeping another account's session: err = %v", err)
	_, err = f.server.RevokeOtherSessions(endCaller(), &iampb.RevokeOtherSessionsRequest{TenantId: endOtherTenant, KeepSessionId: "sid-mine"})
	require.Equal(t, codes.PermissionDenied, status.Code(err), "another tenant: err = %v", err)

	requireSessionKept(t, f.records, endTenant+".sid-o", endOtherTenant+".sid-x")
	f.requireLive("another account's session with a record", accessO, refreshO)
	f.requireLive("another account's session without a record", accessP, refreshP)
	f.requireLive("the caller's session", accessMine, refreshMine)
}

// A kept id that names neither a record nor a token of the caller is not
// found, and nothing ends.
func TestSessionEnd_RevokeOtherSessionsUnknownKeptIDNotFound(t *testing.T) {
	f := newEndFixture(t)
	accessA, refreshA := f.login(endSubject, endUserID, "sid-a")
	f.record(endTenant+".sid-a", endTenant, endUserID)

	_, err := f.server.RevokeOtherSessions(endCaller(), &iampb.RevokeOtherSessionsRequest{
		TenantId:      endTenant,
		KeepSessionId: "sid-unknown",
	})
	require.Equal(t, codes.NotFound, status.Code(err), "err = %v", err)
	requireSessionKept(t, f.records, endTenant+".sid-a")
	f.requireLive("the caller's session", accessA, refreshA)
}

// A token store that cannot revoke fails each verb: no success, the cause
// stays out of the answer, and the record stays.
func TestSessionEnd_FailingTokenStoreFails(t *testing.T) {
	f := newEndFixture(t)
	f.login(endSubject, endUserID, "sid-keep")
	accessA, refreshA := f.login(endSubject, endUserID, "sid-a")
	f.record(endTenant+".sid-a", endTenant, endUserID)
	f.tokens.setFail(true)

	verbs := map[string]func() error{
		"RevokeSession": func() error {
			_, err := f.server.RevokeSession(endCaller(), &iampb.RevokeSessionRequest{SessionId: "sid-a"})
			return err
		},
		"RevokeOtherSessions": func() error {
			_, err := f.server.RevokeOtherSessions(endCaller(), &iampb.RevokeOtherSessionsRequest{TenantId: endTenant, KeepSessionId: "sid-keep"})
			return err
		},
		"RevokeAllSessions": func() error {
			_, err := f.server.RevokeAllSessions(endCaller(), &iampb.RevokeAllSessionsRequest{})
			return err
		},
	}
	for name, call := range verbs {
		err := call()
		require.Equal(t, codes.Internal, status.Code(err), "%s: err = %v", name, err)
		require.NotContains(t, status.Convert(err).Message(), "token store down", name)
		requireSessionKept(t, f.records, endTenant+".sid-a")
	}
	// Logout-all may already have fenced the account before the revocation
	// failed; a repeated call once the store works ends the session in full.
	f.tokens.setFail(false)
	_, err := f.server.RevokeSession(endCaller(), &iampb.RevokeSessionRequest{SessionId: "sid-a"})
	require.NoError(t, err, "a repeated call once the store works")
	f.requireEnded("the session of the repeated call", accessA, refreshA)
	f.requireRecordGone(endTenant + ".sid-a")
}

// Without an ender every verb refuses and ends nothing.
func TestSessionEnd_NoEnderRefuses(t *testing.T) {
	f := newEndFixture(t)
	accessA, refreshA := f.login(endSubject, endUserID, "sid-a")
	f.record(endTenant+".sid-a", endTenant, endUserID)
	server := NewSessionServer(NewSessionServiceAdapter(f.records), fakeCallerAccounts{endTenant + "/" + endSubject: endUserID}, newTestSessionLogger())

	_, err := server.RevokeSession(endCaller(), &iampb.RevokeSessionRequest{SessionId: "sid-a"})
	require.Equal(t, codes.FailedPrecondition, status.Code(err), "RevokeSession: err = %v", err)
	_, err = server.RevokeOtherSessions(endCaller(), &iampb.RevokeOtherSessionsRequest{TenantId: endTenant, KeepSessionId: "sid-a"})
	require.Equal(t, codes.FailedPrecondition, status.Code(err), "RevokeOtherSessions: err = %v", err)
	_, err = server.RevokeAllSessions(endCaller(), &iampb.RevokeAllSessionsRequest{})
	require.Equal(t, codes.FailedPrecondition, status.Code(err), "RevokeAllSessions: err = %v", err)

	requireSessionKept(t, f.records, endTenant+".sid-a")
	f.requireLive("the caller's session", accessA, refreshA)
}

// recordsEnderProvider is one provider with an empty token store, shared by
// the tests of the server verbs that end session records only.
var recordsEnderProvider struct {
	once     sync.Once
	provider *iam.OIDCProvider
}

// recordsEnder is the real session ender over records, with a token store
// that holds no token.
func recordsEnder(t *testing.T, records iam.SessionRecords) *iam.SessionEnder {
	t.Helper()
	recordsEnderProvider.once.Do(func() {
		recordsEnderProvider.provider, _ = newEndProvider(t)
	})
	require.NotNil(t, recordsEnderProvider.provider)
	return iam.NewSessionEnder(recordsEnderProvider.provider, records)
}

// storageEnder is the real session ender over a session storage.
func storageEnder(t *testing.T, storage iam.SessionStorage) *iam.SessionEnder {
	t.Helper()
	return recordsEnder(t, iam.SessionStorageRecords(storage))
}

// memoryEnder is the real session ender over the records of a
// MemorySessionService.
func memoryEnder(t *testing.T, svc *MemorySessionService) *iam.SessionEnder {
	t.Helper()
	return recordsEnder(t, memoryServiceRecords{svc: svc})
}

// memoryServiceRecords reads and deletes the records of a
// MemorySessionService.
type memoryServiceRecords struct{ svc *MemorySessionService }

func (r memoryServiceRecords) FindSession(_ context.Context, sessionID string) (*iam.SessionRecord, error) {
	session, ok := r.svc.sessions[sessionID]
	if !ok {
		return nil, nil
	}
	return &iam.SessionRecord{ID: session.ID, TenantID: session.TenantID, UserID: session.UserID}, nil
}

func (r memoryServiceRecords) ListSessionIDs(_ context.Context, tenantID string, uid uint64) ([]string, error) {
	var ids []string
	for id, session := range r.svc.sessions {
		if session.TenantID == tenantID && session.UserID == uid {
			ids = append(ids, id)
		}
	}
	return ids, nil
}

func (r memoryServiceRecords) DeleteSession(_ context.Context, sessionID string) error {
	delete(r.svc.sessions, sessionID)
	return nil
}

// endCall is one call a recordingSessionEnder saw.
type endCall struct {
	verb      string
	tenantID  string
	uid       uint64
	sessionID string
}

// recordingSessionEnder records each call. With next it then hands the call
// on; without, it answers count and err.
type recordingSessionEnder struct {
	mu    sync.Mutex
	calls []endCall
	next  SessionEnder
	count int
	err   error
}

func (r *recordingSessionEnder) record(call endCall) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls = append(r.calls, call)
}

func (r *recordingSessionEnder) EndSession(ctx context.Context, tenantID string, uid uint64, sessionID string) error {
	r.record(endCall{verb: "EndSession", tenantID: tenantID, uid: uid, sessionID: sessionID})
	if r.next != nil {
		return r.next.EndSession(ctx, tenantID, uid, sessionID)
	}
	return r.err
}

func (r *recordingSessionEnder) EndUserSessions(ctx context.Context, tenantID string, uid uint64) (int, error) {
	r.record(endCall{verb: "EndUserSessions", tenantID: tenantID, uid: uid})
	if r.next != nil {
		return r.next.EndUserSessions(ctx, tenantID, uid)
	}
	return r.count, r.err
}

func (r *recordingSessionEnder) EndOtherSessions(ctx context.Context, tenantID string, uid uint64, keepSessionID string) (int, error) {
	r.record(endCall{verb: "EndOtherSessions", tenantID: tenantID, uid: uid, sessionID: keepSessionID})
	if r.next != nil {
		return r.next.EndOtherSessions(ctx, tenantID, uid, keepSessionID)
	}
	return r.count, r.err
}

// Each error of the ender maps to one status; the cause stays out of the
// answer.
func TestSessionEnd_ErrorMapping(t *testing.T) {
	cases := []struct {
		name string
		err  error
		code codes.Code
	}{
		{"input", &iam.SessionEndInputError{Field: "session_id"}, codes.InvalidArgument},
		{"refused", &iam.SessionEndRefusedError{SessionID: "secret-sid"}, codes.PermissionDenied},
		{"not found", &iam.SessionEndNotFoundError{SessionID: "secret-sid"}, codes.NotFound},
		{"unavailable", &iam.SessionEndUnavailableError{}, codes.FailedPrecondition},
		{"ambiguous", fmt.Errorf("secret-sid: %w", &iam.SessionEndAmbiguousError{SessionID: "secret-sid"}), codes.FailedPrecondition},
		{"status kept", status.Error(codes.Unavailable, "no provider"), codes.Unavailable},
		{"bare status", status.Error(codes.Unavailable, "disk on fire"), codes.Unavailable},
		{"wrapped status", &iam.SessionEndError{Op: "delete", ID: "secret-sid", Cause: status.Error(codes.Unavailable, "disk on fire")}, codes.Unavailable},
		{"plain", errors.New("disk on fire"), codes.Internal},
		{"other", &iam.SessionEndError{Op: "delete", ID: "secret-sid", Cause: errors.New("disk on fire")}, codes.Internal},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ender := &recordingSessionEnder{err: tc.err}
			server := NewSessionServer(NewMemorySessionService(), userIDCallerAccounts{}, newTestSessionLogger()).WithSessionEnder(ender)
			ctx := sessionOwnerContext("t1", 30001)
			errs := map[string]error{}
			_, errs["RevokeSession"] = server.RevokeSession(ctx, &iampb.RevokeSessionRequest{SessionId: "s1"})
			_, errs["RevokeAllSessions"] = server.RevokeAllSessions(ctx, &iampb.RevokeAllSessionsRequest{})
			_, errs["RevokeOtherSessions"] = server.RevokeOtherSessions(ctx, &iampb.RevokeOtherSessionsRequest{TenantId: "t1", KeepSessionId: "s1"})
			for verb, err := range errs {
				require.Equal(t, tc.code, status.Code(err), "%s: err = %v", verb, err)
				require.NotContains(t, status.Convert(err).Message(), "secret-sid", verb)
				require.NotContains(t, status.Convert(err).Message(), "disk on fire", verb)
			}
			require.Len(t, ender.calls, 3)
		})
	}
}

// The client gets a fixed text: the advice for a session that cannot be told
// apart from another login, and one sentence for every failure of the server.
func TestSessionEnd_ErrorTexts(t *testing.T) {
	for name, tc := range map[string]struct {
		err  error
		text string
	}{
		"ambiguous": {&iam.SessionEndAmbiguousError{SessionID: "secret-sid"},
			"the session cannot be told apart from another login; ending all sessions ends it"},
		"bare status":    {status.Error(codes.Unavailable, "disk on fire"), "failed to end session"},
		"wrapped status": {fmt.Errorf("shard 9: %w", status.Error(codes.Unavailable, "disk on fire")), "failed to end session"},
		"plain":          {errors.New("disk on fire"), "failed to end session"},
	} {
		t.Run(name, func(t *testing.T) {
			server := NewSessionServer(NewMemorySessionService(), userIDCallerAccounts{}, newTestSessionLogger()).
				WithSessionEnder(&recordingSessionEnder{err: tc.err})
			_, err := server.RevokeSession(sessionOwnerContext("t1", 30001), &iampb.RevokeSessionRequest{SessionId: "s1"})
			require.Equal(t, tc.text, status.Convert(err).Message())
		})
	}
}

// The verbs end the caller's own sessions: the ender gets the caller's
// tenant and account, and account 0 never reaches it.
func TestSessionEnd_VerbsPassTheCallerAndRefuseAccountZero(t *testing.T) {
	ender := &recordingSessionEnder{count: 4}
	server := NewSessionServer(NewMemorySessionService(), userIDCallerAccounts{}, newTestSessionLogger()).WithSessionEnder(ender)
	ctx := sessionOwnerContext("tenant-1", 10001)

	_, err := server.RevokeSession(ctx, &iampb.RevokeSessionRequest{SessionId: "sid-a"})
	require.NoError(t, err)
	all, err := server.RevokeAllSessions(ctx, &iampb.RevokeAllSessionsRequest{TenantId: "tenant-1"})
	require.NoError(t, err)
	require.Equal(t, int32(4), all.GetRevokedCount())
	others, err := server.RevokeOtherSessions(ctx, &iampb.RevokeOtherSessionsRequest{TenantId: "tenant-1", KeepSessionId: "sid-keep"})
	require.NoError(t, err)
	require.Equal(t, int32(4), others.GetRevokedCount())
	require.Equal(t, []endCall{
		{verb: "EndSession", tenantID: "tenant-1", uid: 10001, sessionID: "sid-a"},
		{verb: "EndUserSessions", tenantID: "tenant-1", uid: 10001},
		{verb: "EndOtherSessions", tenantID: "tenant-1", uid: 10001, sessionID: "sid-keep"},
	}, ender.calls)

	zero := sessionOwnerContext("tenant-1", 0)
	_, err = server.RevokeSession(zero, &iampb.RevokeSessionRequest{SessionId: "sid-a"})
	require.Equal(t, codes.PermissionDenied, status.Code(err), "RevokeSession: err = %v", err)
	_, err = server.RevokeAllSessions(zero, &iampb.RevokeAllSessionsRequest{})
	require.Equal(t, codes.PermissionDenied, status.Code(err), "RevokeAllSessions: err = %v", err)
	_, err = server.RevokeOtherSessions(zero, &iampb.RevokeOtherSessionsRequest{TenantId: "tenant-1", KeepSessionId: "sid-keep"})
	require.Equal(t, codes.PermissionDenied, status.Code(err), "RevokeOtherSessions: err = %v", err)
	require.Len(t, ender.calls, 3, "account 0 reached the ender")
}

// A session store that cannot list or delete fails the verb: no deletion
// error is dropped, and an unknown kept id is not found.
func TestSessionEnd_RecordStoreErrorsFail(t *testing.T) {
	ctx := sessionOwnerContext("t1", 30001)
	seed := func() *failingRecordStorage {
		storage := &failingRecordStorage{MemorySessionStorage: iam.NewMemorySessionStorage()}
		now := time.Now()
		for _, id := range []string{"keep", "other1"} {
			require.NoError(t, storage.CreateSession(context.Background(), &iam.Session{
				ID: id, UserID: 30001, TenantID: "t1", Created: now, LastActivity: now, Expires: now.Add(time.Hour),
			}))
		}
		return storage
	}
	serve := func(storage *failingRecordStorage) *SessionServer {
		return NewSessionServer(NewSessionServiceAdapter(storage), userIDCallerAccounts{}, newTestSessionLogger()).
			WithSessionEnder(storageEnder(t, storage))
	}

	listing := seed()
	listing.errList = errors.New("list failure")
	_, err := serve(listing).RevokeAllSessions(ctx, &iampb.RevokeAllSessionsRequest{})
	require.Equal(t, codes.Internal, status.Code(err), "RevokeAllSessions, list error: err = %v", err)
	_, err = serve(listing).RevokeOtherSessions(ctx, &iampb.RevokeOtherSessionsRequest{TenantId: "t1", KeepSessionId: "keep"})
	require.Equal(t, codes.Internal, status.Code(err), "RevokeOtherSessions, list error: err = %v", err)

	deleting := seed()
	deleting.errDel = errors.New("delete failure")
	_, err = serve(deleting).RevokeAllSessions(ctx, &iampb.RevokeAllSessionsRequest{})
	require.Equal(t, codes.Internal, status.Code(err), "RevokeAllSessions, delete error: err = %v", err)
	_, err = serve(deleting).RevokeOtherSessions(ctx, &iampb.RevokeOtherSessionsRequest{TenantId: "t1", KeepSessionId: "keep"})
	require.Equal(t, codes.Internal, status.Code(err), "RevokeOtherSessions, delete error: err = %v", err)
	_, err = serve(deleting).RevokeSession(ctx, &iampb.RevokeSessionRequest{SessionId: "other1"})
	require.Equal(t, codes.Internal, status.Code(err), "RevokeSession, delete error: err = %v", err)
	requireSessionKept(t, deleting.MemorySessionStorage, "keep", "other1")

	fine := seed()
	_, err = serve(fine).RevokeOtherSessions(ctx, &iampb.RevokeOtherSessionsRequest{TenantId: "t1", KeepSessionId: "nonexistent"})
	require.Equal(t, codes.NotFound, status.Code(err), "unknown kept id: err = %v", err)
	requireSessionKept(t, fine.MemorySessionStorage, "keep", "other1")
}

// failingRecordStorage is a session storage whose listing or deletion fails
// while its error is set.
type failingRecordStorage struct {
	*iam.MemorySessionStorage
	errList error
	errDel  error
}

func (s *failingRecordStorage) GetSessionsByUser(ctx context.Context, tenantID string, uid uint64) ([]*iam.Session, error) {
	if s.errList != nil {
		return nil, s.errList
	}
	return s.MemorySessionStorage.GetSessionsByUser(ctx, tenantID, uid)
}

// ListSessionIDsByUser fails like GetSessionsByUser: ending all sessions lists
// the records with it, and the embedded storage would answer without the fault.
func (s *failingRecordStorage) ListSessionIDsByUser(ctx context.Context, tenantID string, uid uint64) ([]string, error) {
	if s.errList != nil {
		return nil, s.errList
	}
	return s.MemorySessionStorage.ListSessionIDsByUser(ctx, tenantID, uid)
}

func (s *failingRecordStorage) DeleteSession(ctx context.Context, sessionID string) error {
	if s.errDel != nil {
		return s.errDel
	}
	return s.MemorySessionStorage.DeleteSession(ctx, sessionID)
}
