package iam

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"
)

// refreshStoreFailingStorage is the real MemoryStorage whose refresh-token
// writes fail while failRefresh is set.
type refreshStoreFailingStorage struct {
	*MemoryStorage
	failRefresh atomic.Bool
}

func (s *refreshStoreFailingStorage) StoreToken(ctx context.Context, token *Token) error {
	if token.TokenType == TokenTypeRefresh && s.failRefresh.Load() {
		return errors.New("injected refresh-token store failure")
	}
	return s.MemoryStorage.StoreToken(ctx, token)
}

// A refresh_token grant that fails to mint its replacement must leave the
// presented refresh token usable: it is consumed only after the replacement
// exists, so the client can redeem it again once the store recovers.
func TestRefreshTokenGrant_MintFailureLeavesTokenUsable(t *testing.T) {
	t.Parallel()
	provider, _, appStorage, _, memStorage := createTestOIDCProvider(t)
	storage := &refreshStoreFailingStorage{MemoryStorage: NewMemoryStorage()}
	provider.tokenService.storage = storage
	ctx := context.Background()

	if err := appStorage.CreateApp(ctx, &Application{
		ClientID:     "test-client",
		ClientSecret: currentSecretHash(t, "test-secret"),
		TenantID:     "tenant-1",
		GrantTypes:   []string{GrantTypeRefreshToken},
	}); err != nil {
		t.Fatalf("CreateApp: %v", err)
	}
	addUserToMemStorage(ctx, memStorage, &User{
		ID:        123,
		TenantID:  "tenant-1",
		Email:     "test@example.com",
		Lifecycle: LifecycleActive,
		Name:      "Test User",
		Roles:     []string{"user"},
	})

	const presented = "mint-failure-refresh-token-value"
	const presentedJTI = "mint-failure-refresh-jti"
	if err := storage.StoreToken(ctx, &Token{
		JTI:       presentedJTI,
		Subject:   "123",
		TenantID:  "tenant-1",
		ClientID:  "test-client",
		Scopes:    []string{"openid", "profile"},
		TokenType: TokenTypeRefresh,
		ValueHash: HashTokenValue(presented),
		Expires:   time.Now().Add(24 * time.Hour),
		Issued:    time.Now(),
	}); err != nil {
		t.Fatalf("StoreToken: %v", err)
	}
	grant := func() (*TokenResponse, error) {
		return provider.Token(ctx, &TokenRequest{
			GrantType:    GrantTypeRefreshToken,
			RefreshToken: presented,
			ClientID:     "test-client",
			ClientSecret: "test-secret",
		})
	}
	presentedRevoked := func() bool {
		t.Helper()
		tok, err := storage.GetTokenByValue(ctx, presented)
		if err != nil {
			t.Fatalf("GetTokenByValue: %v", err)
		}
		revoked, err := storage.IsTokenRevoked(withTokenTenant(ctx, "tenant-1"), presentedJTI)
		if err != nil {
			t.Fatalf("IsTokenRevoked: %v", err)
		}
		return tok.Revoked || revoked
	}

	storage.failRefresh.Store(true)
	resp, err := grant()
	if err == nil {
		t.Fatalf("grant with the refresh-token store failing succeeded: %+v", resp)
	}
	if resp != nil {
		t.Fatal("failed grant returned a response")
	}
	if presentedRevoked() {
		t.Fatal("a grant that failed to mint consumed the presented refresh token")
	}

	storage.failRefresh.Store(false)
	resp, err = grant()
	if err != nil {
		t.Fatalf("grant after the store recovered: %v", err)
	}
	if resp == nil || resp.RefreshToken == "" || resp.RefreshToken == presented {
		t.Fatalf("grant after the store recovered returned no new refresh token: %+v", resp)
	}
	if !presentedRevoked() {
		t.Fatal("a granted refresh left the presented refresh token live")
	}
}
