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

package embedded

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

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/auth"
	qberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	sdkerrors "github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
)

const (
	endTenant      = "t-1"
	endOtherTenant = "t-2"
	endUserID      = uint64(10001)
	endOtherUserID = uint64(20002)
	endIssuer      = "https://embedded-session-end.example.com"
)

var (
	errEndTokenStore = errors.New("token store down")
	errEndIdentity   = errors.New("identity store down")
)

// sessionAccounts is the caller-account resolver of the session test
// services: a table from the subject's ID to its account. A subject that is
// not in the table is refused, as the service refuses one that names no
// account.
type sessionAccounts struct {
	accounts   map[string]uint64
	accountErr error
}

func (a sessionAccounts) ResolveCallerAccount(_ context.Context, subject interfaces.Subject) (uint64, error) {
	if a.accountErr != nil {
		return 0, a.accountErr
	}
	uid, ok := a.accounts[subject.ID]
	if !ok {
		return 0, &qberrors.QBError{
			Code: qberrors.ErrForbidden,
			Op:   "Service.ResolveCallerAccount",
			Err:  &service.CallerAccountRefusedError{Reason: "no user account matches the authenticated caller"},
		}
	}
	return uid, nil
}

// newSessionAccounts resolves the numeric subjects the session tests bind and
// the username "alice", which is account endUserID.
func newSessionAccounts() sessionAccounts {
	return sessionAccounts{accounts: map[string]uint64{
		"10001": 10001,
		"10002": 10002,
		"20002": 20002,
		"alice": endUserID,
	}}
}

// noResolverSessionService has sessions and a provider but cannot resolve a
// caller's account.
type noResolverSessionService struct {
	service.QuicBaaS
	sessions service.SessionManager
	oidc     *iam.OIDCProvider
}

func (s *noResolverSessionService) GetSessionManager(_ context.Context) (service.SessionManager, error) {
	return s.sessions, nil
}

func (s *noResolverSessionService) GetOIDCProvider(_ context.Context) (*iam.OIDCProvider, error) {
	return s.oidc, nil
}

// noProviderSessionService has sessions and resolves accounts but has no
// OIDC provider accessor.
type noProviderSessionService struct {
	service.QuicBaaS
	sessionAccounts
	sessions service.SessionManager
}

func (s *noProviderSessionService) GetSessionManager(_ context.Context) (service.SessionManager, error) {
	return s.sessions, nil
}

// endTokenStorage is the provider's token store. While fail is set, every
// revocation fails.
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
		return errEndTokenStore
	}
	return s.MemoryStorage.RevokeToken(ctx, jti)
}

func (s *endTokenStorage) RevokeTokenIfLive(ctx context.Context, jti string) (bool, error) {
	if s.failing() {
		return false, errEndTokenStore
	}
	return s.MemoryStorage.RevokeTokenIfLive(ctx, jti)
}

var (
	endKeyOnce sync.Once
	endKey     *rsa.PrivateKey
	endKeyErr  error
)

