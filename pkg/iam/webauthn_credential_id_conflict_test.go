package iam

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	qrdbtransport "github.com/jeremyhahn/go-qrdb/sdk/go/transport"
	xkmswebauthn "github.com/jeremyhahn/go-xkms/pkg/webauthn"
)

// =============================================================================
// A credential ID already held by another account is refused (#2887)
//
// qrdb's fido2 lookup index is unique per (type, credential), so a duplicate
// enrollment answers "already enrolled" whoever holds the factor. The
// write-through used to read that answer as success, so a registrant could
// complete a ceremony for a credential ID that logs in as somebody else. Only
// a factor the registrant itself holds makes a re-registration idempotent.
// =============================================================================

// uniqueFactorClient models qrdb's unique fido2 lookup index: an enrollment
// whose (type, credential) is already stored, for any user, is refused with
// FactorAlreadyEnrolledError naming the existing factor.
type uniqueFactorClient struct {
	reapableFactorClient
}

func (f *uniqueFactorClient) AddAuthFactor(ctx context.Context, req *qrdbtransport.AuthFactorAddRequest) (*qrdbtransport.AuthFactorAddResponse, error) {
	for _, record := range f.stored {
		if record.Type == req.Type && bytes.Equal(record.Credential, req.Credential) {
			return nil, &qrdbtransport.FactorAlreadyEnrolledError{
				Type:     qrdbtransport.FactorType(req.Type),
				FactorID: record.ID,
			}
		}
	}
	resp, err := f.reapableFactorClient.AddAuthFactor(ctx, req)
	if err != nil {
		return nil, err
	}
	// Give every stored factor its own id, so a test can tell them apart.
	id := "factor-" + strings.Repeat("x", len(f.stored))
	f.stored[len(f.stored)-1].ID = id
	resp.Factor.ID = id
	return resp, nil
}

// AddAttested routes the recorder path through this fake's AddAuthFactor, so
// the uniqueness check applies to the path the write-through takes.
func (f *uniqueFactorClient) AddAttested(ctx context.Context, userID uint64, factor *qrdbsdk.AuthFactor, attestation qrdbsdk.VerifiedAttestation) error {
	if !attestation.Level.Valid() {
		return &qrdbsdk.InvalidAttestationError{Level: attestation.Level}
	}
	f.recordAttested(attestation)
	_, err := f.AddAuthFactor(ctx, attestedAddRequest(userID, factor, attestation))
	return err
}

// nilCredentialStore answers a credential lookup with neither a credential nor
// an error: a store whose answer says nothing about who holds the ID.
type nilCredentialStore struct {
	xkmswebauthn.CredentialStore
}

func (nilCredentialStore) GetByCredentialID(context.Context, []byte) (*xkmswebauthn.Credential, error) {
	return nil, nil
}

// nilListFactorClient answers a factor listing with neither factors nor an
// error.
type nilListFactorClient struct {
	uniqueFactorClient
}

func (*nilListFactorClient) ListAuthFactors(context.Context, *qrdbtransport.AuthFactorListRequest) (*qrdbtransport.AuthFactorListResponse, error) {
	return nil, nil
}

func (f *nilListFactorClient) AddAttested(ctx context.Context, userID uint64, factor *qrdbsdk.AuthFactor, attestation qrdbsdk.VerifiedAttestation) error {
	return f.uniqueFactorClient.AddAttested(ctx, userID, factor, attestation)
}

// fido2Record is a factor already enrolled for owner under credID's login key.
func fido2Record(id string, owner uint64, credID []byte) qrdbtransport.AuthFactorRecord {
	return qrdbtransport.AuthFactorRecord{
		ID:         id,
		UserID:     owner,
		Type:       string(qrdbtransport.FactorTypeFIDO2),
		Credential: webAuthnFactorCredential(credID),
	}
}

func newConflictWriteThrough(t *testing.T, factors qrdbtransport.UserAuthFactorClient) (*webAuthnFactorWriteThrough, *xkmswebauthn.MemoryUserStore, xkmswebauthn.CredentialStore) {
	t.Helper()
	wt, users, creds := newTestWriteThrough(t, factors)
	seedUser(t, users, 7, "bob@example.com", "bob's key")
	seedUser(t, users, 42, "alice@example.com", "alice's yubikey")
	return wt, users, creds
}

