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

package service

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	stderrors "errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/auth"
	"github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
)

// =============================================================================
// Session token lifecycle (logout / refresh / validate).
//
// These verbs are backed by the OIDC provider — the authority that minted the
// session bearer. They previously routed through an interfaces.AuthManager
// that is nil in every running daemon, so /api/v1/auth/refresh answered
// "authentication service not configured" and no client could ever renew a
// session. The suite below runs against a REAL provider so a regression back
// to a non-functional path fails here rather than in a browser 15 minutes
// after login.
// =============================================================================

// newSessionAuthService builds an authService whose IAM provider exposes a real
// OIDC provider, plus the provider itself so tests can mint tokens directly.
func newSessionAuthService(t *testing.T) (*authService, *iam.OIDCProvider) {
	t.Helper()
	svc, provider, _ := newSessionAuthServiceWithUsers(t)
	return svc, provider
}

// newSessionAuthServiceWithUsers is newSessionAuthService with the user store
// exposed. Session issuance joins the IAM user record for the principal's
// roles and refuses a subject it cannot resolve (go-quicbaas #274), so a test
// that mints a bearer must seed one.
func newSessionAuthServiceWithUsers(t *testing.T) (*authService, *iam.OIDCProvider, *iam.MemoryStorage) {
	t.Helper()
	storage := iam.NewMemoryStorage()
	svc, provider := newSessionAuthServiceWithStores(t, storage, storage, iam.NewMemorySessionExtStorage())
	return svc, provider, storage
}

// newSessionAuthServiceWithStores is newSessionAuthService over the given
// stores, so a test can let one of them fail.
func newSessionAuthServiceWithStores(t *testing.T, storage *iam.MemoryStorage, tokens iam.TokenStorage, records iam.SessionExtStorage) (*authService, *iam.OIDCProvider) {
	t.Helper()

	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)

	identityStore := iam.NewIdentityStore(iam.IdentityStoreOptions{
		UserStorage: storage,
		RoleStorage: storage,
	})

	keys, err := iam.NewSigningKeyManagerFromSigner(key, "RS256")
	require.NoError(t, err)

	provider, err := iam.NewOIDCProvider(&iam.OIDCConfig{
		Issuer:            "https://session.example.com",
		SigningAlgorithm:  "RS256",
		SigningKeyManager: keys,
		AccessTokenTTL:    15 * time.Minute,
		RefreshTokenTTL:   24 * time.Hour,
		IDTokenTTL:        time.Hour,
		AuthCodeTTL:       10 * time.Minute,
	}, iam.OIDCDependencies{
		IdentityStore: identityStore,
		AppStorage:    storage,
		TokenStorage:  tokens,
	})
	require.NoError(t, err)

	sessions, err := iam.NewSessionManager(iam.WithSessionStorage(records))
	require.NoError(t, err)

	svc := &quicBaaS{
		logger: createTestLogger(t),
		iamProvider: &iamServiceAdapter{components: &mockIAMComponents{
			oidcProvider: provider, sessionManager: sessions, identityStore: identityStore,
		}},
	}
	return &authService{svc: svc}, provider
}

// issueSession mints an access token plus its refresh credential for a seeded
// principal. It returns the store so callers can build one; seedSessionUser
// must have run for the subject first.
func issueSession(t *testing.T, provider *iam.OIDCProvider) (accessToken, refreshToken string) {
	t.Helper()
	ctx := context.Background()

	accessToken, _, err := provider.IssueSessionToken(ctx, iam.SessionIdentity{
		Subject:     sessionEmail,
		TenantID:    sessionTenant,
		AuthMethod:  "fido2",
		MFAVerified: true,
	})
	require.NoError(t, err)

	refreshToken, _, err = provider.IssueRefreshForSessionBearer(ctx, accessToken)
	require.NoError(t, err)

	return accessToken, refreshToken
}

const (
	sessionTenant  = "acme"
	sessionSubject = "user-1"
	// sessionEmail is the subject login key a ceremony presents.
	sessionEmail = "user-1@example.test"
)

