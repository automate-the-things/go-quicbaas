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
	"sync/atomic"
	"testing"
	"time"
)

// assertNoTurnAdmissions checks that acct-1 has no stale admission and no
// admission record at all left in the ledger's store.
func assertNoTurnAdmissions(t *testing.T, ctx context.Context, ledger ConsumptionLedger) {
	t.Helper()
	store, ok := ledger.(turnAdmissionStore)
	if !ok {
		t.Fatalf("ledger %T keeps no turn admissions", ledger)
	}
	n, err := store.StaleTurnAdmissions(ctx, "tenant-a", "acct-1", time.Now().UTC())
	if err != nil {
		t.Fatalf("StaleTurnAdmissions: %v", err)
	}
	if n != 0 {
		t.Errorf("stale turn admissions = %d, want 0", n)
	}
	kv, ok := ledger.(*kvConsumptionLedger)
	if !ok {
		t.Fatalf("ledger %T is not the KV ledger", ledger)
	}
	var keys []string
	if err := kv.kv.Scan(ctx, turnAdmissionKeyspace+"tenant-a/acct-1/", func(key string, _ []byte) error {
		keys = append(keys, key)
		return nil
	}); err != nil {
		t.Fatalf("Scan: %v", err)
	}
	if len(keys) != 0 {
		t.Errorf("turn admission records left = %v, want none", keys)
	}
}

