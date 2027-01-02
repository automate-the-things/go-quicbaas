# Agent Fleet — Architecture

> **Status: NORMATIVE** · Last verified: 2026-12-23
> Design rationale for the fleet: the node daemon, the registry, enrollment,
> heartbeat and recovery, remote deploy, and placement. Conflicts with
> this document are defects.

The **fleet** is the set of hosts that run AI agent sessions on behalf of the
control plane. A **fleet node** is one such host: a `quicbaas fleet serve`
daemon (or the in-process embedded node) registered in the control plane's
fleet registry. The dispatcher places sessions on nodes; it never reaches a
backend that a node does not advertise. The session engine that does the
placing lives in [orchestration](../orchestration/architecture.md); this
folder owns the node side and the registry.

## Components

| Component | Where | Owns |
|---|---|---|
| Fleet registry | `pkg/orchestration/fleet_registry*.go` | Node records, status, last-seen, backends served |
| Enrollment endpoint | `pkg/api/rest/handlers_fleet_enroll.go` | mTLS identity check, OAuth2 client minting, registry publish |
| Node daemon | `pkg/fleet`, `cmd/quicbaas/fleet_serve.go` | Enrollment, heartbeat, the `FleetRuntime` gRPC service, sandboxed spawn |
| Remote deploy | `pkg/fleet/deploy`, `pkg/service/fleet_deploy*.go`, `cmd/quicbaas/fleet_deploy*.go` | Node spec, preflight, SSH install, lifecycle |
| Embedded node | `pkg/server/embedded_fleet_node.go` | The same daemon, in the `quicbaasd` process |
| Worker image refresh | `pkg/sdlc/workerimage` | The image sandboxed sessions run; see [engineering.md](engineering.md#the-worker-image-refresh) |
| Placement | `pkg/orchestration/placement*.go`, `pkg/service/fleet_placement_service.go` | Specs, drift report, consent and actuation ledgers; see [below](#placement-drift-and-actuation) |

### The agent binary

A remote node runs `bin/quicbaas-agent` (`make build-agent`), the default
`fleet deploy --binary`. It is the `quicbaas` CLI built for linux with
`CGO_ENABLED=1`, because the node runs runc `libcontainer` in-process and
libcontainer's `nsenter` init is C. It links statically (`-linkmode external
-extldflags -static`, tags `netgo osusergo` so name and user lookup stay in Go
and never load glibc NSS), so it runs on a host without matching shared
libraries. `make build-agent-fips` is the `GOFIPS140=latest` twin
(`bin/quicbaas-agent-fips`); cgo does not touch the Go FIPS module.
`make check-agent-build` builds both and checks their build info.

`quicbaasd` is never cgo: `build-daemon` and every daemon variant stay
`CGO_ENABLED=0`, and the check fails if that changes.

The registry stores records through the injected KV store, at
`orch/agent/{tenantID}/{nodeID}`. Durability is the store's property: the
server's qrdb-backed store makes the registry durable, replicated and
encrypted at rest, and a memory store gives tests and the embedded case the
identical code. The tenant is the first variable key segment, so a point read
is confined to the caller's tenant and a list is a prefix scan of that
tenant's subtree — no key shape lets one tenant address another's node.

## Data flow

```
operator ── fleet deploy ──► SSH/SFTP ──► node host
                │                          │ installs agent.crt/.key, server-ca.crt, agent.yaml
                │                          ▼
                │                   quicbaas fleet serve
                │                          │ 1. POST /api/v1/fleet/enroll   (mTLS client cert)
                │                          │ 2. POST /oauth2/token          (client_credentials)
                │                          │ 3. POST /api/v1/fleet/{id}/heartbeat   (every 30s)
                │                          │ 4. gRPC OrchestratorService.PushEvents ──► event_ingest_addr
                ▼                          ▲
        control plane ── dispatcher ── gRPC FleetRuntime (Spawn/Prompt/Status/Close/Infer…)
```

Three connections, deliberately separate:

- **Enrollment and heartbeat** are REST, authenticated by the node's
  certificate (enrollment) and the OAuth2 token it earns (heartbeat).
- **Events** go over gRPC `PushEvents` to the `event_ingest_addr` the
  enrollment response advertises. The REST listener advertises only `http/1.1`
  in ALPN, so it cannot carry the gRPC stream. The ingest address is carried
  in the response, not guessed.
- **Work** flows the other way: the control plane dials the node's
  `FleetRuntime` service on its bind address. The node's local Ollama or ACP
  backends are never exposed; operators talk only to the control plane.

## Identity

A node's identity is its certificate, and nothing else bootstraps it. The
deploy generates a key pair on the operator's host, has the server CA sign
the CSR (the CA never sees the private key), and so obtains an X.509
certificate with `OU=<tenant>`, `CN=agent-<hostname>`, a tenant-scoped SPIFFE
SAN and the `ClientAuth` and `ServerAuth` EKUs (365-day default validity): the
node presents it when it enrols and when the control plane dials its node
link. The control plane's in-server issuer signs it under the fleet-node
profile. The deploy checks the issued certificate before it installs
anything, and refuses one missing `ClientAuth`, `ServerAuth` or the node
identity (`CN=agent-<hostname>`) with `FleetNodeCertCheckError`. The
enrollment handler:

1. requires the `ClientAuth` and `ServerAuth` EKUs, the node identity as a
   name the certificate verifies for, and a tenant in the `OU` (401
   `invalid_client` otherwise);
2. takes the tenant from the certificate `OU` and refuses a body `tenant_id`
   that disagrees (403 `tenant_mismatch`), and refuses a certificate whose
   tenant-scoped SPIFFE SAN is missing or names another tenant (403
   `tenant_mismatch`);
3. registers an agent application for tenant + CN with the fleet runtime
   grant, plus a `self_signed_tls_client_auth` client pinned to the
   certificate, and grants the same authority to the certificate's identity;
4. publishes the node into the registry so the dispatcher can use it at once.
   The registry refuses a node whose certificate names the control plane or
   a name another registered node of the tenant holds (409
   `agent_name_conflict`, `orchestration.ErrFleetNodeNameTaken`), since the
   node link verifies a dialed node by name; the same node enrolling again
   keeps its own names.

A node whose certificate lacks `ServerAuth` is refused on the node link too.
Deploy it again with `quicbaas fleet deploy`.

Step 3 grants twice because a node holds two credentials for one identity.
go-qrdb's authenticator chain is first-success-wins with mTLS first, so a
request carrying the client certificate is authenticated as the certificate's
subject and the bearer token is never consulted; with the application grant
alone every control-plane call would be refused 403. The certificate
identity (`iam.IdentityStore.EnrollFleetNodeCertIdentity`) is a machine user —
CN as username, `AuthMethods: ["mtls"]`, no email login — holding a
tenant-scoped `agent-runtime` role and bound to the certificate's SPKI
thumbprint. The token's scopes are the grant on the application record
(`iam.FleetRuntimeGrant`); the daemon sends no `scope` parameter, so a grant
change reaches it on its next token refresh. A registration that cannot confer
the grant fails (500), and re-registration never re-enables an identity an
administrator disabled. The registry record is written under the record's own
tenant (`orchestration.fleetTenantContext`), because the public enroll route's
context names none.

A spawned session is not the node. It is enrolled as its own principal
(`EnrollAgentSessionIdentity`) with the narrower `agent-session` role
(`iam.AgentSessionGrant`), revoked when the session closes; see
[MCP preconfiguration](../orchestration/engineering.md#mcp-preconfiguration-for-spawned-agents).

Registration is **idempotent** on tenant + CN: a daemon that enrolls again
gets the same `client_id` and `mtls_client_id` with a rotated secret, so a
restart or a retry never leaves an orphan OAuth2 client.

## Liveness, heartbeat and recovery

A node heartbeats every 30 seconds (`--heartbeat-interval`). The heartbeat
body also carries what the node serves and its device telemetry. The registry
records the last-seen time; the control plane treats a node silent for longer
than `orchestration.heartbeat_timeout` (default 90s) as gone for session
reconciliation.

Recovery is layered so that each failure heals at the lowest layer that can:

1. **Server-side recovery.** A heartbeat for an unknown node carrying a valid
   mTLS peer certificate from a CA the control plane trusts is itself an
   authentication. The certificate's tenant and CN map deterministically to
   the node's canonical ID, so the server re-publishes the node into the
   registry from the certificate and accepts the heartbeat. The node never
   sees a 404, and it avoids a re-enrollment herd that would invalidate
   in-flight tokens.
2. **Client-side re-enrollment.** When the server cannot recover and answers
   404, answers 403 (a missing grant), or answers 401 again after a token
   refresh (a certificate bound to no account), the daemon clears its
   cached credentials, enrolls again, and retries the heartbeat once. After
   three consecutive re-enrollment failures it exits with
   `ReregisterFailedError` so the supervisor restarts it.
3. **Enrollment retry.** A daemon whose control plane is not answering waits,
   with capped exponential backoff, rather than exiting.

## Container runtime

`internal/containerruntime` is the stack's one container runtime: the
`PodmanManager` lifecycle model, attestor hooks, exec, attach and pty, and
per-container metrics, with their tests. It is internal to this module and is
not a public API: no exported package, SDK, CLI flag or configuration value
exposes it. Its place in the design is in
[trusted service plane: container runtime](../service-plane/architecture.md#container-runtime).

- **It runs only in the fleet node agent**, the `quicbaas fleet serve`
  daemon, never in `quicbaasd`. `quicbaasd` stays `CGO_ENABLED=0`, and
  `TestDaemonNeverLinksContainerRuntime` fails if the daemon links the
  package.
- **The agent registers it but runs no job through it.**
  `containerruntime.JobRuntime` serves
  `orchestration.ContainerRuntime` in-process. The agent's `main` registers
  it through `internal/inprocessruntime`; `pkg/fleet` never imports the
  runtime, because `quicbaasd` links `pkg/fleet`. No
  `--container-runtime` value selects it. `auto` probes Docker, then Podman,
  through `ExecContainerRuntime`, because the in-process runtime attaches no
  container network. The in-process runtime applies the
  default seccomp profile and the configured AppArmor profile to every
  unprivileged container. Its state lives under
  `<work-dir>/containers`, and the work-dir lock keeps a second agent off
  that directory.
- **A unit can run as a container.** `containerruntime.UnitRunner` starts a
  container unit for the unit supervisor (`pkg/fleet/unit`); the agent does
  not build one yet. A unit is refused, never run with less, when the node
  cannot enforce what it asks for:
  - Its image is pinned by digest, its root is read-only, every capability is
    dropped, and its processes and CPU are bounded (`ErrUnitUnconfined`).
  - Its network is `none`, or `host` for a broker. Any other network and any
    published port is refused (`ErrNetworkUnsupported`).
  - Only a broker has host devices (`ErrDevicePassthroughDenied`). It gets the
    node and one device cgroup rule of each device it names. A path that is a
    symbolic link or no device node is refused.
  - A volume it claims is attached before its container is created and released
    after the container is removed. When the removal fails the volume stays
    attached. A runner with no volumes seam refuses the unit
    (`ErrVolumeUnsupported`).
  - When processes run in the cgroup its container needs, the runner looks for
    the unit's container that an earlier agent left. A dead one is removed and
    the launch tried once more. A live one fails the launch and is not killed.
- **FIPS is unaffected.** `TestFIPSModuleUnaffectedByTheRuntime` re-executes
  a cgo binary that links the runtime with `GODEBUG=fips140=on` and checks
  that the Go-native module is enabled.
- **Everything runs in-process.** runc `libcontainer` creates, starts,
  signals and destroys containers; `go.podman.io/image/v5` pulls images,
  honouring the signature policy and digest pins; `go.podman.io/storage`
  unpacks root filesystems under the runtime's storage root. There are no
  external runtime binaries and no sockets, and a test fails if a non-test
  file in the package imports `os/exec`.
- **It needs linux and cgo.** On any other build `NewRuntime` returns
  `ErrRuntimeRequiresLinuxCgo`. The agent builds also pass the tags
  `containers_image_openpgp exclude_graphdriver_btrfs` (`CONTAINER_LIB_TAGS`
  in the Makefile).
- **An exec is always killable.** Each exec runs in its own cgroup v2
  sub-cgroup, so cancelling it kills every process it started, even after its
  leader exits. A host without the unified hierarchy or cgroup.kill (Linux
  before 5.14) refuses exec with `ErrExecNotKillable`.
- **The agent is its own container init.** libcontainer re-executes the
  agent as `quicbaas init` with `_LIBCONTAINER_INITPIPE` set, and the agent's
  `main` calls `containerruntime.RunContainerInit` before anything else. The
  pipe variable keeps the CLI's own `init` subcommand reachable.

## Design decisions and rejected alternatives

**Certificate enrollment, not a bootstrap token.** A pre-shared token must be
generated, transported, stored on the node and revoked; each step is a
secret in a place it should not be. The deploy creates the node's key on the
machine that runs the CLI, sends a signing request to the server's CA, and
ships the identity over the SSH session that installs the node. There is no
shared-secret bootstrap at any stage.

**No attempt budget on enrollment.** A daemon that gave up after N attempts
would be restarted by systemd straight back into the same wait with the
backoff reset. Instead, failures are triaged: transient ones (connection
refused, unreachable, DNS, timeout, 502/503/504) retry forever; everything
else — 4xx, `invalid_client`, an untrusted server certificate, unusable key
material, bad configuration, and anything unrecognised — exits at once. A
silent retry on a misconfiguration would hide it. The packaged unit then
escalates its restart delay and lands in `failed` after five starts in five
minutes, which monitoring sees.

**The deploy confirms online by dialing the node, not by trusting the
registry.** A registration keeps the status of its last heartbeat after the
process behind it is gone, so a node that died when the deploy's SSH session
closed can still read `running`. The deploy therefore waits for the registry
*and* for the node's runtime port to accept a connection, after the SSH
session is closed. That is why a non-zero `--wait-online` needs a fixed
numeric bind port the deploy can dial back.

**`stop`, `start` and `undeploy` take the node out of the registry.** A node
that is not running must never read `running`, so each lifecycle verb removes
the registration as part of the operation. `stop` and `undeploy` do it
*after* the process has stopped, because the other order would let a final
heartbeat re-register the node, and they refuse to run without a connection
to the control plane rather than leave a ghost record.

**Heartbeat age is not evidence at startup.** When the control plane
restarts, every registration it can read predates the restart, so every live
peer looks silent. Concluding "gone" from that would close the sessions of
workers that are still running. Absence of a registration is evidence;
staleness is not, and the maintenance sweep asks the stronger question once
the node has been up long enough for a live daemon to have spoken. An
unreadable registry means nothing is gone.

**A durable, tenant-keyed registry, not an in-memory map.** Records survive
a control-plane restart, so recovery has something to recover.

**Sandbox network defaults to `bridge`, never `host`.** An agent needs
outbound HTTPS to its provider but has no reason to reach services on the
daemon host's loopback. A spawn request has no network field, so no tenant
or workflow can move a session into the host namespace; `host` is an
operator decision recorded in configuration and logged at WARN.

**Mounts are deny-by-default, and the daemon checks again.** The `Spawn` RPC
takes `work_dir` off the wire and bind-mounts it read-write as the daemon's
uid; an unchecked `/` would be the host's root filesystem. The control plane
authorizes the same fields, but a spawn whose control-plane-resolved mode is
not `required` skips that check while the daemon's own policy may still
containerize it, and the daemon's filesystem layout is its own.

**Spec is declarative and refuses silently-wrong input.** The node spec's
`node:` section is the daemon's one config schema; the deploy fills the fields
it owns and refuses the spec if `node:` sets any of them, if capacity is
undeclared, or if the rendered config would not pass the daemon's own
validation. Nothing is installed from a config the daemon would refuse at
start-up.

**Embedded node is the same daemon over bufconn.** A host that runs both the
control plane and Ollama gets zero-hop dispatch without a second process; it
registers through the same registry rather than a parallel path.

**One runtime per work dir, enforced by a lock.** The work dir is the owner
label a runtime stamps on its sandbox containers and sweeps by at startup, so
two runtimes on one dir would reap each other's containers. `quicbaas fleet
serve` (`--work-dir`) and the embedded node (`embedded_fleet_node.data_dir`,
when set) each take an exclusive, non-blocking `flock` on
`<work dir>/runtime.lock` before building anything, record their PID in it,
and hold it until shutdown. The kernel drops the lock when the process exits,
so a crash leaves nothing stale. The second runtime refuses to start with
`agent: work dir is locked by another runtime: <dir> (held by pid <n>)`; give
it a work dir of its own. Platforms without `flock` start unlocked and log a
warning.

## Naming

The node daemon and its registry are the **fleet**; a registered host is a
**fleet node**. "Agent" names only the AI agents that run on nodes, and
"nodes" alone stays the Raft cluster's word. Permission names keep the
`orchestrator:agent_*` spelling (go-qrdb's vocabulary, stamped on every
enrolled node's OAuth2 application), as do the persisted `agent_id`,
`agent_roles` and `workspace_agent_id` fields. Host-installed names
(`quicbaas-agent.service`, `/var/lib/quicbaas-agent`, `agent.crt`,
`agent.key`, `agent.yaml`) keep the word "agent" so an installed node keeps
its state across an upgrade.

## Placement, drift and actuation

Placement says **where a role's work may run**, reports where it runs, and
moves it back when the two disagree. It has three layers, each usable without
the next: a declarative **spec**, a read-only **drift report**, and an
**actuator** that moves fungible work on its own and everything else only on a
person's word. The code is `pkg/orchestration/placement*.go`; the verbs are in
[api.md](api.md#placement-specs) and [cli.md](cli.md#fleet-placement).

Specs, the drift report, consent requests and the actuation ledger are served
on every transport. The scheduler leader runs the actuator and moves review
work ([The sweep](#the-sweep-and-the-move)). Agent sessions are not moved
([Credential custody](#credential-custody)).

### Desired-state model

A `PlacementSpec` places a role onto **hosts**:

| Field | Meaning |
|---|---|
| `tenant_id`, `name` | Identify the spec |
| `role` | The class of work it places: `agent`, `ci`, `review`, … |
| `host_count` | How many admissible hosts carry the role |
| `hosts` | The named hosts that carry the role |
| `required_capabilities` | All must be present on a host. A hard match, never a score |
| `profile` | A `FleetJobProfile` for the role. Admission sizes a move by it |
| `actuate` | False: report drift only. True: the actuator may move work |
| `generation` | Orders edits. A put that read generation N writes N+1 by compare-and-swap, so of two racing edits one is refused. A withdraw leaves a tombstone, so a recreated spec continues the name's generations and never matches an old client's edit or an old grant |

Validation refuses a spec with both `host_count` and `hosts`, with a negative
count, with none of `host_count`, `hosts` and `required_capabilities`, with an
empty or repeated entry, or with a host that names a port.

**A spec is desired state; the fleet registry is observed state.** The
registry holds one record per enrolled daemon, and several records can sit on
one machine. Placement therefore reads it through an inventory adapter
(`FleetInventory`) that groups records by host: the host component of
`FleetNode.Host` (`PlacementHostIdentity`). Session locations
(`HostAffinity`) map through the same rule. A machine enrolled once under an
IP address and once under a DNS name counts as two hosts, because the registry
holds no verified machine identity to join them.

**Host affinity is per request; a spec is the standing rule.**
`WithHostAffinity` and `WithHostAffinityStrict` carry a hint for one request.
A move re-spawns the session with strict affinity to the destination.

**Capacity admission is separate.** `FleetAdmission.Admit` decides whether one
host has room now; a spec says which hosts are permitted. The drift report
lists every permitted destination, and the actuator asks admission about the
destination immediately before it orders a move.

### Roles, counts and profiles

A spec names its target with `host_count` or with `hosts`, never both. Raising
`host_count` when a host joins is the whole operator action. The destinations
of a finding are ordered by host name.

Admission divides a destination's measured room by the spec's `profile`. A
spec without one uses the fleet's profile, which starts as
`DefaultFleetJobProfile` (1 core and 2 GiB) and is recalibrated from measured
nodes ([Admission](user.md#admission)). A spec's own profile is not
recalibrated.

### Credential custody

An agent host needs AI-account credentials of its own with strict refresh
rotation: one refresh lineage per host, started by a human login. A host that
cannot hold the credential cannot carry the `agent` role, however much room it
has. go-xkms is the owner of that custody: its row `oidc-credentials` holds the
login and alone refreshes it, and its row `oidc-credential-release` (planned)
gives the access token to the one host. go-quicbaas keeps no credential store
of its own for it ([Boundaries](../SPEC.md#boundaries)). What a go-quicbaas unit
may read of a tenant's credentials is stated by row `system-units`.

Agent placement stays report-only until per-host custody exists. A spec for
the `agent` role is accepted and its drift is reported, but no agent session
is moved, even when a person grants the move.

### Drift report

The report compares three inputs:

1. the spec;
2. the inventory: registry records grouped by host, with the **union** of their
   capabilities, which answers "can anything on this host do X";
3. the live work of the role: session records (tenant, session id, host).

The session record keeps the role its session was spawned with. The server
classifies a remote reviewer session as `review` work, any other remote session
as `agent` work, and a local one as no role. A record written before sessions
kept their role reads as `agent`. A report for a role the session store does
not record (`ci`) is refused with `PlacementRoleUnobservedError`, a failed
precondition.

| Finding | Meaning |
|---|---|
| `host_not_admitted` | Work runs on a host the spec does not name |
| `capability_missing` | Work runs on a host without a required capability |
| `host_unregistered` | Work runs on a host the registry does not list |
| `spec_host_absent` | A host the spec names is not registered |
| `no_admissible_host` | No host satisfies the spec |
| `host_count_short` | Fewer admissible hosts than `host_count` |
| `host_count_exceeded` | The work runs on more hosts than `host_count` |
| `host_count_underfilled` | Enough admissible hosts, but the work runs on fewer than `host_count` |
| `role_unclassified` | The role is not in the [class table](#actuation) |

Each finding carries a remedy (`relocate` with its admissible destinations,
`no_candidate` or `operator_decision`). The report carries the spec's
disposition.

**The report is exhaustive by construction.** An operator trusts it instead of
looking, and a silent omission reads as "no drift". Every `PlacementSpec` field
is classified as a constraint or as deliberately not one. An unclassified,
unknown or doubly classified field fails construction
(`PlacementFieldUnclassifiedError`, `PlacementFieldUnknownError`,
`PlacementFieldAmbiguousError`).

**The report refuses to answer rather than answer wrongly:**

- Two inventory entries that describe one host are refused
  (`PlacementInventoryAmbiguousError`): either choice between them would credit
  the host with the wrong capabilities.
- Work with no tenant, no id or no recorded host, or an id seen twice, is
  refused (`PlacementWorkUnnameableError`, naming the work and the field),
  because a finding about it could move the wrong work. The report reads the
  tenant's records as stored, so a record whose body names another tenant is
  refused, not skipped.
- An edit written against a stale generation is refused
  (`PlacementSpecStaleError`), not merged.

### Actuation

The actuator consumes a drift report and never derives its own. Each spec
resolves to one disposition: `forbidden` (`actuate` is false), `automatic`,
`needs_consent` or `unclassified` (refused). One table of classes decides it:

| Class | Disposition | Why |
|---|---|---|
| `ci`, `review` | `automatic` | Fully described by their inputs. Losing one costs a re-run |
| `agent` | `needs_consent` | Holds a forge token, a signing key, a session and in-flight work. Moving it moves custody |

**Automatic moves are admission-checked.** The actuator tries only the
finding's first destination. It checks it through the `PlacementAdmission`
port, which `FleetPlacementAdmission` serves: a host is admitted when one of
the tenant's registered nodes on it passes `FleetAdmission` at the host's live
load. It then orders the move through the `Relocator` port. A refused
destination is recorded as `admission_refused` and no other is tried.

**Every other move needs consent for that move.** The actuator raises a
`PlacementConsentRequest` and stops. The request's id is a hash of the tenant,
spec name, spec generation, class, work id and source host. Two replicas
therefore raise the same request without coordinating, and an edit of the spec
voids outstanding grants. A later sweep reads an existing answer and never
overwrites it. A stored request is `pending`, `granted` or `refused`; one that
does not match its own id reads as `incoherent`. An unreadable ledger fails the
actuation; it never defaults to permission. `ConsentAnswer.By` is the
authenticated subject, never a field of the request body.

**The decider writes the record.** The actuator writes an `ActuationRecord`
for every move it orders, failures included; the `Relocator` only moves. The
outcomes are `relocated`, `failed` and `admission_refused`. The record id
includes the outcome, so a move that failed and then succeeded leaves two
records, while repeats of one result collapse.

### The sweep and the move

**The scheduler leader runs the sweep** (`PlacementSweep.SweepTenant`,
`pkg/server/fleet_placement_sweep.go`) over every tenant, by default every 30
seconds. A single node leads itself; a clustered node that cannot read who
leads does not sweep. The sweep reports drift for each of a tenant's specs and
actuates only those declared with `actuate`; the others are recorded as
`report_only`. It skips a role it cannot observe. An error in one spec or one
tenant does not stop the rest.

**A move is an order that the session's own job carries out**
(`OrderRelocator`, `RelocationStore`), because the job holds the session's id
and is the only one that knows when it is between turns:

1. The sweep stores the order in the tenant's KV store and waits.
2. The review job takes it before its first prompt, when the session holds no
   work. It closes the session and spawns it again with strict affinity to the
   destination.
3. If the destination refuses, the job spawns the session on its origin again
   and settles the order as failed.
4. The sweep reads the outcome, and the actuator records it.

An order that no job takes within 30 seconds is withdrawn and recorded as
`failed`; a later sweep orders it again while the drift lasts. An order is
either taken or withdrawn, never both. A review that is past its first prompt,
or that names the host it must run on, is not moved.

Limits:

- A review can be moved only while its checkout is made: after its spawn is
  recorded and before its first prompt. A sweep that comes later orders the move
  too late, and it is recorded as `failed`. A spec does not steer where a new
  review is spawned.
- The live load that admission reads counts the sessions of the leader's own
  process, not those of other control-plane nodes.
- If the leader stops between a move and its record, the move has no record.
- Moves within one tenant run one after another.

### Interfaces

Transports call `service.FleetPlacementService`
(`pkg/service/fleet_placement_service.go`). A server with no placement store
bound answers `ErrFleetPlacementUnbound`. The ports of the core are
`PlacementInventory`, `PlacementAdmission` and `Relocator`.

Authorization is go-qrdb's. The permissions are contributed through
`pkg/permission`:

| Permission | Verbs | Built-in roles |
|---|---|---|
| `placement:read` | get, list, drift, list consents, list actuations | admin, operator |
| `placement:manage` | declare, withdraw | admin |
| `placement:consent` | answer a consent request | admin |

The tests run with `make test-fleet-placement` and
`make integration-test-placement`.

### Planned placement work

None of this is in the code:

- a recorded `ci` role, without which `ci` drift is not observed;
- moving a review after its first prompt;
- per-host credential custody, after which a granted `agent` move is carried
  out.

### Attested capabilities

Planned, not in the code. A required capability will be able to name an
attested attribute of the host: its platform class, processor generation or
TCB level, written from the host's appraised evidence by go-xkms's Verifier. A
capability a host states about itself at registration must never satisfy an
attested requirement, and a host whose result is no longer affirming must stop
matching it.

### Open questions

1. Which session records a `ci` run?
2. Is a spec per tenant with hosts shared across tenants, or system-scoped?
   This decides whether the inventory reads one tenant or all of them.

## See also

[engineering.md](engineering.md) · [cli.md](cli.md) · [api.md](api.md) ·
[user.md](user.md) · [sandbox](../orchestration/sandbox.md) ·
[scheduler](../scheduler/architecture.md)
