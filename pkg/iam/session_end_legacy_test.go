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
	"encoding/base64"
	"errors"
	"strings"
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

// legacyLogin is a login from before refresh records carried a session id,
// with one way to renew it.
type legacyLogin struct {
	provider *OIDCProvider
	storage  *MemoryStorage
	root     *Token
	value    string
	renew    func(refresh string) (access, next string, err error)
}

// forEachLegacyLogin runs fn for a login renewed with RefreshSession and for
// one renewed with the OAuth refresh grant.
func forEachLegacyLogin(t *testing.T, fn func(t *testing.T, login *legacyLogin)) {
	t.Helper()
	logins := map[string]func(t *testing.T) *legacyLogin{
		"session": func(t *testing.T) *legacyLogin {
			provider, storage := newSessionRefreshProvider(t, 15*time.Minute, 7*24*time.Hour)
			value, _, err := provider.IssueSessionRefresh(context.Background(), loginSession())
			if err != nil {
				t.Fatalf("IssueSessionRefresh: %v", err)
			}
			return &legacyLogin{provider: provider, storage: storage, value: value, renew: func(refresh string) (string, string, error) {
				return renewSession(provider, refresh)
			}}
		},
		"oauth": func(t *testing.T) *legacyLogin {
			provider, storage, clientID, clientSecret, value := refreshScopeFixture(t)
			return &legacyLogin{provider: provider, storage: storage, value: value, renew: func(refresh string) (string, string, error) {
				tokens, err := provider.handleRefreshTokenGrant(context.Background(), &TokenRequest{
					GrantType:    GrantTypeRefreshToken,
					ClientID:     clientID,
					ClientSecret: clientSecret,
					RefreshToken: refresh,
				})
				if err != nil {
					return "", "", err
				}
				return tokens.AccessToken, tokens.RefreshToken, nil
			}}
		},
	}
	for name, newLogin := range logins {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			login := newLogin(t)
			root, err := login.storage.GetTokenByValue(context.Background(), login.value)
			if err != nil {
				t.Fatalf("GetTokenByValue: %v", err)
			}
			if sid := tokenSessionID(root); sid != "" {
				t.Fatalf("the login's refresh record carries session id %q, want none", sid)
			}
			login.root = root
			fn(t, login)
		})
	}
}

func renewSession(p *OIDCProvider, refresh string) (string, string, error) {
	tokens, err := p.RefreshSession(context.Background(), SessionRefreshRequest{RefreshToken: refresh})
	if err != nil {
		return "", "", err
	}
	return tokens.AccessToken, tokens.RefreshToken, nil
}

// renewTimes renews the login n times and returns every access token and the
// last refresh token.
func (l *legacyLogin) renewTimes(t *testing.T, n int) ([]string, string) {
	t.Helper()
	refresh := l.value
	accesses := make([]string, 0, n)
	for i := range n {
		access, next, err := l.renew(refresh)
		if err != nil {
			t.Fatalf("renewal %d: %v", i+1, err)
		}
		accesses = append(accesses, access)
		refresh = next
	}
	return accesses, refresh
}

// otherLogin logs the same account in again, with a session id.
func (l *legacyLogin) otherLogin(t *testing.T, sid string) (string, string) {
	t.Helper()
	opts := SessionRefreshOptions{Subject: l.root.Subject, TenantID: l.root.TenantID, Scopes: l.root.Scopes, Session: *l.root.Session}
	opts.Session.SessionID = sid
	value, _, err := l.provider.IssueSessionRefresh(context.Background(), opts)
	if err != nil {
		t.Fatalf("IssueSessionRefresh: %v", err)
	}
	access, refresh, err := renewSession(l.provider, value)
	if err != nil {
		t.Fatalf("RefreshSession: %v", err)
	}
	return access, refresh
}

func (l *legacyLogin) requireAccess(t *testing.T, what, access string, want bool) {
	t.Helper()
	_, err := l.provider.ValidateAccessToken(context.Background(), access)
	if live := err == nil; live != want {
		t.Errorf("%s: access token live = %v, want %v (%v)", what, live, want, err)
	}
}

func (l *legacyLogin) requireRenews(t *testing.T, what, refresh string, want bool) {
	t.Helper()
	_, _, err := l.renew(refresh)
	if live := err == nil; live != want {
		t.Errorf("%s: refresh token live = %v, want %v (%v)", what, live, want, err)
	}
}

func (l *legacyLogin) ender() *SessionEnder {
	return NewSessionEnder(l.provider, newFakeSessionRecords())
}

