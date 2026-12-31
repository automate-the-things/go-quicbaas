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
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strconv"
	"time"

	"github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	"github.com/jeremyhahn/go-quicbaas/pkg/scheduler"
	"github.com/jeremyhahn/go-quicbaas/pkg/serviceplane"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// SchedulerAdapter wraps an interfaces.SchedulerEngine to implement both the
// service.KMSScheduler and service.SchedulerService interfaces. This adapter
// converts between service-level types and scheduler package types to avoid
// circular dependencies between the service and scheduler packages.
type SchedulerAdapter struct {
	scheduler interfaces.SchedulerEngine
}

// NewSchedulerAdapter creates a new adapter for the given scheduler engine.
func NewSchedulerAdapter(s interfaces.SchedulerEngine) *SchedulerAdapter {
	return &SchedulerAdapter{scheduler: s}
}

// ScheduleJob converts the service-level job to a scheduler job and schedules it.
// This implements the KMSScheduler interface.
//
// The job is scheduled for the tenant schedulerTenantResolveID resolves from
// the caller and job.TargetTenantID: a tenant caller schedules for itself, and
// naming another tenant is refused for every caller, the system tenant
// included (tenantctx.Target). Every other outcome is an error;
// a request is never answered with success without scheduling.
func (a *SchedulerAdapter) ScheduleJob(ctx context.Context, job *SchedulerJob) error {
	tenantID, err := schedulerTenantResolveID(ctx, "ScheduleJob", job.TargetTenantID)
	if err != nil {
		return err
	}
	job.TargetTenantID = tenantID

	// Convert service.SchedulerJob to scheduler.Job
	schedulerJob := a.convertToSchedulerJob(job)

	if err := a.scheduler.ScheduleJob(ctx, schedulerJob); err != nil {
		return err
	}

	// Update the job ID from the scheduled job
	job.ID = schedulerJob.ID
	return nil
}

// CreateJob creates a new scheduled job.
func (a *SchedulerAdapter) CreateJob(ctx context.Context, req *CreateSchedulerJobRequest) (*CreateSchedulerJobResponse, error) {
	// The job's target tenant: the caller's own; naming another is refused.
	tenantID, err := schedulerTenantResolveID(ctx, "CreateJob", req.TargetTenantID)
	if err != nil {
		return nil, err
	}
	// A tenant caller that names no owner type creates a job its own tenant
	// owns; only an explicit system or delegated owner names the system
	// namespace. A system caller's job with no owner type stays
	// system-owned.
	ownerType := req.OwnerType
	if ownerType == "" {
		if tenantID != "" {
			ownerType = SchedulerOwnerTypeTenant
		} else {
			ownerType = SchedulerOwnerTypeSystem
		}
	}
	// A tenant-owned job is filed in its owner's namespace, so naming an
	// owner is naming a tenant and is held to the same rule.
	ownerID := req.OwnerID
	if ownerType == SchedulerOwnerTypeTenant {
		if ownerID, err = schedulerTenantResolveID(ctx, "CreateJob", req.OwnerID); err != nil {
			return nil, err
		}
	} else if tenantID != "" {
		// A system or delegated job lives in the system namespace, so a
		// tenant caller creating one names the system tenant: refused by the
		// same rule.
		_, err := tenantctx.Target(ctx, "scheduler.CreateJob", tenantctx.SystemTenantID)
		return nil, err
	}

	if err := schedulerRefuseReservedHandler("CreateJob", req.Handler); err != nil {
		return nil, err
	}

	// Convert request to scheduler.Job
	job := &scheduler.Job{
		Name:           req.Name,
		Description:    req.Description,
		OwnerType:      scheduler.OwnerType(ownerType),
		OwnerID:        ownerID,
		TargetTenantID: tenantID,
		Type:           scheduler.JobType(req.Type),
		Schedule:       req.Schedule,
		ExecuteAt:      req.ExecuteAt,
		Delay:          req.Delay,
		Handler:        req.Handler,
		Payload:        json.RawMessage(req.Payload),
		Priority:       req.Priority,
		Timeout:        req.Timeout,
		MaxRetries:     req.MaxRetries,
		NodeAffinity:   req.NodeAffinity,
		Labels:         req.Labels,
	}

	if err := a.scheduler.ScheduleJob(ctx, job); err != nil {
		return nil, err
	}

	return &CreateSchedulerJobResponse{
		Job:       a.convertToServiceJob(job),
		Timestamp: time.Now(),
	}, nil
}

