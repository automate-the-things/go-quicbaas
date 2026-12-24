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

package service

import (
	"context"

	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
)

// ProjectInUseChecker reports whether an engine profile still uses a project
// (engine-profiles R2). DeleteProject refuses a project in use with
// *ProjectBoundError. The SDLC's binding store is the first implementation:
// a bound project is in use.
//
// ProjectInUse answers (false, nil) only when the project is known not to be
// in use; a store that cannot answer returns its error, and the delete is
// refused, because an unreadable store does not prove the project unused.
type ProjectInUseChecker interface {
	ProjectInUse(ctx context.Context, tenantID, projectID string) (bool, error)
}

// ProjectInUseSealer is the checker's seal of a project's empty use slot,
// taken under the delete fence, so a use pending from before the fence cannot
// apply. It reports whether the slot was found in use. A checker without it
// gets the unsealed check.
type ProjectInUseSealer interface {
	SealProjectInUse(ctx context.Context, tenantID, projectID string) (bool, error)
}

// ProjectDeleteFence is the delete's half of the fence that closes the window
// between its in-use check and the delete (go-quicbaas#1303). A checker that
// implements it beside its records gets the fenced delete; one without it
// gets the unfenced check.
//
// FenceProjectDelete refuses with *ProjectDeleteInProgressError while another
// delete holds a live fence, and with an error matching
// orchestration.ErrProjectNotFound when it finds the project's tombstone.
type ProjectDeleteFence interface {
	FenceProjectDelete(ctx context.Context, tenantID, projectID string) (string, error)
	ClearProjectDeleteFence(ctx context.Context, tenantID, projectID, token string) error
	MarkProjectDeleted(ctx context.Context, tenantID, projectID, token string) error
	RenewProjectDeleteFence(ctx context.Context, tenantID, projectID, token string) error
	PendProjectDelete(ctx context.Context, tenantID, projectID, token string) error
	ReleaseProjectDeleteFence(ctx context.Context, tenantID, projectID, token string) error
}

// ProjectDeleteInProgressError refuses a project delete or update while
// another delete of the same project is in flight.
type ProjectDeleteInProgressError = orchestration.ProjectDeleteInProgressError

// deleteFenceRenewEvery is how often a delete in flight renews its fence.
const deleteFenceRenewEvery = orchestration.ProjectDeleteFenceTTL / 3
