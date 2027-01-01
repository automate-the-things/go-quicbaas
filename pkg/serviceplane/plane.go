package serviceplane

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"time"

	"github.com/jeremyhahn/go-quicbaas/pkg/scheduler/placement"
	"github.com/jeremyhahn/go-quicbaas/pkg/writerclass"
)

// Verb is a lifecycle verb.
type Verb string

const (
	VerbDeploy   Verb = "deploy"
	VerbUndeploy Verb = "undeploy"
	VerbRedeploy Verb = "redeploy"
	VerbStart    Verb = "start"
	VerbStop     Verb = "stop"
	VerbResume   Verb = "resume"
	VerbRestart  Verb = "restart"
)

// Verbs is the seven lifecycle verbs.
var Verbs = []Verb{VerbDeploy, VerbUndeploy, VerbRedeploy, VerbStart, VerbStop, VerbResume, VerbRestart}

// allowed is the state machine: the states each verb on a deployed service
// may start from. Deploy has none: it starts from no record.
var allowed = map[Verb][]State{
	VerbUndeploy: {StateRunning, StateStopped, StateHalted},
	VerbRedeploy: {StateRunning, StateStopped, StateHalted},
	VerbStart:    {StateStopped},
	VerbStop:     {StateRunning},
	VerbResume:   {StateHalted},
	VerbRestart:  {StateRunning, StateHalted},
}

// Launcher runs a service's containers on its node. The node agent's
// container runtime implements it. svc.Slot names the rollout slot the
// instance runs in ("" for the instance Deploy launched); a service has
// one instance per slot, so the launcher keys its instances by tenant,
// name and slot, and serves each instance at SlotHost(&svc.Manifest,
// svc.Slot) under the operator domain.
//
// Launch records in svc.Node the node agent it placed a new service on (a
// service already placed keeps its node), and the plane persists it with
// the running state; Halt goes to svc.Node and fails, never reports the
// service halted, when that agent cannot be reached.
type Launcher interface {
	Launch(ctx context.Context, svc *Service) error
	Halt(ctx context.Context, svc *Service) error
}

// Grant gives a deployed service one kind of grant and takes it back.
// Grant is an ensure: a redeploy calls it again with the new manifest and
// the reference the earlier call returned.
type Grant interface {
	Kind() GrantKind
	Grant(ctx context.Context, m *Manifest, prior string) (ref string, err error)
	Revoke(ctx context.Context, m *Manifest, ref string) error
}

// Config builds a Plane. Every part is required, and Grants must hold
// exactly one Grant per kind.
type Config struct {
	Store    *Store
	Verifier Verifier
	Launcher Launcher
	Grants   []Grant
	// Now defaults to time.Now.
	Now func() time.Time
	// StaleClaim is how long a service may stay transitioning before
	// MarkHalted treats the claim as abandoned (its holder crashed, or its
	// settlement write failed) and recovers it. Zero is DefaultStaleClaim.
	StaleClaim time.Duration
	// RenewClaim is how often a verb renews the claim it holds while its
	// launcher or grant call runs, so a live verb never goes stale. Zero
	// is StaleClaim / 3.
	RenewClaim time.Duration
	// Rollout rolls a served Redeploy out through the rollout controller;
	// a plane without one refuses Redeploy with ErrConfig. SetRoller sets
	// it after construction, for a controller built over the plane.
	Rollout Roller
	// BrokerTenants are the tenants whose manifests may name the broker
	// privilege class (host network, raw sockets, block devices). A
	// broker-class manifest of any other tenant, and every broker-class
	// manifest when this is empty, is refused with ErrBrokerClass before
	// anything is granted or launched.
	// Nil takes them from a Launcher that implements BrokerLauncher.
	BrokerTenants []string
	// ServicePlacer is the placement engine the plane asks for the node of
	// each service's instance before its first launch, with the manifest's
	// PlacementRequest; the launcher then launches on the node the record
	// names. Nil leaves the choice to the launcher, which records its own
	// node. It is apart from Placer, which serves job runs: a node that
	// runs jobs still leaves its services' node to its launcher unless it
	// is given one.
	ServicePlacer Placer
	// Placer places each instance of a job run and releases it; a plane
	// without one serves no job (ErrConfig). With one, the Launcher must
	// implement ExitWaiter, the Verifier JobVerifier, and Node and
	// Scheduler are required.
	Placer Placer
	// Node is the placement node this plane's launcher runs instances on:
	// ReconcileJobs launches the instances placed on it, and no other.
	Node string
	// Scheduler files the scheduler job that starts a deployed job's runs.
	// Required with a Placer: a job no scheduler job starts never runs.
	Scheduler JobScheduler
	// JobPoll is how often RunJob reads its run's progress and acts on it.
	// Zero is DefaultJobPoll.
	JobPoll time.Duration
}

// DefaultJobPoll is how often a run's controller reads its run when the
// plane's Config sets no JobPoll.
const DefaultJobPoll = time.Second

// Placer places and releases a job run's instances (Config.Placer) and a
// service's instance (Config.ServicePlacer): *placement.Placer, the
// placement engine (pkg/scheduler/placement), fills it. Both calls act in
// the tenant's own placement namespace, so an instance is placed only among
// the nodes registered there.
type Placer interface {
	Place(ctx context.Context, tenant string, req *placement.PlacementRequest) (*placement.PlaceResult, error)
	Release(ctx context.Context, tenant, workloadID string) error
}

// ExitStatus is how a job instance stands: still running, or exited with
// Code.
type ExitStatus struct {
	Exited bool
	Code   int
}

// ExitWaiter is the Launcher capability a plane that runs jobs needs.
// Wait inspects svc's instance once and answers whether it has exited and
// its code; it does not block until the instance exits, since each node's
// reconcile tick asks again. An instance whose container is gone answers
// an error that wraps ErrInstanceGone; any other error is the engine being
// unreachable, and the instance is asked again on the next tick.
type ExitWaiter interface {
	Wait(ctx context.Context, svc *Service) (ExitStatus, error)
}

// JobVerifier verifies a signed job manifest under the job domain; Keyring
// fills it.
type JobVerifier interface {
	VerifyJob(sj *SignedJob) (*JobManifest, error)
}

// BrokerLauncher is a Launcher that enforces the broker privilege class's
// grants and names the tenants it runs broker-class services for. A plane
// whose launcher does not implement it, and whose Config names no broker
// tenants, refuses every broker-class manifest.
type BrokerLauncher interface {
	Launcher
	BrokerTenants() []string
}

// ManifestAdmitter is an optional Launcher capability. AdmitManifest
// refuses a manifest the launcher would refuse at launch whatever the
// instance, such as a probe or a restart policy its node does not run, and
// it changes nothing. The plane asks it before it stores a record or issues
// a grant, so such a manifest is refused as invalid and leaves nothing
// behind. A launcher without it is asked nothing.
type ManifestAdmitter interface {
	AdmitManifest(m *Manifest) error
}

// IsolationEnforcer is an optional Launcher capability. EnforcesIsolation
// reports whether the launcher runs every unit of class, as
// ResolveIsolationClass answers it, in that isolation or refuses it. A
// launcher that reports true may still refuse a unit it cannot run now. The
// plane refuses, with ErrSandboxProvider, a unit of any class other than
// IsolationNode when its launcher does not implement this or reports false:
// such a launcher could run the unit as a node unit. class is resolved, so it
// carries no platform an alias named.
type IsolationEnforcer interface {
	EnforcesIsolation(class IsolationClass) bool
}

// DefaultStaleClaim is Config.StaleClaim's default.
const DefaultStaleClaim = 15 * time.Minute

// Plane serves the seven lifecycle verbs.
type Plane struct {
	store      *Store
	verifier   Verifier
	launcher   Launcher
	grants     map[GrantKind]Grant
	now        func() time.Time
	staleClaim time.Duration
	renewClaim time.Duration
	roller     Roller
	brokers    map[string]bool
	placer     Placer
	scheduler  JobScheduler
	node       string
	jobPoll    time.Duration
	// servicePlacer places service instances (Config.ServicePlacer).
	servicePlacer Placer
}

