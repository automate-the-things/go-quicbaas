// Copyright (c) 2025 Jeremy Hahn
// SPDX-License-Identifier: AGPL-3.0-only

package orchestration

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
)

const (
	actuationTenant      = "tenant-actuation"
	actuationOtherTenant = "tenant-actuation-other"
)

func testActuationRecord(outcome ActuationOutcome) ActuationRecord {
	return ActuationRecord{
		TenantID:       actuationTenant,
		SpecName:       "ci-runners",
		SpecGeneration: 3,
		Role:           "ci",
		WorkID:         "session-1",
		FromHost:       "host-a",
		ToHost:         "host-b",
		FindingKind:    DriftHostNotAdmitted,
		Outcome:        outcome,
	}
}

func newTestActuationLedger(t *testing.T) (ActuationLedger, interfaces.KVStore) {
	t.Helper()
	kv := NewMemoryTaskKV()
	ledger, err := NewActuationLedger(kv)
	if err != nil {
		t.Fatalf("NewActuationLedger: %v", err)
	}
	return ledger, kv
}

func TestPlacementActuation_NewLedgerRefusesAnUnguardedStore(t *testing.T) {
	t.Parallel()

	cases := map[string]struct {
		kv      interfaces.KVStore
		missing string
	}{
		"nil":       {kv: nil, missing: "a store"},
		"no guards": {kv: &consentplainKV{KVStore: NewMemoryTaskKV()}, missing: "PutIfAbsent"},
	}
	for name, tc := range cases {
		_, err := NewActuationLedger(tc.kv)
		var unguarded *PlacementStoreUnguardedError
		if !errors.As(err, &unguarded) || !errors.Is(err, ErrPlacementStoreUnguarded) {
			t.Fatalf("%s: NewActuationLedger = %v, want *PlacementStoreUnguardedError", name, err)
		}
		if unguarded.Missing != tc.missing {
			t.Fatalf("%s: Missing = %q, want %q", name, unguarded.Missing, tc.missing)
		}
	}
}

func TestPlacementActuation_RecordIDIdentifiesTheMoveAndOutcome(t *testing.T) {
	t.Parallel()

	base := testActuationRecord(ActuationRelocated)
	id := base.RecordID()
	same := base
	same.Detail = "ignored"
	if same.RecordID() != id {
		t.Fatal("Detail changed the id")
	}
	for name, mutate := range map[string]func(r *ActuationRecord){
		"tenant":     func(r *ActuationRecord) { r.TenantID = actuationOtherTenant },
		"spec":       func(r *ActuationRecord) { r.SpecName = "other" },
		"generation": func(r *ActuationRecord) { r.SpecGeneration = 4 },
		"role":       func(r *ActuationRecord) { r.Role = "review" },
		"work":       func(r *ActuationRecord) { r.WorkID = "session-2" },
		"from":       func(r *ActuationRecord) { r.FromHost = "host-c" },
		"to":         func(r *ActuationRecord) { r.ToHost = "host-c" },
		"outcome":    func(r *ActuationRecord) { r.Outcome = ActuationFailed },
	} {
		r := base
		mutate(&r)
		if r.RecordID() == id {
			t.Fatalf("%s: changing it kept the id", name)
		}
	}
	// Length prefixing: moving a byte between adjacent fields changes the id.
	a, b := base, base
	a.FromHost, a.ToHost = "host-ab", "c"
	b.FromHost, b.ToHost = "host-a", "bc"
	if a.RecordID() == b.RecordID() {
		t.Fatal("adjacent fields collide")
	}
}

func TestPlacementActuation_RecordRefusesAnIncompleteRecord(t *testing.T) {
	t.Parallel()
	ledger, _ := newTestActuationLedger(t)
	ctx := context.Background()

	for name, mutate := range map[string]func(r *ActuationRecord){
		"no spec":       func(r *ActuationRecord) { r.SpecName = "" },
		"no role":       func(r *ActuationRecord) { r.Role = "" },
		"no work":       func(r *ActuationRecord) { r.WorkID = "" },
		"no from":       func(r *ActuationRecord) { r.FromHost = "" },
		"no to":         func(r *ActuationRecord) { r.ToHost = "" },
		"no kind":       func(r *ActuationRecord) { r.FindingKind = "" },
		"no generation": func(r *ActuationRecord) { r.SpecGeneration = 0 },
		"bad outcome":   func(r *ActuationRecord) { r.Outcome = "moved" },
		"foreign id":    func(r *ActuationRecord) { r.ID = "abc" },
	} {
		r := testActuationRecord(ActuationRelocated)
		mutate(&r)
		_, _, err := ledger.Record(ctx, r)
		var invalid *ActuationInvalidError
		if !errors.As(err, &invalid) || !errors.Is(err, ErrActuationInvalid) {
			t.Fatalf("%s: Record = %v, want *ActuationInvalidError", name, err)
		}
	}
	if _, _, err := ledger.Record(ctx, ActuationRecord{}); err == nil {
		t.Fatal("Record of an empty record succeeded")
	}
}

