package serviceplane

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

const webName = "name:web:operator"

// gatedManifest is validManifest with a readiness probe on its container.
func gatedManifest() *Manifest {
	m := validManifest()
	m.Containers[0].ReadinessProbe = &Probe{TCPSocket: &TCPSocketProbe{Port: "https"}}
	return m
}

// deployGated deploys web with a readiness probe.
func deployGated(t *testing.T, f *fixture) *Service {
	t.Helper()
	svc, err := f.plane.Deploy(apiCtx(), "acme", f.sign(t, gatedManifest()))
	if err != nil {
		t.Fatal(err)
	}
	return svc
}

// stored reads web's record back.
func (f *fixture) stored(t *testing.T) *Service {
	t.Helper()
	svc, err := f.plane.Get(context.Background(), "acme", "web")
	if err != nil {
		t.Fatal(err)
	}
	return svc
}

func (f *fixture) setReady(t *testing.T, ready bool, reason string) {
	t.Helper()
	if err := f.plane.SetReady(context.Background(), "acme", "web", ready, reason); err != nil {
		t.Fatalf("SetReady(%v): %v", ready, err)
	}
}

func wantLedger(t *testing.T, f *fixture, want string) {
	t.Helper()
	if got := f.ledger.String(); got != want {
		t.Fatalf("registry calls = %q, want %q", got, want)
	}
}

func TestPlane_NameWaitsForFirstReady(t *testing.T) {
	for name, set := range map[string]func(*Container){
		"readiness probe": func(c *Container) { c.ReadinessProbe = &Probe{TCPSocket: &TCPSocketProbe{Port: "https"}} },
		"startup probe":   func(c *Container) { c.StartupProbe = &Probe{TCPSocket: &TCPSocketProbe{Port: "https"}} },
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			m := validManifest()
			set(&m.Containers[0])
			svc, err := f.plane.Deploy(apiCtx(), "acme", f.sign(t, m))
			if err != nil {
				t.Fatal(err)
			}
			if svc.State != StateRunning || svc.Unready == "" || svc.Grants[GrantName] != "" {
				t.Fatalf("deployed: state %s, unready %q, name %q", svc.State, svc.Unready, svc.Grants[GrantName])
			}
			if strings.Contains(f.ledger.String(), "grant name") {
				t.Fatalf("the name was registered before the first ready: %s", f.ledger)
			}
			f.ledger.reset()
			f.setReady(t, true, "")
			wantLedger(t, f, "grant name prior=")
			if got := f.stored(t); got.Unready != "" || got.Grants[GrantName] != webName || got.RenewClaim != nil {
				t.Fatalf("ready: unready %q, name %q, claim %v", got.Unready, got.Grants[GrantName], got.RenewClaim)
			}
		})
	}
}

func TestPlane_NoProbeRegistersAtLaunch(t *testing.T) {
	f := newFixture(t)
	if svc := f.deploy(t, "web"); svc.Unready != "" || svc.Grants[GrantName] != webName {
		t.Fatalf("unready %q, name %q", svc.Unready, svc.Grants[GrantName])
	}
}

func TestPlane_UnreadyInstanceLeavesTheRegistry(t *testing.T) {
	f := newFixture(t)
	deployGated(t, f)
	f.setReady(t, true, "")
	f.ledger.reset()
	f.setReady(t, false, "container web: probe failed")
	wantLedger(t, f, "revoke "+webName)
	got := f.stored(t)
	if got.State != StateRunning || got.Unready != "container web: probe failed" || got.RenewClaim != nil {
		t.Fatalf("state %s, unready %q, claim %v", got.State, got.Unready, got.RenewClaim)
	}
	if ref, ok := got.Grants[GrantName]; ok {
		t.Fatalf("the record still holds the name %q", ref)
	}
	if got.Grants[GrantIdentity] == "" {
		t.Fatal("the other grants went with the name")
	}
	// Another reason is recorded; the registry is not asked again.
	f.ledger.reset()
	f.setReady(t, false, "container web: another failure")
	wantLedger(t, f, "")
	if got := f.stored(t); got.Unready != "container web: another failure" {
		t.Fatalf("unready %q, want the later reason", got.Unready)
	}
	// The same report again writes nothing: every write would be lost.
	f.guard.setLoseSwaps(true)
	f.setReady(t, false, "container web: another failure")
}

