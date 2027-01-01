//go:build mcp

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

package mcp

import (
	"context"
	cryptorand "crypto/rand"
	"crypto/rsa"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	qberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
)

const (
	mcpEndSubject      = "10001"
	mcpEndUserID       = uint64(10001)
	mcpEndOtherSubject = "20002"
	mcpEndOtherUserID  = uint64(20002)
	mcpEndOtherTenant  = "tenant-2"
	mcpEndIssuer       = "https://mcp-session-end.example.com"
	mcpEndFailText     = "token store down at shard-11"
)

// mcpEndTokenStorage is the provider's token store. While fail is set, every
// revocation fails, so a call cannot end a session's tokens.
type mcpEndTokenStorage struct {
	*iam.MemoryStorage
	mu   sync.Mutex
	fail bool
	// listErr, when set, fails every listing of an account's tokens.
	listErr error
}

func (s *mcpEndTokenStorage) failing() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.fail
}

func (s *mcpEndTokenStorage) setFail(fail bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.fail = fail
}

func (s *mcpEndTokenStorage) RevokeToken(ctx context.Context, jti string) error {
	if s.failing() {
		return errors.New(mcpEndFailText)
	}
	return s.MemoryStorage.RevokeToken(ctx, jti)
}

func (s *mcpEndTokenStorage) RevokeTokenIfLive(ctx context.Context, jti string) (bool, error) {
	if s.failing() {
		return false, errors.New(mcpEndFailText)
	}
	return s.MemoryStorage.RevokeTokenIfLive(ctx, jti)
}

// sessionEndService is the session mock service with an OIDC provider.
type sessionEndService struct {
	sessionMockService
	oidc    *iam.OIDCProvider
	oidcErr error
}

func (m *sessionEndService) GetOIDCProvider(_ context.Context) (*iam.OIDCProvider, error) {
	return m.oidc, m.oidcErr
}

// mcpEndFixture is a ToolRegistry over a real OIDC provider and a real
// session manager with memory stores. The caller is account mcpEndUserID in
// sessionCallerTenant.
type mcpEndFixture struct {
	t        *testing.T
	provider *iam.OIDCProvider
	tokens   *mcpEndTokenStorage
	mgr      *iam.DefaultSessionManager
	svc      *sessionEndService
	reg      *ToolRegistry
}

var (
	mcpEndKeyOnce sync.Once
	mcpEndKey     *rsa.PrivateKey
	errMCPEndKey  error
)

