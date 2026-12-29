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
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jeremyhahn/go-quicbaas/pkg/auth"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	"github.com/jeremyhahn/go-quicbaas/pkg/kvstore"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// orphanNode is one control-plane node of a cluster whose nodes share one
// ledger store.
func orphanNode(t *testing.T, ledger ConsumptionLedger, node string) *agentServiceImpl {
	t.Helper()
	svc, err := NewAgentService(NewAgentStore(kvstore.NewMemory()), map[string]AgentBackend{}, &capturingLogger{})
	if err != nil {
		t.Fatalf("NewAgentService: %v", err)
	}
	impl := svc.(*agentServiceImpl)
	impl.SetConsumptionLedger(ledger)
	impl.SetNode(node)
	impl.SetStoreAuditor(&recordingAuditor{})
	return impl
}

// operatorContext is a request of tenantID by the authenticated operator.
func operatorContext(tenantID, operator string) context.Context {
	ctx := ContextWithTenant(context.Background(), tenantID)
	return auth.SubjectIntoContext(ctx, interfaces.Subject{ID: operator, TenantID: tenantID, Authenticated: true})
}

// heldAdmission reads the session's admission record, failing when absent.
func heldAdmission(t *testing.T, ledger ConsumptionLedger, sessionID string) turnAdmission {
	t.Helper()
	held, found, err := ledger.(*kvConsumptionLedger).ReadTurnAdmission(context.Background(), "tenant-a", "acct-1", sessionID)
	if err != nil || !found {
		t.Fatalf("read admission of %s: found %v err %v", sessionID, found, err)
	}
	return held.rec
}

