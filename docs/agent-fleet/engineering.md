# Agent Fleet — Engineering

> **Status: NORMATIVE** · Last verified: 2026-12-23
> The implementation contract for the fleet registry, enrollment, heartbeat,
> the node daemon, its sandbox and the worker image. Rationale is in
> [architecture.md](architecture.md). Conflicts with this document are defects.

## Registry

`fleetRegistry` (`pkg/orchestration/fleet_registry.go`) is the one
implementation, over an injected `interfaces.KVStore`. The server wires the
qrdb-backed store (durable, replicated, encrypted); `NewInMemoryFleetRegistry`
binds the same code to a memory store for tests.

- Keys are `orch/agent/{tenantID}/{nodeID}`; list is a tenant-scoped prefix
  scan.
- Registration is a guarded create decided by the store, not by a mutex. A
  keyed mutex serialises read-modify-write on one record.
- `FleetNodeStatus`: `registered`, `running`, `idle`, `offline`, `error`,
  `disabled`.
- The canonical node ID is `iam.FleetNodeAppName(tenant, CN)` =
  `agent-<tenant>-<sanitised CN>`; the deploy computes the same value to poll
  for its own node.

### Heartbeat timeout and session reconciliation

`orchestration.heartbeat_timeout` (env
`QUICBAAS_ORCHESTRATION_HEARTBEAT_TIMEOUT`, default 90s) is wired through
`SetFleetHeartbeatTimeout`; `DefaultFleetNodeStaleAfter` equals it.

`pkg/orchestration/session_reconcile.go` (`sessionHostAbsent`) treats a
session's pinned host as gone only on positive evidence:

| Moment | Evidence that the host is gone |
|---|---|
| Startup | No registration for the pinned daemon. Heartbeat age proves nothing: every record predates the restart. |
| Maintenance sweep | Silence past the timeout. |
| Either | An unreadable registry means nothing is gone (fail closed). |

The resolver is asked about the pinned daemon strictly, not about the
backend.

### Disable and enable

`FleetAdminService.DisableFleetNode` marks the node `disabled` and revokes its
OAuth2 client and mTLS certificate pin through the IAM layer, returning
`FleetNodeAlreadyDisabledError` if it already is. `EnableFleetNode` returns
`FleetNodeNotDisabledError` if it is not. Surfaces: REST, QUIC, MCP and
embedded.

## Enrollment

`HandleFleetEnroll` (`pkg/api/rest/handlers_fleet_enroll.go`), a public-group
route authenticated by mTLS. In order:

1. Check the certificate: the ClientAuth and ServerAuth EKUs, and its own CN
   as a verified name.
2. Read the body (at most 64 KiB) and compare its `tenant_id` with the
   subject `OU` and with the tenant-scoped SPIFFE SAN.
3. Check that the control plane can dial the node's address
   (`fleetNodeDialAddress`).
4. Reserve the certificate's names in the tenant.
5. Claim the enrollment of this node, for at most 60s, and read the
   credentials it holds now. A claim held by another enrollment answers 503
   `temporarily_unavailable`.
6. `RegisterAgentAppRecorded`: idempotent per tenant + CN. The `client_id` is stable
   and the secret rotates.
7. `enrollFleetNodeCertIdentity` and `registerMTLSApp`, which pins the
   `self_signed_tls_client_auth` client and yields `mtls_client_id`. A failure
   of the certificate identity is fatal.
8. Publish to the registry through `iam.FleetRegistrar.RegisterFleetNode`
   with `NodeType "agent-runtime"` and `Kind "daemon"`; metadata carries
   `oauth2_client_id` and `mtls_client_id`. A refusal about *who* is
   registering (`fleetRegistrarRefusal`) answers 403 or 409. Any other fault
   answers 503 `temporarily_unavailable`, so the node enrolls again: the record
   binds the certificate key that dispatch pins.

A failed enrollment restores the node's prior credentials and releases the
names it reserved.

The response advertises `event_ingest_addr` (`dialableEventIngestAddr`), the
gRPC ingest address — never the REST port. Scopes are
`DefaultFleetRuntimeScopes` (`agent:runtime:spawn|prompt|status`) plus the
rest of `iam.FleetRuntimeGrant()`; the role is `orchestration.FleetRuntimeRole`.

The daemon persists its credentials (including `event_ingest_addr`) as one
record of the DAO-backed store under `<work-dir>/credentials/` (directory 0700,
file 0600; `pkg/fleet/credentials_store.go`) and on later starts goes straight
to `/oauth2/token`. Delete the directory to force re-enrollment (CA rotation, tenant change,
compromise recovery).

### Enrollment retry (`pkg/fleet/enroll_retry.go`)

| Class | Examples | Behaviour |
|---|---|---|
| transient | connection refused, network/host unreachable, DNS, timeout, HTTP 502/503/504 | Retry forever; capped exponential backoff with jitter (`--enroll-retry-base` 1s, `--enroll-retry-max` 1m); one INFO line per wait |
| terminal | 4xx, `invalid_client`, untrusted server certificate, missing or unreadable key material, unusable credentials file, invalid configuration, anything unrecognised | Exit 1 at once, naming the class |

