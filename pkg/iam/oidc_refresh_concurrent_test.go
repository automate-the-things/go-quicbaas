package iam

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"
)

// concurrentRedeemers is how many callers present one refresh credential at
// once in the tests below.
const concurrentRedeemers = 16

// liveRefreshHashes returns the value hashes of every refresh token storage
// still holds live (neither the record nor the revocation set marks it).
func liveRefreshHashes(storage *MemoryStorage) map[string]bool {
	storage.mu.RLock()
	defer storage.mu.RUnlock()
	live := make(map[string]bool)
	for jti, tok := range storage.tokens {
		if tok.TokenType != TokenTypeRefresh || tok.Revoked || storage.revokedTokens[jti] {
			continue
		}
		live[tok.ValueHash] = true
	}
	return live
}

// assertOnlyWinnerLive checks the presented credential is revoked and the
// winner's successor is the only live refresh token: whatever a loser minted
// was revoked with it.
func assertOnlyWinnerLive(t *testing.T, storage *MemoryStorage, presented, winnerRefresh string) {
	t.Helper()
	stored, err := storage.GetTokenByValue(context.Background(), presented)
	if err != nil {
		t.Fatalf("presented credential lookup: %v", err)
	}
	if !stored.Revoked {
		t.Fatal("presented refresh credential is still live after redemption")
	}
	live := liveRefreshHashes(storage)
	if winnerRefresh == "" || !live[HashTokenValue(winnerRefresh)] {
		t.Fatal("winner's successor refresh token is not live")
	}
	if len(live) != 1 {
		t.Fatalf("live refresh tokens = %d, want only the winner's successor", len(live))
	}
}

func TestRefreshSession_ConcurrentRedemptionHasOneWinner(t *testing.T) {
	t.Parallel()
	provider, storage := newSessionRefreshProvider(t, time.Minute, time.Hour)
	ctx := context.Background()

	presented, _, err := provider.IssueSessionRefresh(ctx, loginSession())
	if err != nil {
		t.Fatalf("IssueSessionRefresh: %v", err)
	}

	type result struct {
		tokens *SessionTokens
		err    error
	}
	results := make([]result, concurrentRedeemers)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := range results {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			tokens, err := provider.RefreshSession(ctx, SessionRefreshRequest{RefreshToken: presented})
			results[i] = result{tokens: tokens, err: err}
		}(i)
	}
	close(start)
	wg.Wait()

	winners := 0
	var winnerRefresh string
	for i, r := range results {
		if r.err == nil {
			winners++
			winnerRefresh = r.tokens.RefreshToken
			continue
		}
		var rejected *SessionRefreshRejectedError
		if !errors.As(r.err, &rejected) {
			t.Fatalf("redeemer %d: error %T (%v), want *SessionRefreshRejectedError", i, r.err, r.err)
		}
		if rejected.Reason != "refresh token revoked" {
			t.Fatalf("redeemer %d: rejected with %q, want the revoked rejection", i, rejected.Reason)
		}
		if r.tokens != nil {
			t.Fatalf("redeemer %d: refused redemption returned tokens", i)
		}
	}
	if winners != 1 {
		t.Fatalf("winners = %d, want exactly 1", winners)
	}
	assertOnlyWinnerLive(t, storage, presented, winnerRefresh)
}

func TestRefreshTokenGrant_ConcurrentRedemptionHasOneWinner(t *testing.T) {
	t.Parallel()
	provider, _, appStorage, _, memStorage := createTestOIDCProvider(t)
	storage := NewMemoryStorage()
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

	const presented = "concurrent-refresh-token-value"
	if err := storage.StoreToken(ctx, &Token{
		JTI:       "concurrent-refresh-jti",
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

	type result struct {
		resp *TokenResponse
		err  error
	}
	results := make([]result, concurrentRedeemers)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := range results {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			resp, err := provider.Token(ctx, &TokenRequest{
				GrantType:    GrantTypeRefreshToken,
				RefreshToken: presented,
				ClientID:     "test-client",
				ClientSecret: "test-secret",
			})
			results[i] = result{resp: resp, err: err}
		}(i)
	}
	close(start)
	wg.Wait()

	winners := 0
	var winnerRefresh string
	for i, r := range results {
		if r.err == nil {
			winners++
			winnerRefresh = r.resp.RefreshToken
			continue
		}
		var oauthErr *OAuthError
		if !errors.As(r.err, &oauthErr) {
			t.Fatalf("redeemer %d: error %T (%v), want *OAuthError", i, r.err, r.err)
		}
		if oauthErr.ErrorCode != ErrOAuthInvalidGrant {
			t.Fatalf("redeemer %d: error code %q (%v), want %q", i, oauthErr.ErrorCode, r.err, ErrOAuthInvalidGrant)
		}
		if r.resp != nil {
			t.Fatalf("redeemer %d: refused grant returned a response", i)
		}
	}
	if winners != 1 {
		t.Fatalf("winners = %d, want exactly 1", winners)
	}
	assertOnlyWinnerLive(t, storage, presented, winnerRefresh)
}
