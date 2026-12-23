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
`--transport`, `--tenant`, `--tls*` and the rest). Each verb calls
`Security().KMS()` or `Security().Crypto()` over the chosen transport. The
route and permission for each call are in [api.md](api.md).

## `quicbaas kms`

| Verb | Arguments | Flags |
|---|---|---|
| `key generate` | `<key-name>` | `--algorithm` (default `AES-256-GCM`), `--description`, `--exportable` |
| `key get` | `<key-name>` | `--version` (0 = current) |
| `key list` | `[prefix]` | `--limit` (default 100) |
| `key rotate` | `<key-name>` | `--grace-period` (for example `24h`); the old version is disabled after it |
| `key delete` | `<key-name>` | `--force` (bypass deletion protection), `--purge` (delete permanently) |
| `key import` | `<key-name>` | `--material` (base64, required), `--algorithm` (default `AES-256-GCM`), `--description`, `--exportable` |
| `key enable` | `<key-name>` | `--version` (0 = all versions) |
| `key disable` | `<key-name>` | `--version` (0 = all versions) |
| `key versions` | `<key-name>` | `--limit` (0 = all) |
| `key export` | `<key-name>` | `--wrapping-key`, `--wrapping-algorithm`, `--format` |
| `key unwrap` | `<key-name>` | `--wrapping-key`, `--material` (base64), `--algorithm` (all three required), `--exportable` |
| `key set-safety` | `<key-name>` | `--max-operations`, `--max-bytes`, `--warning-percent` (default 80) |
| `encrypt` | `<key-name>` | `--data` (required), `--aad`, `--base64` |
| `decrypt` | `<key-name>` | `--data` (hex, or base64 with `--base64`; required), `--aad`, `--base64` |
| `backend status` | — | — |
| `backend test` | — | — |
| `safety check` | — | `--threshold` (percent, default 80) |
| `safety report` | — | — |

AEAD usage limits (`key set-safety`, `safety check`, `safety report`) come
from go-xkms:
[AEAD bytes tracking](https://github.com/automate-the-things/go-xkms/blob/main/docs/configuration/aead-bytes-tracking.md).

```bash
quicbaas kms key generate prod/api-key --algorithm AES-256-GCM
quicbaas kms encrypt prod/api-key --data "hello"
quicbaas kms key rotate prod/api-key --grace-period 24h
```

## `quicbaas crypto`

| Verb | Arguments | Flags |
|---|---|---|
| `encrypt` | `<key-name>` | `--data` (required), `--context`, `--base64` |
| `decrypt` | `<key-name>` | `--data` (hex, or base64 with `--base64`; required), `--context`, `--base64` |
| `rewrap` | `<key-name>` | `--data` (hex ciphertext, required) |
| `sign` | `<key-name>` | `--data` (required), `--algorithm` (`SHA256`, `SHA384`, `SHA512`; default `SHA256`), `--padding` (`PKCS1V15` or `PSS`; default `PKCS1V15`), `--pss-salt-length` (bytes; 0 = hash length, -1 = automatic) |
| `verify` | `<key-name>` | `--data`, `--signature` (base64; both required), `--algorithm` (default `SHA256`) |
| `hash` | — | `--data` (required), `--algorithm` (default `SHA256`) |
| `random` | — | `--bytes` (default 32), `--format` (`base64`, `hex`; default `base64`) |
| `datakey` | `<key-name>` | `--bits` (128, 192, 256; default 256) |

`crypto sign --padding PSS` prints the signature only when the server's reply
confirms PSS with the requested salt length. Otherwise it fails with
`server did not confirm RSA-PSS with the requested salt length`.

```bash
quicbaas crypto sign prod/signing-key --data "payload"
quicbaas crypto random --bytes 32 --format hex
```
