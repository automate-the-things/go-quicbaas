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
	"testing"
	"time"
)

// A refresh token written before Token.UserID existed names its account only
// in the login session it renews. Logging the account out everywhere still
// ends it: redeeming it afterwards fails.
func TestLogout_RevokesPreOwnerRefreshToken(t *testing.T) {
	ctx := context.Background()
	provider, storage := newSessionRefreshProvider(t, 15*time.Minute, 24*time.Hour)

	opts := loginSession()
	opts.Session.SessionID = "login-sid-1"
	refresh, _, err := provider.IssueSessionRefresh(ctx, opts)
	if err != nil {
		t.Fatalf("IssueSessionRefresh: %v", err)
	}
	record, err := storage.GetTokenByValue(withTokenTenant(ctx, "acme"), refresh)
	if err != nil {
		t.Fatalf("GetTokenByValue: %v", err)
	}

	// Rewind the stored record to the form it had before the owner field.
	storage.mu.Lock()
	stripped := 0
	for _, tok := range storage.tokens {
		if tok.JTI == record.JTI {
			tok.UserID = 0
			stripped++
		}
	}
	storage.mu.Unlock()
	if stripped == 0 {
		t.Fatal("fixture: the stored refresh record was not found")
	}

	if _, err := provider.RevokeSubjectCredentials(ctx, "acme", refreshUserID); err != nil {
		t.Fatalf("RevokeSubjectCredentials: %v", err)
	}
	if _, err := provider.RefreshSession(ctx, SessionRefreshRequest{RefreshToken: refresh}); err == nil {
		t.Fatal("a refresh token without a recorded owner still redeems after logout")
	}
}

// A pre-owner refresh record that is written again gets its owner recorded.
func TestStoreToken_FillsInPreOwnerRefreshOwner(t *testing.T) {
	ctx := withTokenTenant(context.Background(), "acme")
	s := NewBackendStorage(newMockKVStore())
	legacy := &Token{
		JTI:       "pre-owner",
		TenantID:  "acme",
		TokenType: TokenTypeRefresh,
		Expires:   time.Now().Add(time.Hour),
		Session:   &TokenSessionContext{SessionID: "login-sid-1", UserID: refreshUserID},
	}
	if err := s.StoreToken(ctx, legacy); err != nil {
		t.Fatalf("StoreToken: %v", err)
	}
	got, err := s.GetToken(ctx, legacy.JTI)
	if err != nil {
		t.Fatalf("GetToken: %v", err)
	}
	if got.UserID != refreshUserID {
		t.Fatalf("stored owner = %d, want %d", got.UserID, refreshUserID)
	}
}