func TestPromptSession_OverlappingTurnsThroughTwoNodesAreChargedInTurn(t *testing.T) {
	harness := newTurnSpendHarness(t, true)
	harness.service.SetConsumptionLedger(harness.ledger)
	ctx := ContextWithTenant(context.Background(), "tenant-a")
	sessionID := harness.spawn(t, ctx)
	// 950 of 1000 spent: the first turn is admitted, and its 150 tokens cross the cap.
	harness.spendAccount1(t, 950)

	nodeB := newTurnSpendNodeB(t, harness, NewAgentStore(harness.kv), sessionID)
	nodeB.SetConsumptionLedger(harness.ledger)
	t.Cleanup(func() {
		harness.service.pendingLedger.stopDrainer()
		nodeB.pendingLedger.stopDrainer()
	})

	entered := make(chan struct{}, 2)
	release := make(chan struct{})
	var turns atomic.Int32
	harness.backend.beforePrompt = func() {
		if turns.Add(1) == 1 {
			entered <- struct{}{}
			<-release
		}
	}

	first := make(chan error, 1)
	go func() { first <- harness.prompt(ctx, sessionID) }()
	select {
	case <-entered:
	case <-time.After(10 * time.Second):
		t.Fatal("node a's turn never reached the backend")
	}

	second := make(chan error, 1)
	go func() {
		_, err := nodeB.PromptSession(ctx, &PromptSessionRequest{
			SessionID: sessionID, Backend: "usage", ProjectID: "proj-1", Prompt: "do the thing",
		})
		second <- err
	}()
	deadline := time.Now().Add(200 * time.Millisecond)
	for time.Now().Before(deadline) {
		if got := turns.Load(); got != 1 {
			close(release)
			t.Fatalf("backend ran %d turns while node a's turn was running — node b admitted its turn before node a's was charged", got)
		}
		time.Sleep(10 * time.Millisecond)
	}
	close(release)

	select {
	case err := <-first:
		if err != nil {
			t.Fatalf("node a's turn = %v, want it admitted under the cap", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("node a's turn never returned")
	}
	select {
	case err := <-second:
		var exhausted *AccountQuotaExhaustedError
		if !stderrors.As(err, &exhausted) {
			t.Fatalf("node b's turn = %v, want an *AccountQuotaExhaustedError — node a's turn spent the account", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("node b's turn never returned")
	}
	if got := turns.Load(); got != 1 {
		t.Errorf("backend ran %d turns, want 1 — the refused turn must not run", got)
	}
	assertNoTurnAdmissions(t, ctx, harness.ledger)
}

// markFailingLedger is node a's ledger: its writes fail while failing is
// set, its shared pending marker fails while markFailing is set, and it
// keeps turn admissions in the shared store.
type markFailingLedger struct {
	*sharedFlakyLedger
	turnAdmissionStore
	markFailing atomic.Bool
}

func (l *markFailingLedger) MarkPending(ctx context.Context, entry ConsumptionEntry) error {
	if l.markFailing.Load() {
		return stderrors.New("pending marker store unreachable")
	}
	return l.sharedFlakyLedger.MarkPending(ctx, entry)
}

func TestPromptSession_AFailedMarkerAndLedgerWriteOnOneNodeRefusesOtherSessionsOnAnother(t *testing.T) {
	harness := newTurnSpendHarness(t, true)
	shared, ok := harness.ledger.(pendingConsumptionStore)
	if !ok {
		t.Fatalf("ledger %T keeps no shared pending list", harness.ledger)
	}
	ledgerA := &markFailingLedger{
		sharedFlakyLedger:  &sharedFlakyLedger{flakyLedger: &flakyLedger{ConsumptionLedger: harness.ledger}, shared: shared},
		turnAdmissionStore: harness.ledger.(turnAdmissionStore),
	}
	harness.service.SetConsumptionLedger(ledgerA)
	ctx := ContextWithTenant(context.Background(), "tenant-a")
	s1 := harness.spawn(t, ctx)
	s2 := harness.spawnAt(t, ctx, "/work2")
	harness.spendAccount1(t, 950)

	var turns atomic.Int32
	harness.backend.beforePrompt = func() { turns.Add(1) }

	ledgerA.failing.Store(true)
	ledgerA.markFailing.Store(true)
	if err := harness.prompt(ctx, s1); err != nil {
		t.Fatalf("turn through node a = %v, want it admitted under the cap", err)
	}
	marked, err := shared.PendingFor(ctx, "tenant-a", "acct-1")
	if err != nil {
		t.Fatalf("PendingFor: %v", err)
	}
	if len(marked) != 0 {
		t.Fatalf("shared pending entries = %d, want 0 — the marker write was meant to fail", len(marked))
	}

	nodeB := newTurnSpendNodeB(t, harness, NewAgentStore(harness.kv), s2)
	nodeB.SetConsumptionLedger(harness.ledger)
	t.Cleanup(func() {
		harness.service.pendingLedger.stopDrainer()
		nodeB.pendingLedger.stopDrainer()
	})
	promptThroughB := func() error {
		_, err := nodeB.PromptSession(ctx, &PromptSessionRequest{
			SessionID: s2, Backend: "usage", ProjectID: "proj-1", Prompt: "do the thing",
		})
		return err
	}

	err = promptThroughB()
	var pending *ConsumptionPendingError
	if !stderrors.As(err, &pending) {
		t.Fatalf("turn through node b = %v, want a *ConsumptionPendingError — node b admitted a turn against 950 of the 1100 tokens spent", err)
	}
	if pending.AccountID != "acct-1" {
		t.Errorf("refusal names account %q, want acct-1", pending.AccountID)
	}
	if got := turns.Load(); got != 1 {
		t.Fatalf("backend ran %d turns, want 1 — the refused turn must not run", got)
	}

	// The quota plane recovers: node a's next turn republishes the marker
	// and stores the entry, which releases the kept admission; the cap now
	// sees 1100 of 1000 on both nodes.
	ledgerA.failing.Store(false)
	ledgerA.markFailing.Store(false)
	var exhausted *AccountQuotaExhaustedError
	if err := harness.prompt(ctx, s1); !stderrors.As(err, &exhausted) {
		t.Fatalf("turn through node a after the heal = %v, want an *AccountQuotaExhaustedError", err)
	}
	if err := promptThroughB(); !stderrors.As(err, &exhausted) {
		t.Fatalf("turn through node b after the heal = %v, want an *AccountQuotaExhaustedError — node a's entry spent the account", err)
	}
	if got := turns.Load(); got != 1 {
		t.Errorf("backend ran %d turns, want 1", got)
	}
	marked, err = shared.PendingFor(ctx, "tenant-a", "acct-1")
	if err != nil {
		t.Fatalf("PendingFor: %v", err)
	}
	if len(marked) != 0 {
		t.Errorf("shared pending entries = %d, want 0 after the entry was stored", len(marked))
	}
	assertNoTurnAdmissions(t, ctx, harness.ledger)
}

func TestPromptSession_NodeBReconcilesTheTurnNodeAKeptWhenNodeAIsGone(t *testing.T) {
	harness := newTurnSpendHarness(t, true)
	shared, ok := harness.ledger.(pendingConsumptionStore)
	if !ok {
		t.Fatalf("ledger %T keeps no shared pending list", harness.ledger)
	}
	ledgerA := &markFailingLedger{
		sharedFlakyLedger:  &sharedFlakyLedger{flakyLedger: &flakyLedger{ConsumptionLedger: harness.ledger}, shared: shared},
		turnAdmissionStore: harness.ledger.(turnAdmissionStore),
	}
	harness.service.SetConsumptionLedger(ledgerA)
	ctx := ContextWithTenant(context.Background(), "tenant-a")
	s1 := harness.spawn(t, ctx)
	s2 := harness.spawnAt(t, ctx, "/work2")
	harness.spendAccount1(t, 950)

	var turns atomic.Int32
	harness.backend.beforePrompt = func() { turns.Add(1) }

	ledgerA.failing.Store(true)
	ledgerA.markFailing.Store(true)
	if err := harness.prompt(ctx, s1); err != nil {
		t.Fatalf("turn through node a = %v, want it admitted under the cap", err)
	}
	// Node a is gone: its drainer stops and it never prompts again.
	harness.service.pendingLedger.stopDrainer()

	// Age the record node a kept past its expiry.
	kvLedger, ok := harness.ledger.(*kvConsumptionLedger)
	if !ok {
		t.Fatalf("ledger %T is not the KV ledger", harness.ledger)
	}
	key, err := kvLedger.turnAdmissionKey("tenant-a", "acct-1", s1)
	if err != nil {
		t.Fatalf("admission key: %v", err)
	}
	raw, err := kvLedger.kv.Get(ctx, key)
	if err != nil {
		t.Fatalf("read the kept admission: %v", err)
	}
	rec := decodeAdmissionForTest(t, raw)
	if !rec.Unrecorded || rec.Entry == nil {
		t.Fatalf("kept admission = unrecorded %v entry %v, want it kept with its entry", rec.Unrecorded, rec.Entry != nil)
	}
	rec.ExpiresAt = time.Now().UTC().Add(-time.Second)
	aged, err := json.Marshal(rec)
	if err != nil {
		t.Fatalf("encode the aged admission: %v", err)
	}
	if swapped, err := kvLedger.swapper.CompareAndSwap(ctx, key, raw, aged); err != nil || !swapped {
		t.Fatalf("age the kept admission = %v, %v", swapped, err)
	}

	nodeB := newTurnSpendNodeB(t, harness, NewAgentStore(harness.kv), s2)
	nodeB.SetConsumptionLedger(harness.ledger)
	t.Cleanup(func() { nodeB.pendingLedger.stopDrainer() })
	_, err = nodeB.PromptSession(ctx, &PromptSessionRequest{
		SessionID: s2, Backend: "usage", ProjectID: "proj-1", Prompt: "do the thing",
	})
	var exhausted *AccountQuotaExhaustedError
	if !stderrors.As(err, &exhausted) {
		t.Fatalf("turn through node b = %v, want an *AccountQuotaExhaustedError — node b must record node a's kept turn", err)
	}
	if got := turns.Load(); got != 1 {
		t.Errorf("backend ran %d turns, want 1", got)
	}
	usage, err := kvLedger.WindowUsage(ctx, "tenant-a", "acct-1", time.Now().UTC().Add(-2*time.Hour), time.Now().UTC().Add(time.Minute))
	if err != nil {
		t.Fatalf("WindowUsage: %v", err)
	}
	if usage.TotalTokens != 1100 {
		t.Errorf("ledger tokens on acct-1 = %d, want 1100 — node a's kept turn recorded once", usage.TotalTokens)
	}
	assertNoTurnAdmissions(t, ctx, harness.ledger)
}

// admissionFaultLedger forwards everything to the KV ledger, but its
// admission store cannot be reached.
type admissionFaultLedger struct {
	ConsumptionLedger
	pendingConsumptionStore
	turnAdmissionStore
}

func (l *admissionFaultLedger) AcquireTurnAdmission(context.Context, string, string, string, string, time.Time) ([]byte, error) {
	return nil, stderrors.New("admission store unreachable")
}

func TestPromptSession_AdmissionStoreFaultRefusesTheTurnUncharged(t *testing.T) {
	harness := newTurnSpendHarness(t, true)
	harness.service.SetConsumptionLedger(&admissionFaultLedger{
		ConsumptionLedger:       harness.ledger,
		pendingConsumptionStore: harness.ledger.(pendingConsumptionStore),
		turnAdmissionStore:      harness.ledger.(turnAdmissionStore),
	})
	ctx := ContextWithTenant(context.Background(), "tenant-a")
	sessionID := harness.spawn(t, ctx)

	var turns atomic.Int32
	harness.backend.beforePrompt = func() { turns.Add(1) }

	err := harness.prompt(ctx, sessionID)
	var unavailable *SpendCheckUnavailableError
	if !stderrors.As(err, &unavailable) {
		t.Fatalf("turn with an unreachable admission store = %v, want a *SpendCheckUnavailableError", err)
	}
	if got := turns.Load(); got != 0 {
		t.Errorf("backend ran %d turns, want 0 — a turn that cannot be admitted must not run", got)
	}
}

// releaseFaultLedger fails the first `failures` admission deletes, then lets
// them through.
type releaseFaultLedger struct {
	ConsumptionLedger
	pendingConsumptionStore
	turnAdmissionStore
	failures int32
	calls    atomic.Int32
}

func (l *releaseFaultLedger) ReleaseTurnAdmission(ctx context.Context, tenantID, accountID, sessionID string, raw []byte) error {
	if l.calls.Add(1) <= l.failures {
		return stderrors.New("admission store unreachable")
	}
	return l.turnAdmissionStore.ReleaseTurnAdmission(ctx, tenantID, accountID, sessionID, raw)
}

func TestTurnAdmission_AFailedReleaseIsRetriedUntilTheRecordIsGone(t *testing.T) {
	for _, tc := range []struct {
		name     string
		failures int32
	}{
		{name: "inline", failures: 2},
		// More failures than the inline attempts: the background retry ends it.
		{name: "background", failures: turnAdmissionReleaseAttempts + 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			harness := newTurnSpendHarness(t, true)
			ledger := &releaseFaultLedger{
				ConsumptionLedger:       harness.ledger,
				pendingConsumptionStore: harness.ledger.(pendingConsumptionStore),
				turnAdmissionStore:      harness.ledger.(turnAdmissionStore),
				failures:                tc.failures,
			}
			harness.service.SetConsumptionLedger(ledger)
			t.Cleanup(harness.service.pendingLedger.stopDrainer)
			ctx := ContextWithTenant(context.Background(), "tenant-a")
			sessionID := harness.spawn(t, ctx)

			if err := harness.prompt(ctx, sessionID); err != nil {
				t.Fatalf("first turn: %v", err)
			}
			deadline := time.Now().Add(15 * time.Second)
			for ledger.calls.Load() <= tc.failures {
				if time.Now().After(deadline) {
					t.Fatalf("release attempts = %d, want more than %d", ledger.calls.Load(), tc.failures)
				}
				time.Sleep(20 * time.Millisecond)
			}
			// Wait for the background retry to finish before reading the store.
			if err := harness.service.drainPhase(ctx, DrainPhaseConsumption, &harness.service.pendingLedger.drainers, nil); err != nil {
				t.Fatalf("join release retry: %v", err)
			}
			assertNoTurnAdmissions(t, ctx, harness.ledger)

			if err := harness.prompt(ctx, sessionID); err != nil {
				t.Fatalf("next turn on the same session after a retried release: %v", err)
			}
		})
	}
}

func TestPromptSession_AnUnreadableAdmissionStoreRefusesTheTurnUncharged(t *testing.T) {
	harness := newTurnSpendHarness(t, true)
	base, ok := harness.ledger.(*kvConsumptionLedger)
	if !ok {
		t.Fatalf("ledger %T is not the KV ledger", harness.ledger)
	}
	harness.service.SetConsumptionLedger(&kvConsumptionLedger{
		kv:      admissionScanFailingKV{KVStore: base.kv},
		creator: base.creator,
		deleter: base.deleter,
		swapper: base.swapper,
	})
	ctx := ContextWithTenant(context.Background(), "tenant-a")
	sessionID := harness.spawn(t, ctx)

	var turns atomic.Int32
	harness.backend.beforePrompt = func() { turns.Add(1) }

	err := harness.prompt(ctx, sessionID)
	var unavailable *SpendCheckUnavailableError
	if !stderrors.As(err, &unavailable) {
		t.Fatalf("turn with unreadable admission records = %v, want a *SpendCheckUnavailableError", err)
	}
	if got := turns.Load(); got != 0 {
		t.Errorf("backend ran %d turns, want 0 — a turn whose admissions cannot be read must not run", got)
	}
}

// gatedAdmissionLedger holds its first AcquireTurnAdmission at a gate: the
// node has finished its first pending flush and is about to acquire.
type gatedAdmissionLedger struct {
	ConsumptionLedger
	pendingConsumptionStore
	turnAdmissionStore
	reached chan struct{}
	gate    chan struct{}
	first   atomic.Bool
}

func (l *gatedAdmissionLedger) AcquireTurnAdmission(ctx context.Context, tenantID, accountID, sessionID, holder string, _ time.Time) ([]byte, error) {
	if l.first.CompareAndSwap(false, true) {
		l.reached <- struct{}{}
		<-l.gate
	}
	return l.turnAdmissionStore.AcquireTurnAdmission(ctx, tenantID, accountID, sessionID, holder, time.Now().UTC())
}

// A node that finished its pending flush while another node's turn ran, and
// acquires the session only after that turn released its admission (marker
// stored, ledger write failed), must count that turn before its spend check:
// it acquires without waiting, so only a recheck after the acquisition sees
// the other turn's consumption.
func TestPromptSession_ATurnReleasedBeforeAnotherNodeAcquiresIsCountedOnThatNode(t *testing.T) {
	harness := newTurnSpendHarness(t, true)
	shared := harness.ledger.(pendingConsumptionStore)
	ledgerA := &markFailingLedger{
		sharedFlakyLedger:  &sharedFlakyLedger{flakyLedger: &flakyLedger{ConsumptionLedger: harness.ledger}, shared: shared},
		turnAdmissionStore: harness.ledger.(turnAdmissionStore),
	}
	harness.service.SetConsumptionLedger(ledgerA)
	ctx := ContextWithTenant(context.Background(), "tenant-a")
	sessionID := harness.spawn(t, ctx)
	// 950 of 1000 spent: node a's turn is admitted, and its 150 tokens cross the cap.
	harness.spendAccount1(t, 950)

	nodeB := newTurnSpendNodeB(t, harness, NewAgentStore(harness.kv), sessionID)
	gated := &gatedAdmissionLedger{
		ConsumptionLedger:       harness.ledger,
		pendingConsumptionStore: shared,
		turnAdmissionStore:      harness.ledger.(turnAdmissionStore),
		reached:                 make(chan struct{}, 1),
		gate:                    make(chan struct{}),
	}
	nodeB.SetConsumptionLedger(gated)
	t.Cleanup(func() {
		harness.service.pendingLedger.stopDrainer()
		nodeB.pendingLedger.stopDrainer()
	})

	entered := make(chan struct{}, 2)
	release := make(chan struct{})
	var turns atomic.Int32
	harness.backend.beforePrompt = func() {
		if turns.Add(1) == 1 {
			entered <- struct{}{}
			<-release
		}
	}

	// Node a's ledger write fails; its pending marker is stored.
	ledgerA.failing.Store(true)
	first := make(chan error, 1)
	go func() { first <- harness.prompt(ctx, sessionID) }()
	select {
	case <-entered:
	case <-time.After(10 * time.Second):
		t.Fatal("node a's turn never reached the backend")
	}

	second := make(chan error, 1)
	go func() {
		_, err := nodeB.PromptSession(ctx, &PromptSessionRequest{
			SessionID: sessionID, Backend: "usage", ProjectID: "proj-1", Prompt: "do the thing",
		})
		second <- err
	}()
	select {
	case <-gated.reached:
	case <-time.After(10 * time.Second):
		close(release)
		t.Fatal("node b's turn never reached its admission")
	}

	close(release)
	select {
	case err := <-first:
		if err != nil {
			t.Fatalf("node a's turn = %v, want it admitted under the cap", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("node a's turn never returned")
	}
	// Node a's entry is on the shared pending list, not in the ledger, and
	// its admission is released: node b acquires without waiting.
	close(gated.gate)

	select {
	case err := <-second:
		var exhausted *AccountQuotaExhaustedError
		if !stderrors.As(err, &exhausted) {
			t.Fatalf("node b's turn = %v, want an *AccountQuotaExhaustedError: node a's turn spent the account before node b acquired", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("node b's turn never returned")
	}
	if got := turns.Load(); got != 1 {
		t.Errorf("backend ran %d turns, want 1: the refused turn must not run", got)
	}
	marked, err := shared.PendingFor(ctx, "tenant-a", "acct-1")
	if err != nil {
		t.Fatalf("PendingFor: %v", err)
	}
	if len(marked) != 0 {
		t.Errorf("shared pending entries = %d, want 0: node b's retry stores node a's entry", len(marked))
	}
}

// retryRaceLedger never stores a pending marker, and holds its first Record
// in flight until released, then fails it; later Records reach the KV ledger.
type retryRaceLedger struct {
	*kvConsumptionLedger
	calls   atomic.Int32
	held    chan struct{}
	release chan struct{}
}

func (l *retryRaceLedger) MarkPending(context.Context, ConsumptionEntry) error {
	return stderrors.New("pending marker store unreachable")
}

func (l *retryRaceLedger) Record(ctx context.Context, entry ConsumptionEntry) error {
	if l.calls.Add(1) == 1 {
		l.held <- struct{}{}
		<-l.release
		return stderrors.New("quota plane unavailable")
	}
	return l.kvConsumptionLedger.Record(ctx, entry)
}

// A write whose marker failed, and whose ledger write fails only after a
// concurrent retry on this node has stored and removed the entry, must not
// keep its admission: no retry would ever take it, and every session on the
// account would be refused until the record is abandoned.
func TestRecordLedgerEntry_AConcurrentRetryThatStoresTheEntryLeavesNoKeptAdmission(t *testing.T) {
	svc, inner, _ := newConsumptionRecorder(t)
	kv := inner.(*kvConsumptionLedger)
	ledger := &retryRaceLedger{kvConsumptionLedger: kv, held: make(chan struct{}, 1), release: make(chan struct{})}
	svc.SetConsumptionLedger(ledger)
	t.Cleanup(svc.pendingLedger.stopDrainer)
	ctx := ContextWithTenant(context.Background(), "tenant-a")

	newEntry := func(entryID, sessionID string) ConsumptionEntry {
		entry := goneSessionEntry(time.Now().UTC())
		entry.EntryID = entryID
		entry.TenantID = "tenant-a"
		entry.SessionID = sessionID
		entry.AccountID = "acct-1"
		return entry
	}
	newHold := func(entryID, sessionID string) *turnAdmissionHold {
		raw, err := kv.AcquireTurnAdmission(ctx, "tenant-a", "acct-1", sessionID, "node-a/"+entryID, time.Now().UTC())
		if err != nil {
			t.Fatalf("AcquireTurnAdmission(%s): %v", sessionID, err)
		}
		return newTurnAdmissionHold(ctx, kv, nil, "tenant-a", "acct-1", sessionID, raw, defaultTurnAdmissionTiming(), time.Now())
	}
	stale := func() int {
		n, err := kv.StaleTurnAdmissions(ctx, "tenant-a", "acct-1", time.Now().UTC())
		if err != nil {
			t.Fatalf("StaleTurnAdmissions: %v", err)
		}
		return n
	}
	write := func(entry ConsumptionEntry, hold *turnAdmissionHold) chan bool {
		done := make(chan bool, 1)
		go func() { done <- svc.recordLedgerEntryHeld(ctx, entry, hold) }()
		select {
		case <-ledger.held:
		case <-time.After(10 * time.Second):
			t.Fatal("the original write never reached the ledger")
		}
		return done
	}
	finish := func(done chan bool) {
		close(ledger.release)
		select {
		case ok := <-done:
			if ok {
				t.Fatal("the original write reported success, want its failure")
			}
		case <-time.After(10 * time.Second):
			t.Fatal("the original write never returned")
		}
	}

	// The concurrent retry stores the entry while the original write, its
	// marker failed, is in flight; then the original write fails.
	done := write(newEntry("e-race", "sess-race"), newHold("e-race", "sess-race"))
	failed, err := svc.retryPendingEntries(ctx, svc.pendingLedger.all())
	if failed != 0 || err != nil {
		t.Fatalf("concurrent retry = %d failed, %v; want it stored", failed, err)
	}
	if got := svc.pendingLedger.size(); got != 0 {
		t.Fatalf("pending entries after the retry = %d, want 0", got)
	}
	finish(done)
	if svc.pendingLedger.isUnmarked("e-race") {
		t.Errorf("an unmarked hold was kept for an entry the ledger already holds")
	}
	if got := stale(); got != 0 {
		t.Errorf("stale admissions = %d, want 0: the ledger holds the entry", got)
	}
	assertNoTurnAdmissions(t, ctx, kv)
	if err := svc.refuseUnrecordedAdmissions(ctx, "tenant-a", "sess-other", "acct-1"); err != nil {
		t.Errorf("another session on the account = %v, want it not refused", err)
	}

	// The other order: the original write fails first and keeps its
	// admission; a later retry stores the entry and releases it.
	ledger.calls.Store(0)
	ledger.held = make(chan struct{}, 1)
	ledger.release = make(chan struct{})
	finish(write(newEntry("e-race-2", "sess-race-2"), newHold("e-race-2", "sess-race-2")))
	if !svc.pendingLedger.isUnmarked("e-race-2") {
		t.Errorf("no unmarked hold kept for an entry in neither the ledger nor the shared list")
	}
	if got := stale(); got != 1 {
		t.Errorf("stale admissions = %d, want 1 while the entry is unrecorded", got)
	}
	if failed, err := svc.retryPendingEntries(ctx, svc.pendingLedger.all()); failed != 0 {
		t.Fatalf("retry = %d failed, %v; want it stored", failed, err)
	}
	if svc.pendingLedger.isUnmarked("e-race-2") {
		t.Errorf("the unmarked hold outlived the retry that stored the entry")
	}
	if got := stale(); got != 0 {
		t.Errorf("stale admissions = %d, want 0 after the retry", got)
	}
	assertNoTurnAdmissions(t, ctx, kv)
}
