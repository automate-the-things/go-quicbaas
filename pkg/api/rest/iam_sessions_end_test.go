//go:build rest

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

package rest

import (
	"context"
	stderrors "errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	"github.com/jeremyhahn/go-quicbaas/pkg/testutil"
)

const (
	sessionEndOtherSubject = "30002"
	sessionEndOtherUserID  = uint64(30002)
	sessionEndOtherTenant  = "t2"
	sessionEndFailText     = "token store down at shard-9"
)

// sessionEndTokenStorage is the provider's token store. While fail is set,
// every revocation fails, so a call cannot end a session's tokens.
type sessionEndTokenStorage struct {
	*iam.MemoryStorage
	mu   sync.Mutex
	fail bool
	// listErr, when set, fails every listing of an account's tokens.
	listErr error
}

func (s *sessionEndTokenStorage) failing() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.fail
}

func (s *sessionEndTokenStorage) setFail(fail bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.fail = fail
}

func (s *sessionEndTokenStorage) RevokeToken(ctx context.Context, jti string) error {
	if s.failing() {
		return stderrors.New(sessionEndFailText)
	}
	return s.MemoryStorage.RevokeToken(ctx, jti)
}

func (s *sessionEndTokenStorage) RevokeTokenIfLive(ctx context.Context, jti string) (bool, error) {
	if s.failing() {
		return false, stderrors.New(sessionEndFailText)
	}
	return s.MemoryStorage.RevokeTokenIfLive(ctx, jti)
}

// sessionEndFixture is a REST handler over a real OIDC provider and a real
// session manager with memory stores. The caller is logoutSubject (account
// logoutUserID) in logoutTenant.
type sessionEndFixture struct {
	t        *testing.T
	provider *iam.OIDCProvider
	tokens   *sessionEndTokenStorage
	mgr      *iam.DefaultSessionManager
	svc      *mockServiceWithSessions
	handler  *IAMHandler
}

func newSessionEndFixture(t *testing.T) *sessionEndFixture {
	t.Helper()
	storage := iam.NewMemoryStorage()
	tokens := &sessionEndTokenStorage{MemoryStorage: storage}
	provider := newLogoutOIDCProviderWithTokens(t, storage, tokens)
	require.NoError(t, storage.CreateUser(context.Background(), &iam.User{
		ID:        sessionEndOtherUserID,
		TenantID:  logoutTenant,
		Username:  sessionEndOtherSubject,
		Name:      "Other User",
		Email:     "user30002@example.com",
		Lifecycle: iam.LifecycleActive,
	}))
	mgr, err := iam.NewSessionManager()
	require.NoError(t, err)
	svc := &mockServiceWithSessions{QuicBaaS: testutil.NewMockQuicBaaS(), mgr: mgr, oidc: provider}
	handler, cleanup := setupHandlerWithService(t, svc)
	t.Cleanup(cleanup)
	return &sessionEndFixture{t: t, provider: provider, tokens: tokens, mgr: mgr, svc: svc, handler: handler}
}

// login mints an access and a refresh token of session sid for the account,
// as a login does: no session record is stored.
func (f *sessionEndFixture) login(subject string, uid uint64, sid string) (string, string) {
	f.t.Helper()
	return issueSessionCredentials(f.t, f.provider, subject, uid, sid)
}

// issueSessionCredentials mints an access and a refresh token of session sid
// for the account in logoutTenant, as a login does.
func issueSessionCredentials(t *testing.T, provider *iam.OIDCProvider, subject string, uid uint64, sid string) (string, string) {
	t.Helper()
	ctx := context.Background()
	refresh, _, err := provider.IssueSessionRefresh(ctx, iam.SessionRefreshOptions{
		Subject:  subject,
		TenantID: logoutTenant,
		Scopes:   []string{"openid"},
		Session: iam.TokenSessionContext{
			UserID:     uid,
			Audience:   []string{logoutIssuer},
			AuthMethod: "fido2",
			SessionID:  sid,
		},
	})
	require.NoError(t, err)
	renewed, err := provider.RefreshSession(ctx, iam.SessionRefreshRequest{RefreshToken: refresh})
	require.NoError(t, err)
	return renewed.AccessToken, renewed.RefreshToken
}

