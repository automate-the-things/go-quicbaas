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
	"crypto/rand"
	"crypto/rsa"
	"testing"
	"time"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// newBackendTokenProvider builds an OIDC provider whose tokens live in the
// key-value BackendStorage, where a token record is keyed by its tenant, and
// whose account lives in a MemoryStorage identity store.
func newBackendTokenProvider(t *testing.T) (*OIDCProvider, *BackendStorage) {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generate signing key: %v", err)
	}
	users := NewMemoryStorage()
	if err := users.CreateUser(context.Background(), &User{
		ID:        refreshUserID,
		TenantID:  "acme",
		Username:  "user-42",
		Name:      "Refresh User",
		Email:     "user42@example.com",
		Lifecycle: LifecycleActive,
	}); err != nil {
		t.Fatalf("seed the account: %v", err)
	}
	tokens := NewBackendStorage(qrdbsdk.NewMemoryKVStore())
	provider, err := NewOIDCProvider(&OIDCConfig{
		Issuer:            "https://backend.example.com",
		SigningAlgorithm:  "RS256",
		SigningKeyManager: testSigningKeyManager(t, key, "RS256"),
		AccessTokenTTL:    15 * time.Minute,
		RefreshTokenTTL:   24 * time.Hour,
		IDTokenTTL:        time.Hour,
		AuthCodeTTL:       10 * time.Minute,
	}, OIDCDependencies{
		IdentityStore: NewIdentityStore(IdentityStoreOptions{UserStorage: users, RoleStorage: users}),
		AppStorage:    newMockAppStorage(),
		TokenStorage:  tokens,
	})
	if err != nil {
		t.Fatalf("NewOIDCProvider: %v", err)
	}
	return provider, tokens
}

// TestRevokeSubjectCredentials_BackendStorageLogsInAgain pins that logout-all
// on the key-value token store ends the account's old bearer and leaves its
// next login valid, whatever tenant the validating request's context carries:
// the generation check reads the token record in the tenant its signed claims
// name.
func TestRevokeSubjectCredentials_BackendStorageLogsInAgain(t *testing.T) {
	ctx := context.Background()
	provider, tokens := newBackendTokenProvider(t)
	login := func() string {
		t.Helper()
		access, _, err := provider.IssueSessionToken(ctx, SessionIdentity{
			Subject:    "user42@example.com",
			TenantID:   "acme",
			Roles:      []string{"admin"},
			UserID:     refreshUserID,
			AuthMethod: "fido2",
		})
		if err != nil {
			t.Fatalf("IssueSessionToken: %v", err)
		}
		return access
	}

	before := login()
	beforeClaims, err := provider.ValidateAccessToken(ctx, before)
	if err != nil {
		t.Fatalf("the first login does not validate: %v", err)
	}
	if _, err := provider.RevokeSubjectCredentials(ctx, "acme", refreshUserID); err != nil {
		t.Fatalf("RevokeSubjectCredentials: %v", err)
	}
	gen, err := tokens.AccountRevocationGeneration(tenantctx.WithTenant(ctx, "acme"), "acme", refreshUserID)
	if err != nil {
		t.Fatalf("AccountRevocationGeneration: %v", err)
	}
	if gen == 0 {
		t.Fatal("logout-all recorded no revocation generation, so the fence is not exercised")
	}
	after := login()

	for name, vctx := range map[string]context.Context{
		"no tenant in the context":      ctx,
		"another tenant in the context": tenantctx.WithTenant(ctx, "globex"),
		"the token's tenant":            tenantctx.WithTenant(ctx, "acme"),
	} {
		if _, err := provider.ValidateAccessToken(vctx, after); err != nil {
			t.Fatalf("%s: the login after logout-all does not validate: %v", name, err)
		}
		if _, err := provider.ValidateAccessToken(vctx, before); err == nil {
			t.Fatalf("%s: the bearer from before logout-all still validates", name)
		}
	}

	// The generation check itself reads the record in the claims' tenant,
	// not only when its caller has bound that tenant first.
	claims, err := provider.ValidateAccessToken(ctx, after)
	if err != nil {
		t.Fatalf("ValidateAccessToken: %v", err)
	}
	if err := provider.checkAccessTokenGeneration(ctx, claims); err != nil {
		t.Fatalf("the generation check refuses the login after logout-all from a context with no tenant: %v", err)
	}
	if err := provider.checkAccessTokenGeneration(ctx, beforeClaims); err == nil {
		t.Fatal("the generation check passes the bearer from before logout-all")
	}
}
