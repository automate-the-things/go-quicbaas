# Cluster — CLI

> **Status: NORMATIVE** · Last verified: 2026-12-23
> Every verb and flag, with runnable examples. Feature folder: `docs/cluster/`.

The verbs `quicbaas cluster`, `node`, `rebalance` and `upgrade`. All use the
global connection flags: `--address`, `--transport` (`grpc`, `rest`, `quic`,
`unix`, `mcp`, `embedded`), `--timeout` (default `30s`), `--tls`, `--tls-ca`,
`--tls-cert`, `--tls-key`.

| Verb | What it does today |
|---|---|
| `cluster status` | Reads the live cluster from the server. |
| `node add`, `remove`, `list` | Change and read the membership the server holds. |
| `node replace` | Works on an empty list inside the CLI process. It never contacts a server and changes no cluster. |
| `rebalance start`, `plan` | Ask the server to start a rebalance. The server returns an operation ID and moves nothing. |
| `rebalance status` | Always answers not found. |
| `upgrade start`, `status` | Record and read a job. No node is upgraded. |

## quicbaas cluster status

Shows cluster status and node information.

| Flag | Type | Default | Effect |
|---|---|---|---|
| `--output` | string | `table` | `table` or `json`. |

The table shows cluster health, leader ID, node counts, each node and the Raft
groups. Health is not measured: every member the server lists is counted as
ready.

```bash
quicbaas cluster status --address kms.example.com:9443
quicbaas cluster status --address kms.example.com:9443 --output json --timeout 10s
```

## quicbaas node

The server holds the membership. `add`, `remove` and `list` ask it for the
members, add a member and remove one, on every transport. `replace` keeps its
nodes in the memory of one CLI process, so nothing survives from one command to
the next.

| Command | Result |
|---|---|
| `quicbaas node add <node-id> <address>` | Adds the node to every shard that lacks it. Fails if no shard does. |
| `quicbaas node remove <node-id>` | Removes the node from every shard it is a member of. Fails if there is none. Moves no data. |
| `quicbaas node list` | Prints the node ID, address and status of each member. The status is always `HEALTHY`: health is not measured. |
| `quicbaas node replace <old-id> <new-id> <address>` | Prints success; no cluster changes. |

For `add` and `remove`, a node ID is a number greater than 0 and an address is
the node's Raft address, `host:port`, not the address of its API.

| Flag | Verbs | Type | Default |
|---|---|---|---|
| `--evacuation-timeout` | `replace` | duration | `30m` |
| `--verify-data` | `replace` | bool | `true` |
| `--auto-replace` | `replace` | bool | `false` |
| `--output` | all | string | `table` (`table` or `json`) |

```bash
quicbaas node list --output json
quicbaas node add 4 node4.example.com:63000
quicbaas node remove 3
```

The server changes one shard per call, so `add` and `remove` change the shards
one after the other. If the server refuses a shard, the command stops, exits
non-zero and names the shards it has already changed. Run it again to go on with
the others.

