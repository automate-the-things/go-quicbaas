# Scheduler — Architecture

> **Status: NORMATIVE** · Last verified: 2026-08-19
> Design, component boundaries and data flow. Feature folder: `docs/scheduler/`.

## Overview

The QuicBaaS Scheduler provides a unified job scheduling system for automated tasks across the platform. It supports both system-level operations (database maintenance, audit cleanup) and tenant-scoped jobs (key rotation, grace period enforcement).

The scheduler is designed for high availability, low latency, and distributed execution using lock-free algorithms and channel-based coordination.

## Job Lifecycle States

```
                    +----------+
                    | pending  |
                    +----+-----+
                         |
            +------------+------------+
            |            |            |
            v            v            v
       +---------+  +--------+  +-----------+
       | running |  | paused |  | canceled  |
       +----+----+  +--------+  +-----------+
            |            |
            +------------+
            |
    +-------+-------+
    |               |
    v               v
+----------+   +--------+
| completed|   | failed |
+----------+   +--------+
```

| State | Description |
|-------|-------------|
| `pending` | Job is scheduled and waiting for execution time |
| `running` | Job is currently executing |
| `completed` | Job finished successfully |
| `failed` | Job execution failed (may retry based on policy) |
| `paused` | Job is temporarily suspended |
| `canceled` | Job was canceled and will not execute |

## Data Partitioning

Jobs are stored in QuicBaaS with key prefixes that separate system and tenant data.

### System Jobs

```
sys:scheduler/jobs/{jobID}
sys:scheduler/jobs/{jobID}/history/{timestamp}
sys:scheduler/handlers/{handlerType}
sys:scheduler/locks/{jobID}
```

System jobs handle platform-wide operations:
- Database compaction
- Global audit cleanup
- System health checks

### Tenant Jobs

```
t:{tenantID}:scheduler/jobs/{jobID}
t:{tenantID}:scheduler/jobs/{jobID}/history/{timestamp}
```

Tenant jobs are scoped to specific tenants:
- Key version grace periods
- Tenant-specific maintenance
- Custom scheduled tasks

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

| Owner | Scope | Examples |
|-------|-------|----------|
| System | Platform-wide | db.compaction, audit.cleanup |
| Tenant | Single tenant | kms.grace_period, custom handlers |
| Delegated | Cross-tenant | Admin-managed tenant jobs |

### Access Control

```go
type Job struct {
    ID          string
    TenantID    string    // Empty for system jobs
    OwnerType   OwnerType // System, Tenant, Delegated
    OwnerID     string    // User or service account
    HandlerType string
    // ...
}
```

## Lock-Free Design Patterns

The scheduler avoids mutexes and blocking operations for maximum throughput.

### Atomic State Transitions

```go
type JobState uint32

const (
    StatePending JobState = iota
    StateRunning
    StateCompleted
    StateFailed
    StatePaused
    StateCanceled
)

type Job struct {
    state atomic.Uint32
    // ...
}

func (j *Job) TransitionTo(newState JobState) bool {
    for {
        current := JobState(j.state.Load())
        if !isValidTransition(current, newState) {
            return false
        }
        if j.state.CompareAndSwap(uint32(current), uint32(newState)) {
            return true
        }
    }
}
```

### Channel-Based Coordination

```go
type Scheduler struct {
    jobs       chan *Job
    done       chan struct{}
    ticker     *time.Ticker
    wg         sync.WaitGroup
}

func (s *Scheduler) Run(ctx context.Context) {
    for {
        select {
        case <-ctx.Done():
            return
        case <-s.ticker.C:
            s.dispatchPendingJobs(ctx)
        case job := <-s.jobs:
            s.wg.Add(1)
            go s.executeJob(ctx, job)
        }
    }
}
```

### Distributed Locking

Job execution uses optimistic locking with atomic compare-and-swap:

```go
func (s *Scheduler) acquireJobLock(ctx context.Context, jobID string) (bool, error) {
    lockKey := fmt.Sprintf("sys:scheduler/locks/%s", jobID)
    lockValue := fmt.Sprintf("%s:%d", s.nodeID, time.Now().UnixNano())

    // Atomic put-if-absent
    return s.db.PutIfAbsent(ctx, lockKey, lockValue, s.lockTTL)
}
```

