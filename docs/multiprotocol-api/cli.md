# Multiprotocol API — CLI

> **Status: NORMATIVE** · Last verified: 2026-12-27
> The `quicbaas` client: commands, global flags and transport selection, and how to start the `quicbaasd` daemon. Feature folder: `docs/multiprotocol-api/`.

Command-line interface for QuicBaaS administration and data operations.

## Installation

Build from source:
```bash
git clone https://github.com/jeremyhahn/go-quicbaas.git
cd go-quicbaas
make build
sudo cp ./bin/quicbaas ./bin/quicbaasd /usr/local/bin/
```

`make build` puts `quicbaasd` (the daemon), `quicbaas` (the client) and
`quicbaas-git-sign` in `bin/`. The client includes the desktop GUI, so its
build needs CGO and the development packages `libgtk-3-dev` and
`libwebkit2gtk-4.1-dev`. Run without a subcommand, `quicbaas` opens the GUI
when a display is present.

## Quick Start

```bash
# Start server (separate daemon binary)
quicbaasd start

# Basic operations
quicbaas data put user john '{"name":"John Doe","email":"john@example.com"}'
quicbaas data get user john
quicbaas data delete user john --yes
```

## Command Reference

`quicbaas <command> --help` lists the flags and examples of every command.

### Core Operations

| Command | What it does | Subcommands |
|---------|--------------|-------------|
| `data` | Entity operations with a consistency level | `delete`, `get`, `list`, `put`, `query` |
| `txn` | Compare-and-swap transactions | `compare`, `execute`, `failure`, `reset`, `show`, `success` |
| `cluster` | Cluster status and monitoring | `status` |
| `node` | Cluster node management | `add`, `list`, `remove`, `replace` |
| `rebalance` | Shard rebalancing | `plan`, `start`, `status` |
| `upgrade` | Rolling upgrades; not implemented, the server refuses both | `start`, `status` |
| `version` | Version of this binary | - |
| `completion` | Shell completion scripts | - |

### Security & Access Control

| Command | What it does | Subcommands |
|---------|--------------|-------------|
| `auth` | Login, logout, session status and authentication factors | `factor`, `login`, `login-info`, `logout`, `status` |
| `barrier` | The cryptographic barrier that protects the data encryption key | `enable-encryption`, `init`, `recovery`, `rekey`, `root-token`, `seal`, `status`, `unseal`, `unseal-shares` |
| `init` | Bootstrap-time ceremony | `claim-cert`, `claim-share`, `enroll-external-officer`, `initialize`, `officer`, `sign-csr`, `status` |
| `ceremony` | Ceremony state machine | `claim-cert`, `claim-share`, `enroll-external-officer`, `sign-csr`, `status` |
| `bootstrap` | Fetch the CA bundle before the CA is trusted | `auto`, `dane`, `direct`, `noise`, `spki` |
| `ca` | Certificate Authority operations | `bundle`, `export-bundle`, `info`, `issue`, `list`, `revoke` |
| `acme` | ACME operations (being removed; see [certificate-authority/cli.md](../certificate-authority/cli.md)) | `finalize-order`, `issue`, `new-order`, `register-challenge`, `renew` |
| `trust` | Trust artifacts | `auto-import-aia`, `cross-signed-roots`, `publish-dane` |
| `attestation` | What the attestation verifier trusts, and TPM quote appraisal | `appraise-quote`, `endorsement`, `reference-values` |
| `credential` | Named, versioned credentials | `delete`, `gc`, `list`, `retrieve`, `rotate`, `submit`, `versions` |
| `policy` | Signed policy documents | `get`, `put` |

Users and roles are managed with `iam user` and `iam role`.

### Cryptography & Secrets

