// Copyright (c) 2025 Jeremy Hahn
// Copyright (c) 2025 Automate The Things, LLC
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
	"time"
)

// logoutDuringRefreshStorage runs one logout-all of the account at the moment
// a renewal stores its new access token record, which is after the renewal
// read the presented credential and before it stores anything new. The
// logout's revoke of the presented credential is held back until the test
// releases it, so the renewal's consume still wins: the interleaving where
// the sweep lists the account's tokens before the renewal's writes land and
// revokes the presented credential only after the renewal consumed it.
type logoutDuringRefreshStorage struct {
	*MemoryStorage

	mu        sync.Mutex
	armed     bool
	sweeping  bool
	presented string
	held      []string
	logout    func(ctx context.Context) error
	logoutErr error
}

func (s *logoutDuringRefreshStorage) StoreToken(ctx context.Context, token *Token) error {
	s.mu.Lock()
	fire := s.armed && token != nil && token.TokenType == TokenTypeAccess
	if fire {
		s.armed = false
		s.sweeping = true
	}
	s.mu.Unlock()
	if fire {
		err := s.logout(ctx)
		s.mu.Lock()
		s.sweeping = false
		s.logoutErr = err
		s.mu.Unlock()
	}
	return s.MemoryStorage.StoreToken(ctx, token)
}

func (s *logoutDuringRefreshStorage) RevokeToken(ctx context.Context, jti string) error {
	s.mu.Lock()
	if s.sweeping && jti == s.presented {
		s.held = append(s.held, jti)
		s.mu.Unlock()
		return nil
	}
	s.mu.Unlock()
	return s.MemoryStorage.RevokeToken(ctx, jti)
}

func (s *logoutDuringRefreshStorage) releaseHeld(ctx context.Context) error {
	s.mu.Lock()
	held := s.held
	s.held = nil
	s.mu.Unlock()
	for _, jti := range held {
		if err := s.MemoryStorage.RevokeToken(ctx, jti); err != nil {
			return err
		}
	}
	return nil
}

// TestRefreshRacingLogout_NoLiveToken: a renewal that races the account's
// logout-all must not leave the account holding a live credential. The sweep
// lists the account's tokens before the renewal stores its new access token
// and successor refresh credential, so neither is in the list; the renewal
// still returns both. After the logout has finished, neither may work.
func TestRefreshRacingLogout_NoLiveToken(t *testing.T) {
	t.Parallel()
	provider, memory := newSessionRefreshProvider(t, 15*time.Minute, 7*24*time.Hour)
	ctx := context.Background()

	value, _, err := provider.IssueSessionRefresh(ctx, loginSession())
	if err != nil {
		t.Fatalf("IssueSessionRefresh: %v", err)
	}
	presented, err := memory.GetTokenByValue(ctx, value)
	if err != nil {
		t.Fatalf("GetTokenByValue: %v", err)
	}

	racing := &logoutDuringRefreshStorage{
		MemoryStorage: memory,
		armed:         true,
		presented:     presented.JTI,
	}
	racing.logout = func(ctx context.Context) error {
		_, err := provider.RevokeSubjectCredentials(ctx, "acme", refreshUserID)
		return err
	}
	provider.tokenService.storage = racing

	tokens, err := provider.RefreshSession(ctx, SessionRefreshRequest{RefreshToken: value})
	if err != nil {
		t.Fatalf("RefreshSession: %v", err)
	}
	racing.mu.Lock()
	logoutErr, fired := racing.logoutErr, !racing.armed
	racing.mu.Unlock()
	if !fired {
		t.Fatal("control failed: the logout never ran during the renewal")
	}
	if logoutErr != nil {
		t.Fatalf("RevokeSubjectCredentials: %v", logoutErr)
	}
	if err := racing.releaseHeld(withTokenTenant(ctx, "acme")); err != nil {
		t.Fatalf("release the logout's held revoke: %v", err)
	}

	if _, err := provider.ValidateAccessToken(ctx, tokens.AccessToken); err == nil {
		t.Fatal("the access token a renewal minted during logout-all still validates")
	}
	if _, err := provider.RefreshSession(ctx, SessionRefreshRequest{RefreshToken: tokens.RefreshToken}); err == nil {
		t.Fatal("the refresh credential a renewal minted during logout-all still renews")
	}

	// A login after the logout is unaffected.
	fresh, _, err := provider.IssueSessionRefresh(ctx, loginSession())
	if err != nil {
		t.Fatalf("IssueSessionRefresh after logout: %v", err)
	}
	renewed, err := provider.RefreshSession(ctx, SessionRefreshRequest{RefreshToken: fresh})
	if err != nil {
		t.Fatalf("a login after the logout no longer renews: %v", err)
	}
	if _, err := provider.ValidateAccessToken(ctx, renewed.AccessToken); err != nil {
		t.Fatalf("a login after the logout no longer validates: %v", err)
	}
}
