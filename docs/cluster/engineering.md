# Cluster — Engineering

> **Status: NORMATIVE** · Last verified: 2026-12-23
> Implementation contract: exported surface, invariants, errors, configuration, tests. Feature folder: `docs/cluster/`.

## Code map

| Part | Location |
|---|---|
| Node start, go-qrdb config, member list | `pkg/server/qrdb_node.go` |
| Raft mTLS sources (`raft` build tag) | `pkg/server/qrdb_node_cluster.go` |
| Client CA exchange between members | `pkg/server/cluster_client_cas.go` |
| Development cluster | `pkg/server/devcluster`, `pkg/config/devcluster.go` |
| Service calls | `pkg/service/quicbaas.go` |
| REST | `pkg/api/rest/handlers_cluster.go` |
| gRPC | `pkg/api/grpc/server_cluster.go`, `server_operations.go` |
| SDK | `sdk/go/client/cluster`, `sdk/go/client/operations`, `sdk/go/qrdb_cluster.go` |
| CLI | `cmd/quicbaas`, `cmd/quicbaasd` |

## Invariants

- One embedded node per process.
- A member is `<node ID>=<host:port>`. A shard ID or node ID of zero is refused.
- `AddNode` and `RemoveNode` change one shard. A cluster with several shards
  needs one call for each shard. `quicbaas node add` and `node remove` make
  those calls one after the other and stop at the first refusal.
- `quicbaas node add`, `remove` and `list` keep no node list: go-qrdb holds the
  membership. `quicbaas node replace` still works on a list inside the CLI
  process.
- Every multi-member cluster uses mTLS and member identities.
- No default binds every interface for Raft: see
  [Raft addresses](architecture.md#raft-addresses).

## Configuration

| Key | Meaning |
|---|---|
| `server.mode` | `standalone`, `cluster` or `devcluster`. |
| `raft.node_id`, `raft.deployment_id` | Node and cluster number. |
| `raft.raft_address`, `raft.listen_address`, `raft.listen_host` | Advertised and bound addresses. |
| `raft.join_addresses`, `raft.member_identities`, `raft.join` | Members, their identities, join mode. |
| `raft.tls_cert_file`, `raft.tls_key_file`, `raft.tls_ca_file` | Raft mTLS files. |
| `raft.raft_enrollment.*` | Automatic Raft mTLS. |
| `raft.election_rtt`, `raft.heartbeat_rtt`, `raft.rtt_millisecond` | Raft timing. |
| `raft.snapshot_entries`, `raft.compaction_overhead` | Snapshot and log retention. |
| `devcluster.host`, `node_count`, `data_dir`, `base_ports.*`, `unix_socket_pattern` | Development cluster: defaults `localhost`, `3`, `./dev-data`, gRPC `9290`, REST `8080`, MCP `11443`, Raft `63001`, `/tmp/quicbaas-node-{n}.sock`. |

There is no `cluster:` or `membership:` section.

`QRDB_NOSYNC_WRITES=1` turns off storage fsync for tests. Never set it in
production.

## Errors

- A failed node start returns `QRDBNodeError` with the stage that failed.
- An advertised address without a host is refused with
  `RaftAdvertisedHostError`.
- Creating a shard returns not implemented. Rebalance progress returns not
  found.

## Persistence

Cluster state is in go-qrdb. Migrate, replace and upgrade jobs of the
`Operations` service are in process memory and are lost on restart.

## Observability

`/api/v1/health/live` and `/api/v1/health/ready` answer without credentials.
`/metrics` serves Prometheus metrics. No metric reports the leader, node health
or replication lag: read those from `quicbaas cluster status` and from the
go-qrdb node.

## Tests

- `test/integration/cluster/`: multi-node tests against
  `test/integration/docker-compose.cluster.yml`, whose node configuration is
  `test/integration/quicbaas-cluster.yaml`.
- `test/integration/node-entrypoint.sh` derives the member identities from the
  node certificates before it starts the daemon.