// seedSessionUser writes the IAM user record the session subject resolves to.
// The ceremony's subject is the tenant-scoped qrdb username, which the broker
// mirrors as User.Name.
func seedSessionUser(t *testing.T, storage *iam.MemoryStorage) {
	t.Helper()
	require.NoError(t, storage.CreateUser(context.Background(), &iam.User{
		ID:        2,
		TenantID:  sessionTenant,
		Username:  sessionSubject,
		Name:      sessionSubject,
		Email:     sessionEmail,
		Roles:     []string{"admin"},
		Lifecycle: iam.LifecycleActive,
	}))
}

// =============================================================================
// RefreshToken
// =============================================================================

func TestAuthService_RefreshTokenRenewsSession(t *testing.T) {
	svc, provider, users := newSessionAuthServiceWithUsers(t)
	seedSessionUser(t, users)
	_, refreshToken := issueSession(t, provider)

	resp, err := svc.RefreshToken(context.Background(), &RefreshTokenRequest{
		RefreshToken: refreshToken,
	})
	require.NoError(t, err)
	require.NotNil(t, resp)

	assert.NotEmpty(t, resp.AccessToken, "renewal must return a new access token")
	assert.NotEmpty(t, resp.RefreshToken, "renewal must rotate the refresh credential")
	assert.NotEqual(t, refreshToken, resp.RefreshToken)
	assert.Equal(t, "Bearer", resp.TokenType)

	// Timestamps are Unix SECONDS. The previous implementation returned
	// nanoseconds, which made the REST layer's expires_in arithmetic nonsense.
	assert.InDelta(t, time.Now().Add(15*time.Minute).Unix(), resp.ExpiresAt, 5)
	assert.Greater(t, resp.RefreshExpiresAt, resp.ExpiresAt)

	// The renewed bearer must actually authenticate.
	claims, err := provider.ValidateAccessToken(context.Background(), resp.AccessToken)
	require.NoError(t, err)
	assert.Equal(t, sessionEmail, claims.Subject)
	assert.Equal(t, "acme", claims.TenantID)
}

func TestAuthService_RefreshTokenRejectsBadInput(t *testing.T) {
	svc, provider, users := newSessionAuthServiceWithUsers(t)
	seedSessionUser(t, users)

	t.Run("nil request", func(t *testing.T) {
		_, err := svc.RefreshToken(context.Background(), nil)
		require.Error(t, err)
		qbErr, ok := err.(*errors.QBError)
		require.True(t, ok, "expected *errors.QBError, got %T", err)
		assert.Equal(t, errors.ErrInvalidInput, qbErr.Code)
	})

	t.Run("empty credential", func(t *testing.T) {
		_, err := svc.RefreshToken(context.Background(), &RefreshTokenRequest{})
		require.Error(t, err)
		qbErr, ok := err.(*errors.QBError)
		require.True(t, ok)
		assert.Equal(t, errors.ErrInvalidInput, qbErr.Code)
	})

	t.Run("unknown credential", func(t *testing.T) {
		_, err := svc.RefreshToken(context.Background(), &RefreshTokenRequest{
			RefreshToken: "never-issued",
		})
		require.Error(t, err)
		qbErr, ok := err.(*errors.QBError)
		require.True(t, ok)
		assert.Equal(t, errors.ErrUnauthorized, qbErr.Code)
	})

	t.Run("replayed credential", func(t *testing.T) {
		_, refreshToken := issueSession(t, provider)
		_, err := svc.RefreshToken(context.Background(), &RefreshTokenRequest{RefreshToken: refreshToken})
		require.NoError(t, err)

		_, err = svc.RefreshToken(context.Background(), &RefreshTokenRequest{RefreshToken: refreshToken})
		require.Error(t, err, "a rotated credential must not be redeemable twice")
	})
}

func TestAuthService_RefreshTokenWithoutProvider(t *testing.T) {
	svc := &authService{svc: &quicBaaS{logger: createTestLogger(t)}}

	_, err := svc.RefreshToken(context.Background(), &RefreshTokenRequest{RefreshToken: "x"})
	require.Error(t, err)
	qbErr, ok := err.(*errors.QBError)
	require.True(t, ok)
	assert.Equal(t, errors.ErrConfiguration, qbErr.Code)
}

// =============================================================================
// ValidateToken
// =============================================================================

