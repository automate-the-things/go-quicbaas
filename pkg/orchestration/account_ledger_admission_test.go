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

package orchestration

import (
	"context"
	"encoding/json"
	stderrors "errors"
	"testing"
	"time"

	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
)

// admissionCreateOnlyKV exposes a KV's plain verbs and its guarded create, but no
// compare-and-swap or compare-and-delete.
type admissionCreateOnlyKV struct {
	interfaces.KVStore
	creator guardedCreator
}

func (k admissionCreateOnlyKV) PutIfAbsent(ctx context.Context, key string, value []byte) (bool, error) {
	return k.creator.PutIfAbsent(ctx, key, value)
}

func decodeAdmissionForTest(t *testing.T, raw []byte) turnAdmission {
	t.Helper()
	var rec turnAdmission
	if err := json.Unmarshal(raw, &rec); err != nil {
		t.Fatalf("decode admission: %v", err)
	}
	return rec
}

func TestTurnAdmission_LiveStaleAbandoned(t *testing.T) {
	ctx := context.Background()
	store, ok := NewConsumptionLedger(NewMemoryTaskKV()).(turnAdmissionStore)
	if !ok {
		t.Fatal("the KV ledger keeps no turn admissions")
	}
	const tenant, account, session = "tenant-a", "acct-1", "sess-1"
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	stale := func(at time.Time) int {
		t.Helper()
		n, err := store.StaleTurnAdmissions(ctx, tenant, account, at)
		if err != nil {
			t.Fatalf("StaleTurnAdmissions: %v", err)
		}
		return n
	}

	// Live: one holder at a time.
	held, err := store.AcquireTurnAdmission(ctx, tenant, account, session, "h1", now)
	if err != nil {
		t.Fatalf("h1 acquire: %v", err)
	}
	if _, err := store.AcquireTurnAdmission(ctx, tenant, account, session, "h2", now); !stderrors.Is(err, errTurnAdmissionBusy) {
		t.Fatalf("h2 acquire on a live record = %v, want busy", err)
	}
	if n := stale(now); n != 0 {
		t.Fatalf("stale with a live record = %d, want 0", n)
	}
	renewed, err := store.RenewTurnAdmission(ctx, tenant, account, session, held, now.Add(time.Minute))
	if err != nil {
		t.Fatalf("renew: %v", err)
	}
	if got, want := decodeAdmissionForTest(t, renewed).ExpiresAt, now.Add(time.Minute+turnAdmissionTTL); !got.Equal(want) {
		t.Fatalf("renewed expiry = %v, want %v", got, want)
	}
	if _, err := store.RenewTurnAdmission(ctx, tenant, account, session, held, now); err == nil {
		t.Fatal("renew with a superseded record succeeded")
	}
	if err := store.ReleaseTurnAdmission(ctx, tenant, account, session, renewed); err != nil {
		t.Fatalf("release: %v", err)
	}
	held, err = store.AcquireTurnAdmission(ctx, tenant, account, session, "h2", now)
	if err != nil {
		t.Fatalf("h2 acquire after release: %v", err)
	}

	// Expired: refused as unrecorded and counted, until it is abandoned.
	expired := now.Add(turnAdmissionTTL + time.Second)
	if _, err := store.AcquireTurnAdmission(ctx, tenant, account, session, "h3", expired); !stderrors.Is(err, errTurnAdmissionUnrecorded) {
		t.Fatalf("acquire on an expired record = %v, want unrecorded", err)
	}
	if n := stale(expired); n != 1 {
		t.Fatalf("stale with an expired record = %d, want 1", n)
	}
	abandoned := now.Add(turnAdmissionTTL + turnAdmissionAbandonAfter + time.Second)
	if n := stale(abandoned); n != 0 {
		t.Fatalf("stale with an abandoned record = %d, want 0", n)
	}
	reclaimed, err := store.AcquireTurnAdmission(ctx, tenant, account, session, "h3", abandoned)
	if err != nil {
		t.Fatalf("h3 reclaim of an abandoned record: %v", err)
	}
	if got := decodeAdmissionForTest(t, reclaimed).Holder; got != "h3" {
		t.Fatalf("reclaimed holder = %q, want h3", got)
	}
	// h2's release of the record it lost is not an error and frees nothing.
	if err := store.ReleaseTurnAdmission(ctx, tenant, account, session, held); err != nil {
		t.Fatalf("release of a reclaimed record: %v", err)
	}
	if _, err := store.AcquireTurnAdmission(ctx, tenant, account, session, "h4", abandoned); !stderrors.Is(err, errTurnAdmissionBusy) {
		t.Fatalf("acquire after a lost release = %v, want busy", err)
	}

	// Unrecorded: a live record marked unrecorded refuses and is counted.
	marked, err := store.MarkTurnAdmissionUnrecorded(ctx, tenant, account, session, reclaimed)
	if err != nil {
		t.Fatalf("mark unrecorded: %v", err)
	}
	if !decodeAdmissionForTest(t, marked).Unrecorded {
		t.Fatal("marked record is not unrecorded")
	}
	if _, err := store.AcquireTurnAdmission(ctx, tenant, account, session, "h4", abandoned); !stderrors.Is(err, errTurnAdmissionUnrecorded) {
		t.Fatalf("acquire on an unrecorded record = %v, want unrecorded", err)
	}
	if n := stale(abandoned); n != 1 {
		t.Fatalf("stale with an unrecorded record = %d, want 1", n)
	}
	if err := store.ReleaseTurnAdmission(ctx, tenant, account, session, marked); err != nil {
		t.Fatalf("release of the unrecorded record: %v", err)
	}
	if n := stale(abandoned); n != 0 {
		t.Fatalf("stale after release = %d, want 0", n)
	}

	// A store without compare-and-swap cannot keep an admission.
	kv := NewMemoryTaskKV()
	creator, ok := kv.(guardedCreator)
	if !ok {
		t.Fatalf("memory KV %T has no guarded create", kv)
	}
	unguarded, ok := NewConsumptionLedger(admissionCreateOnlyKV{KVStore: kv, creator: creator}).(turnAdmissionStore)
	if !ok {
		t.Fatal("the KV ledger keeps no turn admissions")
	}
	var refused *ConsumptionUnguardedError
	if _, err := unguarded.AcquireTurnAdmission(ctx, tenant, account, session, "h1", now); !stderrors.As(err, &refused) {
		t.Fatalf("acquire over a store without compare-and-swap = %v, want *ConsumptionUnguardedError", err)
	}
}