// TestClearOrphanedTurnAdmission_KilledNodeIsClearedThroughTheCommand kills
// a node holding an admission and clears it through the command from
// another node: refused while the holder renews it and while its node is
// present, cleared once the node that held it is gone, with an audit event
// naming the operator and the admission, and the session admits its next
// turn without a manual store delete.
func TestClearOrphanedTurnAdmission_KilledNodeIsClearedThroughTheCommand(t *testing.T) {
	ledger := NewConsumptionLedger(NewMemoryTaskKV())
	nodeA := orphanNode(t, ledger, "node-a")
	nodeB := orphanNode(t, ledger, "node-b")
	audit := &recordingAuditor{}
	nodeB.SetStoreAuditor(audit)
	ctx := ContextWithTenant(context.Background(), "tenant-a")
	start := time.Now().UTC()
	if err := nodeA.beatNodePresence(ctx, start); err != nil {
		t.Fatalf("node A presence: %v", err)
	}

	pooledSession(nodeA, "sess-1", "tenant-a", "proj-1", "acct-1")
	hold, err := nodeA.admitTurn(ctx, "sess-1", "turn-1")
	if err != nil || hold == nil {
		t.Fatalf("node A admit: hold %v err %v", hold, err)
	}
	// Node A is killed mid-turn: its renewal stops and it releases nothing.
	hold.stopRenewal()
	if rec := heldAdmission(t, ledger, "sess-1"); !strings.HasPrefix(rec.Holder, "node-a#") {
		t.Fatalf("holder = %q, want node A's incarnation", rec.Holder)
	}
	op := operatorContext("tenant-a", "operator-7")

	// While the record has not expired its holder may still renew it.
	nodeB.orphanClock = func() time.Time { return start }
	var live *TurnAdmissionHolderLiveError
	if _, err := nodeB.ClearOrphanedTurnAdmission(op, "tenant-a", "acct-1", "sess-1"); !errors.As(err, &live) || !errors.Is(err, ErrTurnAdmissionHolderLive) {
		t.Fatalf("clear of an unexpired admission = %v, want ErrTurnAdmissionHolderLive", err)
	}

	// Expired, but node A's incarnation is still present: refused.
	later := start.Add(time.Hour)
	nodeB.orphanClock = func() time.Time { return later }
	if err := nodeA.beatNodePresence(ctx, later); err != nil {
		t.Fatalf("node A presence: %v", err)
	}
	if _, err := nodeB.ClearOrphanedTurnAdmission(op, "tenant-a", "acct-1", "sess-1"); !errors.As(err, &live) || live.Node != "node-a" {
		t.Fatalf("clear while node A is present = %v, want ErrTurnAdmissionHolderLive naming node-a", err)
	}
	if orphans, err := nodeB.ListOrphanedTurnAdmissions(op, "tenant-a", ""); err != nil || len(orphans) != 0 {
		t.Fatalf("orphans while node A is present = %v, %v; want none", orphans, err)
	}

	// The session's next turn is refused while the record stays.
	store := ledger.(turnAdmissionStore)
	if _, err := store.AcquireTurnAdmission(ctx, "tenant-a", "acct-1", "sess-1", "node-b/turn-2", later); !errors.Is(err, errTurnAdmissionUnrecorded) {
		t.Fatalf("next turn before the clear = %v, want errTurnAdmissionUnrecorded", err)
	}

	// Node A restarts under its name: a new incarnation, so the admission
	// the killed one held is orphaned.
	nodeA.SetNode("node-a")
	if err := nodeA.beatNodePresence(ctx, later); err != nil {
		t.Fatalf("restarted node A presence: %v", err)
	}
	orphans, err := nodeB.ListOrphanedTurnAdmissions(op, "tenant-a", "")
	if err != nil || len(orphans) != 1 || orphans[0].SessionID != "sess-1" || orphans[0].Node != "node-a" || orphans[0].AccountID != "acct-1" {
		t.Fatalf("orphans = %+v, %v; want sess-1 on acct-1 held by node-a", orphans, err)
	}

	cleared, err := nodeB.ClearOrphanedTurnAdmission(op, "tenant-a", "acct-1", "sess-1")
	if err != nil || cleared.TurnID != "turn-1" {
		t.Fatalf("clear = %+v, %v; want turn-1's admission cleared", cleared, err)
	}
	if _, found, _ := ledger.(*kvConsumptionLedger).ReadTurnAdmission(ctx, "tenant-a", "acct-1", "sess-1"); found {
		t.Fatal("the cleared admission is still stored")
	}

	events := audit.all()
	if len(events) != 3 {
		t.Fatalf("audit events = %+v, want two refusals and one clear", events)
	}
	for i, e := range events {
		if e.Actor != "operator-7" || e.Resource != AuditResourceTurnAdmission || e.Action != AuditActionClearOrphan ||
			e.TenantID != "tenant-a" || !strings.HasPrefix(e.ResourceID, "acct-1/sess-1 held by node-a#") {
			t.Fatalf("audit event %d = %+v, want the operator and the admission named", i, e)
		}
		if want := i == 2; e.Success != want {
			t.Fatalf("audit event %d success = %v, want %v", i, e.Success, want)
		}
	}

	// No manual delete: node B admits the session's next turn.
	pooledSession(nodeB, "sess-1", "tenant-a", "proj-1", "acct-1")
	next, err := nodeB.admitTurn(ctx, "sess-1", "turn-2")
	if err != nil || next == nil {
		t.Fatalf("next turn after the clear: hold %v err %v", next, err)
	}
	next.release(ctx)
}

