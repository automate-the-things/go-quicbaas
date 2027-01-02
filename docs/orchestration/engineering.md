# Orchestration — Engineering

> **Status: NORMATIVE** · Last verified: 2026-12-23
> Implementation contract for the orchestration engine (`pkg/orchestration`):
> exported surface, invariants, errors, configuration, persistence, tests and
> observability. Feature folder: `docs/orchestration/`. Conflicts with this
> document are defects.

## AgentBackend Interface

```go
type AgentBackend interface {
    Spawn(ctx context.Context, req *SpawnRequest) (*Session, error)
    Prompt(ctx context.Context, req *PromptRequest) (*PromptResponse, error)
    Status(ctx context.Context, sessionID string) (*SessionStatus, error)
    Close(ctx context.Context, sessionID string) error
    Capabilities() BackendCapabilities
    Type() string
    ToolGuidance() string
}
```

| Method | Description |
|--------|-------------|
| `Spawn` | Creates a persistent session. Returns `UnsupportedOperationError` for stateless backends. |
| `Prompt` | Sends a prompt. Uses an existing session if `SessionID` is set, creates an ephemeral session if empty (ACP), or executes directly (stateless). |
| `Status` | Returns session health: state, last activity, uptime. |
| `Close` | Terminates a session and cleans up resources. |
| `Capabilities` | Reports backend feature support. |
| `Type` | Returns the backend type identifier string (e.g., `"acp"`, `"ollama"`). |
| `ToolGuidance` | Text about the backend's own tools that the engine adds to a prompt; empty when there is none. |

## BackendCapabilities

```go
type BackendCapabilities struct {
    Kind               BackendKind `json:"kind"`
    PersistentSessions bool        `json:"persistent_sessions"`
    ToolUse            bool        `json:"tool_use"`
    FileAccess         bool        `json:"file_access"`
    Streaming          bool        `json:"streaming"`
    ACP                bool        `json:"acp"`
    TeamManagement     bool        `json:"team_management"`
}
```

| Field | Description |
|-------|-------------|
| `Kind` | Backend classification: `agent` or `model_server`. |
| `PersistentSessions` | Backend supports long-lived sessions via `Spawn`/`Close`. |
| `ToolUse` | Backend agent can invoke tools during execution. |
| `FileAccess` | Backend agent can read/write files. |
| `Streaming` | Backend supports streaming responses. |
| `ACP` | Backend speaks an agent protocol over a held-open session. |
| `TeamManagement` | The CLI runs its own team of agents. |

## Backend Classification

Each backend is classified by its `BackendKind`, which determines its fundamental operational model:

```go
type BackendKind string

const (
    BackendKindAgent       BackendKind = "agent"
    BackendKindModelServer BackendKind = "model_server"
)
```

| Kind | Backends | Description |
|------|----------|-------------|
| `agent` | claude, opencode, openvino, a remote node's backend | Persistent sessions, tool use, file access. |
| `model_server` | codex, ollama | One request per prompt. No long-lived process. |

## Built-in Backends

### Capabilities Summary

| Type | Kind | PersistentSessions | ToolUse | FileAccess | ACP |
|---------|------|--------------------|---------|------------|-----|
| `acp` (claude, opencode) | `agent` | Yes | Yes | Yes | Yes |
| `codex` | `model_server` | No | Yes | Yes | No |
| `openvino` | `agent` | Yes | Yes | Yes | No |
| `remote_acp` (a backend on a fleet node) | `agent` | Yes | Yes | Yes | Yes |
| `ollama` | `model_server` | No | No | No | No |

The daemon registers `ollama`, `claude`, `codex` and `opencode` in code
(`pkg/server/lifecycle_orchestration.go`). There is no configuration key that
adds a backend. Backends on a fleet node are chosen on that node; see
[../agent-fleet/engineering.md](../agent-fleet/engineering.md).

### ACPBackend

Type identifier: `"acp"`

Runs an agent CLI as a subprocess. With `CLIMode` (claude) it speaks the CLI's
stream-JSON protocol; without it (opencode) it speaks ACP JSON-RPC over
stdin/stdout.

- `Spawn` starts the subprocess and performs the handshake. Returns a `Session` with the process PID.
- `Prompt` with `SessionID` routes to an existing session. Without `SessionID`, it creates an ephemeral session (spawn, prompt, close).
- `Close` shuts the transport down with SIGTERM, then SIGKILL after a grace period.
- `ACPBackendConfig` (`acp_backend.go`) sets the command, arguments, default model, protocol, credential directory and sandbox network.

### CodexExecBackend

Type identifier: `"codex"`

Each prompt is one `codex exec` run. `Spawn` records a session; there is no
process between prompts. The daemon names no default model, so the CLI's own
configuration decides.

### OllamaBackend

Type identifier: `"ollama"`

Stateless: every prompt is an independent chat request.

- `Spawn`, `Status`, `Close` all return `UnsupportedOperationError`.
- `Prompt` sends a chat request through the Ollama `ChatService`. A system prompt is prepended as a system message.

## Implementing a Custom Backend

Implement every method of the `AgentBackend` interface. Add a compile-time check:

```go
var _ orchestration.AgentBackend = (*MyBackend)(nil)
```

For stateless backends, return `&UnsupportedOperationError{}` from `Spawn`, `Status`, and `Close`.

For session-based backends, track sessions in a `sync.Map` and implement the full lifecycle.

### Minimal stateless example

```go
type MyBackend struct {
    defaultModel string
}

func (b *MyBackend) Spawn(ctx context.Context, req *orchestration.SpawnRequest) (*orchestration.Session, error) {
    return nil, &orchestration.UnsupportedOperationError{Backend: b.Type(), Operation: "spawn"}
}

func (b *MyBackend) Prompt(ctx context.Context, req *orchestration.PromptRequest) (*orchestration.PromptResponse, error) {
    // Call your LLM API here
    return &orchestration.PromptResponse{
        Content: []orchestration.ContentBlock{{Type: "text", Text: "response"}},
        Model:   b.defaultModel,
    }, nil
}

func (b *MyBackend) Status(ctx context.Context, sessionID string) (*orchestration.SessionStatus, error) {
    return nil, &orchestration.UnsupportedOperationError{Backend: b.Type(), Operation: "status"}
}

func (b *MyBackend) Close(ctx context.Context, sessionID string) error {
    return &orchestration.UnsupportedOperationError{Backend: b.Type(), Operation: "close"}
}

func (b *MyBackend) Capabilities() orchestration.BackendCapabilities {
    return orchestration.BackendCapabilities{} // all false
}

func (b *MyBackend) Type() string {
    return "mybackend"
}

func (b *MyBackend) ToolGuidance() string { return "" }
```

## Model Resolution Chain

The first non-empty value wins:

1. **Request model**: `req.Model` on `SpawnRequest` or `PromptRequest`
2. **Project default**: `default_model` set at project registration
3. **Backend default**: the backend's `DefaultModel`

A workflow role uses its agent's `model`, or the job's lead model for the lead.

The model recorded for a turn is the one the provider says it served; without
that, the planned one, then the configured one, then
`ConsumptionModelUnknown`.

## Session States

Sessions progress through these states:

| State | Description |
|-------|-------------|
| `active` | Session is processing a request. |
| `idle` | Session is waiting for input. |
| `resumable` | The record survived a restart; the process is recreated on the next prompt. |
| `closed` | Session has been terminated. |
| `error` | Session encountered an unrecoverable error. |

## Session Reconciliation

A session RECORD is durable (`orch/session/{tenant}/{session}`); a session
PROCESS is not. Reconciliation is what keeps the two from disagreeing: every
way a session can stop ends in the same terminal transition, and every
closed record says why.

### Conclusion reasons

`SessionRecord.ConclusionReason` is written with the terminal state, in one
atomic store mutation (`AgentStore.ConcludeSession`), and is never overwritten
— the first ending owns the attribution.

| Reason | Written by |
|--------|-----------|
| `operator` | `CloseSession`, including on a stale record with no process behind it. |
| `process-exit` | The supervisor's exit observer (`RecordSessionExit`). |
| `reconcile` | A process found already gone when its record was persisted. |
| `node_restart` | Startup reconciliation, of this daemon or of the fleet node the session ran on: the record cannot be re-attached. |
| `job_concluded` | The job the session worked for reached a terminal state. |
| `agent_gone` | The daemon the session is pinned to unregistered or fell silent. |
| `session_idle` | The session is bound to no job, is not kept, and stayed quiet past the idle bound. |

### The four routes into it

