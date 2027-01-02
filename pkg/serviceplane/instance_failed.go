// Copyright (c) 2026 Jeremy Hahn
// SPDX-License-Identifier: AGPL-3.0-only

package serviceplane

import (
	"context"
	"errors"
	"fmt"
	"strings"
)

// ErrSandboxLost marks a container that cannot be restarted in place because
// its instance's sandbox is gone: the instance is replaced instead.
var ErrSandboxLost = errors.New("serviceplane: the instance's sandbox is gone")

// unreadyUnregistered is why a restarted instance without a probe that gates
// its name is not registered: the registry refused it. The next recovery pass
// registers it.
const unreadyUnregistered = "waiting for the registry to take its name"

// exitGone is the exit code of a container that is gone, which answers none:
// it counts as a failure.
const exitGone = -1

// ContainerRestarter is the Launcher capability that carries out a restart
// policy. A plane whose launcher lacks it halts a failed instance, whatever
// its policy.
type ContainerRestarter interface {
	// ContainerExit answers, without waiting, whether the named container of
	// svc's instance has exited and its code. A container that is gone
	// answers an error that wraps ErrInstanceGone.
	ContainerExit(ctx context.Context, svc *Service, container string) (ExitStatus, error)
	// RestartContainer replaces the named container in the sandbox of svc's
	// instance, which keeps its identity, its other containers and its
	// endpoint. It records on svc what the container resolved. An instance
	// whose sandbox is gone answers an error that wraps ErrSandboxLost.
	RestartContainer(ctx context.Context, svc *Service, container string) error
}

// InstanceReplacer is the Roller capability that replaces a failed instance:
// relaunch runs while no rollout of the service does. Without it the plane
// runs relaunch itself.
type InstanceReplacer interface {
	ReplaceInstance(ctx context.Context, tenant, service string, relaunch func(context.Context) error) error
}

// InstanceFailed reports that container of the instance in ctx's slot
// (WithSlot) exited, or failed its startup or liveness probe, and why. The
// service's name is withdrawn first; the manifest's RestartPolicy then
// decides. RestartAlways restarts the container in its sandbox, and
// RestartOnFailure does unless it exited with code zero; an instance whose
// sandbox is lost is replaced. Each is counted in Service.Restarts.
// Otherwise the instance is halted with the reason.
//
// The report takes the service's claim: one that meets a verb in flight is
// refused with ErrTransition or ErrConflict, and the caller reports again. A
// restart that fails leaves the service running and out of the registry, for
// the next report or recovery pass to restart. A filled slot that does not
// serve is only recorded not ready, for its rollout to judge.
func (p *Plane) InstanceFailed(ctx context.Context, tenant, name, container, reason string) error {
	ctx = asPlatform(ctx)
	if reason == "" {
		reason = fmt.Sprintf("container %q failed", container)
	}
	cur, err := p.store.load(ctx, string(VerbRestart), tenant, name)
	if err != nil {
		return err
	}
	svc, slot := cur.svc, SlotOf(ctx)
	if slot != svc.Slot && svc.State != StateTransitioning {
		if _, filled := svc.Slots[slot]; filled {
			return p.recordSlotReady(ctx, cur, slot, false, reason)
		}
	}
	if svc.State != StateRunning || slot != svc.Slot {
		return p.fail(string(VerbRestart), svc, ErrTransition,
			fmt.Errorf("the report is for slot %q; the service is %s in slot %q", slot, svc.State, svc.Slot))
	}
	if !runsContainer(activeManifest(svc), container) {
		return p.fail(string(VerbRestart), svc, ErrInvalidManifest, fmt.Errorf("the service runs no container %q", container))
	}
	// The exit is read before the claim, and the claim is a swap of the
	// record loaded above: an instance replaced in between is not judged by
	// it. A probe fails on a container that has exited, so its code is what
	// tells a clean exit from a failure.
	status, err := p.containerExit(ctx, svc, container)
	if err != nil {
		return p.fail(string(VerbRestart), svc, ErrLaunch, err)
	}
	_, err = p.followRestartPolicy(ctx, cur, container, reason, status)
	return err
}

// runsContainer reports whether m runs the named container beside its
// others: an init container has ended before the instance runs.
func runsContainer(m *Manifest, container string) bool {
	for i := range m.Containers {
		if c := &m.Containers[i]; c.Name == container {
			return c.RoleOrMain() != RoleInit
		}
	}
	return false
}