// TestClearOrphanedTurnAdmission_NodeWithNoPresence clears an expired
// admission whose node never came back.
func TestClearOrphanedTurnAdmission_NodeWithNoPresence(t *testing.T) {
	ledger := NewConsumptionLedger(NewMemoryTaskKV())
	nodeB := orphanNode(t, ledger, "node-b")
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	store := ledger.(turnAdmissionStore)
	ctx := context.Background()
	if _, err := store.AcquireTurnAdmission(ctx, "tenant-a", "acct-1", "sess-1", "node-a#inc-1/turn-1", now); err != nil {
		t.Fatalf("acquire: %v", err)
	}
	// A record written before incarnations names its node only.
	if _, err := store.AcquireTurnAdmission(ctx, "tenant-a", "acct-2", "sess-2", "node-c/turn-9", now); err != nil {
		t.Fatalf("acquire legacy: %v", err)
	}
	nodeB.orphanClock = func() time.Time { return now.Add(time.Hour) }
	op := operatorContext("tenant-a", "operator-7")

	orphans, err := nodeB.ListOrphanedTurnAdmissions(op, "tenant-a", "")
	if err != nil || len(orphans) != 2 || orphans[0].AccountID != "acct-1" || orphans[1].Node != "node-c" {
		t.Fatalf("orphans = %+v, %v; want acct-1's and acct-2's", orphans, err)
	}
	if orphans, err := nodeB.ListOrphanedTurnAdmissions(op, "tenant-a", "acct-2"); err != nil || len(orphans) != 1 || orphans[0].SessionID != "sess-2" {
		t.Fatalf("orphans of acct-2 = %+v, %v; want sess-2 only", orphans, err)
	}

	// Node C is present, in an incarnation that started before the legacy
	// record, which names no incarnation, was admitted: it is treated as
	// held by it.
	if err := ledger.(turnAdmissionOrphanStore).BeatNodePresence(ctx, "node-c", "inc-x", now.Add(-time.Minute), now.Add(time.Hour), time.Minute); err != nil {
		t.Fatalf("node C presence: %v", err)
	}
	if _, err := nodeB.ClearOrphanedTurnAdmission(op, "tenant-a", "acct-2", "sess-2"); !errors.Is(err, ErrTurnAdmissionHolderLive) {
		t.Fatalf("clear of a legacy record of a present node = %v, want ErrTurnAdmissionHolderLive", err)
	}

	if _, err := nodeB.ClearOrphanedTurnAdmission(op, "tenant-a", "acct-1", "sess-1"); err != nil {
		t.Fatalf("clear: %v", err)
	}
	if _, err := store.AcquireTurnAdmission(ctx, "tenant-a", "acct-1", "sess-1", "node-b#inc-2/turn-2", now.Add(time.Hour)); err != nil {
		t.Fatalf("acquire after the clear: %v", err)
	}
}

// TestClearOrphanedTurnAdmission_RecordsTheKeptEntry asserts a record that
// kept its turn's consumption has the entry recorded before it is cleared.
func TestClearOrphanedTurnAdmission_RecordsTheKeptEntry(t *testing.T) {
	ledger := NewConsumptionLedger(NewMemoryTaskKV())
	nodeB := orphanNode(t, ledger, "node-b")
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	store := ledger.(turnAdmissionStore)
	ctx := context.Background()
	held, err := store.AcquireTurnAdmission(ctx, "tenant-a", "acct-1", "sess-1", "node-a#inc-1/turn-1", now)
	if err != nil {
		t.Fatalf("acquire: %v", err)
	}
	if _, err := store.KeepTurnAdmission(ctx, "tenant-a", "acct-1", "sess-1", held, admissionTurnEntry(now)); err != nil {
		t.Fatalf("keep: %v", err)
	}
	nodeB.orphanClock = func() time.Time { return now.Add(time.Hour) }
	orphans, err := nodeB.ListOrphanedTurnAdmissions(operatorContext("tenant-a", "op"), "tenant-a", "acct-1")
	if err != nil || len(orphans) != 1 || !orphans[0].HoldsEntry || !orphans[0].Unrecorded {
		t.Fatalf("orphans = %+v, %v; want one holding its entry", orphans, err)
	}
	if _, err := nodeB.ClearOrphanedTurnAdmission(operatorContext("tenant-a", "op"), "tenant-a", "acct-1", "sess-1"); err != nil {
		t.Fatalf("clear: %v", err)
	}
	if entry := onlyLedgerEntry(t, ledger, "tenant-a"); entry.EntryID != "turn-1" {
		t.Fatalf("ledger entry = %+v, want turn-1's kept entry", entry)
	}
}

