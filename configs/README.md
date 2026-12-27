# QuicBaaS configuration files

> **Status: NORMATIVE** · Last verified: 2026-12-27

This directory holds example configuration files for `quicbaasd`. The [annotated example configuration](../.quicbaas.example.yaml) explains the keys.

## Files

| File | `server.mode` | `storage.backend` | Starts as shipped | Written for |
|---|---|---|---|---|
| `memory.yaml` | not set (`standalone`) | `memory` | No | Tests |
| `file-local.yaml` | not set (`standalone`) | `file` | No | Development |
| `pebble-local.yaml` | not set (`standalone`) | `pebble` | No | One node with PebbleDB |
| `raft-single-node.yaml` | `cluster` | `pebble` | No | One Raft node |
| `raft-3-node/node1.yaml` … `node3.yaml` | `cluster` | `pebble` | No | Three Raft nodes |

Every file passes the configuration validator, and every key in it is a key of the configuration. A file still needs values from you before the node starts:

- The single-node files set `storage.data_dir` to a relative path or leave it empty. Give an absolute path in the file or with `--data-dir`.
- The 3-node files hold placeholders. Replace each `<sha256-hex>` in `raft.member_identities` with the identity of that node's certificate, and put the certificate, the key and the CA at the `raft.tls_*_file` paths. The [cluster guide](../docs/cluster/user.md#start-a-cluster) has the steps.

TLS is always on for REST, gRPC and MCP: no key turns it off. HTTP/3 comes up with REST on the same port.

The command picks the server mode and the storage backend: `start`, `node` and `cluster` each store in PebbleDB, whatever `server.mode` and `storage.backend` say. `raft` is not a storage backend: `server.mode: cluster` turns Raft on.

## Start a node

```bash
quicbaasd start --config configs/pebble-local.yaml --data-dir /var/lib/quicbaas        # one node, no Raft
quicbaasd cluster --config configs/raft-single-node.yaml --data-dir /var/lib/quicbaas   # one Raft node
quicbaasd node --config configs/raft-3-node/node1.yaml --discovery static              # node 1 of three
```

The `node` command uses `multicast` discovery unless `--discovery` is given, whatever `discovery.type` in the file says, so the three-node command needs `--discovery static`.

`quicbaasd` without a command starts no node. Without `--config`, `quicbaasd` looks for `quicbaas.yaml` or `config.yaml` in `/etc/quicbaas`, `$HOME/.quicbaas` and `.`, and uses its defaults when it finds none.

## Docker Compose files

The files in `configs/docker/` set the node through `QUICBAAS_*` environment variables, except the 3-node file, which mounts `configs/raft-3-node/nodeN.yaml` as `/etc/quicbaas/config.yaml`.

| File | Host ports (REST, gRPC) | Notes |
|---|---|---|
| `docker-compose.memory.yaml` | 8443, 9443 | `QUICBAAS_STORAGE_BACKEND=memory` |
| `docker-compose.file-local.yaml` | 8443, 9443 | `file` backend |
| `docker-compose.pebble-local.yaml` | 8443, 9443 | `pebble` backend |
| `docker-compose.raft-single-node.yaml` | 8443, 9443; Raft 63000 | Sets `QUICBAAS_STORAGE_BACKEND=raft`, which has no effect |
| `docker-compose.raft-3-node.yaml` | node1 8444, 9444; node2 8445, 9445; node3 8446, 9446 | Maps to container ports 8443 and 9443 |

```bash
docker compose -f configs/docker/docker-compose.memory.yaml up
```

## Ports

| Listener | Key | Default | Single-node files | `raft-3-node/node1`, `node2`, `node3` |
|---|---|---|---|---|
| REST | `server.rest.port` | 8443 | 8443 | 8081, 8082, 8083 |
| gRPC | `server.grpc.port` | 9443 | 9443 | 9091, 9092, 9093 |
| MCP | `server.mcp.port` | 11443 | 11443 | 11081, 11082, 11083 |
| Unix socket | `server.unix.socket` | `$HOME/quicbaas.sock` | `/var/run/quicbaas.sock` | `/var/run/quicbaas-nodeN.sock` |
| Raft | `raft.raft_address` | `127.0.0.1:63000` | `127.0.0.1:63000` | `nodeN:63000` |

The 3-node Compose file maps host ports to container ports 8443 and 9443, while the node files set REST 808N and gRPC 909N; the published ports reach no listener until the two agree.

## Settings to change first

- `server.rest.port`, `server.grpc.port`, `server.mcp.port`: listener ports.
- `storage.data_dir`: data directory (`--data-dir` sets it too); when it is set and `storage.wal_dir` is not, the write-ahead log goes to `<data_dir>/wal`.
- `storage.cache_size`: cache size in bytes (default 256 MiB).
- `logging.level`: `debug`, `info`, `warn` or `error`.
- `security.*`: TLS files, client authentication and authorization.

## See also

- [Cluster guide](../docs/cluster/user.md)
- [Annotated example configuration](../.quicbaas.example.yaml)
