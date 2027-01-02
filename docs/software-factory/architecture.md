# Software Factory — Architecture

> **Status: NORMATIVE** · Last verified: 2026-12-23

The **Software Factory** is the user-facing name for a QuicBaaS node that runs
AI coding agents against real repositories and delivers merged code. This page
says what its pieces are, which page documents each one, what bounds how much
work runs, and where a worker's checkout lives. The implementation contract is
in [engineering.md](engineering.md).

## What the Software Factory is, and what the pieces are called

| Piece | Package | Documented in |
|---|---|---|
| **The engine**: sessions, the job envelope and its runners, workflows, tasks and autonomy, fleet, inference backends, container trust and sandboxing | `pkg/orchestration` | [orchestration](../orchestration/architecture.md), [job admission](../accounts/architecture.md#job-admission), [autonomous projects](../orchestration/engineering.md#autonomous-projects), [sandboxed agent execution](../orchestration/architecture.md#sandboxed-agent-execution), [agent fleet](../agent-fleet/architecture.md) |
| **Projects**: the tenant-scoped record that binds a workspace, a repository, per-role agents and quotas | `pkg/orchestration/project.go`, `pkg/service/project_service.go` | [projects](../projects/architecture.md) |
| **Pooled provider accounts**: a tenant's provider logins, which a spawn uses instead of the host's identity | `pkg/orchestration/account_*.go` | [accounts](../accounts/architecture.md) |
| **Agents and pools**: named definitions of who works, and ordered lists to fail over along | `pkg/orchestration/agent_catalog*.go` | [Agents](engineering.md#agents) |
| **Prompt sets**: every instruction sent to an agent, embedded as markdown, with versioned overrides per tenant and per project | `pkg/orchestration/prompts` | [Prompt sets](engineering.md#prompt-sets) |
| **The SDLC module**: a labelled issue becomes a branch, a pull request, a review and a merge | `pkg/sdlc` | [sdlc](../sdlc/architecture.md) |

### The scope fence

The Software Factory does **not**:

- **own identity, tenancy, secrets, keys or the barrier.** It holds a tenant ID
  and asks the platform services that own them.
- **run verification or git on the daemon.** A binding's verification commands
  and the delivery's git run inside the worker's container through
  `ContainerRuntime.Exec`. A job with no containerized session is refused, not
  run locally.
- **clone anything itself.** The daemon writes a workspace spec; the container
  clones the project and its context repositories.
- **model a delivery pipeline as a Workflow.** A Workflow is a lead agent
  splitting work into a graph of tasks. Issue delivery is a separate
  `JobRunner` ([job runners](../orchestration/engineering.md#job-runners)).
- **accept a forge this build has no adapter for.** `NewForgeBackend` refuses
  an unknown one.

## Admission and readiness

Two gates stand between a forge issue and a running agent:

- **readiness** (`pkg/sdlc/readiness.go`) decides whether an issue may become a
  Task at all;
- **admission** (`pkg/orchestration/admission.go`) decides how many of a
  project's Tasks may hold a job right now.

### Admission

#### The four inputs

A quota per project does not bound the fleet: ten projects with three jobs each
ask for thirty slots, however few there are. Admission therefore reads four
inputs and decides once:

| Input | Where it comes from | Zero or absent means |
|---|---|---|
| the project's own quota | `Project.Quotas.MaxConcurrency` | unlimited for that project |
| fleet worker capacity | the slots the fleet daemons report, and `orchestration.fleet.max_concurrent_jobs` | the axis is left out, which is **not** "no slots" |
| provider usage headroom | `Account.Selectable` and `QuotaAuthority.Admit` over the project's pooled accounts | the axis is left out: nothing is pooled |
| the project's and the tenant's spend limits | `Project.Spend` and the tenant's `TenantSpendPolicy`, through `QuotaAuthority.AdmitScope` | unmetered |

The project quota is a **ceiling**. Sharing out the fleet never lifts a project
above it.

The provider axis reads each pooled account's sliding windows
([spend limits](../accounts/architecture.md#spend-limits)) and the
`AvailableAt` cooldown a provider refusal wrote. A project whose whole pool is
spent is **deferred** with a `RetryAt`. When the pool's accounts limit their
sessions, the free session slots also cap what the project may start.

The spend axis (`admission_spend.go`) reads the tenant's windows first, because
they stop every project the tenant owns, then the project's. A spent window
defers the project with axis `tenant_spend` or `project_spend`, the usage in
the reason, and a `RetryAt` when the window's oldest turn ages out. The
deferral is audited with action `spend_deferred` when it starts or changes, not
on every sweep. A limit that cannot be read fails the plan.

#### The project quota bounds worker-bearing states only

`MaxConcurrency` bounds **running workers**, not open jobs. For the SDLC runner
the states that spend a slot are `initializing`, `executing`, `validating`,
`re-delegating` and `completing`. `reviewing`, `production`, `cleanup` and
`escalating` hold no slot: a job in `reviewing` waits on CI and a reviewer, and
a job in `production` waits for a ruler to authorize the merged commit. No
worker turn runs in either.

| Piece | What it does |
|---|---|
| `JobStateSpec.OffProjectBudget` | the runner declares which of its states hold no worker (`sdlc.RunnerStates`) |
| `JobRun.SetState` → `moveBudget` | on a change between the two kinds, moves the job's lease off or back onto the budget (`JobLeaseStore.Rebudget`) |
| `projectCapacityJobLeaseStore.Rebudget` | admits a move **back onto** the budget against the slots other jobs hold; a move off is never refused |
| `JobLease.AwaitingSlot` | marks a refused return as queued demand |

- **A round waits and does not fail.** When a review or a red pipeline asks for
  another round and the project is full, the job stays in `reviewing` with its
  lease marked `AwaitingSlot`. The move is retried on the heartbeat cadence.
  The wait ends when a slot frees or the run ends. A refusal for any other
  reason is returned as an error.
- **A queued round is ahead of new work.** `CountsAgainstBudget`, which the
  capacity store, the dispatcher, the task-source poller and the plan all read,
  counts a lease that holds a slot and a lease awaiting one. Queued rounds do
  not block each other: a returning job is compared with `HoldsSlot`, the slots
  actually held.
- **The lease itself never moves.** It is held from the first state to the
  conclusion. A job resumed into `reviewing` takes its lease off the budget
  from the start.

#### A job waiting in reviewing holds no worker on any axis

| Piece | What it does |
|---|---|
| `releaseWorker` in `pkg/sdlc` | closes the worker's session and container on entry to `reviewing`, once the branch is pushed; the workspace stays |
| `JobLease.Dormant` | set whenever the job is in a state its runner declares off the budget: no container and no model session run |
| `JobLease.ClaimsWorker` | what the fleet and backend checks and the plan's fleet count (`countFleetInflight`) count against new work: a worker held, or a dormant job queued for one |
| `JobLease.HoldsWorker` | what a waking job is counted against |
| the fleet and backend `Rebudget` | admit a dormant job **waking**; going dormant is never refused |

A review round that asks for changes passes through `re-delegating` and wakes
the lease. A refusal on any axis makes the round wait. `executing` then finds
no session and returns through `initializing`, which starts a new container on
the same branch and workspace. The new session follows the project's
`session_rotation`: on `resume` (the default) its first prompt carries
`worker_resumed_note` with the released session's conversation; on `fresh` it
carries `worker_released_note`.

A review or triage job runs a container while it is off the project budget, so
it still counts on the fleet and backend axes. The stall detector reads each
job's own runner declaration, so a slow SDLC review is reported and never ended
for having no session.

#### Fleet capacity: two sources, one answer

`pkg/orchestration/fleet_capacity.go` reduces two sources to one number:

- **the fleet**: every daemon reports `max_concurrent_jobs` on each heartbeat,
  and the capacity is the sum over the daemons alive at that moment;
- **the operator**: `orchestration.fleet.max_concurrent_jobs`, a ceiling below
  what the hardware could serve.

When both answer, the **tighter one binds**.

**An unmeasured value is not zero.** The fleet sum is known only when **every**
live daemon reported a count, because a partial sum would refuse work the fleet
could serve. An empty registry is undeclared too. A daemon stops contributing
when it is disabled, offline or errored, has never sent a heartbeat, or has
been silent longer than `orchestration.heartbeat_timeout` (default 90s).

The count is a declaration, not a local limiter: the daemon does not refuse a
spawn past its own number; admission does.

#### The fairness property

The fleet's free slots are divided max-min fair, and the remainder goes to the
least-served project. This guarantees:

1. **Safety.** The shares sum to at most the free slots, and no share exceeds
   the project's own unused quota.
2. **Max-min fairness.** A project that asks for no more than an equal share
   receives all of it. Capacity nobody wants goes to those that do, and nobody's
   share is cut to serve a project asking for more than its equal share.
3. **No starvation.** When slots are fewer than the projects asking, they go to
   the projects with the fewest live jobs, least recently started first. With P
   projects and F free slots, every asking project is served within
   **⌈P/F⌉ sweeps**.

#### Where it is enforced

| Where | What it does |
|---|---|
| `AdmissionController.Plan` | reads all four inputs once per sweep and divides the fleet; both sweeps consult the one plan |
| `TaskSourcePoller.sweepProject` | adopts at most `AdoptionSlots()` new specs, in priority order |
| `TaskDispatcher.sweepProject` | starts at most `DispatchSlots()` queued Tasks, in priority order |
| `projectCapacityJobLeaseStore.Acquire` | refuses a lease over the **project's** quota |
| `fleetCapacityJobLeaseStore.Acquire` | refuses a lease over the **fleet's** capacity |

The two lease checks catch what no sweep sees, such as a job started directly.
They read the same `FleetCapacityReader` as the plan.

`ProjectCapacityExceededError` means raise a project quota.
`FleetCapacityExceededError` means add a worker or raise the configured ceiling.

**Fail closed.** A read failure returns an error and no plan, and the sweep
ends. An *undeclared* capacity admits; a capacity read that *failed* does not.

#### Configuration

```yaml
orchestration:
  fleet:
    max_concurrent_jobs: 8   # 0 = no operator ceiling (default)
  heartbeat_timeout: 90s     # a daemon silent longer than this stops counting
```

```yaml
# the fleet node daemon, per host
max_concurrent_jobs: 4       # 0 = this host reports no count (default)
```

### Readiness

`ReadinessEvaluator.Evaluate` applies six predicates in a fixed order, cheapest
first. The first one that fails decides:

| Predicate | Verdict when it fails |
|---|---|
| open, and carrying the trigger label | `not_triggered`: skip |
| not held by the `task:blocked` label | `held`: skip |
| acceptance criteria present (opt-in) | `no_acceptance_criteria`: not adopted |
| not already owned by a live session | `owned`: skip |
| not already closed by a pull request | `closed_by_pull_request`: skip |
| declared dependencies satisfied | `park` or `refuse` |

A predicate that cannot be decided gives `undecidable`: the issue is left where
it is.

The policy is `readiness` on the project binding (`ReadinessPolicy`):

| Field | Meaning | Default |
|---|---|---|
| `require_acceptance_criteria` | refuse an issue with no acceptance section | off |
| `acceptance_headings` | the headings that count as one | `acceptance`, `acceptance criteria`, `definition of done`, `verification` |
| `skip_dependencies` | do not check declared dependencies | off |
| `max_dependency_depth` | how far one chain is followed | 8 |

#### Issues a pull request already closes

An issue that an open pull request says it closes is not adopted. Two sources
establish the claim:

- **the pull request's text.** Once per sweep the source lists the repository's
  open pull requests and reads the closing keywords in each title and body:
  `close`, `closes`, `closed`, `fix`, `fixes`, `fixed`, `resolve`, `resolves`,
  `resolved`, followed by `#<n>`, `owner/repo#<n>` or the issue's URL. Only the
  bound repository on the bound forge counts (`pkg/sdlc/closing_refs.go`).
- **the forge's own link.** A forge that implements `IssueLinkReader` is asked
  which pull requests it links to the issue. Only the Gitea adapter does, from
  the issue timeline (`forge_gitea_links.go`). The read runs only for an issue
  nothing else has refused or claimed.

A skipped issue is audited once as `sdlc:adoption_skipped`, naming the issue
and the pull request.

Only an **open** pull request holds its issue. Once it is merged or closed, an
issue that is still open and labelled is offered again on the next sweep. When
the forge cannot answer a listing or a link read, nothing is adopted from that
project on that sweep.

#### Declared dependencies

An issue declares what it waits for in its body or in a comment, at the start
of a line, in any letter case:

```
Blocked by: example/library#123, #456
Requires release: example/library@v0.9.5
```

`Blocked by` is satisfied when the issue closes. `Requires release` is
satisfied when the tag exists on the forge (`ForgeBackend.GetTag`). **Merged is
not released**: a consumer that pins a version needs the tag, so an issue that
needs both states both.

#### Parking, not waiting

A dependency-blocked issue is adopted **as a parked Task**, created blocked in
one write (`TaskSourceSpec.Park` → `CreateTaskRequest.Park`). It holds no
session, no container and no lease. `UnblockSweeper` examines its typed
`UnblockCondition` at boot and every `sdlc.unblock_sweep_interval` (default
`10m`), and readmits the Task when the condition clears, unless the Task has
spent its attempt budget or the issue carries the `task:blocked` hold.
Readmission also removes the issue's `factory:blocked` label.

A park whose reason carries **no** `unblock[kind=…]` condition is readmitted by
the sweep only when it is a `needs_info` or `escalated` park and an owner has
ruled on it in a comment. Any other such park needs a person's `readmit`. A
condition the sweep cannot decide is left where it is.

#### Cycles and depth

The dependency walk keeps the current path, which detects a cycle, and a
**visited set**, so an issue that two others depend on is read once and is not
refused as a cycle. A **depth bound** (`max_dependency_depth`) refuses a longer
chain instead of calling it satisfied. A cycle, a chain that is too long and a
malformed declaration all refuse the issue with `TaskBlockKindNeedsInfo`, because a person must edit an
issue to clear it.

## Workspace storage tiers

Where a sandboxed agent's checkout lives, what bounds it, and what makes its
work survive the container. By default the checkout is bind-mounted from the
host, so every clone, build and edit is written to the host's disk. The
**ephemeral** tier puts the checkout in a sized tmpfs inside the container.

Implementation: `pkg/orchestration/workspace_storage.go`,
`pkg/orchestration/job_turn_push.go`, `pkg/sdlc/publish.go`.

### The three tiers

| Tier | What it holds | Where it lives | Survives the container |
|---|---|---|---|
| **ephemeral** | the checkout | container-local tmpfs, inside the memory cgroup | no; the branch survives by being pushed |
| **shared persistent** | caches kept across attempts, such as the module cache | host bind mounts (`SpawnSessionRequest.ExtraMounts`) authorized by `MountPolicy` | yes |
| **per-session persistent** | the transcript and the branch | the daemon's session log; the forge | yes |

An ephemeral checkout leaves the cache mounts alone.

### Storage configuration

The tier is a property of the **project record**, never of a spawn request, so
a caller cannot discard another project's checkout by asking for one.

| Field | Unit | Zero value |
|---|---|---|
| `workspace_tier` | `""`, `persistent` or `ephemeral` | `""`: host bind mount, the same as `persistent` |
| `workspace_tmpfs_mb` | MiB | unsized: may grow into the whole memory cgroup |
| `container_memory_mb` | MiB | the runtime's own default, usually unbounded |

The three keys are flat on project create, update and read, on every transport.
On an update, `workspace_tier` applies when non-empty; an absent size leaves
the stored one alone, and `0` clears it.

```bash
quicbaas project update <id> --workspace-tier ephemeral \
  --workspace-tmpfs-mb 4096 --container-memory-mb 8192
```

An unrecognized tier is refused with `InputValidationError`
(`ProjectStorage.Validate`).

Set both sizes together. An ephemeral tier with neither may grow until the host
runs out of memory.

### How the tier reaches a container

Two paths build a sandbox container, and both call
`orchestration.ApplyWorkspaceStorage`:

| Path | Used when | File |
|---|---|---|
| `agentServiceImpl.spawnSandboxedSession` | the backend does not containerize itself | `orchestrator.go` |
| `ACPBackend.sandboxSpec` | an ACP backend holds a container runtime, as the SDLC worker's does | `acp_backend.go` |

The plan is resolved once, before any side effect, and reaches a backend on
`SpawnRequest.Storage`. The applier **replaces** the mount at the checkout path;
it does not add one beside it.

A remote fleet daemon does not hold the project record, so the resolved plan
travels on the wire: `SpawnSessionRequest.storage` and
`ContainerMount.tmpfs_size_bytes` in `api/proto/orchestrator.proto`.

### The memory budget is fail-closed

Every byte in a tmpfs is a byte of the container's memory cgroup, shared with
the compiler and the tests. A limit equal to the tmpfs size would end an
attempt with an out-of-memory kill, so the launch is refused unless:

```
sum(tmpfs sizes) + WorkspaceBuildHeadroomBytes  <=  MemoryBytes
```

`WorkspaceBuildHeadroomBytes` is **1 GiB**, a constant and not a setting. The
check is in `ContainerSpec.Validate()`, which every launch path calls. The
refusal is `*orchestration.MemoryBudgetError`, naming the shortfall and each
term. A spec with no memory limit, or with no sized tmpfs, is not checked.

`MemoryBytes` and the tmpfs size are part of `ContainerConfigDigest`, so a
changed limit does not measure as the approved configuration
([container trust](../orchestration/architecture.md#container-trust)).

### The post-turn publication

On the ephemeral tier the tmpfs is the only copy of the work, so the branch is
published after every turn that touched the tree (`JobRun.PushTurn` →
`TurnPusher`, which the SDLC runner installs).

- The runner commits, signs and pushes **inside** the worker's container. The
  agent is not asked to push.
- **Every push is a plain fast-forward push, never a forced one.** When the
  remote refuses it as non-fast-forward, for example because a worker rewrote
  published commits, the push fails with `PublishCommandError`.
- `plan.RemoteBranch` is cleared, so an unverified turn cannot land on a trunk.
- A failure is fatal to the turn: it is logged, filed on the job's trail as
  `turn:push_failed`, and returned as `*orchestration.TurnPushError`.
- On the persistent tier the publication does nothing.

### Verifying a deployment

```bash
# The tier a project is configured with.
quicbaas project get <id> --output json

# What the container got: a tmpfs with no host source, and a limit.
docker inspect <container> --format '{{json .HostConfig.Mounts}}{{.HostConfig.Memory}}'

# A turn whose branch could not be published.
quicbaas orchestrator job events <job-id> | grep 'turn:push_failed'
```
