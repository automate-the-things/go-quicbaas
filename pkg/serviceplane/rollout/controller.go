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
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	qberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/scheduler"
	"github.com/jeremyhahn/go-quicbaas/pkg/serviceplane"
	"github.com/jeremyhahn/go-quicbaas/pkg/writerclass"
)

// keyPrefix is where slot records live in the platform shard: go-qrdb's
// reserved "__sys:" namespace, as the placement store uses, which is
// excluded from user-facing scans and from MVCC restore, so a tenant never
// lists a rollout record and a restore of user data never rewrites one.
const keyPrefix = "__sys:serviceplane/rollouts/"

func slotsKey(tenant, service string) string { return keyPrefix + tenant + "/" + service }

// Controller drives rollouts. Only the leader runs one, and each phase is
// written through the Guard against the record the controller read, so of
// two controllers that race on a service exactly one runs it. Each claim
// bumps the rollout's Epoch, so two claims never write the same record,
// and calls on one controller are fenced per service in process. A
// Controller must not be copied after first use.
type Controller struct {
	mu      sync.Mutex
	running map[string]bool

	// ID names this controller in the rollouts it claims.
	ID string
	// Guard arbitrates every slot record write.
	Guard serviceplane.Guard
	// KV reads slot records.
	KV serviceplane.Reader
	// Leader gates every step; nil means always leader (a single node).
	Leader scheduler.LeaderChecker
	// Verifier is the keyring release signatures must verify against.
	Verifier serviceplane.Keyring
	// Strategy plans and drives each rollout.
	Strategy Strategy
	// RetryWait is the wait between tries of a step while another claim
	// holds the service; zero is one second.
	RetryWait time.Duration
	// RetryFor bounds how long a step is retried while another claim holds
	// the service; zero is serviceplane.DefaultStaleClaim, after which plane
	// recovery halts an abandoned claim.
	RetryFor time.Duration
}

func (c *Controller) check() error {
	if strings.TrimSpace(c.ID) == "" || c.Guard == nil || c.KV == nil || c.Strategy == nil || len(c.Verifier) == 0 {
		return fmt.Errorf("%w: a controller needs an id, a guard, a reader, a keyring and a strategy", ErrConfig)
	}
	return nil
}

func (c *Controller) leader() error {
	if c.Leader == nil {
		return nil
	}
	ok, err := c.Leader.IsLeader()
	if err != nil || !ok {
		return ErrNotLeader
	}
	return nil
}

// Slots answers the service's slot record; a service never rolled out has
// an empty one.
func (c *Controller) Slots(ctx context.Context, tenant, service string) (*Slots, error) {
	if err := c.check(); err != nil {
		return nil, err
	}
	slots, _, err := c.load(ctx, tenant, service)
	return slots, err
}

// Roll verifies the signed release and moves the tenant's service to it.
func (c *Controller) Roll(ctx context.Context, tenant string, sr *serviceplane.SignedRelease) (*Slots, error) {
	return c.roll(ctx, tenant, sr, nil)
}

