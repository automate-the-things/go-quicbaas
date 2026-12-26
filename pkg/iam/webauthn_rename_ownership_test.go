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
	"context"
	"encoding/base64"
	"slices"
	"sort"
	"testing"

	qrdbtransport "github.com/jeremyhahn/go-qrdb/sdk/go/transport"
	xkmswebauthn "github.com/jeremyhahn/go-xkms/pkg/webauthn"
	xkmssdk "github.com/jeremyhahn/go-xkms/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/testutil/webauthnstores"
)

// =============================================================================
// go-quicbaas#582 — a rename carries the user's WebAuthn credentials
//
// These tests run against the SAME store pair the server wires:
// xkms's qrdb-backed WebAuthn adapter over a qrdb user client and a qrdb KV
// client. That choice is the point of the file. xkms also ships an
// email-KEYED backend store, and reading this product's behaviour off THAT
// one is what produced the bug: the identity store deleted a renamed user's
// passkeys to prevent an orphan the adapter it actually uses cannot produce.
//
// What the adapter does with a rename, measured here rather than assumed:
// a credential is filed under `__xkms:webauthn/users/<qrdb id>/credentials`
// and its login factor under the same uint64, while the email is only the
// index the lookup enters the qrdb user record through. qrdb moves that index
// with the record, so the new address resolves to the same id and the same
// credentials, and the old address resolves to nothing.
// =============================================================================

// =============================================================================
// Fixture
// =============================================================================

// renameFixture is the production wiring over in-memory qrdb clients: the xkms
// qrdb store pair, the fido2 write-through decorating its credential half, a
// relying party over both, and the manager the admin verbs run through.
type renameFixture struct {
	mgr     *XKMSWebAuthnManager
	creds   xkmssdk.WebAuthnCredentialStore
	users   *webauthnstores.UserClient
	factors *reapableFactorClient
	userID  uint64
}

// newRenameFixture creates one enrolled account and returns the wiring around
// it. displayName and email are the record's own fields, exactly as the
// adapter's Create writes them.
func newRenameFixture(t *testing.T, email, displayName string) *renameFixture {
	t.Helper()

	stores := webauthnstores.NewTenantStores(t, testWriteThroughTenant)
	userClient, users, creds := stores.UserClient, stores.Users, stores.Credentials

	created, err := users.Create(context.Background(), email, displayName)
	if err != nil {
		t.Fatalf("create webauthn user: %v", err)
	}

	factors := &reapableFactorClient{}
	writeThrough, err := newWebAuthnFactorWriteThrough(
		creds, users, factors, recorderOf(factors), testWriteThroughTenant, permissiveTestGate(), nil)
	if err != nil {
		t.Fatalf("newWebAuthnFactorWriteThrough: %v", err)
	}

	svc, err := xkmssdk.NewWebAuthnService(xkmssdk.WebAuthnServiceParams{
		Config: &xkmssdk.WebAuthnConfig{
			RPID:          "example.com",
			RPDisplayName: "Example",
			RPOrigins:     []string{"https://example.com"},
		},
		UserStore:       users,
		SessionStore:    xkmssdk.NewWebAuthnMemorySessionStore(),
		CredentialStore: writeThrough,
	})
	if err != nil {
		t.Fatalf("NewWebAuthnService: %v", err)
	}

	factory, err := NewWebAuthnServiceFactory(WebAuthnFactoryParams{
		Config: WebAuthnFactoryConfig{
			RPID:          "example.com",
			RPDisplayName: "Example",
			RPOrigins:     []string{"https://example.com"},
		},
		QRDB:                dummyQRDBClient,
		AttestationRecorder: recorderOf(factors),
	})
	if err != nil {
		t.Fatalf("NewWebAuthnServiceFactory: %v", err)
	}
	factory.services.Store(testWriteThroughTenant, svc)

	mgr, err := NewXKMSWebAuthnManager(factory)
	if err != nil {
		t.Fatalf("NewXKMSWebAuthnManager: %v", err)
	}

	userID, err := xkmswebauthn.UserIDFromHandle(created.WebAuthnID())
	if err != nil {
		t.Fatalf("decode webauthn handle: %v", err)
	}

	fixture := &renameFixture{mgr: mgr, creds: writeThrough, users: userClient, factors: factors, userID: userID}
	return fixture
}

