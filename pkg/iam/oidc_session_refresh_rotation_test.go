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
	"errors"
	"strconv"
	"sync"
	"testing"
	"time"
)

// errInjectedStorage is the failure faultyTokenStorage returns.
var errInjectedStorage = errors.New("injected storage failure")

// faultyTokenStorage is the real MemoryStorage with one write armed to fail.
// It records every token record a rotation tries to store, so a test can
// prove that nothing a failed rotation minted is left live.
type faultyTokenStorage struct {
	*MemoryStorage

	mu sync.Mutex
	// failStoreOf fails StoreToken for records of this type ("" = never).
	failStoreOf string
	// failRevokeOf fails RevokeToken for this JTI ("" = never).
	failRevokeOf string
	attempted    []string
}

func (f *faultyTokenStorage) StoreToken(ctx context.Context, token *Token) error {
	f.mu.Lock()
	f.attempted = append(f.attempted, token.JTI)
	fail := f.failStoreOf != "" && token.TokenType == f.failStoreOf
	f.mu.Unlock()
	if fail {
		return errInjectedStorage
	}
	return f.MemoryStorage.StoreToken(ctx, token)
}

func (f *faultyTokenStorage) RevokeToken(ctx context.Context, jti string) error {
	f.mu.Lock()
	fail := f.failRevokeOf != "" && jti == f.failRevokeOf
	f.mu.Unlock()
	if fail {
		return errInjectedStorage
	}
	return f.MemoryStorage.RevokeToken(ctx, jti)
}

// RevokeTokenIfLive fails for failRevokeOf as RevokeToken does: spending
// the presented credential is the rotation's revoke.
func (f *faultyTokenStorage) RevokeTokenIfLive(ctx context.Context, jti string) (bool, error) {
	f.mu.Lock()
	fail := f.failRevokeOf != "" && jti == f.failRevokeOf
	f.mu.Unlock()
	if fail {
		return false, errInjectedStorage
	}
	return f.MemoryStorage.RevokeTokenIfLive(ctx, jti)
}

// disarm stops injecting failures and returns the JTIs whose records were
// written while it was armed.
func (f *faultyTokenStorage) disarm() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.failStoreOf, f.failRevokeOf = "", ""
	attempted := f.attempted
	f.attempted = nil
	return attempted
}

// TestRefreshSession_AFailedRotationLeavesTheChainRedeemable is #282. A
// renewal that fails at any step must leave the presented refresh credential
// able to renew the session, so a transient storage failure costs the client
// one retry and not its login. It used to revoke the presented credential
// first, so a failure at any later step left the chain revoked with no
// successor.
//
// It also asserts that rotation never leaves two live credentials. Nothing a
// failed rotation stored (the renewed access token's record, the successor
// refresh record) may stay live, and a successful retry still revokes the
// presented credential.
func TestRefreshSession_AFailedRotationLeavesTheChainRedeemable(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		arm  func(f *faultyTokenStorage, presentedJTI string)
	}{
		{
			name: "storing the renewed access token fails",
			arm:  func(f *faultyTokenStorage, _ string) { f.failStoreOf = TokenTypeAccess },
		},
		{
			name: "storing the successor refresh credential fails",
			arm:  func(f *faultyTokenStorage, _ string) { f.failStoreOf = TokenTypeRefresh },
		},
		{
			name: "revoking the presented credential fails",
			arm:  func(f *faultyTokenStorage, presented string) { f.failRevokeOf = presented },
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			provider, memory := newSessionRefreshProvider(t, 15*time.Minute, 7*24*time.Hour)
			faulty := &faultyTokenStorage{MemoryStorage: memory}
			provider.tokenService.storage = faulty
			ctx := context.Background()

			value, _, err := provider.IssueSessionRefresh(ctx, loginSession())
			if err != nil {
				t.Fatalf("IssueSessionRefresh: %v", err)
			}
			presented, err := memory.GetTokenByValue(ctx, value)
			if err != nil {
				t.Fatalf("GetTokenByValue: %v", err)
			}
			faulty.disarm()

			tc.arm(faulty, presented.JTI)
			if _, err := provider.RefreshSession(ctx, SessionRefreshRequest{RefreshToken: value}); err == nil {
				t.Fatal("RefreshSession succeeded with a storage failure injected")
			}
			minted := faulty.disarm()
			if len(minted) == 0 {
				t.Fatal("control failed: the failed rotation attempted no write, so the fault was not reached")
			}

			// Nothing the failed rotation stored may remain live.
			for _, jti := range minted {
				if _, err := memory.GetToken(ctx, jti); err != nil {
					continue // never persisted
				}
				revoked, err := memory.IsTokenRevoked(ctx, jti)
				if err != nil {
					t.Fatalf("IsTokenRevoked(%s): %v", jti, err)
				}
				if !revoked {
					t.Errorf("token %s minted by the failed rotation is still live", jti)
				}
			}

			// The chain is not stranded: the presented credential still renews.
			tokens, err := provider.RefreshSession(ctx, SessionRefreshRequest{RefreshToken: value})
			if err != nil {
				t.Fatalf("the presented credential no longer renews after a failed rotation: %v", err)
			}
			if tokens.RefreshToken == "" || tokens.RefreshToken == value {
				t.Fatal("the retried renewal did not rotate the credential")
			}

			// And the retry spent it: exactly one credential stays redeemable.
			if revoked, err := memory.IsTokenRevoked(ctx, presented.JTI); err != nil || !revoked {
				t.Fatalf("presented credential not revoked by the successful retry (revoked=%v, err=%v)", revoked, err)
			}
			if _, err := provider.RefreshSession(ctx, SessionRefreshRequest{RefreshToken: tokens.RefreshToken}); err != nil {
				t.Fatalf("the successor credential does not renew: %v", err)
			}
		})
	}
}