// TestClearOrphanedTurnAdmission_Refusals drives every refusal: no
// operator, another tenant, a missing admission, and a ledger that keeps no
// admissions. Each leaves the record in place.
func TestClearOrphanedTurnAdmission_Refusals(t *testing.T) {
	ledger := NewConsumptionLedger(NewMemoryTaskKV())
	nodeB := orphanNode(t, ledger, "node-b")
	audit := &recordingAuditor{}
	nodeB.SetStoreAuditor(audit)
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	if _, err := ledger.(turnAdmissionStore).AcquireTurnAdmission(context.Background(), "tenant-a", "acct-1", "sess-1", "node-a#inc-1/turn-1", now); err != nil {
		t.Fatalf("acquire: %v", err)
	}
	nodeB.orphanClock = func() time.Time { return now.Add(time.Hour) }

	unauthenticated := ContextWithTenant(context.Background(), "tenant-a")
	if _, err := nodeB.ClearOrphanedTurnAdmission(unauthenticated, "tenant-a", "acct-1", "sess-1"); !errors.Is(err, ErrTurnAdmissionOperatorRequired) {
		t.Fatalf("clear with no operator = %v, want ErrTurnAdmissionOperatorRequired", err)
	}
	other := operatorContext("tenant-b", "operator-b")
	if _, err := nodeB.ClearOrphanedTurnAdmission(other, "tenant-a", "acct-1", "sess-1"); !errors.Is(err, ErrTurnAdmissionNotFound) {
		t.Fatalf("clear by another tenant = %v, want ErrTurnAdmissionNotFound", err)
	}
	if _, err := nodeB.ListOrphanedTurnAdmissions(other, "tenant-a", ""); !errors.Is(err, ErrTurnAdmissionNotFound) {
		t.Fatalf("list by another tenant = %v, want ErrTurnAdmissionNotFound", err)
	}
	op := operatorContext("tenant-a", "operator-7")
	if _, err := nodeB.ClearOrphanedTurnAdmission(op, "tenant-a", "acct-1", "sess-404"); !errors.Is(err, ErrTurnAdmissionNotFound) {
		t.Fatalf("clear of a missing admission = %v, want ErrTurnAdmissionNotFound", err)
	}
	if len(audit.all()) != 0 {
		t.Fatalf("audit events = %+v, want none for a refused request", audit.all())
	}
	heldAdmission(t, ledger, "sess-1")

	// The system tenant's operator is no exception: naming a tenant is not
	// an authorization.
	root := operatorContext(SystemTenantID, "root")
	if _, err := nodeB.ClearOrphanedTurnAdmission(root, "tenant-a", "acct-1", "sess-1"); !errors.Is(err, ErrTurnAdmissionNotFound) {
		t.Fatalf("clear by the system operator of another tenant = %v, want ErrTurnAdmissionNotFound", err)
	}
	if _, err := nodeB.ListOrphanedTurnAdmissions(root, "tenant-a", ""); !errors.Is(err, ErrTurnAdmissionNotFound) {
		t.Fatalf("list by the system operator of another tenant = %v, want ErrTurnAdmissionNotFound", err)
	}
	// An operator whose own tenant is another, on a request bound to this
	// one, and an operator on a request bound to no tenant, are refused too.
	mismatched := auth.SubjectIntoContext(ContextWithTenant(context.Background(), "tenant-a"),
		interfaces.Subject{ID: "operator-b", TenantID: "tenant-b", Authenticated: true})
	untenanted := auth.SubjectIntoContext(context.Background(),
		interfaces.Subject{ID: "operator-x", Authenticated: true})
	for name, ctx := range map[string]context.Context{"another tenant's operator": mismatched, "no tenant": untenanted} {
		if _, err := nodeB.ClearOrphanedTurnAdmission(ctx, "tenant-a", "acct-1", "sess-1"); !errors.Is(err, ErrTurnAdmissionNotFound) {
			t.Fatalf("clear by %s = %v, want ErrTurnAdmissionNotFound", name, err)
		}
	}
	// A list shows accounts, sessions and holders: it needs an operator too.
	if _, err := nodeB.ListOrphanedTurnAdmissions(unauthenticated, "tenant-a", ""); !errors.Is(err, ErrTurnAdmissionOperatorRequired) {
		t.Fatalf("list with no operator = %v, want ErrTurnAdmissionOperatorRequired", err)
	}
	heldAdmission(t, ledger, "sess-1")
	if _, err := nodeB.ClearOrphanedTurnAdmission(op, "tenant-a", "acct-1", "sess-1"); err != nil {
		t.Fatalf("clear by the tenant's operator: %v", err)
	}

	nodeB.SetConsumptionLedger(nil)
	if _, err := nodeB.ListOrphanedTurnAdmissions(op, "tenant-a", ""); !errors.Is(err, ErrTurnAdmissionsUnsupported) {
		t.Fatalf("list with no admission ledger = %v, want ErrTurnAdmissionsUnsupported", err)
	}
}