// GetJob retrieves a job by ID.
func (a *SchedulerAdapter) GetJob(ctx context.Context, req *GetSchedulerJobRequest) (*GetSchedulerJobResponse, error) {
	tenantID, err := schedulerTenantResolveID(ctx, "GetJob", req.TenantID)
	if err != nil {
		return nil, err
	}

	// Pass tenantID to engine for scoped lookup
	job, err := a.scheduler.GetJobWithTenant(ctx, req.JobID, tenantID)
	if err != nil {
		return nil, err
	}

	// Enforce tenant access on the returned job
	if err := schedulerTenantEnforceAccess(tenantID, job.TargetTenantID, "GetJob"); err != nil {
		return nil, err
	}

	return &GetSchedulerJobResponse{
		Job:       a.convertToServiceJob(job),
		Timestamp: time.Now(),
	}, nil
}

// UpdateJob updates an existing job.
func (a *SchedulerAdapter) UpdateJob(ctx context.Context, req *UpdateSchedulerJobRequest) (*UpdateSchedulerJobResponse, error) {
	tenantID, err := schedulerTenantResolveID(ctx, "UpdateJob", req.TenantID)
	if err != nil {
		return nil, err
	}

	// A job run by a reserved handler (a KMS grace job, or a platform
	// handler) is written only by the service that owns the handler: its
	// handler and payload are not user-editable, and no job is turned into
	// one.
	if err := schedulerRefuseReservedHandler("UpdateJob", req.Handler); err != nil {
		return nil, err
	}
	// Every update reads the current job first and refuses one the caller's
	// tenant does not own, before the engine writes anything.
	current, err := a.scheduler.GetJobWithTenant(ctx, req.JobID, tenantID)
	if err != nil {
		return nil, err
	}
	if err := schedulerTenantEnforceAccess(tenantID, current.TargetTenantID, "UpdateJob"); err != nil {
		return nil, err
	}
	// An internal job is not reschedulable either: moving its ExecuteAt or
	// Schedule would run it early. Other fields (the name) stay editable.
	if req.Handler != "" || req.Payload != nil || !req.ExecuteAt.IsZero() || req.Schedule != "" {
		if err := schedulerRefuseReservedHandler("UpdateJob", current.Handler); err != nil {
			return nil, err
		}
	}

	// Convert request to scheduler.JobUpdateParams
	updates := &scheduler.JobUpdateParams{
		Name:        req.Name,
		Description: req.Description,
		Schedule:    req.Schedule,
		ExecuteAt:   req.ExecuteAt,
		Handler:     req.Handler,
		Payload:     req.Payload,
		Priority:    req.Priority,
		Timeout:     req.Timeout,
		MaxRetries:  req.MaxRetries,
		Labels:      req.Labels,
	}

	job, err := a.scheduler.UpdateJob(ctx, req.JobID, tenantID, updates)
	if err != nil {
		return nil, err
	}

	// Enforce tenant access on the returned job
	if err := schedulerTenantEnforceAccess(tenantID, job.TargetTenantID, "UpdateJob"); err != nil {
		return nil, err
	}

	return &UpdateSchedulerJobResponse{
		Job:       a.convertToServiceJob(job),
		Timestamp: time.Now(),
	}, nil
}