// record stores a session record under id for the account in tenantID.
func (f *sessionEndFixture) record(id, tenantID string, uid uint64) {
	f.t.Helper()
	require.NoError(f.t, f.mgr.Create(context.Background(), &iam.SessionExt{
		ID:        id,
		TenantID:  tenantID,
		UserID:    uid,
		TokenHash: "hash-" + id,
		ExpiresAt: time.Now().Add(time.Hour),
	}))
}

func (f *sessionEndFixture) requireEnded(what, access, refresh string) {
	f.t.Helper()
	_, err := f.provider.ValidateAccessToken(context.Background(), access)
	require.Error(f.t, err, "%s: the access token still validates", what)
	_, err = f.provider.RefreshSession(context.Background(), iam.SessionRefreshRequest{RefreshToken: refresh})
	require.Error(f.t, err, "%s: the refresh token still renews", what)
}

// requireLive checks that the access token validates and the refresh token
// renews, and returns the renewed refresh token, since renewing spends the
// presented one.
func (f *sessionEndFixture) requireLive(what, access, refresh string) string {
	f.t.Helper()
	_, err := f.provider.ValidateAccessToken(context.Background(), access)
	require.NoError(f.t, err, "%s: the access token no longer validates", what)
	renewed, err := f.provider.RefreshSession(context.Background(), iam.SessionRefreshRequest{RefreshToken: refresh})
	require.NoError(f.t, err, "%s: the refresh token no longer renews", what)
	return renewed.RefreshToken
}

func (f *sessionEndFixture) requireRecordGone(id string) {
	f.t.Helper()
	_, err := f.mgr.Get(context.Background(), id)
	require.Error(f.t, err, "session record %s is still stored", id)
}

func (f *sessionEndFixture) requireRecordKept(id string) {
	f.t.Helper()
	_, err := f.mgr.Get(context.Background(), id)
	require.NoError(f.t, err, "session record %s is gone", id)
}

func sessionEndCaller() context.Context {
	return ctxWithTestSubject(context.Background(), logoutSubject, logoutTenant)
}

func (f *sessionEndFixture) revoke(sessionID string) *httptest.ResponseRecorder {
	f.t.Helper()
	r := httptest.NewRequest(http.MethodDelete, "/api/v1/iam/sessions/"+sessionID, nil)
	rctx := chi.NewRouteContext()
	rctx.URLParams.Add("id", sessionID)
	r = r.WithContext(context.WithValue(sessionEndCaller(), chi.RouteCtxKey, rctx))
	w := httptest.NewRecorder()
	f.handler.RevokeSession(w, r)
	return w
}

func (f *sessionEndFixture) revokeOthers(keep string) *httptest.ResponseRecorder {
	f.t.Helper()
	return f.postRevokeOthers(`{"keep_session_id":"` + keep + `"}`)
}

func (f *sessionEndFixture) revokeOthersIn(tenantID, keep string) *httptest.ResponseRecorder {
	f.t.Helper()
	return f.postRevokeOthers(`{"tenant_id":"` + tenantID + `","keep_session_id":"` + keep + `"}`)
}

func (f *sessionEndFixture) postRevokeOthers(body string) *httptest.ResponseRecorder {
	f.t.Helper()
	r := httptest.NewRequest(http.MethodPost, "/api/v1/iam/sessions/revoke-others",
		strings.NewReader(body)).WithContext(sessionEndCaller())
	w := httptest.NewRecorder()
	f.handler.RevokeOtherSessions(w, r)
	return w
}

func (f *sessionEndFixture) revokeAll(query string) *httptest.ResponseRecorder {
	f.t.Helper()
	r := httptest.NewRequest(http.MethodDelete, "/api/v1/iam/sessions"+query, nil).WithContext(sessionEndCaller())
	w := httptest.NewRecorder()
	f.handler.RevokeAllSessions(w, r)
	return w
}

