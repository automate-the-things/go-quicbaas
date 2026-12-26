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
// project's ID. A project with no document is decided by the Go default,
// intake open; a document that is present but does not verify or evaluate
// refuses the work.
//
// Before intake had its own kind, its documents were stored under
// policy.KindAdmission at the same name. With no intake document, a document
// still stored there is verified and evaluated as an intake document
// (LegacyEvaluator), so an existing decision, open or closed, keeps deciding
// until the tenant puts the same spec as kind intake.
type Gate struct {
	Docs Documents
}

// intakeKinds are the kinds the gate reads, in order: the current one, then
// the one intake documents were stored under before it.
var intakeKinds = []policy.Kind{policy.KindIntake, policy.KindAdmission}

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
	req := Request{TenantID: tenantID, ProjectID: projectID, Project: project, Runner: runner, Task: task}
	for _, kind := range intakeKinds {
		decision, err := g.Docs.Evaluate(ctx, tenantID, kind, projectID, req)
		// Only policy.ErrNotFound (no document of this kind) goes on to the
		// next kind and then the Go default. Any other error, an unavailable
		// document service included, refuses.
		switch {
		case errors.Is(err, policy.ErrNotFound):
			continue
		case err != nil:
			return fmt.Errorf("intake policy for project %s: %s/%s: %w", projectID, kind, projectID, err)
		case !decision.Allow:
			return &RefusedError{TenantID: tenantID, ProjectID: projectID, Reason: decision.Reason}
		}
		return nil
	}
	return orchestration.AdmitIntake(project, runner, task)
}
