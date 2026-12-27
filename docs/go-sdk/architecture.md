# Go SDK — Architecture

> **Status: NORMATIVE** · Last verified: 2026-12-23

## Overview

The Go SDK puts its clients over one transport interface, so an application switches between gRPC, REST, QUIC, Unix, MCP and embedded without changing its calls. It offers one `Client` with accessors, and standalone clients built over a transport.

## Components

```
┌─────────────────────────────────────────────────────────────────────┐
│                         Application Code                             │
└───────────────────────────────┬─────────────────────────────────────┘
                                │
┌───────────────────────────────▼─────────────────────────────────────┐
│                        quicbaas.Client                               │
│                      (Unified Client)                                │
├─────────────────────────────────────────────────────────────────────┤
│  Groups: CoreData() ClusterMgmt() Security() Identity() Search()     │
│          Storage() Async() AI() Compute() ...                        │
│  ┌───────────────────────────────────────────────────────────┐      │
│  │      Domain clients (sdk/go/client/<package>)              │      │
│  └──────────────────────────┬────────────────────────────────┘      │
└─────────────────────────────┼───────────────────────────────────────┘
                              │
┌─────────────────────────────▼───────────────────────────────────────┐
│                      Transport Interface                             │
│                                                                      │
│   Request(ctx, service, method, req) (resp, error)                  │
│   RequestStream(ctx, service, method, req) (Stream, error)          │
│   Conn() interface{}                                                 │
│   Close() error                                                      │
│   Healthy() bool                                                     │
└─────────────────────────────┬───────────────────────────────────────┘
                              │
    ┌───────────┬─────────────┼─────────────┬───────────┐
    │           │             │             │           │
┌───▼───┐  ┌───▼───┐    ┌────▼────┐   ┌────▼───┐  ┌───▼──────┐
│ gRPC  │  │ REST  │    │  QUIC   │   │  MCP   │  │ Embedded │
│       │  │       │    │         │   │        │  │          │
├───────┤  ├───────┤    ├─────────┤   ├────────┤  ├──────────┤
│-Pool  │  │-HTTP  │    │-Streams │   │-JSON-  │  │-Direct   │
│-Retry │  │-JSON  │    │-Binary  │   │ RPC2.0 │  │ dispatch │
│-Unix  │  │-TLS   │    │-TLS1.3 │   │-HTTP   │  │-Zero     │
│-mTLS  │  │       │    │         │   │-Auth   │  │ overhead │
└───┬───┘  └───┬───┘    └────┬────┘   └────┬───┘  └───┬──────┘
    │          │             │             │           │
    └──────────┴─────────────┼─────────────┘           │
                             │                         │
┌────────────────────────────▼──────────────────┐  ┌───▼──────────────┐
│                QuicBaaS Server                 │  │ service.QuicBaaS │
│              (network access)                  │  │   (in-process)   │
└────────────────────────────────────────────────┘  └──────────────────┘
```

## Design Principles

### Transport Abstraction

The transport layer abstracts protocol-specific details, allowing the SDK to support multiple protocols through a common interface:

```go
type Transport interface {
    // Request sends a unary request and returns the response
    Request(ctx context.Context, service, method string, req interface{}) (interface{}, error)

    // RequestStream initiates a streaming request
    RequestStream(ctx context.Context, service, method string, req interface{}) (Stream, error)

    // Conn returns the underlying connection for advanced usage
    Conn() interface{}

    // Close closes the transport connection
    Close() error

    // Healthy returns true if the transport is healthy
    Healthy() bool
}
```

All six transports implement this interface. The MCP transport maps a service and method to a tool name, `quicbaas_<service>_<method>` with the method in snake case; some tools are named `quicbaas_<method>`. The embedded transport looks the method up in a handler map and calls `service.QuicBaaS` in-process, with no serialization.

### Hybrid Client Pattern

The SDK supports two usage patterns:

**1. Unified Client** - Single entry point with all services:
```go
client, _ := quicbaas.NewClient("localhost:50051")
client.KV().Put(ctx, req)
client.Security().KMS().GenerateKey(ctx, req)
client.Security().Secrets().Store(ctx, req)
```

**2. Standalone Clients** - Individual domain clients:
```go
t, _ := grpc.New(&transport.Config{
    Address:   "localhost:50051",
    TLSConfig: tlsConfig,
    Timeout:   30 * time.Second,
})
kvClient := kv.NewClient(t)
kvClient.Put(ctx, req)
```

### Functional Options

Configuration uses the functional options pattern for flexibility:

```go
client, err := quicbaas.NewClient("localhost:50051",
    quicbaas.WithTimeout(30*time.Second),
    quicbaas.WithTLS(tlsConfig),
    quicbaas.WithConnectionPool(10, 50),
    quicbaas.WithRetry(3, 100*time.Millisecond),
)
```

## Connection Management

### Address Parsing

The SDK automatically detects address types:

| Input | Detected Type | Notes |
|-------|---------------|-------|
| `localhost:50051` | TCP | Standard network address |
| `/var/run/quicbaas.sock` | Unix | Path starting with `/` |
| `unix:///path/to/sock` | Unix | Explicit Unix prefix |
| `unix-abstract://name` | Unix Abstract | Linux abstract namespace |
| `http://localhost:8080` | REST | HTTP/HTTPS triggers REST transport |

