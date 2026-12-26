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

package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/jeremyhahn/go-quicbaas/pkg/scheduler"
	"github.com/jeremyhahn/go-quicbaas/pkg/serviceplane"
)

// ServiceJobHandlerName is the handler that runs a deployed service job.
const ServiceJobHandlerName = serviceplane.ServiceJobHandler

// JobRunner runs a tenant's deployed job once, to its conclusion;
// *serviceplane.Plane is one. A failed run is answered together with its
// error.
type JobRunner interface {
	RunJob(ctx context.Context, tenant, name string) (*serviceplane.JobRun, error)
}

// ServiceJobError is a service-job run that did not succeed. Its message is
// what the scheduler's run history keeps of the run, so it carries the
// unit's result: the run, its counts and each failed instance's exit code.
type ServiceJobError struct {
	Tenant string
	Job    string
	// Run is the concluded run, nil when none was opened.
	Run   *serviceplane.JobRun
	Cause error
}

// Error implements error.
func (e *ServiceJobError) Error() string {
	msg := fmt.Sprintf("service job %q of tenant %q", e.Job, e.Tenant)
	if e.Run != nil {
		msg += ": " + summarizeRun(e.Run)
	}
	return fmt.Sprintf("%s: %v", msg, e.Cause)
}

// Unwrap answers the cause.
func (e *ServiceJobError) Unwrap() error { return e.Cause }

// ServiceJobHandler starts a run of the deployed job its scheduler job names,
// in the scheduler job's own tenant, and answers the unit's result as the
// scheduler run's result. It launches nothing: the service plane does.
type ServiceJobHandler struct {
	runner JobRunner
}

// NewServiceJobHandler creates the handler over runner.
func NewServiceJobHandler(runner JobRunner) *ServiceJobHandler {
	return &ServiceJobHandler{runner: runner}
}

// Name returns the handler name for registration.
func (h *ServiceJobHandler) Name() string { return ServiceJobHandlerName }

// Handler returns the JobHandler function for registration.
func (h *ServiceJobHandler) Handler() scheduler.JobHandler { return h.Handle }

// Handle runs the job once. A run that succeeded answers its record, JSON
// encoded, as the result's output; any other outcome is a ServiceJobError.
func (h *ServiceJobHandler) Handle(ctx context.Context, job *scheduler.Job) (*scheduler.JobResult, error) {
	tenant := scheduler.JobTenantID(job)
	if tenant == "" {
		return nil, &ServiceJobError{Cause: errors.New("a service job runs only for a tenant-owned scheduler job")}
	}
	var payload serviceplane.ServiceJobPayload
	if err := json.Unmarshal(job.Payload, &payload); err != nil {
		return nil, &ServiceJobError{Tenant: tenant, Cause: fmt.Errorf("decode the payload: %w", err)}
	}
	if payload.Job == "" {
		return nil, &ServiceJobError{Tenant: tenant, Cause: errors.New("the payload names no job")}
	}
	run, err := h.runner.RunJob(ctx, tenant, payload.Job)
	if err == nil && (run == nil || run.Phase != "succeeded") {
		err = errors.New("the run did not succeed")
	}
	if err != nil {
		return nil, &ServiceJobError{Tenant: tenant, Job: payload.Job, Run: run, Cause: err}
	}
	out, err := json.Marshal(run)
	if err != nil {
		return nil, &ServiceJobError{Tenant: tenant, Job: payload.Job, Run: run, Cause: fmt.Errorf("encode the result: %w", err)}
	}
	return &scheduler.JobResult{Success: true, Message: summarizeRun(run), Output: out}, nil
}

// summarizeRun is the run's result in a line. The exit codes listed are
// those of its last failed instances.
func summarizeRun(run *serviceplane.JobRun) string {
	const maxCodes = 10
	msg := fmt.Sprintf("run %s %s: %d instances succeeded, %d failed", run.ID, run.Phase, run.Succeeded, run.Failed)
	var codes []int
	for _, in := range run.Instances {
		if in.ExitCode != nil && *in.ExitCode != 0 {
			codes = append(codes, *in.ExitCode)
		}
	}
	if len(codes) > maxCodes {
		codes = codes[len(codes)-maxCodes:]
	}
	if len(codes) > 0 {
		msg += fmt.Sprintf(" (exit codes %v)", codes)
	}
	return msg
}