// roll is Roll with a check on the slot record it claimed: a non-nil admit
// is given the slots before the rollout is planned, and its error refuses
// the roll with nothing written.
func (c *Controller) roll(ctx context.Context, tenant string, sr *serviceplane.SignedRelease, admit func(*Slots) error) (*Slots, error) {
	if err := c.check(); err != nil {
		return nil, err
	}
	if err := c.leader(); err != nil {
		return nil, err
	}
	target, err := c.Verifier.VerifyRelease(sr)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrRelease, err)
	}
	if tenant == "" || target.Manifest.Tenant != tenant {
		return nil, fmt.Errorf("%w: the release is for tenant %q, not %q", ErrRelease, target.Manifest.Tenant, tenant)
	}
	if target.Kind != serviceplane.ReleaseService {
		return nil, fmt.Errorf("%w: a %s release is staged by the node, not rolled out here", ErrRelease, target.Kind)
	}
	release, err := c.claim(tenant, target.Manifest.Name)
	if err != nil {
		return nil, err
	}
	defer release()
	slots, raw, err := c.load(ctx, tenant, target.Manifest.Name)
	if err != nil {
		return nil, err
	}
	gen, _, known, err := c.generation(ctx, tenant, target.Manifest.Name)
	if err != nil {
		return nil, err
	}
	var epoch uint64
	if slots.Rollout != nil {
		epoch = slots.Rollout.Epoch
		switch {
		case known && slots.Rollout.Generation != gen:
			// The record is a prior deployment's, undeployed since: its
			// slots and any rollout it left are not this service's. The
			// epoch carries on, so that rollout's claim stays fenced.
			slots = &Slots{Tenant: tenant, Service: target.Manifest.Name}
		case !slots.Rollout.Phase.Terminal():
			return nil, fmt.Errorf("%w: %s is %s under %s", ErrBusy, target.Manifest.Name, slots.Rollout.Phase, slots.Rollout.Owner)
		}
	}
	if admit != nil {
		if err := admit(slots); err != nil {
			return nil, err
		}
	}
	ro, err := c.Strategy.Plan(slots, target)
	if err != nil {
		return nil, err
	}
	ro.Owner = c.ID
	ro.Epoch = epoch + 1
	ro.Generation = gen
	slots.Rollout = ro
	if raw, err = c.write(ctx, slots, raw); err != nil {
		return nil, err
	}
	return c.drive(ctx, slots, raw)
}

// Resume takes over the service's unfinished rollout, as a new leader does
// after the one that claimed it stepped down.
func (c *Controller) Resume(ctx context.Context, tenant, service string) (*Slots, error) {
	if err := c.check(); err != nil {
		return nil, err
	}
	if err := c.leader(); err != nil {
		return nil, err
	}
	release, err := c.claim(tenant, service)
	if err != nil {
		return nil, err
	}
	defer release()
	slots, raw, err := c.load(ctx, tenant, service)
	if err != nil {
		return nil, err
	}
	ro := slots.Rollout
	if ro == nil || ro.Phase.Terminal() {
		return slots, nil
	}
	if ro.Strategy != c.Strategy.Name() {
		return nil, fmt.Errorf("%w: the rollout runs %s, this controller %s", ErrConfig, ro.Strategy, c.Strategy.Name())
	}
	gen, deployed, known, err := c.generation(ctx, tenant, service)
	if err != nil {
		return nil, err
	}
	ro.Owner = c.ID
	// A new epoch makes this claim's record differ from the one it took
	// over, even when the same controller id claims it again.
	ro.Epoch++
	if known && (!deployed || ro.Generation != gen) {
		// The service the rollout began for was undeployed (and maybe
		// deployed again): undeploy halted its slots, so the rollout is
		// retired, never driven against the service now under the name.
		ro.Phase, ro.Reason = PhaseRetired, "the service it began for was undeployed"
		if _, err = c.write(ctx, slots, raw); err != nil {
			return nil, err
		}
		return slots, nil
	}
	if raw, err = c.write(ctx, slots, raw); err != nil {
		return nil, err
	}
	return c.drive(ctx, slots, raw)
}

