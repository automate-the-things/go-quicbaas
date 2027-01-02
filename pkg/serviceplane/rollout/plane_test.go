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

package rollout

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jeremyhahn/go-quicbaas/pkg/serviceplane"
	"github.com/jeremyhahn/go-quicbaas/pkg/serviceplane/callertest"
	"github.com/jeremyhahn/go-quicbaas/pkg/serviceplane/serviceplanetest"
	"github.com/jeremyhahn/go-quicbaas/pkg/transparency/transparencytest"
)

// appraisal is an Appraiser that answers err.
type appraisal struct{ err error }

func (a appraisal) Appraise(context.Context, string, string, Slot, *serviceplane.Release) error {
	return a.err
}

// planeRig is a real plane with acme/web deployed, and the one controller
// that rolls its releases through the plane's slot verbs.
type planeRig struct {
	w     *world
	plane *serviceplane.Plane
	c     *Controller
}

// loggedPlaneStrategy is NewPlaneStrategy with a transparency log, which a
// switch requires.
func loggedPlaneStrategy(plane *serviceplane.Plane, appraiser Appraiser) ABSwitch {
	s := NewPlaneStrategy(plane, appraiser)
	s.Log = &transparencytest.Log{}
	return s
}

func newPlaneRig(t *testing.T, appraiser Appraiser) *planeRig {
	t.Helper()
	w := newWorld(t)
	plane := w.rt.Plane(t)
	if _, err := plane.Deploy(callertest.APIContext(), "acme", w.rt.Sign(t, "acme", "web")); err != nil {
		t.Fatal(err)
	}
	c := &Controller{
		ID: "node-1", Guard: w.guard, KV: w.kv, Verifier: w.rt.Verifier,
		Strategy: loggedPlaneStrategy(plane, appraiser),
	}
	plane.SetRoller(PlaneRoller{Controller: c})
	return &planeRig{w: w, plane: plane, c: c}
}

func TestPlaneRoller_RollsAReleaseIntoTheInactiveSlot(t *testing.T) {
	ctx := callertest.APIContext()
	r := newPlaneRig(t, appraisal{})
	svc, err := r.plane.Redeploy(ctx, "acme", r.w.release(t, "acme", "2.0.0", serviceplane.ReleaseService))
	if err != nil {
		t.Fatalf("Redeploy: %v", err)
	}
	if svc.State != serviceplane.StateRunning {
		t.Fatalf("state = %s, want running", svc.State)
	}
	if svc.Slot != string(SlotA) {
		t.Fatalf("slot = %q, want %q", svc.Slot, SlotA)
	}
	if svc.Release == nil || svc.Release.Version != "2.0.0" {
		t.Fatalf("release = %+v, want 2.0.0", svc.Release)
	}
	if len(svc.Grants) != len(serviceplane.GrantKinds) {
		t.Fatalf("grants = %v, want all %d", svc.Grants, len(serviceplane.GrantKinds))
	}
	// Deploy launched the first instance; the fill launched the slot's.
	if got := r.w.rt.Launcher.Launched(); len(got) != 2 || got[1] != "acme/web" {
		t.Fatalf("launched = %v, want the deployed and the slot instance", got)
	}
	slots, err := r.c.Slots(ctx, "acme", "web")
	if err != nil {
		t.Fatal(err)
	}
	if slots.Rollout == nil || slots.Rollout.Phase != PhaseDone || slots.Active != SlotA {
		t.Fatalf("slots = %+v, want the rollout done with slot a active", slots)
	}
}

