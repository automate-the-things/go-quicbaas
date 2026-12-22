package iam

import (
	"context"
	"errors"
	"testing"
	"time"
)

// A mutate callback that edits the account's metadata, scopes and expiry and
// then fails leaves the stored account as it was.
func TestServiceAccountStore_FailedUpdateLeavesTheStoredAccount(t *testing.T) {
	ctx := context.Background()
	store := NewInMemoryServiceAccountStore()
	exp := time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)
	if err := store.PutServiceAccount(ctx, &ServiceAccount{
		ID: "sa-1", TenantID: "t", Name: "n",
		Scopes:    []string{"read"},
		Metadata:  map[string]string{"k": "v"},
		ExpiresAt: &exp,
	}); err != nil {
		t.Fatalf("PutServiceAccount: %v", err)
	}

	failed := errors.New("refused")
	_, err := atomicOf(t, store).UpdateServiceAccount(ctx, "sa-1", func(a *ServiceAccount) error {
		a.Metadata["k"] = "changed"
		a.Metadata["new"] = "x"
		a.Scopes[0] = "admin"
		*a.ExpiresAt = exp.Add(time.Hour)
		return failed
	})
	if !errors.Is(err, failed) {
		t.Fatalf("UpdateServiceAccount error = %v; want the callback's error", err)
	}

	got, err := store.GetServiceAccount(ctx, "sa-1")
	if err != nil {
		t.Fatalf("GetServiceAccount: %v", err)
	}
	if got.Metadata["k"] != "v" || len(got.Metadata) != 1 {
		t.Fatalf("metadata = %v; want unchanged", got.Metadata)
	}
	if got.Scopes[0] != "read" {
		t.Fatalf("scopes = %v; want unchanged", got.Scopes)
	}
	if !got.ExpiresAt.Equal(exp) {
		t.Fatalf("expiry = %v; want %v", got.ExpiresAt, exp)
	}
}