// activeInstance is svc as the launcher is given it: with the manifest its
// active instance runs.
func activeInstance(svc *Service) *Service {
	inst := *svc
	inst.Manifest = *activeManifest(svc)
	return &inst
}

// containerExit answers how the named container stands. One that is gone has
// exited with exitGone; a launcher that cannot tell answers a container that
// has not exited.
func (p *Plane) containerExit(ctx context.Context, svc *Service, container string) (ExitStatus, error) {
	r, ok := p.launcher.(ContainerRestarter)
	if !ok {
		return ExitStatus{}, nil
	}
	status, err := r.ContainerExit(ctx, activeInstance(svc), container)
	if errors.Is(err, ErrInstanceGone) {
		return ExitStatus{Exited: true, Code: exitGone}, nil
	}
	return status, err
}

// awaitsRestart is how the Unready of a service whose restart of container
// failed begins. The policy has judged that failure: the code the container
// exits with when the restart stops it does not.
func awaitsRestart(container string) string {
	return fmt.Sprintf("container %q awaits its restart: ", container)
}

// followRestartPolicy claims the running service cur, withdraws its name and
// restarts, replaces or halts its instance as its policy says of a container
// that failed for reason and stands as status.
func (p *Plane) followRestartPolicy(ctx context.Context, cur *stored, container, reason string, status ExitStatus) (*Service, error) {
	const op = string(VerbRestart)
	judged := strings.HasPrefix(cur.svc.Unready, awaitsRestart(container))
	claimed := *cur.svc
	claimed.State, claimed.Verb, claimed.UpdatedAt = StateTransitioning, VerbRestart, p.now()
	// The claim owns the record now: a renewal in flight loses its own.
	claimed.RenewClaim = nil
	cur, err := p.store.swap(ctx, op, cur, &claimed)
	if err != nil {
		return nil, err
	}
	if cur, err = p.withdrawName(ctx, cur, reason); err != nil {
		return nil, err
	}

	restarter, restarts := p.launcher.(ContainerRestarter)
	if restarts {
		switch activeManifest(cur.svc).restartPolicyOrDefault() {
		case RestartNever:
			restarts = false
		case RestartOnFailure:
			restarts = judged || !status.Exited || status.Code != 0
		}
	}
	if restarts {
		if err := launchable(cur.svc); err != nil {
			restarts, reason = false, reason+": "+err.Error()
		}
	}
	if !restarts {
		return p.haltFailed(ctx, cur, reason)
	}
	return p.restartFailed(ctx, cur, restarter, container)
}

// withdrawName revokes the name of the claimed service cur and records that
// it holds none. A name the registry keeps is left on the record, which runs
// again, so that the next report revokes it.
func (p *Plane) withdrawName(ctx context.Context, cur *stored, reason string) (*stored, error) {
	const op = string(VerbRestart)
	if g, ref := p.grants[GrantName], cur.svc.Grants[GrantName]; g != nil && ref != "" {
		m := activeManifest(cur.svc)
		err := p.held(ctx, op, &cur, func(c context.Context) error { return g.Revoke(c, m, ref) })
		if lostClaim(err) {
			return nil, err
		}
		if err != nil {
			next := *cur.svc
			return nil, p.leaveRunning(ctx, cur, &next, ErrGrant, fmt.Errorf("revoke %s: %w", GrantName, err))
		}
	}
	next := *cur.svc
	next.Grants = withName(next.Grants, "")
	next.Unready = reason
	sctx, cancel := settleCtx(ctx)
	defer cancel()
	return p.store.swap(sctx, op, cur, &next)
}

// leaveRunning settles the claimed service cur as next, running, and answers
// cause under sentinel: the next report or recovery pass tries again.
func (p *Plane) leaveRunning(ctx context.Context, cur *stored, next *Service, sentinel, cause error) error {
	next.State, next.Verb, next.UpdatedAt = StateRunning, "", p.now()
	sctx, cancel := settleCtx(ctx)
	defer cancel()
	if _, err := p.store.swap(sctx, string(VerbRestart), cur, next); err != nil {
		cause = errors.Join(cause, err)
	}
	return p.fail(string(VerbRestart), next, sentinel, cause)
}

