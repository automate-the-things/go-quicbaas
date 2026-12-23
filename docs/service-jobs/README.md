# Service jobs

> **Status: NORMATIVE** · Last verified: 2026-12-23
> Planned. Only the part under [On main](#on-main) exists. Plan: [3537](../plans/3537.md).

## Scope

A unit that runs to completion. Completions, parallelism and a retry limit are declared in the manifest; a schedule binds the job to the scheduler's cron and delayed jobs through a built-in handler. The scheduler stays a firing engine: the service plane places and starts the job unit and concludes the run from the unit's exit.

## On main

- `pkg/serviceplane/job.go` has the signed `JobManifest`, `SignJob`, `VerifyJob` and the job's `PlacementRequest`.
- Nothing runs a job: there is no job verb and no `service-job` scheduler handler.

## Acceptance

This feature is done when all of the following hold.

A job unit runs to its completions with parallelism and a retry limit; a scheduler job with the built-in `service-job` handler starts it and records the unit's result as the run's result; the scheduler itself launches nothing

The run is placed through `pkg/scheduler/placement` with the job as the group