// enroll registers a credential under the fixture's account through the same
// write-through the ceremony's FinishRegistration drives.
func (f *renameFixture) enroll(t *testing.T, seed byte) string {
	t.Helper()
	rawID := rawCredentialID(seed)
	if err := f.creds.Save(context.Background(), testCredential(f.userID, rawID)); err != nil {
		t.Fatalf("enroll credential %x: %v", rawID, err)
	}
	return base64.RawURLEncoding.EncodeToString(rawID)
}

// rename applies an identity edit to the qrdb record, exactly as the identity
// store's qrdb adapter does: non-empty fields replace, the record keeps its id.
func (f *renameFixture) rename(t *testing.T, req *qrdbtransport.UpdateUserRequest) {
	t.Helper()
	req.ID = f.userID
	if _, err := f.users.UpdateUser(context.Background(), req); err != nil {
		t.Fatalf("rename user: %v", err)
	}
}

// listedCredentialIDs returns the credential ids the admin listing reports for
// the address, sorted so an assertion does not depend on store iteration order.
func (f *renameFixture) listedCredentialIDs(t *testing.T, email string) []string {
	t.Helper()
	creds, err := f.mgr.ListCredentials(context.Background(), testWriteThroughTenant, email)
	if err != nil {
		t.Fatalf("ListCredentials(%q): %v", email, err)
	}
	ids := make([]string, 0, len(creds))
	for _, cred := range creds {
		ids = append(ids, cred.ID)
	}
	sort.Strings(ids)
	return ids
}

