# Composition — Architecture

> **Status: NORMATIVE** · Last verified: 2026-12-23

QuicBaaS runs three products in one process: go-qrdb (storage, barrier, users,
tenants, the API servers), go-xkms (keys, certificates, hardware backends) and
its own services. Composition is the code that joins them when the server
starts. It lives in `pkg/server` and `pkg/apimodule`.

## Layers

| Project | Gives the server |
|---|---|
| go-qrdb | The storage node, the storage barrier and first boot, users and tenants, and the REST, gRPC, MCP and Unix socket servers |
| go-xkms | Software and hardware key backends, the certificate authority, seal strategies, PIV, FIDO2 and PKCS#11 factors |
| QuicBaaS | The join between the two, its own service modules, the CLI and the SDK |

go-qrdb does not import go-xkms. It takes hardware support through injected
interfaces, and QuicBaaS supplies them.

### The stack

A solid arrow is an import, linked into the process. A dotted arrow is a network
connection.

```mermaid
flowchart TD
    host["A host program"]
    qb["QuicBaaS"]
    xk["go-xkms"]
    qr["go-qrdb"]
    raft["go-quicraft"]
    luks["go-luks2"]
    enc["go-enclave"]
    tfw["trusted-firmware SDK"]
    remote["a remote xkmsd"]

    host -->|"embedded, or gRPC / REST / QUIC / Unix / MCP"| qb
    qb -->|"one embedded node per process"| qr
    qb -->|"keys, certificates, seal strategies"| xk
    qb -->|"AVR devices"| tfw
    qb -->|"TOTP secrets"| enc
    qb -.->|"SSH keys, only with xkms.url"| remote
    xk -->|"storage"| qr
    xk --> luks
    xk --> enc
    qr -->|"Raft over QUIC"| raft
    qr --> enc
    raft --> enc
    luks --> enc
```

| Consumer | Uses | Embedded | Remote |
|---|---|---|---|
| A host program | QuicBaaS | The SDK's embedded transport | `quicbaasd` over gRPC (the default), REST, QUIC, a Unix socket or MCP |
| QuicBaaS | go-qrdb | One node in each process | Not possible: `qrdb` is a removed config block |
| QuicBaaS | go-xkms | In the process | Only the SSH keys, through `xkms.url` |

A cluster is several `quicbaasd` processes. Each has its own go-qrdb node, and
the nodes replicate to each other with Raft over QUIC.