// failingPresenceStore is an admission store whose presence cannot be read.
type failingPresenceStore struct{ turnAdmissionOrphanStore }

func (failingPresenceStore) ReadNodePresence(context.Context, string) (nodePresence, bool, error) {
	return nodePresence{}, false, errors.New("store unreachable")
}

// TestHolderLive_UnreadablePresenceIsNotGone asserts a presence that cannot
// be read refuses the decision instead of reading as a gone node.
func TestHolderLive_UnreadablePresenceIsNotGone(t *testing.T) {
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	rec := turnAdmission{Holder: "node-a#inc-1/turn-1", ExpiresAt: now.Add(-time.Minute)}
	live, _, err := holderLive(context.Background(), failingPresenceStore{}, rec, now)
	if err == nil || live {
		t.Fatalf("holderLive with an unreadable presence = live %v err %v, want an error", live, err)
	}
}

func TestNodeOfHolder(t *testing.T) {
	for holder, want := range map[string][2]string{
		"node-a#inc-1/turn-1": {"node-a", "inc-1"},
		"node-a/turn-1":       {"node-a", ""},
		"gpu-01:9091#i/t":     {"gpu-01:9091", "i"},
		"bare":                {"bare", ""},
	} {
		node, inc := nodeOfHolder(holder)
		if node != want[0] || inc != want[1] {
			t.Errorf("nodeOfHolder(%q) = %q, %q; want %q, %q", holder, node, inc, want[0], want[1])
		}
	}
	if got := admissionHolder("node-a", "inc-1", "turn-1"); got != "node-a#inc-1/turn-1" {
		t.Errorf("admissionHolder = %q", got)
	}
	if got := turnIDOfHolder(admissionHolder("node-a", "inc-1", "turn-1")); got != "turn-1" {
		t.Errorf("turn of holder = %q, want turn-1", got)
	}
}

// routingLedgerKV is tenantRoutingTaskKV with the compare-and-swap the
// admission ledger needs, routed by the context like everything else.
type routingLedgerKV struct{ *tenantRoutingTaskKV }

func (k routingLedgerKV) CompareAndSwap(ctx context.Context, key string, expected, next []byte) (bool, error) {
	store, ok := k.resolve(ctx).(guardedSwapper)
	if !ok {
		return false, errNoGuardedCreate
	}
	return store.CompareAndSwap(ctx, key, expected, next)
}

// expiredAdmission stores an admission of sess-1 on tenant-a/acct-1, held by
// holder and admitted at now, and returns its stored bytes.
func expiredAdmission(t *testing.T, ledger ConsumptionLedger, holder string, now time.Time) []byte {
	t.Helper()
	raw, err := ledger.(turnAdmissionStore).AcquireTurnAdmission(ContextWithTenant(context.Background(), "tenant-a"), "tenant-a", "acct-1", "sess-1", holder, now)
	if err != nil {
		t.Fatalf("acquire: %v", err)
	}
	return raw
}

// storedAdmissionBytes reads sess-1's admission bytes, failing when absent.
func storedAdmissionBytes(t *testing.T, ledger ConsumptionLedger) []byte {
	t.Helper()
	held, found, err := ledger.(*kvConsumptionLedger).ReadTurnAdmission(ContextWithTenant(context.Background(), "tenant-a"), "tenant-a", "acct-1", "sess-1")
	if err != nil || !found {
		t.Fatalf("read admission: found %v err %v", found, err)
	}
	return held.raw
}

