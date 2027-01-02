# QuicBaaS Go SDK

> **Status: NORMATIVE** · Last verified: 2026-12-23

The Go client SDK for QuicBaaS, a distributed, encrypted key-value database with built-in KMS, secrets management and AI services.

## Installation

```bash
go get github.com/jeremyhahn/go-quicbaas/sdk/go
```

## Quick Start

```go
package main

import (
    "context"
    "log"

    "github.com/jeremyhahn/go-quicbaas/sdk/go"
)

func main() {
    // Connect to QuicBaaS via Unix socket
    client, err := quicbaas.NewClient("/var/run/quicbaas.sock")
    if err != nil {
        log.Fatal(err)
    }
    defer client.Close()

    // Put a key-value pair
    ctx := context.Background()
    _, err = client.KV().Put(ctx, &quicbaas.PutRequest{
        EntityType: "users",
        ID:         123,
        Data:       []byte(`{"name": "Alice", "email": "alice@example.com"}`),
    })
    if err != nil {
        log.Fatal(err)
    }

    // Get the value back
    resp, err := client.KV().Get(ctx, &quicbaas.GetRequest{
        EntityType: "users",
        ID:         123,
    })
    if err != nil {
        log.Fatal(err)
    }

    log.Printf("Retrieved: %s", string(resp.Data))
}
```

## Available Services

The client groups its services behind accessors. Each accessor returns a
service whose methods return the clients listed below. The full list, with
every method, is in [docs/go-sdk/api.md](../../docs/go-sdk/api.md).

### Core data: `CoreData()`
- **KV**: key-value storage with Watch support
- **Batch**: atomic batch operations
- **Transaction**: compare-and-swap transactions
- **Query**: secondary index queries

### Cluster management: `ClusterMgmt()`
- **Cluster**: cluster status and node management
- **Health**: health checks and probes
- **Operations**: cluster operations (migration, rebalancing, upgrades)
- **Cache**: cache management and statistics
- **Registry**: service registry
- **Services**: service management
- **QRDBCluster**: go-qrdb's cluster membership and rebalance clients (package `qrdbcluster`). See [go-qrdb clustering](https://github.com/automate-the-things/go-qrdb/blob/main/docs/clustering/api.md).

```go
cm := c.ClusterMgmt()
cl, err := cm.QRDBCluster()
members, err := cl.Membership.Members(ctx, shardID)
```

Authenticated calls work on every network transport. Over gRPC and Unix the
`WithAuthToken` bearer rides every call. Over REST and QUIC the requests carry
the same bearer. Over MCP the tool calls carry the `WithMCPAuthToken` token, or
the `WithAuthToken` token when that is not set. `WithMCPCredentials` is not
supported over MCP: a client with a password and no token is refused before
anything is sent. Over REST, QUIC and MCP the members
carry no API endpoints, so `LeaderEndpoint` returns an endpoint-unknown error. `cl.Rebalance` is nil when the transport has no
rebalance service, as on the embedded transport.

### Security: `Security()`
- **Auth**: authentication, with FIDO2, PIV, device and factor sub-services
- **KMS**: key management
- **Secrets**: secret storage with versioning
- **DynamicSecrets**: dynamic credential generation
- **SecretResolver**: secret reference resolution
- **Crypto**: encryption and decryption as a service
- **Certificate** and **CertificateExt**: certificate management
- **ACME**, **Trust**, **Attestation**, **TPMPolicy**, **SSH**
- **RBAC**: role-based access control
- **DEK**, **TenantDEK**, **SealStore**: data encryption keys; TenantDEK is go-qrdb's per-tenant keyring (rotate, retire, encrypt, decrypt, rewrap)
- **Barrier** and **Ceremony**: seal, unseal and key ceremonies. There is no separate seal client.
- **Credentials**, **QRDBAudit**

### Identity: `Identity()`
- **IAM**: identity and access management with multi-tenancy

### Search: `Search()`
- **Vector**: vector similarity search
- **TimeSeries** and **QRDBTimeSeries**: time-series data

### Storage: `Storage()`
- **ObjectStorage**, **ObjectStorageAdmin**, **ObjectTransfer**: S3-compatible object storage
- **ParameterStore**: hierarchical parameters
- **Backup** and **QRDBBackup**: backup and restore

### Async: `Async()`
- **Scheduler**: job scheduling and execution
- **Messaging**: pub/sub messaging and push notifications

### AI: `AI()`
- **Embedding** and **QRDBEmbedding**: embedding generation
- **Ollama**: direct Ollama access
- **RAG**: retrieval-augmented generation

### Other accessors
- `BarrierCeremonyMgmt()`, `TenantMgmtService()` and `Compute()` (images and services).

## Transport Options

The SDK supports multiple transport protocols:

### gRPC (Default)
```go
client, err := quicbaas.NewClient("localhost:50051")
```