| Command | What it does | Subcommands |
|---------|--------------|-------------|
| `kms` | Cryptographic keys, encryption and decryption | `backend`, `decrypt`, `encrypt`, `key`, `safety` |
| `secrets` | Versioned, encrypted secrets | `delete`, `destroy`, `disable`, `enable`, `fetch`, `get`, `get-prefix`, `list`, `put`, `rollback`, `rotate`, `versions`, `watch` |
| `crypto` | Encryption as a service | `datakey`, `decrypt`, `encrypt`, `hash`, `random`, `rewrap`, `sign`, `verify` |
| `dek tenant` | The caller's tenant data encryption key | `decrypt`, `encrypt`, `retire`, `rewrap`, `rotate`, `status` |
| `dynamic-secrets` | Credential roles, generated credentials and leases (alias `dynsec`) | `generate`, `lease`, `role` |

Per-tenant DEKs live in the go-qrdb tenant keyring. Every `dek tenant` verb
goes through `Security().TenantDEK()` on the active SDK transport and acts
only on the caller's own tenant.

### Data Management

| Command | What it does | Subcommands |
|---------|--------------|-------------|
| `backup` | Backup and restore | `create`, `delete`, `list`, `restore`, `status`, `verify` |
| `cache` | Cache statistics and control | `clear`, `config`, `disable`, `enable`, `stats`, `warm` |
| `object` | Object storage | `archive`, `copy`, `delete`, `get`, `head`, `lifecycle`, `list`, `list-by-tag`, `list-by-tenant`, `metadata`, `migrate`, `put`, `replicate`, `restore`, `stats`, `verify` |
| `timeseries` | Time series data; needs a client built with the `timeseries` tag, which `make build` sets | see `--help` |
| `image` | The node's OCI distribution registry | `blob`, `catalog`, `manifest`, `referrers`, `tags` |

### Messaging & Scheduling

| Command | What it does | Subcommands |
|---------|--------------|-------------|
| `msg` | Notification channels; see the [Messaging CLI reference](../messaging/cli.md) | `channel-info`, `create-channel`, `dedup-stats`, `delete-channel`, `list-channels`, `list-subscriptions`, `publish`, `publish-delta`, `subscribe`, `unsubscribe`, `watch` |
| `scheduler` | Jobs and workload placement; see the [Scheduler CLI reference](../scheduler/cli.md) | `job`, `node`, `placement`, `status` |

### Vector, Embedding & RAG

| Command | What it does | Subcommands |
|---------|--------------|-------------|
| `vector` | Vector storage and similarity search | `admin`, `batch-delete`, `batch-upsert`, `delete`, `get`, `index`, `list`, `namespace`, `search`, `update-metadata`, `upsert` |
| `embedding` | Embedding generation | `batch`, `cache`, `generate`, `provider`, `providers` |
| `ollama` | Ollama embedding models | `embed`, `embed-batch`, `health`, `model`, `models` |
| `rag` | Retrieval-augmented generation | `context`, `query` |

### Identity & Access Management

| Command | What it does | Subcommands |
|---------|--------------|-------------|
| `iam` | Tenants, users, roles, applications and policies | `admin`, `app`, `audit`, `gdpr`, `identity`, `invite`, `mfa`, `pep`, `policy`, `provider`, `role`, `session`, `tenant`, `user`, `webauthn` |
| `oauth2` | OAuth2 clients and tokens | `client` |
| `ssh` | SSH keys, host keys and authorized keys | `agent`, `authorized`, `keys`, `known-hosts` |

### Orchestration & Fleet