// TestClearOrphanedTurnAdmission_PresenceIsReadWhereTheSweepWroteIt runs on
// a store routed by the context's tenant, as a barrier-isolated tenant's is:
// the sweep beats on a context naming no tenant, the operator reads under
// its own, and a node that is beating is still found present.
func TestClearOrphanedTurnAdmission_PresenceIsReadWhereTheSweepWroteIt(t *testing.T) {
	routed := routingLedgerKV{newTenantRoutingTaskKV()}
	ledger := NewConsumptionLedger(routed)
	nodeA := orphanNode(t, ledger, "node-a")
	nodeB := orphanNode(t, ledger, "node-b")
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	expiredAdmission(t, ledger, admissionHolder("node-a", nodeA.incarnation, "turn-1"), now)
	later := now.Add(time.Hour)
	nodeB.orphanClock = func() time.Time { return later }
	// The maintenance sweep's context names no tenant.
	if err := nodeA.beatNodePresence(context.Background(), later); err != nil {
		t.Fatalf("node A presence: %v", err)
	}
	op := operatorContext("tenant-a", "operator-7")
	if _, err := nodeB.ClearOrphanedTurnAdmission(op, "tenant-a", "acct-1", "sess-1"); !errors.Is(err, ErrTurnAdmissionHolderLive) {
		t.Fatalf("clear while node A beats = %v, want ErrTurnAdmissionHolderLive", err)
	}
	if orphans, err := nodeB.ListOrphanedTurnAdmissions(op, "tenant-a", ""); err != nil || len(orphans) != 0 {
		t.Fatalf("orphans while node A beats = %+v, %v; want none", orphans, err)
	}
	if routed.addressed(SystemTenantID) == 0 || routed.addressed("") != 0 {
		t.Fatalf("presence addressed system %d times and the unbound namespace %d times; want the system tenant's store only",
			routed.addressed(SystemTenantID), routed.addressed(""))
	}
}

// TestPresenceContext_DropsTheCallersTenant asserts presence is addressed to
// the system tenant whatever tenant the caller's request carries: the request
// tenant, which a tenant-routed store reads first, is gone, and the caller's
// cancellation still applies.
func TestPresenceContext_DropsTheCallersTenant(t *testing.T) {
	parent, cancel := context.WithCancel(tenantctx.WithTenant(operatorContext("tenant-a", "operator-7"), "tenant-a"))
	defer cancel()
	ctx := presenceContext(parent)
	if tenantID, bound := tenantctx.Lookup(ctx); bound {
		t.Fatalf("request tenant of the presence context = %q, want unbound", tenantID)
	}
	if got := TenantFromContext(ctx); got != SystemTenantID {
		t.Fatalf("routing tenant of the presence context = %q, want %q", got, SystemTenantID)
	}
	cancel()
	if !errors.Is(ctx.Err(), context.Canceled) {
		t.Fatalf("presence context after the caller cancelled = %v, want context.Canceled", ctx.Err())
	}
}

// TestClearOrphanedTurnAdmission_LedgerConflictKeepsTheAdmission asserts a
// kept entry the ledger holds other bytes for fails the clear and leaves the
// admission, with its entry, for reconciliation.
func TestClearOrphanedTurnAdmission_LedgerConflictKeepsTheAdmission(t *testing.T) {
	ledger := NewConsumptionLedger(NewMemoryTaskKV())
	nodeB := orphanNode(t, ledger, "node-b")
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	ctx := context.Background()
	held := expiredAdmission(t, ledger, "node-a#inc-1/turn-1", now)
	if _, err := ledger.(turnAdmissionStore).KeepTurnAdmission(ctx, "tenant-a", "acct-1", "sess-1", held, admissionTurnEntry(now)); err != nil {
		t.Fatalf("keep: %v", err)
	}
	kept := storedAdmissionBytes(t, ledger)
	// The ledger already holds other bytes under the turn's entry ID.
	if err := ledger.Record(ctx, admissionTurnEntry(now.Add(-time.Minute))); err != nil {
		t.Fatalf("record the conflicting entry: %v", err)
	}
	nodeB.orphanClock = func() time.Time { return now.Add(time.Hour) }
	var conflict *ConsumptionConflictError
	if _, err := nodeB.ClearOrphanedTurnAdmission(operatorContext("tenant-a", "op"), "tenant-a", "acct-1", "sess-1"); !errors.As(err, &conflict) {
		t.Fatalf("clear over a ledger conflict = %v, want ConsumptionConflictError", err)
	}
	if got := storedAdmissionBytes(t, ledger); !bytes.Equal(got, kept) {
		t.Fatalf("admission after the refused clear = %s, want it unchanged: %s", got, kept)
	}
}

// plainAuditor records events but cannot say whether one was written.
type plainAuditor struct{ events []StoreAuditEvent }

