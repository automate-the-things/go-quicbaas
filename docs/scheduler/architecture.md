# Scheduler — Architecture

> **Status: NORMATIVE** · Last verified: 2026-12-23
> How jobs are stored, dispatched and retried, and how workloads are placed. Feature folder: `docs/scheduler/`.

## Overview

The scheduler runs jobs at a time, on a cron expression, or after a delay.
Every server with the scheduler enabled runs one `SchedulerEngine` (`pkg/scheduler`) over the replicated
store. A job names a handler; the engine calls it when the job is due. The
service layer (`pkg/service/scheduler_adapter.go`) applies tenancy before any
engine call, and every transport calls that service. The same feature decides
where a workload runs: see [Workload Placement](#workload-placement).

## Job Lifecycle States

```mermaid
stateDiagram-v2
    [*] --> pending: create
    pending --> running: due or triggered
    running --> completed: success (one-shot, delayed)
    running --> pending: success or spent budget (recurring), or a retry
    running --> failed: retry budget spent (one-shot, delayed)
    pending --> paused: pause
    paused --> pending: resume
    pending --> failed: handler not registered, or refused
    pending --> canceled: cancel
    paused --> canceled: cancel
    failed --> canceled: cancel
```

A running job cannot be paused or canceled, and is deleted only with force. An
update leaves an empty or zero field unchanged; a new schedule starts a new
firing. The engine makes every change to one job under that job's lock.

## Data Partitioning

| Record | Key |
|---|---|
| System or delegated job | `__sys:scheduler/jobs/{id}` |
| Tenant job | `t:{tenant}:scheduler/jobs/{id}` |
| Execution | `__sys:scheduler/executions/{job}/{execution}` or `t:{tenant}:scheduler/executions/{job}/{execution}` |
| Index of tenant jobs | `__sys:scheduler/tenant-jobs/{tenant}/{id}` |
| Job ID counter | `__sys:scheduler/meta/job_id_counter` |
| Firing claim | `__sys:scheduler/claims/{scope}{id}`, where `{scope}` is `sys:` or `t:{tenant}:` |

A job ID is unique only within its scope, so a request, a trigger and a claim
all carry the scope with the ID.

## Job IDs

A job's ID is part of its storage key, so an ID handed out twice overwrites
the job that already holds it. Allocation is therefore durable:

- The counter (`__sys:scheduler/meta/job_id_counter`) holds the last ID
  allocated and is persisted on **every** allocation, before the ID is
  returned.
- `SchedulerEngine.Start` loads it through `JobStorage.InitializeJobIDCounter`;
  a store that cannot produce it fails the start with a typed
  `ErrStorageError` rather than allocating from zero.
- A store with jobs but no counter (written before the counter was durable)
  is seeded once from the highest job ID found in the system namespace and in
  every tenant's namespace.
- Single node: a mutex spans the increment and the persist.
- Cluster: the counter lives on go-qrdb's transaction plane and every
  allocation is a compare-and-swap through `pkg/cas` — the primitive that
  decides firing claims — so two nodes never hand out one ID.
- Allocated IDs stay below `SystemJobIDFloor` (2^52); `ScheduleJob` refuses a
  caller-supplied ID at or above it.

## Ownership Model

| Owner type | Namespace | Who creates it |
|---|---|---|
| `system` | system | the platform, or a system caller (its default) |
| `tenant` | the tenant's | a tenant caller (its default), or a system caller naming no other tenant |
| `delegated` | system | a system caller |

The tenant is the one the request is authenticated for
(`pkg/tenantctx`):

- A request bound to no tenant is refused.
- A request that names another tenant is refused, for a system caller too.
- A tenant caller that asks for a `system` or `delegated` job is refused.
- A tenant caller's list shows its own jobs only.

**Reserved handlers.** The API refuses, for every caller, to create a job with
or move a job to a platform handler, `kms.grace_period` or `service-job`, and to
trigger or update a job that uses one. The list of platform handlers is
`pkg/scheduler/platform_handlers.go`; the engine runs them only for a
system-owned job. A tenant caller cannot pause, resume, cancel or delete a job
of a reserved handler either, except to cancel its own `kms.grace_period` job.

## Handlers

A handler is a `scheduler.JobHandler` function registered by name on the
engine. [engineering.md](engineering.md#built-in-handlers) lists the built-in
ones. Creation does not check that the name is registered: a job with an
unknown handler fails when it fires.

## Retry Policy

The job's `max_retries` is the number of runs one firing may have, the first run
included (0 means the server default, 3): with 3, a failed run is followed by at
most two more. The wait before retry *n* is *n* times the backoff (5
seconds in the server). When the budget is spent:

- a one-shot or delayed job becomes `failed`;
- a recurring job goes on to its next firing with a fresh budget.

A job whose handler is not registered, or is a platform handler on a tenant's job,
is not retried: it becomes `failed` before a run starts, a recurring job too.

Each run ends at the job's timeout (server default 30 seconds).

A single-node engine finds abandoned runs itself. Its store is open in one
process at a time, so a run recorded as `running` that the engine did not start
was left by a process that ended without concluding it. The engine ends each
such run as a failed run when it starts, and again on each tick until one pass
has settled them all. It never ends a run it started itself this way, however
long the run takes. A clustered engine does not do this: a job does not record
which node holds its run, and its engine holds no lease that ends when the node
dies.

## Runs interrupted by shutdown

A run the engine's own shutdown cuts short — the engine context is cancelled
while the handler runs, whether the handler returns the cancellation or ignores
it — is **not** a failure, for every job type and owner:

- the job returns to `pending`; `FailCount`, `RunCount`, `LastRun` and
  `LastError` are untouched and no failure is counted;
- a firing that had come due is re-armed at the interruption instant, so it
  runs again on the next tick of whichever node picks it up. Re-arming at the
  original instant would leave it at its claim mark on a cluster, and it would
  never be claimed again. A firing still in the future (a manual trigger ran
  the job early) keeps its time;
- the execution record is kept with status `canceled` and a
  `RunInterruptedError`, since a non-idempotent handler may have begun work.

Every run outcome is written under a context detached from the engine's
cancellation and bounded by `DefaultTimeout`, so an outcome reached as the
engine stops is still recorded rather than refused, which would leave the job
`running` forever.

## Cluster Dispatch

Jobs live on the platform shard, which every node of a cluster replicates.
Every node runs an engine over the same store, so a gate and a claim decide
which one runs a due job.

### The gate

Two per-engine settings, both optional:

| Engine field | Source | Role |
|---|---|---|
| `nodeID string` | `NewWithClustering` arg | This node's identity for `Job.NodeAffinity` matching |
| `leader LeaderChecker` | `NewWithClustering` arg | Raft leader introspection for cluster-wide jobs |

And one per-job field:

| `Job.NodeAffinity` | Meaning |
|---|---|
| `""` | Cluster-wide job. Executes iff this node is leader. |
| `"X"` | Node-affine job. Executes iff `nodeID == "X"`. Leader status irrelevant. |

### Behavior matrix

| `nodeID` | `leader` | Cluster-wide job (`Affinity==""`) | Affine job (`Affinity=="X"`) |
|---|---|---|---|
| `""` | nil | always fires | always fires |
| `"N"` | nil | always fires | fires iff `X == N` |
| `""` | non-nil | fires iff `IsLeader() == true` | falls through to leader gate |
| `"N"` | non-nil | fires iff `IsLeader() == true` | fires iff `X == N` (leader status ignored) |

`scheduler.New` sets neither, so a standalone engine fires every job. A
leader check that returns an error counts as "not leader".

### Why node-affinity bypasses the leader gate

For workloads that depend on node-local state — certificate private
keys, local TLS config, BMC credentials in the local secret store —
the affine node is the only node that *can* perform the work. If
that node happened to be a follower, making it wait for leadership
would mean the work never runs. So:

> Affine jobs run on the affinity-matching node regardless of
> leadership. Cluster-wide jobs run only on the leader.

### Leader churn

The leader gate decides who may fire, not who does. During an election a
deposed leader and its successor can both pass the gate in the same tick. Every
due job is therefore also decided by a firing claim.

### The firing claim

Each job carries one **monotonic high-water mark** at
`__sys:scheduler/claims/{scope}{jobID}` — where `{scope}` is `sys:` or
`t:{tenantID}:`. It holds the latest firing any node has claimed. Claiming firing *T* is one of:

| State | Guard | Outcome |
|---|---|---|
| No mark yet | `CompareCreateRevision == 0` | created ⇒ won |
| Mark below *T* | `CompareValue` on the bytes just read | advanced ⇒ won |
| Mark at or past *T* | none — no proposal is made | lost |

Each write is a single `ExecuteTransaction` — one raft proposal whose
compare and write are evaluated together inside the state machine — so
arbitration is atomic by construction and independent of seal and
barrier configuration. The claim's identity is the job's own `NextRun`,
read from the replicated job record rather than from any local clock,
so contending nodes derive byte-identical identities.

A failed compare is a **loss, never a retry**: the loser's re-read
would only show the mark now at or past that firing.

Three rules hold this together:

- **A mark per job, not a record per firing.** Per-firing records must
  be pruned or grow forever, and pruning un-decides a decided firing:
  a contender that read *T* and then stalled finds *T*'s key gone,
  wins it again, and runs it twice. The mark makes a stale contender
  lose by comparison instead of by key presence, and bounds growth at
  one record per job — so there is nothing to prune.
- **`CompareValue` is safe here only because the mark is monotonic.**
  A value once written can never recur, so it cannot return to bytes a
  stale reader still holds. Break the monotonicity and this guard must
  become a revision compare.
- **`__sys:`, not `sys:`.** go-qrdb excludes that namespace from
  user-facing List/Scan and from MVCC restore, so arbitration state is
  not enumerable by a tenant prefix sweep. It is a discovery guard, not
  a confidentiality boundary and not a write ACL.

The mark only moves forward, so a job
whose `NextRun` is ever moved *below* its mark becomes unclaimable.
That errs toward a miss rather than a duplicate. `TriggerJob` bypasses
the claim and is the operator's recovery; `StrandedFirings()` counts
the occurrences.

### Construction is fail-closed

A **clustered** boot builds `NewWithClustering` over a
`ClusteredStorage`, and refuses to start without both the leader
checker and the claim arbiter. Neither is useful alone: without the
checker every node fires every cluster-wide job on every tick; without
the arbiter two nodes fire it during churn. They travel as one value,
so the incomplete combination cannot be constructed.

A **standalone** boot builds neither, and is unchanged. That is a
different topology, not a disabled safeguard: one scheduler has no
peer to race.

Leadership is queried live per check, never cached — a cached bool is
how a deposed leader goes on believing it leads.

### Node-affine jobs

In a cluster, a job created with `node_affinity` fires only on the node with that
ID, leader or not. A server started as a single node gives the engine no node ID,
so there the job fires whatever ID it names. Use it for work that needs that
node's own files, keys or devices.
Every transport accepts it on create. A job response does not return it, and
an update cannot change it.

### System jobs

A system job is a recurring job the platform declares on every node rather
than one a caller creates: `engine.RegisterSystemJob(job)`. Its ID is fixed and
reserved (at or above `scheduler.SystemJobIDFloor`, 2^52, which storage-assigned
IDs never reach), so every node names the same record under one storage key
and the firing claim arbitrates its firings like any other cluster-wide job.

The engine installs registered system jobs on its next tick and retries each
tick until the store accepts them, so boot does not depend on storage being
writable yet. Installing is idempotent across nodes and restarts:

| Stored record | Install does |
|---|---|
| missing | creates it; the first firing is one interval out |
| definition differs (schedule, handler, timeout, retries) | applies the definition and reschedules from `LastRun` |
| `failed` (an exhausted budget, a missing handler, or an unschedulable definition) | re-arms it to `pending` on its next firing with a fresh retry budget |
| `paused` / `canceled` | keeps the operator's status |
| `running` | waits, retrying next tick, so the run's outcome write cannot overwrite the update |

Registered by the server:

| Handler | ID | Interval | Work |
|---|---|---|---|
| `kms.rotation` | `SystemJobIDFloor+1` | 5 minutes unless configured | [KMS key rotation](../kms/architecture.md#cryptoperiod-enforcement-pci-dss-36) |
| `ledger.pricing` | `SystemJobIDFloor+2` | 1 hour | prices usage-ledger entries recorded without a price |
| `secrets.rotation` | `SystemJobIDFloor+3` | 5 minutes | rotates due secrets, when the server has a secrets manager |

## Workload Placement

The scheduler decides **where** a workload runs as well as **when** a job
fires. The engine is
`pkg/scheduler/placement`; the service is `service.PlacementService`; SDK
callers reach it as the placement methods of `Async().Scheduler()`.

It is deliberately generic. A node is an ID, a map of abstract capacities
(`cpu_millis`, `memory_bytes`, `gpu`, …) and a map of opaque labels; a
workload is an ID, a group and a map of requested resources. Domain facts — a
CPU architecture, an attestation verdict, an isolation tier, a routing domain
— are labels the caller chooses and constraints the caller writes. The engine
decides and records; **executing** a placement (starting the workload) is the
caller's job.

### Data model

| Record | Key (under `__sys:placement-t/{tenant}/`, or `__sys:placement/` for the system tenant) | Lifetime |
|---|---|---|
| Node facts | `nodes/{node}` | attached to the node's qrdb **lease** |
| Cordon / drain status | `status/{node}` | survives re-registration; cleared by uncordon or deregister |
| Allocated totals of the node's current incarnation | `alloc/{node}` | until its last placement is released |
| Per-node, per-incarnation counts of a group | `groups/{group}` | until the group's last placement is released |
| Placement, with the node incarnation it was placed against | `workloads/{workload}` | until released |

Liveness rides the lease: a node heartbeats with `RenewNode`; when it stops,
the lease expires, qrdb deletes the facts and the node drops out of every
filter. Placements are not leased: a placement whose node has gone is read
back with `orphaned: true` so the caller moves it rather than losing it.

**Incarnations.** A node that registers while it has no live record — first
time, after its lease expired, or after it deregistered — starts a new
**incarnation**. A live node's re-registration refreshes its facts and
continues the current one. It must carry the TTL the node registered with: a
different TTL is refused (400) while the node is live, because go-qrdb cannot
move a record to a new lease without the old lease's expiry deleting it. To
change a TTL, deregister the node (which ends its incarnation) and register
again. A refresh whose keep-alive the store cannot answer fails and leaves the
incarnation alone. Only a lease that go-qrdb reports gone starts a new one, so
a transient store error never orphans running workloads. A placement belongs to the incarnation it
was placed against, so a node that comes back under the same ID does not
revive its old placements. They stay `orphaned: true`, and `Place` of such a
workload is refused until the caller releases it. Their resources and group
counts do not burden the new incarnation, and releasing them leaves its
allocation untouched.

**Tenancy.** Every node and placement belongs to the tenant of the request
that wrote it. The service reads that tenant only from the authenticated
context (`pkg/tenantctx`, the same resolution the job surface uses). No
request field, header or CLI flag names it. A request with no tenant bound is
refused with `ErrForbidden` (403 / `PermissionDenied`) rather than served as
the system tenant. The system tenant is a tenant like any other: it is reached
only by binding it explicitly (`tenantctx.WithSystem`, which the embedded
transport does for an in-process caller that names no tenant), and it sees no
other tenant's nodes.

### Decision

```mermaid
flowchart LR
  R[PlacementRequest] --> V[validate]
  V --> S[snapshot: live nodes, status, allocations, referenced groups]
  S --> F[filter: schedulable, constraints, capacity, required affinity / anti-affinity]
  F --> P[required spread: skew after placing ≤ max_skew]
  P --> SC[score: binpack or spread + preferred terms; tie-break by node ID]
  SC --> T[qrdb transaction]
  T -- compares held --> OK[placement recorded]
  T -- compare lost --> S
```

The commit is **one go-qrdb transaction** whose compares cover the chosen
node's facts, status and allocation, every group the request refers to, and
the workload slot being empty. Any concurrent change to those — another
placement on the node or in a referenced group, a cordon, a drain, an expired
lease, re-registered facts — fails the compare and the decision re-runs on
fresh state, at most 16 times. Arbitration is the store's, so it holds across
every node of a cluster; nothing in the engine is a process-local lock.

`Place` is idempotent per workload: a workload already on a live,
non-draining node gets its placement back with `existing: true`. A workload on
a dead or draining node is refused (`PlacementConflictError`); the caller
releases it and places it again. `DrainNode` cordons and marks a node draining
and returns its placements; it releases nothing.

### Declarative placement across the agent fleet

Declarative workload placement (roles → nodes, a drift report, and
consent-gated moves) sits on top of the agent fleet rather than this engine.
An operator declares a placement spec that maps workload roles (`ci`,
`review`, `agent`) to fleet nodes. The fleet's reconciler (`pkg/orchestration`)
compares the spec against where work actually runs, reports drift, and records
every move it decides as an actuation. A `ci` or `review` move needs no
consent; an `agent` move raises a consent request and stays report-only until
per-host custody exists. The scheduler leader runs the comparison:
see [placement, drift and actuation](../agent-fleet/placement.md),
the [placement API](../agent-fleet/api.md#placement-specs) and
[`quicbaas fleet placement`](../agent-fleet/cli.md#fleet-placement).

## Remote handlers

A handler registers in-process, so a client that reaches the scheduler over
the wire has nothing to register on. A job whose handler is named
`remote:<name>` is run by a worker that **pulls** its runs instead.
The engine fires it as any job, with the same firing
claim, `Running` transition and timeout, and then waits for the run's result:

- `ListRemoteRuns(tenant, handlers)` returns the open runs of the named
  handlers from the job store, so a worker may ask any node. Each run carries
  its `RemoteRunRef` (job, firing, running transition), payload and deadline.
- `CompleteRemoteRun(ref, result, err)` reports one run. On the firing node the
  waiting execution records it as a local handler's outcome. On another node
  of a cluster it is concluded through the run guard (`RunConcluder`) and
  recorded there; the firing node's timeout then loses the guard and writes
  nothing. A standalone engine accepts only runs it is waiting on.
- A result for another run of the job, after the deadline or after the run was
  concluded is refused with `ErrRemoteRunNotOpen` and records nothing.

Limits: when the result lands on another node, the firing node still waits
out the timeout before it can fire the job again. Workers polling the same
handler name may each run a firing, though only one outcome is recorded, so
give each worker its own handler name (for example, one per node).

The service layer serves both calls as `service.RemoteRunService`, in the
caller's tenant only. In the Go SDK, `scheduler.NewWorker` takes a
`RemoteRunClient` and a function per `remote:` handler. It polls, runs each
open run once with its context ending at the run's deadline, and reports the
result: a returned error or a panic fails the run. Every transport serves the
two calls: gRPC and Unix (`ListRemoteRuns`, `CompleteRemoteRun`), REST and QUIC
(`GET /api/v1/scheduler/remote-runs`, `POST .../remote-runs/complete`), MCP
(the derived `quicbaas_scheduler_v1_SchedulerService_ListRemoteRuns` and
`_CompleteRemoteRun` tools) and embedded,
under `scheduler:read` and `scheduler:trigger`. Run times travel with
nanoseconds, so a reported run matches the started one exactly.