// forEachRenewalChoice runs fn after one renewal and after two, naming the
// session by the first and by the latest access token.
func forEachRenewalChoice(t *testing.T, fn func(t *testing.T, login *legacyLogin, renewals, pick int)) {
	t.Helper()
	for _, tc := range []struct {
		name           string
		renewals, pick int
	}{
		{"one renewal", 1, 0},
		{"two renewals, the first id", 2, 0},
		{"two renewals, the latest id", 2, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			forEachLegacyLogin(t, func(t *testing.T, login *legacyLogin) { fn(t, login, tc.renewals, tc.pick) })
		})
	}
}

func TestEndSession_LegacyRenewalChainEnds(t *testing.T) {
	t.Parallel()
	forEachRenewalChoice(t, func(t *testing.T, login *legacyLogin, renewals, pick int) {
		accesses, refresh := login.renewTimes(t, renewals)
		otherAccess, otherRefresh := login.otherLogin(t, "sid-b")

		sid := sessionIDOf(t, login.provider, accesses[pick])
		if err := login.ender().EndSession(context.Background(), login.root.TenantID, tokenOwner(login.root), sid); err != nil {
			t.Fatalf("EndSession: %v", err)
		}
		for _, access := range accesses {
			login.requireAccess(t, "the ended login", access, false)
		}
		login.requireRenews(t, "the ended login", refresh, false)
		requireLive(t, login.provider, "another login of the account", otherAccess, otherRefresh)
	})
}

func TestEndOtherSessions_KeepsLegacyRenewalChain(t *testing.T) {
	t.Parallel()
	forEachRenewalChoice(t, func(t *testing.T, login *legacyLogin, renewals, pick int) {
		accesses, refresh := login.renewTimes(t, renewals)
		otherAccess, otherRefresh := login.otherLogin(t, "sid-b")

		sid := sessionIDOf(t, login.provider, accesses[pick])
		if _, err := login.ender().EndOtherSessions(context.Background(), login.root.TenantID, tokenOwner(login.root), sid); err != nil {
			t.Fatalf("EndOtherSessions: %v", err)
		}
		for _, access := range accesses {
			login.requireAccess(t, "the kept login", access, true)
		}
		login.requireRenews(t, "the kept login", refresh, true)
		requireEnded(t, login.provider, "another login of the account", otherAccess, otherRefresh)
	})
}

// TestLegacyRenewalChain_IsNotShown: the renewals of a login without a
// session id stay unlinked for whoever reads the tokens. Only the stored
// records name the chain.
func TestLegacyRenewalChain_IsNotShown(t *testing.T) {
	t.Parallel()
	forEachLegacyLogin(t, func(t *testing.T, login *legacyLogin) {
		accesses, refresh := login.renewTimes(t, 2)
		if first, second := sessionIDOf(t, login.provider, accesses[0]), sessionIDOf(t, login.provider, accesses[1]); first == second {
			t.Errorf("both renewals show session id %q, want a new one each", first)
		}
		for i, access := range accesses {
			parts := strings.Split(access, ".")
			if len(parts) != 3 {
				t.Fatalf("access token %d has %d parts, want 3", i+1, len(parts))
			}
			payload, err := base64.RawURLEncoding.DecodeString(parts[1])
			if err != nil {
				t.Fatalf("decode access token %d: %v", i+1, err)
			}
			if strings.Contains(string(payload), login.root.JTI) || strings.Contains(string(payload), "chain") {
				t.Errorf("access token %d shows the chain: %s", i+1, payload)
			}
		}
		successor, err := login.storage.GetTokenByValue(context.Background(), refresh)
		if err != nil {
			t.Fatalf("GetTokenByValue: %v", err)
		}
		if successor.RenewalChain != login.root.JTI {
			t.Errorf("the successor's chain = %q, want the first refresh token's %q", successor.RenewalChain, login.root.JTI)
		}
		if sid := tokenSessionID(successor); sid != "" {
			t.Errorf("the successor carries session id %q, want none", sid)
		}
	})
}

// forgetChains rewrites the account's token records as a writer from before
// the chain was stored left them.
func (l *legacyLogin) forgetChains(t *testing.T) {
	t.Helper()
	ctx := withTokenTenant(context.Background(), l.root.TenantID)
	tokens, err := l.storage.ListTokensByOwner(ctx, l.root.TenantID, tokenOwner(l.root))
	if err != nil {
		t.Fatalf("ListTokensByOwner: %v", err)
	}
	for _, token := range tokens {
		old := *token
		old.RenewalChain = ""
		if err := l.storage.StoreToken(ctx, &old); err != nil {
			t.Fatalf("StoreToken: %v", err)
		}
	}
}

