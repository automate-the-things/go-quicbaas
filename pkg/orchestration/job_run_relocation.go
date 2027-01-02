// Copyright (c) 2025 Jeremy Hahn
// SPDX-License-Identifier: AGPL-3.0-only

package orchestration

import (
	"context"
	"errors"
)

// Audit events of a session placement moved.
const (
	AuditSessionRelocated        = "session:relocated"
	AuditSessionRelocationFailed = "session:relocation_failed"
)

// RespawnFunc closes the session a runner holds and spawns its replacement,
// ready for a turn. On a named host the spawn is pinned there strictly; an
// empty host leaves the choice to the job's workspace pin. It is called again
// after a failure, so it first releases whatever the last call left.
type RespawnFunc func(ctx context.Context, host string) error

// RelocateSession carries out the move placement ordered for a session the
// job holds, if there is one. The runner calls it BETWEEN TURNS, at a point
// where the session holds nothing a new one would lack: the conversation is
// not carried over.
//
// The session is closed and re-spawned on the ordered host. When that fails
// the job goes back to the host its workspace was on, and the order is
// reported failed. Only a job left with no session at all returns an error;
// an order that cannot be read or claimed leaves the session untouched.
func (r *JobRun) RelocateSession(ctx context.Context, sessionID string, respawn RespawnFunc) error {
	if r.relocations == nil || r.TenantID == "" || sessionID == "" {
		return nil
	}
	order, err := r.relocations.Take(ctx, r.TenantID, sessionID)
	if err != nil {
		r.Logger.Warnf("job run: session %s: relocation order not read: %s", sessionID, err.Error())
		return nil
	}
	if order == nil {
		return nil
	}

	// The pin would send the replacement back to the host it is leaving.
	origin := r.WorkspacePin()
	if err := r.replaceWorkspacePin(nil); err != nil {
		r.settleRelocation(ctx, order, err)
		return nil
	}
	moveErr := respawn(ctx, order.Move.ToHost)
	if moveErr == nil {
		r.settleRelocation(ctx, order, nil)
		r.discardLeftWorkspace(ctx, origin)
		return nil
	}

	destination := r.WorkspacePin()
	backErr := r.replaceWorkspacePin(origin)
	if backErr == nil {
		backErr = respawn(ctx, "")
	}
	// Only now is a session that did start there closed.
	r.discardLeftWorkspace(ctx, destination)
	r.settleRelocation(ctx, order, moveErr)
	if backErr != nil {
		return errors.Join(backErr, moveErr)
	}
	return nil
}

// settleRelocation reports the order's outcome to the leader waiting on it
// and puts it on the job's trail. It outlives the job's own cancellation: an
// unsettled order holds the sweep.
func (r *JobRun) settleRelocation(ctx context.Context, order *RelocationOrder, moveErr error) {
	move := order.Move
	detail := "session " + move.WorkID + " from " + move.FromHost + " to " + move.ToHost + " by placement spec " + move.SpecName
	if moveErr != nil {
		r.Audit(AuditSessionRelocationFailed, detail+": "+moveErr.Error())
	} else {
		r.Audit(AuditSessionRelocated, detail)
	}
	settleCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), relocationWithdrawTimeout)
	defer cancel()
	if err := r.relocations.Settle(settleCtx, order, moveErr); err != nil {
		r.Logger.Warnf("job run: session %s: relocation outcome not reported: %s", move.WorkID, err.Error())
	}
}

// discardLeftWorkspace removes the workspace a move left behind. No record
// pins it any more, so nothing else would; a failure is logged and does not
// undo the move.
func (r *JobRun) discardLeftWorkspace(ctx context.Context, left *WorkspacePlacement) {
	discarder, ok := r.Agents.(WorkspaceDiscarder)
	if !ok || left == nil || r.Config == nil {
		return
	}
	discardCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), remoteWorkspaceRemovalTimeout)
	defer cancel()
	if err := discarder.DiscardWorkspace(discardCtx, &SessionWorkspace{
		TenantID: r.TenantID, ProjectID: r.Config.ProjectID, Key: left.Key, Pin: left,
	}); err != nil {
		r.Logger.Warnf("job run: job %s: workspace left by a relocation not removed: %s", r.JobID, err.Error())
	}
}

// replaceWorkspacePin makes next the job's workspace pin, nil for none, and
// is as strict as recordWorkspace: a pin the store refused is put back.
func (r *JobRun) replaceWorkspacePin(next *WorkspacePlacement) error {
	r.fanoutMu.Lock()
	previous := r.workspacePin.Swap(next)
	published := r.republishWorkspacePin()
	r.fanoutMu.Unlock()
	if published == nil {
		return nil
	}
	persisted := *published
	switch {
	case r.storeFn != nil:
		if err := r.storeFn(&persisted); err != nil {
			r.fanoutMu.Lock()
			r.workspacePin.Store(previous)
			r.republishWorkspacePin()
			r.fanoutMu.Unlock()
			key := ""
			if next != nil {
				key = next.Key
			} else if previous != nil {
				key = previous.Key
			}
			return &WorkspacePinPersistError{JobID: r.JobID, Key: key, Cause: err}
		}
	case r.persistFn != nil:
		r.persistFn(&persisted)
	}
	return nil
}
