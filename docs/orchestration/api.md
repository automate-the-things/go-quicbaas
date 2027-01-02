# Orchestration — API

> **Status: NORMATIVE** · Last verified: 2026-12-23
> Every capability of the orchestration engine on every transport, with
> permissions, and the list-paging contract. Feature folder:
> `docs/orchestration/`.

Projects, pooled accounts, the agent catalog and the SDLC module are in
[../software-factory/api.md](../software-factory/api.md); the fleet registry
and node enrollment are in [../agent-fleet/api.md](../agent-fleet/api.md). They
all share the list-paging contract below.

## List paging, sorting and search

Every list endpoint below takes the same four parameters and answers with the
same envelope.

| Parameter | Type | Default | Meaning |
|---|---|---|---|
| `limit` | int | 25 | Page size. Capped at 100 — a larger request is served the cap, not refused. `limit=0` and an absent `limit` both mean 25. |
| `offset` | int | 0 | Records to skip. |
| `sort` | string | the endpoint's natural order | `<field>` or `<field>:desc` (`:asc` is accepted too). The field must be one the endpoint documents below; anything else is **400** with a typed error naming the field and the allow-list. |
| `q` | string | — | Case-insensitive substring match over the endpoint's documented text fields. |

`limit` or `offset` that is not a non-negative number is a **400** naming the
parameter. Every filter COMPOSES with search and with paging, and `total`
counts the intersection rather than the page.

An unknown filter value is not an error. It matches nothing, and the answer is
an empty page. Two cases are a **400** instead:

- a `statuses` value that is not a known state; the error names the value and
  lists the states;
- a `sort` field outside the endpoint's allow-list.

`?status=` on the sessions listing likewise refuses a lifecycle state the
daemon does not have.

The response keeps the records under the key it always used and adds the
envelope beside it:

```json
{
  "jobs": [ ... ], "total": 1987, "limit": 25, "offset": 50, "next_offset": 75,
  "facets": {
    "state":      { "executing": 12, "completed": 1870, "failed": 105 },
    "runner":     { "sdlc": 1400, "triage": 500, "review": 87 },
    "project_id": { "project-1": 1987 },
    "agent_id":   { "agent-1": 900, "agent-2": 1087 }
  }
}
```

- `total` is the count AFTER filters and search, BEFORE paging.
- `limit` and `offset` are the values the server APPLIED, which is not always
  what was asked for.
- `next_offset` is ABSENT on the last page. Its absence is how a client knows
  it has reached the end; do not compute it from `total`. Over gRPC it is `0`.
- `facets` is what a filter bar renders beside each choice — see below.

The fleet listing also keeps its `count`, which is the number of records in
that response — `total` is how many matched.

### Per-endpoint fields

| Endpoint | Natural order | `sort` fields | `q` searches | Filters | Facets |
|---|---|---|---|---|---|
| `GET /api/v1/orchestrator/jobs` | `started_at:desc` | `agent_id`, `description`, `job_id`, `runner`, `started_at`, `state`, `task_id`, `updated_at` | job id, description, runner, state, task id | `task_id`, `runner`, `project_id`, `agent_id`, `statuses` (comma-separated), `job_ids` (comma-separated) | `state`, `runner`, `project_id`, `agent_id` |
| `GET /api/v1/orchestrator/tasks` | `created_at:desc` | `agent_id`, `attempts`, `created_at`, `id`, `project_id`, `status`, `subject`, `updated_at` | id, subject, status, project id | `statuses` (comma-separated), `project_id`, `agent_id`, `job_id`, `auto_spawn` (`true`/`false`), `source_kind` + `source_ref` (together — see below), `team_name`, `assigned_to`, `created_by`, `status` | `status`, `project_id`, `agent_id` |
| `GET /api/v1/orchestrator/sessions` | `created_at` (**oldest first**) | `agent_id`, `backend`, `created_at`, `last_activity`, `model`, `project_id`, `runner`, `session_id`, `state` | session id, backend, model, state | `backend`, `status`, `project_id`, `job_id`, `runner`, `agent_id` | `backend`, `state`, `runner`, `agent_id` |
| `GET /api/v1/orchestrator/backends` | `name` | `default_model`, `name`, `type` | name, type, default model | `tenant_id` | — |
| `GET /api/v1/orchestrator/runners` | `name` | `name` | runner name, state, label | — | — |
| `GET /api/v1/fleet` | `registered_at:desc` | `backend`, `host`, `id`, `last_seen`, `name`, `registered_at`, `status` | id, name, and every backend it serves (primary + capabilities) | `status`, `backend` (membership — see below), `host`, `node_type` | `status`, `backend` |
| `GET /api/v1/orchestrator/workflows` | `name` (workflows carry no timestamp) | `mode`, `name`, `project_id` | name, which is also the identifier | `project_id`, `mode` | `project_id`, `mode` |
| `GET /api/v1/orchestrator/tasks/{taskID}/artifacts` | `name` | `kind`, `mime_type`, `name`, `size` | name, kind, MIME type | `tenant_id`, task id path segment | — |
| `GET /api/v1/projects` | `created_at:desc` | `autonomous`, `created_at`, `id`, `name`, `updated_at` | id, name | `tenant_id` (required), `autonomous` (`true`/`false`) | `autonomous` |
| `GET /api/v1/agent-accounts` | `created_at:desc` | `created_at`, `display_name`, `id`, `provider`, `status`, `updated_at` | id, display name, provider | `provider`, `status`, `project_id` | `provider`, `status` |
| `GET /api/v1/orchestrator/attention` | `status_changed_at` (**oldest first**) | `id`, `kind`, `project_id`, `status_changed_at`, `subject` | id, subject, project name, issue ref, question, recommendation, message | `project_id`, `kind` | `project_id`, `kind` |

