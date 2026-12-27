package sdlc

import (
	"context"
	"time"

	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
)

// A DELETE FENCE closes the window between a project delete's binding check
// and the delete itself (go-quicbaas#1303).
//
// The check and the delete are separate writes in separate stores, so a bind
// that commits between them would leave a binding on a deleted project. The
// fence turns the pair into two "write mine, then read theirs" sequences on
// one tenant KV:
//
//	delete: write fence   -> read binding -> delete -> fence becomes tombstone
//	bind:   write binding -> read fence   -> withdraw if fenced
//
// If both reads missed the other's write, each read would precede the other
// side's write, which precedes its own read: a cycle. So at least one side
// sees the other. A delete that sees a binding refuses and clears its fence;
// a bind that sees a fence withdraws its binding and refuses. They can both
// refuse, and the caller retries; they can never both succeed.
//
// THE PROTOCOL'S RULES, each closing a race the plain fence left open:
//
//   - ONE DELETE AT A TIME. FenceProjectDelete refuses with
//     orchestration.ProjectDeleteInProgressError while a live (younger than DeleteFenceTTL) fence
//     is held; only an absent or stale fence is replaced. A second delete
//     replacing the first's fence would let the first's clear, or the
//     second's refusal, drop the fence the other still relies on.
//   - A DELETED PROJECT KEEPS A TOMBSTONE. On a successful delete the fence is
//     turned into a tombstone (MarkProjectDeleted) instead of being cleared,
//     so a bind whose fence read lands after the delete finished still sees
//     it and withdraws. ProjectDeleteFenced reports a tombstone whatever its
//     age, and ClearProjectDeleteFence never removes one. Project ids are
//     generated, never reused, so a tombstone is never in a live project's way.
//   - EVERY BIND READS THE FENCE, fresh bind or rebind, and withdraws only its
//     own write (Store.WithdrawBinding, keyed on the binding's WriteToken),
//     restoring the record it replaced.
//   - A LIVE DELETE RENEWS ITS FENCE. The holder renews it while it works
//     (RenewProjectDeleteFence) and confirms it before each destructive
//     step. A fence that went stale is never renewed, so a delete that lost
//     it, and may have let a bind through, stops.
//
// The fence lives beside the bindings, in the tenant's SDLC store, so both
// reads and writes go through the same linearizable KV on every node.

const (
	deleteFenceEntityType = "sdlc_delete_fence"
	deleteFenceEntityName = "project delete fence"
	deletedProjectEntity  = "project"

	// DeleteFenceTTL is how long a fence holds after it was last placed or
	// renewed. A live delete renews it well inside this; a delete that
	// crashes after fencing leaves its fence behind, and after this long a
	// bind no longer honours it and another delete may replace it, so a
	// project that survived a crashed delete can be bound or deleted again.
	// A stale fence is never renewed, so a delete that stalled past it stops.
	// A tombstone never goes stale.
	// It is the engine's orchestration.ProjectDeleteFenceTTL.
	DeleteFenceTTL = orchestration.ProjectDeleteFenceTTL

	// fenceWriteAttempts bounds the rounds a fence write retries after losing
	// the slot to another writer.
	fenceWriteAttempts = 8
)

// deleteFence is the record a delete in flight holds on its project, and,
// with Deleted set, the tombstone a completed delete leaves behind.
type deleteFence struct {
	ProjectID string `json:"project_id"`
	Token     string `json:"token"`
	// CreatedAt is when the holder last placed or renewed the fence.
	CreatedAt time.Time `json:"created_at"`
	Deleted   bool      `json:"deleted,omitempty"`
	// Unsettled is set before the record delete: whether that delete applied
	// cannot be told until it is settled. An unsettled fence never goes stale
	// and is only turned into a tombstone, or released by a delete that
	// settled the record.
	Unsettled bool `json:"unsettled,omitempty"`
}

// fenceHolds reports whether f keeps binds of projectID out at now: a
// tombstone or an unsettled fence always does, a live fence until
// DeleteFenceTTL has passed since it was placed or renewed.
func fenceHolds(f *deleteFence, projectID string, now time.Time) bool {
	return f != nil && f.ProjectID == projectID &&
		(f.Deleted || f.Unsettled || now.Sub(f.CreatedAt) < DeleteFenceTTL)
}

func deleteFenceKey(projectID string) string {
	return recordKey(deleteFenceEntityType, entityIDFor(projectID))
}