func TestAuthService_ValidateTokenAcceptsIssuedBearer(t *testing.T) {
	svc, provider, users := newSessionAuthServiceWithUsers(t)
	seedSessionUser(t, users)
	accessToken, _ := issueSession(t, provider)

	resp, err := svc.ValidateToken(context.Background(), &ValidateTokenRequest{
		AccessToken: accessToken,
	})
	require.NoError(t, err)
	require.NotNil(t, resp)
	assert.True(t, resp.Valid)
	assert.Equal(t, sessionEmail, resp.UserID)
	assert.Equal(t, []string{"admin"}, resp.Roles)
	// The tenant the bearer was issued into survives validation: an inbound
	// seam scopes the request by it (go-quicbaas#955).
	assert.Equal(t, sessionTenant, resp.TenantID)
	// Unix seconds, so the REST layer's time.Unix(expiresAt, 0) is correct.
	assert.InDelta(t, time.Now().Add(15*time.Minute).Unix(), resp.ExpiresAt, 5)
}

func TestAuthService_ValidateTokenRejectsGarbage(t *testing.T) {
	svc, _ := newSessionAuthService(t)

	_, err := svc.ValidateToken(context.Background(), &ValidateTokenRequest{
		AccessToken: "not.a.token",
	})
	require.Error(t, err)
	qbErr, ok := err.(*errors.QBError)
	require.True(t, ok)
	assert.Equal(t, errors.ErrUnauthorized, qbErr.Code)
}

// =============================================================================
// Logout
// =============================================================================

// sessionCallerContext is a context a user of the tenant was authenticated in.
func sessionCallerContext(userID uint64) context.Context {
	return auth.SubjectIntoContext(context.Background(), interfaces.Subject{
		ID: sessionEmail, TenantID: sessionTenant, UserID: userID, Authenticated: true,
	})
}

// A sign-out needs an authenticated caller that is the account of the token.
func TestAuthService_LogoutRefusesACallerThatIsNotTheAccount(t *testing.T) {
	svc, provider, users := newSessionAuthServiceWithUsers(t)
	seedSessionUser(t, users)
	require.NoError(t, users.CreateUser(context.Background(), &iam.User{
		ID: 3, TenantID: sessionTenant, Username: "user-2", Name: "user-2",
		Email: "user-2@example.test", Lifecycle: iam.LifecycleActive,
	}))
	accessToken, refreshToken := issueSession(t, provider)

	for name, tc := range map[string]struct {
		ctx  context.Context
		code errors.ErrorCode
	}{
		"no caller": {context.Background(), errors.ErrUnauthorized},
		"not authenticated": {auth.SubjectIntoContext(context.Background(), interfaces.Subject{
			ID: sessionEmail, TenantID: sessionTenant, UserID: 2,
		}), errors.ErrUnauthorized},
		"no such account": {sessionCallerContext(99), errors.ErrForbidden},
		"another account": {sessionCallerContext(3), errors.ErrForbidden},
		"a service token": {qrdbsdk.WithIdentity(sessionCallerContext(0), auth.MarkTokenSubject(&qrdbsdk.Identity{
			Subject: sessionEmail, TenantID: sessionTenant,
		}, 0)), errors.ErrForbidden},
	} {
		t.Run(name, func(t *testing.T) {
			resp, err := svc.Logout(tc.ctx, &LogoutRequest{AccessToken: accessToken})
			require.NotNil(t, resp)
			assert.False(t, resp.Success)
			qbErr, ok := err.(*errors.QBError)
			require.True(t, ok, "expected *errors.QBError, got %T: %v", err, err)
			assert.Equal(t, tc.code, qbErr.Code)
		})
	}
	_, err := svc.ValidateToken(context.Background(), &ValidateTokenRequest{AccessToken: accessToken})
	require.NoError(t, err, "a refused sign-out revokes nothing")
	_, err = svc.RefreshToken(context.Background(), &RefreshTokenRequest{RefreshToken: refreshToken})
	require.NoError(t, err, "a refused sign-out revokes nothing")
}