func (a *plainAuditor) RecordStoreEvent(_ context.Context, event StoreAuditEvent) {
	a.events = append(a.events, event)
}

// failingDurableAuditor's durable records all fail.
type failingDurableAuditor struct{ recordingAuditor }

func (a *failingDurableAuditor) RecordStoreEventDurably(context.Context, StoreAuditEvent) error {
	return errors.New("audit chain unavailable")
}

// TestClearOrphanedTurnAdmission_NeedsADurableAuditRecord asserts a clear
// that cannot record its audit event before the delete deletes nothing: no
// auditor, one that cannot record durably, and one whose record fails.
func TestClearOrphanedTurnAdmission_NeedsADurableAuditRecord(t *testing.T) {
	ledger := NewConsumptionLedger(NewMemoryTaskKV())
	nodeB := orphanNode(t, ledger, "node-b")
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	held := expiredAdmission(t, ledger, "node-a#inc-1/turn-1", now)
	nodeB.orphanClock = func() time.Time { return now.Add(time.Hour) }
	op := operatorContext("tenant-a", "operator-7")
	for name, auditor := range map[string]StoreAuditor{
		"none":            nil,
		"not durable":     &plainAuditor{},
		"failing durably": &failingDurableAuditor{},
	} {
		nodeB.SetStoreAuditor(auditor)
		if _, err := nodeB.ClearOrphanedTurnAdmission(op, "tenant-a", "acct-1", "sess-1"); !errors.Is(err, ErrTurnAdmissionAuditUnavailable) {
			t.Fatalf("clear with auditor %s = %v, want ErrTurnAdmissionAuditUnavailable", name, err)
		}
		if got := storedAdmissionBytes(t, ledger); !bytes.Equal(got, held) {
			t.Fatalf("admission after a clear with auditor %s = %s, want it unchanged", name, got)
		}
	}
	audit := &recordingAuditor{}
	nodeB.SetStoreAuditor(audit)
	if _, err := nodeB.ClearOrphanedTurnAdmission(op, "tenant-a", "acct-1", "sess-1"); err != nil {
		t.Fatalf("clear with a durable auditor: %v", err)
	}
	if events := audit.all(); len(events) != 1 || !events[0].Success || events[0].Actor != "operator-7" {
		t.Fatalf("audit events = %+v, want the clear recorded once", events)
	}
}

// beatOnReadStore is the ledger, beating node's presence after the first
// presence read: a heartbeat that resumes between the clear's check and its
// delete.
type beatOnReadStore struct {
	*kvConsumptionLedger
	reads int
	beat  func()
}

func (s *beatOnReadStore) ReadNodePresence(ctx context.Context, node string) (nodePresence, bool, error) {
	p, found, err := s.kvConsumptionLedger.ReadNodePresence(ctx, node)
	s.reads++
	if s.reads == 1 {
		s.beat()
	}
	return p, found, err
}

// TestClearOrphanedTurnAdmission_HeartbeatDuringTheClearRefusesIt asserts a
// holder whose node beats again after the clear first found it gone is
// refused, and its admission is left exactly as it was.
func TestClearOrphanedTurnAdmission_HeartbeatDuringTheClearRefusesIt(t *testing.T) {
	base := NewConsumptionLedger(NewMemoryTaskKV()).(*kvConsumptionLedger)
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	later := now.Add(time.Hour)
	held := expiredAdmission(t, base, "node-a#inc-1/turn-1", now)
	store := &beatOnReadStore{kvConsumptionLedger: base, beat: func() {
		if err := base.BeatNodePresence(context.Background(), "node-a", "inc-1", now, later, time.Minute); err != nil {
			t.Errorf("node A presence: %v", err)
		}
	}}
	nodeB := orphanNode(t, store, "node-b")
	nodeB.orphanClock = func() time.Time { return later }
	if _, err := nodeB.ClearOrphanedTurnAdmission(operatorContext("tenant-a", "op"), "tenant-a", "acct-1", "sess-1"); !errors.Is(err, ErrTurnAdmissionHolderLive) {
		t.Fatalf("clear across a resumed heartbeat = %v, want ErrTurnAdmissionHolderLive", err)
	}
	if got := storedAdmissionBytes(t, base); !bytes.Equal(got, held) {
		t.Fatalf("admission after the refused clear = %s, want it unchanged: %s", got, held)
	}
}

