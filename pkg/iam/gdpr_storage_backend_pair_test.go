package iam

import (
	"context"
	"testing"
)

// assertNoDeletionRequestFor checks that neither the tenant listing, the
// per-user listing nor the user index under acme holds anything.
func assertNoDeletionRequestFor(t *testing.T, ctx context.Context, kv *routingTestKV, store *BackendDeletionStorage) {
	t.Helper()
	all, err := store.ListDeletionRequests(ctx, ListDeletionRequestsOptions{TenantID: "acme"})
	if err != nil {
		t.Fatalf("tenant listing: %v", err)
	}
	if len(all) != 0 {
		t.Fatalf("tenant listing holds %d requests after a failed create", len(all))
	}
	mine, err := store.ListDeletionRequests(ctx, ListDeletionRequestsOptions{TenantID: "acme", UserID: 7})
	if err != nil {
		t.Fatalf("user listing: %v", err)
	}
	if len(mine) != 0 {
		t.Fatalf("user listing holds %d requests after a failed create", len(mine))
	}
	var idx []string
	if err := kv.Scan(withTenant(ctx, "acme"), keyPrefixDeletionUserIdx, func(key string, _ []byte) error {
		idx = append(idx, key)
		return nil
	}); err != nil {
		t.Fatalf("scan user index: %v", err)
	}
	if len(idx) != 0 {
		t.Fatalf("user index holds %v after a failed create", idx)
	}
}

func createDeletionRequestFailsOnce(t *testing.T, prefix string) {
	t.Helper()
	ctx := context.Background()
	kv := newRoutingTestKV()
	kv.barrierTenant("acme")
	store := NewBackendDeletionStorage(&onceFailKV{KVStore: kv, prefix: prefix}, nil)
	opts := CreateDeletionRequestOptions{TenantID: "acme", UserID: 7, RequestedBy: 1}

	if _, err := store.CreateDeletionRequest(ctx, opts); err == nil {
		t.Fatal("CreateDeletionRequest succeeded through a failing write")
	}
	assertNoDeletionRequestFor(t, ctx, kv, store)

	created, err := store.CreateDeletionRequest(ctx, opts)
	if err != nil {
		t.Fatalf("retry: %v", err)
	}
	for _, o := range []ListDeletionRequestsOptions{{TenantID: "acme"}, {TenantID: "acme", UserID: 7}} {
		got, err := store.ListDeletionRequests(ctx, o)
		if err != nil {
			t.Fatalf("listing %+v: %v", o, err)
		}
		if len(got) != 1 || got[0].ID != created.ID {
			t.Fatalf("listing %+v = %v, want the retried request %s", o, got, created.ID)
		}
	}
}

func TestCreateDeletionRequest_RecordWriteFailsLeavesNothing(t *testing.T) {
	createDeletionRequestFailsOnce(t, keyPrefixDeletionRec)
}

func TestCreateDeletionRequest_IndexWriteFailsLeavesNothing(t *testing.T) {
	createDeletionRequestFailsOnce(t, keyPrefixDeletionUserIdx)
}

func TestListDeletionRequests_IndexWithoutRecordIsSkipped(t *testing.T) {
	ctx := context.Background()
	kv := newRoutingTestKV()
	kv.barrierTenant("acme")
	store := NewBackendDeletionStorage(kv, nil)
	id := encodeTenantID("acme", "orphan")
	if err := kv.Put(withTenant(ctx, "acme"), deletionUserIdxKey(7, id), []byte(id)); err != nil {
		t.Fatalf("put index: %v", err)
	}
	got, err := store.ListDeletionRequests(ctx, ListDeletionRequestsOptions{TenantID: "acme", UserID: 7})
	if err != nil {
		t.Fatalf("user listing over an index without its record: %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("user listing = %v, want no request for an index without its record", got)
	}
}
