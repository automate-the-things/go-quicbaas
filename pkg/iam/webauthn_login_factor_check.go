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
	"fmt"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	qrdbtransport "github.com/jeremyhahn/go-qrdb/sdk/go/transport"
)

// WebAuthnLoginFactorInactiveError reports that a passkey assertion named a
// credential with no active fido2 login factor for the account in the tenant:
// the factor was revoked (or never enrolled) even though the credential is
// still readable by the relying party. A login with it is refused.
type WebAuthnLoginFactorInactiveError struct {
	// TenantID is the tenant the login was for.
	TenantID string
	// UserID is the account the ceremony authenticated.
	UserID uint64
	// CredentialID is the base64url WebAuthn credential id asserted.
	CredentialID string
}

func (e *WebAuthnLoginFactorInactiveError) Error() string {
	return fmt.Sprintf("webauthn login: credential %s has no active fido2 login factor for user %d in tenant %q",
		e.CredentialID, e.UserID, e.TenantID)
}

// WebAuthnLoginFactorCheckError reports that the login factor store could
// not be read, so whether the asserted credential is still an active factor
// is unknown. The login is refused as unavailable, not as unauthenticated.
type WebAuthnLoginFactorCheckError struct {
	// TenantID is the tenant the login was for.
	TenantID string
	// CredentialID is the base64url WebAuthn credential id asserted.
	CredentialID string
	// Cause is the factor store's failure.
	Cause error
}

func (e *WebAuthnLoginFactorCheckError) Error() string {
	return fmt.Sprintf("webauthn login: check the fido2 login factor of credential %s in tenant %q: %v",
		e.CredentialID, e.TenantID, e.Cause)
}

func (e *WebAuthnLoginFactorCheckError) Unwrap() error { return e.Cause }

// CheckActiveLoginFactor returns nil when credentialID is an active fido2
// login factor of userID in tenantID. A revoked, missing or foreign factor
// answers *WebAuthnLoginFactorInactiveError; an unreadable factor store, or a
// factory with no qrdb client, answers *WebAuthnLoginFactorCheckError. The
// passkey login exchange calls it before it issues platform tokens, because
// the relying party reads credentials from go-xkms and a credential whose
// factor was revoked stays readable there.
func (f *WebAuthnServiceFactory) CheckActiveLoginFactor(ctx context.Context, tenantID string, userID uint64, credentialID []byte) error {
	if f == nil || f.params.QRDB == nil {
		return &WebAuthnLoginFactorCheckError{
			TenantID:     tenantID,
			CredentialID: webAuthnCredentialLookupKey(credentialID),
			Cause:        &WebAuthnFactoryConfigError{Field: "QRDB"},
		}
	}
	return checkActiveWebAuthnLoginFactor(ctx, f.tenantClients(tenantID).factors(), tenantID, userID, credentialID)
}

// checkActiveWebAuthnLoginFactor lists userID's factors in tenantID and
// returns nil only when an unrevoked fido2 factor carries credentialID.
func checkActiveWebAuthnLoginFactor(ctx context.Context, factors qrdbtransport.UserAuthFactorClient, tenantID string, userID uint64, credentialID []byte) error {
	lookupKey := webAuthnCredentialLookupKey(credentialID)
	inactive := &WebAuthnLoginFactorInactiveError{TenantID: tenantID, UserID: userID, CredentialID: lookupKey}
	if tenantID == "" || userID == 0 || len(credentialID) == 0 {
		return inactive
	}
	if factors == nil {
		return &WebAuthnLoginFactorCheckError{TenantID: tenantID, CredentialID: lookupKey, Cause: errNoFactorListing}
	}
	list, err := factors.ListAuthFactors(qrdbsdk.ContextWithTenant(ctx, tenantID),
		&qrdbtransport.AuthFactorListRequest{UserID: userID})
	if err != nil {
		return &WebAuthnLoginFactorCheckError{TenantID: tenantID, CredentialID: lookupKey, Cause: err}
	}
	if list == nil {
		return &WebAuthnLoginFactorCheckError{TenantID: tenantID, CredentialID: lookupKey, Cause: errNoFactorListing}
	}
	want := webAuthnFactorCredential(credentialID)
	for _, factor := range list.Factors {
		if factor.Type != string(qrdbtransport.FactorTypeFIDO2) || factor.RevokedAt != nil {
			continue
		}
		if bytes.Equal(factor.Credential, want) {
			return nil
		}
	}
	return inactive
}
