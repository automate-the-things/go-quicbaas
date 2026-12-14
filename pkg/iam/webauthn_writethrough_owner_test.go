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
	"fmt"
	"testing"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	qrdbtransport "github.com/jeremyhahn/go-qrdb/sdk/go/transport"
	xkmswebauthn "github.com/jeremyhahn/go-xkms/pkg/webauthn"
)

// A credential id is bound to one account. Registration refuses an id another
// account already holds, in the xkms credential store or in qrdb's factor
// store, and leaves nothing behind (go-quicbaas#2887).

// newOwnerTestWriteThrough builds a write-through over the upsert stub store,
// the production semantics, with users 7 and 42 seeded.
func newOwnerTestWriteThrough(t *testing.T, factors *fakeUserAuthFactorClient) (*webAuthnFactorWriteThrough, *stubCredentialStore) {
	t.Helper()
	users := xkmswebauthn.NewMemoryUserStore()
	inner := newStubCredentialStore()
	wt, err := newWebAuthnFactorWriteThrough(inner, users, factors, recorderOf(factors), testWriteThroughTenant, permissiveTestGate(), nil)
	if err != nil {
		t.Fatalf("newWebAuthnFactorWriteThrough: %v", err)
	}
	seedUser(t, users, 7, "bob@example.com", "bob's key")
	seedUser(t, users, 42, "alice@example.com", "alice's key")
	return wt, inner
}

func fido2Record(id string, userID uint64, credID []byte) qrdbtransport.AuthFactorRecord {
	return qrdbtransport.AuthFactorRecord{
		ID:         id,
		UserID:     userID,
		Type:       string(qrdbtransport.FactorTypeFIDO2),
		Credential: webAuthnFactorCredential(credID),
	}
}

func TestWriteThroughSave_RefusesCredentialStoredForAnotherAccount(t *testing.T) {
	factors := &fakeUserAuthFactorClient{}
	wt, inner := newOwnerTestWriteThrough(t, factors)

	credID := []byte{9, 8, 7, 6}
	if err := inner.Save(context.Background(), testCredential(7, credID)); err != nil {
		t.Fatalf("seed credential: %v", err)
	}

	err := wt.Save(context.Background(), testCredential(42, credID))
	var held *WebAuthnCredentialHeldError
	if !errors.As(err, &held) {
		t.Fatalf("error = %v (%T), want *WebAuthnCredentialHeldError", err, err)
	}
	if held.UserID != 42 || held.Compensated {
		t.Errorf("held = %+v, want the registrant 42 and nothing to roll back", held)
	}
	if n := len(factors.addedRequests()); n != 0 {
		t.Errorf("no factor may be enrolled, got %d", n)
	}
	if len(inner.deletes) != 0 {
		t.Errorf("the other account's credential must not be deleted, got %d deletes", len(inner.deletes))
	}
	kept, gerr := inner.GetByCredentialID(context.Background(), credID)
	if gerr != nil {
		t.Fatalf("the other account's credential must survive: %v", gerr)
	}
	if !bytes.Equal(kept.UserID, testUserHandle(7)) {
		t.Errorf("the stored credential now belongs to %x, want account 7", kept.UserID)
	}
}

func TestWriteThroughSave_RefusesFactorHeldByAnotherAccount(t *testing.T) {
	credID := []byte{1, 1, 2, 3, 5}
	for _, tc := range []struct {
		name string
		err  error
	}{
		{"transport shape", &qrdbtransport.FactorAlreadyEnrolledError{Type: qrdbtransport.FactorTypeFIDO2, FactorID: "f-bob"}},
		{"sdk sentinel, wrapped", fmt.Errorf("add: %w", qrdbsdk.ErrFactorAlreadyExists)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			factors := &fakeUserAuthFactorClient{
				addErr: tc.err,
				listed: []qrdbtransport.AuthFactorRecord{
					fido2Record("f-bob", 7, credID),
					// The registrant's own factor for a different id does
					// not make the id theirs.
					fido2Record("f-alice", 42, []byte{4, 4}),
				},
			}
			wt, inner := newOwnerTestWriteThrough(t, factors)

			err := wt.Save(context.Background(), testCredential(42, credID))
			var held *WebAuthnCredentialHeldError
			if !errors.As(err, &held) {
				t.Fatalf("error = %v (%T), want *WebAuthnCredentialHeldError", err, err)
			}
			if !held.Compensated {
				t.Error("the credential this registration wrote must be rolled back")
			}
			if _, gerr := inner.GetByCredentialID(context.Background(), credID); !errors.Is(gerr, xkmswebauthn.ErrCredentialNotFound) {
				t.Errorf("credential after refusal: %v, want not found", gerr)
			}
		})
	}
}

func TestWriteThroughSave_SameAccountSentinelIsIdempotent(t *testing.T) {
	credID := []byte{3, 1, 4}
	factors := &fakeUserAuthFactorClient{
		addErr: qrdbsdk.ErrFactorAlreadyExists,
		listed: []qrdbtransport.AuthFactorRecord{fido2Record("f-alice", 42, credID)},
	}
	wt, inner := newOwnerTestWriteThrough(t, factors)

	if err := wt.Save(context.Background(), testCredential(42, credID)); err != nil {
		t.Fatalf("re-registering the account's own credential must succeed: %v", err)
	}
	if len(inner.deletes) != 0 {
		t.Errorf("an idempotent re-registration must not roll back, got %d deletes", len(inner.deletes))
	}
}

func TestWriteThroughSave_OwnerLookupFailureFailsClosed(t *testing.T) {
	listErr := errors.New("qrdb unavailable")
	factors := &fakeUserAuthFactorClient{
		addErr:  &qrdbtransport.FactorAlreadyEnrolledError{Type: qrdbtransport.FactorTypeFIDO2, FactorID: "f-1"},
		listErr: listErr,
	}
	wt, inner := newOwnerTestWriteThrough(t, factors)

	credID := []byte{2, 7, 1, 8}
	err := wt.Save(context.Background(), testCredential(42, credID))
	var enrollErr *WebAuthnFactorEnrollError
	if !errors.As(err, &enrollErr) {
		t.Fatalf("error = %v (%T), want *WebAuthnFactorEnrollError", err, err)
	}
	if !errors.Is(err, listErr) {
		t.Errorf("error must carry the lookup failure, got %v", err)
	}
	if !enrollErr.Compensated {
		t.Error("the credential this registration wrote must be rolled back")
	}
	if _, gerr := inner.GetByCredentialID(context.Background(), credID); !errors.Is(gerr, xkmswebauthn.ErrCredentialNotFound) {
		t.Errorf("credential after refusal: %v, want not found", gerr)
	}
}

func TestWebAuthnCredentialHeldError_Render(t *testing.T) {
	var nilErr *WebAuthnCredentialHeldError
	if nilErr.Error() == "" {
		t.Error("a nil error must still render")
	}
	msg := (&WebAuthnCredentialHeldError{CredentialID: "AQID", UserID: 42, Compensated: true}).Error()
	for _, want := range []string{"another account", "user 42", "AQID", "rolled back"} {
		if !bytes.Contains([]byte(msg), []byte(want)) {
			t.Errorf("message %q lacks %q", msg, want)
		}
	}
}
