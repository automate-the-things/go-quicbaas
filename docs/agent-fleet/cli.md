# Agent Fleet — CLI Reference

> **Status: NORMATIVE** · Last verified: 2026-12-23
> Every `quicbaas fleet` verb. Conflicts with this document are defects.

```
quicbaas fleet register|list|status|remove|heartbeat   registry operations
quicbaas fleet placement declare|get|list|withdraw|drift   placement specs
quicbaas fleet placement consent list|answer           per-move consent requests
quicbaas fleet placement actuations [spec]             the actuator's ledger
quicbaas fleet declared-node declare|list|get|delete   the nodes that may exist
quicbaas fleet serve                                   run the node daemon
quicbaas fleet deploy|stop|start|undeploy              manage a node over SSH (deploy --local: this host)
```

A registered node has no `inspect`, `events`, `update`, `delete`, `disable` or
`enable` verb; disable a node through [the API](api.md#disable-and-enable). Provider
accounts live under `quicbaas account`.

The registry and deploy verbs use the global connection flags (`--address`,
`--transport`, `--tls*`) and `--tenant` (default: the `system` tenant). `fleet` has the persistent flag `--output json|yaml|table`.

## Registry verbs

| Verb | Flags | Notes |
|---|---|---|
| `fleet register` | `--name`, `--host`, `--type` (required), `--backend`, `--model`, `--work-dir` | Registers a node record by hand; an enrolled daemon registers itself. |
| `fleet list` | `--host`, `--status`, `--type`, `--backend`, paging flags | `--backend` matches nodes that serve the backend. |
| `fleet status <nodeID>` | | One node. |
| `fleet remove <nodeID>` | | Removes the registration. |
| `fleet heartbeat <nodeID>` | | Sends a bare heartbeat, mainly to test credentials. |

## fleet placement

Placement specs say where a role's work may run across the fleet's hosts
([api.md](api.md#placement-specs),
[rules](architecture.md#placement-drift-and-actuation)). `get`, `withdraw`, `drift` and
`declare` take the spec's name; `consent answer` takes a request id; `list` and
`consent list` take none; `actuations` takes an optional spec name and the
shared list flags (`--limit`, `--offset`, `--sort id|ordered_at[:desc]`,
`--search`, `--all`). The tenant is `--tenant`.

| Verb | Flags | Notes |
|---|---|---|
| `fleet placement declare <name>` | `--role`, `--hosts h1,h2` or `--host-count N`, `--capability` (repeatable), `--actuate`, `--generation`, `--file` | Creates (generation 0) or replaces the spec at the generation read. `--file` is a JSON or YAML spec with the REST body's names; flags given override it, and a file naming another spec is refused. |
| `fleet placement get <name>` | | One spec. |
| `fleet placement list` | | The tenant's specs. |
| `fleet placement withdraw <name>` | | Removes the spec. |
| `fleet placement drift <name>` | | The read-only drift report: work on hosts the spec does not admit, each with its remedy. |
| `fleet placement consent list` | `--state pending\|granted\|refused` | The tenant's per-move consent requests (all states when `--state` is empty). The table shows ID, state, spec, generation, class, work, source host and the subject that answered. |
| `fleet placement consent answer <id>` | `--grant` or `--refuse` (exactly one), `--reason` | Answers a pending request. The CLI sends no decider: the server records the authenticated subject as `by`. Both or neither of `--grant`/`--refuse` is refused before any call. |
| `fleet placement actuations [name]` | | The actuator's ledger, of one spec when named. The table shows ID, outcome, spec, generation, role, work, from and to host, when it was ordered (empty when unset) and the tenant-safe reason. Paged: `--limit`, `--offset`, `--sort`, `--search`, `--all`. |

```sh
quicbaas fleet placement declare agents --role agent --hosts h1,h2 --tenant acme
quicbaas fleet placement drift agents --tenant acme --output json
quicbaas fleet placement consent list --state pending --tenant acme
quicbaas fleet placement consent answer CONSENT_ID --grant --reason "maintenance window" --tenant acme
quicbaas fleet placement actuations agents --tenant acme
```

## fleet declared-node

A declaration says that a fleet node may exist and reserves its names in the
tenant (go-quicbaas#3550; [user.md](user.md#declaring-a-node)). The default
`--transport unix` and `--transport grpc` do not carry these verbs yet and
answer that the method is unsupported: use `--transport rest`, `quic` or `mcp`.
The tenant is `--tenant`.

| Verb | Flags | Notes |
|---|---|---|
| `fleet declared-node declare <name>` | `--dns-name` (repeatable) | Declares the node and reserves its name and DNS names. A name that is held is refused. No field can be changed later. |
| `fleet declared-node list` | `--name` | The tenant's declarations sorted by name, or the one of `--name`; a name that is not declared is an error. |
| `fleet declared-node get <id>` | | One declaration. |
| `fleet declared-node delete <id>` | | Deletes the declaration and frees its names. The id is never reused. |

```sh
quicbaas --transport rest fleet declared-node declare edge-1 --dns-name edge-1.example.com --tenant acme
```

## fleet serve

Runs the node daemon: enrolls with the control plane, heartbeats, and serves
the `FleetRuntime` gRPC service on `--bind`.

```sh
quicbaas fleet serve \
  --server https://quicbaas.example.com:8443 --tenant acme \
  --node-cert agent.crt --node-key agent.key --server-ca server-ca.crt \
  --member-ca member-ca.crt \
  --backends acp,ollama --max-concurrent-jobs 4
```

| Flag | Default | Meaning |
|---|---|---|
| `--server`, `--tenant`, `--node-cert`, `--node-key`, `--server-ca` | required | Control plane, tenant and mTLS identity. Required unless `--config` supplies them. |
| `--config` | | Daemon config file (the `node:` schema of the node spec). Precedence: flag defaults < file < environment < flags set. |
| `--bind` | `127.0.0.1:9091` | Runtime gRPC listen address. |
| `--advertise` | derived from `--bind` | The `host:port` the control plane dials; also `QUICBAAS_ADVERTISE_ADDR` ([user.md](user.md#the-address-the-control-plane-dials)). |
| `--member-ca` | | The CA of the control plane's member certificates; required to serve the runtime link. |
| `--backends` | `acp,ollama` | Backends served; see [user.md](user.md#the-node-spec). |
| `--container-runtime` | `auto` | `auto`, `docker`, `podman` or `none`. |
| `--sandbox-policy` | `required` | `required`, `preferred` or `opt-in` ([engineering.md](engineering.md#policy)). |
| `--sandbox-network` | `bridge` | Container network ([engineering.md](engineering.md#network)). |
| `--sandbox-cap-add` | `CHOWN,DAC_OVERRIDE,FOWNER,SETGID,SETUID` | The capabilities a sandbox gets; a value replaces the set, and `ALL` is refused. |
| `--sandbox-pids-limit` | `0` (4096) | Process bound of a sandbox. |
| `--sandbox-ulimit` | `memlock` 4 GiB | Resource limits of a sandbox, as `name=soft[:hard]`; repeatable. |
| `--ollama-url` | `http://localhost:11434` | Ollama base URL; also `OLLAMA_URL`. |
| `--ollama-agent-model`, `--ollama-agent-context-tokens` | | Model and context size of the `ollama-agent` backend. |
| `--openvino-url`, `--openvino-model`, `--openvino-context-tokens` | | The OpenVINO server, without `/v3`. `--backends` selects the backend: an empty URL leaves it out of `acp`, and naming `openvino` without a URL is refused. |
| `--vllm-url`, `--vllm-model`, `--vllm-context-tokens` | | The vLLM server, without `/v1`. `--backends` selects the backend: an empty URL leaves it out of `acp`, and naming `vllm` without a URL is refused. |
| `--codex-reasoning-effort` | `medium` | `minimal`, `low`, `medium` or `high`. |
| `--image-map`, `--image-registry` | | Worker images as `backend=image`, keyed by the name `--backends` takes, and the registry prefix of the mapped images that contain no slash. |
| `--auto-pull` | `false` | Pull every `--image-map` image at startup, and an image a spawn names before it starts when the host does not hold it. |
| `--work-dir` | `/var/lib/quicbaas-agent` | Daemon state. |
| `--projects-root` | `<work-dir>/projects` | Job workspaces (`<root>/<tenant>/<project>/workspace/<key>`); must persist across restarts. |
| `--go-cache-dir` | `<work-dir>/cache/go` | Shared per-tenant Go module and build caches. |
| `--sockets-root` | `$XDG_RUNTIME_DIR/quicbaas/<instance>`, else `<work-dir>/s` | Relayed signing sockets. |
| `--allowed-mount-root` | | Extra bind-mount root; repeatable. Without it only the tenant's own workspaces and the relayed signing sockets are admitted ([engineering.md](engineering.md#bind-mount-allowlist)). |
| `--cri-endpoint` | | Unix socket the agent serves the Kubernetes CRI on (absolute path or `unix:///path`). The agent keeps an empty lock file, `<path>.lock`, beside it. Needs an agent built with `-tags kubernetes`; any other build refuses to start with it set. |
| `--heartbeat-interval` | `30s` | Heartbeat period. |
| `--shutdown-grace` | `30s` | Time to drain on SIGTERM. |
| `--max-concurrent-jobs` | `0` (undeclared) | Declared capacity; required by `fleet deploy`. |
| `--mcp-endpoint` | | MCP endpoint handed to spawned sessions. |
| `--mcp-cert`, `--mcp-key` | | Client certificate handed to spawned sessions. It is for client authentication only, never the node certificate. |
| `--enroll-retry-base`, `--enroll-retry-max` | `1s`, `1m` | Backoff bounds for transient enrollment failures. |

Enrollment retries forever on transient failures and exits 1 at once on
terminal ones ([architecture.md](architecture.md#design-decisions-and-rejected-alternatives)).
The cert and key come from `--node-cert` and `--node-key`, or from the
`--config` file. `fleet serve` reads only `QUICBAAS_ADVERTISE_ADDR` and
`OLLAMA_URL` from the environment. `QUICBAAS_NODE_CERT` and
`QUICBAAS_NODE_KEY` are variables of the packaged systemd unit, which passes
their values as flags.
Credentials earned by enrollment persist as one record under
`<work-dir>/credentials/`.

When the agent stops, it drains first and then sends its queued session events
to the control plane, for at most 5 seconds. Events it cannot deliver in that
time are lost, and the agent logs a warning.

## fleet deploy

```sh
quicbaas fleet deploy --spec agent-01.yaml [--preflight]
```

Shared target flags (deploy, undeploy, stop, start): `--spec`, `--ssh`,
`--ssh-key-name`, `--ssh-key-scope`, `--ssh-key-owner`, `--ssh-password`,
`--ssh-insecure-host-key`, `--install-dir`, `--data-dir`, `--projects-root`.
`--install-dir` and `--data-dir` default to `~/.quicbaas/bin` and
`~/.quicbaas/agent` on the node, and `--projects-root` to
`<data-dir>/work/projects`. There is no `--tenant` flag; the tenant is
the global `--tenant` or the spec's `tenant`.

`deploy` adds:

| Flag | Default | Meaning |
|---|---|---|
| `--server` | | Control plane URL the node dials. Required unless `--spec` supplies it. |
| `--bind` | advertised host, port `9091` | Node runtime bind address; see [Bind address](#bind-address). A fixed numeric port is required when `--wait-online` is non-zero. |
| `--backend` | `acp` | Backend to serve; repeatable. |
| `--binary` | `bin/quicbaas-agent` | Binary to upload. |
| `--systemd` | `auto` | `auto`, `yes` or `no` (nohup launcher). |
| `--max-concurrent-jobs` | | Capacity. Required unless the spec declares it. |
| `--preflight` | | Run the checks only. |
| `--skip-preflight` | | Deploy without the checks; refused together with `--preflight`. |
| `--local` | | Install on this host with no ssh; see [Local install](#local-install). |
| `--wait-online` | `2m` | Wait for registry and port; `0` skips. |

Steps: preflight; generate an ECDSA P-256 key on the CLI host and have the
server CA sign its CSR (365-day default validity, so the CA sees only the
public key); upload binary, identity, `server-ca.crt`, `member-ca.crt` and rendered
`agent.yaml` (0600); install and start the `systemd --user` unit, enabling
lingering, or the nohup launcher; close SSH; wait until the registry shows
the node `running`, `idle` or `ready` **and** the runtime port accepts a
connection (polled every 2s). The preflight checks and their typed errors are
in [user.md](user.md#preflight).

The node certificate is signed by the control plane's own (in-server) issuer
under the fleet-node profile, for client and server authentication: the node
presents it when it enrols and when the control plane dials its node link.
Before anything is uploaded, deploy
checks the issued certificate: it must carry the `clientAuth` and `serverAuth`
extended key usages and the node identity (common name `agent-<host>`). A
certificate that misses any of them stops the deploy with
`FleetNodeCertCheckError`, which names what is missing, and nothing is
installed on the node.

Registration refuses a node whose certificate names the control plane or a
name another registered node of the tenant holds (its certificate's names or
the host it is dialed at): the enrolment answers `409 agent_name_conflict`
(`fleetregistry.ErrFleetNodeNameTaken`). The same node enrolling again keeps
its own names. A node whose certificate lacks `serverAuth` is refused; deploy
it again with `quicbaas fleet deploy`.

`--binary` is the linux agent from `make build-agent` (cgo, statically
linked; `make build-agent-fips` for FIPS; see
[architecture.md](architecture.md#the-agent-binary)). The unit is
`~/.config/systemd/user/quicbaas-agent.service`; the nohup launcher is
`<install-dir>/start-quicbaas-agent.sh` and gets no linger check (it relies on
logind's default `KillUserProcesses=no`). The result prints the agent
certificate's serial, to match the deploy against the CA's store.

A deploy runs on the operator's side: from this CLI or the desktop app, which
calls the same `service.FleetDeployService`. The TypeScript SDK's
`orchestrator.deployFleetNode` throws `DeployNotSupportedError` on every
transport except the desktop (Wails) one.

### Local install

```sh
quicbaas fleet deploy --local --server https://quicbaas.example.com:8443 \
  --tenant acme --max-concurrent-jobs 4
```

`--local` installs the node on the host the CLI runs on, as the current
user, with no ssh and no sshd: a node co-located with quicbaasd. Commands run
under `/bin/sh` and files are staged beside their destination and renamed into
place, as the sftp upload does. Everything else is the ssh deploy's own: the
same preflight, the same rendered unit or nohup launcher, the same
`--systemd auto|yes|no`. The preflight skips only the ssh, host-key and
deploy-key checks. The names of the node certificate are checked against the
CA's fleet-node profile. A build without that profile, the CLI-only build,
leaves that check to the CA when it signs; its `--local --preflight` runs the
other checks and then ends with `LocalNamesUncheckedError`.

`--local` is refused with `LocalSSHConflictError` alongside `--ssh`, a spec
that names a `host`, or any ssh setting (`ssh_user`, `ssh_key_name`,
`ssh_password`, `insecure_host_key`). The node's name is the advertised host
of this node's config, `raft.raft_address`.

The install primitives take `deploy.Target`; `*SSHClient` and `LocalTarget`
implement it. Only the dial is ssh-only: the host-key pin, the deploy key and
their preflight checks.

### Bind address

`--bind`, and a spec's `node_bind`, default to the node's advertised host on
port `9091`, never to a wildcard:

| Deploy | Default bind |
|---|---|
| ssh, `--ssh alice@node01` or spec `host: node01` | `node01:9091` |
| `--local` | host of `raft.raft_address`, port `9091` |

A wildcard bind exposes the runtime, which the control plane drives, on every
interface of the node, including ones the operator never meant to serve. The
advertised host is the address the control plane already dials, so binding it
serves exactly that route. A `--local` deploy whose `raft.raft_address` has a
wildcard or no host fails with `RaftAdvertisedHostError`, the same check the
server applies, rather than guess. To listen on every interface, ask for it:
`--bind 0.0.0.0:9091`.

### SSH keys and host pins

The deploy uses a stored key (`quicbaas ssh keys generate`) and a pinned
host key (`quicbaas ssh known-hosts add --host <node> --key '<authorized_keys
line>'`, or `--file` to read the line from a file). A pin stores the full host
key; its algorithm and SHA256 fingerprint are derived from it, and a presented
key is accepted only when both match. Pins are looked up under the same
scope and owner as the SSH key (`--ssh-key-scope`, `--ssh-key-owner`). A host
may have several pins, which is how its key is rotated; any one suffices.
An unpinned host stops the deploy before it dials; a key that does not match
its pin fails the handshake, and the cause should be found before re-pinning.
`--ssh-insecure-host-key` skips the pin and is for throwaway hosts only. A
spec never carries a password.

### Lifecycle

| Command | Extra flags | Effect |
|---|---|---|
| `fleet stop` | | Stop the daemon, then deregister. |
| `fleet start` | `--wait-online` | Start the installed daemon and wait for it online. |
| `fleet undeploy` | `--purge-workspaces` | Remove the install, the enrollment record, an earlier release's `credentials.json` and the registration; workspaces stay without the flag. A `projects_root` that is, holds or lies under `<work-dir>/credentials` is refused before anything is stopped or removed (`ProjectsRootOverlapError`). The purge refuses `/`, the home directory or an ancestor of it (`PurgeRefusedError`). |

The node's registry ID is derived from the certificate read from the node.
Each takes the deploy's target flags, `--local` included: a node installed
with `deploy --local` is managed on this host with no ssh, and the same
`LocalSSHConflictError` refusals apply. A spec with no `host` resolves only
under `--local`; without it the verb fails with `InvalidSpecError` on `host`.

```sh
quicbaas fleet stop --local
quicbaas fleet start --local
quicbaas fleet undeploy --local --purge-workspaces
```

Behaviour and failure types are in [user.md](user.md#lifecycle).

## Embedded node

`quicbaasd` can run the same daemon in-process; see
[engineering.md](engineering.md#embedded-fleet-node).

| | Embedded | `fleet serve` |
|---|---|---|
| Process | inside `quicbaasd` | separate host process |
| Transport | in-memory (bufconn) | gRPC over the network |
| Identity | none needed | mTLS certificate |
| Node ID | `embedded-<hostname>` | `agent-<tenant>-<certificate CN>` (CN defaults to `agent-<hostname>`) |
| Typical use | single-host install | remote GPU/CPU hosts |

## Worker image

`quicbaas sdlc worker-image status|refresh` shows and refreshes the image
sandboxed sessions run. `refresh` queues a pass; `--wait` follows it, up to
`--wait-timeout`. See [engineering.md](engineering.md#on-demand).

## See also

[user.md](user.md) · [api.md](api.md) · [engineering.md](engineering.md)