// TestWriteThroughSave_RefusesFactorHeldByAnotherAccount: the factor store
// already binds the credential ID to account 7, and account 42 registers it on
// a relying party whose credential store does not hold it yet. The ceremony is
// refused, the credential it wrote is rolled back, and account 7's factor is
// left alone.
func TestWriteThroughSave_RefusesFactorHeldByAnotherAccount(t *testing.T) {
	credID := []byte{0x21, 0x22, 0x23}
	factors := &uniqueFactorClient{}
	factors.stored = []qrdbtransport.AuthFactorRecord{fido2Record("factor-bob", 7, credID)}
	wt, _, creds := newConflictWriteThrough(t, factors)

	err := wt.Save(context.Background(), testCredential(42, credID))
	var held *WebAuthnCredentialHeldError
	if !errors.As(err, &held) {
		t.Fatalf("Save err = %v, want *WebAuthnCredentialHeldError", err)
	}
	if held.UserID != 42 || !held.Compensated {
		t.Errorf("held = %+v, want UserID 42 and Compensated", held)
	}
	if _, gErr := creds.GetByCredentialID(context.Background(), credID); !errors.Is(gErr, xkmswebauthn.ErrCredentialNotFound) {
		t.Errorf("the refused registration's credential was not rolled back (lookup err = %v)", gErr)
	}
	if len(factors.removed) != 0 {
		t.Errorf("removed factors %v, want none: the other account's factor is not ours to revoke", factors.removed)
	}
	if len(factors.stored) != 1 || factors.stored[0].UserID != 7 {
		t.Errorf("factor store = %+v, want only account 7's factor", factors.stored)
	}
}

// TestWriteThroughSave_RefusesCredentialHeldByAnotherAccount: the credential
// store already holds the ID for account 7. Account 42's registration is
// refused before anything is written, so account 7's credential is neither
// overwritten nor deleted.
func TestWriteThroughSave_RefusesCredentialHeldByAnotherAccount(t *testing.T) {
	credID := []byte{0x31, 0x32, 0x33}
	factors := &uniqueFactorClient{}
	wt, _, creds := newConflictWriteThrough(t, factors)
	if err := wt.Save(context.Background(), testCredential(7, credID)); err != nil {
		t.Fatalf("account 7's registration: %v", err)
	}

	err := wt.Save(context.Background(), testCredential(42, credID))
	var held *WebAuthnCredentialHeldError
	if !errors.As(err, &held) {
		t.Fatalf("Save err = %v, want *WebAuthnCredentialHeldError", err)
	}
	if held.Compensated {
		t.Errorf("held.Compensated = true, want false: nothing was written")
	}
	stored, gErr := creds.GetByCredentialID(context.Background(), credID)
	if gErr != nil {
		t.Fatalf("account 7's credential is gone: %v", gErr)
	}
	if !bytes.Equal(stored.UserID, testUserHandle(7)) {
		t.Errorf("credential now belongs to handle %x, want account 7's", stored.UserID)
	}
	if got := len(factors.addedRequests()); got != 1 {
		t.Errorf("enrollments attempted = %d, want 1 (account 7's only)", got)
	}
	if len(factors.stored) != 1 || factors.stored[0].UserID != 7 {
		t.Errorf("factor store = %+v, want only account 7's factor", factors.stored)
	}
}

// TestWriteThroughSave_SameAccountReRegistrationStaysIdempotent: the same
// account registering the same credential again, on another relying party over
// the same factor store, completes and keeps its one factor; another account
// registering it there is refused and rolled back.
func TestWriteThroughSave_SameAccountReRegistrationStaysIdempotent(t *testing.T) {
	credID := []byte{0x41, 0x42, 0x43}
	factors := &uniqueFactorClient{}
	// Three relying parties over one factor store: quicbaas's own surface and
	// two composed ones, each with its own credential store.
	surface := func() (*webAuthnFactorWriteThrough, xkmswebauthn.CredentialStore) {
		wt, _, creds := newConflictWriteThrough(t, factors)
		return wt, creds
	}
	first, _ := surface()
	if err := first.Save(context.Background(), testCredential(42, credID)); err != nil {
		t.Fatalf("first registration: %v", err)
	}
	again, againCreds := surface()
	if err := again.Save(context.Background(), testCredential(42, credID)); err != nil {
		t.Fatalf("the same account re-registering the credential: %v", err)
	}
	if _, err := againCreds.GetByCredentialID(context.Background(), credID); err != nil {
		t.Errorf("credential lost after an idempotent re-registration: %v", err)
	}
	other, otherCreds := surface()
	var held *WebAuthnCredentialHeldError
	if err := other.Save(context.Background(), testCredential(7, credID)); !errors.As(err, &held) {
		t.Fatalf("another account registering the credential: err = %v, want *WebAuthnCredentialHeldError", err)
	}
	if _, err := otherCreds.GetByCredentialID(context.Background(), credID); !errors.Is(err, xkmswebauthn.ErrCredentialNotFound) {
		t.Errorf("the refused account's credential was not rolled back (lookup err = %v)", err)
	}
	if len(factors.stored) != 1 || factors.stored[0].UserID != 42 {
		t.Errorf("factor store = %+v, want one factor for account 42", factors.stored)
	}
	if len(factors.removed) != 0 {
		t.Errorf("removed factors %v, want none", factors.removed)
	}
}

