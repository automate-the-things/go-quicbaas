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
	"strconv"
	"testing"
	"time"
)

// TestRevokeSubjectCredentials_EndsBearerAndRefresh proves that after the
// account's credentials are revoked, its access token no longer validates and
// its refresh credential no longer redeems.
func TestRevokeSubjectCredentials_EndsBearerAndRefresh(t *testing.T) {
	ctx := context.Background()
	provider, _ := newSessionRefreshProvider(t, 15*time.Minute, 24*time.Hour)

	access, _, err := provider.IssueSessionToken(ctx, SessionIdentity{
		Subject:    "user-42",
		TenantID:   "acme",
		Roles:      []string{"admin"},
		UserID:     refreshUserID,
		AuthMethod: "fido2",
	})
	if err != nil {
		t.Fatalf("IssueSessionToken: %v", err)
	}
	refresh, _, err := provider.IssueSessionRefresh(ctx, loginSession())
	if err != nil {
		t.Fatalf("IssueSessionRefresh: %v", err)
	}
	if _, err := provider.ValidateAccessToken(ctx, access); err != nil {
		t.Fatalf("access token does not validate before logout: %v", err)
	}

	n, err := provider.RevokeSubjectCredentials(ctx, "acme", refreshUserID)
	if err != nil {
		t.Fatalf("RevokeSubjectCredentials: %v", err)
	}
	if n < 2 {
		t.Fatalf("revoked %d tokens, want at least the access and refresh token", n)
	}

	if _, err := provider.ValidateAccessToken(ctx, access); err == nil {
		t.Fatal("access token still validates after the account's credentials were revoked")
	}
	if _, err := provider.RefreshSession(ctx, SessionRefreshRequest{RefreshToken: refresh}); err == nil {
		t.Fatal("refresh credential still redeems after the account's credentials were revoked")
	}
}

// TestRevokeSubjectCredentials_AcrossLoginMethods proves logout-all ends the
// account's credentials whatever subject each login method put on them: a
// hardware login's bearer (sub = decimal uid) is revoked with the session
// login's (sub = ceremony subject), and so is a refresh credential stored
// before Token.UserID existed, whose owner is only in its frozen session.
func TestRevokeSubjectCredentials_AcrossLoginMethods(t *testing.T) {
	ctx := context.Background()
	provider, storage := newSessionRefreshProvider(t, 15*time.Minute, 24*time.Hour)

	// A session login: sub is the ceremony subject.
	sessionBearer, _, err := provider.IssueSessionToken(ctx, SessionIdentity{
		Subject:    "user-42",
		TenantID:   "acme",
		UserID:     refreshUserID,
		AuthMethod: "fido2",
	})
	if err != nil {
		t.Fatalf("IssueSessionToken: %v", err)
	}
	// A hardware login: sub is the decimal uid, as IssueHardwareTokens sets it.
	now := time.Now()
	hardwareBearer, err := provider.tokenService.GenerateAccessToken(ctx, &Claims{
		Issuer:    provider.config.Issuer,
		Subject:   strconv.FormatUint(refreshUserID, 10),
		Audience:  []string{provider.config.Issuer},
		ExpiresAt: NewUnixTime(now.Add(time.Hour)),
		IssuedAt:  NewUnixTime(now),
		NotBefore: NewUnixTime(now),
		JTI:       "hardware-login-bearer",
		TenantID:  "acme",
		UserID:    refreshUserID,
	})
	if err != nil {
		t.Fatalf("GenerateAccessToken: %v", err)
	}
	// A refresh credential with no Token.UserID and no sid: its owner sits
	// only in the frozen session, which renewal accepts, so logout-all must
	// revoke it too (review finding 11).
	legacy := &Token{
		JTI:       "legacy-refresh",
		Subject:   strconv.FormatUint(refreshUserID, 10),
		TenantID:  "acme",
		Issued:    now,
		Expires:   now.Add(time.Hour),
		TokenType: TokenTypeRefresh,
		Session:   &TokenSessionContext{UserID: refreshUserID},
	}
	if err := storage.StoreToken(withTokenTenant(ctx, "acme"), legacy); err != nil {
		t.Fatalf("StoreToken: %v", err)
	}

	if _, err := provider.RevokeSubjectCredentials(ctx, "acme", refreshUserID); err != nil {
		t.Fatalf("RevokeSubjectCredentials: %v", err)
	}

	for name, bearer := range map[string]string{"session": sessionBearer, "hardware": hardwareBearer} {
		if _, err := provider.ValidateAccessToken(ctx, bearer); err == nil {
			t.Fatalf("%s-login bearer still validates after logout-all", name)
		}
	}
	revoked, err := storage.IsTokenRevoked(withTokenTenant(ctx, "acme"), legacy.JTI)
	if err != nil {
		t.Fatalf("IsTokenRevoked: %v", err)
	}
	if !revoked {
		t.Fatal("a legacy refresh credential owned through its frozen session survived logout-all")
	}
}