// A release the plane's admission refuses, rolled out through the
// controller directly (not Plane.Redeploy's preflight) with both slots
// holding a release, is refused as the rollout is planned: no rollout is
// recorded, nothing is launched, and the inactive slot keeps the previous
// release, which a refused fill's rollback would drain.
func TestPlaneRoller_AdmissionRefusesBeforeAnySlotIsTouched(t *testing.T) {
	ctx := callertest.APIContext()
	r := newPlaneRig(t, appraisal{})
	for _, v := range []string{"2.0.0", "3.0.0"} {
		if _, err := r.plane.Redeploy(ctx, "acme", r.w.release(t, "acme", v, serviceplane.ReleaseService)); err != nil {
			t.Fatalf("Redeploy %s: %v", v, err)
		}
	}
	before, err := r.c.Slots(ctx, "acme", "web")
	if err != nil {
		t.Fatal(err)
	}
	launched := len(r.w.rt.Launcher.Launched())

	cases := []struct {
		name  string
		edit  func(*serviceplane.Manifest)
		field string
	}{
		{"replicas 2", func(m *serviceplane.Manifest) { two := 2; m.Scale = &serviceplane.Scale{Replicas: &two} }, "scale.replicas"},
		{"rolling", func(m *serviceplane.Manifest) { m.Rollout = &serviceplane.RolloutSpec{Strategy: "rolling"} }, "rollout.strategy"},
		{"maxSurge 2", func(m *serviceplane.Manifest) { two := 2; m.Rollout = &serviceplane.RolloutSpec{MaxSurge: &two} }, "rollout.maxSurge"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m := serviceplanetest.Manifest("acme", "web")
			tc.edit(m)
			sr, err := serviceplane.SignRelease(&serviceplane.Release{
				Kind:         serviceplane.ReleaseService,
				Version:      "4.0.0",
				Manifest:     *m,
				PolicyDigest: "sha256:" + strings.Repeat("cd", 32),
				Provenance:   "slsa://registry/web/4.0.0",
			}, serviceplanetest.KeyID, r.w.rt.Key)
			if err != nil {
				t.Fatal(err)
			}
			_, err = r.c.Roll(ctx, "acme", sr)
			var me *serviceplane.ManifestError
			if !errors.Is(err, serviceplane.ErrInvalidManifest) || !errors.As(err, &me) || me.Field != tc.field {
				t.Fatalf("Roll = %v, want ErrInvalidManifest on %s", err, tc.field)
			}
			if errors.Is(err, ErrRolledBack) || errors.Is(err, ErrRollback) {
				t.Fatalf("Roll = %v: the refusal rolled back a fill", err)
			}
			after, err := r.c.Slots(ctx, "acme", "web")
			if err != nil {
				t.Fatal(err)
			}
			if after.Active != before.Active || after.Rollout == nil || after.Rollout.Epoch != before.Rollout.Epoch || after.Rollout.Phase != PhaseDone {
				t.Fatalf("slots = %+v, want them as before the refusal: %+v", after, before)
			}
			if got := len(r.w.rt.Launcher.Launched()); got != launched {
				t.Fatalf("launched %d instances after the refusal, want %d", got, launched)
			}
			svc, err := r.plane.Get(ctx, "acme", "web")
			if err != nil {
				t.Fatal(err)
			}
			if held, ok := svc.Slots[string(SlotA)]; !ok || held.Version != "2.0.0" {
				t.Fatalf("inactive slot a = %+v (%t), want release 2.0.0 kept", held, ok)
			}
			if held, ok := svc.Slots[string(SlotB)]; !ok || held.Version != "3.0.0" || svc.Slot != string(SlotB) {
				t.Fatalf("active slot %s, b = %+v (%t), want release 3.0.0 active in b", svc.Slot, held, ok)
			}
		})
	}

	// Admission refuses a nil release and another tenant's.
	rel := serviceplane.Release{Kind: serviceplane.ReleaseService, Manifest: *serviceplanetest.Manifest("acme", "web")}
	if err := r.plane.AdmitRelease("acme", nil); !errors.Is(err, serviceplane.ErrInvalidManifest) {
		t.Fatalf("AdmitRelease(nil) = %v, want ErrInvalidManifest", err)
	}
	if err := r.plane.AdmitRelease("other", &rel); !errors.Is(err, serviceplane.ErrInvalidManifest) {
		t.Fatalf("AdmitRelease of another tenant's release = %v, want ErrInvalidManifest", err)
	}
	if err := r.plane.AdmitRelease("acme", &rel); err != nil {
		t.Fatalf("AdmitRelease of a served release: %v", err)
	}
}

