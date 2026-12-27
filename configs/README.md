# QuicBaaS configuration files

> **Status: NORMATIVE** · Last verified: 2026-12-23

This directory holds example configuration files for `quicbaasd`. Every key a file may set, with its type, default and environment variable, is in the [configuration reference](../docs/deployment/configuration.md).

## Files

| File | `storage.backend` | Starts as shipped | Use |
|---|---|---|---|
| `memory.yaml` | `memory` | Yes | Tests; nothing is kept |
| `file-local.yaml` | `file` | Yes | Development; one file per key |
| `pebble-local.yaml` | `pebble` | Yes | One node with PebbleDB |
| `raft-single-node.yaml` | `raft` | No | One Raft node |
| `raft-3-node/node1.yaml` … `node3.yaml` | `raft` | No | Three Raft nodes |

`raft` is not a storage backend. `quicbaasd` validates the configuration at start and refuses `storage.backend: raft` with: `storage backend 'raft' is no longer valid; use server.mode='cluster' or 'devcluster' for Raft consensus with any storage backend (memory, file, pebble)`. To run Raft from one of the `raft-*` files, set `storage.backend` to `memory`, `file` or `pebble` and `server.mode` to `cluster`.

The files also carry blocks that are not keys of the configuration (`server.quic`, and `cluster` and `membership` in the 3-node files). The loader ignores them.

## Start a node

```bash
quicbaasd --config configs/memory.yaml
quicbaasd --config configs/file-local.yaml
quicbaasd --config configs/pebble-local.yaml
```

Without `--config`, `quicbaasd` looks for `quicbaas.yaml` or `config.yaml` in `/etc/quicbaas`, `$HOME/.quicbaas` and `.`, and uses its defaults when it finds none.

## Docker Compose files

The files in `configs/docker/` set the node through `QUICBAAS_*` environment variables, except the 3-node file, which mounts `configs/raft-3-node/nodeN.yaml` as `/etc/quicbaas/config.yaml`.

| File | Host ports (REST, gRPC) | Notes |
|---|---|---|
| `docker-compose.memory.yaml` | 8443, 9443 | `QUICBAAS_STORAGE_BACKEND=memory` |
| `docker-compose.file-local.yaml` | 8443, 9443 | `file` backend |
| `docker-compose.pebble-local.yaml` | 8443, 9443 | `pebble` backend |
| `docker-compose.raft-single-node.yaml` | 8443, 9443; Raft 63000 | Sets `QUICBAAS_STORAGE_BACKEND=raft`, which is refused |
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

- `storage.backend`: `memory`, `file` or `pebble` (default `pebble`).
- `server.mode`: `standalone`, `cluster` or `devcluster`.
- `server.rest.port`, `server.grpc.port`, `server.mcp.port`: listener ports.
- `storage.data_dir`: data directory (default `/var/lib/quicbaas`); `storage.wal_dir` follows it as `<data_dir>/wal` unless set.
- `storage.cache_size`: cache size in bytes (default 256 MiB).
- `logging.level`: `debug`, `info`, `warn` or `error`.
- `security.*`: TLS files, client authentication and authorization. TLS cannot be turned off.

## See also

- [Configuration reference](../docs/deployment/configuration.md)
- [Cluster guide](../docs/cluster/user.md)
- [Annotated example configuration](../.quicbaas.example.yaml)