// DeleteJob removes a scheduled job.
func (a *SchedulerAdapter) DeleteJob(ctx context.Context, req *DeleteSchedulerJobRequest) (*DeleteSchedulerJobResponse, error) {
	tenantID, err := schedulerTenantResolveID(ctx, "DeleteJob", req.TenantID)
	if err != nil {
		return nil, err
	}
	if err := a.refuseTenantInternalJob(ctx, "DeleteJob", req.JobID, tenantID); err != nil {
		return nil, err
	}

	if err := a.scheduler.DeleteJob(ctx, req.JobID, tenantID, req.Force); err != nil {
		return nil, err
	}

	return &DeleteSchedulerJobResponse{
		JobID:     req.JobID,
		Deleted:   true,
		Timestamp: time.Now(),
	}, nil
}

// ListJobs returns jobs matching the query criteria.
func (a *SchedulerAdapter) ListJobs(ctx context.Context, req *ListSchedulerJobsRequest) (*ListSchedulerJobsResponse, error) {
	// The listing's tenant: the caller's own; naming another as owner is
	// refused.
	tenantID, err := schedulerTenantResolveID(ctx, "ListJobs", req.OwnerID)
	if err != nil {
		return nil, err
	}
	// A named target tenant is held to the same rule.
	targetTenantID, err := schedulerTenantResolveID(ctx, "ListJobs", req.TargetTenantID)
	if err != nil {
		return nil, err
	}

	// A tenant caller that names no owner type lists the jobs its own tenant
	// owns, the namespace CreateJob files them in by the same default; a
	// tenant-owned listing always reads the resolved caller tenant's namespace.
	ownerType := req.OwnerType
	if ownerType == "" && tenantID != "" {
		ownerType = SchedulerOwnerTypeTenant
	}
	ownerID := req.OwnerID
	if ownerType == SchedulerOwnerTypeTenant && tenantID != "" {
		ownerID = tenantID
	}

	// Convert request to scheduler.JobQuery
	query := &scheduler.JobQuery{
		OwnerType:      scheduler.OwnerType(ownerType),
		OwnerID:        ownerID,
		TargetTenantID: targetTenantID,
		Status:         scheduler.JobStatus(req.Status),
		Handler:        req.Handler,
		Labels:         req.Labels,
		Limit:          req.Limit,
		Cursor:         req.Cursor,
	}

	// A tenant caller's own jobs are filed in its namespace (CreateJob's
	// default owner), so a listing that names no system or delegated owner
	// reads that namespace.
	if tenantID != "" && query.OwnerID == "" &&
		(req.OwnerType == "" || req.OwnerType == SchedulerOwnerTypeTenant) {
		query.OwnerID = tenantID
	}

	// Scope query to tenant in multi-tenant mode
	if tenantID != "" && query.TargetTenantID == "" {
		query.TargetTenantID = tenantID
	}

	jobs, cursor, err := a.scheduler.ListJobsWithCursor(ctx, query)
	if err != nil {
		return nil, err
	}

	// Filter jobs to only those belonging to the requesting tenant
	serviceJobs := make([]*SchedulerJob, 0, len(jobs))
	for _, job := range jobs {
		if schedulerTenantJobBelongsTo(tenantID, job.TargetTenantID) {
			serviceJobs = append(serviceJobs, a.convertToServiceJob(job))
		}
	}

	return &ListSchedulerJobsResponse{
		Jobs:       serviceJobs,
		NextCursor: cursor,
		HasMore:    cursor != "",
		TotalCount: len(serviceJobs),
		Timestamp:  time.Now(),
	}, nil
}