// TestReadNodePresence_RecordWithoutEvidenceIsAnError asserts a stored
// presence that decodes but names no usable node, incarnation or times is
// an error, so a clear is refused rather than reading the node as gone.
func TestReadNodePresence_RecordWithoutEvidenceIsAnError(t *testing.T) {
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	later := now.Add(time.Hour)
	valid := nodePresence{Node: "node-a", Incarnation: "inc-1", StartedAt: now, BeatAt: later, ExpiresAt: later.Add(time.Minute)}
	encode := func(edit func(*nodePresence)) string {
		p := valid
		edit(&p)
		raw, err := json.Marshal(p)
		if err != nil {
			t.Fatalf("encode: %v", err)
		}
		return string(raw)
	}
	for name, raw := range map[string]string{
		"null":              "null",
		"empty":             "{}",
		"no incarnation":    encode(func(p *nodePresence) { p.Incarnation = "" }),
		"another node":      encode(func(p *nodePresence) { p.Node = "node-z" }),
		"no expiry":         encode(func(p *nodePresence) { p.ExpiresAt = time.Time{} }),
		"no start":          encode(func(p *nodePresence) { p.StartedAt = time.Time{} }),
		"expires before it": encode(func(p *nodePresence) { p.ExpiresAt = p.BeatAt.Add(-time.Second) }),
	} {
		t.Run(name, func(t *testing.T) {
			kv := NewMemoryTaskKV()
			ledger := NewConsumptionLedger(kv)
			expiredAdmission(t, ledger, "node-a#inc-2/turn-1", now)
			if err := kv.Put(presenceContext(context.Background()), nodePresenceKeyspace+"node-a", []byte(raw)); err != nil {
				t.Fatalf("put presence: %v", err)
			}
			if _, found, err := ledger.(*kvConsumptionLedger).ReadNodePresence(context.Background(), "node-a"); !errors.Is(err, errNodePresenceInvalid) || found {
				t.Fatalf("read presence %s = found %v err %v, want errNodePresenceInvalid", raw, found, err)
			}
			nodeB := orphanNode(t, ledger, "node-b")
			nodeB.orphanClock = func() time.Time { return later }
			if _, err := nodeB.ClearOrphanedTurnAdmission(operatorContext("tenant-a", "op"), "tenant-a", "acct-1", "sess-1"); !errors.Is(err, errNodePresenceInvalid) {
				t.Fatalf("clear with presence %s = %v, want errNodePresenceInvalid", raw, err)
			}
		})
	}
}

// TestClearOrphanedTurnAdmission_LegacyAdmissionOfARestartedNode asserts an
// admission written before incarnations, by a node since killed and
// restarted under its name on this version, is orphaned: it predates the
// incarnation now beating.
func TestClearOrphanedTurnAdmission_LegacyAdmissionOfARestartedNode(t *testing.T) {
	ledger := NewConsumptionLedger(NewMemoryTaskKV())
	nodeB := orphanNode(t, ledger, "node-b")
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	later := now.Add(time.Hour)
	expiredAdmission(t, ledger, "node-c/turn-9", now)
	if err := ledger.(turnAdmissionOrphanStore).BeatNodePresence(context.Background(), "node-c", "inc-new", now.Add(30*time.Minute), later, time.Minute); err != nil {
		t.Fatalf("restarted node C presence: %v", err)
	}
	nodeB.orphanClock = func() time.Time { return later }
	op := operatorContext("tenant-a", "op")
	orphans, err := nodeB.ListOrphanedTurnAdmissions(op, "tenant-a", "")
	if err != nil || len(orphans) != 1 || orphans[0].Node != "node-c" {
		t.Fatalf("orphans = %+v, %v; want node C's legacy admission", orphans, err)
	}
	if _, err := nodeB.ClearOrphanedTurnAdmission(op, "tenant-a", "acct-1", "sess-1"); err != nil {
		t.Fatalf("clear of the legacy admission: %v", err)
	}
}