For MCP transport, use `WithMCP()` with an HTTP address. For Embedded transport, the address is ignored.

### Connection Pooling (gRPC)

```
┌─────────────────────────────────────────────────────────────────┐
│                      Connection Pool                             │
├─────────────────────────────────────────────────────────────────┤
│  ┌──────────┐  ┌──────────┐  ┌──────────┐       ┌──────────┐   │
│  │  Conn 1  │  │  Conn 2  │  │  Conn 3  │  ...  │  Conn N  │   │
│  │ (active) │  │  (idle)  │  │ (active) │       │  (idle)  │   │
│  └──────────┘  └──────────┘  └──────────┘       └──────────┘   │
├─────────────────────────────────────────────────────────────────┤
│  Pool Config:                                                    │
│  - MinSize: 5 (minimum connections)                             │
│  - MaxSize: 50 (maximum connections)                            │
│  - MaxAge: 1h (connection lifetime)                             │
│  - HealthCheck: 30s (check interval)                            │
└─────────────────────────────────────────────────────────────────┘
```

### Retry with backoff

Every transport except embedded retries a request that failed with a retryable error, up to `MaxRetries` times. The wait starts at `RetryBackoff` and doubles after each attempt, up to `MaxRetryBackoff`. A client built with `NewClient` uses 3, 100ms and 5s by default.

## Error Handling

### Typed errors

Package `sdk/go/errors` returns `*QBError`:

```go
type QBError struct {
    Code    ErrorCode
    Op      string                 // operation that failed
    Message string
    Err     error                  // underlying error
    Context map[string]interface{} // additional context
}
```

### Retryable codes

`IsRetryable(err)` is true for `CodeUnavailable`, `CodeTimeout`, `CodeResourceExhausted` and `CodeRateLimited`, and false for every other code. [api.md](api.md#errors) lists the codes.

### Error helpers

```go
if errors.IsNotFound(err) {
    // not found
}

if errors.IsRetryable(err) {
    // safe to retry
}

code := errors.Code(err)
```

## Watch Architecture

The watch system provides real-time change notifications:

```
┌─────────────────────────────────────────────────────────────────┐
│                         Client                                   │
│  ┌────────────────────────────────────────────────────────────┐ │
│  │                      Watcher                                │ │
│  │                                                             │ │
│  │  Events() <-chan *WatchEvent                               │ │
│  │  Err() error                                                │ │
│  │  Close() error                                              │ │
│  └─────────────────────────┬──────────────────────────────────┘ │
└────────────────────────────┼────────────────────────────────────┘
                             │ gRPC Stream
                             ▼
┌─────────────────────────────────────────────────────────────────┐
│                         Server                                   │
│  ┌────────────────────────────────────────────────────────────┐ │
│  │                   Watch Manager                             │ │
│  │                                                             │ │
│  │  - Tracks active watchers                                  │ │
│  │  - Filters events by key/prefix                            │ │
│  │  - Manages revisions                                        │ │
│  └─────────────────────────┬──────────────────────────────────┘ │
│                             │                                    │
│  ┌─────────────────────────▼──────────────────────────────────┐ │
│  │                   State Machine                             │ │
│  │                                                             │ │
│  │  - Emits change events on Put/Delete                       │ │
│  │  - Tracks MVCC revisions                                   │ │
│  └────────────────────────────────────────────────────────────┘ │
└─────────────────────────────────────────────────────────────────┘
```

### Watch Options

| Option | Description |
|--------|-------------|
| `WithStartRevision(rev)` | Start from specific MVCC revision |
| `WithPrevKV()` | Include previous value in events |
| `WithProgressNotify()` | Periodic progress updates |
| `WithFilterPut()` | Only receive DELETE events |
| `WithFilterDelete()` | Only receive PUT events |

## Security

### mTLS Authentication

The SDK authenticates with mutual TLS, or with a bearer token set by `WithAuthToken` (REST, gRPC, QUIC, Unix) or `WithMCPAuthToken` and `WithMCPCredentials` (MCP). `WithInsecure` is refused.

```
┌─────────────┐                           ┌─────────────┐
│   Client    │                           │   Server    │
├─────────────┤                           ├─────────────┤
│ Client Cert │◀────── Verify ───────────▶│ Server Cert │
│ Client Key  │                           │ Server Key  │
│ CA Cert     │                           │ CA Cert     │
└─────────────┘                           └─────────────┘
```

### Certificate Setup

```go
client, err := quicbaas.NewClient("localhost:50051",
    quicbaas.WithTLS(quicbaas.TLSConfig{
        CertFile: "/path/to/client.crt",
        KeyFile:  "/path/to/client.key",
        CAFile:   "/path/to/ca.crt",
    }),
)
```

## Package Structure

```
sdk/go/
├── quicbaas.go           # Client and NewClient
├── services*.go          # Accessor groups (Security(), Identity(), ...)
├── options.go            # Client options
├── doc.go                # Package documentation
│
├── transport/            # Transport interface, address parsing, TLS
│   ├── grpc/  rest/  quic/  unix/  mcp/  embedded/
│
├── client/               # One package per area; see api.md
│
├── errors/               # QBError, ErrorCode (errors.go, codes.go)
├── tenantctx/            # Tenant context
├── secret/               # Secret values
└── xkms/                 # go-xkms re-exports
```