// TestRevokeSubjectCredentials_SparesServiceAccountAndOtherAccount pins that
// one account's logout-all never revokes a service-account token of the
// tenant (it records no user) nor another account's token.
func TestRevokeSubjectCredentials_SparesServiceAccountAndOtherAccount(t *testing.T) {
	ctx := context.Background()
	provider, storage := newSessionRefreshProvider(t, 15*time.Minute, 24*time.Hour)

	ownerBearer, _, err := provider.IssueSessionToken(ctx, SessionIdentity{
		Subject: "user-42", TenantID: "acme", UserID: refreshUserID, AuthMethod: "fido2",
	})
	if err != nil {
		t.Fatalf("IssueSessionToken owner: %v", err)
	}
	now := time.Now()
	other := &Token{
		JTI: "other-account-token", Subject: "user-43", TenantID: "acme", UserID: refreshUserID + 1,
		Scopes: []string{"openid"}, Issued: now, Expires: now.Add(time.Hour), TokenType: TokenTypeAccess,
	}
	if err := storage.StoreToken(withTokenTenant(ctx, "acme"), other); err != nil {
		t.Fatalf("StoreToken other: %v", err)
	}
	svc, err := provider.tokenService.IssueServiceAccountTokens(ctx, ServiceAccountTokenOptions{
		ClientID:           "svc-client",
		TenantID:           "acme",
		Scope:              "openid",
		CertThumbprintS256: "dGh1bWJwcmludA",
		AttestMethod:       "manual",
		AMR:                []string{"mtls"},
	})
	if err != nil {
		t.Fatalf("IssueServiceAccountTokens: %v", err)
	}
	jtis := map[string]string{"other": other.JTI}
	for name, bearer := range map[string]string{"owner": ownerBearer, "service-account": svc.AccessToken} {
		claims, err := provider.ValidateAccessToken(ctx, bearer)
		if err != nil {
			t.Fatalf("%s bearer does not validate before logout-all: %v", name, err)
		}
		jtis[name] = claims.JTI
	}

	if _, err := provider.RevokeSubjectCredentials(ctx, "acme", refreshUserID); err != nil {
		t.Fatalf("RevokeSubjectCredentials: %v", err)
	}

	for name, want := range map[string]bool{"owner": true, "other": false, "service-account": false} {
		revoked, err := storage.IsTokenRevoked(withTokenTenant(ctx, "acme"), jtis[name])
		if err != nil {
			t.Fatalf("IsTokenRevoked %s: %v", name, err)
		}
		if revoked != want {
			t.Fatalf("%s token revoked=%v after the owner's logout-all, want %v", name, revoked, want)
		}
	}
	if _, err := provider.ValidateAccessToken(ctx, svc.AccessToken); err != nil {
		t.Fatalf("service-account bearer no longer validates after an account's logout-all: %v", err)
	}
}

