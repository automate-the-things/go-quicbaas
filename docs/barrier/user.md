<!--
Copyright (c) 2025 Jeremy Hahn
Copyright (c) 2025 Automate The Things, LLC
SPDX-License-Identifier: AGPL-3.0-or-later
-->

# Barrier — User Guide

> **Status: NORMATIVE** · Last verified: 2026-12-23
> Task-oriented guide to initialising, unsealing, sealing and recovering the
> system barrier. Feature folder: `docs/barrier/`.

The barrier encrypts data at rest. While it is sealed, the server runs but
answers only the calls needed to unseal it. This page is about the **system**
barrier. A tenant's own barrier is in
[multi-tenancy](../multi-tenancy/user.md).

## Prerequisites

- A server with `seal.enabled: true` in its configuration, or one prepared with
  `quicbaasd init --barrier-strategy` and no `seal.strategy` of its own.
- The credential of its strategy: a passphrase, or enough Shamir shares held by
  different people.
- For Shamir, enrolled Security Officers; see
  [bootstrap](../bootstrap/user.md).

Choose the strategy before there is data. A passphrase puts the barrier behind
one secret. Shamir splits it, so no single person can unseal; shares that cannot
be found again mean lost data.

## First run

```bash
quicbaas barrier status
quicbaas barrier init --passphrase-stdin < /run/secrets/passphrase
```

A split between officers is chosen on the server host instead, before the first
start. Here any three of five can unseal:

```bash
# The PINs come from QUICBAAS_SO_PIN and QUICBAAS_USER_PIN.
quicbaasd init --barrier-strategy shamir --shares 5 --threshold 3
```

This records the split, and the server then starts sealed; see
[the Shamir flow](../bootstrap/cli.md#shamir-the-ceremony-flow). The `barrier init-shamir`
verb was removed (#1830).

## Common tasks

### Unseal after a restart

```bash
quicbaas barrier unseal --passphrase-stdin < /run/secrets/passphrase
quicbaas barrier unseal-shares --shares-file /run/secrets/shares
```

Use the first for a passphrase barrier and the second for Shamir. The second
needs the whole quorum in one call.

A server unseals itself when its strategy is a hardware or cloud key, or `auto`
on a host with a provisioned TPM. Anyone who controls that key can then unseal
it. The daemon reads no passphrase from the environment or a file.

### Seal

```bash
quicbaas barrier seal --so-pin-stdin --assume-yes < /run/secrets/so-pin
```

Sealing makes the data unreadable at once. You need the unseal credential to
come back. The PIN is needed only when one is set on the server.

### Rotate the key

```bash
quicbaas barrier rekey --threshold 3 --total 5 --so-pin-file /run/secrets/so-pin
```

The old shares stop working, and each officer claims a new one. Do this on a
schedule and after any event that may have exposed a share.

### Prepare for a lost credential

```bash
quicbaas barrier recovery generate --threshold 2 --total 3 --so-pin-file /run/secrets/so-pin
```

Do this before you need it. `quicbaas barrier recovery status` says whether
recovery keys exist. To use the keys:

```bash
quicbaas barrier recovery recover --shares-file /run/secrets/recovery-keys
```

If a recovery key is lost or an officer leaves, delete the set and generate a new
one. The deleted keys can no longer recover the barrier:

```bash
quicbaas barrier recovery delete
```

### Issue a root token

```bash
quicbaas barrier root-token --shares-file /run/secrets/shares
```

The token is shown once.

### Encrypt a server that started without encryption

```bash
quicbaas barrier enable-encryption --strategy passphrase --passphrase-stdin < /run/secrets/passphrase
```

## Troubleshooting

| Symptom | Likely cause |
|---|---|
| Every data request fails after a restart | The barrier is sealed. Run `status`, then unseal |
| Unseal with the right passphrase fails | The strategy is Shamir. Check `status` and collect the shares |
| Shares submitted, still sealed | Fewer shares than the threshold |
| `init --transport mcp` is refused as already initialised | You gave PINs, and the barrier exists. Use `unseal` |
| `init` reports a strategy mismatch | The server is configured with another strategy. The default `unix` transport does not check this; see [cli.md](cli.md) |
| `init` succeeds but the old passphrase still applies | The barrier existed; `init` changed nothing |
| `seal` is refused | The server needs the Security Officer PIN |
| `quicbaas barrier` has no tenant option for a verb | Use `quicbaas iam tenant barrier` |

## What this feature does not do

- No one can unseal without the credential, a quorum or recovery keys.
- It does not protect data from a caller who is authorised while the barrier is
  unsealed. Access control does that.