| Command | What it does | Subcommands |
|---------|--------------|-------------|
| `orchestrator` | Agent sessions, jobs, workflows and stateless inference | `attach`, `backends`, `close`, `cost`, `cost-settings`, `decompose`, `health`, `inference`, `job`, `prompt`, `rotate-account`, `run`, `sessions`, `spawn`, `spend-policy`, `status`, `task`, `workflow` |
| `project` | Agentic projects, their quotas and role grants | `create`, `delete`, `get`, `grant-role`, `list`, `park`, `resume`, `revoke-role`, `update` |
| `agents` | The tenant's agents: backend, model, provider endpoint and image | `create`, `delete`, `get`, `list`, `pools`, `update`, `used-by` |
| `account` | The tenant's pool of provider accounts | `create`, `delete`, `get`, `list`, `revoke`, `rotate`, `set-default`, `setup`, `update`, `usage` |
| `prompts` | Prompt sets of the worker, the reviewer and the lead | `diff`, `effective`, `get`, `history`, `list`, `put`, `reset`, `rollback` |
| `sdlc` | Forge repositories bound to a project, and their review policy | `adopt`, `bind`, `binding`, `collaborators`, `conformance`, `delivery`, `issue`, `onboard`, `open-work`, `project`, `reviewer`, `unbind`, `worker-image` |
| `fleet` | Fleet nodes | `deploy`, `heartbeat`, `list`, `placement`, `register`, `remove`, `serve`, `start`, `status`, `stop`, `undeploy` |
| `registry` | Service instances registered under a lease | `deregister`, `register`, `renew`, `resolve`, `watch` |
| `services` | Signed service manifests | `deploy`, `redeploy`, `restart`, `resume`, `start`, `stop`, `undeploy` |
| `mcp` | Speak MCP to a server; `serve --stdio` bridges an MCP host | `call`, `serve`, `tools` |
| `channel` | MCP channel server that pushes events into an agent session | `serve` |

The `signalbridge` command exists only in a client built with the
`quicbaas_signal` tag.

## Global Flags

These are the root command's persistent flags, so every command accepts
them. Flags such as `--output`, `--consistency`, `--max-retries` and
`--retry-backoff` belong to individual command groups; see each command's
`--help`.