// newMCPEndProvider builds a real OIDC provider over a memory token store
// that knows the accounts mcpEndUserID and mcpEndOtherUserID. The signing key
// is generated once per test binary.
func newMCPEndProvider(t *testing.T) (*iam.OIDCProvider, *mcpEndTokenStorage) {
	t.Helper()
	ctx := context.Background()
	mcpEndKeyOnce.Do(func() {
		mcpEndKey, errMCPEndKey = rsa.GenerateKey(cryptorand.Reader, 2048)
	})
	require.NoError(t, errMCPEndKey)
	keys, err := iam.NewSigningKeyManagerFromSigner(mcpEndKey, "RS256")
	require.NoError(t, err)

	tokens := &mcpEndTokenStorage{MemoryStorage: iam.NewMemoryStorage()}
	for _, user := range []*iam.User{
		{ID: mcpEndUserID, TenantID: sessionCallerTenant, Username: mcpEndSubject, Name: "End User", Email: "user10001@example.com", Lifecycle: iam.LifecycleActive},
		{ID: mcpEndOtherUserID, TenantID: sessionCallerTenant, Username: mcpEndOtherSubject, Name: "Other User", Email: "user20002@example.com", Lifecycle: iam.LifecycleActive},
	} {
		require.NoError(t, tokens.CreateUser(ctx, user))
	}
	provider, err := iam.NewOIDCProvider(&iam.OIDCConfig{
		Issuer:            mcpEndIssuer,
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

func newMCPEndFixture(t *testing.T) *mcpEndFixture {
	t.Helper()
	provider, tokens := newMCPEndProvider(t)
	mgr, err := iam.NewSessionManager()
	require.NoError(t, err)
	svc := &sessionEndService{
		sessionMockService: sessionMockService{sessionMgr: mgr, accounts: sessionCallerAccounts{}},
		oidc:               provider,
	}
	reg := &ToolRegistry{service: svc, logger: newTestLogger(t)}
	return &mcpEndFixture{t: t, provider: provider, tokens: tokens, mgr: mgr, svc: svc, reg: reg}
}

// login mints an access and a refresh token of session sid for the account,
// as a login does: no session record is stored.
func (f *mcpEndFixture) login(subject string, uid uint64, sid string) (string, string) {
	f.t.Helper()
	ctx := context.Background()
	refresh, _, err := f.provider.IssueSessionRefresh(ctx, iam.SessionRefreshOptions{
		Subject:  subject,
		TenantID: sessionCallerTenant,
		Scopes:   []string{"openid"},
		Session: iam.TokenSessionContext{
			UserID:     uid,
			Audience:   []string{mcpEndIssuer},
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
func (f *mcpEndFixture) record(id, tenantID string, uid uint64) {
	f.t.Helper()
	require.NoError(f.t, f.mgr.Create(context.Background(), &iam.SessionExt{
		ID:        id,
		TenantID:  tenantID,
		UserID:    uid,
		TokenHash: "hash-" + id,
		ExpiresAt: time.Now().Add(time.Hour),
	}))
}

func (f *mcpEndFixture) requireEnded(what, access, refresh string) {
	f.t.Helper()
	_, err := f.provider.ValidateAccessToken(context.Background(), access)
	require.Error(f.t, err, "%s: the access token still validates", what)
	_, err = f.provider.RefreshSession(context.Background(), iam.SessionRefreshRequest{RefreshToken: refresh})
	require.Error(f.t, err, "%s: the refresh token still renews", what)
}

// requireLive checks that the access token validates and the refresh token
// renews, and returns the renewed refresh token.
func (f *mcpEndFixture) requireLive(what, access, refresh string) string {
	f.t.Helper()
	_, err := f.provider.ValidateAccessToken(context.Background(), access)
	require.NoError(f.t, err, "%s: the access token no longer validates", what)
	renewed, err := f.provider.RefreshSession(context.Background(), iam.SessionRefreshRequest{RefreshToken: refresh})
	require.NoError(f.t, err, "%s: the refresh token no longer renews", what)
	return renewed.RefreshToken
}

func (f *mcpEndFixture) requireRecordGone(id string) {
	f.t.Helper()
	_, err := f.mgr.Get(context.Background(), id)
	require.Error(f.t, err, "session record %s is still stored", id)
}

func (f *mcpEndFixture) requireRecordKept(id string) {
	f.t.Helper()
	_, err := f.mgr.Get(context.Background(), id)
	require.NoError(f.t, err, "session record %s is gone", id)
}

func (f *mcpEndFixture) revoke(sid string) (interface{}, error) {
	return f.reg.executeIAMSessionRevoke(sessionCallerCtx(), map[string]interface{}{"session_id": sid})
}

func (f *mcpEndFixture) revokeOthers(keep string) (interface{}, error) {
	return f.reg.executeIAMSessionRevokeOthers(sessionCallerCtx(), map[string]interface{}{"keep_session_id": keep})
}

func (f *mcpEndFixture) revokeAll() (interface{}, error) {
	return f.reg.executeIAMSessionRevokeAll(sessionCallerCtx(), map[string]interface{}{})
}

func requireRevoked(t *testing.T, result interface{}, err error) {
	t.Helper()
	require.NoError(t, err)
	resultMap, ok := result.(map[string]interface{})
	require.True(t, ok)
	assert.Equal(t, true, resultMap["revoked"])
	assert.Contains(t, resultMap, "timestamp")
}

func requireErrorCode(t *testing.T, err error, code qberrors.ErrorCode) {
	t.Helper()
	require.Error(t, err)
	var qbErr *qberrors.QBError
	require.ErrorAs(t, err, &qbErr)
	assert.Equal(t, code, qbErr.Code, err.Error())
}

// The revoke tool ends the named session's access and refresh token and its
// record; a session without a record is ended by its tokens' id; the other
// sessions go on; an unknown id is not found.
func TestMCPSessionEnd_RevokeEndsItsTokens(t *testing.T) {
	f := newMCPEndFixture(t)
	accessA, refreshA := f.login(mcpEndSubject, mcpEndUserID, "sid-a")
	f.record(sessionCallerTenant+".sid-a", sessionCallerTenant, mcpEndUserID)
	accessB, refreshB := f.login(mcpEndSubject, mcpEndUserID, "sid-b")
	accessC, refreshC := f.login(mcpEndSubject, mcpEndUserID, "sid-c")

	result, err := f.revoke("sid-a")
	requireRevoked(t, result, err)
	f.requireEnded("revoked session with a record", accessA, refreshA)
	f.requireRecordGone(sessionCallerTenant + ".sid-a")
	refreshB = f.requireLive("other session", accessB, refreshB)

	result, err = f.revoke("sid-c")
	requireRevoked(t, result, err)
	f.requireEnded("revoked session without a record", accessC, refreshC)
	f.requireLive("other session", accessB, refreshB)

	_, err = f.revoke("sid-unknown")
	requireErrorCode(t, err, qberrors.ErrNotFound)
}

// The revoke-others tool ends every other session of the caller, with or
// without a record, and the kept session goes on.
func TestMCPSessionEnd_RevokeOthersKeepsTheKeptSession(t *testing.T) {
	f := newMCPEndFixture(t)
	accessKeep, refreshKeep := f.login(mcpEndSubject, mcpEndUserID, "sid-keep")
	accessB, refreshB := f.login(mcpEndSubject, mcpEndUserID, "sid-b")
	f.record(sessionCallerTenant+".sid-b", sessionCallerTenant, mcpEndUserID)
	accessC, refreshC := f.login(mcpEndSubject, mcpEndUserID, "sid-c")
	accessO, refreshO := f.login(mcpEndOtherSubject, mcpEndOtherUserID, "sid-o")

	result, err := f.revokeOthers("sid-keep")
	requireRevoked(t, result, err)
	f.requireEnded("other session with a record", accessB, refreshB)
	f.requireRecordGone(sessionCallerTenant + ".sid-b")
	f.requireEnded("other session without a record", accessC, refreshC)
	f.requireLive("kept session", accessKeep, refreshKeep)
	f.requireLive("another account's session", accessO, refreshO)
}

// The revoke-all tool ends every session of the caller, tokens and records;
// another account's session goes on.
func TestMCPSessionEnd_RevokeAllEndsEveryToken(t *testing.T) {
	f := newMCPEndFixture(t)
	accessA, refreshA := f.login(mcpEndSubject, mcpEndUserID, "sid-a")
	f.record(sessionCallerTenant+".sid-a", sessionCallerTenant, mcpEndUserID)
	accessB, refreshB := f.login(mcpEndSubject, mcpEndUserID, "sid-b")
	accessO, refreshO := f.login(mcpEndOtherSubject, mcpEndOtherUserID, "sid-o")

	result, err := f.revokeAll()
	requireRevoked(t, result, err)
	f.requireEnded("session with a record", accessA, refreshA)
	f.requireRecordGone(sessionCallerTenant + ".sid-a")
	f.requireEnded("session without a record", accessB, refreshB)
	f.requireLive("another account's session", accessO, refreshO)
}

// A session of another account or another tenant is refused, and stays
// alive.
func TestMCPSessionEnd_AnotherAccountOrTenantRefused(t *testing.T) {
	f := newMCPEndFixture(t)
	accessO, refreshO := f.login(mcpEndOtherSubject, mcpEndOtherUserID, "sid-o")
	f.record(sessionCallerTenant+".sid-o", sessionCallerTenant, mcpEndOtherUserID)
	f.record("sid-t", mcpEndOtherTenant, mcpEndUserID)
	accessMine, refreshMine := f.login(mcpEndSubject, mcpEndUserID, "sid-mine")

	for _, sid := range []string{"sid-o", "sid-t"} {
		_, err := f.revoke(sid)
		requireForbidden(t, err)
		_, err = f.revokeOthers(sid)
		requireForbidden(t, err)
	}
	f.requireRecordKept(sessionCallerTenant + ".sid-o")
	f.requireRecordKept("sid-t")
	f.requireLive("another account's session", accessO, refreshO)
	f.requireLive("the caller's own session", accessMine, refreshMine)
}

// A token store that fails fails every tool with no cause in the error, and
// the session record stays.
func TestMCPSessionEnd_FailingTokenStoreFails(t *testing.T) {
	f := newMCPEndFixture(t)
	f.login(mcpEndSubject, mcpEndUserID, "sid-a")
	f.record(sessionCallerTenant+".sid-a", sessionCallerTenant, mcpEndUserID)
	f.login(mcpEndSubject, mcpEndUserID, "sid-keep")
	f.tokens.setFail(true)

	calls := map[string]func() (interface{}, error){
		"revoke":        func() (interface{}, error) { return f.revoke("sid-a") },
		"revoke others": func() (interface{}, error) { return f.revokeOthers("sid-keep") },
		"revoke all":    f.revokeAll,
	}
	for name, call := range calls {
		result, err := call()
		assert.Nil(t, result, name)
		requireErrorCode(t, err, qberrors.ErrInternal)
		assert.NotContains(t, err.Error(), mcpEndFailText, name)
		assert.NotContains(t, err.Error(), "shard-11", name)
		var endErr *iam.SessionEndError
		assert.False(t, errors.As(err, &endErr), "%s: the cause must not reach the client", name)
	}
	f.requireRecordKept(sessionCallerTenant + ".sid-a")
}

// Without an OIDC provider no tool can end a token, so each refuses and ends
// nothing.
func TestMCPSessionEnd_NoProviderRefuses(t *testing.T) {
	cases := map[string]func(f *mcpEndFixture){
		"nil provider":   func(f *mcpEndFixture) { f.svc.oidc = nil },
		"provider error": func(f *mcpEndFixture) { f.svc.oidcErr = errors.New("provider down") },
	}
	for name, breakProvider := range cases {
		t.Run(name, func(t *testing.T) {
			f := newMCPEndFixture(t)
			accessA, refreshA := f.login(mcpEndSubject, mcpEndUserID, "sid-a")
			f.record(sessionCallerTenant+".sid-a", sessionCallerTenant, mcpEndUserID)
			accessKeep, refreshKeep := f.login(mcpEndSubject, mcpEndUserID, "sid-keep")
			breakProvider(f)

			_, err := f.revoke("sid-a")
			requireErrorCode(t, err, qberrors.ErrUnavailable)
			_, err = f.revokeOthers("sid-keep")
			requireErrorCode(t, err, qberrors.ErrUnavailable)
			_, err = f.revokeAll()
			requireErrorCode(t, err, qberrors.ErrUnavailable)

			f.requireRecordKept(sessionCallerTenant + ".sid-a")
			f.requireLive("session a", accessA, refreshA)
			f.requireLive("kept session", accessKeep, refreshKeep)
		})
	}

	t.Run("service without a provider", func(t *testing.T) {
		f := newMCPEndFixture(t)
		accessA, refreshA := f.login(mcpEndSubject, mcpEndUserID, "sid-a")
		f.reg.service = &f.svc.sessionMockService
		_, err := f.revoke("sid-a")
		requireErrorCode(t, err, qberrors.ErrUnavailable)
		f.requireLive("session a", accessA, refreshA)
	})
}

// An empty session id names the missing argument.
func TestMCPSessionEnd_EmptyIDNamesTheArgument(t *testing.T) {
	f := newMCPEndFixture(t)
	_, err := f.revoke("")
	requireErrorCode(t, err, qberrors.ErrInvalidInput)
	assert.Contains(t, err.Error(), "session_id")
	_, err = f.revokeOthers("")
	requireErrorCode(t, err, qberrors.ErrInvalidInput)
	assert.Contains(t, err.Error(), "keep_session_id")
}
