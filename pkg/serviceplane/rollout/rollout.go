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

// Package rollout moves a service from the release it runs to a signed
// target release. Each service has two slots, A and B; the active slot
// serves the service's name. One leader-elected controller drives a rollout
// through a Strategy, and records every phase in the service's slot record
// through the store's Guard, so a second controller that races it loses the
// claim and never runs. ABSwitch is the first strategy: fill the inactive
// slot, appraise it, switch the name; an appraisal failure rolls back.
package rollout

import (
	"context"
	"errors"
	"fmt"
	"sync"

	"github.com/jeremyhahn/go-quicbaas/pkg/serviceplane"
	"github.com/jeremyhahn/go-quicbaas/pkg/writerclass"
)

// Sentinels for errors.Is.
var (
	// ErrNotLeader marks a rollout asked of a controller that is not leader.
	ErrNotLeader = errors.New("rollout: this controller is not the leader")
	// ErrBusy marks a rollout of a service another rollout holds.
	ErrBusy = errors.New("rollout: another rollout holds the service")
	// ErrRolledBack marks a rollout that failed and was rolled back.
	ErrRolledBack = errors.New("rollout: rolled back")
	// ErrRollback marks a rollback that itself failed; the slots need an
	// operator.
	ErrRollback = errors.New("rollout: rollback failed")
	// ErrRelease marks a target release the controller refuses.
	ErrRelease = errors.New("rollout: release refused")
	// ErrConfig marks a controller or strategy built without a required part.
	ErrConfig = errors.New("rollout: incomplete configuration")
	// ErrStore marks a slot record read or write that failed.
	ErrStore = errors.New("rollout: store unavailable")
	// ErrFenced marks a side effect of a claim a newer claim superseded.
	// It is the plane's sentinel, so a refusal by the plane's slots
	// matches it too.
	ErrFenced = serviceplane.ErrFenced
)

// Slot names one of a service's two slots.
type Slot string

const (
	// SlotA is the first slot; a service's first release fills it.
	SlotA Slot = "a"
	// SlotB is the second slot.
	SlotB Slot = "b"
)

// Other answers the slot that is not s; the empty slot's other is A.
func (s Slot) Other() Slot {
	if s == SlotA {
		return SlotB
	}
	return SlotA
}

// Phase is where a rollout stands.
type Phase string

const (
	// PhaseFill starts the target release in the inactive slot.
	PhaseFill Phase = "fill"
	// PhaseAppraise checks the filled slot against the release's reference
	// values.
	PhaseAppraise Phase = "appraise"
	// PhaseSwitch moves the service's name to the filled slot.
	PhaseSwitch Phase = "switch"
	// PhaseDone is a rollout that switched.
	PhaseDone Phase = "done"
	// PhaseRolledBack is a rollout that failed and was undone.
	PhaseRolledBack Phase = "rolled_back"
	// PhaseFailed is a rollout whose rollback failed too.
	PhaseFailed Phase = "failed"
	// PhaseRollingBack is a rollout whose step failed and whose rollback
	// has not finished; Failed names the step. A resume runs the rollback
	// only, never a step.
	PhaseRollingBack Phase = "rolling_back"
	// PhaseRetired is a rollout whose service was undeployed before it
	// finished: no controller resumes it, and its slots are not the slots
	// of a service deployed again under the name.
	PhaseRetired Phase = "retired"
)

// Terminal reports whether no controller works the phase any more.
func (p Phase) Terminal() bool {
	return p == PhaseDone || p == PhaseRolledBack || p == PhaseFailed || p == PhaseRetired
}

// Rollout is one move of a service from its current release to a target.
type Rollout struct {
	Tenant  string `json:"tenant"`
	Service string `json:"service"`
	// Strategy names the strategy that planned the rollout.
	Strategy string `json:"strategy"`
	// From is the active slot when the rollout began; empty for a first
	// release.
	From Slot `json:"from,omitempty"`
	// To is the slot the target release fills.
	To Slot `json:"to"`
	// Target is the release the rollout moves to.
	Target serviceplane.Release `json:"target"`
	Phase  Phase                `json:"phase"`
	// Owner is the controller that claimed the rollout.
	Owner string `json:"owner"`
	// Epoch counts the claims on the service's rollouts; each Roll and
	// Resume takes the next one, so a stale claim can never write.
	Epoch uint64 `json:"epoch"`
	// Reason says why a rollout rolled back or failed.
	Reason string `json:"reason,omitempty"`
	// Failed is the phase whose step failed, set once the rollout is
	// rolling back: what the rollback undoes depends on it.
	Failed Phase `json:"failed,omitempty"`
	// Generation is the deployment generation of the service the rollout
	// began for (serviceplane.Service.Generation). Its side effects are
	// fenced to that generation, and a rollout whose service was since
	// undeployed is retired, never resumed.
	Generation string `json:"generation,omitempty"`
}

