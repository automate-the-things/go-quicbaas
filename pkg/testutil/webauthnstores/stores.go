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

// Package webauthnstores builds the WebAuthn user and credential store pair
// the server wires, xkms's qrdb-backed adapter, over in-memory stand-ins for
// go-qrdb: a UserClient held in a map and a DAO factory over memory storage.
// Tests use it where they need real store behaviour without a qrdb node.
package webauthnstores

import (
	"context"
	"sync"
	"testing"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	xkmssdk "github.com/jeremyhahn/go-xkms/sdk/go"
)

// UserStore is go-xkms's WebAuthn user store, spelled with go-xkms/sdk/go's
// types (docs/00 L3): the SDK at the pinned tag re-exports the user and the
// adapter that builds the store, not the interface itself. Its method set is
// UserStore's, so a value of either type assigns to the other.
type UserStore interface {
	GetByID(ctx context.Context, userID []byte) (xkmssdk.WebAuthnUser, error)
	GetByEmail(ctx context.Context, email string) (xkmssdk.WebAuthnUser, error)
	GetByUsername(ctx context.Context, username string) (xkmssdk.WebAuthnUser, error)
	Create(ctx context.Context, email, displayName string) (xkmssdk.WebAuthnUser, error)
	Save(ctx context.Context, user xkmssdk.WebAuthnUser) error
	Delete(ctx context.Context, userID []byte) error
}

// SystemTenant is the tenant NewStores scopes its adapter to.
const SystemTenant = "system"

// Stores is one adapter pair and the in-memory user client under it.
type Stores struct {
	Users       UserStore
	Credentials xkmssdk.WebAuthnCredentialStore

	// UserClient is the qrdb user client the adapter reads and writes, for
	// tests that edit a user record the way the identity store does.
	UserClient *UserClient
}

// NewStores returns an adapter pair scoped to the system tenant.
func NewStores(t testing.TB) *Stores {
	t.Helper()
	return NewTenantStores(t, SystemTenant)
}

// NewTenantStores returns an adapter pair scoped to tenantID.
func NewTenantStores(t testing.TB, tenantID string) *Stores {
	t.Helper()
	factory, err := xkmssdk.NewBackendDAOFactory(xkmssdk.NewStorageMemory())
	if err != nil {
		t.Fatalf("webauthnstores: memory DAO factory: %v", err)
	}
	client := NewUserClient()
	users, creds, err := xkmssdk.NewWebAuthnQRDBUserStoreAdapter(xkmssdk.WebAuthnQRDBUserStoreOptions{
		Users:      client,
		DAOFactory: factory,
		TenantID:   tenantID,
	})
	if err != nil {
		t.Fatalf("webauthnstores: NewQRDBUserStoreAdapter: %v", err)
	}
	registerStores(t, users, client, tenantID)
	return &Stores{Users: users, Credentials: creds, UserClient: client}
}

// storesBacking is the qrdb user client and tenant behind one Users store.
type storesBacking struct {
	client   *UserClient
	tenantID string
}

var (
	backingMu sync.Mutex
	backings  = map[UserStore]storesBacking{}
)

// registerStores records which UserClient backs users until the test ends.
func registerStores(t testing.TB, users UserStore, client *UserClient, tenantID string) {
	backingMu.Lock()
	backings[users] = storesBacking{client: client, tenantID: tenantID}
	backingMu.Unlock()
	t.Cleanup(func() {
		backingMu.Lock()
		delete(backings, users)
		backingMu.Unlock()
	})
}

// SeedAccount creates the qrdb account under id, in the tenant of the Stores
// whose Users store is users, before a test saves a WebAuthn user with that
// id: the adapter's Save updates an existing account and never creates one.
func SeedAccount(t testing.TB, users UserStore, id uint64, email, displayName string) {
	t.Helper()
	backingMu.Lock()
	b, ok := backings[users]
	backingMu.Unlock()
	if !ok {
		t.Fatal("webauthnstores: SeedAccount: users store was not built by NewStores or NewTenantStores")
	}
	b.client.Seed(id, b.tenantID, email, displayName)
}

// SetAccountLifecycle moves a seeded account to the given lifecycle state on
// the qrdb account record, which is where the pinned go-qrdb keeps it: the
// WebAuthn user store reads the state from there, not from a saved WebAuthn
// user.
func SetAccountLifecycle(t testing.TB, users UserStore, id uint64, state qrdbsdk.Lifecycle) {
	t.Helper()
	backingMu.Lock()
	b, ok := backings[users]
	backingMu.Unlock()
	if !ok {
		t.Fatal("webauthnstores: SetAccountLifecycle: users store was not built by NewStores or NewTenantStores")
	}
	if err := b.client.setLifecycle(id, state); err != nil {
		t.Fatalf("webauthnstores: SetAccountLifecycle(%d, %s): %v", id, state, err)
	}
}
