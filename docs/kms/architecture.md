# KMS — Architecture

> **Status: NORMATIVE** · Last verified: 2026-12-23
> How QuicBaaS reaches the go-xkms KMS. Feature folder: `docs/kms/`.

## Owner

Key management, the crypto operations on those keys and every backend a key
can live in (software, TPM 2.0, PKCS#11, AWS KMS, GCP KMS, Azure Key Vault,
HashiCorp Vault, post-quantum, a trusted-firmware AVR device) belong to go-xkms. Their design is documented
there:

- [Key Management — Architecture](https://github.com/automate-the-things/go-xkms/blob/main/docs/key-management/architecture.md):
  the composite keystore, key identifiers, backend registry and data flow
- [Crypto Backends — Architecture](https://github.com/automate-the-things/go-xkms/blob/main/docs/crypto-backends/architecture.md):
  the `Backend` contract and each backend's declared capabilities
- [Symmetric Encryption & AEAD — Architecture](https://github.com/automate-the-things/go-xkms/blob/main/docs/symmetric-aead/architecture.md):
  symmetric keys, cipher modes and AEAD nonce and byte limits
- [Signing — Architecture](https://github.com/automate-the-things/go-xkms/blob/main/docs/signing/architecture.md)

## What lives in this repository

| Surface | SDK accessor | Route family | CLI group |
|---|---|---|---|
| Keys | `Security().KMS()` | `/api/v1/kms` | `kms` |
| Crypto operations | `Security().Crypto()` | `/api/v1/crypto` | `crypto` |
| Data encryption keys | `Security().TenantDEK()`, `Security().DEK()` | see [`../data-encryption-keys/`](../data-encryption-keys/architecture.md) | `dek` |

The transport mapping and permissions are in [api.md](api.md), the verbs in
[cli.md](cli.md), the configuration keys in [engineering.md](engineering.md).

`Security().KMS()` and `Security().Crypto()` are served by QuicBaaS's KMS
service (`pkg/service/kms*.go`, `pkg/service/crypto.go`). It keeps a key store
and key cache (`pkg/kms`), a backend router and registry (`pkg/kms/router.go`,
`pkg/kms/registry.go`), key versions and rotation, per-key policies and AEAD
usage tracking. Keys are created on go-xkms backends.

## Component boundaries

- **go-xkms** — keys, algorithms, backends, AEAD safety limits, signing.
  QuicBaaS's backend resolver (`pkg/server/backend_resolver.go`) is the one
  place that maps a configured backend to a go-xkms backend constructor.
- **This repository** — the `Security()` accessors, the route families and
  CLI groups above, the `kms:` configuration block, and the build tags that
  select which go-xkms backends are compiled in.
- **Data encryption keys** — a separate feature
  ([`../data-encryption-keys/`](../data-encryption-keys/architecture.md)).

## Trust boundaries

- **Permissions are per verb.** On REST and QUIC, reading a key (`keys:get`) is
  separate from creating, importing, rotating or using one (`keys:create`) and
  from deleting or revoking one (`keys:delete`). gRPC and MCP split them
  further. The full tables are in [api.md](api.md).
- **Tenant scope comes from the request context.** The service reads the
  tenant from the context the transport set and scopes every key ID to that
  tenant. A path in a key name (`prod/api-key`) is only a name.
- **Per-key policies** (`SetKeyPolicy`, `GetKeyPolicy`) are checked inside the
  KMS service. They are not a go-qrdb authorization decision. A key with no
  policy is open to every authenticated principal the transport lets through; a
  policy that cannot be read denies the call.

## Build tags

Which go-xkms backends are compiled in is a build decision. What each backend
does is go-xkms's
([Build system](https://github.com/automate-the-things/go-xkms/blob/main/docs/configuration/build-system.md),
[Backends](https://github.com/automate-the-things/go-xkms/blob/main/docs/backends/README.md)).
Each tag has a Makefile variable:

| Tag | Backend | Makefile variable |
|-----|---------|-------------------|
| (none) | software, TPM 2.0, post-quantum, trusted-firmware AVR device | — |
| `awskms` | AWS KMS | `WITH_AWS_KMS=1` (or `WITH_AWS=1`) |
| `gcpkms` | GCP KMS | `WITH_GCP_KMS=1` (or `WITH_GCP=1`) |
| `azurekv` | Azure Key Vault | `WITH_AZURE_KV=1` (or `WITH_AZURE=1`) |
| `vault` | HashiCorp Vault | `WITH_VAULT=1` |
| `pkcs11` | PKCS#11 HSM (needs CGO) | `WITH_PKCS11=1` |
| `quantum` | passed on to go-xkms; the `quantum` backend is built in without it | `WITH_QUANTUM=1` |

`WITH_AWS`, `WITH_GCP` and `WITH_AZURE` are unset by default, so the
per-service variables decide. `=1` turns on every service of that provider
(its KMS and its object storage). `=0` turns every one off, whatever the
per-service variables say.

```bash
make build WITH_AWS=1 WITH_VAULT=1
make build-fips WITH_AWS=1
```

A backend that is configured but not compiled in fails with a
`BackendNotCompiledError`. It never falls back to software
([Crypto backend selection](../composition/engineering.md#crypto-backend-selection-crypto)).

## Cryptoperiod enforcement (PCI DSS 3.6)

The `kms-rotation` system job (`handlers.KMSRotationJob`, see
[System jobs](../scheduler/architecture.md#system-jobs)) runs every
`ServiceConfig.KMSRotationScanInterval` (default five minutes; a whole number
of seconds). No configuration key sets it, so the daemon uses the default. It rotates each key whose rotation policy is enabled, set to
auto-rotate and past its next-rotation time. The job runs only when the KMS
service and the scheduler are configured. On a cluster each scan runs on one
node. Key rotation and versions are go-xkms's:
[Key Management — User Guide](https://github.com/automate-the-things/go-xkms/blob/main/docs/key-management/user.md).