// Slots is a service's slot record.
type Slots struct {
	Tenant  string `json:"tenant"`
	Service string `json:"service"`
	// Active is the slot that serves the name; empty before any release.
	Active Slot `json:"active,omitempty"`
	// Releases is the release each slot last held.
	Releases map[Slot]serviceplane.Release `json:"releases,omitempty"`
	// Rollout is the latest rollout; a non-terminal one holds the service.
	Rollout *Rollout `json:"rollout,omitempty"`
	// Writer is the record's manager: class controller, owned by the
	// service (OwnerKind, Service). The controller stamps it on every
	// write and refuses a record another writer holds; deleting the
	// service deletes the record (Controller.DeleteOwned).
	Writer writerclass.Record `json:"writer"`
}

// OwnerKind is the owner kind a slot record names: the service it holds
// the slots of.
const OwnerKind = "service"

// ownerOf is the writer record of the controller writing the slots of
// tenant's service: class controller, owned by the service. The record
// lives under the tenant's key, so the owner names the service alone.
func ownerOf(service string) writerclass.Record {
	return writerclass.Record{
		Class: writerclass.ClassController,
		Owner: writerclass.OwnerReference{Kind: OwnerKind, Name: service},
	}
}

// Current answers the release the active slot serves, or nil.
func (s *Slots) Current() *serviceplane.Release {
	if s.Active == "" {
		return nil
	}
	if r, ok := s.Releases[s.Active]; ok {
		return &r
	}
	return nil
}

// Strategy plans and drives a rollout.
type Strategy interface {
	// Name names the strategy in the rollouts it plans.
	Name() string
	// Plan answers the rollout that moves slots to target.
	Plan(slots *Slots, target *serviceplane.Release) (*Rollout, error)
	// Step does the work of the rollout's phase and answers the next phase.
	// An error stops the rollout; the controller then calls Rollback.
	Step(ctx context.Context, r *Rollout) (Phase, error)
	// Rollback undoes a rollout that stopped before it was done.
	Rollback(ctx context.Context, r *Rollout) error
}

// Fence is the claim a rollout side effect is made under: the service and
// the claim's Epoch. A SlotRuntime and a NameSwitch refuse, with ErrFenced,
// an effect whose epoch is older than the newest they have taken for the
// service, so a superseded controller whose call was delayed past a
// takeover never changes the slots or the name. EpochGate implements it.
type Fence struct {
	Tenant  string
	Service string
	Epoch   uint64
	// Generation is the deployment generation the effect is bound to;
	// empty binds none.
	Generation string
}

// Fence answers the claim the rollout's side effects are made under.
func (r *Rollout) Fence() Fence {
	return Fence{Tenant: r.Tenant, Service: r.Service, Epoch: r.Epoch, Generation: r.Generation}
}

// Generations answers the deployment generation of the service a strategy
// deploys to, with deployed false when no service is deployed under the
// name. A strategy that answers one through a Generations() method binds
// each rollout to the generation it began under.
type Generations interface {
	Generation(ctx context.Context, tenant, service string) (gen string, deployed bool, err error)
}

// SlotRuntime fills and drains a service's slots. Each call is fenced by
// its claim: one older than the newest taken for the service is refused
// with ErrFenced and changes nothing.
type SlotRuntime interface {
	// Fill starts release r in the slot, replacing what it held.
	Fill(ctx context.Context, f Fence, slot Slot, r *serviceplane.Release) error
	// Drain stops what the slot runs.
	Drain(ctx context.Context, f Fence, slot Slot) error
}

