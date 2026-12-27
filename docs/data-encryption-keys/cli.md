# Data Encryption Keys — CLI

> **Status: NORMATIVE** · Last verified: 2026-12-23
> Every verb and flag, with runnable examples. Feature folder: `docs/data-encryption-keys/`.

Data Encryption Key (DEK) management against the active QuicBaaS daemon.

## Overview

`quicbaas dek tenant` drives go-qrdb's per-tenant DEK keyring through
`Security().TenantDEK()` over the active transport (REST, gRPC, QUIC, MCP,
Unix or embedded). Every verb acts on the caller's own tenant. The `dek`
group has no other subcommand.

Source: [`cmd/quicbaas/dek_tenant.go`](../../cmd/quicbaas/dek_tenant.go)
(the `dek` group itself is in [`cmd/quicbaas/dek.go`](../../cmd/quicbaas/dek.go)).

## Verb summary

| Verb | Purpose |
|------|---------|
| `dek tenant status` | Show the keyring's algorithm, current version and versions |
| `dek tenant rotate` | Create a new current keyring version |
| `dek tenant retire --version N` | Retire one keyring version |
| `dek tenant encrypt` | Seal data under the current version |
| `dek tenant decrypt` | Open a ciphertext sealed under the keyring |
| `dek tenant rewrap` | Re-seal a ciphertext under the current version |

## Flags

`dek` accepts `--output <json|yaml|table>` (default `table`) as a persistent
flag. The global flags (`--tenant`, `--transport`, `--address`, `--timeout`,
`--tls`, `--tls-ca`, `--tls-cert`, `--tls-key`) are inherited from the root
command.

## status / rotate

```bash
quicbaas dek tenant status
quicbaas dek tenant rotate
```

## retire

```bash
quicbaas dek tenant retire --version 2
```

| Flag | Meaning |
|------|---------|
| `--version` | Keyring version to retire (required, > 0) |

## encrypt

```bash
printf 'card 4111' | quicbaas dek tenant encrypt --plaintext-stdin --aad order-42
```

| Flag | Meaning |
|------|---------|
| `--plaintext` | Data to seal; visible in shell history, prefer `--plaintext-stdin` or `--plaintext-file` |
| `--plaintext-stdin` | Read the data to seal from stdin |
| `--plaintext-file` | Read the data to seal from a file |
| `--aad` | Associated data bound into the ciphertext |

`--plaintext`, `--plaintext-stdin` and `--plaintext-file` are mutually
exclusive. The ciphertext is printed as base64.

## decrypt / rewrap

```bash
quicbaas dek tenant decrypt --ciphertext <base64> --aad order-42 > plain.bin
quicbaas dek tenant rewrap --ciphertext <base64> --aad order-42
```

| Flag | Meaning |
|------|---------|
| `--ciphertext` | Base64 ciphertext from `dek tenant encrypt` |
| `--ciphertext-stdin` | Read the base64 ciphertext from stdin |
| `--ciphertext-file` | Read the base64 ciphertext from a file |
| `--aad` | Associated data the ciphertext was sealed with |

`--ciphertext`, `--ciphertext-stdin` and `--ciphertext-file` are mutually
exclusive.

`encrypt` and `rewrap` refuse the embedded transport: by default the CLI's
embedded node keeps its keyring in a temporary directory removed when the
command exits, so a ciphertext it seals could never be opened again. They
refuse it also when `--data-dir` keeps the directory.

## Errors

| Type | Condition |
|------|-----------|
| `DEKFlagInvalidError` | A required flag is missing or zero, a file or stdin cannot be read, or the ciphertext is not base64 |
| `DEKTenantEmbeddedRefusedError` | `encrypt` or `rewrap` was run on the embedded transport |

An unknown `--output` format and two flags that exclude each other are also
refused before any call is made, with other errors.
