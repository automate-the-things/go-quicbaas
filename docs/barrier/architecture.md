# Barrier — Architecture

> **Status: NORMATIVE** · Last verified: 2026-12-23
> Design, component boundaries and data flow. Feature folder: `docs/barrier/`.

The barrier is go-qrdb's. QuicBaaS runs it in its embedded node, authorises and
audits each call, and forwards it. The barrier model is described in go-qrdb's
[seal documentation](https://github.com/jeremyhahn/go-qrdb/blob/main/docs/seal/README.md) and [sealed window](https://github.com/jeremyhahn/go-qrdb/blob/main/docs/seal/sealed-window.md).
This page covers what QuicBaaS adds.

## Components

| Concern | Where | Notes |
|---|---|---|
| REST handlers | `pkg/api/rest/handlers_barrier.go`, `handlers_tenant_barrier.go` | Request types are aliases of go-qrdb's, except `/api/v1` enable-encryption and seal |
| gRPC handlers | `pkg/api/grpc/handler_barrier.go`, `handler_tenant_barrier.go` | Also serve the Unix socket |
| MCP tools | `pkg/api/mcp` | `qrdb_barrier_*` and `qrdb_tenant_barrier_*` |
| Service facade | `pkg/service/barrier_service.go` | One facade for REST, gRPC and MCP |
| go-qrdb's own gRPC service | `pkg/server/qrdb_barrier_servicer_proxy.go`, `grpc_qrdb_service.go` | Serves `qrdb.v1.QRDBService` to the Go SDK |
| Seal strategies | `pkg/server/seal_*.go` | Build go-xkms strategies from `seal.*` |
| Sealed window | `pkg/server/sealed_window.go`, `pkg/api/sealedwindow` | What is served while sealed |
| CLI | `cmd/quicbaas/barrier.go` | Uses `Security().Barrier()` |
| Offline initialisation | `cmd/quicbaasd/init.go` | `quicbaasd init` |

## What the facade checks

The facade forwards to go-qrdb's `BarrierClient`, and adds these checks:

- Seal needs the Security Officer PIN when one is set.
- Initialise with PINs is refused when the barrier exists or a PIN is set.
- Initialise with another strategy than the configured one is refused.
- Initialise without PINs on an existing barrier succeeds and changes nothing.
- Enable-encryption for a tenant is refused when the caller is bound to another
  tenant.

Enable-encryption goes to the embedded node's `EncryptionMigrator`, not to the
`BarrierClient`.

go-qrdb's own surface, `qrdb.v1.QRDBService` and `/v1/barrier` on a booted node,
does not go through the facade. An initialise there names no strategy that the
server checks, and it also succeeds without a change when the barrier exists.

## Boot

1. The strategy is an explicit `seal.strategy`, else the one `quicbaasd init`
   recorded in the data directory, else the default.
2. With a hardware or cloud strategy, `auto` on a node with a provisioned TPM
   included, or with a passphrase that an embedding program supplies, the node
   unseals itself and boot goes on. The daemon reads no passphrase.
3. Otherwise the daemon opens its listeners on `server.sealed_bind_host`
   (default `127.0.0.1`) and serves only the sealed window. After an unseal on
   any transport it completes the boot on the normal addresses.

With `seal.enabled: false` there is no encryption at rest and no sealed window
at boot. The barrier verbs then work on a separate barrier under
`<storage.data_dir>/seal`; once that one is initialised and sealed, every
transport serves only the sealed window until it is unsealed. A strategy other
than `none` that `quicbaasd init` recorded switches the seal on, unless
`seal.strategy` is set explicitly.
Configuration keys are in [engineering.md](engineering.md#configuration).

## Per-tenant barrier

A tenant admin reaches their own tenant's barrier (init, unseal, unseal-share,
seal, status, enable-encryption) through the QuicBaaS front door, because the
embedded go-qrdb node is in-process and has no listener of its own.

- **The logic is go-qrdb's.** QuicBaaS adds no seal logic: it authorizes,
  audits and forwards.
- **One facade.** `service.TenantBarrierServicer`
  (`pkg/service/tenant_barrier_service.go`) forwards to the embedded node's
  tenant client. Request and
  response types are the go-qrdb SDK's, re-exported in `sdk/go`; none is
  redeclared here.
- **Every transport delegates to it**: REST under
  `/api/v1/tenants/{tenant_id}/barrier/*` (`pkg/api/rest/handlers_tenant_barrier.go`),
  gRPC `quicbaas.tenant.v1.TenantBarrier` (`pkg/api/grpc/handler_tenant_barrier.go`)
  and MCP (`pkg/api/mcp/tools_tenant_barrier.go`). See [api.md](api.md).
- **Authorization** is the `tenant_barrier` family in every transport's
  table (below). The caller must administer the named tenant, and the named
  tenant must not be the system tenant; go-qrdb checks the same on its side.
- **Audit** records the operation and the tenant, never a share or a
  passphrase. Share material passes straight through and is never buffered or
  logged.
- **Init is an explicit step after tenant creation**, as go-qrdb models it,
  so tenant CRUD does not depend on seal state. A cryptographic tenant barrier
  needs a storage volume pool on the embedded node (`tenant_barrier_volume_pool`,
  [iam/engineering.md](../iam/engineering.md)); without one go-qrdb's
  `volume pool not configured` error is returned unchanged.

Rejected alternatives:

| Alternative | Why not |
|---|---|
| A generic relay forwarding any go-qrdb wire frame to the embedded node | It bypasses the service facade, so authorization, ABAC and audit would not apply uniformly to an unseal path, and it would differ from every other barrier surface |
| Barrier logic in QuicBaaS | go-qrdb owns barriers; composition is one-way |

## Authorization

Each transport maps each operation to one permission and denies an operation
with no mapping. The permissions are the same on `/api/v1`, on the QuicBaaS gRPC
services and on MCP. go-qrdb's own `/v1/barrier` routes and
`qrdb.v1.QRDBService` name `seal:*` permissions for status, initialize, unseal
and seal; see [api.md](api.md#transport-matrix).

| Operation | Permission |
|-----------|------------|
| status | `tenant_barrier:status` |
| initialize | `tenant_barrier:init` |
| unseal | `tenant_barrier:unseal` |
| seal | `tenant_barrier:seal` |
| enable-encryption (system) | `seal:enable_encryption` |
| enable-encryption (tenant) | `tenant_barrier:enable_encryption` |
| unseal-share / unseal-shares | `barrier:unseal-share` |
| rekey | `seal:rekey` |
| recovery generate / delete | `seal:generate_recovery` |
| recovery recover | `seal:recover_with_keys` |
| recovery status | `seal:status` |
| root-token | `seal:bootstrap` |

The maps are `pkg/api/grpc/authz_mapping.go`, `pkg/api/mcp/authz_qrdb.go` and
`pkg/api/rest/routes_permissions_generated.go`. MCP has no prefix rule for
`qrdb_barrier`, so a new tool without a mapping is denied. While sealed there is
no permission check; the allowlist of the sealed window is the control.

## Trust boundaries

- A passphrase, PIN or share enters over a transport and is wiped after use where
  the code owns the bytes. go-qrdb's PIN check takes a string, which cannot be
  wiped.
- Hardware protects the root key only. The bulk encryption of data is AES-256-GCM
  in software, and no configuration key moves it to hardware.
- `quicbaasd init` accepts only `none`, `passphrase` and `shamir`. A hardware
  strategy is refused there with `UnsupportedBarrierStrategyError`.

## What it does not do

- It has no seal service, seal manager or cryptography of its own.
- It has no QUIC listener of its own: QUIC is the REST routes over HTTP/3; see
  [api.md](api.md).
- It does not convert a data directory between strategies, except from `none` to a
  keyed strategy with enable-encryption.
