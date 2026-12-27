# QuicBaaS configuration files

> **Status: NORMATIVE** · Last verified: 2026-12-23

This directory holds example configuration files for `quicbaasd`. The [annotated example configuration](../.quicbaas.example.yaml) explains the keys.

## Files

| File | `storage.backend` | `server.mode` | Written for |
|---|---|---|---|
| `memory.yaml` | `memory` | not set (`standalone`) | Tests |
| `file-local.yaml` | `file` | not set (`standalone`) | Development |
| `pebble-local.yaml` | `pebble` | not set (`standalone`) | One node with PebbleDB |
| `raft-single-node.yaml` | `pebble` | `cluster` | One Raft node |
| `raft-3-node/node1.yaml` … `node3.yaml` | `pebble` | `cluster` | Three Raft nodes |

Every file loads and passes the validation `quicbaasd` runs at start. The files carry `security.tls_enabled: false`, which has no effect: TLS is always on for a network listener. Without `security.tls_cert_file` and `security.tls_key_file` the node issues its own certificate from its built-in CA.

There are three storage backends: `memory`, `file` and `pebble`. Raft is chosen with `server.mode: cluster`, not with a storage backend.

The command picks the server mode and the storage backend: `start`, `node` and `cluster` each store in PebbleDB, whatever `server.mode` and `storage.backend` say.

The files also carry a block that is not a key of the configuration, `server.quic`. The loader ignores it.

## Start a node

```bash
# One node, no Raft
quicbaasd start --config configs/pebble-local.yaml
quicbaasd start --config configs/file-local.yaml
quicbaasd start --data-dir ./data --config configs/memory.yaml

# One Raft node
quicbaasd cluster --config configs/raft-single-node.yaml

# Three Raft nodes, each on its own host
quicbaasd node --discovery static --config configs/raft-3-node/node1.yaml
quicbaasd node --discovery static --config configs/raft-3-node/node2.yaml
quicbaasd node --discovery static --config configs/raft-3-node/node3.yaml
```

`quicbaasd start` always stores in Pebble; the `memory` and `file` backends apply to a server embedded in a program. So `start` with `memory.yaml` keeps its data on disk, and needs `--data-dir` because the file leaves `storage.data_dir` empty.

Before the first start of the 3-node cluster, set the Raft certificate files and `member_identities` in each node file: see the [production checklist](../docs/deployment/production-checklist.md).

To use your own settings, copy a file and change the copy:

```bash
cp configs/pebble-local.yaml my-config.yaml
quicbaasd start --config my-config.yaml
```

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

The ports of the node files are those of the native start. The 3-node Compose file maps host ports to container ports 8443 and 9443, while the node files set REST 808N and gRPC 909N; the published ports reach no listener until the two agree.

## Settings to change first

- `server.rest.port`, `server.grpc.port`, `server.mcp.port`: listener ports.
- `storage.backend`: `memory`, `file` or `pebble`, for a server embedded in a program.
- `storage.data_dir`: data directory (`--data-dir` sets it too); when it is set and `storage.wal_dir` is not, the write-ahead log goes to `<data_dir>/wal`.
- `storage.cache_size`: cache size in bytes (default 256 MiB).
- `logging.level`: `debug`, `info`, `warn` or `error`.
- `security.*`: TLS files, client authentication and authorization. TLS cannot be turned off.

## See also

- [Cluster guide](../docs/cluster/user.md)
- [Annotated example configuration](../.quicbaas.example.yaml)
