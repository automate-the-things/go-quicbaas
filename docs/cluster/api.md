# Cluster — API

> **Status: NORMATIVE** · Last verified: 2026-12-13
> The capability on every transport, with permissions. Feature folder: `docs/cluster/`.


## Transport matrix

Every row below is derived from source, not from prose. The columns mean:

- **SDK method** — the method name `sdk/go/client/<pkg>` passes to
  `transport.Request(ctx, serviceName, "<method>", req)`.
- **REST route (transport)** — where `sdk/go/transport/rest` sends it.
- **Served?** — whether that exact method+path pair is registered in the
  server's route table (`pkg/api/rest/*.go`). A **no** is a live SDK-to-server
  mismatch, not a documentation gap.
- **gRPC** — whether `sdk/go/transport/grpc` routes the service through a typed
  handler. **Unix inherits this column exactly**: the Unix transport is gRPC
  over `AF_UNIX` and delegates every `Request` to it
  (`sdk/go/transport/unix/transport.go:114`).
- **QUIC** is likewise not a separate column: `sdk/go/transport/quic` embeds
  `*rest.Transport` and swaps only the `http.Client` for an `http3.Transport`
  (`sdk/go/transport/quic/transport.go:86`), so every QUIC row is its REST row
  carried over HTTP/3. See the caveat in
  [../multiprotocol-api/architecture.md](../multiprotocol-api/architecture.md):
  **no component in this repository serves HTTP/3 today.**
- **MCP** — whether the SDK routes the service to an MCP tool; the registered
  server-side tool names are listed above the table.
- **Embedded** — the `service/method` key registered in
  `sdk/go/transport/embedded/transport.go`.
- **Permission** — `resource:action` from
  `pkg/api/rest/routes_permissions_generated.go`.

### Cluster membership — served by go-qrdb

QuicBaaS has no cluster service of its own: `sdk/go/client/cluster`, its
transport handlers and its `/api/v1/cluster/{status,nodes,leader,shards,rebalance}`
routes are gone. Cluster status, membership and rebalancing are go-qrdb's, and
`sdk/go` re-exports go-qrdb's clients (see "go-qrdb re-exports" below). The
TypeScript and JavaScript SDKs call go-qrdb's node routes directly:

| SDK call (TypeScript / JavaScript) | go-qrdb route | Permission |
|---|---|---|
| `cluster.status()` / `clusterStatus()` | `GET /status` | `admin:status` |
| `cluster.peers()` / `getPeers()`, `getLeader(shardId)` | `GET /peers` | `admin:peers` |
| `cluster.topology()` / `getTopology()` | `GET /admin/topology` | `admin:topology` |
| `cluster.addMember(req)` / `addNode(...)` | `POST /membership/add` | `admin:add_member` |
| `cluster.removeMember(req)` / `removeNode(...)` | `POST /membership/remove` | `admin:remove_member` |
| — / `createShard(...)` | `POST /admin/shards` | `admin:start_shard` |

`/membership/add` takes the shard, the new replica's ID and Raft address, and
its Raft member `identity` (`spki:<sha256-hex>`, as `qrdbd node-identity
--cert` prints it). The identity is optional when the cluster has already
committed one for the replica or its host, and required for a node no
committed membership names. Node replace (`PUT /api/v1/cluster/nodes/{nodeId}/replace`)
keeps `replacement_identity`, refuses one that is not `spki:<sha256-hex>`, and
replaces the node on the platform shard only, as gRPC `ReplaceNode` does.

### `quicbaas.Operations` — SDK package `sdk/go/client/operations`

Dedicated transport handlers: rest=no, grpc=yes, mcp=no; embedded routes registered: 5; MCP tools registered server-side: 0.

| SDK method | REST route (transport) | Served? | gRPC | MCP | Embedded | Permission |
|---|---|---|---|---|---|---|
| `GetMigrationProgress` | `GET /api/v1/operations/migrate/progress` | **no** | yes | MISSING | yes | — |
| `GetUpgradeStatus` | `GET /api/v1/operations/node/upgrade/status` | **no** | yes | MISSING | yes | — |
| `MigrateData` | `POST /api/v1/operations/migrate` | **no** | yes | MISSING | yes | — |
| `ReplaceNode` | `POST /api/v1/operations/node/replace` | **no** | yes | MISSING | yes | — |
| `UpgradeNode` | `POST /api/v1/operations/node/upgrade` | **no** | yes | MISSING | yes | — |

### go-qrdb re-exports — `sdk/go` `Client` accessors

These accessors return go-qrdb's own clients over the lazily built qrdb
sub-client, the one `SealStore` and `TenantMgmt` use. QuicBaaS adds no logic
between the caller and go-qrdb. The types are aliases declared in
`sdk/go/qrdb_cluster.go`.

