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

The init ceremony brings the barrier up; there is no `quicbaas barrier init`.
For one passphrase, run this on the server host before the first start:

```bash
quicbaasd init --barrier-strategy passphrase
```

To split custody between officers, run the ceremony while the server is in the
sealed window. Here any two of the officers are enough:

```bash
# The PINs come from QUICBAAS_SO_PIN and QUICBAAS_USER_PIN.
quicbaas init initialize --threshold 2 --so alice:alice.csr --so bob:bob.csr
```

See [the Shamir flow](../bootstrap/cli.md#shamir-the-ceremony-flow). Check the
result with `quicbaas barrier status`.

## Common tasks

### Unseal after a restart

```bash
quicbaas barrier unseal --passphrase-stdin < /run/secrets/passphrase
```

This is for a passphrase barrier. The CLI has no verb that submits a share to the
system barrier.

A server unseals itself when its strategy is a hardware or cloud key, or `auto`
on a host with a provisioned TPM. Anyone who controls that key can then unseal
it. The daemon reads no passphrase from the environment or a file.

### Seal

```bash
quicbaas barrier seal --so-pin-stdin --assume-yes < /run/secrets/so-pin
```

Sealing makes the data unreadable at once. You need the unseal credential to
come back. The PIN is needed only when one is set on the server.

### Prepare for a lost credential

```bash
quicbaas barrier recovery generate --threshold 2 --so-pin-file /run/secrets/so-pin
```

Do this before you need it. One key is sealed to each enrolled recovery officer,
and two of them are needed to recover.

### Encrypt a server that started without encryption

```bash
quicbaas barrier enable-encryption --strategy passphrase --passphrase-stdin < /run/secrets/passphrase
```

## Troubleshooting

| Symptom | Likely cause |
|---|---|
| Every data request fails after a restart | The barrier is sealed. Run `status`, then unseal |
| Unseal with the right passphrase fails | The strategy is Shamir. Check `status` |
| `seal` is refused | The server needs the Security Officer PIN |
| `quicbaas barrier` has no tenant option for a verb | Use `quicbaas iam tenant barrier` |

## What this feature does not do

- No one can unseal without the credential, a quorum or recovery keys.
- It does not protect data from a caller who is authorised while the barrier is
  unsealed. Access control does that.
