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
	"sync"
	"testing"
)

// logoutAfterGenerationRead runs one logout-all right after a renewal read the
// account's revocation generation and before it mints anything. The renewal
// goes on with the generation it read.
type logoutAfterGenerationRead struct {
	*logoutDuringRefreshStorage
	once sync.Once
}

func (s *logoutAfterGenerationRead) AccountRevocationGeneration(ctx context.Context, tenantID string, uid uint64) (uint64, error) {
	gen, err := s.MemoryStorage.AccountRevocationGeneration(ctx, tenantID, uid)
	s.once.Do(func() {
		s.mu.Lock()
		s.sweeping = true
		s.mu.Unlock()
		logoutErr := s.logout(ctx)
		s.mu.Lock()
		s.sweeping = false
		s.logoutErr = logoutErr
		s.mu.Unlock()
	})
	return gen, err
}

// TestEndUserSessions_OAuthRenewalInFlightIsRefused: a logout that lands
// between the generation check of an OAuth refresh grant and its mint leaves
// neither new token usable.
func TestEndUserSessions_OAuthRenewalInFlightIsRefused(t *testing.T) {
	t.Parallel()
	provider, memory, clientID, clientSecret, value := refreshScopeFixture(t)
	ender := NewSessionEnder(provider, newFakeSessionRecords())
	ctx := context.Background()
	presented, err := memory.GetTokenByValue(ctx, value)
	if err != nil {
		t.Fatalf("GetTokenByValue: %v", err)
	}
	racing := &logoutAfterGenerationRead{logoutDuringRefreshStorage: &logoutDuringRefreshStorage{
		MemoryStorage: memory,
		presented:     presented.JTI,
	}}
	ended := 0
	racing.logout = func(ctx context.Context) error {
		ended++
		_, err := ender.EndUserSessions(ctx, presented.TenantID, tokenOwner(presented))
		return err
	}
	provider.tokenService.storage = racing

	grant := func(refresh string) (*TokenResponse, error) {
		return provider.handleRefreshTokenGrant(ctx, &TokenRequest{
			GrantType:    GrantTypeRefreshToken,
			ClientID:     clientID,
			ClientSecret: clientSecret,
			RefreshToken: refresh,
		})
	}
	tokens, err := grant(value)
	if err != nil {
		t.Fatalf("refresh grant: %v", err)
	}
	if ended != 1 || racing.logoutErr != nil {
		t.Fatalf("EndUserSessions during the grant: calls=%d err=%v", ended, racing.logoutErr)
	}
	if err := racing.releaseHeld(withTokenTenant(ctx, presented.TenantID)); err != nil {
		t.Fatalf("release held revoke: %v", err)
	}
	if _, err := provider.ValidateAccessToken(ctx, tokens.AccessToken); err == nil {
		t.Error("the access token minted during the logout still validates")
	}
	if _, err := grant(tokens.RefreshToken); err == nil {
		t.Error("the refresh token minted during the logout still renews")
	}
}
