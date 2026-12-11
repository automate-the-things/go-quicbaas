# Data Encryption Keys — CLI

> **Status: NORMATIVE** · Last verified: 2026-12-09
> Every verb and flag, with runnable examples. Feature folder: `docs/data-encryption-keys/`.

Data Encryption Key (DEK) management against the active QuicBaaS daemon.

## Overview

Per-tenant DEKs live in the go-qrdb tenant keyring: data is encrypted with the
tenant's DEK, and the DEK itself is wrapped by a KMS master key. The
`quicbaas dek tenant` tree drives that keyring through
`Security().TenantDEK()` over the active SDK transport (REST / gRPC / QUIC /
MCP / Unix / embedded). The server acts only on the caller's own tenant.

Source: [`cmd/quicbaas/dek_tenant.go`](../../cmd/quicbaas/dek_tenant.go)
(the `dek` group itself is in [`cmd/quicbaas/dek.go`](../../cmd/quicbaas/dek.go)).

The path-addressed `dek` verbs (`create`, `get`, `list`, `rotate`, `delete`,
`status`, `set-default`, `set-safety`, `clear-safety`, `reencrypt`,
`reencrypt-progress`) and the deprecated `kms dek` alias were retired;
`dek tenant` is the only DEK tree.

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
TLS flags) are inherited from the root command.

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

`encrypt` and `rewrap` refuse the embedded transport: its keyring does not
outlive the process, so a ciphertext it seals could never be opened again.

## Errors

All validation failures are typed:

| Type | Condition |
|------|-----------|
| `DEKFlagInvalidError` | A flag carries a missing, out-of-range or contradictory value |
| `DEKTenantEmbeddedRefusedError` | `encrypt` or `rewrap` was run on the embedded transport |
