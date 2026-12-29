# Service jobs

> **Status: NORMATIVE** · Scope: go-quicbaas · Last verified: 2026-12-10
> Conflicts with this document are defects. Fix them here first.

## Scope

A unit that runs to completion. Completions, parallelism and a retry limit are declared in the manifest; a schedule binds the job to the shipped scheduler's cron and delayed jobs through a built-in handler. The scheduler stays a firing engine: the service plane places and starts the job unit and concludes the run from the unit's exit.

## Acceptance

A job unit runs to its completions with parallelism and a retry limit; a scheduler job with the built-in `service-job` handler starts it and records the unit's result as the run's result; the scheduler itself launches nothing

The run is placed through `pkg/scheduler/placement` with the job as the group