// A release signed by a key other than the deploy manifest's is reported
// under its own key once a rollout switches the service to it, and the
// record keeps the signed envelope through a reload.
func TestPlaneRoller_ASwitchedReleaseReportsTheKeyThatSignedIt(t *testing.T) {
	ctx := callertest.APIContext()
	r := newPlaneRig(t, appraisal{})
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	r.w.rt.Verifier["release-2"] = pub
	sr, err := serviceplane.SignRelease(&serviceplane.Release{
		Kind:         serviceplane.ReleaseService,
		Version:      "2.0.0",
		Manifest:     *serviceplanetest.Manifest("acme", "web"),
		PolicyDigest: "sha256:" + strings.Repeat("cd", 32),
		Provenance:   "slsa://registry/web/2.0.0",
	}, "release-2", priv)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.plane.Redeploy(ctx, "acme", sr); err != nil {
		t.Fatalf("Redeploy: %v", err)
	}
	svc, err := r.plane.Get(ctx, "acme", "web")
	if err != nil {
		t.Fatal(err)
	}
	if svc.Signed.KeyID != serviceplanetest.KeyID {
		t.Fatalf("deploy manifest key = %q, want %q", svc.Signed.KeyID, serviceplanetest.KeyID)
	}
	if got := svc.KeyID(); got != "release-2" {
		t.Fatalf("KeyID = %q, want the release's key release-2", got)
	}
	if svc.Release == nil || svc.Release.Signed == nil || string(svc.Release.Signed.Payload) != string(sr.Payload) {
		t.Fatalf("release = %+v, want the signed envelope kept", svc.Release)
	}
	if held := svc.Slots[svc.Slot]; held.Signed == nil || held.Signed.KeyID != "release-2" {
		t.Fatalf("slot %s = %+v, want the signed release", svc.Slot, held)
	}
}

func TestPlaneRoller_AnAppraisalFailureKeepsTheActiveInstance(t *testing.T) {
	ctx := callertest.APIContext()
	r := newPlaneRig(t, appraisal{err: errors.New("evidence does not match")})
	_, err := r.plane.Redeploy(ctx, "acme", r.w.release(t, "acme", "2.0.0", serviceplane.ReleaseService))
	if !errors.Is(err, serviceplane.ErrRollout) {
		t.Fatalf("Redeploy = %v, want ErrRollout", err)
	}
	svc, err := r.plane.Get(ctx, "acme", "web")
	if err != nil {
		t.Fatal(err)
	}
	if svc.State != serviceplane.StateRunning || svc.Slot != "" || svc.Release != nil {
		t.Fatalf("service = %s slot %q release %+v, want the deployed instance running", svc.State, svc.Slot, svc.Release)
	}
	if len(svc.Slots) != 0 {
		t.Fatalf("slots = %v, want the filled slot drained", svc.Slots)
	}
	slots, err := r.c.Slots(ctx, "acme", "web")
	if err != nil {
		t.Fatal(err)
	}
	if slots.Rollout == nil || slots.Rollout.Phase != PhaseRolledBack || slots.Active != "" {
		t.Fatalf("slots = %+v, want the rollout rolled back and no active slot", slots)
	}
}

// recordingGuard records every slot record it writes and writes it through
// the guard it wraps.
type recordingGuard struct {
	serviceplane.Guard
	mu     sync.Mutex
	writes [][]byte
}

func (g *recordingGuard) record(value []byte) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.writes = append(g.writes, append([]byte(nil), value...))
}

func (g *recordingGuard) Create(ctx context.Context, key string, value []byte) (bool, error) {
	ok, err := g.Guard.Create(ctx, key, value)
	if ok && err == nil {
		g.record(value)
	}
	return ok, err
}

func (g *recordingGuard) Swap(ctx context.Context, key string, held, next []byte) (bool, error) {
	ok, err := g.Guard.Swap(ctx, key, held, next)
	if ok && err == nil {
		g.record(next)
	}
	return ok, err
}

// targetRelease is acme's web at version, unsigned, as a rollout holds it.
func targetRelease(version string) serviceplane.Release {
	return serviceplane.Release{Kind: serviceplane.ReleaseService, Version: version, Manifest: *serviceplanetest.Manifest("acme", "web")}
}

