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
	"testing"
	"time"
)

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