There is no attempt budget. The packaged unit sets `Restart=on-failure`,
`RestartSec=5s`, `RestartSteps=5`, `RestartMaxDelaySec=120s`, and in `[Unit]`
`StartLimitIntervalSec=300` with `StartLimitBurst=5`, so a terminal failure
ends in `failed`.

## Heartbeat and recovery (`pkg/fleet/heartbeat.go`)

`HTTPHeartbeatSender` posts to `/api/v1/fleet/{agent_id}/heartbeat?tenant_id=`
every `--heartbeat-interval` (30s).

| Response | Daemon action |
|---|---|
| 2xx | done |
| 5xx or network error | log a warning; the next heartbeat tick sends again |
| 401 | invalidate the token source, retry once with a fresh JWT; a second 401 is handled as 404 or 403 |
| 404, 403, or 401 after refresh | `Reregisterer`: clear credentials, enroll at `/api/v1/fleet/enroll`, persist, invalidate the token, retry once |
| other 4xx | the same as a 5xx: log a warning; the next tick sends again |

Three consecutive `Reregisterer` failures (`maxConsecutiveReregisterFailures`)
surface `ReregisterFailedError` (`ErrNodeReRegisterFailed`) and the process
exits so systemd restarts the unit.

Server side, `HandleFleetNodeHeartbeat` calls `tryRecoverFleetHeartbeat`
(`server_fleet_heartbeat_recover.go`) when the node is not found: a valid
peer certificate from a trusted CA is re-published into the registry and the
heartbeat accepted.

