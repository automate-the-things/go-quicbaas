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

package serviceplane

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jeremyhahn/go-quicbaas/pkg/writerclass"
)

// Roller rolls a tenant's service out to a signed release: the one
// leader-elected rollout controller (rollout.PlaneRoller), which verifies
// the release, fills the service's inactive slot, appraises it and
// switches to it through FillSlot, SwitchSlot and DrainSlot. It answers the
// service the release is for.
type Roller interface {
	Roll(ctx context.Context, tenant string, sr *SignedRelease) (service string, err error)
}

// RollerFunc adapts a function to a Roller.
type RollerFunc func(ctx context.Context, tenant string, sr *SignedRelease) (string, error)

// Roll calls f.
func (f RollerFunc) Roll(ctx context.Context, tenant string, sr *SignedRelease) (string, error) {
	return f(ctx, tenant, sr)
}

// Redeploy moves a deployed service of tenant to the signed release sr:
// the release (image, manifest, policy, reference values, provenance) is
// rolled out through the plane's Roller into the service's inactive slot,
// appraised, and switched to; a failure rolls back and leaves the active
// slot serving. A plane built without a Roller refuses with ErrConfig.
func (p *Plane) Redeploy(ctx context.Context, tenant string, sr *SignedRelease) (*Service, error) {
	if p.roller == nil {
		return nil, &ServiceError{Op: string(VerbRedeploy), Tenant: tenant, Sentinel: ErrConfig,
			Cause: errors.New("a redeploy rolls a release out through the rollout controller, and this plane has none")}
	}
	if sr == nil {
		return nil, &ServiceError{Op: string(VerbRedeploy), Tenant: tenant, Sentinel: ErrSignature,
			Cause: errors.New("no signed release")}
	}
	if err := p.admitRelease(tenant, sr); err != nil {
		return nil, err
	}
	if err := p.redeployManager(ctx, tenant, sr); err != nil {
		return nil, err
	}
	name, err := p.roller.Roll(ctx, tenant, sr)
	if err != nil {
		var se *ServiceError
		if errors.As(err, &se) {
			return nil, err
		}
		return nil, &ServiceError{Op: string(VerbRedeploy), Tenant: tenant, Name: name, Sentinel: ErrRollout, Cause: err}
	}
	return p.Get(ctx, tenant, name)
}

// admitRelease runs the admission FillSlot runs on a service release (its
// class, scale and rollout) before the roller touches a slot. A fill the
// checks refuse is rolled back by draining the target slot, and that slot
// holds the previous release: refused here, the redeploy leaves it
// serving. Admission only ever sees a release that verified against the
// plane's keyring and names tenant, so no policy is consulted for an
// unauthenticated release or another tenant's. A release that does not
// verify, names another tenant or is not a service release is left to the
// roller, which verifies it and refuses it with its own error, so this
// check only ever adds a refusal.
func (p *Plane) admitRelease(tenant string, sr *SignedRelease) error {
	rv, ok := p.verifier.(ReleaseVerifier)
	if !ok {
		return nil
	}
	rel, err := rv.VerifyRelease(sr)
	if err != nil || tenant == "" || rel.Manifest.Tenant != tenant || rel.Kind != ReleaseService {
		return nil
	}
	return p.AdmitRelease(tenant, rel)
}

