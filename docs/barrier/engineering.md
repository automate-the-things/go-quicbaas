# Barrier — Engineering

> **Status: NORMATIVE** · Last verified: 2026-12-23
> Exported surface, invariants, configuration, errors and tests. Feature folder:
> `docs/barrier/`.

## Surface

`service.BarrierServicer` (`pkg/service/barrier_service.go`) is the interface the
REST, gRPC and MCP handlers call. `BarrierService` implements it over go-qrdb's
`transport.BarrierClient`. `SetPINBackend`, `SetConfiguredStrategy` and
`SetMigrator` wire the node's PIN backend, its strategy and its
`EncryptionMigrator`.

go-quicbaas has no `pkg/seal` and no `pkg/barrier`. Key hierarchy, share
handling and storage encryption are in go-qrdb's
[seal documentation](https://github.com/jeremyhahn/go-qrdb/blob/main/docs/seal/README.md).

## Invariants

- Two concurrent initialise calls through the facade cannot both pass its
  first-use checks on one node: they are serialised.
- Checks that need the barrier status fail closed when there is none.
- A QuicBaaS REST handler registers the wipe of a credential before it decodes the body, so a
  later decode error does not leave the credential behind.
- `UnaryBarrierSealSOPINInterceptor` (`pkg/api/grpc`) applies the seal PIN check
  to go-qrdb's own `BarrierSeal`, `BarrierRekey` and `BarrierRecoveryGenerate`
  methods, with the same function the facade uses
  (`service.VerifyBarrierSealSOPIN`).
- The go-xkms module's barrier and init routes are excluded from the shared REST
  router (`apimodule.XKMSRouteExclusions`).

## Errors

| Error | When |
|---|---|
| `BarrierServiceMissingError` | The barrier client or migrator is not wired yet |
| `BarrierInitializePINRefusedError` | PINs on an existing barrier, or an SO PIN is already set |
| `BarrierStrategyMismatchError` | Initialise names another strategy than the server's |
| `BarrierCredentialEncodingError` | A REST credential is not base64 |
| `StrategyNotCompiledError` | The strategy needs a build tag this binary lacks |
| `EmbeddedSealedBootError` | An embedded server would boot sealed |
| `SealedWindowBootError`, `SealedWindowShutdownError` | The sealed window could not start, or the daemon stopped while sealed |

## Configuration

| Key | Default | Meaning |
|---|---|---|
| `seal.enabled` | `false` | Encrypt at rest. A strategy other than `none` that `quicbaasd init` recorded also turns it on, unless `seal.strategy` is set to a value other than `auto` |
| `seal.strategy` | `passphrase` | See below |
| `seal.threshold` | `2` | Shamir shares needed |
| `seal.total_shares` | `3` | Shamir shares made |
| `seal.barrier_dir` | | Used only when `storage.data_dir` is empty: the embedded node's data directory is then taken from it |
| `seal.awskms`, `seal.gcpkms`, `seal.azurekv`, `seal.vault`, `seal.tpm2`, `seal.pkcs11` | | Settings of one backend (`pkg/config/seal_backends.go`) |
| `server.sealed_bind_host` | `127.0.0.1` | Address of the listeners while sealed |

`seal.mode`, `seal.preference_order`, the `seal.recovery_*` keys and
`crypto.subsystems.barrier_aead` were removed (#1650). A file that still sets one
loads, and the setting has no effect. The threshold and the total of the recovery
keys are given to `quicbaas barrier recovery generate`.

| Variable | Sets |
|---|---|
| `QUICBAAS_SEAL_ENABLED`, `QUICBAAS_SEAL_STRATEGY`, `QUICBAAS_SEAL_THRESHOLD`, `QUICBAAS_SEAL_TOTAL_SHARES` | The key of the same name |
| `QUICBAAS_SERVER_SEALED_BIND_HOST` | `server.sealed_bind_host` |

The daemon reads no seal credential from the environment or a file. It unseals
with a hardware or cloud strategy, or over the API.

```yaml
seal:
  enabled: true
  strategy: awskms
  awskms:
    region: us-east-1
    key_id: alias/quicbaas-unseal
```

### Seal strategy (`seal.strategy`)

`seal.strategy` selects how the barrier's **root key** is protected at rest. It is
distinct from the [`crypto:` block](../composition/engineering.md), which selects
where each subsystem's keys are *stored* — the seal protects the root key, the
`crypto:` block stores the working keys.

| `seal.strategy` | Meaning |
|-----------------|---------|
| `passphrase` (default) | Software strategy: root key sealed under a KDF-derived passphrase (Argon2id, PBKDF2 under FIPS). |
| `none` | No seal (plaintext root key on disk). Ephemeral/test only. |
| `shamir` | Shamir M-of-N split of the root key. |
| `tpm2` | Root key sealed under the TPM SRK hierarchy (provisions at boot when named explicitly). |
| `pkcs11` / `awskms` / `gcpkms` / `azurekv` / `vault` | HSM- / cloud-KMS-backed seal. |
| `auto` | **Sentinel**: hardware-prefer. Uses a TPM2 seal **only** when a provisioned, seal-capable TPM is reachable; otherwise falls back to the software `passphrase` strategy. With the TPM the node initialises and unseals with no person; without it a daemon starts sealed and is unsealed over the API. Never provisions, never stalls boot. |

```yaml
seal:
  strategy: auto   # passphrase | none | shamir | tpm2 | pkcs11 | awskms | gcpkms | azurekv | vault | auto
```

A `seal.strategy` in the configuration file or the environment, other than
`auto`, wins over the strategy that `quicbaasd init` recorded in the data
directory. With the key unset or `auto` the recorded strategy applies
(`pkg/server/init_marker.go`).

`auto` chooses once, at the first start: afterwards the strategy the barrier was
initialized with decides, whatever hardware is present. A node whose recorded
strategy is missing stays sealed, logs an error that names it, and uses no other
(`pkg/server/seal_auto_node.go`).

The `auto` decision is made in `buildHardwareSealStrategies` with go-xkms's
`BuildBestSealStrategy` (`pkg/server/seal_autodetect.go`): the TPM is opened **exactly once**, non-
provisioning and time-bounded (3s); a fresh, inaccessible, or non-seal-capable
TPM falls back to software cleanly. The empty string and `passphrase` are returned
unchanged — only the explicit `auto` sentinel triggers detection, so the default
posture and `make test` never touch hardware. Operators who want boot-time TPM
provisioning must name `tpm2` explicitly.

### Backends and build tags

go-xkms implements the hardware and cloud strategies.
`pkg/server/seal_factories.go` builds the one the configuration names. `tpm2` is
in every build. `awskms`, `gcpkms`, `azurekv`, `vault` and `pkcs11` each need the
build tag of the same name.

## Sealed window

A daemon that is sealed at start, with nothing to unseal itself, serves only the
allowlist: barrier status, initialise and unseal, the share and recovery unseal
calls, root token, officer registration and share claims, the init ceremony,
the trust bootstrap routes (`/v1/bootstrap/`), the cluster secret route and
health. Anything else gets
`503 {"error":"barrier sealed","code":"SEALED"}` on REST, `Unavailable` on gRPC
and an error on MCP. After an unseal the boot completes. A seal later narrows
every transport to the same allowlist, without a restart.

Never served while sealed: seal, rekey, enable-encryption, recovery generate,
delete and status, the ceremony officer list, and the tenant barrier.

- The listeners bind `server.sealed_bind_host`, not `server.host`. Set it to a
  routable address only when officers must unseal from another host.
- `pkg/api/sealedwindow` derives the allowlist of each transport from one table.
- gRPC matches the full method name (`GRPCFullMethodAllowlist`), because several
  services have a method of the same short name.
- An embedded server cannot serve a sealed window. Give it
  `server.WithSealPassphrase` or a strategy that unseals itself.

### Strict ceremony model: two narrowing axes

quicbaas deliberately diverges from qrdb's permissive "Vault model" for the
ceremony surface. `pkg/api/sealedwindow` narrows it on two independent axes,
both properties of the single canonical table, so every transport inherits
them from one derivation:

1. **`StrictCeremonyExclusions`** removes the ceremony verbs that MINT or
   DISTRIBUTE trust — `ceremony-initialize`, `ceremony-sign-csr` and
   `ceremony-enroll-external-officer` — from every transport's sealed window
   entirely. They are neither served while sealed nor authentication-exempt;
   they run in-process during `quicbaasd init`, before any listener exists.
   The exclusion is applied to qrdb's own `qrdb.v1.QRDBService` allowlist too,
   so the verbs cannot be reached on the co-registered qrdb service either.
   The same table withholds `shamir-initialize`: go-quicbaas serves no
   `init-shamir` verb on any transport (#1830). It also withholds the ceremony
   officer list, which names who holds the quorum (#1650): the list needs an
   authenticated caller with `ceremony:status` and an unsealed node. An operator chooses the split with
   `quicbaasd init --barrier-strategy shamir --shares 5 --threshold 3`, which
   records it for the next start.

2. **Exemption scope.** The remaining self-authorizing ceremony routes are
   still SERVED while sealed, but their AUTHENTICATION EXEMPTION is scoped:

   - `ScopeAlways` — barrier status/initialize/unseal, the Shamir and recovery
     unseal flow, root-token, officer claim-status and share claims,
     submit-unseal-share and health. Exempt in EVERY ceremony state. A daemon restarted after a
     completed ceremony is operational AND sealed, and these verbs are the
     only way back to a usable data plane, so they must never depend on
     ceremony state.
   - `ScopePreOperational` — the ceremony claim handshakes
     (`claim-cert/begin|complete`, `officer-share/begin|complete`,
     `claim-share/begin|complete`), the registration of officers and recovery
     officers, and the read-only `ceremony/status` probe.
     The handshakes authenticate the caller against material submitted at enrollment (a
     nonce signed by the key in the officer's CSR, or the mTLS thumbprint
     recorded for that officer) rather than against an account that does not
     exist yet — which is why they may skip ACCOUNT authentication at all, but
     only while the ceremony they belong to is unfinished. Once the deployment
     is operational the exemption expires and the routes require a token like
     any other; they remain on the deny-gate allowlist, so the response is
     `401`/`Unauthenticated` rather than the sealed envelope.

The ceremony state is supplied by `Server.OperationalProbe()`, installed on
every transport gate next to the sealed probe. It **fails closed**: an absent
probe, a status read that errors, and an unrecognized state all report
OPERATIONAL, so an unavailable probe narrows the unauthenticated surface to
`ScopeAlways` and can never widen it.

The probe combines two signals, because neither is sufficient:

- the live in-process ceremony state — `enrolling` means Initialize ran in
  THIS process, so the officer share enclaves that make the claim handshakes
  meaningful are in memory and the ceremony is genuinely unfinished;
- the barrier's persisted initialization timestamp — qrdb's ceremony state is
  in-memory and resets to `awaiting_init` on every process start, so on its
  own it would re-open the pre-operational window on EVERY restart of an
  already-initialized daemon. `awaiting_init` therefore counts as
  pre-operational only while the barrier has never been initialized (a genuine
  first boot, with no trust root to steal).

The same probe-driven gates stay installed after boot: a post-boot
`barrier seal` immediately re-narrows every transport to the sealed
surface without a restart. While sealed there is no authorization gate
(no OIDC provider exists yet) — the allowlist is the control, and the
allowlisted handlers enforce their own credentials (officer cert +
nonce checks), exactly as on a qrdb node. Post-unseal, authorization
gate construction is fail-closed: under `security.require_authz` a
transport whose platform-token validator cannot be built aborts daemon
startup with a typed error rather than serving ungated.

Embedded (library) servers cannot serve a sealed window — a sealed
boot is refused with a typed `EmbeddedSealedBootError`; supply
`server.WithSealPassphrase` or an auto-unseal strategy instead.

## Enable encryption

It moves a barrier from `none` to a keyed strategy. The facade passes the call to
the embedded node, for the system barrier or for one tenant's. `mechanism` is
`swap` (default) or `in-place`; `availability` is `online` (default) or
`quiesced`. The routes and their permissions are in [api.md](api.md).

## Lost shares

- **The threshold can still be met:** unseal, then rekey. The new shares replace
  all old ones.
- **The threshold cannot be met:** use the recovery keys. With none, the data
  cannot be decrypted.

## Tests

| Strategy | Test | Target |
|---|---|---|
| `awskms`, `vault` | `TestAWSKMSSealRoundTrip`, `TestVaultSealRoundTrip` | `make integration-test-seal` |
| `tpm2`, `pkcs11` | `TestTPM2SealRoundTrip`, `TestPKCS11SealRoundTrip` | `make integration-test-seal-hardware` |
| Tenant barrier | `test/integration/tenantbarrier` | `make integration-test-tenantbarrier` |
| CLI verbs | `test/integration/cli/barrier_test.go` | `make integration-test-barrier` |

`gcpkms` and `azurekv` have no integration test. The REST wire format is tested
in `pkg/api/rest/handlers_barrier_wire_test.go`.
