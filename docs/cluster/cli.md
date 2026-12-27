# Cluster — CLI

> **Status: NORMATIVE** · Last verified: 2026-08-19
> Every verb and flag, with runnable examples. Feature folder: `docs/cluster/`.

Cluster management commands for monitoring QuicBaaS cluster nodes.

## Commands

### status

Show cluster status and node information.

```bash
quicbaas cluster status
```

#### Flags
- `--address string`: QuicBaaS server address (default: "localhost:50051")
- `--timeout duration`: Request timeout (default: 10s)
- `--output string`: Output format (json, table) (default: "table")

#### Examples

```bash
# Show cluster status
quicbaas cluster status

# Show cluster status for specific server
quicbaas cluster status --address localhost:50051

# Show status as JSON
quicbaas cluster status --output json

# Show status with custom timeout
quicbaas cluster status --timeout 30s
```

## Output

The cluster status command displays:
- **Cluster Health**: Overall cluster health status
- **Leader ID**: Current Raft leader node ID
- **Total Nodes**: Total number of nodes in the cluster
- **Ready Nodes**: Number of nodes ready to serve traffic
- **Node Details**: Individual node information including:
  - Node ID
  - Address
  - Role (Leader/Follower)
  - Health status
  - Last seen timestamp
- **Raft Groups**: Information about Raft groups if available

## Notes

- Cluster status is retrieved from the server's Raft implementation
- Leader election is handled automatically by the Raft protocol
- Nodes are considered healthy if they respond to heartbeat messages
- Use this command to monitor cluster health and troubleshoot issues


---

## quicbaas node

The members of the cluster.

### Overview

The server holds the membership. These commands ask it for the members, add a
member and remove one. They keep no list of nodes of their own, and they work
on every transport the CLI has.

A node ID is the node's number, greater than 0. An address is the node's Raft
address in the form `host:port`, not the address of its API.

### Commands

#### add

Add a node to every shard of the cluster.

```bash
quicbaas node add <node-id> <address>
```

