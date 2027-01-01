# QuicBaaS

> **Status: NORMATIVE** · Last verified: 2026-12-23

![QuicBaaS Logo](assets/logo.svg)

[![License: AGPL-3.0](https://img.shields.io/badge/License-AGPL--3.0-blue.svg)](https://www.gnu.org/licenses/agpl-3.0)
[![Go Version](https://img.shields.io/badge/Go-1.27.5-00ADD8?logo=go)](https://go.dev/)

**QuicBaaS** is a multi-model database and Backend-as-a-Service. One server
holds key-value data, vectors, time series and objects, and adds identity,
key management, secrets, scheduling and AI retrieval on top. Clients reach it
over gRPC, REST, QUIC, MCP or a Unix socket, or embed it in process.

## Features

- **Key-value store** with versions, compare-and-swap transactions, batches,
  leases and watches, stored in PebbleDB.
- **Clustering** with Raft consensus (`quicbaasd node` and `quicbaasd cluster`).
- **Vector search** with namespaces, similarity search and hybrid search with
  metadata filters. See [docs/vector/engineering.md](docs/vector/engineering.md)
  for how the index searches.
- **RAG**: embed, search and build a context within a token limit.
  Embedding providers: Ollama, OpenAI, LM Studio and Voyage AI.
- **MCP server** for AI agents, with tools filtered by the caller's permissions.
- **Identity**: tenants, users, groups, roles, ABAC policies and a policy
  enforcement point; WebAuthn and PIV sign-in; OAuth 2 / OIDC.
- **KMS, crypto and secrets**: key generation and rotation, encrypt and
  decrypt, versioned secrets. Optional KMS backends: AWS, GCP, Azure Key
  Vault, HashiCorp Vault and PKCS#11.
- **Encryption at rest** behind a barrier that is initialized and unsealed.
- **Services**: scheduler, messaging, object storage, parameter store,
  time series, cache, backup and restore.

## Build

```bash
git clone https://github.com/jeremyhahn/go-quicbaas.git
cd go-quicbaas
make deps
make build
```

`make build` writes three binaries to `bin/`:

| Binary | What it is |
|--------|------------|
| `bin/quicbaasd` | The server |
| `bin/quicbaas` | The client CLI, with the desktop GUI built in |
| `bin/quicbaas-git-sign` | Git commit signing helper |

### Build profiles

```bash
make build-minimal     # No Raft, time series, vector, RAG, REST, QUIC or MCP
make build-embedded    # Same set as build-minimal
make build-standard    # No vector, RAG or MCP
make build-cluster     # Same as make build
make build-enterprise  # Adds AWS, GCP, Azure and Vault KMS and storage
make build-full        # build-enterprise plus PKCS#11, quantum and Redis L2 cache
make build-fips        # bin/quicbaasd-fips and bin/quicbaas-fips (FIPS 140-3 mode)
make build-static      # Static quicbaasd and quicbaas binaries for containers
```

The FIPS artifacts (the `-fips` binaries and image): Built on the Go Cryptographic Module v1.26.0, NIST certificate 5581, run in its approved mode.

### Build switches

Each `WITH_<NAME>` variable turns a set of Go build tags on (`1`) or off (`0`).

```bash
make build WITH_TIMESERIES=0
make build WITH_VECTOR=0 WITH_RAG=0 WITH_MCP=0
make build WITH_REST=0
```

| Variable | Default | Build tags |
|----------|---------|------------|
| `WITH_RAFT` | 1 | `raft` |
| `WITH_TIMESERIES` | 1 | `timeseries qrdb_ts` |
| `WITH_VECTOR` | 1 | `vector qrdb_vector` |
| `WITH_RAG` | 1 | `rag qrdb_vector` (needs `WITH_VECTOR=1`) |
| `WITH_REST` | 1 | `rest` |
| `WITH_QUIC` | 1 | `quic` |
| `WITH_MCP` | 1 | `mcp` |
| `WITH_MQTT`, `WITH_AMQP`, `WITH_STOMP` | 1 | `quicbaas_mqtt`, `quicbaas_amqp`, `quicbaas_stomp` |
| `WITH_L2_REDIS` | 0 | `l2_redis` |
| `WITH_AWS_KMS`, `WITH_GCP_KMS`, `WITH_AZURE_KV`, `WITH_VAULT` | 0 | `awskms`, `gcpkms`, `azurekv`, `vault` |
| `WITH_PKCS11`, `WITH_QUANTUM` | 0 | `pkcs11`, `quantum` |
| `WITH_AWS_S3`, `WITH_GLACIER`, `WITH_GCP_STORAGE`, `WITH_AZURE_BLOB`, `WITH_AZURE_ARCHIVE`, `WITH_MINIO` | 0 | `awss3`, `glacier`, `gcpstorage`, `azureblob`, `azurearchive`, `minio` |

`WITH_AWS=1`, `WITH_GCP=1` and `WITH_AZURE=1` turn on every switch for that
cloud. Codec switches (`WITH_CODEC_JSON`, `WITH_CODEC_YAML`,
`WITH_CODEC_TOML`, `WITH_CODEC_MSGPACK`, `WITH_CODEC_BSON`, `WITH_CODEC_CBOR`,
`WITH_CODEC_PROTOBUF`) default to 1. IAM has no switch and
is always built. See
[docs/multiprotocol-api/engineering.md](docs/multiprotocol-api/engineering.md)
for the full tag reference.

## Run

`quicbaasd` has three modes:

| Command | Mode |
|---------|------|
| `quicbaasd start` | One node on local PebbleDB, no Raft |
| `quicbaasd cluster` | A one-node Raft cluster for development |
| `quicbaasd node` | A member of a multi-node Raft cluster |

```bash
./bin/quicbaasd start \
  --grpc-port 9443 \
  --http-port 8443 \
  --unix-socket /tmp/quicbaas.sock \
  --data-dir ./data
```

| Flag | Default | Meaning |
|------|---------|---------|
| `--config` | see [Configuration](#configuration) | YAML config file |
| `--data-dir` | `./data` | Data directory |
| `--grpc-port` | `server.grpc.port` (`9443`) | gRPC port; `0` serves gRPC on the Unix socket only |
| `--http-port` | `server.rest.port` (`8443`) | REST port; `0` turns REST off |
| `--http-address` | `127.0.0.1` | REST listen address |
| `--unix-socket` | `~/quicbaas.sock` | Unix socket path |
| `--log-level` | `info` | Log level |
| `--fips` | off | FIPS mode |
| `--raft-port` | `63000` | Raft port (`node` and `cluster`) |
| `--discovery` | `multicast` | `multicast`, `static`, `dns` or `kubernetes` (`node`) |
| `--join-addresses` | none | Peers to join (`node`) |

`make run-local` builds and starts one node with REST on port 18080 and the
web UI at `/ui/`.

A new server must be initialized and unsealed before it serves data. See
[docs/bootstrap/](docs/bootstrap/) and [docs/barrier/](docs/barrier/).

### Configuration

Settings come from the file given with `--config`. Without the flag,
`quicbaasd` looks for `quicbaas.yaml` or `config.yaml` in `/etc/quicbaas`,
`~/.quicbaas` and the working directory, and runs on its defaults when it finds
neither. By default the server listens on `127.0.0.1`, gRPC on 9443, REST on
8443 and MCP on 11443. Storage settings, with example directories:

```yaml
storage:
  data_dir: /var/lib/quicbaas
  wal_dir: /var/lib/quicbaas/wal   # <data_dir>/wal when only data_dir is set
  cache_size: 268435456      # 256 MB
  sync_writes: false
  compression_type: snappy
```

The command picks the server mode and the storage backend: `start`, `node` and
`cluster` each store in PebbleDB, whatever `server.mode` and `storage.backend`
say in the file.

Vector search, time series and backup are off until the configuration turns
them on:

```yaml
vector:
  enabled: true
timeseries:
  enabled: true
backup:
  enabled: true
```

Environment variables named `QUICBAAS_*` override
some keys; [docs/README.md](docs/README.md) says which ones.

### Three-node cluster with Docker Compose

```bash
make dev-start    # quicbaas-node1..3, Redis, Prometheus and Grafana
make dev-logs
make dev-down
```

## Use

### CLI

The CLI talks to the Unix socket by default. Use `--transport` (`unix`,
`grpc`, `rest`, `quic`, `mcp` or `embedded`) and `--address` to pick another.

```bash
quicbaas --address /tmp/quicbaas.sock data put users 1 '{"name":"Alice"}'
quicbaas --address /tmp/quicbaas.sock data get users 1
# The vector commands need vector.enabled: true on the server
quicbaas --address /tmp/quicbaas.sock vector namespace create docs --dimension 3
quicbaas --address /tmp/quicbaas.sock vector upsert docs doc-1 --vector "0.1,0.2,0.3" --metadata title=intro
quicbaas --address /tmp/quicbaas.sock vector search similar docs --vector "0.1,0.2,0.3" --k 10
```

### Go SDK

```go
import quicbaas "github.com/jeremyhahn/go-quicbaas/sdk/go"

client, err := quicbaas.NewClient("localhost:9443") // gRPC is the default transport
if err != nil {
    return err
}
defer client.Close()
```

Options pick the transport and credentials: `WithREST()`, `WithQUIC()`,
`WithUnix()`, `WithEmbedded()`, `WithMCP()`, `WithTLS(...)`, `WithAuthToken(...)`,
`WithTenant(...)` and `WithTimeout(...)`.

#### Key-value

```go
_, err = client.KV().Put(ctx, &quicbaas.PutRequest{
    EntityType: "users",
    ID:         1,
    Data:       []byte(`{"name":"Alice"}`),
})
got, err := client.KV().Get(ctx, &quicbaas.GetRequest{EntityType: "users", ID: 1})
fmt.Println(got.Found, string(got.Data), got.Version)

// Watch every key under a prefix
watcher, err := client.KV().WatchPrefix(ctx, "users/")
defer watcher.Close()
for event := range watcher.Events() {
    fmt.Println(event.Type, event.Key)
}
```

`client.Transaction().Execute(ctx, &quicbaas.TxnRequest{...})` runs a
compare-and-swap transaction. `client.Batch()` sends many writes at once.

#### IAM and access control

`client.Identity().IAM()` is the IAM entry point: tenants, users, groups,
roles, policies, the policy enforcement point, OAuth 2 apps, sessions and
audit.

```go
import "github.com/jeremyhahn/go-quicbaas/sdk/go/client/iam"

iamc := client.Identity().IAM()

tenant, err := iamc.Tenant().Create(ctx, &iam.CreateTenantRequest{
    Name:          "acme-corp",
    DisplayName:   "Acme Corporation",
    IsolationType: iam.TenantIsolationBarrier,
})

// A new user is pending until they enroll a WebAuthn or PIV authenticator.
// There is no password. Roles holds role IDs.
user, err := iamc.User().Create(ctx, tenant.ID, &iam.CreateUserRequest{
    Username:    "alice",
    Email:       "alice@example.com",
    DisplayName: "Alice",
    AuthMethods: []string{"webauthn"},
    Roles:       []string{"developer"},
})

policy, err := iamc.Policy().Create(ctx, tenant.ID, &iam.CreatePolicyRequest{
    Name:        "dev-read-staging",
    Description: "Developers can read staging resources",
    Enabled:     true,
    Effect:      iam.EffectAllow,
    Targets: []iam.Target{{
        ResourceTypes: []string{"staging"},
        Actions:       []string{"read", "list"},
    }},
})

decision, err := iamc.PEP().Check(ctx, &iam.CheckRequest{
    TenantID: tenant.ID,
    Subject: iam.CheckSubject{
        ID:       user.ID,
        TenantID: tenant.ID,
        Type:     iam.SubjectTypeUser,
        Roles:    []string{"developer"},
    },
    Action:   "read",
    Resource: "staging://config/database",
})
fmt.Println(decision.Allowed, decision.Reason)
```

#### Vector search and RAG

```go
import (
    "github.com/jeremyhahn/go-quicbaas/sdk/go/client/rag"
    "github.com/jeremyhahn/go-quicbaas/sdk/go/client/vector"
)

_, err = client.Vector().Upsert(ctx, &vector.UpsertRequest{
    Vector: &vector.VectorEntity{
        ID:        "doc-1",
        Namespace: "knowledge-base",
        Vector:    embedding,
        Metadata:  map[string]string{"category": "documentation"},
    },
})

results, err := client.Vector().SearchSimilar(ctx, &vector.SearchSimilarRequest{
    Namespace:       "knowledge-base",
    QueryVector:     queryVector,
    K:               10,
    IncludeMetadata: true,
})

hybrid, err := client.Vector().HybridSearch(ctx, &vector.HybridSearchRequest{
    Namespace:   "knowledge-base",
    QueryVector: queryVector,
    K:           10,
    MetadataFilters: []*vector.MetadataFilter{{
        Key:      "category",
        Operator: vector.FilterOperatorEquals,
        Value:    "documentation",
    }},
})

answer, err := client.RAG().Query(ctx, &rag.QueryRequest{
    Query:     "How does Raft consensus work?",
    Namespace: "knowledge-base",
    TopK:      5,
    MaxTokens: 4000,
})
fmt.Println(answer.Context) // text to put in an LLM prompt
```

#### KMS, crypto and secrets

```go
sec := client.Security()

key, err := sec.KMS().GenerateKey(ctx, &quicbaas.GenerateKeyRequest{
    Name:      "my-key",
    Algorithm: quicbaas.AlgorithmAES256GCM,
    Usage:     []quicbaas.KeyUsage{quicbaas.KeyUsageEncrypt, quicbaas.KeyUsageDecrypt},
})

enc, err := sec.Crypto().Encrypt(ctx, &quicbaas.EncryptRequest{KeyID: key.KeyID, Plaintext: []byte("hello")})
dec, err := sec.Crypto().Decrypt(ctx, &quicbaas.DecryptRequest{KeyID: key.KeyID, Ciphertext: enc.Ciphertext})

_, err = sec.KMS().RotateKey(ctx, key.KeyID)

stored, err := sec.Secrets().Store(ctx, &quicbaas.StoreSecretRequest{
    Path: "apps/myapp/db",
    Data: map[string]interface{}{"username": "admin", "password": "s3cret"},
})
current, err := sec.Secrets().Get(ctx, "apps/myapp/db")
first, err := sec.Secrets().Get(ctx, "apps/myapp/db", quicbaas.WithSecretVersion(1))
```

### REST

```bash
# The server's own CA issued its certificate; this is the CA chain it writes
CA=./data/certs/ca-chain.crt

# Key-value: the body is {"value": <JSON>} or the raw value
curl -X PUT --cacert "$CA" https://localhost:8443/api/v1/kv/users/1 \
  -H "Authorization: Bearer $TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"value":{"name":"Alice"}}'
curl --cacert "$CA" https://localhost:8443/api/v1/kv/users/1 -H "Authorization: Bearer $TOKEN"

# Vector similarity search
curl -X POST --cacert "$CA" https://localhost:8443/api/v1/vector/namespaces/docs/search/similar \
  -H "Authorization: Bearer $TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"query_vector":[0.1,0.2,0.3],"k":10,"include_metadata":true}'

# RAG query
curl -X POST --cacert "$CA" https://localhost:8443/api/v1/rag/query \
  -H "Authorization: Bearer $TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"query":"What is QuicBaaS?","namespace":"docs","top_k":5,"max_tokens":4000}'
```

The REST reference is in [docs/multiprotocol-api/](docs/multiprotocol-api/).

### MCP tools

The MCP server listens on port 11443 in the config defaults and needs an
authorized caller. Examples:

```json
{"tool": "qrdb_put", "arguments": {"entityType": "users", "id": 1, "data": "eyJuYW1lIjoiQWxpY2UifQ=="}}
{"tool": "qrdb_put", "arguments": {"entityType": "users", "id": 1, "data": "eyJuYW1lIjoiQWxpY2UifQ==", "expectedVersion": 1}}
{"tool": "qrdb_get", "arguments": {"entityType": "users", "id": 1}}
{"tool": "quicbaas_vector_search", "arguments": {"namespace": "docs", "vector": [0.1, 0.2, 0.3], "k": 10}}
{"tool": "quicbaas_rag_query", "arguments": {"query": "What is QuicBaaS?", "namespace": "docs", "top_k": 5}}
```

`data` is base64. A put with a stale `expectedVersion` is refused and changes
nothing. The tool list is in [docs/mcp-server/](docs/mcp-server/).

## Test

```bash
make test              # Unit tests
make coverage          # Unit tests with a coverage report
make integration-test  # Integration tests (needs Docker)
make perf-test         # Performance tests
make benchmark         # Go benchmarks
```

## Deploy

### Container image

```bash
make image-build RUN_ID=local    # tags quicbaas:latest-local
docker run -p 8080:8080 -p 9090:9090 \
  -v "$PWD/config.yaml:/etc/quicbaas/config.yaml:ro" -v quicbaas-data:/data \
  quicbaas:latest-local
```

The image runs `quicbaasd node --config /etc/quicbaas/config.yaml` and keeps its
state in `/data`; an empty `/data` needs no init step. For the published ports
to answer, the file sets `server.host: 0.0.0.0`, `server.rest.port: 8080` and
`server.grpc.port: 9090`. The image exposes ports 8080, 9090 and 63001-63010.
`make image-build-fips` builds the FIPS image, which starts the same way.

### Kubernetes

```bash
kubectl apply -k deployments/kubernetes/
```

See [docs/deployment/kubernetes.md](docs/deployment/kubernetes.md) and the
[production checklist](docs/deployment/production-checklist.md).

## Documentation

[docs/README.md](docs/README.md) indexes every feature folder.
[docs/SPEC.md](docs/SPEC.md) lists the features. Good places to start:

- [Multiprotocol API](docs/multiprotocol-api/): how a capability reaches REST, gRPC, QUIC, MCP, Unix and embedded callers
- [Go SDK](docs/go-sdk/)
- [Composition](docs/composition/): how the server is assembled at startup
- [Data services](docs/data-services/) · [Cache](docs/cache/) · [Codec](docs/codec/) · [Cluster](docs/cluster/) · [Backup and restore](docs/backup-restore/)
- [Software Factory](docs/software-factory/) · [Vector](docs/vector/) · [RAG](docs/rag/) · [Embeddings](docs/embeddings/) · [Ollama](docs/ollama/) · [MCP server](docs/mcp-server/)
- [IAM](docs/iam/) · [Authorization](docs/authorization/) · [OAuth 2.1 / OIDC](docs/oauth2-oidc/) · [Audit logging](docs/audit-logging/)
- [Barrier](docs/barrier/) · [KMS](docs/kms/) · [Data encryption keys](docs/data-encryption-keys/) · [Secrets](docs/secrets/) · [Credentials](docs/credentials/)
- [Certificate authority](docs/certificate-authority/) · [SSH](docs/ssh/) · [Multi-tenancy](docs/multi-tenancy/) · [Security hardening](docs/security-hardening/)
- [Messaging](docs/messaging/) · [Scheduler](docs/scheduler/) · [Object storage](docs/object-storage/) · [Parameter store](docs/parameter-store/) · [Time series](docs/timeseries/)
- [Desktop GUI](docs/desktop-gui/) · [Observability](docs/observability/) · [Signal bridge](docs/signal-bridge/) · [WebSocket](docs/websocket/)
- [Bootstrap](docs/bootstrap/)

Runnable examples are in [examples/](examples/README.md).

## License

QuicBaaS is dual-licensed:

1. **GNU Affero General Public License v3.0 (AGPL-3.0)**: [LICENSE](LICENSE)
2. **Commercial License**: contact licensing@automatethethings.com

## Acknowledgments

- [QuicRaft](https://github.com/jeremyhahn/go-quicraft): multi-group Raft library with QUIC transport
- [PebbleDB](https://github.com/cockroachdb/pebble): LSM-tree storage engine
