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

package iam

import (
	"context"
	"encoding/json"
	"testing"

	dberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
)

// GetConsent resolves the per-purpose index; DeleteConsent clears all indexes.
func TestBackendConsentStorage_GetAndDelete(t *testing.T) {
	t.Parallel()
	kv := newRoutingTestKV()
	kv.barrierTenant("acme")
	store := NewBackendConsentStorage(kv, nil)
	ctx := context.Background()

	consent, err := store.CreateConsent(ctx, CreateConsentOptions{
		UserID: 30001, TenantID: "acme", Purpose: ConsentPurposeMarketing,
		Status: ConsentStatusGranted, Version: "v1",
	})
	if err != nil {
		t.Fatalf("CreateConsent: %v", err)
	}

	got, err := store.GetConsent(ctx, "acme", 30001, ConsentPurposeMarketing)
	if err != nil {
		t.Fatalf("GetConsent: %v", err)
	}
	if got.ID != consent.ID {
		t.Fatalf("GetConsent id = %q, want %q", got.ID, consent.ID)
	}

	// Missing purpose returns not-found.
	if _, err := store.GetConsent(ctx, "acme", 30001, ConsentPurposeAnalytics); !dberrors.IsNotFound(err) {
		t.Fatalf("GetConsent(missing) err = %v, want NotFound", err)
	}

	// Delete clears the record and indexes.
	if err := store.DeleteConsent(ctx, consent.ID); err != nil {
		t.Fatalf("DeleteConsent: %v", err)
	}
	if _, err := store.GetConsent(ctx, "acme", 30001, ConsentPurposeMarketing); !dberrors.IsNotFound(err) {
		t.Fatalf("GetConsent after delete err = %v, want NotFound", err)
	}

	// Delete of a missing consent surfaces not-found.
	if err := store.DeleteConsent(ctx, consent.ID); !dberrors.IsNotFound(err) {
		t.Fatalf("DeleteConsent(missing) err = %v, want NotFound", err)
	}
}

// ListExportRequests filters by user/status and paginates.
func TestBackendDataExportStorage_ListFilterPaginate(t *testing.T) {
	t.Parallel()
	kv := newRoutingTestKV()
	kv.barrierTenant("acme")
	store := NewBackendDataExportStorage(kv, nil)
	ctx := context.Background()

	for _, uid := range []uint64{30001, 30002, 30003} {
		if _, err := store.CreateExportRequest(ctx, CreateDataExportOptions{
			UserID: uid, TenantID: "acme", RequestedBy: 30040,
		}); err != nil {
			t.Fatalf("CreateExportRequest(%d): %v", uid, err)
		}
	}

	// Filter to a single user.
	byUser, err := store.ListExportRequests(ctx, ListExportRequestsOptions{TenantID: "acme", UserID: 30002})
	if err != nil || len(byUser) != 1 {
		t.Fatalf("ListExportRequests(u2) = %d, %v; want 1, nil", len(byUser), err)
	}

	// Paginate: limit 2 of the tenant's three records.
	page, err := store.ListExportRequests(ctx, ListExportRequestsOptions{TenantID: "acme", Limit: 2})
	if err != nil || len(page) != 2 {
		t.Fatalf("ListExportRequests(limit 2) = %d, %v; want 2, nil", len(page), err)
	}

	// Offset beyond the set yields empty.
	none, err := store.ListExportRequests(ctx, ListExportRequestsOptions{TenantID: "acme", Offset: 99})
	if err != nil || len(none) != 0 {
		t.Fatalf("ListExportRequests(offset 99) = %d, %v; want 0, nil", len(none), err)
	}

	// Status filter that matches nothing.
	noneStatus, err := store.ListExportRequests(ctx, ListExportRequestsOptions{TenantID: "acme", Status: DataExportStatusCompleted})
	if err != nil || len(noneStatus) != 0 {
		t.Fatalf("ListExportRequests(status) = %d, %v; want 0, nil", len(noneStatus), err)
	}
}

