//go:build !integration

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

package server

import (
	"context"
	"errors"
	"testing"
	"time"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/kvstore"
)

// TestTenantRoutingKVStore_AuthCodeIssuanceRefusesANonAtomicStore proves an
// authorization code is not issued through a router whose resolved tenant
// store lacks guarded writes. The router itself has the guarded verbs, so a
// plain write would succeed and hand out a code the exchange could never take,
// leaving its record behind (#3671).
func TestTenantRoutingKVStore_AuthCodeIssuanceRefusesANonAtomicStore(t *testing.T) {
	plain := kvstore.NewMemory()
	storage := iam.NewBackendStorage(newTenantRoutingKVStore(newFakeStoreResolver(plain)))
	ctx := context.Background()

	err := storage.StoreAuthCode(ctx, &iam.AuthCodeData{
		Code:      "code-plain-tenant",
		ClientID:  "client-1",
		ExpiresAt: time.Now().Add(time.Minute),
	})
	if !errors.Is(err, ErrTenantStoreNotAtomic) {
		t.Fatalf("StoreAuthCode through a router over a plain store: got %v, want ErrTenantStoreNotAtomic", err)
	}
	keys, listErr := plain.List(ctx, "")
	if listErr != nil {
		t.Fatalf("List: %v", listErr)
	}
	if len(keys) != 0 {
		t.Errorf("a refused issuance left records behind: %v", keys)
	}
}

// TestTenantRoutingKVStore_AuthCodeIssuedOnAnAtomicStoreIsTaken proves the
// guarded issuance still issues where the tenant store can consume the code.
func TestTenantRoutingKVStore_AuthCodeIssuedOnAnAtomicStoreIsTaken(t *testing.T) {
	storage := iam.NewBackendStorage(newTenantRoutingKVStore(newFakeStoreResolver(qrdbsdk.NewMemoryKVStore())))
	ctx := context.Background()

	if err := storage.StoreAuthCode(ctx, &iam.AuthCodeData{
		Code:      "code-atomic-tenant",
		ClientID:  "client-1",
		ExpiresAt: time.Now().Add(time.Minute),
	}); err != nil {
		t.Fatalf("StoreAuthCode: %v", err)
	}
	taken, err := storage.TakeAuthCode(ctx, "code-atomic-tenant")
	if err != nil {
		t.Fatalf("TakeAuthCode: %v", err)
	}
	if taken.ClientID != "client-1" {
		t.Errorf("TakeAuthCode client = %q, want client-1", taken.ClientID)
	}
}
