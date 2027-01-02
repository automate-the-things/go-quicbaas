# KMS — CLI

> **Status: NORMATIVE** · Last verified: 2026-12-23
> Every verb and flag. Feature folder: `docs/kms/`.

Key management and crypto operations come from go-xkms, and their CLI is
documented there:
[Key Management — CLI](https://github.com/automate-the-things/go-xkms/blob/main/docs/key-management/cli.md),
[Symmetric Encryption & AEAD — CLI](https://github.com/automate-the-things/go-xkms/blob/main/docs/symmetric-aead/cli.md),
[Signing — CLI](https://github.com/automate-the-things/go-xkms/blob/main/docs/signing/cli.md).
This page lists the `quicbaas kms` and `quicbaas crypto` verbs and their flags.

Both groups take the persistent flag `--output` (`json`, `yaml`, `table`;
default `table`) and the global flags of `quicbaas` (`--address`,
`--transport`, `--tenant`, `--tls*` and the rest). Each verb calls the
`quicbaas.KMS` or `quicbaas.Crypto` service over the transport `--transport`
names. The call and permission on each transport are in [api.md](api.md).

The default transport is `unix`, gRPC over the server's Unix socket. Without
`--transport` the form of `--address` chooses: `https://` REST, `quic://` QUIC,
`mcp://` MCP, `host:port` gRPC over TLS. `kms encrypt`, `kms decrypt`,
`kms key set-safety`, `kms safety` and `kms backend` do not work over `unix`; use
one of the other four for them. `crypto encrypt` and `crypto decrypt` work over
`unix`.

## `quicbaas kms`

| Verb | Arguments | Flags |
|---|---|---|
| `key generate` | `<key-name>` | `--algorithm` (default `AES-256-GCM`; the list is below), `--description`, `--exportable` |
| `key get` | `<key-name>` | `--version` (0 = current) |
| `key list` | `[prefix]` | `--limit` (default 100) |
| `key rotate` | `<key-name>` | `--grace-period` (for example `30m`, `24h`, `7d`); the old version is disabled after it. Without it the old version stays enabled |
| `key delete` | `<key-name>` | `--force` (delete a key whose deletion protection is not known), `--purge` (no further effect). The key is destroyed at once, with no recovery window. A key with deletion protection is refused and kept, with `--force` too. A key without a protection record, such as one made by an earlier release, is refused and kept unless `--force` is given. A server without the KMS service keeps no records, so it needs `--force` for every key |
| `key import` | `<key-name>` | `--material` (base64 or a file path, required), `--algorithm` (default `AES-256-GCM`), `--description`, `--exportable` |
| `key enable` | `<key-name>` | `--version` (0 = all versions) |
| `key disable` | `<key-name>` | `--version` (0 = all versions) |
| `key versions` | `<key-name>` | `--limit` (0 = all) |
| `key export` | `<key-name>` | `--wrapping-key`, `--wrapping-algorithm` (for example `AES-GCM`; the server refuses an export without both), `--format` |
| `key unwrap` | `<key-name>` | `--wrapping-key`, `--material` (base64), `--algorithm` (all three required), `--exportable` |
| `key set-safety` | `<key-name>` | `--max-operations`, `--max-bytes`, `--warning-percent` (default 80) |
| `encrypt` | `<key-name>` | `--data` (required), `--aad`, `--base64` |
| `decrypt` | `<key-name>` | `--data` (hex, or base64 with `--base64`; required), `--aad`, `--base64` |
| `backend status` | — | — |
| `backend test` | — | — |
| `safety check` | — | `--threshold` (percent, default 80) |
| `safety report` | — | — |

`key generate --algorithm` takes `AES-128-GCM`, `AES-192-GCM`, `AES-256-GCM`,
`CHACHA20-POLY1305`, `XCHACHA20-POLY1305`, `ED25519`, `RSA-2048`, `RSA-3072`,
`RSA-4096`, `ECDSA-P256`, `ECDSA-P384` and `ECDSA-P521`. A signing key needs one
of the asymmetric ones; the default is a symmetric key.

`key import` stores an encoded private key as an asymmetric key, and refuses an
`--algorithm` that contradicts the material.

AEAD usage limits (`key set-safety`, `safety check`, `safety report`) come
from go-xkms:
[AEAD bytes tracking](https://github.com/automate-the-things/go-xkms/blob/main/docs/configuration/aead-bytes-tracking.md).

```bash
quicbaas kms key generate prod/api-key --algorithm AES-256-GCM
quicbaas crypto encrypt prod/api-key --data "hello"
quicbaas kms key rotate prod/api-key --grace-period 24h
```

## `quicbaas crypto`

| Verb | Arguments | Flags |
|---|---|---|
| `encrypt` | `<key-name>` | `--data` (required), `--context`, `--base64` |
| `decrypt` | `<key-name>` | `--data` (hex, or base64 with `--base64`; required), `--context`, `--base64` |
| `rewrap` | `<key-name>` | `--data` (hex ciphertext, required) |
| `sign` | `<key-name>` | `--data` (required), `--algorithm` (`SHA256`, `SHA384`, `SHA512`, `SHA3-256`, `SHA3-384`, `SHA3-512`, `BLAKE2B-256`, `BLAKE2B-512`; default `SHA256`), `--padding` (`PKCS1V15` or `PSS`; default `PKCS1V15`), `--pss-salt-length` (bytes; 0 = hash length, -1 = automatic) |
| `verify` | `<key-name>` | `--data`, `--signature` (base64; both required), `--algorithm` (default `SHA256`) |
| `hash` | — | `--data` (required), `--algorithm` (default `SHA256`) |
| `random` | — | `--bytes` (default 32), `--format` (`base64`, `hex`; default `base64`) |
| `datakey` | `<key-name>` | `--bits` (128, 192, 256; default 256) |

An explicit `--padding` needs `SHA256`, `SHA384` or `SHA512`. `crypto verify`
has no padding flag and checks PKCS#1 v1.5, ECDSA and Ed25519 signatures only.

`crypto sign --padding PSS` prints the signature only when the server's reply
confirms PSS with the requested salt length. Otherwise it fails with
`server did not confirm RSA-PSS with the requested salt length`.

```bash
quicbaas crypto sign prod/signing-key --data "payload"
quicbaas crypto random --bytes 32 --format hex
```