// NewPlane checks cfg and returns the Plane.
func NewPlane(cfg Config) (*Plane, error) {
	if cfg.Store == nil || cfg.Verifier == nil || cfg.Launcher == nil {
		return nil, fmt.Errorf("%w: a plane needs a store, a verifier and a launcher", ErrConfig)
	}
	grants := make(map[GrantKind]Grant, len(GrantKinds))
	for _, g := range cfg.Grants {
		if g == nil {
			return nil, fmt.Errorf("%w: nil grant", ErrConfig)
		}
		if _, dup := grants[g.Kind()]; dup {
			return nil, fmt.Errorf("%w: two grants of kind %s", ErrConfig, g.Kind())
		}
		grants[g.Kind()] = g
	}
	for _, k := range GrantKinds {
		if grants[k] == nil {
			return nil, fmt.Errorf("%w: no grant of kind %s", ErrConfig, k)
		}
	}
	if len(grants) != len(GrantKinds) {
		return nil, fmt.Errorf("%w: unknown grant kind", ErrConfig)
	}
	now := cfg.Now
	if now == nil {
		now = time.Now
	}
	stale := cfg.StaleClaim
	if stale <= 0 {
		stale = DefaultStaleClaim
	}
	renew := cfg.RenewClaim
	if renew <= 0 {
		renew = stale / 3
	}
	brokerTenants := cfg.BrokerTenants
	if bl, ok := cfg.Launcher.(BrokerLauncher); ok && brokerTenants == nil {
		brokerTenants = bl.BrokerTenants()
	}
	brokers := make(map[string]bool, len(brokerTenants))
	for _, t := range brokerTenants {
		if t == "" {
			return nil, fmt.Errorf("%w: an empty broker tenant", ErrConfig)
		}
		brokers[t] = true
	}
	if cfg.Placer != nil {
		if _, ok := cfg.Launcher.(ExitWaiter); !ok {
			return nil, fmt.Errorf("%w: a plane that runs jobs needs a launcher that reports exits", ErrConfig)
		}
		if _, ok := cfg.Verifier.(JobVerifier); !ok {
			return nil, fmt.Errorf("%w: a plane that runs jobs needs a verifier of signed jobs", ErrConfig)
		}
		if !keyPart(cfg.Node) {
			return nil, fmt.Errorf("%w: a plane that runs jobs needs the name of its placement node", ErrConfig)
		}
		if cfg.Scheduler == nil {
			return nil, fmt.Errorf("%w: a plane that runs jobs needs the scheduler that starts them", ErrConfig)
		}
	}
	poll := cfg.JobPoll
	if poll <= 0 {
		poll = DefaultJobPoll
	}
	return &Plane{store: cfg.Store, verifier: cfg.Verifier, launcher: cfg.Launcher, grants: grants, now: now, staleClaim: stale, renewClaim: renew, roller: cfg.Rollout, brokers: brokers,
		placer: cfg.Placer, scheduler: cfg.Scheduler, node: cfg.Node, jobPoll: poll, servicePlacer: cfg.ServicePlacer}, nil
}

// classAllowed refuses a broker-class manifest of a tenant that is not one
// of the plane's broker tenants.
func (p *Plane) classAllowed(op string, m *Manifest) error {
	if m.Class == ClassBroker && !p.brokers[m.Tenant] {
		return &ServiceError{Op: op, Tenant: m.Tenant, Name: m.Name, Sentinel: ErrBrokerClass,
			Cause: fmt.Errorf("tenant %q is not a broker tenant", m.Tenant)}
	}
	return nil
}

// SetRoller sets the Roller Redeploy rolls out through. Call it before the
// plane serves.
func (p *Plane) SetRoller(r Roller) { p.roller = r }

// Roller answers the Roller set by Config.Rollout or SetRoller, nil when none.
func (p *Plane) Roller() Roller { return p.roller }

// Get returns a deployed service.
func (p *Plane) Get(ctx context.Context, tenant, name string) (*Service, error) {
	return p.store.Get(ctx, tenant, name)
}

// List returns a tenant's services.
func (p *Plane) List(ctx context.Context, tenant string) ([]*Service, error) {
	return p.store.List(ctx, tenant)
}

// Deploy verifies sm, claims its name, grants the service its identity,
// certificate, registered name, RBAC and secrets, and launches it. A failed
// grant revokes the ones made and releases the name; if a revoke fails too,
// the service stays deployed and halted holding the grants still in force,
// so undeploy can retry their revocation. Each grant is stored before the
// next one starts, so a deploy interrupted after granting (a lost write, a
// crash) leaves a record that MarkHalted and Undeploy can act on. A failed
// launch leaves the service deployed and halted.
func (p *Plane) Deploy(ctx context.Context, tenant string, sm *SignedManifest) (*Service, error) {
	m, err := p.verify(VerbDeploy, tenant, sm)
	if err != nil {
		return nil, err
	}
	svc := &Service{
		Tenant: m.Tenant, Name: m.Name, Signed: *sm, Manifest: *m,
		State: StateTransitioning, Verb: VerbDeploy, Revision: 1, UpdatedAt: p.now(),
	}
	if svc.Generation, err = newGeneration(); err != nil {
		return nil, p.fail(string(VerbDeploy), svc, ErrStore, err)
	}
	// The record names the placement before the engine makes it, so an
	// undeploy after an interrupted deploy releases it.
	if p.servicePlacer != nil {
		svc.Placement = m.InstanceName(0)
	}
	cur, err := p.store.create(ctx, svc)
	if err != nil {
		return nil, err
	}
	// The instance is placed before anything is granted, so a placement
	// the engine refuses leaves nothing to roll back.
	if cur, err = p.place(ctx, cur, svc, m); err != nil {
		return nil, err
	}
	cur, grants, _, err := p.grant(ctx, VerbDeploy, "", cur, svc, m, nil)
	if lostClaim(err) {
		return nil, err
	}
	if err != nil {
		if len(grants) > 0 {
			// Grants still in force: keep them for undeploy, and the
			// record out of start, resume and restart.
			next := *cur.svc
			next.Grants, next.Cleanup = grants, true
			return nil, p.settleNext(ctx, VerbDeploy, cur, &next, ErrGrant, err)
		}
		return nil, p.abandonDeploy(ctx, cur, svc, ErrGrant, err, cur.svc.Placement)
	}
	next := *cur.svc
	next.Grants = grants
	return p.launch(ctx, VerbDeploy, cur, &next, false)
}

// replace replaces a deployed service's manifest with sm in place: it
// re-applies its grants for the new manifest, halts the service and
// launches it, with no appraisal and no second slot. It is not exported:
// the only redeploy is Redeploy, which rolls a signed Release out through
// the rollout controller and its appraisal; the package's own tests use
// replace to drive the grant re-application directly. A service a release
// rollout switched to a slot is refused with ErrTransition.
func (p *Plane) replace(ctx context.Context, tenant string, sm *SignedManifest) (*Service, error) {
	m, err := p.verify(VerbRedeploy, tenant, sm)
	if err != nil {
		return nil, err
	}
	cur, err := p.claim(ctx, VerbRedeploy, m.Tenant, m.Name)
	if err != nil {
		return nil, err
	}
	prior := cur.svc.Grants
	cleanup := cur.svc.Cleanup
	cur, grants, incomplete, err := p.grant(ctx, VerbRedeploy, "", cur, cur.svc, m, prior)
	if lostClaim(err) {
		return nil, err
	}
	if err != nil {
		// The prior grants, overlaid with each reference in force that
		// differs from them: a new grant whose revoke failed, a restored
		// grant's new reference, a replacement still in force.
		next := *cur.svc
		next.Grants = make(map[GrantKind]string, len(GrantKinds))
		for k, ref := range prior {
			next.Grants[k] = ref
		}
		for k, ref := range grants {
			next.Grants[k] = ref
		}
		next.Cleanup = cleanup || incomplete
		return nil, p.settleNext(ctx, VerbRedeploy, cur, &next, ErrGrant, err)
	}
	next := *cur.svc
	next.Signed, next.Manifest, next.Grants, next.Cleanup = *sm, *m, grants, false
	next.Revision++
	return p.launch(ctx, VerbRedeploy, cur, &next, true)
}

// OwnedDeleter is a Roller that stores records a service owns: the rollout
// controller's slot record, of writer class controller with the service as
// its owner. Undeploy calls DeleteOwned before it removes the service, so a
// crash in between leaves the owner for a retried undeploy to finish, never
// an orphan. A record the service does not own is refused, never deleted.
type OwnedDeleter interface {
	DeleteOwned(ctx context.Context, tenant, service string) error
}

