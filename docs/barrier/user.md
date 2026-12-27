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
Neither can be swapped for the other afterwards without a rekey.

## First run

```bash
# Where does the barrier stand?
quicbaas barrier status

# Passphrase strategy: run on the node's data directory while the node is
# stopped, with the PINs in QUICBAAS_SO_PIN and QUICBAAS_USER_PIN. Then start
# the node and unseal it:
quicbaasd init --config /etc/quicbaas/config.yaml \
  --barrier-strategy passphrase --passphrase "$PP"
printf '%s' "$PP" | quicbaas barrier unseal --passphrase-stdin

# Or split custody across officers (at daemon init; the
# `barrier init-shamir` verb was removed, #1830):
quicbaasd init --barrier-strategy shamir --shares 5 --threshold 3
```

`status` is the verb to reach for first, every time. It needs no login, so a
sealed barrier answers only that it is sealed and that it is initialised. Once
the barrier is unsealed, `status` also shows the strategy and the time of the
initialisation.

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

Shamir — each officer submits their own share, and nothing happens until the
threshold is met. An officer asks for a challenge with
`POST /v1/barrier/quorum/begin` and submits the share with
`POST /v1/barrier/quorum/submit`, both with `op` set to `unseal`. The answer to
each submit says how many shares are in (`submitted`), how many are needed
(`required`) and whether the round is `complete`. `barrier status` does not
show that count; it says `sealed` until the barrier is open. The fields are in
[api.md](api.md).

A restart always leaves the barrier sealed. That is not a failure state; it is
the property you bought.

### Seal deliberately

```bash
quicbaas barrier seal
```

Sealing makes the data unreadable immediately. Use it when you have decided the
host is compromised and unreadable is better than available. Do not use it to
"restart cleanly" — you will need the unseal credential to come back.

### Rotate the barrier key

```bash
printf '%s\n' "$SO_PIN" | quicbaas barrier rekey --threshold 3 --total 5 --so-pin-file -
```

`--threshold` and `--total` (the M-of-N of the new share set) are required on
every rekey; repeat the current values to keep the layout. Rekey re-wraps the barrier under new key material. Do it on a schedule, and do
it after any event that might have exposed the unseal credential. Redistribute
new Shamir shares as part of the same operation, not afterwards.

### Prepare for losing the credential

```bash
quicbaas barrier recovery generate
quicbaas barrier recovery status
```

Generate the recovery material **before** you need it and store it somewhere
that survives the loss you are insuring against. Recovery material stored on the
same host as the barrier insures nothing.

```bash
quicbaas barrier recovery recover
```

### Issue a root token

```bash
quicbaas barrier root-token
```

A root token is an emergency credential. Generate one for a specific incident,
use it, and revoke it. A standing root token defeats every other access control
in the system.

### Turn on encryption for a database

```bash
quicbaas barrier enable-encryption
```

## Troubleshooting

| Symptom | Likely cause |
|---|---|
| Every data request fails after a restart | The barrier is sealed. `barrier status`, then unseal. |
| Unseal with the right passphrase fails | The strategy is Shamir, not passphrase. A sealed barrier's `status` does not name the strategy; check `seal.strategy` in the server configuration and collect a quorum. |
| Shares submitted, still sealed | The threshold is not met. The answer to the last share says how many are in (`submitted`) and how many are needed (`required`). |
| `quicbaasd init` says already initialized | It is. Initialisation is once per barrier; start the node and `unseal`. |
| `barrier init` is refused and names `qrdb init` | A running node does not initialise its own barrier over the API. Stop it and run `quicbaasd init`. |
| `quicbaas barrier` rejects a tenant argument | Wrong group. A tenant's barrier is `quicbaas iam tenant barrier`. |

## What this feature does not do

- **No automatic unseal.** By construction: a server that can unseal itself is a
  server whose disk is enough to read the data.
- **No operator override.** There is no path that unseals without the
  credential. That is the security property, and it means an unseal credential
  nobody holds is unrecoverable.
- **It is not per-tenant.** See [`../multi-tenancy/`](../multi-tenancy/user.md).