// TestEndSession_AmbiguousLegacyLoginRefused: an access token renewed before
// the chain was stored does not say which refresh token renews it. Ending it
// alone would report a session ended that still renews, so nothing changes.
func TestEndSession_AmbiguousLegacyLoginRefused(t *testing.T) {
	t.Parallel()
	forEachLegacyLogin(t, func(t *testing.T, login *legacyLogin) {
		ctx := context.Background()
		tenant, uid := login.root.TenantID, tokenOwner(login.root)
		accesses, refresh := login.renewTimes(t, 1)
		login.forgetChains(t)
		otherAccess, otherRefresh := login.otherLogin(t, "sid-b")
		sid := sessionIDOf(t, login.provider, accesses[0])

		var ambiguous *SessionEndAmbiguousError
		if err := login.ender().EndSession(ctx, tenant, uid, sid); !errors.As(err, &ambiguous) || ambiguous.SessionID != sid {
			t.Errorf("EndSession: err = %v, want SessionEndAmbiguousError for %s", err, sid)
		}
		ambiguous = nil
		if count, err := login.ender().EndOtherSessions(ctx, tenant, uid, sid); !errors.As(err, &ambiguous) || count != 0 {
			t.Errorf("EndOtherSessions = %d, %v, want 0 and SessionEndAmbiguousError", count, err)
		}
		login.requireAccess(t, "after the refusals", accesses[0], true)
		login.requireAccess(t, "after the refusals, the other login", otherAccess, true)

		// The other login has its own session id, so it can still be ended.
		if err := login.ender().EndSession(ctx, tenant, uid, "sid-b"); err != nil {
			t.Fatalf("EndSession of the other login: %v", err)
		}
		requireEnded(t, login.provider, "the other login", otherAccess, otherRefresh)

		// Ending every session is what the error advises.
		if _, err := login.ender().EndUserSessions(ctx, tenant, uid); err != nil {
			t.Fatalf("EndUserSessions: %v", err)
		}
		login.requireAccess(t, "after EndUserSessions", accesses[0], false)
		login.requireRenews(t, "after EndUserSessions", refresh, false)
	})
}

// TestEndSession_AmbiguousRefusalRevokesNothing: the refused calls leave the
// refresh token of the unlinked login renewing.
func TestEndSession_AmbiguousRefusalRevokesNothing(t *testing.T) {
	t.Parallel()
	forEachLegacyLogin(t, func(t *testing.T, login *legacyLogin) {
		ctx := context.Background()
		tenant, uid := login.root.TenantID, tokenOwner(login.root)
		accesses, refresh := login.renewTimes(t, 1)
		login.forgetChains(t)
		sid := sessionIDOf(t, login.provider, accesses[0])
		if err := login.ender().EndSession(ctx, tenant, uid, sid); err == nil {
			t.Error("EndSession succeeded, want a refusal")
		}
		if _, err := login.ender().EndOtherSessions(ctx, tenant, uid, sid); err == nil {
			t.Error("EndOtherSessions succeeded, want a refusal")
		}
		login.requireAccess(t, "after the refusals", accesses[0], true)
		login.requireRenews(t, "after the refusals", refresh, true)
	})
}

// TestEndSession_SpentLegacyLoginIsNotAmbiguous: a refresh token that no
// longer renews cannot keep the session alive, so it does not block.
func TestEndSession_SpentLegacyLoginIsNotAmbiguous(t *testing.T) {
	t.Parallel()
	for name, spend := range map[string]func(token *Token){
		"revoked": func(token *Token) { token.Revoked = true },
		"expired": func(token *Token) { token.Expires = time.Now().Add(-time.Minute) },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			forEachLegacyLogin(t, func(t *testing.T, login *legacyLogin) {
				ctx := withTokenTenant(context.Background(), login.root.TenantID)
				accesses, refresh := login.renewTimes(t, 1)
				login.forgetChains(t)
				stored, err := login.storage.GetTokenByValue(ctx, refresh)
				if err != nil {
					t.Fatalf("GetTokenByValue: %v", err)
				}
				spent := *stored
				spend(&spent)
				if err := login.storage.StoreToken(ctx, &spent); err != nil {
					t.Fatalf("StoreToken: %v", err)
				}
				sid := sessionIDOf(t, login.provider, accesses[0])
				if err := login.ender().EndSession(ctx, login.root.TenantID, tokenOwner(login.root), sid); err != nil {
					t.Fatalf("EndSession: %v", err)
				}
				login.requireAccess(t, "the ended login", accesses[0], false)
			})
		})
	}
}
