# Bootstrap — User Guide

> **Status: NORMATIVE** · Last verified: 2026-12-23

This guide takes an empty data directory to a running, unsealed server with one
administrator.

## Prerequisites

- A host and a data directory you will keep. The barrier lives in it.
- `iam.spiffe_trust_domain` set in the configuration file. See
  [the CLI page](cli.md#prerequisite-iamspiffe_trust_domain-required).
- A barrier strategy: a passphrase, or Shamir shares held by officers.
- For Shamir: each officer has a key pair and a certificate request (CSR).

## First run with a passphrase

```bash
quicbaasd init --config /etc/quicbaas/config.yaml \
  --data-dir /var/lib/quicbaas \
  --barrier-strategy passphrase \
  --passphrase "$PASSPHRASE" \
  --so-pin "$SO_PIN" --user-pin "$USER_PIN"

quicbaasd start --config /etc/quicbaas/config.yaml --data-dir /var/lib/quicbaas
```

The server starts sealed. Unseal it from another shell on the same host:

```bash
printf '%s' "$PASSPHRASE" | quicbaas barrier unseal --passphrase-stdin
quicbaas barrier status
```

The daemon reads no passphrase from the environment or a file. A server that
must unseal at start with no person needs a hardware or cloud strategy; see
[Barrier](../barrier/engineering.md#seal-strategy-sealstrategy).

### Collect the administrator's credential

First boot writes the certificate and key to the data directory:

```
<data-dir>/admin/admin.crt
<data-dir>/admin/admin.key
```

Copy both to the administrator's machine over a secure channel, then delete them
from the server. Log in with `quicbaas auth login --method mtls`.

To keep the private key off the server, set `auth.bootstrap_admin_csr_path` to
the administrator's CSR before `quicbaasd init`. Only `admin.crt` is written.

Init also enrols the extra login factors in `auth.admin_factors`, or those given
with `--admin-factor`. To bind the certificate of the administrator's PIV key
instead, set `auth.bootstrap_admin_piv_cert_path` before `quicbaasd init`; then
nothing is written and no extra factor is enrolled.

## First run with Shamir shares

Read [the Shamir flow](cli.md#shamir-flow) first: this version has no verb that
seals the shares to officers. The server starts sealed, and the administrator is
created after the first unseal.

## Common tasks

### See how far the ceremony is

```bash
quicbaas init status
quicbaas init officer list
```

This build's CLI has no `claim-cert`, `claim-share` or `enroll-external-officer`
verb; an officer claims over the [API](api.md#ceremony).

### Let remote officers reach a sealed server

Before unseal the server listens on loopback and its Unix socket only. Set
`server.sealed_bind_host` to a routable address for the ceremony, and set it back
afterwards.

### Get a server's CA bundle on a new machine

```bash
quicbaas bootstrap spki --server-url https://quicbaas.example.com:8443 \
  --spki-pin <sha256-hex> --bundle-output ca.pem
```

Use `dane` if the server publishes DNSSEC-signed TLSA records, `noise` if you have
its bootstrap public key, and `spki` if you have a pin. `direct` verifies nothing
extra. `auto` tries them in that order and ends with `direct`.

## Troubleshooting

| Symptom | Cause and fix |
|---|---|
| Most API calls answer 503 on a new server | The barrier is sealed. Unseal it. |
| `quicbaas init initialize` or `sign-csr` is refused | These need an unsealed server and an authorized login. |
| A remote officer cannot connect | `server.sealed_bind_host` is loopback by default. |
| `iam.spiffe_trust_domain is required` | Set it in the configuration file. |
| Init says it already ran | It runs once for each data directory. Use `quicbaas barrier status`. |
| Init or start refuses `bootstrap.seed` | This build does not apply a seed. Remove the key. |
| The server refuses to start without an administrator | The message names the cause. Fix it and start again; first boot resumes. |

## See also

- [Barrier user guide](../barrier/user.md)
- [Certificate authority user guide](../certificate-authority/user.md)
