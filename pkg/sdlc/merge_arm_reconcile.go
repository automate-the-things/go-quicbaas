// Copyright (c) 2025 Jeremy Hahn
// Copyright (c) 2025 Automate The Things, LLC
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

package sdlc

import (
	"context"
	"errors"
	"strings"
	"sync"
)

// ArmedMerge records one ArmMerge: the pull request and the head it was
// armed on.
type ArmedMerge struct {
	Number int
	Head   string
}

// MergeArmingLocks serializes the disarm of one pull request with its
// re-arming. The webhook disarm holds a pull request's lock from reading
// its record to forgetting it, and the arm pass (#2364 S4) holds the same
// lock from ArmMerge to writing the record, so a disarm never cancels an
// arming made on a newer head while it was deciding. The zero value is
// ready to use; it serializes within one process.
type MergeArmingLocks struct {
	mu    sync.Mutex
	slots map[mergeArmingKey]*mergeArmingSlot
}

type mergeArmingKey struct {
	tenantID, projectID string
	number              int
}

type mergeArmingSlot struct {
	mu   sync.Mutex
	refs int
}

// Lock takes the pull request's lock and returns the function that
// releases it. Releasing twice is harmless.
func (l *MergeArmingLocks) Lock(tenantID, projectID string, number int) (unlock func()) {
	key := mergeArmingKey{tenantID: tenantID, projectID: projectID, number: number}
	l.mu.Lock()
	if l.slots == nil {
		l.slots = make(map[mergeArmingKey]*mergeArmingSlot)
	}
	slot := l.slots[key]
	if slot == nil {
		slot = &mergeArmingSlot{}
		l.slots[key] = slot
	}
	slot.refs++
	l.mu.Unlock()
	slot.mu.Lock()
	var once sync.Once
	return func() {
		once.Do(func() {
			slot.mu.Unlock()
			l.mu.Lock()
			slot.refs--
			if slot.refs == 0 {
				delete(l.slots, key)
			}
			l.mu.Unlock()
		})
	}
}

// MergeArmingState is the shared state the poll reconciles under: the
// factory's arming records and the per-pull-request locks the webhook
// disarm and the arm pass hold (WebhookIngestor.ArmingLocks).
type MergeArmingState struct {
	TenantID string
	Records  ArmedMergeRecords
	Locks    *MergeArmingLocks
}

// ReconcileMergeArming is the poll side of the disarm (plan #2364 S3): it
// needs no webhook, so a lost or late delivery, or a project with no
// webhook at all, still has every armed pull request whose head moved
// disarmed on the next poll. armed names the pull requests to visit; for
// each it takes the pull request's arming lock and RE-READS the current
// record from state.Records, so a snapshot taken before the arm pass
// re-armed a newer head never cancels that newer arming. It then reads the
// pull request:
//
//   - a head other than the armed one is disarmed, and the record dropped;
//   - a merged, closed or vanished pull request has nothing armed to undo,
//     and the record is dropped;
//   - the armed head, still open, stays armed and its record is kept.
//
// A pull request with no current record is skipped. A forge that cannot
// arm (ErrForgeUnsupported) or no longer has the pull request (ErrNotFound)
// counts as disarmed. A record whose read, disarm or forget fails is kept,
// so the next poll tries it again, and its error is joined into the result;
// the other records are still reconciled. Only the record version read
// under the lock is forgotten. still holds the current records that remain
// armed or unsettled, in input order, and disarmed the numbers disarmed by
// this pass.
func ReconcileMergeArming(ctx context.Context, forge ForgeBackend, binding *ProjectBinding, state MergeArmingState, armed []ArmedMerge) (still []ArmedMerge, disarmed []int, err error) {
	if forge == nil {
		return nil, nil, &InvalidInputError{Field: "forge", Message: "reconciling merge arming needs a forge"}
	}
	if binding == nil {
		return nil, nil, &InvalidInputError{Field: "binding", Message: "reconciling merge arming needs a project binding"}
	}
	if state.Records == nil || state.Locks == nil {
		return nil, nil, &InvalidInputError{Field: "state", Message: "reconciling merge arming needs the arming records and their locks"}
	}
	var errs []error
	for i, snapshot := range armed {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return append(still, armed[i:]...), disarmed, errors.Join(append(errs, ctxErr)...)
		}
		if snapshot.Number <= 0 || strings.TrimSpace(snapshot.Head) == "" {
			errs = append(errs, &InvalidInputError{Field: "armed", Message: "an armed merge names its pull request and the head it was armed on"})
			continue
		}
		record, kept, done, recErr := reconcileOneArming(ctx, forge, binding, state, snapshot)
		if recErr != nil {
			errs = append(errs, recErr)
		}
		if kept {
			still = append(still, record)
		}
		if done {
			disarmed = append(disarmed, record.Number)
		}
	}
	return still, disarmed, errors.Join(errs...)
}

// reconcileOneArming settles one pull request under its arming lock, on the
// record read under that lock. kept reports the record stays; done reports
// the forge was asked to disarm and it is now undone.
func reconcileOneArming(ctx context.Context, forge ForgeBackend, binding *ProjectBinding, state MergeArmingState, snapshot ArmedMerge) (record ArmedMerge, kept, done bool, err error) {
	unlock := state.Locks.Lock(state.TenantID, binding.ProjectID, snapshot.Number)
	defer unlock()
	record, ok, err := state.Records.ArmedMerge(ctx, state.TenantID, binding.ProjectID, snapshot.Number)
	if err != nil {
		return snapshot, true, false, backendError("ArmedMerge", err)
	}
	if !ok {
		return snapshot, false, false, nil
	}
	if record.Number != snapshot.Number || strings.TrimSpace(record.Head) == "" {
		return snapshot, true, false, &IncompleteResponseError{Op: "ArmedMerge", Missing: "the armed pull request and head"}
	}
	forget := func(disarmedNow bool) (ArmedMerge, bool, bool, error) {
		if forgetErr := state.Records.ForgetArmedMerge(ctx, state.TenantID, binding.ProjectID, record); forgetErr != nil {
			return record, true, false, backendError("ForgetArmedMerge", forgetErr)
		}
		return record, false, disarmedNow, nil
	}
	repo := binding.Repo()
	pull, readErr := forge.GetPullRequest(ctx, repo, record.Number)
	switch {
	case errors.Is(readErr, ErrNotFound):
		return forget(false)
	case readErr != nil:
		return record, true, false, readErr
	case pull == nil:
		return record, true, false, &IncompleteResponseError{Op: "GetPullRequest", Missing: "pull request"}
	case mergeLanded(pull) || strings.EqualFold(pull.State, "closed"):
		return forget(false)
	case pull.HeadSHA == record.Head:
		return record, true, false, nil
	}
	disarmErr := forge.DisarmMerge(ctx, repo, record.Number)
	if disarmErr != nil && !errors.Is(disarmErr, ErrForgeUnsupported) && !errors.Is(disarmErr, ErrNotFound) {
		return record, true, false, disarmErr
	}
	return forget(true)
}
