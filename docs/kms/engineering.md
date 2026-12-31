# KMS — Engineering

> **Status: NORMATIVE** · Last verified: 2026-12-23
> Implementation contract: exported surface, invariants, errors, configuration, tests. Feature folder: `docs/kms/`.

Backends, their configuration, key identifiers, AEAD safety limits and
algorithms are go-xkms's and are documented there:
[Key Management — Engineering](https://github.com/automate-the-things/go-xkms/blob/main/docs/key-management/engineering.md),
[Crypto Backends — Engineering](https://github.com/automate-the-things/go-xkms/blob/main/docs/crypto-backends/engineering.md),
[Backends](https://github.com/automate-the-things/go-xkms/blob/main/docs/backends/README.md),
[AEAD bytes tracking](https://github.com/automate-the-things/go-xkms/blob/main/docs/configuration/aead-bytes-tracking.md),
[xkmsd configuration](https://github.com/automate-the-things/go-xkms/blob/main/docs/xkmsd-configuration/user.md).
This page records the QuicBaaS configuration keys, how a backend is chosen
and how key export is decided.

## Configuration keys (`kms:`)

From `KMSConfig` (`pkg/config/kms.go`):

| Key | Meaning |
|---|---|
| `enabled` | Start the KMS service |
| `backend` | The KMS backend when no `crypto.*` backend is set (see the precedence below). Default `software`; it must name a backend, so `auto` and an empty value are refused |
| `enabled_backends` | Filter on the backends go-xkms holds: only the listed ones are registered with the KMS. Empty means all. Listing a backend does not construct it. An unknown name is refused when the configuration is validated |
| `defaults.algorithm`, `defaults.rotation_period` | Validated only: an algorithm FIPS mode does not approve is refused. No code applies them to a new key |
| `safety.usage_warning`, `safety.auto_rotate`, `safety.check_interval` | Validated only: both percentages are 0 to 100 and `auto_rotate` is not below `usage_warning`. No code applies them; limits are set per key with `SetKeySafety` |
| `cache.enabled` | In-memory key cache (default on) |
| `cache.ttl`, `cache.max_keys` | Not read; the cache keeps its built-in lifetime of five minutes |
| `raft.shard_id` | The Raft shard of the key store. The other `raft.*` keys are not read |
| `avr` | The trusted-firmware device: `device` (required), `baud`, `key_cn`, `request_timeout` |
| `tpm2`, `pkcs11`, `aws_kms`, `azure_kv`, `gcp_kms` | Validated when `backend` names them. The backend itself is built from the `seal:` block of the same backend; only `pkcs11.library` is also read, by the hardware probe |
| `software` | Not read |

Data encryption keys have no configuration key
([`../data-encryption-keys/engineering.md`](../data-encryption-keys/engineering.md)).

## Backend selection (the `crypto:` block)

The **primary KMS crypto backend** — the go-xkms backend that holds the KMS key
universe and is registered as the go-xkms default — is selected by the
process-wide [`crypto:` block](../composition/engineering.md#crypto-backend-selection-crypto), resolved through the
central `BackendResolver` (`pkg/server/backend_resolver.go`). `startKMS`
(`pkg/server/lifecycle.go`) builds the KMS backend spec with this precedence
(highest first):

1. `crypto.subsystems.kms.backend` — per-subsystem override
2. `crypto.backend` — process-wide crypto default (applied when the KMS override is unset or `auto`)
3. `kms.backend` — honored only when **no** `crypto.*` backend is configured at all

`auto` prefers hardware: TPM2 if present, else software. It applies only when a
`crypto.*` key says `auto`. With nothing configured the KMS uses software, the
default of `kms.backend`. A configured-but-not-compiled backend (e.g. `awskms` without
`-tags awskms`) is a **typed `BackendNotCompiledError` that fails daemon
start** — it is never silently downgraded to software. Build tags are in
[architecture.md](architecture.md#build-tags).

## Key Exportability

quicbaas decides whether a key can be exported, from a record its go-xkms
backend keeps. `XKMSBackend` writes an exportability record per key
(`quicbaas.xkms-key-exportable.v1/<identity>`) in its key-name store when it
creates or imports the key, before it claims the key's name. The record is
rolled back with the claim when the create or import fails and dropped when the
key is deleted. It lives in the shared key-name store, so it survives a restart
and every manager over the same store reads the same answer.

The record is quicbaas's own because go-xkms cannot answer the question for
these keys: it lists symmetric `KeyTypeEncryption` keys through its PKCS#8
lister without the `Exportable` flag, no go-xkms call reads its metadata record
by key ID, and its `ExportKey` takes `Exportable` from the caller's attributes.

`KMSService.KeyExportable` (reached as `KMSManager.KeyExportable`) asks a
backend that keeps such a record, and otherwise answers from the backend's key
metadata. The quicbaas `ExportKey` asks it and refuses a key that is not
exportable with `ErrForbidden`; it refuses with `ErrForbidden` too when the
record cannot be read. The `Exportable` flag in the cached quicbaas key metadata
does not decide export: it can be stale or rebuilt without the flag. A key with
no record, written before the record existed, is answered from go-xkms's key
listing.

`ExportKey` does not return the source key's own material. It generates a random
32-byte data key under the source key, encrypts that under the wrapping key and
returns the result as the wrapped key.

No export returns a key today. go-xkms lists the symmetric keys this backend
stores without their algorithm and exportable flag, so its own wrapped exports
(`ExportKey`, `WrapKeyByID`) refuse them. An `ExportKey` that passes every check
(tenant scope, state, exportability, wrapping key) answers `ErrNotImplemented`
with the reason and writes a failed export to the audit record. No other value
is returned in place of the key. [api.md](api.md) lists the answer per transport.

Every path that creates a key therefore passes the flag to the backend:

| Operation | Source of the flag | Path to the backend record |
|---|---|---|
| `GenerateKey` | `GenerateKeyRequest.Exportable` | copied into the `KeyAttributes` passed to `KMSManager.GenerateKey`; `XKMSBackend` records it when it creates the key |
| `ImportKey` | `ImportKeyRequest.KeyAttributes.Exportable` | `KMSManager.ImportKey(..., exportable)` → backend option `exportable` → `XKMSBackend.ImportKey` records it before the go-xkms import |
| `UnwrapKey` | `UnwrapKeyRequest.KeyAttributes.Exportable` (absent means not exportable) | the same import path as `ImportKey` |

The REST, gRPC and MCP import handlers call the KMS service. The MCP handler
calls `KMSManager.ImportKey` directly, with the same flag, only when no KMS
service is composed. Imported and unwrapped
symmetric keys are stored as `KeyTypeEncryption`, the type `DefaultKeyType`
gives generated symmetric keys, so they encrypt and decrypt like generated
keys. The key type does not decide exportability: the backend's record does.

## Crypto Backend Selection — BackendResolver

Every backend is a go-xkms backend and behaves as go-xkms documents it (for
example [TPM 2.0](https://github.com/automate-the-things/go-xkms/blob/main/docs/tpm2/api.md)). Operators choose backends
in the `crypto:` block, documented in
[composition](../composition/engineering.md#crypto-backend-selection-crypto)
and defined in `pkg/config/crypto.go`. This section covers only the go-quicbaas
resolver that maps a `config.BackendSpec` onto a go-xkms backend.

### Surface (`pkg/server/backend_resolver.go`)

| Symbol | Contract |
|---|---|
| `NewBackendResolver(cfg)` | probes hardware once (`DetectHardware`) and keeps the result |
| `Probe()` | the `HardwareProbe`: `TPM2Present`, `TPM2Device`, `PKCS11Present`, `PKCS11Library` |
| `Resolve(spec)` | `""` or `auto` becomes `tpm2` if a TPM was found, else `software`; PKCS#11 and cloud backends are never auto-selected. Returns `*UnknownBackendError` for an invalid type and `*BackendNotCompiledError` (naming the build tag) when no factory is compiled in |
| `ServiceBackend(spec)` | `ServiceBackendWithStore` over a fresh in-memory key store |
| `ServiceBackendWithStore(spec, store)` | resolves, then calls the registered factory; a nil store means in-memory |
| `StoreType(spec)` | `software`, `tpm2` or `pkcs11` store type; any other backend is `*StoreTypeUnsupportedError` |
| `AEADProvider(spec)` | `nil, nil` for `software` and `tpm2` (go-qrdb's software AEAD); any other backend is `*AEADUnsupportedError` |

A factory failure is returned as `*BackendConstructError`, which unwraps to the
go-xkms error.

**Hardware probe.** TPM2 is present if go-xkms can open `seal.tpm2.device`
(default `/dev/tpmrm0`), including a TPM that is not yet provisioned. PKCS#11 is
present if `seal.pkcs11.library`, or else `kms.pkcs11.library`, names a file
that exists.

**Build tags.** `software`, `tpm2`, `quantum` and `avr` are always compiled in.
`avr` needs a serial transport, which only the `quicbaasd` daemon composes.
`pkcs11`, `awskms`, `gcpkms`, `azurekv` and `vault` each register their factory
from `backend_resolver_<tag>.go` only when built with the tag of the same name.

### Callers

| Subsystem | Code | Spec |
|---|---|---|
| KMS | `startKMS` → `buildKMSServiceBackendFn` → `ServiceBackendWithStore` (`lifecycle.go`) | see [Backend selection](#backend-selection-the-crypto-block) |
| CA signing key | `resolveCASigningSpec`, `caBackendForStore` → `ServiceBackend`, `resolveCAStoreType` → `StoreType` (`lifecycle.go`) | `crypto.subsystems.ca`, else `crypto.backend`, else `ca.keystore_type`; empty or `auto` means software. The TLS server key stays software |
| Raft cluster TLS on hardware | `provisionRaftClusterTLSHardware` → `ServiceBackend` (`qrdb_node_cluster_hw.go`) | the enrolment's key backend |

Outside the resolver:

- **PIN backend:** `resolvePINBackendType` and `buildPINBackend`
  (`pin_options.go`) read `crypto.subsystems.pin`, else `crypto.backend`, and
  hand the choice to go-xkms. Here `auto` means `software`, not hardware-prefer.
  `tpm2` without an active TPM2 seal strategy is `*PINRequiresTPMSealError`.
- **Seal strategies:** `buildHardwareSealStrategies` (`seal_factories.go`)
  constructs go-xkms backends directly. `resolveEffectiveSealStrategy`
  (`seal_autodetect.go`) maps an empty or `auto` `seal.strategy` to
  `passphrase` without probing hardware. For an explicit `auto`,
  `buildHardwareSealStrategies` probes for a provisioned TPM once, and
  `autoSealNodeStrategy` (`seal_auto_node.go`) then configures the node with it.
- **Barriers:** the embedded go-qrdb node owns its barrier; the data-plane
  barrier (`buildDataPlaneBarrierService`) leaves `AEADProvider` unset, so both
  use go-qrdb's software AEAD under a seal-protected root key.

### Known gaps

- `crypto.subsystems.barrier_aead` is validated but never read, and
  `AEADProvider` has no production caller.
- Direct go-xkms constructions bypass the resolver:
  `NewSoftwareBackend` in `lifecycle.go`, `oidc_signing_store.go` and
  `pkg/crypto/memory_manager.go`,
  and every `seal_factory*.go` / `seal_factories.go` backend.
