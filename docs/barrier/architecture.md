# Barrier — Architecture

> **Status: NORMATIVE** · Last verified: 2026-10-15
> Design, component boundaries and data flow. Feature folder: `docs/barrier/`.

QuicBaaS imports the barrier subsystem from go-qrdb rather than
duplicating it. The canonical reference for the barrier model lives at:

- go-qrdb/docs/seal/sealed-window.md — sealed-window endpoint allowlist, REST + gRPC contract, format-version sentinel, pre-host listener boot sequence.

This page documents only the QuicBaaS-specific deltas.

## QuicBaaS-side surface

| Concern | Where it lives | Notes |
|---------|----------------|-------|
| REST routes | `pkg/api/rest/handlers_{barrier,ceremony,bootstrap}.go` | Mirrors go-qrdb's path layout under `/api/v1/{barrier,init,bootstrap}/*`. The legacy `/api/v1/seal/*` paths are removed (#1559). |
| Service facade | `pkg/service/{barrier,ceremony}_service.go` | Thin wrappers that delegate to go-qrdb's `BarrierClient` / `CeremonyClient`. Enable-encryption is embedded-node-driven: the service layer dispatches to `s.qrdbNode` (wired as an `EncryptionMigrator`), NOT the qrdb `BarrierClient` transport. |
| Barrier owner | go-qrdb | go-quicbaas has no seal service, seal manager or strategy adapter of its own. The barrier is go-qrdb's `BarrierClient`, reached through `Security().Barrier()` and served over gRPC by `pkg/server/qrdb_barrier_servicer_proxy.go` (#1650). |
| CLI verbs | `cmd/quicbaas/{barrier,init,bootstrap}.go` | Mirror `xkmsctl` verb-for-verb. The `quicbaas seal …` alias is removed (#1559). |
| Daemon CLI | `cmd/quicbaasd/init.go` | Mirrors `xkmsd init` — the `--barrier-strategy`, `--shares`, `--threshold`, `--so name:KIND:path`, `--trusted-ca` flag set is identical. |
| Frontend | `cmd/quicbaas/frontend/src/views/security/{Barrier,Ceremony,Bootstrap}View.svelte` | Strategy-aware UX (disabled / software / shamir / tpm2 / pkcs11 / *kms / auto). Replaces `SealView.svelte`. |
| TS SDK | `sdk/typescript/src/{types,interfaces,rest,factory}.ts` | `Barrier*` / `Ceremony*` / `Bootstrap*` types and interfaces. There is no `SealClient`, `client.seal` accessor or `Seal*` type; callers use `client.barrier` (#1650). |

## Per-tenant barrier

A tenant admin reaches their own tenant's barrier (init, unseal, unseal-share,
seal, status, enable-encryption) through the QuicBaaS front door, because the
embedded go-qrdb node is in-process and has no listener of its own.

- **The logic is go-qrdb's.** QuicBaaS adds no seal logic: it authorizes,
  audits and forwards.
- **One facade.** `service.TenantBarrierServicer`
  (`pkg/service/tenant_barrier_service.go`) forwards to the embedded node's
  tenant client, the system barrier's service one scope down. Request and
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

## YAML configuration

```yaml
barrier:
  enabled: true
  strategy: shamir          # disabled|software|shamir|tpm2|pkcs11|awskms|gcpkms|azurekv|vault|auto
  shamir:
    threshold: 2
    total_shares: 3
  credential_strategy: barrier
```

When `barrier.enabled: false`, the daemon runs without encryption-at-rest
and the sealed-window middleware is not installed.

### `auto` strategy + the `BackendResolver`

The `auto` sentinel is hardware-prefer: the canonical strategy resolver
(`resolveBarrierStrategy` → `resolveEffectiveSealStrategy`, `pkg/server`) defers
the hardware decision to `buildHardwareSealStrategies`, which uses the same
one-time, non-provisioning `BackendResolver` TPM probe as the
[`crypto:` block](../composition/engineering.md). A provisioned, seal-capable TPM is
selected; anything else (fresh, inaccessible, or non-seal-capable TPM) falls back
to the software strategy cleanly. The empty string and the `passphrase`/`software`
default are returned unchanged — only explicit `auto` triggers detection.

This selects the **root-key seal** only. The two barriers in a `quicbaasd` process
(the embedded qrdb node barrier and the quicbaas data-plane barrier) both seal
their root key via the configured strategy, but their per-epoch bulk AEAD stays
**software AES-256-GCM** by design (the `crypto.subsystems.barrier_aead` resolver
returns nil for both `software` and `tpm2`). The hardware boundary is the seal,
not the per-block crypto — the envelope-encryption model. See
[Crypto Backend Selection](../composition/engineering.md) and
[Seal/Unseal](engineering.md).

## Authorization (per-operation, all transports)

Barrier operations are authorized **per operation** on every transport,
aligned to go-qrdb's gRPC canon. The service facade
(`pkg/service/barrier_service.go`) is pure delegation to the qrdb SDK
`BarrierClient` and performs **no** authorization — the transport-level
PEP map is the only request-time gate, so each transport maps every
barrier operation to its exact permission and default-denies anything
unmapped:

| Operation | Permission |
|-----------|------------|
| status | `tenant_barrier:status` |
| initialize | `tenant_barrier:init` |
| unseal | `tenant_barrier:unseal` |
| seal | `tenant_barrier:seal` |
| enable-encryption (system) | `seal:enable_encryption` |
| enable-encryption (tenant) | `tenant_barrier:enable_encryption` |
| shamir initialize | `seal:initialize_shamir` |
| quorum begin / quorum submit | none: the quorum round checks each holder's factor; on gRPC an unsealed node also asks for an authenticated identity |
| rekey | `seal:rekey` |
| recovery generate / delete | `seal:generate_recovery` |
| recovery recover | `seal:recover_with_keys` |
| recovery status | `seal:status` |
| root-token | `seal:bootstrap` |

Transport gates:

- **gRPC** — `pkg/api/grpc/authz_mapping.go` (the canon).
- **QUIC** — `pkg/api/quic/handler_authz_qrdb.go`: `OpBarrier` is
  sub-op-aware; the gate inspects `payload[0]` and resolves the
  permission from `barrierSubOpPermissions`. Empty payload or an unknown
  sub-op is denied before dispatch.
- **MCP** — `pkg/api/mcp/authz_qrdb.go`: each `qrdb_barrier_*` tool has
  an exact mapping; there is deliberately **no** `qrdb_barrier` prefix
  catch-all, so a future barrier tool added without a mapping fails
  closed.
- **REST** — `pkg/api/rest/authz_pep_mapping.go`: the single-source
  `barrierGranularOps` table generates suffix rules for both the
  `/api/v1/barrier` and `/v1/barrier` mounts and is shared by the
  validator PEP and the default-deny scope gate
  (`authz_default_deny.go`). The legacy `/api/v1/seal/*` routes are
  removed (#1559).

Guard tests enforce bidirectional set equality between each transport's
barrier dispatch surface and its permission table
(`handler_barrier_authz_guard_test.go`, `authz_qrdb_test.go`,
`authz_barrier_granular_test.go`), so adding a barrier operation without
an explicit permission mapping fails CI.

## Entitlement-Denied Error Mapping

Enable-encryption operations validate tenant quotas and entitlements via
the embedded qrdb node. Quota/entitlement violations are mapped to HTTP
status codes across all transports:

| Error | HTTP Status | Transport path | Notes |
|-------|-------------|-----------------|-------|
| `ErrSharedBarrierImmutable` (barrier is shared, not per-tenant) | 403 Forbidden | all | Tenant cannot enable encryption on a shared barrier |
| `EntitlementError` (barrier mode not in `AllowedBarrierModes`) | 403 Forbidden | all | Tenant's entitlements deny the requested barrier mode |
| `ErrMigrationInProgress` | 409 Conflict | all | Another enable-encryption migration is in flight for this tenant |
| `ErrMigrationSourceNotNone` (barrier not in `none` state) | 409 Conflict | all | Only migration from `none` to keyed is supported; barrier already encrypted |
| `ErrMigrationProviderUnavailable` | 501 Not Implemented | all | Storage barrier provider (e.g., cloud KMS, HSM) is unreachable |
| Invalid mechanism/availability/strategy | 400 Bad Request | all | Request fields do not match configured barrier provider |
| Invalid passphrase/shamir target parameters | 400 Bad Request | all | E.g., `shamir_threshold > shamir_total` or passphrase empty for keyed strategy |

When `barrier.enabled: true`, the daemon:

1. Builds the seal sub-store (`<data-dir>/seal/`).
2. Writes / validates the format-version sentinel
   (`__sys/barrier_format_version`). Pre-encfs data dirs are rejected
   with `seal.ErrLegacyDataDir`.
3. Constructs `*seal.StorageBarrier` from the configured strategy chain.
4. If sealed at boot, runs the pre-host listener serving only the
   allowlist (`/v1/health`, `/v1/barrier/*`, `/v1/init/*`,
   `/v1/bootstrap/*`). These sealed-phase listeners bind
   `server.sealed_bind_host` (default `127.0.0.1`), not `server.host`;
   remote Shamir officer ceremonies require an explicit opt-in via
   `QUICBAAS_SERVER_SEALED_BIND_HOST=0.0.0.0`. Post-unseal listeners
   keep the normal `server.host` / `bind_address` resolution.
5. After unseal, opens the data-plane Pebble through the encrypting
   `vfs.FS`, builds the full service graph, and starts the multi-protocol
   server.

## Migration

There is **no in-place upgrade** from a pre-encfs data directory.
Operators must export their data, deploy the new build to a fresh data
directory, initialize the barrier, and re-import. See
[../migrations/seal-to-barrier.md](engineering.md) for
the operator-facing procedure.

## Verification

The repo ships three CI watchdogs that catch drift between QuicBaaS,
go-qrdb, and go-xkms:

- `make verify-naming` — two rules. Rule 1: the retired product-area word
  appears in no tracked file (the area is the **Software Factory**, the git
  module is the **SDLC module**); there is no allowlist, and the gate fails
  closed when it cannot establish a git work tree. Rule 2: Seal* identifiers
  ship only on the documented one-release alias surface. It runs inside
  `make lint`, before golangci-lint.
- `make verify-api-shapes` — fails if a go-qrdb canonical
  Barrier/Ceremony/Bootstrap type is missing from the TypeScript SDK.
- `make verify-cli-flags` — diffs the `init` flag set on
  `xkmsctl init` and `quicbaas init`. Advisory by default; runs in
  blocking mode under `STRICT=1`.

`make verify` runs all three.