func TestPlaneRoller_StepFailureCheckpointsRollingBack(t *testing.T) {
	ctx := callertest.APIContext()
	r := newPlaneRig(t, appraisal{err: errors.New("evidence does not match")})
	rec := &recordingGuard{Guard: r.c.Guard}
	r.c.Guard = rec
	if _, err := r.plane.Redeploy(ctx, "acme", r.w.release(t, "acme", "2.0.0", serviceplane.ReleaseService)); !errors.Is(err, serviceplane.ErrRollout) {
		t.Fatalf("Redeploy = %v, want ErrRollout", err)
	}
	var phases []string
	rollingBack := -1
	for i, raw := range rec.writes {
		var slots Slots
		if err := json.Unmarshal(raw, &slots); err != nil {
			t.Fatal(err)
		}
		phases = append(phases, string(slots.Rollout.Phase)+"/"+string(slots.Rollout.Failed))
		if slots.Rollout.Phase == PhaseRollingBack && rollingBack < 0 {
			if slots.Rollout.Failed != PhaseAppraise {
				t.Fatalf("rolling_back write names failed %q, want appraise", slots.Rollout.Failed)
			}
			rollingBack = i
		}
	}
	if rollingBack < 0 || rollingBack != len(rec.writes)-2 {
		t.Fatalf("writes = %v, want a rolling_back checkpoint right before the last", phases)
	}
	if phases[len(phases)-1] != string(PhaseRolledBack)+"/"+string(PhaseAppraise) {
		t.Fatalf("writes = %v, want rolled_back last", phases)
	}
}

func TestPlaneRoller_ResumeOfRollingBackRollsBackNotForward(t *testing.T) {
	ctx := callertest.APIContext()
	r := newPlaneRig(t, appraisal{})
	target := targetRelease("2.0.0")
	// A real fill of slot b, as the interrupted rollout made it.
	if err := r.plane.FillSlot(ctx, 1, string(SlotB), &target); err != nil {
		t.Fatal(err)
	}
	deployed, err := r.plane.Get(ctx, "acme", "web")
	if err != nil {
		t.Fatal(err)
	}
	// The rollout failed its appraisal and checkpointed its rollback; the
	// controller then stopped before rolling back.
	raw, err := json.Marshal(&Slots{Tenant: "acme", Service: "web", Rollout: &Rollout{
		Tenant: "acme", Service: "web", Strategy: r.c.Strategy.Name(), To: SlotB, Target: target,
		Phase: PhaseRollingBack, Failed: PhaseAppraise, Owner: "node-0", Epoch: 1, Reason: "evidence does not match",
		Generation: deployed.Generation,
	}, Writer: ownerOf("web")})
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := r.w.guard.Create(ctx, slotsKey("acme", "web"), raw); err != nil || !ok {
		t.Fatalf("seed the rollout = %v, %v", ok, err)
	}

	got, err := r.c.ResumeAll(ctx)
	if !errors.Is(err, ErrRolledBack) {
		t.Fatalf("ResumeAll = %v, want rolled back", err)
	}
	if len(got) != 1 || got[0].Rollout.Phase != PhaseRolledBack || got[0].Active != "" {
		t.Fatalf("resumed %+v", got)
	}
	svc, err := r.plane.Get(ctx, "acme", "web")
	if err != nil {
		t.Fatal(err)
	}
	if _, filled := svc.Slots[string(SlotB)]; filled {
		t.Fatalf("slots = %v, want slot b drained", svc.Slots)
	}
	if svc.Slot != "" || svc.Release != nil || svc.State != serviceplane.StateRunning {
		t.Fatalf("service = %s slot %q release %+v, want no switch", svc.State, svc.Slot, svc.Release)
	}
	stored, err := r.c.Slots(ctx, "acme", "web")
	if err != nil || stored.Rollout.Phase != PhaseRolledBack {
		t.Fatalf("stored = %+v, %v", stored, err)
	}
}