// UpdateDeletionRequest overwrites; ListDeletionRequests filters and paginates.
func TestBackendDeletionStorage_UpdateAndList(t *testing.T) {
	t.Parallel()
	kv := newRoutingTestKV()
	kv.barrierTenant("acme")
	store := NewBackendDeletionStorage(kv, nil)
	ctx := context.Background()

	req, err := store.CreateDeletionRequest(ctx, CreateDeletionRequestOptions{
		UserID: 30001, TenantID: "acme", RequestedBy: 30040,
	})
	if err != nil {
		t.Fatalf("CreateDeletionRequest: %v", err)
	}

	req.Status = DeletionStatusCompleted
	if err := store.UpdateDeletionRequest(ctx, req); err != nil {
		t.Fatalf("UpdateDeletionRequest: %v", err)
	}
	got, err := store.GetDeletionRequest(ctx, req.ID)
	if err != nil || got.Status != DeletionStatusCompleted {
		t.Fatalf("reread status = %v, %v", got, err)
	}

	// Update a missing record returns not-found.
	missing := *req
	missing.ID = encodeTenantID("acme", "does-not-exist")
	if err := store.UpdateDeletionRequest(ctx, &missing); !dberrors.IsNotFound(err) {
		t.Fatalf("UpdateDeletionRequest(missing) err = %v, want NotFound", err)
	}

	// Add a second user's request to exercise list filtering.
	if _, err := store.CreateDeletionRequest(ctx, CreateDeletionRequestOptions{
		UserID: 30002, TenantID: "acme", RequestedBy: 30040,
	}); err != nil {
		t.Fatalf("CreateDeletionRequest(u2): %v", err)
	}

	all, err := store.ListDeletionRequests(ctx, ListDeletionRequestsOptions{TenantID: "acme"})
	if err != nil || len(all) != 2 {
		t.Fatalf("ListDeletionRequests = %d, %v; want 2, nil", len(all), err)
	}

	completed, err := store.ListDeletionRequests(ctx, ListDeletionRequestsOptions{
		TenantID: "acme", Status: DeletionStatusCompleted,
	})
	if err != nil || len(completed) != 1 {
		t.Fatalf("ListDeletionRequests(completed) = %d, %v; want 1, nil", len(completed), err)
	}

	page, err := store.ListDeletionRequests(ctx, ListDeletionRequestsOptions{TenantID: "acme", Limit: 1})
	if err != nil || len(page) != 1 {
		t.Fatalf("ListDeletionRequests(limit 1) = %d, %v; want 1, nil", len(page), err)
	}
	none, err := store.ListDeletionRequests(ctx, ListDeletionRequestsOptions{TenantID: "acme", Offset: 50})
	if err != nil || len(none) != 0 {
		t.Fatalf("ListDeletionRequests(offset 50) = %d, %v; want 0, nil", len(none), err)
	}
}

// raceOnceKV loses the first compare-and-swap: just before it, another
// writer stores the record with a different status.
type raceOnceKV struct {
	*routingTestKV
	interfere func(ctx context.Context, key string)
}

func (k *raceOnceKV) CompareAndSwap(ctx context.Context, key string, expected, next []byte) (bool, error) {
	if f := k.interfere; f != nil {
		k.interfere = nil
		f(ctx, key)
	}
	return k.routingTestKV.CompareAndSwap(ctx, key, expected, next)
}

// plainKV has no compare-and-swap.
type plainKV struct {
	interfaces.KVStore
}