// TriggerJob immediately executes a job.
func (a *SchedulerAdapter) TriggerJob(ctx context.Context, req *TriggerSchedulerJobRequest) (*TriggerSchedulerJobResponse, error) {
	tenantID, err := schedulerTenantResolveID(ctx, "TriggerJob", req.TenantID)
	if err != nil {
		return nil, err
	}

	// Get the job first to verify it exists and get its current status
	job, err := a.scheduler.GetJobWithTenant(ctx, req.JobID, tenantID)
	if err != nil {
		return nil, err
	}

	// Enforce tenant access on the returned job
	if err := schedulerTenantEnforceAccess(tenantID, job.TargetTenantID, "TriggerJob"); err != nil {
		return nil, err
	}

	// A job run by a reserved handler (a KMS grace job, or a platform
	// handler) runs only when its owner scheduled it: scheduler permissions
	// cannot run it early.
	if err := schedulerRefuseReservedHandler("TriggerJob", job.Handler); err != nil {
		return nil, err
	}

	if err := a.scheduler.TriggerJob(ctx, req.JobID, tenantID); err != nil {
		return nil, err
	}

	// The job status will change to running once the trigger is processed
	return &TriggerSchedulerJobResponse{
		JobID:     req.JobID,
		Status:    SchedulerJobStatus(job.Status),
		Timestamp: time.Now(),
	}, nil
}

// PauseJob pauses a scheduled job.
func (a *SchedulerAdapter) PauseJob(ctx context.Context, req *PauseSchedulerJobRequest) (*PauseSchedulerJobResponse, error) {
	tenantID, err := schedulerTenantResolveID(ctx, "PauseJob", req.TenantID)
	if err != nil {
		return nil, err
	}
	if err := a.refuseTenantInternalJob(ctx, "PauseJob", req.JobID, tenantID); err != nil {
		return nil, err
	}

	oldStatus, err := a.scheduler.PauseJobWithStatus(ctx, req.JobID, tenantID)
	if err != nil {
		return nil, err
	}

	return &PauseSchedulerJobResponse{
		JobID:     req.JobID,
		OldStatus: SchedulerJobStatus(oldStatus),
		NewStatus: SchedulerJobStatusPaused,
		Timestamp: time.Now(),
	}, nil
}

// ResumeJob resumes a paused job.
func (a *SchedulerAdapter) ResumeJob(ctx context.Context, req *ResumeSchedulerJobRequest) (*ResumeSchedulerJobResponse, error) {
	tenantID, err := schedulerTenantResolveID(ctx, "ResumeJob", req.TenantID)
	if err != nil {
		return nil, err
	}
	if err := a.refuseTenantInternalJob(ctx, "ResumeJob", req.JobID, tenantID); err != nil {
		return nil, err
	}

	oldStatus, err := a.scheduler.ResumeJobWithStatus(ctx, req.JobID, tenantID)
	if err != nil {
		return nil, err
	}

	return &ResumeSchedulerJobResponse{
		JobID:     req.JobID,
		OldStatus: SchedulerJobStatus(oldStatus),
		NewStatus: SchedulerJobStatusPending,
		Timestamp: time.Now(),
	}, nil
}

// CancelJob cancels a scheduled job.
//
// Exception to the reserved-handler rule: a tenant cancels its OWN
// kms.grace_period job. KMSService.RotateKey returns that job's id as
// GracePeriodJobID so the tenant can call the grace period off and keep the
// old key version enabled. Only cancel opens, and only for that handler: the
// service-job and every platform handler stay refused, and a job of another
// tenant is still not found.
func (a *SchedulerAdapter) CancelJob(ctx context.Context, req *CancelSchedulerJobRequest) (*CancelSchedulerJobResponse, error) {
	tenantID, err := schedulerTenantResolveID(ctx, "CancelJob", req.TenantID)
	if err != nil {
		return nil, err
	}
	if err := a.refuseTenantReservedJob(ctx, "CancelJob", req.JobID, tenantID, schedulerServiceInternalHandler); err != nil {
		return nil, err
	}

	oldStatus, err := a.scheduler.CancelJobWithTenant(ctx, req.JobID, tenantID, req.Reason)
	if err != nil {
		return nil, err
	}

	return &CancelSchedulerJobResponse{
		JobID:     req.JobID,
		OldStatus: SchedulerJobStatus(oldStatus),
		NewStatus: SchedulerJobStatusCanceled,
		Timestamp: time.Now(),
	}, nil
}