func TestPlane_ReadyInstanceReturns(t *testing.T) {
	f := newFixture(t)
	deployGated(t, f)
	f.setReady(t, true, "")
	f.setReady(t, false, "")
	if got := f.stored(t); got.Unready != "not ready" {
		t.Fatalf("unready %q, want a reason", got.Unready)
	}
	f.ledger.reset()
	f.setReady(t, true, "")
	f.setReady(t, true, "")
	wantLedger(t, f, "grant name prior=")
	if got := f.stored(t); got.Unready != "" || got.Grants[GrantName] != webName {
		t.Fatalf("unready %q, name %q", got.Unready, got.Grants[GrantName])
	}
}

// A name whose revoke failed is still on the record: renewal leaves it to
// lapse, and the next report revokes it again.
func TestPlane_RenewNamesSkipsUnready(t *testing.T) {
	f := newFixture(t)
	deployGated(t, f)
	f.setReady(t, true, "")
	f.grants[GrantName].revoked = errors.New("registry unavailable")
	err := f.plane.SetReady(context.Background(), "acme", "web", false, "probe failed")
	wantErr(t, err, ErrGrant)
	if got := f.stored(t); got.Unready != "probe failed" || got.Grants[GrantName] != webName || got.RenewClaim != nil {
		t.Fatalf("unready %q, name %q, claim %v", got.Unready, got.Grants[GrantName], got.RenewClaim)
	}
	f.ledger.reset()
	if _, err := f.plane.RenewNames(context.Background()); err != nil {
		t.Fatal(err)
	}
	calls := f.ledger.String()
	if strings.Contains(calls, "grant name") {
		t.Fatalf("the name of an unready instance was renewed: %s", calls)
	}
	if !strings.Contains(calls, "grant identity") {
		t.Fatalf("the other grants were not renewed: %s", calls)
	}
	f.grants[GrantName].revoked = nil
	f.ledger.reset()
	f.setReady(t, false, "probe failed")
	wantLedger(t, f, "revoke "+webName)
	if ref, ok := f.stored(t).Grants[GrantName]; ok {
		t.Fatalf("the record still holds the name %q", ref)
	}
}

func TestPlane_SetReadyLosesToAVerbInFlight(t *testing.T) {
	t.Run("a verb holds the claim", func(t *testing.T) {
		f := newFixture(t)
		deployGated(t, f)
		var err error
		f.launcher.onLaunch = func(context.Context) error {
			f.ledger.reset()
			err = f.plane.SetReady(context.Background(), "acme", "web", true, "")
			wantLedger(t, f, "")
			return nil
		}
		svc, rerr := f.plane.Restart(apiCtx(), "acme", "web")
		if rerr != nil {
			t.Fatal(rerr)
		}
		wantErr(t, err, ErrTransition)
		if svc.State != StateRunning || svc.Unready == "" {
			t.Fatalf("state %s, unready %q", svc.State, svc.Unready)
		}
	})
	t.Run("a verb claims during the registration", func(t *testing.T) {
		f := newFixture(t)
		deployGated(t, f)
		f.ledger.reset()
		f.guard.setLoseAfter(1) // the claim lands, the settlement loses
		err := f.plane.SetReady(context.Background(), "acme", "web", true, "")
		wantErr(t, err, ErrConflict)
		wantLedger(t, f, "grant name prior=,revoke "+webName)
	})
	t.Run("the revoke of the unrecorded name fails too", func(t *testing.T) {
		f := newFixture(t)
		deployGated(t, f)
		f.grants[GrantName].revoked = errors.New("registry unavailable")
		f.guard.setLoseAfter(1)
		err := f.plane.SetReady(context.Background(), "acme", "web", true, "")
		wantErr(t, err, ErrConflict)
		wantErr(t, err, f.grants[GrantName].revoked)
	})
	t.Run("the claim itself loses", func(t *testing.T) {
		f := newFixture(t)
		deployGated(t, f)
		f.ledger.reset()
		f.guard.setLoseSwaps(true)
		wantErr(t, f.plane.SetReady(context.Background(), "acme", "web", true, ""), ErrConflict)
		wantLedger(t, f, "")
	})
	t.Run("a renewal holds the claim", func(t *testing.T) {
		f := newFixture(t)
		deployGated(t, f)
		cur, err := f.plane.store.load(context.Background(), "test", "acme", "web")
		if err != nil {
			t.Fatal(err)
		}
		held, at := *cur.svc, f.now()
		held.RenewClaim = &at
		if _, err := f.plane.store.swap(asPlatform(context.Background()), "test", cur, &held); err != nil {
			t.Fatal(err)
		}
		f.ledger.reset()
		wantErr(t, f.plane.SetReady(context.Background(), "acme", "web", true, ""), ErrConflict)
		wantLedger(t, f, "")
		f.advance(DefaultStaleClaim)
		f.setReady(t, true, "")
		wantLedger(t, f, "grant name prior=")
	})
}