The server admits a node it has not seen before only with the node's Raft
identity, and this command does not send one. Add such a node through the API:
see [Replace a node](#replace-a-node). The command itself adds a node whose
identity, or whose host's identity, the cluster has already committed.

##### Flags
- `--output string`: Output format (json, table) (default: "table")

##### Examples

```bash
# Add node 4
quicbaas node add 4 10.0.0.4:63000

# Show the shards the server added it to as JSON
quicbaas node add 4 10.0.0.4:63000 --output json
```

#### remove

Remove a node from every shard of the cluster it is a member of.

```bash
quicbaas node remove <node-id>
```

##### Flags
- `--output string`: Output format (json, table) (default: "table")

##### Examples

```bash
# Remove node 3
quicbaas node remove 3
```

#### list

List the members of the cluster as the server reports them: the node ID, the
address and the status of each.

```bash
quicbaas node list
```

##### Flags
- `--output string`: Output format (json, table) (default: "table")

##### Examples

```bash
# List all nodes
quicbaas node list

# List nodes with JSON output
quicbaas node list --output json
```

The status is `HEALTHY`, `UNHEALTHY`, `LEAVING` or `UNKNOWN`.

### One shard at a time

The server changes the members of one shard per call. `node add` and
`node remove` read the shards from the cluster status and change them one after
the other. If the server refuses a shard, the command stops, exits non-zero and
names the shards it has already changed. Run it again to go on with the others.

`node add` fails if the node is already a member of every shard, and
`node remove` fails if it is a member of none.

### Replace a node

There is no `node replace` command. To replace a node, add the new one and then
remove the old one:

1. Give the new node a number the cluster has not used, and start it with
   `raft.join: true`.
2. Add it with its identity through the API, once for each shard that
   `quicbaas cluster status` shows. The identity is `spki:<sha256-hex>`, as
   `qrdbd node-identity --cert <node.crt>` prints it. `POST
   /api/v1/cluster/nodes/` takes this body; see [API](api.md) for the other
   transports:

   ```json
   {
     "shard_id": 1,
     "node_id": 5,
     "address": "10.0.0.5:63000",
     "identity": "spki:<sha256-hex>"
   }
   ```

3. Check that `quicbaas node list` shows the new node.
4. Remove the old number: `quicbaas node remove 2`.


---

## quicbaas rebalance

Cluster rebalancing operations for QuicBaaS.

### Overview

Commands for managing cluster data rebalancing to maintain balanced data distribution across cluster nodes by moving data from overloaded shards to underutilized ones.

### Commands

#### start

Start rebalancing data across cluster shards.

```bash
quicbaas rebalance start
```

##### Flags
- `--server string`: QuicBaaS server address (default: "localhost:50051")
- `--timeout duration`: Request timeout (default: 30s)
- `--target-imbalance float`: Target imbalance ratio (0.1 = 10%) (default: 0.1)
- `--max-concurrent int`: Max simultaneous transfers (default: 2)
- `--min-keys int64`: Minimum keys per shard (default: 1000)
- `--dry-run`: Plan without executing
- `--rate-limit int`: Rate limit in KB/s (default: 10240)
- `--output string`: Output format (json, table) (default: "table")
- `--follow`: Follow rebalance progress

##### Examples

```bash
# Start rebalancing with default settings
quicbaas rebalance start

# Start rebalancing with custom imbalance target
quicbaas rebalance start --target-imbalance 0.05

# Dry run to see rebalance plan without executing
quicbaas rebalance start --dry-run

# Rebalance with limited concurrency and bandwidth
quicbaas rebalance start \
  --max-concurrent 1 \
  --rate-limit 5120 \
  --follow
```

#### status

Check the progress of an ongoing rebalance operation.

```bash
quicbaas rebalance status --operation <operation-id>
```

##### Flags
- `--server string`: QuicBaaS server address (default: "localhost:50051")
- `--timeout duration`: Request timeout (default: 10s)
- `--operation string`: Operation ID to check (required)
- `--output string`: Output format (json, table) (default: "table")

##### Examples

```bash
# Check rebalance status for a specific operation
quicbaas rebalance status --operation op-123

# Check rebalance status with JSON output
quicbaas rebalance status --operation op-123 --output json
```

#### plan

Show the rebalance plan without executing it (dry-run).

```bash
quicbaas rebalance plan
```

##### Flags
- `--server string`: QuicBaaS server address (default: "localhost:50051")
- `--timeout duration`: Request timeout (default: 10s)
- `--target-imbalance float`: Target imbalance ratio (0.1 = 10%) (default: 0.1)
- `--output string`: Output format (json, table) (default: "table")

##### Examples

```bash
# Show rebalance plan
quicbaas rebalance plan

# Show plan with JSON output
quicbaas rebalance plan --output json

# Show plan with custom target imbalance
quicbaas rebalance plan --target-imbalance 0.05
```

### Rebalance Process

1. **Analysis**: Analyze current data distribution
2. **Planning**: Create rebalance plan to achieve target imbalance
3. **Execution**: Move data from overloaded to underutilized shards
4. **Verification**: Verify data integrity after moves
5. **Completion**: Generate rebalance report

### Configuration

#### Target Imbalance
- **0.1 (10%)**: Allow up to 10% deviation from average (default)
- **0.05 (5%)**: Stricter balance, more rebalancing
- **0.15 (15%)**: More relaxed balance, less rebalancing

#### Max Concurrent
- Number of simultaneous shard transfers
- Lower values reduce cluster load
- Higher values speed up rebalancing

#### Min Keys Per Shard
- Minimum keys before triggering rebalance
- Prevents rebalancing small shards
- Default: 1000 keys

#### Rate Limit
- Bandwidth limit in KB/s
- Controls network usage
- Default: 10 MB/s (10240 KB/s)

### Plan Output

The rebalance plan includes:
- Source and target shards for each move
- Number of keys and bytes to move
- Estimated time for each move
- Overall estimated completion time
- Current and projected imbalance ratios

### Notes

- Rebalancing is non-blocking and can run in the background
- Dry-run mode shows what would be done without executing
- Follow mode displays real-time progress updates
- Rebalancing improves query performance by distributing load evenly
- Imbalance is calculated as: max(shard_size) / avg(shard_size) - 1


---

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
The Operations API is served on gRPC and embedded only: the REST routes are
not served and there is no MCP tool (see [api.md](api.md)), so on those
transports the call fails. There is no `--local` mode.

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
quicbaas upgrade start v2.0.0 --transport grpc --address kms.example.com:50051 \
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
