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

package server

import (
	"context"
	cryptorand "crypto/rand"
	"crypto/rsa"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	iampb "github.com/jeremyhahn/go-quicbaas/api/proto/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/auth"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

const (
	enderTestTenant  = "t1"
	enderTestSubject = "user-42"
	enderTestUserID  = uint64(71)
	enderTestIssuer  = "https://issuer.example.test"
)

// sessionEnderTestService is the facade the served session server reads: its
// session storage, its caller accounts and its OIDC provider, which is nil
// until IAM has one.
type sessionEnderTestService struct {
	service.QuicBaaS
	provider *iam.OIDCProvider
	storage  iam.SessionStorage
}

func (f *sessionEnderTestService) GetOIDCProvider(context.Context) (*iam.OIDCProvider, error) {
	return f.provider, nil
}

// sessionStorageGetter hands buildSessionServer the facade's session storage.
type sessionStorageGetter struct {
	iamComponentsGetter
	storage iam.SessionStorage
}

func (g sessionStorageGetter) GetSessionStorage(context.Context) (iam.SessionStorage, error) {
	return g.storage, nil
}

func (f *sessionEnderTestService) ResolveCallerAccount(_ context.Context, subject interfaces.Subject) (uint64, error) {
	if subject.TenantID == enderTestTenant && subject.ID == enderTestSubject {
		return enderTestUserID, nil
	}
	return 0, nil
}

func newSessionEnderTestProvider(t *testing.T) *iam.OIDCProvider {
	t.Helper()
	key, err := rsa.GenerateKey(cryptorand.Reader, 2048)
	require.NoError(t, err)
	keys, err := iam.NewSigningKeyManagerFromSigner(key, "RS256")
	require.NoError(t, err)
	store := iam.NewMemoryStorage()
	require.NoError(t, store.CreateUser(context.Background(), &iam.User{
		ID: enderTestUserID, TenantID: enderTestTenant, Username: enderTestSubject,
		Name: "End User", Email: "user42@example.com", Lifecycle: iam.LifecycleActive,
	}))
	provider, err := iam.NewOIDCProvider(&iam.OIDCConfig{
		Issuer:            enderTestIssuer,
		SigningAlgorithm:  "RS256",
		SigningKeyManager: keys,
		AccessTokenTTL:    15 * time.Minute,
		RefreshTokenTTL:   24 * time.Hour,
		IDTokenTTL:        time.Hour,
		AuthCodeTTL:       10 * time.Minute,
	}, iam.OIDCDependencies{
		IdentityStore: iam.NewIdentityStore(iam.IdentityStoreOptions{UserStorage: store, RoleStorage: store}),
		AppStorage:    store,
		TokenStorage:  store,
	})
	require.NoError(t, err)
	return provider
}

// loginSession mints the access and refresh token of session sid, as a login
// does: no session record is stored.
func loginSession(t *testing.T, provider *iam.OIDCProvider, sid string) (string, string) {
	t.Helper()
	ctx := context.Background()
	refresh, _, err := provider.IssueSessionRefresh(ctx, iam.SessionRefreshOptions{
		Subject:  enderTestSubject,
		TenantID: enderTestTenant,
		Scopes:   []string{"openid"},
		Session: iam.TokenSessionContext{
			UserID:     enderTestUserID,
			Audience:   []string{enderTestIssuer},
			AuthMethod: "fido2",
			SessionID:  sid,
		},
	})
	require.NoError(t, err)
	renewed, err := provider.RefreshSession(ctx, iam.SessionRefreshRequest{RefreshToken: refresh})
	require.NoError(t, err)
	return renewed.AccessToken, renewed.RefreshToken
}

func enderTestCaller() context.Context {
	ctx := tenantctx.WithTenant(context.Background(), enderTestTenant)
	return auth.SubjectIntoContext(ctx, interfaces.Subject{ID: enderTestSubject, TenantID: enderTestTenant, Authenticated: true})
}

func requireSessionTokensEnded(t *testing.T, provider *iam.OIDCProvider, what, access, refresh string) {
	t.Helper()
	_, err := provider.ValidateAccessToken(context.Background(), access)
	require.Error(t, err, "%s: the access token still validates", what)
	_, err = provider.RefreshSession(context.Background(), iam.SessionRefreshRequest{RefreshToken: refresh})
	require.Error(t, err, "%s: the refresh token still renews", what)
}

// TestBuildSessionServer_SessionEnderEndsLoginTokens proves the session
// server the host serves ends a login's tokens through the real OIDC provider:
// RevokeSession ends the named session, RevokeAllSessions every other one.
func TestBuildSessionServer_SessionEnderEndsLoginTokens(t *testing.T) {
	provider := newSessionEnderTestProvider(t)
	facade := &sessionEnderTestService{provider: provider, storage: iam.NewMemorySessionStorage()}
	srv := &Server{logger: newGRPCAuthzTestLogger(t), quicBaaSService: facade}
	sessions := srv.buildSessionServer(sessionStorageGetter{storage: facade.storage})

	accessA, refreshA := loginSession(t, provider, "sid-a")
	accessB, refreshB := loginSession(t, provider, "sid-b")

	resp, err := sessions.RevokeSession(enderTestCaller(), &iampb.RevokeSessionRequest{SessionId: "sid-a"})
	require.NoError(t, err)
	require.True(t, resp.GetSuccess())
	requireSessionTokensEnded(t, provider, "revoked session", accessA, refreshA)
	_, err = provider.ValidateAccessToken(context.Background(), accessB)
	require.NoError(t, err, "the other session must go on after RevokeSession")

	_, err = sessions.RevokeAllSessions(enderTestCaller(), &iampb.RevokeAllSessionsRequest{})
	require.NoError(t, err)
	requireSessionTokensEnded(t, provider, "after RevokeAllSessions", accessB, refreshB)
}

// TestBuildSessionServer_SessionEnderUnavailableWithoutProvider proves each
// ending verb answers Unavailable while IAM has no OIDC provider, and ends
// nothing: the session record stays.
func TestBuildSessionServer_SessionEnderUnavailableWithoutProvider(t *testing.T) {
	storage := iam.NewMemorySessionStorage()
	now := time.Now()
	require.NoError(t, storage.CreateSession(context.Background(), &iam.Session{
		ID: enderTestTenant + ".sid-a", TenantID: enderTestTenant, UserID: enderTestUserID,
		Created: now, LastActivity: now, Expires: now.Add(time.Hour),
	}))
	facade := &sessionEnderTestService{storage: storage}
	srv := &Server{logger: newGRPCAuthzTestLogger(t), quicBaaSService: facade}
	sessions := srv.buildSessionServer(sessionStorageGetter{storage: facade.storage})

	_, err := sessions.RevokeSession(enderTestCaller(), &iampb.RevokeSessionRequest{SessionId: "sid-a"})
	require.Equal(t, codes.Unavailable, status.Code(err), "RevokeSession: got %v", err)
	_, err = sessions.RevokeAllSessions(enderTestCaller(), &iampb.RevokeAllSessionsRequest{})
	require.Equal(t, codes.Unavailable, status.Code(err), "RevokeAllSessions: got %v", err)
	_, err = sessions.RevokeOtherSessions(enderTestCaller(), &iampb.RevokeOtherSessionsRequest{
		TenantId: enderTestTenant, KeepSessionId: "sid-b",
	})
	require.Equal(t, codes.Unavailable, status.Code(err), "RevokeOtherSessions: got %v", err)
	_, err = storage.GetSession(context.Background(), enderTestTenant+".sid-a")
	require.NoError(t, err, "no provider: the session record must stay")
}
