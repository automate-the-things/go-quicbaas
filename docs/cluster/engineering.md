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
| Replace, migrate and upgrade calls | `pkg/service/quicbaas.go` |
| REST | `pkg/api/rest/handlers_cluster.go` |
| gRPC | `pkg/api/grpc/server_operations.go` |
| SDK | `sdk/go/client/operations`, `sdk/go/qrdb_cluster.go`, `sdk/go/qrdbcluster` |
| SDK cluster client on REST, QUIC and MCP | `sdk/go/transport/rest/qrdb_cluster_client.go`, `sdk/go/transport/mcp/qrdb_cluster_client.go`, `sdk/go/transport/internal/qrdbclusterwire` |
| CLI | `cmd/quicbaas`, `cmd/quicbaasd` |

## Invariants

- One embedded node per process.
- A member is `<node ID>=<host:port>`. A shard ID or node ID of zero is refused.
- `AddReplica` and `RemoveReplica` change one shard. A cluster with several
  shards needs one call for each shard.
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
- The SDK's `QRDBCluster().Membership` returns `ShardNotFoundError`,
  `NoLeaderError` or `LeaderEndpointUnknownError` (`sdk/go/qrdbcluster`).

## Persistence

Cluster state is in go-qrdb. The `Operations` service stores nothing: migrate,
replace and upgrade are refused as not implemented, and no job is recorded.

## Observability

`/api/v1/health/live` and `/api/v1/health/ready` answer without credentials.
`/metrics` serves Prometheus metrics. No metric reports the leader, node health
or replication lag: read the leader from `quicbaas cluster status` and the rest
from the go-qrdb node.

## Tests

- `test/integration/cluster/`: multi-node tests against
  `test/integration/docker-compose.cluster.yml`, whose node configuration is
  `test/integration/quicbaas-cluster.yaml`.
- `test/integration/node-entrypoint.sh` derives the member identities from the
  node certificates before it starts the daemon.