func TestPlane_SetReadyRefusals(t *testing.T) {
	f := newFixture(t)
	wantErr(t, f.plane.SetReady(context.Background(), "acme", "web", true, ""), ErrNotFound)
	svc := deployGated(t, f)
	wantErr(t, f.plane.SetReady(context.Background(), "other", "web", true, ""), ErrNotFound)
	f.ledger.reset()
	wantErr(t, f.plane.SetReady(WithSlot(context.Background(), "b"), "acme", "web", true, ""), ErrTransition)
	wantErr(t, f.plane.SetReady(WithGeneration(context.Background(), "older"), "acme", "web", true, ""), ErrFenced)
	if _, err := f.plane.Stop(apiCtx(), "acme", "web"); err != nil {
		t.Fatal(err)
	}
	f.ledger.reset()
	wantErr(t, f.plane.SetReady(WithGeneration(context.Background(), svc.Generation), "acme", "web", true, ""), ErrTransition)
	wantLedger(t, f, "")
}

func TestPlane_AFailedRegistrationStaysUnready(t *testing.T) {
	f := newFixture(t)
	deployGated(t, f)
	f.grants[GrantName].fail = errors.New("registry unavailable")
	wantErr(t, f.plane.SetReady(context.Background(), "acme", "web", true, ""), ErrGrant)
	if got := f.stored(t); got.Unready == "" || got.RenewClaim != nil {
		t.Fatalf("unready %q, claim %v", got.Unready, got.RenewClaim)
	}
	f.grants[GrantName].fail = nil
	f.setReady(t, true, "")
	if got := f.stored(t); got.Grants[GrantName] != webName {
		t.Fatalf("name %q after the retry", got.Grants[GrantName])
	}
}

func TestPlane_ARestartWithholdsTheNameAgain(t *testing.T) {
	for name, revokeErr := range map[string]error{"revoked": nil, "the revoke fails": errors.New("registry unavailable")} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			deployGated(t, f)
			f.setReady(t, true, "")
			f.ledger.reset()
			f.grants[GrantName].revoked = revokeErr
			svc, err := f.plane.Restart(apiCtx(), "acme", "web")
			if err != nil {
				t.Fatal(err)
			}
			if svc.State != StateRunning || svc.Unready == "" {
				t.Fatalf("state %s, unready %q", svc.State, svc.Unready)
			}
			if kept := svc.Grants[GrantName] != ""; kept != (revokeErr != nil) {
				t.Fatalf("name on the record = %v with revoke error %v", kept, revokeErr)
			}
			calls := f.ledger.String()
			if !strings.Contains(calls, "revoke "+webName) || strings.Contains(calls, "grant name") {
				t.Fatalf("registry calls = %s", calls)
			}
		})
	}
}

