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
)

// unbindAfterCreateKV removes key right after a guarded create finds it
// bound, the way the owner unregistering between a registration's create and
// its next call does.
type unbindAfterCreateKV struct {
	*hrdTestStore
	key   string
	armed bool
}

func (k *unbindAfterCreateKV) PutIfAbsent(ctx context.Context, key string, value []byte) (bool, error) {
	stored, err := k.hrdTestStore.PutIfAbsent(ctx, key, value)
	if err == nil && !stored && k.armed && key == k.key {
		k.armed = false
		delete(k.data, key)
	}
	return stored, err
}

// staleOwnerReadKV answers Get for key with a former owner, the way a read
// from a lagging replica does, while the guarded verbs see the current one.
type staleOwnerReadKV struct {
	*hrdTestStore
	key   string
	stale string
}

func (k *staleOwnerReadKV) Get(ctx context.Context, key string) ([]byte, error) {
	if key == k.key {
		return []byte(k.stale), nil
	}
	return k.hrdTestStore.Get(ctx, key)
}

// A binding removed between the guarded create and the next call does not
// fail the registration: the create runs again and binds the name.
func TestHomeRealmRegister_BindingRemovedAfterCreate(t *testing.T) {
	ctx := context.Background()
	key := hrdDomainKey("moved.example")
	store := &unbindAfterCreateKV{hrdTestStore: newHRDStore().(*hrdTestStore), key: key}
	dir, err := NewHomeRealmDirectory(store)
	if err != nil {
		t.Fatalf("NewHomeRealmDirectory: %v", err)
	}
	if err := dir.RegisterDomain(ctx, "tenant-old", "moved.example"); err != nil {
		t.Fatalf("RegisterDomain(tenant-old): %v", err)
	}

	store.armed = true
	if err := dir.RegisterDomain(ctx, "tenant-new", "moved.example"); err != nil {
		t.Fatalf("RegisterDomain(tenant-new) after the owner unbound: %v, want nil", err)
	}
	if store.armed {
		t.Fatal("the binding was never removed between the calls")
	}
	if got := string(store.data[key]); got != "tenant-new" {
		t.Fatalf("stored owner = %q, want tenant-new", got)
	}
}

// A read naming a former owner never gives that former owner success while
// another tenant holds the name.
func TestHomeRealmRegister_StaleOwnerReadIsNotSuccess(t *testing.T) {
	ctx := context.Background()
	key := hrdHostKey("login.held.example")
	store := &staleOwnerReadKV{hrdTestStore: newHRDStore().(*hrdTestStore), key: key, stale: "tenant-former"}
	dir, err := NewHomeRealmDirectory(store)
	if err != nil {
		t.Fatalf("NewHomeRealmDirectory: %v", err)
	}
	if err := dir.RegisterHost(ctx, "tenant-current", "login.held.example"); err != nil {
		t.Fatalf("RegisterHost(tenant-current): %v", err)
	}

	err = dir.RegisterHost(ctx, "tenant-former", "login.held.example")
	if err == nil {
		t.Fatal("RegisterHost(tenant-former) succeeded on a stale read while tenant-current holds the name")
	}
	var contended *HRDRegistrationContendedError
	if !errors.As(err, &contended) {
		t.Fatalf("RegisterHost(tenant-former) = %v, want *HRDRegistrationContendedError", err)
	}
	if got := string(store.data[key]); got != "tenant-current" {
		t.Fatalf("stored owner = %q, want tenant-current", got)
	}

	// The current owner re-registering is confirmed by the guarded swap.
	if err := dir.RegisterHost(ctx, "tenant-current", "login.held.example"); err != nil {
		t.Fatalf("RegisterHost(tenant-current) again: %v, want nil", err)
	}
}

// A failing read of a name another tenant holds is returned as the store's
// error, never retried into a contention outcome that hides the cause.
func TestHomeRealmRegister_ReadErrorOnBoundNameIsReturned(t *testing.T) {
	ctx := context.Background()
	dir, err := NewHomeRealmDirectory(getErrorKVStore{KVStore: newHRDStore()})
	if err != nil {
		t.Fatalf("NewHomeRealmDirectory: %v", err)
	}
	if err := dir.RegisterDomain(ctx, "tenant-a", "bound.example"); err != nil {
		t.Fatalf("RegisterDomain(tenant-a): %v", err)
	}

	err = dir.RegisterDomain(ctx, "tenant-b", "bound.example")
	if err == nil {
		t.Fatal("RegisterDomain(tenant-b) succeeded on a name tenant-a holds")
	}
	var contended *HRDRegistrationContendedError
	if errors.As(err, &contended) {
		t.Fatalf("RegisterDomain(tenant-b) = %v, want the read error, not contention", err)
	}
	var conflict *HRDConflictError
	if errors.As(err, &conflict) {
		t.Fatalf("RegisterDomain(tenant-b) = %v, want the read error, not a conflict", err)
	}
	if got := err.Error(); got != "shared store unavailable" {
		t.Fatalf("RegisterDomain(tenant-b) = %q, want the store's read error", got)
	}
}

// A read naming a former owner never becomes the owner of a conflict: with
// tenant-b holding the name and a replica still naming tenant-a, tenant-c's
// registration fails without naming tenant-a.
func TestHomeRealmRegister_ConflictNeverNamesFormerOwner(t *testing.T) {
	ctx := context.Background()
	key := hrdDomainKey("three.example")
	store := &staleOwnerReadKV{hrdTestStore: newHRDStore().(*hrdTestStore), key: key, stale: "tenant-a"}
	dir, err := NewHomeRealmDirectory(store)
	if err != nil {
		t.Fatalf("NewHomeRealmDirectory: %v", err)
	}
	if err := dir.RegisterDomain(ctx, "tenant-b", "three.example"); err != nil {
		t.Fatalf("RegisterDomain(tenant-b): %v", err)
	}

	err = dir.RegisterDomain(ctx, "tenant-c", "three.example")
	if err == nil {
		t.Fatal("RegisterDomain(tenant-c) succeeded on a name tenant-b holds")
	}
	var conflict *HRDConflictError
	if errors.As(err, &conflict) && conflict.Owner != "tenant-b" {
		t.Fatalf("conflict Owner = %q, want tenant-b, never the former owner", conflict.Owner)
	}
	if got := string(store.data[key]); got != "tenant-b" {
		t.Fatalf("stored owner = %q, want tenant-b", got)
	}
}