Three filters name something the record itself does not carry. The server
resolves them for the listing:

- `agent_id` on the tasks listing is the fleet node of the task's latest
  attempt. Each task row in a paged answer carries it.
- `job_id` on the tasks listing finds the task whose latest attempt runs as
  that job. A concluded attempt does not match.
- `runner` and `agent_id` on the sessions listing come from the session's job.

**`source_kind` and `source_ref` on the tasks listing** ask which task holds
one source reservation, for example "which task adopted `owner/repo#12`". The
answer is one key lookup. A source is reserved per project, so `project_id`
says where to look; without it the unscoped reservation is read. Set both or
neither: one alone, or a kind that no source registered, is a 400
(`InvalidArgument` over gRPC). A source nobody holds gives an empty page.

**`backend` on the fleet listing is membership, not equality.** A daemon
started with `--backends acp` (the group) serves claude, codex and opencode from one
record; `?backend=codex` matches it, and the `backend` facet counts it under
each backend it serves.

**Every fleet node record carries `backends`**: each name the node is
matched on, primary backend first, then each capability, each name once.
It is `[]` for a node that serves nothing, never `null`.

### Facets

Every list response carries a `facets` block: per faceted field, how many
records carry each value.

```json
"facets": { "status": { "pending": 12, "completed": 30 }, "project_id": { … } }
```

The counts cover the records that the search left, before the facet filters
narrow them. So each count says how many records that choice would give, and
`total` is the number selected. A value no record carries is absent, and an
empty field is not counted.

`job_ids` on the jobs listing reads the named jobs by key, not by a scan.
`auto_spawn` on the tasks listing takes `true` (dispatched at once) or `false`
(queued for a claim); absent means both, and any other value is a **400**.

### The session row says which role it played

