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

	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// TestTokenLiveness_RefusesATokenFromBeforeLogoutAll pins review finding 1:
// TokenLiveness, which request-time authorization and introspection consult,
// enforces the account's revocation generation as ValidateAccessToken does.
// A token record the logout-all sweep missed (unrevoked, stamped with an
// older generation) is not live; one stamped with the current generation is.
func TestTokenLiveness_RefusesATokenFromBeforeLogoutAll(t *testing.T) {
	ctx := context.Background()
	provider, tokens := newBackendTokenProvider(t)
	tctx := tenantctx.WithTenant(ctx, "acme")
	now := time.Now()

	stale := uint64(0)
	if err := tokens.StoreToken(tctx, &Token{
		JTI: "missed-by-the-sweep", Subject: "user42@example.com", TenantID: "acme", UserID: refreshUserID,
		TokenType: TokenTypeAccess, Issued: now, Expires: now.Add(time.Hour), RevocationGeneration: &stale,
	}); err != nil {
		t.Fatalf("StoreToken: %v", err)
	}
	gen, err := tokens.BumpAccountRevocationGeneration(tctx, "acme", refreshUserID)
	if err != nil {
		t.Fatalf("BumpAccountRevocationGeneration: %v", err)
	}
	if err := tokens.StoreToken(tctx, &Token{
		JTI: "after-logout-all", Subject: "user42@example.com", TenantID: "acme", UserID: refreshUserID,
		TokenType: TokenTypeAccess, Issued: now, Expires: now.Add(time.Hour), RevocationGeneration: &gen,
	}); err != nil {
		t.Fatalf("StoreToken: %v", err)
	}

	live, err := provider.TokenLiveness(ctx, "acme", "user42@example.com", refreshUserID, "", "missed-by-the-sweep")
	if err != nil {
		t.Fatalf("TokenLiveness: %v", err)
	}
	if live {
		t.Fatal("a token from before the account's logout-all is reported live")
	}
	live, err = provider.TokenLiveness(ctx, "acme", "user42@example.com", refreshUserID, "", "after-logout-all")
	if err != nil {
		t.Fatalf("TokenLiveness: %v", err)
	}
	if !live {
		t.Fatal("a token stamped with the current generation is reported not live")
	}
}

// TestRefreshTokenGrant_RefusesACredentialFromBeforeLogoutAll pins review
// finding 1 for the OAuth refresh grant: a refresh credential stamped with an
// older revocation generation than its account's is refused as RefreshSession
// refuses it, and is not consumed.
func TestRefreshTokenGrant_RefusesACredentialFromBeforeLogoutAll(t *testing.T) {
	t.Parallel()

	provider, storage, clientID, clientSecret, refreshToken := refreshScopeFixture(t)
	ctx := context.Background()

	record, err := storage.GetTokenByValue(ctx, refreshToken)
	if err != nil {
		t.Fatalf("GetTokenByValue: %v", err)
	}
	owner := tokenOwner(record)
	if owner == 0 {
		t.Fatal("the fixture's refresh credential records no owner")
	}
	if _, err := storage.BumpAccountRevocationGeneration(withTokenTenant(ctx, record.TenantID), record.TenantID, owner); err != nil {
		t.Fatalf("BumpAccountRevocationGeneration: %v", err)
	}

	resp, err := provider.handleRefreshTokenGrant(ctx, &TokenRequest{
		GrantType:    GrantTypeRefreshToken,
		ClientID:     clientID,
		ClientSecret: clientSecret,
		RefreshToken: refreshToken,
	})
	var oauthErr *OAuthError
	if !errors.As(err, &oauthErr) || oauthErr.ErrorCode != ErrOAuthInvalidGrant {
		t.Fatalf("refresh after logout-all = %v, want an %s OAuth error", err, ErrOAuthInvalidGrant)
	}
	if resp != nil {
		t.Fatalf("a refused refresh issued a token response: %+v", resp)
	}
}
