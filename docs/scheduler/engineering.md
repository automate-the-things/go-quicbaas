# Scheduler — Engineering

> **Status: NORMATIVE** · Last verified: 2026-12-23
> Writing handlers, configuring the engine, and testing. Feature folder: `docs/scheduler/`.

## Layout

| Path | Role |
|---|---|
| `pkg/scheduler` | `SchedulerEngine`, job types, typed errors, firing claim interfaces |
| `pkg/scheduler/handlers` | Built-in handlers and the handler `Registry` |
| `pkg/scheduler/storage/quicbaas` | Storage: `ClusteredStorage` adds the firing claim |
| `pkg/scheduler/placement` | Placement engine |
| `pkg/service/scheduler_adapter.go` | Service over the engine: tenancy, reserved handlers |
| `cmd/quicbaas/scheduler.go`, `scheduler_placement.go` | CLI |

## Configuration

| Key | Default | Environment |
|---|---|---|
| `scheduler.enabled` | `true` | `QUICBAAS_ENABLE_SCHEDULER` |
| `scheduler.tick_interval` | `1s` | `QUICBAAS_SCHEDULER_TICK_INTERVAL` |
| `scheduler.max_concurrent_jobs` | `10` | `QUICBAAS_SCHEDULER_MAX_CONCURRENT_JOBS` |

The server sets the other engine values itself: a 30 second default timeout, 3
runs for each firing and a 5 second backoff. `scheduler.DefaultConfig()` is for a caller that
builds its own engine and has a 5 minute default timeout.

## Built-in Handlers

| Name | Registered by the server | Work |
|---|---|---|
| `kms.rotation` | with a KMS | Rotates due KMS keys |
| `ledger.pricing` | with orchestration enabled | Prices usage-ledger entries recorded without a price |
| `secrets.rotation` | with a secrets manager | Rotates due secrets |
| `kms.grace_period` | with a KMS | Disables an old key version (`key_id`, `version`); only the KMS schedules it |
| `service-job` | yes | Runs one job of a tenant's deployed service (`{"job": "<name>"}`); only the service plane schedules it |
| `noop`, `test-handler`, `cron-handler`, `retry-handler`, `delayed-handler`, `priority-handler`, `timeout-handler`, `concurrent-handler`, `kms-grace-period` | yes | Do nothing and succeed; for tests |
| `audit.cleanup`, `db.compaction` | no | The types exist in `pkg/scheduler/handlers`; a host must register them |

## Writing a Handler

```go
type JobHandler func(ctx context.Context, job *Job) (*JobResult, error)

type JobResult struct {
    Success bool
    Message string
    Output  []byte
}
```

Register it on the engine before the first job that names it is due:

```go
engine := svc.SchedulerEngine()
err := engine.RegisterHandler("reports.nightly",
    func(ctx context.Context, job *scheduler.Job) (*scheduler.JobResult, error) {
        if err := buildReport(ctx, job.Payload); err != nil {
            return nil, err
        }
        return &scheduler.JobResult{Success: true, Message: "report built"}, nil
    })
```

`handlers.Registry` groups handlers that implement `handlers.Handler` (`Name`
and `Handler`), and `RegisterAll` registers them together. A process that is not
the server uses a [remote handler](architecture.md#remote-handlers) instead.

Rules for a handler:

- Decode `job.Payload` (raw JSON) and check it first.
- Return when `ctx` ends: that is the job's timeout or the server's shutdown.
- Be safe to run again. A retry, or a run cut short by a shutdown, repeats the
  work.
- Return an error to fail the run. Every error a handler returns is retried until
  the budget is spent; there is no error type that stops the retries.
- Keep secrets out of the message, output and error: history stores them.

## Building an Engine

```go
engine := scheduler.New(config, storage)                                  // one node
engine, err := scheduler.NewWithClustering(config, storage, nodeID, leader) // cluster
```

`leader` implements `LeaderChecker` (`IsLeader() (bool, error)`), and a nil
`leader` means this node always leads. The storage must implement
`FiringClaimer`; without it, `NewWithClustering` returns an error. A cluster-wide
recurring job every node declares is a system job:
`engine.RegisterSystemJob(job)`, with an ID at or above `SystemJobIDFloor`.

## Counters

The engine and the clustered storage count what the logs would hide:
`FiringClaimsWon`, `FiringClaimsLost`, `FiringClaimErrors`, `StaleDispatches`,
`StorageErrorCount` and `StrandedFirings`. `Stats` returns the values the status
call shows. The scheduler exports no Prometheus metrics.

## Tests

- Unit tests are beside the code. They use in-memory storage or an in-process
  go-qrdb node.
- `make integration-test-cluster-scheduler` starts a three-node cluster and
  counts firings from run records, before and after the leader stops. It is not
  part of `make integration-test`.
- `make test-placement` also runs the scheduler tests of each transport, the SDK
  and the CLI.

## Workload Placement Internals

### Layout

| Path | Role |
|---|---|
| `pkg/scheduler/placement/engine.go` | Pure filter/score (`evaluate`), no store or clock — table and property tests run it in memory |
| `pkg/scheduler/placement/store.go` | `Placer`: lease-backed nodes, guarded `Place`/`Release`, reads; `Backend` seam over the qrdb SDK client |
| `pkg/scheduler/placement/placementtest` | In-memory `Backend` with qrdb compare semantics, for callers' unit tests |
| `pkg/service/placement_service.go` | Tenant resolution through `schedulerTenantResolveID` (the authenticated tenant from `pkg/tenantctx`; none bound is refused; the request never names one) and error classification |
| `pkg/api/{grpc,rest,mcp}` | Server transports; `pkg/api/grpc` also has `Jobs()` / `Placement()` clients in service shape |
| `sdk/go/client/scheduler/dispatch.go` | `Dispatch`: the one SDK⇄service mapping, used by the embedded, gRPC/Unix and REST/QUIC transports |
| `sdk/go/client/scheduler/schedulertest` | Recording job service and the job/placement conformance routines every transport test runs |

Filters run in a fixed order and report the first failure per node:
schedulable → label constraints (map-dispatched operators) → capacity (every
requested resource must be offered and free) → required affinity → required
anti-affinity → required spread. Scores: bin-pack is the node's mean
utilisation after placement across the requested resources (all offered
resources when none are requested), spread is 100 minus that; preferred terms
add or subtract their weight; a preferred spread subtracts 10 per unit of skew.

### Why placement uses raw keys

A placement compares records of five kinds in one transaction, which a
conditional save of one entity cannot express.

### Tests

- `engine_test.go` covers each filter and score rule, and random clusters for
  overcommit, anti-affinity and skew.
- `store_test.go` covers the operations over the in-memory backend, a lost
  guarded write and corrupt records.
- `arbitration_test.go` races placements against an in-process go-qrdb node.
- The transport tests drive `schedulertest.RunJobConformance` and
  `RunPlacementConformance`.
- `test/integration/placement` runs `RunPlacementConformance`, and creates,
  reads, pauses, resumes and deletes a job, on REST, gRPC, QUIC, Unix and MCP
  (`make integration-test-placement`).

Targets: `make test-placement`, `coverage-placement`, `bench-placement`.
