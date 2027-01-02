<!--
Copyright (c) 2025 Jeremy Hahn
Copyright (c) 2025 Automate The Things, LLC
SPDX-License-Identifier: AGPL-3.0-or-later
-->

# Barrier — API

> **Status: NORMATIVE** · Last verified: 2026-12-23
> The capability on every transport, with permissions. Feature folder: `docs/barrier/`.

## Transport matrix

Unix is gRPC over a Unix socket, so its column equals gRPC. QUIC is the
REST route over HTTP/3 on the REST port, served when TLS is configured; see
[multiprotocol-api](../multiprotocol-api/architecture.md#quic-sdk-client-only). A node that
starts sealed serves REST over TCP only until it is unsealed, so QUIC does not
reach it in that time.

REST paths are under `/api/v1/barrier`; the same paths are served under
`/v1/barrier`, by go-qrdb's own handlers once the node has booted. gRPC methods are on `quicbaas.barrier.v1.Barrier`. The SDK column
is the method on `Security().Barrier()`, on every transport and embedded.

| Capability | REST | gRPC / Unix | QUIC | MCP tool | SDK, embedded included | Permission |
|---|---|---|---|---|---|---|
| Status | `GET /status` | `BarrierStatus` | as REST | `qrdb_barrier_status` | `BarrierStatus` | `tenant_barrier:status` |
| Unseal | `POST /unseal` | `BarrierUnseal` | as REST | `qrdb_barrier_unseal` | `BarrierUnseal` | `tenant_barrier:unseal` |
| Seal | `POST /seal` | `BarrierSeal` | as REST | `qrdb_barrier_seal` | `BarrierSeal` | `tenant_barrier:seal` |
| Generate recovery keys | `POST /recovery/generate` | `BarrierRecoveryGenerate` | as REST | `qrdb_barrier_recovery_generate` | `BarrierGenerateRecoveryKeys` | `seal:generate_recovery` |
| Delete recovery keys | `DELETE /recovery` | `BarrierRecoveryDelete` | as REST | `qrdb_barrier_recovery_delete` | `BarrierDeleteRecoveryKeys` | `seal:generate_recovery` |
| Recovery status | `GET /recovery/status` | `BarrierRecoveryStatus` | as REST | `qrdb_barrier_recovery_status` | `BarrierHasRecoveryKeys` | `seal:status` |
| Enable encryption | `POST /enable-encryption` | `BarrierEnableEncryption` | as REST | `qrdb_barrier_enable_encryption` | `BarrierEnableEncryption` | `seal:enable_encryption` |

The permission column holds for `/api/v1/barrier`,
`quicbaas.barrier.v1.Barrier` and the MCP tools. go-qrdb's own surface, that is
`/v1/barrier` on a booted node and `qrdb.v1.QRDBService`, names three of them
differently:

| Capability | Permission on go-qrdb's surface |
|---|---|
| Status | `seal:status` |
| Unseal | `seal:unseal` |
| Seal | `seal:seal` |

The system barrier has no initialise route on any transport: go-qrdb brings it up
only through the init ceremony (`quicbaasd init`, or `quicbaas init initialize`
in the sealed window) and refuses a separate initialise. The share unseal, rekey,
recover-with-keys and root-token operations left with the go-qrdb operations
they served.

The Go SDK's gRPC and Unix transports call go-qrdb's own service,
`qrdb.v1.QRDBService`, which quicbaasd serves on the same listener.

A tenant's own barrier is served under
`/api/v1/tenants/{tenant_id}/barrier/*`, by
`quicbaas.tenant.v1.TenantBarrier` and by the `qrdb_tenant_barrier_*` tools; see
[multi-tenancy/api.md](../multi-tenancy/api.md). The initialisation ceremony is in
[bootstrap/api.md](../bootstrap/api.md).

## Credentials in a REST body

| Field | On the wire |
|---|---|
| `secret` (unseal) | base64 |
| `passphrase` (enable-encryption, tenant init) | base64 |
| `key` (tenant unseal) | base64 |
| `share`, `shares` (tenant barrier) | plain text; a share is already printable |

- Always encode. A value that is not base64 is refused with `400` and "barrier
  credential must be base64-encoded bytes". The message names no field and
  repeats no input.
- A raw passphrase that happens to be valid base64, such as `password`, is
  **not** refused. It decodes to other bytes, and a tenant barrier
  initialised that way has a barrier whose passphrase is not the one you typed.
- `GET /status` decodes into go-qrdb's `BarrierStatusResponse`.

On `quicbaas.barrier.v1.Barrier`, gRPC declares every secret and PIN
as `bytes`. `quicbaas.tenant.v1.TenantBarrier` declares `key` and
`passphrase` as `bytes`, and `share` and `shares` as `string`. An MCP tool
argument is a JSON string, which the server converts to bytes.

## Answers

- Unseal, seal, delete and `/api/v1` enable-encryption answer `204`. The others,
  `/v1` enable-encryption included, answer `200` with a body.
- No call returns a share or a recovery key. `recovery/generate` returns the
  numbers and how many were sealed to officers.
- `initialized_at` is RFC 3339: with nanoseconds from QuicBaaS's own handlers,
  in whole seconds from `/v1/barrier/status` on a booted node.
- Recovery status is `has_keys` on REST and `has_recovery_keys` on gRPC and MCP.
  Each is the field go-qrdb's client for that transport reads.

## Seal and the SO PIN

When the server has a PIN backend with a Security Officer PIN set, seal needs
that PIN. A missing or wrong PIN is refused (`403` on REST, `PermissionDenied`
on gRPC) and the barrier stays unsealed. With no SO PIN set, an empty request
seals.

| Surface | Where the PIN travels |
|---|---|
| REST | body `{"so_pin": "..."}` |
| gRPC, Unix: `quicbaas.barrier.v1.Barrier/BarrierSeal` | `so_pin` field |
| gRPC, Unix: `qrdb.v1.QRDBService/BarrierSeal` | `x-qrdb-so-pin` metadata, else the `so_pin` field |
| MCP | `so_pin` argument |
| Go SDK | bound to the context with `WithSOPIN` |
| CLI | `--so-pin-stdin`, then the environment; there is no `--so-pin` (#226) |
| TypeScript SDK | `barrier.seal({ so_pin })`; `SOPINRequiresTLSError` without TLS |

## Enable encryption: two REST shapes

| | `/api/v1/barrier/enable-encryption` | `/v1/barrier/enable-encryption` |
|---|---|---|
| Target field | `target_strategy` | `strategy` |
| Scope | system barrier; a body `tenant_id` is refused with `400` | body `tenant_id`; empty is the system barrier |
| Success | `204` | `200` with `status` `migration_started` and `scope` `system` or `tenant` |
| Used by | direct callers | the Go SDK, the CLI and the TypeScript SDK |

gRPC and the per-tenant REST route also name the target `target_strategy`. The
MCP tools `qrdb_barrier_enable_encryption` and
`qrdb_tenant_barrier_enable_encryption` take `strategy` only: a call that names
only `target_strategy` is refused with "strategy is required" (#1465).

Other fields on both: `mechanism` (`swap` default, `in-place`), `availability`
(`online` default, `quiesced`), `passphrase`, `shamir_threshold`,
`shamir_total`.

On `/v1` a booted node requires `seal:enable_encryption` for both scopes. The
answer comes after at most 750 ms: a refusal inside that time is an error
answer, a later failure is only logged. Poll `GET /v1/barrier/status` to see the
strategy change.

A sealed node refuses enable-encryption on both paths.

## Route ownership

go-xkms also has `/api/v1/barrier/*` routes, for its own barrier. It does not
register them when QuicBaaS hosts it, so the path always reaches the QuicBaaS
handler and the node's barrier. A test fails if go-xkms registers those routes
again.
