# Scheduler — API

> **Status: NORMATIVE** · Last verified: 2026-12-23
> Every scheduler capability on every transport, with permissions. Feature folder: `docs/scheduler/`.

## Transport matrix

- **QUIC** sends the REST route over HTTP/3.
- **Unix** serves the gRPC service on a Unix socket.
- **gRPC** is `quicbaas.scheduler.v1.SchedulerService`
  (`api/proto/scheduler.proto`).
- **MCP** names have the prefix `quicbaas_scheduler_`.
- **SDK** methods are on `Async().Scheduler()` (package
  `sdk/go/client/scheduler`) and also run on the embedded transport.
  `ListRemoteRuns` and `CompleteRemoteRun` are on `NewRemoteRunClient`.

| SDK method | REST and QUIC | gRPC and Unix | MCP | Permission |
|---|---|---|---|---|
| `CancelJob` | `POST /api/v1/scheduler/jobs/{id}/cancel` | `CancelJob` | `cancel_job` | `scheduler:cancel` |
| `CompleteRemoteRun` | `POST /api/v1/scheduler/remote-runs/complete` | `CompleteRemoteRun` | `complete_remote_run` | `scheduler:trigger` |
| `CreateJob` | `POST /api/v1/scheduler/jobs` | `CreateJob` | `create_job` | `scheduler:create` |
| `DeleteJob` | `DELETE /api/v1/scheduler/jobs/{id}` | `DeleteJob` | `delete_job` | `scheduler:delete` |
| `GetJob` | `GET /api/v1/scheduler/jobs/{id}` | `GetJob` | `get_job` | `scheduler:read` |
| `GetJobHistory` | `GET /api/v1/scheduler/jobs/{id}/history` | `GetJobHistory` | `job_history` | `scheduler:history` |
| `GetStatus` | `GET /api/v1/scheduler/status` | `GetSchedulerStatus` | `status` | `scheduler:status` |
| `ListJobs` | `GET /api/v1/scheduler/jobs` | `ListJobs` | `list_jobs` | `scheduler:list` |
| `ListRemoteRuns` | `GET /api/v1/scheduler/remote-runs` | `ListRemoteRuns` | `list_remote_runs` | `scheduler:read` |
| `PauseJob` | `POST /api/v1/scheduler/jobs/{id}/pause` | `PauseJob` | `pause_job` | `scheduler:pause` |
| `ResumeJob` | `POST /api/v1/scheduler/jobs/{id}/resume` | `ResumeJob` | `resume_job` | `scheduler:resume` |
| `TriggerJob` | `POST /api/v1/scheduler/jobs/{id}/trigger` | `TriggerJob` | `trigger_job` | `scheduler:trigger` |
| `UpdateJob` | `PUT /api/v1/scheduler/jobs/{id}` | `UpdateJob` | `update_job` | `scheduler:update` |
| `CordonNode` | `POST /api/v1/scheduler/nodes/{id}/cordon` | `CordonNode` | `cordon_node` | `placement:manage` |
| `DeregisterNode` | `DELETE /api/v1/scheduler/nodes/{id}` | `DeregisterNode` | `deregister_node` | `placement:manage` |
| `DrainNode` | `POST /api/v1/scheduler/nodes/{id}/drain` | `DrainNode` | `drain_node` | `placement:manage` |
| `GetNode` | `GET /api/v1/scheduler/nodes/{id}` | `GetNode` | `get_node` | `placement:read` |
| `GetPlacement` | `GET /api/v1/scheduler/placements/{id}` | `GetPlacement` | `get_placement` | `placement:read` |
| `ListNodes` | `GET /api/v1/scheduler/nodes` | `ListNodes` | `list_nodes` | `placement:read` |
| `ListPlacements` | `GET /api/v1/scheduler/placements` | `ListPlacements` | `list_placements` | `placement:read` |
| `Place` | `POST /api/v1/scheduler/placements` | `Place` | `place` | `placement:place` |
| `RegisterNode` | `POST /api/v1/scheduler/nodes` | `RegisterNode` | `register_node` | `placement:manage` |
| `Release` | `DELETE /api/v1/scheduler/placements/{id}` | `Release` | `release` | `placement:place` |
| `RenewNode` | `POST /api/v1/scheduler/nodes/{id}/renew` | `RenewNode` | `renew_node` | `placement:manage` |
| `UncordonNode` | `POST /api/v1/scheduler/nodes/{id}/uncordon` | `UncordonNode` | `uncordon_node` | `placement:manage` |

No transport is missing a method. Addresses, TLS and credentials are the same
as for every other API: see
[the multi-protocol API](../multiprotocol-api/architecture.md).

**Tenant.** Every call acts in the tenant the request is authenticated for. The
per-job routes accept a `tenant_id` query value; naming another tenant is
refused for every caller.

## Jobs

### Create

`POST /api/v1/scheduler/jobs`

