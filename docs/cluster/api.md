# Cluster — API

> **Status: NORMATIVE** · Last verified: 2026-12-23
> The capability on every transport, with permissions. Feature folder: `docs/cluster/`.

go-qrdb serves cluster status, membership and rebalancing. The Go SDK
re-exports go-qrdb's clients for them, and QuicBaaS has no cluster service of
its own. QuicBaaS serves only the `Operations` calls: replace, migrate and
upgrade. Those check a request and answer not implemented; the table "What each
call does" says what each answers.

## Transport matrix

Unix is gRPC over a Unix socket, so its column equals gRPC. QUIC is the
REST route over HTTP/3 on the REST port, served when TLS is configured; see
[multiprotocol-api](../multiprotocol-api/architecture.md#quic-sdk-client-only).

### Cluster membership and rebalance — served by go-qrdb

The gRPC names are methods of `qrdb.v1.QRDBService`. The SDK names are methods
of `ClusterMgmt().QRDBCluster()`: the first five are on `Membership`, the others
on `Rebalance`.

| Capability | REST | gRPC / Unix | QUIC | MCP tool | SDK | Permission |
|---|---|---|---|---|---|---|
| Members | `GET /peers` | `Peers` | as REST | `qrdb_peers` | `Members`, `WatchMembership` | `admin:peers` |
| Shard leader | `GET /admin/shards/{id}/state` | `GetShardState` | as REST | `qrdb_shard_state` | `Leader` | `admin:shard_state` |
| Leader's endpoint | MISSING | from `Peers` | MISSING | MISSING | `LeaderEndpoint` | `admin:peers` |
| Add a replica | `POST /membership/add` | `AddMember` | as REST | `qrdb_add_member` | `AddReplica` | `admin:add_member` |
| Remove a replica | `POST /membership/remove` | `RemoveMember` | as REST | `qrdb_remove_member` | `RemoveReplica` | `admin:remove_member` |
| Shard statistics | `GET /v1/rebalance/shards/{id}` | `RebalanceGetShardStats` | as REST | `qrdb_rebalance_shard_stats` | `GetShardStats` | `rebalance:stats` |
| Rebalance plan | `POST /v1/rebalance/plan` | `RebalanceCreatePlan` | as REST | `qrdb_rebalance_plan` | `CreateRebalancePlan` | `rebalance:plan` |
| Run a rebalance plan | `POST /v1/rebalance/execute` | `RebalanceExecute` | as REST | `qrdb_rebalance_execute` | `ExecuteRebalance` | `rebalance:execute` |
| Balance report | `GET /v1/rebalance/report` | `RebalanceGetImbalanceReport` | as REST | `qrdb_rebalance_report` | `GetImbalanceReport` | `rebalance:report` |

Over gRPC only the system tenant may call `GetShardState`, `AddMember`,
`RemoveMember` and the `Rebalance*` methods.

The TypeScript and JavaScript SDKs call go-qrdb's routes directly:

| SDK call (TypeScript / JavaScript) | go-qrdb route | Permission |
|---|---|---|
| `cluster.status()` / `clusterStatus()` | `GET /status` | `admin:status` |
| `cluster.peers()` / `getPeers()`, `getLeader(shardId)` | `GET /peers` | `admin:peers` |
| `cluster.topology()` / `getTopology()` | `GET /admin/topology` | `admin:topology` |
| `cluster.addMember(req)` / `addNode(...)` | `POST /membership/add` | `admin:add_member` |
| `cluster.removeMember(req)` / `removeNode(...)` | `POST /membership/remove` | `admin:remove_member` |
| — / `createShard(...)` | `POST /admin/shards` | `admin:start_shard` |

The add and remove calls throw unless the reply's `status` is `ok`. The
JavaScript client also throws for an ID above 2^53 - 1, which a JavaScript
number cannot hold reliably. The TypeScript client returns such an ID as its
decimal string.

`POST /api/v1/cluster/secret` (`admin:add_member`) is QuicBaaS's own and REST
only. It is served only when the cluster CA key strategy delivers material after
enrollment (`tpm-kek`).

### Operations — `sdk/go/client/operations`

| Capability | REST | gRPC / Unix | QUIC | MCP tool | Embedded SDK | Permission |
|---|---|---|---|---|---|---|
| Replace node (refused) | `PUT /api/v1/cluster/nodes/{nodeId}/replace` | `ReplaceNode` | as REST | `quicbaas_replace_node` | `ReplaceNode` | `admin:add_member` |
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
| Members, shard leader | Read one shard from go-qrdb. No call reports node or shard health. |
| Add, remove a replica | Change the Raft membership of one shard through go-qrdb. |
| Rebalance plan, balance report | Read go-qrdb's shard placement. Nothing moves. |
| Run a rebalance plan | go-qrdb moves the shards of the plan and returns the moves completed and failed. There is no operation ID. |
| Replace node | Refused on every transport as not implemented: REST and QUIC answer 501, gRPC `Unimplemented`, the MCP tool an error. No job starts and membership does not change. Add the new member, then remove the old one, on every shard the old node holds. |
| Migrate, upgrade over REST | Check the request, then answer 501 not implemented, also for the migration status and the upgrade status. The migration status requires `operation_id`. |
| Cancel migration | Requires `operation_id`, then answers 501 not implemented. |
| Migrate, upgrade on other transports | Check the request, then answer not implemented, also for the progress and status calls. No job is recorded. |

## Member identity

`POST /membership/add` takes `shard_id`, the new replica's `replica_id` and Raft
`address`, and its Raft member `identity`: `spki:<sha256-hex>`, as
`qrdbd node-identity --cert` prints it. The identity may be left out only when
the cluster has already committed one for the replica or its host.

The REST replace route takes `replacement_node_id`, `replacement_address` and
`replacement_identity`, and refuses an identity that is not
`spki:<sha256-hex>`.

### go-qrdb re-exports — `sdk/go` `Client` accessors

These accessors return go-qrdb's own clients over the lazily built qrdb
sub-client, the one `SealStore` and `TenantMgmt` use. QuicBaaS adds no logic
between the caller and go-qrdb. The types are aliases declared in
`sdk/go/qrdb_cluster.go`, `sdk/go/qrdb.go` and `sdk/go/qrdbcluster`.

| Accessor | go-qrdb type | REST / QUIC / MCP | gRPC / Unix | Embedded (`WithEmbeddedQRDB`) |
|---|---|---|---|---|
| `ClusterMgmt().QRDBCluster()` | `*qrdbcluster.Clients` (package `sdk/go/qrdbcluster`): `Membership` (go-qrdb's ClusterClient surface) and `Rebalance` | yes, with or without credentials: the transport's own `QRDBClusterClient` (`sdk/go/transport/rest`, `sdk/go/transport/mcp`) serves both, so REST and QUIC requests carry the `WithAuthToken` bearer, and MCP tool calls carry the `WithMCPAuthToken` token, or the `WithAuthToken` token when that is not set; `WithMCPCredentials` is not supported over MCP, and such a client is refused before anything is sent. A client with credentials that holds no REST or MCP transport is refused with `Unimplemented` | yes; the `WithAuthToken` bearer rides each call as `authorization` metadata | yes; `Membership` goes to the Admin servicer; `Rebalance` is nil unless `QRDBEmbeddedServicers.Rebalance` is set |
| `QRDBMembership()` | a membership-only `QRDBMembershipClient` view of the qrdb client (no KV or MVCC methods) | yes without credentials; with `WithAuthToken`, or over MCP `WithMCPAuthToken` / `WithMCPCredentials`, refused with InvalidInput (the transport cannot carry them to go-qrdb) | yes; the `WithAuthToken` bearer rides each call as `authorization` metadata, including the calls of the built manager, store, reconfigurer and advertiser | yes, with the `Lease`, `Watch` and `MVCC` servicers in `QRDBEmbeddedServicers` (the CLI wires the node's own); without any of them, refused with `CodeUnimplemented` |
| `QRDBRebalance()` | `transport.RebalanceClient` (`QRDBRebalanceClient`) | yes without credentials; with `WithAuthToken`, or over MCP `WithMCPAuthToken` / `WithMCPCredentials`, refused with InvalidInput (the transport cannot carry them to go-qrdb) | yes; the `WithAuthToken` bearer rides each call as `authorization` metadata | yes, over the `Rebalance` servicer in `QRDBEmbeddedServicers` (the CLI wires the node's own); without it, refused with `errors.QRDBRebalanceUnsupportedError` (`CodeUnimplemented`) |

- Refused with a token: go-qrdb's REST, QUIC and MCP transports take no auth
  option, so `QRDBMembership()` and `QRDBRebalance()` refuse a `WithAuthToken`
  token there rather than silently drop it. `QRDBCluster()` does not use those
  transports and is not refused.
- No endpoint registry over REST, QUIC or MCP: go-qrdb's `GET /peers` and
  `qrdb_peers` leave out each member's API endpoints, so `LeaderEndpoint`
  answers `LeaderEndpointUnknownError` even when a leader is elected. Use gRPC
  to find a leader's endpoint.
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
`GET /api/v1/cluster/members`) on the same unified server. QuicBaaS serves no
`/api/v1/cluster/status`, and the composer keeps the xkms handler unmounted there
(`XKMSRouteExclusions` in `pkg/apimodule/route_precedence.go`), so the path does
not answer in a shape no QuicBaaS client decodes. Cluster status is go-qrdb's
`GET /status`.
`/api/v1/cluster/members` has no quicbaas counterpart and is served by go-xkms.