// GetJobHistory returns execution history for a job.
func (a *SchedulerAdapter) GetJobHistory(ctx context.Context, req *GetSchedulerJobHistoryRequest) (*GetSchedulerJobHistoryResponse, error) {
	tenantID, err := schedulerTenantResolveID(ctx, "GetJobHistory", req.TenantID)
	if err != nil {
		return nil, err
	}

	limit := req.Limit
	if limit <= 0 {
		limit = 100
	}

	executions, err := a.jobHistoryPage(ctx, req.JobID, tenantID, req.Cursor, limit)
	if err != nil {
		return nil, err
	}

	// Convert scheduler executions to service executions
	serviceExecs := make([]*SchedulerJobExecution, len(executions))
	for i, exec := range executions {
		serviceExecs[i] = &SchedulerJobExecution{
			ID:        exec.ID,
			JobID:     exec.JobID,
			Status:    SchedulerJobStatus(exec.Status),
			StartedAt: exec.StartedAt,
			EndedAt:   exec.EndedAt,
			Duration:  exec.Duration,
			Error:     exec.Error,
			Output:    exec.Output,
			Result:    exec.Result,
		}
	}

	// A full page may have a next one; its cursor is the last execution ID.
	var nextCursor string
	hasMore := len(serviceExecs) >= limit
	if hasMore {
		nextCursor = strconv.FormatUint(serviceExecs[len(serviceExecs)-1].ID, 10)
	}

	return &GetSchedulerJobHistoryResponse{
		Executions: serviceExecs,
		NextCursor: nextCursor,
		HasMore:    hasMore,
		Timestamp:  time.Now(),
	}, nil
}

// jobHistoryPage reads up to limit executions of a job, those after the
// execution the cursor names, in the order the storage gives them. An empty
// cursor reads the first page.
//
// The storage takes no cursor, and its order is that of its keys' text, not of
// the IDs' values. So a later page reads from the start with a limit that
// doubles until the page is full or the history ends, and drops everything up
// to the cursor's execution.
func (a *SchedulerAdapter) jobHistoryPage(ctx context.Context, jobID uint64, tenantID, cursor string, limit int) ([]*scheduler.JobExecution, error) {
	if cursor == "" {
		return a.scheduler.GetJobHistory(ctx, jobID, tenantID, limit)
	}
	last, err := strconv.ParseUint(cursor, 10, 64)
	if err != nil {
		return nil, WrapError(err, errors.ErrInvalidInput, "scheduler.GetJobHistory",
			"the cursor is not one a history page returned")
	}

	for read := limit; ; {
		if read > math.MaxInt/2 {
			read = math.MaxInt
		} else {
			read *= 2
		}
		executions, err := a.scheduler.GetJobHistory(ctx, jobID, tenantID, read)
		if err != nil {
			return nil, err
		}
		at := slices.IndexFunc(executions, func(exec *scheduler.JobExecution) bool { return exec.ID == last })
		page := executions[at+1:]
		if at >= 0 && len(page) >= limit {
			return page[:limit], nil
		}
		if len(executions) < read {
			if at < 0 {
				return nil, NewError(errors.ErrInvalidInput, "scheduler.GetJobHistory",
					"the cursor names no execution of the job")
			}
			return page, nil
		}
	}
}

// GetStatus returns scheduler status and statistics.
func (a *SchedulerAdapter) GetStatus(ctx context.Context) (*GetSchedulerStatusResponse, error) {
	stats := a.scheduler.Stats()
	running := a.scheduler.IsRunning()

	return &GetSchedulerStatusResponse{
		Running: running,
		Stats: &SchedulerStats{
			JobCount:     stats.JobCount,
			RunningJobs:  stats.RunningJobs,
			SuccessCount: stats.SuccessCount,
			FailureCount: stats.FailureCount,
			LastTickTime: stats.LastTickTime,
			StartedAt:    stats.StartedAt,
		},
		Timestamp: time.Now(),
	}, nil
}

