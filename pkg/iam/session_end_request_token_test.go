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

// failOneStepStorage fails one store step, the first one that matches, and
// works again after it.
type failOneStepStorage struct {
	*MemoryStorage
	mu      sync.Mutex
	fails   func(step, jti string) bool
	refresh bool
}

func (s *failOneStepStorage) failNow(step, jti string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.fails == nil || !s.fails(step, jti) {
		return false
	}
	s.fails = nil
	return true
}

func (s *failOneStepStorage) ListTokensByOwner(ctx context.Context, tenantID string, uid uint64) ([]*Token, error) {
	s.mu.Lock()
	step := "first listing"
	if s.refresh {
		step = "further listing"
	}
	s.mu.Unlock()
	if s.failNow(step, "") {
		return nil, errRevokeOnce
	}
	return s.MemoryStorage.ListTokensByOwner(ctx, tenantID, uid)
}

func (s *failOneStepStorage) RevokeToken(ctx context.Context, jti string) error {
	if s.failNow("revocation", jti) {
		return errRevokeOnce
	}
	return s.MemoryStorage.RevokeToken(ctx, jti)
}

func (s *failOneStepStorage) RevokeTokenIfLive(ctx context.Context, jti string) (bool, error) {
	if s.failNow("revocation", jti) {
		return false, errRevokeOnce
	}
	won, err := s.MemoryStorage.RevokeTokenIfLive(ctx, jti)
	s.mu.Lock()
	s.refresh = s.refresh || won
	s.mu.Unlock()
	return won, err
}

// threeAccessTokens is one login with a token to sign out, a token that
// authenticated the request, one more access token and a refresh token.
func threeAccessTokens(t *testing.T, provider *OIDCProvider) (target, request, other, refresh string) {
	t.Helper()
	other, refresh = endLogin(t, provider, "sid-a")
	renewed := make([]string, 2)
	for i := range renewed {
		tokens, err := provider.RefreshSession(context.Background(), SessionRefreshRequest{RefreshToken: refresh})
		if err != nil {
			t.Fatalf("RefreshSession: %v", err)
		}
		renewed[i], refresh = tokens.AccessToken, tokens.RefreshToken
	}
	return renewed[0], renewed[1], other, refresh
}

// The token that authenticated the request ends last, after the token it signs
// out. A sign-out that fails at any earlier step leaves both valid, and the same
// call then ends the whole login.
func TestEndBearerSession_FailedStepKeepsTheRequestToken(t *testing.T) {
	t.Parallel()
	for _, step := range []string{"first listing", "refresh token", "other access token", "further listing", "record", "token to sign out"} {
		t.Run(step, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			provider, memory := newSessionRefreshProvider(t, 15*time.Minute, 7*24*time.Hour)
			target, request, other, refresh := threeAccessTokens(t, provider)
			stored, err := memory.GetTokenByValue(ctx, refresh)
			if err != nil {
				t.Fatalf("GetTokenByValue: %v", err)
			}
			failing := map[string]string{
				"refresh token":      stored.JTI,
				"other access token": jtiOf(t, provider, other),
				"token to sign out":  jtiOf(t, provider, target),
			}[step]
			provider.tokenService.storage = &failOneStepStorage{MemoryStorage: memory, fails: func(at, jti string) bool {
				if failing != "" {
					return jti == failing
				}
				return at == step
			}}
			records := &failingDeleteRecords{fakeSessionRecords: newFakeSessionRecords(), failed: step != "record"}
			records.add("acme.sid-a", "acme", refreshUserID)
			ender := NewSessionEnder(provider, records)
			caller := acmeCaller
			caller.RequestToken = request

			if err := ender.EndBearerSession(ctx, caller, target); !errors.Is(err, errRevokeOnce) && !errors.Is(err, errDeleteOnce) {
				t.Fatalf("err = %v, want the failed step", err)
			}
			for what, token := range map[string]string{"to sign out": target, "of the request": request} {
				if _, err := provider.ValidateAccessToken(ctx, token); err != nil {
					t.Fatalf("the token %s no longer validates after the failed sign-out: %v", what, err)
				}
			}
			if err := ender.EndBearerSession(ctx, caller, target); err != nil {
				t.Fatalf("the repeated sign-out: %v", err)
			}
			requireEnded(t, provider, "the token signed out", target, refresh)
			requireEnded(t, provider, "the token of the request", request, "")
			requireEnded(t, provider, "the other access token", other, "")
			if records.has("acme.sid-a") {
				t.Error("the record of the session is still stored")
			}
		})
	}
}

// The token of the request decides an order and nothing else: one that is not
// of the session goes on, and one that does not validate is ignored.
func TestEndBearerSession_RequestTokenProvesNothing(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	provider, _ := newSessionRefreshProvider(t, 15*time.Minute, 7*24*time.Hour)
	otherAccess, otherRefresh := endLogin(t, provider, "sid-other")
	ender := NewSessionEnder(provider, newFakeSessionRecords())

	target, refresh := endLogin(t, provider, "sid-refused")
	var refused *SessionEndRefusedError
	stranger := SessionCaller{TenantID: "acme", UserID: refreshUserID + 1, RequestToken: target}
	if err := ender.EndBearerSession(ctx, stranger, target); !errors.As(err, &refused) {
		t.Fatalf("err = %v, want SessionEndRefusedError", err)
	}
	requireLive(t, provider, "after the refusal", target, refresh)

	for name, request := range map[string]string{"another login": otherAccess, "no token": "not-a-token", "the same token": ""} {
		target, refresh := endLogin(t, provider, "sid-"+name)
		caller := acmeCaller
		if caller.RequestToken = request; request == "" {
			caller.RequestToken = target
		}
		if err := ender.EndBearerSession(ctx, caller, target); err != nil {
			t.Fatalf("%s: EndBearerSession: %v", name, err)
		}
		requireEnded(t, provider, name, target, refresh)
	}
	requireLive(t, provider, "the login of the request", otherAccess, otherRefresh)
}
