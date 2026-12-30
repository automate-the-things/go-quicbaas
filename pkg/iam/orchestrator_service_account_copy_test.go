package iam

import (
	"context"
	"errors"
	"testing"
	"time"
)

// atomicOf returns the in-memory store's atomic-write capability.
func atomicOf(t *testing.T, store ServiceAccountStore) AtomicServiceAccountStore {
	t.Helper()
	atomic, ok := store.(AtomicServiceAccountStore)
	if !ok {
		t.Fatalf("%T does not implement AtomicServiceAccountStore", store)
	}
	return atomic
}

// fullServiceAccountStore is a store with the atomic-write capability, for
// test wrappers that embed one and override a few methods.
type fullServiceAccountStore interface {
	ServiceAccountStore
	AtomicServiceAccountStore
}

func newFullInMemoryServiceAccountStore() fullServiceAccountStore {
	return NewInMemoryServiceAccountStore().(fullServiceAccountStore)
}

// plainServiceAccountStore is a ServiceAccountStore written before
// AtomicServiceAccountStore existed: it has only the base methods.
type plainServiceAccountStore struct {
	ServiceAccountStore
}

// A store written against the base interface still satisfies it, and the
// service refuses each write it cannot make atomic instead of falling back to
// a check-then-put.
func TestOrchestratorAuth_RefusesStoreWithoutAtomicWrites(t *testing.T) {
	ctx := context.Background()
	base := NewInMemoryServiceAccountStore()
	if err := base.PutServiceAccount(ctx, &ServiceAccount{ID: "sa-1", TenantID: "t", Name: "n", Scopes: []string{"kv:read"}}); err != nil {
		t.Fatalf("PutServiceAccount: %v", err)
	}
	var store ServiceAccountStore = plainServiceAccountStore{base}
	svc, err := NewOrchestratorAuthService(store, &orchestratorTestLogger{})
	if err != nil {
		t.Fatalf("NewOrchestratorAuthService: %v", err)
	}

	var refused *ServiceAccountAtomicWritesUnsupportedError
	_, _, err = svc.CreateServiceAccount(ctx, &CreateServiceAccountRequest{
		TenantID: "t", Name: "other", BackendType: "claude", Scopes: []string{"kv:read"},
	})
	if !errors.As(err, &refused) {
		t.Fatalf("CreateServiceAccount error = %v; want *ServiceAccountAtomicWritesUnsupportedError", err)
	}
	if _, err := svc.RotateCredentials(ctx, "sa-1"); !errors.As(err, &refused) {
		t.Fatalf("RotateCredentials error = %v; want *ServiceAccountAtomicWritesUnsupportedError", err)
	}
	if err := svc.RevokeServiceAccount(ctx, "sa-1"); !errors.As(err, &refused) {
		t.Fatalf("RevokeServiceAccount error = %v; want *ServiceAccountAtomicWritesUnsupportedError", err)
	}
	got, err := base.GetServiceAccount(ctx, "sa-1")
	if err != nil {
		t.Fatalf("GetServiceAccount: %v", err)
	}
	if got.Revoked {
		t.Fatal("a refused revocation revoked the account")
	}
}

// Changing an account the service returned from create, or the store
// returned from an update or a read, never changes the stored authorization.
func TestOrchestratorAuth_ReturnedAccountsAreCopies(t *testing.T) {
	ctx := context.Background()
	store := NewInMemoryServiceAccountStore()
	svc, err := NewOrchestratorAuthService(store, &orchestratorTestLogger{})
	if err != nil {
		t.Fatalf("NewOrchestratorAuthService: %v", err)
	}

	created, _, err := svc.CreateServiceAccount(ctx, &CreateServiceAccountRequest{
		TenantID: "t", Name: "n", BackendType: "claude",
		Scopes:    []string{"kv:read"},
		Metadata:  map[string]string{"k": "v"},
		ExpiresIn: time.Hour,
	})
	if err != nil {
		t.Fatalf("CreateServiceAccount: %v", err)
	}
	wantExpiry := *created.ExpiresAt
	created.Scopes[0] = "kv:admin"
	created.Metadata["k"] = "changed"
	*created.ExpiresAt = wantExpiry.Add(24 * time.Hour)
	requireStoredAuthorization(t, store, created.ID, wantExpiry)

	updated, err := atomicOf(t, store).UpdateServiceAccount(ctx, created.ID, func(*ServiceAccount) error { return nil })
	if err != nil {
		t.Fatalf("UpdateServiceAccount: %v", err)
	}
	updated.Scopes[0] = "kv:admin"
	updated.Metadata["k"] = "changed"
	*updated.ExpiresAt = wantExpiry.Add(24 * time.Hour)
	requireStoredAuthorization(t, store, created.ID, wantExpiry)

	read, err := store.GetServiceAccount(ctx, created.ID)
	if err != nil {
		t.Fatalf("GetServiceAccount: %v", err)
	}
	read.Scopes[0] = "kv:admin"
	read.Revoked = true
	requireStoredAuthorization(t, store, created.ID, wantExpiry)

	listed, err := store.ListServiceAccounts(ctx, "t")
	if err != nil || len(listed) != 1 {
		t.Fatalf("ListServiceAccounts = %v, %v; want one account", listed, err)
	}
	listed[0].Scopes[0] = "kv:admin"
	requireStoredAuthorization(t, store, created.ID, wantExpiry)
}

func requireStoredAuthorization(t *testing.T, store ServiceAccountStore, id string, wantExpiry time.Time) {
	t.Helper()
	got, err := store.GetServiceAccount(context.Background(), id)
	if err != nil {
		t.Fatalf("GetServiceAccount: %v", err)
	}
	if len(got.Scopes) != 1 || got.Scopes[0] != "kv:read" {
		t.Fatalf("stored scopes = %v; want [kv:read]", got.Scopes)
	}
	if got.Metadata["k"] != "v" {
		t.Fatalf("stored metadata = %v; want k=v", got.Metadata)
	}
	if got.ExpiresAt == nil || !got.ExpiresAt.Equal(wantExpiry) {
		t.Fatalf("stored expiry = %v; want %v", got.ExpiresAt, wantExpiry)
	}
	if got.Revoked {
		t.Fatal("stored account was revoked through a returned copy")
	}
}
