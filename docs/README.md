# QuicBaaS Documentation

> **Status: NORMATIVE** · Last verified: 2026-12-23

The index of the feature documentation. Conflicts with this document are
defects.

Every feature in [SPEC.md](SPEC.md) that needs more than its SPEC row has a
folder here. A folder holds only files that have content. There is one
roadmap, [ROADMAP.md](../ROADMAP.md), and one specification,
[SPEC.md](SPEC.md). New features get a folder; do not add a flat `.md` at the
`docs/` root.

`ls docs/*/architecture.md | wc -l` counts the folders with an architecture
page: 46.

These directories are not feature folders:

| Directory | What it holds |
|---|---|
| [deployment/](deployment/) | Operational guides: Kubernetes manifests and the production checklist |
| [testing/](testing/) | Contributor guides for running the test suites |
| [release/](release/) | What must be true of the tree before it is published |
| [reference/](reference/) | A copy of each industry standard the code implements, with its [index](reference/README.md) |
| [plans/](plans/) | Plans for work that is not built |

[threat-model.md](threat-model.md) is the threat model.

## Features

### Application layer

| Feature | What it is |
|---|---|
| [orchestration/](orchestration/) | The orchestration engine: agent sessions, their event log and attach, backends and inference, jobs and runners, workflows, tasks, container trust and sandboxing |
| [agent-fleet/](agent-fleet/) | The agent fleet: remote and embedded fleet nodes, mTLS enrollment, heartbeat and recovery, `fleet serve` and `fleet deploy`, the node sandbox, the worker image |
| [software-factory/](software-factory/) | The Software Factory on the engine: how projects, accounts and the SDLC module fit together, the agent catalog, prompt sets, admission and workspace storage |
| [accounts/](accounts/) | Pooled provider accounts, the spend cap, cost enforcement and job admission |
| [sdlc/](sdlc/) | The SDLC module: a labelled forge issue becomes a branch, a pull request, a review and a merge |
| [projects/](projects/) | Projects: the tenant record that ties a repository, a git identity, a workspace and fleet-node roles together |
| [messaging/](messaging/) | Channels, pub/sub, delta publishing, deduplication |
| [scheduler/](scheduler/) | Job scheduling: cron and delayed jobs, leader-elected execution |
| [cache/](cache/) | L1 in-memory cache with an optional L2 Redis cache |
| [rag/](rag/) | Retrieval-augmented generation: chunking, ranking, context assembly |
| [embeddings/](embeddings/) | Embedding providers: Ollama, OpenAI, Voyage, LM Studio |
| [ollama/](ollama/) | The Ollama client: embeddings, chat, model inventory, health |
| [iam/](iam/) | Identity: users, roles, groups, tenants, sessions, MFA, WebAuthn, GDPR |
| [identity-provider/](identity-provider/) | What an identity provider implements and what the host keeps |
| [identity-refactor/](identity-refactor/) | Sessions, factors, RBAC and the login handlers in `pkg/iam`, and what go-qrdb holds |
| [oauth2-oidc/](oauth2-oidc/) | OAuth 2.1 / OIDC provider, MCP authorization, external IdP federation, DPoP |
| [authorization/](authorization/) | RBAC through go-qrdb's decision point, plus the ABAC attribute overlay |
| [audit-logging/](audit-logging/) | The audit trail: recording, querying, signing |
| [multi-tenancy/](multi-tenancy/) | Tenant lifecycle and per-tenant barriers |
| [parameter-store/](parameter-store/) | Tenant configuration parameters |
| [object-storage/](object-storage/) | Tenant object storage: backends, tiering, replication, catalog |
| [state-backend/](state-backend/) | The OpenTofu `http` state backend: state in object storage, its lock in go-qrdb |
| [observability/](observability/) | Health, liveness, readiness, metrics, logging, tracing |

### Composed stack

