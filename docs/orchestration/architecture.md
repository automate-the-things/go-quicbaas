# Orchestration — Architecture

> **Status: NORMATIVE** · Last verified: 2026-12-23
> Design, component boundaries, data flow and rejected alternatives for the
> orchestration engine (`pkg/orchestration`): agent sessions, backends, the job
> envelope, fleet, containment and the transports that reach them. The modules
> built on the engine are in
> [../software-factory/architecture.md](../software-factory/architecture.md).
> Feature folder: `docs/orchestration/`. Conflicts with this document are
> defects.

## Purpose

The engine lets one QuicBaaS node discover, register, spawn, prompt and monitor
AI coding agents (Claude Code, Codex, OpenCode, Ollama and inference servers)
across projects and hosts, and run autonomous jobs over them. It owns sessions,
backends, jobs and their runners, workflows, tasks, fleet and containment. It
owns nothing the stack already provides.

## Design principle

Minimal new code: the engine is a coordination surface over existing QuicBaaS
services.

| Reused primitive    | Engine use                                      |
|---------------------|-------------------------------------------------|
| KV store            | Sessions, jobs, tasks, the session event log, agent cache |
| Messaging           | Broadcast and coordination channels              |
| RAG + vector store  | Codebase indexing and context enrichment         |
| Scheduler           | Periodic task orchestration                      |
| IAM                 | Tenant scoping, RBAC, per-object ACL             |
| Secrets store       | Backend API keys and credentials                 |
| Parameter store     | Backend configuration and model defaults         |

Identity, tenancy, secrets, keys and the barrier are go-qrdb's and go-xkms's,
consumed through the SDK edge. The engine holds a tenant ID and asks.

## Architecture

```
  MCP clients / REST / gRPC / QUIC / Unix / embedded SDK
                         |
            transports (pkg/api/*, sdk/go/transport/*)
                         |
                  AgentService  (orchestration.AgentService)
        +----------------+-----------------+----------------+
        |                |                 |                |
   Backends          Job envelope      Session stores   Fleet registry
   - ACP (claude,    - JobRunner       - AgentStore     - node daemons
     codex, opencode)  seam            - event log      - remote ACP
   - remote ACP      - lease, reaper   - project,       - inference
   - codex exec      - task dispatch     task stores      routing
   - Ollama, API,
     OpenVINO
        |
   Containment: sandbox axis + trust axis, resolved before a spawn
```

Every verb is wired across REST, gRPC, QUIC, MCP and Unix plus the in-process
embedded transport; the per-transport routes are in [api.md](api.md).

## Build tags

The ACP and agent service packages are always compiled in. RAG indexing and
MCP tool registration need the `rag`, `vector`, `qrdb_vector` and `mcp` tags.
`make build` sets them by default (`WITH_RAG=1`, `WITH_VECTOR=1`,
`WITH_MCP=1`). With `WITH_RAG=0` the RAG tools are
excluded. A build without vector support is `WITH_VECTOR=0 WITH_RAG=0`: the
Makefile refuses `WITH_VECTOR=0` while `WITH_RAG` is 1. `WITH_MCP` is a switch
of its own; with `WITH_MCP=0` the MCP tool layer is excluded.

## Package layout

The engine is a single package, `pkg/orchestration`. There is no `pkg/acp`: the
ACP backend and its siblings are files within it.

```
pkg/orchestration/
    orchestrator.go            AgentService: spawn, prompt, jobs, tasks
    orchestrator_types.go      AgentService interface, request/response types
    orchestrator_resume.go     Session reconstitution and trust re-resolution
    errors.go                  Typed errors

    backend.go                 AgentBackend interface, SessionState
    acp_*.go                   ACP backend (JSON-RPC over stdio): container, resume, account, events
    remote_acp_backend*.go     Backend dispatched to a fleet node daemon
    codex_exec_backend.go      Codex exec backend
    ollama_backend.go          Ollama stateless backend
    api_inference_backend.go   Hosted-API inference backend
    openvino_backend.go        OpenVINO inference backend
    inference/                 Inference subpackage (stateless inference contract)

    session_store.go           AgentStore, SessionRecord, KV-backed store
    session_log*.go            Durable session event log (transcript source of truth)
    session_events.go          Event types appended to the log
    session_history.go         Paged reads of the log (history, conversation)
    session_resume.go          Resumable sessions across daemon restart
    session_reconcile.go       Boot-time reconciliation of stored sessions
    session_rotation.go        Moving a session to another pooled account
    session_conclusion.go      Concluding a session and its audit line

    job_runner.go              JobRunner seam and registry; the "workflow" runner
    job_run*.go                *JobRun envelope and its lease
    job_envelope.go            launchJob, the one start path, fresh or resumed
    job_status_record.go       JobStatus record and amendment merge
    control_loop*.go           The workflow runner's loop: lead decomposition into a DAG
    job_hooks.go               JobLifecycleHooks, JobContext, stage timeouts
    task_source.go             TaskSource seam, registry, per-project poller
    task_dispatcher.go         Starts jobs for pending tasks of autonomous projects
    dag_scheduler.go           Task dependency scheduling
    validators.go              Validator registry

    page*.go                   List contract: paging, filters, facets, specs
    health.go                  AgentHealthMonitor

    sandbox_*.go, mount_policy.go          Sandbox axis
    trust_policy.go, container_*.go        Trust axis, runtime, attestation

pkg/api/mcp/                   MCP tools (orchestrator, fleet, cache, RAG, account, project)
sdk/go/client/orchestrator/    Go SDK client
sdk/go/orchestration/          Type-alias re-export of the container-trust surface
```

Projects and pooled accounts (`project.go`, `account_*.go`) live in the same
package but belong to the Software Factory; see
[../projects/architecture.md](../projects/architecture.md) and
[../accounts/architecture.md](../accounts/architecture.md).

## Session persistence (AgentStore)

`AgentStore` abstracts session persistence. There is exactly one
implementation, `sessionStore`, and it keeps no copy of the data it serves:
every method reads and writes an injected `interfaces.KVStore`. Durability,
replication and encryption at rest are properties of that store alone.
`NewAgentStore(kv)` takes any KV; `NewInMemoryAgentStore()` is a memory-backed
binding of the same code, not a second implementation.

Every method is tenant-explicit, so one tenant can neither read nor mutate
another's records. `ListAllSessions` is the single deliberate exception: the
boot-time recovery scan, which runs before any tenant context exists.

The transcript is not stored on the record. It lives in the session event log,
the single source of truth for conversation content; the record only points at
it.

## Session event log and attach

Every event a session produces (prompts, assistant output, tool calls, file
operations, operator joins, close) is appended to the session's durable event
log with a monotonic sequence number. Two readers sit over it:

- **History** pages the log (`session_history`), and the conversation view
  folds it into turns.
- **Attach** replays from a chosen sequence and then tails live, so a client
  that disconnects resumes from the last sequence it saw. Any number of
  operators can attach to one session and see the same order. Interrupting an
  attach never stops a turn; the turn runs on the server.

## Agent health monitoring

`AgentHealthMonitor` periodically checks active sessions through the
`AgentService`. It uses `atomic.Bool` for lock-free running state and reports
per-session health via `HealthCheckReport`. Sessions in `active`, `idle` or
`resumable` state are healthy (`isHealthySessionState`, `health.go`); `error`
and `closed` are flagged.

## Backend kinds