// fillGated fills slot b of web with a release that has a readiness probe.
func fillGated(t *testing.T, f *fixture) {
	t.Helper()
	rel := &Release{Version: "v2", Kind: ReleaseService, Manifest: *gatedManifest()}
	if err := f.plane.FillSlot(context.Background(), 1, "b", rel); err != nil {
		t.Fatal(err)
	}
}

// shortSlotWait shortens the wait for a slot to be ready.
func shortSlotWait(t *testing.T, timeout time.Duration) {
	t.Helper()
	wait, poll := slotReadyTimeout, slotReadyPoll
	slotReadyTimeout, slotReadyPoll = timeout, time.Millisecond
	t.Cleanup(func() { slotReadyTimeout, slotReadyPoll = wait, poll })
}

func TestSwitchSlot_RefusesASlotThatIsNotReady(t *testing.T) {
	shortSlotWait(t, 20*time.Millisecond)
	f := newFixture(t)
	f.deploy(t, "web")
	fillGated(t, f)
	f.ledger.reset()
	wantErr(t, f.plane.SwitchSlot(context.Background(), 1, "acme", "web", "b"), ErrTransition)
	wantLedger(t, f, "")
	if got := strings.Join(f.launcher.running(), ","); got != "web@,web@b" {
		t.Fatalf("running %s: the refused switch halted an instance", got)
	}
	got := f.stored(t)
	if got.Slot != "" || got.State != StateRunning || got.Grants[GrantName] != webName {
		t.Fatalf("slot %q, state %s, name %q", got.Slot, got.State, got.Grants[GrantName])
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	slotReadyTimeout = time.Minute
	if err := f.plane.awaitSlotReady(ctx, 1, "acme", "web", "b"); err == nil {
		t.Fatal("a cancelled wait answered ready")
	}
}

func TestSwitchSlot_WaitsForTheSlotToBeReady(t *testing.T) {
	shortSlotWait(t, time.Minute)
	f := newFixture(t)
	f.deploy(t, "web")
	fillGated(t, f)
	f.ledger.reset()
	done := make(chan error, 1)
	go func() { done <- f.plane.SwitchSlot(context.Background(), 1, "acme", "web", "b") }()
	inB := WithSlot(context.Background(), "b")
	if err := f.plane.SetReady(inB, "acme", "web", true, ""); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	got := f.stored(t)
	if got.Slot != "b" || got.Unready != "" || got.SlotUnready != nil || got.Grants[GrantName] != webName {
		t.Fatalf("slot %q, unready %q, slots unready %v, name %q", got.Slot, got.Unready, got.SlotUnready, got.Grants[GrantName])
	}
	// The slot is the active instance now: its report moves the name.
	f.ledger.reset()
	if err := f.plane.SetReady(inB, "acme", "web", false, "probe failed"); err != nil {
		t.Fatal(err)
	}
	wantLedger(t, f, "revoke "+webName)
	// A switch back to the active slot does not register it either.
	f.ledger.reset()
	if err := f.plane.SwitchSlot(context.Background(), 1, "acme", "web", "b"); err != nil {
		t.Fatal(err)
	}
	wantLedger(t, f, "")
	// The report of the deployed instance the switch halted is refused.
	wantErr(t, f.plane.SetReady(context.Background(), "acme", "web", true, ""), ErrTransition)
}

// A job runs no probe, whatever its launcher admits: one that sets a probe
// is refused and not stored.
func TestDeployJob_RefusesAProbe(t *testing.T) {
	check := &Probe{Exec: &ExecProbe{Command: []string{"/bin/check"}}}
	for name, set := range map[string]func(*Container){
		"startup probe":  func(c *Container) { c.StartupProbe = check },
		"liveness probe": func(c *Container) { c.LivenessProbe = check },
	} {
		t.Run(name, func(t *testing.T) {
			f, adm := admitFixture(t, true)
			j := validJob()
			set(&j.Containers[0])
			sj, err := SignJob(j, "k1", f.key)
			if err != nil {
				t.Fatal(err)
			}
			_, err = f.plane.DeployJob(apiCtx(), "acme", sj)
			wantErr(t, err, ErrInvalidManifest)
			var pe *ProbeError
			if !errors.As(err, &pe) || pe.Field != "containers[0]" || len(adm.asked) != 1 {
				t.Fatalf("DeployJob = %v (launcher asked %v), want the plane's ProbeError", err, adm.asked)
			}
			if _, err := f.plane.GetJob(apiCtx(), "acme", j.Name); !errors.Is(err, ErrNotFound) {
				t.Fatalf("GetJob after a refused deploy = %v, want ErrNotFound", err)
			}
		})
	}
}

// The ports an instance is published at follow it: into its slot at the
// fill, to the service at the switch, and away at the drain.
func TestPlane_InstancesCarryTheirOwnPorts(t *testing.T) {
	shortSlotWait(t, time.Minute)
	ctx := context.Background()
	f := newFixture(t)
	f.launcher.publishes = true
	deployGated(t, f)
	fillGated(t, f)
	ports := func() map[string]string {
		t.Helper()
		all, err := f.plane.Instances(ctx)
		if err != nil {
			t.Fatal(err)
		}
		out := map[string]string{}
		for _, in := range all {
			if len(in.Manifest.Containers) == 0 || in.Manifest.Containers[0].ReadinessProbe == nil {
				t.Fatalf("instance %q carries no manifest of its own", in.Slot)
			}
			out[in.Slot] = in.Published["https"]
		}
		return out
	}
	if got := ports(); len(got) != 2 || got[""] != "web@.node.test:1" || got["b"] != "web@b.node.test:1" {
		t.Fatalf("instances after the fill = %v", got)
	}
	inB := WithSlot(ctx, "b")
	if err := f.plane.SetReady(inB, "acme", "web", true, ""); err != nil {
		t.Fatal(err)
	}
	if err := f.plane.SwitchSlot(ctx, 1, "acme", "web", "b"); err != nil {
		t.Fatal(err)
	}
	if got := ports(); len(got) != 1 || got["b"] != "web@b.node.test:1" {
		t.Fatalf("instances after the switch = %v", got)
	}
	rel := &Release{Version: "v3", Kind: ReleaseService, Manifest: *gatedManifest()}
	if err := f.plane.FillSlot(ctx, 1, "a", rel); err != nil {
		t.Fatal(err)
	}
	if got := ports(); len(got) != 2 || got["a"] != "web@a.node.test:1" {
		t.Fatalf("instances after the second fill = %v", got)
	}
	if err := f.plane.DrainSlot(ctx, 1, "acme", "web", "a"); err != nil {
		t.Fatal(err)
	}
	if _, held := f.stored(t).SlotPublished["a"]; held {
		t.Fatal("a drained slot kept its ports")
	}
	if _, err := f.plane.Stop(apiCtx(), "acme", "web"); err != nil {
		t.Fatal(err)
	}
	if got := ports(); len(got) != 0 {
		t.Fatalf("instances of a stopped service = %v", got)
	}
}

func TestPlane_AFilledSlotsReportOnlyRecords(t *testing.T) {
	f := newFixture(t)
	f.deploy(t, "web")
	fillGated(t, f)
	f.ledger.reset()
	inB := WithSlot(context.Background(), "b")
	if f.stored(t).SlotUnready["b"] == "" {
		t.Fatal("a filled slot with a readiness probe is ready before any report")
	}
	for _, ready := range []bool{true, false} {
		if err := f.plane.SetReady(inB, "acme", "web", ready, "probe failed"); err != nil {
			t.Fatal(err)
		}
		if got := f.stored(t).SlotUnready["b"]; (got == "") != ready {
			t.Fatalf("slot b unready %q after ready=%v", got, ready)
		}
	}
	wantLedger(t, f, "")
	if err := f.plane.DrainSlot(context.Background(), 1, "acme", "web", "b"); err != nil {
		t.Fatal(err)
	}
	if got := f.stored(t).SlotUnready; got != nil {
		t.Fatalf("a drained slot left %v", got)
	}
}