| Feature | What it is |
|---|---|
| [composition/](composition/) | The composer: building go-xkms adapters and injecting them into go-qrdb |
| [multiprotocol-api/](multiprotocol-api/) | The API server and the transport model: start here to see how a capability reaches each transport |
| [go-sdk/](go-sdk/) | The Go SDK, the entry point for the whole stack |
| [mcp-server/](mcp-server/) | The Model Context Protocol server: tools filtered by the caller's permissions |
| [desktop-gui/](desktop-gui/) | The Wails desktop application and the embedded web UI |
| [data-services/](data-services/) | KV, DAO, collections, transactions, batch, sharding, storage engine |
| [vector/](vector/) | Vector namespaces, search, indexing |
| [timeseries/](timeseries/) | Time-series write and query, retention |
| [cluster/](cluster/) | Raft consensus, membership, discovery, rebalancing, node operations |
| [service-registry/](service-registry/) | Tenant service discovery: lease-backed registration, resolve, ordered watch |
| [kms/](kms/) | Key management and cryptographic operations |
| [data-encryption-keys/](data-encryption-keys/) | DEK lifecycle, rotation, re-encryption, the safety interlock |
| [secrets/](secrets/) | The secrets engine, dynamic secrets, secret-reference resolution |
| [credentials/](credentials/) | Credential storage and lifecycle |
| [barrier/](barrier/) | The system barrier: init, unseal, seal, rekey, recovery, Shamir custody |
| [certificate-authority/](certificate-authority/) | How the go-xkms CA, ACME and trust services are reached: transports, permissions, CLI |
| [ssh/](ssh/) | Server-held SSH keys, known hosts, authorized keys |
| [bootstrap/](bootstrap/) | First-boot ceremony and trust bootstrap |
| [attestation/](attestation/) | The attestation verifier: endorsements, reference values, TPM quote appraisal, statement and chain verification |
| [backup-restore/](backup-restore/) | Backup to object storage, restore, scheduling |
| [codec/](codec/) | Serialization |
| [security-hardening/](security-hardening/) | FIPS mode, TLS posture, ingress binding, the hardening baseline |
| [signal-bridge/](signal-bridge/) | The go-signal bridge (build-tag gated) |
| [websocket/](websocket/) | The WebSocket server package; see the note below |
| [errors/](errors/) | Error conventions: qrdb-coded sentinels, why `errors.Is` over-matches them, and the guard |

### Service plane and unit containers

| Feature | What it is |
|---|---|
| [service-plane/](service-plane/) | The trusted service plane: signed, measured services on fleet nodes |
| [service-policy/](service-policy/) | The policy model: what a policy document is, who it applies to, where it is enforced |
| [service-jobs/](service-jobs/) | Units that run to completion: completions, parallelism, retry limit, schedule |
| [service-scale/](service-scale/) | A replica count or one instance per node for a service |
| [native-descriptor/](native-descriptor/) | The signed service manifest, the deployment descriptor the service plane stores |
| [reverse-proxy/](reverse-proxy/) | One reverse proxy for the HTTP routes a service declares, with a certificate for each host |
| [unit-composition/](unit-composition/) | A unit: one sandbox holding several containers |
| [unit-config/](unit-config/) | Configuration and secrets for unit containers, resolved at launch |
| [unit-health/](unit-health/) | Probes and restart policy for unit containers |
| [unit-identity/](unit-identity/) | A unit instance's x509-SVID and the secrets it references |
| [unit-isolation/](unit-isolation/) | The isolation class of a unit, a node or a confidential VM of its own, and whose node it runs on |
| [image-encryption/](image-encryption/) | Encrypted images, pulled inside the node agent's boundary |
| [kubernetes-cri/](kubernetes-cri/) | The Kubernetes CRI served by the node agent |
| [kubernetes-build-tag/](kubernetes-build-tag/) | The `kubernetes` build tag that gates every Kubernetes-specific part |

### Plugins

| Feature | What it is |
|---|---|
| [plugin-host/](plugin-host/) | The extension host, the one front door for every plugin surface |
| [plugin-manifest/](plugin-manifest/) | The plugin manifest, `plugin.yaml`, and the signed package |
| [plugin-kit/](plugin-kit/) | The kit for building a plugin |
| [plugin-lifecycle/](plugin-lifecycle/) | Install, enable per tenant or for the system, upgrade |
| [plugin-admission/](plugin-admission/) | Trust in a plugin: signature, measurement, isolation class and grant |
| [plugin-capabilities/](plugin-capabilities/) | What a plugin may hold: requested by it, approved by a tenant administrator |
| [plugin-catalog/](plugin-catalog/) | The tenant-visible list of installed and available packages |
| [plugin-namespace/](plugin-namespace/) | The names reserved for plugins |
| [plugin-call-context/](plugin-call-context/) | What a plugin may do when it acts for a user |
| [plugin-commands/](plugin-commands/) | CLI commands a plugin declares in its manifest |
| [plugin-conformance/](plugin-conformance/) | The command that checks a built package against the contracts |
| [plugin-data/](plugin-data/) | A plugin's data in the enabling tenant's store |
| [plugin-egress/](plugin-egress/) | Outbound traffic only to approved destinations |
| [plugin-events/](plugin-events/) | Change feeds per kind and per granted prefix |
| [plugin-kinds/](plugin-kinds/) | Declarative kinds a plugin registers |
| [plugin-metering/](plugin-metering/) | Usage dimensions a plugin reports |
| [plugin-observability/](plugin-observability/) | Logs, metrics and traces of plugin units, and per-plugin call counts |
| [plugin-providers/](plugin-providers/) | Network-protocol providers supplied by plugins |
| [plugin-revocation/](plugin-revocation/) | The signed deny list of publishers, digests and versions |
| [plugin-secrets/](plugin-secrets/) | Provider credentials kept in the tenant's secret store |
| [plugin-ui/](plugin-ui/) | How a plugin's screens reach a user |