| Flag | Description | Default |
|------|-------------|---------|
| `--address` | Server address (Unix socket path, URL or `host:port`); see [Configuration](#configuration) | `$HOME/quicbaas.sock` |
| `--transport` | Protocol (`grpc`, `rest`, `quic`, `unix`, `mcp`, `embedded`) | `unix` |
| `--tenant` | Tenant ID for multi-tenant operations | `system` |
| `--timeout` | Command timeout | `30s` |
| `--tls` | Enable TLS | `false` |
| `--tls-ca` | TLS CA certificate file | auto-detected from `--data-dir` |
| `--tls-cert` | TLS client certificate file (mTLS) | - |
| `--tls-key` | TLS client key file (mTLS) | - |
| `--config` | Config file | `$HOME/.quicbaas.yaml` |
| `--data-dir` | Data directory path. With `--transport embedded`, only a value given on the command line is used: the in-process server keeps its data there | `./data`; a temporary directory with `--transport embedded` |
| `--log-level` | Log level (`trace`, `debug`, `info`, `warn`, `error`, `fatal`, `panic`) | `info` |
| `--log-file` | Log file path, appended to when set | stderr |
| `--fips` | Enable FIPS 140-3 mode | `false` |
| `--tracing-enabled` | Enable OpenTelemetry tracing | `false` |
| `--tracing-exporter` | Tracing exporter (`stdout`, `otlpgrpc`) | `stdout` |
| `--otlp-endpoint` | OTLP gRPC collector endpoint (`host:port`) | `localhost:4317` |
| `--tracing-service-name` | Service name reported in traces | `quicbaas` |

### Transport selection

`--transport` selects the protocol. When it is not passed, the CLI picks
the transport from `--address`:

| `--address` | Transport |
|-------------|-----------|
| A path (starts with `/` or ends in `.sock`), or the default | `unix` |
| `http://` or `https://` URL | `rest` |
| `quic://host:port` | `quic`, dialling `host:port` |
| `mcp://host:port` | `mcp`, dialling `host:port` |
| Anything else (`host:port`) | `grpc` over TLS |

An explicit `--transport` wins over the address, with one exception:
`--transport grpc` with an address that ends in `.sock` uses `unix`, because
the Unix transport is gRPC over that socket.

| `--transport` | `--address` |
|---------------|-------------|
| `unix` (default) | Unix domain socket path |
| `grpc` | `host:port` |
| `rest` | `https://host:port` |
| `quic` | `host:port` |
| `mcp` | `host:port` (Streamable HTTP over TLS) |
| `embedded` | not dialled; the CLI starts an in-process server. Its data is deleted when the command ends, unless `--data-dir` or `QUICBAAS_EMBEDDED_DATA_DIR` names a directory to keep it in |

```bash
quicbaas data get user john                         # unix, $HOME/quicbaas.sock
quicbaas --address https://quicbaas.example.com:8443 \
  --tls-ca /etc/quicbaas/ca.pem data get user john  # rest, from the URL
quicbaas --transport grpc --address /run/quicbaas.sock \
  data get user john                                # unix
quicbaas --address quicbaas.example.com:9443 \
  --tls-ca /etc/quicbaas/ca.pem data get user john  # gRPC over TLS
```

Most commands go through the SDK client and run on the transport selected
here. These do not run on every transport:

- `acme`: ACME is HTTP-native. The verbs travel over REST or the embedded
  transport; with any other `--transport` the SDK opens a REST connection to
  the same address, and the verb fails when no REST address can be derived
  from it.
- `txn` takes its REST address from `--rest`, not from `--address`.
- `dek tenant encrypt` and `dek tenant rewrap` refuse the embedded transport,
  whose keyring does not outlive the process.
- `iam invite`: MCP serves no invite tools, so both verbs fail on
  `--transport mcp`.

See the [architecture page](architecture.md) for the transports themselves.
The CLI integration tests are in `test/integration/cli/`.

## Configuration

The CLI reads `.quicbaas.yaml` from your home directory, the current
directory or `/etc/quicbaas/` (or the file named by `--config`). These
settings resolve with the precedence flag > environment variable > config
file > default:

| Flag | Config key | Environment variable | Default |
|------|------------|----------------------|---------|
| `--address` | `client.address` | `QUICBAAS_CLIENT_ADDRESS` | `$HOME/quicbaas.sock` |
| `txn --rest` | `client.transaction_rest` | `QUICBAAS_CLIENT_TRANSACTION_REST` | `https://localhost:<server.rest.port default>` |
| `--tracing-enabled` | `tracing.enabled` | `QUICBAAS_TRACING_ENABLED` | `false` |
| `--tracing-exporter` | `tracing.exporter` | `QUICBAAS_TRACING_EXPORTER` | `stdout` |
| `--otlp-endpoint` | `tracing.otlp_endpoint` | `QUICBAAS_OTLP_ENDPOINT` | `localhost:4317` |
| `--tracing-service-name` | `tracing.service_name` | `QUICBAAS_TRACING_SERVICE_NAME` | `quicbaas` |

```yaml
client:
  address: quicbaas.example.com:9443
  transaction_rest: https://quicbaas.example.com:8443
```

```bash
export QUICBAAS_CLIENT_ADDRESS=quicbaas.example.com:9443
```

`client.address` must be a Unix socket path (starts with `/` or ends in
`.sock`), a URL with a host, or `host:port`. `client.transaction_rest` must
be an `http`/`https` URL with a host, or `host:port`. Any other value fails
the command with `ErrMalformedServerAddress`; the CLI never falls back to
the default. An empty value is refused the same way, whether it comes from
the flag, the environment variable (set but empty) or the config file, and
the error names the key and its source, for example
`client.address from QUICBAAS_CLIENT_ADDRESS "": address is empty`. A flag
overrides an empty environment variable. `upgrade --server` overrides
`--address` for the upgrade verbs only.

## Shell Completion

```bash
# Bash
quicbaas completion bash > /etc/bash_completion.d/quicbaas

# Zsh
quicbaas completion zsh > "${fpath[1]}/_quicbaas"

# Fish
quicbaas completion fish > ~/.config/fish/completions/quicbaas.fish
```

## See Also

- [Architecture](architecture.md) - System design and components
- [Security](../security-hardening/user.md) - Security features and best practices
- [Vector Database](../vector/user.md) - Vector search capabilities
- [Messaging](../messaging/architecture.md) - Real-time messaging system
- [WebSocket](../websocket/architecture.md) - WebSocket server and subprotocols

---

## Starting the server: quicbaasd

The `quicbaas` CLI is a client; it has no server verb. The server is the
separate `quicbaasd` binary, which has three run modes:

| Command | Mode |
|---------|------|
| `quicbaasd start` | Local PebbleDB, no Raft (fastest single node) |
| `quicbaasd cluster` | Single-node Raft cluster (development and testing) |
| `quicbaasd node` | Member of a multi-node Raft cluster (production) |

##### Flags

Global: `--config`, `--log-level` (default `info`), `--log-file`, `--fips`,
`--data-dir` (default `./data`).

All three modes:
- `--unix-socket string`: Unix socket for local gRPC (default `$HOME/quicbaas.sock`)
- `--http-port int`: REST API port; `0` turns REST off (default from config, or `8443`)
- `--http-address string`: REST bind address (default from config, or `127.0.0.1`)
- `--grpc-port int`: gRPC TCP port; `0` serves gRPC on the Unix socket only (default from config, or `9443`)
- `--embedded-fleet-node` and its `--embedded-fleet-node-*` options
- the `--sdlc-*` options; `quicbaasd start --help` lists them

Address keys, all three modes. Each is also settable in the config file and
the environment; precedence is flag > env > file > defaults.

| Flag | Config key | Environment |
|------|------------|-------------|
| `--host` | `server.host` | `QUICBAAS_SERVER_HOST` |
| `--raft-enrollment-acme-challenge-port` | `raft.raft_enrollment.acme.challenge_port` | `QUICBAAS_RAFT_RAFT_ENROLLMENT_ACME_CHALLENGE_PORT` |
| `--raft-enrollment-advertise-noise-port` | `raft.raft_enrollment.advertise_noise_port` | `QUICBAAS_RAFT_RAFT_ENROLLMENT_ADVERTISE_NOISE_PORT` |
| `--rag-embedding-api-url` | `rag.embedding.api_url` | `QUICBAAS_RAG_EMBEDDING_API_URL` |
| `--cache-l2-redis-addr` | `cache.l2_redis_addr` | `QUICBAAS_CACHE_L2_REDIS_ADDR` |
| `--discovery-multicast-group` | `discovery.multicast.group` | `QUICBAAS_DISCOVERY_MULTICAST_GROUP` |

A challenge port that is not a number from 1 to 65535, an advertise noise
port outside 0 to 65535, or a multicast group that is not a multicast IP
fails validation and the daemon refuses to start. `--http-address`, applied
after the other layers, still overrides `--host`.

`cluster` and `node` only:
- `--raft-port int`: Raft port (default `63000`); ignored with `--raft-address`
- `--raft-address string`: address advertised to peers, `host:port`; with only `--raft-port` it is `<hostname>:<raft-port>`
- `--raft-listen-host string`: interface the Raft transport binds (default: the advertised host)
- `--raft-listen-address string`: Raft bind address, `host:port`, for example behind NAT
- `--node-id uint64`: Raft node ID (default `1`)

`node` only:
- `--discovery string`: `multicast` (default), `static`, `dns` or `kubernetes`
  (`kubernetes` is the same as `static`, without `--join-addresses`). No method
  adds a member to the cluster.
- `--join-addresses string`: comma-separated peers of the `static` discovery
  only. It adds no member to the cluster.

The members of the cluster come from `QUICBAAS_RAFT_JOIN_ADDRESSES`, or
`raft.join_addresses` in the config file: one `id=host:port` entry for each
member, this node included, and the same list on every node. Without such an
entry the node starts as a cluster of one. The nodes also share
`raft.deployment_id`, and each names the others in
`QUICBAAS_RAFT_MEMBER_IDENTITIES`; see
[Peer configuration](../cluster/architecture.md#peer-configuration).

##### Examples

```bash
# Single node with defaults
quicbaasd start

# Choose the REST and gRPC ports
quicbaasd start --http-port 8080 --grpc-port 9090

# FIPS mode with debug logging
quicbaasd start --fips --log-level debug

# Custom configuration file
quicbaasd start --config /etc/quicbaas/config.yaml

# Member 2 of a static cluster of three
QUICBAAS_RAFT_JOIN_ADDRESSES="1=203.0.113.1:63000,2=203.0.113.2:63000,3=203.0.113.3:63000" \
  quicbaasd node --node-id 2 --raft-address 203.0.113.2:63000 --discovery static

# Member 2 of a cluster of three on Kubernetes
QUICBAAS_RAFT_JOIN_ADDRESSES="1=203.0.113.1:63000,2=203.0.113.2:63000,3=203.0.113.3:63000" \
  quicbaasd node --node-id 2 --raft-address 203.0.113.2:63000 --discovery kubernetes
```

### Configuration File

`--config` names the file. Without it the daemon looks for `quicbaas.yaml`,
then `config.yaml`, in `/etc/quicbaas`, `$HOME/.quicbaas` and the current
directory. No file is needed: the defaults apply. A file that is found but
cannot be read or parsed stops the daemon.

```yaml
server:
  rest:
    port: 8443
  grpc:
    port: 9443
  mcp:
    port: 11443
  shutdown_timeout: 30s

raft:
  node_id: 1
  raft_address: "localhost:63000"

storage:
  data_dir: "/var/lib/quicbaas/data"
  cache_size: 536870912   # bytes

security:
  tls_cert_file: "/etc/quicbaas/server.crt"
  tls_key_file: "/etc/quicbaas/server.key"
  tls_ca_file: "/etc/quicbaas/ca.crt"

logging:
  level: info
```

There is no key that turns TLS off: every network listener uses it.

### Environment Variables

A configuration key maps to `QUICBAAS_` plus the key in upper case with each
`.` replaced by `_`:

| Variable | Config key |
|----------|------------|
| `QUICBAAS_SERVER_REST_PORT` | `server.rest.port` |
| `QUICBAAS_SERVER_GRPC_PORT` | `server.grpc.port` |
| `QUICBAAS_SERVER_MCP_PORT` | `server.mcp.port` |
| `QUICBAAS_SERVER_UNIX_SOCKET` | `server.unix.socket` |
| `QUICBAAS_STORAGE_DATA_DIR` | `storage.data_dir` |
| `QUICBAAS_LOGGING_LEVEL` | `logging.level` |
| `QUICBAAS_SECURITY_FIPS_MODE` | `security.fips_mode` |
| `QUICBAAS_RAFT_NODE_ID` | `raft.node_id` |

### Shutdown

On SIGINT or SIGTERM the daemon shuts down and gives that
`server.shutdown_timeout` (default 30 seconds). It works while the node is
still sealed.

### Notes

- The daemon needs write access to the data directory, `./data` by default.
- The Raft address must be reachable by the other cluster nodes, and the node
  ID must be unique within the cluster.

---

## quicbaas version

```bash
quicbaas version           # full version information
quicbaas version --short   # version number only; -s is the short form
```

```
QuicBaaS Version Information:
  Version:    1.0.0
  Git Commit: a1b2c3d4e5f6
  Build Time: 2026-12-19T10:30:00Z
  Go Version: go1.27.5
  Platform:   linux/amd64
```

The commit and the build time are set at build time; a binary built without
them shows `unknown`.
