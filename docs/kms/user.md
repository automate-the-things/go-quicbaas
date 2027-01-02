# KMS — User Guide

> **Status: NORMATIVE** · Last verified: 2026-12-23
> Task-oriented usage, in the order tasks are done. Feature folder: `docs/kms/`.

Keys, algorithms, backends, rotation and AEAD safety limits come from go-xkms
and are documented there:
[Key Management — User Guide](https://github.com/automate-the-things/go-xkms/blob/main/docs/key-management/user.md),
[Symmetric Encryption & AEAD — User Guide](https://github.com/automate-the-things/go-xkms/blob/main/docs/symmetric-aead/user.md),
[Backends](https://github.com/automate-the-things/go-xkms/blob/main/docs/backends/README.md).
This page covers switching the KMS on in QuicBaaS and using it through the
`quicbaas` CLI.

## Prerequisites

- A `quicbaas` server built with the backends you configure. Software, TPM 2.0,
  post-quantum and the AVR device are always built in; the others need a build tag
  ([Build tags](architecture.md#build-tags)).
- A caller with the permissions the verbs need. The CLI uses gRPC over the
  server's Unix socket by default, where each kind of use has its own
  permission, such as `keys:encrypt` and `keys:rotate`. REST uses fewer. Both lists are in [api.md](api.md).

## First run

Enable the KMS in the server configuration:

```yaml
kms:
  enabled: true
  backend: software          # the backend that holds the keys
```

Every `kms:` key is listed in [engineering.md](engineering.md). The
`crypto:` block can override the backend
([Backend selection](engineering.md#backend-selection-the-crypto-block)).

Create a key and use it:

```bash
quicbaas kms key generate prod/api-key
quicbaas crypto encrypt prod/api-key --data "secret value"
quicbaas crypto decrypt prod/api-key --data "<hex ciphertext>"
```

`encrypt` prints the ciphertext as hex and as base64. Pass `--base64` to
`decrypt` to give it the base64 form.

Keys belong to the caller's tenant. The path in a key name is only a name.

## Common tasks

Rotate a key and disable the old version after a day:

```bash
quicbaas kms key rotate prod/api-key --grace-period 24h
```

Create a key marked as exportable and ask for its export under a wrapping key.
The server refuses the export today:

```bash
quicbaas kms key generate prod/export-key --exportable
quicbaas kms key generate prod/wrapping-key
quicbaas kms key export prod/export-key \
  --wrapping-key prod/wrapping-key --wrapping-algorithm AES-GCM
```

`key export` fails with the reason that the KMS backend cannot return the wrapped
material of a stored key, and prints no key
([Key Exportability](engineering.md#key-exportability)). Do not plan a backup of
a key on it.

Sign and verify. Signing needs an asymmetric key:

```bash
quicbaas kms key generate prod/signing-key --algorithm ECDSA-P256
quicbaas crypto sign prod/signing-key --data "payload"
quicbaas crypto verify prod/signing-key --data "payload" --signature "<base64>"
```

Set AEAD usage limits on a key and check usage against them. These verbs do not
work over the default Unix socket, so name another address:

```bash
quicbaas --address https://<host:port> kms key set-safety prod/api-key --max-operations 1000000
quicbaas --address https://<host:port> kms safety check --threshold 80
quicbaas --address https://<host:port> kms safety report
```

Every verb and flag is in [cli.md](cli.md). Data encryption keys are a
separate feature: [`quicbaas dek`](../data-encryption-keys/user.md).

## Troubleshooting

| Symptom | Cause | Fix |
|---|---|---|
| The server fails to start naming a backend that is not compiled | The configured backend's build tag was not set | Rebuild with the tag ([Build tags](architecture.md#build-tags)) or configure another backend |
| `key export` is forbidden | The key was not created with `--exportable` | Create a new key with `--exportable`; its export is refused today too, for the reason in the next row |
| `key export` fails with `cannot return the wrapped material of a stored key` | No export returns a key today | None yet ([Key Exportability](engineering.md#key-exportability)) |
| `crypto sign --padding PSS` fails with `server did not confirm RSA-PSS with the requested salt length` | The server signed without PSS | Use a server and key manager that support PSS |
| Permission denied | The caller lacks the permission for the verb, or the key's policy denies the caller | Grant the permission listed in [api.md](api.md) for the transport in use, or change the key policy |

## See also

- [Architecture](architecture.md) — what lives in this repository
- [API](api.md) — transports and permissions
- [Secrets](../secrets/user.md)
- [Security hardening](../security-hardening/user.md)