### REST/HTTP
```go
client, err := quicbaas.NewClient("http://localhost:8080", quicbaas.WithREST())
```

### QUIC
```go
client, err := quicbaas.NewClient("localhost:50052", quicbaas.WithQUIC())
```

### Unix Socket
```go
client, err := quicbaas.NewClient("/var/run/quicbaas.sock")
// Or explicitly:
client, err := quicbaas.NewClient("localhost", quicbaas.WithUnix("/var/run/quicbaas.sock"))
```

### Embedded (In-Process)
```go
cfg := quicbaas.EmbeddedServerConfig()
srv, err := quicbaas.NewServer(cfg)
if err != nil {
    log.Fatal(err)
}
// BEFORE the Start check: a failed Start leaves its partial work running,
// and this is what releases it. See "Server lifecycle" below.
defer srv.Shutdown(context.Background())

if err := srv.Start(); err != nil {
    return err
}

client, err := quicbaas.NewClient("", quicbaas.WithEmbedded(srv.Service()))
```

#### Server lifecycle

`Start()` does **not** unwind on failure. It returns at the first component
that fails, and every component started before it stays up. A caller that
drops the error leaks those components for the life of its process.

**A non-nil error from `Start()` MUST be followed by `Shutdown()`.**

`Shutdown()` is safe on a server that never started, on one that started
fully, and on one that stopped anywhere in between: it releases whatever
exists and skips whatever does not, and it is idempotent. So the deferred
`Shutdown` belongs immediately after `NewServer`, before the `Start` error
check, as above.

### MCP (Model Context Protocol)
```go
client, err := quicbaas.NewClient("http://localhost:8080",
    quicbaas.WithMCP(),
    quicbaas.WithMCPAuthToken(token), // from a login over gRPC or REST
)
```

## TLS Configuration

QuicBaaS uses mTLS for authentication:

```go
client, err := quicbaas.NewClient("localhost:50051",
    quicbaas.WithTLS(quicbaas.TLSConfig{
        CertFile: "client.crt",
        KeyFile:  "client.key",
        CAFile:   "ca.crt",
    }),
)
```

## Credentials over plaintext http

The REST and MCP transports refuse, before anything is sent, a request that
carries a credential header (`Authorization`, `Proxy-Authorization`,
`Cookie` or the basic-auth headers) on any hop that is not `https`. The error
wraps `rest.ErrPlaintextBearer` or `mcp.ErrPlaintextBearer`.

For local development against a plaintext server only, opt in explicitly:

```go
client, err := quicbaas.NewClient("http://localhost:8080",
    quicbaas.WithREST(),
    quicbaas.WithAuthToken(token),
    quicbaas.WithInsecurePlaintextCredentials(),
)
```

The option is off by default and no environment variable turns it on. It
never relaxes the barrier-secret rule, the tenant barrier verbs' plaintext
refusal, the SO PIN and PIN hop guards or the redirect policy.

## Advanced Features

### Connection Pooling
```go
client, err := quicbaas.NewClient("localhost:50051",
    quicbaas.WithConnectionPool(5, 50), // min, max connections
)
```

### Retry Configuration
```go
client, err := quicbaas.NewClient("localhost:50051",
    quicbaas.WithRetry(3, 100*time.Millisecond),
)
```

### Watch for Changes
```go
watcher, err := client.KV().WatchPrefix(ctx, "users/")
if err != nil {
    log.Fatal(err)
}
defer watcher.Close()

for event := range watcher.Events() {
    log.Printf("Event: %v %s = %s", event.Type, event.Key, string(event.Value))
}
```

### Mounting your own ServiceModule

A host that embeds a QuicBaaS node can mount its own capability plane on that
node, served over gRPC, unix, REST and MCP under the node's single authorizer,
alongside the `quicbaas` and `xkms` modules:

```go
type deviceModule struct{ quicbaas.BaseHostModule }

func (m *deviceModule) Name() string { return "trusted-platform" }

func (m *deviceModule) RegisterHTTP(r *quicbaas.ModuleHTTPRegistrar) {
    r.Handle(http.MethodGet, "/api/v1/devices", quicbaas.Permission("device:read"), m.list)
}

srv, err := quicbaas.NewServer(cfg, quicbaas.WithModule(&deviceModule{}))
```

`quicbaas.WithModule` is the only supported shape. The SDK exposes no qrdb
server constructor, because composing the node is go-quicbaas's job. Note that
modules do **not** reach QUIC or the embedded in-process transport. See
[docs/go-sdk/api.md](../../docs/go-sdk/api.md) § *Mounting a host
ServiceModule*.

## More Information

- [API reference](../../docs/go-sdk/api.md)
- [Architecture](../../docs/go-sdk/architecture.md)
- [User guide](../../docs/go-sdk/user.md)

## License

Dual-licensed under AGPL-3.0 and commercial license. See LICENSE file for details.