// Undeploy halts a service, revokes its grants, deletes the records it owns
// (OwnedDeleter), releases its placement and removes it. A grant whose
// revoke fails with ErrLeftToExpire (its issuer is not reachable from this
// node) is settled as revoked: it is dropped from the record and left to
// expire, never revoked at another CA.
func (p *Plane) Undeploy(ctx context.Context, tenant, name string) error {
	cur, err := p.claim(ctx, VerbUndeploy, tenant, name)
	if err != nil {
		return err
	}
	running := cur.svc
	if err := p.held(ctx, string(VerbUndeploy), &cur, func(c context.Context) error {
		if neverLaunched(running) {
			return nil
		}
		return p.launcher.Halt(c, running)
	}); err != nil {
		if lostClaim(err) {
			return err
		}
		return p.settle(ctx, VerbUndeploy, cur, ErrLaunch, err)
	}
	// A rollout's filled slots that are not active run beside it.
	for slot, rel := range running.Slots {
		if slot == running.Slot {
			continue
		}
		inst := slotInstance(running, slot, &rel)
		if err := p.held(ctx, string(VerbUndeploy), &cur, func(c context.Context) error { return p.launcher.Halt(c, inst) }); err != nil {
			if lostClaim(err) {
				return err
			}
			return p.settle(ctx, VerbUndeploy, cur, ErrLaunch, fmt.Errorf("halt slot %s: %w", slot, err))
		}
	}
	// Mark the record Cleanup before the first revoke, so a record left
	// part way (a crash, a lost write) is never launched with grants
	// revoked; each revoke that succeeds is then dropped from the record,
	// so a redeploy grants it anew rather than reusing a dead reference.
	next := *cur.svc
	next.Grants = make(map[GrantKind]string, len(cur.svc.Grants))
	for k, ref := range cur.svc.Grants {
		next.Grants[k] = ref
	}
	next.Cleanup, next.UpdatedAt = true, p.now()
	// Each settlement write gets its own settleCtx: a slow revoke between
	// them must not spend the bound of the next write.
	sctx, cancel := settleCtx(ctx)
	cur, err = p.store.swap(sctx, string(VerbUndeploy), cur, &next)
	cancel()
	if err != nil {
		return err
	}
	var errs []error
	for i := len(GrantKinds) - 1; i >= 0; i-- {
		k := GrantKinds[i]
		ref, ok := next.Grants[k]
		if !ok {
			continue
		}
		g, m := p.grants[k], &next.Manifest
		if err := p.held(ctx, string(VerbUndeploy), &cur, func(c context.Context) error { return g.Revoke(c, m, ref) }); err != nil {
			if lostClaim(err) {
				return err
			}
			if !errors.Is(err, ErrLeftToExpire) {
				errs = append(errs, fmt.Errorf("revoke %s: %w", k, err))
				continue
			}
			// The credential's issuer is not reachable from this node: it
			// is not revoked anywhere and runs out on its own. That
			// settles the grant like a revoke; a retry could only fail
			// the same way and keep the name taken.
			slog.WarnContext(ctx, "serviceplane: undeploy left a credential to expire",
				"tenant", next.Tenant, "service", next.Name, "grant", string(k), "error", err)
		}
		step := next
		step.Grants = make(map[GrantKind]string, len(next.Grants))
		for held, r := range next.Grants {
			if held != k {
				step.Grants[held] = r
			}
		}
		step.UpdatedAt = p.now()
		sctx, cancel := settleCtx(ctx)
		st, err := p.store.swap(sctx, string(VerbUndeploy), cur, &step)
		cancel()
		if err != nil {
			errs = append(errs, fmt.Errorf("revoke %s: checkpoint: %w", k, err))
			break
		}
		cur, next = st, step
	}
	if len(errs) > 0 {
		// Keep the grants still in force for a retried undeploy, and the
		// record out of start, resume and restart.
		return p.settleNext(ctx, VerbUndeploy, cur, &next, ErrGrant, errors.Join(errs...))
	}
	if od, ok := p.roller.(OwnedDeleter); ok {
		if err := od.DeleteOwned(ctx, next.Tenant, next.Name); err != nil {
			// Keep the service, halted, for a retried undeploy: its owned
			// records go before it does. A record held by another writer
			// is that writer's refusal, not a store failure.
			sentinel := ErrStore
			if errors.Is(err, writerclass.ErrRefused) {
				sentinel = ErrConflict
			}
			return p.settleNext(ctx, VerbUndeploy, cur, &next, sentinel, fmt.Errorf("delete owned records: %w", err))
		}
	}
	// The placement is released last, right before the record is removed:
	// a record an earlier step keeps can still be redeployed, so it keeps
	// its placement too, and a deploy of the name again never races this
	// release. A failed release keeps the record for a retried undeploy.
	if err := p.held(ctx, string(VerbUndeploy), &cur, func(c context.Context) error { return p.unplace(c, &next) }); err != nil {
		if lostClaim(err) {
			return err
		}
		return p.settleNext(ctx, VerbUndeploy, cur, &next, ErrPlacement, err)
	}
	sctx, cancel = settleCtx(ctx)
	defer cancel()
	return p.store.remove(sctx, string(VerbUndeploy), cur)
}

// Start launches a service an operator stopped.
func (p *Plane) Start(ctx context.Context, tenant, name string) (*Service, error) {
	return p.relaunch(ctx, VerbStart, tenant, name, false)
}

// Resume launches a service the platform halted.
func (p *Plane) Resume(ctx context.Context, tenant, name string) (*Service, error) {
	return p.relaunch(ctx, VerbResume, tenant, name, false)
}

// Restart halts a running or halted service and launches it again.
func (p *Plane) Restart(ctx context.Context, tenant, name string) (*Service, error) {
	return p.relaunch(ctx, VerbRestart, tenant, name, true)
}

// Stop halts a running service and every filled slot beside it, keeping
// only the active slot; start launches the active instance again.
func (p *Plane) Stop(ctx context.Context, tenant, name string) (*Service, error) {
	cur, err := p.claim(ctx, VerbStop, tenant, name)
	if err != nil {
		return nil, err
	}
	running := cur.svc
	if err := p.held(ctx, string(VerbStop), &cur, func(c context.Context) error { return p.launcher.Halt(c, running) }); err != nil {
		if lostClaim(err) {
			return nil, err
		}
		return nil, p.settle(ctx, VerbStop, cur, ErrLaunch, err)
	}
	// A rollout's filled slots that are not active run beside it.
	for slot, rel := range running.Slots {
		if slot == running.Slot {
			continue
		}
		inst := slotInstance(running, slot, &rel)
		if err := p.held(ctx, string(VerbStop), &cur, func(c context.Context) error { return p.launcher.Halt(c, inst) }); err != nil {
			if lostClaim(err) {
				return nil, err
			}
			return nil, p.settle(ctx, VerbStop, cur, ErrLaunch, fmt.Errorf("halt slot %s: %w", slot, err))
		}
	}
	next := *cur.svc
	// A halted slot no longer runs, so a later switch must not route to
	// it: only the active slot is kept.
	next.Slots = nil
	if rel, ok := running.Slots[running.Slot]; ok && running.Slot != "" {
		next.Slots = map[string]Release{running.Slot: rel}
	}
	next.State, next.Verb, next.Reason, next.UpdatedAt = StateStopped, "", "", p.now()
	// The containers are down: settle that even if ctx ends now.
	sctx, cancel := settleCtx(ctx)
	defer cancel()
	st, err := p.store.swap(sctx, string(VerbStop), cur, &next)
	if err != nil {
		return nil, err
	}
	return st.svc, nil
}

// MarkHalted records that the platform halted a running service (a crash,
// a lost node), so resume or restart can launch it again. It also recovers
// a stale claim: a service transitioning since longer than Config.StaleClaim,
// whose verb was interrupted before it settled, is settled halted with its
// grants kept. A fresher transitioning service is refused with
// ErrTransition. A live verb renews its claim, so only a claim whose holder
// stopped renewing goes stale.
func (p *Plane) MarkHalted(ctx context.Context, tenant, name, reason string) (*Service, error) {
	// A halt is status the platform sets: it keeps the service's writer.
	ctx = asPlatform(ctx)
	cur, err := p.store.load(ctx, "halt", tenant, name)
	if err != nil {
		return nil, err
	}
	stale := cur.svc.State == StateTransitioning && cur.svc.UpdatedAt.Before(p.now().Add(-p.staleClaim))
	if cur.svc.State != StateRunning && !stale {
		return nil, p.fail("halt", cur.svc, ErrTransition, &TransitionError{Verb: "halt", State: cur.svc.State})
	}
	next := *cur.svc
	next.State, next.Verb, next.Reason, next.UpdatedAt = StateHalted, "", reason, p.now()
	st, err := p.store.swap(ctx, "halt", cur, &next)
	if err != nil {
		return nil, err
	}
	return st.svc, nil
}

// Recover settles every abandoned claim on the plane: each service, of any
// tenant, transitioning since longer than Config.StaleClaim is marked
// halted through MarkHalted, so its owner can resume, redeploy or undeploy
// it. The node runs it at start and on a timer. It answers the services it
// recovered; a service another node settled first is skipped. A live verb
// renews its claim, so only a claim whose holder stopped renewing goes
// stale. A running service whose instance no longer runs whole on a
// launcher that answers RunningChecker is halted on it, then marked halted
// (reconcileRunning); one whose halt fails stays running, is reported, and
// is retried on the next pass.
func (p *Plane) Recover(ctx context.Context) ([]*Service, error) {
	all, err := p.store.listAll(ctx)
	if err != nil {
		return nil, err
	}
	cutoff := p.now().Add(-p.staleClaim)
	var out []*Service
	var errs []error
	for _, svc := range all {
		if svc.State != StateTransitioning || !svc.UpdatedAt.Before(cutoff) {
			continue
		}
		got, err := p.recoverStale(ctx, svc, cutoff)
		if err != nil {
			if errors.Is(err, ErrConflict) || errors.Is(err, ErrTransition) || errors.Is(err, ErrNotFound) {
				continue
			}
			errs = append(errs, err)
			continue
		}
		out = append(out, got)
	}
	// A running record whose instance has exited, wholly or in part, is
	// halted here, before RenewNames refreshes its name, so discovery stops
	// advertising it: the launcher halts what remains of the instance
	// before the record is marked halted, and a halt that fails is retried
	// on the next pass.
	halted, herrs := p.reconcileRunning(ctx, all)
	out = append(out, halted...)
	errs = append(errs, herrs...)
	return out, errors.Join(errs...)
}

