# Data Encryption Keys — User Guide

> **Status: NORMATIVE** · Last verified: 2026-12-23
> Task-oriented guide to rotating, using and retiring a tenant's DEKs. Feature
> folder: `docs/data-encryption-keys/`.

A data encryption key encrypts records. Each tenant has its own versioned
keyring, kept by the server under the barrier; the keys never leave it.
Retiring a key version makes the data still sealed under it unreadable.

The path-addressed keys (`quicbaas dek create`, `get`, `list`, `rotate`,
`delete`, `status`, `set-default`, `set-safety`, `clear-safety`, `reencrypt`
and `reencrypt-progress`) are retired. Use the tenant keyring below.

## Prerequisites

- An initialised and **unsealed** barrier ([`../barrier/`](../barrier/user.md)).
  Every operation here fails while sealed, by design.
- A principal with the `dek` permission of the verb. A tenant admin rotates
  and retires; encrypting, decrypting and rewrapping need a data-encryption
  grant, which the tenant Operator role holds and the Admin role does not.

## Tenant keyring

`quicbaas dek tenant` drives the keyring:

```bash
# Show the keyring: the current version and the versions still held.
quicbaas dek tenant status

# Rotate to a new current version.
quicbaas dek tenant rotate

# Seal data under the current version; the output is a base64 ciphertext.
quicbaas dek tenant encrypt --plaintext 'card 4242' --aad order-17

# Open it again (the same --aad it was sealed with).
quicbaas dek tenant decrypt --ciphertext <base64> --aad order-17
quicbaas dek tenant decrypt --ciphertext-file ./card.ct --aad order-17

# Move a ciphertext onto the current version.
quicbaas dek tenant rewrap --ciphertext <base64> --aad order-17

# Retire an old version once nothing is sealed under it.
quicbaas dek tenant retire --version 1
```

- **Every verb acts only on the caller's own tenant.** There is no flag to name
  another tenant's keyring.
- **`rewrap` moves a ciphertext to the current version.** Rewrap everything
  sealed under a version before you retire it.
- **`decrypt` prints the plaintext bytes exactly.** The default output adds no
  newline, so redirecting stdout to a file preserves the bytes. JSON and YAML
  output carry plaintext that is not valid UTF-8 base64-encoded, with
  `encoding: base64`.
- **A long ciphertext can come from a file or stdin.** A ciphertext too long
  for the command line can be given with `--ciphertext-file` or
  `--ciphertext-stdin`, to both `decrypt` and `rewrap`.
- **`retire` refuses the current version.** Rotate first, then retire the old
  one.
- **Over REST and MCP, the data verbs need an https address.** `encrypt`,
  `decrypt` and `rewrap` carry plaintext or ciphertext, so the SDK refuses to
  send them over `http://` and never follows a redirect for them. `status`,
  `rotate` and `retire` never send the platform bearer over http or to another
  host. Over MCP every keyring verb needs an https address, because the session
  sends the bearer from its first request; the SDK refuses the call before
  anything is sent.
- **No use bound.** An AEAD key is only safe for a bounded number of
  encryptions, and the keyring does not count them yet. Rotate it on your own
  schedule.

## Retire a version safely

```bash
# 1. Make a new version current.
quicbaas dek tenant rotate

# 2. Move every stored ciphertext onto it. The keyring does not know where
#    ciphertexts are stored; no command finds them for you.
quicbaas dek tenant rewrap --ciphertext <base64> --aad order-17

# 3. Destroy the old version's key.
quicbaas dek tenant retire --version 1
```

**There is no undo.** Data still sealed under a retired version is gone.

## Troubleshooting

| Symptom | Likely cause |
|---|---|
| Every DEK command fails | The barrier is sealed. `quicbaas barrier status`. |
| `encrypt` or `decrypt` is denied for a tenant admin | The Admin role holds no data-encryption grant. Use a principal with the Operator role. |
| Rotating did not protect old data | Correct. Rotation affects new writes only; rewrap the old ciphertexts. |
| A ciphertext no longer opens after a retire | It was still sealed under the retired version. There is no recovery. |

## What this feature does not do

- **It does not manage the wrapping key.** That is [`../kms/`](../kms/user.md).
- **It does not protect against a lost barrier.** DEKs live under the barrier;
  see [`../barrier/user.md`](../barrier/user.md).
- **It has no undo and no key escrow.** Retiring a version is final.
