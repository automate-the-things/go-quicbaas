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

	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
)

// The Store is the engine's project-in-use checker (engine-profiles R2): the
// project service asks it, never the SDLC's binding types, whether a project
// may be deleted. A bound project is in use.

// ProjectInUse reports whether projectID has an SDLC binding. A binding store
// that cannot be read returns its error: it does not prove the project
// unbound.
func (s *Store) ProjectInUse(ctx context.Context, tenantID, projectID string) (bool, error) {
	_, err := s.GetBinding(ctx, tenantID, projectID)
	if err == nil {
		return true, nil
	}
	if errors.Is(err, ErrNotFound) {
		return false, nil
	}
	return false, err
}

// SealProjectInUse seals projectID's empty binding slot under the delete
// fence (SealBindingSlot), reporting whether the slot holds a binding.
func (s *Store) SealProjectInUse(ctx context.Context, tenantID, projectID string) (bool, error) {
	return s.SealBindingSlot(ctx, tenantID, projectID)
}

// deleteInProgressError is FenceProjectDelete's refusal while another delete
// holds a live fence: the engine's *orchestration.ProjectDeleteInProgressError,
// and an SDLC version conflict, so the caller retries once that delete settles.
type deleteInProgressError struct {
	orchestration.ProjectDeleteInProgressError
}

// Unwrap returns the engine's refusal and the SDLC version conflict.
func (e *deleteInProgressError) Unwrap() []error {
	return []error{&e.ProjectDeleteInProgressError, ErrVersionConflict}
}

// projectTombstoneError is FenceProjectDelete's report of the tombstone a
// completed delete left: an SDLC *NotFoundError for the project that also
// matches the engine's orchestration.ErrProjectNotFound.
type projectTombstoneError struct {
	NotFoundError
}

// Unwrap returns the SDLC not-found and the engine's project not-found.
func (e *projectTombstoneError) Unwrap() []error {
	return []error{&e.NotFoundError, orchestration.ErrProjectNotFound}
}
