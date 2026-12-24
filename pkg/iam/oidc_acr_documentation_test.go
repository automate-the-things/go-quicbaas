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
	"slices"
	"testing"
	"time"
)

// acrDocumentedTokens is what one login method issued. idToken is empty when
// the method issues none; renewed is the access token of the session's first
// renewal, empty when the row does not renew.
type acrDocumentedTokens struct {
	idToken string
	access  string
	renewed string
}

// TestACR_MatchesItsDocumentation pins the AMR and ACR field comments of
// Claims (access tokens) and IDTokenClaims (ID tokens) in oidc_types.go, one
// row per login method: acr is on the ID token of a hardware-attested login
// and nowhere else, amr is on the ID token of every PIV and passkey login and
// on the access token of an mTLS service account, and every other token,
// renewed ones included, omits both.
func TestACR_MatchesItsDocumentation(t *testing.T) {
	t.Parallel()

	// The documented value, spelled out: a changed constant must fail here.
	const documentedACR = "urn:quicbaas:auth:hardware-attested"

	tests := []struct {
		name  string
		issue func(t *testing.T) acrDocumentedTokens

		wantIDToken   bool
		wantIDACR     string
		wantIDAMR     []string
		wantAccessAMR []string
	}{
		{
			name: "attested PIV",
			issue: acrDocumentedHardwareLogin([]string{"smartcard", "mfa"},
				&AttestationResult{level: AttestLevelHardware, format: "test", method: AttestMethodPIV}),
			wantIDToken: true,
			wantIDACR:   documentedACR,
			wantIDAMR:   []string{"smartcard", "mfa"},
		},
		{
			name:        "unattested PIV",
			issue:       acrDocumentedHardwareLogin([]string{"mtls"}, UnattestedPIVCredential()),
			wantIDToken: true,
			wantIDAMR:   []string{"mtls"},
		},
		{
			name: "attested passkey",
			issue: acrDocumentedHardwareLogin([]string{"webauthn", "hwk"},
				testHardwareAttestation("cb69481e8ff7403993ec0a2729a154a8")),
			wantIDToken: true,
			wantIDACR:   documentedACR,
			wantIDAMR:   []string{"webauthn", "hwk"},
		},
		{
			name:        "passkey without evidence",
			issue:       acrDocumentedHardwareLogin([]string{"webauthn"}, nil),
			wantIDToken: true,
			wantIDAMR:   []string{"webauthn"},
		},
		{
			name:        "authorization code",
			issue:       acrDocumentedAuthorizationCode,
			wantIDToken: true,
		},
		{
			name:          "service account, manual",
			issue:         acrDocumentedServiceAccount(AttestMethodManual),
			wantAccessAMR: []string{"mtls"},
		},
		{
			name:          "service account, xkey",
			issue:         acrDocumentedServiceAccount(AttestMethodXKey),
			wantAccessAMR: []string{"mtls"},
		},
		{
			name:          "service account, tpm",
			issue:         acrDocumentedServiceAccount(AttestMethodTPM),
			wantAccessAMR: []string{"mtls", "hwk"},
		},
		{
			name:  "client secret",
			issue: acrDocumentedClientSecret,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got := tt.issue(t)

			if tt.wantIDToken {
				if got.idToken == "" {
					t.Fatal("the login issued no ID token")
				}
				assertDocumentedAcrAmr(t, "ID token", got.idToken, tt.wantIDACR, tt.wantIDAMR)
			} else if got.idToken != "" {
				t.Error("the login issued an ID token, want none")
			}

			assertDocumentedAcrAmr(t, "access token", got.access, "", tt.wantAccessAMR)
			if got.renewed != "" {
				assertNoAcrAmr(t, "renewed access token", acrAmrContractPayload(t, got.renewed))
			}
		})
	}
}

// assertDocumentedAcrAmr requires exactly the given acr and amr, amr in order.
// An empty want requires the claim to be absent, not merely empty.
func assertDocumentedAcrAmr(t *testing.T, what, token, wantACR string, wantAMR []string) {
	t.Helper()

	claims := acrAmrContractPayload(t, token)
	acr, hasACR := claims["acr"]
	switch {
	case wantACR == "" && hasACR:
		t.Errorf("%s carries acr = %v, want no such claim", what, acr)
	case wantACR != "" && acr != wantACR:
		t.Errorf("%s acr = %v, want %q", what, acr, wantACR)
	}

	raw, hasAMR := claims["amr"]
	if len(wantAMR) == 0 {
		if hasAMR {
			t.Errorf("%s carries amr = %v, want no such claim", what, raw)
		}
		return
	}
	values, ok := raw.([]any)
	if !ok {
		t.Errorf("%s amr = %v, want %v", what, raw, wantAMR)
		return
	}
	got := make([]string, 0, len(values))
	for _, value := range values {
		method, ok := value.(string)
		if !ok {
			t.Errorf("%s amr holds %v (%T), want only strings", what, value, value)
			return
		}
		got = append(got, method)
	}
	if !slices.Equal(got, wantAMR) {
		t.Errorf("%s amr = %v, want %v", what, got, wantAMR)
	}
}