// flakyRotationStore fails the failAt-th StoreToken (1-based) and can make
// every conditional revocation lose.
type flakyRotationStore struct {
	*MemoryStorage
	stores     int
	failAt     int
	loseRevoke bool
}

func (s *flakyRotationStore) StoreToken(ctx context.Context, token *Token) error {
	s.stores++
	if s.stores == s.failAt {
		return errors.New("token store unavailable")
	}
	return s.MemoryStorage.StoreToken(ctx, token)
}

func (s *flakyRotationStore) RevokeTokenIfLive(ctx context.Context, jti string) (bool, error) {
	if s.loseRevoke {
		return false, nil
	}
	return s.MemoryStorage.RevokeTokenIfLive(ctx, jti)
}

// plainTokenStorage is a TokenStorage with no conditional revocation.
type plainTokenStorage struct {
	TokenStorage
}

// failingUserStorage fails every account read.
type failingUserStorage struct {
	*MemoryStorage
}

func (s *failingUserStorage) GetUser(context.Context, string, uint64) (*User, error) {
	return nil, errors.New("identity store unavailable")
}

// TestRefreshSession_StorageFailureLeavesCredentialRedeemable proves a
// refresh that fails after the access token is signed (its record cannot be
// stored) or after it (the replacement credential cannot be stored) is not a
// rejection and leaves the presented credential live: the retry after
// recovery succeeds, and redeeming it again is refused.
func TestRefreshSession_StorageFailureLeavesCredentialRedeemable(t *testing.T) {
	for name, failAt := range map[string]int{"access token record": 1, "replacement credential": 2} {
		t.Run(name, func(t *testing.T) {
			provider, storage := newSessionRefreshProvider(t, 15*time.Minute, time.Hour)
			ctx := context.Background()
			value, _, err := provider.IssueSessionRefresh(ctx, loginSession())
			if err != nil {
				t.Fatalf("IssueSessionRefresh: %v", err)
			}
			flaky := &flakyRotationStore{MemoryStorage: storage, failAt: failAt}
			provider.tokenService.storage = flaky

			_, err = provider.RefreshSession(ctx, SessionRefreshRequest{RefreshToken: value})
			if err == nil {
				t.Fatal("RefreshSession succeeded through a failing store")
			}
			if errors.As(err, new(*SessionRefreshRejectedError)) {
				t.Fatalf("a storage failure was reported as a rejection: %v", err)
			}
			if stored, gErr := storage.GetTokenByValue(ctx, value); gErr != nil || stored.Revoked {
				t.Fatalf("the presented credential was spent by a failed refresh (err=%v)", gErr)
			}

			renewed, err := provider.RefreshSession(ctx, SessionRefreshRequest{RefreshToken: value})
			if err != nil {
				t.Fatalf("retry after recovery: %v", err)
			}
			if renewed.RefreshToken == "" || renewed.AccessToken == "" {
				t.Fatal("retry returned no tokens")
			}
			_, err = provider.RefreshSession(ctx, SessionRefreshRequest{RefreshToken: value})
			if !errors.As(err, new(*SessionRefreshRejectedError)) {
				t.Fatalf("second redemption err = %v, want SessionRefreshRejectedError", err)
			}
		})
	}
}

