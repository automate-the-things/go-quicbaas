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
	"sync"
	"testing"
	"time"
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

// forEachSessionStore runs fn over a session manager with an idle timeout, on
// the in-memory and on the key-value session store.
func forEachSessionStore(t *testing.T, fn func(t *testing.T, storage SessionExtStorage, manager *DefaultSessionManager)) {
	t.Helper()
	stores := map[string]func() SessionExtStorage{
		"memory": func() SessionExtStorage { return NewMemorySessionExtStorage() },
		"backend": func() SessionExtStorage {
			kv := newRoutingTestKV()
			kv.barrierTenant("acme")
			return NewBackendSessionExtStorage(kv, nil)
		},
	}
	for name, newStore := range stores {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			storage := newStore()
			manager, err := NewSessionManager(WithSessionStorage(storage), WithSessionPolicy(&SessionPolicy{
				IdleTimeout:     10 * time.Minute,
				AbsoluteTimeout: 24 * time.Hour,
			}))
			if err != nil {
				t.Fatalf("NewSessionManager: %v", err)
			}
			fn(t, storage, manager)
		})
	}
}

// storeSession stores a session record that was last active at lastActive and
// expires at expires.
func storeSession(t *testing.T, storage SessionExtStorage, id string, uid uint64, lastActive, expires time.Time) {
	t.Helper()
	if err := storage.Create(context.Background(), &SessionExt{
		ID:         id,
		TenantID:   "acme",
		UserID:     uid,
		TokenHash:  "hash-of-" + id,
		Created:    lastActive,
		LastActive: lastActive,
		ExpiresAt:  expires,
	}); err != nil {
		t.Fatalf("store session %s: %v", id, err)
	}
}

func requireStored(t *testing.T, storage SessionExtStorage, id string, want bool) {
	t.Helper()
	_, err := storage.Get(context.Background(), id)
	if err != nil && !errors.Is(err, ErrSessionNotFound) {
		t.Fatalf("read session %s: %v", id, err)
	}
	if stored := err == nil; stored != want {
		t.Fatalf("session %s: stored = %v, want %v", id, stored, want)
	}
}

func TestEndUserSessions_EndsIdleAndExpiredRecords(t *testing.T) {
	t.Parallel()
	forEachSessionStore(t, func(t *testing.T, storage SessionExtStorage, manager *DefaultSessionManager) {
		provider, _ := newSessionRefreshProvider(t, 15*time.Minute, 7*24*time.Hour)
		now := time.Now()
		storeSession(t, storage, "acme.sid-active", refreshUserID, now, now.Add(time.Hour))
		storeSession(t, storage, "acme.sid-idle", refreshUserID, now.Add(-time.Hour), now.Add(time.Hour))
		storeSession(t, storage, "acme.sid-expired", refreshUserID, now.Add(-2*time.Hour), now.Add(-time.Hour))
		storeSession(t, storage, "acme.sid-other", refreshUserID+1, now, now.Add(time.Hour))

		count, err := NewSessionEnder(provider, SessionManagerRecords(manager)).EndUserSessions(context.Background(), "acme", refreshUserID)
		if err != nil {
			t.Fatalf("EndUserSessions: %v", err)
		}
		if count != 3 {
			t.Errorf("ended %d records, want 3", count)
		}
		requireStored(t, storage, "acme.sid-active", false)
		requireStored(t, storage, "acme.sid-idle", false)
		requireStored(t, storage, "acme.sid-expired", false)
		requireStored(t, storage, "acme.sid-other", true)
	})
}

func TestEndSession_ExpiredRecordOfAnotherAccountStays(t *testing.T) {
	t.Parallel()
	forEachSessionStore(t, func(t *testing.T, storage SessionExtStorage, manager *DefaultSessionManager) {
		provider, _ := newSessionRefreshProvider(t, 15*time.Minute, 7*24*time.Hour)
		now := time.Now()
		storeSession(t, storage, "acme.sid-other", refreshUserID+1, now.Add(-2*time.Hour), now.Add(-time.Hour))
		ender := NewSessionEnder(provider, SessionManagerRecords(manager))

		var refused *SessionEndRefusedError
		if err := ender.EndSession(context.Background(), "acme", refreshUserID, "sid-other"); !errors.As(err, &refused) {
			t.Errorf("EndSession: err = %v, want SessionEndRefusedError", err)
		}
		if _, err := ender.EndOtherSessions(context.Background(), "acme", refreshUserID, "sid-other"); !errors.As(err, &refused) {
			t.Errorf("EndOtherSessions: err = %v, want SessionEndRefusedError", err)
		}
		requireStored(t, storage, "acme.sid-other", true)
	})
}

func TestEndSession_OwnExpiredSessionEnds(t *testing.T) {
	t.Parallel()
	forEachSessionStore(t, func(t *testing.T, storage SessionExtStorage, manager *DefaultSessionManager) {
		provider, _ := newSessionRefreshProvider(t, 15*time.Minute, 7*24*time.Hour)
		now := time.Now()
		storeSession(t, storage, "acme.sid-expired", refreshUserID, now.Add(-2*time.Hour), now.Add(-time.Hour))
		ender := NewSessionEnder(provider, SessionManagerRecords(manager))
		if err := ender.EndSession(context.Background(), "acme", refreshUserID, "sid-expired"); err != nil {
			t.Fatalf("EndSession of the caller's own expired session: %v", err)
		}
		requireStored(t, storage, "acme.sid-expired", false)
	})
}

// TestEndSession_TenantPrefixAloneRefused: an id that is only the tenant
// prefix names no session. It must not select the tokens that carry no
// session id.
func TestEndSession_TenantPrefixAloneRefused(t *testing.T) {
	t.Parallel()
	provider, _ := newSessionRefreshProvider(t, 15*time.Minute, 7*24*time.Hour)
	ender := NewSessionEnder(provider, newFakeSessionRecords())
	ctx := context.Background()
	nameless, _, err := provider.IssueSessionRefresh(ctx, loginSession())
	if err != nil {
		t.Fatalf("IssueSessionRefresh: %v", err)
	}
	access, refresh := endLogin(t, provider, "sid-a")

	var input *SessionEndInputError
	if err := ender.EndSession(ctx, "acme", refreshUserID, "acme."); !errors.As(err, &input) || input.Field != "session_id" {
		t.Errorf("EndSession: err = %v, want SessionEndInputError for session_id", err)
	}
	input = nil
	if _, err := ender.EndOtherSessions(ctx, "acme", refreshUserID, "acme."); !errors.As(err, &input) || input.Field != "keep_session_id" {
		t.Errorf("EndOtherSessions: err = %v, want SessionEndInputError for keep_session_id", err)
	}
	requireLive(t, provider, "a refused call", access, refresh)
	if _, err := provider.RefreshSession(ctx, SessionRefreshRequest{RefreshToken: nameless}); err != nil {
		t.Errorf("a refused call ended a token without a session id: %v", err)
	}
}
