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
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"

	qrdbtransport "github.com/jeremyhahn/go-qrdb/sdk/go/transport"
)

// PasskeyLoginFactorActive reports whether the credential a passkey login
// assertion was verified with is an unrevoked fido2 login factor of userID.
//
// assertionBody is the login finish request body: either the WebAuthn
// PublicKeyCredential JSON itself (the browser ceremony) or a go-xkms SDK
// request carrying it in assertion_json. The credential is the assertion's
// rawId (id when rawId is absent), which the ceremony has already verified.
//
// Removing a passkey revokes its factor before it deletes the xkms
// credential (webAuthnFactorWriteThrough.Delete), so a credential that is
// still stored can outlive its factor. A platform token is issued only while
// the factor is live: a revoked, absent or unreadable factor, or a body with
// no credential, answers false. A factor listing that fails is returned as an
// error, so the caller can tell an outage from a refusal.
func (f *WebAuthnServiceFactory) PasskeyLoginFactorActive(ctx context.Context, userID uint64, assertionBody []byte) (bool, error) {
	if f == nil || f.params.QRDB == nil {
		return false, &WebAuthnFactoryConfigError{Field: "QRDB"}
	}
	return passkeyLoginFactorActive(ctx, f.params.QRDB.UserAuthFactors(), userID, assertionBody)
}

// passkeyLoginFactorActive is PasskeyLoginFactorActive over factors.
func passkeyLoginFactorActive(ctx context.Context, factors qrdbtransport.UserAuthFactorClient, userID uint64, assertionBody []byte) (bool, error) {
	if factors == nil {
		return false, &WebAuthnFactoryConfigError{Field: "UserAuthFactorClient"}
	}
	credentialID := passkeyAssertionCredentialID(assertionBody)
	if userID == 0 || len(credentialID) == 0 {
		return false, nil
	}
	list, err := factors.ListAuthFactors(ctx, &qrdbtransport.AuthFactorListRequest{UserID: userID})
	if err != nil {
		return false, fmt.Errorf("iam.webauthn.factor: list the login factors of user %d: %w", userID, err)
	}
	if list == nil {
		return false, fmt.Errorf("iam.webauthn.factor: list the login factors of user %d: %w", userID, errNoFactorListing)
	}
	want := webAuthnFactorCredential(credentialID)
	for _, factor := range list.Factors {
		if factor.Type != string(qrdbtransport.FactorTypeFIDO2) || factor.RevokedAt != nil {
			continue
		}
		if factor.UserID != 0 && factor.UserID != userID {
			continue
		}
		if bytes.Equal(factor.Credential, want) {
			return true, nil
		}
	}
	return false, nil
}

// passkeyAssertionCredentialID returns the credential ID a login finish body
// asserts with, or nil when it names none.
func passkeyAssertionCredentialID(body []byte) []byte {
	var outer struct {
		AssertionJSON string `json:"assertion_json"`
		RawID         string `json:"rawId"`
		ID            string `json:"id"`
	}
	if len(body) == 0 || json.Unmarshal(body, &outer) != nil {
		return nil
	}
	if outer.AssertionJSON != "" {
		if outer.RawID != "" || outer.ID != "" {
			// A body that names a credential both inline and in
			// assertion_json is not one the module accepts as either.
			return nil
		}
		return passkeyAssertionCredentialID([]byte(outer.AssertionJSON))
	}
	encoded := outer.RawID
	if encoded == "" {
		encoded = outer.ID
	}
	encoded = strings.TrimRight(strings.TrimSpace(encoded), "=")
	if encoded == "" {
		return nil
	}
	id, err := base64.RawURLEncoding.DecodeString(encoded)
	if err != nil || len(id) == 0 {
		return nil
	}
	return id
}
