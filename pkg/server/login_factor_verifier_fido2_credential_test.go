//go:build !integration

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

package server

import (
	"context"
	"encoding/base64"
	"errors"
	"testing"

	qrdbauth "github.com/jeremyhahn/go-qrdb/pkg/auth"
	qrdbtransport "github.com/jeremyhahn/go-qrdb/sdk/go/transport"
	xkmssdk "github.com/jeremyhahn/go-xkms/sdk/go"
)

// A fido2 factor stores the base64url text of the credential ID. One whose
// Credential does not decode is refused at the seam, before any per-tenant
// verifier is resolved, so the go-xkms verifier never sees it.
func TestTenantWebAuthnVerifier_VerifyTenantRefusesUndecodableCredential(t *testing.T) {
	for _, tc := range []struct {
		name       string
		credential []byte
	}{
		{name: "not base64url", credential: []byte("not base64url!")},
		{name: "padded std alphabet", credential: []byte("+/8=")},
		{name: "empty", credential: nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			v := newTenantWebAuthnVerifier()
			v.setFactory(buildLiveWebAuthnFactory(t))

			factor := &qrdbauth.AuthFactor{
				Type:       qrdbauth.AuthFactorFIDO2,
				Credential: tc.credential,
			}
			err := v.VerifyTenant(context.Background(), "tenant-a", factor, qrdbtransport.VerifyChallenge{})
			var refused *FIDO2CredentialEncodingError
			if !errors.As(err, &refused) {
				t.Fatalf("error = %T (%v), want *FIDO2CredentialEncodingError", err, err)
			}
			if string(factor.Credential) != string(tc.credential) {
				t.Errorf("the caller's factor was changed: Credential = %q", factor.Credential)
			}
		})
	}
}

// A decodable Credential passes the seam; the caller's factor keeps its
// base64url text (the verifier gets a copy).
func TestTenantWebAuthnVerifier_VerifyTenantKeepsCallerFactor(t *testing.T) {
	v := newTenantWebAuthnVerifier()
	v.setFactory(buildLiveWebAuthnFactory(t))

	text := base64.RawURLEncoding.EncodeToString([]byte{1, 2, 3, 4})
	factor := &qrdbauth.AuthFactor{Type: qrdbauth.AuthFactorFIDO2, Credential: []byte(text)}
	err := v.VerifyTenant(context.Background(), "tenant-a", factor, qrdbtransport.VerifyChallenge{})
	var refused *FIDO2CredentialEncodingError
	if errors.As(err, &refused) {
		t.Fatalf("a base64url Credential must pass the seam: %v", err)
	}
	if string(factor.Credential) != text {
		t.Errorf("the caller's factor Credential = %q, want it unchanged %q", factor.Credential, text)
	}
}

// TestTenantWebAuthnVerifier_VerifyTenantMatchesClientCredentialID pins the
// credential form the xkms verifier receives: the CLI sends the credential ID
// as base64url text in the challenge's credential_id metadata, and the pinned
// verifier compares it with the factor's Credential as given. A stored
// base64url Credential must therefore reach the verifier as that same text, so
// the ceremony proceeds past the credential match (it then fails on the empty
// assertion, which is not a credential mismatch).
func TestTenantWebAuthnVerifier_VerifyTenantMatchesClientCredentialID(t *testing.T) {
	v := newTenantWebAuthnVerifier()
	v.setFactory(buildLiveWebAuthnFactory(t))

	text := base64.RawURLEncoding.EncodeToString([]byte{9, 8, 7, 6, 5, 4})
	factor := &qrdbauth.AuthFactor{Type: qrdbauth.AuthFactorFIDO2, Credential: []byte(text)}
	challenge := qrdbtransport.VerifyChallenge{
		MethodMetadata: map[string]string{"credential_id": text},
	}
	err := v.VerifyTenant(context.Background(), "tenant-a", factor, challenge)
	if err == nil {
		t.Fatal("an empty assertion must not verify")
	}
	var mismatch *xkmssdk.CredentialMismatchError
	if errors.As(err, &mismatch) {
		t.Fatalf("the client's credential_id %q did not match the stored credential: %v", text, err)
	}

	// The control: a credential_id the factor does not hold is a mismatch,
	// so the check above is reached by this ceremony.
	challenge.MethodMetadata["credential_id"] = base64.RawURLEncoding.EncodeToString([]byte{1})
	err = v.VerifyTenant(context.Background(), "tenant-a", factor, challenge)
	if !errors.As(err, &mismatch) {
		t.Fatalf("a foreign credential_id: error = %T (%v), want *CredentialMismatchError", err, err)
	}
}
