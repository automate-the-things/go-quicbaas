# QuicBaaS configuration files

> **Status: NORMATIVE** · Last verified: 2026-12-27

This directory holds example configuration files for `quicbaasd`. The [annotated example configuration](../.quicbaas.example.yaml) explains the keys.

## Files

| File | `server.mode` | `storage.backend` | Starts as shipped | Written for |
|---|---|---|---|---|
| `memory.yaml` | not set (`standalone`) | `memory` | No | A program that embeds the server |
| `file-local.yaml` | not set (`standalone`) | `file` | No | Development |
| `pebble-local.yaml` | not set (`standalone`) | `pebble` | No | One node with PebbleDB |
| `raft-single-node.yaml` | `cluster` | `pebble` | No | One Raft node |
| `raft-3-node/node1.yaml` … `node3.yaml` | `cluster` | `pebble` | No | Three Raft nodes |

Every file passes the configuration validator, and every key in it is a key of the configuration. A file still needs values from you before the node starts:

- `iam.spiffe_trust_domain`: your trust domain. The first start issues the administrator's certificate under it.
- `backup.storage_backend`: `local`. The files that enable backups say `primary`, which is not a backup backend.
- The single-node files set `storage.data_dir` to a relative path or leave it empty. Give an absolute path in the file or with `--data-dir`.
- The 3-node files hold placeholders. In `raft.member_identities`, replace each whole value `spki:<sha256-hex>` with the output of `qrdbd node-identity --cert <node.crt>` for that node's certificate; the output already begins with `spki:`. Put the certificate, the key and the CA at the `raft.tls_*_file` paths. The [cluster guide](../docs/cluster/user.md#start-a-cluster) has the steps.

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

The files in `configs/docker/` set the node through `QUICBAAS_*` environment variables and turn TLS on. The single-node files read no configuration file. The 3-node file also mounts `configs/raft-3-node/nodeN.yaml` as `/etc/quicbaas/config.yaml`.

| File | Host ports (REST, gRPC) | Notes |
|---|---|---|
| `docker-compose.memory.yaml` | 8443, 9443 | `quicbaasd start`; no named volume, and `QUICBAAS_STORAGE_BACKEND=memory` has no effect |
| `docker-compose.file-local.yaml` | 8443, 9443 | `quicbaasd start`; `QUICBAAS_STORAGE_BACKEND=file` has no effect |
| `docker-compose.pebble-local.yaml` | 8443, 9443 | `quicbaasd start` |
| `docker-compose.raft-single-node.yaml` | 8443, 9443; Raft 63000 | `quicbaasd cluster`; `QUICBAAS_STORAGE_BACKEND=raft` has no effect |
| `docker-compose.raft-3-node.yaml` | node1 8444, 9444; node2 8445, 9445; node3 8446, 9446 | Three `quicbaasd node` members; needs certificates, see below |

```bash
docker compose -f configs/docker/docker-compose.memory.yaml up
```

### The 3-node cluster

The nodes admit each other by certificate. Make one CA and one certificate for each node before the first start, outside the repository:

```bash
mkdir -p ~/quicbaas-raft && cd ~/quicbaas-raft
openssl req -x509 -newkey ec -pkeyopt ec_paramgen_curve:P-256 -nodes -days 365 \
  -subj "/CN=quicbaas raft CA" -addext basicConstraints=critical,CA:TRUE \
  -addext keyUsage=critical,keyCertSign,cRLSign -keyout ca.key -out ca.crt
for n in 1 2 3; do
  openssl req -newkey ec -pkeyopt ec_paramgen_curve:P-256 -nodes \
    -subj "/CN=node$n" -keyout "node$n.key" -out "node$n.csr"
  printf 'subjectAltName=DNS:node%s\nextendedKeyUsage=serverAuth,clientAuth\nkeyUsage=digitalSignature\n' "$n" > "node$n.ext"
  openssl x509 -req -in "node$n.csr" -CA ca.crt -CAkey ca.key -CAcreateserial \
    -days 365 -extfile "node$n.ext" -out "node$n.crt"
done
```

The container runs as user 1000, which must be able to read the `nodeN.key` files. Then give Compose the directory and the identity of each node, the SHA-256 of its public key, and start from the repository root:

```bash
spki() { openssl x509 -in "$1" -noout -pubkey |
  openssl pkey -pubin -outform DER | sha256sum | cut -d' ' -f1; }
export QUICBAAS_RAFT_CERTS="$HOME/quicbaas-raft"
export QUICBAAS_NODE1_SPKI="$(spki "$QUICBAAS_RAFT_CERTS/node1.crt")"
export QUICBAAS_NODE2_SPKI="$(spki "$QUICBAAS_RAFT_CERTS/node2.crt")"
export QUICBAAS_NODE3_SPKI="$(spki "$QUICBAAS_RAFT_CERTS/node3.crt")"
docker compose -f configs/docker/docker-compose.raft-3-node.yaml up -d
```

Without a TPM each node starts sealed. Unseal every node, here node 1. `$PP` holds the passphrase you choose:

```bash
printf '%s' "$PP" | docker exec -i quicbaas-node1 quicbaas --address /var/run/quicbaas/quicbaas.sock \
  --data-dir /data barrier init --barrier-strategy passphrase --passphrase-stdin
```

After a restart, run `barrier unseal --passphrase-stdin` the same way.

## Ports

| Listener | Key | Default | Single-node files | `raft-3-node/node1`, `node2`, `node3` |
|---|---|---|---|---|
| REST | `server.rest.port` | 8443 | 8443 | 8081, 8082, 8083 |
| gRPC | `server.grpc.port` | 9443 | 9443 | 9091, 9092, 9093 |
| MCP | `server.mcp.port` | 11443 | 11443 | 11081, 11082, 11083 |
| Unix socket | `server.unix.socket` | `$HOME/quicbaas.sock` | `/var/run/quicbaas.sock` | `/var/run/quicbaas-nodeN.sock` |
| Raft | `raft.raft_address` | `127.0.0.1:63000` | `127.0.0.1:63000` | `nodeN:63000` |

The 3-node Compose file sets REST 8443 and gRPC 9443 in every container, over the ports of the node files.

## Settings to change first

- `server.rest.port`, `server.grpc.port`, `server.mcp.port`: listener ports.
- `storage.data_dir`: data directory (`--data-dir` sets it too); when it is set and `storage.wal_dir` is not, the write-ahead log goes to `<data_dir>/wal`.
- `storage.cache_size`: cache size in bytes (default 256 MiB).
- `logging.level`: `debug`, `info`, `warn` or `error`.
- `security.*`: TLS files, client authentication and authorization.

## See also

- [Cluster guide](../docs/cluster/user.md)
- [Annotated example configuration](../.quicbaas.example.yaml)