// TestRefreshSession_LostSpendRevokesWhatItMinted proves a refresh that loses
// the conditional revocation is refused and revokes the access token and the
// replacement credential it minted, so the session holds no token it did not
// return.
func TestRefreshSession_LostSpendRevokesWhatItMinted(t *testing.T) {
	provider, storage := newSessionRefreshProvider(t, 15*time.Minute, time.Hour)
	ctx := context.Background()
	value, _, err := provider.IssueSessionRefresh(ctx, loginSession())
	if err != nil {
		t.Fatalf("IssueSessionRefresh: %v", err)
	}
	original, err := storage.GetTokenByValue(ctx, value)
	if err != nil {
		t.Fatalf("GetTokenByValue: %v", err)
	}
	provider.tokenService.storage = &flakyRotationStore{MemoryStorage: storage, loseRevoke: true}

	_, err = provider.RefreshSession(ctx, SessionRefreshRequest{RefreshToken: value})
	if !errors.As(err, new(*SessionRefreshRejectedError)) {
		t.Fatalf("lost spend err = %v, want SessionRefreshRejectedError", err)
	}
	tokens, err := storage.ListTokensByUser(withTokenTenant(ctx, "acme"), "user-42")
	if err != nil {
		t.Fatalf("ListTokensByUser: %v", err)
	}
	minted := 0
	for _, token := range tokens {
		if token.JTI == original.JTI {
			continue
		}
		minted++
		if revoked, _ := storage.IsTokenRevoked(ctx, token.JTI); !revoked {
			t.Errorf("token %s (%s) minted by the losing refresh is still live", token.JTI, token.TokenType)
		}
	}
	if minted != 2 {
		t.Errorf("the losing refresh minted %d tokens, want the access token and the replacement", minted)
	}
}

// TestRefreshSession_StorageWithoutConditionalRevocationFailsClosed proves a
// TokenStorage without ConditionalTokenRevoker refuses refresh as
// unavailable, not as a rejection, and leaves the credential live.
func TestRefreshSession_StorageWithoutConditionalRevocationFailsClosed(t *testing.T) {
	provider, storage := newSessionRefreshProvider(t, 15*time.Minute, time.Hour)
	ctx := context.Background()
	value, _, err := provider.IssueSessionRefresh(ctx, loginSession())
	if err != nil {
		t.Fatalf("IssueSessionRefresh: %v", err)
	}
	provider.tokenService.storage = plainTokenStorage{TokenStorage: storage}

	_, err = provider.RefreshSession(ctx, SessionRefreshRequest{RefreshToken: value})
	if !errors.As(err, new(*SessionRefreshRotationUnsupportedError)) {
		t.Fatalf("err = %v, want SessionRefreshRotationUnsupportedError", err)
	}
	if errors.As(err, new(*SessionRefreshRejectedError)) {
		t.Fatal("an unsupported store was reported as a rejected credential")
	}
	if stored, gErr := storage.GetTokenByValue(ctx, value); gErr != nil || stored.Revoked {
		t.Fatalf("the credential was spent (err=%v)", gErr)
	}
}

// TestRefreshSession_IdentityStoreOutageIsNotARejection proves a failed
// principal lookup answers SessionRefreshPrincipalLookupError, never a
// rejection, and leaves the credential live.
func TestRefreshSession_IdentityStoreOutageIsNotARejection(t *testing.T) {
	provider, storage := newSessionRefreshProvider(t, 15*time.Minute, time.Hour)
	ctx := context.Background()
	value, _, err := provider.IssueSessionRefresh(ctx, loginSession())
	if err != nil {
		t.Fatalf("IssueSessionRefresh: %v", err)
	}
	failing := &failingUserStorage{MemoryStorage: storage}
	provider.identityStore = NewIdentityStore(IdentityStoreOptions{UserStorage: failing, RoleStorage: storage})

	_, err = provider.RefreshSession(ctx, SessionRefreshRequest{RefreshToken: value})
	var lookup *SessionRefreshPrincipalLookupError
	if !errors.As(err, &lookup) {
		t.Fatalf("err = %v, want SessionRefreshPrincipalLookupError", err)
	}
	if errors.As(err, new(*SessionRefreshRejectedError)) {
		t.Fatal("an identity-store outage was reported as a rejected credential")
	}
	if stored, gErr := storage.GetTokenByValue(ctx, value); gErr != nil || stored.Revoked {
		t.Fatalf("the credential was spent (err=%v)", gErr)
	}
}

// legacyConsumeStorage is a caller's own TokenStorage written before
// RevokeTokenIfLive: its only conditional revocation is ConsumeRefreshToken.
// It embeds the interface, so it has no other optional capability.
type legacyConsumeStorage struct {
	TokenStorage
	memory   *MemoryStorage
	consumed []string
}

