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
	"errors"
	"testing"

	qrdbtransport "github.com/jeremyhahn/go-qrdb/sdk/go/transport"
	xkmssdk "github.com/jeremyhahn/go-xkms/sdk/go"
)

// listingAuthFactorClient is fakeUserAuthFactorClient with a factor listing:
// ListAuthFactors answers the configured records of the requested user, so
// the write-through can tell whether an already-enrolled factor is the
// registrant's own.
type listingAuthFactorClient struct {
	fakeUserAuthFactorClient
	factors []qrdbtransport.AuthFactorRecord
}

func (f *listingAuthFactorClient) ListAuthFactors(_ context.Context, req *qrdbtransport.AuthFactorListRequest) (*qrdbtransport.AuthFactorListResponse, error) {
	out := &qrdbtransport.AuthFactorListResponse{}
	for _, factor := range f.factors {
		if factor.UserID == req.UserID {
			out.Factors = append(out.Factors, factor)
		}
	}
	return out, nil
}

// fido2FactorRecord is an active fido2 factor of userID for credID, enrolled
// with the credential blob enrollment writes (webAuthnFactorCredential).
func fido2FactorRecord(userID uint64, credID []byte) qrdbtransport.AuthFactorRecord {
	return qrdbtransport.AuthFactorRecord{
		ID:         "factor-1",
		UserID:     userID,
		Type:       string(qrdbtransport.FactorTypeFIDO2),
		Credential: webAuthnFactorCredential(credID),
	}
}

func newHeldTestWriteThrough(t *testing.T, inner xkmssdk.WebAuthnCredentialStore, factors *listingAuthFactorClient) *webAuthnFactorWriteThrough {
	t.Helper()
	_, users, _ := newTestWriteThrough(t, factors)
	seedUser(t, users, 7, "bob@example.com", "bob's key")
	seedUser(t, users, 42, "alice@example.com", "alice's key")
	wt, err := newWebAuthnFactorWriteThrough(inner, users, factors, recorderOf(factors), testWriteThroughTenant, permissiveTestGate(), nil)
	if err != nil {
		t.Fatalf("newWebAuthnFactorWriteThrough: %v", err)
	}
	return wt
}

// TestWriteThroughSave_RefusesCredentialHeldByAnotherAccountWithFactorListing proves a second
// account cannot overwrite a credential ID the first one holds: the upsert
// store would replace user 7's credential with user 42's.
func TestWriteThroughSave_RefusesCredentialHeldByAnotherAccountWithFactorListing(t *testing.T) {
	t.Parallel()
	credID := []byte{1, 2, 3}
	inner := newStubCredentialStore()
	if err := inner.Save(context.Background(), testCredential(7, credID)); err != nil {
		t.Fatalf("seed credential: %v", err)
	}
	factors := &listingAuthFactorClient{factors: []qrdbtransport.AuthFactorRecord{fido2FactorRecord(7, credID)}}
	wt := newHeldTestWriteThrough(t, inner, factors)

	err := wt.Save(context.Background(), testCredential(42, credID))
	var held *WebAuthnCredentialOwnedElsewhereError
	if !errors.As(err, &held) {
		t.Fatalf("error = %v, want *WebAuthnCredentialOwnedElsewhereError", err)
	}
	if held.CredentialID != webAuthnCredentialLookupKey(credID) {
		t.Errorf("held = %+v, want the credential's lookup key", held)
	}
	if held.Compensated {
		t.Error("nothing was written, so nothing may be reported as rolled back")
	}
	stored, gerr := inner.GetByCredentialID(context.Background(), credID)
	if gerr != nil {
		t.Fatalf("the first account's credential must survive: %v", gerr)
	}
	if !bytes.Equal(stored.UserID, testUserHandle(7)) {
		t.Errorf("stored user handle = %x, want user 7's", stored.UserID)
	}
	if n := len(factors.addedRequests()); n != 0 {
		t.Errorf("no factor may be enrolled for a held credential, got %d", n)
	}
	if len(inner.deletes) != 0 {
		t.Errorf("no delete may be issued for another account's credential, got %d", len(inner.deletes))
	}
}

// TestWriteThroughSave_RefusesFactorHeldByAnotherAccountWithFactorListing proves an
// already-enrolled answer for a factor the registrant does not own is a
// refusal, and the credential this call wrote is rolled back.
func TestWriteThroughSave_RefusesFactorHeldByAnotherAccountWithFactorListing(t *testing.T) {
	t.Parallel()
	credID := []byte{1, 2, 3}
	inner := newStubCredentialStore()
	factors := &listingAuthFactorClient{factors: []qrdbtransport.AuthFactorRecord{fido2FactorRecord(7, credID)}}
	factors.addErr = &qrdbtransport.FactorAlreadyEnrolledError{
		Type:     qrdbtransport.FactorTypeFIDO2,
		FactorID: "factor-1",
	}
	wt := newHeldTestWriteThrough(t, inner, factors)

	err := wt.Save(context.Background(), testCredential(42, credID))
	var held *WebAuthnCredentialOwnedElsewhereError
	if !errors.As(err, &held) {
		t.Fatalf("error = %v, want *WebAuthnCredentialOwnedElsewhereError", err)
	}
	if !held.Compensated {
		t.Error("the credential this registration wrote must be reported as rolled back")
	}
	if held.Error() == "" {
		t.Error("the typed error must render a message")
	}
	if _, gerr := inner.GetByCredentialID(context.Background(), credID); gerr == nil {
		t.Error("the credential of a refused registration must be gone")
	}
}

// TestWriteThroughSave_SameAccountReRegistrationStaysIdempotentWithFactorListing proves the
// already-enrolled answer for the registrant's own active factor is success.
func TestWriteThroughSave_SameAccountReRegistrationStaysIdempotentWithFactorListing(t *testing.T) {
	t.Parallel()
	credID := []byte{1, 2, 3}
	inner := newStubCredentialStore()
	factors := &listingAuthFactorClient{factors: []qrdbtransport.AuthFactorRecord{fido2FactorRecord(42, credID)}}
	factors.addErr = &qrdbtransport.FactorAlreadyEnrolledError{
		Type:     qrdbtransport.FactorTypeFIDO2,
		FactorID: "factor-1",
	}
	wt := newHeldTestWriteThrough(t, inner, factors)

	if err := wt.Save(context.Background(), testCredential(42, credID)); err != nil {
		t.Fatalf("re-registering one's own credential must succeed: %v", err)
	}
	if _, gerr := inner.GetByCredentialID(context.Background(), credID); gerr != nil {
		t.Errorf("the credential must survive an idempotent re-registration: %v", gerr)
	}
}
