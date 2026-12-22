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
)

// TestRevokeOwnerBearers_KeepsCurrentLoginRevokesOther logs in twice as the
// same principal and revokes every bearer except the first login's: the second
// login's bearer is rejected as revoked and the first one keeps working.
func TestRevokeOwnerBearers_KeepsCurrentLoginRevokesOther(t *testing.T) {
	provider := newSessionIDProvider(t)
	ctx := context.Background()

	bearer1, bearer2 := loginTwice(t, provider)
	sid1 := sessionIDOf(t, provider, bearer1)

	claims1, err := provider.ValidateAccessToken(ctx, bearer1)
	if err != nil {
		t.Fatalf("validate first bearer: %v", err)
	}
	stored, err := provider.tokenService.storage.GetToken(withTokenTenant(ctx, sessionIDTenant), claims1.JTI)
	if err != nil {
		t.Fatalf("read the first bearer's token record: %v", err)
	}
	if stored.SessionID != sid1 {
		t.Fatalf("stored access token sid = %q, want %q", stored.SessionID, sid1)
	}

	count, err := provider.RevokeOwnerBearers(ctx, sessionIDTenant, tokenOwner(stored), sid1)
	if err != nil {
		t.Fatalf("RevokeOwnerBearers: %v", err)
	}
	if count < 1 {
		t.Fatalf("revoked %d bearers, want at least 1", count)
	}

	var revoked *TokenRevokedError
	if _, err := provider.ValidateAccessToken(ctx, bearer2); !errors.As(err, &revoked) {
		t.Fatalf("second login's bearer: err = %v, want TokenRevokedError", err)
	}
	if _, err := provider.ValidateAccessToken(ctx, bearer1); err != nil {
		t.Fatalf("the kept login's bearer was rejected: %v", err)
	}
}

// TestRevokeOwnerBearers_EmptyKeepRevokesAll revokes every login bearer of
// the subject when no session is kept.
func TestRevokeOwnerBearers_EmptyKeepRevokesAll(t *testing.T) {
	provider := newSessionIDProvider(t)
	ctx := context.Background()

	bearer1, bearer2 := loginTwice(t, provider)
	claims1, err := provider.ValidateAccessToken(ctx, bearer1)
	if err != nil {
		t.Fatalf("validate first bearer: %v", err)
	}

	stored, err := provider.tokenService.storage.GetToken(withTokenTenant(ctx, sessionIDTenant), claims1.JTI)
	if err != nil {
		t.Fatalf("read the first bearer's token record: %v", err)
	}
	count, err := provider.RevokeOwnerBearers(ctx, sessionIDTenant, tokenOwner(stored), "")
	if err != nil {
		t.Fatalf("RevokeOwnerBearers: %v", err)
	}
	if count < 2 {
		t.Fatalf("revoked %d bearers, want at least 2", count)
	}
	for i, bearer := range []string{bearer1, bearer2} {
		var revoked *TokenRevokedError
		if _, err := provider.ValidateAccessToken(ctx, bearer); !errors.As(err, &revoked) {
			t.Fatalf("bearer %d: err = %v, want TokenRevokedError", i+1, err)
		}
	}
}

// TestRevokeOwnerBearers_RequiresSubjectAndTenant refuses a call that names
// no subject or no tenant.
func TestRevokeOwnerBearers_RequiresSubjectAndTenant(t *testing.T) {
	provider := newSessionIDProvider(t)
	ctx := context.Background()

	if _, err := provider.RevokeOwnerBearers(ctx, "", 7, ""); err == nil {
		t.Fatal("an empty tenant was accepted")
	}
	if _, err := provider.RevokeOwnerBearers(ctx, sessionIDTenant, 0, ""); err == nil {
		t.Fatal("an empty account was accepted")
	}
}

// TestRevokeOwnerBearers_LeavesAnotherAccountWithTheSameSubject: a token
// whose subject string equals the caller's but whose recorded owner is
// another account, or which has no owner at all, survives the caller's
// bearer pass (review finding 2).
func TestRevokeOwnerBearers_LeavesAnotherAccountWithTheSameSubject(t *testing.T) {
	provider := newSessionIDProvider(t)
	ctx := context.Background()

	bearer1, _ := loginTwice(t, provider)
	claims1, err := provider.ValidateAccessToken(ctx, bearer1)
	if err != nil {
		t.Fatalf("validate first bearer: %v", err)
	}
	tctx := withTokenTenant(ctx, sessionIDTenant)
	stored, err := provider.tokenService.storage.GetToken(tctx, claims1.JTI)
	if err != nil {
		t.Fatalf("read the first bearer's token record: %v", err)
	}
	owner := tokenOwner(stored)
	if owner == 0 {
		t.Fatal("the login bearer records no owner")
	}
	others := []*Token{
		{JTI: "same-subject-other-account", Subject: claims1.Subject, TenantID: sessionIDTenant, UserID: owner + 1, TokenType: TokenTypeAccess, Expires: stored.Expires},
		{JTI: "same-subject-no-owner", Subject: claims1.Subject, TenantID: sessionIDTenant, TokenType: TokenTypeAccess, Expires: stored.Expires},
	}
	for _, tok := range others {
		if err := provider.tokenService.storage.StoreToken(tctx, tok); err != nil {
			t.Fatalf("store %s: %v", tok.JTI, err)
		}
	}
	if _, err := provider.RevokeOwnerBearers(ctx, sessionIDTenant, owner, ""); err != nil {
		t.Fatalf("RevokeOwnerBearers: %v", err)
	}
	for _, tok := range others {
		got, err := provider.tokenService.storage.GetToken(tctx, tok.JTI)
		if err != nil {
			t.Fatalf("read %s: %v", tok.JTI, err)
		}
		if got.Revoked {
			t.Fatalf("%s was revoked by another account's bearer pass", tok.JTI)
		}
	}
}

// TestTokenOwner_LegacyRefreshWithoutSessionID: a refresh record written
// before Token.UserID existed whose frozen session names an account but no
// sid is still owned by that account, so owner-based revocation and the
// generation check reach it (review finding 11).
func TestTokenOwner_LegacyRefreshWithoutSessionID(t *testing.T) {
	legacy := &Token{JTI: "legacy-refresh", TokenType: TokenTypeRefresh, TenantID: "t1", Session: &TokenSessionContext{UserID: 42}}
	if got := tokenOwner(legacy); got != 42 {
		t.Fatalf("tokenOwner = %d, want 42", got)
	}
	if !tokenOwnedBy(legacy, "t1", 42) {
		t.Fatal("the legacy refresh record is not owned by its recorded account")
	}
	access := &Token{JTI: "legacy-access", TokenType: TokenTypeAccess, TenantID: "t1", Session: &TokenSessionContext{UserID: 42}}
	if got := tokenOwner(access); got != 0 {
		t.Fatalf("an access token without UserID got owner %d", got)
	}
}