## Component Diagram

```
+------------------------------------------------------------------+
|                        QuicBaaS Scheduler                         |
+------------------------------------------------------------------+
|                                                                   |
|  +------------------+    +------------------+    +--------------+ |
|  |   Job Queue      |    |  Handler Registry|    |   Executor   | |
|  |   (channel)      |--->|   (map-based)    |--->|   (workers)  | |
|  +------------------+    +------------------+    +--------------+ |
|          ^                                             |          |
|          |                                             v          |
|  +------------------+                         +--------------+    |
|  |  Ticker Loop     |                         |   Storage    |    |
|  |  (select-based)  |                         |   (QuicBaaS) |    |
|  +------------------+                         +--------------+    |
|                                                                   |
+------------------------------------------------------------------+
           |                    |                    |
           v                    v                    v
    +------------+       +------------+       +------------+
    |    REST    |       |    gRPC    |       |    MCP     |
    +------------+       +------------+       +------------+
```

## Handler Interface

```go
type JobContext struct {
    Context   context.Context
    Job       *Job
    Logger    *slog.Logger
    DB        Database
}

type JobResult struct {
    Success bool
    Message string
    Data    map[string]any
}

type JobHandler interface {
    Type() string
    Execute(ctx *JobContext) (*JobResult, error)
    Validate(params map[string]any) error
}
```

## Retry Policy

A job's retry budget is `MaxRetries`, or the engine's `DefaultRetries` (3)
when unset, and it is **per firing**, not per job lifetime. Each failed run
increments `FailCount` and, while the budget lasts, is retried after
`RetryBackoff × FailCount`. When the budget is spent:

| Job type | Outcome |
|---|---|
| recurring | this firing is abandoned; the job moves on to its next scheduled firing, `pending` |
| one-shot / delayed | `failed` |

`FailCount` resets to zero whenever a firing ends or a new one starts: a
successful run, a recurring firing whose budget is spent, a schedule change, a
resume that skips a missed firing, and a system job re-armed at install. A run
abandoned by a dead node (`RecoverAbandonedRun`) spends the budget exactly like
a handler error. `LastError` keeps the last failure after a reset.

A single-node engine finds abandoned runs itself. Its store is open in one
process at a time, so a run recorded as `running` that the engine did not start
was left by a process that ended without concluding it. The engine ends each
such run when it starts, and again on each tick until one pass has settled them
all. A run it started itself is never ended this way, however long it takes. A
clustered engine does not do this: a job does not record which node holds its
run, and its engine holds no lease that ends when the node dies.

On a clustered engine a run is concluded through a guarded write: the
clustered store keeps one forward-only conclusion mark per job, swapped by
compare-and-swap on the transaction plane that decides firings. The executing
node and any recovering node must win it before writing the run's outcome, so
exactly one of them concludes the run; the loser writes nothing (a recovery
gets the `concluded_elsewhere` refusal). A clustered store without this guard
refuses recovery with `RecoveryUnsupportedClusteredError`.

A recurring job resumed after its scheduled run passed is rescheduled to the
schedule's next occurrence strictly after the resume — never from `LastRun`,
which for a long pause is an instant already in the past and would fire the job
on the next tick. (`LastRun` wins only when it is ahead of this node's clock,
so the new firing cannot land on the one another node just ran.)

## Graceful Shutdown

```go
func (s *Scheduler) Shutdown(ctx context.Context) error {
    close(s.done)

    // Wait for in-flight jobs with timeout
    done := make(chan struct{})
    go func() {
        s.wg.Wait()
        close(done)
    }()

    select {
    case <-done:
        return nil
    case <-ctx.Done():
        return ctx.Err()
    }
}
```

### Runs interrupted by shutdown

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

## Watch Integration for Custom Automation

QuicBaaS's Watch API enables real-time notifications when scheduled jobs affect KMS keys. This allows applications to trigger custom automation workflows such as re-encryption routines when key versions are rotated or disabled.

### KMS Key Watch Prefixes

| Prefix | Events | Use Case |
|--------|--------|----------|
| `kms/keys/` | All key changes | Monitor all key operations |
| `kms/keys/{keyID}` | Specific key changes | Monitor individual keys |
| `kms/keys/{keyID}/versions/` | Version changes | Track version lifecycle |

