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
	"errors"
	"testing"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	qrdbtransport "github.com/jeremyhahn/go-qrdb/sdk/go/transport"
)

// failingFactorListClient answers every listing with err.
type failingFactorListClient struct {
	qrdbtransport.UserAuthFactorClient
	err error
}

func (c *failingFactorListClient) ListAuthFactors(context.Context, *qrdbtransport.AuthFactorListRequest) (*qrdbtransport.AuthFactorListResponse, error) {
	return nil, c.err
}

// TestCheckActiveWebAuthnLoginFactor_RevokedFactorWithReadableCredential
// enrolls a passkey, revokes its fido2 factor while the credential stays
// readable and the account stays active, and proves the login check refuses
// it, where it accepted the same credential before the revocation.
func TestCheckActiveWebAuthnLoginFactor_RevokedFactorWithReadableCredential(t *testing.T) {
	kv := newRoutingTestKV()
	kv.barrierTenant(testWriteThroughTenant)
	svc, err := qrdbsdk.NewUserAuthFactorService(qrdbsdk.UserAuthFactorServiceConfig{KV: &absentAsNilKV{routingTestKV: kv}})
	if err != nil {
		t.Fatalf("NewUserAuthFactorService: %v", err)
	}
	factors := &tenantRoutedWebAuthnFactorClient{svc: svc}
	wt, users, creds := newTestWriteThrough(t, factors)
	seedUser(t, users, 42, "alice@example.com", "alice's key")
	ctx := qrdbsdk.ContextWithTenant(context.Background(), testWriteThroughTenant)
	credID := []byte("alice-login-credential")
	cred := testCredential(42, credID)
	if err := wt.Save(ctx, cred); err != nil {
		t.Fatalf("Save: %v", err)
	}

	if err := checkActiveWebAuthnLoginFactor(ctx, factors, testWriteThroughTenant, 42, credID); err != nil {
		t.Fatalf("active factor refused: %v", err)
	}
	// Another account, another tenant and another credential are refused.
	var inactive *WebAuthnLoginFactorInactiveError
	if err := checkActiveWebAuthnLoginFactor(ctx, factors, testWriteThroughTenant, 43, credID); !errors.As(err, &inactive) {
		t.Errorf("other account err = %v, want WebAuthnLoginFactorInactiveError", err)
	}
	if err := checkActiveWebAuthnLoginFactor(ctx, factors, testWriteThroughTenant, 42, []byte("other-credential")); !errors.As(err, &inactive) {
		t.Errorf("other credential err = %v, want WebAuthnLoginFactorInactiveError", err)
	}

	// Revoke the factor only: the deletion path revokes before it deletes,
	// so a failed credential deletion leaves exactly this state.
	if err := wt.revokeFactor(ctx, cred); err != nil {
		t.Fatalf("revokeFactor: %v", err)
	}
	if _, err := creds.GetByCredentialID(ctx, credID); err != nil {
		t.Fatalf("the credential must stay readable for this case: %v", err)
	}
	err = checkActiveWebAuthnLoginFactor(ctx, factors, testWriteThroughTenant, 42, credID)
	if !errors.As(err, &inactive) {
		t.Fatalf("revoked factor err = %v, want WebAuthnLoginFactorInactiveError", err)
	}
	if inactive.UserID != 42 || inactive.TenantID != testWriteThroughTenant {
		t.Errorf("inactive error names user %d tenant %q", inactive.UserID, inactive.TenantID)
	}
}

// TestCheckActiveWebAuthnLoginFactor_UnreadableStoreFailsClosed proves a
// factor store that cannot be read refuses the login as unavailable, and
// empty inputs refuse it as inactive.
func TestCheckActiveWebAuthnLoginFactor_UnreadableStoreFailsClosed(t *testing.T) {
	storeErr := errors.New("qrdb unavailable")
	err := checkActiveWebAuthnLoginFactor(context.Background(), &failingFactorListClient{err: storeErr}, "acme", 42, []byte("c"))
	var check *WebAuthnLoginFactorCheckError
	if !errors.As(err, &check) || !errors.Is(err, storeErr) {
		t.Fatalf("err = %v, want WebAuthnLoginFactorCheckError wrapping the store error", err)
	}
	if err := checkActiveWebAuthnLoginFactor(context.Background(), nil, "acme", 42, []byte("c")); !errors.As(err, &check) {
		t.Errorf("nil factor client err = %v, want WebAuthnLoginFactorCheckError", err)
	}
	var inactive *WebAuthnLoginFactorInactiveError
	for name, call := range map[string]func() error{
		"no tenant":     func() error { return checkActiveWebAuthnLoginFactor(context.Background(), nil, "", 42, []byte("c")) },
		"no user":       func() error { return checkActiveWebAuthnLoginFactor(context.Background(), nil, "acme", 0, []byte("c")) },
		"no credential": func() error { return checkActiveWebAuthnLoginFactor(context.Background(), nil, "acme", 42, nil) },
	} {
		if err := call(); !errors.As(err, &inactive) {
			t.Errorf("%s: err = %v, want WebAuthnLoginFactorInactiveError", name, err)
		}
	}
	var nilFactory *WebAuthnServiceFactory
	if err := nilFactory.CheckActiveLoginFactor(context.Background(), "acme", 42, []byte("c")); !errors.As(err, &check) {
		t.Errorf("factory without qrdb err = %v, want WebAuthnLoginFactorCheckError", err)
	}
}