// seedInFlight fills slot b for the deployed service and stores a rollout
// that stopped after the fill, bound to the deployment generation.
func seedInFlight(t *testing.T, r *planeRig) serviceplane.Release {
	t.Helper()
	ctx := callertest.APIContext()
	target := targetRelease("2.0.0")
	if err := r.plane.FillSlot(ctx, 1, string(SlotB), &target); err != nil {
		t.Fatal(err)
	}
	deployed, err := r.plane.Get(ctx, "acme", "web")
	if err != nil {
		t.Fatal(err)
	}
	if deployed.Generation == "" {
		t.Fatal("deploy stamped no generation")
	}
	seedRollout(t, r, target, deployed.Generation)
	return target
}

// seedRollout stores a rollout of the service that stopped after its fill,
// bound to generation and owned by the service's controller.
func seedRollout(t *testing.T, r *planeRig, target serviceplane.Release, generation string) {
	t.Helper()
	raw, err := json.Marshal(&Slots{Tenant: "acme", Service: "web", Rollout: &Rollout{
		Tenant: "acme", Service: "web", Strategy: r.c.Strategy.Name(), To: SlotB, Target: target,
		Phase: PhaseAppraise, Owner: "node-0", Epoch: 1, Generation: generation,
	}, Writer: ownerOf("web")})
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := r.w.guard.Create(callertest.APIContext(), slotsKey("acme", "web"), raw); err != nil || !ok {
		t.Fatalf("seed the rollout = %v, %v", ok, err)
	}
}

// undeployLeavingTheRollout undeploys the service, checks the undeploy
// deleted its slot record, and stores the rollout again as a node that
// stopped before that delete would have left it.
func undeployLeavingTheRollout(t *testing.T, r *planeRig) {
	t.Helper()
	ctx := callertest.APIContext()
	deployed, err := r.plane.Get(ctx, "acme", "web")
	if err != nil {
		t.Fatal(err)
	}
	target := seedInFlight(t, r)
	if err := r.plane.Undeploy(ctx, "acme", "web"); err != nil {
		t.Fatal(err)
	}
	if _, raw, err := r.c.load(ctx, "acme", "web"); err != nil || raw != nil {
		t.Fatalf("slot record after undeploy = %q, %v, want it deleted", raw, err)
	}
	seedRollout(t, r, target, deployed.Generation)
}

func TestPlaneRoller_ResumeAllRetiresARolloutOfAnUndeployedService(t *testing.T) {
	ctx := callertest.APIContext()
	r := newPlaneRig(t, appraisal{})
	undeployLeavingTheRollout(t, r)
	// The same name deployed again is a new deployment.
	if _, err := r.plane.Deploy(ctx, "acme", r.w.rt.Sign(t, "acme", "web")); err != nil {
		t.Fatal(err)
	}

	got, err := r.c.ResumeAll(ctx)
	if err != nil {
		t.Fatalf("ResumeAll = %v", err)
	}
	if len(got) != 1 || got[0].Rollout.Phase != PhaseRetired {
		t.Fatalf("resumed %+v, want the rollout retired", got)
	}
	svc, err := r.plane.Get(ctx, "acme", "web")
	if err != nil {
		t.Fatal(err)
	}
	if len(svc.Slots) != 0 || svc.Slot != "" || svc.Release != nil || svc.State != serviceplane.StateRunning || svc.Epoch != 0 {
		t.Fatalf("replacement = %s slot %q slots %v release %+v epoch %d, want it untouched", svc.State, svc.Slot, svc.Slots, svc.Release, svc.Epoch)
	}
	stored, err := r.c.Slots(ctx, "acme", "web")
	if err != nil || stored.Rollout.Phase != PhaseRetired {
		t.Fatalf("stored = %+v, %v", stored, err)
	}
	// A second resume finds nothing in flight.
	if again, err := r.c.ResumeAll(ctx); err != nil || len(again) != 0 {
		t.Fatalf("second ResumeAll = %+v, %v", again, err)
	}
	// The replacement rolls out from its own deployed instance, not from
	// the slots the retired rollout left.
	slots, err := r.c.Roll(ctx, "acme", r.w.release(t, "acme", "3.0.0", serviceplane.ReleaseService))
	if err != nil {
		t.Fatalf("Roll = %v", err)
	}
	if slots.Rollout.Phase != PhaseDone || slots.Rollout.From != "" || slots.Active != SlotA || slots.Rollout.Generation != svc.Generation {
		t.Fatalf("rollout %+v, want done from the deployed instance under generation %s", slots.Rollout, svc.Generation)
	}
}