### Event Types

When the scheduler executes grace period jobs, the following events are emitted:

| Event Type | Description | Payload |
|------------|-------------|---------|
| `PUT` | Key metadata updated | Key with new status |
| `DELETE` | Key version removed | Key identifier |

### Example: Re-encryption Trigger

Applications can watch for key status changes and trigger custom re-encryption workflows:

```go
package main

import (
    "context"
    "encoding/json"
    "log"

    "github.com/jeremyhahn/go-quicbaas/pkg/client"
)

func main() {
    ctx := context.Background()
    db, err := client.Connect(ctx, &client.Config{
        Address: "localhost:10443",
    })
    if err != nil {
        log.Fatal(err)
    }
    defer db.Close()

    // Watch all KMS key changes
    watchCh, err := db.Watch(ctx, "kms/keys/", client.WithPrefix())
    if err != nil {
        log.Fatal(err)
    }

    for event := range watchCh {
        switch event.Type {
        case client.EventPut:
            var key KeyMetadata
            if err := json.Unmarshal(event.Value, &key); err != nil {
                log.Printf("failed to unmarshal key: %v", err)
                continue
            }

            // Check if a version was disabled (grace period expired)
            if key.Status == "disabled" {
                log.Printf("Key version disabled: %s v%d", key.ID, key.Version)
                triggerReEncryption(ctx, key.ID, key.Version)
            }

        case client.EventDelete:
            log.Printf("Key deleted: %s", event.Key)
        }
    }
}

func triggerReEncryption(ctx context.Context, keyID string, oldVersion uint64) {
    // Custom re-encryption logic:
    // 1. Query data encrypted with old version
    // 2. Decrypt with old version (still accessible during grace period)
    // 3. Re-encrypt with current version
    // 4. Update stored ciphertext
    log.Printf("Starting re-encryption for data using %s v%d", keyID, oldVersion)
}

type KeyMetadata struct {
    ID      string `json:"id"`
    Version uint64 `json:"version"`
    Status  string `json:"status"`
}
```

### Grace Period Workflow with Watches

```
┌─────────────────────────────────────────────────────────────────────────┐
│                     Key Rotation with Grace Period                       │
└─────────────────────────────────────────────────────────────────────────┘

Time ─────────────────────────────────────────────────────────────────────►

    T0                      T1 (Grace Period)                T2
    │                           │                             │
    ▼                           │                             ▼
┌─────────┐                     │                      ┌─────────────┐
│ Rotate  │                     │                      │ Disable     │
│ Key     │                     │                      │ Old Version │
└────┬────┘                     │                      └──────┬──────┘
     │                          │                             │
     │ Creates v2 (active)      │                             │ Scheduler executes
     │ v1 remains enabled       │                             │ kms.grace_period
     │                          │                             │
     ▼                          ▼                             ▼
┌─────────────────────────────────────────────────────────────────────────┐
│                         Watch Event Stream                               │
├─────────────────────────────────────────────────────────────────────────┤
│ PUT kms/keys/mykey          PUT kms/keys/mykey                          │
│   version: 2                  version: 1                                 │
│   status: active              status: disabled  ◄── Triggers automation │
└─────────────────────────────────────────────────────────────────────────┘
                                      │
                                      ▼
                          ┌─────────────────────┐
                          │ Custom Automation    │
                          │ - Re-encryption      │
                          │ - Cache invalidation │
                          │ - Audit logging      │
                          └─────────────────────┘
```

### Best Practices

1. **Use Specific Prefixes**: Watch specific key IDs rather than the entire `kms/keys/` prefix to reduce event volume.

2. **Idempotent Handlers**: Design automation handlers to be idempotent since watch events may be replayed during reconnection.

3. **Graceful Degradation**: Implement retry logic for re-encryption failures and maintain a dead-letter queue for failed operations.

4. **Monitoring**: Track watch lag and automation success rates to ensure timely processing of key lifecycle events.

5. **Security**: Ensure watch consumers have appropriate permissions and audit all automated key operations.

## Tenant Isolation

The scheduler service enforces tenant boundaries using the `TargetTenantID` field on each job rather than prefix-based key scoping.

### Tenant ID Assignment

