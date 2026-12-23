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

// A PROJECT IN USE is one a layer above the engine still holds, such as an
// SDLC binding: deleting it would pull the project out from under that
// layer, so DeleteProject refuses it (go-quicbaas#891). The engine knows no
// such layer. It asks one ProjectInUseChecker, which may also seal the
// project (ProjectInUseSealer) and fence the delete (ProjectDeleteFence);
// the SDLC store implements all three (engine-profiles R2).

// ProjectInUseChecker reports whether a project is in use, so DeleteProject
// refuses it. An error means it cannot tell, and the delete is refused: an
// unreadable store does not prove the project is free.
type ProjectInUseChecker interface {
	ProjectInUse(ctx context.Context, tenantID, projectID string) (bool, error)
}

// ProjectInUseSealer is a checker's seal of a project that is not in use, so
// a use pending from before the delete cannot apply. It reports true, with
// nothing written, when the project is in use.
type ProjectInUseSealer interface {
	SealProjectInUse(ctx context.Context, tenantID, projectID string) (bool, error)
}

// ProjectDeleteFence is the delete's half of the fence that closes the window
// between its in-use check and the delete (go-quicbaas#1303). A checker
// implements it beside the check; a checker without it gets the unfenced
// check.
//
// FenceProjectDelete refuses with *ProjectDeleteInProgressError while
// another delete holds a live fence, and reports a project already deleted
// under the fence with an error matching orchestration.ErrProjectNotFound.
// A fence lives ProjectDeleteFenceTTL after it was placed or last renewed.
type ProjectDeleteFence interface {
	FenceProjectDelete(ctx context.Context, tenantID, projectID string) (string, error)
	ClearProjectDeleteFence(ctx context.Context, tenantID, projectID, token string) error
	MarkProjectDeleted(ctx context.Context, tenantID, projectID, token string) error
	RenewProjectDeleteFence(ctx context.Context, tenantID, projectID, token string) error
	PendProjectDelete(ctx context.Context, tenantID, projectID, token string) error
	ReleaseProjectDeleteFence(ctx context.Context, tenantID, projectID, token string) error
}

// ProjectDeleteInProgressError refuses a project delete while another delete
// of the same project holds a live fence. Every transport answers it as a
// conflict: the caller retries once the other delete settles.
type ProjectDeleteInProgressError = orchestration.ProjectDeleteInProgressError

// ProjectDeleteFenceTTL is how long a delete fence holds after it was placed
// or last renewed.
const ProjectDeleteFenceTTL = orchestration.ProjectDeleteFenceTTL

// deleteFenceRenewEvery is how often a delete in flight renews its fence.
const deleteFenceRenewEvery = ProjectDeleteFenceTTL / 3

// SetInUseChecker wires the checker DeleteProject consults. The server wires
// it on every node whose qrdb node has a tenant store resolver, whether or
// not the layer that uses projects runs there, because its records persist
// in the tenant keyspace either way. Without a checker no project is in use,
// and a delete proceeds.
func (s *projectServiceImpl) SetInUseChecker(checker ProjectInUseChecker) {
	s.inUse = checker
}

// refuseInUse returns a *ProjectBoundError when the project is in use, and a
// *ProjectBindingCheckError when the checker cannot tell.
func (s *projectServiceImpl) refuseInUse(ctx context.Context, tenantID, projectID string) error {
	if s.inUse == nil {
		return nil
	}
	inUse, err := s.inUse.ProjectInUse(ctx, tenantID, projectID)
	if err != nil {
		return &ProjectBindingCheckError{TenantID: tenantID, ProjectID: projectID, Cause: err}
	}
	if inUse {
		return &ProjectBoundError{TenantID: tenantID, ProjectID: projectID}
	}
	return nil
}

// sealInUse seals projectID under the delete fence: a project found in use
// refuses the delete with *ProjectBoundError, and a seal that fails refuses
// it as an unreadable checker does.
func (s *projectServiceImpl) sealInUse(ctx context.Context, tenantID, projectID string) error {
	sealer, ok := s.inUse.(ProjectInUseSealer)
	if !ok || sealer == nil {
		return nil
	}
	inUse, err := sealer.SealProjectInUse(ctx, tenantID, projectID)
	if err != nil {
		return &ProjectBindingCheckError{TenantID: tenantID, ProjectID: projectID, Cause: err}
	}
	if inUse {
		return &ProjectBoundError{TenantID: tenantID, ProjectID: projectID}
	}
	return nil
}
