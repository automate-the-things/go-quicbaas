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
	stderrors "errors"
	"slices"
	"testing"
	"time"

	dberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
)

// TestIssueSessionToken_RoundTrip proves a ceremony-minted session token
// validates back to the same principal claims (Subject/TenantID/Roles/Groups/
// AuthMethod) and carries a future expiry.
//
// Roles and groups come from the IAM user record, not from the identity the
// ceremony supplied, so the identity here deliberately carries a STALE set the
// record no longer grants: the record must win. The groups claim is the names
// of the roles the record binds, since the account holds no group list.
func TestIssueSessionToken_RoundTrip(t *testing.T) {
	t.Parallel()
	provider, _, _, _, memStorage := createTestOIDCProvider(t)
	user := seedCeremonyUser(t, memStorage, "tenant-a", "user-42@example.com", []string{"admin", "operator"})
	for _, r := range []*Role{
		{ID: "admin", TenantID: "tenant-a", Name: "Administrators"},
		{ID: "operator", TenantID: "tenant-a", Name: "Operators"},
	} {
		if err := memStorage.CreateRole(t.Context(), r); err != nil {
			t.Fatalf("CreateRole: %v", err)
		}
	}

	identity := SessionIdentity{
		Subject:     user.Name,
		TenantID:    user.TenantID,
		Roles:       []string{"revoked-role"},
		Groups:      []string{"revoked-group"},
		AuthMethod:  "piv",
		MFAVerified: true,
	}

	token, expiresAt, err := provider.IssueSessionToken(t.Context(), identity)
	if err != nil {
		t.Fatalf("IssueSessionToken: %v", err)
	}
	if token == "" {
		t.Fatal("expected non-empty token")
	}
	if !expiresAt.After(time.Now()) {
		t.Errorf("expected future expiry, got %v", expiresAt)
	}

	claims, err := provider.ValidateAccessToken(t.Context(), token)
	if err != nil {
		t.Fatalf("ValidateAccessToken: %v", err)
	}
	if claims.Subject != identity.Subject {
		t.Errorf("Subject = %q, want %q", claims.Subject, identity.Subject)
	}
	if claims.TenantID != identity.TenantID {
		t.Errorf("TenantID = %q, want %q", claims.TenantID, identity.TenantID)
	}
	if len(claims.Roles) != 2 || claims.Roles[0] != "admin" {
		t.Errorf("Roles = %v, want the record's [admin operator]", claims.Roles)
	}
	if contains(claims.Roles, "revoked-role") {
		t.Error("the ceremony's stale role survived into the bearer; the user record is authoritative")
	}
	if want := []string{"Administrators", "Operators"}; !slices.Equal(claims.Groups, want) {
		t.Errorf("Groups = %v, want the bound role names %v", claims.Groups, want)
	}
	if claims.AuthMethod != "piv" {
		t.Errorf("AuthMethod = %q, want piv", claims.AuthMethod)
	}
	if !claims.MFAVerified {
		t.Error("expected MFAVerified = true")
	}
}

// TestRevokeSessionToken invalidates a minted bearer so subsequent validation
// fails — the logout path for ceremony-issued session tokens.
func TestRevokeSessionToken(t *testing.T) {
	t.Parallel()
	provider, _, _, _, memStorage := createTestOIDCProvider(t)
	seedCeremonyUser(t, memStorage, "tenant-a", "user-1@example.com", []string{"viewer"})

	token, _, err := provider.IssueSessionToken(t.Context(), SessionIdentity{
		Subject:  "user-1@example.com",
		TenantID: "tenant-a",
	})
	if err != nil {
		t.Fatalf("IssueSessionToken: %v", err)
	}

	// Valid before revocation.
	if _, err := provider.ValidateAccessToken(t.Context(), token); err != nil {
		t.Fatalf("token should validate before revoke: %v", err)
	}

	if err := provider.RevokeSessionToken(t.Context(), token); err != nil {
		t.Fatalf("RevokeSessionToken: %v", err)
	}

	// Invalid after revocation.
	if _, err := provider.ValidateAccessToken(t.Context(), token); err == nil {
		t.Fatal("expected validation to fail after revoke")
	}
}

// failingLookupTokenStorage fails every by-value lookup the way an
// unreachable store does.
type failingLookupTokenStorage struct {
	*mockTokenStorage
	err error
}

func (f *failingLookupTokenStorage) GetTokenByValue(context.Context, string) (*Token, error) {
	return nil, f.err
}

// TestRevokeToken_LookupFailureIsNotNotFound proves a refresh-token lookup
// that fails is reported as that failure, not as a token never issued:
// callers that ignore NotFound would otherwise answer logout with the
// refresh token still live.
func TestRevokeToken_LookupFailureIsNotNotFound(t *testing.T) {
	provider, _, _, tokenStorage, _ := createTestOIDCProvider(t)
	outage := stderrors.New("store unavailable")
	provider.tokenService.storage = &failingLookupTokenStorage{mockTokenStorage: tokenStorage, err: outage}

	err := provider.RevokeSessionToken(t.Context(), "opaque-refresh-token")
	if err == nil {
		t.Fatal("RevokeSessionToken succeeded although the lookup failed")
	}
	if dberrors.IsNotFound(err) {
		t.Fatalf("a lookup failure was reported as not found: %v", err)
	}
	if !stderrors.Is(err, outage) {
		t.Fatalf("error %v does not wrap the lookup failure", err)
	}
}

// TestRevokeToken_UnknownRefreshIsNotFound keeps a token the store does not
// know reported as not found.
func TestRevokeToken_UnknownRefreshIsNotFound(t *testing.T) {
	provider, _, _, _, _ := createTestOIDCProvider(t)
	err := provider.RevokeSessionToken(t.Context(), "never-issued")
	if !dberrors.IsNotFound(err) {
		t.Fatalf("RevokeSessionToken(unknown) = %v, want not found", err)
	}
}