// FenceProjectDelete marks projectID as being deleted and returns the token
// that settles the mark. The caller checks for a binding only AFTER this
// returns; it then either turns the fence into a tombstone with
// MarkProjectDeleted (the project is gone) or removes it with
// ClearProjectDeleteFence (the delete was refused or failed).
//
// A live fence held by another delete refuses this one with
// *orchestration.ProjectDeleteInProgressError, whether or not it is unsettled; a stale fence (a
// crashed delete's) is replaced. A stale unsettled fence is taken over and
// stays unsettled: its delete may still apply, so only the new holder's
// settlement removes it. A tombstone means the project is already deleted, and is reported as
// a *NotFoundError that also matches orchestration.ErrProjectNotFound.
func (s *Store) FenceProjectDelete(ctx context.Context, tenantID, projectID string) (string, error) {
	if err := validateKeySegment("project_id", projectID); err != nil {
		return "", err
	}
	store, err := s.guardedKV(ctx, "FenceProjectDelete", tenantID)
	if err != nil {
		return "", err
	}
	token, err := newNonce()
	if err != nil {
		return "", backendError("FenceProjectDelete.token", err)
	}
	key := deleteFenceKey(projectID)
	for attempt := 0; attempt < fenceWriteAttempts; attempt++ {
		held, raw, err := loadRecord[deleteFence](ctx, "FenceProjectDelete", store, key)
		if err != nil {
			return "", err
		}
		now := s.now()
		if held != nil && held.ProjectID == projectID {
			if held.Deleted {
				return "", &projectTombstoneError{NotFoundError{Entity: deletedProjectEntity, TenantID: tenantID, ID: projectID}}
			}
			if now.Sub(held.CreatedAt) < DeleteFenceTTL {
				return "", &deleteInProgressError{orchestration.ProjectDeleteInProgressError{TenantID: tenantID, ProjectID: projectID}}
			}
		}
		fence := &deleteFence{
			ProjectID: projectID,
			Token:     token,
			CreatedAt: now,
			Unsettled: held != nil && held.ProjectID == projectID && held.Unsettled,
		}
		applied, err := storeRecord(ctx, "FenceProjectDelete", store, key, raw, fence)
		if err != nil {
			return "", err
		}
		if applied {
			return token, nil
		}
		if err := ctx.Err(); err != nil {
			return "", backendError("FenceProjectDelete", err)
		}
	}
	return "", &VersionConflictError{Entity: deleteFenceEntityName, TenantID: tenantID, ID: projectID}
}

// MarkProjectDeleted turns the fence token placed into a tombstone: the
// project is deleted, and every later fence read reports it. Only the
// caller's own fence is turned (a compare-and-swap on the exact record read);
// a fence that is absent or carries another token is refused with
// *VersionConflictError and nothing is written. Marking an already-marked
// tombstone of the same token is a no-op.
func (s *Store) MarkProjectDeleted(ctx context.Context, tenantID, projectID, token string) error {
	if err := validateKeySegment("project_id", projectID); err != nil {
		return err
	}
	store, err := s.guardedKV(ctx, "MarkProjectDeleted", tenantID)
	if err != nil {
		return err
	}
	key := deleteFenceKey(projectID)
	conflict := &VersionConflictError{Entity: deleteFenceEntityName, TenantID: tenantID, ID: projectID}
	for attempt := 0; attempt < fenceWriteAttempts; attempt++ {
		held, raw, err := loadRecord[deleteFence](ctx, "MarkProjectDeleted", store, key)
		if err != nil {
			return err
		}
		if held == nil || held.ProjectID != projectID || held.Token != token {
			return conflict
		}
		if held.Deleted {
			return nil
		}
		tombstone := *held
		tombstone.Deleted = true
		applied, err := storeRecord(ctx, "MarkProjectDeleted", store, key, raw, &tombstone)
		if err != nil {
			return err
		}
		if applied {
			return nil
		}
		if err := ctx.Err(); err != nil {
			return backendError("MarkProjectDeleted", err)
		}
	}
	return conflict
}

// RenewProjectDeleteFence restamps the fence token holds on projectID, so a
// delete that is still working keeps it live. It refuses with
// *VersionConflictError when the fence is not this delete's any more: absent,
// held under another token, a tombstone, or stale. A stale fence is never
// renewed, so one successful renew proves the fence stayed live from its
// placement until now.
func (s *Store) RenewProjectDeleteFence(ctx context.Context, tenantID, projectID, token string) error {
	return s.restampDeleteFence(ctx, "RenewProjectDeleteFence", tenantID, projectID, token, false)
}