// ResumeAll takes over every rollout in flight, as a new leader does: it
// resumes each service whose slot record holds a rollout that is not
// terminal and answers the slots it drove. A service this controller is
// driving already is skipped. A controller that does not lead resumes
// nothing and answers ErrNotLeader.
func (c *Controller) ResumeAll(ctx context.Context) ([]*Slots, error) {
	if err := c.check(); err != nil {
		return nil, err
	}
	if err := c.leader(); err != nil {
		return nil, err
	}
	type inFlight struct{ key, tenant, service string }
	var (
		pending []inFlight
		errs    []error
	)
	// The scan only decodes: every step runs after it, through Resume.
	err := c.KV.Scan(ctx, keyPrefix, func(key string, value []byte) error {
		var slots Slots
		if err := json.Unmarshal(value, &slots); err != nil {
			errs = append(errs, fmt.Errorf("%w: slot record %s: %w", ErrStore, key, err))
			return nil
		}
		if slots.Rollout != nil && !slots.Rollout.Phase.Terminal() {
			pending = append(pending, inFlight{key: key, tenant: slots.Tenant, service: slots.Service})
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrStore, err)
	}
	slices.SortFunc(pending, func(a, b inFlight) int { return strings.Compare(a.key, b.key) })

	var out []*Slots
	for _, p := range pending {
		if err := ctx.Err(); err != nil {
			errs = append(errs, err)
			break
		}
		slots, err := c.Resume(ctx, p.tenant, p.service)
		if slots != nil {
			out = append(out, slots)
		}
		switch {
		case err == nil, errors.Is(err, ErrBusy):
		case errors.Is(err, ErrNotLeader):
			errs = append(errs, err)
			return out, errors.Join(errs...)
		default:
			errs = append(errs, fmt.Errorf("%s/%s: %w", p.tenant, p.service, err))
		}
	}
	return out, errors.Join(errs...)
}

// claim fences the service in this process until release is called; a
// second call while it is held is refused with ErrBusy.
func (c *Controller) claim(tenant, service string) (func(), error) {
	key := slotsKey(tenant, service)
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.running[key] {
		return nil, fmt.Errorf("%w: %s/%s is being driven by this controller", ErrBusy, tenant, service)
	}
	if c.running == nil {
		c.running = map[string]bool{}
	}
	c.running[key] = true
	return func() {
		c.mu.Lock()
		delete(c.running, key)
		c.mu.Unlock()
	}, nil
}

// drive steps the claimed rollout to a terminal phase, writing each phase.
// A lost write means another controller took the record: this one stops.
func (c *Controller) drive(ctx context.Context, slots *Slots, raw []byte) (*Slots, error) {
	ro := slots.Rollout
	if ro.Phase == PhaseRollingBack {
		// A rollback a crash or a lost leadership interrupted: finish it.
		if err := c.leader(); err != nil {
			return slots, err
		}
		cause := ro.Reason
		if cause == "" {
			cause = "step " + string(ro.Failed) + " failed"
		}
		return c.rollBack(ctx, slots, raw, errors.New(cause))
	}
	for !ro.Phase.Terminal() {
		if err := c.leader(); err != nil {
			return slots, err
		}
		// A step refused because another claim still holds the service (a
		// takeover during the old leader's switch) is retried until that
		// claim settles, so the rollout record ends where the service did.
		var next Phase
		stepErr := c.retry(ctx, func() error {
			var err error
			next, err = c.Strategy.Step(ctx, ro)
			return err
		})
		if stepErr != nil {
			ro.Reason = stepErr.Error()
			// Checkpoint the rollback before it runs: a crash or a lost
			// leadership from here on leaves a rolling_back record, which
			// a resume rolls back and never steps forward. Failed keeps
			// the phase that failed, as the rollback undoes per it.
			ro.Failed, ro.Phase = ro.Phase, PhaseRollingBack
			// Fence the rollback with this claim's epoch: the step may
			// have blocked while a new leader took the rollout over and
			// finished it. Recording the failure against the record this
			// controller holds succeeds only if no one claimed it since,
			// and after it any new claim loads a record that says the
			// rollout is failing; a superseded controller stops here,
			// before undoing what the new owner made active.
			if err := c.leader(); err != nil {
				return slots, errors.Join(fmt.Errorf("%w: %w", ErrBusy, stepErr), err)
			}
			fenced, err := c.write(ctx, slots, raw)
			if err != nil {
				return slots, errors.Join(stepErr, err)
			}
			return c.rollBack(ctx, slots, fenced, stepErr)
		}
		ro.Phase = next
		if next == PhaseDone {
			if slots.Releases == nil {
				slots.Releases = map[Slot]serviceplane.Release{}
			}
			slots.Releases[ro.To] = ro.Target
			slots.Active = ro.To
		}
		var err error
		if raw, err = c.write(ctx, slots, raw); err != nil {
			return slots, err
		}
	}
	return slots, nil
}

// rollBack runs the strategy's rollback of a rolling_back rollout, whose
// record raw holds, and writes it rolled_back, or failed when the rollback
// failed too. It answers ErrRolledBack or ErrRollback wrapping stepErr.
func (c *Controller) rollBack(ctx context.Context, slots *Slots, raw []byte, stepErr error) (*Slots, error) {
	ro := slots.Rollout
	sentinel := ErrRolledBack
	if rbErr := c.retry(ctx, func() error { return c.Strategy.Rollback(ctx, ro) }); rbErr != nil {
		sentinel = ErrRollback
		ro.Phase = PhaseFailed
		ro.Reason += "; rollback: " + rbErr.Error()
	} else {
		ro.Phase = PhaseRolledBack
	}
	if _, err := c.write(ctx, slots, raw); err != nil {
		return slots, errors.Join(fmt.Errorf("%w: %w", sentinel, stepErr), err)
	}
	return slots, fmt.Errorf("%w: %w", sentinel, stepErr)
}

// claimHeld reports whether err refuses a step only because another claim
// still holds the service.
func claimHeld(err error) bool {
	var te *serviceplane.TransitionError
	return errors.As(err, &te) && te.State == serviceplane.StateTransitioning
}

// retry runs op, and runs it again after RetryWait while it is refused
// because another claim holds the service, until RetryFor has passed. It
// stops when ctx ends or this controller stops leading, and answers op's
// last error.
func (c *Controller) retry(ctx context.Context, op func() error) error {
	wait, bound := c.RetryWait, c.RetryFor
	if wait <= 0 {
		wait = time.Second
	}
	if bound <= 0 {
		bound = serviceplane.DefaultStaleClaim
	}
	start := time.Now()
	err := op()
	for claimHeld(err) && time.Since(start) < bound {
		t := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			t.Stop()
			return ctx.Err()
		case <-t.C:
		}
		if lerr := c.leader(); lerr != nil {
			return lerr
		}
		err = op()
	}
	return err
}