// recoverStale halts the exact stale claim Recover scanned: the record is
// reloaded and halted only if it is still transitioning on the same verb
// and claim time, older than cutoff. A verb that settled, or a new claim
// taken, since the scan is left alone (ErrConflict). Unlike MarkHalted it
// never halts a running service. The swap is guarded by the loaded record.
func (p *Plane) recoverStale(ctx context.Context, scanned *Service, cutoff time.Time) (*Service, error) {
	ctx = asPlatform(ctx)
	cur, err := p.store.load(ctx, "recover", scanned.Tenant, scanned.Name)
	if err != nil {
		return nil, err
	}
	if cur.svc.State != StateTransitioning || cur.svc.Verb != scanned.Verb ||
		!cur.svc.UpdatedAt.Equal(scanned.UpdatedAt) || !cur.svc.UpdatedAt.Before(cutoff) {
		return nil, p.store.fail("recover", scanned.Tenant, scanned.Name, ErrConflict, nil)
	}
	next := *cur.svc
	next.State, next.Verb, next.UpdatedAt = StateHalted, "", p.now()
	next.Reason = fmt.Sprintf("recovered: %s was interrupted before it settled", scanned.Verb)
	st, err := p.store.swap(ctx, "recover", cur, &next)
	if err != nil {
		return nil, err
	}
	return st.svc, nil
}

// RenewNames renews the registry name of every running service, of any
// tenant: a live lease is renewed in place and writes nothing, and an
// expired one is registered again and its new reference stored. The node
// runs it at start and on a timer, as Recover. It answers the services
// whose reference changed; a service another verb claimed meanwhile is
// skipped and the new registration dropped.
func (p *Plane) RenewNames(ctx context.Context) ([]*Service, error) {
	all, err := p.store.listAll(ctx)
	if err != nil {
		return nil, err
	}
	var out []*Service
	var errs []error
	for _, svc := range all {
		if svc.State != StateRunning {
			continue
		}
		if !p.ownerRuns(ctx, svc, &errs) {
			continue
		}
		next, err := p.renew(ctx, svc)
		if err != nil {
			errs = append(errs, err)
		}
		if next != nil {
			out = append(out, next)
		}
	}
	return out, errors.Join(errs...)
}

// RunningServices answers every tenant's running services, each with the
// manifest of the instance it runs, and after each the instance of every
// filled slot it does not run yet (with that slot, endpoint and manifest),
// whose readiness a switch waits for. It serves the node, which probes the
// instances it owns; a request never reads it.
func (p *Plane) RunningServices(ctx context.Context) ([]*Service, error) {
	all, err := p.store.listAll(asPlatform(ctx))
	if err != nil {
		return nil, err
	}
	var out []*Service
	for _, svc := range all {
		if svc.State != StateRunning {
			continue
		}
		running := *svc
		running.Manifest = *activeManifest(svc)
		out = append(out, &running)
		for _, slot := range slices.Sorted(maps.Keys(svc.Slots)) {
			if slot != svc.Slot {
				rel := svc.Slots[slot]
				out = append(out, slotInstance(svc, slot, &rel))
			}
		}
	}
	return out, nil
}

// ownerRuns reports whether RenewNames may renew svc: with a launcher that
// is a RunningChecker, only when the instance's owning node agent answers
// that it runs. An owner this launcher cannot reach (dead, or another node's
// agent, which renews its own) is not renewed, so the name of an instance
// whose owner died lapses at its lease's TTL instead of being advertised by
// a surviving node; an exited instance waits for Recover to halt it. An
// inspect error other than ErrNodeUnreachable is reported in errs. A
// launcher without the capability renews every running record.
func (p *Plane) ownerRuns(ctx context.Context, svc *Service, errs *[]error) bool {
	checker, ok := p.launcher.(RunningChecker)
	if !ok {
		return true
	}
	running, err := checker.Running(ctx, svc)
	if err != nil {
		if !errors.Is(err, ErrNodeUnreachable) {
			*errs = append(*errs, &OwnerCheckError{Tenant: svc.Tenant, Name: svc.Name, Err: err})
		}
		return false
	}
	return running
}

// OwnerCheckError reports a running service whose owning node agent could
// not be asked whether its instance runs; RenewNames does not renew it.
type OwnerCheckError struct {
	Tenant, Name string
	Err          error
}

// Error implements error.
func (e *OwnerCheckError) Error() string {
	return "serviceplane: renew " + e.Tenant + "/" + e.Name + ": check its instance runs: " + e.Err.Error()
}

// Unwrap returns the launcher's error.
func (e *OwnerCheckError) Unwrap() error { return e.Err }

// renewed are the grants the recovery tick renews on a running service, in
// grant order: the SVID first, then the TLS leaf, then the role's
// certificate binding to the (possibly renewed) SVID, then the name. Each
// grant keeps a credential that is not yet due and issues its successor
// otherwise.
var renewed = []GrantKind{GrantIdentity, GrantCertificate, GrantRBAC, GrantName}

// CredentialRefresher is implemented by a Launcher that hands renewed
// credentials (the SVID, its key and the TLS leaf) to a running instance.
type CredentialRefresher interface {
	Refresh(ctx context.Context, svc *Service) error
}

// RunningChecker is an optional Launcher capability: Running reports
// whether a running service's active instance is still running on its
// owning node agent. Recover asks it for every running record and marks
// the record halted when the instance has exited, so RenewNames stops
// advertising it. An error is not an answer: a record whose instance
// cannot be inspected (its owning agent unreachable) is never marked
// halted. A launcher that is not the owning agent answers an error that
// matches ErrNodeUnreachable; Recover leaves that record to its owner
// without reporting it.
type RunningChecker interface {
	Running(ctx context.Context, svc *Service) (bool, error)
}

// ErrNodeUnreachable marks a launcher call for an instance whose owning
// node agent this launcher cannot reach.
var ErrNodeUnreachable = errors.New("serviceplane: owning node agent not reachable")

// exitedReason is the halt reason Recover records for an instance found
// exited on its owning agent.
const exitedReason = "the instance exited on its node"

// reconcileRunning halts each running record whose active instance the
// launcher reports not running, what remains of the instance first
// (haltExited), and marks it halted. It skips records the launcher cannot
// inspect, and records that changed since they were listed or whose claim
// was lost. A halt that fails is reported and leaves the record running,
// so the next pass retries it.
func (p *Plane) reconcileRunning(ctx context.Context, all []*Service) ([]*Service, []error) {
	checker, ok := p.launcher.(RunningChecker)
	if !ok {
		return nil, nil
	}
	var out []*Service
	var errs []error
	for _, svc := range all {
		if svc.State != StateRunning {
			continue
		}
		running, err := checker.Running(ctx, svc)
		if err != nil {
			if !errors.Is(err, ErrNodeUnreachable) {
				errs = append(errs, fmt.Errorf("check %s/%s: %w", svc.Tenant, svc.Name, err))
			}
			continue
		}
		if running {
			continue
		}
		got, err := p.haltExited(ctx, svc)
		if err != nil {
			if errors.Is(err, ErrConflict) || errors.Is(err, ErrNotFound) {
				continue
			}
			errs = append(errs, err)
			continue
		}
		out = append(out, got)
	}
	return out, errs
}

// haltExited halts what remains of seen's instance and marks it halted,
// provided the stored record is still the running record Recover
// inspected: a verb that settled in between (a restart, a switch) has
// launched another instance, which was not the one found exited
// (ErrConflict). One container of a unit that exited leaves the others
// running, with their credentials, so the record is claimed for a stop and
// the launcher halts the instance before the record is marked halted. A
// lost claim halts nothing, or writes nothing after the halt, and answers
// an error that matches ErrConflict. A halt that fails returns the record
// to running, so the next pass finds the instance not running again and
// retries: a halted record would hide the containers that survived.
func (p *Plane) haltExited(ctx context.Context, seen *Service) (*Service, error) {
	ctx = asPlatform(ctx)
	cur, err := p.store.load(ctx, "halt", seen.Tenant, seen.Name)
	if err != nil {
		return nil, err
	}
	if cur.svc.State != StateRunning || !cur.svc.UpdatedAt.Equal(seen.UpdatedAt) || cur.svc.Slot != seen.Slot {
		return nil, ErrConflict
	}
	loaded := *cur.svc
	claimed := *cur.svc
	claimed.State, claimed.Verb, claimed.UpdatedAt = StateTransitioning, VerbStop, p.now()
	// The halt owns the record now: a renewal in flight loses its claim.
	claimed.RenewClaim = nil
	cur, err = p.store.swap(ctx, "halt", cur, &claimed)
	if err != nil {
		return nil, err
	}
	halted := p.held(ctx, "halt", &cur, func(c context.Context) error { return p.launcher.Halt(c, &loaded) })
	if lostClaim(halted) {
		return nil, halted
	}
	// The halt has run: settle it even if ctx ends now.
	sctx, cancel := settleCtx(ctx)
	defer cancel()
	next := *cur.svc
	if halted != nil {
		next.State, next.Verb, next.Reason, next.UpdatedAt = StateRunning, "", loaded.Reason, p.now()
		_, err := p.store.swap(sctx, "halt", cur, &next)
		return nil, errors.Join(fmt.Errorf("halt the exited instance of %s/%s: %w", loaded.Tenant, loaded.Name, halted), err)
	}
	next.State, next.Verb, next.Reason, next.UpdatedAt = StateHalted, "", exitedReason, p.now()
	st, err := p.store.swap(sctx, "halt", cur, &next)
	if err != nil {
		return nil, err
	}
	return st.svc, nil
}