// RevokeSession ends the named session's access and refresh token and its
// record; a session without a record is ended by its tokens' id; the other
// sessions go on.
func TestRESTSessionEnd_RevokeSessionEndsItsTokens(t *testing.T) {
	f := newSessionEndFixture(t)
	accessA, refreshA := f.login(logoutSubject, logoutUserID, "sid-a")
	f.record(logoutTenant+".sid-a", logoutTenant, logoutUserID)
	accessB, refreshB := f.login(logoutSubject, logoutUserID, "sid-b")
	accessC, refreshC := f.login(logoutSubject, logoutUserID, "sid-c")

	w := f.revoke("sid-a")
	require.Equal(t, http.StatusNoContent, w.Code, w.Body.String())
	f.requireEnded("revoked session with a record", accessA, refreshA)
	f.requireRecordGone(logoutTenant + ".sid-a")
	refreshB = f.requireLive("other session", accessB, refreshB)

	w = f.revoke("sid-c")
	require.Equal(t, http.StatusNoContent, w.Code, "a session without a record is ended by its tokens' id: %s", w.Body.String())
	f.requireEnded("revoked session without a record", accessC, refreshC)
	f.requireLive("other session", accessB, refreshB)

	w = f.revoke("sid-unknown")
	assert.Equal(t, http.StatusNotFound, w.Code, w.Body.String())
}

// RevokeOtherSessions ends every other session of the caller, with or
// without a record, and the kept session goes on.
func TestRESTSessionEnd_RevokeOtherSessionsKeepsTheKeptSession(t *testing.T) {
	f := newSessionEndFixture(t)
	accessKeep, refreshKeep := f.login(logoutSubject, logoutUserID, "sid-keep")
	accessB, refreshB := f.login(logoutSubject, logoutUserID, "sid-b")
	f.record(logoutTenant+".sid-b", logoutTenant, logoutUserID)
	accessC, refreshC := f.login(logoutSubject, logoutUserID, "sid-c")
	accessO, refreshO := f.login(sessionEndOtherSubject, sessionEndOtherUserID, "sid-o")

	w := f.revokeOthers("sid-keep")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), `"kept_session_id":"sid-keep"`)
	f.requireEnded("other session with a record", accessB, refreshB)
	f.requireRecordGone(logoutTenant + ".sid-b")
	f.requireEnded("other session without a record", accessC, refreshC)
	f.requireLive("kept session", accessKeep, refreshKeep)
	f.requireLive("another account's session", accessO, refreshO)
}

// RevokeAllSessions ends every session of the caller, tokens and records;
// with ?except= the kept session goes on. Another account's session goes on.
func TestRESTSessionEnd_RevokeAllSessionsEndsEveryToken(t *testing.T) {
	f := newSessionEndFixture(t)
	accessA, refreshA := f.login(logoutSubject, logoutUserID, "sid-a")
	f.record(logoutTenant+".sid-a", logoutTenant, logoutUserID)
	accessB, refreshB := f.login(logoutSubject, logoutUserID, "sid-b")
	accessO, refreshO := f.login(sessionEndOtherSubject, sessionEndOtherUserID, "sid-o")

	w := f.revokeAll("")
	require.Equal(t, http.StatusNoContent, w.Code, w.Body.String())
	f.requireEnded("session with a record", accessA, refreshA)
	f.requireRecordGone(logoutTenant + ".sid-a")
	f.requireEnded("session without a record", accessB, refreshB)
	f.requireLive("another account's session", accessO, refreshO)
}

func TestRESTSessionEnd_RevokeAllExceptKeepsTheKeptSession(t *testing.T) {
	f := newSessionEndFixture(t)
	accessKeep, refreshKeep := f.login(logoutSubject, logoutUserID, "sid-keep")
	accessB, refreshB := f.login(logoutSubject, logoutUserID, "sid-b")
	f.record(logoutTenant+".sid-b", logoutTenant, logoutUserID)
	accessC, refreshC := f.login(logoutSubject, logoutUserID, "sid-c")

	w := f.revokeAll("?except=sid-keep")
	require.Equal(t, http.StatusNoContent, w.Code, w.Body.String())
	f.requireEnded("other session with a record", accessB, refreshB)
	f.requireRecordGone(logoutTenant + ".sid-b")
	f.requireEnded("other session without a record", accessC, refreshC)
	f.requireLive("kept session", accessKeep, refreshKeep)
}