func (c *Controller) load(ctx context.Context, tenant, service string) (*Slots, []byte, error) {
	if tenant == "" || service == "" || strings.Contains(tenant, "/") || strings.Contains(service, "/") {
		return nil, nil, fmt.Errorf("%w: a tenant and a service are required", ErrRelease)
	}
	raw, err := c.KV.Get(ctx, slotsKey(tenant, service))
	if err != nil && !qberrors.IsNotFound(err) {
		return nil, nil, fmt.Errorf("%w: %w", ErrStore, err)
	}
	if err != nil || raw == nil {
		return &Slots{Tenant: tenant, Service: service}, nil, nil
	}
	var slots Slots
	if err := json.Unmarshal(raw, &slots); err != nil {
		return nil, nil, fmt.Errorf("%w: slot record: %w", ErrStore, err)
	}
	return &slots, raw, nil
}

// generation answers the deployment generation of the service the
// strategy deploys to, and whether one is deployed; known is false when
// the strategy answers no generations.
func (c *Controller) generation(ctx context.Context, tenant, service string) (gen string, deployed, known bool, err error) {
	src, ok := c.Strategy.(interface{ Generations() Generations })
	if !ok || src.Generations() == nil {
		return "", false, false, nil
	}
	gen, deployed, err = src.Generations().Generation(ctx, tenant, service)
	if err != nil {
		return "", false, false, fmt.Errorf("%w: service %s/%s: %w", ErrStore, tenant, service, err)
	}
	return gen, deployed, true, nil
}

// write stores slots in place of held (nil: the record must be absent) and
// answers the bytes written. It writes as the record's manager, class
// controller owned by the service (ownerOf), and refuses with a
// *writerclass.RefusedError a held record another writer holds, or one
// that holds none.
func (c *Controller) write(ctx context.Context, slots *Slots, held []byte) ([]byte, error) {
	writer, op, heldBy := ownerOf(slots.Service), writerclass.OpCreate, writerclass.Record{}
	if held != nil {
		var err error
		if heldBy, err = writerOf(held); err != nil {
			return nil, fmt.Errorf("%w: slot record %s/%s: %w", ErrStore, slots.Tenant, slots.Service, err)
		}
		op = writerclass.OpUpdate
	}
	if err := checkOwner(heldBy, writer, op, slots.Tenant, slots.Service); err != nil {
		return nil, err
	}
	slots.Writer = writer
	next, err := json.Marshal(slots)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrStore, err)
	}
	key := slotsKey(slots.Tenant, slots.Service)
	var ok bool
	if held == nil {
		ok, err = c.Guard.Create(ctx, key, next)
	} else {
		ok, err = c.Guard.Swap(ctx, key, held, next)
	}
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrStore, err)
	}
	if !ok {
		return nil, fmt.Errorf("%w: %s/%s changed under this controller", ErrBusy, slots.Tenant, slots.Service)
	}
	return next, nil
}