// redeployManager refuses a redeploy whose writer (writerclass.WithWriter
// on ctx) does not manage the service sr names, before the roller writes a
// slot record or fills a slot. The name is read from the payload before it
// is verified: it only selects the record whose manager is checked, so it
// can add a refusal, never admit a release. A payload that does not decode,
// or names another tenant, a job or no name, is left to the roller, which
// refuses every such release when it verifies it; a service not deployed
// is left to it too. slotClaim checks the same writer again on the record
// the rollout's first slot change claims.
func (p *Plane) redeployManager(ctx context.Context, tenant string, sr *SignedRelease) error {
	var rel Release
	if err := json.Unmarshal(sr.Payload, &rel); err != nil {
		return nil
	}
	m := &rel.Manifest
	if tenant == "" || m.Tenant != tenant || m.Name == "" || rel.Kind != ReleaseService {
		return nil
	}
	cur, err := p.store.load(ctx, string(VerbRedeploy), tenant, m.Name)
	if errors.Is(err, ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	return p.store.checkWriter(ctx, string(VerbRedeploy), writerclass.OpUpdate, tenant, m.Name, cur.svc.Writer)
}

// AdmitRelease runs the admission FillSlot runs (the manifest's class,
// scale and rollout, the isolation class the launcher enforces, and the
// launcher's ManifestAdmitter) on rel, a release of tenant's that verified
// against the caller's keyring. The rollout controller calls it as it plans a
// rollout, before any slot is filled: a release refused here never reaches
// a slot, so no rollback drains what the inactive slot holds. A nil
// release or one of another tenant is refused.
func (p *Plane) AdmitRelease(tenant string, rel *Release) error {
	if rel == nil || tenant == "" || rel.Manifest.Tenant != tenant {
		return &ServiceError{Op: string(VerbRedeploy), Tenant: tenant, Sentinel: ErrInvalidManifest,
			Cause: errors.New("admission needs a release of the tenant")}
	}
	m := &rel.Manifest
	if err := p.classAllowed(string(VerbRedeploy), m); err != nil {
		return err
	}
	if err := admitScale(string(VerbRedeploy), tenant, m); err != nil {
		return err
	}
	return p.admitLaunch(string(VerbRedeploy), tenant, m)
}

// FillSlot starts rel in slot beside the service's active instance,
// replacing what the slot held, under the rollout claim epoch. The service
// keeps serving from its active slot: its state, manifest and grants do
// not change. An epoch older than the newest the service took is refused
// with ErrFenced, and so is filling the active slot.
func (p *Plane) FillSlot(ctx context.Context, epoch uint64, slot string, rel *Release) error {
	// A slot change is status the platform sets on the service; slotClaim
	// checks the writer a redeploy carries.
	ctx = asPlatform(ctx)
	if rel == nil || slot == "" {
		return &ServiceError{Op: "fill", Sentinel: ErrInvalidManifest, Cause: errors.New("a slot and a release are required")}
	}
	m := &rel.Manifest
	if rel.Kind != ReleaseService {
		return &ServiceError{Op: "fill", Tenant: m.Tenant, Name: m.Name, Sentinel: ErrInvalidManifest,
			Cause: fmt.Errorf("a %s release is staged by the node, not filled into a slot", rel.Kind)}
	}
	if err := p.classAllowed("fill", m); err != nil {
		return err
	}
	if err := admitScale("fill", m.Tenant, m); err != nil {
		return err
	}
	if err := p.admitLaunch("fill", m.Tenant, m); err != nil {
		return err
	}
	cur, prior, err := p.slotClaim(ctx, "fill", m.Tenant, m.Name, epoch)
	if err != nil {
		return err
	}
	if slot == cur.svc.Slot {
		cause := fmt.Errorf("slot %s is the active slot", slot)
		return p.slotSettle(ctx, "fill", cur, prior, ErrTransition, cause, nil)
	}
	if held, ok := cur.svc.Slots[slot]; ok {
		inst := slotInstance(cur.svc, slot, &held)
		if err := p.held(ctx, "fill", &cur, func(c context.Context) error { return p.launcher.Halt(c, inst) }); err != nil {
			if lostClaim(err) {
				return err
			}
			return p.slotSettle(ctx, "fill", cur, prior, ErrLaunch, fmt.Errorf("drain slot %s: %w", slot, err), nil)
		}
	}
	inst := slotInstance(cur.svc, slot, rel)
	if err := p.held(ctx, "fill", &cur, func(c context.Context) error { return p.launchEnforced(c, inst) }); err != nil {
		if lostClaim(err) {
			return err
		}
		return p.slotSettle(ctx, "fill", cur, prior, ErrLaunch, err, func(next *Service) {
			delete(next.Slots, slot)
			next.SlotEndpoints = slotEndpoints(next.SlotEndpoints, slot, "")
			next.SlotPublished = slotPublished(next.SlotPublished, slot, nil)
			next.SlotConfig = slotConfig(next.SlotConfig, slot, nil)
			next.SlotUnready = slotUnready(next.SlotUnready, slot, "")
		})
	}
	unready := ""
	if m.ReadinessGated() {
		unready = awaitingReady
	}
	// The slot's instance is published at its own endpoint; its name is
	// registered there only when a switch makes the slot active.
	return p.slotSettle(ctx, "fill", cur, prior, nil, nil, func(next *Service) {
		next.Slots[slot] = *rel
		next.SlotEndpoints = slotEndpoints(next.SlotEndpoints, slot, inst.Endpoint)
		next.SlotPublished = slotPublished(next.SlotPublished, slot, inst.Published)
		next.SlotConfig = slotConfig(next.SlotConfig, slot, inst.Config)
		next.SlotUnready = slotUnready(next.SlotUnready, slot, unready)
	})
}

// SwitchSlot makes slot, which FillSlot filled, the service's active
// instance under the rollout claim epoch: the service's grants are applied
// for the slot's manifest (its name moves to it), and the record then runs
// the slot's release. Switching to the active slot changes nothing. The
// instance Deploy launched holds no slot, so the first switch halts it; a
// slot instance that was active stays up for the next rollout to fill. A
// failed grant leaves the previous instance active with its grants restored
// to the prior set; the deployed instance a failed first switch halted
// is relaunched, and only if that relaunch fails is the service settled
// halted.
//
// A slot whose instance is not ready is waited for, up to slotReadyTimeout,
// and then refused with the active instance untouched: a rollout never moves
// the name to an instance its probes hold back.
func (p *Plane) SwitchSlot(ctx context.Context, epoch uint64, tenant, name, slot string) error {
	ctx = asPlatform(ctx)
	if err := p.awaitSlotReady(ctx, epoch, tenant, name, slot); err != nil {
		return err
	}
	cur, prior, err := p.slotClaim(ctx, "switch", tenant, name, epoch)
	if err != nil {
		return err
	}
	if slot == cur.svc.Slot {
		return p.switchBack(ctx, cur, prior, slot)
	}
	rel, ok := cur.svc.Slots[slot]
	if !ok {
		return p.slotSettle(ctx, "switch", cur, prior, ErrTransition, fmt.Errorf("slot %s holds no release", slot), nil)
	}
	if why := cur.svc.SlotUnready[slot]; why != "" {
		// It stopped being ready between the wait and the claim.
		return p.slotSettle(ctx, "switch", cur, prior, ErrTransition, slotUnreadyError(slot, why), nil)
	}
	// deployed is the instance Deploy launched, once the first switch has
	// halted it.
	var deployed *Service
	if cur.svc.Slot == "" && prior == StateRunning {
		running := cur.svc
		if err := p.held(ctx, "switch", &cur, func(c context.Context) error { return p.launcher.Halt(c, running) }); err != nil {
			if lostClaim(err) {
				return err
			}
			return p.slotSettle(ctx, "switch", cur, prior, ErrLaunch, fmt.Errorf("halt the deployed instance: %w", err), nil)
		}
		deployed = running
	}
	held := cur.svc.Grants
	cleanup := cur.svc.Cleanup
	// The rollout appraised the slot's instance before this switch: the
	// name moves to the endpoint that instance was published at.
	endpoint := cur.svc.SlotEndpoints[slot]
	last, grants, incomplete, err := p.grant(WithEndpoint(ctx, endpoint), VerbRedeploy, slot, cur, cur.svc, &rel.Manifest, held)
	if lostClaim(err) {
		return err
	}
	if err != nil {
		// The switch did not commit: bring back the deployed instance the
		// first switch halted.
		var relaunchErr error
		if deployed != nil {
			relaunchErr = p.held(ctx, "switch", &last, func(c context.Context) error { return p.launchEnforced(c, deployed) })
			if lostClaim(relaunchErr) {
				return relaunchErr
			}
		}
		cause := err
		if relaunchErr != nil {
			cause = errors.Join(err, fmt.Errorf("relaunch the deployed instance: %w", relaunchErr))
		}
		return p.slotSettle(ctx, "switch", last, prior, ErrGrant, cause, func(next *Service) {
			next.Grants = make(map[GrantKind]string, len(GrantKinds))
			for k, ref := range held {
				next.Grants[k] = ref
			}
			for k, ref := range grants {
				next.Grants[k] = ref
			}
			next.Cleanup = cleanup || incomplete
			if deployed != nil && relaunchErr == nil {
				next.Config, next.Endpoint = deployed.Config, deployed.Endpoint
				next.Published = deployed.Published
				if deployed.Manifest.ReadinessGated() {
					next.Unready = awaitingReady
				}
			}
			if next.Slot == "" && (deployed == nil || relaunchErr != nil) {
				// The deployed instance was halted for the switch and
				// could not be relaunched.
				next.State = StateHalted
			}
		})
	}
	return p.slotSettle(ctx, "switch", last, prior, nil, nil, func(next *Service) {
		r := rel
		// The slot the service leaves stays up: a switch back needs what
		// its instance resolved.
		if next.Slot != "" {
			next.SlotConfig = slotConfig(next.SlotConfig, next.Slot, next.Config)
			next.SlotUnready = slotUnready(next.SlotUnready, next.Slot, next.Unready)
			next.SlotPublished = slotPublished(next.SlotPublished, next.Slot, next.Published)
		}
		next.Unready = ""
		next.Published = next.SlotPublished[slot]
		next.Config = next.SlotConfig[slot]
		next.Release, next.Manifest, next.Slot = &r, r.Manifest, slot
		next.Endpoint = endpoint
		next.Grants, next.Cleanup = grants, false
		next.State = StateRunning
		next.Revision++
	})
}

// switchBack answers a switch to the slot the record already names. A
// failed switch may have moved the registered name to its target before a
// later grant failed, while the record still names this slot: the switch
// back is a rollback, and the rollout drains the target once it succeeds.
// So the route is confirmed, or restored, by granting the name at this
// slot's endpoint against the reference the record holds; when that fails
// the switch back fails and the target is left running.
func (p *Plane) switchBack(ctx context.Context, cur *stored, prior State, slot string) error {
	g := p.grants[GrantName]
	if g == nil || prior != StateRunning || cur.svc.Unready != "" {
		// No name to route, or no running and ready instance it could
		// route to.
		return p.slotSettle(ctx, "switch", cur, prior, nil, nil, nil)
	}
	m := &cur.svc.Manifest
	if rel, ok := cur.svc.Slots[slot]; ok && slot != "" {
		m = &rel.Manifest
	}
	held, endpoint := cur.svc.Grants[GrantName], cur.svc.Endpoint
	var ref string
	err := p.held(ctx, "switch", &cur, func(c context.Context) error {
		var gerr error
		ref, gerr = g.Grant(WithEndpoint(WithSlot(c, slot), endpoint), m, held)
		return gerr
	})
	if lostClaim(err) {
		return err
	}
	if err != nil {
		return p.slotSettle(ctx, "switch", cur, prior, ErrGrant, fmt.Errorf("restore the route to slot %q: %w", slot, err), nil)
	}
	if ref == held {
		return p.slotSettle(ctx, "switch", cur, prior, nil, nil, nil)
	}
	return p.slotSettle(ctx, "switch", cur, prior, nil, nil, func(next *Service) {
		next.Grants = make(map[GrantKind]string, len(cur.svc.Grants))
		for k, r := range cur.svc.Grants {
			next.Grants[k] = r
		}
		next.Grants[GrantName] = ref
	})
}

// DrainSlot stops what slot runs under the rollout claim epoch and empties
// it. Draining an empty slot changes nothing; draining the active slot is
// refused.
func (p *Plane) DrainSlot(ctx context.Context, epoch uint64, tenant, name, slot string) error {
	ctx = asPlatform(ctx)
	cur, prior, err := p.slotClaim(ctx, "drain", tenant, name, epoch)
	if err != nil {
		return err
	}
	if slot == cur.svc.Slot {
		return p.slotSettle(ctx, "drain", cur, prior, ErrTransition, fmt.Errorf("slot %s is the active slot", slot), nil)
	}
	held, ok := cur.svc.Slots[slot]
	if !ok {
		return p.slotSettle(ctx, "drain", cur, prior, nil, nil, nil)
	}
	inst := slotInstance(cur.svc, slot, &held)
	if err := p.held(ctx, "drain", &cur, func(c context.Context) error { return p.launcher.Halt(c, inst) }); err != nil {
		if lostClaim(err) {
			return err
		}
		return p.slotSettle(ctx, "drain", cur, prior, ErrLaunch, err, nil)
	}
	return p.slotSettle(ctx, "drain", cur, prior, nil, nil, func(next *Service) {
		delete(next.Slots, slot)
		next.SlotConfig = slotConfig(next.SlotConfig, slot, nil)
		next.SlotPublished = slotPublished(next.SlotPublished, slot, nil)
		next.SlotUnready = slotUnready(next.SlotUnready, slot, "")
	})
}

// slotReadyTimeout bounds how long a switch waits for its slot's instance to
// be ready, and slotReadyPoll is how often it looks. Variables only so a
// test can shorten them.
var (
	slotReadyTimeout = 5 * time.Minute
	slotReadyPoll    = time.Second
)

// awaitSlotReady waits until slot's instance is ready, holding no claim. It
// answers nil as soon as there is nothing to wait for, a switch the claim
// will refuse included, and ErrTransition once slotReadyTimeout has passed.
func (p *Plane) awaitSlotReady(ctx context.Context, epoch uint64, tenant, name, slot string) error {
	timeout := time.NewTimer(slotReadyTimeout)
	defer timeout.Stop()
	poll := time.NewTicker(slotReadyPoll)
	defer poll.Stop()
	for {
		cur, err := p.store.load(ctx, "switch", tenant, name)
		if err != nil {
			return err
		}
		why := cur.svc.SlotUnready[slot]
		if why == "" || epoch < cur.svc.Epoch {
			return nil
		}
		select {
		case <-ctx.Done():
			return p.fail("switch", cur.svc, ErrTransition, errors.Join(slotUnreadyError(slot, why), ctx.Err()))
		case <-timeout.C:
			return p.fail("switch", cur.svc, ErrTransition, slotUnreadyError(slot, why))
		case <-poll.C:
		}
	}
}

// slotUnreadyError refuses a switch to a slot whose instance is not ready.
func slotUnreadyError(slot, why string) error {
	return fmt.Errorf("the instance in slot %s is not ready: %s", slot, why)
}

// slotInstance is the service as it runs in slot: rel's manifest, under
// the service's grants. The launcher tells instances apart by Slot.
func slotInstance(svc *Service, slot string, rel *Release) *Service {
	inst := *svc
	r := *rel
	inst.Release, inst.Manifest, inst.Slot = &r, r.Manifest, slot
	// The slot's own endpoint, never the active instance's.
	inst.Endpoint = svc.SlotEndpoints[slot]
	inst.Published = svc.SlotPublished[slot]
	inst.Config = svc.SlotConfig[slot]
	inst.Unready = svc.SlotUnready[slot]
	return &inst
}

// slotUnready returns a copy of reasons with slot's set, or removed when
// reason is empty; nil when none is left.
func slotUnready(reasons map[string]string, slot, reason string) map[string]string {
	return slotEndpoints(reasons, slot, reason)
}

// slotEndpoints returns a copy of eps with slot's endpoint set, or removed
// when endpoint is empty; nil when none is left.
func slotEndpoints(eps map[string]string, slot, endpoint string) map[string]string {
	out := make(map[string]string, len(eps)+1)
	for s, ep := range eps {
		out[s] = ep
	}
	if endpoint == "" {
		delete(out, slot)
	} else {
		out[slot] = endpoint
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// slotPublished returns a copy of all with the ports slot's instance is
// published at set, or removed when there are none; nil when none is left.
func slotPublished(all map[string]map[string]string, slot string, ports map[string]string) map[string]map[string]string {
	out := make(map[string]map[string]string, len(all)+1)
	for s, p := range all {
		out[s] = p
	}
	if len(ports) == 0 {
		delete(out, slot)
	} else {
		out[slot] = ports
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// slotConfig returns a copy of cfgs with what slot's instance resolved set,
// or removed when it resolved nothing; nil when none is left.
func slotConfig(cfgs map[string][]ConfigResolution, slot string, cfg []ConfigResolution) map[string][]ConfigResolution {
	out := make(map[string][]ConfigResolution, len(cfgs)+1)
	for s, c := range cfgs {
		out[s] = c
	}
	if len(cfg) == 0 {
		delete(out, slot)
	} else {
		out[slot] = cfg
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// slotClaim claims the service for a slot change under epoch, as claim
// does for a verb, and answers the state the change leaves it in. An epoch
// older than the newest the service took is refused with ErrFenced; the
// claim records epoch as the newest.
func (p *Plane) slotClaim(ctx context.Context, op, tenant, name string, epoch uint64) (*stored, State, error) {
	cur, err := p.store.load(ctx, op, tenant, name)
	if err != nil {
		return nil, "", err
	}
	if gen := generationOf(ctx); gen != "" && gen != cur.svc.Generation {
		return nil, "", p.fail(op, cur.svc, ErrFenced, fmt.Errorf("deployment generation %s, the service is generation %s", gen, cur.svc.Generation))
	}
	if epoch < cur.svc.Epoch {
		return nil, "", p.fail(op, cur.svc, ErrFenced, fmt.Errorf("epoch %d, the newest is %d", epoch, cur.svc.Epoch))
	}
	// A slot change driven by a redeploy carries the redeploy's writer,
	// checked here against the record that holds the generation the
	// rollout is bound to; a resumed rollout carries none and continues
	// under that generation, whose manager no write changes.
	if _, ok := writerclass.WriterFrom(ctx); ok {
		if err := p.store.checkWriter(ctx, op, writerclass.OpUpdate, tenant, name, cur.svc.Writer); err != nil {
			return nil, "", err
		}
	}
	legal := false
	for _, s := range allowed[VerbRedeploy] {
		legal = legal || s == cur.svc.State
	}
	if !legal {
		return nil, "", p.fail(op, cur.svc, ErrTransition, &TransitionError{Verb: VerbRedeploy, State: cur.svc.State})
	}
	prior := cur.svc.State
	next := *cur.svc
	next.State, next.Verb, next.Epoch, next.UpdatedAt = StateTransitioning, VerbRedeploy, epoch, p.now()
	st, err := p.store.swap(ctx, op, cur, &next)
	if err != nil {
		return nil, "", err
	}
	return st, prior, nil
}

// slotSettle ends a slot change: the record returns to prior, changed by
// change (which gets its own copy of Slots), and the change's error is
// answered, coded with sentinel; a nil sentinel is success.
func (p *Plane) slotSettle(ctx context.Context, op string, cur *stored, prior State, sentinel, cause error, change func(*Service)) error {
	next := *cur.svc
	next.Slots = make(map[string]Release, len(cur.svc.Slots)+1)
	for s, r := range cur.svc.Slots {
		next.Slots[s] = r
	}
	next.State, next.Verb, next.UpdatedAt = prior, "", p.now()
	if change != nil {
		change(&next)
	}
	if len(next.Slots) == 0 {
		next.Slots = nil
	}
	if cause != nil && next.State == StateHalted {
		next.Reason = cause.Error()
	}
	sctx, cancel := settleCtx(ctx)
	defer cancel()
	if _, err := p.store.swap(sctx, op, cur, &next); err != nil {
		if sentinel == nil {
			return err
		}
		cause = errors.Join(cause, err)
	}
	if sentinel == nil {
		return nil
	}
	return p.fail(op, &next, sentinel, cause)
}
