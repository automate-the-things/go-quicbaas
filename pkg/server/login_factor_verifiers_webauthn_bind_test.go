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
	"encoding/base64"
	"errors"
	"testing"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	qrdbtransport "github.com/jeremyhahn/go-qrdb/sdk/go/transport"
)

// TestBindWebAuthnCredentialID_MatchesTheRawFactorCredential asserts the
// base64url credential id a fido2 login presents is checked against the RAW id
// the factor stores, and is dropped from the challenge once it matched, so the
// xkms verifier never compares the raw bytes with their text form.
func TestBindWebAuthnCredentialID_MatchesTheRawFactorCredential(t *testing.T) {
	rawID := []byte{0xfb, 0xff, 0x00, 0x01, 0x7e}
	factor := &qrdbsdk.AuthFactor{ID: "f1", Type: qrdbsdk.AuthFactorFIDO2, Credential: rawID}
	challenge := qrdbtransport.VerifyChallenge{MethodMetadata: map[string]string{
		"session_id":    "s1",
		"credential_id": base64.RawURLEncoding.EncodeToString(rawID),
	}}

	bound, err := bindWebAuthnCredentialID(factor, challenge)
	if err != nil {
		t.Fatalf("bind: %v", err)
	}
	if _, ok := bound.MethodMetadata["credential_id"]; ok {
		t.Error("a matched credential id must not be handed on to the xkms verifier")
	}
	if bound.MethodMetadata["session_id"] != "s1" {
		t.Errorf("the rest of the metadata must be kept, got %v", bound.MethodMetadata)
	}
	if challenge.MethodMetadata["credential_id"] == "" {
		t.Error("the caller's metadata map must not be mutated")
	}
}

// TestBindWebAuthnCredentialID_RefusesAnyOtherID asserts a presented id that is
// another credential, the factor's bytes in another encoding, or not base64url
// at all fails closed: there is one encoding, and no fallback reads another.
func TestBindWebAuthnCredentialID_RefusesAnyOtherID(t *testing.T) {
	rawID := []byte{0xfb, 0xff, 0x00, 0x01, 0x7e}
	factor := &qrdbsdk.AuthFactor{ID: "f1", Type: qrdbsdk.AuthFactorFIDO2, Credential: rawID}
	for name, presented := range map[string]string{
		"another credential": base64.RawURLEncoding.EncodeToString([]byte("someone-else")),
		"raw bytes as text":  string(rawID),
		"standard base64":    base64.RawStdEncoding.EncodeToString(rawID),
		"padded base64url":   base64.URLEncoding.EncodeToString(rawID),
	} {
		t.Run(name, func(t *testing.T) {
			_, err := bindWebAuthnCredentialID(factor, qrdbtransport.VerifyChallenge{
				MethodMetadata: map[string]string{"credential_id": presented},
			})
			var mismatch *WebAuthnCredentialIDMismatchError
			if !errors.As(err, &mismatch) {
				t.Fatalf("err = %v, want *WebAuthnCredentialIDMismatchError", err)
			}
		})
	}
}

// TestBindWebAuthnCredentialID_AbsentIDPassesThrough asserts a login that
// presents no credential id, or a nil factor, is handed to the xkms verifier
// unchanged, for its own handling.
func TestBindWebAuthnCredentialID_AbsentIDPassesThrough(t *testing.T) {
	challenge := qrdbtransport.VerifyChallenge{MethodMetadata: map[string]string{"session_id": "s1"}}
	factor := &qrdbsdk.AuthFactor{ID: "f1", Credential: []byte{1}}
	if _, err := bindWebAuthnCredentialID(factor, challenge); err != nil {
		t.Errorf("no credential id: %v", err)
	}
	withID := qrdbtransport.VerifyChallenge{MethodMetadata: map[string]string{"credential_id": "AQ"}}
	if _, err := bindWebAuthnCredentialID(nil, withID); err != nil {
		t.Errorf("nil factor: %v", err)
	}
}