// A session of another account or another tenant is refused by every verb,
// and stays alive.
func TestRESTSessionEnd_AnotherAccountOrTenantRefused(t *testing.T) {
	f := newSessionEndFixture(t)
	accessO, refreshO := f.login(sessionEndOtherSubject, sessionEndOtherUserID, "sid-o")
	f.record(logoutTenant+".sid-o", logoutTenant, sessionEndOtherUserID)
	f.record("sid-t", sessionEndOtherTenant, logoutUserID)
	accessMine, refreshMine := f.login(logoutSubject, logoutUserID, "sid-mine")

	for _, sid := range []string{"sid-o", "sid-t"} {
		w := f.revoke(sid)
		assert.Equal(t, http.StatusForbidden, w.Code, "revoke %s: %s", sid, w.Body.String())
		w = f.revokeOthers(sid)
		assert.Equal(t, http.StatusForbidden, w.Code, "revoke others keeping %s: %s", sid, w.Body.String())
		w = f.revokeAll("?except=" + sid)
		assert.Equal(t, http.StatusForbidden, w.Code, "revoke all except %s: %s", sid, w.Body.String())
	}
	f.requireRecordKept(logoutTenant + ".sid-o")
	f.requireRecordKept("sid-t")
	f.requireLive("another account's session", accessO, refreshO)
	f.requireLive("the caller's own session", accessMine, refreshMine)
}

// numericNameService resolves a caller whose username is the digits of
// another account's ID to the caller's own account.
type numericNameService struct {
	*mockServiceWithSessions
}

func (s *numericNameService) ResolveCallerAccount(ctx context.Context, subject interfaces.Subject) (uint64, error) {
	if subject.ID == sessionEndOtherSubject {
		return logoutUserID, nil
	}
	return s.mockServiceWithSessions.ResolveCallerAccount(ctx, subject)
}

// A user_id of digits names an account: a caller whose username is the digits
// of another account's ID is refused for that number, lists nothing and ends
// nothing, and is answered for the number of their own account.
func TestRESTSessionEnd_NumericUserIDIsAnAccount(t *testing.T) {
	f := newSessionEndFixture(t)
	f.handler.server.service = &numericNameService{mockServiceWithSessions: f.svc}
	access, refresh := f.login(sessionEndOtherSubject, logoutUserID, "sid-mine")
	caller := ctxWithTestSubject(context.Background(), sessionEndOtherSubject, logoutTenant)
	call := func(method, userID string, verb http.HandlerFunc) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		verb(w, httptest.NewRequest(method, "/api/v1/iam/sessions?user_id="+userID, nil).WithContext(caller))
		return w
	}

	w := call(http.MethodGet, sessionEndOtherSubject, f.handler.ListSessions)
	assert.Equal(t, http.StatusForbidden, w.Code, "list: %s", w.Body.String())
	w = call(http.MethodDelete, sessionEndOtherSubject, f.handler.RevokeAllSessions)
	assert.Equal(t, http.StatusForbidden, w.Code, "revoke all: %s", w.Body.String())
	refresh = f.requireLive("the caller's session", access, refresh)

	w = call(http.MethodGet, logoutSubject, f.handler.ListSessions)
	assert.Equal(t, http.StatusOK, w.Code, "list: %s", w.Body.String())
	w = call(http.MethodDelete, logoutSubject, f.handler.RevokeAllSessions)
	assert.Equal(t, http.StatusNoContent, w.Code, "revoke all: %s", w.Body.String())
	f.requireEnded("the caller's session", access, refresh)
}

// RevokeOtherSessions refuses a tenant that is not the caller's and ends
// nothing; the caller's own tenant and no tenant are the same call.
func TestRESTSessionEnd_RevokeOthersChecksTheTenant(t *testing.T) {
	f := newSessionEndFixture(t)
	accessKeep, refreshKeep := f.login(logoutSubject, logoutUserID, "sid-keep")
	accessB, refreshB := f.login(logoutSubject, logoutUserID, "sid-b")
	f.record(logoutTenant+".sid-b", logoutTenant, logoutUserID)

	w := f.revokeOthersIn(sessionEndOtherTenant, "sid-keep")
	assert.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), "tenant_id does not match authenticated tenant")
	f.requireRecordKept(logoutTenant + ".sid-b")
	refreshB = f.requireLive("other session", accessB, refreshB)

	w = f.revokeOthersIn(logoutTenant, "sid-keep")
	assert.Equal(t, http.StatusOK, w.Code, w.Body.String())
	f.requireEnded("other session", accessB, refreshB)
	f.requireLive("kept session", accessKeep, refreshKeep)
}