func TestPlaneRoller_ResumeAllRetiresARolloutWhoseServiceIsGone(t *testing.T) {
	ctx := callertest.APIContext()
	r := newPlaneRig(t, appraisal{})
	undeployLeavingTheRollout(t, r)
	got, err := r.c.ResumeAll(ctx)
	if err != nil {
		t.Fatalf("ResumeAll = %v", err)
	}
	if len(got) != 1 || got[0].Rollout.Phase != PhaseRetired {
		t.Fatalf("resumed %+v, want the rollout retired", got)
	}
}

func TestPlaneRoller_ASlotChangeOfAnotherGenerationIsFenced(t *testing.T) {
	ctx := callertest.APIContext()
	r := newPlaneRig(t, appraisal{})
	target := targetRelease("2.0.0")
	stale := Fence{Tenant: "acme", Service: "web", Epoch: 5, Generation: "an-undeployed-generation"}
	slots := PlaneSlots{Plane: r.plane}
	if err := slots.Fill(ctx, stale, SlotB, &target); !errors.Is(err, serviceplane.ErrFenced) {
		t.Fatalf("Fill = %v, want fenced", err)
	}
	if err := (PlaneNames{Plane: r.plane}).Switch(ctx, stale, SlotB); !errors.Is(err, serviceplane.ErrFenced) {
		t.Fatalf("Switch = %v, want fenced", err)
	}
	svc, err := r.plane.Get(ctx, "acme", "web")
	if err != nil {
		t.Fatal(err)
	}
	if len(svc.Slots) != 0 || svc.Epoch != 0 || svc.State != serviceplane.StateRunning {
		t.Fatalf("service = %s slots %v epoch %d, want untouched", svc.State, svc.Slots, svc.Epoch)
	}
}

func TestPlaneRoller_AStaleEpochIsFenced(t *testing.T) {
	ctx := callertest.APIContext()
	r := newPlaneRig(t, appraisal{})
	sr := r.w.release(t, "acme", "2.0.0", serviceplane.ReleaseService)
	if _, err := r.plane.Redeploy(ctx, "acme", sr); err != nil {
		t.Fatal(err)
	}
	before, err := r.plane.Get(ctx, "acme", "web")
	if err != nil {
		t.Fatal(err)
	}
	rel := *before.Release
	rel.Version = "3.0.0"
	stale := Fence{Tenant: "acme", Service: "web", Epoch: before.Epoch - 1}
	if err := (PlaneSlots{Plane: r.plane}).Fill(ctx, stale, SlotB, &rel); !errors.Is(err, ErrFenced) {
		t.Fatalf("Fill = %v, want ErrFenced", err)
	}
	if err := (PlaneNames{Plane: r.plane}).Switch(ctx, stale, SlotB); !errors.Is(err, ErrFenced) {
		t.Fatalf("Switch = %v, want ErrFenced", err)
	}
	after, err := r.plane.Get(ctx, "acme", "web")
	if err != nil {
		t.Fatal(err)
	}
	if _, filled := after.Slots[string(SlotB)]; filled || after.Slot != before.Slot || after.Epoch != before.Epoch ||
		after.Revision != before.Revision {
		t.Fatalf("service = %+v, want it unchanged from %+v", after, before)
	}
}

// blockingName is the stub name grant; once armed, its Grant blocks until
// release is closed, so a switch holds its claim on the service.
type blockingName struct {
	stub    serviceplanetest.Grant
	armed   atomic.Bool
	once    sync.Once
	entered chan struct{}
	release chan struct{}
}

