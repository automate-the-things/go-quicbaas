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
	"testing"

	"github.com/jeremyhahn/go-xkms/pkg/webauthn"
	xkmssdk "github.com/jeremyhahn/go-xkms/sdk/go"
)

// SystemTenant is the tenant NewStores scopes its adapter to.
const SystemTenant = "system"

// Stores is one adapter pair and the in-memory user client under it.
type Stores struct {
	Users       webauthn.UserStore
	Credentials webauthn.CredentialStore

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
	users, creds, err := webauthn.NewQRDBUserStoreAdapter(webauthn.QRDBUserStoreOptions{
		Users:      client,
		DAOFactory: factory,
		TenantID:   tenantID,
	})
	if err != nil {
		t.Fatalf("webauthnstores: NewQRDBUserStoreAdapter: %v", err)
	}
	return &Stores{Users: users, Credentials: creds, UserClient: client}
}
