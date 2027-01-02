package serviceplane

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/jeremyhahn/go-quicbaas/pkg/serviceplane/callertest"
)

// fillGated fills slot b with a release whose container has a readiness
// probe.
func fillGated(t *testing.T, f *fixture) {
	t.Helper()
	rel := &Release{Version: "v2", Kind: ReleaseService, Manifest: *gatedManifest()}
	if err := f.plane.FillSlot(callertest.APIContext(), 1, "b", rel); err != nil {
		t.Fatalf("fill slot b: %v", err)
	}
}

// shortSlotWait shortens the wait of a switch for its slot to be ready.
func shortSlotWait(t *testing.T, timeout time.Duration) {
	t.Helper()
	wait, poll := slotReadyTimeout, slotReadyPoll
	slotReadyTimeout, slotReadyPoll = timeout, time.Millisecond
	t.Cleanup(func() { slotReadyTimeout, slotReadyPoll = wait, poll })
}

func wantLedger(t *testing.T, f *fixture, want string) {
	t.Helper()
	if got := f.ledger.String(); got != want {
		t.Fatalf("registry calls %q, want %q", got, want)
	}
}

// TestSwitchSlot_RefusesASlotThatIsNotReady: a switch to a slot whose
// instance has not reported ready waits, and then refuses with the active
// instance untouched: it still runs, under its name.
func TestSwitchSlot_RefusesASlotThatIsNotReady(t *testing.T) {
	shortSlotWait(t, 20*time.Millisecond)
	f := newFixture(t)
	f.deploy(t, "web")
	name := getWeb(t, f).Grants[GrantName]
	fillGated(t, f)
	f.ledger.reset()
	wantErr(t, f.plane.SwitchSlot(callertest.APIContext(), 1, "acme", "web", "b"), ErrTransition)
	wantLedger(t, f, "")
	if got := strings.Join(f.launcher.running(), ","); got != "web@,web@b" {
		t.Fatalf("running %s: the refused switch halted an instance", got)
	}
	got := getWeb(t, f)
	if got.Slot != "" || got.State != StateRunning || got.Grants[GrantName] != name || name == "" || got.SlotUnready["b"] == "" {
		t.Fatalf("slot %q, state %s, name %q (was %q), slot b unready %q", got.Slot, got.State, got.Grants[GrantName], name, got.SlotUnready["b"])
	}
	// A wait whose context ends refuses too.
	ctx, cancel := context.WithCancel(callertest.APIContext())
	cancel()
	slotReadyTimeout = time.Minute
	wantErr(t, f.plane.SwitchSlot(ctx, 1, "acme", "web", "b"), ErrTransition)
}

// TestSwitchSlot_WaitsForTheSlotToBeReady: a switch waits for its slot's
// first ready report, then moves the name to it; the slot's reports then
// move the name, and the instance the first switch halted is refused.
func TestSwitchSlot_WaitsForTheSlotToBeReady(t *testing.T) {
	shortSlotWait(t, time.Minute)
	f := newFixture(t)
	f.deploy(t, "web")
	fillGated(t, f)
	f.ledger.reset()
	done := make(chan error, 1)
	go func() { done <- f.plane.SwitchSlot(callertest.APIContext(), 1, "acme", "web", "b") }()
	setReady(t, f, "b", true, "")
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	got := getWeb(t, f)
	if got.Slot != "b" || got.Unready != "" || got.SlotUnready != nil || got.Grants[GrantName] == "" {
		t.Fatalf("slot %q, unready %q, slots unready %v, name %q", got.Slot, got.Unready, got.SlotUnready, got.Grants[GrantName])
	}
	// The slot is the active instance now: its report moves the name.
	f.ledger.reset()
	setReady(t, f, "b", false, "probe failed")
	if got := f.ledger.String(); !strings.HasPrefix(got, "revoke "+string(GrantName)) {
		t.Fatalf("registry calls %q, want the name revoked", got)
	}
	// The report of the deployed instance the first switch halted is
	// refused.
	wantErr(t, f.plane.SetReady(callertest.APIContext(), "acme", "web", true, ""), ErrTransition)
}

// TestPlane_AFilledSlotsReportOnlyRecords: a filled slot's instance with a
// probe is unready from its fill; its reports record its readiness and call
// no grant, and a drain forgets it.
func TestPlane_AFilledSlotsReportOnlyRecords(t *testing.T) {
	f := newFixture(t)
	f.deploy(t, "web")
	fillGated(t, f)
	f.ledger.reset()
	if getWeb(t, f).SlotUnready["b"] == "" {
		t.Fatal("a filled slot with a readiness probe is ready before any report")
	}
	for _, ready := range []bool{true, false} {
		setReady(t, f, "b", ready, "probe failed")
		if got := getWeb(t, f).SlotUnready["b"]; (got == "") != ready {
			t.Fatalf("slot b unready %q after ready=%v", got, ready)
		}
	}
	wantLedger(t, f, "")
	if err := f.plane.DrainSlot(callertest.APIContext(), 1, "acme", "web", "b"); err != nil {
		t.Fatal(err)
	}
	if got := getWeb(t, f).SlotUnready; got != nil {
		t.Fatalf("a drained slot left %v", got)
	}
	// A slot that is not filled is refused.
	wantErr(t, f.plane.SetReady(WithSlot(callertest.APIContext(), "b"), "acme", "web", true, ""), ErrTransition)
}

// TestPlane_RunningServicesListsFilledSlots: the node probes a filled slot's
// instance too, at that slot's endpoint and with its manifest.
func TestPlane_RunningServicesListsFilledSlots(t *testing.T) {
	f := newFixture(t)
	f.deploy(t, "web")
	fillGated(t, f)
	got, err := f.plane.RunningServices(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].Slot != "" || got[1].Slot != "b" {
		t.Fatalf("running services %v, want the active instance and slot b", got)
	}
	b := got[1]
	if b.Endpoint != "web@b:8443" || b.Manifest.Containers[0].ReadinessProbe == nil {
		t.Fatalf("slot b at %q, probe %v; want its own endpoint and manifest", b.Endpoint, b.Manifest.Containers[0].ReadinessProbe)
	}
}