// renew renews svc's held grants before they expire, delivers renewed
// credentials to the running instance and records the new references. It
// returns the updated record, or nil when nothing changed.
func (p *Plane) renew(ctx context.Context, scanned *Service) (*Service, error) {
	// A renewal is status the platform sets: it keeps the service's writer.
	ctx = asPlatform(ctx)
	// Claim the record before any grant touches the registry: a concurrent
	// renewer that loses this compare-and-swap returns without registering
	// or revoking anything, so it can never revoke the winner's live name.
	cur, err := p.store.load(ctx, "renew", scanned.Tenant, scanned.Name)
	if err != nil {
		return nil, err
	}
	if cur.svc.State != StateRunning {
		return nil, nil
	}
	now := p.now()
	if c := cur.svc.RenewClaim; c != nil && now.Sub(*c) < p.staleClaim {
		// Another renewer holds the record.
		return nil, nil
	}
	claimed := *cur.svc
	claimed.RenewClaim = &now
	if cur, err = p.store.swap(ctx, "renew", cur, &claimed); err != nil {
		if errors.Is(err, ErrConflict) {
			return nil, nil
		}
		return nil, err
	}
	svc := cur.svc
	// release clears the claim. updated reports whether the record changed
	// beyond the claim: a renewal that changed nothing leaves UpdatedAt. It
	// settles on its own context: what was renewed is recorded and the claim
	// is dropped although the caller has gone.
	release := func(refs map[GrantKind]string) (*stored, error) {
		next := *cur.svc
		next.RenewClaim = nil
		if len(refs) > 0 {
			next.Grants = make(map[GrantKind]string, len(cur.svc.Grants))
			for k, r := range cur.svc.Grants {
				next.Grants[k] = r
			}
			for k, r := range refs {
				next.Grants[k] = r
			}
			next.UpdatedAt = p.now()
		}
		sctx, cancel := settleCtx(ctx)
		defer cancel()
		return p.store.swap(sctx, "renew", cur, &next)
	}

	m := activeManifest(svc)
	gctx := WithEndpoint(WithSlot(ctx, svc.Slot), svc.Endpoint)
	refs := make(map[GrantKind]string, len(renewed))
	var errs []error
	// refresh renews the claim before each grant's work, and each grant runs
	// under half the stale-claim window, so the claim is never older than
	// the window while this renewal works: no other renewer takes it over
	// mid-renewal. A refresh that loses the record ends the renewal; what
	// it already renewed is delivered and settled below.
	refresh := func() error {
		next := *cur.svc
		at := p.now()
		next.RenewClaim = &at
		st, err := p.store.swap(ctx, "renew", cur, &next)
		if err != nil {
			return err
		}
		cur = st
		return nil
	}
	for _, k := range renewed {
		// An instance that is not ready stays out of the registry.
		if k == GrantName && svc.Unready != "" {
			continue
		}
		g, prior := p.grants[k], svc.Grants[k]
		if g == nil || prior == "" {
			continue
		}
		if err := refresh(); err != nil {
			if !errors.Is(err, ErrConflict) {
				errs = append(errs, err)
			}
			break
		}
		wctx, cancel := context.WithTimeout(gctx, p.staleClaim/2)
		ref, err := g.Grant(wctx, m, prior)
		cancel()
		if err != nil {
			// A failed renewal keeps the held grant in force; the others
			// still renew.
			errs = append(errs, p.fail("renew", svc, ErrGrant, err))
			continue
		}
		if ref != prior {
			refs[k] = ref
		}
	}
	if len(refs) == 0 {
		if _, err := release(nil); err != nil && !errors.Is(err, ErrConflict) {
			errs = append(errs, err)
		}
		return nil, errors.Join(errs...)
	}
	// A renewed SVID or TLS leaf replaced the stored one and its prior is
	// revoked: the running instance gets the successor now.
	_, newID := refs[GrantIdentity]
	_, newLeaf := refs[GrantCertificate]
	if newID || newLeaf {
		if r, ok := p.launcher.(CredentialRefresher); ok {
			if err := r.Refresh(ctx, svc); err != nil {
				errs = append(errs, p.fail("renew", svc, ErrGrant, fmt.Errorf("deliver renewed credentials: %w", err)))
			}
		} else {
			errs = append(errs, p.fail("renew", svc, ErrGrant, errors.New("deliver renewed credentials: the launcher cannot refresh a running instance")))
		}
	}
	st, err := release(refs)
	if err != nil {
		// A verb claimed the record while this renewal held it: the name
		// this renewal registered is its own (no other renewer touched the
		// registry) and the record will not carry it. Renewed credentials
		// stay: they are the stored ones, and the verb's grants against the
		// record's references replace them.
		if ref, ok := refs[GrantName]; ok {
			sctx, cancel := settleCtx(ctx)
			_ = p.grants[GrantName].Revoke(sctx, m, ref)
			cancel()
		}
		if !errors.Is(err, ErrConflict) {
			errs = append(errs, err)
		}
		return nil, errors.Join(errs...)
	}
	return st.svc, errors.Join(errs...)
}

func (p *Plane) relaunch(ctx context.Context, verb Verb, tenant, name string, restart bool) (*Service, error) {
	cur, err := p.claim(ctx, verb, tenant, name)
	if err != nil {
		return nil, err
	}
	next := *cur.svc
	if restart {
		next.Restarts++
	}
	return p.launch(ctx, verb, cur, &next, restart)
}

// verify checks sm's signature and that the signer's manifest is valid.
func (p *Plane) verify(verb Verb, tenant string, sm *SignedManifest) (*Manifest, error) {
	m, err := p.verifier.Verify(sm)
	if err != nil {
		return nil, &ServiceError{Op: string(verb), Tenant: tenant, Sentinel: ErrSignature, Cause: err}
	}
	// The tenant is read from the verified payload only: a claim in an
	// unverified payload decides nothing.
	if tenant == "" || m.Tenant != tenant {
		return nil, &ServiceError{Op: string(verb), Tenant: tenant, Name: m.Name, Sentinel: ErrTenant}
	}
	if err := p.classAllowed(string(verb), m); err != nil {
		return nil, err
	}
	if err := admitScale(string(verb), tenant, m); err != nil {
		return nil, err
	}
	if err := p.admitLaunch(string(verb), tenant, m); err != nil {
		return nil, err
	}
	return m, nil
}

// admitScale is the scale and rollout admission every path that admits a
// manifest runs (deploy, replace, and a signed release filled into a slot):
// the fields must be valid and served by the plane.
func admitScale(op, tenant string, m *Manifest) error {
	err := m.validateScale()
	if err == nil {
		err = scaleServed(m)
	}
	if err != nil {
		return &ServiceError{Op: op, Tenant: tenant, Name: m.Name, Sentinel: ErrInvalidManifest, Cause: err}
	}
	return nil
}

// admitLaunch refuses a manifest the launcher does not admit
// (launcherAdmits) before anything is stored or granted, as admitScale
// refuses one.
func (p *Plane) admitLaunch(op, tenant string, m *Manifest) error {
	if err := p.launcherAdmits(m); err != nil {
		return &ServiceError{Op: op, Tenant: tenant, Name: m.Name, Sentinel: admitSentinel(err), Cause: err}
	}
	return nil
}

// launcherAdmits refuses m when the launcher does not enforce its isolation
// class, and then asks the launcher, when it implements ManifestAdmitter,
// whether it would launch m at all.
func (p *Plane) launcherAdmits(m *Manifest) error {
	if err := p.isolationEnforced(m); err != nil {
		return err
	}
	if a, ok := p.launcher.(ManifestAdmitter); ok {
		return a.AdmitManifest(m)
	}
	return nil
}

