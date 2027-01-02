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
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"testing"

	qrdbauth "github.com/jeremyhahn/go-qrdb/pkg/auth"
	qrdbtransport "github.com/jeremyhahn/go-qrdb/sdk/go/transport"
	xkmssdk "github.com/jeremyhahn/go-xkms/sdk/go"
)

// A fido2 factor stores the raw credential ID. One with an empty Credential is
// refused at the seam, before any per-tenant verifier is resolved, so the
// go-xkms verifier never sees it.
func TestTenantWebAuthnVerifier_VerifyTenantRefusesEmptyCredential(t *testing.T) {
	for _, tc := range []struct {
		name       string
		credential []byte
	}{
		{name: "nil", credential: nil},
		{name: "empty", credential: []byte{}},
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
		})
	}
}

// A raw credential ID passes the seam, whatever its bytes; the caller's
// factor keeps it unchanged.
func TestTenantWebAuthnVerifier_VerifyTenantKeepsCallerFactor(t *testing.T) {
	v := newTenantWebAuthnVerifier()
	v.setFactory(buildLiveWebAuthnFactory(t))

	raw := []byte{0xff, 0x00, '+', '/', '='}
	factor := &qrdbauth.AuthFactor{Type: qrdbauth.AuthFactorFIDO2, Credential: append([]byte(nil), raw...)}
	err := v.VerifyTenant(context.Background(), "tenant-a", factor, qrdbtransport.VerifyChallenge{})
	var refused *FIDO2CredentialEncodingError
	if errors.As(err, &refused) {
		t.Fatalf("a raw credential ID must pass the seam: %v", err)
	}
	if !bytes.Equal(factor.Credential, raw) {
		t.Errorf("the caller's factor Credential = %x, want it unchanged %x", factor.Credential, raw)
	}
}

// TestTenantWebAuthnVerifier_VerifyTenantMatchesRawCredentialID pins the
// credential form the xkms verifier receives: the factor's Credential is the
// raw credential ID, and the client sends no credential_id metadata (the
// verifier binds the factor by the credential go-webauthn verified), so the
// ceremony proceeds past the credential match (it then fails on the empty
// assertion, which is not a credential mismatch).
func TestTenantWebAuthnVerifier_VerifyTenantMatchesRawCredentialID(t *testing.T) {
	v := newTenantWebAuthnVerifier()
	v.setFactory(buildLiveWebAuthnFactory(t))

	factor := &qrdbauth.AuthFactor{Type: qrdbauth.AuthFactorFIDO2, Credential: []byte{9, 8, 7, 6, 5, 4}}
	err := v.VerifyTenant(context.Background(), "tenant-a", factor, qrdbtransport.VerifyChallenge{})
	if err == nil {
		t.Fatal("an empty assertion must not verify")
	}
	var mismatch *xkmssdk.CredentialMismatchError
	if errors.As(err, &mismatch) {
		t.Fatalf("the stored raw credential ID did not match: %v", err)
	}

	// The control: a credential_id the factor does not hold is a mismatch,
	// so the check above is reached by this ceremony.
	challenge := qrdbtransport.VerifyChallenge{
		MethodMetadata: map[string]string{"credential_id": base64.RawURLEncoding.EncodeToString([]byte{1})},
	}
	err = v.VerifyTenant(context.Background(), "tenant-a", factor, challenge)
	if !errors.As(err, &mismatch) {
		t.Fatalf("a foreign credential_id: error = %T (%v), want *CredentialMismatchError", err, err)
	}
}