// offeredCredentialIDs returns the ids login/begin puts in allowCredentials for
// the address — the list the browser's get() is restricted to, and therefore
// the operational answer to "can this user still sign in with their passkey?".
func (f *renameFixture) offeredCredentialIDs(t *testing.T, email string) []string {
	t.Helper()
	options, err := f.mgr.BeginLogin(context.Background(), testWriteThroughTenant, email)
	if err != nil {
		t.Fatalf("BeginLogin(%q): %v", email, err)
	}
	publicKey, ok := options["publicKey"].(map[string]any)
	if !ok {
		t.Fatalf("BeginLogin(%q) returned no publicKey object: %#v", email, options)
	}
	allowed, ok := publicKey["allowCredentials"].([]any)
	if !ok {
		t.Fatalf("BeginLogin(%q) returned no allowCredentials: %#v", email, publicKey)
	}
	ids := make([]string, 0, len(allowed))
	for _, entry := range allowed {
		descriptor, ok := entry.(map[string]any)
		if !ok {
			t.Fatalf("allowCredentials entry is not an object: %#v", entry)
		}
		id, ok := descriptor["id"].(string)
		if !ok {
			t.Fatalf("allowCredentials entry has no string id: %#v", descriptor)
		}
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

// factorCredentialIDs returns the credential ids of the qrdb fido2 login
// factors enrolled for the account's USER ID — the records the unified login
// ceremony resolves an assertion against. The factor stores the raw
// credential-ID bytes (maintainer decision 2026-12-11), so each is encoded in
// base64url, the form the enrollment reports.
func (f *renameFixture) factorCredentialIDs(t *testing.T) []string {
	t.Helper()
	resp, err := f.factors.ListAuthFactors(context.Background(), &qrdbtransport.AuthFactorListRequest{UserID: f.userID})
	if err != nil {
		t.Fatalf("ListAuthFactors: %v", err)
	}
	ids := make([]string, 0, len(resp.Factors))
	for _, factor := range resp.Factors {
		ids = append(ids, base64.RawURLEncoding.EncodeToString(factor.Credential))
	}
	sort.Strings(ids)
	return ids
}

func sortedStrings(in ...string) []string {
	out := append([]string(nil), in...)
	sort.Strings(out)
	return out
}

// =============================================================================
// Tests
// =============================================================================

// TestRename_NameOnlyKeepsBothCredentials is the first regression the issue
// asks for: enroll two authenticators, change only the display name, and both
// must still be listed AND still be offered by login/begin. A display-name edit
// touches no lookup key at all, so anything it costs the user is a defect in
// the update path rather than in the store.
func TestRename_NameOnlyKeepsBothCredentials(t *testing.T) {
	t.Parallel()
	f := newRenameFixture(t, "alice@example.com", "Alice")
	first := f.enroll(t, 0x10)
	second := f.enroll(t, 0x40)
	want := sortedStrings(first, second)

	f.rename(t, &qrdbtransport.UpdateUserRequest{Name: "Alice Smith"})

	if got := f.listedCredentialIDs(t, "alice@example.com"); !slices.Equal(got, want) {
		t.Errorf("listed credentials after a name change = %v, want %v", got, want)
	}
	if got := f.offeredCredentialIDs(t, "alice@example.com"); !slices.Equal(got, want) {
		t.Errorf("login/begin offered %v after a name change, want %v", got, want)
	}
	if got := f.factorCredentialIDs(t); !slices.Equal(got, want) {
		t.Errorf("qrdb fido2 factors after a name change = %v, want %v", got, want)
	}
}

// TestRename_EmailChangeCarriesCredentialOwnership is the measurement that
// settles go-quicbaas#582. The credentials are filed under the qrdb user id, so
// changing the address the user answers to re-addresses them and re-keys
// nothing: the new address resolves the same two credentials, login/begin still
// offers them, the fido2 factors are untouched, and the OLD address resolves to
// nothing — there is no orphan for a revocation to prevent.
func TestRename_EmailChangeCarriesCredentialOwnership(t *testing.T) {
	t.Parallel()
	f := newRenameFixture(t, "old@example.com", "Alice")
	first := f.enroll(t, 0x10)
	second := f.enroll(t, 0x40)
	want := sortedStrings(first, second)

	f.rename(t, &qrdbtransport.UpdateUserRequest{
		Email:    "new@example.com",
		Username: "alice-smith",
		Name:     "Alice Smith",
	})

	if got := f.listedCredentialIDs(t, "new@example.com"); !slices.Equal(got, want) {
		t.Errorf("listed credentials under the new address = %v, want %v", got, want)
	}
	if got := f.offeredCredentialIDs(t, "new@example.com"); !slices.Equal(got, want) {
		t.Errorf("login/begin under the new address offered %v, want %v", got, want)
	}
	if got := f.factorCredentialIDs(t); !slices.Equal(got, want) {
		t.Errorf("qrdb fido2 factors after an email change = %v, want %v", got, want)
	}
	if got := f.listedCredentialIDs(t, "old@example.com"); len(got) != 0 {
		t.Errorf("the old address still resolves %v; a rename must leave nothing behind", got)
	}
}

// TestRename_OldAddressIsFreeForANewAccount closes the reason the revocation
// was introduced. The concern was that a credential left under the old address
// would land in the next registrant's excludeCredentials and make that address
// permanently unenrollable. It cannot: a new account under the old address gets
// a new qrdb id, and the credential index is keyed by id, so the newcomer
// starts with none.
func TestRename_OldAddressIsFreeForANewAccount(t *testing.T) {
	t.Parallel()
	f := newRenameFixture(t, "old@example.com", "Alice")
	f.enroll(t, 0x10)
	f.rename(t, &qrdbtransport.UpdateUserRequest{Email: "new@example.com"})

	successor, err := f.users.CreateUser(context.Background(), &qrdbtransport.CreateUserRequest{
		Username: "old@example.com",
		Email:    "old@example.com",
		Name:     "Bob",
		TenantID: testWriteThroughTenant,
	})
	if err != nil {
		t.Fatalf("create the successor account: %v", err)
	}
	if successor.ID == f.userID {
		t.Fatal("the successor must be a distinct qrdb record")
	}

	if got := f.listedCredentialIDs(t, "old@example.com"); len(got) != 0 {
		t.Errorf("the successor account inherited %v; the old address must enroll clean", got)
	}
	if _, err := f.mgr.BeginLogin(context.Background(), testWriteThroughTenant, "old@example.com"); err == nil {
		t.Error("login/begin for an account with no credentials must fail closed")
	}
}
