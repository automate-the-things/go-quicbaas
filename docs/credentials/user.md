# Credentials — User Guide

> **Status: NORMATIVE** · Last verified: 2026-12-27

Named credentials keep secret values, such as passwords and API keys, on the
node under a name. A value can be rotated to a new version while the
previous version stays readable for a grace period, so readers can move to
the new value one at a time.

The credential service comes from go-qrdb; its own guide is
[go-qrdb's credentials user guide](https://github.com/jeremyhahn/go-qrdb/blob/main/docs/credentials/user.md).
Certificates are a different feature; see
[Certificate Authority](../certificate-authority/user.md).

## Prerequisites

- A running node that has been initialised and unsealed. Values are kept
  across a restart only when the node runs with `seal.enabled: true`; without
  it they are held in memory. See
  [Architecture](architecture.md#which-credential-service-a-node-serves).
- The `quicbaas` command, pointed at the node with `--transport` and
  `--address` (by default the local Unix socket).
- An identity holding the `credentials:*` permission of each verb you use;
  the list is in [API](api.md).

## First run

Store a value, read it back and look at its versions:

```bash
quicbaas credential submit api-key --value "$API_KEY"
quicbaas credential retrieve api-key
quicbaas credential versions api-key
quicbaas credential list
```

On a node without the seal, `submit` refuses a name that already has a value;
use `rotate` to change it.

To reach a remote node over REST instead of the local socket:

```bash
quicbaas --transport rest --address kms.example.com:8443 --tls \
  --tls-ca ca.crt credential list
```

## Common tasks

### Rotate a value with a grace period

```bash
quicbaas credential rotate db-password --value "$NEW_PASSWORD" --grace 24h
```

The output names the previous and the new version and the time until which
the previous version stays readable. Without `--grace` the previous version
is wiped at once.

### Read an older version during the grace period

```bash
quicbaas credential retrieve db-password --version 1
```

Once the grace period has elapsed, the old version is refused.

### Remove expired versions

```bash
quicbaas credential gc db-password
```

Expired versions are not removed on their own; run `gc` per name, for
example from a scheduled job.

### Delete a credential

```bash
quicbaas credential delete db-password
```

This removes the current value. On a node with `seal.enabled: true`, an older
version still in its grace period stays readable by number until the grace
period ends.

### Use JSON output in scripts

`list`, `rotate` and `versions` take `--output json`.

## Credentials made by dynamic secrets

Dynamic secrets store each credential they generate under a name of the
form `dynamic-<id>`. Such a credential can be read only while its lease is
active, and a submit, rotate or delete by hand does not change it; it changes
only through its lease. See [Dynamic Secrets](../secrets/dynamic-secrets.md).

## Troubleshooting

| Symptom | Cause and fix |
|---|---|
| Not found | The name or version does not exist, or the version's grace period has elapsed. Check with `credential list` and `credential versions <name>`. |
| Unavailable | The node is sealed. Unseal it and retry. |
| Already exists | The node runs without the seal and `submit` named a credential that has a value. Use `rotate`. |
| Unimplemented | The node serves no credential service. |
| Permission denied | Your identity lacks the verb's `credentials:*` permission. |
| `retrieve` waits and then times out | The node uses the in-memory `manual` strategy and no value has been submitted for the name yet. Submit it, or raise `--timeout`. |
| A `dynamic-<id>` credential is refused | Its lease has expired or been revoked, or the call tried to change it. Request a new one through dynamic secrets. |
| A missing name or value is reported | Every verb except `list` needs a name; `submit` and `rotate` need `--value`. |

More detail: [CLI](cli.md), [API](api.md), [Architecture](architecture.md),
[Engineering](engineering.md).