// TestWriteThroughSave_OwnFactorOnAnotherSurfaceStaysIdempotent: the factor
// store already binds the ID to the registrant (enrolled through the other
// relying party), and this surface's credential store does not hold it yet.
// The registration completes and the credential stays.
func TestWriteThroughSave_OwnFactorOnAnotherSurfaceStaysIdempotent(t *testing.T) {
	credID := []byte{0x51, 0x52, 0x53}
	factors := &uniqueFactorClient{}
	factors.stored = []qrdbtransport.AuthFactorRecord{fido2Record("factor-alice", 42, credID)}
	wt, _, creds := newConflictWriteThrough(t, factors)

	if err := wt.Save(context.Background(), testCredential(42, credID)); err != nil {
		t.Fatalf("Save: %v", err)
	}
	if _, err := creds.GetByCredentialID(context.Background(), credID); err != nil {
		t.Errorf("credential not persisted: %v", err)
	}
}

// TestWriteThroughSave_UnreadableFactorOwnerFailsClosed: when the registrant's
// factors cannot be listed, a duplicate cannot be shown to be the registrant's
// own, so the registration is refused and the credential it wrote rolled back.
func TestWriteThroughSave_UnreadableFactorOwnerFailsClosed(t *testing.T) {
	credID := []byte{0x61, 0x62, 0x63}
	listErr := errors.New("factor store unavailable")
	factors := &uniqueFactorClient{}
	factors.stored = []qrdbtransport.AuthFactorRecord{fido2Record("factor-alice", 42, credID)}
	factors.listErr = listErr
	wt, _, creds := newConflictWriteThrough(t, factors)

	err := wt.Save(context.Background(), testCredential(42, credID))
	var enrollErr *WebAuthnFactorEnrollError
	if !errors.As(err, &enrollErr) || !errors.Is(err, listErr) {
		t.Fatalf("Save err = %v, want a *WebAuthnFactorEnrollError carrying the list failure", err)
	}
	if !enrollErr.Compensated {
		t.Errorf("Compensated = false, want the new credential rolled back")
	}
	if _, gErr := creds.GetByCredentialID(context.Background(), credID); !errors.Is(gErr, xkmswebauthn.ErrCredentialNotFound) {
		t.Errorf("credential survived a refused registration (lookup err = %v)", gErr)
	}
}

// TestWriteThroughSave_FactorListingWithNoAnswerFailsClosed: a listing that
// answers nothing cannot show the duplicate is the registrant's own, so the
// registration is refused and rolled back.
func TestWriteThroughSave_FactorListingWithNoAnswerFailsClosed(t *testing.T) {
	credID := []byte{0x65, 0x66}
	factors := &nilListFactorClient{}
	factors.stored = []qrdbtransport.AuthFactorRecord{fido2Record("factor-alice", 42, credID)}
	wt, _, creds := newConflictWriteThrough(t, factors)

	err := wt.Save(context.Background(), testCredential(42, credID))
	var enrollErr *WebAuthnFactorEnrollError
	if !errors.As(err, &enrollErr) || !errors.Is(err, errNoFactorListing) {
		t.Fatalf("Save err = %v, want a *WebAuthnFactorEnrollError carrying errNoFactorListing", err)
	}
	if _, gErr := creds.GetByCredentialID(context.Background(), credID); !errors.Is(gErr, xkmswebauthn.ErrCredentialNotFound) {
		t.Errorf("credential survived a refused registration (lookup err = %v)", gErr)
	}
}

// TestWriteThroughSave_CredentialLookupWithNoAnswerFailsClosed: a credential
// store that answers neither a credential nor not-found says nothing about who
// holds the ID, so the registration is refused before it writes.
func TestWriteThroughSave_CredentialLookupWithNoAnswerFailsClosed(t *testing.T) {
	factors := &uniqueFactorClient{}
	users := xkmswebauthn.NewMemoryUserStore()
	seedUser(t, users, 42, "alice@example.com", "alice's yubikey")
	inner := nilCredentialStore{CredentialStore: xkmswebauthn.NewMemoryCredentialStore()}
	wt, err := newWebAuthnFactorWriteThrough(inner, users, factors, recorderOf(factors), testWriteThroughTenant, permissiveTestGate(), nil)
	if err != nil {
		t.Fatalf("newWebAuthnFactorWriteThrough: %v", err)
	}

	err = wt.Save(context.Background(), testCredential(42, []byte{0x71, 0x72}))
	var snapshot *WebAuthnCredentialSnapshotError
	if !errors.As(err, &snapshot) {
		t.Fatalf("Save err = %v, want *WebAuthnCredentialSnapshotError", err)
	}
	if got := len(factors.addedRequests()); got != 0 {
		t.Errorf("enrollments attempted = %d, want 0", got)
	}
}

// TestWebAuthnCredentialHeldError_Message keeps the refusal readable and
// free of the other account's identity.
func TestWebAuthnCredentialHeldError_Message(t *testing.T) {
	msg := (&WebAuthnCredentialHeldError{CredentialID: "abc", UserID: 42, Compensated: true}).Error()
	for _, want := range []string{"another account", "user 42", "credential abc", "rolled back"} {
		if !strings.Contains(msg, want) {
			t.Errorf("message %q lacks %q", msg, want)
		}
	}
	if (*WebAuthnCredentialHeldError)(nil).Error() == "" {
		t.Error("nil error has an empty message")
	}
}