The body is optional and capped at 64 KiB. Telemetry comes from
`devicetelemetry.go` and `gpu.go`: NVIDIA GPU (nvidia-smi), Intel NPU
(intel_vpu sysfs) and RAPL CPU package power, used for measured energy and
cost ([accounts](../accounts/architecture.md#measured-energy-from-fleet-telemetry)).

A daemon with a unit supervisor adds `units` and `units_total`
([fields and limits](api.md#heartbeat)). `boundedUnits` keeps the array at
`maxUnitsBytes` (24 KiB), so the units' texts alone cannot fill the body's cap
and cost the node its heartbeat. The control plane does not store or show the
report yet. The gRPC `HeartbeatBeat` has the same fields, which no sender fills.

## Unit verbs (`pkg/fleet/spawn_server_units.go`)

`StartUnit`, `StopUnit`, `RestartUnit` and `ListUnits` on the daemon's gRPC
service act on the daemon's `UnitSupervisor`
([requests and status codes](api.md#unit-verbs)). `quicbaas fleet serve` passes
none yet, so it supervises no units.

- **`pkg/fleet/unitreport`** holds the report of a unit and the two error
  classes a verb maps to a status, `ErrUnknownUnit` and `ErrRefused`. It is
  separate from `pkg/fleet/unit`, the supervisor, because that package uses
  Linux system calls: `unitreport` imports only the standard library, so
  `pkg/fleet` can name a report on every platform it builds for.
- **An acting verb outlives its caller.** It does not end when the caller hangs
  up, so no unit is left half restarted, and it is audited with the unit's
  name. `unitVerbTimeout` (5 minutes) bounds it.
- **Draining refuses what would bring a unit up.** From the moment the server
  begins to stop, `StartUnit` and `RestartUnit` answer `UNAVAILABLE`. The drain
  check does not apply to `StopUnit` and `ListUnits`.
- **Stopping the server ends the verbs.** `Stop` lets running verbs finish
  until its bound runs out and then cancels them. A `RestartUnit` cancelled
  between its two halves leaves the unit stopped.

## Sandbox

### Policy

`--sandbox-policy` decides how the daemon resolves sandbox modes. How a
resolved mode becomes a container is in
[sandbox](../orchestration/sandbox.md).

| Policy | `DEFAULT` resolves to | `REQUIRED` allowed | `NONE` allowed | Use |
|---|---|---|---|---|
| `required` | container | yes | no (`PERMISSION_DENIED`) | production, regulated tenants |
| `preferred` | container | yes | yes | staging, mixed workloads |
| `opt-in` | raw process | yes | yes | development; discouraged |

A tenant override may force a stricter policy than the daemon's. Precedence:
tenant > daemon > request. Semantics live in
`pkg/orchestration/sandbox_policy.go`.

### Network

`--sandbox-policy` decides whether the agent runs in a container;
`--sandbox-network` decides whether that container gets its own network
namespace.

| `--sandbox-network` | Namespace | Egress | Reaches host `127.0.0.1` services |
|---|---|---|---|
| `bridge` (default) | own | yes, NAT | no |
| `none` | own, loopback only | no | no |
| `<network name>` | own, user-defined | per network | no |
| `host` | the host's | yes | yes, all of them |

A spawn request has no network field. Choosing `host` is an operator decision
and is logged once per backend at WARN. A sandboxed agent whose MCP endpoint
resolves to `127.0.0.1` cannot reach it over `bridge`; give it a routable
`--mcp-endpoint`, as a remote node always has.

### Bind-mount allowlist

`--allowed-mount-root` (repeatable; config `allowed_mount_roots`) decides how
much of the host's filesystem a container may see.

| Setting | Effect on a sandboxed spawn naming a `work_dir` |
|---|---|
| omitted | Only workspaces the daemon provisioned under its `--projects-root`, for the requesting tenant |
| absolute roots | Those, plus sources resolving under a listed root |

The daemon's relayed signing sockets (`--sockets-root`) are admitted too, one
directory below the root, read-only. The shared per-tenant Go cache
(`--go-cache-dir`, default `<work-dir>/cache/go`) is mounted by the daemon
itself and no entry may reach it: the daemon refuses to start when an allowed
root or the projects root contains the cache root or lies inside it.

Enforcement is `orchestration.MountPolicy`, shared with the control plane:

- Sources are resolved with `filepath.EvalSymlinks` and re-tested; a source
  that does not exist is refused.
- Roots match on path-segment boundaries (`/srv/models` does not grant
  `/srv/models-staging`).
- `work_dir` is authorized when the spawn is containerized; `extra_mounts` on
  every path.
- Listed roots are not tenant-scoped; the projects root is.
- Non-absolute entries fail `Validate()` at start-up.

A refusal is gRPC `PERMISSION_DENIED` naming field, tenant and path, which
the control plane re-surfaces as HTTP 403. There is no setting that turns the
check off.

### Container environment

Provider credentials and MCP connection material reach the container through
a `--env-file`: mode 0600 in a 0700 per-launch directory. They are never
`-e KEY=VALUE` arguments, which `/proc/<pid>/cmdline` would publish to local
users. The file is released when the runtime process exits (detached launch)
or when the session closes (ACP session, on its own cleanup slot). Logs show
the argument vector with every environment value `[redacted]`. An entry the env-file
format cannot carry (a newline in a value, `=` or whitespace in a name, a
leading `#`) is rejected at spec validation. Code:
`pkg/orchestration/container_env_file.go`; capabilities and pids limit:
`pkg/orchestration/sandbox_security.go`.

### Container runtime selector

| `--container-runtime` | Behaviour |
|---|---|
| `auto` (default) | Probe Docker, then Podman; no runtime if neither; never the in-process runtime |
| `docker`, `podman` | Bind that engine; no runtime if unusable |
| `none` | No containerized sessions; nothing probed |

The outcome is logged at INFO at start-up. Under `--sandbox-policy required`
a daemon with no runtime refuses to start; under `preferred` or `opt-in` it
starts and serves unsandboxed sessions.

### IAM scopes

| RPC | Scope |
|---|---|
| `Spawn`, `ExecSession`, `RemoveWorkspace`, `SigningRelay`, `StartUnit`, `StopUnit`, `RestartUnit` | `agent:runtime:spawn` |
| `Prompt` | `agent:runtime:prompt` |
| `Infer`, `ListModels` | `agent:runtime:prompt` or `agent:runtime:infer` |
| `Status`, `Close`, `Heartbeat`, `ListUnits` | `agent:runtime:status` |

Enrollment issues the `spawn`, `prompt` and `status` scopes. The daemon also rejects a request for a tenant other
than its own with `PERMISSION_DENIED`.

## Host requirements

- Linux (Ubuntu 22.04+, Debian 12+, Alma/Rocky); `systemd --user` with
  lingering for the unit install, or the nohup launcher.
- Docker or Podman for sandboxed sessions; the daemon user must be able to
  reach the socket.
- Ports: inbound `--bind` (default 9091), outbound to the control plane.
  The daemon dials out; the control plane dials the runtime port.
- Disk: 20 GiB free for worker images and 10 GiB for workspaces are the
  preflight thresholds.
- GPU: an NVIDIA driver plus container toolkit makes Docker pass the GPU to
  containerized Ollama; `nvidia-smi` on the host feeds telemetry.

## Upgrade

Replace the binary and restart. A node that has its enrollment record under
`<work-dir>/credentials/` keeps it and does not enroll again.

A node of an earlier release has `<work-dir>/credentials.json` instead. The
daemon does not read that file: at its first start it finds no record, enrolls
again with its node certificate and stores the new credentials under
`<work-dir>/credentials/`. The enrollment endpoint of the control plane must
be reachable for that start; until it is, the daemon retries and serves no
work. The old file holds a client secret and stays on the node until
`quicbaas fleet undeploy` removes it. Delete it by hand once the node is
online.

1. `quicbaas fleet stop --spec <file>` (stops the daemon, then deregisters
   it), or `systemctl --user stop quicbaas-agent`. On SIGTERM the daemon
   drains for `--shutdown-grace` (30s).
2. `quicbaas fleet deploy --spec <file>` uploads the new binary and starts
   the node; or copy the binary yourself and `quicbaas fleet start --spec <file>`.
3. `quicbaas fleet list` shows the node `running` with a recent heartbeat.

## Security posture

The daemon enforces tenant isolation, the sandbox policy, the mount
allowlist and scope validation. The spawn server takes an optional audit sink
(`GRPCSpawnServerDeps.Audit`); neither `fleet serve` nor the embedded node
sets one, so the node writes no audit record of its RPCs.

The operator owns host hardening, firewall and network security, container
runtime options and image provenance, credential file permissions, resource
quotas, and monitoring.

## Embedded fleet node

`quicbaasd` can run the same daemon in-process (`pkg/server/embedded_fleet_node.go`).

| Flag | Default |
|---|---|
| `--embedded-fleet-node` | off |
| `--embedded-fleet-node-backend` (repeatable) | `ollama` |
| `--embedded-fleet-node-ollama-url` | `http://localhost:11434` (`config.DefaultOllamaBaseURL`) |
| `--embedded-fleet-node-host-affinity` | hostname |
| `--embedded-fleet-node-gpu` | off |
| `--embedded-fleet-node-data-dir` | `<data-dir>/embedded-agent` |
| `--embedded-fleet-node-sandbox-image` | |
| `--embedded-fleet-node-sandbox-policy` | `opt-in` |
| `--embedded-fleet-node-sandbox-network` | `bridge` |
| `--embedded-fleet-node-auto-pull` | off |

Config keys under `server.embedded_fleet_node`: `enabled`, `backends`,
`ollama_url`, `host_affinity`, `gpu_available`, `data_dir`, `sandbox_policy`,
`sandbox_network`, `sandbox_cap_add`, `sandbox_pids_limit`, `sandbox_ulimits`,
`sandbox_image`, `image_map` (config file only), `image_registry` (config and
env only, no flag) and `auto_pull`.

`ollama_url` resolves flag, then environment
(`QUICBAAS_SERVER_EMBEDDED_FLEET_NODE_OLLAMA_URL`), then file, then the
defaults layer. If it resolves empty while the `ollama` backend is enabled, the
fleet node does not start. Its startup error wraps
`*config.UpstreamEndpointMissingError`, which names
`server.embedded_fleet_node.ollama_url`.

- The node ID is `embedded-<hostname>`.
- Transport is gRPC's in-memory bufconn.
- Its certificate is public and may be on a disk; its private key may not.
  Planned ([plan 1680](../plans/1680.md)): the key is a go-xkms key, in the TPM
  where the node has one and otherwise in go-xkms's software backend, sealed
  behind the barrier.
- It has no mount keys of its own: it enforces the orchestrator's
  `orchestration.projects_root` and `orchestration.sandbox.allowed_mount_roots`,
  because otherwise a spawn over bufconn would bypass the control plane's
  check.
- Stop order: deregister, graceful gRPC stop (15s, then forced), cancel
  background goroutines — before the external servers stop.

## The worker image refresh

The worker image (`deployments/agents/software-factory-worker/Dockerfile`) is
where every sandboxed worker, reviewer and triage session runs. It carries:

- the agent CLIs: Claude Code, Codex, opencode, and the Gemini CLI for
  operators' own use;
- the verification toolchain CI uses: Go, golangci-lint, gosec, govulncheck,
  actionlint, shellcheck and gitleaks;
- serena and the [language servers](#serenas-language-servers) it drives;
- Node.js, Python with pip and uv, `gh`, and the protobuf toolchain (protoc,
  protoc-gen-go, protoc-gen-go-grpc).

A model release often needs a newer CLI than the one in the image, so the
daemon keeps the image current with a scheduled, gated refresh, never an
update at container start. It runs once a day and whenever an operator asks.
The code is `pkg/sdlc/workerimage`.

Every toolchain version is a pin in `pkg/version/toolchain.mk`, carried into
`Pins` in `deployments/agents/software-factory-worker/image.go` and recorded as
an `io.quicbaas.worker.<tool>.version` label. The agent CLIs are pinned in
`versions.lock` beside the Dockerfile. `io.quicbaas.worker.languages` lists the
serena languages the image serves (`WORKER_LANGUAGES`: `go python typescript
bash yaml markdown cpp rust ruby`): the build fails when a listed server is
missing, and the refresh gate refuses an image whose label is empty or names a
language outside `LanguageServers`.

### The base image

The final stage is **`debian:trixie-slim`**, the smallest standard glibc image
that has a shell. The build runs `apt-get upgrade` before it installs anything
else.

| Candidate | Why not |
|---|---|
| `debian:bookworm-slim` | oldstable |
| `ubuntu:24.04` | about the same size, with a shorter-lived stable line |
| distroless | no shell, and every tool here runs through one |
| `alpine` | the language servers, opencode, protoc and clangd ship glibc builds |

The toolchain stage is `golang:<GO_VERSION>-trixie`, the same Debian release.
The agent runs every command as `sh -lc`, and on Debian `/etc/profile` resets
`PATH` for that login shell. `/etc/profile.d/10-go-toolchain.sh` restores Go and
`GOPATH/bin` and appends the sbin directories, which Debian's non-root `PATH`
leaves out and which hold `cryptsetup`.

### Serena's language servers

Each server is baked in at a pin, so a session with an empty HOME and no
network still reads code by symbol. Nothing downloads at runtime.

| Language | Server | Installed as |
|---|---|---|
| Go | gopls | `GOPATH/bin`, on the `PATH` |
| Python | pyright | npm, `/opt/serena/language-servers` |
| TypeScript / JavaScript | typescript-language-server + TypeScript 6.x | npm, `/opt/serena/language-servers` |
| bash | bash-language-server | npm, `/opt/serena/language-servers` |
| YAML | yaml-language-server | npm, `/opt/serena/language-servers` |
| Rust | rust-analyzer | release binary, `/usr/local/bin` |
| C / C++ | clangd | release zip on x86_64, Debian's `clangd` on aarch64 |
| Ruby | ruby-lsp | gem, `/usr/local/bin` |
| markdown | marksman | release binary, `/usr/local/bin` (needs `libicu76`) |

There is no protobuf language server. TypeScript stays on 6.x because
TypeScript 7 does not ship the `tsserver.js` that typescript-language-server
drives. rust-analyzer runs without cargo: it reads symbols but cannot load a
crate's dependencies. bash-language-server lints through the image's shellcheck;
set `SHELLCHECK_PATH=` to turn that off.

**The settings are global, not per HOME.** Serena keeps its files under
`$SERENA_HOME`, which the image sets to `/home/agent/.serena`; it does not
follow `HOME`, which the spawn sets to `/tmp`. When
`$SERENA_HOME/serena_config.yml` does not exist, serena generates it from a
template it ships. The build replaces the template's empty
`ls_specific_settings: {}` with the block in
`/etc/serena/ls_specific_settings.yml`, which sets the `ls_path` of each server
serena would otherwise download. gopls, rust-analyzer and ruby-lsp need no
entry because serena finds them on the `PATH`. The build fails when a serena
release reshapes the template, or when a config generated under a fresh HOME
does not carry exactly these settings.

To override a server for one project, set `ls_specific_settings` in that
project's `.serena/project.yml`; for each language it names, that entry
replaces the global one. Serena never regenerates an existing
`serena_config.yml`: copy the block from
`/etc/serena/ls_specific_settings.yml` into it.

**Serena's TypeScript installation is under `$SERENA_HOME`.** For an untrusted
project, which is the default, serena takes tsserver only from
`$SERENA_HOME/language_servers/static/TypeScriptLanguageServer/ts-lsp`, and
refuses every call when that installation is missing. The build copies the
pinned packages there and fails if serena cannot read a symbol from a
TypeScript file in an untrusted project, as the agent user.

### Keeping the pins current

`make check-worker-toolchain-currency` compares each pin with the latest
release its upstream publishes, and fails naming every pin that is behind:

- every `*_VERSION` in `pkg/version/toolchain.mk`;
- each module in `GO_TOOL_DEPENDENCY_FLOORS`;
- `CLAUDE_CODE_VERSION` and `CODEX_VERSION` in `versions.lock`.

A pin with no source in the script fails too. The `>=` floors in
`SERENA_DEPENDENCY_FLOORS` are lower bounds that uv already resolves to the
newest release, so they are not checked. Nightly CI runs the same target
(`.github/workflows/nightly.yml`, job `worker-toolchain-currency`).

Bump a pin together with its SHA-256s. Moving `PROTOC_VERSION` changes the
`// protoc v<version>` header of generated `.pb.go` files, so a project with
committed `.pb.go` files must regenerate them in the new image.

### One pass

| Step | What happens |
|---|---|
| **Detect** | Read the latest Claude Code and Codex from the npm registry, once per pass, and the versions every bound image of a *managed* repository carries from its labels. An image is **stale** when a CLI is older than the registry's, or when its versions cannot be read. Nothing stale: the pass ends `current`. An image that is ahead of the registry in one CLI and behind in another is never rebuilt, because the build would downgrade one: the pass fails naming the downgrade. |
| **Build** | The *embedded* Dockerfile, with the repository's toolchain pins and the newer CLIs, `--pull` so the base image's updates come too. A candidate already built under the same tag with the right labels is reused; its [hooks label](worker-image.md#the-profile-hooks) must name every profile hook, or it is built again. The built image's labels are checked against what was asked for. |
| **Gate** | (1) The [probes](#the-gates-probes), against exactly the built image ID. (2) A **smoke**: one real session per distinct agent (backend and model) the promotion would put in the image, plus the default one (`smoke_backend`, `smoke_model`). Each is spawned through the orchestrator's own path, sandboxed in the candidate, with the tenant's pooled credential, pinned to the fleet node registered from this node (or `smoke_host`), and asked to answer `READY`. (3) The candidate tag must still name the gated build. |
| **Publish** | With `registry` set: tag, push and record the manifest digest. The reference Agents get is `<registry>:<tag>@sha256:<digest>`. Without a registry (**local mode**) it is the local tag ([Local mode and the fleet](#local-mode-and-the-fleet)). With `Config.Provenance` set (`server.WithFactoryProvenance`), every released push signs the image's SLSA provenance with the factory key and publishes it as a referrer of the pushed digest (`sdlc.PublishImageProvenance`); a failed publish fails the push, so no Agent is pointed at an image a [measured launch](../service-plane/architecture.md) would refuse. |
| **Promote** | Every [Agent](../software-factory/agents.md) that a binding slot (worker, reviewer or triage) references, and whose image is a stale managed image, is repointed through the agent catalog (`AgentCatalogService.ReplaceAgentImage`). Bindings name Agents and are not rewritten. Each Agent gets one audit entry. |

With a registry, a pass also **publishes what is already bound**: an Agent that
names a *current* image by a local tag of `repository` has that image pushed
under its own tag, not rebuilt and with no gate, and is repointed to the
digest reference. A push that fails here ends the pass `partial`.

| Outcome | When |
|---|---|
| `current` | No bound image is stale |
| `promoted` | Every Agent with a stale image was repointed |
| `partial` | An Agent could not be updated, or a tenant could not be read; each is named |
| `failed` | Any other failure, or no tenant's bindings could be read. No Agent changed and nothing was published |

`partial` and `failed` are logged at error level, counted on
`quicbaas_sdlc_worker_image_refresh_total{outcome}` and
`quicbaas_sdlc_worker_image_last_outcome_timestamp{outcome}`, recorded on the
audit trail (`worker_image:refresh`, outcome failure), and served as the last
report by `quicbaas sdlc worker-image status`.

#### The gate's probes

`deployments/agents/software-factory-worker/probes.go` is the one list, which
`make test-worker-image` runs too. Each probe runs as the uid a spawn runs as,
in a named one-shot container that is force-removed if its run is cut short:

- the toolchain, a signed commit and every agent CLI;
- git refuses a remote URL that carries a credential, while credential helpers
  and `http.extraHeader` still authenticate;
- each [profile hook](worker-image.md#the-profile-hooks) refuses a planted fault
  and accepts the same commit without it, git's system configuration names no
  `core.hooksPath`, and the spawning uid cannot change the hooks;
- `devcache-env` changes nothing when unconfigured;
- serena answers an MCP `initialize`, and reads one fixture project per
  language (`testdata/serena/<language>`) by symbol, with no network and an
  empty HOME, downloading nothing;
- lint and scan a Go module; lint GitHub Actions workflows;
- protoc generates Go and gRPC code; cgo compiles against the OpenSSL and
  libusb headers;
- npm, npx and corepack are absent and node still runs;
- under the production sandbox policy: full control of the container, a fork
  past the pids limit refused cleanly, the memlock limit;
- bind-mounted writes are owned by the spawning uid.

### Managed images and the tag scheme

Only Agents naming an image of **`sdlc.worker_image.repository`** (default
`quicbaas-software-factory-worker`) or of **`sdlc.worker_image.registry`** are
managed. Any other image is the operator's own and is never touched.

The **content tag** is `<quicbaas-version>-cc<claude-code>-cx<codex>`. The same
CLIs always produce the same name, a newer CLI a new one, and a previous tag is
never overwritten: it stays for rollback. `make build-worker-image` uses the
same scheme.

### Nightly publish to ghcr.io

The `worker-image` workflow (`.github/workflows/worker-image.yml`) builds and
publishes the image in its `build-publish` job, on `ubuntu-latest`. It runs
nightly (`0 3 * * *`) and on a dispatch, whose one input is `move_current`
(boolean, default false).

- **Versions.** The build reads every version from the repository, never from
  "latest": the agent CLIs from `versions.lock`, and the toolchain, with its
  tarball SHA-256s, from `pkg/version/toolchain.mk`. A version moves only by a
  pull request. The Debian packages are upgraded on every build.
- **Tag.** The content tag plus the UTC build date,
  `<VERSION>-cc<claude-code>-cx<codex>-n<YYYYMMDD>`, pushed to
  `ghcr.io/<owner>/quicbaas-software-factory-worker`. A tag that is already
  published is never overwritten: the job pushes nothing and reports the
  existing digest. A lookup that fails for any reason other than "not found"
  stops the job before the build.
- **Scan.** Two Trivy secret scans run first, one of the built image and one of
  each of its layers; a secret of any severity fails the job. The one exception
  is a path in `deployments/agents/software-factory-worker/secret-allowlist.txt`
  whose file has the pinned sha256. `check-secret-findings.sh` gates the report
  and fails closed. Then the vulnerability gate of `make push-worker-image`
  runs. All three run before anything is tagged or pushed.
- **Dev caches.** A published image never goes through them: the job fails
  before the build if any `DEVCACHE_*` variable is set.
- **Credentials.** The job's own `GITHUB_TOKEN` with `packages: write` and
  `contents: read` only.
- **Digest.** Every run records the digest in a
  `WORKER-IMAGE-DIGEST <repo>:<tag>@<digest> published=<true|false>` log line,
  the job summary and the `worker-image-digest` artifact (kept 90 days), with
  the registry's `dist.integrity` of the locked agent CLIs. The build does not
  check what it installs against those integrity values. A second job,
  `post-digest`, holds no permission, checks that the reference names a
  `sha256:` digest, and posts it as its `digest` and `ref` outputs.
- **Visibility.** The package is public. After the push the job checks that
  ghcr.io resolves the recorded digest to itself, and fails if it does not.
- **`current`.** A third job, `move-current`, points `current` at the digest
  the run published, after both other jobs succeeded. It runs on a scheduled
  run, or on a dispatch with `move_current` set. It is a registry-side retag
  with `--prefer-index=false`, so `current` keeps the nightly's digest.

### Local mode and the fleet

Local mode promotes a tag **only this host's engine holds**. That is right for
a single host and wrong for a fleet, whose other nodes can neither find nor
pull the image. So before it builds, a local-mode pass asks the fleet registry,
per tenant whose Agents it would repoint, for nodes that are not this one;
disabled nodes count. If there are any, the pass fails with
`LocalPromotionRefusedError`, naming them: no build and no Agent changed. The
fix is `sdlc.worker_image.registry`.

### Rollback

Every promotion is audited with `from` → `to`. To roll back, write the
previous reference back onto the Agent: `quicbaas agents get <id> -o yaml`, an
edit, and `quicbaas agents update <id> -f`. The next pass moves the Agent
forward again if its image is behind the registry. To hold an Agent on an older
CLI, point it at an image outside the managed repositories.

### Where it runs, and why

The build runs **on the daemon's host**, through the daemon's own container
engine (`orchestration.ExecContainerRuntime`), not behind the node's RPC: no
node RPC builds an image, and the gate's smoke is an orchestrator session on a
tenant's pooled credential, which only the control plane can start.

Reaching the rest of the fleet is the registry's job. A node started with
`--auto-pull` (`auto_pull` for the embedded node) pulls an image a spawn names
when its host does not hold it. It pulls with its engine's own credentials:
none for a public package, or a `docker login <host>` on the node for a private
one. A plain-HTTP registry is reached through the engine's
`insecure-registries` entry; nothing here weakens TLS.

### Configuration (`quicbaas.yaml`)

```yaml
sdlc:
  worker_image:
    enabled: true                       # within sdlc.enabled
    repository: quicbaas-software-factory-worker
    registry: ""                        # host[:port]/owner/name; empty = local mode
    registry_username: ""               # push credential: the registry account ...
    registry_token_secret: ""           # ... the tenant secret holding its token
    registry_token_tenant: ""           # ... and the tenant whose secrets hold it
    npm_registry_url: https://registry.npmjs.org
    refresh_interval: 24h
    pass_timeout: 1h
    smoke_backend: claude
    smoke_model: claude-opus-5-5
    smoke_host: ""                      # empty: the fleet node registered from this node
```

Every key is also `QUICBAAS_SDLC_WORKER_IMAGE_*`. The loop starts only on a node
with the SDLC module and a container engine; the boot log says which is missing.
It runs one pass at a time, every `refresh_interval` and on request. Nothing
runs at start.

- **`npm_registry_url`** must be an absolute `https` URL, because the versions
  it answers become image tags and build arguments. The daemon does not start
  otherwise. The client also refuses a redirect to a URL that is not `https`.
- **`smoke_host`**, when empty, is this node's embedded fleet node
  (`embedded-<hostname>`) or a daemon whose registered host is this node's
  hostname. If none matches, the smoke fails naming the registered nodes, and
  nothing is promoted; set it to the local node's name.
- **The push credential** is a secret, never a file. `registry_username`,
  `registry_token_secret` and `registry_token_tenant` go together, and need a
  `registry`. `registry_token_secret` is a tenant-relative name, such as
  `sdlc/registry/worker-image/token`, never the `tenant/<id>/` storage path. It
  is read only when a pass pushes, so rotating it needs no restart. The token
  goes on stdin to a private client configuration that is deleted after the
  push. With none of the three set the push uses the engine's own login. The
  removed `registry_token_file` key is refused at load.

Store the token from a shell where it is typed and never echoed, with a
certificate that holds `secrets:write` in the tenant:

```sh
read -rs TOKEN && printf '%s' "$TOKEN" | base64 -w0 |
  python3 -c 'import json,sys; print(json.dumps({"data": sys.stdin.read()}))' |
  curl -s --cacert ca.crt --cert agent.crt --key agent.key -X PUT \
       -H 'Content-Type: application/json' --data-binary @- \
       "https://<node>/api/v1/secrets/sdlc/registry/worker-image/token?tenant_id=<tenant>"
unset TOKEN
```

### On demand

```sh
quicbaas sdlc worker-image status
quicbaas sdlc worker-image refresh          # queues a pass, returns at once
quicbaas sdlc worker-image refresh --wait   # follows it; non-zero unless current/promoted
```

| Transport | Status | Refresh |
|---|---|---|
| REST / QUIC | `GET /api/v1/sdlc/worker-image` | `POST /api/v1/sdlc/worker-image/refresh` (202) |
| gRPC / Unix | `SDLCService/GetWorkerImageStatus` | `SDLCService/RefreshWorkerImage` |
| MCP | `quicbaas_sdlc_worker_image` | `quicbaas_sdlc_worker_image_refresh` |
| Go SDK, embedded included | `client.SDLC().WorkerImageStatus(ctx)` | `client.SDLC().RefreshWorkerImage(ctx)` |

These are **host verbs**: they take no tenant and need the cross-tenant
permissions `worker_images:read` (admin, operator) and `worker_images:refresh`
(admin), held only by a system-tenant identity. A second request while a pass
runs or is queued is refused (409 / `Aborted`); a node without the loop answers
503 / `Unavailable`.

The web UI has the same two verbs: Software Factory → Fleet → *Worker image*
shows each bound image and the last report, and **Check for updates now**
requests a pass and follows it. The TypeScript SDK's
`client.orchestrator.getWorkerImageStatus()` and `refreshWorkerImage()` work
over REST and Wails; its other transports refuse.

### By hand

```sh
make build-worker-image                                   # the pins in versions.lock
make build-worker-image CLAUDE_CODE_VERSION=<version>     # a newer CLI by hand
make test-worker-image                                    # the gate's probes
make push-worker-image WORKER_IMAGE_REGISTRY=<host>/<owner>/software-factory-worker
```

`push-worker-image` first runs `trivy image --severity CRITICAL,HIGH
--ignore-unfixed --exit-code 1 <image>`: a fixable finding, or no scanner at
all, fails the target before anything is tagged or pushed. `TRIVY` names the
scanner (default: `trivy` on the `PATH`). It ends on one machine-readable line,
whose digest is taken from the push's own output:

```
WORKER_IMAGE_REF=<registry>:<tag>@sha256:<digest>
```

`WORKER_IMAGE_REGISTRY` has no default. To push under a private login, point
`DOCKER` at a private configuration: `DOCKER="docker --config $cfg"`.

**The fix for a finding is a floor or an upgrade, never a trivy exception.**

- trivy reads the module list compiled into every Go binary. gopls, gosec and
  gitleaks are therefore built from a throwaway module that raises
  `GO_TOOL_DEPENDENCY_FLOORS`, not with `go install`. The floors are applied in
  one `go get`, so a floor that requires another listed module above that
  module's own floor fails the build.
- serena's environment is raised with `SERENA_DEPENDENCY_FLOORS`, through uv's
  `--overrides`: serena-agent pins its dependencies exactly, so `--with` would
  only add an unsatisfiable constraint.
- `apt-get upgrade` and `--pull` keep a stale base image from bringing a fixed
  finding back.
- The agent-CLI layer removes npm, npx and corepack after the last global
  install, so the image carries no npm tree to report. Node stays: the agent
  CLIs and the language servers run on it. A project whose verification runs
  npm cannot run it in this image or in one built from it.

npm runs no install script of a package that is not allowed by name. Exactly
one is: `--allow-scripts="@anthropic-ai/claude-code@<pin>"`, whose postinstall
puts the native binary in place. A blocked script shows as an
`npm warn install-scripts` line in the build log; allow it the same way, by
name and pin.

#### Through the dev caches

`build-worker-image` reads `DEVCACHE_GOPROXY`, `DEVCACHE_NPM_REGISTRY` and
`DEVCACHE_APT_PROXY` from the environment or the command line and passes each
one that is set to the build as a BuildKit secret, never as a build argument:

```sh
make build-worker-image DEVCACHE_GOPROXY=http://athens.example:3000 \
  DEVCACHE_NPM_REGISTRY=http://cache.example:4873
```

Go falls back from the cache to `https://proxy.golang.org`, then `direct`.
Unset, the build uses the public registries. The image carries `devcache-env`
at `/usr/local/bin/devcache-env`, checked against its pinned SHA-256 at build
time.

`push-worker-image` refuses to publish an image built through a cache: it fails
when any `DEVCACHE_*` variable is set, or when the image's history records the
value of a `DEVCACHE_*` or `GO_BUILD_PROXY` build argument.

## Code map

| Concern | Where |
|---|---|
| Daemon config and flags | `pkg/fleet/config.go`, `cmd/quicbaas/fleet_serve.go` |
| Enrollment, retry, heartbeat | `pkg/fleet/enrollment.go`, `enroll_retry.go`, `heartbeat.go` |
| Packaged unit and env sample | `deployments/fleet-node/{Dockerfile,quicbaas-agent.service,agent.env.sample}` |
| Sandbox | `pkg/orchestration/{sandbox_policy,mount_policy,sandbox_network,sandbox_security,container_env_file}.go` |
| Worker image | `pkg/sdlc/workerimage`, `deployments/agents/software-factory-worker` |
| Deploy | `pkg/service/fleet_deploy*.go`, `pkg/fleet/deploy`, `cmd/quicbaas/fleet_deploy*.go` |

## See also

[architecture.md](architecture.md) · [cli.md](cli.md) · [api.md](api.md) ·
[user.md](user.md)