func TestPlacementActuation_FailThenSucceedLeavesTwoRecords(t *testing.T) {
	t.Parallel()
	ledger, _ := newTestActuationLedger(t)
	ctx := context.Background()

	failed := testActuationRecord(ActuationFailed)
	failed.Detail = "relocator unavailable"
	gotFailed, stored, err := ledger.Record(ctx, failed)
	if err != nil || !stored {
		t.Fatalf("Record(failed) = %v, %v", stored, err)
	}
	gotRelocated, stored, err := ledger.Record(ctx, testActuationRecord(ActuationRelocated))
	if err != nil || !stored {
		t.Fatalf("Record(relocated) = %v, %v", stored, err)
	}
	if gotFailed.ID == gotRelocated.ID {
		t.Fatal("failed and relocated share an id")
	}
	records, err := ledger.List(ctx, actuationTenant)
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(records) != 2 {
		t.Fatalf("List = %d records, want 2", len(records))
	}
	if records[0].ID > records[1].ID {
		t.Fatal("List is not ordered by id")
	}
	got, err := ledger.Get(ctx, actuationTenant, gotFailed.ID)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if got.Outcome != ActuationFailed || got.Detail != "relocator unavailable" || got.OrderedAt.IsZero() {
		t.Fatalf("Get = %+v", got)
	}
}

func TestPlacementActuation_RepeatedResultCollapses(t *testing.T) {
	t.Parallel()
	ledger, _ := newTestActuationLedger(t)
	ctx := context.Background()

	first := testActuationRecord(ActuationFailed)
	first.Detail = "first"
	stored1, stored, err := ledger.Record(ctx, first)
	if err != nil || !stored {
		t.Fatalf("first Record = %v, %v", stored, err)
	}
	again := testActuationRecord(ActuationFailed)
	again.Detail = "second"
	got, stored, err := ledger.Record(ctx, again)
	if err != nil {
		t.Fatalf("second Record: %v", err)
	}
	if stored {
		t.Fatal("second Record stored; a repeat must collapse")
	}
	if got.ID != stored1.ID || got.Detail != "first" {
		t.Fatalf("second Record returned %+v, want the stored first record", got)
	}
	records, err := ledger.List(ctx, actuationTenant)
	if err != nil || len(records) != 1 {
		t.Fatalf("List = %d, %v; want 1", len(records), err)
	}
}

func TestPlacementActuation_ConcurrentRecordStoresOne(t *testing.T) {
	t.Parallel()
	ledger, _ := newTestActuationLedger(t)
	ctx := context.Background()

	const writers = 16
	storedBy := make([]bool, writers)
	errs := make([]error, writers)
	var wg sync.WaitGroup
	for i := 0; i < writers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, storedBy[i], errs[i] = ledger.Record(ctx, testActuationRecord(ActuationRelocated))
		}(i)
	}
	wg.Wait()

	count := 0
	for i := 0; i < writers; i++ {
		if errs[i] != nil {
			t.Fatalf("writer %d: %v", i, errs[i])
		}
		if storedBy[i] {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("%d writers stored, want 1", count)
	}
	records, err := ledger.List(ctx, actuationTenant)
	if err != nil || len(records) != 1 {
		t.Fatalf("List = %d, %v; want 1", len(records), err)
	}
}

func TestPlacementActuation_TenantsAreIsolated(t *testing.T) {
	t.Parallel()
	ledger, _ := newTestActuationLedger(t)
	ctx := context.Background()

	rec, _, err := ledger.Record(ctx, testActuationRecord(ActuationRelocated))
	if err != nil {
		t.Fatalf("Record: %v", err)
	}
	other := testActuationRecord(ActuationRelocated)
	other.TenantID = actuationOtherTenant
	if _, _, err := ledger.Record(ctx, other); err != nil {
		t.Fatalf("Record(other): %v", err)
	}

	if _, err := ledger.Get(ctx, actuationOtherTenant, rec.ID); !errors.Is(err, ErrActuationNotFound) {
		t.Fatalf("Get from the other tenant = %v, want not found", err)
	}
	for _, tenant := range []string{actuationTenant, actuationOtherTenant} {
		records, err := ledger.List(ctx, tenant)
		if err != nil || len(records) != 1 || records[0].TenantID != tenant {
			t.Fatalf("List(%s) = %v, %v", tenant, records, err)
		}
	}
	if records, err := ledger.List(ctx, "tenant-none"); err != nil || len(records) != 0 {
		t.Fatalf("List(empty tenant) = %v, %v", records, err)
	}
}

func TestPlacementActuation_IncoherentRecordIsRefused(t *testing.T) {
	t.Parallel()
	ledger, kv := newTestActuationLedger(t)
	ctx := context.Background()

	rec, _, err := ledger.Record(ctx, testActuationRecord(ActuationFailed))
	if err != nil {
		t.Fatalf("Record: %v", err)
	}
	// Rewrite the stored body so it claims success under the failure's key.
	forged := *rec
	forged.Outcome = ActuationRelocated
	data, err := json.Marshal(&forged)
	if err != nil {
		t.Fatal(err)
	}
	key, err := actuationKey(actuationTenant, rec.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := kv.Put(ctx, key, data); err != nil {
		t.Fatalf("Put: %v", err)
	}

	_, err = ledger.Get(ctx, actuationTenant, rec.ID)
	var incoherent *ActuationIncoherentError
	if !errors.As(err, &incoherent) || !errors.Is(err, ErrActuationIncoherent) {
		t.Fatalf("Get = %v, want *ActuationIncoherentError", err)
	}
	if _, err := ledger.List(ctx, actuationTenant); !errors.Is(err, ErrActuationIncoherent) {
		t.Fatalf("List = %v, want ErrActuationIncoherent", err)
	}
	// A repeat of the failure reads the forged body and refuses it.
	if _, _, err := ledger.Record(ctx, testActuationRecord(ActuationFailed)); !errors.Is(err, ErrActuationIncoherent) {
		t.Fatalf("Record over a forged body = %v, want ErrActuationIncoherent", err)
	}
}
