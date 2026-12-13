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

package admission

import (
	"context"
	"errors"
	"fmt"

	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
	"github.com/jeremyhahn/go-quicbaas/pkg/policy"
)

// Documents decides an input against a tenant's verified policy document.
// *documents.Service is the production one.
type Documents interface {
	Evaluate(ctx context.Context, tenant string, kind policy.Kind, name string, input any) (policy.Decision, error)
}

// Gate is the agent service's intake decision made through the policy
// engine. A project's intake document (policy.KindIntake) is named by the
// project's ID. A
// project with no document is decided by the Go default, intake open; a
// document that is present but does not verify or evaluate refuses the work.
//
// Before intake had its own kind, its documents were stored under
// policy.KindAdmission at the same name. When Stored is set and no intake
// document exists, a document still stored there refuses the work until it
// is re-signed as kind intake, so an existing closure never silently becomes
// an absent policy.
type Gate struct {
	Docs Documents
	// Stored reports whether a document is stored, verified or not.
	Stored Presence
}

// Presence reports whether a tenant's store holds a document of kind and
// name. The server's is policy.Present over the tenant store resolver.
type Presence interface {
	Present(ctx context.Context, tenant string, kind policy.Kind, name string) (bool, error)
}

var _ orchestration.IntakePolicy = Gate{}

// RefusedError is the gate's refusal. It unwraps to
// orchestration.ErrProjectParked, as the Go default's refusal does.
type RefusedError struct {
	TenantID  string
	ProjectID string
	Reason    string
}

func (e *RefusedError) Error() string {
	return fmt.Sprintf("admission policy refused intake for project %s: %s", e.ProjectID, e.Reason)
}

// Unwrap answers orchestration.ErrProjectParked.
func (e *RefusedError) Unwrap() error { return orchestration.ErrProjectParked }

// AdmitIntake decides whether project admits the work: a new task when task
// is set, otherwise a job of runner. nil admits.
func (g Gate) AdmitIntake(ctx context.Context, tenantID, projectID string, project *orchestration.Project, runner orchestration.JobRunner, task *orchestration.Task) error {
	if project != nil && project.ID != "" {
		projectID = project.ID
	}
	if g.Docs == nil || tenantID == "" || projectID == "" {
		return orchestration.AdmitIntake(project, runner, task)
	}
	decision, err := g.Docs.Evaluate(ctx, tenantID, policy.KindIntake, projectID, Request{
		TenantID: tenantID, ProjectID: projectID, Project: project, Runner: runner, Task: task,
	})
	// Only policy.ErrNotFound (no admission document) takes the Go default.
	// Any other error, an unavailable document service included, refuses.
	switch {
	case errors.Is(err, policy.ErrNotFound):
		if legacyErr := g.refuseLegacy(ctx, tenantID, projectID); legacyErr != nil {
			return legacyErr
		}
		return orchestration.AdmitIntake(project, runner, task)
	case err != nil:
		return fmt.Errorf("admission policy for project %s: %w", projectID, err)
	case !decision.Allow:
		return &RefusedError{TenantID: tenantID, ProjectID: projectID, Reason: decision.Reason}
	}
	return nil
}


// refuseLegacy refuses the work when the project's intake document is still
// stored under the admission kind it had before intake had its own, or when
// the store cannot say whether one is. nil means none is stored (or the gate
// has no Stored to ask).
func (g Gate) refuseLegacy(ctx context.Context, tenantID, projectID string) error {
	if g.Stored == nil {
		return nil
	}
	present, err := g.Stored.Present(ctx, tenantID, policy.KindAdmission, projectID)
	if err != nil {
		return fmt.Errorf("admission policy for project %s: %s/%s: %w", projectID, policy.KindAdmission, projectID, err)
	}
	if present {
		return &RefusedError{TenantID: tenantID, ProjectID: projectID, Reason: fmt.Sprintf(
			"an intake document is stored under the retired kind %s/%s; put it again as kind %s",
			policy.KindAdmission, projectID, policy.KindIntake)}
	}
	return nil
}
