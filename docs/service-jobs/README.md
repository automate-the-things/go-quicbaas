# Service jobs

> **Status: NORMATIVE** · Last verified: 2026-12-23
> Planned. Only the part under [On main](#on-main) exists. Plan: [3537](../plans/3537.md).

## Scope

A unit that runs to completion. Completions, parallelism and a retry limit are declared in the manifest; a schedule binds the job to the scheduler's cron and delayed jobs through a built-in handler. The scheduler stays a firing engine: the service plane places and starts the job unit and concludes the run from the unit's exit.

## On main

- `pkg/serviceplane/job.go` has the signed `JobManifest`, `SignJob`, `VerifyJob` and the job's `PlacementRequest`.
- `pkg/serviceplane/job_run.go` has `DeployJob`, `UndeployJob`, `GetJob`, `ListJobs` and `RunJob`. `DeployJob` files a scheduler job, and the built-in `service-job` handler (`pkg/scheduler/handlers/service_job.go`) runs it and records the unit's result. REST (under `/api/v1/services/jobs`), gRPC and MCP serve the deploy, undeploy, get and list verbs; `sdk/go` has only the request type, and the CLI has none of them.

## Acceptance

This feature is done when all of the following hold.

A job unit runs to its completions with parallelism and a retry limit; a scheduler job with the built-in `service-job` handler starts it and records the unit's result as the run's result; the scheduler itself launches nothing

The run is placed through `pkg/scheduler/placement` with the job as the group