// convertToSchedulerJob converts a service.SchedulerJob to scheduler.Job.
func (a *SchedulerAdapter) convertToSchedulerJob(job *SchedulerJob) *scheduler.Job {
	return &scheduler.Job{
		ID:             job.ID,
		Name:           job.Name,
		Description:    job.Description,
		OwnerType:      scheduler.OwnerType(job.OwnerType),
		OwnerID:        job.OwnerID,
		TargetTenantID: job.TargetTenantID,
		CreatedBy:      job.CreatedBy,
		Type:           scheduler.JobType(job.Type),
		Schedule:       job.Schedule,
		ExecuteAt:      job.ExecuteAt,
		Delay:          job.Delay,
		Handler:        job.Handler,
		Payload:        json.RawMessage(job.Payload),
		Priority:       job.Priority,
		Timeout:        job.Timeout,
		MaxRetries:     job.MaxRetries,
		Status:         scheduler.JobStatus(job.Status),
		LastRun:        job.LastRun,
		NextRun:        job.NextRun,
		RunCount:       job.RunCount,
		FailCount:      job.FailCount,
		LastError:      job.LastError,
		Labels:         job.Labels,
		CreatedAt:      job.CreatedAt,
		UpdatedAt:      job.UpdatedAt,
	}
}

// convertToServiceJob converts a scheduler.Job to service.SchedulerJob.
func (a *SchedulerAdapter) convertToServiceJob(job *scheduler.Job) *SchedulerJob {
	return &SchedulerJob{
		ID:             job.ID,
		Name:           job.Name,
		Description:    job.Description,
		OwnerType:      SchedulerOwnerType(job.OwnerType),
		OwnerID:        job.OwnerID,
		TargetTenantID: job.TargetTenantID,
		CreatedBy:      job.CreatedBy,
		Type:           SchedulerJobType(job.Type),
		Schedule:       job.Schedule,
		ExecuteAt:      job.ExecuteAt,
		Delay:          job.Delay,
		Handler:        job.Handler,
		Payload:        []byte(job.Payload),
		Priority:       job.Priority,
		Timeout:        job.Timeout,
		MaxRetries:     job.MaxRetries,
		Status:         SchedulerJobStatus(job.Status),
		LastRun:        job.LastRun,
		NextRun:        job.NextRun,
		RunCount:       job.RunCount,
		FailCount:      job.FailCount,
		LastError:      job.LastError,
		Labels:         job.Labels,
		CreatedAt:      job.CreatedAt,
		UpdatedAt:      job.UpdatedAt,
	}
}

// gracePeriodPayload is used to unmarshal grace period job payloads.
type gracePeriodPayload struct {
	KeyID   string `json:"key_id"`
	Version uint64 `json:"version"`
}

// schedulerServiceInternalHandler is the handler whose jobs only its owning
// service writes (KMSService.RotateKey files kms.grace_period through
// ScheduleJob). Its jobs are tenant-owned and run bound to that tenant; the
// tenant may cancel its own (see CancelJob) and makes no other write.
const schedulerServiceInternalHandler = "kms.grace_period"

// schedulerRefuseReservedHandler refuses a scheduler API write that names, or
// would edit a job of, a reserved handler: a platform-owned handler
// (scheduler.IsPlatformHandler), which acts across every tenant and is
// scheduled only by its owning service's internal registration, the
// service-internal kms.grace_period, or the service plane's service-job,
// whose jobs DeployJob files from a signed manifest. It applies to every caller, the system
// tenant included. CancelJob alone lets a tenant cancel its own
// kms.grace_period job (see CancelJob).
func schedulerRefuseReservedHandler(operation, handler string) error {
	if handler != schedulerServiceInternalHandler && handler != serviceplane.ServiceJobHandler &&
		!scheduler.IsPlatformHandler(handler) {
		return nil
	}
	return NewError(errors.ErrForbidden, "scheduler."+operation,
		"jobs of handler "+handler+" are written only by the service that owns it")
}