// EpochGate fences side effects at the boundary that makes them. Do runs
// apply only when f's epoch is at least the newest Do has taken for f's
// service, records it as the newest, and holds the service while apply
// runs: an effect of a superseded claim that arrives after a newer claim's
// is refused, and one already under way finishes before the newer one
// starts. The zero value is ready; an EpochGate must not be copied after
// first use.
type EpochGate struct {
	mu      sync.Mutex
	newest  map[string]uint64
	holding map[string]*sync.Mutex
}

// Do runs apply under the fence f.
func (g *EpochGate) Do(f Fence, apply func() error) error {
	key := f.Tenant + "/" + f.Service
	g.mu.Lock()
	if g.holding == nil {
		g.holding = map[string]*sync.Mutex{}
		g.newest = map[string]uint64{}
	}
	held, ok := g.holding[key]
	if !ok {
		held = &sync.Mutex{}
		g.holding[key] = held
	}
	g.mu.Unlock()

	held.Lock()
	defer held.Unlock()
	g.mu.Lock()
	newest := g.newest[key]
	if f.Epoch < newest {
		g.mu.Unlock()
		return fmt.Errorf("%w: %s epoch %d, the newest is %d", ErrFenced, key, f.Epoch, newest)
	}
	g.newest[key] = f.Epoch
	g.mu.Unlock()
	return apply()
}

// Appraiser checks a filled slot's evidence against the release's
// reference values.
type Appraiser interface {
	Appraise(ctx context.Context, tenant, service string, slot Slot, r *serviceplane.Release) error
}

// NameSwitch points the service's registered name at a slot. A switch is
// fenced by its claim, as SlotRuntime's calls are.
type NameSwitch interface {
	Switch(ctx context.Context, f Fence, slot Slot) error
}

// StepError says which phase of a rollout failed.
type StepError struct {
	Phase Phase
	Cause error
}

func (e *StepError) Error() string {
	return fmt.Sprintf("rollout: %s failed: %v", e.Phase, e.Cause)
}

// Unwrap returns the cause.
func (e *StepError) Unwrap() error { return e.Cause }

// Admission admits a verified release before a rollout of it is planned.
// PlaneSlots is one: it runs the plane's class, scale and rollout
// admission.
type Admission interface {
	AdmitRelease(tenant string, rel *serviceplane.Release) error
}

// ABSwitch fills the inactive slot, appraises it and switches the name to
// it. The previous slot keeps its release, so the next rollout fills it.
type ABSwitch struct {
	Slots     SlotRuntime
	Appraiser Appraiser
	Names     NameSwitch
	// Services answers the deployment generation each rollout is bound
	// to; nil binds none.
	Services Generations
	// Log is the transparency log the deployment and slot-switch records
	// are appended to before the name moves (docs/service-plane/
	// architecture.md, "Transparency-log records"). Appends fail closed:
	// a nil Log, a failed append or an empty receipt refuses the switch
	// and the previous route stays active.
	Log TransparencyLog
}

// ErrNoReceipt marks a slot switch refused because the transparency log
// returned no append receipt.
var ErrNoReceipt = errors.New("rollout: no transparency-log receipt")

// RecordKind names a transparency-log record the rollout appends.
type RecordKind string

const (
	// RecordDeployment records the release a service is moving to.
	RecordDeployment RecordKind = "deployment"
	// RecordSlotSwitch records the name moving to the target slot.
	RecordSlotSwitch RecordKind = "slot_switch"
)

// Record is one transparency-log entry for a rollout.
type Record struct {
	Kind       RecordKind `json:"kind"`
	Tenant     string     `json:"tenant"`
	Service    string     `json:"service"`
	Generation string     `json:"generation,omitempty"`
	Epoch      uint64     `json:"epoch"`
	From       Slot       `json:"from,omitempty"`
	To         Slot       `json:"to"`
	// Version, Image (the image digest of the unit's first main container)
	// and KeyID identify the release
	// the record is for.
	Version string `json:"version"`
	Image   string `json:"image"`
	KeyID   string `json:"key_id,omitempty"`
}

// Receipt is the log's proof that it accepted an append.
type Receipt struct {
	// ID identifies the appended entry; an empty ID is no receipt.
	ID string
}

// TransparencyLog appends records and answers a receipt for each.
type TransparencyLog interface {
	Append(ctx context.Context, rec Record) (Receipt, error)
}