func newLegacyConsumeStorage(memory *MemoryStorage) *legacyConsumeStorage {
	return &legacyConsumeStorage{TokenStorage: memory, memory: memory}
}

func (s *legacyConsumeStorage) ConsumeRefreshToken(ctx context.Context, jti string) (bool, error) {
	s.consumed = append(s.consumed, jti)
	return s.memory.RevokeTokenIfLive(ctx, jti)
}

// bothRevokersStorage has the conditional revocation under both names and
// records which one was asked.
type bothRevokersStorage struct {
	*legacyConsumeStorage
	revoked []string
}

func (s *bothRevokersStorage) RevokeTokenIfLive(ctx context.Context, jti string) (bool, error) {
	s.revoked = append(s.revoked, jti)
	return s.memory.RevokeTokenIfLive(ctx, jti)
}

// TestRefreshSession_StorageWithOnlyConsumeRefreshToken proves a storage
// whose conditional revocation has the earlier name still rotates: the
// credential renews once and its replay is refused.
func TestRefreshSession_StorageWithOnlyConsumeRefreshToken(t *testing.T) {
	provider, memory := newSessionRefreshProvider(t, 15*time.Minute, time.Hour)
	ctx := context.Background()
	value, _, err := provider.IssueSessionRefresh(ctx, loginSession())
	if err != nil {
		t.Fatalf("IssueSessionRefresh: %v", err)
	}
	presented, err := memory.GetTokenByValue(ctx, value)
	if err != nil {
		t.Fatalf("GetTokenByValue: %v", err)
	}
	legacy := newLegacyConsumeStorage(memory)
	provider.tokenService.storage = legacy

	renewed, err := provider.RefreshSession(ctx, SessionRefreshRequest{RefreshToken: value})
	if err != nil {
		t.Fatalf("RefreshSession: %v", err)
	}
	if renewed.AccessToken == "" || renewed.RefreshToken == "" || renewed.RefreshToken == value {
		t.Fatal("the renewal did not mint a new access token and rotate the credential")
	}
	if len(legacy.consumed) != 1 || legacy.consumed[0] != presented.JTI {
		t.Fatalf("ConsumeRefreshToken calls = %v, want one for %s", legacy.consumed, presented.JTI)
	}
	_, err = provider.RefreshSession(ctx, SessionRefreshRequest{RefreshToken: value})
	if !errors.As(err, new(*SessionRefreshRejectedError)) {
		t.Fatalf("replay err = %v, want SessionRefreshRejectedError", err)
	}
}

// oauthRefreshFixture registers a client and an active user with storage and
// provider and returns the refresh_token grant request for a token of theirs.
func oauthRefreshFixture(t *testing.T, provider *OIDCProvider, storage *MemoryStorage) *TokenRequest {
	t.Helper()
	ctx := context.Background()
	user := &User{
		ID:        54,
		TenantID:  burninTenant,
		Name:      "oauth-legacy-user",
		Email:     "oauth-legacy@example.com",
		Roles:     []string{operatorRoleID},
		Lifecycle: LifecycleActive,
	}
	if err := storage.CreateUser(ctx, user); err != nil {
		t.Fatalf("seed user: %v", err)
	}
	const clientID, clientSecret = "app_legacy_client", "s3cret-for-the-test"
	if err := provider.appStorage.CreateApp(ctx, &Application{
		ClientID:     clientID,
		ClientSecret: currentSecretHash(t, clientSecret),
		TenantID:     burninTenant,
		GrantTypes:   []string{GrantTypeRefreshToken},
	}); err != nil {
		t.Fatalf("register app: %v", err)
	}
	refresh, err := provider.tokenService.GenerateRefreshToken(ctx, SessionRefreshOptions{
		Subject:  strconv.FormatUint(user.ID, 10),
		TenantID: user.TenantID,
		ClientID: clientID,
		Scopes:   []string{"openid"},
	})
	if err != nil {
		t.Fatalf("GenerateRefreshToken: %v", err)
	}
	return &TokenRequest{
		GrantType:    "refresh_token",
		ClientID:     clientID,
		ClientSecret: clientSecret,
		RefreshToken: refresh,
	}
}

