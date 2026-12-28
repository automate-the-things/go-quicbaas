# Bootstrap — User Guide

> **Status: NORMATIVE** · Last verified: 2026-08-19
> Task-oriented guide to bringing a new deployment from nothing to a running,
> unsealed server. Feature folder: `docs/bootstrap/`.

Bootstrap is the one-time path: the initialisation ceremony that creates the
barrier, enrols officers, issues the first certificates, and establishes a trust
anchor a node can verify. Everything after that is
[`../barrier/`](../barrier/user.md).

## Prerequisites

- A host with the data directory you intend to keep. `--data-dir` is where the
  barrier and its state live; moving it later is a migration, not a config
  change.
- A decision on seal strategy: passphrase, or Shamir with a named threshold and
  named officers. Make it now — see [`../barrier/user.md`](../barrier/user.md).
- For Shamir, the officers reachable during the ceremony, with their hardware
  credentials in hand.

## First run

**A passphrase deployment is initialised on the daemon's host, not from the
operator CLI.** `quicbaasd init` does it, before the daemon starts. `quicbaas
init` is an *operator-side* group with five verbs — `status`, `initialize`,
`officer register`, `officer list`, `sign-csr` (`cmd/quicbaas/init.go`). For a
Shamir deployment `quicbaasd init` only records the parameters, and
`quicbaas init initialize` runs the ceremony against the running, sealed daemon;
see [Enrol officers and distribute shares](#enrol-officers-and-distribute-shares).

```bash
# 1. Initialise, on the daemon, on the host that will hold the data.
quicbaasd init --data-dir /var/lib/quicbaas --barrier-strategy passphrase

# 2. Start it. Before initialisation it serves only the sealed-window surface.
quicbaasd start --data-dir /var/lib/quicbaas --http-port 18080

# 3. From an operator shell: where did the ceremony get to?
quicbaas init status
```

`quicbaasd init` carries the ceremony flags
(`cmd/quicbaasd/init.go:123-152`): `--barrier-strategy` (default `passphrase`),
`--passphrase`, `--shares`, `--threshold`, `--so-pin`, `--user-pin`,
`--credential-strategy` (default `barrier`), `--admin-factor`,
`--passkey-device`, `--hostname`, `--sans`, `--init-data-dir`.

## The sealed window

Between process start and a successful unseal, the server is in the **sealed
window**. Only the ceremony and unseal surfaces answer.

`ServerConfig.SealedBindHost` binds those listeners independently of every other
`bind_address`, and defaults to loopback. **Leave it there unless remote Shamir
officers must reach the ceremony**, in which case set it to a routable address
deliberately and narrow it again afterwards. Binding the full API on `0.0.0.0`
does not expose the pre-unseal surface — that separation is the point of the
setting.

## Common tasks

### Enrol officers and distribute shares

```bash
# Once per officer. The answer is the officer's certificate, not a share.
quicbaas init officer register --username alice --csr alice.csr --output alice.crt

# Then run the ceremony, naming every officer.
quicbaas init initialize --so-pin "$SO_PIN" --user-pin "$USER_PIN" --threshold 2 \
    --so alice:alice.csr --so bob:bob.csr --so carol:carol.csr

# Who is enrolled, and where the ceremony got to.
quicbaas init officer list
quicbaas init status
```

These are operator-side verbs against a running, sealed daemon that
`quicbaasd init --barrier-strategy shamir` has prepared. The ceremony seals one
share to each officer.

No CLI verb claims or submits a share. Each officer claims their own share over
the API, with their own certificate:
`POST /v1/barrier/officers/{username}/claim/begin`, then `claim/complete`. It is
two calls because the officer uses their credential in between. Claim every
share before the daemon restarts: an unclaimed share is lost. A quorum then
unseals through the API; see
[Holder quorum](../barrier/api.md#holder-quorum). The full sequence is in
[`cli.md`](cli.md#shamir-the-ceremony-flow).

### Get an officer's certificate

`quicbaas init officer register` signs the officer's CSR and writes the
certificate to `--output`. There is no separate step to claim it.

### Sign a CSR during the ceremony

```bash
quicbaas init sign-csr --username alice --csr alice.csr --role officer --so-pin "$SO_PIN"
```

This is the ceremony-time path. In normal operation, certificate issuance is
[`../certificate-authority/`](../certificate-authority/user.md).

### Establish trust from a node that trusts nothing

```bash
quicbaas bootstrap auto --server-url https://node1.example.com:8443
```

`auto` tries DANE, Noise_NK, SPKI-pinned TLS and direct HTTPS, in that order;
you can name one instead with `quicbaas bootstrap dane`, `noise`, `spki` or
`direct`. They are alternatives, not layers. Which is right depends on what your
environment can already vouch for: DNSSEC, a pre-shared static key, or a pinned
public key.

## Troubleshooting

| Symptom | Likely cause |
|---|---|
| Every API call 503s on a fresh server | Correct: the barrier is not initialised. Run the ceremony. |
| A remote officer cannot reach the ceremony | `sealed_bind_host` defaults to loopback. It is separate from every other bind address. |
| Ceremony completes but the server stays sealed | Initialisation and unseal are different steps. For a passphrase, `quicbaas barrier unseal`; for Shamir, a quorum submits its shares through the [API](../barrier/api.md#holder-quorum). |
| `quicbaas init initialize` does not suit a passphrase deployment | Correct. It runs the Shamir ceremony. A passphrase deployment is initialised by `quicbaasd init`, on the daemon's host. |
| `quicbaasd init` says already initialised | It is once-only. You want `barrier unseal` or `barrier status`. |
| Shamir ceremony stalls partway | An officer has not enrolled, or has begun a share claim and not completed it. `quicbaas init status` shows where the ceremony stopped, and `quicbaas init officer list` who is enrolled. |
| Data directory moved and nothing works | The barrier state lives there. Move it back or treat it as a restore. |

## What this feature does not do

- **It does not run twice.** Initialisation is once per barrier. There is no
  re-init that preserves data.
- **It does not unseal.** Ceremony creates; unseal opens. Different verbs,
  different feature.
- **It does not provision hosts.** Getting the binary onto a machine is outside
  this repository.