// isolationEnforced refuses m with ErrSandboxProvider when it names a class
// other than IsolationNode that the launcher does not declare it enforces
// (IsolationEnforcer), and with a ManifestError when its class does not
// resolve.
func (p *Plane) isolationEnforced(m *Manifest) error {
	class, err := ResolveIsolationClass(m.IsolationClass)
	if err != nil {
		return err
	}
	if class == IsolationNode {
		return nil
	}
	if e, ok := p.launcher.(IsolationEnforcer); ok && e.EnforcesIsolation(class) {
		return nil
	}
	return fmt.Errorf("%w: the plane's launcher does not enforce class %q", ErrSandboxProvider, class)
}

// launchEnforced launches svc, or refuses it as isolationEnforced does. Every
// launch goes through it: a record may have been stored by a plane whose
// launcher enforces a class this one's does not.
func (p *Plane) launchEnforced(ctx context.Context, svc *Service) error {
	if err := p.isolationEnforced(&svc.Manifest); err != nil {
		return err
	}
	return p.launcher.Launch(ctx, svc)
}

// admitSentinel is the sentinel a launcher's admission refusal is reported
// under: ErrSandboxProvider when the manifest is valid and this node lacks
// the sandbox provider it needs, otherwise ErrInvalidManifest.
func admitSentinel(err error) error {
	if errors.Is(err, ErrSandboxProvider) {
		return ErrSandboxProvider
	}
	return ErrInvalidManifest
}

// scaleServed refuses the scale and rollout fields the plane does not serve
// yet: it runs exactly one instance and rolls out by ab-switch.
func scaleServed(m *Manifest) error {
	switch {
	case m.perNode():
		return &ManifestError{Field: "scale.perNode", Reason: "is not served yet: a service runs one instance"}
	case m.replicas() != 1:
		return &ManifestError{Field: "scale.replicas", Reason: "is not served yet: a service runs exactly one instance"}
	case m.Scale != nil && m.Scale.StableIdentity:
		return &ManifestError{Field: "scale.stableIdentity", Reason: "is not served yet: a service runs one instance"}
	case m.minAvailable() != 0:
		return &ManifestError{Field: "scale.minAvailable", Reason: "is not served yet: a service runs one instance"}
	case m.strategy() == strategyRolling:
		return &ManifestError{Field: "rollout.strategy", Reason: "rolling is not served yet: a release rolls out by ab-switch"}
	case m.maxSurge() != 1:
		// The bounds are rolling's: ab-switch honours only the defaults.
		return &ManifestError{Field: "rollout.maxSurge", Reason: "is not served yet: only the default 1 is, as a release rolls out by ab-switch"}
	case m.maxUnavailable() != 0:
		return &ManifestError{Field: "rollout.maxUnavailable", Reason: "is not served yet: only the default 0 is, as a release rolls out by ab-switch"}
	}
	return nil
}

// claim moves the service to transitioning under verb, if verb is legal in
// its state. The swap is the arbitration: of two nodes claiming one service,
// one wins and the other gets ErrConflict.
func (p *Plane) claim(ctx context.Context, verb Verb, tenant, name string) (*stored, error) {
	cur, err := p.store.load(ctx, string(verb), tenant, name)
	if err != nil {
		return nil, err
	}
	legal := false
	for _, s := range allowed[verb] {
		legal = legal || s == cur.svc.State
	}
	if !legal {
		return nil, p.fail(string(verb), cur.svc, ErrTransition, &TransitionError{Verb: verb, State: cur.svc.State})
	}
	// The record of a service rolled out to a release reads its manifest
	// from the release: an in-place replace would be reverted on reload.
	if verb == VerbRedeploy && (cur.svc.Release != nil || cur.svc.Slot != "") {
		return nil, p.fail(string(verb), cur.svc, ErrTransition, fmt.Errorf("rolled out to a release (slot %q): redeploy it through a signed release", cur.svc.Slot))
	}
	if verb == VerbStart || verb == VerbResume || verb == VerbRestart {
		if err := launchable(cur.svc); err != nil {
			return nil, p.fail(string(verb), cur.svc, ErrGrant, err)
		}
	}
	next := *cur.svc
	next.State, next.Verb, next.UpdatedAt = StateTransitioning, verb, p.now()
	// The verb owns the record now: a renewal in flight loses its claim.
	next.RenewClaim = nil
	return p.store.swap(ctx, string(verb), cur, &next)
}

// errClaimLost is the cause of the ErrConflict held answers when a renewal
// found the claim taken over.
var errClaimLost = errors.New("the claim was taken over while the call ran")

// lostClaim reports whether err is held's answer to a claim taken over.
func lostClaim(err error) bool { return errors.Is(err, errClaimLost) }

// held runs fn, a side effect of a claimed verb, while renewing the claim
// in *cur every Config.RenewClaim, so a live verb is never recovered as
// stale. A renewal that loses the swap means another node took the claim
// over: fn's context is cancelled, and held answers ErrConflict (joined
// with fn's error) so the verb writes nothing more. *cur is left at the
// latest stored record.
func (p *Plane) held(ctx context.Context, op string, cur **stored, fn func(context.Context) error) error {
	fctx, cancel := context.WithCancel(ctx)
	defer cancel()
	latest, lost := *cur, false
	stop, ended := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(ended)
		tick := time.NewTicker(p.renewClaim)
		defer tick.Stop()
		for {
			select {
			case <-stop:
				return
			case <-tick.C:
			}
			next := *latest.svc
			next.UpdatedAt = p.now()
			sctx, scancel := settleCtx(ctx)
			st, err := p.store.swap(sctx, op, latest, &next)
			scancel()
			switch {
			case err == nil:
				latest = st
			case errors.Is(err, ErrConflict):
				lost = true
				cancel()
				return
			}
			// Any other error is the store being unavailable, not a
			// lost claim: keep it and renew at the next tick.
		}
	}()
	err := fn(fctx)
	close(stop)
	<-ended
	*cur = latest
	if lost {
		return errors.Join(p.fail(op, latest.svc, ErrConflict, errClaimLost), err)
	}
	return err
}

// heldGrant runs the grant of kind k for m through held.
func (p *Plane) heldGrant(ctx context.Context, op string, cur **stored, k GrantKind, m *Manifest, prior string) (string, error) {
	var ref string
	err := p.held(ctx, op, cur, func(c context.Context) error {
		var gerr error
		ref, gerr = p.grants[k].Grant(c, m, prior)
		return gerr
	})
	return ref, err
}

// register registers next's name at the endpoint its launch recorded, for
// the slot it runs in, and keeps the reference in next.Grants. It runs only
// after the instance launched: a name never points at an instance that is
// not running, and each instance is reached at its own endpoint.
func (p *Plane) register(ctx context.Context, verb Verb, cur **stored, next *Service) error {
	if p.grants[GrantName] == nil {
		return nil
	}
	rctx := WithEndpoint(WithSlot(ctx, next.Slot), next.Endpoint)
	ref, err := p.heldGrant(rctx, string(verb), cur, GrantName, &next.Manifest, next.Grants[GrantName])
	if err != nil {
		return fmt.Errorf("grant %s: %w", GrantName, err)
	}
	// The registered name is checkpointed before the launch settles, so
	// a lost settlement still leaves it on the record for undeploy. A
	// name the record cannot hold is revoked, never left registered.
	st, err := p.checkpoint(ctx, verb, *cur, next, next.Grants, map[GrantKind]string{GrantName: ref})
	if err != nil {
		if ref != next.Grants[GrantName] {
			sctx, cancel := settleCtx(rctx)
			defer cancel()
			if rerr := p.grants[GrantName].Revoke(sctx, &next.Manifest, ref); rerr != nil {
				err = errors.Join(err, fmt.Errorf("revoke the unrecorded name: %w", rerr))
			}
		}
		return fmt.Errorf("grant %s: checkpoint: %w", GrantName, err)
	}
	*cur = st
	refs := make(map[GrantKind]string, len(st.svc.Grants))
	for k, r := range st.svc.Grants {
		refs[k] = r
	}
	next.Grants = refs
	return nil
}

// unreadyWaiting is Service.Unready between the launch of an instance whose
// probes gate its name and its first ready report.
const unreadyWaiting = "waiting for the first ready report"

// gated reports whether the registry name of an instance of m waits for a
// ready report: a container has a readiness or a startup probe.
func gated(m *Manifest) bool {
	for i := range m.Containers {
		if c := &m.Containers[i]; c.ReadinessProbe != nil || c.StartupProbe != nil {
			return true
		}
	}
	return false
}

// activeManifest is the manifest svc's running instance was granted with: a
// rollout's active slot carries its own.
func activeManifest(svc *Service) *Manifest {
	if svc.Slot != "" {
		if rel, ok := svc.Slots[svc.Slot]; ok {
			return &rel.Manifest
		}
	}
	return &svc.Manifest
}

// withName answers a copy of grants whose name reference is ref, or that
// holds no name when ref is empty.
func withName(grants map[GrantKind]string, ref string) map[GrantKind]string {
	out := make(map[GrantKind]string, len(grants)+1)
	maps.Copy(out, grants)
	if ref == "" {
		delete(out, GrantName)
	} else {
		out[GrantName] = ref
	}
	return out
}