func TestAuthService_LogoutRevokesSession(t *testing.T) {
	svc, provider, users := newSessionAuthServiceWithUsers(t)
	seedSessionUser(t, users)
	accessToken, _ := issueSession(t, provider)

	resp, err := svc.Logout(sessionCallerContext(2), &LogoutRequest{AccessToken: accessToken})
	require.NoError(t, err)
	require.NotNil(t, resp)
	assert.True(t, resp.Success)

	// The revoked bearer must no longer validate.
	_, err = svc.ValidateToken(context.Background(), &ValidateTokenRequest{AccessToken: accessToken})
	require.Error(t, err, "a revoked bearer must not validate")
}

func TestAuthService_LogoutEndsTheRefreshToken(t *testing.T) {
	svc, provider, users := newSessionAuthServiceWithUsers(t)
	seedSessionUser(t, users)
	accessToken, refreshToken := issueSession(t, provider)
	otherAccess, otherRefresh := issueSession(t, provider)
	ctx := context.Background()

	_, err := svc.Logout(sessionCallerContext(2), &LogoutRequest{AccessToken: accessToken})
	require.NoError(t, err)

	_, err = svc.RefreshToken(ctx, &RefreshTokenRequest{RefreshToken: refreshToken})
	assert.Error(t, err, "the refresh token of the signed-out session must not renew")
	_, err = svc.ValidateToken(ctx, &ValidateTokenRequest{AccessToken: otherAccess})
	assert.NoError(t, err, "another login of the account goes on")
	_, err = svc.RefreshToken(ctx, &RefreshTokenRequest{RefreshToken: otherRefresh})
	assert.NoError(t, err, "another login of the account still renews")
}

func TestAuthService_LogoutWithoutRecordsIsUnavailable(t *testing.T) {
	svc, provider, users := newSessionAuthServiceWithUsers(t)
	seedSessionUser(t, users)
	accessToken, _ := issueSession(t, provider)
	store, err := svc.svc.GetIdentityStore(context.Background())
	require.NoError(t, err)
	svc.svc.iamProvider = &iamServiceAdapter{components: &mockIAMComponents{oidcProvider: provider, identityStore: store}}

	_, err = svc.Logout(sessionCallerContext(2), &LogoutRequest{AccessToken: accessToken})
	qbErr, ok := err.(*errors.QBError)
	require.True(t, ok, "expected *errors.QBError, got %T", err)
	assert.Equal(t, errors.ErrUnavailable, qbErr.Code)
	_, err = svc.ValidateToken(context.Background(), &ValidateTokenRequest{AccessToken: accessToken})
	assert.NoError(t, err, "a refused sign-out revokes nothing")
}

// TestAuthService_LogoutErrorCodes proves that only a bearer that does not
// validate reads as unauthorized, and that no other answer shows its cause.
func TestAuthService_LogoutErrorCodes(t *testing.T) {
	svc, _ := newSessionAuthService(t)
	cause := stderrors.New("secret-cause")
	for name, tc := range map[string]struct {
		err  error
		code errors.ErrorCode
	}{
		"ambiguous":   {stderrors.Join(&iam.SessionEndAmbiguousError{SessionID: "secret-cause"}, cause), errors.ErrConflict},
		"unavailable": {&iam.SessionEndUnavailableError{}, errors.ErrUnavailable},
		"signing key": {&iam.SigningKeyRefreshTimeoutError{CN: "secret-cause"}, errors.ErrUnavailable},
		"unknown kid": {&iam.UnknownKIDRefreshTimeoutError{CN: "secret-cause"}, errors.ErrUnavailable},
		"no tenant":   {&iam.SessionEndInputError{Field: "secret-cause"}, errors.ErrInvalidInput},
		"refused":     {&iam.SessionEndRefusedError{SessionID: "secret-cause"}, errors.ErrForbidden},
		"not found":   {&iam.SessionEndNotFoundError{SessionID: "secret-cause"}, errors.ErrNotFound},
		"store":       {&iam.SessionEndError{Op: "revoke", Cause: cause}, errors.ErrStorage},
		"check":       {&iam.TokenRevocationCheckError{Cause: cause}, errors.ErrStorage},
	} {
		t.Run(name, func(t *testing.T) {
			resp, err := svc.logoutRefused(tc.err)
			require.NotNil(t, resp)
			assert.False(t, resp.Success)
			qbErr, ok := err.(*errors.QBError)
			require.True(t, ok, "expected *errors.QBError, got %T", err)
			assert.Equal(t, tc.code, qbErr.Code)
			assert.NotContains(t, err.Error(), "secret-cause")
			assert.ErrorIs(t, err, tc.err)
		})
	}
}