// appendRecords appends the deployment and slot-switch records for r and
// fails unless each append returns a receipt.
func (s ABSwitch) appendRecords(ctx context.Context, r *Rollout) error {
	if s.Log == nil {
		return fmt.Errorf("%w: no transparency log is configured", ErrNoReceipt)
	}
	base := Record{
		Tenant: r.Tenant, Service: r.Service, Generation: r.Generation, Epoch: r.Epoch,
		From: r.From, To: r.To, Version: r.Target.Version,
	}
	main, ok := r.Target.Manifest.MainContainer()
	if !ok {
		return fmt.Errorf("rollout: %s/%s: the release's manifest has no main container to record", r.Tenant, r.Service)
	}
	base.Image = main.Image.Digest
	if r.Target.Signed != nil {
		base.KeyID = r.Target.Signed.KeyID
	}
	for _, kind := range []RecordKind{RecordDeployment, RecordSlotSwitch} {
		rec := base
		rec.Kind = kind
		receipt, err := s.Log.Append(ctx, rec)
		if err != nil {
			return fmt.Errorf("%w: append %s record: %w", ErrNoReceipt, kind, err)
		}
		if receipt.ID == "" {
			return fmt.Errorf("%w: append %s record returned an empty receipt", ErrNoReceipt, kind)
		}
	}
	return nil
}

// Name answers "ab-switch".
func (ABSwitch) Name() string { return "ab-switch" }

// Generations answers the strategy's Services.
func (s ABSwitch) Generations() Generations { return s.Services }

// Plan targets the slot that is not active.
func (s ABSwitch) Plan(slots *Slots, target *serviceplane.Release) (*Rollout, error) {
	if s.Slots == nil || s.Appraiser == nil || s.Names == nil {
		return nil, fmt.Errorf("%w: ABSwitch needs slots, an appraiser and a name switch", ErrConfig)
	}
	// Slots that admit releases (the plane's) refuse one here, before the
	// rollout is recorded or any slot filled: a fill refused later would
	// roll back by draining the inactive slot and the release it holds.
	if a, ok := s.Slots.(Admission); ok {
		if err := a.AdmitRelease(slots.Tenant, target); err != nil {
			return nil, err
		}
	}
	return &Rollout{
		Tenant:   slots.Tenant,
		Service:  slots.Service,
		Strategy: s.Name(),
		From:     slots.Active,
		To:       slots.Active.Other(),
		Target:   *target,
		Phase:    PhaseFill,
	}, nil
}

// Step runs the rollout's phase.
func (s ABSwitch) Step(ctx context.Context, r *Rollout) (Phase, error) {
	var (
		err  error
		next Phase
	)
	switch r.Phase {
	case PhaseFill:
		err, next = s.Slots.Fill(ctx, r.Fence(), r.To, &r.Target), PhaseAppraise
	case PhaseAppraise:
		err, next = s.Appraiser.Appraise(ctx, r.Tenant, r.Service, r.To, &r.Target), PhaseSwitch
	case PhaseSwitch:
		// The records must be in the log, with receipts, before the name
		// moves: without them the previous route stays active.
		if err = s.appendRecords(ctx, r); err == nil {
			err = s.Names.Switch(ctx, r.Fence(), r.To)
		}
		next = PhaseDone
	default:
		return r.Phase, &StepError{Phase: r.Phase, Cause: errors.New("no step for this phase")}
	}
	if err != nil {
		return r.Phase, &StepError{Phase: r.Phase, Cause: err}
	}
	return next, nil
}

// Rollback points the name back at the previous slot when the switch may
// have moved it, and drains the target slot. The target is drained only
// once the name is known not to route to it: when the switch back fails,
// Rollback answers that error and leaves the target running.
func (s ABSwitch) Rollback(ctx context.Context, r *Rollout) error {
	// A first rollout's From is the deployed instance (slot ""): the
	// switch back to it restores the name at that instance's endpoint.
	if r.Failed == PhaseSwitch {
		if err := s.Names.Switch(ctx, r.Fence(), r.From); err != nil {
			return fmt.Errorf("restore the route to slot %s: %w", r.From, err)
		}
	}
	return s.Slots.Drain(ctx, r.Fence(), r.To)
}
