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

// Package scheduler provides a unified job scheduling system for QuicBaaS.
//
// # Clustering
//
// In a Raft cluster, scheduler storage is replicated on the Platform
// shard. Every node's SchedulerEngine polls the same replicated state.
// To prevent duplicate execution of jobs, the engine consults a
// per-job dispatch gate before firing (see shouldExecute). The gate
// uses two engine-level settings (nodeID + LeaderChecker) and one
// per-job field (Job.NodeAffinity) to classify each due job:
//
//   - NodeAffinity == ""      -> cluster-wide, fires on Raft leader only
//   - NodeAffinity == nodeID  -> affine to this node, fires here
//   - NodeAffinity != nodeID  -> skipped (belongs to another node)
//
// The dispatch gate alone is not sufficient. During Raft leader churn a
// deposed leader has not yet learned it lost leadership while its
// successor has already been elected, so both nodes answer IsLeader
// truthfully-as-they-see-it for the same tick and both dispatch the same
// job. Every due job is therefore also gated on a FiringClaim: a
// compare-and-swap the storage layer performs on the (job ID, scheduled
// firing time) identity. The claim, not the leader check, is what makes a
// firing execute at most once cluster-wide, and it fails closed — a claim
// the store cannot decide suppresses execution rather than permitting it.
//
// See docs/scheduler/architecture.md for the full behavior matrix,
// the firing-claim design and its rationale. Constructors:
//
//   - New(config, storage)                  -- single-node / test mode
//   - NewWithClustering(config, storage,
//     nodeID, leader)                   -- cluster deployment
//
// Existing idempotent handlers (audit_cleanup, kms_grace,
// db_compaction) work unchanged under both constructors.
package scheduler

import (
	"context"
	"encoding/json"
	"time"
)

// JobType defines the type of scheduling for a job.
type JobType string

const (
	JobTypeOneShot   JobType = "one-shot"  // Execute once at specific time
	JobTypeRecurring JobType = "recurring" // Execute on cron schedule
	JobTypeDelayed   JobType = "delayed"   // Execute after delay from creation
)

// JobStatus represents the current state of a job.
type JobStatus string

const (
	JobStatusPending   JobStatus = "pending"   // Awaiting execution
	JobStatusRunning   JobStatus = "running"   // Currently executing
	JobStatusCompleted JobStatus = "completed" // Successfully finished
	JobStatusFailed    JobStatus = "failed"    // Execution failed
	JobStatusPaused    JobStatus = "paused"    // Temporarily suspended
	JobStatusCanceled  JobStatus = "canceled"  // Permanently stopped
)

// OwnerType defines who owns a job.
type OwnerType string

const (
	OwnerTypeSystem    OwnerType = "system"    // Internal system jobs (DB maintenance)
	OwnerTypeTenant    OwnerType = "tenant"    // User-created tenant jobs
	OwnerTypeDelegated OwnerType = "delegated" // System job operating on tenant data
)

// JobHandler is the function signature for job execution handlers.
type JobHandler func(ctx context.Context, job *Job) (*JobResult, error)