// PendProjectDelete renews the fence token holds on projectID and marks it
// unsettled, right before the record delete: from then on the fence never
// goes stale, so a delete whose outcome is lost keeps binds out until a
// tombstone or a settled release removes it. It refuses as
// RenewProjectDeleteFence does.
func (s *Store) PendProjectDelete(ctx context.Context, tenantID, projectID, token string) error {
	return s.restampDeleteFence(ctx, "PendProjectDelete", tenantID, projectID, token, true)
}

// restampDeleteFence is RenewProjectDeleteFence, and with unsettle set also
// marks the fence unsettled.
func (s *Store) restampDeleteFence(ctx context.Context, op, tenantID, projectID, token string, unsettle bool) error {
	if err := validateKeySegment("project_id", projectID); err != nil {
		return err
	}
	store, err := s.guardedKV(ctx, op, tenantID)
	if err != nil {
		return err
	}
	key := deleteFenceKey(projectID)
	conflict := &VersionConflictError{Entity: deleteFenceEntityName, TenantID: tenantID, ID: projectID}
	for attempt := 0; attempt < fenceWriteAttempts; attempt++ {
		held, raw, err := loadRecord[deleteFence](ctx, op, store, key)
		if err != nil {
			return err
		}
		now := s.now()
		if held == nil || held.ProjectID != projectID || held.Token != token || held.Deleted ||
			now.Sub(held.CreatedAt) >= DeleteFenceTTL {
			return conflict
		}
		renewed := *held
		renewed.CreatedAt = now
		if unsettle {
			renewed.Unsettled = true
		}
		applied, err := storeRecord(ctx, op, store, key, raw, &renewed)
		if err != nil {
			return err
		}
		if applied {
			return nil
		}
		if err := ctx.Err(); err != nil {
			return backendError(op, err)
		}
	}
	return conflict
}

// ClearProjectDeleteFence removes the fence token placed. A fence another
// delete has since placed is left alone, a tombstone is never removed, an
// unsettled fence is never cleared (ReleaseProjectDeleteFence removes it once
// its delete is settled), and an absent fence is not an error.
func (s *Store) ClearProjectDeleteFence(ctx context.Context, tenantID, projectID, token string) error {
	if err := validateKeySegment("project_id", projectID); err != nil {
		return err
	}
	store, err := s.guardedKV(ctx, "ClearProjectDeleteFence", tenantID)
	if err != nil {
		return err
	}
	_, _, err = removeRecord(ctx, "ClearProjectDeleteFence", store, deleteFenceKey(projectID), func(f *deleteFence) bool {
		return f.ProjectID == projectID && f.Token == token && !f.Deleted && !f.Unsettled
	})
	return err
}

// ReleaseProjectDeleteFence removes the fence token placed even when it is
// unsettled, for a delete whose record was settled in place (the pending
// record delete can no longer apply). A fence another delete has since placed
// is left alone, a tombstone is never removed, and an absent fence is not an
// error.
func (s *Store) ReleaseProjectDeleteFence(ctx context.Context, tenantID, projectID, token string) error {
	if err := validateKeySegment("project_id", projectID); err != nil {
		return err
	}
	store, err := s.guardedKV(ctx, "ReleaseProjectDeleteFence", tenantID)
	if err != nil {
		return err
	}
	_, _, err = removeRecord(ctx, "ReleaseProjectDeleteFence", store, deleteFenceKey(projectID), func(f *deleteFence) bool {
		return f.ProjectID == projectID && f.Token == token && !f.Deleted
	})
	return err
}

// ProjectDeleteFenced reports whether projectID is being or has been deleted:
// a tombstone or an unsettled fence is held, whatever its age, or a fence
// younger than DeleteFenceTTL is.
func (s *Store) ProjectDeleteFenced(ctx context.Context, tenantID, projectID string) (bool, error) {
	if err := validateKeySegment("project_id", projectID); err != nil {
		return false, err
	}
	store, err := s.tenantKV(ctx, "ProjectDeleteFenced", tenantID)
	if err != nil {
		return false, err
	}
	fence, _, err := loadRecord[deleteFence](ctx, "ProjectDeleteFenced", store, deleteFenceKey(projectID))
	if err != nil {
		return false, err
	}
	return fenceHolds(fence, projectID, s.now()), nil
}
