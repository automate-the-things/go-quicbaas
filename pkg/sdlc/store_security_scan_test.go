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

package sdlc

import (
	"context"
	"errors"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func testFiling(token string) *SecurityScanFiling {
	return &SecurityScanFiling{
		ProjectID: testProject, Repository: "gitea http://forge.test acme/api", Week: "2026-W50",
		Token: token, ClaimedAt: time.Date(2026, 12, 9, 6, 0, 0, 0, time.UTC),
	}
}

func swapFiling(t *testing.T, store *Store, held, next *SecurityScanFiling) bool {
	t.Helper()
	applied, err := store.SwapSecurityScanFiling(context.Background(), testTenant, held, next)
	if err != nil {
		t.Fatalf("SwapSecurityScanFiling: %v", err)
	}
	return applied
}

func getFiling(t *testing.T, store *Store) *SecurityScanFiling {
	t.Helper()
	filing, err := store.GetSecurityScanFiling(context.Background(), testTenant, testProject)
	if err != nil {
		t.Fatalf("GetSecurityScanFiling: %v", err)
	}
	return filing
}

// TestStore_SecurityScanFilingIsSwappedOnlyAsRead: a claim lands only in an
// empty slot, a record is replaced only by the sweeper that read it as it is,
// and a filed record reads back whole.
func TestStore_SecurityScanFilingIsSwappedOnlyAsRead(t *testing.T) {
	store := newTestStore(t)
	if got := getFiling(t, store); got != nil {
		t.Fatalf("an unfiled project has the record %+v", got)
	}
	claim := testFiling("one")
	if !swapFiling(t, store, nil, claim) {
		t.Fatal("the first claim did not land")
	}
	if swapFiling(t, store, nil, testFiling("two")) {
		t.Fatal("a second claim landed over the first")
	}
	filed := *claim
	filed.Issue = 77
	if !swapFiling(t, store, claim, &filed) {
		t.Fatal("the holder could not record its issue")
	}
	if swapFiling(t, store, claim, testFiling("two")) {
		t.Fatal("a claim read before the issue was recorded replaced the record")
	}
	if got := getFiling(t, store); got == nil || *got != filed {
		t.Fatalf("record = %+v, want %+v", got, filed)
	}
	if err := store.DeleteSecurityScanFiling(context.Background(), testTenant, testProject); err != nil {
		t.Fatalf("DeleteSecurityScanFiling: %v", err)
	}
	if swapFiling(t, store, &filed, testFiling("two")) {
		t.Fatal("a swap over a deleted record landed")
	}
	if err := store.DeleteSecurityScanFiling(context.Background(), testTenant, testProject); err != nil {
		t.Fatalf("deleting an absent record: %v", err)
	}
}

// TestStore_SecurityScanFilingHasOneWinner: of many claims at once, one lands.
func TestStore_SecurityScanFilingHasOneWinner(t *testing.T) {
	store := newTestStore(t)
	var won atomic.Int32
	var wg sync.WaitGroup
	for i := range 16 {
		wg.Go(func() {
			applied, err := store.SwapSecurityScanFiling(context.Background(), testTenant, nil, testFiling(strconv.Itoa(i)))
			if err != nil {
				t.Errorf("claim %d: %v", i, err)
			}
			if applied {
				won.Add(1)
			}
		})
	}
	wg.Wait()
	if n := won.Load(); n != 1 {
		t.Fatalf("%d claims landed, want 1", n)
	}
}

// TestStore_SecurityScanFilingRefusesBadInput: an ID that is no key segment,
// and a swap with nothing to write.
func TestStore_SecurityScanFilingRefusesBadInput(t *testing.T) {
	store, ctx := newTestStore(t), context.Background()
	if _, err := store.GetSecurityScanFiling(ctx, testTenant, "a/b"); !errors.Is(err, ErrInvalidKeySegment) {
		t.Errorf("Get = %v, want ErrInvalidKeySegment", err)
	}
	if err := store.DeleteSecurityScanFiling(ctx, testTenant, "a/b"); !errors.Is(err, ErrInvalidKeySegment) {
		t.Errorf("Delete = %v, want ErrInvalidKeySegment", err)
	}
	bad := testFiling("one")
	bad.ProjectID = "a/b"
	if _, err := store.SwapSecurityScanFiling(ctx, testTenant, nil, bad); !errors.Is(err, ErrInvalidKeySegment) {
		t.Errorf("Swap = %v, want ErrInvalidKeySegment", err)
	}
	if _, err := store.SwapSecurityScanFiling(ctx, testTenant, nil, nil); !errors.Is(err, ErrInvalidInput) {
		t.Errorf("Swap of nothing = %v, want ErrInvalidInput", err)
	}
}