// publish registers the name of the instance next just launched, or, when a
// probe gates it, takes the name an earlier instance held out of the registry
// and leaves the registration to the first ready report (SetReady).
func (p *Plane) publish(ctx context.Context, verb Verb, cur **stored, next *Service) error {
	if !gated(&next.Manifest) {
		next.Unready = ""
		return p.register(ctx, verb, cur, next)
	}
	if g, ref := p.grants[GrantName], next.Grants[GrantName]; g != nil && ref != "" {
		err := p.held(ctx, string(verb), cur, func(c context.Context) error { return g.Revoke(c, &next.Manifest, ref) })
		if err != nil {
			return fmt.Errorf("revoke %s: %w", GrantName, err)
		}
	}
	next.Grants, next.Unready = withName(next.Grants, ""), unreadyWaiting
	return nil
}

// SetReady records whether the running instance of tenant/name is ready, as
// the node agent that probes it reports it, and keeps the registry in step:
// an instance that is not ready leaves it, with reason kept in
// Service.Unready, and returns when it is ready again. ctx names the
// instance's slot (WithSlot).
//
// A report for a filled slot the service does not run only records that
// slot's readiness (Service.SlotUnready), which SwitchSlot waits for: it never
// touches the registry.
//
// A report never waits for or overrides a verb: one for an instance that is
// neither the service's running one nor a filled slot's answers ErrTransition, and one that meets a
// renewal, or loses the record to a verb, answers ErrConflict. The caller
// reports again. A registry that cannot be reached is ErrGrant.
func (p *Plane) SetReady(ctx context.Context, tenant, name string, ready bool, reason string) error {
	ctx = asPlatform(ctx)
	cur, err := p.store.load(ctx, opReady, tenant, name)
	if err != nil {
		return err
	}
	svc := cur.svc
	if slot := SlotOf(ctx); slot != svc.Slot && svc.State != StateTransitioning {
		if _, filled := svc.Slots[slot]; filled {
			return p.recordSlotReady(ctx, cur, slot, ready, reason)
		}
	}
	if slot := SlotOf(ctx); svc.State != StateRunning || slot != svc.Slot {
		return p.fail(opReady, svc, ErrTransition, fmt.Errorf("the report is for slot %q; the service is %s in slot %q", slot, svc.State, svc.Slot))
	}
	held := svc.Grants[GrantName]
	if ready && svc.Unready == "" && (held != "" || p.grants[GrantName] == nil) {
		return nil
	}
	if !ready && svc.Unready != "" && held == "" {
		return nil
	}
	now := p.now()
	if c := svc.RenewClaim; c != nil && now.Sub(*c) < p.staleClaim {
		return p.fail(opReady, svc, ErrConflict, errors.New("a renewal holds the record"))
	}
	// The claim comes before the registry call, as in renew: a verb's claim
	// clears it, so the settlement below loses to the verb.
	claimed := *svc
	claimed.RenewClaim = &now
	if !ready {
		if claimed.Unready = reason; reason == "" {
			claimed.Unready = "not ready"
		}
	}
	if cur, err = p.store.swap(ctx, opReady, cur, &claimed); err != nil {
		return err
	}
	if ready {
		return p.enterRegistry(ctx, cur)
	}
	return p.leaveRegistry(ctx, cur)
}

// recordSlotReady records the readiness of the instance in slot, a filled
// slot that is not the active one, and calls no grant. Like a report on the
// active instance it loses to a live renewal's claim and to a verb that
// takes the record meanwhile (ErrConflict).
func (p *Plane) recordSlotReady(ctx context.Context, cur *stored, slot string, ready bool, reason string) error {
	svc := cur.svc
	switch {
	case ready:
		reason = ""
	case reason == "":
		reason = "not ready"
	}
	if svc.SlotUnready[slot] == reason {
		return nil
	}
	now := p.now()
	if c := svc.RenewClaim; c != nil && now.Sub(*c) < p.staleClaim {
		return p.fail(opReady, svc, ErrConflict, errors.New("a renewal holds the record"))
	}
	next := *svc
	next.SlotUnready, next.UpdatedAt = slotUnready(svc.SlotUnready, slot, reason), now
	_, err := p.store.swap(ctx, opReady, cur, &next)
	return err
}

// opReady names SetReady in the errors it answers.
const opReady = "ready"

// leaveRegistry revokes the name of the unready service SetReady claimed in
// cur and settles the claim. A failed revoke keeps the reference for the next
// report.
func (p *Plane) leaveRegistry(ctx context.Context, cur *stored) error {
	next := *cur.svc
	var failed error
	if g, held := p.grants[GrantName], next.Grants[GrantName]; g != nil && held != "" {
		wctx, cancel := context.WithTimeout(ctx, p.staleClaim/2)
		failed = g.Revoke(wctx, activeManifest(cur.svc), held)
		cancel()
	}
	if failed == nil {
		next.Grants = withName(next.Grants, "")
	}
	err := p.settleReady(ctx, cur, &next)
	if failed != nil {
		return p.fail(opReady, cur.svc, ErrGrant, errors.Join(fmt.Errorf("revoke %s: %w", GrantName, failed), err))
	}
	return err
}

// enterRegistry registers the name of the ready service SetReady claimed in
// cur and settles the claim. A name the record cannot hold is revoked, never
// left registered.
func (p *Plane) enterRegistry(ctx context.Context, cur *stored) error {
	next := *cur.svc
	g, m, held := p.grants[GrantName], activeManifest(cur.svc), next.Grants[GrantName]
	ref := held
	if g != nil {
		wctx, cancel := context.WithTimeout(WithEndpoint(WithSlot(ctx, next.Slot), next.Endpoint), p.staleClaim/2)
		var err error
		ref, err = g.Grant(wctx, m, held)
		cancel()
		if err != nil {
			next.RenewClaim = nil
			sctx, scancel := settleCtx(ctx)
			defer scancel()
			_, serr := p.store.swap(sctx, opReady, cur, &next)
			return p.fail(opReady, cur.svc, ErrGrant, errors.Join(fmt.Errorf("grant %s: %w", GrantName, err), serr))
		}
	}
	next.Unready, next.Grants = "", withName(next.Grants, ref)
	err := p.settleReady(ctx, cur, &next)
	if err != nil && g != nil && ref != held {
		sctx, cancel := settleCtx(ctx)
		defer cancel()
		if rerr := g.Revoke(sctx, m, ref); rerr != nil {
			err = errors.Join(err, fmt.Errorf("revoke the unrecorded name: %w", rerr))
		}
	}
	return err
}

// settleReady stores next, the outcome of a report, without the claim. It
// runs on a context of its own: a cancelled report still settles.
func (p *Plane) settleReady(ctx context.Context, cur *stored, next *Service) error {
	next.RenewClaim, next.UpdatedAt = nil, p.now()
	sctx, cancel := settleCtx(ctx)
	defer cancel()
	_, err := p.store.swap(sctx, opReady, cur, next)
	return err
}

type endpointKey struct{}

// WithEndpoint returns ctx carrying the routable host:port of the instance
// a name grant registers.
// newGeneration answers a fresh deployment generation: Deploy stamps one on
// each record it creates, so a service deployed again after an undeploy
// never shares a generation with the one it replaces.
func newGeneration() (string, error) {
	var b [12]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("deployment generation: %w", err)
	}
	return hex.EncodeToString(b[:]), nil
}

type generationKey struct{}

// WithGeneration binds the slot changes made under ctx to the deployment
// generation gen: FillSlot, SwitchSlot and DrainSlot refuse, with
// ErrFenced, a service record of any other generation, so a rollout begun
// for a service that was since undeployed never touches the service
// deployed in its place. An empty gen binds nothing.
func WithGeneration(ctx context.Context, gen string) context.Context {
	return context.WithValue(ctx, generationKey{}, gen)
}

func generationOf(ctx context.Context) string {
	gen, _ := ctx.Value(generationKey{}).(string)
	return gen
}

func WithEndpoint(ctx context.Context, endpoint string) context.Context {
	return context.WithValue(ctx, endpointKey{}, endpoint)
}

// EndpointOf returns the endpoint WithEndpoint set on ctx, or "" when no
// instance is launched for the grant.
func EndpointOf(ctx context.Context) string {
	ep, _ := ctx.Value(endpointKey{}).(string)
	return ep
}

// launchable reports why svc's record may not be launched as it stands: a
// verb left its grants part way (Cleanup), or a grant kind is missing. Such
// a record is only redeployed, which grants it anew, or undeployed.
func launchable(svc *Service) error {
	if svc.Cleanup {
		return fmt.Errorf("the grants of %s/%s are part way through a change (%s): redeploy or undeploy it", svc.Tenant, svc.Name, svc.Reason)
	}
	for _, k := range GrantKinds {
		// The name is registered at each launch, at the endpoint the
		// launch records: a record that holds none is launched and
		// registered then.
		if k != GrantName && svc.Grants[k] == "" {
			return fmt.Errorf("%s/%s holds no %s grant: redeploy or undeploy it", svc.Tenant, svc.Name, k)
		}
	}
	return nil
}