// A token store that fails fails every verb with no cause in the answer, and
// the session record stays.
func TestRESTSessionEnd_FailingTokenStoreFails(t *testing.T) {
	f := newSessionEndFixture(t)
	f.login(logoutSubject, logoutUserID, "sid-a")
	f.record(logoutTenant+".sid-a", logoutTenant, logoutUserID)
	f.login(logoutSubject, logoutUserID, "sid-keep")
	f.tokens.setFail(true)

	for name, w := range map[string]*httptest.ResponseRecorder{
		"revoke":            f.revoke("sid-a"),
		"revoke others":     f.revokeOthers("sid-keep"),
		"revoke all":        f.revokeAll(""),
		"revoke all except": f.revokeAll("?except=sid-keep"),
	} {
		assert.Equal(t, http.StatusInternalServerError, w.Code, "%s: %s", name, w.Body.String())
		assert.NotContains(t, w.Body.String(), sessionEndFailText, name)
		assert.NotContains(t, w.Body.String(), "shard-9", name)
	}
	f.requireRecordKept(logoutTenant + ".sid-a")
}

// A session that cannot be told apart from another login is a conflict with
// the advice, and no other failure shows its cause.
func TestRESTSessionEnd_AmbiguousSessionConflicts(t *testing.T) {
	f := newSessionEndFixture(t)
	ambiguous := &iam.SessionEndAmbiguousError{SessionID: "secret-sid"}
	const advice = "the session cannot be told apart from another login; ending all sessions ends it"
	for name, tc := range map[string]struct {
		err  error
		code int
		text string
	}{
		"bare":    {ambiguous, http.StatusConflict, advice},
		"wrapped": {stderrors.Join(stderrors.New("shard-9"), ambiguous), http.StatusConflict, advice},
		"plain":   {stderrors.New("shard-9"), http.StatusInternalServerError, "failed to end session"},
	} {
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodDelete, "/api/v1/iam/sessions/sid-a", nil)
		f.handler.respondSessionEndError(w, r, tc.err)
		assert.Equal(t, tc.code, w.Code, "%s: %s", name, w.Body.String())
		assert.Contains(t, w.Body.String(), tc.text, name)
		assert.NotContains(t, w.Body.String(), "secret-sid", name)
		assert.NotContains(t, w.Body.String(), "shard-9", name)
	}
}

// Without an OIDC provider no verb can end a token, so each refuses and ends
// nothing.
func TestRESTSessionEnd_NoProviderRefuses(t *testing.T) {
	f := newSessionEndFixture(t)
	accessA, refreshA := f.login(logoutSubject, logoutUserID, "sid-a")
	f.record(logoutTenant+".sid-a", logoutTenant, logoutUserID)
	accessKeep, refreshKeep := f.login(logoutSubject, logoutUserID, "sid-keep")
	f.svc.oidc = nil

	for name, w := range map[string]*httptest.ResponseRecorder{
		"revoke":            f.revoke("sid-a"),
		"revoke others":     f.revokeOthers("sid-keep"),
		"revoke all":        f.revokeAll(""),
		"revoke all except": f.revokeAll("?except=sid-keep"),
	} {
		assert.Equal(t, http.StatusServiceUnavailable, w.Code, "%s: %s", name, w.Body.String())
		assert.Contains(t, w.Body.String(), "credential revocation not available", name)
	}
	f.requireRecordKept(logoutTenant + ".sid-a")
	f.requireLive("session a", accessA, refreshA)
	f.requireLive("kept session", accessKeep, refreshKeep)

	f.svc.oidcErr = stderrors.New("provider down")
	f.svc.oidc = f.provider
	w := f.revoke("sid-a")
	assert.Equal(t, http.StatusServiceUnavailable, w.Code, w.Body.String())
	f.requireRecordKept(logoutTenant + ".sid-a")
}