// haltFailed halts what remains of the claimed service's instance and marks
// it halted with reason.
func (p *Plane) haltFailed(ctx context.Context, cur *stored, reason string) (*Service, error) {
	const op = string(VerbRestart)
	inst := activeInstance(cur.svc)
	err := p.held(ctx, op, &cur, func(c context.Context) error { return p.launcher.Halt(c, inst) })
	if lostClaim(err) {
		return nil, err
	}
	next := *cur.svc
	if err != nil {
		return nil, p.leaveRunning(ctx, cur, &next, ErrLaunch, fmt.Errorf("halt the failed instance: %w", err))
	}
	next.State, next.Verb, next.Reason, next.Unready, next.UpdatedAt = StateHalted, "", reason, "", p.now()
	sctx, cancel := settleCtx(ctx)
	defer cancel()
	st, err := p.store.swap(sctx, op, cur, &next)
	if err != nil {
		return nil, err
	}
	return st.svc, nil
}

// restartFailed restarts container in the claimed service's sandbox, or
// replaces the instance when that is lost, and registers the name again as a
// launch does.
func (p *Plane) restartFailed(ctx context.Context, cur *stored, restarter ContainerRestarter, container string) (*Service, error) {
	const op = string(VerbRestart)
	next := activeInstance(cur.svc)
	next.Restarts++
	err := p.held(ctx, op, &cur, func(c context.Context) error {
		if err := p.isolationEnforced(&next.Manifest); err != nil {
			return err
		}
		return restarter.RestartContainer(c, next, container)
	})
	if errors.Is(err, ErrSandboxLost) && !lostClaim(err) {
		err = p.held(ctx, op, &cur, func(c context.Context) error { return p.replaceInstance(c, next) })
	}
	if lostClaim(err) {
		return nil, err
	}
	if err != nil {
		next.Unready = awaitsRestart(container) + err.Error()
		return nil, p.leaveRunning(ctx, cur, next, ErrLaunch, err)
	}
	if err := p.publish(ctx, VerbRestart, &cur, next); err != nil {
		if lostClaim(err) {
			return nil, err
		}
		next.Grants, next.Unready = withName(next.Grants, ""), unreadyUnregistered
		return nil, p.leaveRunning(ctx, cur, next, ErrGrant, err)
	}
	next.State, next.Verb, next.Reason, next.UpdatedAt = StateRunning, "", "", p.now()
	sctx, cancel := settleCtx(ctx)
	defer cancel()
	st, err := p.store.swap(sctx, op, cur, next)
	if err != nil {
		return nil, err
	}
	return st.svc, nil
}

// replaceInstance halts what remains of svc's instance and launches it
// again, through the roller when it replaces instances.
func (p *Plane) replaceInstance(ctx context.Context, svc *Service) error {
	relaunch := func(c context.Context) error {
		if err := p.launcher.Halt(c, svc); err != nil {
			return fmt.Errorf("halt the remains of the instance: %w", err)
		}
		return p.launchEnforced(c, svc)
	}
	if r, ok := p.roller.(InstanceReplacer); ok {
		return r.ReplaceInstance(ctx, svc.Tenant, svc.Name, relaunch)
	}
	return relaunch(ctx)
}

// recoverExited applies the restart policy to each container of the running
// service seen that has exited or is gone, and answers the record as the
// last one left it; nil when none has.
func (p *Plane) recoverExited(ctx context.Context, seen *Service) (*Service, error) {
	ctx = asPlatform(ctx)
	var out *Service
	for _, c := range activeManifest(seen).Containers {
		if c.RoleOrMain() == RoleInit {
			continue
		}
		cur, err := p.store.load(ctx, string(VerbRestart), seen.Tenant, seen.Name)
		if err != nil {
			return out, err
		}
		if cur.svc.State != StateRunning || cur.svc.Slot != seen.Slot || !cur.svc.UpdatedAt.Equal(seen.UpdatedAt) {
			return out, ErrConflict
		}
		status, err := p.containerExit(ctx, cur.svc, c.Name)
		if err != nil {
			return out, fmt.Errorf("check container %q of %s/%s: %w", c.Name, seen.Tenant, seen.Name, err)
		}
		if !status.Exited {
			continue
		}
		reason := fmt.Sprintf("container %q exited with code %d", c.Name, status.Code)
		if status.Code == exitGone {
			reason = fmt.Sprintf("container %q is gone from its node", c.Name)
		}
		got, err := p.followRestartPolicy(ctx, cur, c.Name, reason, status)
		if err != nil {
			return out, err
		}
		if out, seen = got, got; got.State != StateRunning {
			break
		}
	}
	return out, nil
}