// slotsKind is the kind a refused write to a slot record names.
const slotsKind = "rollout-slots"

// writerOf decodes the writer record a stored slot record holds.
func writerOf(raw []byte) (writerclass.Record, error) {
	var rec struct {
		Writer writerclass.Record `json:"writer"`
	}
	if err := json.Unmarshal(raw, &rec); err != nil {
		return writerclass.Record{}, err
	}
	return rec.Writer, nil
}

// checkOwner runs the one-manager check of op on the slot record of
// tenant's service, held by heldBy, for writer; a refusal names the record.
func checkOwner(heldBy, writer writerclass.Record, op writerclass.Op, tenant, service string) error {
	err := writerclass.Check(heldBy, writer, op)
	var refused *writerclass.RefusedError
	if errors.As(err, &refused) {
		refused.Kind, refused.Name = slotsKind, tenant+"/"+service
	}
	return err
}

// deleteTries bounds DeleteOwned's compare-and-delete against a record a
// controller keeps rewriting.
const deleteTries = 5

// ReplaceInstance runs relaunch, which replaces the failed instance of
// tenant's service, while no rollout of the service runs: one in flight for
// the deployed generation, on this node or another, refuses it with ErrBusy,
// since the rollout moves the service to another instance. It runs on the
// node that holds the instance, leader or not: only that node can launch it.
func (c *Controller) ReplaceInstance(ctx context.Context, tenant, service string, relaunch func(context.Context) error) error {
	if err := c.check(); err != nil {
		return err
	}
	release, err := c.claim(tenant, service)
	if err != nil {
		return err
	}
	defer release()
	slots, _, err := c.load(ctx, tenant, service)
	if err != nil {
		return err
	}
	if ro := slots.Rollout; ro != nil && !ro.Phase.Terminal() {
		gen, deployed, known, err := c.generation(ctx, tenant, service)
		if err != nil {
			return err
		}
		// A rollout of an earlier deployment is retired when it is resumed.
		if !known || (deployed && ro.Generation == gen) {
			return fmt.Errorf("%w: a rollout of %s/%s is in flight", ErrBusy, tenant, service)
		}
	}
	return relaunch(ctx)
}

// DeleteOwned deletes the slot record tenant's service owns, as deleting
// the service does (Plane.Undeploy, through PlaneRoller); a service never
// rolled out has none. It deletes as the record's manager, class
// controller owned by the service, so a record another writer holds, or one
// that holds none, is refused with a *writerclass.RefusedError and kept.
// The delete is compare-and-delete against the record read: a rollout
// still writing makes it read again, and its next write then fails
// (ErrBusy). It runs on any node, leader or not: the owner's deletion, not
// a rollout step, deletes it.
func (c *Controller) DeleteOwned(ctx context.Context, tenant, service string) error {
	if err := c.check(); err != nil {
		return err
	}
	for range deleteTries {
		_, raw, err := c.load(ctx, tenant, service)
		if err != nil {
			return err
		}
		if raw == nil {
			return nil
		}
		heldBy, err := writerOf(raw)
		if err != nil {
			return fmt.Errorf("%w: slot record %s/%s: %w", ErrStore, tenant, service, err)
		}
		if err := checkOwner(heldBy, ownerOf(service), writerclass.OpDelete, tenant, service); err != nil {
			return err
		}
		ok, err := c.Guard.Delete(ctx, slotsKey(tenant, service), raw)
		if err != nil {
			return fmt.Errorf("%w: delete slot record %s/%s: %w", ErrStore, tenant, service, err)
		}
		if ok {
			return nil
		}
	}
	return fmt.Errorf("%w: %s/%s kept changing under its delete", ErrBusy, tenant, service)
}
