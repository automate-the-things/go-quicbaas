# Cluster — CLI

> **Status: NORMATIVE** · Last verified: 2026-12-23
> Every verb and flag, with runnable examples. Feature folder: `docs/cluster/`.

The verbs `quicbaas cluster`, `node`, `rebalance` and `upgrade`. All use the
global connection flags: `--address`, `--transport` (`grpc`, `rest`, `quic`,
`unix`, `mcp`, `embedded`), `--timeout` (default `30s`), `--tls`, `--tls-ca`,
`--tls-cert`, `--tls-key`.

| Verb | What it does today |
|---|---|
| `cluster status` | Reads one shard's members and leader from the server. |
| `node add`, `remove`, `replace`, `list` | Work on an empty list inside the CLI process. They never contact a server and change no cluster. |
| `rebalance start` | Plans a rebalance and runs the plan through go-qrdb. |
| `rebalance plan` | Shows the plan. Nothing moves. |
| `rebalance status` | Shows how evenly the shards are spread. |
| `upgrade start`, `status` | Record and read a job. No node is upgraded. |

To change Raft membership, use the REST, gRPC, MCP or SDK call: see
[user.md](user.md).

## quicbaas cluster status

Shows the members and the leader of one shard.

| Flag | Type | Default | Effect |
|---|---|---|---|
| `--shard` | uint64 | `1` | The shard to read; `1` is the system shard. |
| `--output` | string | `table` | `table` or `json`. |

The table shows the shard, its leader, and each replica's ID, address and role.
Node health is not reported. The JSON fields are `shard_id`, `shard_present`,
`leader_id`, `has_leader` and `members` (`replica_id`, `address`, `leader`).

A node without Raft (`quicbaasd start`) has no system shard: the command says so,
sets `shard_present` to `false` and exits 0. Any other shard the node does not
have is an error.

```bash
quicbaas cluster status --address kms.example.com:9443
quicbaas cluster status --address kms.example.com:9443 --shard 2 --output json --timeout 10s
```

## quicbaas node

These verbs keep their nodes in the memory of one CLI process, so nothing
survives from one command to the next.

| Command | Result |
|---|---|
| `quicbaas node add <node-id> <address>` | Prints success; no cluster changes. |
| `quicbaas node remove <node-id>` | Fails: the node is not found. |
| `quicbaas node replace <old-id> <new-id> <address>` | Prints success; no cluster changes. |
| `quicbaas node list` | Prints an empty list. |

| Flag | Verbs | Type | Default |
|---|---|---|---|
| `--health-check-interval` | `add` | duration | `30s` |
| `--health-check-timeout` | `add` | duration | `5s` |
| `--evacuation-timeout` | `remove`, `replace` | duration | `30m` |
| `--verify-data` | `remove`, `replace` | bool | `true` |
| `--auto-replace` | `replace` | bool | `false` |
| `--output` | all | string | `table` (`table` or `json`) |

```bash
quicbaas node list --output json
```

## quicbaas rebalance

The three verbs call go-qrdb's rebalance service. A `--target-imbalance` outside
0 to 1, or a negative `--max-moves`, is refused before the server is contacted.

### rebalance start

Makes a plan, prints its moves, runs it, and prints the moves completed and
failed, the duration and the imbalance after it. The command waits for the
result; there is no operation ID.

| Flag | Type | Default | Effect |
|---|---|---|---|
| `--target-imbalance` | float | `0.1` | Tolerated imbalance, as a fraction from 0 to 1. |
| `--max-moves` | int | `0` | Most shard moves in the plan; `0` is no limit. |
| `--dry-run` | bool | `false` | Print the plan without running it. |
| `--output` | string | `table` | `table` or `json`. |

```bash
quicbaas rebalance start --address kms.example.com:9443 --max-moves 5
```

### rebalance status

Prints the balance report: for each node its shard count, leader count, keys and
bytes, then the imbalance and the hotspots.

| Flag | Type | Default | Effect |
|---|---|---|---|
| `--output` | string | `table` | `table` or `json`. |

```bash
quicbaas rebalance status --output json
```

### rebalance plan

Prints the plan that `rebalance start` would run, as `rebalance start --dry-run`
does: the present imbalance, the estimated duration, and each move with its
shard, source, target and estimated bytes.

| Flag | Type | Default | Effect |
|---|---|---|---|
| `--target-imbalance` | float | `0.1` | Tolerated imbalance, as a fraction from 0 to 1. |
| `--max-moves` | int | `0` | Most shard moves in the plan; `0` is no limit. |
| `--output` | string | `table` | `table` or `json`. |

```bash
quicbaas rebalance plan --target-imbalance 0.05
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
