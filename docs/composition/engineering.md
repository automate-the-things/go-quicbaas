# Composition — Engineering

> **Status: NORMATIVE** · Last verified: 2026-12-23

This page is the reference for the `crypto:` config block. The structure of the
composed server is in [architecture.md](architecture.md). The code that resolves
a backend is described in [KMS — Engineering](../kms/engineering.md).

## Crypto Backend Selection (`crypto:`)

The `crypto:` block says which go-xkms backend stores the keys of each part of
the server. It has one default and an override for each part. Without the block,
every part uses software keys.

```yaml
crypto:
  backend: ""            # default backend for every part
  key_ref: ""            # default key identifier
  subsystems:
    kms:
      backend: ""
      key_ref: ""
    ca:
      backend: ""
      key_ref: ""
    pin:
      backend: ""
    barrier_aead:
      backend: ""
```

### Backends

| Value | Backend | Build tag |
|---|---|---|
| `software` | Key files | none |
| `tpm2` | TPM 2.0 | none |
| `quantum` | Post-quantum keys in software (ML-DSA, ML-KEM) | none |
| `avr` | AVR device on a serial port, see [Device backends](architecture.md#device-backends) | none |
| `pkcs11` | PKCS#11 HSM | `pkcs11` |
| `awskms` | AWS KMS | `awskms` |
| `gcpkms` | Google Cloud KMS | `gcpkms` |
| `azurekv` | Azure Key Vault | `azurekv` |
| `vault` | HashiCorp Vault Transit | `vault` |
| `auto` | See [What `auto` does](#what-auto-does) | none |

`symmetric` and `phone` are go-xkms backend names that no factory in this server
builds. The config check refuses them.

`key_ref` names a key in the form the backend uses: a TPM persistent-handle
label, a PKCS#11 `CKA_LABEL`, an AWS key ARN, ID or alias, a Google Cloud
resource name, or an Azure or Vault key name. Empty means the backend's default.

### Parts

| Part | Keys | Allowed backends |
|---|---|---|
| `kms` | Keys of the KMS service | any |
| `ca` | The CA signing key. The TLS server key always stays in software | `software`, `tpm2`, `pkcs11` |
| `pin` | The PINs that protect the barrier | `software`, `tpm2` |
| `barrier_aead` | Not used: the barrier always encrypts data in software. The config check only refuses an unknown name | any, without effect |

### Which value wins

The first value that is set is used.

| Part | Order |
|---|---|
| `kms` | `crypto.subsystems.kms.backend`, `crypto.backend`, `kms.backend` (default `software`) |
| `ca` | `crypto.subsystems.ca.backend`, `crypto.backend`, `ca.keystore_type`, `software` |
| `pin` | `crypto.subsystems.pin.backend`, `crypto.backend`, `software` |

For `kms` and `pin`, `auto` in the part's own entry also yields to
`crypto.backend`. For `ca` it does not. A `key_ref` in the part's entry wins over
`crypto.key_ref`.

`crypto.backend` applies to all three parts. A default the PIN store cannot use,
such as `pkcs11` or `awskms`, stops the server with `PINBackendUnsupportedError`.
Set `crypto.subsystems.pin.backend: software` next to it. A cloud, `vault`,
`quantum` or `avr` default needs an override for `ca` as well.

### What `auto` does

| Part | `auto` means |
|---|---|
| `kms` | `tpm2` if the device in `seal.tpm2.device` (default `/dev/tpmrm0`) responds, else `software` |
| `ca`, `pin` | `software`. Hardware must be named |

HSM and cloud backends are never chosen automatically, because they need
credentials.

### PINs in a TPM

`tpm2` for `pin` needs `seal.strategy: tpm2`, or `auto` with a provisioned TPM;
otherwise the server stops with `PINRequiresTPMSealError`. If the TPM platform key is not enrolled yet, the
server logs this and uses the software PIN backend.

### Example

The CA signing key is in the TPM; the KMS service uses the TPM when there is
one:

```yaml
crypto:
  subsystems:
    kms:
      backend: auto
    ca:
      backend: tpm2
```

### Errors

The server does not start when a named backend cannot be used.

| Error | Cause |
|---|---|
| `BackendNotCompiledError` | The build tag is missing. The message names it |
| `UnknownBackendError` | The value is not a backend. The config check reports it first, as a `ValidationError` |
| `BackendConstructError` | The device or service could not be opened |
| `StoreTypeUnsupportedError` | The CA cannot keep its key in this backend |
| `PINBackendUnsupportedError` | The PIN store cannot use this backend |
| `PINRequiresTPMSealError` | `tpm2` for `pin` without a TPM seal |

### Relation to the seal

`crypto:` says where keys are stored. `seal.strategy` says how the barrier's
root key is protected. They are independent: a root key sealed by a TPM works
with software KMS keys, and the other way round. For `seal.strategy`, `auto`
means a provisioned TPM when one responds, else `passphrase`. See
[Barrier — Engineering](../barrier/engineering.md#seal-strategy-sealstrategy).

### FIPS

In a FIPS build (`make build-fips`) the `software` backend uses the Go standard
library, which the Go Cryptographic Module serves. TPM, HSM and cloud operations
run outside the module and depend on the validation of the device or service.

## Where the code is

| File | Content |
|---|---|
| `pkg/config/crypto.go` | The `crypto:` block and its checks |
| `pkg/server/backend_resolver.go` | Backend name to go-xkms backend |
| `pkg/server/pin_options.go` | PIN backend |
| `pkg/server/crypto_options.go` | `XKMSCryptoOptions` |
| `pkg/server/seal_factories.go` | Hardware seal strategies |
| `pkg/server/qrdb_node.go` | The embedded node and its options |
| `pkg/server/module_host.go` | Host modules and their checks |
| `pkg/apimodule/` | The QuicBaaS service module |