`iam.TenantFromContext(ctx)` extracts the tenant ID from the request context. On `CreateJob`, the service sets `TargetTenantID` from the context. If the job already has a `TargetTenantID` set, the service enforces that it matches the context value and rejects mismatches with a typed error.

### Operation Enforcement

- **GetJob**: Returns the job only if its `TargetTenantID` matches the requesting tenant
- **UpdateJob**: Validates `TargetTenantID` match before applying changes
- **DeleteJob**: Validates `TargetTenantID` match before deletion
- **ListJobs**: Filters results to include only jobs where `TargetTenantID` matches the requesting tenant

### Single-Tenant Mode

When the tenant ID from context is empty, the service operates in single-tenant mode. All jobs are visible regardless of their `TargetTenantID` value, and no enforcement is applied. This maintains backward compatibility with existing single-tenant deployments.

### Cross-Tenant Access

Attempts to read, update, or delete a job belonging to a different tenant return a typed `ErrTenantAccessDenied` error. Enforcement occurs at the service layer before any storage operations execute.


---

## Scheduler — Cluster Dispatch Semantics

Scheduler jobs in go-quicbaas are stored on the Platform shard
(`PlatformShardID = 1`) which is Raft-replicated in cluster
deployments. Every node runs its own `SchedulerEngine` and polls the
same replicated storage. Without a dispatch gate, every due job
would fire on every node once per tick — correct only if the handler
is idempotent.

This page documents the gate introduced in
`pkg/scheduler/scheduler.go:NewWithClustering`.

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

Empty `nodeID` + nil `leader` (the backward-compatible default from
`scheduler.New`) preserves the pre-clustering behavior: all jobs fire,
every tick, on every node.

### Why node-affinity bypasses the leader gate

For workloads that depend on node-local state — certificate private
keys, local TLS config, BMC credentials in the local secret store —
the affine node is the only node that *can* perform the work. If
that node happened to be a follower, making it wait for leadership
would mean the work never runs. So:

> Affine jobs run on the affinity-matching node regardless of
> leadership. Cluster-wide jobs run only on the leader.

### Why the leader gate is belt-and-suspenders for cluster-wide jobs

Without the leader gate, N nodes all observe the same due job, all
call `UpdateJob(Running)`, and all invoke the handler. Raft
serializes the writes, so the jobs' storage state becomes consistent,
but the handler ran N times. Existing quicbaas handlers
(`kms_grace`, `audit_cleanup`, `db_compaction`) tolerate this
because they're idempotent — setting a flag twice, deleting
already-deleted records, etc.

ACME cert issuance is **not** idempotent in that sense: each call
consumes ACME rate-limit budget and generates a fresh keypair.
Leader-gating prevents the waste.

### Leader churn, and why the gate is not enough

The leader gate decides who *may* fire. It does not decide who
*does*, and the difference is the whole reason the firing claim
exists.

During a raft transition a brief window exists where two nodes each
believe they lead: the deposed leader has not yet learned otherwise
while its successor is already elected. Both answer `IsLeader()`
truthfully-as-they-see-it for the same tick, both pass the gate, and
both dispatch the same job. The engine's per-job stripe mutex cannot
help — the two nodes are different processes on different hosts.

**Every due job is therefore also arbitrated by a firing claim.**

### The firing claim

Each job carries one **monotonic high-water mark** at
`__sys:scheduler/claims/{scope}/{jobID}` — where `{scope}` is `sys:` or
`t:{tenantID}:`, the same discriminator job keys carry, because job IDs are
unique only within a scope, holding the latest firing any node
has claimed. Claiming firing *T* is one of:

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

Three properties worth stating because they were each chosen against
an alternative that looks reasonable:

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

The one cost, and it is real: the mark only moves forward, so a job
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

### Proving it on a 3-node cluster

`make integration-test-cluster-scheduler` boots a 3-node compose cluster
with the scheduler on. It counts firings from run records
(`GetJobHistory`), not from logs, in three tests that run in this order:

1. `TestSchedulerLeaderFiring_NodeAffinity` — a job pinned to a follower
   runs on that node only. Run records do not name the node, so the test
   checks that the pinned node's `CompletedJobs` count goes up and the
   other follower's stays the same.