Backends are classified by `BackendKind`: **agent** (ACP-compatible,
persistent sessions, tool use), **model_server** (a stateless local model
server: prompt and response) or **api_inference** (a stateless hosted
provider reached over HTTP). Stateless inference, including embeddings, is routable to a fleet
node daemon; see [Inference Backends](engineering.md#inference-backends).

## Job records

A job's record has more than one writer: the run publishes whole snapshots, and
child spawns and session conclusions amend the same record in between. Writes
are compare-and-swap with the amendments folded into the snapshot, not plain
puts; see [Job Records and Amendments](engineering.md#job-records-and-amendments).

## Real-time event streaming

`SubscribeJobEvents` streams events from running jobs. The CLI subscribes when
it starts a job and falls back to polling if streaming is unavailable. Jobs run
server-side and survive the CLI disconnecting.

## List contract

Every list verb (sessions, jobs, backends, fleet nodes, projects) shares one
paging, sorting, filtering and facet contract implemented once in `page*.go`
and applied identically on every transport. A malformed page request is a typed
error (`InvalidPageParamError`, `UnknownSortFieldError`,
`InvalidFilterParamError`), never an empty page. The fields per endpoint are in
[api.md](api.md#list-paging-sorting-and-search).

## Session lifecycle

```
Spawn --> Active --> Idle --> Active --> ... --> Close
             |        |
             |        +--> Error
             |
             +--> Resumable --> Active   (daemon restart; process recreated
                                          by the next prompt)
```

States: `active`, `idle`, `resumable`, `closed`, `error` (`SessionState`,
`backend.go`). `resumable` is the durable-record state: the record and
transcript survived a daemon restart but the agent process did not. The session
stays addressable, and the next prompt recreates the process and restores the
conversation before the turn runs.

## Execution policy

A spawn is admitted along two orthogonal axes, both resolved at the same
pre-side-effect chokepoint and both deny-by-default:

| Axis | Question | Reference |
|------|----------|-----------|
| Sandbox | Is the agent isolated from the host? | [Sandboxed Agent Execution](#sandboxed-agent-execution) |
| Trust | Is the agent the code we approved, and can the host prove it? | [Container Trust](#container-trust) |

## Tenant Agent

Planned; no code exists. Each tenant will have exactly one Tenant Agent, which
keeps the tenant's priorities and milestones and reports to the owner.
go-quicbaas keeps no identity, role or credential model of its own for it: the
role and its grant belong to go-qrdb. The design is in the
[plan](../plans/1695.md).

## Rejected alternatives

- **Claude Code agent teams as the coordination layer.** They are
  file-based and local to one machine, so they cannot span hosts. The engine
  keeps coordination in the shared KV and messaging instead.
- **Run git and verification on the daemon.** Both run inside the worker's
  container through `ContainerRuntime.Exec`; a job with no containerized
  session is refused rather than run locally.
- **Model a delivery pipeline as a Workflow.** A Workflow is a lead agent
  decomposing work into a DAG; an issue is not a DAG. Other shapes of job plug
  in at the `JobRunner` seam ([Job runners](engineering.md#job-runners)) rather than
  bending the workflow runner.
- **Keep the transcript on the session record.** Conversation content has one
  source of truth, the append-only event log, which is what makes sequence
  replay and live attach possible; the record only points at it.
- **Plain put of a job snapshot.** It erases whatever another writer amended
  since the run last read the record. Guarded compare-and-swap with a merge
  makes both writers' work survive; a store that cannot do it is refused
  rather than silently weakened.
- **A second store implementation for tests.** The in-memory store is the same
  code over a memory KV, so tests exercise the production paths.
- **Per-transport list logic.** One paging contract implemented once, so the
  same request returns the same page over REST, gRPC, MCP and the CLI.

## See also

- [Container Trust](#container-trust): digest pinning, host attestation, measured launch.
- [Agent Orchestration Security](#agent-orchestration-security): tenancy, bind
  mounts, sandbox network and trust policy.
- [Job Admission, Attempt Accounting, and Reaping](../accounts/architecture.md#job-admission):
  durable job leases, environment-fault refunds, the reaper and stall detector.
- [Autonomous Projects](engineering.md#autonomous-projects): `Project.Autonomous`, the
  task dispatcher, context repositories and the container workspace contract.
- [Fleet](../agent-fleet/architecture.md) and [Job runners](engineering.md#job-runners).
- [Volumes](#volumes): go-blockstore volumes, broker-class devices and the
  NBD volume store.
- The Software Factory modules: [SDLC](../sdlc/architecture.md),
  [projects](../projects/architecture.md),
  [pooled accounts](../accounts/architecture.md) and
  [prompt sets](../software-factory/engineering.md#prompt-sets).

## Distributed coordination: why QuicBaaS, and how it connects

Claude Code's own agent teams keep their task lists and mailboxes in local
files, so they cannot span hosts. QuicBaaS gives agents on several hosts one
task store and one set of messaging channels. An agent connects in two ways:

1. **Hooks.** Claude Code posts its `TaskCreated`, `TaskCompleted` and
   `TeammateIdle` events to QuicBaaS over HTTP.
2. **MCP tools.** `quicbaas mcp serve` gives the agent the task, RAG, KV,
   secrets and messaging tools. The tools are listed in
   [api.md](api.md#mcp-tools-reference).

On a cluster, tasks and sessions are records in the replicated store, so a
task created through one node can be read through another.

### Hooks

All three routes need the `orchestrator:hook` permission.

| Route | Required fields | Effect |
|-------|-----------------|--------|
| `POST /api/v1/hooks/task-created` | `hook_event_name`, `task_id`, `team_name`, `teammate_name` | Stores the task as `pending` and publishes to the channel `orchestrator:tasks:<team_name>`. A task that exists already is answered 200 with `exit_code` 2 and the reason in `stderr`. |
| `POST /api/v1/hooks/task-completed` | `hook_event_name`, `task_id`, `team_name` | Completes the task (404 when unknown) and publishes. |
| `POST /api/v1/hooks/teammate-idle` | `hook_event_name`, `teammate_name`, `team_name` | Answers `exit_code` 2 and names a pending task of the team when there is one, so the teammate keeps working. |

The task belongs to the caller's tenant. An `X-Tenant-ID` header may name
another tenant only when the caller may act for it; otherwise the answer is
403. A failed publish is logged and does not fail the hook. Without a task
store all three routes answer 501. Without messaging only `task-created` and
`task-completed` do; `teammate-idle` needs the task store alone.

### The channel command

`quicbaas channel serve --address <server>` speaks MCP on stdio, but it answers
only `initialize` and `ping`. It does not connect to the server, pushes no
event into the session and offers no reply tool, so agents must poll the task
tools or subscribe to messaging. `orchestration.ChannelServer` holds the event
and reply types; no server code creates one.

The naming convention that separates a QuicBaaS agent from an AI agent is in
[engineering.md](engineering.md#naming-convention).

## Communication Topology

A workflow names how its agents may talk to each other. The types and rules are
in `pkg/orchestration/communication_policy.go` and `workflow_types.go`.

### Topology Modes

| Mode | Constant | Worker-to-Worker | Use Case |
|------|----------|-----------------|----------|
| `hub_and_spoke` | `TopologyHubAndSpoke` | Blocked | Default. All coordination flows through the lead agent. |
| `hybrid` | `TopologyHybrid` | Advisory only | Workers share observations (progress, findings, conflict warnings) directly; control actions route through lead. |
| `peer_to_peer` | `TopologyPeerToPeer` | Unrestricted | Full mesh. Workers can assign, cancel, or request work from each other. |

### Advisory vs Control Actions

The `advisoryActions` map classifies which actions are informational (no acknowledgment required):

| Action | Type | Description |
|--------|------|-------------|
| `advisory` | Advisory | General informational message |
| `progress` | Advisory | Status update on current work |
| `finding` | Advisory | Report a discovery or observation |
| `conflict_warning` | Advisory | Warn about potential file/resource conflict |
| `assign` | Control | Assign a task to an agent |
| `complete` | Control | Signal task completion |
| `cancel` | Control | Cancel an agent's current work |
| `feedback` | Control | Provide review feedback |

In `hybrid` mode, worker-to-worker messages are allowed only for advisory actions. Any control action between workers returns `ErrNonAdvisoryPeerMessage`.

### Communication Policies (Deadlock Prevention)

Policies define whether a message is fire-and-forget or blocking:

| Direction | Action | Policy | Rationale |
|-----------|--------|--------|-----------|
| Lead -> Worker | `assign` | Fire-and-forget | Prevents hub-spoke deadlock |
| Lead -> Worker | `feedback` | Fire-and-forget | Lead must not block on worker |
| Lead -> Worker | `cancel` | Fire-and-forget | Cancellation is best-effort |
| Worker -> Lead | `complete` | Blocking | Completion must be acknowledged |
| Worker -> Lead | `failed` | Blocking | Failure must be acknowledged |
| Worker -> Lead | `question` | Fire-and-forget | A question asks for no acknowledgement |
| Validator -> Lead | `result` | Blocking | Review results must be acknowledged |

Unknown combinations default to fire-and-forget to prevent accidental deadlocks. Blocking messages time out after `MaxBlockDuration` (5 minutes).

### What the engine applies

`ValidateCommunication` applies the topology and the advisory rule to one
message. The control loop calls it before the lead assigns work to a worker,
which every topology allows. The tenant's `communication`
[policy document](../service-policy/engineering.md#2-kinds), when one is
stored, is asked next and can refuse the assignment.
Messages between workers need the peer messaging
service (`NewPeerMessagingService`). The server does not create that service,
so today no topology delivers worker-to-worker messages.

A workflow sets the topology in its settings. The default is `hub_and_spoke`,
and `ValidateTopology` rejects an unknown value:

```yaml
settings:
  topology: hybrid   # hub_and_spoke | hybrid | peer_to_peer
```

## Container Trust

Container trust answers one question about an orchestrated agent: **is it
running the code we approved, and can the host prove it?**

That is a different question from the one the sandbox answers ("is the agent
isolated from the host?"), and neither answer implies the other. A container can
be perfectly isolated while running an image someone swapped under a mutable
tag, and a digest-pinned image can run with no sandbox at all. QuicBaaS
therefore resolves the two on separate axes. This document covers the trust
axis; see [Sandbox Policy](../agent-fleet/engineering.md#policy) for the
other one, and the [orthogonal sandbox axis](#the-orthogonal-sandbox-axis)
section below for how they interact.

Source: `pkg/orchestration/trust_policy.go`, `container_trust.go`,
`container_attestation.go`, `container_runtime_digest.go`.

### Trust Levels

`TrustLevel` is the per-request integrity tier. It is the trust-axis
counterpart of `SandboxMode`.

| Level | Wire name | Tier | Requires |
|-------|-----------|------|----------|
| `TrustLevelDefault` | `default` | — | Nothing; defers to the server's `TrustPolicy`. Zero value. |
| `TrustLevelNone` | `none` | — | Nothing. Mutable tags allowed, no attestation. |
| `TrustLevelPinned` | `pinned` | 0 | Launch from an immutable content digest (`repository@sha256:<hex>`), verified after launch. No hardware. |
| `TrustLevelAttested` | `attested` | 1 | Tier 0 plus a host TPM quote appraised by the Verifier against the spec's named reference values. |
| `TrustLevelMeasured` | `measured` | 2 | Tier 1 plus measured launch: image and configuration digest extended into a PCR *before* the container starts. |

`TrustLevelDefault` is the Go zero value and `TrustPolicyOptIn` is the
zero-value policy, so a deployment that configures nothing requires no trust
tier.

#### Capabilities

`TrustCapabilities` describes what a target host can actually prove. It has one
field per tier:

| Field | Tier | Meaning |
|-------|------|---------|
| `DigestPinning` | 0 | The container runtime can launch and verify an image by content digest. |
| `HostTPM` | 1 | The host exposes a TPM the runtime can quote. |
| `MeasuredLaunch` | 2 | The host permits extending the measurement PCR before launch. |

The zero value advertises no capability at all, which is the correct posture for
a host that has not been probed: a required tier then fails closed rather than
silently downgrading. A remote (daemon-dispatched) spawn advertises no local
capability, so it is refused above `opt-in` until that daemon proves the tier
itself.

### Resolution

`ResolveTrustLevel(requested, serverPolicy, tenantOverride, caps)` produces the
effective tier. It is deny-by-default in **both** directions:

- A tenant override may only **tighten** the server policy. A weaker override is
  ignored, so a tenant with a stricter compliance obligation can raise the floor
  without the operator tightening the whole deployment, and a tenant record can
  never lower it.
- An explicit level **below** the effective floor is rejected with
  `TrustLevelViolationError`. A caller cannot opt out of a tier the operator
  requires.
- A level the host **cannot prove** is rejected rather than downgraded. The one
  exception is a `default` request under `TrustPolicyOptIn`, which resolves to
  `none` because opt-in means "no trust requirement at all".

The server policy is configuration:

```yaml
orchestration:
  trust_policy: pinned   # opt-in (default) | pinned | attested | measured
```

Each policy sets the floor that `default` resolves to and that nothing may fall
below: `opt-in` → `none`, `pinned` → Tier 0, `attested` → Tier 1, `measured` →
Tier 2.

`SpawnSession` resolves the level at the same pre-side-effect chokepoint that
resolves the sandbox mode, and the **resolved** level — never the caller's
request — is what reaches the container spec and the backend.

#### Re-resolution on resume

The resolved level is persisted on the session record, and a resume
**re-resolves** it rather than replaying it
(`orchestrator_resume.go`). The recorded level is what the session was
originally admitted at, but a floor the operator has raised since must apply to
the process being started *now*. A session that no longer clears the floor fails
to resume instead of quietly reconstituting at its old tier.

### Tier 0 — Image Identity Pinning

Tier 0 requires no hardware and no host cooperation, so it is the only tier the
default `ExecContainerRuntime` implements. It answers exactly one question: is
the agent running the bytes we approved?

**Pinning.** `ContainerSpec.ImageDigest` pins the container to a canonical OCI
content digest, or the digest may be supplied inline as
`repository@sha256:<hex>` in `Image`. When both are present they must agree —
disagreement is an `ImageDigestMismatchError` at validation time rather than a
silent preference for one of the two. `ValidateImageDigest` accepts only SHA-256
in canonical lowercase hex; OCI permits other algorithms in principle, but
accepting one keeps the comparison surface small and matches every registry in
practice.

**Post-launch verification.** `VerifyPinnedImage` confirms the container the
runtime actually created came from the pinned image. Note that a registry
*manifest* digest and a *local image ID* are different values, so the check
resolves the pinned reference to its local image ID first and compares like with
like — both values coming from the runtime's own inspect output. A substituted
image, which is the exact attack digest pinning exists to stop, produces a
`ContainerImageDigestMismatchError`.

The check is skipped for unpinned specs, and skipped when the container cannot
be inspected yet: an interactive container is created asynchronously by the
foreground run process, and failing a launch because the runtime had not
finished creating the container would be a false positive. The command-line pin
still applies in that window, since the runtime cannot resolve
`repository@digest` to anything other than that digest.

**Detached signatures.** `ImageSignature` optionally carries endorsement
material for the pinned digest: a signature over the ASCII digest string plus
the signer's certificate chain, leaf first. The signed payload is the digest
string rather than a repository name, so an endorsement is portable across
registries and mirrors — it binds the approving key to image *content*.
Verification is delegated to the go-xkms attestation verifier through
`Security().Attestation()`; nothing in `pkg/orchestration` reimplements a
signature check or shells out to an external tool.

This is deliberately **not** registry-native (cosign / sigstore) verification.
That needs a registry client and a Rekor transparency-log client, neither of
which is available in-repo, and adding either belongs in its own change rather
than behind a stub.

#### The configuration digest

`ContainerConfigDigest(spec)` is a deterministic SHA-256 over the parts of a
spec that decide what the container executes, what it can see, and what it is
allowed to do: the pinned image reference, entrypoint, command, args,
environment, mounts (including each mount's kind), ports, working directory,
network, user, GPU passthrough, auto-remove, labels, the trust label, the
memory, CPU and pids limits, ulimits, the read-only root flag, the privilege
class and its devices, configuration references (never their values), **the
privileged flag, and the capability add/drop sets**.

Privilege is measured for the same reason image content is. A container flipped
to `Privileged`, or granted `CAP_SYS_ADMIN`, is a different workload from the
one an operator approved, and a digest that ignored the difference would certify
the safe configuration while the dangerous one ran.

Determinism is the whole point, because this digest is extended into a PCR at
measured launch and two launches of the same approved configuration must produce
the same value:

- Every map is serialized in sorted key order. Go randomizes map iteration order
  per process, so a naive range over `Env` or `Labels` would silently make
  measurements non-reproducible.
- Every field is length-prefixed, so no combination of values can alias another.
- Capability lists are sorted before hashing, and the runtime emits them in that
  same sorted order, so the measured spec and the launched container cannot
  disagree.
- Mounts are hashed in declaration order, because they are order-significant on
  the command line.

Two things are deliberately **excluded**: `Name`, a per-instance identifier that
is frequently random; and the trust-verification metadata itself (`TrustLevel`,
`ReferenceValues`, `ImageSignature`, `MeasurementPCR` / `MeasurementBank`), which
describes how a launch is *checked* rather than what is launched. Including the
latter would make the measurement depend on the policy that verifies it.

`TrustLabel` **is** included: it is an operator-assigned part of the approved
identity, so one image and configuration can serve two distinct measured
identities.

### Tiers 1 and 2 — Host Attestation and Measured Launch

Both tiers compose go-xkms `pkg/tpm2`. Nothing in QuicBaaS reimplements a TPM
primitive.

`HostTPM` is the narrow capability the attesting runtime needs — `Quote`,
`ReadPCRs`, `ExtendPCR`, `IAKCertificate` and `IAKAttributes`. go-xkms
`*tpm2.TPM2` satisfies it as-is, which a compile-time assertion in
`container_attestation.go` keeps true; `IAKCertificate` returns the
certificate of the attestation key that signs the quote, which the Verifier
needs to check the signature, and `IAKAttributes` names the PCR bank that
key quotes, so the runtime asks only for reference registers in that bank.

go-xkms provisioning creates the IAK but issues no certificate for it, so
`IAKCertificate` fails until a CA enrolls the key and the certificate is saved
in the TPM's certificate store (`tpm2.Params.CertStore`). The go-xkms CA's
`tcg-ak` and `tcg-iak` profiles stamp `tcg-cap-verifiedTPMRestricted`
(2.23.133.11.1.3), which the Verifier requires. The `tpm_simulator`-tagged
tests in `host_appraisal_simulator_test.go` drive a provisioned, enrolled
go-xkms TPM on the simulator through this runtime and the Verifier, and
`pkg/testutil/tpmsim` holds the shared provisioning recipe. Every unit pass
(`make test` and the per-package targets) sets that tag. The simulator is
built through cgo, so the pass needs a C compiler.

`TPMAttestingRuntime` is the reference `AttestingContainerRuntime`. It wraps a
base runtime (normally `ExecContainerRuntime`, which supplies Tier 0) and adds
attestation on top. `NewTPMAttestingRuntime(base, tpm, appraiser, logger)`
requires all three of base, TPM and `HostAppraiser`: an attesting runtime with
no TPM would silently degrade to Tier 0 while advertising more, and one with no
appraiser would have nothing to compare the quote against. A missing one is an
`InputValidationError`, never a pass.

#### Tier 1 — the host quote

Tier 1 is appraised by the Verifier against named reference values. The spec's
`ReferenceValues` names a signed CoRIM the operator stored for the tenant (see
[Attestation — Tier 1 host appraisal](../attestation/architecture.md#tier-1-host-appraisal)).
`Attest` asks the `HostAppraiser` which PCRs those reference values cover,
quotes exactly those plus, for a measured launch, the measurement PCR, binds the
PCR read to the signed quote, and hands the bound evidence to the Verifier's
`AppraiseQuote`. QuicBaaS does not compare PCR values itself.

The Verifier checks that the AK certificate chains to a tenant `ak-root`
endorsement, that the quote signature verifies under that certificate, and that
the quoted PCR set equals the reference set. The comparison is an equal set: a
measured launch's reference values must therefore include the measurement PCR
(23 by default) with its expected post-launch value.

A host whose firmware, bootloader or kernel changed produces different PCRs and
is refused before an agent is scheduled onto it. Any verdict short of verified
is a `HostAppraisalError`. It carries the Verifier's failed checks and per-PCR
divergences, always unwraps to `ErrHostNotVerified`, and also unwraps to
`ErrPCRMismatch` when a PCR diverged.

#### Tier 2 — measured launch

Immediately **before** the container starts, `LaunchMeasurement` is extended
into the measurement PCR. A measurement taken afterwards would not be a measured
launch; it would be an assertion that something already running was approved.

The measurement is a newline-free, NUL-separated record so a verifier can
reconstruct it from the spec alone:

```
"quicbaas-container-launch/v2" \0 <imageDigest> \0 <configDigest> \0 <policyDigest> \0 <trustLabel>
```

`<policyDigest>` is `LaunchPolicyDigest`: the SHA-256 of the `LaunchPolicy`
the launch ran under (trust level, measurement PCR and bank), so one image and
configuration launched under two policies carries two measured identities.

The runtime records each measured launch in the node measurement log
(`MeasurementLog`) in the same step as the extend: an entry is appended only
when the extend succeeds, under one lock, so the log's order is the extend
order. Each entry carries the image digest, config digest, policy digest,
register, bank and the exact bytes extended, and chains to its predecessor by
SHA-256. `VerifyMeasurementLog` checks the chain; `ReplayMeasurementLog`
recomputes the register, which is the value the node quotes.

The first time the log uses a register it reads the register and appends an
`anchor` entry holding that value ahead of the launch; that value must be the
register's reset value. The log and the launch bindings persist in go-qrdb,
keyed by node and boot (`WithMeasurementLogStore`). A node agent that restarts
on the same boot restores the stored log and replays it to the register, so
launches made before the restart stay in the evidence. A first use of a
register that is not at its reset value, with no stored log that replays to
it, is refused with `ErrMeasurementRegisterNotReset`: the register carries
extends no log accounts for. The operator must reset the PCR (reboot the
node) before measured launches resume on it. An anchor after the register's
first launch is refused.

`Attest` carries the log in `ContainerAttestation.MeasurementLog` and hands
it to the Verifier in `HostEvidence.LaunchLog` with the quoted bank. The
Verifier (`service.NewHostAppraiser`, the `AppraiseQuote` path) runs a
`launch-log` check: for every launch register it replays the log and
compares the result with the quoted PCR. A broken chain, a launch register
missing from the quote, or a register that does not replay to its quoted
value fails the appraisal as forged; a divergence is reported as a
`PCRDivergence`, so the error unwraps to `ErrPCRMismatch`. An extend the log
did not record therefore fails even when the reference values admit the
final register value. The log is persisted per node and boot; evidence below the
measured tier carries none and is not replayed.

A measured launch is default deny. Before anything is measured,
`TPMAttestingRuntime` admits the image: a spec carrying an `ImageSignature`
is checked with the runtime's `ImageVerifier` (`WithImageVerifier`), and a
spec without one launches only when the runtime's `UnsignedImagePolicy`
(`WithUnsignedImagePolicy`, for example `UnsignedImageGrants` keyed by the
authenticated tenant and trust label, so a grant never admits another
tenant's workload) grants it. Anything else is refused with `ErrImageUnsigned` or
`ErrImageSignatureRejected`; a signed image on a runtime with no verifier is
refused too. A refused launch extends no PCR and adds no log entry. An
allow-unsigned grant is never silent: its name goes into
`LaunchPolicy.AllowUnsigned`, so it changes the policy digest, the launch
measurement and the PCR (`LaunchMeasurementUnder`); it is recorded and
chained in the launch's log entry; and the runtime logs an `AUDIT` warning.
Signed launches leave the field empty, so their policy digest is unchanged.

The Verifier's image verifier is `service.NewImageVerifier`. It anchors the
signer chain (leaf to root) at the tenant's `image-signer` endorsements,
which must be CA certificates, and checks the leaf's signature over the
image digest with the go-xkms attestation verifier. With no `image-signer`
endorsement stored, no signature verifies; there is no trust on first use.

A signed image must also carry software-factory provenance. The factory
(`sdlc.PublishImageProvenance`) builds an in-toto statement with a SLSA v1
provenance predicate for the image digest, signs it as a DSSE envelope with
its go-xkms image-signing key, and pushes it to the registry as an OCI
referrer of the image (`pkg/provenance`: artifact type
`application/vnd.dsse.envelope.v1+json`, layers the envelope and the signer's
PEM chain). At launch the runtime's `ProvenanceVerifier`
(`WithProvenanceVerifier`) must accept it; without one, or when it refuses,
the launch fails with `ErrImageProvenance`. The Verifier's is
`service.NewProvenanceVerifier`: it reads the image's referrers through the
OCI referrers API, checks each fetched manifest and blob against its digest,
anchors the envelope's signer at the `image-signer` endorsements, checks the
signature over the DSSE PAE with the go-xkms attestation verifier, and
requires the statement to cover the launched digest and, when a builder list
is configured, to name an accepted SLSA builder.

A signed image must also be a release listed in the signed cluster manifest:
the runtime's `ClusterManifest` (`WithClusterManifest`) must list the image's
repository at the launched digest. Without one, or when the image is not
listed, the launch fails with `ErrReleaseNotListed`. The Verifier's is
`service.ClusterManifests`: one current manifest per tenant, a DSSE envelope
(payload type `application/vnd.quicbaas.cluster-manifest.v1+json`, made by
`service.SignClusterManifest`) stored in the launch store. `Put`
anchors the signer at the tenant's `manifest-signer` endorsements (CA
certificates) with the go-xkms attestation verifier and refuses a version
that does not advance the stored one, so an old manifest cannot be replayed.
The signature is checked again each time the manifest is read, so a record
altered in the store lists nothing.

An allow-unsigned grant admits an image without a signature, provenance or a
cluster-manifest listing.

PCR 23 (`MeasurementPCRDefault`) is the default target. It is the TCG PC Client
application-support register: resettable, not consumed by firmware or the
bootloader, and left at its reset value by provisioning, so extending it
cannot disturb a platform's boot-integrity PCRs. PCR 16 is not the default:
provisioning extends it with the platform measurement, so a measured launch
anchored on it would start from a nonzero register and be refused. `MeasurementBank` defaults to
`sha256`, the mandatory bank on every TPM 2.0 PC Client platform. A spec that
names `sha1` fails validation with an `InputValidationError` on
`measurement_bank`: the Verifier does not parse a SHA-1 PCR selection, so a
launch measured into that bank could never be appraised, and refusing it at
validation stops it before the container starts.

The Verifier computes the reference baseline digest in the hash of the quoted
PCR bank, not in the quote's signing hash. The two can differ: a SHA-256 AK
can sign a quote over the SHA-384 bank, and the `pcrDigest` in that quote is
then a SHA-384 digest.

The resulting quote proves not merely that the host booted correctly, but that
*this exact configuration* was the thing launched on it — a property no post-hoc
inspection of a running container can establish.

#### Binding the PCR read to the signed quote

This is the subtlest part of the design and the reason the Verifier's
reference-value comparison sits *downstream* of a binding step.

A `TPM2_Quote` signs a `TPMS_ATTEST` structure whose `TPMS_QUOTE_INFO` carries
the PCR selection and a single `pcrDigest` — `H(PCR[i1] || PCR[i2] || …)` over
the selected registers in selection order. It does **not** carry the individual
PCR values, so those must come from a separate, unsigned `TPM2_PCR_Read`.

Comparing reference values against that read alone establishes nothing: the read
carries no signature, and a PCR can be extended in the window between the quote
and the read. `bindQuotedPCRs` closes both gaps before any reference value is
looked at:

- **Freshness.** The nonce must be inside the signed body, not merely alongside
  it. `VerifyQualifyingData` compares `extraData` exactly.
- **Agreement.** `pcrDigest` is recomputed over the values that were read, in
  the order the *signed* selection names them, and must equal the digest inside
  the signed body. A TOCTOU change between quote and read, or a tampered read
  path, makes the recomputation differ and is rejected as
  `QuotedPCRDigestMismatchError`.

Two further failure modes are errors rather than fallbacks. A PCR selected in
more than one bank with differing values would make the index-to-value map
ambiguous, and a reference comparison against an ambiguous value is not a
comparison. A bank that is genuinely absent from the read is
`PCRBankUnavailableError`, never a fallback to whichever bank happened to be
first — reading PCRs from an unintended bank produces measurements that look
valid and mean nothing.

Binding does not establish that the signature over the quote body verifies
under a trusted attestation key. That check is the Verifier's: the bound
evidence goes to `AppraiseQuote` together with the `IAKCertificate`, and the
Verifier chains that certificate to the tenant's `ak-root` endorsement before
it trusts the signature.

#### The evidence record

`ContainerAttestation` is self-contained — a remote verifier needs the quote,
the nonce it was bound to, the PCR values, and the identity of what was
launched, and all four are present. Every value in `PCRs` has been bound to
`Quoted`; values that fail that check never reach a caller. `PCRBank` names the
bank the *signed selection* dictated, not one the spec guessed at, so a verifier
does not have to infer it.

### Spec Fields

Every trust field on `ContainerSpec` is inert at its zero value: it adds nothing
to the command line.

| Field | Tier | Purpose |
|-------|------|---------|
| `ImageDigest` | 0 | Canonical `sha256:<hex>` content pin. |
| `ImageSignature` | 0 | Detached endorsement over the digest, plus signer chain. |
| `TrustLevel` | — | Required tier; `default` defers to server policy. |
| `TrustLabel` | 0+ | Operator-assigned workload identity; folded into the config digest. |
| `ReferenceValues` | 1 | Name of the tenant's stored reference values (a signed CoRIM) the Verifier appraises the host quote against. Required at `attested` and above. |
| `MeasurementPCR` | 2 | PCR extended at measured launch. Defaults to 23. |
| `MeasurementBank` | 2 | `sha256` \| `sha384` \| `sha512`. Defaults to `sha256`. `sha1` is refused. |

Validation is offline and deterministic: a spec requiring Tier 0 or above
without a pin is rejected at `Validate` time (`ImageNotPinnedError`), not at
launch, and `attested` or above without `ReferenceValues` is rejected the same
way.

### Errors

Every failure is a typed error wrapping an `Err*` sentinel, so callers can match
either the specific condition or the class with `errors.Is`.

| Sentinel | Raised when |
|----------|-------------|
| `ErrImageNotPinned` | A tier requires a digest pin but the spec supplies only a mutable tag. |
| `ErrImageDigestMismatch` | A resolved image digest disagrees with the pinned one. |
| `ErrImageDigestUnresolved` | The runtime could not determine an image's content digest. |
| `ErrAttestationUnavailable` | The capability a tier requires is not present on this host. |
| `ErrPCRMismatch` | The Verifier found a quoted PCR that diverges from the named reference values. Reached through `HostAppraisalError`, which carries the divergences. |
| `ErrHostNotVerified` | The Verifier's appraisal of the host quote was not verified (AK chain, signature, event log or reference values). Every `HostAppraisalError` unwraps to it. |
| `ErrMeasurementFailed` | The measured-launch PCR extension failed, so the container was not started. |
| `ErrQuoteFailed` | The host TPM refused or failed to produce a quote. |
| `ErrQuoteNotBound` | PCR values could not be tied to the signed quote body. |
| `ErrQuotedPCRDigestMismatch` | The recomputed `pcrDigest` disagrees with the signed one. Also reports `ErrQuoteNotBound`. |
| `ErrPCRBankUnavailable` | A required PCR bank is not among those the TPM reported. |

### What QuicBaaS Owns, and What It Does Not

`TPMAttestingRuntime` is the **standalone** implementation and it is complete on
its own: QuicBaaS has no dependency on go-trusted-platform, and a single-node
deployment needs nothing further.

Fleet-grade trust is a different problem, and it is go-trusted-platform's: a
device registry that resolves hosts to their approved identities, scheduled
re-attestation, golden-PCR policy, and quarantine for hosts that drift. None of
that belongs in QuicBaaS.

Two seams exist for it to fill:

- **`AttestingContainerRuntime`** (`pkg/orchestration/container_attestation.go`),
  re-exported for SDK-bound consumers as `sdk/go/orchestration`. That package is
  pure type aliases with no behavior, so a value produced by `pkg/orchestration`
  is the same value there and `errors.Is`, `errors.As` and type assertions work
  across the boundary unchanged. Its completeness contract is closure, not
  totality:
  every exported identifier reachable from an alias — through an interface
  method signature, an exported struct field, or a constructor parameter — is
  itself aliased, so a consumer that can name a type can always name every
  argument it must supply.
- **`ContainerAttestor`**, registered through the
  `quicbaas.WithContainerAttestor` server option. It mirrors the `DANEPublisher`
  seam exactly: QuicBaaS declares the interface, ships a nil default, and returns
  `ErrAttestationNoAttestor` until an embedder registers one.
  `NewRuntimeContainerAttestor` fills the seam with the standalone tiers for
  deployments that do not need a fleet. Those tiers make their own nonce, so
  they refuse a request that names one with `ErrAttestationNonceUnsupported`
  (unimplemented) instead of answering with evidence that does not carry it.
  `quicbaas.WithMeasuredLaunch` fills
  it with the measured-launch runtime instead (`service.NewMeasuredLaunchRuntime`):
  the host supplies its `HostTPM` and runtime, and the Verifier's appraiser,
  image verifier and provenance verifier run over the server's go-qrdb
  attestation store, the measurement log and the signed cluster manifest over
  the launch store, default deny. The two options are exclusive. The response carries the quoted PCR bank and the node measurement
  log. Implementations **must** fail closed: a host that cannot prove its state
  returns an error, never an unattested success.

### The Orthogonal Sandbox Axis

The sandbox axis asks whether the agent is isolated from the host. It resolves
with the same shapes as the trust axis — a per-request mode, a server policy, an
optional tenant override that may only tighten — and it also denies by default,
but it is a separate decision throughout.

| Dimension | Type | File | Question |
|-----------|------|------|----------|
| Containment | `SandboxMode` / `SandboxPolicy` | `sandbox_policy.go` | Is the agent in a container at all? |
| Network | `SandboxNetwork` | `sandbox_network.go` | Can the agent reach the host's loopback services? |
| Privilege | `SandboxSecurity` | `sandbox_security.go` | What does root inside the container hold, and how many processes may it run? |
| Filesystem | mount allowlist | `mount_policy.go` | Which host paths may be bind-mounted in? |

Network isolation is worth calling out because it is easy to lose: a container
run with `--network host` joins the host's own network namespace, so every
loopback-bound service reaches it — the daemon's admin listeners, local metrics
endpoints, a `127.0.0.1` datastore — precisely the services whose host firewall
rules assume no container can reach them. The default is therefore an isolated
namespace (`bridge`), and host networking is available only as an explicit
operator decision in configuration, never as something a spawn request can
select.

Bind mounts are deny-by-default: only sources under the requesting tenant's
subtree of the managed projects root, or under an operator-configured allowlist
root, are permitted.

Full operator reference: [Fleet node daemon](../agent-fleet/engineering.md#sandbox) —
[Sandbox Policy](../agent-fleet/engineering.md#policy),
[Sandbox Network](../agent-fleet/engineering.md#network),
[Bind-Mount Allowlist](../agent-fleet/engineering.md#bind-mount-allowlist).

### See Also

- [Agent Orchestration Security](#agent-orchestration-security): the policies
  that admit a spawn.
- [Fleet node daemon](../agent-fleet/engineering.md#sandbox) — operator reference for the
  sandbox axis.

## Agent Orchestration Security

### Multi-Tenancy

Projects, sessions, tasks and accounts belong to a tenant, and every request is
answered for the caller's tenant only. How the stores keep tenants apart is in
[Tenant isolation](#tenant-isolation).

### Access Control

The transports check the permission of each operation before the service runs.
The names are in the [capability matrix](api.md#capability-matrix). Provider
credentials are kept in the secrets store and are never part of a response.

### Callback Path Validation

`CallbackHandler` (`pkg/orchestration/callbacks.go`) answers an agent's
`fs/read_text_file`, `fs/write_text_file` and `session/request_permission`
callbacks for a fixed list of allowed directories. It cleans the path, resolves
symbolic links (for a new file, those of its parent directory) and refuses a
path that leaves every allowed directory with
`access denied: path outside allowed directories`. A permission request that
names no path is approved. No backend creates this handler today: what an
agent may touch is decided by its container, its mounts and its tool grant.

### Sandbox Bind Mounts

Every host path a spawn request would bind-mount into an agent container is
authorized by `orchestration.MountPolicy` inside `SpawnSession`, before any side
effect. A rejected spawn has started no container and called no backend.

Three request fields reach a container runtime, and all three are
caller-controlled:

| Field | When it is authorized | Where it would be mounted |
|-------|----------------------|---------------------------|
| `work_dir` | Containerized spawns | `/workspace` (ACP backends) or the same path (orchestrator sandbox path), read-write |
| `container_config.mounts` | Containerized spawns | Verbatim, as the caller wrote them |
| `extra_mounts` | Always | Appended to the container spec |

A source is permitted only when it lies under:

- `<orchestration.projects_root>/<tenant_id>/` -- the **requesting tenant's own**
  subtree of the managed projects root, or
- one of `orchestration.sandbox.allowed_mount_roots`, or
- the sdlc signing socket itself, at
  `<orchestration.sockets_root>/<session>/agent.sock` -- admitted **by
  construction**, not by an operator entry (see below).

Everything else is denied with a typed `MountNotAllowedError`, including every
mount when no policy is wired at all.

Four properties are load-bearing:

1. **Tenant scoping.** The projects root is shared
   (`<root>/<tenant_id>/<project_id>/workspace`), so the grant is the tenant's
   subtree, never the root. Directory permissions cannot substitute for this:
   the sandbox container runs as the daemon's own uid, which owns every tenant's
   workspace.
2. **Resolved, not lexical.** Each source is resolved with
   `filepath.EvalSymlinks` and re-tested against the roots, so an agent that
   plants a symlink inside its own workspace cannot have the symlink's target
   mounted on the next spawn. A source that does not exist is refused.
3. **Read-write, as the daemon user.** This is why an unchecked `work_dir` of
   `/` is host root read-write for the agent, and why the check lives in
   `SpawnSession` rather than in either backend.
4. **The sockets-root grant is the socket, not the root.** The daemon binds
   each sdlc attempt's KMS-backed signing agent under
   `orchestration.sockets_root` because a unix socket address does not fit
   under a managed workspace, so the policy has to admit it without the
   operator remembering to. What is admitted is only a path one directory
   below that root, named `agent.sock`, that is actually a socket on disk,
   and only as a **read-only** mount. The root itself, the session directory,
   and anything beside or below the socket stay denied -- which is also what
   stops a caller mounting the root to read the session names inside it. See
   [SDLC configuration](../sdlc/engineering.md#configuration).

Raw (non-sandboxed) execution bind-mounts nothing, so its work directory is not
a mount source and is not policy-checked. What isolates a raw agent from the
host is the sandbox axis (`sandbox_policy`), not the work directory.

```yaml
orchestration:
  projects_root: /var/lib/quicbaas/projects
  # Per-session agent sockets. Short on purpose: a unix socket path is
  # capped at 107 bytes. Empty derives $XDG_RUNTIME_DIR/quicbaas/<instance>,
  # else <storage.data_dir>/s. <instance> is 12 hexadecimal characters
  # derived from the absolute storage.data_dir, because $XDG_RUNTIME_DIR is
  # per-USER and two daemons of one user must not share a sockets root.
  # It is NOT an allowed_mount_roots entry.
  sandbox:
    # Shared deployment-wide; NOT tenant-scoped. Do not list a directory
    # holding one tenant's data.
    allowed_mount_roots:
      - /srv/models
```

Operator notes:

- A workflow agent spec that pairs `sandboxed: true` with a `workspace_path`
  outside the projects root needs that path in `allowed_mount_roots`, otherwise
  the spawn is refused.
- A spawn dispatched to a remote fleet node daemon is authorized **twice**: against
  the control plane's roots here, and again on the daemon against its own
  `allowed_mount_roots` (see
  [fleet node daemon](../agent-fleet/engineering.md#bind-mount-allowlist)). Both must
  permit the path. The daemon's check is not a duplicate — a spawn whose
  control-plane-resolved mode is not `required` skips the `work_dir`
  authorization above, while the daemon's own `sandbox_policy` may still
  containerize it — and the daemon's filesystem layout is its own. A daemon with
  no roots configured refuses every sandboxed spawn that names a work
  directory.
- The in-process **embedded** agent enforces this same policy, so a spawn
  dispatched over its bufconn cannot bypass the check.

#### Policy denials on the wire

A refused mount, sandbox mode, network, or trust tier is an authorization
decision about the request, not a server fault. `orchestration.IsPolicyDenial`
is the classifier; REST and gRPC apply it:

| Transport | Status | Message |
|-----------|--------|---------|
| REST, and QUIC (REST over HTTP/3) | `403 Forbidden` | The typed error's own text |
| gRPC | `PermissionDenied` | The typed error's own text |
| Fleet node daemon (gRPC) | `PermissionDenied` for a refused mount; the control plane re-surfaces it as 403 | The typed error's own text |

The message names the offending field (`work_dir`, `extra_mounts`,
`container_config.mounts`), the tenant, the path, and the reason, so an operator
can tell a missing `allowed_mount_roots` entry from an outage. The MCP tools do not
apply the classifier, so a refusal there has no code of its own.

### Sandbox Network

Container isolation has a second dimension: a container run with
`--network host` joins the host's own network namespace and can dial every
loopback-bound service on it, so a "sandboxed" agent is only half sandboxed.
Sandboxed sessions therefore default to an isolated namespace with egress
(`bridge` -- see `orchestration.SandboxNetwork`), and host networking is
reachable only as an explicit operator decision
(`ACPBackendConfig.SandboxNetwork`).

`SpawnSession` clamps the request side of this, next to the mount and trust
checks:

- A `container_config` naming `host` (in any spelling) fails the spawn with a
  typed `SandboxNetworkNotAllowedError`, before any container is created.
- Any other caller-supplied network is replaced by the operator-resolved value.
  The network is configuration, so the request has no say in it -- the only
  thing it can do is fail.

`SpawnRequest` carries no network field at all, so no tenant path reaches the
backend's own container launch either.

### Trust Policy

The trust axis is orthogonal to the sandbox axis: `sandbox_policy` answers "is
the agent isolated from the host", `trust_policy` answers "is the agent the code
we approved, and can the host prove it".

```yaml
orchestration:
  trust_policy: pinned   # opt-in (default) | pinned | attested | measured
```

| Policy | Floor | Requires |
|--------|-------|----------|
| `opt-in` | none | nothing (default; a session gets a tier only if it asks) |
| `pinned` | Tier 0 | container launched from an immutable image digest, verified after launch |
| `attested` | Tier 1 | Tier 0 plus a host TPM quote appraised by the Verifier against the session's named reference values |
| `measured` | Tier 2 | Tier 1 plus measured launch (image + launch config extended into a PCR before start) |

`SpawnSession` resolves every request against this floor next to the sandbox
mode, and the **resolved** level -- never the caller's -- is what reaches the
container spec and the backend:

- A request naming no level runs at the floor.
- A request naming a **weaker** level is refused (`TrustLevelViolationError`),
  so a caller cannot opt out of the operator's baseline.
- A tier the target host cannot prove is refused, never downgraded. Raising the
  policy beyond what the deployment's runtime supports therefore fails spawns
  closed. A remote (daemon-dispatched) spawn advertises no local capability, so
  it is refused above `opt-in` until that daemon proves the tier itself.
- The resolved level is persisted on the session record and **re-resolved** on
  resume, so a floor raised after a session started applies to the process being
  restarted.

A tenant policy override, on either axis, may only **tighten** the server
policy. A weaker override is ignored.

This section covers the policy that admits a spawn. The tiers themselves --
digest pinning and detached signatures, the deterministic configuration digest,
the host quote and its binding to the PCR read, measured launch, and the SDK
seams a fleet operator fills -- are in [Container Trust](#container-trust).

### Sandboxed Session Isolation

A sandboxed agent session is isolated along three independent dimensions:

| Dimension | Control | Default |
|---|---|---|
| Process/filesystem | `sandbox_policy` (`pkg/orchestration/sandbox_policy.go`) | container-sandboxed on fleet node daemons |
| Network namespace | `sandbox_network` (`pkg/orchestration/sandbox_network.go`) | `bridge` — own namespace with egress |
| Privilege | `sandbox_cap_add` / `sandbox_pids_limit` / `sandbox_ulimits` (`pkg/orchestration/sandbox_security.go`) | `--cap-drop ALL` + CHOWN, DAC_OVERRIDE, FOWNER, SETGID, SETUID; `--pids-limit 4096`; `--ulimit memlock=4294967296:4294967296` |

No dimension is caller-selectable in the unsafe direction: a spawn request
can ask for a *stricter* sandbox mode but carries no network field at all, so no
tenant or workflow can move a session onto the host network namespace. Only
operator configuration can (`--sandbox-network host`), and doing so is logged at
WARN.
The privilege policy is applied over whatever spec the spawn carries, so a
caller's `ContainerConfig` cannot ask for `--privileged`, extra capabilities or
a looser pids bound.

Provider credentials in a sandboxed session's environment are passed to the
container runtime through a private `0600` `--env-file`, never as command-line
arguments, because `/proc/<pid>/cmdline` is world readable on a default Linux
host (`pkg/orchestration/container_env_file.go`). See
[pooled accounts](../accounts/architecture.md).

### Recommendations

- Prefer managed project workspaces over `allowed_mount_roots`: a managed
  workspace is already tenant-scoped, an allowlist root is not
- Set `orchestration.trust_policy: pinned` wherever the container runtime can
  pin, so a mutable tag cannot be swapped under a running fleet
- Use separate tenants for production and development agent workloads
- Store all backend credentials in the Secrets Store, not in config files
- Assign minimal RBAC permissions per role
- Monitor session lifecycle events for anomalous activity
- Leave `sandbox_network` at `bridge`; reach for `host` only when the host's
  loopback services are already inside the agent's trust boundary

## Workspace Isolation

A workflow's `isolation` setting is validated and defaults to `shared`; the
engine does nothing else with it. It creates no git worktree and merges no
branches. Agents of one job share the job's workspace. The file lock service
(`NewFileLockService`, defaults: lease 5 minutes, heartbeat 30 seconds, 60
renewals) is a library that the server does not create, so nothing arbitrates
two agents that write the same file: give parallel tasks separate files.

## Orchestration Persistence

Projects, agent registrations and tasks are durable KV-backed records. They
survive a daemon restart, stay isolated per tenant by key construction, are
encrypted at rest by the owning tenant's barrier, and emit an audit event on
every create, update and delete.

### One implementation, two backings

There is exactly one implementation of each store. Whether state is durable is
decided solely by which `interfaces.KVStore` is injected:

```go
// Durable: qrdb-backed, replicated, barrier-encrypted.
store := orchestration.NewProjectStore(server.durableKVStore())

// Ephemeral: qrdb's in-memory engine, for unit tests and embedded callers.
store := orchestration.NewInMemoryProjectStore() // == NewProjectStore(kvstore.NewMemory())
```

`pkg/kvstore` is the single bridge from a qrdb storage engine
(`qrdbsdk.Storage`) to `interfaces.KVStore`. `kvstore.NewMemory()` wraps
`qrdbsdk.NewMemoryStorage()`, qrdb's ordered B-tree engine, so tests observe the
same lexical scan ordering the durable engines produce. QuicBaaS does not
implement a storage engine of its own.

| Constructor | Backing |
| --- | --- |
| `NewProjectStore(kv, opts...)` | caller's KV |
| `NewFleetRegistry(kv, opts...)` | caller's KV |
| `NewTaskStore(kv, arbiter, opts...)` | caller's KV |
| `NewAgentStore(kv, opts...)` | caller's KV |
| `NewInMemoryProjectStore()` | `kvstore.NewMemory()` |
| `NewInMemoryFleetRegistry()` | `kvstore.NewMemory()` |
| `NewInMemoryTaskStore()` | `kvstore.NewMemory()` |
| `NewInMemoryAgentStore()` | `kvstore.NewMemory()` |
| `NewInMemoryTaskStoreWithKV(kv, limit)` | caller's KV, custom inline limit |

A store constructed with a nil KV fails closed on every verb. A nil KV is a
wiring bug, not a storage mode.

### Key layout

Every record's key puts the owning tenant in the first variable segment:

```
orch/project/{tenant}/{projectID}            -> Project (JSON)
orch/projectname/{tenant}/{name}             -> projectID (name index)
orch/agent/{tenant}/{agentID}                -> FleetNode (JSON)
orch/task/{tenant}/{taskID}                  -> Task (JSON)
orch/taskartifact/{tenant}/{taskID}/{name}   -> artifact payload (bytes)
orch/task-source/{tenant}/...                -> task source index
orch/session/{tenant}/{sessionID}            -> SessionRecord (JSON)
orch/account/{tenant}/...                    -> pooled account
orch/accountdefault/{tenant}/...             -> default account per provider
orch/agentdef/{tenant}/...                   -> agent definition
orch/agentpool/{tenant}/...                  -> agent pool
```

Keys carry identifiers only — no secret, token or payload value is ever encoded
into a key, so keys stay safe to log and to expose in operator tooling.

### Project-name uniqueness

The name-index ordering and its invariants are in
[projects/architecture.md](../projects/architecture.md#name-uniqueness).

### Tenant isolation

Cross-tenant access is prevented by construction, not by convention:

1. Every method builds its key or scan prefix from the caller-supplied
   `tenantID`. No method accepts a bare entity ID.
2. A list is a prefix scan bounded to `orch/{entity}/{tenant}/`, so it cannot
   observe another tenant's subtree. `pkg/kvstore` implements `Scan` as a
   bounded iterator range rather than a filtered full-keyspace walk.
3. Identifiers that are empty or contain the `/` separator are rejected
   (`ErrInvalidKeySegment`). Without this a crafted ID such as
   `other-tenant/x` could escape its tenant's subtree.
4. After decoding a record the store re-checks `record.TenantID == tenantID`
   and treats a mismatch as not-found. This is defence in depth against key
   corruption, not the primary control.
5. A task artifact reference is dereferenced only when it points inside that
   task's own artifact prefix, so a caller-supplied `Ref.Path` cannot be turned
   into an arbitrary read of the shared keyspace.
6. The **context** tenant, not the key's tenant segment, is what the routing
   store beneath these keys selects a namespace by (see
   [Encryption at rest](#encryption-at-rest)). The tenant segment is a label
   the router never reads. A verb that names tenant T while its context is
   scoped to another tenant would therefore file T's record in the wrong
   namespace. Two controls close it. `service.AccountService` scopes every
   request's context to the request's tenant on **both** keys the router
   honours (`accountTenantContext`), so the system admin provisioning a
   tenant's account writes into that tenant's namespace. And
   `AccountStore` refuses any verb whose context already carries a
   *different* tenant than the request names (`AccountTenantScopeError`),
   so a mis-scoped caller fails loudly instead of reading or writing the
   wrong namespace. An unscoped context is served — in-process embedded
   callers and tests carry none.

### Encryption at rest

The stores hold no crypto path of their own. Confidentiality comes from qrdb's
`StorageBarrier`, which encrypts everything written through the node's store.

The server binds them to `Server.durableKVStore()`
(`pkg/server/tenant_kvstore.go`), the same seam the IAM stores use. When the
embedded qrdb node exposes a per-tenant `StoreResolver`, that returns a
`tenantRoutingKVStore`: each operation routes to the context tenant's backend,
so a barrier-isolated tenant's orchestration records live inside that tenant's
own barrier with its own DEK and namespace. A sealed barrier tenant **fails
closed** — the operation errors and never falls back to the shared store.

A node with sealing disabled routes through a confined `"{tenant}/"` view of the
shared store rather than a barrier. A server started without durable storage
keeps orchestration state in memory and logs a warning; that state is lost at a
restart.

The routing store reads the request tenant from either the IAM or the
orchestration context key, because the two packages deliberately keep separate
unexported keys carrying the same value.

### Audit

Every create, update and delete emits one `orchestration.StoreAuditEvent`
through the `StoreAuditor` sink. The server binds that sink to the platform
`iam.AuditLogger` (`pkg/server/orchestration_store_auditor.go`), so
orchestration mutations land on the same tamper-evident trail as IAM changes.

- Rejected mutations are recorded with `Success: false`; a denied change is
  itself an auditable event.
- Reads are not audited.
- Agent heartbeats are not audited — they are high-frequency telemetry, not a
  state change.
- Events carry identifiers only, never record contents, so the trail never
  becomes a second copy of the data.
- The logger is resolved per event rather than captured at construction,
  because the stores are built before IAM initialization publishes it.

### Concurrency

A record update is a read, a change and a guarded write. Two mechanisms work
together:

- a `keyedMutex` per record orders the writers of **this process**; and
- the store's compare-and-swap commits only over the value that was read, so a
  writer on another node cannot be overwritten. A lost race is retried or
  surfaces as `ErrTaskVersionConflict`; the task's `Version` counts its writes.

A task **claim** is decided separately, by a `TaskClaimArbiter` over go-qrdb's
transaction plane, so two nodes that claim one task get one winner and the
loser learns who holds it. Writes to different records stay parallel.

### Session records

`AgentStore` (`NewAgentStore`) persists the durable description of an agent
session: enough to address it after a restart and, for a persistent session, to
reconstitute the agent process that served it. See
[Session lifecycle](#session-lifecycle). Backends stream a turn's text, reasoning,
tool calls and tool results into the session event log as they happen.

`ListAllSessions` is the one cross-tenant scan in the orchestration stores. It
exists for boot-time restoration, which runs before any tenant context is
available; every request-scoped caller uses the tenant-scoped `ListSessions`.

## Agent Identity and IAM Integration

`AgentIdentity` names who a turn is charged to. Two parts of the code fill it:

- **Fleet enrollment** (`pkg/fleet`). A daemon enrolls at
  `POST /api/v1/fleet/enroll`, which registers or rotates an OIDC application
  for it, and then takes tokens through `client_credentials`.
- **The control loop.** It creates a record named `agent-<role>-<jobID>` in
  memory with the workflow role and its `mcp_scopes`, and uses it only to
  charge token usage. These scopes do not limit which MCP tools the agent sees.

A spawned session is authorized by neither. Its permissions come from the user
record that `IdentityStore.EnrollAgentSessionIdentity` writes for the session's
certificate, with the grant of `AgentSessionGrant()`. The engine creates no
service account for a role.

## Agent Client Protocol (ACP)

ACP is an open standard ([agentclientprotocol.com](https://agentclientprotocol.com)) for communicating with AI coding agents. It defines a JSON-RPC 2.0 based protocol for session management and prompt execution over stdin/stdout.

go-quicbaas implements an ACP client through the `ACPBackend` and `StdioTransport` types in `pkg/orchestration` (`acp_backend.go` and `transport.go`). Claude Code is driven over its own
stream-json protocol and Codex through one `codex exec` per turn
(`CodexExecBackend`), so on the server only OpenCode speaks ACP JSON-RPC.

### Architecture

```
QuicBaaS Server
    |
    v
ACPBackend (session management)
    |
    v
StdioTransport (JSON-RPC over stdio)
    |
    v
Agent subprocess (OpenCode)
```

The `ACPBackend` manages sessions as a `sync.Map` of `acpSession` structs. Each session owns a `StdioTransport` connected to a single agent subprocess.

### StdioTransport

`StdioTransport` manages bidirectional JSON-RPC communication with an agent subprocess.

**Wire format:** Newline-delimited JSON. Each message is a single JSON object terminated by `\n`.

**Concurrency model:**
- Writes to stdin are mutex-protected for safe concurrent use.
- An atomic counter (`nextID`) assigns unique request IDs.
- A `sync.Map` of pending channels dispatches responses to the correct caller.
- A background `readLoop` goroutine reads stdout and routes messages by ID.

**Key methods:**

| Method | Description |
|--------|-------------|
| `Send(ctx, method, params)` | Sends a request and blocks until the matching response arrives or context is cancelled. |
| `Notify(method, params)` | Sends a fire-and-forget notification (no ID, no response). |
| `Close()` | Closes stdin, sends SIGTERM, waits 5 seconds, then SIGKILL if needed. |
| `PID()` | Returns the subprocess PID. |

### Session Lifecycle

One request and one answer per step, all in camelCase:

| Step | Method | Parameters | Result |
|------|--------|------------|--------|
| 1 | `initialize` | `protocolVersion`, `clientInfo` (`name`, `version`), `capabilities` | `protocolVersion`, `agentCapabilities`, `agentInfo` |
| 2 | `session/new` | `cwd`, `mcpServers`, `model`, `systemPrompt` | `sessionId` |
| 3 | `session/prompt` | `sessionId`, `prompt` (a list of `type` and `text`) | `sessionId`, `content`, `model`, `stopReason`, `usage` |
| 4 | `session/close` | `sessionId` | none: it is a notification |

While a prompt runs, the agent sends `session/update` notifications with text
and tool calls. After `session/close` the transport is shut down.

### Turn Contract

`PromptSession` is **synchronous**: the call returns only after the agent has
finished its turn. There is no deferred delivery — a successful response always
carries a completed turn, and a failure is an error, never an empty response.

#### Service wire shape

The orchestrator service answers with a structured turn on every transport:

```json
{
  "session_id": "ce4b6a40-...",
  "content": [{"type": "text", "text": "SELF-HOSTING ONLINE"}],
  "model": "claude-fable-5",
  "stop_reason": "end_turn",
  "timestamp": 1786207030175886792
}
```

#### SDK view

The SDK exposes the flattened `orchestrator.PromptSessionResponse`
(`response`, `done`, `model`, `stop_reason`). The two shapes share only
`session_id`, so **every transport must convert** through
`orchestrator.NewPromptSessionResponse` / the `*Wire` types in
`sdk/go/client/orchestrator/session_wire.go` — decoding the service payload
straight into the SDK type silently produces an empty `done: false`.

- `done` reports that the agent's turn completed. Because the call is
  synchronous it is true on every successful response.
- A response with neither content nor a stop reason is not a turn and yields
  `*orchestrator.EmptyTurnError`.
- The same rule applies to the sibling session responses: the service names the
  lifecycle field `state` (the SDK exposes it as `status`) and sends no `count`
  for `ListSessions`, both of which the `*Wire` converters map.

#### Stop reasons across dialects

| Backend dialect | Turn terminator | Stop reason on the wire |
|-----------------|-----------------|-------------------------|
| ACP JSON-RPC (opencode) | `session/prompt` result | Reported by the agent |
| stream-json CLI (claude) | `{"type":"result","subtype":"success"}` | `stop_reason` is `null` on the assistant message |
| One-shot CLI (`--print`) | Process exit | Not reported |

The stream-json and one-shot paths normalise a completed turn to
`orchestration.StopReasonEndTurn` so every backend describes completion
identically. An agent-reported stop reason (for example `max_tokens`) is always
preserved; the CLI prints it whenever it is not an ordinary end of turn.

#### Tool use in a turn's content

`PromptResponse.Content` holds every block of the turn, in order. Text
blocks carry their words. A `tool_use`, `tool_result`, `thinking` or
`unreadable` block carries no payload: only its identifiers and size
(`tool_name`, `tool_use_id`, `is_error`, `bytes`). Its `text` is empty, so
code that joins the text of every block still reads only the answer.
OpenVINO's tool_use blocks are the one exception: they carry a bounded
summary of the call. A block that cannot be decoded becomes an `unreadable`
block. The text around it is kept.

`PromptResponse.ToolUse` is the turn's tool census, the number of tool calls
the agent made. A nil census means the backend does not report tool use; a
zero census means it reported and no tool ran, the way a nil `Usage` differs
from a zero one. The content fields cross every gRPC hop. The census does not
yet cross the fleet wire, so a remote turn's census is nil.

| Backend path | Blocks kept | `ToolUse` |
|--------------|-------------|-----------|
| stream-json CLI (claude) | text, thinking, tool_use, tool_result, unreadable | one call per tool_use block |
| codex `exec --json` | text, thinking (`reasoning`), tool_use + tool_result per tool item, unreadable | one call per tool item |
| OpenVINO tool loop | text, tool_use per command the loop ran | one call per command |
| Ollama, API inference | text; the request offers no tools | zero |
| ACP JSON-RPC (opencode) | text; `tool_call` updates reach attachers only | one call per `tool_call` update |
| One-shot CLI (`--output-format json`) | text from the result object | nil |
| remote_acp | whatever the daemon's backend kept | nil |

The sdlc turn census (`pkg/sdlc/turn.go`) takes its tool count from
`PromptResponse.ToolUse`. When the census is nil, it counts the turn's
`tool_use` blocks instead; a nil census with no `tool_use` block prints
`tool_uses=unreported`. A turn whose tool use was not reported is never
classified as a non-answer, because "used no tool" is one of that rule's
measured conditions.

### Transport Details

- **Protocol:** JSON-RPC 2.0 over newline-delimited JSON on stdin/stdout.
- **Stderr:** Written to a temporary file (`acp-stderr-*.log`), so a full pipe never blocks the agent.
- **ID generation:** Atomic int64 counter, monotonically increasing.
- **ID matching:** JSON numbers unmarshal as `float64`; the transport handles both `float64` and `int64` ID types.
- **Pending requests:** Stored in a `sync.Map` keyed by request ID, with buffered channels (capacity 1) for responses.
- **Shutdown sequence:** Close stdin, close done channel, drain pending channels, SIGTERM, wait 5s, SIGKILL.
- **Environment:** The daemon's environment without its `CLAUDE_*` variables, plus the variables of the spawn request.

## Sandboxed Agent Execution

How a spawn becomes a container, what the container gets, and what happens when
it cannot be one.

- Policy semantics (`required` / `preferred` / `opt-in`, tenant overrides) —
  [Sandbox Policy Reference](../agent-fleet/engineering.md#policy)
- Network isolation — [Sandbox Network Reference](../agent-fleet/engineering.md#network)
- Bind-mount allowlist — [Bind-Mount Allowlist Reference](../agent-fleet/engineering.md#bind-mount-allowlist)
- Image integrity (a separate axis) — [Container Trust](#container-trust)
- Where the checkout physically lives, and what bounds it —
  [Workspace Storage Tiers](../software-factory/architecture.md#workspace-storage-tiers)

### The rule

**`required` fails closed.** A spawn whose effective sandbox mode is `required`
either runs in a container or returns a typed
`orchestration.SandboxModeViolationError`. It never degrades to a host process.

### How a spawn is routed

The sandbox mode is resolved first, and it selects the path:

| Effective mode | Backend | Path | Process |
|---|---|---|---|
| `required` | CLI mode (`claude`) | `spawnContainerCLI` | agent CLI as the container's command |
| `required` | ACP JSON-RPC (`opencode`) | `spawnContainerJSONRPC` | ACP peer as the container's command |
| `required` | exec (`codex` on `fleet serve`) | `spawnContainerExec` | the container is the session; each turn is a command run in it |
| `required` | any, no container runtime | — | `SandboxModeViolationError` |
| `none` / `default` | CLI mode, persistent | `spawnCLI` | host subprocess |
| `none` / `default` | CLI mode, one-shot | `spawnOneShotCLI` | a fresh host process per prompt |
| `none` / `default` | ACP JSON-RPC | `spawnJSONRPC` | host subprocess |

`SandboxModeDefault` is resolved against the policy by
`Runtime.Spawn` (remote daemon) or `Orchestrator` (control plane) before the
backend is reached, so the backend only ever sees `required` or `none`. The
legacy `Sandboxed: true` flag maps to `required` via
`SpawnRequest.EffectiveSandboxMode()`.

The resume path (`resumeStarter`) applies the identical ordering: a sandboxed
session is reconstituted in a fresh container, never as a host process.

### The containerized CLI session

`spawnContainerCLI` speaks exactly the protocol `spawnCLI` speaks — Claude
Code's `--print --input-format stream-json --output-format stream-json` — over
the stdio of a container instead of the stdio of a subprocess. The argument
vector is built by the same `cliArgs`, and the opening exchange by the same
`openStreamJSON`, so a session cannot behave differently because it was
sandboxed.

What the container gets:

| | How |
|---|---|
| **Credential** | Container **environment**, written by the runtime to a private 0600 `--env-file`. Never a bind-mounted file, never a value in argv (`/proc/<pid>/cmdline` is world-readable). |
| **Workspace** | Bind-mounted at `/workspace` from a host path the mount policy authorized *before* the backend was called. |
| **Extra mounts** | Only those the mount policy authorized; appended verbatim. |
| **Network** | The daemon's configured `--sandbox-network`. |
| **Identity** | The daemon's own `uid:gid` — never root. Files written through a bind mount are therefore owned by the daemon, and Claude Code still accepts its tool grant (it refuses `--dangerously-skip-permissions` at uid 0). Privilege is reached by passwordless `sudo` inside the image instead. |
| **Tool grant** | `--dangerously-skip-permissions`, because the container **is** the boundary. See below. |
| **Lifetime** | `docker run -i --rm`, detached from the Spawn RPC context and torn down by `Close`. |

Both container paths build their spec through one function,
`ACPBackend.sandboxSpec`, so a change to the isolation cannot reach one protocol
and miss the other.

#### One reader per session, and the replies it is owed

The agent's stdout is read by **exactly one goroutine** for the life of the
session (`streamJSONReader`), which feeds one channel every consumer takes
records from. A `bufio.Scanner` is not safe for concurrent use, and the
stream's order carries meaning: a `result` belongs to the prompt written
before it.

The session counts the replies still owed (`pending`): one when the open
handed the session over with the handshake reply still in flight, and one for
every turn whose caller gave up on its context before the reply. A prompt
**settles what is owed before it writes** — reads up to and including each
owed `result` — so every result is attributed to the prompt that asked for it.
A caller that gives up leaves the records where they are; nothing is read
behind anyone's back, and nothing is lost.

#### Full control inside the container

**The container is the boundary, and a second boundary inside it only costs
attempts.** A sandboxed session has its own root filesystem, its own network
policy, its own memory cgroup and no credential the engine did not put there.
The operator exercises authority by deciding that the session is containerized
at all — not by rationing tools inside it.

Two things follow:

**The tool grant is `--dangerously-skip-permissions`, not
`--permission-mode acceptEdits`.** `acceptEdits` grants the file-editing tools
and withholds Bash, so a containerized worker could edit files and run nothing
— no build, no test, no `git diff` — and in a non-interactive `--print` session
there is nobody to approve the command it would have to ask for.

`WorkerSpawnArgs(backend, sandboxed)` (`pkg/orchestration/worker_spawn.go`)
returns the wide grant only for a request whose own `SandboxMode` is
`SandboxModeRequired`. An unresolved mode takes the host grant, because the
narrower grant is the safe reading of an answer that is not yet known, and a
host session keeps `acceptEdits` — the operator's `ExecutionGuard` allowlist
remains the authority for what runs on the daemon.

**A role narrows itself by stating its own grant.** `ApplyWorkerSpawnEnvironment`
leaves an `ExtraArgs` that already names a permission mode alone, and that is
the opt-out triage uses (`pkg/sdlc/triage_runner.go`): triage reads a repository
at its default branch and writes nothing, so it keeps the narrower grant even
though it is containerized.

**Privilege is passwordless `sudo`, not `USER root`.** The image installs `sudo`
with `ALL ALL=(ALL:ALL) NOPASSWD: ALL`, so the agent installs a toolchain the
image does not carry with `sudo apt-get install` and runs anything else it needs. Root
was rejected for two concrete reasons:

- **File ownership on bind mounts.** Anything root writes through a bind mount
  is root-owned on the host, and a root-owned tree in the workspace root is one
  the daemon can neither clean up nor re-clone into. The ephemeral storage tier
  moves the checkout to a tmpfs and narrows this, but the tier is per project.
  The two remaining bind mounts — the workspace spec staging directory and the
  signing agent's socket — are mounted **read-only**, so no bind mount can
  receive an agent's write at all.
- **The tool grant itself.** Claude Code refuses
  `--dangerously-skip-permissions` at uid 0, so a root container would have
  taken back the grant that makes the agent useful.

**The uid must exist in the image's `/etc/passwd`, and that is load-bearing.**
`git` invokes `ssh-keygen` for every `gpg.format=ssh` signature, `ssh-keygen`
calls `getpwuid`, and without an entry it exits `"No user exists for uid"` — so
**every signed commit fails**, after the work is done and before it is pushed.
`sudo` resolves the invoking user the same way and refuses outright. The image
takes the uid as `AGENT_UID`, and the build asserts both properties as the uid
the spawn will run as: a real signed commit with a real read-back verification,
and `sudo -n apt-get install`. `make test-worker-image` asserts the same three
properties against the built image, plus that a bind-mounted write stays owned
by the spawning uid.

#### The boundary around root

Passwordless `sudo` makes root inside the container reachable by design, so
**what root holds there is the width of the boundary**. Docker's own default is a wide
capability set and no process bound.

Every sandboxed container runs under one privilege policy,
`orchestration.SandboxSecurity` (`pkg/orchestration/sandbox_security.go`):

```
--cap-drop ALL
--cap-add CHOWN --cap-add DAC_OVERRIDE --cap-add FOWNER --cap-add SETGID --cap-add SETUID
--pids-limit 4096
--ulimit memlock=4294967296:4294967296
```

It is applied in the places every sandboxed spawn builds its spec:
`ACPBackend.sandboxSpec`, shared by the CLI, JSON-RPC and exec transports;
the orchestrator's detached sandbox (`spawnSandboxedSession`); and the
OpenVINO/ollama-agent/vLLM tool container. So the embedded fleet node and a remote
`quicbaas fleet serve` get it through the same code. The policy **overrides**
the spec. A caller's `ContainerConfig` cannot ask for `--privileged`, a wider
capability set, a different process bound or its own ulimits.
`ContainerSpec.PidsLimit` and `ContainerSpec.Ulimits` are measured by
`ContainerConfigDigest`, like the capability lists.

**Each add-back is there because a command fails without it:**

| Missing        | What fails                                                               |
|----------------|--------------------------------------------------------------------------|
| `SETUID`       | `sudo: setresuid() [0, 0, 0] -> [1000, -1, -1]: Operation not permitted` |
| `SETGID`       | `sudo: unable to change to root gid: Operation not permitted`            |
| `CHOWN`        | the package manager setting the owner of an installed file               |
| `FOWNER`       | the package manager setting the mode of an installed file                |
| `DAC_OVERRIDE` | root writing a file whose mode bits exclude it, e.g. the agent's 0600 files |

`NET_RAW`, `MKNOD`, `SETFCAP`, `SYS_CHROOT`, `KILL`, `AUDIT_WRITE`,
`NET_BIND_SERVICE`, `FSETID` and `SETPCAP` are dropped. `sudo mknod` is refused.
`ping` still works through the kernel's unprivileged ICMP sockets. Add a
capability back only for a command shown to fail without it.

**Two things are deliberately not done.** No `--security-opt` of any kind, so
the runtime's default seccomp and AppArmor profiles stay in force. And no
`no-new-privileges`: that flag stops a setuid binary from gaining privilege,
and `sudo` is a setuid binary.

**The pids limit counts threads as well as processes.** Go's thread
count grows with the host's core count, and the agent CLI, `gopls` and
`golangci-lint` run alongside the tests, so the default is 4096. A fork past the limit fails with `EAGAIN` inside the
container. It does not use up the host's pid space.

**Locked memory gets the CI runners' limit**. Docker's
default `RLIMIT_MEMLOCK` is 8 MiB. A suite that holds its secrets in `mlock`ed
memory runs out after a few hundred keys, so it failed in the worker and passed
in CI. Root in the worker cannot raise the hard limit, because that takes
`CAP_SYS_RESOURCE`, which the policy drops. So every sandboxed container gets
`memlock=4294967296` soft and hard (4 GiB), what the CI runners pass. Locked
pages still count against the container's memory cgroup, so the limit grants
no memory the container did not already have.

**Configuration** (operator only; a spawn request cannot change it):

| Where                          | Capabilities                              | Pids limit                           | Ulimits                                  |
|--------------------------------|-------------------------------------------|--------------------------------------|------------------------------------------|
| Embedded fleet node (`server.embedded_fleet_node`) | `sandbox_cap_add: [...]`         | `sandbox_pids_limit: N`              | `sandbox_ulimits: ["memlock=N"]`         |
| Remote fleet node config            | `sandbox_cap_add`                         | `sandbox_pids_limit`                 | `sandbox_ulimits`                        |
| `quicbaas fleet serve`         | `--sandbox-cap-add CHOWN,...` (repeatable) | `--sandbox-pids-limit N`             | `--sandbox-ulimit name=soft[:hard]` (repeatable) |
| Fleet node daemon unit / image env  | `QUICBAAS_SANDBOX_CAP_ADD`                | `QUICBAAS_SANDBOX_PIDS_LIMIT`        | `QUICBAAS_SANDBOX_ULIMITS`               |

An empty capability list keeps the default set. A non-empty one **replaces**
it. Ulimits use the runtime's own `name=soft[:hard]` syntax and apply **by
name** over the default: an entry naming `memlock` replaces the 4 GiB default,
any other name is added. `ALL`, a malformed capability, a negative limit, an
unknown ulimit, a soft limit above its hard limit and a ulimit named twice are
refused at startup, not at the first spawn. There is no "unlimited".

`make test-worker-image` — and the daemon's worker image refresh gate, which
runs the same probes (`deployments/agents/software-factory-worker/probes.go`) —
proves the policy against the built image. The probe runner renders the flags
with the same two calls the spawn makes (`SandboxSecurity.Apply`,
`ContainerSpec.PrivilegeRunArgs`), so the gate cannot check a policy production
does not use. It asserts that `sudo apt-get install` works, that root's `CapEff` is exactly `0xcb` (no
`NET_RAW`, no `MKNOD`), that `mknod` is refused, and, using
`pids-limit-probe.py` under a lowered bound, that a fork past the limit gets
`EAGAIN` and the container recovers after its processes are reaped. It also
checks that `ulimit -l` reports the policy's memlock, soft and hard, and that
64 MiB can really be locked. The runner takes the expected value from the
policy it launches the probe under, so the number is not written down twice.

#### The worker image

The image must carry the agent CLI on the `PATH` of the uid the daemon runs as.
The spawn clears the image's `ENTRYPOINT` and supplies its own command, so an
image entrypoint never runs — see
`deployments/agents/software-factory-worker/Dockerfile`, built by
`make build-worker-image`.

**It must also carry the toolchain the binding's verification commands need**,
because those commands run inside this container too
(`ContainerRuntime.Exec`), not on the daemon host. For a Go project that is
`git`, `ssh`, `make`, the Go toolchain, a C compiler for `go test -race` — and
**`golangci-lint`, `gosec` and `govulncheck`**, which are what `make lint`,
`make check` and `make security` are made of. An image missing them does not
fail visibly: `make lint` exits non-zero with *"golangci-lint is required but
not installed"* on a tree that is perfectly clean, so every review round fails
and every Go job escalates to a human. Where `make lint`
also lints workflows it needs **`actionlint`** and **`shellcheck`**: without
shellcheck actionlint silently skips every SC* rule, so the fleet's target
fails closed on a clean tree. The
image carries both at the Makefile's `ACTIONLINT_VERSION` /
`SHELLCHECK_VERSION`.

**And the build's own tools, GNU where the Makefile assumes GNU.** A project
that embeds a frontend copies it with `rsync`; its Makefile checks use
`grep --include`, `--exclude-dir` and `-E`, which a minimal grep rejects — and a
rejected grep inside a `|| true` pipeline *passes* a security check that never
ran. The image carries GNU `grep` and `rsync`, and sets **no `NODE_ENV`**:
under `NODE_ENV=production` `npm ci` omits devDependencies, `tsc` never
installs, and `make build` fails on a missing module.
It also carries `pkgconf`, `libgtk-3-dev` and `libwebkit2gtk-4.1-dev`, because
`make build` links the client with its embedded desktop GUI and `build-cli`
guards that with `pkg-config --exists webkit2gtk-4.1` — the same packages CI's
Build job installs, for the reason CI gives: provision the toolchain rather
than narrow what the gate covers. `make test-worker-image` probes all of
these. The cheapest way to find the next gap is to run the project's
`make build` inside the image on a clone of main:

```sh
docker run --rm -e HOME=/tmp -v "$PWD":/src:ro \
  quicbaas-software-factory-worker:<tag> \
  sh -lc 'git clone -q /src /tmp/w/p && cd /tmp/w/p && make build'
```

They are installed **at `$(go env GOPATH)/bin`, not merely on the `PATH`**. A Go
project's Makefile resolves the linter as `$(shell go env GOPATH)/bin/golangci-lint`
and `test -x`es it, so a binary reachable only through `PATH` still reads as
missing. The image therefore declares `GOPATH` rather than inheriting it from a
`$HOME` the spawn does not promise.

**The versions are the repository's, passed in at build time.** `make
build-worker-image` supplies `GOLANGCI_VERSION`, `GOSEC_VERSION` and
`GOVULNCHECK_VERSION` from `pkg/version/toolchain.mk`, which the Makefile
includes and the daemon's worker image refresh embeds — the same variables CI reads
(`make print-GOLANGCI_VERSION`) and `make install-tools` installs. There is one
copy of each pin in the repository, because a worker that lints with a
different version than CI produces a review verdict the merge then contradicts.
`make test-worker-image` proves it on the built image: the tools resolve where a
Makefile looks for them, `golangci-lint` reports the pinned version, and it
lints a vendored module clean **and** reports a finding on a bad one, with the
container on `--network none`.

Trivy — the fourth member of `make security` — is deliberately **not** in the
image: it downloads a vulnerability database on every run, so in a sandbox whose
network policy is the operator's to decide it would fail for the environment
rather than for the diff. A binding that needs it must name an image carrying it.

#### No supervisor, by design

A containerized session has no `*exec.Cmd`: the `docker run` process belongs to
the container runtime, which returns pipes, a container id and a `Wait` that
reaps the client. The session calls that `Wait` once, when it is torn down, so
an exited client never stays a zombie of the daemon. There is still no
`procReaper` watching the process, and a containerized agent's death is
observed as EOF on its stdio rather than as an exit code. It is reported as
`ContainerStreamClosedError`, which names the container and the image and
deliberately carries **no** exit code — a fabricated `0` would read as success.
Host sessions keep the supervisor and `StreamJSONProcessExitedError`
(exit code + stderr tail) unchanged.

### The container id is load-bearing

`Session.ContainerID` is what lets the sdlc runner run the checkout, the
verification commands and the publish *inside* the sandbox
(`ContainerRuntime.Exec`). A worker session that reports no container id is
refused by the runner before it is prompted. If a required spawn comes back with
an empty `ContainerID`, the sandbox was not applied — treat it as a security
defect, not a cosmetic one.

### Agent-local workspaces

A spawn **names** the directory its session works in; it never gives a host
path. The host that executes the session — this daemon's in-process backend or
a fleet node (`quicbaas fleet serve`) — provisions it under **its own**
projects root and reports where:

```
<projects_root>/<tenant_id>/<project_id>/workspace/<key>          # the checkout, mounted at /workspace
<projects_root>/<tenant_id>/<project_id>/workspace/quicbaas-workspace-*   # the spec, read-only at /run/quicbaas/workspace
```

| Piece | Where it lives |
|---|---|
| `SpawnSessionRequest.Workspace` (`tenant`, `project`, `key`) | the spawn; mutually exclusive with `WorkDir` |
| workspace spec (`WorkspaceSpecFiles`) | decided on the daemon, carried on the authenticated spawn RPC, **written by the executing host** beside the workspace; never serialized into a durable record. It carries no forge token: a spec that names one among its files is refused |
| forge token | held by the daemon and delivered per session to a tmpfs inside the container — [the forge credential](engineering.md#the-forge-credential) |
| `WorkspaceManager.ProvisionSession` | the one provisioner, run by the daemon for in-process spawns and by every agent for its own |
| `SpawnSessionResponse.Workspace` (`agent_host`, `key`, `dir`) | reported back; `dir` is recorded as the session's `WorkDir` |
| `JobStatus.WorkspacePin` | the job's first placement, stored **strictly** the moment the spawn returns — before the checkout. A store that refuses it closes the session and returns `WorkspacePinPersistError` (parked), so no checkout is ever made that a recovery could not locate |

**Workspace keys.** Delivery `<task>-a<attempt>` (one checkout per attempt,
shared by its rounds and rolled-over sessions), review `review-<pr>-<head>`,
triage `triage-<project>`.

**A job stays where its checkout is.** `JobRun.Spawn` stamps every later spawn
of the job that names a workspace — the next review round, a session rolled over
on a full context, the respawn after a daemon restart — with the job's pin. The
orchestrator resolves a pinned spawn with **strict** host affinity to that agent
(or to the in-process backend when the daemon holds it) and checks the result
after resolution, because the dispatcher's soft fallback (an offline pinned host
falls through to the in-process backend) is exactly a fresh clone somewhere
else. What cannot be honoured is refused, typed, before any container starts:

| Refusal | When |
|---|---|
| `WorkspaceFleetNodeUnavailableError` | the pinned agent is deregistered, offline, or no longer serves the backend — or it resolved (heartbeat still fresh) and then never answered the spawn |
| `WorkspaceStaleError` | the pinned agent is there but the checkout is not where the pin says (removed, or its projects root moved) |
| `SessionWorkspaceUnsupportedError` | the executing host has no projects root, or is an agent build that predates named workspaces (the daemon closes that session again) |
| `SessionWorkspaceTenantError` | the workspace names a tenant other than the one the spawn runs under |
| `WorkspaceLinkError` | a level of the workspace is a symbolic link |

All unwrap to `orchestration.ErrSessionWorkspace`, which crosses the agent
wire as spawn-fault evidence (`session_workspace`), and the sdlc runners report
them as `WorkspaceUnavailableError` → `ErrWorkspaceUnfit`: the attempt is parked
for an operator (`workspace_unfit`, `operator_repair`) with no tokens spent and
no attempt charged. Restart the agent, or readmit the task — a readmitted task
is a new attempt with a new key, which may land anywhere.

**Provisioning never leaves the tenant's subtree.** A tenant can mount its own
workspaces read-write, so anything under `<projects_root>/<tenant>` may be a
link it planted. Every create, chmod, write and removal the provisioner and the
sweep make goes through an `os.Root` opened at `<projects_root>/<tenant>`,
which refuses a path resolving outside it, race-free. Every level of a
workspace must be a directory — a link there is `WorkspaceLinkError` — and a
mode is set through a handle opened inside the root and proved to be the
directory at that name, never by name (`Root.Chmod` is documented as racy).

**The forge token never reaches a host's disk.** The spec
directory holds the spec alone. The token goes from the daemon, over an exec's
standard input, to a `0400` file on the container's credential tier — a tmpfs
at `/run/quicbaas/credentials` — after the container starts. It is removed
before the session closes, and in any case it goes with the container, which
the reaper removes after a crash. The daemon zeroes its own copy when the
workspace is released. See
[the forge credential](engineering.md#the-forge-credential).

The spec directory is still swept like the session it belongs to:

- the executing host removes it when the session closes, and when a spawn fails
  after writing it;
- **at startup**, before it accepts a spawn, every host removes every spec
  directory under its projects root (`WorkspaceManager.SweepSessionSpecs`,
  run by `fleet serve`, the embedded fleet node and the daemon). No session
  survives a restart — the agent's container sweep ends them — so each one is
  an orphan no `Close` will ever release.

What an agent persists about a session (its record in the go-qrdb file store
under `<work-dir>/sessions`, written through a `GenericDAO`) is the workspace
path and nothing more; the token is re-delivered by the control plane on every
spawn. The checkout stays for the job's next session.

#### Workspace teardown

A checkout is removed by the **discard** stage, after the session is closed and
its container is gone. It is removed on the host that holds
it: the daemon through its own `WorkspaceManager`, a fleet node through its
`RemoveWorkspace` RPC, reached with strict host affinity over the backend the
pin records (`WorkspacePlacement.Backend`). The daemon's own backend is never a
fallback for a fleet node's workspace.

| The attempt ended | Removed at discard |
|---|---|
| delivered (task `completed`) | this attempt's workspace and every earlier one |
| parked (task `escalated`) | the earlier attempts' only; the last is kept for the person the task waits on |
| cancelled, or failed for any other reason | the earlier attempts' only; the task's conclusion decides the rest |

The kept workspace of an escalated task is removed when the task is
**readmitted** (the next attempt checks out under a new key) or **deleted**.
The daemon also sweeps at startup and every 15 minutes
(`WorkspaceManager.SweepConcludedWorkspaces`), removing a workspace whose task
is `completed`, `failed` or `cancelled`, or unknown to the task store. It never
removes a review workspace, a spec directory, or a workspace a live session
holds. That sweep is what removes the last workspace of a task that ran out of
attempts. Fleet nodes have no task store, so they sweep only spec directories;
their workspaces go through `RemoveWorkspace`.

Every removal stays inside `<projects_root>/<tenant>` through `os.Root`,
refuses a link or non-directory at any level (`WorkspaceLinkError`,
`WorkspaceIOError`), and checks the directory against the mount policy as the
bind-mount source it was (`MountNotAllowedError`). A workspace a live session
holds is refused with `WorkspaceHeldError`, which a fleet node returns as
`FailedPrecondition`. Each failure is a `WorkspaceRemovalError`
(`errors.Is(err, ErrWorkspaceRemoval)`) naming the job and path. It is logged
and never changes the task's conclusion; the next sweep retries it.

**The mount grant.** An agent's projects root is admitted **tenant-scoped** by
its mount policy, exactly as the control plane admits its own, so it needs no
`--allowed-mount-root` entry. It defaults to `<--work-dir>/projects`; set
`--projects-root` to put checkouts on a larger or faster disk. It must persist
across restarts — a root on tmpfs makes every restart a `WorkspaceStaleError`.

**The signing agent is mounted where it is local, relayed where it is not.** A
container that signs commits — the delivery worker — or clones an **ssh**
remote is handed the KMS-backed ssh agent's socket, which is bound on the
**daemon** host. An agent that can reach it mounts it; one that cannot is
served the same agent **over its FleetRuntime link**. The key
never leaves the daemon host either way.

*Local.* An agent proves it can reach the daemon's sockets root:

- The daemon writes a random identifier into its sockets root
  (`<sockets_root>/.quicbaas-signing-root`, `orchestration.EnsureSigningRootID`).
- An agent looks for that marker in, and one level below, each of its
  `--allowed-mount-root` directories (`DiscoverSigningRootIDs`) and advertises
  `signing-agent:<id>` for each one it finds — at registration and on every
  heartbeat (`signing_agents`), so the trait follows a daemon that re-created
  its root. An agent on another host finds none. A path would not do as the
  identifier: two daemons with the same data directory on two hosts derive the
  same sockets root.

*Relayed.* Every `quicbaas fleet serve` advertises `signing-relay` — at
registration and on every heartbeat (`signing_relay`). For a spawn placed on
such an agent that holds no `signing-agent:<id>` for this daemon, the control
plane's `RemoteACPBackend`:

1. drops the signing-socket mount (`SSH_AUTH_SOCK` stays), reads the public
   keys off the session's own daemon-local agent, and sends them on the spawn
   (`SpawnSessionRequest.signing_relay`);
2. the agent binds a socket of its own — `xkmsssh.StartNode` under its
   **sockets root** (`--sockets-root`, derived like the server's:
   `$XDG_RUNTIME_DIR/quicbaas/<instance>` or `<--work-dir>/s`) — whose signers
   hold only those public keys, and mounts it read-only at the same target;
3. after the spawn returns, the control plane opens
   `FleetRuntime.SigningRelay` and waits for `attached` **before** Spawn
   returns, so no checkout can ask for a signature the relay is not yet there
   to carry;
4. every signature the container asks for travels as a `sign` frame; the
   control plane answers it by dialing the session's daemon-local socket with
   a fresh connection, so a reader's `StopSigning` still closes the window;
5. every relayed signature is audited on the control plane — session, tenant,
   agent, key fingerprint and the SHA-256 of the data, never the data
   (`orchestration_signing_relay:sign`).

The refusals are typed and final. The control plane refuses a `sign` for
another tenant, session or key (`SigningRelayMismatchError`). The agent
authorizes the stream for the session's tenant under the spawn scope and
refuses an unknown session, another tenant's, one spawned with no relay, and a
second attach (`SigningRelayAttachError`). A sign before the attach, or after
the stream dropped, fails (`SigningRelayLinkError`): a dropped link is never
re-established and nothing falls back to another key. Closing the session
releases the relay socket; the agent sweeps the relay directories a killed
predecessor left at startup (`orchestration.EnsureSigningSocketRoot`, the same
rules as the daemon's own root) and refuses to start on a root it cannot vouch
for.

*Placement.* A spawn that mounts the signing socket
(`WorkspaceSigningAgentSocket`) is resolved with the requirement on its
context; the fleet resolver takes an embedded fleet node, one advertising **this**
daemon's `signing-agent:<id>`, or one advertising `signing-relay`, and
otherwise this daemon's own backend. With none of those it refuses with
`SigningAgentUnavailableError` — parked `workspace_unfit`, uncharged.

**Commands run where the container is.** The checkout, the verification and
the publish are commands the engine runs in a session's container
(`JobRun.Exec`). For a session on a fleet node the daemon's container runtime
does not know that container, so `ExecSession` routes the command to the agent
that holds it over the `FleetRuntime.ExecSession` RPC — authenticated as the
agent's tenant under the spawn scope, resolved from the SESSION (the caller
never names a container), refused for a session the agent did not spawn, of
another tenant (answered as not found), or with no container. The command is
validated exactly as on the local path, and the engine's command allowlist is
applied before either path; on the agent it runs under a deadline (30 minutes
when the caller set none) and each of stdout and stderr is bounded to 1 MiB,
keeping the end and cutting on a UTF-8 rune boundary. Output travels as
protobuf bytes and is returned byte for byte, exactly as the local exec path
returns it — output that is not UTF-8 is neither rejected nor rewritten. An agent that cannot be reached is `SessionHostUnavailableError`
— the daemon's runtime is never asked.

**A silent agent is not placed on.** A crashed daemon cannot mark itself
offline, so its record keeps its last status; when **placing a new session**
the resolver skips any daemon-kind registration whose last heartbeat is older
than `orchestration.heartbeat_timeout` (default 90s, `orchestration.FleetNodeAlive`,
the predicate the fleet capacity sum already used). **Routing an existing
session is different:** its prompt, status, exec and close go to the host it
was spawned on or fail with `SessionHostUnavailableError` — never to the local
backend, whose "not found" would conclude a session still running on the
agent. A missed heartbeat is not evidence the session is gone.

**Work spreads across the fleet.** Among **every** agent that serves the
backend and meets the spawn's constraints, the resolver takes the least loaded
(`remoteBackendPool.leastLoaded`):

1. the jobs live on the agent — counted from the control plane's own live
   session records by the host each was placed on
   (`orchestration.FleetLoadReporter`; a job's several sessions are one slot) —
   relative to its advertised `max_concurrent_jobs`;
2. then fewest placements in the last ten minutes, so a burst placed before any
   session exists goes round the fleet;
3. then name.

An agent already at its `max_concurrent_jobs` is skipped; a fleet full
everywhere is refused with the `capacity` constraint. An agent advertising no
capacity is ranked as one slot and never skipped. **Host affinity stays
strict:** a pinned workspace goes to its host whatever the load. The embedded
agent is ranked like any other.

### Container lifecycle and labels

**A session that ends removes its container.** `Close` removes the container by
name (`docker rm -f`), then cancels and reaps the `docker run -i --rm` client.
The sdlc runner issues it on every exit it takes: success, failure, a refusal
after the spawn, a checkout that would not run, a cancellation, a panic, a
rolled or superseded session, and the park. A spawn whose
handshake fails tears its container down the same way.

Killing the client alone is not enough. A killed client closes the container's stdin, and `--rm`
fires only when the container's process exits. An agent that does not exit on
EOF keeps the container running, for example one mid-turn or one waiting on its
MCP servers. After that, nothing knows the container exists.

**Every sandbox container is labelled with who it runs for**, before it is
launched:

| Label              | Value                                                     |
|--------------------|-----------------------------------------------------------|
| `quicbaas.agent`   | the backend type (`claude`, `opencode`, ...)              |
| `quicbaas.session` | the session ID the session is registered under            |
| `quicbaas.job`     | the job that spawned it (absent when no job did)          |
| `quicbaas.tenant`  | the tenant it belongs to                                  |
| `quicbaas.owner`   | the daemon that launched it (see below)                   |

The session ID is decided before the launch, because a container cannot be
relabelled once it exists. The agent CLI reports its own
session ID in its handshake. For an ACP agent that ID is kept as the session's
wire ID, as on a resume. For this reason a sandboxed session always resumes by
transcript replay, never with the CLI's `--resume`: the CLI's session store died
with the previous container anyway.

To map a container to its session and job:

```bash
docker ps --filter label=quicbaas.agent \
  --format '{{.Names}}\t{{.Label "quicbaas.session"}}\t{{.Label "quicbaas.job"}}\t{{.RunningFor}}'
```

### The orphan sweep and the reaper

What no teardown survives is the process not running any more. A daemon
**killed** between a spawn and its close leaves its worker container running,
with nothing left that knows which session it belonged to. A running daemon can
also lose track of a container, for example when a removal failed during
`Close`. Two passes cover these cases: the startup sweep and the running reaper.

**Startup sweeps.** It is the one moment a daemon knows which containers could
be its own and is holding none of them, so it removes the containers a previous
run of itself left and then starts its spawn server. A sweep that cannot be
completed — the runtime refusing to enumerate, or an identified orphan refusing
to be removed — is a startup failure, for the same reason the signing-socket
sweep's is: an orphan that survives its sweep accumulates without bound.

**What makes the sweep exact is a label.** Every sandbox container carries

```
quicbaas.owner=<the daemon's work directory>
```

and the sweep asks the container runtime for exactly that label. A container
this daemon did not launch has no such label and is never enumerated, let alone
removed — an operator's own containers, and another daemon's live workers, are
untouched. The owner is the daemon's work directory for the same reason the
signing sockets root carries a per-daemon segment derived from
`storage.data_dir` (see [../sdlc/engineering.md](../sdlc/engineering.md#configuration)): it is the one setting two
daemons on one host cannot share, and it survives a restart, so a restarted
daemon recognises its predecessor's containers and nobody else's.

The label is part of the container **spec**, not something the runtime adds at
launch: `ContainerConfigDigest` measures `spec.Labels`, and a label injected
below the measurement would make an attested container disagree with the
configuration that was attested. A backend that was never told which daemon it
serves stamps no owner label at all, so no sweep can ever claim its containers
— an unswept container is an operator's problem, a container the wrong process
sweeps is a running worker killed under someone else.

Three kinds of daemon launch sandbox containers, and each claims its own:

| Launcher                                  | Owner label                     |
|-------------------------------------------|---------------------------------|
| `quicbaas fleet serve`                    | its `--work-dir`                |
| the embedded fleet node inside `quicbaasd`     | its data directory              |
| `quicbaasd`'s own orchestration backends  | `orchestrator:<data_dir>`       |

The owner of `quicbaasd`'s own backends differs from the embedded
agent's because the two hold different sessions. A reaper that asked one of them
about the other's sessions would reap live workers.

**The running reaper** runs every 5 minutes (`DefaultContainerReapInterval`) in
all three daemons. It lists the containers carrying the daemon's owner label and
removes a container only when both of these are true:

- none of the daemon's backends holds a live session with the container's
  `quicbaas.session` ID, and
- the container is older than the 15-minute grace period
  (`DefaultContainerReapGrace`).

A container whose session is held is never touched. The grace period protects an
in-flight spawn: its container exists before the handshake that registers the
session. A container whose creation time cannot be read is kept. So is a
container that carries no session ID and is younger than the grace period; one
that is older is reaped. One removal that fails does not stop the pass.

Every removal is audited as a `WARN` log line that names the container, its
session, job and tenant, its age and the reason. The pass returns the same
record as `ContainerSweep.Removals`.

### The shared Go cache

Go's module and build caches are safe for concurrent use, so every container a
daemon launches mounts one host-side copy instead of filling its own writable
layer:

```
<go_cache_dir>/<tenant>/mod    ->  /var/cache/quicbaas/go/mod    (GOMODCACHE)
<go_cache_dir>/<tenant>/build  ->  /var/cache/quicbaas/go/build  (GOCACHE)
```

| Daemon                 | Setting                              | Default                |
|------------------------|--------------------------------------|------------------------|
| `quicbaas fleet serve` | `--go-cache-dir` / `go_cache_dir`    | `<work_dir>/cache/go`  |
| `quicbaasd`            | `orchestration.sandbox.go_cache_dir` | `<data_dir>/cache/go`  |

**The cache is keyed by tenant.** A worker has full control of its container,
and the toolchain trusts both caches once they are written. An extracted module
is not re-checked against `go.sum` on each build, and a build-cache entry is
reused by its action ID alone. A cache shared across tenants would let one
tenant's worker plant code that another tenant's build then compiles and runs.
Workers within one tenant already share that tenant's forge identity and
credentials, so sharing a cache between them gives a worker nothing it could not
already do.

**The mount policy admits no request mount of the cache.** The daemon mounts the
cache itself after the request's mounts were authorized, as it does with the
credential directory. The daemon refuses to start if the cache root is inside,
or contains, the projects root or any allowed mount root. So no spawn can name a
cache directory, its own tenant's or another's, as an extra mount.

The build cache trims entries unused for five days on its own. The module cache
grows only with the distinct module versions a tenant's builds fetch. To reset
a tenant's cache, stop the daemon and remove its `<go_cache_dir>/<tenant>`.

### Verifying a deployment

```bash
# The daemon's own view: every session it spawned.
quicbaas orchestrator sessions

# The host's view: a required-mode daemon must have NO agent processes as children.
ps --ppid "$(pgrep -f 'quicbaas fleet serve')" -o pid,comm --no-headers

# And a container per live session.
docker ps --filter label=quicbaas.agent

# Nothing this daemon owns should outlive a finished or refused attempt.
docker ps -a --filter "label=quicbaas.owner=$WORK_DIR"

# The writable layer holds no Go cache: a few hundred MB, not 10 GB.
docker ps --size --filter label=quicbaas.agent
```

## Volumes

Persistent block volumes for containers, supplied by
[go-blockstore](https://github.com/jeremyhahn/go-blockstore) over its
`VolumeProvider` surface: create, grow-only resize, attach to a device path,
and promote/demote for replicated volumes. go-blockstore supplies the volumes and adds no NBD code; go-quicbaas
adds no NBD server.

### Declaring volumes

A container declares its volumes in `ContainerSpec.Volumes`, one
`VolumeClaim` each (`pkg/orchestration/volumes.go`):

| Field | Meaning |
|-------|---------|
| `name` | The volume's name. A relaunch finds the volume by name and reattaches it. |
| `size_bytes` | Usable capacity. A smaller existing volume is grown; a larger one is left alone (resize never shrinks). |
| `fs_type` | `ext4` or `xfs`: a filesystem volume, bind-mounted at `target`. Empty: a raw block device. |
| `target` | The absolute path in the container: the mount point (required with `fs_type`) or the device node's path (optional for a raw volume; empty keeps the host path). |
| `readonly` | Mount or pass the device read-only. |
| `replicas` | Passed to the provider; zero means its natural count. |
| `labels` | Passed to the provider as the volume's labels. |

```json
{"volumes": [
  {"name": "pgdata", "size_bytes": 10737418240, "fs_type": "ext4", "target": "/var/lib/postgresql/data"}
]}
```

A service declares its volumes in the `volumes` of its `Service` manifest;
the node's service launcher maps them onto these claims (see
[Service volumes](#service-volumes)).

### Launch

The fleet node agent enables volumes with a `volumes` block in its config
(`pkg/fleet/volumes.go`):

```yaml
volumes:
  provider: local          # or drbd
  settings: {}             # the provider's snake_case settings
  node_id: ""              # default: settings.node_id (drbd: settings.node_name), then the host name; given to the local provider too
  staging_dir: ""          # default: <work_dir>/volumes; the provider name is appended
  lock_dir: ""             # default: /run/lock/quicbaas/volumes; must be the same for every daemon on the host
```

`fleet serve` wraps the node's container runtime in `VolumeRuntime`, the
outermost wrapper. Before a container starts it provisions or grows each
claim, attaches it, mounts filesystem volumes under the staging directory and
rewrites the spec with the resulting bind mounts and devices. The measured
launch digest is taken over that resolved spec. Volumes are released in reverse
order when the container stops, is removed or fails to start, and a failed
attach rolls back the claims already attached. A node without a volume
provider refuses any spec that still carries claims.

The wrapper keeps the wrapped runtime's capabilities (image listing, the
orphan sweep, the reaper, trust tiers): callers find them through
`RuntimeAs`, and the reaper still removes through the wrapper. Its teardown
releases volumes even when the container is already gone (an interactive
container runs with `--rm`) and keeps whatever failed to release for the next
Stop or Remove. A release that fails after the container is gone (removed, by
the agent or by the reaper) moves to the retry list instead, which each reaper
pass and each volume launch retries. A rollback runs on a bounded context of its own, so a
cancelled launch still releases; what it cannot release is retried before the
next launch. After mounting a writable claim on an existing volume, the agent
re-runs Resize at the volume's size, so a filesystem grow left undone while
unmounted (XFS grows only mounted) completes. A volume the provider will not
grow while detached is grown right after Attach, before it is mounted, and a
refused grow rolls the attach back. A `node_id` that differs from
`settings.node_id` is refused at startup.

A volume has one owner on a node. A launch whose claim names a volume another
container holds is refused with `ErrVolumeInUse` before anything is attached.
The owner is recorded under both the container's name and its ID, so the
reaper, which lists full IDs, releases a container launched by name. Ownership
is also written to `.quicbaas-attachments.json` in the staging directory; after
a restart the agent holds those volumes until its startup orphan sweep has
removed the old containers, then releases them. Each attachment is written to
the state file before its Attach and again after it, so a node killed part way
through a launch recovers what it attached; a recovered volume that was never
attached counts as released when Detach reports it not attached. The state file lives in the
staging directory, which is scoped to the daemon's work dir and provider, and
one volume runtime holds it exclusively (a lock on
`.quicbaas-attachments.lock`): a second daemon given the same `staging_dir` is
refused with `ErrVolumeStateLocked` at startup. Each owned volume also holds a
host-wide lock, `<lock_dir>/<provider>-<hash of the provider and the settings
that select its backing storage>/<claim>.lock`, from its reservation until its
release, so two daemons with their own work dirs over the same backing storage
never own one volume at once: a launch whose volume another daemon holds is
refused with `ErrVolumeInUse`, and so is a restart that recovers one. For the
local provider that is the volume group alone, and drbd volumes share one
namespace per host, so daemons whose wipe, preflight, encryption or mount
settings differ still share each volume's lock. Beside each lock, a
`<claim>.owner` marker names the owning daemon's state file until the volume's
release, so ownership outlives the daemon process: when a daemon dies while its
containers keep running, another daemon is still refused the volume with
`ErrVolumeInUse` until the owner restarts and releases its recovered volumes.
An operator clears a marker only after confirming the owner's containers are
gone. The agent refuses a
volume launch whose `quicbaas.owner` label is not its work dir
(`ErrVolumeOwnerLabel`), so every volume container is one the startup sweep
removes before the recovered volumes are released.

#### Service volumes

The node's own service launcher attaches the volumes a service manifest
declares when the application that composes the service plane names a
provider in `ServicePlaneRuntime.Volumes` (a `fleet.VolumeConfig`; there is
no server config key for it). Its staging directory defaults to
`<data dir>/services/volumes`, with the provider name appended; a given
`staging_dir` must be absolute. A node without a provider refuses a service
that declares a volume, and a broken volume configuration fails the start.

- Each claim is named by the service's tenant, name and volume (`qbsvc-` and
  a hash), not by its slot, so a relaunch or redeploy finds the same data and
  two services that both declare `data` never share a volume.
- A failed launch and a halt release the volumes; the data is kept, never
  deleted.
- Service containers run detached and outlive the server. The state file
  names the container that holds each volume, and a restarted server takes
  over the volumes of the services that kept running
  (`VolumeRuntime.AdoptRecovered`): a later halt or relaunch releases them.
- A second slot beside a running one is refused with `ErrVolumeInUse`, and
  the running slot keeps its volume, so a rollout that runs two slots side by
  side cannot roll a service that has a volume.

Service containers carry no `quicbaas.owner` label, since a fleet daemon's
sweep removes containers by it.

Spawn requests are not volume launches: a sandboxed spawn whose
`container_config` asks for a privilege class, a device or a volume is refused,
and the sandbox policy clears the class and devices it is given.

### Raw devices and the broker class

A raw claim reaches the container as a device (`--device`), and only a spec in
the broker privilege class (`privilege_class: broker`) may carry devices. Any
other spec's raw claim is refused with `ErrDevicePassthroughDenied` before
anything is provisioned. The class and its devices are part of the measured
digest.

### Replicated volumes

go-blockstore's HA controller (`NewVolumeHAController`) elects each replicated
volume's primary through a `VolumeCoordinator`:

- `QRDBVolumeCoordinator`, over a raft-mode go-qrdb. Its leases are cross-node
  ownership arbitrated by a quorum, which a replicated pair managed from both
  of its nodes needs.
- `LocalVolumeCoordinator`, in-process. Its arbitration stops at the process
  boundary, so it is safe only where one process manages the volume.

A standalone go-qrdb grants leases too, on every backend but file and objstore,
which refuse the grant with `*transport.CapabilityUnsupportedError`. No quorum
stands behind them: they arbitrate among the clients of that one node. Where
go-qrdb keeps no leases, use the local coordinator.

A launch over the `drbd` provider promotes each of its volumes itself. A drbd
volume attaches as a Secondary, whose device cannot be opened, so the order is
attach, promote, grow, mount, for raw and read-only claims too. On release the
order is unmount, demote, detach, because Detach refuses a Primary.

- The promotion is journaled before `Promote` runs, so a node that stops part
  way demotes the volume when it recovers (a demote of a Secondary is
  harmless).
- A failed demote keeps the volume held, unmounted and still promoted, and the
  reaper retries the demote and detach. A demote that fails while the volume
  reports a role other than primary counts as done.
- Cross-node exclusion for a launch is DRBD's single-primary rule: `Promote`
  fails while the peer is Primary, and the launch rolls back.

The drbd provider's node is `settings.node_name` (default: the host name);
its `node_id` is a DRBD integer id and is passed through unchanged. The fleet
node agent runs no HA controller, so failover belongs to the `services`
rollout.

### The NBD volume store and diskless boot

The boot node (go-trusted-platform) runs on go-quicbaas as a broker-class
service. It declares the root and data volumes of the diskless nodes it serves
as raw claims, receives them as devices and exports them over NBD. A diskless
node boots over the network from the boot node and attaches its root and data
volumes from that NBD export.

go-trusted-platform's NBD export consumes these types through `sdk/go`
(`sdk/go/orchestration`): the claim, attacher, provider, device, coordinator
and HA controller types are aliases of the server's, so the two never drift.
