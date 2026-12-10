# Service jobs

> **Status: NORMATIVE** · Scope: go-quicbaas · Last verified: 2026-12-10
> Conflicts with this document are defects. Fix them here first.

## Scope

A unit that runs to completion. Completions, parallelism and a retry limit are declared in the manifest; a schedule binds the job to the shipped scheduler's cron and delayed jobs.

## Acceptance

A job unit runs to its declared completions with its parallelism and retry limit, and a schedule on the scheduler starts it
