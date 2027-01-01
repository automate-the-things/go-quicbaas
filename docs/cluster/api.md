# Cluster — API

> **Status: NORMATIVE** · Last verified: 2026-12-23
> The capability on every transport, with permissions. Feature folder: `docs/cluster/`.

QuicBaaS serves two sets of cluster calls: its own `Cluster` and `Operations`
services, and go-qrdb's cluster, membership and rebalance clients, re-exported
by the Go SDK. Several calls of the first set do no work: some accept the
request, others answer not implemented. The table "What each call does" says which.

## Transport matrix

Unix is gRPC over a Unix socket, so its column equals gRPC. QUIC is the
REST route over HTTP/3 on the REST port, served when TLS is configured; see
[multiprotocol-api](../multiprotocol-api/architecture.md#quic-sdk-client-only).

### Cluster — `sdk/go/client/cluster`

| Capability | REST | gRPC / Unix | QUIC | MCP tool | Embedded SDK | Permission |
|---|---|---|---|---|---|---|
| Cluster status | `GET /api/v1/cluster/status` | `ClusterStatus` | as REST | `quicbaas_cluster_status` | `Status` | `admin:status` |
| List nodes | `GET /api/v1/cluster/nodes/` | from `ClusterStatus` | as REST | from `quicbaas_cluster_status` | `Nodes` | `admin:status` |
| List non-leader nodes | `GET /api/v1/cluster/nodes/non-leader` | MISSING | as REST | MISSING | MISSING | `admin:status` |
| List shards | `GET /api/v1/cluster/shards` | from `ClusterStatus` | as REST | from `quicbaas_cluster_status` | from `Status` | `admin:status` |
| Shard leader | `GET /api/v1/cluster/leader/{shardID}` | `GetLeader` | as REST | `quicbaas_get_leader` | `GetLeader` | `admin:status` |
| Add node | `POST /api/v1/cluster/nodes/` | `AddNode` | as REST | `quicbaas_add_node` | `AddNode` | `admin:add_member` |
| Remove node | `DELETE /api/v1/cluster/nodes/{nodeId}?shard_id=` | `RemoveNode` | as REST | `quicbaas_remove_node` | `RemoveNode` | `admin:remove_member` |
| Create shard | MISSING | `CreateShard` | MISSING | `quicbaas_create_shard` | `CreateShard` | `admin:start_shard` |
| Start rebalance | `POST /api/v1/cluster/rebalance/` | `RebalanceCluster` | as REST | `quicbaas_rebalance_cluster` | `Rebalance` | `rebalance:execute` |
| Rebalance plan | `GET /api/v1/cluster/rebalance/plan` | MISSING | as REST | MISSING | MISSING | `rebalance:plan` |
| Rebalance status | `GET /api/v1/cluster/rebalance/status` | `GetRebalanceProgress` | as REST | `quicbaas_rebalance_status` | `GetRebalanceStatus` | `rebalance:report` |

The SDK `Cluster()` client has `Status`, `Nodes`, `AddNode`, `RemoveNode`,
`RebalanceCluster` and `GetRebalanceProgress`, and its REST transport sends
each to the route above. Over REST, `Status` returns member IDs without
addresses. The SDK `RemoveNode` request names no shard, so the client sends
shard 0, which the server refuses; call the REST, gRPC or MCP form with a shard
ID instead.

`GET /api/v1/cluster/leader` (`admin:status`) takes no shard ID: it returns one
node that leads a shard, or 503 when no node does.
`POST /api/v1/cluster/secret` (`admin:add_member`) is REST only, and is served
only when the cluster CA key strategy delivers material after enrollment
(`tpm-kek`).

### Operations — `sdk/go/client/operations`

| Capability | REST | gRPC / Unix | QUIC | MCP tool | Embedded SDK | Permission |
|---|---|---|---|---|---|---|
| Replace node | `PUT /api/v1/cluster/nodes/{nodeId}/replace` | `ReplaceNode` | as REST | `quicbaas_replace_node` | `ReplaceNode` | `admin:add_member` |
| Migrate data | `POST /api/v1/cluster/migrate/` | `MigrateData` | as REST | `quicbaas_migrate_data` | `MigrateData` | `admin:drain` |
| Migration progress | `GET /api/v1/cluster/migrate/status` | `GetMigrationProgress` | as REST | `quicbaas_migration_progress` | `GetMigrationProgress` | `admin:status` |
| Cancel migration | `DELETE /api/v1/cluster/migrate/` | MISSING | as REST | MISSING | MISSING | `admin:drain` |
| Upgrade node | `POST /api/v1/cluster/upgrade/` | `UpgradeNode` | as REST | `quicbaas_upgrade_node` | `UpgradeNode` | `admin:drain` |
| Upgrade status | `GET /api/v1/cluster/upgrade/status` | `GetUpgradeStatus` | as REST | MISSING | `GetUpgradeStatus` | `admin:status` |

The SDK `Operations` client works over gRPC, Unix and embedded. Its REST and
QUIC transports build `/api/v1/operations/...` paths, which the server does not
serve, and its MCP transport calls tool names the server does not have, such as
`quicbaas_migratedata` for `quicbaas_migrate_data`.

## What each call does

| Call | Effect today |
|---|---|
| Status, nodes, shards, leader | Read go-qrdb's topology. Every node and shard is reported healthy: health is not measured. |
| Add node, remove node | Change the Raft membership of one shard through go-qrdb. A zero shard ID or node ID, or an empty address, is refused. |
| Replace node, REST | Adds the replacement and removes the old node on every shard that holds the old node. Reports success when at least one shard succeeded; not found when no shard holds the node. |
| Replace node, other transports | Checks the request, then answers not implemented. Membership does not change. |
| Create shard | Checks the request, then answers not implemented. |
| Start rebalance | Returns an operation ID. No data moves. |
| Rebalance plan | Returns the present shard count as the target. Computes no moves. |
| Rebalance status | With an operation ID: not found. Without one: `not_running` over REST, refused on the other transports. |
| Migrate, upgrade over REST | Check the request, then answer 501 not implemented, also for the migration status and the upgrade status. The migration status requires `operation_id`. |
| Cancel migration | Requires `operation_id`, then answers 501 not implemented. |
| Migrate, upgrade on other transports | Check the request, then answer not implemented, also for the progress and status calls. No job is recorded. |

## Cluster status over REST

`GET /api/v1/cluster/status` describes the cluster as seen by the node that
answers:

- `node_id` and `raft_address` are that node's own ID and Raft address.
  `raft_address` is left out when the service reports no address for the node.
- `leader_id` names the leader of the first shard.
- each entry of `shards` carries `leader_id` and `is_leader`: whether the
  answering node leads that shard. `is_leader` is left out while the shard has
  no known leader, so an absent value is not the same as `false`.

`GET /api/v1/cluster/shards` returns the same `shards` entries.

## Member identity

`AddNode` takes the shard, the new replica's node ID and Raft address, and its
Raft member `identity`: `spki:<sha256-hex>`, as `qrdbd node-identity --cert`
prints it. The identity may be left out only when the cluster has already
committed one for the replica or its host. The field is `identity` on REST, on
gRPC (`AddNodeRequest` field 4) and on `quicbaas_add_node`. The REST replace
route takes `replacement_node_id`, `replacement_address` and
`replacement_identity`.

### go-qrdb re-exports — `sdk/go` `Client` accessors

These accessors return go-qrdb's own clients over the lazily built qrdb
sub-client, the one `SealStore` and `TenantMgmt` use. QuicBaaS adds no logic
between the caller and go-qrdb. The types are aliases declared in
`sdk/go/qrdb_cluster.go`, `sdk/go/qrdb.go` and `sdk/go/qrdbcluster`.

| Accessor | go-qrdb type | REST / QUIC / MCP | gRPC / Unix | Embedded (`WithEmbeddedQRDB`) |
|---|---|---|---|---|
| `ClusterMgmt().QRDBCluster()` | `*qrdbcluster.Clients` (package `sdk/go/qrdbcluster`): `Membership` (go-qrdb's ClusterClient surface) and `Rebalance` | yes without credentials; with `WithAuthToken`, or over MCP `WithMCPAuthToken` / `WithMCPCredentials`, refused with `Unimplemented` | yes; the `WithAuthToken` bearer rides each call as `authorization` metadata | yes; `Membership` goes to the Admin servicer; `Rebalance` is nil unless `QRDBEmbeddedServicers.Rebalance` is set |
| `QRDBMembership()` | a membership-only `QRDBMembershipClient` view of the qrdb client (no KV or MVCC methods) | yes without credentials; with `WithAuthToken`, or over MCP `WithMCPAuthToken` / `WithMCPCredentials`, refused with InvalidInput (the transport cannot carry them to go-qrdb) | yes; the `WithAuthToken` bearer rides each call as `authorization` metadata, including the calls of the built manager, store, reconfigurer and advertiser | yes, with the `Lease`, `Watch` and `MVCC` servicers in `QRDBEmbeddedServicers` (the CLI wires the node's own); without any of them, refused with `CodeUnimplemented` |
| `QRDBRebalance()` | `transport.RebalanceClient` (`QRDBRebalanceClient`) | yes without credentials; with `WithAuthToken`, or over MCP `WithMCPAuthToken` / `WithMCPCredentials`, refused with InvalidInput (the transport cannot carry them to go-qrdb) | yes; the `WithAuthToken` bearer rides each call as `authorization` metadata | yes, over the `Rebalance` servicer in `QRDBEmbeddedServicers` (the CLI wires the node's own); without it, refused with `errors.QRDBRebalanceUnsupportedError` (`CodeUnimplemented`) |

- Refused with a token: go-qrdb's REST, QUIC and MCP transports take no auth
  option, so a `WithAuthToken` token there is refused rather than silently
  dropped.
- Unix-only server: the socket serves the Admin and Rebalance calls through
  proxies that find the node's own service on each call
  (`pkg/server/grpc_qrdb_service.go`). Until the node is up, the Rebalance
  calls answer `Unimplemented`, the Admin calls fail with an error that says the
  barrier must be unsealed, and `Health` reports the status `sealed`.
- Embedded: no token is forwarded. With `WithEmbeddedQRDB` the calls stay in
  process, so `WithAuthToken` neither rides them nor causes a refusal.
- `TransportEmbedded` without `WithEmbeddedQRDB` fails all three accessors with
  an InvalidInput error.

## Route ownership on a composed node

go-xkms's ServiceModule also registers `GET /api/v1/cluster/status` (and
`GET /api/v1/cluster/members`) on the same unified server. QuicBaaS owns
`/api/v1/cluster/status`: its handler reports every shard the node hosts in the
flat `ClusterStatusResponse` shape the quicbaas SDK and UI decode, whereas the
xkms handler reports a single shard wrapped as `{"status":{...}}`. The composer
states this in `pkg/apimodule/route_precedence.go` (`XKMSRouteExclusions`);
`/api/v1/cluster/members` has no quicbaas counterpart and is served by go-xkms.