Each record of `GET /api/v1/orchestrator/sessions` carries `job_id` — the
orchestration job the session works for — `runner`, the job runner that drove
it (such as `sdlc`, or `workflow` for the engine's own), and
`agent_id`, the fleet node it ran on. All three are omitted for a session
that belongs to no job, and `runner`/`agent_id` are omitted when the job is no
longer on record.

### The job row names its forge issue

Each record of `GET /api/v1/orchestrator/jobs` carries `source` — the origin of
the TASK the job is an attempt at, in the task's own shape
(`{kind, ref, url}`), so `source.ref` reads `owner/repo#12` for a
job adopted from a forge issue. It is omitted for a job bound to no task, for a
task that records no origin, and for a task the server cannot read.

The listing and `GET /api/v1/orchestrator/jobs/{jobID}` both carry it, on every
transport. gRPC has it as `source` on `OrchestratorJobSummary` and
`OrchestratorGetJobStatusResponse`.

### Paging on the other transports

- **gRPC and Unix.** The list requests carry `limit`, `offset`, `sort`, `q` and
  the endpoint's filters, and the responses carry the envelope and `facets`. A
  negative `limit` or `offset`, or an unknown sort field, is `InvalidArgument`.
  `ListTasksResponse.total_count` equals `total`, and
  `ListFleetNodesResponse.count` is the size of the page.
- **MCP.** The list tools take the same argument names and return the same
  envelope. `project_list` and `quicbaas_agent_account_list` do so too.
- **Go SDK.** List requests embed `page.Params` and responses embed
  `page.Envelope` (`sdk/go/client/page`).

### TypeScript SDK

One params type and one envelope type for every listing (`sdk/typescript/src/page.ts`):

```ts
import type { PageParams, PageResult } from '@quicbaas/sdk';

const page = await client.orchestrator.listJobsPage(tenantID, {
  limit: 25, offset: 50, sort: 'started_at:desc', q: 'wire',
  statuses: ['executing'], runner: 'sdlc',
  agent_id: 'agent-1',
});
page.items; page.total; page.limit; page.offset; page.next_offset;
page.facets?.['state']?.['failed'];
```

| Verb | Params | Endpoint |
|---|---|---|
| `orchestrator.listJobsPage(tenantID, page?)` | `JobPageParams` (`task_id`, `runner`, `project_id`, `agent_id`, `statuses[]`, `job_ids[]`) | jobs |
| `orchestrator.listTasksPage(tenantID, page?)` | `TaskPageParams` (`status`, `statuses[]`, `project_id`, `agent_id`, `job_id`, `team_name`, `assigned_to`, `created_by`, `auto_spawn`, `source_kind`, `source_ref`) | tasks |
| `orchestrator.listSessionsPage(tenantID, page?)` | `SessionPageParams` (`backend`, `status`, `project_id`, `job_id`, `runner`, `agent_id`) | sessions |
| `orchestrator.listFleetNodesPage(tenantID, page?)` | `FleetNodePageParams` (`host`, `status`, `node_type`, `backend`, `model`) | nodes |
| `orchestrator.listWorkflowsPage(tenantID, page?)` | `WorkflowPageParams` (`project_id`, `mode`) | workflows |
| `orchestrator.listAttention(tenantID, page?)` | `AttentionPageParams` (`project_id`, `kind`) | attention |
| `projects.listProjectsPage(tenantID, page?)` | `ProjectPageParams` (`autonomous`) | projects |
| `accounts.listAccountsPage({tenant_id, …})` | `AccountPageParams` (`provider`, `status`, `project_id`) | accounts |

`PageResult.items` holds the records of every listing. `PageResult.facets` is
undefined when the transport could not page. The methods without `Page` in the
name send no `limit`, so they return the first 25 records at most.

A transport that cannot page answers its whole set as one page. The desktop
(Wails) transport does this, and so do the orchestrator `*Page` verbs over MCP.
An answer with no records key is a `MalformedPageError`, not an empty page.

### TypeScript transports: projects, sdlc, accounts

What each `sdk/typescript` transport does with `client.projects`, `client.sdlc`
and `client.accounts`. Every verb of a family that a
transport cannot carry rejects with `TransportNotSupportedError`.

| Transport | projects | sdlc | accounts | How / why not |
|---|---|---|---|---|
| REST | yes | yes | yes | `/api/v1/projects`, `/api/v1/sdlc`, `/api/v1/agent-accounts`. |
| QUIC | no | no | no | The server serves REST over HTTP/3 on the REST port, but Node's `fetch` does not negotiate HTTP/3, so the client refuses every call. |
| MCP | yes, with refusals | yes | yes, with one refusal | `project_*`, `sdlc_*` and `quicbaas_agent_account_*` tools on one Streamable HTTP session. `credential.expires_at` (RFC 3339) reaches create and rotation. Refused because the tool does not read the argument: `createProject` with non-empty `metadata`, `updateProject` with any `metadata` (`{}` would mean "clear"), `updateProject` with `clear_description`, `listProjectsPage` with `autonomous`, `listAccountsPage` with `status`. |
| gRPC-Web | no | no | no | The server serves native gRPC only (no gRPC-Web endpoint), and the SDK has no gRPC-Web client library. |
| Unix | no | no | no | The Unix transport is gRPC over `AF_UNIX`; the TypeScript SDK has no Node gRPC client or generated stubs. |
| Wails | no | no | no | The desktop app exposes no Wails binding for these families. Use the REST transport against the embedded server. |

The TypeScript QUIC and Unix transports refuse every other family too,
including `orchestrator`, `auth` and `connection`. The server does serve the
orchestrator over QUIC and Unix; the gap is in the TypeScript client.
`deployFleetNode` rejects with `DeployNotSupportedError` on every transport
except REST.

### TypeScript MCP transport: orchestrator

`McpClient.orchestrator` calls the server's `quicbaas_orchestrator_*`,
`quicbaas_fleet_*` and `quicbaas_sdlc_worker_image*` tools on the same session
as the families above. A verb it does not call, or an argument the tool does
not read, rejects with `TransportNotSupportedError`; a tool failure
is `McpError`.

| Area | Wired verbs | Refused by the client | Refused arguments |
|---|---|---|---|
| Jobs | `listJobs`, `getJobStatus`, `startJob`, `cancelJob` | `subscribeJobEvents` (no streaming tool) | `startJob`: `workflow_name`, `workflow_file`, `poll_interval`. `tenant_id` is not sent: the tool runs under the caller's tenant. |
| Fleet | `listFleetNodes`, `getFleetNode`, `registerFleetNode`, `removeFleetNode`, `disableFleetNode`, `enableFleetNode` | `listBackendModels`; `deployFleetNode` is `DeployNotSupportedError` | `listFleetNodes`: `model`. `registerFleetNode`: `model`, `metadata`. |
| Sessions | `listSessions`, `spawnSession`, `promptSession`, `closeSession`, `rotateSessionAccount`, `getSessionHistory`, `getSessionConversation` | `subscribeSession` (no streaming tool) | `spawnSession`: `env`, `sandboxed`. The session tools require `tenant_id`, so pass it on `promptSession`, `closeSession` and `rotateSessionAccount`. `promptSession` answers the asynchronous turn acknowledgement, as REST's 202 does. |
| Spend and cost | `getSpendReport`, `getTenantSpendPolicy`, `setTenantSpendPolicy`, `getCostSettings`, `setCostSettings` | — | — |
| Backends, runners, health | `listBackends`, `listRunners` (every page), `healthCheck` | — | — |
| Inference | `inference` | `inferenceStream` (no streaming tool) | `host_affinity_strict` |
| Workflows | `listWorkflows` | `createWorkflow`, `getWorkflow`, `updateWorkflow`, `deleteWorkflow` | — |
| Tasks and attention | `createTask`, `readmitTask`, `deleteTask`, `listAttention`, `resolveAttention` | `listTasks`, `getTask`, `claimTask`, `completeTask`, `decomposeTask` (the decompose tool splits free text, not a stored task) | `createTask`: `host_affinity_strict`. |
| Worker image | `getWorkerImageStatus`, `refreshWorkerImage` | — | — |

The server has tools for models, workflow definitions and the refused task
verbs (see [MCP tools](#mcp-tools-reference)); this client does not call them.

`createTask` over MCP returns `0` for the times and the `version`, because the
tool does not return them. A task that was saved but could not be dispatched is
an `McpError`.

## Transports

| Transport | What it carries |
|---|---|
| REST | The routes below |
| gRPC | `quicbaas.orchestrator.v1.OrchestratorService` |
| Unix | The gRPC service over a Unix socket |
| QUIC | The REST routes over HTTP/3, on the UDP side of the REST port, with TLS. The Go SDK uses it; the TypeScript client does not implement it |
| MCP | The tools below, built with the `mcp` tag |
| Embedded | The Go SDK calls the service in process |

Every call is limited to the caller's tenant.

### Capability matrix

The gRPC column holds for Unix too, and the REST column for QUIC. The Go SDK
verb in `sdk/go/client/orchestrator` works over REST, QUIC, gRPC, Unix, MCP (when
the row has a tool) and embedded. Paths marked
with `…` start with `/api/v1/orchestrator`. MCP tools marked with `…` start with
`quicbaas_orchestrator_`. Permissions have the prefix `orchestrator:` unless
they contain a colon.

| Capability | REST | gRPC | MCP | Go SDK verb | Permission |
|---|---|---|---|---|---|
| Discover projects in a directory | `POST …/discover` | `MISSING` | `…discover` | `MISSING` | `discover` |
| Register, list discovered projects | `MISSING` | `MISSING` | `…register`, `…list` | `MISSING` | `agent_register`, `list` |
| Broadcast on a channel | `MISSING` | `MISSING` | `…broadcast` | `MISSING` | `broadcast` |
| Agent cache | `MISSING` | `MISSING` | `…cache_put`, `…cache_get` | `MISSING` | `cache_write`, `cache_read` |
| Health | `GET …/health` | `Health` | `…health` | `Health` | `health` |
| List backends | `GET …/backends` | `ListBackends` | `…list_backends` | `ListBackends` | `backend_list` |
| List a backend's models | `GET /api/v1/fleet/{nodeID}/backends/{backendName}/models` | `ListBackendModels` | `…list_backend_models` | `ListBackendModels` | `backend_list` |
| List job runners | `GET …/runners` | `ListRunners` | `…list_runners` | `ListRunners` | `status` |
| Stateless inference | `POST …/inference` | `Inference`, `InferenceStream` (stream) | `…inference` | `Inference`, `InferenceStream` | `inference` |
| Spawn a session | `POST …/sessions` | `SpawnSession` | `…spawn` | `SpawnSession` | `spawn` |
| List sessions | `GET …/sessions` | `ListSessions` | `…list_sessions` | `ListSessions` | `list` |
| Session status | `GET …/sessions/{sessionID}` | `SessionStatus` | `…status` | `SessionStatus` | `status` |
| Prompt a session | `POST …/sessions/{sessionID}/prompt` | `PromptSession` | `…prompt` | `PromptSession` | `prompt` |
| Close a session | `DELETE …/sessions/{sessionID}` | `CloseSession` | `…close` | `CloseSession` | `close` |
| Move a session to another account | `POST …/sessions/{sessionID}/rotate-account` | `RotateSessionAccount` | `…rotate_account` | `RotateSessionAccount` | `spawn` |
| Follow a session's events | `GET …/sessions/{sessionID}/events` (server-sent events) | `SubscribeSessionEvents` (stream) | `MISSING` | `SubscribeSessionEvents` | `status` |
| Page a session's events | `GET …/sessions/{sessionID}/events` with `Accept: application/json` and the query `follow=false`, `from`, `limit` | `SubscribeSessionEvents` with `follow=false`; the client applies the limit | `…session_history` | `GetSessionHistory` | `status` |
| Read a session's conversation | `GET …/sessions/{sessionID}/history` | `GetSessionConversation` | `…session_conversation` | `GetSessionConversation` | `status` |
| Start a job | `POST …/jobs` | `StartJob` | `…start_job` | `StartJob` | `job_start` |
| List jobs | `GET …/jobs` | `ListJobs` | `…list_jobs` | `ListJobs` | `status` (REST), `job_list` |
| Job status | `GET …/jobs/{jobID}` | `GetJobStatus` | `…get_job_status` | `GetJobStatus` | `status` (REST), `job_read` |
| Follow a job's events | `GET …/jobs/{jobID}/events` | `SubscribeJobEvents` (stream) | `MISSING` | `SubscribeJobEvents` | `status` (REST), `job_read` |
| Start a child job | `POST …/jobs/{jobID}/children` | `SpawnChildJob` | `…spawn_child_job` | `SpawnChildJob` | `job_start` |
| Cancel a job | `DELETE …/jobs/{jobID}` | `CancelJob` | `…cancel_job` | `CancelJob` | `close` (REST), `job_cancel` |
| Create a task | `POST …/tasks` | `CreateTask` | `…task_create` | `CreateTask` | `task_create` |
| List tasks | `GET …/tasks` | `ListTasks` | `…list_tasks` | `ListTasks` | `status` (REST), `task_list` |
| Read a task | `GET …/tasks/{taskID}` | `GetTask` | `…task_get` | `GetTask` | `status` (REST), `task_read` |
| Claim a task | `POST …/tasks/{taskID}/claim` | `ClaimTask` | `…task_claim` | `ClaimTask` | `task_claim` |
| Complete a task | `POST …/tasks/{taskID}/complete` | `CompleteTask` | `…task_complete` | `CompleteTask` | `task_complete` |
| Block a task | `POST …/tasks/{taskID}/block` | `BlockTask` | `…task_block` | `BlockTask` | `task_block` |
| Readmit a task | `POST …/tasks/{taskID}/readmit` | `ReadmitTask` | `…task_readmit` | `ReadmitTask` | `task_readmit` |
| Delete a task | `DELETE …/tasks/{taskID}` | `DeleteTask` | `…task_delete` | `DeleteTask` | `task_create` |
| Decompose a task | `POST …/tasks/decompose` | `DecomposeTask` | `…decompose` | `DecomposeTask` | `task_decompose` |
| Submit artifacts | `POST …/tasks/{taskID}/artifacts` | `SubmitTaskArtifacts` | `quicbaas_task_submit_artifacts` | `SubmitTaskArtifacts` | `artifact_submit` |
| List artifacts | `GET …/tasks/{taskID}/artifacts` | `ListTaskArtifacts` | `quicbaas_task_list_artifacts` | `ListTaskArtifacts` | `artifact_read` |
| Read an artifact | `GET …/tasks/{taskID}/artifacts/{name}` | `GetTaskArtifact` | `quicbaas_task_get_artifact` | `GetTaskArtifact` | `artifact_read` |
| List workflows | `GET …/workflows` | `ListWorkflows` | `…list_workflows` | `ListWorkflows` | `workflow_read` |
| Read a workflow | `GET …/workflows/{name}` | `GetWorkflow` | `…get_workflow` | `GetWorkflow` | `workflow_read` |
| Create a workflow | `POST …/workflows` | `CreateWorkflow` | `…create_workflow` | `CreateWorkflow` | `workflow_write` |
| Replace a workflow | `PUT …/workflows/{name}` | `UpdateWorkflow` | `…update_workflow` | `UpdateWorkflow` | `workflow_write` |
| Delete a workflow | `DELETE …/workflows/{name}` | `DeleteWorkflow` | `…delete_workflow` | `DeleteWorkflow` | `workflow_write` |
| Receive agent hooks | `POST …/hooks`, `POST /api/v1/hooks/task-created`, `/task-completed`, `/teammate-idle` | `MISSING` | `MISSING` | `MISSING` | `hook` |
| Push session events from a node | `MISSING` | `PushEvents` | `MISSING` | `MISSING` | `hook` |
| Spend report | `GET …/cost` | `GetSpendReport` | `…cost` | `GetSpendReport` | `spend_report:read` |
| Read the spend policy | `GET …/spend-policy` | `GetTenantSpendPolicy` | `…spend_policy_get` | `GetTenantSpendPolicy` | `status` |
| Set the spend policy | `PUT …/spend-policy` | `SetTenantSpendPolicy` | `…spend_policy_set` | `SetTenantSpendPolicy` | `spend_policy:write` |
| Read the cost settings | `GET …/cost-settings` | `GetCostSettings` | `…cost_settings_get` | `GetCostSettings` | `status` |
| Set the cost settings | `PUT …/cost-settings` | `SetCostSettings` | `…cost_settings_set` | `SetCostSettings` | `cost_settings:write` |
| List what waits for a person | `GET …/attention` | `MISSING` | `…attention_list` | `AttentionList` | `status` (REST), `task_list` |
| Answer it | `POST …/attention/{taskID}/resolve` | `MISSING` | `…attention_resolve` | `AttentionResolve` | `task_readmit` |

Where a permission says "(REST)", REST and QUIC need that one and gRPC, Unix
and MCP need the other. The attention inbox and spend calls are described in
[../software-factory/api.md](../software-factory/api.md) and
[../accounts/api.md](../accounts/api.md#spend-report), and the `/api/v1/fleet`
routes, fleet RPCs and `quicbaas_fleet_*` tools in
[../agent-fleet/api.md](../agent-fleet/api.md#rest).

### Behaviour to know

- **Prompting is asynchronous.** The server accepts the turn and answers with
  `session_id`, `turn_id`, `status` and `sequence`. Follow the session's events
  from that sequence until `turn_completed` or `turn_failed` names the same
  `turn_id`.
- **Session history over gRPC** is `SubscribeSessionEvents` read to its end with
  `follow=false`.
- **`ListBackendModels`** takes a node ID; empty or `any` lets the server pick
  the node. An unknown backend is "not found", and a missing backend name is
  "invalid input". The response has `backend`, `models` (never null) and
  `count`.
- **`ListRunners`** describes the build, not a tenant, so the response is the
  same for every caller. Each runner lists its non-terminal states in order,
  with `state`, `label` and `session_backed`. See
  [job runners](engineering.md#job-runners).
- **Update workflow** takes the name from the route or request, not from the
  definition.

Workflow errors:

| Cause | REST | gRPC | Go SDK |
|---|---|---|---|
| Missing name or definition, or an invalid definition | 400 | `InvalidArgument` | `IsInvalidInput` |
| Unknown workflow | 404 | `NotFound` | `IsNotFound` |
| Create of an existing name | 409 | `AlreadyExists` | `IsConflict` (REST) / `IsAlreadyExists` (gRPC, Unix, embedded) |

## MCP tools reference

The tools are in `pkg/api/mcp/orchestrator_tools.go`,
`orchestrator_cache_tools.go` and `cost_settings_tools.go`. A tool with no
permission mapping in `pkg/api/mcp/authz_qrdb.go` is denied and does not appear
in `tools/list`. MCP has no streaming tool.

| Prefix | Scope | Permission family |
|--------|-------|-------------------|
| `quicbaas_orchestrator_*` | Sessions, jobs, tasks, workflows, cache, cost | `orchestrator:*`, and the cost permissions above |
| `quicbaas_task_*` | Task artifacts | `orchestrator:artifact_*` |
| `quicbaas_fleet_*` | [Fleet nodes](../agent-fleet/api.md#mcp) | `orchestrator:*` |
| `project_*` | [Projects](../software-factory/api.md) | `project:*` |
| `quicbaas_agent_account_*` | [Pooled accounts](../accounts/api.md) | `agent_accounts:*` |

Arguments. The list tools also take `limit`, `offset`, `sort` and `q`. Where
`tenant_id` is optional, the default is the caller's tenant.

| Tool | Required | Optional |
|------|----------|----------|
| `…discover` | `root_path` | |
| `…register` | `name`, `path` | `dependencies`, `default_backend`, `default_model`, `labels` |
| `…list` | | `page_size`, `page_token` |
| `…spawn` | `tenant_id`, `project_id`, and one of `agent_id`, `pool_id`, `backend` | see below |
| `…prompt` | `tenant_id`, `prompt`, and `session_id` or `backend` | `project_id`, `model`, `system_prompt`, `use_rag` |
| `…session_history` | `tenant_id`, `session_id` | `from_sequence`, `limit` (default 256) |
| `…session_conversation` | `tenant_id`, `session_id` | `cursor`, `limit` (default 100, at most 500) |
| `…status`, `…close` | `tenant_id`, `session_id` | |
| `…rotate_account` | `tenant_id`, `session_id` | `reason`, `hold_outgoing`, `available_at` |
| `…list_sessions` | `tenant_id` | `backend`, `status`, `project_id`, `job_id`, `runner`, `agent_id` |
| `…list_backend_models` | `backend_name` | `node_id`, `tenant_id` |
| `…decompose` | `backend`, `task` | `model`, `project_ids`, `use_rag` |
| `…broadcast` | `channel`, `message` | `metadata` |
| `…inference` | `backend`, `prompt` | `model`, `system_prompt`, `host_affinity`, `gpu_required`, `metadata` |
| `…start_job` | `description` | `tenant_id`, `lead`, `lead_agent_id`, `project_id`, `poll_interval`, `workflow_name`, `task_id`, `attempt`, `max_iterations`, `runner`, `prompt_append` |
| `…get_job_status`, `…cancel_job` | `job_id` | `tenant_id` |
| `…list_jobs` | | `tenant_id`, `task_id`, `runner`, `project_id`, `statuses`, `job_ids`, `agent_id` |
| `…spawn_child_job` | `parent_job_id`, and `workflow_id` or `tasks` | `tenant_id`, `caller_agent_id`, `project_id`, `host_affinity`, `host_affinity_strict`, `gpu_required` |
| `…list_tasks` | | `tenant_id`, `status`, `statuses`, `team_name`, `assigned_to`, `created_by`, `project_id`, `auto_spawn`, `agent_id`, `job_id`, `source_kind`, `source_ref` |
| `…task_create` | `subject` | `tenant_id`, `description`, `team_name`, `assigned_to`, `auto_spawn`, `backend`, `gpu_required`, `host_affinity`, `runner`, `prompt_append`, `project_id`, `source` (`kind`, `ref`, `url`), `metadata`, `dependencies`, `priority`, `attempt_budget`, `park` (`kind`, `message`) |
| `…task_get`, `…task_readmit`, `…task_delete` | `task_id` | `tenant_id` |
| `…task_claim` | `task_id`, `agent_id` | `tenant_id` |
| `…task_complete` | `task_id` | `tenant_id`, `result` (`output`, `files`, `metadata`) |
| `…task_block` | `task_id`, `kind`, `reason` | `tenant_id` |
| `quicbaas_task_submit_artifacts` | `task_id`, `artifacts` (`content` is base64) | `tenant_id` |
| `quicbaas_task_list_artifacts` | `task_id` | `tenant_id` |
| `quicbaas_task_get_artifact` | `task_id`, `name` | `tenant_id` |
| `…list_workflows` | | `tenant_id`, `project_id`, `mode` |
| `…create_workflow` | `definition` | `tenant_id`, `name` |
| `…update_workflow` | `name`, `definition` | `tenant_id` |
| `…get_workflow`, `…delete_workflow` | `name` | `tenant_id` |
| `…cache_put` | `project_id`, `key`, `value` | `ttl_seconds` (0 means no expiry) |
| `…cache_get` | `project_id`, `key` | |

### `quicbaas_orchestrator_spawn`

| Argument | Meaning |
|---|---|
| `role` | The slot the session fills; the Agent must declare it |
| `model` | Model name; the default is the project's or backend's |
| `system_prompt` | System prompt |
| `prompt_append` | Text added after the session's resolved prompt, at most 64 KiB. See [run-time prompt material](../software-factory/engineering.md#run-time-prompt-material) |
| `work_dir` | Working directory; the default is the project path |
| `sandbox_mode` | `default`, `required` or `none`. `sandboxed` is deprecated |
| `host_affinity`, `host_affinity_strict` | Pin the session to a fleet node by name or host; strict fails when that node is offline |
| `gpu_required` | Use only nodes with a GPU |
| `persistent` | Keep the session for further prompts; default `true`. Use `…inference` for one stateless call |
| `keep` | Keep a session that belongs to no job past the idle limit; default `false` |
| `account_id`, `account_auto`, `account_strategy`, `account_allow` | Pooled account choice, as the [`spawn` flags](cli.md#orchestrator-spawn) |
| `mcp_servers` | MCP servers for the session: `name`, `command`, `args`, `url`, `env` |

The project ID is the UUID made when the project was created, not its name.

`…prompt` with a `session_id` answers only the acknowledgement; read the turn
with `…session_history`. Without a `session_id` it is a stateless call and the
answer is in `content`.

The RAG index tools (`quicbaas_rag_index_*`) are in
[../rag/api.md](../rag/api.md).

## Metrics

These Prometheus metrics are defined in `pkg/metrics/metrics.go`. They go to a
registry that `GET /api/v1/metrics` does not serve, so a scrape does not show
them.

| Metric | Type | Description |
|--------|------|-------------|
| `quicbaas_orch_peer_messages_total` | Counter | Total peer messages sent |
| `quicbaas_orch_peer_inbox_size` | Gauge | Current inbox size per agent |
| `quicbaas_orch_file_locks_active` | Gauge | Number of active file locks |
| `quicbaas_orch_file_lock_wait_duration_seconds` | Histogram | Time spent waiting for lock release |
| `quicbaas_factory_tokens_total` | Counter | Tokens of every recorded turn, by `tenant`, `project`, `kind`, `provider`, `backend`, `model`, `direction` (bounded labels; see [../accounts/engineering.md](../accounts/engineering.md#metrics)) |
| `quicbaas_factory_cost_micros_total` | Counter | Cost of priced turns in micro-dollars, same labels with `basis` = `equivalent` or `billed` |
| `quicbaas_factory_spend_deferrals_total` | Counter | Admission deferrals for a spent project or tenant, by `tenant`, `project`, `axis`, `reason` (closed set: `token_limit`, `cost_limit`, `provider_hold`, `other`) |
| `quicbaas_orch_agent_restarts_total` | Counter | Total agent restarts |
| `quicbaas_orch_account_pool_exhausted_total` | Counter | Account selections that found no usable account |
| `quicbaas_orch_account_limit_holds_total` | Counter | Accounts held because of a provider limit |
| `quicbaas_orch_account_refresh_stamp_failures_total` | Counter | Failed writes of the account refresh time |
