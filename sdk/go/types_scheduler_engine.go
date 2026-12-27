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

package quicbaas

import schedengine "github.com/jeremyhahn/go-quicbaas/pkg/scheduler"

// ---------------------------------------------------------------------------
// Scheduler ENGINE job model
//
// These are the in-process engine's job-model types, distinct from the
// Scheduler* CLIENT aliases (SchedulerClient / SchedulerJobInfo / ...) which are
// remote-call DTOs. A platform consumer that embeds the engine (obtained via the
// embedded server's SchedulerEngine accessor) and registers in-process
// JobHandlers authors them through these aliases, so it reaches the engine job
// model through the quicbaas SDK rather than importing go-quicbaas/pkg/scheduler
// directly (the Layer-5 SDK-only boundary).
// ---------------------------------------------------------------------------

type (
	// SchedulerEngine is the in-process job scheduler. Consumers receive an
	// instance from the embedded server and register handlers on it.
	SchedulerEngine = schedengine.SchedulerEngine
	// Job is a scheduled unit of work.
	Job = schedengine.Job
	// JobHandler executes a Job when the engine fires it.
	JobHandler = schedengine.JobHandler
	// JobQuery filters jobs in ListJobs.
	JobQuery = schedengine.JobQuery
	// JobResult is a handler's outcome.
	JobResult = schedengine.JobResult
	// JobType distinguishes one-shot / recurring / delayed jobs.
	JobType = schedengine.JobType
	// JobStatus is a job's lifecycle state.
	JobStatus = schedengine.JobStatus
	// OwnerType identifies who owns a job (system / tenant / ...).
	OwnerType = schedengine.OwnerType
	// JobUpdateParams is the field set UpdateJob reconciles a stored job to.
	JobUpdateParams = schedengine.JobUpdateParams
	// JobExecution is one recorded run of a job, as returned by
	// GetJobHistory.
	JobExecution = schedengine.JobExecution
	// SchedulerEngineStats is the engine's runtime counter set, as returned
	// by Stats.
	SchedulerEngineStats = schedengine.SchedulerStats
	// SchedulerEngineConfig is the engine's effective configuration, as
	// returned by Config. Named for the engine because the unqualified
	// SchedulerConfig is already taken by the deployment config type in
	// server.go, which is a different thing entirely.
	SchedulerEngineConfig = schedengine.SchedulerConfig
	// AbandonedRunAttestation is the operator-supplied evidence a consumer
	// hands RecoverAbandonedRun: what observed the run gone, and when. Its
	// fields are std types, so a consumer constructs it through this alias
	// without importing go-quicbaas/pkg/scheduler.
	AbandonedRunAttestation = schedengine.AbandonedRunAttestation

	// RemoteRun is an open run of a job whose handler a remote worker
	// executes (a "remote:" handler, go-quicbaas#1955), as
	// SchedulerEngine.ListRemoteRuns returns it.
	RemoteRun = schedengine.RemoteRun

	// RemoteRunRef names one remote run, for
	// SchedulerEngine.CompleteRemoteRun.
	RemoteRunRef = schedengine.RemoteRunRef
)

// Scheduler engine constants.
const (
	JobTypeRecurring = schedengine.JobTypeRecurring
	JobStatusPending = schedengine.JobStatusPending
	OwnerTypeSystem  = schedengine.OwnerTypeSystem
)