// newSessionEndProvider builds a real OIDC provider over a memory token store
// that knows the accounts the session tests use. The signing key is generated
// once per test binary.
func newSessionEndProvider(t *testing.T) (*iam.OIDCProvider, *endTokenStorage) {
	t.Helper()
	endKeyOnce.Do(func() {
		endKey, endKeyErr = rsa.GenerateKey(cryptorand.Reader, 2048)
	})
	require.NoError(t, endKeyErr)
	keys, err := iam.NewSigningKeyManagerFromSigner(endKey, "RS256")
	require.NoError(t, err)

	tokens := &endTokenStorage{MemoryStorage: iam.NewMemoryStorage()}
	for _, user := range []*iam.User{
		{ID: 10001, TenantID: endTenant, Username: "alice", Name: "Alice", Email: "alice@example.com", Lifecycle: iam.LifecycleActive},
		{ID: 10002, TenantID: endTenant, Username: "bob", Name: "Bob", Email: "bob@example.com", Lifecycle: iam.LifecycleActive},
		{ID: 20002, TenantID: endTenant, Username: "carol", Name: "Carol", Email: "carol@example.com", Lifecycle: iam.LifecycleActive},
	} {
		require.NoError(t, tokens.CreateUser(context.Background(), user))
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

// sessionEndFixture is the embedded session surface over a real OIDC provider
// and a real session manager with memory stores.
type sessionEndFixture struct {
	t        *testing.T
	provider *iam.OIDCProvider
	tokens   *endTokenStorage
	mgr      *iam.DefaultSessionManager
	svc      *mockQuicBaaSWithSessions
}

func newSessionEndFixture(t *testing.T) *sessionEndFixture {
	t.Helper()
	provider, tokens := newSessionEndProvider(t)
	mgr, err := iam.NewSessionManager()
	require.NoError(t, err)
	return &sessionEndFixture{
		t: t, provider: provider, tokens: tokens, mgr: mgr,
		svc: &mockQuicBaaSWithSessions{sessions: mgr, oidc: provider, sessionAccounts: newSessionAccounts()},
	}
}

// endTokens is the token pair of one login.
type endTokens struct{ access, refresh string }

// login mints an access and a refresh token of session sid for the account,
// as a login does: no session record is stored.
func (f *sessionEndFixture) login(uid uint64, sid string) *endTokens {
	f.t.Helper()
	ctx := context.Background()
	refresh, _, err := f.provider.IssueSessionRefresh(ctx, iam.SessionRefreshOptions{
		Subject:  "login-name",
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
	return &endTokens{access: renewed.AccessToken, refresh: renewed.RefreshToken}
}

// record stores a session record under id for the account in tenantID.
func (f *sessionEndFixture) record(id, tenantID string, uid uint64) {
	f.t.Helper()
	seedSession(f.t, f.mgr, id, uid, tenantID)
}

// requireEnded checks that neither token of the pair works. Both are tried,
// so a failure names each token that still works.
func (f *sessionEndFixture) requireEnded(what string, tokens *endTokens) {
	f.t.Helper()
	_, accessErr := f.provider.ValidateAccessToken(context.Background(), tokens.access)
	assert.Error(f.t, accessErr, "%s: the access token still validates", what)
	_, refreshErr := f.provider.RefreshSession(context.Background(), iam.SessionRefreshRequest{RefreshToken: tokens.refresh})
	assert.Error(f.t, refreshErr, "%s: the refresh token still renews", what)
}

// requireLive checks that both tokens of the pair work, and keeps the renewed
// refresh token in it.
func (f *sessionEndFixture) requireLive(what string, tokens *endTokens) {
	f.t.Helper()
	_, err := f.provider.ValidateAccessToken(context.Background(), tokens.access)
	require.NoError(f.t, err, "%s: the access token no longer validates", what)
	renewed, err := f.provider.RefreshSession(context.Background(), iam.SessionRefreshRequest{RefreshToken: tokens.refresh})
	require.NoError(f.t, err, "%s: the refresh token no longer renews", what)
	tokens.refresh = renewed.RefreshToken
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

// sessionVerb calls one ending verb through the dispatch table. sid is the
// session to end, or to keep; the verbs that end every session ignore it.
type sessionVerb func(ctx context.Context, svc service.QuicBaaS, sid string) error

func dispatchSessionVerb(ctx context.Context, svc service.QuicBaaS, key string, req interface{}) error {
	out, err := unaryHandlers[key](ctx, svc, req)
	if err == nil && out != nil {
		return errors.New(key + " answered a value, want nil")
	}
	return err
}

func revokeSessionVerb(ctx context.Context, svc service.QuicBaaS, sid string) error {
	return dispatchSessionVerb(ctx, svc, "quicbaas.IAM.Session/Revoke", &embeddedSessionIDEnvelope{SessionID: sid})
}

func authRevokeSessionVerb(ctx context.Context, svc service.QuicBaaS, sid string) error {
	return dispatchSessionVerb(ctx, svc, "quicbaas.Auth/RevokeSession", &embeddedSessionIDEnvelope{SessionID: sid})
}

func revokeOthersVerb(ctx context.Context, svc service.QuicBaaS, keep string) error {
	return dispatchSessionVerb(ctx, svc, "quicbaas.IAM.Session/RevokeOthers", &embeddedRevokeOthersEnvelope{KeepSessionID: keep})
}

func revokeAllVerb(ctx context.Context, svc service.QuicBaaS, _ string) error {
	return dispatchSessionVerb(ctx, svc, "quicbaas.IAM.Session/RevokeAll", &embeddedRevokeAllEnvelope{})
}

func authRevokeAllVerb(ctx context.Context, svc service.QuicBaaS, _ string) error {
	return dispatchSessionVerb(ctx, svc, "quicbaas.Auth/RevokeAllSessions", nil)
}

var (
	endOneVerbs = map[string]sessionVerb{
		"IAM.Session/Revoke": revokeSessionVerb,
		"Auth/RevokeSession": authRevokeSessionVerb,
	}
	endAllVerbs = map[string]sessionVerb{
		"IAM.Session/RevokeAll":  revokeAllVerb,
		"Auth/RevokeAllSessions": authRevokeAllVerb,
	}
	endVerbs = map[string]sessionVerb{
		"IAM.Session/Revoke":       revokeSessionVerb,
		"Auth/RevokeSession":       authRevokeSessionVerb,
		"IAM.Session/RevokeOthers": revokeOthersVerb,
		"IAM.Session/RevokeAll":    revokeAllVerb,
		"Auth/RevokeAllSessions":   authRevokeAllVerb,
	}
)

// endSubjects are the ways the caller, account endUserID, may be named.
var endSubjects = map[string]interfaces.Subject{
	"account id": {ID: "10001", TenantID: endTenant, IDKind: interfaces.SubjectIDUserID, Authenticated: true},
	"username":   {ID: "alice", TenantID: endTenant, IDKind: interfaces.SubjectIDUsername, Authenticated: true},
}

func requireSessionDenied(t *testing.T, err error, reason string) {
	t.Helper()
	var denied *PermissionDeniedError
	require.ErrorAs(t, err, &denied)
	assert.Equal(t, reason, denied.Reason)
}

// Ending one session ends its access and refresh token and its record; a
// session without a record is ended by its tokens' id; the other sessions go
// on; an unknown id is not found.
func TestSessionEnd_RevokeEndsItsTokens(t *testing.T) {
	for verbName, verb := range endOneVerbs {
		for subjectName, subject := range endSubjects {
			t.Run(verbName+" as "+subjectName, func(t *testing.T) {
				f := newSessionEndFixture(t)
				ctx := auth.SubjectIntoContext(context.Background(), subject)
				recorded := f.login(endUserID, "sid-a")
				f.record("t-1.sid-a", endTenant, endUserID)
				other := f.login(endUserID, "sid-b")
				unrecorded := f.login(endUserID, "sid-c")

				require.NoError(t, verb(ctx, f.svc, "sid-a"))
				f.requireEnded("ended session with a record", recorded)
				f.requireRecordGone("t-1.sid-a")
				f.requireLive("other session", other)

				require.NoError(t, verb(ctx, f.svc, "sid-c"))
				f.requireEnded("ended session without a record", unrecorded)
				f.requireLive("other session", other)

				require.ErrorIs(t, verb(ctx, f.svc, "sid-unknown"), iam.ErrSessionNotFound)
			})
		}
	}
}

// RevokeOthers ends every other session of the caller, with or without a
// record. The kept session, which has no record, goes on, and so does another
// account's.
func TestSessionEnd_RevokeOthersKeepsTheKeptSession(t *testing.T) {
	for subjectName, subject := range endSubjects {
		t.Run(subjectName, func(t *testing.T) {
			f := newSessionEndFixture(t)
			ctx := auth.SubjectIntoContext(context.Background(), subject)
			kept := f.login(endUserID, "sid-keep")
			recorded := f.login(endUserID, "sid-b")
			f.record("t-1.sid-b", endTenant, endUserID)
			unrecorded := f.login(endUserID, "sid-c")
			foreign := f.login(endOtherUserID, "sid-o")

			require.NoError(t, revokeOthersVerb(ctx, f.svc, "sid-keep"))
			f.requireEnded("other session with a record", recorded)
			f.requireRecordGone("t-1.sid-b")
			f.requireEnded("other session without a record", unrecorded)
			f.requireLive("kept session", kept)
			f.requireLive("another account's session", foreign)
		})
	}
}

// The verbs that end every session end the caller's tokens and records and
// leave another account's session alone.
func TestSessionEnd_RevokeAllEndsEveryToken(t *testing.T) {
	for verbName, verb := range endAllVerbs {
		for subjectName, subject := range endSubjects {
			t.Run(verbName+" as "+subjectName, func(t *testing.T) {
				f := newSessionEndFixture(t)
				ctx := auth.SubjectIntoContext(context.Background(), subject)
				recorded := f.login(endUserID, "sid-a")
				f.record("t-1.sid-a", endTenant, endUserID)
				unrecorded := f.login(endUserID, "sid-b")
				foreign := f.login(endOtherUserID, "sid-o")
				f.record("t-1.sid-o", endTenant, endOtherUserID)

				require.NoError(t, verb(ctx, f.svc, ""))
				f.requireEnded("session with a record", recorded)
				f.requireRecordGone("t-1.sid-a")
				f.requireEnded("session without a record", unrecorded)
				f.requireLive("another account's session", foreign)
				f.requireRecordKept("t-1.sid-o")
			})
		}
	}
}

// A username may be all digits. The account is the one the service resolves,
// never the number the subject's name looks like.
func TestSessionEnd_DigitUsernameIsNotAnAccountID(t *testing.T) {
	for verbName, verb := range endVerbs {
		t.Run(verbName, func(t *testing.T) {
			f := newSessionEndFixture(t)
			f.svc.accounts = map[string]uint64{"20002": endUserID}
			ctx := auth.SubjectIntoContext(context.Background(), interfaces.Subject{
				ID: "20002", TenantID: endTenant, IDKind: interfaces.SubjectIDUsername, Authenticated: true,
			})
			mine := f.login(endUserID, "sid-mine")
			foreign := f.login(endOtherUserID, "sid-o")
			f.record("t-1.sid-o", endTenant, endOtherUserID)

			require.NoError(t, verb(ctx, f.svc, "sid-mine"))
			if verbName == "IAM.Session/RevokeOthers" {
				f.requireLive("kept session", mine)
			} else {
				f.requireEnded("the caller's session", mine)
			}
			f.requireLive("the session of account 20002", foreign)
			f.requireRecordKept("t-1.sid-o")
		})
	}
}

// A session of another account or another tenant is refused and stays alive.
// Another account's session without a record is not found for the caller.
func TestSessionEnd_AnotherAccountOrTenantRefused(t *testing.T) {
	verbs := map[string]sessionVerb{
		"IAM.Session/Revoke":       revokeSessionVerb,
		"Auth/RevokeSession":       authRevokeSessionVerb,
		"IAM.Session/RevokeOthers": revokeOthersVerb,
	}
	for verbName, verb := range verbs {
		t.Run(verbName, func(t *testing.T) {
			f := newSessionEndFixture(t)
			foreign := f.login(endOtherUserID, "sid-o")
			f.record("t-1.sid-o", endTenant, endOtherUserID)
			foreignUnrecorded := f.login(endOtherUserID, "sid-p")
			f.record("sid-t", endOtherTenant, endUserID)
			mine := f.login(endUserID, "sid-mine")
			ctx := subjectCtx("10001", endTenant)

			requireSessionDenied(t, verb(ctx, f.svc, "sid-o"), "access denied")
			requireSessionDenied(t, verb(ctx, f.svc, "t-1.sid-o"), "access denied")
			requireSessionDenied(t, verb(ctx, f.svc, "sid-t"), "access denied")
			require.ErrorIs(t, verb(ctx, f.svc, "sid-p"), iam.ErrSessionNotFound)

			f.requireRecordKept("t-1.sid-o")
			f.requireRecordKept("sid-t")
			f.requireLive("another account's session", foreign)
			f.requireLive("another account's session without a record", foreignUnrecorded)
			f.requireLive("the caller's own session", mine)
		})
	}
}

// RevokeAll accepts the caller's own identity in each form and refuses any
// other, without ending anything.
func TestSessionEnd_RevokeAllRequestedIdentity(t *testing.T) {
	const mismatch = "requested identity does not match the authenticated subject"
	tests := []struct {
		name   string
		req    embeddedRevokeAllEnvelope
		denied bool
	}{
		{name: "account id", req: embeddedRevokeAllEnvelope{TenantID: endTenant, UserID: "10001"}},
		{name: "subject name", req: embeddedRevokeAllEnvelope{TenantID: endTenant, UserID: "alice"}},
		{name: "tenant only", req: embeddedRevokeAllEnvelope{TenantID: endTenant}},
		{name: "another account", req: embeddedRevokeAllEnvelope{TenantID: endTenant, UserID: "20002"}, denied: true},
		{name: "another tenant", req: embeddedRevokeAllEnvelope{TenantID: endOtherTenant, UserID: "10001"}, denied: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newSessionEndFixture(t)
			mine := f.login(endUserID, "sid-a")
			foreign := f.login(endOtherUserID, "sid-o")
			ctx := auth.SubjectIntoContext(context.Background(), endSubjects["username"])

			err := dispatchSessionVerb(ctx, f.svc, "quicbaas.IAM.Session/RevokeAll", &tt.req)
			if tt.denied {
				requireSessionDenied(t, err, mismatch)
				f.requireLive("the caller's session", mine)
			} else {
				require.NoError(t, err)
				f.requireEnded("the caller's session", mine)
			}
			f.requireLive("another account's session", foreign)
		})
	}

	t.Run("the tenant is checked before the account is resolved", func(t *testing.T) {
		f := newSessionEndFixture(t)
		f.svc.accountErr = errEndIdentity
		err := dispatchSessionVerb(subjectCtx("10001", endTenant), f.svc, "quicbaas.IAM.Session/RevokeAll",
			&embeddedRevokeAllEnvelope{TenantID: endOtherTenant, UserID: "10001"})
		requireSessionDenied(t, err, mismatch)
	})
}

// A caller whose account the service refuses is denied, and any other
// resolver error is returned; neither ends anything.
func TestSessionEnd_UnresolvedCallerEndsNothing(t *testing.T) {
	for verbName, verb := range endVerbs {
		t.Run(verbName, func(t *testing.T) {
			f := newSessionEndFixture(t)
			tokens := f.login(endUserID, "sid-a")
			other := f.login(endUserID, "sid-b")
			f.record("t-1.sid-a", endTenant, endUserID)

			f.svc.accounts = nil
			requireSessionDenied(t, verb(subjectCtx("10001", endTenant), f.svc, "sid-a"), "access denied")

			f.svc.accountErr = errEndIdentity
			require.ErrorIs(t, verb(subjectCtx("10001", endTenant), f.svc, "sid-a"), errEndIdentity)

			f.requireRecordKept("t-1.sid-a")
			f.requireLive("session a", tokens)
			f.requireLive("session b", other)
		})
	}
}

// A service token names no account, so every ending verb refuses it although
// its subject is the name of a user the service knows. The same token with a
// verified user id acts for that user.
func TestSessionEnd_ServiceTokenEndsNothing(t *testing.T) {
	tokenCtx := func(userID uint64) context.Context {
		identity := auth.MarkTokenSubject(&qrdbsdk.Identity{Subject: "alice", TenantID: endTenant}, userID)
		return auth.ContextWithIdentitySubject(qrdbsdk.WithIdentity(context.Background(), identity))
	}
	for verbName, verb := range endVerbs {
		t.Run(verbName, func(t *testing.T) {
			f := newSessionEndFixture(t)
			tokens := f.login(endUserID, "sid-a")
			f.record("t-1.sid-a", endTenant, endUserID)
			other := f.login(endUserID, "sid-b")
			f.record("t-1.sid-b", endTenant, endUserID)

			requireSessionDenied(t, verb(tokenCtx(0), f.svc, "sid-a"), "access denied")
			f.requireRecordKept("t-1.sid-a")
			f.requireRecordKept("t-1.sid-b")
			f.requireLive("session a", tokens)
			f.requireLive("session b", other)

			require.NoError(t, verb(tokenCtx(endUserID), f.svc, "sid-a"))
			if verbName == "IAM.Session/RevokeOthers" {
				f.requireLive("kept session", tokens)
				f.requireEnded("other session", other)
			} else {
				f.requireEnded("session a", tokens)
			}
		})
	}
}

// RevokeOthers accepts the caller's own tenant, an empty one and a request
// that has no tenant field, and refuses any other without ending anything.
// Without a subject every request is refused.
func TestSessionEnd_RevokeOthersRequestedTenant(t *testing.T) {
	const keep = "t-1.sid-keep"
	type callerCase struct {
		ctx    context.Context
		reason string
		denied bool
	}
	callers := map[string]callerCase{
		"no subject": {ctx: context.Background(), reason: "no authenticated subject", denied: true},
	}
	for subjectName, subject := range endSubjects {
		callers[subjectName] = callerCase{
			ctx:    auth.SubjectIntoContext(context.Background(), subject),
			reason: "requested identity does not match the authenticated subject",
		}
	}
	requests := []struct {
		name   string
		req    interface{}
		denied bool
	}{
		{name: "another tenant", req: &embeddedRevokeOthersEnvelope{TenantID: endOtherTenant, KeepSessionID: keep}, denied: true},
		{name: "own tenant", req: &embeddedRevokeOthersEnvelope{TenantID: endTenant, KeepSessionID: keep}},
		{name: "empty tenant", req: &embeddedRevokeOthersEnvelope{KeepSessionID: keep}},
		{name: "no tenant field", req: &struct{ KeepSessionID string }{KeepSessionID: keep}},
	}
	for callerName, caller := range callers {
		for _, tt := range requests {
			t.Run(callerName+" "+tt.name, func(t *testing.T) {
				f := newSessionEndFixture(t)
				kept := f.login(endUserID, "sid-keep")
				f.record(keep, endTenant, endUserID)
				other := f.login(endUserID, "sid-b")
				f.record("t-1.sid-b", endTenant, endUserID)

				err := dispatchSessionVerb(caller.ctx, f.svc, "quicbaas.IAM.Session/RevokeOthers", tt.req)
				if tt.denied || caller.denied {
					requireSessionDenied(t, err, caller.reason)
					f.requireRecordKept("t-1.sid-b")
					f.requireLive("other session", other)
				} else {
					require.NoError(t, err)
					f.requireRecordGone("t-1.sid-b")
					f.requireEnded("other session", other)
				}
				f.requireRecordKept(keep)
				f.requireLive("kept session", kept)
			})
		}
	}

	t.Run("the tenant is checked before the account is resolved", func(t *testing.T) {
		f := newSessionEndFixture(t)
		f.svc.accountErr = errEndIdentity
		err := dispatchSessionVerb(subjectCtx("10001", endTenant), f.svc, "quicbaas.IAM.Session/RevokeOthers",
			&embeddedRevokeOthersEnvelope{TenantID: endOtherTenant, KeepSessionID: keep})
		requireSessionDenied(t, err, "requested identity does not match the authenticated subject")
	})
}

// A token store that fails fails every verb, and the session record stays.
func TestSessionEnd_FailingTokenStoreFails(t *testing.T) {
	for verbName, verb := range endVerbs {
		t.Run(verbName, func(t *testing.T) {
			f := newSessionEndFixture(t)
			f.login(endUserID, "sid-a")
			f.login(endUserID, "sid-b")
			f.record("t-1.sid-a", endTenant, endUserID)
			f.record("t-1.sid-b", endTenant, endUserID)
			f.tokens.setFail(true)

			require.ErrorIs(t, verb(subjectCtx("10001", endTenant), f.svc, "sid-a"), errEndTokenStore)
			f.requireRecordKept("t-1.sid-a")
			f.requireRecordKept("t-1.sid-b")
		})
	}
}

// A session that cannot be told apart from another login reads as a conflict,
// and the caller can still test for the ender's error.
func TestSessionEnd_AmbiguousSessionConflicts(t *testing.T) {
	cause := &iam.SessionEndAmbiguousError{SessionID: "sid-a"}
	for name, err := range map[string]error{
		"bare":    cause,
		"wrapped": errors.Join(errEndTokenStore, cause),
	} {
		t.Run(name, func(t *testing.T) {
			got := classifyServiceError(sessionServiceName, "Revoke", sessionEndError(err, sessionServiceName, "Revoke"))
			assert.True(t, sdkerrors.IsConflict(got), "err = %v", got)
			assert.Equal(t, "the session cannot be told apart from another login; ending all sessions ends it", sdkerrors.Message(got))
			var ambiguous *iam.SessionEndAmbiguousError
			require.ErrorAs(t, got, &ambiguous)
			assert.Equal(t, "sid-a", ambiguous.SessionID)
		})
	}
}

// Without an OIDC provider or without an account resolver a verb cannot end a
// session with its tokens, so it refuses and ends nothing.
func TestSessionEnd_NoProviderOrResolverRefuses(t *testing.T) {
	services := map[string]func(f *sessionEndFixture) service.QuicBaaS{
		"nil provider": func(f *sessionEndFixture) service.QuicBaaS {
			f.svc.oidc = nil
			return f.svc
		},
		"service without a provider": func(f *sessionEndFixture) service.QuicBaaS {
			return &noProviderSessionService{sessions: f.mgr, sessionAccounts: newSessionAccounts()}
		},
		"service without a resolver": func(f *sessionEndFixture) service.QuicBaaS {
			return &noResolverSessionService{sessions: f.mgr, oidc: f.provider}
		},
	}
	for serviceName, build := range services {
		for verbName, verb := range endVerbs {
			t.Run(serviceName+" "+verbName, func(t *testing.T) {
				f := newSessionEndFixture(t)
				tokens := f.login(endUserID, "sid-a")
				other := f.login(endUserID, "sid-b")
				f.record("t-1.sid-a", endTenant, endUserID)
				f.record("t-1.sid-b", endTenant, endUserID)

				requireNotConfigured(t, verb(subjectCtx("10001", endTenant), build(f), "sid-a"))

				f.requireRecordKept("t-1.sid-a")
				f.requireRecordKept("t-1.sid-b")
				f.requireLive("session a", tokens)
				f.requireLive("session b", other)
			})
		}
	}

	t.Run("stored session id without a provider", func(t *testing.T) {
		f := newSessionEndFixture(t)
		f.svc.oidc = nil
		f.record("t-1.sid-a", endTenant, endUserID)
		requireNotConfigured(t, revokeSessionVerb(subjectCtx("10001", endTenant), f.svc, "t-1.sid-a"))
		f.requireRecordKept("t-1.sid-a")
	})

	t.Run("provider error", func(t *testing.T) {
		f := newSessionEndFixture(t)
		f.svc.oidcErr = errEndTokenStore
		f.record("t-1.sid-a", endTenant, endUserID)
		require.ErrorIs(t, revokeSessionVerb(subjectCtx("10001", endTenant), f.svc, "sid-a"), errEndTokenStore)
		f.requireRecordKept("t-1.sid-a")
	})
}

// The id of a stored record, with its tenant prefix, names the session as the
// id its tokens carry does: the session ends, or is kept, with its tokens.
func TestSessionEnd_StoredIDEndsTheTokens(t *testing.T) {
	ctx := subjectCtx("10001", endTenant)
	for verbName, verb := range endOneVerbs {
		t.Run(verbName, func(t *testing.T) {
			f := newSessionEndFixture(t)
			tokens := f.login(endUserID, "sid-a")
			f.record("t-1.sid-a", endTenant, endUserID)
			other := f.login(endUserID, "sid-b")
			foreign := f.login(endOtherUserID, "sid-o")

			require.NoError(t, verb(ctx, f.svc, "t-1.sid-a"))
			f.requireEnded("ended session", tokens)
			f.requireRecordGone("t-1.sid-a")
			f.requireLive("other session", other)

			// No record names the owner of this session of another account.
			require.ErrorIs(t, verb(ctx, f.svc, "sid-o"), iam.ErrSessionNotFound)
			f.requireLive("session without a record", foreign)
		})
	}

	t.Run("IAM.Session/RevokeOthers", func(t *testing.T) {
		f := newSessionEndFixture(t)
		kept := f.login(endUserID, "sid-keep")
		f.record("t-1.sid-keep", endTenant, endUserID)
		other := f.login(endUserID, "sid-b")
		foreign := f.login(endOtherUserID, "sid-o")

		require.NoError(t, revokeOthersVerb(ctx, f.svc, "t-1.sid-keep"))
		f.requireEnded("other session", other)
		f.requireLive("kept session", kept)
		f.requireRecordKept("t-1.sid-keep")
		f.requireLive("another account's session", foreign)
	})

	t.Run("IAM.Session/RevokeAll", func(t *testing.T) {
		f := newSessionEndFixture(t)
		tokens := f.login(endUserID, "sid-a")
		foreign := f.login(endOtherUserID, "sid-o")

		require.NoError(t, dispatchSessionVerb(ctx, f.svc, "quicbaas.IAM.Session/RevokeAll",
			&embeddedRevokeAllEnvelope{TenantID: endTenant, UserID: "10001"}))
		f.requireEnded("the named account's session", tokens)
		f.requireLive("another account's session", foreign)
	})
}

// A call without a caller is refused whatever account it names, before a
// store is asked, and ends nothing.
func TestSessionEnd_CallWithoutIdentityRefused(t *testing.T) {
	f := newSessionEndFixture(t)
	tokens := f.login(endUserID, "sid-a")
	f.record("t-1.sid-a", endTenant, endUserID)

	f.tokens.setFail(true)
	f.tokens.listErr = errEndTokenStore

	for name, req := range map[string]*embeddedRevokeAllEnvelope{
		"both":      {TenantID: endTenant, UserID: "10001"},
		"no user":   {TenantID: endTenant},
		"no tenant": {UserID: "10001"},
		"neither":   {},
	} {
		err := dispatchSessionVerb(context.Background(), f.svc, "quicbaas.IAM.Session/RevokeAll", req)
		t.Run(name, func(t *testing.T) { requireSessionDenied(t, err, "no authenticated subject") })
	}
	for name, verb := range endVerbs {
		t.Run(name, func(t *testing.T) {
			requireSessionDenied(t, verb(context.Background(), f.svc, "t-1.sid-a"), "no authenticated subject")
		})
	}

	f.tokens.setFail(false)
	f.tokens.listErr = nil
	f.requireRecordKept("t-1.sid-a")
	f.requireLive("session a", tokens)
}
