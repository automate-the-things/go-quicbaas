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
	"reflect"
	"strings"
	"testing"

	qrdbauth "github.com/jeremyhahn/go-qrdb/pkg/auth"
	qrdbtransport "github.com/jeremyhahn/go-qrdb/sdk/go/transport"
	xkmssdk "github.com/jeremyhahn/go-xkms/sdk/go"
)

// A fido2 factor stores the raw credential-ID bytes. One with no Credential
// is refused at the seam, before any per-tenant verifier is resolved, so the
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
			if string(factor.Credential) != string(tc.credential) {
				t.Errorf("the caller's factor was changed: Credential = %q", factor.Credential)
			}
		})
	}
}

// A raw credential ID that is not base64url text passes the seam; the
// caller's factor keeps its bytes (the verifier gets them unchanged).
func TestTenantWebAuthnVerifier_VerifyTenantKeepsCallerFactor(t *testing.T) {
	v := newTenantWebAuthnVerifier()
	v.setFactory(buildLiveWebAuthnFactory(t))

	text := string([]byte{0xfb, 0xff, 0x00, 0x10, 0x7e})
	factor := &qrdbauth.AuthFactor{Type: qrdbauth.AuthFactorFIDO2, Credential: []byte(text)}
	err := v.VerifyTenant(context.Background(), "tenant-a", factor, qrdbtransport.VerifyChallenge{})
	var refused *FIDO2CredentialEncodingError
	if errors.As(err, &refused) {
		t.Fatalf("a raw credential ID must pass the seam: %v", err)
	}
	if string(factor.Credential) != text {
		t.Errorf("the caller's factor Credential = %q, want it unchanged %q", factor.Credential, text)
	}
}

// TestTenantWebAuthnVerifier_VerifyTenantMatchesClientCredentialID pins the
// credential form the xkms verifier receives: a client sends the credential ID
// as base64url text in the challenge's credential_id metadata, the factor holds
// the raw bytes, and the pinned verifier compares the two as given. The text
// must therefore reach the verifier decoded, so the ceremony proceeds past the
// credential match (it then fails on the empty assertion, which is not a
// credential mismatch).
func TestTenantWebAuthnVerifier_VerifyTenantMatchesClientCredentialID(t *testing.T) {
	v := newTenantWebAuthnVerifier()
	v.setFactory(buildLiveWebAuthnFactory(t))

	raw := []byte{0xfb, 0xff, 0x00, 0x01, 0x7e}
	text := base64.RawURLEncoding.EncodeToString(raw)
	factor := &qrdbauth.AuthFactor{Type: qrdbauth.AuthFactorFIDO2, Credential: raw}
	challenge := qrdbtransport.VerifyChallenge{
		MethodMetadata: map[string]string{"credential_id": text, "session_id": "rp-1"},
	}
	err := v.VerifyTenant(context.Background(), "tenant-a", factor, challenge)
	if err == nil {
		t.Fatal("an empty assertion must not verify")
	}
	var mismatch *xkmssdk.CredentialMismatchError
	if errors.As(err, &mismatch) {
		t.Fatalf("the client's credential_id %q did not match the stored credential: %v", text, err)
	}
	var undecodable *FIDO2CredentialIDEncodingError
	if errors.As(err, &undecodable) {
		t.Fatalf("the client's credential_id %q was refused as undecodable: %v", text, err)
	}
	want := map[string]string{"credential_id": text, "session_id": "rp-1"}
	if !reflect.DeepEqual(challenge.MethodMetadata, want) {
		t.Errorf("the caller's metadata was changed: %q, want %q", challenge.MethodMetadata, want)
	}

	// The control: a credential_id the factor does not hold is a mismatch,
	// so the check above is reached by this ceremony.
	challenge.MethodMetadata["credential_id"] = base64.RawURLEncoding.EncodeToString([]byte{1})
	err = v.VerifyTenant(context.Background(), "tenant-a", factor, challenge)
	if !errors.As(err, &mismatch) {
		t.Fatalf("a foreign credential_id: error = %T (%v), want *CredentialMismatchError", err, err)
	}

	// A client that names no credential is not a mismatch either.
	delete(challenge.MethodMetadata, "credential_id")
	err = v.VerifyTenant(context.Background(), "tenant-a", factor, challenge)
	if err == nil {
		t.Fatal("an empty assertion must not verify")
	}
	mismatch = nil
	if errors.As(err, &mismatch) {
		t.Fatalf("an absent credential_id was a mismatch: %v", err)
	}
	if _, present := challenge.MethodMetadata["credential_id"]; present {
		t.Error("the caller's metadata gained a credential_id")
	}
}

// A credential_id that is not unpadded base64url text is refused by a typed
// error that does not name it, even when its bytes are the stored credential.
func TestTenantWebAuthnVerifier_VerifyTenantRefusesUndecodableCredentialID(t *testing.T) {
	raw := []byte{0xfb, 0xff, 0x00, 0x01, 0x7e}
	for _, tc := range []struct {
		name string
		id   string
	}{
		{name: "padded", id: base64.URLEncoding.EncodeToString(raw)},
		{name: "standard alphabet", id: base64.RawStdEncoding.EncodeToString(raw)},
		{name: "raw bytes", id: string(raw)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			v := newTenantWebAuthnVerifier()
			v.setFactory(buildLiveWebAuthnFactory(t))

			factor := &qrdbauth.AuthFactor{Type: qrdbauth.AuthFactorFIDO2, Credential: raw}
			challenge := qrdbtransport.VerifyChallenge{MethodMetadata: map[string]string{"credential_id": tc.id}}
			err := v.VerifyTenant(context.Background(), "tenant-a", factor, challenge)
			var refused *FIDO2CredentialIDEncodingError
			if !errors.As(err, &refused) {
				t.Fatalf("error = %T (%v), want *FIDO2CredentialIDEncodingError", err, err)
			}
			if strings.Contains(err.Error(), tc.id) {
				t.Errorf("the refusal names the credential id: %v", err)
			}
			if got := challenge.MethodMetadata["credential_id"]; got != tc.id {
				t.Errorf("the caller's credential_id was changed to %q", got)
			}
		})
	}
}
