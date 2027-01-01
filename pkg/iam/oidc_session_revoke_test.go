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

// TestSessionEnder_RequiresTenantAndAccount refuses an ending call that names
// no tenant or no account, before any token or record is touched.
func TestSessionEnder_RequiresTenantAndAccount(t *testing.T) {
	provider := newSessionIDProvider(t)
	ctx := context.Background()
	ender := NewSessionEnder(provider, newFakeSessionRecords())

	calls := map[string]func(tenantID string, uid uint64) error{
		"EndSession": func(tenantID string, uid uint64) error {
			return ender.EndSession(ctx, tenantID, uid, "sid-a")
		},
		"EndUserSessions": func(tenantID string, uid uint64) error {
			_, err := ender.EndUserSessions(ctx, tenantID, uid)
			return err
		},
		"EndOtherSessions": func(tenantID string, uid uint64) error {
			_, err := ender.EndOtherSessions(ctx, tenantID, uid, "sid-a")
			return err
		},
	}
	for name, call := range calls {
		var input *SessionEndInputError
		if err := call("", 7); !errors.As(err, &input) {
			t.Fatalf("%s: an empty tenant: err = %v, want SessionEndInputError", name, err)
		}
		if err := call(sessionIDTenant, 0); !errors.As(err, &input) {
			t.Fatalf("%s: an empty account: err = %v, want SessionEndInputError", name, err)
		}
	}
}

// TestSessionEnder_LeavesAnotherAccountWithTheSameSubject: a token whose
// subject string equals the caller's but whose recorded owner is another
// account, or which has no owner at all, survives the ending of every
// session and of every other session of the caller (review finding 2).
func TestSessionEnder_LeavesAnotherAccountWithTheSameSubject(t *testing.T) {
	provider := newSessionIDProvider(t)
	ctx := context.Background()

	bearer1, _ := loginTwice(t, provider)
	sid1 := sessionIDOf(t, provider, bearer1)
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
	ender := NewSessionEnder(provider, newFakeSessionRecords())
	if _, err := ender.EndOtherSessions(ctx, sessionIDTenant, owner, sid1); err != nil {
		t.Fatalf("EndOtherSessions: %v", err)
	}
	if _, err := ender.EndUserSessions(ctx, sessionIDTenant, owner); err != nil {
		t.Fatalf("EndUserSessions: %v", err)
	}
	for _, tok := range others {
		got, err := provider.tokenService.storage.GetToken(tctx, tok.JTI)
		if err != nil {
			t.Fatalf("read %s: %v", tok.JTI, err)
		}
		if got.Revoked {
			t.Fatalf("%s was revoked by another account's session ending", tok.JTI)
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