2. `TestSchedulerLeaderFiring_SteadyState` — a cluster-wide `@every 4s`
   job shows the same history on all three nodes: one execution per
   firing, no missed period.
3. The target then stops the leader's container (the test runner gets no
   Docker socket). `TestSchedulerLeaderFiring_AfterLeaderStop` waits for a
   new leader. It asserts that no firing ran twice in any period, that the
   job resumes within three periods, and that no firing is missed after
   that.

The tests carry the `scheduler_proof` build tag, and only this target
passes it, so `make integration-test`, `integration-test-cluster` and any
other runner built with just the `integration` tag never compile them.
This target does not run in CI; run it by hand. Forced leadership transfer is
not covered, because the go-qrdb SDK has no transfer-leadership call.

### Wire-protocol exposure

`Job.NodeAffinity` is exposed on:

- `pkg/scheduler/types.go` — persisted JSON field `node_affinity`
- `pkg/service/scheduler_service.go` `CreateSchedulerJobRequest`
- `sdk/go/client/scheduler` `CreateJobRequest`
- `api/proto/scheduler.proto` `CreateJobRequest.node_affinity` (field 16)
- `pkg/api/grpc/server_scheduler.go` — wired in handler
- `pkg/api/rest/handlers_scheduler.go` — wired in handler (`node_affinity`)
- `pkg/api/mcp/scheduler_tools.go` — wired in tool schema + handler

External clients can schedule node-affine jobs via all exposed
protocols.

### Example: platformd cert renewal

Platformd on each node creates one job:

```go
sched.CreateJob(ctx, &scheduler.CreateJobRequest{
    Name:         "platform.cert-renewal." + nodeID,
    Handler:      "platform.cert-renewal",
    JobType:      scheduler.JobTypeRecurring,
    Schedule:     "0 2 * * *",
    NodeAffinity: nodeID,
    OwnerType:    scheduler.OwnerTypeSystem,
    OwnerID:      nodeID,
})
```

In a 3-node cluster there are three jobs (one per node, distinct
names), each firing only on its owning node via the affinity gate.
No two nodes ever race on the same cert renewal.

See `go-trusted-platform/docs/architecture/bmc-tls.md` for the
end-to-end cert lifecycle that rides on this scheduler pattern.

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

Registered today: `kms.rotation` (`handlers.KMSRotationJob`, ID
`SystemJobIDFloor+1`), the PCI DSS 3.6 cryptoperiod scan — see
[KMS architecture](../kms/architecture.md#cryptoperiod-enforcement-pci-dss-36).

### Construction cheat sheet

```go
// Single-node / test mode — no clustering:
engine := scheduler.New(config, storage)

// Cluster deployment:
engine := scheduler.NewWithClustering(config, storage, "node-A", raftChecker)

// Embedded from quicbaas service (platformd):
engine := svc.SchedulerEngine()   // raw engine for RegisterHandler, etc.
svc.Scheduler()                    // service-level surface (no RegisterHandler)
```

`LeaderChecker` is a one-method interface the caller implements
against whatever raft client is available:

```go
type LeaderChecker interface {
    IsLeader() (bool, error)
}
```

Wire in by satisfying this against the platform's existing raft
accessor (e.g., `server.IsLeader(shards.PlatformShardID)` for
qrdb-backed deployments).

## Workload Placement

The scheduler decides **where** a workload runs as well as **when** a job
fires (handbook doc 00 §R, L1 amendment 2026-10-01). The engine is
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
per-host custody exists (owner ruling R15). That design is still in
progress: see [placement, drift and actuation](../agent-fleet/placement.md),
the [placement API](../agent-fleet/api.md#placement-specs) and
[`quicbaas fleet placement`](../agent-fleet/cli.md#fleet-placement).

## Remote handlers

A handler registers in-process, so a client that reaches the scheduler over
the wire has nothing to register on. A job whose handler is named
`remote:<name>` is run by a worker that **pulls** its runs instead
(go-quicbaas#1955). The engine fires it as any job, with the same firing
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
(`quicbaas_scheduler_list_remote_runs`, `_complete_remote_run`) and embedded,
under `scheduler:read` and `scheduler:trigger`. Run times travel with
nanoseconds, so a reported run matches the started one exactly.
