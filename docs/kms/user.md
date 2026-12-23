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

- A `quicbaas` server built with the backends you configure. Software and
  TPM 2.0 are always built in; the others need a build tag
  ([Build tags](architecture.md#build-tags)).
- A caller with the `keys:*` permissions the verbs need: `keys:get` to read,
  `keys:create` to create, rotate and use keys, `keys:delete` to delete or
  revoke ([api.md](api.md)).

## First run

Enable the KMS in the server configuration:

```yaml
kms:
  enabled: true
  backend: software          # the default backend for new keys
  enabled_backends:          # every backend the server may use
    - software
    - tpm2
  safety:
    usage_warning: 80        # percent of the AEAD limit that raises a warning
    auto_rotate: 95          # percent of the AEAD limit that rotates the key
```

Every `kms:` key is listed in [engineering.md](engineering.md). The
`crypto:` block can override the backend
([Backend selection](engineering.md#backend-selection-the-crypto-block)).

Create a key and use it:

```bash
quicbaas kms key generate prod/api-key
quicbaas kms encrypt prod/api-key --data "secret value"
quicbaas kms decrypt prod/api-key --data "<ciphertext>"
```

Keys belong to the caller's tenant. The path in a key name is only a name.

## Common tasks

Rotate a key and disable the old version after a day:

```bash
quicbaas kms key rotate prod/api-key --grace-period 24h
```

Create a key that may be exported, and export it:

```bash
quicbaas kms key generate prod/export-key --exportable
quicbaas kms key export prod/export-key
```

Sign and verify:

```bash
quicbaas crypto sign prod/signing-key --data "payload"
quicbaas crypto verify prod/signing-key --data "payload" --signature "<base64>"
```

Check AEAD usage against the safety limits:

```bash
quicbaas kms safety check --threshold 80
quicbaas kms safety report
```

Every verb and flag is in [cli.md](cli.md). Data encryption keys are a
separate feature: [`quicbaas dek`](../data-encryption-keys/user.md).

## Troubleshooting

| Symptom | Cause | Fix |
|---|---|---|
| The server fails to start naming a backend that is not compiled | The configured backend's build tag was not set | Rebuild with the tag ([Build tags](architecture.md#build-tags)) or configure another backend |
| `key export` is forbidden | The key was not created with `--exportable` | Create a new key with `--exportable` |
| `crypto sign --padding PSS` fails with `server did not confirm RSA-PSS with the requested salt length` | The server signed without PSS | Use a server and key manager that support PSS |
| Permission denied | The caller lacks the `keys:*` permission for the verb | Grant the permission listed in [api.md](api.md) |

## See also

- [Architecture](architecture.md) — what lives in this repository
- [API](api.md) — transports and permissions
- [Secrets](../secrets/user.md)
- [Security hardening](../security-hardening/user.md)