func TestTurnAdmission_UnrecordedNeverAgesOut(t *testing.T) {
	ctx := context.Background()
	store, ok := NewConsumptionLedger(NewMemoryTaskKV()).(turnAdmissionStore)
	if !ok {
		t.Fatal("the KV ledger keeps no turn admissions")
	}
	const tenant, account, session = "tenant-a", "acct-1", "sess-1"
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)

	held, err := store.AcquireTurnAdmission(ctx, tenant, account, session, "h1", now)
	if err != nil {
		t.Fatalf("h1 acquire: %v", err)
	}
	marked, err := store.MarkTurnAdmissionUnrecorded(ctx, tenant, account, session, held)
	if err != nil {
		t.Fatalf("mark unrecorded: %v", err)
	}

	// Long past the abandon age, the unrecorded record still blocks.
	late := decodeAdmissionForTest(t, marked).ExpiresAt.Add(turnAdmissionAbandonAfter + time.Second)
	if n, err := store.StaleTurnAdmissions(ctx, tenant, account, late); err != nil || n != 1 {
		t.Fatalf("stale with an aged unrecorded record = %d, %v; want 1", n, err)
	}
	if _, err := store.AcquireTurnAdmission(ctx, tenant, account, session, "h2", late); !stderrors.Is(err, errTurnAdmissionUnrecorded) {
		t.Fatalf("acquire on an aged unrecorded record = %v, want unrecorded", err)
	}
	ledger, ok := store.(*kvConsumptionLedger)
	if !ok {
		t.Fatalf("admission store is %T, want *kvConsumptionLedger", store)
	}
	key, err := ledger.turnAdmissionKey(tenant, account, session)
	if err != nil {
		t.Fatalf("admission key: %v", err)
	}
	raw, err := ledger.kv.Get(ctx, key)
	if err != nil {
		t.Fatalf("read the stored admission: %v", err)
	}
	if rec := decodeAdmissionForTest(t, raw); rec.Holder != "h1" || !rec.Unrecorded {
		t.Fatalf("stored admission = holder %q unrecorded %v, want h1's unrecorded record", rec.Holder, rec.Unrecorded)
	}

	// Only the holder's release frees it.
	if err := store.ReleaseTurnAdmission(ctx, tenant, account, session, marked); err != nil {
		t.Fatalf("release of the unrecorded record: %v", err)
	}
	if n, err := store.StaleTurnAdmissions(ctx, tenant, account, late); err != nil || n != 0 {
		t.Fatalf("stale after release = %d, %v; want 0", n, err)
	}
	if _, err := store.AcquireTurnAdmission(ctx, tenant, account, session, "h2", late); err != nil {
		t.Fatalf("acquire after release: %v", err)
	}
}

// twoAdmissionNodes is node A and node B: two ledgers over one KV.
func twoAdmissionNodes(t *testing.T) (interfaces.KVStore, *kvConsumptionLedger, *kvConsumptionLedger) {
	t.Helper()
	kv := NewMemoryTaskKV()
	a, okA := NewConsumptionLedger(kv).(*kvConsumptionLedger)
	b, okB := NewConsumptionLedger(kv).(*kvConsumptionLedger)
	if !okA || !okB {
		t.Fatal("the KV ledger is not a *kvConsumptionLedger")
	}
	return kv, a, b
}

func admissionTurnEntry(at time.Time) ConsumptionEntry {
	entry := validEntry()
	entry.EntryID = "turn-1"
	entry.TenantID = "tenant-a"
	entry.AccountID = "acct-1"
	entry.SessionID = "sess-1"
	entry.OccurredAt = at
	return entry
}