go-trusted-platform is such a host program. Its
[Stack Architecture](https://github.com/automate-the-things/go-trusted-platform/blob/main/docs/unified-architecture.md)
page draws the whole stack, down to the hardware roots.

## One node per process

Each process runs one embedded go-qrdb node, built in `pkg/server/qrdb_node.go`.
All storage, users, tenants and API servers use that node.
`buildQRDBConfig` maps the QuicBaaS config to the node's config:

| QuicBaaS config | Effect on the node |
|---|---|
| `storage.data_dir` | Data directory. `seal.barrier_dir` is used when it is empty |
| `storage.backend` | `memory`, `file` or `pebble`. An empty or unknown value gives `memory`. `quicbaasd` always sets `pebble` when it starts a server |
| `seal.enabled`, `seal.strategy`, `seal.threshold`, `seal.total_shares` | The barrier seal. A `seal.strategy` other than `auto`, set in the config file or the environment, wins; else the strategy recorded by `quicbaasd init`, which also turns the seal on. With none recorded, `auto` chooses one and an unset key gives `passphrase` |
| `security.require_authz` | Turns authorization on |
| `iam.spiffe_trust_domain` | SPIFFE trust domain |
| `server.*` | Listen address and ports of the REST, gRPC and MCP servers, and the Unix socket. The network servers share one bind address; different `bind_address` values are refused with a `ValidationError` |
| `raft.*` | Cluster settings, see below |

## Injected crypto

`XKMSCryptoOptions` (`pkg/server/crypto_options.go`) turns an
`XKMSCryptoConfig` into go-qrdb server options:

| Field | Meaning | When unset |
|---|---|---|
| `Logger` | Logger | default logger |
| `PINStorage` | Where the default PIN backend stores its data | in memory, lost at restart |
| `PINBackend` | Verifies the PINs that protect the barrier | go-qrdb's software backend: PBKDF2 in FIPS mode, Argon2id otherwise |
| `StrategyFactories` | Seal strategies by ID, added to the defaults | `passphrase` and `none` only |
| `Factors` | Authentication factor plugins | none registered |
| `CeremonyCA` | Issues officer certificates during a ceremony | certificate steps are refused |

It returns `XKMSCryptoError` with the stage that failed.

The daemon fills these in as follows:

- **Seal strategy.** Only the strategy named in the config is registered. A
  hardware strategy is opened once and shared by the node and the PIN backend.
- **Factors.** PIV, PKCS#11, FIDO2 and mTLS plugins are always registered. They serve
  custodian enrollment, not login. The FIDO2 relying party ID is the
  `iam.webauthn` `rp_id`, else the host of the issuer URL, else `localhost`.
- **Ceremony CA.** The node must exist before the certificate authority does, so
  the node receives a late-bound CA. It refuses with
  `CeremonyCAUnavailableError` until the CA is ready.

The backend that stores keys is chosen by the `crypto:` block. See
[engineering.md](engineering.md#crypto-backend-selection-crypto).

### Seal strategies

`tpm2` is always compiled in. `pkcs11`, `awskms`, `gcpkms`, `azurekv` and
`vault` each need the build tag of the same name. A strategy that is not
compiled in stops the start with `StrategyNotCompiledError`; one that cannot be
opened stops it with `StrategyBuildError`. There is no fallback to software.
With `seal.strategy: auto`, a node whose recorded hardware strategy is not
available stays sealed and logs an error that names it.

### Device backends

The `avr` key backend talks to a device over a serial port and needs no build
tag. `quicbaasd` supplies the serial port. A program that embeds the server
through the Go SDK names the backend `quicbaas.KMSBackendAVR`, sets
`KMSConfig.AVR` (`quicbaas.KMSAVRConfig`) and supplies the serial port with
`quicbaas.SetAVRPortOpener`, because the SDK links none. Without a port the
backend fails with `BackendConstructError`. The program reaches the
device-backed `avr-device-id` key through the go-xkms service that `xkms.Get`
returns once the server has started.

| Key | Meaning |
|---|---|
| `kms.avr.device` | Serial device path, required |
| `kms.avr.baud` | Baud rate, 115200 when 0 |
| `kms.avr.key_cn` | Common name of the device key |
| `kms.avr.request_timeout` | Limit for one request |

See the
[AVR device backend](https://github.com/automate-the-things/go-xkms/tree/main/docs/avr-device-backend)
in go-xkms.

## Sealed start

With the `passphrase` strategy the node starts sealed unless the passphrase is
given when the server is built (`server.WithSealPassphrase`). What happens next
depends on the mode:

- `quicbaasd` serves only the barrier, ceremony, first-boot, health and status
  calls until an operator unseals the node. Then the full server starts.
- An embedded server (`server.embedded`) refuses to start with
  `EmbeddedSealedBootError`.

See [Barrier](../barrier/engineering.md#sealed-window).

With the seal disabled, the ceremony and credential services use an in-memory
stack (`buildBootstrapCeremonyServices`). Its state is lost at restart. The
barrier calls use a barrier stored in the `seal` directory under
`storage.data_dir`, which is kept; without a data directory it is in memory too.

## Cluster settings

A cluster node takes its members from `raft.join_addresses`, written as
`id=host:port`. Without them it has one member, itself, at `raft.raft_address`.
An empty `raft.raft_address` is refused.

All nodes of a cluster must use the same `raft.deployment_id`:

```yaml
raft:
  node_id: 1
  deployment_id: 42
  raft_address: "node1:63101"
  join_addresses:
    - "1=node1:63101"
    - "2=node2:63101"
    - "3=node3:63101"
  member_identities:            # on node 1: the other nodes
    - "2=spki:<sha256-hex>"
    - "3=spki:<sha256-hex>"
```

`raft.member_identities` pins the certificate key of every other member. Each
node of a cluster with more than one member needs it. See
[Cluster](../cluster/architecture.md).

When `deployment_id` is not set the node uses `node_id`, or 1 if that is not set
either. Node IDs differ, so set `deployment_id` on every node of a cluster.

Members of a cluster with more than one node talk over mutual TLS. The key and
certificate come from the first of these that is configured: the PEM files,
TPM-attested ACME (`raft.raft_enrollment.acme.enabled`), a hardware node key
(`raft.raft_enrollment.key_backend`). Without any of them the node enrolls
automatically with a software key. A build without `-tags raft` accepts
only PEM files.

## Service modules

QuicBaaS has no API server of its own on the node. It registers service modules
with go-qrdb's API server, in this order:

1. barrier and credential services, embedding and RAG services;
2. `quicbaas`: the QuicBaaS services (`pkg/apimodule`);
3. `xkms`: go-xkms's module;
4. modules supplied by a host program.

When two modules want one route the `xkms` module gives way: QuicBaaS serves
`/api/v1/backups/`, `/api/v1/cluster/status` and `/api/v1/tenants/`
(`XKMSRouteExclusions`), and go-xkms serves the rest of its API.

The `xkms` module serves WebAuthn only when `iam.webauthn` has an `rp_id`, and
`POST /api/v1/auth/login/piv` only when `iam.piv_login` has both `enabled` and
`allow_unattested`.

A QuicBaaS service that is off or still starting answers gRPC `Unavailable`.

Clearing the embedding cache and setting the default embedding provider need
`shared_state:manage` on every transport. See
[Embeddings API](../embeddings/api.md).

## Host module seam

A program that embeds QuicBaaS can add its own service to the same server, with
the same authentication, permissions and audit. It passes a `HostModule` to
`quicbaas.NewServer`:

```go
srv, err := quicbaas.NewServer(cfg, quicbaas.WithModule(&deviceModule{}))
```

`quicbaas.BaseHostModule` gives empty defaults, so a module writes only the
hooks it needs. The types are in `sdk/go/apimodule.go`.

### What each hook reaches

| Hook | Transports |
|---|---|
| `RegisterHTTP` | REST |
| `RegisterGRPC` | gRPC and the Unix socket |
| `RegisterMCP` | MCP |
| `RegisterQUIC` | go-qrdb's QUIC server, which QuicBaaS does not start |

A module is not reachable through the embedded in-process client. The host
program calls its own code directly.

### Rules for routes

- Register each route with `Handle`, which takes the permission, or with
  `HandlePublic` for a route that needs no login. A route put on the router in
  any other way is refused.
- Use paths under `/api/v1/<module>/`. go-qrdb's own first path segments
  (`qrdbReservedRouteSegments` in `pkg/server/module_host.go`, for example
  `/v1`, `/kv` and `/health`) are refused.
- `RegisterHTTP` runs once against a trial router before it runs against the
  real one. It must be repeatable and have no side effects.
- `r.Use` is refused.
- Two patterns that match the same path are a conflict even when their
  parameter names differ: `/devices/{id}` and `/devices/{deviceID}` collide.

These checks run only when a host module is present. They do not look for
conflicts among go-qrdb's future top-level paths.

### Errors

| Error | Returned by | Cause |
|---|---|---|
| `NilHostModuleError` | `NewServer` | The module is nil |
| `UnnamedHostModuleError` | `NewServer` | `Name()` is empty |
| `HostModuleNameConflictError` | `NewServer` | The name is used twice, or is `quicbaas` or `xkms` |
| `HostModuleRouteConflictError` | start | Another module has the route |
| `HostModuleUnregisteredRouteError` | start | A route was not added with `Handle` or `HandlePublic` |
| `HostModuleInvalidRouteError` | start | The router refuses the pattern |
| `HostModuleReservedRouteError` | start | The route is inside a reserved go-qrdb path |
| `HostModuleProbeError` | `NewServer` | The module panicked in the trial registration of its gRPC services or MCP tools |
| `HostModuleRouterInspectionError` | start | The module's routes could not be listed |

The namespace rules for plugins also apply to a host module's gRPC services, MCP
tools, permissions and REST routes. See
[Plugin namespace](../plugin-namespace/README.md).

## QUIC

The SDK's QUIC transport is REST over HTTP/3 on the REST port. go-qrdb also has
a separate QUIC server with its own frame format. The QuicBaaS modules implement
the hook for it, but `quicbaasd` does not start that server and no config key
turns it on.

## See also

- [engineering.md](engineering.md) — the `crypto:` config block
- [Barrier](../barrier/architecture.md)
- [KMS](../kms/architecture.md)
- [Cluster](../cluster/architecture.md)
- [Multi-protocol API](../multiprotocol-api/architecture.md)
