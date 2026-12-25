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

# Re-seal a ciphertext under the current version. This prints a new ciphertext
# and stores nothing: replace the stored one with it.
quicbaas dek tenant rewrap --ciphertext <base64> --aad order-17

# Retire an old version once every replacement is stored and has been read back
# with decrypt.
quicbaas dek tenant retire --version 1
```

- **Every verb acts only on the caller's own tenant.** There is no flag to name
  another tenant's keyring.
- **`rewrap` prints a new ciphertext and stores nothing.** The output is the
  same data sealed under the current version. It replaces the stored
  ciphertext, and it opens with the same `--aad`. A ciphertext already under the
  current version is printed unchanged. The old ciphertext stays
  sealed under the old version, so rewrap everything sealed under a version,
  store each replacement and read it back with `decrypt` before you retire that
  version.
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

# 2. Rewrap every stored ciphertext. The keyring does not know where
#    ciphertexts are stored; no command finds them for you. The command only
#    prints the new ciphertext: write it to a new file, not over the old one.
quicbaas dek tenant rewrap --ciphertext-file ./card.ct --aad order-17 > ./card.new.ct

# 3. Read the replacement back with the same --aad and check the data.
quicbaas dek tenant decrypt --ciphertext-file ./card.new.ct --aad order-17

# 4. Replace the stored ciphertext with the new one, and read it back from
#    where it is stored.
mv ./card.new.ct ./card.ct
quicbaas dek tenant decrypt --ciphertext-file ./card.ct --aad order-17

# 5. Only when every replacement is stored and read back, destroy the old
#    version's key.
quicbaas dek tenant retire --version 1
```

**There is no undo.** Data still sealed under a retired version is gone. If the
output of `rewrap` was not stored, the stored ciphertext is still sealed under
the old version, and retiring that version loses the data.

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
