# Data Encryption Keys — User Guide

> **Status: NORMATIVE** · Last verified: 2026-12-23
> Task-oriented guide to the tenant DEK keyring. Feature folder:
> `docs/data-encryption-keys/`.

Each tenant has its own versioned keyring of data encryption keys. You seal
data under its current version and open it again later; the keys themselves
never leave the server. Retiring a version destroys its key, and data still
sealed under it can no longer be opened.

The path-addressed keys (`quicbaas dek create`, `set-safety`, `reencrypt` and
the other verbs directly under `dek`) are retired. Use the tenant keyring.

## Prerequisites

- A running, **unsealed** server ([`../barrier/`](../barrier/user.md)). Every
  keyring command fails while the server is sealed.
- A principal in the tenant with the keyring permissions. They are per verb:
  `dek:status`, `dek:rotate`, `dek:retire`, `dek:encrypt`, `dek:decrypt` and
  `dek:rewrap`. The tenant Admin role rotates and retires but cannot encrypt,
  decrypt or rewrap; the tenant Operator role can.
- For REST and MCP, an `https` server address (see
  [Troubleshooting](#troubleshooting)).

## First run

```bash
# The first rotate creates the keyring with version 1.
quicbaas dek tenant rotate

# Show the keyring: algorithm, current version and the versions held.
quicbaas dek tenant status

# Seal data under the current version; the output is a base64 ciphertext.
printf 'card 4242' | quicbaas dek tenant encrypt --plaintext-stdin --aad order-17

# Open it again with the same --aad.
quicbaas dek tenant decrypt --ciphertext <base64> --aad order-17
```

## Common tasks

### Rotate

```bash
quicbaas dek tenant rotate
```

Rotation adds a version and makes it current. Data already sealed stays on
the version it was sealed with, and still opens.

### Move data to the current version

```bash
quicbaas dek tenant rewrap --ciphertext <base64> --aad order-17
quicbaas dek tenant rewrap --ciphertext-file ./card.ct --aad order-17
```

Rewrap prints a new ciphertext under the current version and stores nothing:
replace the stored ciphertext with it. It opens with the same `--aad`. A
ciphertext already under the current version is printed unchanged.

### Retire an old version

The keyring does not know where your ciphertexts are stored, so rewrap each
one yourself, store the replacement and read it back before you retire:

```bash
# 1. Make a new version current.
quicbaas dek tenant rotate

# 2. Rewrap every stored ciphertext into a new file, not over the old one.
quicbaas dek tenant rewrap --ciphertext-file ./card.ct --aad order-17 > ./card.new.ct

# 3. Read the replacement back with the same --aad and check the data.
quicbaas dek tenant decrypt --ciphertext-file ./card.new.ct --aad order-17

# 4. Replace the stored ciphertext, and read it back from where it is stored.
mv ./card.new.ct ./card.ct
quicbaas dek tenant decrypt --ciphertext-file ./card.ct --aad order-17

# 5. Only when every replacement is stored and read back, destroy the old key.
quicbaas dek tenant retire --version 1
```

**There is no undo**: a ciphertext still under a retired version can never be
opened. The current version cannot be retired; rotate first.

### Work with files and binary data

- `--plaintext-file` and `--plaintext-stdin` keep data out of shell history;
  prefer them to `--plaintext`.
- `--ciphertext-file` and `--ciphertext-stdin` take a ciphertext too long for
  the command line, for `decrypt` and `rewrap`.
- `decrypt` prints the plaintext bytes exactly, with no newline added, so
  redirecting stdout to a file preserves them. With `--output json` or
  `--output yaml`, plaintext that is not valid UTF-8 is base64-encoded and
  marked `encoding: base64`.

Every verb acts only on your own tenant; there is no flag to name another
tenant's keyring.

## Troubleshooting

| Symptom | Likely cause |
|---|---|
| Every keyring command fails | The server is sealed. Check with `quicbaas barrier status`. |
| `encrypt` or `rewrap` refused on the embedded transport | Expected: by default the CLI's embedded node discards its keyring when the command exits, so the ciphertext could never be opened. The refusal holds also with `--data-dir`. Use a server transport. |
| A verb refused over REST because of its address or a redirect | `encrypt`, `decrypt`, `rewrap`, `rotate` and `retire` need an `https` address and follow no redirect. `status` with a login token is refused on an address that is not `https`. |
| Every verb refused over MCP before anything is sent | The MCP address is not `https`: the session sends your credentials from its first request. |
| `decrypt` refused | The `--aad` differs from the one used to encrypt, or the ciphertext's version was retired. |
| `retire` refused | The version is the current one. Rotate first. |
| Permission denied | Your role lacks the verb's `dek:` permission. A tenant admin is refused `encrypt`, `decrypt` and `rewrap`: use a principal with the Operator role. |
| Rotating did not protect old data | Expected: rotation affects new writes only. Rewrap the old ciphertexts. |

## What this feature does not do

- **It does not manage master keys.** That is [`../kms/`](../kms/user.md).
- **It does not cap how much data one version seals.** An AEAD key is only safe
  for a bounded number of encryptions, and the keyring does not count them.
  Rotate on your own schedule.
- **It does not find your ciphertexts.** Rewrap them yourself before retiring
  a version.
- **It does not protect against a lost barrier.** The keyring lives under the
  barrier; see [`../barrier/user.md`](../barrier/user.md).
- **It has no key escrow.** Retiring a version is final.