func (g *blockingName) Grant(ctx context.Context, m *serviceplane.Manifest, prior string) (string, error) {
	if g.armed.Load() {
		g.once.Do(func() { close(g.entered) })
		select {
		case <-g.release:
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
	return g.stub.Grant(ctx, m, prior)
}

func (g *blockingName) Kind() serviceplane.GrantKind { return g.stub.Kind() }

func (g *blockingName) Revoke(ctx context.Context, m *serviceplane.Manifest, ref string) error {
	return g.stub.Revoke(ctx, m, ref)
}

func TestPlaneRoller_ATakeoverDuringASwitchFinishesTheRollout(t *testing.T) {
	ctx := callertest.APIContext()
	w := newWorld(t)
	name := &blockingName{
		stub:    serviceplanetest.Grant{GrantKind: serviceplane.GrantName},
		entered: make(chan struct{}), release: make(chan struct{}),
	}
	for i, g := range w.rt.Grants {
		if g.Kind() == serviceplane.GrantName {
			w.rt.Grants[i] = name
		}
	}
	plane := w.rt.Plane(t)
	if _, err := plane.Deploy(ctx, "acme", w.rt.Sign(t, "acme", "web")); err != nil {
		t.Fatal(err)
	}
	c1 := &Controller{
		ID: "node-1", Guard: w.guard, KV: w.kv, Verifier: w.rt.Verifier,
		Strategy: loggedPlaneStrategy(plane, appraisal{}),
	}
	plane.SetRoller(PlaneRoller{Controller: c1})

	// The old leader's switch blocks in the name grant, holding the claim.
	name.armed.Store(true)
	first := make(chan error, 1)
	go func() {
		_, err := plane.Redeploy(ctx, "acme", w.release(t, "acme", "2.0.0", serviceplane.ReleaseService))
		first <- err
	}()
	released := false
	defer func() {
		if !released {
			close(name.release)
		}
		<-first
	}()
	select {
	case <-name.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("the switch never reached the name grant")
	}
	held, err := c1.Slots(ctx, "acme", "web")
	if err != nil || held.Rollout == nil {
		t.Fatalf("Slots = %+v, %v; want the rollout c1 claimed", held, err)
	}
	claimed := held.Rollout.Epoch

	// A new leader takes the rollout over while the switch still runs.
	c2 := &Controller{
		ID: "node-2", Guard: w.guard, KV: w.kv, Verifier: w.rt.Verifier,
		Strategy: loggedPlaneStrategy(plane, appraisal{}), RetryWait: 10 * time.Millisecond,
	}
	second := make(chan error, 1)
	go func() {
		_, err := c2.Resume(ctx, "acme", "web")
		second <- err
	}()
	deadline := time.Now().Add(5 * time.Second)
	for {
		s, err := c2.Slots(ctx, "acme", "web")
		if err == nil && s.Rollout != nil && s.Rollout.Epoch > claimed {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("c2 never took the rollout over: %+v, %v", s, err)
		}
		time.Sleep(5 * time.Millisecond)
	}
	// Let c2 meet the live claim, then let the old switch settle.
	time.Sleep(50 * time.Millisecond)
	close(name.release)
	released = true

	select {
	case err := <-second:
		if err != nil {
			t.Fatalf("Resume = %v, want the rollout finished", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Resume never returned")
	}
	slots, err := c2.Slots(ctx, "acme", "web")
	if err != nil {
		t.Fatal(err)
	}
	if slots.Rollout == nil || slots.Rollout.Phase != PhaseDone || slots.Active != SlotA {
		t.Fatalf("slots = %+v (rollout %+v), want the rollout done on slot a", slots, slots.Rollout)
	}
	svc, err := plane.Get(ctx, "acme", "web")
	if err != nil {
		t.Fatal(err)
	}
	if svc.State != serviceplane.StateRunning || svc.Slot != "a" {
		t.Fatalf("service = %s on slot %q, want running on slot a", svc.State, svc.Slot)
	}
}

// restartingLauncher is the stub launcher on a node that restarts containers
// and has lost every sandbox.
type restartingLauncher struct{ *serviceplanetest.Launcher }

func (restartingLauncher) ContainerExit(context.Context, *serviceplane.Service, string) (serviceplane.ExitStatus, error) {
	return serviceplane.ExitStatus{}, serviceplane.ErrInstanceGone
}

func (restartingLauncher) RestartContainer(context.Context, *serviceplane.Service, string) error {
	return serviceplane.ErrSandboxLost
}

// An instance whose sandbox is lost is replaced through the controller, on a
// node that does not lead too; a rollout in flight refuses the replacement,
// which the next report makes, and one of an earlier deployment does not.
func TestController_ReplacesAFailedInstance(t *testing.T) {
	ctx := callertest.APIContext()
	for _, tc := range []struct {
		name       string
		inFlight   bool
		generation string
		busy       bool
	}{
		{name: "no rollout"},
		{name: "a rollout in flight", inFlight: true, busy: true},
		{name: "a rollout of an earlier deployment", inFlight: true, generation: "an-undeployed-generation"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newWorld(t)
			plane := w.rt.PlaneOn(t, restartingLauncher{w.rt.Launcher})
			deployed, err := plane.Deploy(ctx, "acme", w.rt.Sign(t, "acme", "web"))
			if err != nil {
				t.Fatal(err)
			}
			c := &Controller{
				ID: "node-1", Guard: w.guard, KV: w.kv, Verifier: w.rt.Verifier,
				Strategy: loggedPlaneStrategy(plane, appraisal{}),
			}
			plane.SetRoller(PlaneRoller{Controller: c})
			if tc.inFlight {
				generation := tc.generation
				if generation == "" {
					generation = deployed.Generation
				}
				seedRollout(t, &planeRig{w: w, plane: plane, c: c}, targetRelease("2.0.0"), generation)
			}

			err = plane.InstanceFailed(ctx, "acme", "web", "web", "liveness probe: exit 1")
			svc, gerr := plane.Get(ctx, "acme", "web")
			if gerr != nil {
				t.Fatal(gerr)
			}
			launched := len(w.rt.Launcher.Launched())
			if svc.State != serviceplane.StateRunning {
				t.Fatalf("state = %s, want running", svc.State)
			}
			if tc.busy {
				if !errors.Is(err, ErrBusy) || !errors.Is(err, serviceplane.ErrLaunch) {
					t.Fatalf("InstanceFailed = %v, want ErrLaunch over ErrBusy", err)
				}
				if launched != 1 || svc.Unready == "" || svc.Grants[serviceplane.GrantName] != "" {
					t.Fatalf("launched %d, unready %q, grants %v; want no replacement and no name", launched, svc.Unready, svc.Grants)
				}
				return
			}
			if err != nil {
				t.Fatalf("InstanceFailed = %v", err)
			}
			if launched != 2 || svc.Restarts != 1 || svc.Unready != "" || svc.Grants[serviceplane.GrantName] == "" {
				t.Fatalf("launched %d, restarts %d, unready %q, grants %v; want one replacement, registered",
					launched, svc.Restarts, svc.Unready, svc.Grants)
			}
		})
	}

	// While the controller drives the service, the replacement is refused.
	r := newPlaneRig(t, appraisal{})
	release, err := r.c.claim("acme", "web")
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	ran := false
	err = r.c.ReplaceInstance(ctx, "acme", "web", func(context.Context) error { ran = true; return nil })
	if !errors.Is(err, ErrBusy) || ran {
		t.Fatalf("ReplaceInstance = %v, ran %t; want ErrBusy and no relaunch", err, ran)
	}
}

func TestPlaneRoller_NoRollerRefuses(t *testing.T) {
	ctx := callertest.APIContext()
	w := newWorld(t)
	plane := w.rt.Plane(t)
	if _, err := plane.Deploy(ctx, "acme", w.rt.Sign(t, "acme", "web")); err != nil {
		t.Fatal(err)
	}
	if _, err := plane.Redeploy(ctx, "acme", w.release(t, "acme", "2.0.0", serviceplane.ReleaseService)); !errors.Is(err, serviceplane.ErrConfig) {
		t.Fatalf("Redeploy = %v, want ErrConfig", err)
	}
	if got := w.rt.Launcher.Launched(); len(got) != 1 {
		t.Fatalf("launched = %v, want only the deployed instance", got)
	}
}
