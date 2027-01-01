# Cluster — Architecture

> **Status: NORMATIVE** · Last verified: 2026-12-23
> Design, component boundaries and data flow. Feature folder: `docs/cluster/`.

QuicBaaS embeds one [go-qrdb](https://github.com/automate-the-things/go-qrdb)
node per process. In clustered mode that node starts a go-quicraft host.
QuicBaaS contains no Raft logic: elections, log replication, snapshots and read
consistency belong to go-qrdb and go-quicraft (see go-qrdb
[clustering](https://github.com/automate-the-things/go-qrdb/blob/main/docs/clustering)).

```
QuicBaaS process
  └── pkg/server.Server (server.mode = "cluster")
        └── initClusteredQRDBNode()
              ├── buildQRDBConfig      raft.* and discovery.* → go-qrdb config
              ├── buildClusterMembers  raft.join_addresses → {node ID: address}
              ├── provisionClusterMTLS (more than one member)
              └── go-qrdb sdk/go/node.NewClusteredNode(ctx, cfg, members, ...)
```

One process holds at most one embedded node.

## Server modes

| `server.mode` | Started by | Engine |
|---|---|---|
| `standalone` | `quicbaasd start` | `NewStandaloneNode`: local storage, no Raft |
| `cluster` | `quicbaasd node` (multi-node), `quicbaasd cluster` (single node) | `NewClusteredNode`: Raft |
| `devcluster` | embedding `pkg/server`; every `quicbaasd` verb sets another mode | several cluster nodes in one development process (`pkg/server/devcluster`) |

## Peer configuration

The member list comes from `raft.join_addresses`
(`QUICBAAS_RAFT_JOIN_ADDRESSES`, comma-separated), and only from entries in the
form `<node ID>=<host:port>`:

```yaml
raft:
  node_id: 1
  deployment_id: 42        # the same non-zero value on every node
  raft_address: "node1.example.com:63000"
  join_addresses:
    - "1=node1.example.com:63000"
    - "2=node2.example.com:63000"
    - "3=node3.example.com:63000"
  member_identities:
    - "2=spki:<sha256-hex>"
    - "3=spki:<sha256-hex>"
```

- `raft.deployment_id` separates clusters on one network. When it is unset each
  node uses its own node ID, so a multi-node cluster must set it.
- `raft.member_identities` (`QUICBAAS_RAFT_MEMBER_IDENTITIES`,
  comma-separated) names the other replicas: go-quicraft admits a member only
  by its identity. An identity is `spki:` plus the hex SHA-256 of the replica
  certificate's SubjectPublicKeyInfo, as `qrdbd node-identity --cert <node.crt>`
  prints it. The local identity comes from the local certificate.
- `raft.join: true` starts the node as a joiner of an existing cluster.
- With no `<node ID>=` entry the node starts as a single-member cluster,
  `{raft.node_id: raft.raft_address}`, whatever the discovery type is. An empty
  `raft.raft_address` refuses the boot.

### Discovery settings do not form a cluster

`discovery.type` and `quicbaasd node --discovery` are copied to the go-qrdb
configuration, but the embedded node takes its members from
`raft.join_addresses` alone. `quicbaasd node --join-addresses` fills
`discovery.static_peers`, which nothing reads. Set `raft.join_addresses` on
every node.

The accepted values are `static`, `multicast`, `dns`, `token`, `kubernetes` and
`consul`; the last two are copied as `static`. Without the key
the value is `multicast`. A value set to the empty string is `multicast` for
`quicbaasd node` and copied as `static` for `quicbaasd cluster`. Any other value
stops the start of a cluster node with an error that names the accepted values.

## Raft Addresses

A node has two Raft addresses: the address it **advertises** to peers and the
address its transport **binds**. Every one is set from the config file, the
environment or a `quicbaasd` flag. Precedence is flags > environment > file >
defaults.

| Key | Environment | Flag | Default | Meaning |
|---|---|---|---|---|
| `raft.raft_address` | `QUICBAAS_RAFT_RAFT_ADDRESS` | `--raft-address` | `127.0.0.1:63000` | `host:port` peers dial. |
| `raft.listen_address` | `QUICBAAS_RAFT_LISTEN_ADDRESS` | `--raft-listen-address` | unset | `host:port` the transport binds. Any value set by any layer is used exactly as given. |
| `raft.listen_host` | `QUICBAAS_RAFT_LISTEN_HOST` | `--raft-listen-host` | unset (the advertised host) | Interface to bind on the advertised port when `raft.listen_address` is unset. `0.0.0.0` or `::` opts in to every interface. |
| — | — | `--raft-port` | `63000` | Moves the port only; see below. |

The bind address is resolved in this order:

1. `raft.listen_address`, used as given. This is the NAT opt-in: it may differ
   from the advertised address.
2. `raft.listen_host` joined with the port of `raft.raft_address`.
3. `raft.raft_address` itself: by default a node listens on the host it
   advertises.

Setting only the advertised address, as `docker-compose.cluster.yml` does with
`QUICBAAS_RAFT_RAFT_ADDRESS=quicbaas-node1:63001`, therefore binds
`quicbaas-node1:63001`. No default binds every interface: `0.0.0.0` or `::` is
bound only when `raft.listen_host` or `raft.listen_address` names it. If
`raft.raft_address` has no port, or step 3 applies and its host is empty or a
wildcard, the bind address cannot be derived and the node refuses to start.

The production preset (`config.ProductionConfig`) sets `raft.raft_address` to
`:63000`: the port, with no host. Only the operator knows the host peers dial,
so a production config validates once `raft.raft_address` (`--raft-address`)
supplies it, and until then is refused with `RaftAdvertisedHostError`.

`--raft-port` replaces the port and keeps the configured hosts:

- the advertised address becomes `<host of raft.raft_address>:<port>` when any
  layer set `raft.raft_address`, otherwise `<hostname>:<port>`;
- a configured `raft.listen_address` keeps its host and takes the new port,
  unless `--raft-listen-address` is also given;
- a derived bind address follows the new port.

`--raft-port` is ignored when `--raft-address` is given. If the machine's
hostname cannot be read, `quicbaasd` refuses to start and asks for
`--raft-address`; it never advertises `localhost`.

## mTLS between nodes

A cluster of more than one member always uses mutual TLS between nodes. A
single-member cluster has no Raft network transport. The material comes from
the first source that applies:

1. `raft.tls_cert_file`, `raft.tls_key_file` and `raft.tls_ca_file`, when all
   three are set. Every node must trust the same CA.
2. `raft.raft_enrollment.acme`, when enabled: TPM-attested enrollment.
3. `raft.raft_enrollment.key_backend`: a node key that stays in hardware.
4. Otherwise a software key. The first node creates the cluster CA, the other
   nodes fetch it, and each node caches its material under `raft-tls` in the
   data directory.

Sources 2 to 4 need a daemon built with the `raft` tag, as the `Dockerfile`
builds it. Without that tag only the three files work.

**Client CA trust:** each member publishes its platform CA bundle on the
replicated KV (`cluster-client-cas/node-<node ID>`), and every member's
listeners trust, as client CAs, the bundles of the nodes that are current
members of the platform shard. The set is refreshed in the background every
2 seconds, never on the handshake path. When a node is removed from the
platform shard, the remaining members stop trusting its CA on their next
refresh, and the shard leader deletes its published bundle. A failed read of
the store or the membership keeps the last good set.

## Trust boundaries

- Raft traffic has its own listener, and go-quicraft admits a member only by its
  identity.
- Cluster calls pass the same permission check as every other call (see
  [api.md](api.md)).
- Each member's API listener trusts only the client CAs of current members.

## What this feature does not do

- It does not discover peers or change `raft.join_addresses` for you.
- It does not measure node or shard health.
- It does not move data, drain, create shards or upgrade nodes. Those calls
  exist and do no work: see [api.md](api.md).

Registration of application service instances is a different feature: see
[service-registry](../service-registry/architecture.md).
