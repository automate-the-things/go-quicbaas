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
	"slices"
	"testing"
	"time"
)

// TestIssueHardwareTokens_RefusesAccountThatCannotAuthenticate: the issuance
// boundary checks the account lifecycle, so an account that is pending,
// suspended, locked or disabled when its tokens are issued gets none.
func TestIssueHardwareTokens_RefusesAccountThatCannotAuthenticate(t *testing.T) {
	provider, storage := newSessionRefreshProvider(t, 15*time.Minute, 7*24*time.Hour)
	ctx := context.Background()

	for _, lifecycle := range []Lifecycle{LifecyclePending, LifecycleSuspended, LifecycleLocked, LifecycleDisabled} {
		t.Run(string(lifecycle), func(t *testing.T) {
			user := seedCeremonyUser(t, storage, "acme", "login-"+string(lifecycle), []string{"admin"})
			user.Lifecycle = lifecycle

			set, err := provider.IssueHardwareTokens(ctx, HardwareTokenOptions{User: user, AMR: []string{"webauthn"}})

			var disabled *SessionPrincipalDisabledError
			if !errors.As(err, &disabled) {
				t.Fatalf("IssueHardwareTokens for a %s account: err = %v, want SessionPrincipalDisabledError", lifecycle, err)
			}
			if set != nil {
				t.Fatalf("a %s account was issued tokens", lifecycle)
			}
		})
	}

	active := seedCeremonyUser(t, storage, "acme", "login-active", []string{"admin"})
	if _, err := provider.IssueHardwareTokens(ctx, HardwareTokenOptions{User: active, AMR: []string{"webauthn"}}); err != nil {
		t.Fatalf("an active account was refused: %v", err)
	}
}

// TestIssueHardwareTokens_RequiresAMR: every ID token a hardware login issues
// names its authentication method, so an omitted or empty amr is refused.
func TestIssueHardwareTokens_RequiresAMR(t *testing.T) {
	provider, storage := newSessionRefreshProvider(t, 15*time.Minute, 7*24*time.Hour)
	user := seedCeremonyUser(t, storage, "acme", "amr-user", []string{"admin"})

	for name, amr := range map[string][]string{"omitted": nil, "empty list": {}, "empty value": {"webauthn", " "}} {
		t.Run(name, func(t *testing.T) {
			set, err := provider.IssueHardwareTokens(context.Background(), HardwareTokenOptions{User: user, AMR: amr})
			var amrErr *HardwareLoginAMRError
			if !errors.As(err, &amrErr) {
				t.Fatalf("amr %q: err = %v, want HardwareLoginAMRError", amr, err)
			}
			if set != nil {
				t.Fatalf("amr %q: tokens were issued", amr)
			}
		})
	}
}

// TestIssueHardwareTokens_ACRFollowsTheAttestation: acr is
// ACRHardwareAttested exactly when the attestation proves hardware, whatever
// the caller passed, and an acr the provider does not issue is refused.
func TestIssueHardwareTokens_ACRFollowsTheAttestation(t *testing.T) {
	provider, storage := newSessionRefreshProvider(t, 15*time.Minute, 7*24*time.Hour)
	ctx := context.Background()
	user := seedCeremonyUser(t, storage, "acme", "acr-user", []string{"admin"})
	hardware := &AttestationResult{level: AttestLevelHardware, format: "test", method: AttestMethodPIV}

	set, err := provider.IssueHardwareTokens(ctx, HardwareTokenOptions{User: user, AMR: []string{"smartcard", "mfa"}, Attestation: hardware})
	if err != nil {
		t.Fatalf("attested login: %v", err)
	}
	if got := acrAmrContractPayload(t, set.IDToken)["acr"]; got != ACRHardwareAttested {
		t.Errorf("attested login with no acr passed: ID token acr = %v, want %s", got, ACRHardwareAttested)
	}
	assertNoAcrAmr(t, "attested login access token", acrAmrContractPayload(t, set.AccessToken))

	set, err = provider.IssueHardwareTokens(ctx, HardwareTokenOptions{User: user, AMR: []string{"mtls"}, Attestation: UnattestedPIVCredential()})
	if err != nil {
		t.Fatalf("unattested login: %v", err)
	}
	if got, ok := acrAmrContractPayload(t, set.IDToken)["acr"]; ok {
		t.Errorf("unattested login ID token carries acr %v, want none", got)
	}

	for _, acr := range []string{"urn:example:acr:silver", "0"} {
		set, err := provider.IssueHardwareTokens(ctx, HardwareTokenOptions{User: user, AMR: []string{"smartcard"}, ACR: acr, Attestation: hardware})
		var acrErr *HardwareLoginACRError
		if !errors.As(err, &acrErr) {
			t.Fatalf("acr %q: err = %v, want HardwareLoginACRError", acr, err)
		}
		if set != nil {
			t.Fatalf("acr %q: tokens were issued", acr)
		}
	}

	_, err = provider.IssueHardwareTokens(ctx, HardwareTokenOptions{User: user, AMR: []string{"mtls"}, ACR: ACRHardwareAttested, Attestation: UnattestedPIVCredential()})
	var attestErr *AttestationRequiredError
	if !errors.As(err, &attestErr) {
		t.Fatalf("hardware acr without hardware evidence: err = %v, want AttestationRequiredError", err)
	}
}

// TestValidateAccessToken_DecodesServiceAccountAMR: the service-account
// access token's amr reaches a Go caller through ValidateAccessToken, not
// only in the raw payload.
func TestValidateAccessToken_DecodesServiceAccountAMR(t *testing.T) {
	provider, _, appStorage, _, _ := createTestOIDCProvider(t)
	ctx := context.Background()
	if err := appStorage.CreateApp(ctx, &Application{
		ClientID:   "svc-validate",
		TenantID:   "tenant-1",
		GrantTypes: []string{GrantTypeClientCredentials},
		Scopes:     []string{"mcp:tools"},
	}); err != nil {
		t.Fatalf("CreateApp: %v", err)
	}

	for attest, want := range map[string][]string{AttestMethodManual: {"mtls"}, AttestMethodTPM: {"mtls", "hwk"}} {
		resp, err := provider.TokenMTLS(ctx, &MTLSTokenRequest{
			GrantType:          GrantTypeClientCredentials,
			ClientID:           "svc-validate",
			Scope:              "mcp:tools",
			CertThumbprintS256: "thumb-validate",
			AttestMethod:       attest,
		})
		if err != nil {
			t.Fatalf("TokenMTLS(%s): %v", attest, err)
		}
		claims, err := provider.ValidateAccessToken(ctx, resp.AccessToken)
		if err != nil {
			t.Fatalf("ValidateAccessToken(%s): %v", attest, err)
		}
		if !slices.Equal(claims.AMR, want) {
			t.Errorf("%s: ValidateAccessToken amr = %v, want %v", attest, claims.AMR, want)
		}
		if claims.ACR != "" {
			t.Errorf("%s: service-account access token acr = %q, want none", attest, claims.ACR)
		}
	}
}