## Three things a new reader should know

1. **HTTP/3 is REST on the REST port, not a separate listener.** go-qrdb's
   REST server, on which QuicBaaS mounts its routes, also serves them over
   HTTP/3. The SDK's `quic` transport (`sdk/go/transport/quic`) wraps
   `*rest.Transport` and swaps only the HTTP client for an `http3.Transport`.
   No non-test code under `pkg/` or `cmd/` builds an `http3.Server`, and
   `quicbaasd` has no QUIC port flag.
   Detail: [multiprotocol-api/architecture.md](multiprotocol-api/architecture.md).

2. **The WebSocket server is not mounted on any listener.**
   Nothing outside `pkg/api/websocket` imports it, so `quicbaasd` does not
   accept WebSocket upgrades. Detail: [websocket/api.md](websocket/api.md).

3. **An environment variable works only where the code reads it.** A
   `QUICBAAS_*` variable takes effect when `applyEnvironmentOverrides` in
   `pkg/config/loader.go` reads it or when `pkg/config` binds it with
   `BindEnv`. Any other `QUICBAAS_*` variable is ignored. Each feature's
   `engineering.md` says which settings are file-only. A value that does not
   parse (a port that is not an integer, a duration `time.ParseDuration`
   rejects, a boolean other than `true`/`1`/`yes`/`on` or
   `false`/`0`/`no`/`off`) fails `Loader.Load` with
   `config.InvalidEnvValueError`, which names the variable. `quicbaasd`
   parses some variables itself with the same rules:
   `QUICBAAS_SERVER_{WRITE,READ,IDLE}_TIMEOUT`, `QUICBAAS_SERVER_SHARDS`,
   `QUICBAAS_SERVER_ENTITY_SHARD_PINS`, `QUICBAAS_ENABLE_SCHEDULER`,
   `QUICBAAS_{TIMESERIES,VECTOR,BACKUP}_ENABLED`,
   `QUICBAAS_RAFT_JOIN_ADDRESSES` and `QUICBAAS_RAFT_MEMBER_IDENTITIES`.

## Where the transports are documented

The transport model is described once, in
[multiprotocol-api/architecture.md](multiprotocol-api/architecture.md). Each
feature's `api.md` lists its operations per transport. The permission each
REST route needs is in `pkg/api/rest/routes_permissions_generated.go`.

## Quick start

```bash
# Start a server with REST, gRPC and a Unix socket.
quicbaasd start --http-port 8443 --grpc-port 9443 \
  --unix-socket /tmp/quicbaas.sock --data-dir ./data

# Key-value.
quicbaas --address /tmp/quicbaas.sock data put users user1 '{"name":"Alice"}'
quicbaas --address /tmp/quicbaas.sock data get users user1

# Vector search.
quicbaas --address /tmp/quicbaas.sock vector namespace create embeddings --dimension 3
quicbaas --address /tmp/quicbaas.sock vector upsert embeddings doc1 --vector "0.1,0.2,0.3" --metadata title=Doc
quicbaas --address /tmp/quicbaas.sock vector search similar embeddings --vector "0.1,0.2,0.3" --k 10
```

A new server must be initialized and unsealed first; see
[bootstrap/](bootstrap/) and [barrier/](barrier/). Each folder's `user.md`
has its own getting-started steps.

## Contributing to these docs

- A pull request that changes a feature's behaviour also changes its folder.
- For shipped work, where a document contradicts the code, the document is
  wrong. Fix it to the name the code uses. Never create an identifier to make
  a document true.
- For new work, the document is written in the same pull request as the code.
- Check every Go identifier, path, CLI verb and config key in this repository
  before writing it down.
- These folders publish. Write no internal address, host name, workstation
  path or internal issue reference. Use `kms.example.com`,
  `https://git.example.com`, `<install-dir>` and `$XDG_CONFIG_HOME/...`.
- Update the `Last verified:` stamp only after checking the claims.
