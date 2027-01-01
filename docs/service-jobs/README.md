# Service jobs

> **Status: NORMATIVE** · Last verified: 2027-01-01
> Conflicts with this document are defects. Fix them here first.

## Scope

A unit that runs to completion. Completions, parallelism and a retry limit are declared in the manifest; a schedule binds the job to the scheduler's cron and delayed jobs through a built-in handler. The scheduler stays a firing engine: the service plane places and starts the job unit and concludes the run from the unit's exit.

## Acceptance

This feature is done when all of the following hold.

A job unit runs to its completions with parallelism and a retry limit; a scheduler job with the built-in `service-job` handler starts it and records the unit's result as the run's result; the scheduler itself launches nothing

The run is placed through `pkg/scheduler/placement` with the job as the group

## Manifest

A job manifest is a service manifest, signed the same way, with the fields below. It declares no ports: a job is never registered under a name. `pkg/serviceplane/job.go` has the signed `JobManifest`, `SignJob`, `VerifyJob` and the job's `PlacementRequest`.

| Field | Default | Meaning |
|---|---|---|
| `completions` | 1 | Instances that must exit zero for the run to succeed |
| `parallelism` | 1 | Instances that run at once, at most `completions` |
| `backoff_limit` | 6 | Failed instances the run survives; one more fails it, and 0 fails it at the first |
| `active_deadline_seconds` | none | The run fails if it is still going this long after its start |
| `schedule` | none | A cron expression of five fields, or a descriptor such as `@hourly` or `@every 10m`; without one the job runs once, when it is deployed |
| `restart_policy` | `OnFailure` | Where a failed instance is retried: `OnFailure` on the placement it held, `Never` under a new workload ID, placed anew |

An explicit 0 for `completions`, `parallelism` or `active_deadline_seconds` is refused, as is an explicit null or a repeated key for any of the four limits.

## Runs

- Deploying a job files one scheduler job for it, and undeploying deletes it. The built-in `service-job` handler (`pkg/scheduler/handlers/service_job.go`) runs it through `RunJob`, which is in `pkg/serviceplane/job_run.go` with `DeployJob`, `UndeployJob`, `GetJob` and `ListJobs`. The scheduler API refuses to create, update or trigger a `service-job` job.
- Each firing is one run. A run that succeeds is the scheduler execution's `result`, as JSON, with each instance's node and exit code. A run that fails is the execution's `error`, with the counts and the exit codes.
- Each instance is placed in the job's tenant with the job's full name (`<name>.<namespace>`, the namespace being `default` when the manifest gives none) as the group. Its placement is released when nothing more is to run on it. The tenant needs a placement node registered under the name of the host that is to launch the instance; a run no node can take fails.
- Each node launches the instances placed on it, and reads their exits, every five seconds.
- An instance whose node is lost (its placement lease expired, or the node registered again) counts as failed. Its placement is released, and its retry is placed anew under either restart policy. A node that returns halts what it still runs of it; the run's result does not change.

## Verbs

`quicbaas services job deploy|undeploy|get|list`, over gRPC, REST (under `/api/v1/services/jobs`), QUIC and MCP. Deploy and undeploy take `services:deploy`; get and list take `services:control`. `quicbaas scheduler job history <id>` shows the runs, where the ID is the job record's `scheduler_job`, and `quicbaas scheduler placement list --group <full name>` shows the placements of a run that is going.

## Known limits

- A run is driven by the node whose scheduler fired it. If that node dies, the run stays running on its record, and a scheduled job starts no further run until it is undeployed and deployed again.
- A node that dies while a job is being deployed can leave a scheduler job that no undeploy finds. It is deleted through the scheduler API.
- A job and a service of one tenant with the same name share their grants: undeploying the job revokes them for both.

## Tests

`make integration-test-service-jobs` runs the CLI against a real node over each network transport. The container engine is a stub, so no real container runs. Node loss is covered by unit tests in `pkg/serviceplane`.