// refuseTenantInternalJob refuses a tenant caller a change of a job run by a
// reserved handler (see schedulerRefuseReservedHandler): the service that
// filed the job in the tenant's namespace is the only one that pauses,
// resumes or deletes it, and it does so on the engine. The one exception, a
// tenant's cancel of its own kms.grace_period job, is granted by CancelJob
// through refuseTenantReservedJob. The system caller (an empty tenantID)
// operates the platform's jobs and passes.
func (a *SchedulerAdapter) refuseTenantInternalJob(ctx context.Context, operation string, jobID uint64, tenantID string) error {
	return a.refuseTenantReservedJob(ctx, operation, jobID, tenantID, "")
}

// refuseTenantReservedJob is refuseTenantInternalJob with one reserved handler,
// tenantMay, that the tenant may write on its own job (empty for none). The
// tenant check runs first, so a job of another tenant is not found either way.
func (a *SchedulerAdapter) refuseTenantReservedJob(ctx context.Context, operation string, jobID uint64, tenantID, tenantMay string) error {
	if tenantID == "" {
		return nil
	}
	job, err := a.scheduler.GetJobWithTenant(ctx, jobID, tenantID)
	if err != nil {
		return err
	}
	if err := schedulerTenantEnforceAccess(tenantID, job.TargetTenantID, operation); err != nil {
		return err
	}
	if tenantMay != "" && job.Handler == tenantMay {
		return nil
	}
	return schedulerRefuseReservedHandler(operation, job.Handler)
}

// maxGracePeriodVersionPages bounds the pages GetCompletedGracePeriodVersions
// reads; a scheduler that pages past it is refused.
const maxGracePeriodVersionPages = 10000

// GetCompletedGracePeriodVersions queries the Raft-replicated scheduler storage
// for completed grace period jobs matching the given key ID. This provides
// cross-node visibility since scheduler storage is read via SyncRead.
func (a *SchedulerAdapter) GetCompletedGracePeriodVersions(ctx context.Context, keyID string) (map[uint64]time.Time, error) {
	query := &scheduler.JobQuery{
		Handler: "kms.grace_period",
		Status:  scheduler.JobStatusCompleted,
		Limit:   100,
	}
	// A tenant's grace jobs are filed in its own namespace (see RotateKey).
	ownerID, err := schedulerTenantResolveID(ctx, "grace_period.completed", "")
	if err != nil {
		return nil, err
	}
	query.OwnerID = ownerID

	// Read every page: the key's job may follow other keys' jobs. A cursor
	// that repeats, or more pages than the cap, is an error: the caller
	// fails closed rather than waiting on a scheduler that never ends.
	result := make(map[uint64]time.Time)
	seen := make(map[string]struct{})
	for pages := 0; ; pages++ {
		if pages >= maxGracePeriodVersionPages {
			return nil, fmt.Errorf("grace-period version lookup exceeded %d pages", maxGracePeriodVersionPages)
		}
		jobs, next, err := a.scheduler.ListJobsWithCursor(ctx, query)
		if err != nil {
			return nil, err
		}
		for _, job := range jobs {
			var payload gracePeriodPayload
			if json.Unmarshal(job.Payload, &payload) != nil {
				continue
			}
			if payload.KeyID == keyID {
				result[payload.Version] = job.LastRun
			}
		}
		if next == "" || len(jobs) == 0 {
			return result, nil
		}
		if _, repeated := seen[next]; repeated {
			return nil, fmt.Errorf("grace-period version lookup: scheduler repeated cursor %q", next)
		}
		seen[next] = struct{}{}
		query.Cursor = next
	}
}

// Compile-time interface satisfaction checks.
var (
	// Verify SchedulerAdapter implements KMSScheduler interface.
	_ KMSScheduler = (*SchedulerAdapter)(nil)

	// Verify SchedulerAdapter implements SchedulerService interface.
	_ SchedulerService = (*SchedulerAdapter)(nil)

	// Verify SchedulerAdapter implements KMSSchedulerQuerier interface.
	_ KMSSchedulerQuerier = (*SchedulerAdapter)(nil)
)