`node add` sends no Raft identity. It works for a node whose identity, or whose
host's identity, the cluster has already committed. Add any other node through
the API: see [Add a node](user.md#add-a-node).

### Replace a node

`quicbaas node replace` does not reach the server. Use the REST replace route,
see [Replace a failed node](user.md#replace-a-failed-node), or do it in steps:

1. [Add the new node](user.md#add-a-node) under a number the cluster has not
   used.
2. Check that `quicbaas node list` shows it.
3. Remove the old number, for example `quicbaas node remove 2`.

## quicbaas rebalance

### rebalance start

Sends a start request with the strategy `round_robin` and prints the operation
ID.

| Flag | Type | Default | Effect |
|---|---|---|---|
| `--target-imbalance` | float | `0.1` | Printed; not sent to the server. |
| `--max-concurrent` | int | `2` | Printed; not sent to the server. |
| `--min-keys` | int64 | `1000` | Printed; not sent to the server. |
| `--rate-limit` | int | `10240` | KB/s. Printed; not sent to the server. |
| `--dry-run` | bool | `false` | Printed; the start request is still sent. |
| `--follow` | bool | `false` | Polls the status until the global `--timeout`; the status is never found. |
| `--output` | string | `table` | `table` or `json`. |

```bash
quicbaas rebalance start --address kms.example.com:9443
```

### rebalance status

| Flag | Type | Default | Effect |
|---|---|---|---|
| `--operation` | string | none, required | Operation ID from `rebalance start`. |
| `--output` | string | `table` | `table` or `json`. |

The server keeps no rebalance operation, so the command fails with not found.

```bash
quicbaas rebalance status --operation rebalance-<id>
```

### rebalance plan

Sends the same start request as `rebalance start` and prints its operation ID.
It shows no moves.

| Flag | Type | Default | Effect |
|---|---|---|---|
| `--target-imbalance` | float | `0.1` | Printed; not sent to the server. |
| `--output` | string | `table` | Accepted; not used. |

```bash
quicbaas rebalance plan
```

## quicbaas upgrade

Records a node upgrade job through the Operations API (`UpgradeNode`,
`GetUpgradeStatus`) and reads it back.

**The server records the job and does nothing else.** `UpgradeNode` stores an
`upgrade-<uuid>` job with status `initiated` in the serving process's memory
and returns. It does not drain, stop, replace or restart any node, and the job
never moves past `initiated`. `current_version` is the fixed placeholder
`1.0.0`. Jobs are lost when the server restarts. Upgrade a node by replacing
its binary or image and restarting it; this verb does not do that for you.

Both verbs use the active SDK transport (global `--transport`, `--address`).
They work over gRPC, Unix and embedded. The SDK's REST and MCP transports do not
reach the server's upgrade calls (see [api.md](api.md)), so there the command
fails.

### upgrade start

```bash
quicbaas upgrade start <version> [flags]
```

Creates an upgrade job for `<version>` and prints its operation ID.

| Flag | Type | Default | Effect |
|---|---|---|---|
| `--node-id` | uint64 | `0` | Node to upgrade; `0` means all nodes. Sent to the server. |
| `--server` | string | `""` | Server address; overrides global `--address`. |
| `--output` | string | `table` | `table` or `json`. |
| `--follow` | bool | `false` | Poll status every 3 s until the job reaches `completed`, `failed` or `rolled_back`. |
| `--tls-cert`, `--tls-key`, `--tls-ca` | string | `""` | Client certificate, key and CA. Each fills the matching global flag when that flag is unset. |
| `--max-unavailable` | int | `1` | Accepted and printed; not sent to the server. |
| `--wait-time` | duration | `30s` | Accepted and printed; not sent to the server. |
| `--health-timeout` | duration | `2m` | Accepted and printed; not sent to the server. |
| `--rollback-on-failure` | bool | `true` | Accepted and printed; not sent to the server. |
| `--drain-timeout` | duration | `5m` | Accepted; not sent to the server. |
| `--verify-compatibility` | bool | `true` | Accepted; not sent to the server. |
| `--skip-backup` | bool | `false` | Accepted; not sent to the server. |

Refusals:

- Anything other than exactly one positional `<version>` is a usage error.
- If both `--server` and `--address` are empty, the command fails with a
  configuration error (`NotConfiguredError`) before it contacts any server.
  It never falls back to a built-in address.
- An `--output` other than `table` or `json` is refused, but only after the
  job has been created.
- `--follow` stops at the global `--timeout` (default `30s`) with a deadline
  error. Because the job stays `initiated`, `--follow` always ends this way.

```bash
quicbaas upgrade start v2.0.0 --transport grpc --address kms.example.com:9443 \
  --tls-cert client.pem --tls-key client-key.pem --tls-ca ca.pem
quicbaas upgrade start v2.0.0 --node-id 2 --output json
```

### upgrade status

```bash
quicbaas upgrade status --operation <operation-id> [flags]
```

Prints the job's status, progress and versions. `Nodes Upgraded` and
`Total Nodes` are always `0`: the server does not report them.

| Flag | Type | Default | Effect |
|---|---|---|---|
| `--operation` | string | `""` | Operation ID from `upgrade start`. Required in practice (see below). |
| `--server` | string | `""` | Server address; overrides global `--address`. |
| `--output` | string | `table` | `table` or `json`. |
| `--tls-cert`, `--tls-key`, `--tls-ca` | string | `""` | As for `upgrade start`. |

Refusals (all exit non-zero):

- Empty `--operation`: the server requires a job ID. The flag's help text says
  an empty value means "current upgrade"; the server does not support that.
- Unknown operation ID: not found.
- An ID of a job that is not an upgrade (for example a migration): invalid
  input.
- An `--output` other than `table` or `json`.

```bash
quicbaas upgrade status --operation upgrade-<uuid>
quicbaas upgrade status --operation upgrade-<uuid> --output json
```
