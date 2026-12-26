# Barrier — User Guide

> **Status: NORMATIVE** · Last verified: 2026-08-19
> Task-oriented guide to initialising, unsealing, sealing and recovering the
> system barrier. Feature folder: `docs/barrier/`.

The barrier is what makes data at rest unreadable to anyone holding only the
disk. A server whose barrier is sealed is running, reachable, and unable to
answer a single data request — deliberately.

Everything on this page is about the **system** barrier, the one protecting the
control plane. A tenant's own barrier is a different object with a different
lifecycle: [`../multi-tenancy/`](../multi-tenancy/user.md).

## Prerequisites

- A server that has completed its initialisation ceremony
  ([`../bootstrap/`](../bootstrap/user.md)). Before that, there is no barrier
  to operate.
- The credential its seal strategy requires: a passphrase, or a quorum of
  Shamir shares held by different officers.

## The single most important thing

**Decide the seal strategy before there is data, and record how a quorum is
reassembled.** A Shamir barrier with shares nobody can locate is data you have
crypto-shredded by accident. Passphrase is simpler and puts the whole barrier
behind one secret; Shamir splits custody so no single person can unseal alone.
Neither can be swapped for the other afterwards.

## First run

```bash
# Where does the barrier stand?
quicbaas barrier status

# The barrier is brought up by the init ceremony:
quicbaasd init --barrier-strategy passphrase

# Or split custody across officers (in the sealed window):
quicbaas init initialize --threshold 2 --so alice:alice.csr --so bob:bob.csr
```

`status` is the verb to reach for first, every time. It answers initialised or
not, sealed or not, and — for Shamir — how many shares of the quorum have been
submitted.

## Common tasks

### Unseal after a restart

Passphrase — pipe it in rather than typing it as a flag, because a
`--passphrase` on the command line is readable by every process on the host
while the call runs, and stays in your shell history afterwards:

```bash
printf '%s' "$PP" | quicbaas barrier unseal --passphrase-stdin
```

`QUICBAAS_BARRIER_PASSPHRASE` works too, and `--passphrase` still works for
local development. Precedence is stdin, then the environment, then the flag.

A restart always leaves the barrier sealed. That is not a failure state; it is
the property you bought.

### Seal deliberately

```bash
quicbaas barrier seal
```

Sealing makes the data unreadable immediately. Use it when you have decided the
host is compromised and unreadable is better than available. Do not use it to
"restart cleanly" — you will need the unseal credential to come back.

### Prepare for losing the credential

```bash
quicbaas barrier recovery generate
quicbaas barrier recovery status
```

Generate the recovery material **before** you need it and store it somewhere
that survives the loss you are insuring against. Recovery material stored on the
same host as the barrier insures nothing.

### Turn on encryption for a database

```bash
quicbaas barrier enable-encryption
```

## Troubleshooting

| Symptom | Likely cause |
|---|---|
| Every data request fails after a restart | The barrier is sealed. `barrier status`, then unseal. |
| Unseal with the right passphrase fails | The strategy is Shamir, not passphrase. Check `status` and collect a quorum. |
| Shares submitted, still sealed | The threshold is not met. `status` reports how many of how many. |
| `barrier init` says already initialised | It is. Initialisation is once per barrier; you want `unseal`. |
| `quicbaas barrier` rejects a tenant argument | Wrong group. A tenant's barrier is `quicbaas iam tenant barrier`. |

## What this feature does not do

- **No automatic unseal.** By construction: a server that can unseal itself is a
  server whose disk is enough to read the data.
- **No operator override.** There is no path that unseals without the
  credential. That is the security property, and it means an unseal credential
  nobody holds is unrecoverable.
- **It is not per-tenant.** See [`../multi-tenancy/`](../multi-tenancy/user.md).