// acrDocumentedHardwareLogin issues a PIV or passkey login and renews its
// session once. ACR stays unset, as the passkey login leaves it: the provider
// derives it from the attestation.
func acrDocumentedHardwareLogin(amr []string, attestation *AttestationResult) func(*testing.T) acrDocumentedTokens {
	return func(t *testing.T) acrDocumentedTokens {
		t.Helper()
		provider, storage := newSessionRefreshProvider(t, 15*time.Minute, 7*24*time.Hour)
		ctx := context.Background()

		set, err := provider.IssueHardwareTokens(ctx, HardwareTokenOptions{
			User:        seedCeremonyUser(t, storage, "acme", "acr-doc-admin", []string{"admin"}),
			AMR:         amr,
			Attestation: attestation,
		})
		if err != nil {
			t.Fatalf("IssueHardwareTokens: %v", err)
		}
		renewed, err := provider.RefreshSession(ctx, SessionRefreshRequest{RefreshToken: set.RefreshToken})
		if err != nil {
			t.Fatalf("RefreshSession: %v", err)
		}
		if renewed.AccessToken == "" {
			t.Fatal("the renewal issued no access token")
		}
		return acrDocumentedTokens{idToken: set.IDToken, access: set.AccessToken, renewed: renewed.AccessToken}
	}
}

func acrDocumentedAuthorizationCode(t *testing.T) acrDocumentedTokens {
	t.Helper()
	provider, _, appStorage, tokenStorage, memStorage := createTestOIDCProvider(t)
	ctx := context.Background()

	if err := appStorage.CreateApp(ctx, &Application{
		ClientID:      "acr-doc-client",
		ClientSecret:  currentSecretHash(t, "acr-doc-secret"),
		TenantID:      "tenant-1",
		RedirectURIs:  []string{"https://example.com/callback"},
		ResponseTypes: []string{ResponseTypeCode},
		GrantTypes:    []string{GrantTypeAuthorizationCode},
	}); err != nil {
		t.Fatalf("CreateApp: %v", err)
	}
	if err := addUserToMemStorage(ctx, memStorage, &User{
		ID:        123,
		TenantID:  "tenant-1",
		Email:     "acr-doc@example.com",
		Lifecycle: LifecycleActive,
		Name:      "Acr Doc",
		Roles:     []string{"user"},
	}); err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	if err := tokenStorage.StoreAuthCode(ctx, &AuthCodeData{
		Code:        "acr-doc-code",
		UserID:      123,
		TenantID:    "tenant-1",
		ClientID:    "acr-doc-client",
		RedirectURI: "https://example.com/callback",
		Scope:       []string{"openid", "profile", "email"},
		ExpiresAt:   time.Now().Add(10 * time.Minute),
		CreatedAt:   time.Now(),
	}); err != nil {
		t.Fatalf("StoreAuthCode: %v", err)
	}

	resp, err := provider.Token(ctx, &TokenRequest{
		GrantType:    GrantTypeAuthorizationCode,
		Code:         "acr-doc-code",
		RedirectURI:  "https://example.com/callback",
		ClientID:     "acr-doc-client",
		ClientSecret: "acr-doc-secret",
	})
	if err != nil {
		t.Fatalf("Token: %v", err)
	}
	return acrDocumentedTokens{idToken: resp.IDToken, access: resp.AccessToken}
}

func acrDocumentedServiceAccount(attestMethod string) func(*testing.T) acrDocumentedTokens {
	return func(t *testing.T) acrDocumentedTokens {
		t.Helper()
		provider, _, appStorage, _, _ := createTestOIDCProvider(t)
		ctx := context.Background()

		if err := appStorage.CreateApp(ctx, &Application{
			ClientID:   "acr-doc-svc",
			TenantID:   "tenant-1",
			GrantTypes: []string{GrantTypeClientCredentials},
			Scopes:     []string{"mcp:tools"},
		}); err != nil {
			t.Fatalf("CreateApp: %v", err)
		}
		resp, err := provider.TokenMTLS(ctx, &MTLSTokenRequest{
			GrantType:          GrantTypeClientCredentials,
			ClientID:           "acr-doc-svc",
			Scope:              "mcp:tools",
			CertThumbprintS256: "thumb-test",
			AttestMethod:       attestMethod,
		})
		if err != nil {
			t.Fatalf("TokenMTLS: %v", err)
		}
		return acrDocumentedTokens{idToken: resp.IDToken, access: resp.AccessToken}
	}
}

func acrDocumentedClientSecret(t *testing.T) acrDocumentedTokens {
	t.Helper()
	provider, _, appStorage, _, _ := createTestOIDCProvider(t)
	ctx := context.Background()

	if err := appStorage.CreateApp(ctx, &Application{
		ClientID:     "acr-doc-svc",
		ClientSecret: currentSecretHash(t, "acr-doc-secret"),
		TenantID:     "tenant-1",
		GrantTypes:   []string{GrantTypeClientCredentials},
		Scopes:       []string{"mcp:tools"},
	}); err != nil {
		t.Fatalf("CreateApp: %v", err)
	}
	resp, err := provider.Token(ctx, &TokenRequest{
		GrantType:    GrantTypeClientCredentials,
		ClientID:     "acr-doc-svc",
		ClientSecret: "acr-doc-secret",
		Scope:        []string{"mcp:tools"},
	})
	if err != nil {
		t.Fatalf("Token: %v", err)
	}
	return acrDocumentedTokens{idToken: resp.IDToken, access: resp.AccessToken}
}
