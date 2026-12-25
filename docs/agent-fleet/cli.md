# Agent Fleet — CLI Reference

> **Status: NORMATIVE** · Last verified: 2026-11-15
> Every `quicbaas fleet` verb, checked against `cmd/quicbaas/fleet*.go`.
> Conflicts with this document are defects.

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
`enable` verb. Disabling a node is REST/MCP only ([api.md](api.md#rest)). Provider
accounts live under `quicbaas account`.

The registry and deploy verbs use the global connection flags (`--address`,
`--transport`, `--tls*`) and `--tenant` (default: the `system` tenant). The registry verbs take no per-command
tenant flag. `fleet` has the persistent flag `--output json|yaml|table`.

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
(go-quicbaas#1681; [api.md](api.md#placement-specs), design in
[docs/scheduler/](../scheduler/)). `get`, `withdraw`, `drift` and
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
  --backends acp,ollama --max-concurrent-jobs 4
```

| Flag | Default | Meaning |
|---|---|---|
| `--server`, `--tenant`, `--node-cert`, `--node-key`, `--server-ca` | required | Control plane, tenant and mTLS identity. Required unless `--config` supplies them. |
| `--config` | | Daemon config file (the `node:` schema of the node spec). Precedence: flag defaults < file < flags set. |
| `--bind` | `127.0.0.1:9091` | Runtime gRPC listen address. |
| `--backends` | `acp,ollama` | Backends served; see [user.md](user.md#the-node-spec). |
| `--container-runtime` | `auto` | `auto`, `docker`, `podman` or `none`. |
| sandbox flags | | Policy, network and image options; reference in [engineering.md](engineering.md#sandbox). |
| backend URL and model flags | | Per-backend endpoints and default models. |
| `--image-map`, `--image-registry`, `--auto-pull` | | Worker image selection and pulling. |
| `--work-dir` | `/var/lib/quicbaas-agent` | Daemon state. |
| `--projects-root` | `<work-dir>/projects` | Job workspaces (`<root>/<tenant>/<project>/workspace/<key>`); must persist across restarts. |
| `--go-cache-dir` | `<work-dir>/cache/go` | Shared per-tenant Go module and build caches. |
| `--sockets-root` | | Relayed signing sockets. |
| `--allowed-mount-root` | | Extra bind-mount root; repeatable. |
| `--heartbeat-interval` | `30s` | Heartbeat period. |
| `--shutdown-grace` | `30s` | Time to drain on SIGTERM. |
| `--max-concurrent-jobs` | | Declared capacity; required by `fleet deploy`. |
| `--mcp-endpoint` | | MCP endpoint handed to spawned sessions. |
| `--enroll-retry-base`, `--enroll-retry-max` | `1s`, `1m` | Backoff bounds for transient enrollment failures. |

Enrollment retries forever on transient failures and exits 1 at once on
terminal ones ([architecture.md](architecture.md#design-decisions-and-rejected-alternatives)).
The cert and key may also come from `QUICBAAS_NODE_CERT` / `QUICBAAS_NODE_KEY`.
Credentials earned by enrollment persist as `credentials.json` under
`--work-dir`.

## fleet deploy

```sh
quicbaas fleet deploy --spec agent-01.yaml [--preflight]
```

Shared target flags (deploy, undeploy, stop, start): `--spec`, `--ssh`,
`--ssh-key-name`, `--ssh-key-scope`, `--ssh-key-owner`, `--ssh-password`,
`--ssh-insecure-host-key`, `--install-dir`, `--data-dir`, `--projects-root`.
`--install-dir` and `--data-dir` default to `~/.quicbaas/bin` and
`~/.quicbaas/agent` on the node. There is no `--tenant` flag; the tenant is
the global `--tenant` or the spec's `tenant`.

`deploy` adds:

| Flag | Default | Meaning |
|---|---|---|
| `--server` | | Control plane URL the node dials. |
| `--bind` | advertised host, port `9091` | Node runtime bind address; see [Bind address](#bind-address). A fixed numeric port is required when `--wait-online` is non-zero. |
| `--backend` | | Backend to serve; repeatable. |
| `--binary` | `bin/quicbaas-agent` | Binary to upload. |
| `--systemd` | `auto` | `auto`, `yes` or `no` (nohup launcher). |
| `--max-concurrent-jobs` | | Capacity. |
| `--preflight` | | Run the checks only. |
| `--skip-preflight` | | Deploy without the checks. |
| `--local` | | Install on this host with no ssh; see [Local install](#local-install). |
| `--wait-online` | `2m` | Wait for registry and port; `0` skips. |

Steps: preflight; generate an ECDSA P-256 key on the CLI host and have the
server CA sign its CSR (365-day default validity, so the CA sees only the
public key); upload binary, identity, `server-ca.crt` and rendered
`agent.yaml` (0600); install and start the `systemd --user` unit, enabling
lingering, or the nohup launcher; close SSH; wait until the registry shows
the node `running`, `idle` or `ready` **and** the runtime port accepts a
connection (polled every 2s). The preflight checks and their typed errors are
in [user.md](user.md#preflight).

The node certificate is signed by the control plane's own (in-server) issuer
under the fleet-node profile, for client and server authentication: the node
presents it when it enrols and when the control plane dials its node link.
The in-server issuer signs node certificates until the key service offers a
TLS peer profile that signs for both ends. Before anything is uploaded, deploy
checks the issued certificate: it must carry the `clientAuth` and `serverAuth`
extended key usages and the node identity (common name `agent-<host>`). A
certificate that misses any of them stops the deploy with
`FleetNodeCertCheckError`, which names what is missing, and nothing is
installed on the node.

Registration refuses a node whose certificate names the control plane or a
name another registered node of the tenant holds (its certificate's names or
the host it is dialed at): the enrolment answers `409 agent_name_conflict`
(`orchestration.ErrFleetNodeNameTaken`). The same node enrolling again keeps
its own names. A node enrolled before the node link used mutual TLS holds a
certificate without `serverAuth`; deploy it again with `quicbaas fleet deploy`,
or enrol it again with a certificate from the fleet-node profile, and it
registers with the certificate the control plane dials.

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
deploy-key checks.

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
| `fleet undeploy` | `--purge-workspaces` | Remove the install and the registration; the purge refuses `/`, the home directory or an ancestor of it (`PurgeRefusedError`). |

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
sandboxed sessions run; see [worker-image.md](worker-image.md).

## See also

[user.md](user.md) · [api.md](api.md) · [engineering.md](engineering.md)