// TestRevokeSubjectCredentials_LeavesOtherTenantAndAccount proves revocation
// ends only the named account's tokens in the named tenant, and never another
// account's token whose subject string happens to match.
func TestRevokeSubjectCredentials_LeavesOtherTenantAndAccount(t *testing.T) {
	ctx := context.Background()
	provider, storage := newSessionRefreshProvider(t, 15*time.Minute, 24*time.Hour)

	if _, _, err := provider.IssueSessionRefresh(ctx, loginSession()); err != nil {
		t.Fatalf("IssueSessionRefresh: %v", err)
	}

	now := time.Now()
	otherTenant := &Token{
		JTI:       "other-tenant-token",
		Subject:   "user-42",
		TenantID:  "other",
		UserID:    refreshUserID,
		Scopes:    []string{"openid"},
		Issued:    now,
		Expires:   now.Add(time.Hour),
		TokenType: TokenTypeAccess,
	}
	otherAccount := &Token{
		JTI:       "other-account-token",
		Subject:   "user-43",
		TenantID:  "acme",
		UserID:    refreshUserID + 1,
		Scopes:    []string{"openid"},
		Issued:    now,
		Expires:   now.Add(time.Hour),
		TokenType: TokenTypeAccess,
	}
	// Another account whose subject string collides with this account's
	// decimal uid (a numeric username).
	collidingSubject := &Token{
		JTI:       "colliding-subject-token",
		Subject:   strconv.FormatUint(refreshUserID, 10),
		TenantID:  "acme",
		UserID:    refreshUserID + 2,
		Scopes:    []string{"openid"},
		Issued:    now,
		Expires:   now.Add(time.Hour),
		TokenType: TokenTypeAccess,
	}
	others := []*Token{otherTenant, otherAccount, collidingSubject}
	for _, tok := range others {
		if err := storage.StoreToken(withTokenTenant(ctx, tok.TenantID), tok); err != nil {
			t.Fatalf("StoreToken %s: %v", tok.JTI, err)
		}
	}

	if _, err := provider.RevokeSubjectCredentials(ctx, "acme", refreshUserID); err != nil {
		t.Fatalf("RevokeSubjectCredentials: %v", err)
	}

	for _, tok := range others {
		revoked, err := storage.IsTokenRevoked(withTokenTenant(ctx, tok.TenantID), tok.JTI)
		if err != nil {
			t.Fatalf("IsTokenRevoked %s: %v", tok.JTI, err)
		}
		if revoked {
			t.Fatalf("token %s (subject %s, tenant %s, uid %d) was revoked", tok.JTI, tok.Subject, tok.TenantID, tok.UserID)
		}
	}
}

// failingRevokeStorage is a token storage whose RevokeToken always fails.
type failingRevokeStorage struct {
	*MemoryStorage
}

var errRevokeInjected = errors.New("injected revoke failure")

func (f *failingRevokeStorage) RevokeToken(context.Context, string) error {
	return errRevokeInjected
}

// TestRevokeSubjectCredentials_FailsClosed proves a revocation that fails is
// reported, not skipped.
func TestRevokeSubjectCredentials_FailsClosed(t *testing.T) {
	ctx := context.Background()
	provider, storage := newSessionRefreshProvider(t, 15*time.Minute, 24*time.Hour)
	if _, _, err := provider.IssueSessionRefresh(ctx, loginSession()); err != nil {
		t.Fatalf("IssueSessionRefresh: %v", err)
	}
	provider.tokenService.storage = &failingRevokeStorage{MemoryStorage: storage}

	_, err := provider.RevokeSubjectCredentials(ctx, "acme", refreshUserID)
	if err == nil {
		t.Fatal("RevokeSubjectCredentials reported success though a revocation failed")
	}
	var revErr *CredentialRevocationError
	if !errors.As(err, &revErr) {
		t.Fatalf("error %v is not a *CredentialRevocationError", err)
	}
	if revErr.Op != "revoke" {
		t.Fatalf("Op = %q, want revoke", revErr.Op)
	}
	if !errors.Is(err, errRevokeInjected) {
		t.Fatalf("error %v does not wrap the storage failure", err)
	}
}

// TestRevokeSubjectCredentials_RefusesEmptyInput proves an unnamed tenant or
// account is refused rather than matched loosely.
func TestRevokeSubjectCredentials_RefusesEmptyInput(t *testing.T) {
	provider, _ := newSessionRefreshProvider(t, 15*time.Minute, 24*time.Hour)
	for _, tc := range []struct {
		tenant string
		uid    uint64
		field  string
	}{
		{"", refreshUserID, "tenant_id"},
		{"acme", 0, "uid"},
	} {
		_, err := provider.RevokeSubjectCredentials(context.Background(), tc.tenant, tc.uid)
		var inErr *CredentialRevocationInputError
		if !errors.As(err, &inErr) {
			t.Fatalf("(%q, %d): error %v is not a *CredentialRevocationInputError", tc.tenant, tc.uid, err)
		}
		if inErr.Field != tc.field {
			t.Fatalf("(%q, %d): Field = %q, want %q", tc.tenant, tc.uid, inErr.Field, tc.field)
		}
	}
}