| Accessor | go-qrdb type | REST / QUIC / MCP | gRPC / Unix | Embedded (`WithEmbeddedQRDB`) |
|---|---|---|---|---|
| `ClusterMgmt().QRDBCluster()` | `*qrdbcluster.Clients` (package `sdk/go/qrdbcluster`): `Membership` (go-qrdb's ClusterClient surface) and `Rebalance` | yes, with or without credentials: the transport's own `QRDBClusterClient` (`sdk/go/transport/rest`, `sdk/go/transport/mcp`) serves both on the transport's session, so REST and QUIC requests carry the `WithAuthToken` bearer and MCP tool calls carry the `WithMCPAuthToken` token or log in with `WithMCPCredentials` first. Members carry no API endpoints, so `LeaderEndpoint` answers `LeaderEndpointUnknownError` (see below). A client with credentials that holds no REST or MCP transport is refused with `Unimplemented` | yes against a network-serving node; the `WithAuthToken` bearer rides each call as `authorization` metadata. A Unix-only server answers `Unimplemented` (no Admin servicer, see below) | yes; `Membership` goes to the Admin servicer; `Rebalance` is nil unless `QRDBEmbeddedServicers.Rebalance` is set |
| `QRDBMembership()` | a membership-only `QRDBMembershipClient` view of the qrdb client (no KV or MVCC methods) | yes without credentials; with `WithAuthToken`, or over MCP `WithMCPAuthToken` / `WithMCPCredentials`, refused with InvalidInput (the transport cannot carry them to go-qrdb) | yes; the `WithAuthToken` bearer rides each call as `authorization` metadata, including the calls of the built manager, store, reconfigurer and advertiser | yes, with the `Lease`, `Watch` and `MVCC` servicers in `QRDBEmbeddedServicers` (the CLI wires the node's own); without any of them, refused with `CodeUnimplemented` |
| `QRDBRebalance()` | `transport.RebalanceClient` (`QRDBRebalanceClient`) | yes without credentials; with `WithAuthToken`, or over MCP `WithMCPAuthToken` / `WithMCPCredentials`, refused with InvalidInput (the transport cannot carry them to go-qrdb) | yes against a network-serving node; the `WithAuthToken` bearer rides each call as `authorization` metadata. A Unix-only server answers `Unimplemented` (no Rebalance servicer, see below) | yes, over the `Rebalance` servicer in `QRDBEmbeddedServicers` (the CLI wires the node's own); without it, refused with `errors.QRDBRebalanceUnsupportedError` (`CodeUnimplemented`) |

- Refused with a token: go-qrdb v0.30.1-alpha's REST, QUIC and MCP transports
  take no auth option, so `QRDBMembership()` and `QRDBRebalance()` refuse a
  `WithAuthToken` token there with InvalidInput rather than silently drop it.
  `QRDBCluster()` is not refused: it does not use go-qrdb's sub-client on
  these transports. This follows the
  `Search().QRDBTimeSeries` convention. Carrying the bearer there waits on a
  go-qrdb transport option, which needs a pin bump.
- Unix-only server: a node with network serving off serves the qrdb gRPC
  service on its Unix socket only, and `registerQRDBService`
  (`pkg/server/grpc_qrdb_service.go`) registers it with no Admin and no
  Rebalance servicer (`qrdbsdk.RegisterGRPCService(grpcServer, nil, nil, ...)`).
  `QRDBCluster()` and `QRDBRebalance()` calls over that socket therefore
  return `Unimplemented`, as do the Admin calls of a `QRDBMembership()`
  reconfigurer. Under network serving the embedded qrdb node owns both the
  gRPC port and the Unix socket (`quicbaasServesUnixSocket`,
  `pkg/server/lifecycle.go`), and this limit does not apply.
- No endpoint registry over REST, QUIC or MCP: go-qrdb serves `GET /peers`
  and the `qrdb_peers` tool without the API endpoints of each member, so the
  members `QRDBCluster().Membership` returns there carry none, and
  `LeaderEndpoint` answers `LeaderEndpointUnknownError` even with an elected
  leader. Use gRPC to resolve a leader's endpoint.
- Embedded: no token is forwarded. With `WithEmbeddedQRDB` the calls stay in
  process, so `WithAuthToken` neither rides them nor causes a refusal.
- `TransportEmbedded` without `WithEmbeddedQRDB` fails all three accessors with
  an InvalidInput error.
- Membership managers are built over a network transport, or on the node
  itself.




## Route ownership on a composed node

go-xkms v0.30's ServiceModule also registers `GET /api/v1/cluster/status` (and
`GET /api/v1/cluster/members`) on the same unified server. QuicBaaS serves no
`/api/v1/cluster/status` of its own any more, and the composer keeps the xkms
handler unmounted there (`XKMSRouteExclusions` in
`pkg/apimodule/route_precedence.go`) so the path does not answer in a shape no
quicbaas client decodes; cluster status is go-qrdb's `GET /status`.
`/api/v1/cluster/members` has no quicbaas counterpart and is served by go-xkms.
