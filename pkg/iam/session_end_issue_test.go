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

// endBeforeRefreshStored ends the session of a grant after its access token is
// stored and before its refresh token is.
type endBeforeRefreshStored struct {
	*MemoryStorage
	end    func(access *Token) error
	access *Token
	ended  int
	endErr error
}

func (s *endBeforeRefreshStored) StoreToken(ctx context.Context, token *Token) error {
	switch token.TokenType {
	case TokenTypeAccess:
		s.access = token
	case TokenTypeRefresh:
		if s.access != nil && s.ended == 0 {
			s.ended++
			s.endErr = s.end(s.access)
		}
	}
	return s.MemoryStorage.StoreToken(ctx, token)
}

// uncheckedRevocation cannot say whether a token is revoked and, with
// revokeErr, cannot revoke one either.
type uncheckedRevocation struct {
	*MemoryStorage
	checkErr, revokeErr error
}

func (s *uncheckedRevocation) IsTokenRevoked(context.Context, string) (bool, error) {
	return false, s.checkErr
}

func (s *uncheckedRevocation) RevokeToken(ctx context.Context, jti string) error {
	if s.revokeErr != nil {
		return s.revokeErr
	}
	return s.MemoryStorage.RevokeToken(ctx, jti)
}

// loginGrant is a grant that stores an access token and then a refresh token
// for a new login.
type loginGrant struct {
	provider *OIDCProvider
	memory   *MemoryStorage
	oauth    bool
}

func forEachLoginGrant(t *testing.T, fn func(t *testing.T, grant *loginGrant)) {
	t.Helper()
	for name, oauth := range map[string]bool{"oauth grant": true, "hardware login": false} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			provider, memory := newSessionRefreshProvider(t, 15*time.Minute, 7*24*time.Hour)
			fn(t, &loginGrant{provider: provider, memory: memory, oauth: oauth})
		})
	}
}

func (g *loginGrant) issue() (access, refresh string, err error) {
	user := &User{ID: refreshUserID, TenantID: "acme", Username: "user-42", Lifecycle: LifecycleActive}
	if g.oauth {
		tokens, err := g.provider.generateTokenResponse(context.Background(), user, "app_client", []string{"profile"}, "", "", nil)
		if err != nil {
			return "", "", err
		}
		return tokens.AccessToken, tokens.RefreshToken, nil
	}
	tokens, err := g.provider.IssueHardwareTokens(context.Background(), HardwareTokenOptions{User: user, AMR: []string{"webauthn"}})
	if err != nil {
		return "", "", err
	}
	return tokens.AccessToken, tokens.RefreshToken, nil
}

// requireFailed fails unless err is, for an OAuth grant, the error code.
func (g *loginGrant) requireFailed(t *testing.T, err error, code string) {
	t.Helper()
	if err == nil {
		t.Error("the grant succeeded")
	}
	var oauthErr *OAuthError
	if g.oauth && (!errors.As(err, &oauthErr) || oauthErr.ErrorCode != code) {
		t.Errorf("err = %v, want the OAuth error %s", err, code)
	}
}

// requireAllRevoked fails unless the account holds the access and the refresh
// token of the grant and both are revoked.
func (g *loginGrant) requireAllRevoked(t *testing.T) {
	t.Helper()
	ctx := withTokenTenant(context.Background(), "acme")
	tokens, err := g.memory.ListTokensByOwner(ctx, "acme", refreshUserID)
	if err != nil {
		t.Fatalf("ListTokensByOwner: %v", err)
	}
	if len(tokens) != 2 {
		t.Errorf("the account holds %d tokens, want 2", len(tokens))
	}
	for _, token := range tokens {
		if revoked, err := g.memory.IsTokenRevoked(ctx, token.JTI); err != nil || !revoked {
			t.Errorf("%s token: revoked = %v, %v, want true", token.TokenType, revoked, err)
		}
	}
}

// TestGrant_SessionEndedBetweenTheWrites: a session ended after its access
// token is stored and before its refresh token is leaves neither usable, and
// the grant fails.
func TestGrant_SessionEndedBetweenTheWrites(t *testing.T) {
	t.Parallel()
	forEachLoginGrant(t, func(t *testing.T, grant *loginGrant) {
		storage := &endBeforeRefreshStored{MemoryStorage: grant.memory, end: func(access *Token) error {
			return NewSessionEnder(grant.provider, newFakeSessionRecords()).
				EndSession(context.Background(), "acme", refreshUserID, tokenSessionID(access))
		}}
		grant.provider.tokenService.storage = storage

		access, refresh, err := grant.issue()
		if storage.ended != 1 || storage.endErr != nil {
			t.Fatalf("EndSession during the grant: calls = %d, err = %v", storage.ended, storage.endErr)
		}
		grant.requireFailed(t, err, ErrOAuthInvalidGrant)
		var ended *SessionRefreshRejectedError
		if !errors.As(err, &ended) {
			t.Errorf("err = %v, want SessionRefreshRejectedError", err)
		}
		grant.requireAllRevoked(t)
		if access != "" || refresh != "" {
			t.Error("the failed grant returned a token")
		}
	})
}

// TestGrant_RevocationCheckFails: a store that cannot say whether the session
// was ended fails the grant as a server error, and both tokens are revoked.
func TestGrant_RevocationCheckFails(t *testing.T) {
	t.Parallel()
	forEachLoginGrant(t, func(t *testing.T, grant *loginGrant) {
		cause := errors.New("store unreachable")
		grant.provider.tokenService.storage = &uncheckedRevocation{MemoryStorage: grant.memory, checkErr: cause}
		_, _, err := grant.issue()
		grant.requireFailed(t, err, ErrOAuthServerError)
		var check *TokenRevocationCheckError
		if !errors.As(err, &check) || !errors.Is(err, cause) {
			t.Errorf("err = %v, want TokenRevocationCheckError with its cause", err)
		}
		grant.requireAllRevoked(t)
	})
}

// TestGrant_CleanUpErrorIsReturned: a failed revocation of the discarded
// tokens is returned together with the error that caused it.
func TestGrant_CleanUpErrorIsReturned(t *testing.T) {
	t.Parallel()
	forEachLoginGrant(t, func(t *testing.T, grant *loginGrant) {
		checkErr, revokeErr := errors.New("store unreachable"), errors.New("revoke refused")
		grant.provider.tokenService.storage = &uncheckedRevocation{MemoryStorage: grant.memory, checkErr: checkErr, revokeErr: revokeErr}
		_, _, err := grant.issue()
		grant.requireFailed(t, err, ErrOAuthServerError)
		if !errors.Is(err, checkErr) || !errors.Is(err, revokeErr) {
			t.Errorf("err = %v, want both %v and %v", err, checkErr, revokeErr)
		}
	})
}