// launch halts the service first when halt is set, launches next and
// settles it running, or halted with the launcher's error.
func (p *Plane) launch(ctx context.Context, verb Verb, cur *stored, next *Service, halt bool) (*Service, error) {
	if halt {
		running := cur.svc
		if err := p.held(ctx, string(verb), &cur, func(c context.Context) error { return p.launcher.Halt(c, running) }); err != nil {
			if lostClaim(err) {
				return nil, err
			}
			return nil, p.settleNext(ctx, verb, cur, next, ErrLaunch, err)
		}
	}
	if err := p.held(ctx, string(verb), &cur, func(c context.Context) error { return p.launchEnforced(c, next) }); err != nil {
		if lostClaim(err) {
			return nil, err
		}
		return nil, p.settleNext(ctx, verb, cur, next, ErrLaunch, err)
	}
	if err := p.publish(ctx, verb, &cur, next); err != nil {
		if lostClaim(err) {
			return nil, err
		}
		// An instance nobody can discover is not left running.
		hctx, cancel := settleCtx(ctx)
		defer cancel()
		launched := *next
		if herr := p.held(hctx, string(verb), &cur, func(c context.Context) error { return p.launcher.Halt(c, &launched) }); herr != nil {
			if lostClaim(herr) {
				return nil, herr
			}
			err = errors.Join(err, fmt.Errorf("halt the unregistered instance: %w", herr))
		}
		return nil, p.settleNext(ctx, verb, cur, next, ErrGrant, err)
	}
	next.State, next.Verb, next.Reason, next.UpdatedAt = StateRunning, "", "", p.now()
	sctx, cancel := settleCtx(ctx)
	defer cancel()
	st, err := p.store.swap(sctx, string(verb), cur, next)
	if err != nil {
		return nil, err
	}
	return st.svc, nil
}

// settle ends a claimed verb that failed: the service is halted, with why.
func (p *Plane) settle(ctx context.Context, verb Verb, cur *stored, sentinel, cause error) error {
	next := *cur.svc
	return p.settleNext(ctx, verb, cur, &next, sentinel, cause)
}

func (p *Plane) settleNext(ctx context.Context, verb Verb, cur *stored, next *Service, sentinel, cause error) error {
	next.State, next.Verb, next.Reason, next.UpdatedAt = StateHalted, "", cause.Error(), p.now()
	sctx, cancel := settleCtx(ctx)
	defer cancel()
	if _, err := p.store.swap(sctx, string(verb), cur, next); err != nil {
		cause = errors.Join(cause, err)
	}
	return p.fail(string(verb), next, sentinel, cause)
}

// grant ensures every grant kind for m in order. Each grant is stored, as
// a transitioning checkpoint of base swapped against the latest record,
// before the next one starts, so an interrupted deploy leaves a record
// that MarkHalted and Undeploy can act on; the only window left is a Grant
// that succeeded right before a crash, ahead of its checkpoint write. A
// lost checkpoint is handled as a failed grant.
//
// On success refs holds every grant. On a failure grant undoes, in reverse,
// what this call changed: it revokes each grant it made where prior held
// none, and gives back base's grant where a held one was replaced (a new
// role, a moved name, a renewed SVID), so the prior manifest's grants are
// in force again. When a restored grant keeps a new reference, every later
// grant prior holds is granted again on base, since it may read what the
// earlier one changed. refs then holds each reference in force that differs
// from prior: a made grant whose revoke failed, a restored grant's new
// reference, or a replacement whose restore failed. incomplete reports
// that some change could not be undone, so the record's grants no longer
// match its manifest. last is always the latest stored record.
func (p *Plane) grant(ctx context.Context, verb Verb, slot string, cur *stored, base *Service, m *Manifest, prior map[GrantKind]string) (last *stored, refs map[GrantKind]string, incomplete bool, err error) {
	out := make(map[GrantKind]string, len(GrantKinds))
	var changed []GrantKind
	rollback := func(cause error) (*stored, map[GrantKind]string, bool, error) {
		errs := []error{cause}
		rctx, cancel := settleCtx(ctx)
		defer cancel()
		// What is restored is the base's, for the slot it runs in.
		rctx = WithEndpoint(WithSlot(rctx, base.Slot), base.Endpoint)
		left := map[GrantKind]string{}
		moved := map[GrantKind]bool{}
		incomplete := false
		for i := len(changed) - 1; i >= 0; i-- {
			k := changed[i]
			if _, held := prior[k]; !held {
				made := out[k]
				if rerr := p.held(rctx, string(verb), &cur, func(c context.Context) error { return p.grants[k].Revoke(c, m, made) }); rerr != nil {
					if lostClaim(rerr) {
						return cur, out, true, rerr
					}
					errs = append(errs, fmt.Errorf("revoke %s: %w", k, rerr))
					left[k], incomplete = out[k], true
				}
				continue
			}
			ref, rerr := p.heldGrant(rctx, string(verb), &cur, k, &base.Manifest, out[k])
			if lostClaim(rerr) {
				return cur, out, true, rerr
			}
			if rerr != nil {
				errs = append(errs, fmt.Errorf("restore %s: %w", k, rerr))
				left[k], incomplete = out[k], true
				continue
			}
			if ref != prior[k] {
				left[k], moved[k] = ref, true
			}
		}
		// A later grant may read what an earlier one changed (a role binds
		// the key an identity keeps): once a restored kind kept a new
		// reference, re-grant every later kind prior holds.
		after := false
		for _, k := range GrantKinds {
			held, ok := prior[k]
			if after && ok {
				inForce := held
				if ref, set := left[k]; set {
					inForce = ref
				}
				ref, rerr := p.heldGrant(rctx, string(verb), &cur, k, &base.Manifest, inForce)
				switch {
				case lostClaim(rerr):
					return cur, out, true, rerr
				case rerr != nil:
					errs = append(errs, fmt.Errorf("rebind %s: %w", k, rerr))
					left[k], incomplete = inForce, true
				case ref != held:
					left[k] = ref
				default:
					delete(left, k)
				}
			}
			after = after || moved[k]
		}
		return cur, left, incomplete, errors.Join(errs...)
	}
	gctx := WithSlot(ctx, slot)
	for _, k := range GrantKinds {
		if k == GrantName && EndpointOf(gctx) == "" {
			// No instance runs for m yet: the name is registered at the
			// endpoint its launch records (launch), never ahead of it.
			if held, ok := prior[k]; ok {
				out[k] = held
			}
			continue
		}
		ref, err := p.heldGrant(gctx, string(verb), &cur, k, m, prior[k])
		if lostClaim(err) {
			// Another node holds the service now: no rollback, and
			// nothing more written.
			if ref != "" {
				out[k] = ref
			}
			return cur, out, true, err
		}
		if err != nil {
			return rollback(fmt.Errorf("grant %s: %w", k, err))
		}
		out[k] = ref
		if held, ok := prior[k]; !ok || held != ref {
			changed = append(changed, k)
		}
		st, err := p.checkpoint(ctx, verb, cur, base, prior, out)
		if err != nil {
			return rollback(fmt.Errorf("grant %s: checkpoint: %w", k, err))
		}
		cur = st
	}
	return cur, out, false, nil
}

// checkpoint stores base, still transitioning, holding prior overlaid with
// the grants made so far. A redeploy's checkpoint is marked Cleanup: its
// grants are the new manifest's while its manifest is still base's, so a
// record left at it (a crash, a lost settlement) is not launched as is.
func (p *Plane) checkpoint(ctx context.Context, verb Verb, cur *stored, base *Service, prior, made map[GrantKind]string) (*stored, error) {
	next := *base
	next.Grants = make(map[GrantKind]string, len(GrantKinds))
	for k, ref := range prior {
		next.Grants[k] = ref
	}
	for k, ref := range made {
		next.Grants[k] = ref
	}
	next.Cleanup = next.Cleanup || verb == VerbRedeploy
	next.State, next.UpdatedAt = StateTransitioning, p.now()
	sctx, cancel := settleCtx(ctx)
	defer cancel()
	return p.store.swap(sctx, string(verb), cur, &next)
}

// settleTimeout bounds a cleanup or settlement write. A variable only so a
// test can shorten it.
var settleTimeout = 10 * time.Second

// settleCtx is the context cleanup and settlement run on: ctx's values
// without its cancellation, bounded by settleTimeout, so a request cancelled
// mid-verb still leaves the record in a state the next verb can act on.
func settleCtx(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), settleTimeout)
}

func (p *Plane) fail(op string, svc *Service, sentinel, cause error) error {
	return &ServiceError{Op: op, Tenant: svc.Tenant, Name: svc.Name, Sentinel: sentinel, Cause: cause}
}
