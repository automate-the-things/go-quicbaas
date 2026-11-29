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