```json
{
  "name": "nightly",
  "type": "recurring",
  "schedule": "0 2 * * *",
  "handler": "remote:reports.nightly",
  "payload": {"format": "csv"},
  "timeout_seconds": 60,
  "max_retries": 3
}
```

| Field | Meaning |
|---|---|
| `name`, `type`, `handler` | Required. `type` is `one-shot`, `recurring` or `delayed`. |
| `schedule` | Required for `recurring`: minute, hour, day of month, month, day of week, or a descriptor such as `@every 5m` or `@daily`. |
| `execute_at` | Required for `one-shot`: RFC 3339 time. |
| `delay_seconds` | Required for `delayed`. `delay` takes nanoseconds instead. |
| `payload` | Any JSON value; the handler receives it as is. |
| `timeout_seconds` | Limit for one run (server default 30). `timeout` takes nanoseconds instead. |
| `max_retries` | Runs of one firing before it fails, the first included. 0 means the server default, 3. |
| `description`, `priority`, `labels` | Stored and returned. |
| `node_affinity` | Runs the job only on that node. No response returns it. |
| `owner_type`, `owner_id`, `target_tenant_id` | See [ownership](architecture.md#ownership-model). |

The answer is 201 with `{"job": Job, "timestamp"}`. A platform handler,
`kms.grace_period` or `service-job` is refused with 403. A handler name nobody registered is
accepted; the job then fails when it fires.

### Job

The fields above except `node_affinity`, with `timeout` and `delay` in
nanoseconds, and `id` (a number), `created_by`, `status`, `last_run`, `next_run`,
`run_count`, `fail_count`, `last_error`, `created_at` and `updated_at`. `status`
is `pending`, `running`, `completed`, `failed`, `paused` or `canceled`.

### Other job calls

| Call | Request | Response |
|---|---|---|
| Get | none | `{"job", "timestamp"}` |
| Update | `name`, `description`, `schedule`, `execute_at`, `handler`, `payload`, `priority`, `timeout_seconds`, `max_retries`, `labels`; an empty or zero field keeps its value | `{"job", "timestamp"}` |
| Delete | query `force=true` deletes a running job too | `{"job_id", "deleted", "timestamp"}` |
| List | query `owner_type`, `owner_id`, `target_tenant_id`, `status`, `handler`, `limit` (1 to 1000), `cursor` | `{"jobs", "next_cursor", "has_more", "total_count", "timestamp"}`; `total_count` counts this page |
| Trigger | a pending job only; resume a paused job first | `{"job_id", "status", "timestamp"}`; `status` is the status before the run |
| Pause | a pending job only | `{"job_id", "old_status", "new_status", "timestamp"}` |
| Resume | a paused job only | as pause |
| Cancel | `{"reason"}`, stored in `last_error`; not a running job | as pause |
| History | query `limit` (default 100, at most 1000), `cursor` | `{"executions", "next_cursor", "has_more", "timestamp"}` |
| Status | none | `{"running", "stats", "timestamp"}` |

An execution has `id`, `job_id`, `status`, `started_at`, `ended_at`, `duration`,
`error`, `output` and `result`. `output` is the handler's text message
(`JobResult.Message`). `result` is the handler's output bytes
(`JobResult.Output`): base64 in JSON, `bytes` in the gRPC `JobExecution`, and
absent when the run produced none. The message is never copied into `result`.
To read the next page of a history, pass its `next_cursor` as `cursor`; a cursor
the job's history does not hold is refused. `has_more` is true whenever the page
is full, so the page after it can be empty.
`stats` has
`job_count`, `running_jobs`, `success_count`, `failure_count`, `last_tick_time`
and `started_at`, and describes the engine of the node that answers.

MCP differs from REST in three ways: `payload` is base64, `delay` and `timeout`
are duration strings such as `24h`, and `list_jobs` also filters on `labels`.

## Remote runs

A worker outside the server runs the jobs whose handler starts with `remote:`.
See [remote handlers](architecture.md#remote-handlers).

- `GET /api/v1/scheduler/remote-runs?handler=remote:a&handler=remote:b` returns
  `{"runs", "timestamp"}`. A run has `job_id`, `firing`, `started_at`, `name`,
  `handler`, `payload` and `deadline`.
- `POST /api/v1/scheduler/remote-runs/complete` takes
  `{"run": {"job_id", "firing", "started_at"}, "message", "output", "error"}` with
  `output` in base64. Send the run's times back unchanged. A non-empty `error`
  fails the run. A run that is no longer open is refused.

The SDK's `scheduler.NewWorker` does both calls in a loop.

## Error responses

| Condition | HTTP | gRPC |
|---|---|---|
| Malformed body, job ID or missing required field | 400 | InvalidArgument |
| No such job | 404 | NotFound |
| No tenant, another tenant, or a reserved handler | 403 | PermissionDenied |
| Schedule, time or delay the job type does not allow | 400 | InvalidArgument |
| An operation the job's status does not allow, for example resuming a job that is not paused | 409 | InvalidArgument |
| Engine stopped | 503 | Unavailable |
| Store lost its leader (retry) | 503 | Unavailable |
| Scheduler not enabled | 500 | Unavailable |

On REST a 500 carries a fixed sentence; the server log has the cause.

## Workload Placement API

Placement shares the `quicbaas.Scheduler` service and the `SchedulerService`
gRPC service with the job API, with its own permission family:

| Permission | Verbs | Built-in roles |
|---|---|---|
| `placement:read` | `GetNode`, `ListNodes`, `GetPlacement`, `ListPlacements` | Admin, Operator |
| `placement:place` | `Place`, `Release` | Admin, Operator |
| `placement:manage` | `RegisterNode`, `RenewNode`, `DeregisterNode`, `CordonNode`, `UncordonNode`, `DrainNode` | Admin (node agents hold a custom role naming it) |

Every call is scoped to the authenticated request's tenant.

### Types

The JSON shapes are the `pkg/scheduler/placement` types; the SDK aliases them
(`scheduler.NodeFacts`, `NodeInfo`, `PlacementRequest`, `Placement`,
`PlaceResult`, `PlacementFilter`, `Constraint`, `AffinityTerm`,
`SpreadConstraint`) and re-exports them at the SDK root as `PlacementNodeFacts`,
`PlacementNodeInfo`, `PlacementRequest`, `Placement`, `PlaceResult`, ….

```json
// RegisterNode request (REST body; SDK scheduler.RegisterNodeRequest)
{"facts": {"node_id": "n1", "capacity": {"cpu_millis": 8000}, "labels": {"arch": "arm64", "zone": "a"}},
 "ttl_seconds": 30}

// NodeInfo
{"facts": {...}, "status": {"unschedulable": false, "draining": false},
 "lease_id": 7587, "ttl_seconds": 30, "allocated": {"cpu_millis": 2000},
 "placements": 1, "registered_at": "2030-01-01T00:00:00Z"}

// PlacementRequest
{"workload_id": "web-1", "group": "web", "resources": {"cpu_millis": 500},
 "constraints": [{"key": "arch", "operator": "In", "values": ["arm64"]}],
 "affinity": [{"group": "cache", "weight": 50}],
 "anti_affinity": [{"group": "web", "required": true}],
 "spread": {"topology_key": "zone", "max_skew": 1, "required": true},
 "strategy": "binpack"}

// PlaceResult
{"placement": {"workload_id": "web-1", "group": "web", "node_id": "n1",
  "resources": {"cpu_millis": 500}, "score": 31.25,
  "created_at": "2030-01-01T00:00:01Z", "orphaned": false},
 "existing": false}
```

Operators are `In`, `NotIn`, `Exists`, `DoesNotExist`; strategies are
`binpack` (default) and `spread`; a preferred term's `weight` is 1–100.

### Responses

| Verb | REST response |
|---|---|
| `RegisterNode`, `GetNode`, `CordonNode`, `UncordonNode` | `NodeInfo` |
| `ListNodes` | `{"nodes": [NodeInfo]}` |
| `RenewNode` | `{"node_id", "renewed"}` |
| `DeregisterNode` | `{"node_id", "deregistered"}` |
| `DrainNode` | `{"node_id", "placements": [Placement]}` |
| `Place` | `PlaceResult` |
| `GetPlacement` | `Placement` |
| `ListPlacements` (query `node_id`, `group`) | `{"placements": [Placement]}` |
| `Release` | `{"workload_id", "released"}` |

gRPC messages carry the prefix `Placement` and times as `*_unix_nanos`. The MCP
tool `quicbaas_scheduler_register_node` takes `node_id`, `capacity`, `labels`
and `ttl_seconds` at the top level; `quicbaas_scheduler_place` takes the
`PlacementRequest` fields.

### Errors

| Condition | Engine type | Code | gRPC | HTTP |
|---|---|---|---|---|
| Malformed request | `InvalidRequestError` | `ErrInvalidInput` | InvalidArgument | 400 |
| Node not live | `NodeNotFoundError` | `ErrNotFound` | NotFound | 404 |
| Workload has no placement | `PlacementNotFoundError` | `ErrNotFound` | NotFound | 404 |
| No node passes the filters (reasons per node in the message) | `NoFeasibleNodeError` | `ErrPreconditionFailed` | FailedPrecondition | 412 |
| Workload already placed on a dead or draining node | `PlacementConflictError` | `ErrPreconditionFailed` | FailedPrecondition | 412 |
| Guarded write lost 16 times | `ContendedError` | `ErrAborted` (retryable) | Aborted | 409 |
| Stored record does not decode | `CorruptRecordError` | `ErrDataLoss` | DataLoss | 500 |

With no placement engine REST answers 503. Do not retry a request that found no
feasible node: an unchanged pool gives the same answer.