func TestBackendDeletionStorage_UpdateDeletionRequestIf(t *testing.T) {
	ctx := context.Background()
	isPending := func(c *DataDeletionRequest) bool { return c.Status == DeletionStatusPending }
	newReq := func(t *testing.T, kv interfaces.KVStore) (*BackendDeletionStorage, *DataDeletionRequest) {
		t.Helper()
		store := NewBackendDeletionStorage(kv, nil)
		req, err := store.CreateDeletionRequest(ctx, CreateDeletionRequestOptions{
			UserID: 31001, TenantID: "acme", RequestedBy: 31040,
		})
		if err != nil {
			t.Fatalf("CreateDeletionRequest: %v", err)
		}
		return store, req
	}
	statusOf := func(t *testing.T, store *BackendDeletionStorage, id string) DeletionStatus {
		t.Helper()
		got, err := store.GetDeletionRequest(ctx, id)
		if err != nil {
			t.Fatalf("GetDeletionRequest: %v", err)
		}
		return got.Status
	}

	t.Run("cond false leaves the record", func(t *testing.T) {
		kv := newRoutingTestKV()
		kv.barrierTenant("acme")
		store, req := newReq(t, kv)
		update := *req
		update.Status = DeletionStatusCompleted
		ok, err := store.UpdateDeletionRequestIf(ctx, &update, func(*DataDeletionRequest) bool { return false })
		if ok || err != nil {
			t.Fatalf("UpdateDeletionRequestIf = %v, %v; want false, nil", ok, err)
		}
		if s := statusOf(t, store, req.ID); s != DeletionStatusPending {
			t.Fatalf("status = %v, want pending", s)
		}
	})

	t.Run("cond true writes", func(t *testing.T) {
		kv := newRoutingTestKV()
		kv.barrierTenant("acme")
		store, req := newReq(t, kv)
		update := *req
		update.Status = DeletionStatusProcessing
		ok, err := store.UpdateDeletionRequestIf(ctx, &update, isPending)
		if !ok || err != nil {
			t.Fatalf("UpdateDeletionRequestIf = %v, %v; want true, nil", ok, err)
		}
		if s := statusOf(t, store, req.ID); s != DeletionStatusProcessing {
			t.Fatalf("status = %v, want processing", s)
		}
	})

	t.Run("lost swap keeps the other write", func(t *testing.T) {
		inner := newRoutingTestKV()
		inner.barrierTenant("acme")
		kv := &raceOnceKV{routingTestKV: inner}
		store, req := newReq(t, kv)
		kv.interfere = func(ctx context.Context, key string) {
			other := *req
			other.Status = DeletionStatusCancelled
			data, err := json.Marshal(&other)
			if err != nil {
				t.Fatalf("marshal: %v", err)
			}
			if err := kv.Put(ctx, key, data); err != nil {
				t.Fatalf("Put: %v", err)
			}
		}
		update := *req
		update.Status = DeletionStatusProcessing
		ok, err := store.UpdateDeletionRequestIf(ctx, &update, isPending)
		if ok || err != nil {
			t.Fatalf("UpdateDeletionRequestIf = %v, %v; want false, nil", ok, err)
		}
		if s := statusOf(t, store, req.ID); s != DeletionStatusCancelled {
			t.Fatalf("status = %v, want cancelled", s)
		}
	})

	t.Run("store without compare-and-swap refuses", func(t *testing.T) {
		inner := newRoutingTestKV()
		inner.barrierTenant("acme")
		store, req := newReq(t, &plainKV{KVStore: inner})
		update := *req
		update.Status = DeletionStatusProcessing
		ok, err := store.UpdateDeletionRequestIf(ctx, &update, isPending)
		if ok || err == nil {
			t.Fatalf("UpdateDeletionRequestIf = %v, %v; want false, error", ok, err)
		}
		if s := statusOf(t, store, req.ID); s != DeletionStatusPending {
			t.Fatalf("status = %v, want pending", s)
		}
	})

	t.Run("missing id is not found", func(t *testing.T) {
		kv := newRoutingTestKV()
		kv.barrierTenant("acme")
		store, req := newReq(t, kv)
		missing := *req
		missing.ID = encodeTenantID("acme", "does-not-exist")
		ok, err := store.UpdateDeletionRequestIf(ctx, &missing, isPending)
		if ok || !dberrors.IsNotFound(err) {
			t.Fatalf("UpdateDeletionRequestIf(missing) = %v, %v; want false, NotFound", ok, err)
		}
	})
}