func TestAuthService_LogoutRejectsUnknownToken(t *testing.T) {
	svc, _ := newSessionAuthService(t)

	resp, err := svc.Logout(sessionCallerContext(2), &LogoutRequest{AccessToken: "never-issued"})
	require.Error(t, err)
	require.NotNil(t, resp, "a response is returned even on failure so callers can report it")
	assert.False(t, resp.Success)
}

func TestAuthService_LogoutWithoutProvider(t *testing.T) {
	svc := &authService{svc: &quicBaaS{logger: createTestLogger(t)}}

	_, err := svc.Logout(context.Background(), &LogoutRequest{AccessToken: "x"})
	require.Error(t, err)
	qbErr, ok := err.(*errors.QBError)
	require.True(t, ok)
	assert.Equal(t, errors.ErrConfiguration, qbErr.Code)
}

// issueAttestedSession issues a session bearer whose factor proved a hardware
// key, so introspection has attestation claims to carry.
func issueAttestedSession(t *testing.T, provider *iam.OIDCProvider) string {
	t.Helper()
	accessToken, _, err := provider.IssueSessionToken(context.Background(), iam.SessionIdentity{
		Subject:      sessionEmail,
		TenantID:     sessionTenant,
		AuthMethod:   "fido2",
		MFAVerified:  true,
		AttestLevel:  "hardware",
		AttestAAGUID: "cb69481e8ff7403993ec0a2729a154a8",
	})
	require.NoError(t, err)
	return accessToken
}

func TestAuthService_IntrospectTokenReportsActiveClaims(t *testing.T) {
	svc, provider, users := newSessionAuthServiceWithUsers(t)
	seedSessionUser(t, users)
	accessToken := issueAttestedSession(t, provider)

	resp, err := svc.IntrospectToken(context.Background(), &IntrospectTokenRequest{Token: accessToken})
	require.NoError(t, err)
	require.NotNil(t, resp)
	assert.True(t, resp.Active)
	assert.Equal(t, sessionEmail, resp.Subject)
	assert.Equal(t, "hardware", resp.AttestLevel)
	assert.Equal(t, "cb69481e8ff7403993ec0a2729a154a8", resp.AttestAAGUID)
	assert.Equal(t, "Bearer", resp.TokenType)
	assert.WithinDuration(t, time.Now().Add(15*time.Minute), resp.ExpiresAt, 5*time.Second)
	assert.False(t, resp.IssuedAt.IsZero())
}

func TestAuthService_IntrospectTokenInactiveCarriesNothing(t *testing.T) {
	svc, _ := newSessionAuthService(t)

	resp, err := svc.IntrospectToken(context.Background(), &IntrospectTokenRequest{Token: "not-a-jwt"})
	require.NoError(t, err)
	assert.Equal(t, &TokenIntrospection{Active: false}, resp)
}

func TestAuthService_IntrospectTokenRejectsMissingToken(t *testing.T) {
	svc, _ := newSessionAuthService(t)

	for name, req := range map[string]*IntrospectTokenRequest{"nil": nil, "empty": {}} {
		t.Run(name, func(t *testing.T) {
			_, err := svc.IntrospectToken(context.Background(), req)
			var qbErr *errors.QBError
			require.ErrorAs(t, err, &qbErr)
			assert.Equal(t, errors.ErrInvalidInput, qbErr.Code)
		})
	}
}

func TestAuthService_IntrospectTokenWithoutProvider(t *testing.T) {
	svc := &authService{svc: &quicBaaS{logger: createTestLogger(t)}}

	_, err := svc.IntrospectToken(context.Background(), &IntrospectTokenRequest{Token: "x"})
	var qbErr *errors.QBError
	require.ErrorAs(t, err, &qbErr)
	assert.Equal(t, errors.ErrConfiguration, qbErr.Code)
}