1. **Startup.** `LoadPersistedSessions` walks every record once and asks
   locality FIRST.

   A **remote** record (`BackendLocal == false`) names a process on another
   host that this node's restart did not touch, and it is reached through the
   remote resolver rather than through the local backend table — so "absent
   from my backends" says nothing about it. It is concluded only on POSITIVE
   evidence that its daemon has left: the resolver cannot reach the backend
   AND the fleet registry has no registration for its `HostAffinity`, in which
   case the reason is `agent_gone`, not `node_restart`. Otherwise it is
   restored live. At boot the registry question is PRESENCE, not heartbeat
   recency: every registration predates the restart, so a live peer
   necessarily looks silent until it checks in, and the sweep asks the
   stronger question later.

   A **local** record's process died with the previous daemon. One whose
   backend is no longer registered, or that is not persistent, has no process
   to come back to and is concluded `node_restart`; a persistent one is
   restored `resumable`.

   A **fleet node's** own start decides its sessions the same way. The node
   reports each record whose process is gone, and the control plane concludes
   it `node_restart` or, when it is persistent, moves it to `resumable`
   ([below](#sessions-on-a-fleet-node)).
2. **Job conclusion.** `finishJob` (every terminal path of a run — completed,
   failed, aborted, panicked) and `RecordJobDeath` (the reaper's path for a job
   whose node died) conclude every session still bound to the job. The binding
   is read from the DURABLE records, not from the `JobRun`, so it survives a
   run that never reached its discard hook.
3. **Agent unregister.** `RemoveFleetNode` concludes every session whose
   `HostAffinity` names the removed registration (by ID, name or host).
4. **The maintenance sweep.** `Sweep` runs the reaper, the stall detector and
   then `SweepSessions`, on the same ticker (a third of the lease TTL).

### Which records a pass can see

The durable orchestration KV **routes every read to the tenant on the
context** (`pkg/server/tenant_kvstore.go`). Boot recovery and the maintenance
sweep both run on contexts that carry no principal, so a single cross-tenant
scan would see the system tenant's records and nothing else — every tenant's
session left neither restored nor reconciled.

Both passes therefore enumerate through `TenantLister`, the same seam the task
dispatcher and the task-source poller already use, and visit each record under
a context scoped to its owner (`agentServiceImpl.eachSessionRecord`). The
system tenant is always visited, exactly once. One tenant that cannot be
listed — a sealed barrier — is logged and skipped rather than ending the walk.
A service over a single, unrouted store (embedded, in-memory) needs no lister
and takes one scan.

The transcript beside each record follows the same rule from the other side:
`logTenant` substitutes the system tenant for an absent one INSIDE the log
implementations, so a conclusion closing a log it addresses by the caller's raw
tenant and a spawn that filed it under the storage tenant meet on one key.

### What the sweep will and will not do

The sweep needs **two** signals and never acts on the clock alone:

- the session has been quiet for longer than the LONGEST job idle bound
  (`JobIdleThresholds.longest()`), **and**
- its job is in a terminal state (`job_concluded`), or the daemon it is pinned
  to is unregistered or has not heartbeated within
  `orchestration.heartbeat_timeout` (default 90s) — `agent_gone`, or it is
  bound to no job at all and nothing keeps it — `session_idle`.

Both corroborating reads are fail-closed: a job status that cannot be read is
not a terminal job, and a registry that cannot answer means nothing is gone. A
quiet session WITH a job is left alone until its job ends, because a
long-running agent that has not spoken for an hour is what a long-running agent
looks like.

#### Sessions bound to no job

A job-less session has no job that will ever conclude it, so the sweep ends it
on the idle bound alone. The bound is the same longest job idle bound;
when every job state is switched off there is no bound and nothing is
concluded on silence. The finding reads, for example:

```
session has been quiet for 59h55m0s, past the idle bound of 3h0m0s, and is bound to no job
```

A job-less session is left alone when:

- `SessionRecord.Keep` is set — the operator's explicit keep mark. The
  absence of a job is never read as a wish to keep a session;
- it is this node's lead session (`orchestration.lead_agent`), which the node
  holds by configuration;
- its status is `active`, a turn in flight;
- it is quiet for less than the bound, or already closed.

This applies to `resumable` records too: the resumable refusal below exists to
protect a session an operator is keeping, and a job-less one is kept only by
saying so.

**The stored record decides.** The verdict rests on the record's own fields —
quiet time, keep mark, job binding — so it is asked again of the record the
store holds when the ending is about to be written (`sessionStillDue`), under
the same per-session lock as every other absent-session conclusion. A session
whose record shows a prompt, a keep mark or a job binding written after the
sweep listed it is not concluded and produces no finding.

A prompt in flight is not yet on the record. `PromptSession` refuses a
concluded session before the turn, but the turn writes the record (its
activity stamp) only once the backend has answered, so a sweep that re-reads
the record during a turn still sees it quiet and can conclude it mid-turn.
Closing that window needs the conclusion to be claimed before its teardown,
which the conclusion protocol does not do today: the record is its last write.

**Keep is set at spawn.** `SpawnSessionRequest.keep` (proto field 35, JSON
`keep`) is persisted on the record as `SessionRecord.Keep`. It is wired on
every transport, the MCP spawn tool, the CLI (`orchestrator spawn --keep`) and
the TypeScript SDK. It only changes job-less reconciliation: a session bound
to a job still ends with its job. No verb sets it on an existing session.

The in-repo job-less spawners decide it as follows:

- the Signal bridge's chat spawn (`pkg/signalbridge/bot.go`) is kept: a chat
  session lives between the operator's messages until they close it;
- the worker-image smoke test (`pkg/sdlc/workerimage/smoke.go`) is not: it
  is a probe, and an abandoned probe should be reaped;
- the node's lead session (`pkg/server/lifecycle_agents.go`) needs no mark: it
  is excluded as the lead;
- CLI, MCP, REST, gRPC and SDK spawns are kept only when the caller asks.

### One conclusion, all of it or none

**The closed record is the commit point, and it is written LAST.** A
conclusion owes three durable things — the log's terminal transition, the
job's tidy-up, and the session record's terminal state — and they are written
in that order by `finishDurable`:

1. shut the log's append gate and write the single `session_closed` event;
2. drop the session from `JobStatus.SessionIDs` and append the
   `session_concluded` audit line;
3. `AgentStore.ConcludeSession` — status and reason, together.

Any failure before step 3 leaves the record NOT closed, which is the state
every later pass retries; steps 1 and 2 are idempotent, so the resuming pass
repeats work rather than duplicating it.

**Only a genuine absence is vacuously complete.** Because the closed record is
believed, every step before it must distinguish "there is nothing to do" from
"I could not find out". A session with no log metadata, a job that was never
persisted or has been reaped, a session record that is gone — those are
answers, and the step is done. A read that timed out, a store that is
unavailable, a body that will not unmarshal — those are failures to ANSWER,
and they stop the conclusion before the commit so the next pass retries.
`jobStatusAbsent` draws that line for the job record; `errors.Is(err,
ErrAgentStoreNotFound)` draws it for the session record; `ErrSessionLogNotFound`
draws it for the transcript. That makes `status == closed` mean
"complete" by construction, so the cheap test every reader already performs is
a correct completeness test and no auxiliary scan has to exist to find
half-finished endings.

The reverse order would be unrepairable: every later pass skips a record it
reads as closed. The window this order leaves — a record still `active` whose log is already
closed — is the harmless one: the process is already gone, the shut gate
refuses further events, and the next pass finishes the record. A false
`active` is retried; a false `closed` is believed.

### One conclusion, never two

Reconciliation never becomes a second owner of an ending:

- A record this process holds LIVE is concluded through
  `session_conclusion.go`'s compare-and-swap, as a `conclusionNudge` — losing
  to an operator's close or an exit observer is the correct outcome.
- A record it does NOT hold live goes through `concludeAbsentSession`: a
  per-session lock, a re-read of the record under it, and a store write that
  refuses to overwrite an existing conclusion.

Each conclusion is also recorded on the job that spawned the session — a
`session_concluded` audit event on `JobStatus.Events`, and the session dropped
from `JobStatus.SessionIDs`, so a job never claims to hold a closed session.
This is part of the transition rather than of the reconciliation wrapper, so
an operator's close and a supervisor's exit observer owe the job the same
tidy-up that a sweep does.

### Filtering the list

`ListSessions` merges live entries with durable records, so an unfiltered call
returns closed sessions too. `ListSessionsRequest.Status` narrows it to one
lifecycle state; empty means every state. It is honoured identically on REST (`?status=`), gRPC
(`ListSessionsRequest.status`, field 3), MCP (`status`) and the embedded
transport.

The filter runs on the state the caller will SEE — after the durable `closed`
verdict overrides a live entry's assumption — so it never answers for a state
the listing does not report. An unrecognised value is **refused**
(`ErrSessionStateUnknown`) rather than matched against nothing: a filter the
engine silently misapplied reads as "there are no such sessions", which is the
wrong answer to a question that was never understood.

### Times on the wire

`SessionRecord.CreatedAt` and `LastActivity` are **Unix nanoseconds**. The
store stamps `CreatedAt` at write time when a caller supplies none, so no
record that exists can report the epoch, and `ListSessions` falls back to the
durable value when a live entry carries none. The gRPC mapping renders both
with `unixNanoTimestamp`; an unset instant is sent as an absent timestamp
rather than as 1970. Every session RPC uses it — spawn, prompt (synchronous
turn and async ack), status (including `last_activity`), close, and the list
and its entries.

## Error Types

All backend operations return typed errors from `pkg/orchestration`:

| Error Type | Condition |
|------------|-----------|
| `SessionNotFoundError` | Session ID does not exist. |
| `TransportError` | Communication failure with subprocess. |
| `ProtocolError` | Invalid JSON-RPC response or ACP protocol violation. |
| `BackendNotFoundError` | Requested backend name is not registered. |
| `UnsupportedOperationError` | Operation not supported by this backend type. |
| `SpawnError` | Failed to start subprocess. |
| `PromptError` | Prompt execution failed. |
| `InputValidationError` | Missing or invalid request parameters. |

---

## Inference Backends

`pkg/inference` defines an interface for model providers that
take one request and return one answer. It is a library seam only: **no
provider ships, and no server path calls its registry.** The stateless
inference the server offers, `POST /api/v1/orchestrator/inference` (permission
`orchestrator:inference`), goes through the agent backends above.

An adapter outside this repository imports `sdk/go/inference`, which re-exports
the same types and the same registry.

| Name | What it is |
|---|---|
| `Factory` | Builds a backend from a `Config`; `ProviderConfig.ToInferenceConfig` makes one from an `InferenceConfig` provider entry |
| `Registry` | `Register`, `MustRegister`, `Unregister`, `Create`, `Providers`, `HasProvider`; package functions `Register`, `MustRegister`, `Create`, `Providers` use a default registry |
| `Model` | `ID`, `Name`, `ContextWindow`, `Capabilities` |
| `GenerateRequest` | `Model`, `Messages`, `MaxTokens`, `Temperature`, `TopP`, `Tools`, `Metadata` |
| `GenerateResponse` | `Content`, `Model`, `Usage`, `FinishReason` |
| `GenerateChunk` | `Delta`, `FinishReason` |

`InferenceConfig.Providers` is a list. Each entry has `name`, `provider`,
`base_url`, `api_key_ref`, `default_model`, `models`, `metadata` and `enabled`.
The key is a reference, never the value.

| Sentinel | Typed error |
|---|---|
| `ErrProviderNotRegistered` | `ProviderNotRegisteredError` |
| `ErrProviderAlreadyRegistered` | `ProviderAlreadyRegisteredError` |
| `ErrInvalidProviderConfig` | `InvalidProviderConfigError` |
| `ErrNilFactory`, `ErrEmptyProvider` | none |

## Sub-Job Spawning & Typed Artifacts

### Spawning a Child Job

`SpawnChildJob` starts a job under a parent job. `JobStatus` records the
relationship: `ParentJobID`, `ChildJobIDs`, `SpawnedBy`, `SpawnedAt`.

| Request field | Use |
|---|---|
| `parent_job_id` | The parent; unknown is `ParentJobNotFoundError` |
| `project_id` | The child's project |
| `workflow_id` | The child's workflow name |
| `tasks` | The first task's description becomes the job description, with a count of the rest. The task graph is not used. |
| `host_affinity`, `host_affinity_strict`, `gpu_required` | Accepted, not applied |

The answer carries `child_job_id` only. The caller's identity is set by the
server. When the parent has a lead agent, only that agent may spawn; another
caller gets `NotLeadOfParentError` (403). The parent's state is not checked.

| Transport | Call |
|---|---|
| REST | `POST /api/v1/orchestrator/jobs/{jobID}/children` |
| gRPC | `OrchestratorService/SpawnChildJob` |

### Artifacts

Artifacts are typed outputs of a task (`pkg/orchestration/artifact.go`).

| Kind | Where the content is |
|------|---------|
| `inline` | In the task record, up to the inline limit |
| `file` | An agent's filesystem (`ref.path` and `ref.agent_id`) |
| `commit` | A git repository (`ref.sha` and `ref.branch`) |
| `kv_key` | The key-value store; an inline artifact over the limit becomes this |
| `url` | An external address in `ref.path` |

An `Artifact` has `kind`, `name` (unique within the task), `mime_type`, `size`,
`content` (inline only), `ref` and `metadata`.

#### Inline Limit & Auto-Promotion

The limit is `InlineLimit`, 1 MiB. A store built in code can change it with
`WithInlineArtifactLimit`. A larger payload is written to
`orch/taskartifact/{tenant}/{taskID}/{name}`, and the record keeps the kind
`kv_key` with `ref.path`.

| Surface | List | Read one | Submit |
|---|---|---|---|
| REST | `GET /api/v1/orchestrator/tasks/{taskID}/artifacts` | `GET .../artifacts/{name}` | `POST .../artifacts` |
| MCP | `quicbaas_task_list_artifacts` | none | `quicbaas_task_submit_artifacts` |
| Permission | `orchestrator:artifact_read` | `orchestrator:artifact_read` | `orchestrator:artifact_submit` |

## Auto-Spawn Tasks

A task with `AutoSpawn` set runs as a job without waiting for an agent to claim
it. The verbs are in [api.md](api.md).

| Mode | Behavior |
|------|----------|
| Queued (default) | The task stays `pending` until an agent claims it |
| Auto-spawn | The engine starts a job for the task |

`Task.SpawnedJobID` and `Task.SpawnedAt` name the job and its start. A task is
`pending`, `claimed`, `in_progress`, `blocked`, `completed`, `failed` or
`cancelled`. `ClaimTaskSpawn` moves it from `pending` to `in_progress` in the
same write that records the job, and the job's conclusion moves it on.

#### The project's concurrency quota

An auto-spawn is checked against `Project.Quotas.MaxConcurrency` before the
attempt is claimed (`agentServiceImpl.checkProjectConcurrency`).

A refusal is `ProjectCapacityExceededError`, the same type the capacity lease
store raises, so the same retryable `project_capacity_exceeded` fault class and
retry-at apply. The task is still created and still `pending`, carrying the
refusal as its dispatch reason, and the dispatcher's next sweep starts it once a
slot frees. No attempt is charged, which is why the check precedes
`ClaimTaskSpawn`. See [Autonomous Projects](#autonomous-projects).

## Task Tracking and Decomposition

### Task Decomposition

`DecomposeTask` asks an agent to break a task into work items.

| Request field | Meaning |
|---|---|
| `task` | Required |
| `backend` | The backend to ask; required unless a session is named |
| `model` | Optional |
| `project_ids` | Registered projects the work may target |
| `use_rag` | Add retrieved context |

1. `buildDecompositionPrompt` builds the prompt from the task and the projects.
2. The system prompt asks for valid JSON only.
3. `parseWorkItems` takes the first JSON array in the answer.
4. If parsing fails, one work item is returned with the raw answer.

### WorkItem Structure

| Field | Description |
|-------|-------------|
| `id` | Identifier within the answer |
| `project_id` | Target project |
| `title`, `description` | The work |
| `priority` | 1 is highest |
| `dependencies` | IDs of work items that must complete first |
| `backend`, `fallback_backend` | Where it should run |
| `required_capabilities`, `required_role` | What the worker must have |
| `secret_refs` | Secrets by reference |
| `max_retries` | Attempts allowed |
| `parallelizable` | May run beside others |
| `host_affinity`, `host_affinity_strict` | Preferred or required node |

### Agent Cache

Sessions share results through two MCP tools:

| Tool | Description |
|------|-------------|
| `quicbaas_orchestrator_cache_put` | Store a value by project ID and key |
| `quicbaas_orchestrator_cache_get` | Read it back |

An entry is a key-value entity of type `agent_cache`. Its ID is the FNV-1a hash
of `{project_id}:{key}`. The tools need the `mcp` build tag; decomposition is
always compiled.

## Resumable Sessions

An agent session outlives the daemon that hosted it. The agent process does not.

A persistent session holds a long-running agent subprocess as a child of the
daemon (`pkg/orchestration/acp_backend.go`). When the daemon restarts, that
subprocess dies with it. The description of the session is durable, so the
session stays addressable, and the first prompt that needs an agent process
creates one and restores the conversation into it.

Source: `pkg/orchestration/session_store.go`, `session_resume.go`,
`orchestrator_resume.go`, `acp_backend_resume.go`.

### Session states

| State | Meaning |
| --- | --- |
| `active` | An agent process is serving the session. |
| `idle` | The session exists and is waiting for input. |
| `resumable` | The durable record survived a restart; there is no agent process yet. The next prompt creates one. |
| `closed` | The session is over. |
| `error` | A resume was attempted and failed; `resume_error` carries the reason. |

`resumable` is reported by `orchestrator status`, `orchestrator sessions`, and
every transport (REST/QUIC/MCP/Unix carry the string; gRPC carries
`SESSION_STATE_RESUMABLE`). Resuming is transparent on prompt.

### The durable record

`SessionRecord` holds everything needed to address a session and to rebuild the
agent that served it: identity and tenant, backend and model, system prompt,
work directory, environment, extra CLI arguments, MCP server configuration,
sandbox mode and image, host affinity, the persistent flag, the pooled provider
account it authenticates as, and the lifecycle status.

It lives under the standard orchestration keyspace, so it inherits the same
durability, replication, tenant isolation and at-rest encryption as projects,
agents and tasks
(see [architecture.md](architecture.md#orchestration-persistence)):

```
orch/session/{tenant}/{sessionID}   -> SessionRecord (JSON)
```

Two things are deliberately **not** in the record:

- **The transcript.** Conversation content lives in the `SessionEventLog`,
  which is the single source of truth for it. Copying it here would create a
  second copy to keep in sync.
- **The derived MCP payload.** `QUICBAAS_MCP_SERVERS` encodes the paths of
  certificates minted for one spawn and deleted when the session closes.
  Persisting it would resume the session against material that no longer
  exists, so it is stripped and re-derived from the retained `MCPServers`
  against freshly minted certificates on each resume.

#### The account pin

`AccountID` records the pooled provider account the spawn **resolved to**, not
the one it asked for. A spawn that used strategy-based selection
(`AccountAuto`) named no account at all, so only the resolved value is
meaningful.

`spawnRequestFromRecord` replays it as a **pin** — `AccountID` set,
`AccountAuto` deliberately false — so no selection strategy runs a second time.
Re-running selection would be a silent correctness bug: a `least_usage` pool
moves between the spawn and the resume, so the reconstituted process would
authenticate as a different provider account than the conversation it is
continuing has been billed to. That breaks a static pin outright and corrupts
per-account cost attribution
(see [../accounts/architecture.md](../accounts/architecture.md)).

`AccountStrategy` is retained as audit history — it is what lets a cost anomaly
be traced back to the policy that produced it — and is deliberately *not*
replayed as a selection input.

A record with no account produces a request with no account, so a session that
never used the pool is unaffected.

### Respawn policy: lazy

At boot the daemon calls `LoadPersistedSessions`, which restores the registry
from the durable store. It does **not** start agent processes.

| Record | Restored as |
| --- | --- |
| Persistent, local backend, not closed | `resumable` — process recreated on the next prompt |
| Any backend that is no longer registered | not restored (it cannot be addressed) |
| Non-persistent | marked `closed` — it ran a fresh process per prompt, so there was never a process to miss |
| Remote (dispatched to a fleet node) | `active` — its process belongs to another host, which this restart did not touch. One that waits for its node to resume it stays `resumable` |
| Already `closed` | not restored |

Lazy rather than eager, for three reasons:

1. **Resource.** Eager respawn forks one agent subprocess per stored session at
   boot. A daemon with fifty sessions would fork fifty `claude` processes, each
   taking tens of seconds to initialise, before it could serve a request.
2. **Cost.** Restoring a conversation costs a context window — replayed
   transcript tokens, or a native resume's reload. Doing that for a session
   nobody prompts again is money spent on nothing.
3. **Correctness.** Boot has no request context: no tenant, no operator
   identity, no authenticated caller to mint MCP certificates against.
   Reconstituting on the prompt path means the transcript is read from the
   caller's own tenant barrier and any credential material is minted against
   the caller's identity.

The cost of lazy is one-time latency on the first prompt after a restart — the
same latency the original spawn paid.

### Resume mechanisms

`ACPBackendConfig.NativeSessionResume` (operator config:
`orchestration.claude_native_session_resume`) selects the mechanism.

#### Replay (default)

The CLI runs with `--no-session-persistence`, so it keeps no transcript on the
host. On resume, the orchestrator reads the durable, barrier-encrypted
transcript back from the `SessionEventLog`, distils it into conversation turns,
bounds it, and hands it to the backend. The backend primes the fresh process
with it.

The priming message **replaces the spawn handshake**. The persistent CLI only
emits its init record after receiving input, so every spawn already pays for one
round trip; a replay resume costs no extra turn.

What is replayed: the system prompt (always, in full — it is configuration, not
conversation), operator prompts, and agent output. Consecutive streamed
assistant chunks are merged into the single message the operator saw. Tool
invocations and their results are **not** replayed: they would consume most of
the budget on mechanics the agent will redo anyway, and a tool result restated
as prose is not something the agent can act on as if it had run the tool.

#### Native

The CLI keeps its own transcript under the daemon's home directory and the
resume runs `claude --resume <session-id>`. Fidelity is complete — every tool
call and result is restored — and QuicBaaS re-sends nothing.

The trade is a plaintext copy of every conversation on the host filesystem,
**outside the storage barrier**. Enable it only where that filesystem is
already inside the trust boundary. Because of that, it is off by default.

```yaml
orchestration:
  claude_native_session_resume: false   # default: replay from the barrier
  transcript_replay_budget: 49152       # characters; 0 selects the default
```

### Replay bound

`DefaultReplayBudget` is **48 KiB of transcript text** — roughly 12k tokens at
the conventional four-characters-per-token estimate. It is a cost control as
much as a context-window control: a resumed agent is charged for every
character of history it is given.

Truncation is **oldest-first** and drops whole turns: the turn about to be
answered follows the newest turns, not the oldest. A single turn larger than the
whole budget is kept whole rather than cut mid-sentence — a truncated turn reads
as a different statement from the one that was made.

When turns are dropped the agent is told so, in the priming message itself:

```
[4 earlier turn(s) omitted: they exceeded the replay budget and are NOT
available to you]
```

An agent that knows its view is partial can say so. One handed a silently
truncated history cannot.

### No silent fresh starts

A resume that cannot restore context fails; it never produces a context-free
agent wearing the old session ID.

| Situation | Result |
| --- | --- |
| Backend implements no resume mechanism | `ErrSessionResumeUnsupported` |
| Replay mode with an unreadable transcript | `ErrSessionTranscriptUnavailable` |
| Backend fails to start the replacement process | `ErrSessionResumeFailed` |
| Session is not persistent | `ErrSessionNotResumable` |
| Session's process is still live | `SessionAlreadyLiveError` — replacing it would discard the context it holds |

A failure moves the durable record to `error` with `resume_error` set, appends a
`session_resume_failed` system message to the transcript, and returns the error
to the caller. The prompt is never delivered to the replacement agent.

The one case that is *not* a failure: a persistent session that was spawned but
never prompted has an empty transcript. A fresh process is then a faithful
restoration of an empty conversation, so it starts on the ordinary handshake.

### What a successful resume records

- Durable record: `status=active`, `resume_mode=native|replay`,
  `resume_error` cleared, `last_activity` stamped.
- Transcript: a `session_resumed` event naming the mode and, for a replay, how
  many turns were replayed and how many omitted.
- Session metadata (the attach surface): status returned to `active`.

Concurrent prompts against one resumable session are serialised per session, so
two callers arriving together produce exactly one replacement process.

### Sessions on a fleet node

A session dispatched to a fleet node is owned by that node's daemon, not by
the control plane. When the control plane restarts, the session record is
restored as `active` and follow-up prompts route to the same node by host
affinity, because the agent there is still running.

When the **node daemon** restarts, it reads its session records before it
serves. A session its runtime still holds is taken up again with its tenant
and its backend and is not reported. For every other record the node sends the control plane a report on
the event stream, over the link's client certificate, and repeats it until the
control plane has answered. The control plane takes a report only from the
node the session is pinned to, identified by the name and the key of its
certificate, and only once per start of the node:

| Session | After the report |
| --- | --- |
| Persistent | `resumable`; the next prompt resumes it on the same node |
| Not persistent | `closed` with the reason `node_restart` |
| Already `closed`, also by a close that arrives with the report | unchanged |
| Being closed | the report is answered as one to send again, until the closed record is written |
| Its node is not registered yet | unchanged; the report is answered as one to send again |

That a session waits for its node to resume it is kept in its record, also
after a resume that failed, so the next prompt tries again on every cluster
member. A close on any member ends the process the node runs for the session
and withdraws every credential grant its record names. A session closed while
it is being resumed stays closed: the new process is ended, its grant is
withdrawn, and the prompt answers `ErrSessionClosed`.

A cluster member that never held the session reads its record first, so a
prompt or a close there meets the same checks. When the record cannot be read
or the node cannot be addressed, the call fails with that error: no turn is
accepted, and the session stays open so that the close can be sent again. Only
a node that is no longer registered has no process left to end.

The resume takes the path of a local session: the server's and the tenant's
current policies are asked first, as for a spawn: the sandbox mode, the trust
level, the mounts and the network. A session that ran without a container is
refused once a sandbox is required. Then the node is called
(`FleetRuntime.ResumeSession`) with the session's recorded configuration, the
storage plan its project has now, and its transcript. The node applies the
checks of a spawn, its own mount policy included, and runs its backend's
`Resume`. A persistent session is prompted and resumed on the backend it was
spawned with; a prompt that names another one is refused as invalid.

The forge credential of a workspace (`forge_token_file` in its spec) is on the
container's own tmpfs and is gone with the container. The resume asks the
configured `ForgeCredentialSource` for the token that is current now, and
writes it to the new container over the standard input of a command before the
first turn runs. The token is in no session record, event or log line. The
daemon does not configure a source yet, so a session whose workspace names a
forge credential is refused after a restart of its node and stays `resumable`.

| Situation | Result |
| --- | --- |
| The node's backend cannot resume, or the node runs a version without the call | `ErrSessionResumeUnsupported`, with a message that names the restart. The session stays `resumable`, so an upgraded node resumes it |
| The node is not reached, is draining or does not answer in time | `ErrSessionResumeFailed`. The session stays `resumable` |
| The workspace names a forge credential and no source is configured | `ErrSessionResumeUnsupported`. The node starts nothing and the session stays `resumable` |
| The forge credential cannot be resolved, or the container does not take it | `ErrSessionResumeFailed`. No turn runs and the session stays `resumable`; the next prompt delivers it, and a close ends the process |
| Another resume of the session is at work on the node | The second waits for it and gets the same answer |
| The node resumed the session, but its answer was lost | The next prompt gets the first answer again, with the container and the credential grant, and goes to the running process |
| The node still runs the session and never resumed it | The prompt goes to the running process |
| The node refuses or fails the resume | `ErrSessionResumeFailed`, recorded as for a local session. The next prompt tries again |

A prompt call answers as soon as its turn is accepted, so the node is asked
first whether it has the session's process and, when it has none, whether it
could resume it (`ResumeSession` with `check_only`, which starts nothing). The
call fails, and the session's log gets no entry, when:

| Situation | Error |
| --- | --- |
| The session is closed | `ErrSessionClosed` |
| The node has no process for it and has not reported that yet | `ErrSessionProcessGone` |
| The session waits for a resume and its node cannot do one | `ErrSessionResumeUnsupported` |
| The session waits for a resume, its workspace names a forge credential and no source is configured | `ErrSessionResumeUnsupported` |

REST answers each with 409 and gRPC with `FAILED_PRECONDITION`. A node that
does not answer within five seconds refuses nothing: the turn is accepted and
ends with its own error.

A report from any other caller than the session's node ends the event stream
with `PERMISSION_DENIED`, with a status detail that names the session. The node
drops that report until its next start and sends the others on a new stream.

Each prompt the control plane sends to a node carries the sequence of the last
event in the session's log. The node numbers the events of the turn after it,
so a node that restarted goes on where the log ends, and it answers once the
control plane has stored them or the node has given them up, or after two
seconds.

That number is the node's own. The control plane numbers an event when it
stores it, because its own events go to the same log: a second prompt that is
accepted while a turn runs takes the numbers after the one the node was given.
Each event of a node carries an event ID, and the log stores an event ID once:

| Situation | What happens |
| --- | --- |
| The event stream breaks before an event is acknowledged | The node keeps the event and sends it again on the next stream, before newer ones and in the same order |
| The event was stored and only its acknowledgment was lost | The log keeps one copy, and the node gets the acknowledgment of the first |
| The control plane cannot store an event | It ends the stream with `UNAVAILABLE`, and the node sends the event again |
| The control plane refuses an event, for example because the session is closed | The node sends it again after a pause of one second, doubled each time, up to five times. Then it gives the event up with a warning, and the session's next events get one attempt each until one is stored |
| The node cannot reach the control plane for long | It holds up to 1024 events that are sent and not acknowledged and 1024 that are not sent. With both full, each new event drops the oldest unsent one |
| An event the control plane can never store: without a session or tenant ID, one that cannot be encoded, or one larger than 10 MiB | The node does not send it and logs why |

The events a node holds are in memory: the ones that are not acknowledged when
the node's process ends are lost.

The assistant text of a turn is in the log once. When the node's events carried
it, the node says so in the header of its answer
(`x-quicbaas-assistant-text-forwarded`), and the control plane does not store
the text of the answer. Without the header, as from a node of an older version,
it stores that text.

A session in a workspace its node provisioned by name is resumed by that name:
the node takes the workspace's hold again and writes its specification files,
and a node that provisions none has the new process ended and the resume
refused. The credentials of such a workspace are never recorded, so the resumed
session comes back without them. Account rotation does not resume a session on
a fleet node.

## Session Attach & Event Log

Attach to any running orchestrator session to scroll back through its history and live-tail new events as they arrive. Sessions are tenant-scoped; operators see only their tenant's events.

### Two views of one transcript

There is exactly ONE store — the durable, tenant-routed session event log —
and two projections of it. Choosing the wrong one is the difference between a
readable page and forty fragments of one answer.

| | Events (`/events`, `SubscribeSessionEvents`, `GetSessionHistory`) | Conversation (`/history`, `GetSessionConversation`) |
|---|---|---|
| Unit | one event | one turn |
| A streaming answer | many `assistant_chunk` events | one `assistant` turn |
| Carries | thoughts, tool arguments, tool output, file operations, presence | role, text, tool-use summary, model, stop reason, token usage |
| Live tail | yes (SSE / gRPC stream) | no — page it |
| Use it to | FOLLOW one turn to its terminal event | READ a session |

The conversation view is derived on read. Writing turn records alongside the
events would mean two records of one conversation that can disagree, and a
second keyspace to bound, retain and delete in step with the first.

### Tenant scoping of the transcript

The transcript is filed under `StorageTenant(ctx)`, exactly like the session
record beside it: a caller carrying no tenant — an in-process job runner, an
embedded consumer, a test — resolves to the system tenant on BOTH the write
and the read. The resolution happens in `AppendNextSessionEvent`, the single
write path, and in each log implementation's key builders, so the key a
transcript is stored under always matches the key it is read back from. An
event that names a tenant explicitly is left alone; a cross-tenant append is
still refused.

### Storage bounds

| Bound | Value | Behaviour past it |
|---|---|---|
| `MaxSessionEventTextBytes` | 64 KiB per text field | Clipped on a rune boundary, `truncated_bytes` recorded on the payload, visible marker appended to the stored text |
| `MaxSessionEventArgsBytes` | 16 KiB of tool arguments | REPLACED with `{"truncated_bytes":N}` — structured input cannot be clipped mid-value and stay parseable |
| `DefaultSessionRetentionTurns` | 200 turns per session | Oldest WHOLE TURNS dropped; `oldest_sequence` on the metadata record and on every conversation page says where the surviving transcript starts |

Retention is set deployment-wide and per tenant:

```yaml
orchestration:
  session_history:
    max_turns_per_session: 200
    per_tenant_max_turns:
      acme: 0        # 0 keeps everything — a tenant under legal hold
      noisy-tenant: 50
```

It prunes by whole turns rather than by event count because half a turn is
worse than none of it: a transcript cut mid-turn shows an answer with no
question above it. The metadata record carries the sequence each retained turn
opened at, so dropping the oldest is a bounded delete rather than a scan.
Deleting a session deletes its transcript with it — a record removed while its
conversation stayed readable would leave an operator able to open a session
the system reports does not exist.

### CLI

```bash
# Attach + follow (default pretty formatter).
quicbaas orchestrator attach <session-id>

# Replay from a specific sequence.
quicbaas orchestrator attach <session-id> --from 120

# Fetch scrollback and exit (no live tail).
quicbaas orchestrator attach <session-id> --no-follow

# Emit raw JSON events (for piping into jq/scripts).
quicbaas orchestrator attach <session-id> --format json
```

The transport flag and its values are in [cli.md](cli.md).

### REST

```
GET /api/v1/orchestrator/sessions/{id}/events
  ?tenant_id=<tenant>      (defaults to the authenticated principal's tenant, then "system")
  &from=<seq>              (replay offset; 0 = from start)
  &follow=0|1              (1 = upgrade to SSE live tail after replay)
  &limit=<N>               (JSON mode only; default 256)
```

Content negotiation:
- `Accept: text/event-stream` → SSE (default)
- `Accept: application/json` with `follow=0` → paginated JSON array + `X-Next-Sequence` response header

The conversation view is its own route rather than a third negotiated mode:

```
GET /api/v1/orchestrator/sessions/{id}/history
  ?tenant_id=<tenant>      (defaults to the authenticated principal's tenant, then "system")
  &limit=<N>               (turns per page; default 100, capped at 500)
  &cursor=<seq>            (next_cursor from a previous page; 0 = start of the retained conversation)
```

The response is a `SessionHistoryPage` — `turns`, `next_cursor`,
`oldest_sequence` — and the cursor is echoed on the `X-Next-Cursor` response
header. Permission `orchestrator:status`, the same as `/events`.

The SDK method is `GetSessionConversation`; `GetSessionHistory` pages raw events.

SSE frames carry `id: <sequence>`; browsers resume via `Last-Event-ID` on reconnect. Server honors `Last-Event-ID` over the `from` query param so reconnects never miss or duplicate events.

#### Long-Lived Streams

A follow stream lasts as long as the turns it reports on, which is unbounded.
Three mechanisms keep it alive:

- **No write deadline.** `http.Server.WriteTimeout` arms an absolute write
  deadline when the request is read and never extends it, so a streaming
  response would be cut when it passed. The handler clears the deadline per-connection with
  `http.ResponseController.SetWriteDeadline(time.Time{})`; the global
  `WriteTimeout` still protects every unary route.
- **Heartbeats.** The live tail emits a `: ping <unix>` comment frame every
  15 seconds. Conforming readers ignore comments, but the bytes stop an idle
  connection from looking dead to a proxy (nginx `proxy_read_timeout`, HAProxy
  `timeout tunnel` and AWS ALB idle timeout all default to 60s, so three
  heartbeats can be lost before any of them reaps the connection) and let the
  server notice a departed client during a silent turn.
- **Advertised retry.** The stream opens with `retry: 2000`, so an EventSource
  client reconnects within the presence linger window (below).

The middleware exempts streaming requests — `Accept: text/event-stream` or
`follow=1` — from `TimeoutMiddleware`, which would otherwise buffer the whole
response and cut it at the request deadline.

#### Client Resumption

The SDK REST reader (`sdk/go/transport/rest`) resumes a `follow` stream that
ends without an explicit server error. It re-opens at `from=<last sequence+1>`
with a matching `Last-Event-ID` header, so a resumed stream has no gap and no
duplicate. Retries are bounded at 5 attempts with exponential backoff from
250ms (about 8 seconds total); exhausting them yields a typed
`SessionStreamReconnectError` carrying the session, the last delivered
sequence, and the final failure. A server-sent `event: error` frame is
terminal and is never retried.

### gRPC

```proto
service OrchestratorService {
  rpc SubscribeSessionEvents(SubscribeSessionRequest)
    returns (stream SessionEventEnvelope);
}
```

Server-streaming RPC mirrors the SSE semantics. The `from_sequence` field drives replay; omit to start from the first event.

### Event Kinds

Each event is one of:

| Kind | Payload |
|------|---------|
| `prompt_submitted` | The prompt text sent to the agent |
| `assistant_chunk` | One fragment of assistant output (+ `stop_reason` on final chunk) |
| `agent_thought` | One fragment of the agent's chain-of-thought reasoning (`thought.text`) |
| `tool_invocation` | Tool name + args for a Read/Write/Edit/Bash/etc. call |
| `tool_result` | Tool output, paired to the invocation via `invocation_id` |
| `file_op` | File read/write/edit with optional unified diff |
| `system_message` | Orchestrator-internal notices (info/warn/error) |
| `operator_joined` | An operator started watching from any client |
| `operator_left` | An operator stopped watching |
| `session_closed` | Terminal event; carries reason |
| `account_rotated` | The session moved to another pooled account |
| `inference_submitted`, `inference_completed` | One stateless inference request and its answer |
| `session_resumed` | Daemon reattach after central or daemon restart |
| `turn_started` | An agent turn was accepted and dispatched; carries `turn_id`, `backend`, `model` |
| `turn_completed` | The turn finished; carries `turn_id`, `stop_reason`, `model`, `duration_ms` |
| `turn_failed` | The turn ended in an error; carries `turn_id`, `error`, `duration_ms` |

`turn_started` / `turn_completed` / `turn_failed` bracket every prompt, so a
consumer can tell "the agent is working" from "the agent is idle" without
inferring it from the absence of a `stop_reason`. See
[Asynchronous Agent Turns](#asynchronous-agent-turns).

Between those brackets, backends stream `assistant_chunk`, `agent_thought`,
`tool_invocation`, and `tool_result` events into the transcript live as the
turn runs — an attached consumer watches the agent work rather than receiving
only the final response.

### At-Least-Once Delivery

Every event carries a monotonic per-session `sequence` starting at 1. The log rejects any append whose sequence is not exactly `latest+1` (`ErrSessionLogGap`). Consumers validate monotonicity; if a gap appears they can `Range()` the missing window to catch up.

### Operator Presence

Presence describes a person watching a session, not the connection carrying the
stream. `operator_joined` is written only when an operator's live-attachment
count for a session rises from zero, and `operator_left` only after it has
stayed at zero for the linger window (15s, `orchestration.DefaultPresenceLinger`).
A dropped-and-resumed stream, a browser tab reload, or a second tab therefore
leave the transcript untouched, while a genuine departure is still recorded.
Server shutdown commits every outstanding departure immediately so a restart
never leaves phantom operators in a transcript.

### Tenant Isolation

The log keys events on `(tenant_id, session_id)` and never leaks across tenants. Cross-tenant attach attempts return an empty stream rather than another tenant's data. At rest, go-qrdb's storage barrier encrypts the log.

---

## Asynchronous Agent Turns

Prompting an agent session is asynchronous on every transport. The server
records the turn, dispatches it in the background, and answers immediately with
an acknowledgement. The agent's output is delivered on the durable session event
log, the stream `quicbaas orchestrator attach` reads; see
[Session Attach & Event Log](#session-attach--event-log).

### Why

A real agent turn runs for minutes, and the REST server caps a request at 25
seconds (`pkg/server/lifecycle_rest.go`). Raising the cap only moves the
failure, so the turn is decoupled from the request.

### Contract

`POST /api/v1/orchestrator/sessions/{id}/prompt` (and its equivalent on every
other transport):

1. Validates the request — tenant, prompt text, session, backend resolution.
   Every rejection is synchronous, so a caller never gets an acknowledgement for
   a turn that will not happen.
2. Appends `prompt_submitted` and `turn_started` to the session event log.
3. Dispatches the turn on a context detached from the request
   (`context.WithoutCancel`), so a client disconnect never cancels the agent.
4. Returns the acknowledgement.

When the turn ends, the background dispatch appends `turn_completed` or
`turn_failed` carrying the same `turn_id`.

#### Acknowledgement

```json
{
  "session_id": "sess-abc123",
  "turn_id":    "9f3c…",
  "status":     "accepted",
  "sequence":   42,
  "backend":    "claude",
  "model":      "claude-sonnet",
  "timestamp":  1786207030175886792
}
```

`sequence` is the session-log sequence of this turn's `turn_started` event.
Attach from it to receive the whole turn with no gap and no duplicates, even if
the agent finished before you subscribed.

#### Stateless prompts stay synchronous

A prompt that names a `backend` but no `session_id` is a stateless one-shot. It
has no event log to publish to, so the completed turn is returned inline
(`content` populated, no `status`). This is a different operation, not a
fallback: the two shapes travel on one wire type and are told apart by `status`.

### Per-transport surface

| Transport | Dispatch | Turn output |
|-----------|----------|-------------|
| REST | `POST .../sessions/{id}/prompt` → `202 Accepted` + ack | SSE at `GET .../sessions/{id}/events?follow=1&from={sequence}` |
| gRPC | `OrchestratorService/PromptSession` → ack in `PromptSessionResponse` (`status`, `turn_id`, `sequence`) | `OrchestratorService/SubscribeSessionEvents` server stream |
| QUIC | the REST route over HTTP/3 | the REST stream over HTTP/3 |
| Unix | gRPC over a Unix socket; identical to gRPC | identical to gRPC |
| Embedded | `svc.Agent().PromptSessionAsync` → ack | in-process `SessionEventLog.Subscribe` |
| MCP | `quicbaas_orchestrator_prompt` → ack | **poll** `quicbaas_orchestrator_session_history` |

#### MCP has no stream

MCP is request/response only — there is no server-push channel. The prompt tool
returns the acknowledgement and nothing else; it never carries `content`.
An MCP client observes the turn by paging the transcript:

```
quicbaas_orchestrator_prompt          → {session_id, turn_id, status, sequence}
quicbaas_orchestrator_session_history → {events, next_seq}   (from_sequence = sequence)
```

Page until an event of kind `turn_completed` or `turn_failed` carrying the same
`turn_id` appears. `quicbaas_orchestrator_status` reports the *session's* state
(active, closed); it cannot tell you whether a particular turn has finished, so
the transcript is the authoritative signal.

### SDK

`PromptSessionResponse` reports which shape it holds:

| Field | Accepted turn | Stateless turn |
|-------|---------------|----------------|
| `Accepted` | `true` | `false` |
| `Done` | `false` | `true` |
| `TurnID` | set | empty |
| `Sequence` | `turn_started` sequence | `0` |
| `Response` | empty | the agent's text |

`Done` means "this response describes a finished turn". An accepted turn has
only started, so `Done` is false and the terminal state is observed on the event
stream. Both shapes are built in `sdk/go/client/orchestrator/session_wire.go`,
the single conversion point every transport routes through.

Follow a turn with the existing stream API:

```go
ack, err := client.PromptSession(ctx, &orchestrator.PromptSessionRequest{
    SessionID: sessionID,
    Prompt:    "audit this directory",
})
events, err := client.SubscribeSessionEvents(ctx, &orchestrator.SubscribeSessionEventsRequest{
    SessionID:    ack.SessionID,
    FromSequence: ack.Sequence,
    Follow:       true,
})
```

### CLI

`quicbaas orchestrator prompt` follows the turn by default, so the command still
reads as a synchronous conversation even though the transport is not:

```bash
# Send a prompt and stream the turn until it completes (default).
quicbaas orchestrator prompt sess_abc123 "Write unit tests for the auth handler"

# Print the acknowledgement and exit — for scripts and CI.
quicbaas orchestrator prompt sess_abc123 "Refactor the database layer" --follow=false

# Reattach to a turn already in flight.
quicbaas orchestrator attach sess_abc123 --from 42
```

`--follow` defaults to true because the affirmative behaviour an operator asks
for when typing a prompt is "show me the answer". Interrupting the follow
detaches the CLI only; the turn keeps running on the server. A turn that ends in
`turn_failed` exits non-zero with the agent's own reason, so scripts can branch
on it.

### Ordering and concurrency

Every session event carries a monotonic per-session sequence, and the log
rejects an append that is not exactly `latest+1`. A session has several genuine
concurrent writers — background turn goroutines, other transports, and every
live attacher recording its presence — so sequence assignment goes through one
shared, retrying write path, `orchestration.AppendNextSessionEvent`. A turn's
events therefore appear in the transcript in this order:

```
prompt_submitted → turn_started → (assistant_chunk | agent_thought | tool_invocation | tool_result | file_op)* → turn_completed | turn_failed
```

### Shutdown

`WaitForTurns` blocks until every accepted turn has written its terminal event.
It is deliberately *not* wired into daemon shutdown: an agent turn runs for
minutes, and a shutdown that stalls that long is worse than a transcript that
resumes on restart. It exists so callers that need a quiescent log — tests above
all — have a synchronization point instead of a sleep.

---

## Recovery

A job is recovered from its record after a restart: see
[Lifecycle seams](#lifecycle-seams) and
[Session Reconciliation](#session-reconciliation).

A workflow may carry `settings.recovery` (`auto_restart`, default `false`;
`max_restarts`, default `3`; `restart_backoff`, default `30s`). The settings
are parsed, given defaults and stored, but **nothing reads them**: setting
`auto_restart` restarts no agent.

## Hooks Integration

Claude Code hooks are described in [architecture.md](architecture.md#hooks).

## File Locking

`FileLockService` (`pkg/orchestration/file_lock.go`, `file_lock_store.go`) is a
library for lease-based locks on file paths. **The server does not use it**: no
job takes a lock, no tool or endpoint offers one, and `settings.file_locking`
changes nothing.

| Method | Contract |
|---|---|
| `Acquire` | Takes the lock for one agent; the same agent may take it again; another agent gets `FileLockedError` |
| `Renew` | Extends the lease and checks the fencing token |
| `Release` | Only the holder may release |
| `IsLocked`, `ListLocks` | Read, and clean up expired locks |
| `WaitForRelease` | Blocks until the lock is free |

The key is `filelock:{tenant}:{project}:{sha256(path)}`. The fencing token is
the Raft term at acquisition; when the term has advanced, renewal returns
`StaleLockError`. Without Raft the token is 0 and the lease alone protects. The
recorded isolation mode does not change whether a lock is granted; see
[Workspace Isolation](architecture.md#workspace-isolation).

| Error | Sentinel | Condition |
|-------|----------|-----------|
| `FileLockedError` | `ErrFileLocked` | Locked by another agent |
| `LockNotFoundError` | `ErrLockNotFound` | Lock key does not exist |
| `StaleLockError` | `ErrStaleLock` | Fencing token behind the current Raft term |
| `LockReleaseNotOwnerError` | `ErrLockReleaseNotOwner` | Release by non-holder |
| `FileLockValidationError` | `ErrFileLockValidation` | Missing required field |

## Cost Controls

`CostTracker` (`pkg/orchestration/cost_tracker.go`, `cost_tracker_store.go`)
counts the tokens of a job's agents. The server records usage at the end of
each completed turn, and the workflow runner asks for the budget state after
each execution wave.

**A workflow's `cost_controls` has no effect today.** Nothing stores
`max_tokens_per_job` as the job's budget, so `CheckBudget` answers
`BudgetNotSetError` and no `budget_action` is taken. `max_tokens_per_agent` is
read by nothing. To limit spending, use the account limits in
[../accounts/architecture.md](../accounts/architecture.md#spend-limits).

The behaviour once a budget is stored:

| Status | Condition | Action |
|--------|-----------|---|
| `ok` | Usage below 80% of budget | none |
| `warning` | Usage at or above 80% | a log line |
| `exceeded` | Usage at or above 100% | `warn` or empty: a log line; `pause`: the job escalates; `shutdown`: the job fails |

Counters are big-endian int64 values:

| Key Pattern | Description |
|-------------|-------------|
| `cost:{tenant}:job:{job}:total` | Job token count |
| `cost:{tenant}:job:{job}:agent:{agent}` | Per-agent token count |
| `cost:{tenant}:job:{job}:budget` | Budget limit |

| Error | Sentinel | Condition |
|-------|----------|-----------|
| `BudgetExceededError` | `ErrBudgetExceeded` | Job total at or above the limit |
| `BudgetNotSetError` | `ErrBudgetNotSet` | No budget stored for the job |
| `UsageRecordError` | `ErrUsageRecord` | Failed to write a count |
| `UsageRetrievalError` | `ErrUsageRetrieval` | Failed to read a count |
| `CostInvalidInputError` | `ErrCostInvalidInput` | Missing or invalid input field |

## RAG Indexing Pipeline

The indexing tools (`pkg/api/mcp/rag_index_tools.go`) make source files searchable. The pipeline scans source files, chunks them by language, generates embeddings, and upserts vectors into namespaced storage for semantic search.

### Pipeline Overview

```
Source files --> Language detection --> Chunking --> Embedding generation --> Vector upsert
```

Each step:

1. **Scan** - Read files from disk (single file or project glob)
2. **Detect language** - Map file extension to language identifier
3. **Chunk** - Split content at double-newline boundaries with ~500 character target size
4. **Embed** - Generate embeddings via the configured embedding service
5. **Upsert** - Store vectors in the specified namespace with file metadata

### MCP Tools

The two index tools need `rag:ingest`; the status tool needs `rag:query`.

#### quicbaas_rag_index_file

Index a single file into a vector namespace.

| Parameter | Type | Required | Description |
|-----------|------|----------|-------------|
| `file_path` | string | yes | Absolute path to the file |
| `namespace` | string | yes | Vector namespace for storage |
| `model` | string | no | Embedding model override |

Returns the file path, chunk count, namespace, detected language, and timestamp.

#### quicbaas_rag_index_project

Index all matching files in a project directory.

| Parameter | Type | Required | Description |
|-----------|------|----------|-------------|
| `project_path` | string | yes | Absolute path to the project |
| `namespace` | string | yes | Vector namespace for storage |
| `file_pattern` | string | no | Glob pattern (default: `*.go`) |
| `model` | string | no | Embedding model override |

Walks the project directory matching files against the glob pattern. Files that fail to read or embed are skipped without aborting the batch. Returns aggregate counts of files and chunks indexed.

#### quicbaas_rag_index_status

Query indexing statistics for a namespace.

| Parameter | Type | Required | Description |
|-----------|------|----------|-------------|
| `namespace` | string | yes | Namespace to query |

Returns the vector count, dimension, and timestamp.

### Language Detection

File extensions are mapped to language identifiers:

| Extensions | Language |
|------------|----------|
| `.go` | go |
| `.py` | python |
| `.js` | javascript |
| `.ts` | typescript |
| `.rs` | rust |
| `.java` | java |
| `.c`, `.h` | c |
| `.cpp`, `.cc`, `.cxx`, `.hpp` | cpp |
| `.rb` | ruby |
| `.sh`, `.bash` | shell |
| `.md` | markdown |
| `.yaml`, `.yml` | yaml |
| `.json` | json |
| `.toml` | toml |
| `.sql` | sql |
| Other | text |

### Chunking Strategy

The chunker splits file content using these rules:

1. Split on double newlines (`\n\n`) as a universal section boundary
2. Accumulate sections into a chunk until adding the next section would exceed ~500 characters
3. Flush the current chunk and start a new one when the limit is reached
4. If a single section exceeds the target size, it becomes its own chunk
5. Empty sections are skipped

This approach preserves logical groupings (functions, type declarations, paragraphs) while keeping chunk sizes within embedding model limits.

### Vector Storage

Each chunk is stored with metadata:

```json
{
  "file_path": "/path/to/file.go",
  "language": "go",
  "chunk_index": 0,
  "chunk_text": "first 500 chars of the chunk..."
}
```

Chunk IDs are deterministic, generated via FNV-1a hash of `{file_path}:{chunk_index}`. This means re-indexing the same file overwrites existing vectors rather than creating duplicates.

### Vector Namespaces

Namespaces isolate vectors for different scopes:

The caller names the namespace. Use one per project (for example
`project-example`) or a shared one for search across projects.

### Error Handling

The pipeline uses typed errors for each failure mode:

| Error Type | Condition |
|------------|-----------|
| `RAGIndexFileReadError` | File cannot be read from disk |
| `RAGIndexEmbeddingError` | Embedding generation fails for a chunk |
| `RAGIndexUpsertError` | Vector upsert fails for a chunk |
| `RAGIndexGlobError` | File glob pattern fails |

Single-file indexing (`quicbaas_rag_index_file`) fails on the first error. Project indexing (`quicbaas_rag_index_project`) skips failing files and continues the batch.

### Build Tags

RAG indexing tools require both the `mcp` and `rag` build tags.

---

## Peer Messaging

`PeerMessagingService` (`pkg/orchestration/peer_messaging.go`,
`peer_messaging_store.go`) is a library for messages between agents over the
key-value store. **The server does not use it**: no tool or endpoint sends or
reads a message, and `settings.peer_messaging` changes nothing.

- A message needs `ID`, `From`, `To` and `Action`.
- `Send` checks size, duplicates and inbox capacity, then writes
  `inbox:{tenant}:{agent}:{timestamp}:{msgID}` and
  `dedup:{tenant}:{agent}:{msgID}`, and signals the subscriber without blocking.
- `Poll` returns messages since a time, oldest first.
- `Subscribe` returns a channel that holds 100 messages, one per agent. When it
  is full the signal is dropped and the message stays in the inbox.
- `Acknowledge` removes the message. The `dedup:` key stays, so a message ID is
  delivered once.
- `InboxPolicy` sets `MaxMessages`, `MaxMessageSize` and `OverflowAction`:
  `reject` refuses the new message, `drop_oldest` loses the oldest.

| Error | Sentinel | Condition |
|-------|----------|-----------|
| `InboxFullError` | `ErrInboxFull` | Inbox at capacity with `reject` |
| `MessageTooLargeError` | `ErrMessageTooLarge` | Larger than `MaxMessageSize` |
| `DuplicateMessageError` | `ErrDuplicateMessage` | Message ID already delivered |
| `PeerMessageValidationError` | `ErrPeerMessageValidation` | Missing required field |
| `PeerInboxError` | `ErrPeerInbox` | Store failure |
| `PeerSubscriptionError` | `ErrPeerSubscription` | Subscription failed |

## MCP Preconfiguration for Spawned Agents

A spawned agent (ACP backend — claude / codex / opencode — or a remote
daemon) can be handed the QuicBaaS MCP endpoint at spawn time so it
has native access to platform tools (KV, inference, …) over the Model Context
Protocol. A workflow's `mcp_scopes` are recorded with the agent and do **not**
filter tools; what an agent may do is decided by the role described here.

### Authentication: a per-session mTLS certificate, enrolled as a principal

A preconfigured MCP agent authenticates with an mTLS client certificate rather
than a bearer token. This deliberately avoids the token-renewal problem: a
generic ACP agent has no way to refresh a 15-minute platform token, so a
token-based identity would strand a long-lived session the moment its refresh
token lapsed.

The certificate is **per session**, not per host. `AgentMCPPresetResolver.Resolve`
(`pkg/server/mcp_preset_resolver.go`) mints a fresh keypair for every spawn that
carries the `quicbaas` MCP preset:

- Subject `CN=agent-<sessionID>, O=<tenantID>, OU=agents`, one-day validity,
  signed by the platform CA the MCP listener trusts for client auth.
- A tenant-scoped SPIFFE URI SAN,
  `spiffe://<trust-domain>/tenant/<tenantID>/svc/<CN>`, synthesized by the CA
  from the operator-configured `iam.spiffe_trust_domain`.
- Written to a private `0700` per-session directory (key at `0600`) and delivered
  by environment variable; the private key never leaves an mlocked buffer except
  to reach that file.

#### The certificate alone confers nothing — it must be enrolled

go-qrdb owns identity. It authenticates a client certificate **as the
certificate's Subject CommonName**, then resolves that principal's roles by
looking the subject up in the user store (go-qrdb's own
`pkg/auth/middleware` `finalizeIdentity` — not quicbaas's `pkg/auth`, which
holds no user store). A certificate no user record names proceeds *with empty
roles*, and the MCP surface is default-deny (`AuthorizeMCP`). There is no code
path by which a certificate carries authority on its own — roles are always
resolved from the store, never trusted from the credential.

So `Resolve` also **enrolls** the certificate, through
`iam.IdentityStore.EnrollAgentSessionIdentity`:

| Property | Value |
|----------|-------|
| Username (qrdb subject) | the certificate CommonName, verbatim |
| Tenant | read back off the minted certificate's SPIFFE SAN, asserted equal to the spawning tenant |
| `AuthMethods` | `["mtls"]` — nothing else can present this account |
| `CertBindings` | one binding, `qrdbsdk.ComputeSPKIThumbprint(cert)`, kind `SPKIThumbprint`, expiring with the certificate |
| Roles | exactly one: the tenant-scoped `agent-session` role |
| Email / groups | none — a session is a machine identity with no mailbox and no membership |

This is the same seam registration uses for agent **daemons**
(`EnrollFleetNodeCertIdentity`, the `agent-runtime` role); one implementation is
parameterized over the role, so a session and a daemon share every validation,
convergence rule and race resolution. They do **not** share a role or a grant.

The **tenant binding is load-bearing, not decoration.** Without the SPIFFE SAN,
qrdb falls back to the first Subject OU — `agents` on every agent certificate —
so the session would authenticate into a phantom tenant named "agents" that no
enrollment can reach. `iam.spiffe_trust_domain` is therefore required for the MCP
preset to resolve at all; there is no synthesized default, for the same reason
first boot refuses to issue the admin certificate without one (a default would
bake a fake *pinned* security identifier into every certificate). A deployment
without one gets no MCP preset and a log line saying so.

#### Revocation: the session close

The cleanup the ACP backend fires on session `Close` calls
`RevokeAgentSessionIdentity`, which **deletes** the principal. Deletion — not
disablement — is what revokes: qrdb resolves roles from the record and never
consults the certificate binding on this path, so with the record gone the same
certificate authenticates and holds nothing. The one-day certificate expiry is a
bounded backstop beneath that, not the primary control.

The revocation is idempotent (Close can fire twice, and a crashed spawn's cleanup
can run late) and it refuses to delete anything that is not one of this build's
session principals: the record must hold exactly the tenant's `agent-session`
role and be restricted to `mtls`. A CommonName is not a capability, and without
that guard a session whose CN collided with a human account or a fleet node daemon
would delete that account on close.

#### What an agent session may do

A session principal holds exactly `iam.AgentSessionGrant()`, pinned against the
`orchestration.AgentMCPScopes()` declaration:

| Scope | Tool | Purpose |
|-------|------|---------|
| `orchestrator:inference` | `quicbaas_orchestrator_inference` | sessionless model inference |
| `kv:get` | `qrdb_get` | read its tenant's key-value workspace |
| `kv:put` | `qrdb_put` | write its tenant's key-value workspace |
| `kv:list` | `qrdb_list` | enumerate keys |

The set is the floor **and** the ceiling: the role is rewritten to exactly this
on every enrollment, so a grant cannot accumulate. The absences are deliberate:

- **No `kv:delete`.** A session writes its own workspace; it must not be able to
  erase another session's or the platform's records.
- **No secrets, KMS, IAM, barrier, seal, ceremony, cluster or tenant verb.** An
  agent must not be able to administer the platform that runs it, read its
  tenant's key material, or mint another identity.
- **No orchestrator control-plane verb beyond inference.** A session cannot spawn
  siblings, dispatch work, or claim another agent's task.
- **None of the daemon's grant.** The `agent-session` and `agent-runtime` grants
  are disjoint, so neither enrollment is a route to the other's authority.

An enrolled session is admitted on those four tools and refused on every other
permissioned tool (`pkg/apimodule/module_agent_session_mcp_authz_test.go`). Tenant isolation is enforced downstream from the authenticated
tenant; a session only ever sees its own tenant's data.

Widening this set widens every spawned agent in every tenant at once, which is
why it lives in one function with one pinning test rather than at a call site.

### Delivery: the spawn environment

The selected MCP servers are delivered to the agent through its **process
environment**, not the ACP `session/new` `mcpServers` parameter (the
claude / codex / opencode agents do not share a single `mcpServers` JSON shape,
but they all inherit the spawned process environment).

At spawn, `ACPBackend.Spawn` calls `injectMCPServersEnv`
(`pkg/orchestration/acp_mcp_env.go`), which serializes the request's MCP servers
into a single self-describing environment variable:

```
QUICBAAS_MCP_SERVERS=[{"name":"quicbaas","url":"https://…/mcp","env":{…}}]
```

The value is a JSON array of `MCPServerConfig` objects. Each server's `env` map
carries connection material — for the QuicBaaS endpoint preset, the agent's mTLS
cert and key file paths. The variable is set once at the `Spawn` entry so it
reaches the initial subprocess **and** is persisted on the session for the
prompt-time relaunch. Sessions that do not opt in carry no extra environment,
and an operator-supplied `QUICBAAS_MCP_SERVERS` value is never silently
overwritten.

### Configuring it from the SDK

The `SpawnSessionRequest` carries an optional `mcp_servers` field
(`MCPServerConfig[]`) across both SDKs (TypeScript and Go) and the REST surface:

```ts
await client.orchestrator.spawnSession({
  tenantID: 'system',
  backend: 'claude',
  mcp_servers: [{ name: 'quicbaas', url: '' }],
});
```

The empty `url` asks the daemon to resolve its own MCP endpoint, so the caller
does not need to know the host or port. A daemon that serves the embedded fleet
node resolves it (`pkg/server/embedded_fleet_node.go`).

### `MCPServerConfig` shape

```
{
  "name":    "quicbaas",          // server identifier
  "url":     "https://…/mcp",     // HTTP MCP endpoint (empty = QuicBaaS preset)
  "command": "",                  // stdio server executable (alternative to url)
  "args":    [],                  // stdio server arguments
  "env":     { "KEY": "value" }   // connection material (e.g. cert/key paths)
}
```

`env` round-trips losslessly through the proto bridge (`map<string,string> env`)
and the SDK, so credential material configured at spawn reaches the agent intact.

## Orchestration Workflows

Workflow definitions control how the orchestration engine decomposes tasks, assigns agents, and reviews results.

### Workflow YAML Format

```yaml
name: <string>              # Unique workflow identifier
description: <string>       # Human-readable description
mode: <constrained|autonomous>
agents:
  - role: <string>          # Agent role: lead, coder, reviewer, etc.
    backend: <string>       # Backend name: claude, codex, ollama
    model: <string>         # Model identifier
    capabilities: [<string>]  # persistent_sessions, tool_use, file_access
    mcp_scopes: [<string>]  # Recorded only; filters no tool
    count: <int>            # Optional: number of agents with this role (default: 1)
settings:
  max_iterations: <int>    # Max review rounds before escalation
  max_parallelism: <int>   # Max concurrent work items
  poll_interval: <duration> # Forge review poll interval (e.g., 5s)
  hooks: <string>          # Registered lifecycle hook set (empty = none)
  review_criteria:
    - name: <string>        # Criterion name
      validator: <string>   # A registered validator kind: agent, command, policy, or a module's
      config: <string>      # Validator-specific config
      required: <bool>      # Whether failure blocks completion
      phase: <string>       # validating (default) or reviewing
```

### A delivery pipeline is NOT a Workflow

A Workflow is one shape of job: **a lead agent decomposing a description into a DAG of
work items executed by workers.** `handleDecompose` runs unconditionally,
nothing skips the lead, and a `constrained` workflow is refused at
validation without a `lead` role. Run a delivery pipeline through it and one
issue becomes nine work items in seven waves, with the worker prompted with an
LLM's paraphrase instead of what a person wrote.

A delivery pipeline is a **different shape over the same envelope**: no lead,
no decomposition, one persistent worker prompted with the issue contract
verbatim. That is a `JobRunner`, not a Workflow — see
[Job runners](#job-runners).

A Workflow still supplies, for the jobs that are Workflows:

| Need | Workflow field |
|---|---|
| Each job works in its own directory | the hook set's `Prepare`, which returns the directory (`settings.isolation` is checked but not applied) |
| The agent that makes the change | a worker `agents[]` entry with `persistent_sessions` |
| What is verified before publishing | `review_criteria` in the `validating` phase (e.g. `command` criteria) |
| What judges the published work | `review_criteria` in the `reviewing` phase (a module-registered kind) |
| How many review rounds before the engine gives up | `settings.max_iterations` |
| What happens at each lifecycle moment | `settings.hooks` naming a registered `JobLifecycleHooks` set |

The engine runs every workflow the same way. What a hook or a validator does
is the module's business; the engine never learns it.

### Lifecycle seams

Four generic seams let a module plug into the engine without the engine
importing it. All four are registries in `pkg/orchestration`, populated by
name at startup (a module registers from its own mount point, **before** the
engine starts). The fifth row below is not a registry: `WorkflowSettings.Hooks`
is the field a workflow selects its hook set with, listed here because it is
how the third seam is reached for a workflow job:

| Seam | Registration | What the engine does with it |
|---|---|---|
| `JobRunner` | `RegisterJobRunner(runner)` | Owns the state sequence of one shape of job. `JobConfig.Runner` selects it; empty resolves to the engine's own `workflow` runner. The runner declares its ordered non-terminal states, refuses a configuration it cannot drive before any goroutine or lease exists, and drives the job to a terminal state over the engine's `*JobRun` envelope. Full contract: [Job runners](#job-runners). |
| `TaskSource` | `RegisterTaskSource(kind, source)` | The task-source poller (`orchestration.sweep_interval`) asks every source, per **autonomous** project (`Project.Autonomous`), for new work and creates auto-spawning tasks, adopting at most what admission left room for — the project quota, the fleet's fairly divided worker capacity, and the provider pool's usage headroom ([admission and readiness](../software-factory/architecture.md#admission-and-readiness)). The source declares the provenance kind its tasks carry and the runner its tasks run under; `TaskSourceKind` is open — the engine only knows `scheduler`, `operator`, `job`. Re-polling is idempotent through the task store's guarded source index. |
| Validator | `RegisterValidator(kind, fn)` | `review_criteria[].validator` names a kind; `handleValidate` (validating phase) and `handleReview` (reviewing phase) dispatch by kind. Unknown kinds are refused at workflow validation. The built-in `command` kind runs only commands in the operator allowlist `orchestration.verification_commands`, in the job's prepared directory, ON THE DAEMON. A module whose jobs work inside a container registers its own kind instead and runs the command through `JobContext.Container` — the same allowlist, the other side of the boundary; the SDLC module's `container_command` is the one such kind. |
| `JobLifecycleHooks` | `RegisterJobHooks(name, hooks)` | Five moments. For the `workflow` runner the envelope resolves the set from `WorkflowSettings.Hooks` and `JobRun.SetState` fires the state-keyed moment; a module runner may instead call a moment directly through `JobRun.RunStage`, which still applies the operator's stage timeout, `JobStatus.stage` and the stage event, and which can re-run a moment (the `sdlc` runner re-runs `Reviewable` on each review round). The moments: `Prepare` (entering `initializing`, before any session spawns; returns the directory every session is spawned into), `Reviewable` (entering `reviewing`), `Complete` (entering `completing`), `Blocked` (entering `escalating`), `Discard` (once the job is over, however it ended, on a context detached from the job's own and bounded by `orchestration.stage_timeouts.cleanup`). A hook error fails the job with `failure_class: hook`. `JobStatus.stage` reports the last moment; a `stage` `JobEvent` is emitted per moment. |
| Workflow | `WorkflowSettings.Hooks` | Selects the hook set per workflow; see the table above. |

Per-moment bounds are `orchestration.stage_timeouts.{prepare,reviewable,complete,cleanup,blocked}`;
a zero bound takes `orchestration.DefaultStageTimeouts`. The operator's policy
(these bounds, the `ExecutionGuard` allowlist and `agent_config_dir`) has one
source: `JobRun.Policy` reads it from the agent service the job runs over
(`JobLifecyclePolicyProvider`, which the daemon's agent service satisfies), and
validators are judged through the engine's registry.

**A job that is an attempt at a Task.** `JobConfig.TaskID` names the Task the
job is an attempt at, and it is an accounting relationship only: it is the
lease subject and generation, it decides where `concludeAttempt` and the
reaper write the outcome, and it reaches hooks as `JobContext.TaskID` and
`Attempt`. The work itself is unchanged — a lead-driven job creates a Task per
work item whether or not it is an attempt at one. A module that
needs a different shape of job registers its own `JobRunner`.

**Spawn environment.** Every session the control loop spawns — worker, lead
and reviewer — passes through one preparation (`worker_spawn.go`): the
engine's own grant, the configuration directory
`orchestration.agent_config_dir` (`CLAUDE_CONFIG_DIR`), and a pooled
account (`AccountAuto`) on the backends the server pools. A session never
depends on the daemon host's ambient identity; a pooled backend with no
account to resolve fails the spawn closed rather than prompting a person to
log in.

**The grant follows the isolation.** On a Claude Code backend, a request
that states `SandboxMode: Required` takes `--dangerously-skip-permissions` —
the container is the boundary, and a containerized agent that cannot run a
command cannot build, test or read a diff. Everything else takes
`--permission-mode acceptEdits`, including a mode policy has not resolved yet,
so the operator's `ExecutionGuard` allowlist remains the authority for what
runs on the daemon host. An agent spec or runner that states its own
`--permission-mode` keeps it, which is how a read-only role (triage) narrows
itself. See [Sandboxed Agent Execution](architecture.md#sandboxed-agent-execution) for the container side: the
spawn uid is never root, and privilege inside the image is passwordless `sudo`.

**A host worker's shell is generated.** `acceptEdits` grants file edits
and no shell, so a host worker could not run `go`, `gofmt` or `make` on its
own. When `orchestration.agent_config_dir` is set, the daemon renders
`<agent_config_dir>/settings.json` at boot, where the job lifecycle policy is
built (`Server.renderWorkerSettings` → `orchestration.WriteWorkerSettings`):

| Source | Rule rendered |
|---|---|
| each `orchestration.agent_shell_allow` prefix, e.g. `go` | `Bash(go)` and `Bash(go *)` — the bare command and the command with arguments; the space is a word boundary, so `go` does not allow `gofmt` |
| each `orchestration.verification_commands` entry, e.g. `make test` | `Bash(make test)` — exact, as the `ExecutionGuard` matches it |

A rule is listed once even when both sources name it. `agent_shell_allow`
defaults to empty, which renders only the verification commands; it never
widens on its own. An empty entry, or one with a line break, is refused at
config load. The file is the engine's: one whose content differs (hand-edited
or stale) is overwritten — atomically, `0600`, in a `0700` directory created
if missing — with a WARN naming `orchestration.agent_shell_allow`, and a write
failure fails boot. Only Claude Code reads the file; codex and opencode are
not rendered, and a sandboxed worker does not depend on it. The rule syntax
is Claude Code 2.1's (`CLAUDE_CODE_VERSION` in the Makefile pins the worker
image); revisit it when that pin moves a major version.

### Workflow Modes

There are two modes, `constrained` and `autonomous`; the lead decomposes the
task in both. There is no `canned` mode: it was declared ("work items are
predefined") but never built, and it was deleted (issue #622). A
workflow with `mode: canned` is refused at validation like any unknown mode,
and the refusal names the modes that exist.

#### Constrained

The lead agent decomposes tasks into work items, but operates within the agent roles and capabilities defined in the workflow YAML. The engine enforces role boundaries, parallelism limits, and review criteria. Best for structured development tasks.

#### Autonomous

The lead agent has full control over task decomposition, agent spawning, and execution strategy. The iteration limit and the validators still apply. Best for exploratory or complex tasks where the optimal approach is unknown.

### Built-in Workflows

The workflows shipped in `workflows/`:

| Name | Mode | Agents | Gate |
|---|---|---|---|
| `software-dev` | constrained | lead, two coders, reviewer | `make test` |
| `code-review` | constrained | lead, reviewer | `make lint` |
| `autonomous` | autonomous | lead | none |

A gate command runs only when it is in `orchestration.verification_commands`.
No role names a `model:`, so each runs its backend's default model. Name a model
only when a role needs a different one, and name one that the backend's
`ListModels()` offers.

### CLI Usage

```bash
# Run with a built-in workflow
quicbaas orchestrator run "Build authentication service" --workflow software-dev

# Run with a custom workflow file
quicbaas orchestrator run "Review PR #42" --workflow-file ./my-review.yaml

# Run with defaults (no workflow specified)
quicbaas orchestrator run "Build a REST API" --backend ollama

# List available workflows
quicbaas orchestrator workflow list
quicbaas orchestrator workflow list --output json

# Show workflow details
quicbaas orchestrator workflow show software-dev
quicbaas orchestrator workflow show code-review --output yaml
```

### GPU Profiles

The tic-tac-toe example picks Ollama models by available GPU memory with a
workflow template; see
[its README](../../examples/orchestration/tictactoe/README.md).

### Creating Custom Workflows

1. Create a YAML file following the format above.
2. Place it in the `workflows/` directory or reference it with `--workflow-file`.
3. Define agent roles matching your team structure.
4. Configure `settings` for iteration limits and parallelism.

Validation rules:
- `name` is required and must be unique.
- `mode` must be `constrained` or `autonomous` (`canned` is refused, #622).
- At least one agent must be defined.
- `constrained` mode requires a `lead` role agent.

---

## Job Records and Amendments

A job's record (`JobStatus`, one KV key per tenant and job) has more than one
writer. The job's own run publishes a whole snapshot of its state. Other
writers amend the same record in between: a child spawn appends the child and
sets the lineage (`ParentJobID`, `SpawnedBy`, `SpawnedAt`), and a session
conclusion drops the session and appends an audit line. Writing the snapshot as
it stands would undo those amendments.

`storeJobStatus` (`pkg/orchestration/orchestrator.go`) therefore never does a
plain put:

- A record the store does not hold yet is created with `PutIfAbsent`.
- A record it does hold is read, has its amendments folded into the snapshot by
  `mergeJobAmendments` (`job_status_record.go`), and is replaced by a
  compare-and-swap against the exact bytes read.
- A swap that lost to another writer re-reads and merges again, up to
  `maxJobStatusSwapAttempts` times, then fails with `JobStatusContendedError`.
- A store without both verbs is refused with `JobStoreUnguardedError`;
  `updateJobStatus` refuses one for the same reason.

The merge keeps every field the snapshot owns and takes the rest from the
stored record: lineage where the snapshot has none; every stored child, ahead
of any only the snapshot has; every stored audit event the snapshot lacks
(compared whole and counted, ordered by timestamp); and no session the stored
trail records as concluded. Neither argument is modified.

---

## Fleet

The fleet registry, enrollment, heartbeat and recovery, the node daemon, its
sandbox, bind-mount allowlist, container environment and the embedded fleet
node are specified in [../agent-fleet/engineering.md](../agent-fleet/engineering.md).

## Orchestration environment

| Variable | Description | Default |
|----------|-------------|---------|
| `QUICBAAS_ORCHESTRATION_ENABLED` | Enable orchestration service | `true` |
| `QUICBAAS_ORCHESTRATION_HEARTBEAT_TIMEOUT` | Silence after which a fleet node counts as gone for session reconciliation | `90s` |
| `QUICBAAS_ORCHESTRATION_LEAD_AGENT_AGENT_ID` | System-tenant [Agent](../software-factory/engineering.md#agents) the lead agent runs as | (none) |
| `QUICBAAS_ORCHESTRATION_LEAD_AGENT_POOL_ID` | Or the pool it fails over along | (none) |

Check orchestrator health with `quicbaas orchestrator health --output json`.

## Agent Roles and Capabilities

When agents are provisioned through a workflow, each agent is assigned a role with specific capabilities. See
[Agent Identity](architecture.md#agent-identity-and-iam-integration) for IAM.

### Role Types

| Role | Purpose | Typical Backend |
|------|---------|-----------------|
| lead | Decomposes tasks, coordinates workers, reviews results | claude |
| coder | Implements code changes, runs tests | claude, codex |
| reviewer | Reviews code quality, validates output | codex, ollama |

### Capabilities

Capabilities declared in workflow YAML control what features an agent can use:

- `persistent_sessions` - Agent maintains state across prompts
- `tool_use` - Agent can invoke MCP tools
- `file_access` - Agent can read/write project files

## Naming Convention

Strict nomenclature for distinguishing infrastructure agents from AI coding agents, and for naming the QuicBaaS planes.

### Planes

QuicBaaS as a Backend-as-a-Service spans two planes; the same `quicbaasd` process serves both, but the responsibilities are distinct:

| Plane | What it does | Who calls it |
|-------|--------------|--------------|
| **Data plane** | KV / vector / secrets / KMS / messaging / object storage / time-series CRUD. The actual BaaS workload. | Application clients via the SDK |
| **Control plane** | IAM (tenants, users, roles, policies, sessions), fleet (enroll, heartbeat, dispatch), orchestrator (jobs, sessions, projects), event log, certificate authority. | `quicbaas fleet serve`, operator tools, the CLI |

The CLI flag is `--server` (it covers both planes — one process, one endpoint). Architecturally, internal narrative uses **control plane** when describing the role the fleet and orchestrator subsystems play, and **server** or **QuicBaaS server** for the addressable endpoint. The server may be a single `quicbaasd` process or a Raft-replicated cluster (via go-qrdb); from the agent's perspective the address is the same.

### Definitions

| Term | Meaning | Examples |
|------|---------|---------|
| **QuicBaaS agent** (daemon) | The infrastructure daemon (`quicbaas fleet serve`) that runs on remote systems. Handles enrollment with the control plane, fleet heartbeat, and gRPC FleetRuntime service for spawn/prompt/status/close RPCs. Reuses pkg/orchestration backends (ACPBackend, OllamaBackend, ContainerRuntime), and enforces sandbox-first execution with tenant isolation. | `quicbaas fleet serve` CLI, `pkg/fleet/daemon.go`, FleetRuntime gRPC service on port 9091, heartbeat into fleet registry |
| **AI agent** / **orchestrated agent** | An AI coding tool (Claude Code, Codex, OpenCode) managed by the QuicBaaS orchestrator. Runs inside a container or on a developer machine. | Claude Code CLI, Codex CLI, OpenCode CLI |

### Why This Distinction Matters

Without clear terminology, documentation and code become ambiguous:

- "The agent crashed" -- which agent? The infrastructure binary or the AI tool?
- "Register the agent" -- fleet registration (infrastructure) or project registration (AI agent)?
- "Agent health check" -- infrastructure heartbeat or AI session status?

Using precise terms prevents miscommunication in docs, code reviews, incident response, and operational runbooks.

### Where Each Term Is Used

#### QuicBaaS Agent (Infrastructure)

- `pkg/orchestration/fleet_registry.go` -- Fleet registry for QuicBaaS agent instances
- `pkg/orchestration/agent_identity.go` -- Agent identity and attestation
- REST API: `/api/v1/fleet` -- Register/deregister QuicBaaS agents
- MCP tools: `quicbaas_fleet_*` prefix -- Operations on the infrastructure layer

#### AI Agent / Orchestrated Agent

- `pkg/orchestration/state_machine.go` -- MemberStatus and ExecutionStatus track AI agent state
- `pkg/orchestration/cost_tracker.go` -- Token budgets per AI agent
- MCP tools: `quicbaas_orchestrator_*` prefix -- Sessions, jobs and tasks of AI agents
- Workflow definitions: `AgentRoleSpec` describes AI agent roles (lead, worker, validator)
- Container Dockerfiles: Package the AI agent CLI tools

### Style Guide

- Always write "QuicBaaS agent" (capitalized, two words) when referring to the infrastructure binary
- Always write "AI agent" or "orchestrated agent" when referring to Claude Code, Codex, or OpenCode
- Never use bare "agent" without qualification in documentation or comments
- In code, struct/variable names may use `Agent` alone when the context is unambiguous within a single package

---

## Workflow Settings Reference

`WorkflowSettings` (`pkg/orchestration/workflow_types.go`). The file format is
under [Workflow YAML Format](#workflow-yaml-format).

### Settings with an effect

| Field | Default | Effect |
|-------|---------|-------------|
| `max_iterations` | the job's value, else 10 | Review rounds before escalation |
| `max_parallelism` | 0, no limit | Work items run at once |
| `topology` | `hub_and_spoke` | `hub_and_spoke`, `hybrid` or `peer_to_peer`; checked when the lead assigns and reviews |
| `review_criteria` | none | Checks judged in the validating and reviewing phases |
| `hooks` | none | Registered `JobLifecycleHooks` set; an unknown name is refused |
| `poll_interval` | none | Interval of the forge review poll only. The job's own poll interval comes from the request, default 5s |

### Settings without an effect

These are parsed, and some are checked and given defaults, but no code acts on
them:

`timeout_per_item`, `total_timeout`, `isolation`, `peer_messaging`,
`file_locking`, `recovery`, `cost_controls`, `verbosity`, `num_ctx`,
`vector_db.enabled`, `vector_db.index_type`, `vector_db.auto_index`,
`vector_db.gpu_accelerated`.

#### Review Criteria

| Field | Type | Description |
|-------|------|-------------|
| `name` | `string` | Criterion name (required) |
| `validator` | `string` | A registered validator kind: `"agent"`, `"command"`, `"policy"`, or one a module registered with `RegisterValidator`; unknown kinds are refused |
| `config` | `string` | Validator-specific configuration; for `command`, the exact allowlisted command |
| `required` | `bool` | Whether failure blocks completion |
| `phase` | `string` | `"validating"` (default) runs before the work is published; `"reviewing"` runs on the published work and, when any reviewing criteria exist, replaces the engine's agent review |

```yaml
settings:
  max_iterations: 5
  max_parallelism: 2
  topology: hub_and_spoke
  review_criteria:
    - name: tests_pass
      validator: command
      config: "make test"
      required: true
```

### Validation

`ApplyDefaults()` runs before `Validate()`. `Validate()` refuses an unknown
topology, isolation mode, overflow action, budget action, validator kind or hook
set. `WorkflowDefinition.Validate()` also needs a name, a valid mode, at least
one agent, and a `lead` role for `constrained`.

## Job runners

A job has ONE envelope and MANY shapes. The envelope — the lease, the
heartbeat, the attempt accounting, the reaper, the events, the sessions and
the recovery — is the engine's, and it is identical for every job. The
*shape* of a job — the sequence of states it moves through and what happens
in each — is a **`JobRunner`**'s.

A delivery pipeline (one issue, one persistent worker, no lead and no
decomposition) is a different runner over the same envelope, not a second
engine and not a Workflow.

### The seam

`pkg/orchestration/job_runner.go`:

```go
const JobRunnerWorkflow = "workflow"

type JobStateSpec struct {
    State         JobState      // as it appears on JobStatus
    Label         string        // how a consumer names it to a person
    SessionBacked bool          // an agent session is doing the work here
    OffProjectBudget bool       // time in this state does not count against the project's concurrency
    IdleThreshold time.Duration // how long a job may sit here; 0 takes DefaultJobIdleThreshold
}

type JobRunner interface {
    Name() string                                       // JobConfig.Runner selects by this
    States() []JobStateSpec                             // ordered, non-terminal; [0] is the entry state
    Validate(ctx context.Context, cfg *JobConfig) error // before any goroutine or lease exists
    Run(ctx context.Context, job *JobRun) error         // nil completes the job, an error fails it
}

// Optional. A runner without it restarts an interrupted job at States()[0].
type JobResumer interface{ ResumeState(interrupted JobState) JobState }

// Optional. A runner without it takes the envelope's own answers, which are
// correct for every runner whose jobs are attempts at a task.
type JobLeasePolicy interface {
    LeaseSubject(cfg *JobConfig) string // what the lease serializes on; "" takes the envelope's
    OffProjectBudget() bool             // this job does not spend a Quotas.MaxConcurrency slot
}
```

`JobLeasePolicy` declares the two lease facts that belong to the **runner**.

`LeaseSubject` is what the job is mutually exclusive *with*. The envelope
names a task-bound job's lease after the task's source reference, so two
attempts at one issue contend; a job bound to no task falls back to its own
job id, which contends with nothing. That is right for a one-off and wrong
for a runner whose jobs are per-subject singletons — there it means every
duplicate trigger runs a second job that does the same work and writes a
competing answer. The `review` runner answers `review:<projectID>:#<number>`;
the `preflight` runner answers `preflight:<projectID>`, and the `triage`
runner answers `triage:<projectID>`, because a project's triage
pass is about the project and not about one issue — see
[sdlc/engineering.md](../sdlc/engineering.md#triage).

`OffProjectBudget` says the job does not spend a worker slot. It is carried
on the record as `JobLease.OffBudget`, because the budget has three readers —
the capacity store's own admission check and the two callers of
`CountLiveJobLeases` — and a node counting another node's lease has only the
record to read. All three answer through `JobLease.CountsAgainstBudget`, so
they cannot disagree: a budget honoured in one place and ignored in another
admits a job that then cannot run.

Both are read from **the runner the envelope is about to execute**, not from
a second lookup by name: one run has one runner, and a lease named after a
different one would be a record about work nobody does.

`JobConfig.Params` is the runner's own configuration for one job — **the
subject it is about**, in the vocabulary of whichever runner drives it.

It is **opaque to the engine**, which never reads a key and never defaults
one. Keys are namespaced by their runner (`review.pull_request`), the runner
validates them in `Validate` before any goroutine or lease exists, and the
map is copied on the way in so a caller cannot mutate a running job's
configuration. It is **persisted and displayed**, so it carries no secret:
secrets stay in the `SecretsService` and travel as references.

Registry verbs: `RegisterJobRunner`, `LookupJobRunner`, `JobRunners`,
`KnownJobStates`, `ResolveJobRunnerName`, `ValidateJobRunnerName`.
Registration is append-only and refuses a nil runner, an empty name, a runner
declaring no state (`JobRunnerRegistrationError`) and a duplicate name
(`JobRunnerAlreadyRegisteredError`); a job naming a runner nothing registered
is refused with `UnknownJobRunnerError` before the job exists.

**Registration order matters.** The orchestration startup steps run in this
order: `registerSDLCModule()` → `startOrchestration()` → the embedded fleet
node → `startSDLC()` → the embedder's hook before job recovery →
`recoverOrchestrationJobs()` → the task dispatcher. A step whose part is not
enabled is left out. So every runner is in the registry before the engine reads
it, and before `recoverOrchestrationJobs` resumes a job whose runner would
otherwise be unknown. Registration needs no runtime — `RunnerStates()` is a package
function as well as a method precisely so a host can declare a runner's
states before there is anything to drive them with — and the runtime is
attached afterwards, through an atomic pointer the registered forwarder
reads.

The order is also what lets `startOrchestration`'s `SetIdleThresholds`
validate an operator's threshold against the states the registered runners
declare: `JobIdleThresholdsFrom` reads the registry, and by then every runner
is in it.

### The envelope

`pkg/orchestration/job_run.go` — `*JobRun` is the engine's handle to one
running job, and the only thing a runner is given.

Read-only: `JobID`, `TenantID`, `Config`, `Task` (loaded when
`Config.TaskID` is set — the SDLC worker reads `Task.Description` straight
off it), `Project`, `Workflow` (workflow runner only), `StartState`,
`Resumed`, `Agents`, `Logger`, `CostTracker`.

| Verb | What it does |
|---|---|
| `SetState` | the single choke point: heartbeat, snapshot and persist, emit `state_change`, fire the state-keyed lifecycle moment (a hook error is `FailureClassHook`) |
| `Emit`, `Audit` | job events and the audit trail. The event stream never blocks the job: a full buffer (256) coalesces its **oldest** events so the newest is always delivered, and that event carries the running count under `metadata.coalesced_events`. The audit trail is the durable record |
| `Spawn`, `Prompt`, `Close`, `CloseAll`, `Sessions` | sessions, with `ApplyWorkerSpawnEnvironment` (`AgentConfigDir`, `AccountAuto`, job/project defaults) applied and each session tracked |
| `RunStage` | run one lifecycle moment directly: the operator's stage timeout, `JobStatus.stage` and the stage event, without the state→moment table |
| `Decorate` | the runner adds its own recoverable state to every snapshot (the SDLC runner adds its worker session; `ControlLoop` adds its session ids) |
| `Validators`, `Guard`, `Policy`, `Memory`, `Context`, `WorkDir`/`SetWorkDir` | what the runner's steps are judged and bounded by |
| `SetContainer`/`Container` | the containerized worker session the job's work happens in, and the path the CONTAINER calls its checkout. A runner that spawns one records it once; a validator judging the work then runs its command there — `JobContext.Container.Exec`, which pins that directory — instead of on the daemon. The SDLC runner's `container_command` verification is the caller |
| `Iteration`, `SetIteration`, `NextIteration` | the review round, carried across a resume |
| `UseHooks` | a runner may name its hook set — refused after the first `SetState` |
| `Escalate`, `Abort`, `Lease`, `Bound`, `Finished`, `Fault` | escalation, supersession, and what the accounting reads |

`pkg/orchestration/job_envelope.go` — **`launchJob` is the ONE start path.**
A job started by a caller and a job resumed after a restart differ in exactly
two values, the job ID and the state it enters, so they are the same call with
those two as arguments rather than two paths that drift:

1. look up the runner and mint the job ID;
2. load the Project; for the `workflow` runner only, resolve the Workflow and
   its hooks from `WorkflowSettings.Hooks` — an unregistered runner, an
   unknown workflow and an unknown hook set are all refused here, before any
   goroutine;
3. build the `JobRun` with leases, node, TTL, persistence, audit and cost
   tracking; `StartState` = `States()[0]` or `resumeStateFor`. `Policy()` and
   `Validators()` are resolved lazily on first use rather than wired here;
4. store the running job **before** the goroutine starts, then
   `run.execute(ctx, runner)`.

`execute` loads the Task (inside `acquireJobLease` — a task that cannot be
read fails the run, not the admission) and acquires the lease **before
`Prepare`**, so the capacity gate is enforced before anything outside the
daemon has changed.
It then starts the heartbeat, sets the start state and calls `runner.Run`.

On the way out, in this order: recover a panic as `FailureClassPanic`
(`JobPanicError`), write `completed`/`failed` if the runner did not, fire
`Discard`, stop the heartbeat, release the lease (unbound jobs only — a bound
job's lease is held until `concludeAttempt` has written the Task), mark the
run finished.

### Recovery

`resumeJob` reads the runner name off the persisted `JobStatus`, looks it up
and calls `launchJob` with the existing job ID. `resumeStateFor(runner,
interrupted)` asks `JobResumer` and otherwise restarts at `States()[0]`.

**A terminal answer is not resumed, it is recorded.** `resumeJob` checks
`IsTerminalJobState` before it launches anything: a runner that answers
`failed` or `completed` gets the state persisted and no run. That is fine for
a runner whose terminal states owe nothing to anyone, and wrong for one whose
last state still has an obligation to discharge — the `sdlc` runner's
`escalating` owes the person watching the issue the reason the job stopped.
Such a runner answers with the state itself and lets the step conclude the
job, which is what `RunnerResumeState`'s `escalating → escalating` does.

**A resumed run holds no session.** Every state a runner resumes at must
therefore be one it can drive without the sessions the dead daemon spawned,
or must send the run to a state that spawns fresh ones. Two shapes appear:

- **finishable without a worker** — a forge merge, a teardown, a park
  comment. Resume there; the work is the daemon's own half and idempotent.
- **needs a worker** — a prompt, a verification command in the checkout, a
  commit. Resume at the runner's first state, which spawns one.

A state whose answer depends on the durable record rather than on the state
name — `sdlc`'s `reviewing`, which is finishable without a worker only when
the `Delivery` records the head the container pushed — cannot be decided in
`ResumeState`, whose only input is the interrupted state. It answers with the
state, and the step reads the record and diverts. See the resume table in
[../accounts/architecture.md](../accounts/architecture.md#job-admission).

### Runner on the Task

`JobConfig.Runner`, `JobStatus.Runner` and `StartJobRequest.Runner` name the
runner; empty resolves to `workflow`. `TaskSourceSpec.Runner`, `CreateTaskRequest.Runner` and
**`Task.Runner`** carry it to the record, because a task requeued after a
failed attempt must be re-dispatched by the runner that first ran it. The
placement hints live beside it on `Task.Routing{Backend, HostAffinity,
GpuRequired}`, so a requeue dispatches under the same
constraints as the first attempt. `Task.DispatchReason` says why a pending
task is still pending; see
[Autonomous projects](#autonomous-projects).

**What it takes to dispatch depends on the runner.** The `workflow` runner
assigns work items to fleet nodes and runs the project's declared workflow,
so `autoSpawnTask` refuses without a matching online agent (backend → gpu →
host affinity) and without `Project.DefaultWorkflow`. A module's runner spawns
its own sessions and owns its own state sequence, so it needs **neither**: its
job's lease is the whole capacity check.

`JobConfig.TaskID` is an **accounting** field: lease subject and generation,
the synchronous `concludeAttempt`, the reaper's conclusion, stall membership,
and `JobContext.TaskID`/`Attempt`. A workflow job that attempts a Task still
creates its own per-item Tasks.

### The registered runners

| Runner | Shape | States |
|---|---|---|
| `workflow` (`ControlLoop`, registered by the engine's `init`) | a lead agent decomposes a description into a DAG of work items executed by workers | the engine's eleven non-terminal states |
| `sdlc` (`pkg/sdlc/runner.go`, registered by the module) | one issue, one branch, one worker; no lead, no decomposition | `initializing → executing → validating → reviewing → (re-delegating → executing \| completing) → cleanup`, plus `escalating`, and `production` between `completing` and `cleanup` under that autonomy tier. Its recovery answers per state (`runnerResumeStates`); `escalating` resumes at `escalating` so the park is delivered before the job fails |
| `triage` (`pkg/sdlc/triage_runner.go`, registered by the module) | the front half of the loop: which issues are ready to be worked, and marks them. Per **project**, not per task; one session for however many issues it judges | `initializing → executing → cleanup`. See [sdlc/engineering.md](../sdlc/engineering.md#triage) |
| `review` (`pkg/sdlc/review_runner.go`, registered by the module) | one pull request, one head, one verdict; a reviewer that writes no code | `initializing → executing → completing → cleanup`. Every interrupted review resumes at `initializing`: the forge is the record, and the first step asks it whether this head already carries this reviewer's verdict |
| `preflight` (`pkg/sdlc/preflight_runner.go`, registered by the module) | runs a project's own verification commands once on its default branch, before autonomy is switched on; it opens a worker session for the checkout and never prompts it, so there is no agent turn, and it is off the project's budget | `initializing → validating → cleanup` |

`ControlLoop` does not itself implement `JobRunner`. `workflowRunner{}` is the
stateless adapter: `Validate` requires a `Description`, `ResumeState` is
`resolveResumeState`, and `Run` builds a `ControlLoop` and calls `RunJob`.

### Reading the runners from a consumer

```
GET /api/v1/orchestrator/runners        permission: orchestrator:status
{"runners":[{"name":"sdlc","states":[{"state":"initializing","label":"Initializing","session_backed":false}, …]},
            …],
 "count":5,"total":5,"limit":25,"offset":0}
```

The list is paged like every other list here: it takes `limit`, `offset`, `sort`
and `q`, and `next_offset` is present only when more runners follow. See
[List paging, sorting and search](api.md#list-paging-sorting-and-search).

This is **registry data, not tenant data** — the runners a daemon can drive
are the same for every caller, so no tenant is derived — but it is still gated
on the orchestrator service being present, because a node that runs no
orchestrator drives no jobs. It reads `orchestrator:status`, the permission
reading the job already requires, rather than minting a new action.

The same list is on gRPC
(`quicbaas.orchestrator.v1.OrchestratorService/ListRunners`), MCP
(`quicbaas_orchestrator_list_runners`), the embedded transport and the SDKs
(`client.Orchestrator().ListRunners` in Go). The gRPC request carries no
tenant, for the same reason.

The stall detector reads the registry too, once, when it is built.
`DefaultJobIdleThresholds()` is derived from `KnownJobStates()`, so
`JobStateSpec.IdleThreshold` is what the detector acts on, and the engine's
bounds live on `workflowRunner.States()` — the runner that waits is the one
that says how long the wait may be. `SessionBacked` is read per runner: a job is
judged by the declaration of the runner that drives it. `WatchedJobStates()`,
which a configuration validator reads, is the same derived set.

**A state two runners share has one envelope-wide bound.** `mergeJobStateSpec`
folds the declarations: `IdleThreshold` takes the longest declared bound (a
shorter one would judge another runner's job late by a clock that is not its),
and `Label` takes the first non-empty in registry order. `SessionBacked` is a
disjunction, and the detector uses it only for a job whose runner is not
registered or does not declare the state. Two runners can mean different things
by one state: the workflow runner's `reviewing` is a lead session at work, and
the `sdlc` runner's `reviewing` waits on the forge with no session.
A state no runner bounds takes `DefaultJobIdleThreshold`.

**Each runner declares its own states in full.** The declaration of another
runner does not help. When a registered runner leaves `SessionBacked` off a
state it drives with a live session, a job that stalls there is reported and
left running, not ended. Each runner's own `States()` is what its tests assert
on.

**One copy remains, and it is not the engine's.**
`config.OrchestrationWatchedJobStates` restates the vocabulary for the early
refusal in `ValidateOrchestration`, because `pkg/config` cannot read
`WatchedJobStates()` without an import cycle. The two are held in step by
`TestJobIdleThresholdsFrom_RefusesAnUnknownState`, which fails on drift.

### The job page is built by runner

A client that shows one job branches on `JobStatus.runner`: an empty value is a
`workflow` job. A module runner's job has no lead and no task graph; what it
has is its attempt, stages, verification, delivery and typed end reason.

#### What the record carries

`JobStatus` has a provenance block (`pkg/orchestration/job_provenance.go`).
Its fields come from three different places:

| Field | Source | Written |
|---|---|---|
| `agent_id` | the fleet node the spawn resolved to (`RemoteACPBackend.ResolvedAgentID`) | by `JobRun.Spawn`, first spawn wins |
| `stages[]` | `{stage, entered_at}` per lifecycle moment | by `JobRun.markStage`, a repeated moment recorded again |
| `verification[]` | the last validator pipeline's results | by `JobRun.Verify` |
| `attempts[]`, `attempt_budget` | the task's attempt history and budget | derived on read |
| `terminal_reason` | `Task.ConclusionReason`, the closed vocabulary | derived on read |
| `readmit_allowed` | the task is parked (not failed) | derived on read |
| `delivery` | the task artifacts the runner published | derived on read |

**The first three persist; the last four do not.** They are the TASK's facts,
laid over a copy of the status by `withTaskProvenance` when `GetJobStatus`
reads it, because a copy taken when the job last wrote its status would be
stale for every attempt after it. The published status is immutable — it is
read by every poll and by the next snapshot — so the enrichment always copies.

**`agent_id` is not `node`.** `node` is the daemon whose control loop drove
the job; `agent_id` is the fleet node its worker session was dispatched to.
They differ whenever the work runs anywhere but the control plane, which is
the normal case.

#### Delivery is read from artifacts, never from the module

`pkg/orchestration` does not import `pkg/sdlc`. The git side of an attempt
reaches the job page because the module PUBLISHES it as Task artifacts under
names the engine owns:

| Artifact | Kind | Carries |
|---|---|---|
| `ArtifactNamePullRequest` (`pull_request`) | `url` | `Ref.Path` the URL; metadata `number`, `state`, `branch` |
| `ArtifactNameHead` (`head`) | `commit` | `Ref.SHA`, `Ref.Branch` |
| `ArtifactNameReviews` (`reviews`) | `inline` | a JSON array of `JobReviewRound` |

**Every name is scoped to the attempt** — `pull_request@a3`,
`ArtifactNameForAttempt`. `SubmitTaskArtifacts` indexes a task's artifacts by
name and REPLACES a resubmission in place, while a retried task keeps the same
record and only increments `Attempts`. With scoped names every attempt's
delivery survives and each job reads only its own.

`JobDeliveryFromArtifacts(artifacts, attempt)` takes the attempt as part of
the question rather than filtering afterwards, and returns nil when THAT
attempt published nothing — so an attempt that died early shows its own
emptiness instead of borrowing its neighbour's work. An artifact that is
PRESENT and undecodable is an error, not a silent omission.

**An offloaded artifact is resolved before it is decoded.**
`SubmitTaskArtifacts` rewrites an inline artifact past the store's inline
limit to a `kv_key` and clears `Content`, so the rounds of a long review reach
the record as a reference to bytes elsewhere. `withTaskProvenance` dereferences the reviews
artifact through the task store first, and `JobDeliveryFromArtifacts` refuses
an unresolved `kv_key` rather than treating it as absent.

#### Every runner verifies through `JobRun.Verify`

`Verify` is the only path that records what a validator said. A runner that
calls `Validators().RunPipeline` itself runs the gate and throws the answer
away, which leaves the verification panel empty on exactly the runs a reader
needs it for — a review-gate refusal and the redelegation that follows.

The names are constants in `pkg/orchestration`, referenced by `pkg/sdlc`'s
`Hooks.publish`, so a rename is a compile error.

#### `Task.ConclusionReason` is persisted

`applyConclusion` decides why a task stopped and hands the reason to the
registered observers. It is also WRITTEN to the record, and cleared
by a requeue. A reader hours later has no conclusion event to consult, and
re-deriving the reason from the resting status cannot tell an `abandoned`
attempt from an operator's hold — the two differ only in what produced them.
The block and readmit verbs write it from the same vocabulary.

#### The worker's turn

`pkg/sdlc` records each turn as `job.Audit("sdlc:agent_turn", turn.Describe())`:
a header of `key=value` counts, a blank line, then the reply. A reader splits
at the FIRST blank line, because the reply has blank lines of its own. The
counts are the daemon's measurement, not the agent's words. A worker that
answered nothing has the reply `(the worker answered with no text)`.

**Retry is `readmit_allowed`, not `state == failed`.** The action returns the
TASK to the queue, and whether that is possible is the server's answer:
`abandoned` parks and may be readmitted, `budget_exhausted` fails and is
terminal, and both are "the attempts ran out". A client never re-derives it.

#### Read GetJobStatus, not the list

`ListJobs` returns the raw persisted statuses. Only `GetJobStatus` runs
`withTaskProvenance`, so **only that path carries the attempt history, the
budget, the terminal reason, the readmit state and the delivery**. Read the job
by id before you show its detail.

#### Transports

REST
serializes `JobStatus` directly; gRPC adds fields 22–29 to
`OrchestratorGetJobStatusResponse` (`OrchestratorJobStage`,
`OrchestratorJobAttempt`, `OrchestratorJobDelivery`,
`OrchestratorJobReviewRound`, `OrchestratorJobVerification`); MCP's
`quicbaas_orchestrator_get_job_status` returns the same keys.

## Autonomous Projects

How a project runs work on its own: what turns autonomy on, how the engine
decides which pending Task starts next, and what the daemon hands a worker
container so the container — never the daemon — can clone the repositories it
needs. All of it is generic and lives in `pkg/orchestration`.

### The switch

```go
type Project struct {
    // ...
    Autonomous   bool          // the engine adopts and dispatches for this project
    ContextRepos []ContextRepo // repositories the worker clones beside the project
    Quotas       ProjectQuotas // MaxConcurrency is the one concurrency number
}
```

`Project.Autonomous` is the only thing that turns autonomous development on.
`SDLCService.Bind` sets it by default when it binds a project to a forge; with
`BindOptions.LeavePaused` it keeps the setting as it is.
It gates two loops:

- the **task-source poller** (`task_source.go`), which asks every registered
  `TaskSource` what work a project has and turns each new answer into a Task;
- the **task dispatcher** (`task_dispatcher.go`), which starts jobs for the
  Tasks that are waiting.

A **parked** project (`Project.Parked`) keeps both loops running for the work it
has already started and refuses everything new; see
[Parking a project](../projects/architecture.md#parking).

### The loops

The engine is the control loop for every autonomous project. Agents spend
tokens on code and judgement; every mechanical step is Go.

| loop | what it does | where |
|---|---|---|
| inner | a state machine over **one** `JobRun` (initializing → decomposing → scheduling → assigning → executing → validating → reviewing → completing → cleanup); one iteration is one transition, and it never sees another job | `ControlLoop.RunJob`, `pkg/orchestration/control_loop.go` |
| outer A | forge issues to Tasks: lists the open issues a project's sources report, stamps priority, adopts up to capacity in priority order | `TaskSourcePoller.Sweep`, `pkg/orchestration/task_source.go`; `IssueSource.Poll`, `pkg/sdlc/issue_source.go` |
| outer B | Tasks to jobs: orders by priority, then age, then ID, and starts as many as admission allows; it retries whatever auto-spawn missed | `TaskDispatcher.Sweep`, `pkg/orchestration/task_dispatcher.go` |
| maintenance | job-lease death, stall detection, session reconciliation | `agentServiceImpl.Sweep` (`job_admission.go`), `agentServiceImpl.SweepSessions` (`session_reconcile.go`) |

Both outer loops walk every tenant, then every autonomous project, on the
`DefaultOrchestrationSweepInterval` tick (`pkg/config/config.go`). A verified
webhook delivery runs them at once ([Nudges](#nudges)); the SDLC module's
`discovery` setting chooses between polling, webhooks and both
([sdlc/engineering.md](../sdlc/engineering.md#discovery-modes--poll-webhook-both)).

What the loops deliberately do not do:

- replace `ControlLoop`, which is the inner loop;
- merge the two outer loops into one: they serve different stages, and the
  second exists to retry what the first missed;
- ask an agent for work Go can do: classifying a red check
  ([sdlc/architecture.md](../sdlc/architecture.md#ci-failure-classification)),
  admission ([admission and readiness](../software-factory/architecture.md#admission-and-readiness)),
  the merge ([sdlc architecture](../sdlc/architecture.md)) and the credential
  tier ([the forge credential](#the-forge-credential)) are the engine's.

`Project.DefaultWorkflow` is the workflow a Task under this project is
auto-spawned into when its work runs the `workflow` runner. A module runner
such as `sdlc` does not read it. The SDLC module's `Bind` sets
`Autonomous = true`; it does not require a default workflow.

### Project scoping

A `project_id` on a task or job is the project's UUID, never its name;
`CreateTask` and `StartJob` refuse anything else with `InvalidProjectIDError`,
and an empty id means unscoped. The rule and its reasons are in
[projects/architecture.md](../projects/architecture.md#a-project-id-is-a-uuid).

Work items are scoped by the engine, not by the agent that produced them. A
lead's decomposition and a reviewer's follow-up items come back as free-form
text, so `ControlLoop.scopeWorkItems` binds every item to the project the JOB
runs under, overwriting any project the agent named itself. Each item's Task is
then created with that project, so a decomposed job's work is visible to the
project's listing and counted by its quota.

`Quotas.MaxConcurrency` bounds ONE project, and zero means unlimited. It is
enforced in four places, deliberately — and the fleet's own capacity is enforced
in a fifth:

| Where | What it does |
|---|---|
| `projectCapacityJobLeaseStore.Acquire` (`job_lease.go`) | refuses the lease — the actual boundary |
| `fleetCapacityJobLeaseStore.Acquire` (`job_lease.go`) | refuses the lease over the **deployment's** worker capacity, whatever any one project's quota permits |
| `TaskDispatcher.sweepProject` | starts only what admission left room for |
| `TaskSourcePoller.sweepProject` | adopts only what admission left room for, less the queue |
| `agentServiceImpl.checkProjectConcurrency` (`orchestrator.go`) | refuses an `AutoSpawn` dispatch at `MaxConcurrency − inflight`, before the claim |

The two lease checks are the boundary; the other three narrow the window the
lease store already states it has, and keep the queue from filling with work
nothing will start for hours.

**A per-project number is not the only bound it needs to be.** It cannot stop N
projects each inside their own quota from oversubscribing the fleet — ten
projects at three jobs each will run thirty on a fleet with eight worker slots —
and it says nothing about whether the provider pool can serve another session.
Both sweeps therefore ask an **admission controller** that considers four inputs
at once — the project quota, the fleet's worker capacity, provider usage
headroom, and the project's and tenant's own spend limits — and divides the fleet's free slots by max-min fairness, so the
aggregate bound cannot let one busy project starve every other. The fleet row
above is that bound's last-ditch check at the lease, reading the same capacity
the controller reads. See
[admission and readiness](../software-factory/architecture.md#admission-and-readiness).

`CreateTask(..., AutoSpawn: true)` goes straight to `autoSpawnTask` and reaches
neither sweep, so `checkProjectConcurrency` bounds it. The check runs
**before** `ClaimTaskSpawn`, because the claim charges the task an attempt and
a task refused for capacity has not been attempted. It computes capacity as the
dispatcher does: the quota less the project's live leases. The poller also
subtracts the queued tasks, because it decides whether to *create* work.

The refusal is `ProjectCapacityExceededError`, the same type the lease store
raises, so a task refused at admission gets the same retryable
`project_capacity_exceeded` fault class and the same retry-at. The task is
still created and still pending, with the refusal as its dispatch reason, so
the dispatcher's next sweep starts it as soon as a slot frees. Where no quota
can be *decided* — no project store, an unscoped task, no lease store, an
unknown project, no cap — the dispatch is admitted, because each of those is a
deployment in which no quota was ever configured; a project store that
**errors** is returned instead, since dispatching on a guess about a limit is
how a fleet gets oversubscribed.

### The dispatcher

```go
NewTaskDispatcher(TaskDispatcherConfig{
    Tenants, Projects, Tasks, Leases, LeaseTTL, Spawner, Admission, Logger,
})
```

`Run(ctx, interval)` sweeps at the poller's cadence beside the poller;
`Sweep(ctx)` visits every tenant's autonomous projects once; `SweepProject`
does one project now.

A project that is **not autonomous** dispatches nothing, parked or not. The
sweep still reads its pending queue so the skip is not silent: every
auto-spawned, unbound pending task gets the `dispatch_reason` "project autonomy
is off: nothing dispatches until it is switched on". Like every refusal, the
reason is written once and warned once. It is cleared when a later sweep
dispatches the task. A parked project drains only while autonomy is on (see
[Parking a project](../projects/architecture.md#parking)).

Per autonomous project, one sweep:

1. lists the project's **pending** and **in_progress** Tasks — the queue it
   dispatches from, plus the running ones, because the sweep is also the only
   thing that frees a Task bound to a job that no longer exists and a Task
   whose attempt is under way reads `in_progress`;
2. counts **inflight** = the project's live job leases;
3. computes `slots` from the sweep's admission plan — the project quota, the
   fleet's free capacity divided fairly, and the provider pool's headroom — or
   from `MaxConcurrency − inflight` alone when no controller is wired, unbounded
   when the quota is zero
   ([admission and readiness](../software-factory/architecture.md#admission-and-readiness));
4. builds the **candidates** — `AutoSpawn && SpawnedJobID == "" &&
   Status == pending && !Deferred(now) && !BudgetExhausted()` — ordered by
   `Priority` descending, then `CreatedAt` ascending, then ID;
5. starts the first `slots` of them through `TaskSpawner.SpawnTask`.

`TaskSpawner` is the seam:

```go
type TaskSpawner interface {
    SpawnTask(ctx context.Context, task *Task) (jobID string, err error)
}
```

The agent service satisfies it. Both the runner (`Task.Runner`) and the
routing hints (`Task.Routing{Backend, HostAffinity, GpuRequired}`) are read
off the **record**, so a Task dispatched an hour later runs under the runner
and routes under the constraints it would have at creation. See
[Job runners](#job-runners).

What a refusal means depends on the runner: the `workflow` runner needs a
matching online fleet node and the project's `default_workflow`, while a
module runner such as `sdlc` needs neither — it spawns its own sessions and
the job's lease is the capacity check.

#### One pending Task, one job

Auto-spawn at creation, the dispatcher's sweep and a push sweep can look at one
pending Task at the same moment, each from its own snapshot.

The **spawn claim** lets one of them start a job. `ClaimTaskSpawn` (`task_dispatcher.go`) mints the
job's identity, writes it onto `Task.SpawnedJobID` under the task store's
version check, and charges the attempt in the same write; only the spawner that
wins that claim starts a job. A spawner whose claim finds a job already there is
not a failure — it reports the winner's job and starts nothing, which is what
makes `SpawnTask` idempotent per Task.

The claim holds across nodes, not only within one process. Every task
record write commits through go-qrdb's compare-and-swap against the bytes it
read, so when two nodes claim one Task over the same version, the store lands
exactly one write; the loser re-reads, finds the winner's job, and starts
nothing. The task store refuses to edit a record over a KV store that cannot
decide a guarded swap, rather than overwrite it unguarded.

`Task.SpawnedJobID` is the Task's open attempt; `recordAttemptHistory` clears
it when an attempt concludes. A claim whose job then
fails to start is given back and the attempt refunded (`ReleaseTaskSpawnClaim`),
which returns the Task to the queue it was claimed out of. A claim held by a
process that died between the claim and the run leaves a Task naming a job with
no live lease, which the sweep's own repair frees
([the stranded binding](#a-task-bound-to-a-job-that-is-gone)).

#### The claim takes the Task off the queue

The claim is also where the Task's **status** moves, `pending -> in_progress`,
with the job as the claimant:

| | `pending -> claimed -> in_progress` | `pending -> in_progress` |
|---|---|---|
| **who claims** | an agent, through `ClaimTask` | the engine, through `ClaimTaskSpawn` |
| **why that many steps** | `claimed` means "taken, not started yet": the agent claims, then starts | there is no such gap — the claim and the dispatch are one write |

Both edges go through the one transition table (`taskTransitions`), so the
engine's claim is audited exactly like an agent's. **The engine dispatches out
of the queue and nowhere else**: a Task that is parked, already concluded, or
claimed by an agent in the window between the sweep's listing and the claim is
refused with `TaskInvalidStateError` and charged nothing, which leaves one
claimant rather than two.

A conclusion moves the Task on from `in_progress`
(`completed` / `failed` / `blocked`), and a requeue after a reaped attempt
returns it to `pending`.

#### A Task bound to a job that is gone

The claim is written **before** the job starts, so a process that dies in
between leaves a Task naming a job that never ran. The **reaper cannot repair
it**: `JobReaper.Sweep` lists LEASES and examines the unreleased ones, so a job
whose lease was never acquired — or whose lease was correctly released — has
nothing for the reaper to find.

So the sweep repairs it (`repairStrandedBindings`), which is why it lists the
running Tasks as well as the queued ones:

- **the grace period is the lease TTL** — the same clock the reaper judges
  staleness by. A binding younger than it is left alone whatever the lease store
  says, because a Task legitimately names a job whose lease does not exist yet;
- a binding older than that whose job holds **no live lease** has its attempt
  closed into `Metadata["attempt_history"]` and the Task requeued, so it is
  dispatchable again **in the same sweep**;
- a **lease store that cannot be read** repairs nothing: treating an unreadable
  store as "no live leases" would free every bound Task in the fleet at once.

The job lease is still the capacity boundary; it was never the deduplicator, and
by the time it refuses a second job the attempt is already spent.

#### Why a Task is still pending

Every Task the dispatcher looks at and declines carries the answer on the
record:

```go
type Task struct {
    // ...
    DispatchReason string // why this task is not running
}
```

| Reason | Meaning |
|---|---|
| `project at capacity: N of M concurrent jobs are running` | the quota is spent |
| `deferred until <RFC3339>` | `RetryNotBefore` is in the future (an environment fault's hold) |
| `attempt budget exhausted: N of M attempts charged` | the Task is out of attempts |
| `spawn refused: <the engine's own explanation>` | the spawner would not start it |

A refusal the engine can NAME is rendered as that name rather than as the
error's own sentence: `classifyEnvironmentFault` already turns a spent spend
cap, an account cooldown or a full project into prose written for somebody who
was not watching, so a spend refusal reads

> spawn refused: the pooled provider account serving this job has spent its
> tokens allowance for the "five-hour" window (1200 of 1000). Nothing is
> broken — this is the spend cap configured on the account. …

Everything the classifier does not recognize keeps the error's own text:
inventing a category for an unrecognized fault is how a real failure stops
being investigated. See [../accounts/architecture.md](../accounts/architecture.md#spend-limits).

The reason is written through the task store's compare-and-swap and **only
when it changed**, with one bounded retry when another writer wins the race. A
WARN is logged on the same condition, so a project sitting at capacity for an
hour writes nothing and logs nothing after the first sweep. A successful
dispatch clears the reason.

A Task with `AutoSpawn == false`, one that already has a `SpawnedJobID`, and one
that is live without one (an agent claimed it) is neither dispatched nor refused
— the dispatcher has no opinion about it.

#### Nudges

`Server.NudgeProject(ctx, tenant, project)` sweeps the **poller first, then the
dispatcher**. A verified webhook delivery says work appeared; polling first
turns that one call into a running job, where dispatching first would start
whatever was already queued and leave the new issue for the next tick.

After a restart, a nudge only polls until every resumed job holds its lease or
has ended; the dispatcher's first sweep then takes the queue.

### The worker's workspace — cloned by the container, never by the daemon

**The daemon does no clone, copy or worktree.** A daemon that cloned would own
a filesystem that has to be reaped, kept in step with the record, and reasoned
about after a crash. A container that clones owns nothing that outlives it.

It is also what keeps parallel workers apart: each has its own HEAD, index and
stash, so no worker can read another's branch as its own base or pop a stash
onto someone else's checkout. The charter adds the habit that catches the rest:
a fact read from a file outside the worker's own diff is confirmed from a ref
(`git show origin/<base>:<path>`, `git branch --contains <commit>`), not the
working copy.

What the daemon hands the container at spawn is a **spec**, decided on the
daemon and written — by the host that executes the session — into a fresh
per-spawn directory beside the session's workspace, bind-mounted read-only.
The spawn **names** its workspace rather than giving a host path, because the
host that runs it may be a fleet node on another machine
([agent-local workspaces](architecture.md#agent-local-workspaces)).

```go
spec, err := NewWorkspaceSpec(project, WorkspaceBranchPlan{
    Name: "issue/601-dispatcher-autonomy", Base: "main", Create: true,
})
files, err := NewWorkspaceSpecFiles(spec, len(forgeToken) > 0) // decided on the daemon
spawnReq.Workspace = &SessionWorkspace{TenantID: t, ProjectID: p, Key: "task-a1"}
ApplyWorkspaceSpec(spawnReq, files, signingAgentSocket)
// The executing host: WorkspaceManager.ProvisionSession(spawnReq.Workspace)
// makes <projects_root>/<t>/<p>/workspace/task-a1 and writes the spec beside it.
```

The **signing socket goes somewhere else**, and for a different reason. A
unix socket address is a fixed-size kernel field (`sun_path`, 108 bytes), and
a managed workspace spends 88 bytes on the tenant and project before a socket
name is appended, so a socket under the workspace does not fit on any
realistic projects root. It is bound under `orchestration.sockets_root`
instead — short, dedicated, created `0700` at startup, measured at startup
against the kernel's limit, and admitted by the mount policy **by
construction** rather than by an operator allowlist entry. That grant is the
narrowest one that works: the socket file itself, one directory below the
root, read-only, and actually a socket. See
[SDLC configuration](../sdlc/engineering.md#configuration).

#### The container workspace contract

**Nothing in the image makes the checkout.** The spawn clears the image's
entrypoint and runs the agent binary as the container's command
(`spawnContainerJSONRPC`), so an entrypoint that cloned would never run. The
`sdlc` runner's `initializing` step drives the clone instead, as git commands
exec'd into the container through `ContainerRuntime.Exec`
(`pkg/sdlc/checkout.go`) — from the same spec written at the path below, which
stays the one description of the checkout both sides act on.

| Path in the container | What it is |
|---|---|
| `/run/quicbaas/workspace` | the spec directory, mounted **read-only** |
| `/run/quicbaas/workspace/workspace.json` | the spec; `$QUICBAAS_WORKSPACE_SPEC` names this path |
| `/run/quicbaas/credentials` | the credential tier: a 1 MiB **tmpfs**, mounted only when the checkout needs a forge token |
| `/run/quicbaas/credentials/forge-token` | the forge token, mode `0400`, owned by the container's user; written after the container starts and removed when the session closes (see [the forge credential](#the-forge-credential)) |
| `/run/quicbaas/ssh-agent.sock` | the ephemeral, KMS-backed SSH signing agent, mounted **read-only**; `$SSH_AUTH_SOCK` names this path. The agent is started per attempt with its socket directory at `<orchestration.sockets_root>/<12 hex characters>` (`AgentOptions.SocketDir`, go-xkms `sdk/go/client/ssh`); the directory and the socket are removed when the attempt ends. The derived sockets root is per-daemon, not per-user — see [the signing socket’s root](../sdlc/engineering.md#the-signing-sockets-root) |
| `/workspace/<project name>` | the project checkout the container makes |
| `/workspace/<context repo name>` | each context repository, beside it |

`workspace.json`:

```json
{
  "project": {
    "name": "example-app",
    "repo_url": "https://git.example.com/org/example-app",
    "ref": "main"
  },
  "context_repos": [
    { "name": "handbook", "repo_url": "https://git.example.com/org/handbook", "ref": "main" }
  ],
  "branch": { "name": "issue/601-dispatcher-autonomy", "base": "main", "create": true },
  "checkout_root": "/workspace",
  "forge_token_file": "/run/quicbaas/credentials/forge-token"
}
```

**What the checkout does**, in order, every command inside the container:

1. Clone `project.repo_url` into `<checkout_root>/<project.name>` — skipped
   when the directory is already a repository, which is how a resumed attempt
   adopts the checkout its predecessor's container made.
2. Write `project.git.author` into that checkout, so a git the WORKER runs
   commits under the project's identity rather than the image's.
3. Fetch `branch.base`, and `branch.name` too when `branch.create` is false;
   then put `branch.name` on the checkout — cut from its base when it is new,
   continued from its remote when a prior attempt pushed it, so a second
   attempt keeps the pull request and its reviews.
4. Clone every entry of `context_repos` into `<checkout_root>/<name>` at its
   `ref`. They sit **beside** the project, never inside it, so nothing the
   worker reads can be committed by accident.

Authentication is the same credential-helper shape the publish steps use: the
helper names `forge_token_file` and reads it at the moment git asks, so the
value reaches no argument vector and no environment. Commits are signed through
`$SSH_AUTH_SOCK`; the signing key itself never enters the container, so a
compromised worker can ask for signatures while its container lives and holds
nothing afterwards.

Every command and its output is recorded on the job under the
`sdlc:workspace_checkout` audit event — a clone that could not reach the forge
is the most common way an attempt dies, and that record is where a person reads
why.

A session whose container has stopped or been removed is not a failed git
command. If the runtime refuses an exec because the container has stopped, or
cannot find the container, no git ran. The checkout and the pre-flight report
that as `SessionContainerGoneError`, which names the session, the container and
the runtime's own message. The evidence line starts with `!` and says the
container was gone, in place of the `$ git …` line for the command that never
ran. `CheckoutCommandError` is only for a git that ran and exited non-zero. Both are workspace faults, so the task is parked and no
attempt is charged.

#### The forge credential

The forge token never touches a disk:

- **Not on the spawn request.** The spec files the executing host writes
  beside the workspace hold `workspace.json` only. No container config,
  label, environment variable or argument carries the token, and the session
  runtime refuses a spec that names a token file among its files.
- **Delivered per session.** Once the container exists, the checkout's first
  step writes the token over an exec's standard input to
  `/run/quicbaas/credentials/forge-token`, on the credential tier's tmpfs:
  `umask 077`, then `chmod 0400`, as the container's user. A container that
  cannot take it is a workspace fault (`ForgeCredentialDeliveryError`), parked
  like any other, with the failure in the `sdlc:workspace_checkout` evidence.
- **Revoked on close.** Every session close — success, failure, a review or
  triage turn — removes the file before the container is closed. A removal that fails is `ForgeCredentialRevokeError`: logged and
  audited as `forge_credential`, naming the session and exit status, never the
  token. The close then goes ahead anyway. Releasing the workspace zeroes the
  daemon's copy.
- **Crash and reap.** A container the reaper removes takes its tmpfs, and the
  token, with it. A daemon that dies mid-job leaves the token only in the
  memory of a container the reaper will remove, and nothing on any host's
  disk.

**This is the project's stored token, delivered per session, not a token minted
per job.** What the tier holds is as long-lived as the project's credential.

**What the image must carry**, since the runner runs these in it: `git`,
`ssh-keygen` (git's `gpg.format=ssh` signing invokes it), and whatever the
binding's verification commands need — for a Go project, `make`, the Go
toolchain and the `golangci-lint` / `gosec` / `govulncheck` that `make lint`,
`make check` and `make security` are made of.
`deployments/agents/software-factory-worker/` is the one this repository builds;
see [the worker image](architecture.md#the-worker-image) and
[its SDLC settings](../sdlc/engineering.md#the-worker-image).

**No credential value ever reaches argv or the environment.** The two
environment variables the spawn sets — `QUICBAAS_WORKSPACE_SPEC` and
`SSH_AUTH_SOCK` — carry paths, not secrets.

The daemon creates the empty directory the checkout is bind-mounted through,
and clones, commits, signs and pushes nothing itself. Each of the module's git
commands, the clone included, is an argument vector the runner runs through
`Exec` in the worker's own container.

**Verification is the container's too.** The binding's `verification`
commands run through the module's `container_command` validator: the
operator's `ExecutionGuard` admits a command on the daemon, where the
operator's configuration is, and the admitted command then runs inside the
worker's container, in the checkout that container made — the same `Exec`
seam the delivery's git uses. A project whose build needs the worker image's
toolchain verifies in the environment the work was done in, and a job with no
container is refused rather than verified on the daemon.

#### Context repositories

```go
type ContextRepo struct {
    Name    string // one path segment: the directory it is cloned into
    RepoURL string
    Ref     string // branch, tag or commit
}
```

`ValidateContextRepos` refuses an empty name, `.`/`..`, a name containing a
path separator or NUL, an empty `repo_url` or `ref`, and two repositories
claiming one directory. `NewWorkspaceSpec` additionally refuses a context
repository that would occupy the project's own directory.

For example:

```
context_repos:
  - name: handbook
    repo_url: https://git.example.com/org/handbook
    ref: main
```

The worker reads it at `/workspace/handbook` while the project is at
`/workspace/example-app`, so `../handbook/...` paths resolve.

**Declare every repository the work needs.** A repository the issues reference
and the project does not declare is a repository the worker cannot reach.

#### The pre-flight — the workspace is proved before anything is prompted

After the clone and **before the first prompt**, the runner proves the checkout
is the one the spec described (`pkg/sdlc/preflight.go`). Per repository — the
project and every declared context repository — three facts, each a git probe
whose exit status is the answer:

1. the directory is a git repository (`rev-parse --git-dir`);
2. its `origin` is the remote the spec named (`remote get-url origin`);
3. `HEAD` resolves to a commit (`rev-parse HEAD`).

And for the project checkout, that `HEAD` is on the planned branch
(`rev-parse --abbrev-ref HEAD`). The pinned-commit case is the cloner's
(`verifyPinnedHead`) and is not repeated.

It **writes nothing** — no clone, no fetch, no checkout — and every probe it ran
is recorded on the job under `sdlc:workspace_preflight`, passing or failing, so
nobody has to run them again by hand.

It is not redundant with the clone. The clone is idempotent by design, because a
resumed attempt is bind-mounted through the directory its predecessor cloned
into; every skip it takes is a fact it did not establish. Three faults reach a
worker otherwise:

| Fault | Why the clone misses it |
|---|---|
| an empty checkout | nothing failed; there was nothing to fail |
| a directory holding a different repository | `isRepository` answers yes, so the clone is skipped |
| a clone killed part-way | the directory is a repository and holds no object |

A refusal **names the repository** (`WorkspaceUnfitError`), parks the task with
`workspace_unfit` — refunded, held for an operator, released by a re-label after
the repair — and posts the cause to the issue. See
[Job admission](../accounts/architecture.md#operator-faults).

The reviewer's checkout is pre-flighted the same way. There is no park there — a
review is not an attempt at a task — but a reviewer is never prompted on a tree
nobody intended, because a verdict about one is worse than no verdict: it is
submitted to the forge under a commit status.

#### Running a command inside the container

`ContainerRuntime.Exec(ctx, containerID, *ExecSpec) (*ExecResult, error)` runs
one command in a container that is already running. It exists for the steps the
SYSTEM owns rather than the agent — a delivery's commit and push happen once,
with the identity the project configured, whatever the worker said that turn —
and it is the only channel into a live session that is not the agent's own
stdio pipe.

The engine reaches it through `agentServiceImpl.ExecSession`, which resolves
the container from the session's own record: `Session.ContainerID` is reported
by the backend that launched it (the ACP backend sets it from the interactive
process) and copied onto the live record, the durable `SessionRecord` and
`SpawnSessionResponse`, so it survives a resume. `JobRun.Exec` is the verb a
runner uses, beside `Spawn` and `Prompt`.

A non-zero exit is REPORTED on `ExecResult`, not raised: a caller frequently
wants it (`git rev-parse --verify` answers by exit status). An error means the
command could not be run at all. A session with no container is refused with
`*SessionNotContainerizedError` — never run on the daemon instead, which is the
whole thing the container exists to prevent.

`ExecSession` is NOT on the `AgentService` interface and no caller-facing
transport exposes it: a remote caller able to name a session and a command
would have code execution inside another tenant's sandbox. It is an optional
capability a caller type-asserts for (`SessionExecutor`).

#### The container a REMOTE daemon created

A session dispatched to a registered fleet node daemon is sandboxed by THAT daemon:
its runtime creates the container, from its own image map, under its own mount
policy. So the container's identity exists only on the worker host, and the
spawn response is the one place it can come home from.

`SpawnSessionResponse.container_id` carries it. The daemon fills it from the
session its backend returned (`pkg/fleet` `GRPCSpawnServer.Spawn`) and the
control plane reads it into the `Session` it builds
(`RemoteACPBackend.Spawn`), from where the orchestrator copies it onto the live
record, the durable record and its own `SpawnSessionResponse` — the same three
places a local spawn writes it to.

The id belongs to the daemon's host. `ExecSession` therefore runs a command for
a remote session on the node that owns it, over the `FleetRuntime` service's
`ExecSession` call (`SessionContainerExecutor`, which `RemoteACPBackend`
implements). A node that cannot be reached fails the command; it never runs on
the control plane instead. A backend without the seam is refused with
`SessionExecUnsupportedError`.

#### The backend a REMOTE daemon serves

A daemon registers ONE primary backend and advertises the whole set it serves.
The heartbeat reports the set (`FleetNodeObservation.Backends`), reconciliation
writes the first as the registration's `Backend` and all of them into
`Capabilities`, and `FleetNodeServesBackend` — the one predicate every backend
filter in the stack shares — admits the daemon for any of them. So one daemon
answers for claude, codex and opencode, and the scheduler is right to pick it
for all three.

The name on the WIRE is what the daemon runs. Every `FleetRuntime` request
carries a backend field, and the daemon looks its runtime's backend up by that
name — so the control plane's choice of what to put there IS the choice of
model family. `RemoteACPBackend` therefore serves exactly ONE backend name,
given at construction (`RemoteACPBackendDeps.Backend`) and stamped on Spawn,
Prompt, Infer and ListModels alike, and the `Session` it returns reports that
same field. The resolver's pool consequently caches per `(daemon host,
requested backend)`: the host is the dialable target, the backend is the name
on the wire, and both vary independently. Invalidation stays per host — a
daemon replaced at the same address drops every backend cached for it.

A registration asked for a backend it does not serve is REFUSED, with the
resolver's own `NoMatchingFleetNodeError` (constraint `backend`), stashed on the
request so the API answers `no_matching_agent` rather than falling through to
an in-process backend.

The review module's `require_independent_reviewer` depends on this: it refuses
an approval from the model family that wrote the code.

#### The bearer token on a remote call

Every `FleetRuntime` call carries a bearer token the control plane gets from
its own `/oauth2/token` endpoint with the `client_credentials` grant. The token
is fetched within the CALLER'S context (`RemoteTokenSource.Token(ctx)`), so a
slow token endpoint cannot hold a REST or gRPC handler past its deadline. A
valid cached token is reused. An expired one is refreshed by a single exchange
shared by every caller that needs it; each caller waits on that exchange only
as long as its own context allows, and the exchange still completes, bounded
by its HTTP client's timeout, for the callers that remain. A token that cannot
be had fails the call with `RemoteBackendTokenError` (`errors.Is`
`ErrRemoteBackendToken`, and the caller's `context.Canceled` or
`context.DeadlineExceeded` when that came first). The RPC is not sent
unauthenticated.

A backend that could only ever send unauthenticated RPCs is never built:
`NewRemoteACPBackend` refuses a backend without a `TokenSource`, with
`ErrRemoteBackendNoTokenSource`. A custom `ConnDialer` is no exemption, even
one that dials bufconn. Only a backend given an `InProcessListener` (the
`*bufconn.Listener` embedded agents are reached over) may omit the token
source, and naming both an `InProcessListener` and a `ConnDialer` is refused
with `ErrRemoteBackendDialerConflict`. The server's backend pool passes the
listener for embedded nodes and the central token source for every other
daemon backend (go-quicbaas#1677).

#### Refused settings

`sdlc.companions` and `sdlc.worktree_root` are refused by name when the
configuration loads. Name the repositories under the project's `context_repos`
instead.

## Software Factory modules

The SDLC module, projects and pooled accounts, and prompt sets are built on
this engine and specified in
[../software-factory/engineering.md](../software-factory/engineering.md).