// Job represents a scheduled task in the system.
type Job struct {
	ID          uint64 `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`

	// Ownership
	OwnerType      OwnerType `json:"owner_type"`
	OwnerID        string    `json:"owner_id,omitempty"`         // TenantID for tenant jobs
	TargetTenantID string    `json:"target_tenant_id,omitempty"` // For delegated jobs
	CreatedBy      string    `json:"created_by,omitempty"`

	// Schedule
	Type      JobType       `json:"type"`
	Schedule  string        `json:"schedule,omitempty"` // Cron expression for recurring
	ExecuteAt time.Time     `json:"execute_at"`
	Delay     time.Duration `json:"delay,omitempty"`

	// Execution
	Handler    string          `json:"handler"`
	Payload    json.RawMessage `json:"payload,omitempty"`
	Priority   int32           `json:"priority"`
	Timeout    time.Duration   `json:"timeout"`
	MaxRetries int32           `json:"max_retries"`

	// NodeAffinity restricts execution to a specific node. When empty
	// (default), the job is cluster-wide and executes on the Raft
	// leader only. When non-empty, only the node whose SchedulerEngine
	// was constructed with a matching NodeID executes the job,
	// regardless of leadership. Node-affine jobs are the correct
	// choice for workloads that depend on node-local state (e.g.,
	// renewing certs whose private keys live only on the local node).
	NodeAffinity string `json:"node_affinity,omitempty"`

	// State
	Status    JobStatus `json:"status"`
	LastRun   time.Time `json:"last_run,omitempty"`
	NextRun   time.Time `json:"next_run,omitempty"`
	RunCount  uint64    `json:"run_count"`
	FailCount uint64    `json:"fail_count"`
	LastError string    `json:"last_error,omitempty"`

	// RunStartedAt is the instant the engine moved the job to Running: the
	// identity of the current run, with NextRun its firing. Unlike UpdatedAt,
	// which every write restamps, nothing but the next Running transition
	// changes it, so an update to a running job keeps its run's identity.
	RunStartedAt time.Time `json:"run_started_at,omitempty"`

	// RunTimeout is the effective timeout fixed at the Running transition:
	// the job's Timeout, or the engine default when that is zero. The current
	// run's deadline is RunStartedAt plus it, so an update to Timeout during
	// the run does not change it. It is zero on a record written before it
	// existed.
	RunTimeout time.Duration `json:"run_timeout,omitempty"`

	// RunHandler and RunPayload are the handler and payload the current run
	// executes, fixed at the Running transition. An update to Handler or
	// Payload during the run applies to the next run: a remote run is offered
	// to the workers of the handler it started with, with the payload it
	// started with, and a local run is never offered to a remote worker. They
	// are empty on a record written before they existed.
	RunHandler string          `json:"run_handler,omitempty"`
	RunPayload json.RawMessage `json:"run_payload,omitempty"`

	// ConcludedRunAt is the RunStartedAt of the last run whose conclusion a
	// clustered engine wrote through its guarded transition (RunConcluder).
	// It makes a run concludable once: a second writer of the same run finds
	// it here and loses, even when the first conclusion kept the job's status
	// (a cancel written while the run was executing).
	ConcludedRunAt time.Time `json:"concluded_run_at,omitempty"`
	// ConcludedBy names the writer of that conclusion (a node's recovery or
	// execution), so a recovery retried on the node that concluded the run
	// can finish the history record its first attempt failed to write.
	ConcludedBy string `json:"concluded_by,omitempty"`
	// PendingHistory holds history records whose write has not yet
	// succeeded: those of runs a clustered recovery concluded, and those of
	// remote runs whose history write failed after their outcome was written.
	// They are written in the same guarded transition as the conclusion and
	// removed once recorded, so a failed history write survives later runs
	// and is completed by any node.
	PendingHistory []*JobExecution `json:"pending_history,omitempty"`

	// Metadata
	Labels    map[string]string `json:"labels,omitempty"`
	CreatedAt time.Time         `json:"created_at"`
	UpdatedAt time.Time         `json:"updated_at"`
}

// JobExecution represents a single execution of a job.
type JobExecution struct {
	ID    uint64 `json:"id"`
	JobID uint64 `json:"job_id"`
	// TenantID is the owning tenant's ID, empty for system and delegated
	// jobs. It picks the keyspace the record is stored in.
	TenantID  string        `json:"tenant_id,omitempty"`
	Status    JobStatus     `json:"status"`
	StartedAt time.Time     `json:"started_at"`
	EndedAt   time.Time     `json:"ended_at,omitempty"`
	Duration  time.Duration `json:"duration,omitempty"`
	Error     string        `json:"error,omitempty"`
	Output    string        `json:"output,omitempty"`
	// Result is the run's output bytes (JobResult.Output), kept with its
	// history so a handler or remote worker reporting only bytes loses nothing.
	Result []byte `json:"result,omitempty"`
}

// JobResult is returned by job handlers after execution.
type JobResult struct {
	Success bool   `json:"success"`
	Message string `json:"message,omitempty"`
	Output  []byte `json:"output,omitempty"`
}

// FiringClaim is the cluster-wide exclusive right to execute one firing of one
// job. Its identity — JobID plus FiringTime — is the whole point: FiringTime is
// the job record's own NextRun, replicated to every node, so two nodes racing
// on the same due job derive byte-identical claim identities without consulting
// their local clocks. A claim is granted by the storage layer with a
// compare-and-swap on that identity, which is what makes the decision survive
// Raft leader churn: leadership is an opinion each node holds separately, while
// the claim record is a single replicated fact.
//
// Owner and ClaimedAt are diagnostic. They record which node won and when, and
// no decision reads them.
type FiringClaim struct {
	JobID      uint64    `json:"job_id"`
	TenantID   string    `json:"tenant_id,omitempty"`
	FiringTime time.Time `json:"firing_time"`
	Owner      string    `json:"owner,omitempty"`
	ClaimedAt  time.Time `json:"claimed_at"`
}

// JobQuery defines filters for listing jobs.
type JobQuery struct {
	OwnerType      OwnerType `json:"owner_type,omitempty"`
	OwnerID        string    `json:"owner_id,omitempty"`
	TargetTenantID string    `json:"target_tenant_id,omitempty"`
	// IncludeSystem adds the system-owned jobs to an OwnerID listing, after
	// the owner's own; the other filters apply to both. Set TargetTenantID
	// with it, or the listing holds every tenant's system-owned jobs.
	IncludeSystem bool              `json:"include_system,omitempty"`
	Status        JobStatus         `json:"status,omitempty"`
	Handler       string            `json:"handler,omitempty"`
	Labels        map[string]string `json:"labels,omitempty"`
	Limit         int               `json:"limit,omitempty"`
	Cursor        string            `json:"cursor,omitempty"`
}