// TestOAuthRefreshGrant_StorageWithOnlyConsumeRefreshToken proves the OAuth
// refresh_token grant works on the same storage: it is granted once, and the
// replay is refused as an invalid grant.
func TestOAuthRefreshGrant_StorageWithOnlyConsumeRefreshToken(t *testing.T) {
	provider, memory := newCeremonyProvider(t, nil)
	ctx := context.Background()
	req := oauthRefreshFixture(t, provider, memory)
	presented, err := memory.GetTokenByValue(ctx, req.RefreshToken)
	if err != nil {
		t.Fatalf("GetTokenByValue: %v", err)
	}
	legacy := newLegacyConsumeStorage(memory)
	provider.tokenService.storage = legacy

	resp, err := provider.handleRefreshTokenGrant(ctx, req)
	if err != nil {
		t.Fatalf("handleRefreshTokenGrant: %v", err)
	}
	if resp.AccessToken == "" || resp.RefreshToken == "" || resp.RefreshToken == req.RefreshToken {
		t.Fatal("the grant did not mint a new access token and rotate the credential")
	}
	if len(legacy.consumed) != 1 || legacy.consumed[0] != presented.JTI {
		t.Fatalf("ConsumeRefreshToken calls = %v, want one for %s", legacy.consumed, presented.JTI)
	}
	_, err = provider.handleRefreshTokenGrant(ctx, req)
	var oauthErr *OAuthError
	if !errors.As(err, &oauthErr) || oauthErr.ErrorCode != ErrOAuthInvalidGrant {
		t.Fatalf("replay err = %v, want %s", err, ErrOAuthInvalidGrant)
	}
}

// TestRefresh_StorageWithBothNamesIsAskedThroughRevokeTokenIfLive proves the
// current name wins on both refresh paths when a storage has both.
func TestRefresh_StorageWithBothNamesIsAskedThroughRevokeTokenIfLive(t *testing.T) {
	check := func(t *testing.T, both *bothRevokersStorage) {
		t.Helper()
		if len(both.revoked) != 1 {
			t.Errorf("RevokeTokenIfLive calls = %v, want one", both.revoked)
		}
		if len(both.consumed) != 0 {
			t.Errorf("ConsumeRefreshToken calls = %v, want none", both.consumed)
		}
	}

	t.Run("session refresh", func(t *testing.T) {
		provider, memory := newSessionRefreshProvider(t, 15*time.Minute, time.Hour)
		ctx := context.Background()
		value, _, err := provider.IssueSessionRefresh(ctx, loginSession())
		if err != nil {
			t.Fatalf("IssueSessionRefresh: %v", err)
		}
		both := &bothRevokersStorage{legacyConsumeStorage: newLegacyConsumeStorage(memory)}
		provider.tokenService.storage = both
		if _, err := provider.RefreshSession(ctx, SessionRefreshRequest{RefreshToken: value}); err != nil {
			t.Fatalf("RefreshSession: %v", err)
		}
		check(t, both)
	})

	t.Run("oauth refresh grant", func(t *testing.T) {
		provider, memory := newCeremonyProvider(t, nil)
		req := oauthRefreshFixture(t, provider, memory)
		both := &bothRevokersStorage{legacyConsumeStorage: newLegacyConsumeStorage(memory)}
		provider.tokenService.storage = both
		if _, err := provider.handleRefreshTokenGrant(context.Background(), req); err != nil {
			t.Fatalf("handleRefreshTokenGrant: %v", err)
		}
		check(t, both)
	})
}

// TestConsumeRefreshToken_SpendsACredentialOnce proves the earlier name on
// the package's own storages is the conditional revocation: true for the call
// that spends the credential, false for the next.
func TestConsumeRefreshToken_SpendsACredentialOnce(t *testing.T) {
	const jti = "jti-consume"
	kv := newRoutingTestKV()
	kv.barrierTenant("acme")
	backend := NewBackendStorage(kv)
	storeRefreshToken(t, backend, "acme", jti, "opaque-refresh-secret")
	memory := NewMemoryStorage()
	ctx := withTokenTenant(context.Background(), "acme")
	if err := memory.StoreToken(ctx, &Token{
		JTI: jti, TokenType: TokenTypeRefresh, TenantID: "acme", Expires: time.Now().Add(time.Hour),
	}); err != nil {
		t.Fatalf("StoreToken: %v", err)
	}

	for name, storage := range map[string]refreshTokenConsumer{"MemoryStorage": memory, "BackendStorage": backend} {
		t.Run(name, func(t *testing.T) {
			first, err := storage.ConsumeRefreshToken(ctx, jti)
			if err != nil || !first {
				t.Fatalf("first ConsumeRefreshToken = %v, %v; want true, nil", first, err)
			}
			second, err := storage.ConsumeRefreshToken(ctx, jti)
			if err != nil || second {
				t.Fatalf("second ConsumeRefreshToken = %v, %v; want false, nil", second, err)
			}
		})
	}
}
