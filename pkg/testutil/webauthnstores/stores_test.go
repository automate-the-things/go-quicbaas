// Copyright (c) 2025 Jeremy Hahn
// Copyright (c) 2025 Automate The Things, LLC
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

package webauthnstores

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	qrdbtransport "github.com/jeremyhahn/go-qrdb/sdk/go/transport"
	xkmssdk "github.com/jeremyhahn/go-xkms/sdk/go"
)

// TestNewStores_UserAndCredentialRoundTrip: a user created through the
// adapter is found by email, a credential saved for it is listed under it, and
// the same credential ID cannot be claimed twice.
func TestNewStores_UserAndCredentialRoundTrip(t *testing.T) {
	ctx := context.Background()
	s := NewStores(t)

	user, err := s.Users.Create(ctx, "alice@example.com", "Alice")
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	got, err := s.Users.GetByEmail(ctx, "alice@example.com")
	if err != nil {
		t.Fatalf("GetByEmail: %v", err)
	}
	if !bytes.Equal(got.WebAuthnID(), user.WebAuthnID()) {
		t.Fatalf("GetByEmail returned handle %x, want %x", got.WebAuthnID(), user.WebAuthnID())
	}

	cred := &xkmssdk.WebAuthnCredential{ID: []byte("cred-1"), UserID: user.WebAuthnID(), PublicKey: []byte("pk")}
	if err := s.Credentials.Save(ctx, cred); err != nil {
		t.Fatalf("Save: %v", err)
	}
	// go-xkms/sdk/go at the pinned tag does not re-export
	// webauthn.ErrCredentialAlreadyExists, so match its text (docs/00 L3).
	if err := s.Credentials.Save(ctx, cred); err == nil || !strings.Contains(err.Error(), "credential already exists") {
		t.Fatalf("second Save = %v, want ErrCredentialAlreadyExists", err)
	}
	listed, err := s.Credentials.GetByUserID(ctx, user.WebAuthnID())
	if err != nil {
		t.Fatalf("GetByUserID: %v", err)
	}
	if len(listed) != 1 || !bytes.Equal(listed[0].ID, cred.ID) {
		t.Fatalf("GetByUserID = %d credentials, want the one saved", len(listed))
	}
}

// TestUserClient_UpdateMovesTheEmailIndex: a rename through the user client
// moves the email lookup with the record, and records stay tenant scoped.
func TestUserClient_UpdateMovesTheEmailIndex(t *testing.T) {
	ctx := context.Background()
	c := NewUserClient()

	created, err := c.CreateUser(ctx, &qrdbtransport.CreateUserRequest{Email: "old@example.com", TenantID: SystemTenant})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	if _, err := c.UpdateUser(ctx, &qrdbtransport.UpdateUserRequest{ID: created.ID, Email: "new@example.com"}); err != nil {
		t.Fatalf("UpdateUser: %v", err)
	}
	moved, err := c.GetUserByEmail(ctx, SystemTenant, "NEW@example.com")
	if err != nil || moved.ID != created.ID {
		t.Fatalf("GetUserByEmail(new) = %v, %v; want id %d", moved, err, created.ID)
	}
	var notFound *qrdbtransport.UserNotFoundError
	if _, err := c.GetUserByEmail(ctx, SystemTenant, "old@example.com"); !errors.As(err, &notFound) {
		t.Fatalf("GetUserByEmail(old) = %v, want UserNotFoundError", err)
	}
	if _, err := c.GetUserByEmail(ctx, "other", "new@example.com"); !errors.As(err, &notFound) {
		t.Fatalf("GetUserByEmail(other tenant) = %v, want UserNotFoundError", err)
	}
	var unsupported *UnsupportedError
	if _, err := c.AddCertBinding(ctx, created.ID, "thumb", 0); !errors.As(err, &unsupported) {
		t.Fatalf("AddCertBinding = %v, want UnsupportedError", err)
	}
}