// JobUpdateParams contains fields that can be updated on an existing job.
type JobUpdateParams struct {
	Name        string            `json:"name,omitempty"`
	Description string            `json:"description,omitempty"`
	Schedule    string            `json:"schedule,omitempty"`
	ExecuteAt   time.Time         `json:"execute_at,omitempty"`
	Handler     string            `json:"handler,omitempty"`
	Payload     []byte            `json:"payload,omitempty"`
	Priority    int32             `json:"priority,omitempty"`
	Timeout     time.Duration     `json:"timeout,omitempty"`
	MaxRetries  int32             `json:"max_retries,omitempty"`
	Labels      map[string]string `json:"labels,omitempty"`
}

// SchedulerStats contains scheduler runtime statistics.
type SchedulerStats struct {
	JobCount     uint64    `json:"job_count"`
	RunningJobs  uint64    `json:"running_jobs"`
	SuccessCount uint64    `json:"success_count"`
	FailureCount uint64    `json:"failure_count"`
	LastTickTime time.Time `json:"last_tick_time,omitempty"`
	StartedAt    time.Time `json:"started_at"`
}

// Logger defines a minimal logging interface for the scheduler.
// This allows the scheduler to log debug information without requiring
// a specific logging implementation.
type Logger interface {
	// Debugf logs a debug message.
	Debugf(format string, args ...interface{})
	// Warnf logs a warning message.
	Warnf(format string, args ...interface{})
	// Errorf logs an error message.
	Errorf(format string, args ...interface{})
}

// LeaderChecker reports whether this node is currently the Raft
// leader for the scheduler's storage shard. A nil LeaderChecker on a
// SchedulerEngine is interpreted as "always leader" — the correct
// behavior for single-node deployments and memory-backed tests
// where no Raft group exists.
//
// Implementations must be safe for concurrent use and should return
// quickly (the scheduler calls IsLeader once per tick per due job).
type LeaderChecker interface {
	// IsLeader returns true when this node is the Raft leader. The
	// scheduler uses this to gate execution of cluster-wide jobs
	// (Job.NodeAffinity == "") so that such jobs fire exactly once
	// per tick across the cluster. Returning an error is equivalent
	// to returning false; the scheduler will not execute cluster-wide
	// jobs while leadership cannot be determined.
	IsLeader() (bool, error)
}

// SchedulerConfig contains scheduler configuration.
type SchedulerConfig struct {
	// TickInterval is how often the scheduler checks for jobs to run
	TickInterval time.Duration `json:"tick_interval"`

	// MaxConcurrentJobs limits parallel job execution
	MaxConcurrentJobs int `json:"max_concurrent_jobs"`

	// DefaultTimeout for jobs without explicit timeout
	DefaultTimeout time.Duration `json:"default_timeout"`

	// DefaultRetries for jobs without explicit retry count
	DefaultRetries int `json:"default_retries"`

	// RetryBackoff duration between retry attempts
	RetryBackoff time.Duration `json:"retry_backoff"`

	// Logger is an optional logger for debug output.
	// If nil, no logging will be performed.
	Logger Logger `json:"-"`
}

// DefaultConfig returns a scheduler configuration with sensible defaults.
func DefaultConfig() *SchedulerConfig {
	return &SchedulerConfig{
		TickInterval:      time.Second,
		MaxConcurrentJobs: 10,
		DefaultTimeout:    5 * time.Minute,
		DefaultRetries:    3,
		RetryBackoff:      time.Second * 5,
	}
}

// Scheduler defines the interface for job scheduling operations.
type Scheduler interface {
	// RegisterHandler registers a job handler for a given name.
	RegisterHandler(name string, handler JobHandler) error

	// UnregisterHandler removes a registered handler.
	UnregisterHandler(name string) error

	// ScheduleJob schedules a new job for execution.
	ScheduleJob(ctx context.Context, job *Job) error

	// CancelJob cancels a scheduled job.
	CancelJob(ctx context.Context, jobID uint64) error

	// GetJob retrieves a job by ID.
	GetJob(ctx context.Context, jobID uint64) (*Job, error)

	// ListJobs lists jobs matching the query criteria.
	ListJobs(ctx context.Context, query *JobQuery) ([]*Job, error)

	// Start begins the scheduler's job processing loop.
	Start(ctx context.Context) error

	// Stop gracefully stops the scheduler.
	Stop(ctx context.Context) error

	// Stats returns current scheduler statistics.
	Stats() *SchedulerStats
}