func storedAdmission(t *testing.T, l *kvConsumptionLedger) ([]byte, bool) {
	t.Helper()
	key, err := l.turnAdmissionKey("tenant-a", "acct-1", "sess-1")
	if err != nil {
		t.Fatalf("admission key: %v", err)
	}
	raw, err := l.kv.Get(context.Background(), key)
	if err != nil || raw == nil {
		return nil, false
	}
	return raw, true
}

func accountTokens(t *testing.T, l *kvConsumptionLedger, from, to time.Time) int64 {
	t.Helper()
	usage, err := l.WindowUsage(context.Background(), "tenant-a", "acct-1", from, to)
	if err != nil {
		t.Fatalf("WindowUsage: %v", err)
	}
	return usage.TotalTokens
}

func TestTurnAdmission_NodeBReconcilesAKeptAdmissionOfNodeA(t *testing.T) {
	ctx := context.Background()
	_, a, b := twoAdmissionNodes(t)
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	from, to := now.Add(-time.Hour), now.Add(2*time.Hour)

	held, err := a.AcquireTurnAdmission(ctx, "tenant-a", "acct-1", "sess-1", "node-a/turn-1", now)
	if err != nil {
		t.Fatalf("A acquire: %v", err)
	}
	rec := decodeAdmissionForTest(t, held)
	if rec.TurnID != "turn-1" || rec.AdmittedAt.IsZero() {
		t.Fatalf("stored record = turn %q admitted %v, want turn-1 and an admission time", rec.TurnID, rec.AdmittedAt)
	}
	entry := admissionTurnEntry(now)
	kept, err := a.KeepTurnAdmission(ctx, "tenant-a", "acct-1", "sess-1", held, entry)
	if err != nil {
		t.Fatalf("A keep: %v", err)
	}
	raw, ok := storedAdmission(t, a)
	if !ok || string(raw) != string(kept) {
		t.Fatal("the kept record is not the stored one")
	}
	if rec := decodeAdmissionForTest(t, raw); !rec.Unrecorded || rec.Entry == nil || rec.Entry.EntryID != "turn-1" {
		t.Fatalf("kept record = unrecorded %v entry %+v, want unrecorded with turn-1's entry", rec.Unrecorded, rec.Entry)
	}
	// Node A has died here.

	if n, err := b.ReconcileTurnAdmissions(ctx, "tenant-a", "acct-1", now.Add(time.Second)); err != nil || n != 1 {
		t.Fatalf("B reconcile before expiry = %d, %v; want 1", n, err)
	}
	if got := accountTokens(t, b, from, to); got != 0 {
		t.Fatalf("tokens before expiry = %d, want 0", got)
	}

	late := decodeAdmissionForTest(t, kept).ExpiresAt.Add(time.Second)
	if n, err := b.ReconcileTurnAdmissions(ctx, "tenant-a", "acct-1", late); err != nil || n != 0 {
		t.Fatalf("B reconcile after expiry = %d, %v; want 0", n, err)
	}
	want := accountTokens(t, b, from, to)
	if want <= 0 {
		t.Fatalf("tokens after reconcile = %d, want the entry's tokens", want)
	}
	if _, ok := storedAdmission(t, b); ok {
		t.Fatal("the reconciled record is still stored")
	}
	if n, err := b.ReconcileTurnAdmissions(ctx, "tenant-a", "acct-1", late); err != nil || n != 0 {
		t.Fatalf("second reconcile = %d, %v; want 0", n, err)
	}
	if got := accountTokens(t, b, from, to); got != want {
		t.Fatalf("tokens after a second reconcile = %d, want %d", got, want)
	}
	if _, err := b.AcquireTurnAdmission(ctx, "tenant-a", "acct-1", "sess-1", "node-b/turn-2", late); err != nil {
		t.Fatalf("B acquire after reconcile: %v", err)
	}
}

func TestTurnAdmission_KeepRefusesAnEntryOfAnotherTurn(t *testing.T) {
	ctx := context.Background()
	_, a, _ := twoAdmissionNodes(t)
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	held, err := a.AcquireTurnAdmission(ctx, "tenant-a", "acct-1", "sess-1", "node-a/turn-1", now)
	if err != nil {
		t.Fatalf("A acquire: %v", err)
	}
	for name, edit := range map[string]func(*ConsumptionEntry){
		"entry":   func(e *ConsumptionEntry) { e.EntryID = "turn-2" },
		"account": func(e *ConsumptionEntry) { e.AccountID = "acct-2" },
		"session": func(e *ConsumptionEntry) { e.SessionID = "sess-2" },
	} {
		entry := admissionTurnEntry(now)
		edit(&entry)
		var invalid *ConsumptionInvalidError
		if _, err := a.KeepTurnAdmission(ctx, "tenant-a", "acct-1", "sess-1", held, entry); !stderrors.As(err, &invalid) {
			t.Fatalf("keep with another %s = %v, want *ConsumptionInvalidError", name, err)
		}
		if raw, ok := storedAdmission(t, a); !ok || string(raw) != string(held) {
			t.Fatalf("keep with another %s changed the record", name)
		}
	}
}
