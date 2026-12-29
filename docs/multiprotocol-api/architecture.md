# Multiprotocol API — Architecture

> **Status: NORMATIVE** · Last verified: 2026-08-19
> Design, component boundaries and data flow. Feature folder: `docs/multiprotocol-api/`.

QuicBaaS serves one set of services over several API protocols.

## Overview

The API layer provides clean separation between network protocols and business logic through a service facade pattern. This enables QuicBaaS to support multiple APIs without duplicating business logic.

**Supported APIs:**
- **gRPC** - Protocol Buffers over HTTP/2, on TCP and on a Unix socket
- **REST** - HTTP/JSON
- **QUIC** - the REST API over HTTP/3
- **MCP** - Model Context Protocol for AI agents
- **CLI** - a client of the transports above

## Architecture

### Service Facade Pattern

```
┌──────────────────────────────────────────────┐
│         API Protocol Layer                    │
│  ┌─────────┐ ┌────────┐ ┌──────┐ ┌────────┐│
│  │  gRPC   │ │  REST  │ │ QUIC │ │  MCP   ││
│  └────┬────┘ └───┬────┘ └──┬───┘ └───┬────┘│
└───────┼──────────┼─────────┼─────────┼─────┘
        │          │         │         │
        └──────────┴─────────┴─────────┘
                     ↓
┌──────────────────────────────────────────────┐
│         Service Facade (pkg/service)          │
│  • KVService                                  │
│  • BatchService                               │
│  • TransactionService                         │
│  • QueryService                               │
│  • ClusterService                             │
│  • VectorService                              │
│  • OllamaService                              │
│  • KMS, Secrets, Certificate, Scheduler, …    │
└──────────────────────────────────────────────┘
                     ↓
┌──────────────────────────────────────────────┐
│         Business Logic Layer                  │
│  State Machines │ Raft │ Storage              │
└──────────────────────────────────────────────┘
```

### Key Benefits

1. **Protocol Independence** - Add new protocols without changing business logic
2. **Code Reuse** - All protocols share the same service implementations
3. **Consistent Behavior** - Same logic ensures consistent results across APIs
4. **Easy Testing** - Test business logic once, reuse across protocols

## API Protocols

### gRPC (`pkg/api/grpc`)

Protocol Buffers over HTTP/2. The proto package is `quicbaas.v1`; the core
service is `QuicBaaS`.

**Features:**
- Protocol Buffers schema
- Server streaming (`List`, `Watch`) and bidirectional streaming (`StreamBatchPut`)
- Connection multiplexing (HTTP/2)

**Example:**
```protobuf
service QuicBaaS {
  rpc Get(GetRequest) returns (GetResponse);
  rpc Put(PutRequest) returns (PutResponse);
  rpc BatchGet(BatchGetRequest) returns (BatchGetResponse);
}
```

```go
// Client usage; creds carries the cluster CA and, for mTLS, the client certificate.
conn, err := grpc.NewClient("localhost:9443", grpc.WithTransportCredentials(creds))
client := pb.NewQuicBaaSClient(conn)
resp, err := client.Get(ctx, &pb.GetRequest{EntityType: "user", Id: 123})
```

### REST (`pkg/api/rest`)

HTTP/JSON API for web browsers and standard HTTP clients.

**Features:**
- JSON request and response bodies
- OpenAPI document at `/docs/openapi.yaml`
- HTTP status codes

**Endpoints:**
```
GET    /api/v1/kv/{type}/{key}      # Get a value
PUT    /api/v1/kv/{type}/{key}      # Put a value
DELETE /api/v1/kv/{type}/{key}      # Delete a value
GET    /api/v1/kv/{type}/           # List values of a type
POST   /api/v1/batch/get            # Batch get
GET    /api/v1/query/{type}/{index} # Query by secondary index
POST   /api/v1/query/range          # Range query
GET    /api/v1/cluster/status       # Cluster status
```

**Example:**
```bash
# Get value
curl --cacert ca-chain.crt -H "Authorization: Bearer $TOKEN" \
  https://localhost:8443/api/v1/kv/user/123

# Put value with JSON
curl --cacert ca-chain.crt -H "Authorization: Bearer $TOKEN" \
  -X PUT https://localhost:8443/api/v1/kv/user/123 \
  -H "Content-Type: application/json" \
  -d '{"value":{"name":"Alice","age":30}}'
```

### QUIC (SDK client only)

**This repository has no QUIC server of its own.** There is no
`pkg/api/quic` package, no `--quic-port` on `quicbaasd` and no
`http3.Server` anywhere under `pkg/`. HTTP/3 is served by go-qrdb's unified
REST server: quicbaas mounts its REST router there
(`ModuleRESTServer` in `pkg/server/lifecycle_rest.go`), and when TLS is
configured that server also serves HTTP/3 on the REST port and advertises it
in `Alt-Svc`. HTTP/3 is therefore REST, on the REST port, not a separate
listener.

QUIC exists in this repository only as the SDK client transport
`sdk/go/transport/quic`. It embeds `*rest.Transport` and swaps only the
`http.Client` for quic-go's `http3.Transport`
(`sdk/go/transport/quic/transport.go`), so it speaks the REST dialect over
HTTP/3 and has no wire protocol of its own. Client usage:
[api.md § QUIC API](api.md#quic-api).

### MCP (`pkg/api/mcp`)

Model Context Protocol for AI agents: Streamable HTTP over TLS at `/mcp`.
`quicbaas mcp serve --stdio` bridges a stdio client to that endpoint.

**Some of the tools:**
- `quicbaas_query` - Query by index
- `quicbaas_transaction` - Atomic transaction
- `quicbaas_batch_get`, `quicbaas_batch_put`, `quicbaas_batch_delete`, `quicbaas_batch_execute` - Bulk operations
- `quicbaas_vector_search`, `quicbaas_vector_search_similar` - Vector similarity search
- `quicbaas_rag_query`, `quicbaas_rag_build_context`, `quicbaas_rag_index_status`, `quicbaas_rag_index_file` - Retrieval
- `quicbaas_kv_get`, `quicbaas_kv_put`, `quicbaas_kv_delete`, `quicbaas_kv_list` - Single-key operations

**Example** (`tools/call` parameters):
```json
{
  "name": "quicbaas_vector_search",
  "arguments": {"namespace": "docs", "vector": [0.12, 0.34, 0.56], "k": 5}
}
```

### CLI (`cmd/quicbaas`)

Command-line interface built with Cobra.

**Features:**
- Shell completion
- Configuration via flags, `QUICBAAS_` environment variables or a config file

**Commands:**
```bash
# Typed data operations (there is no kv or batch verb)
quicbaas data put user 123 '{"name":"Alice"}' --json
quicbaas data get user 123
quicbaas data delete user 123 --yes

# Vector operations
quicbaas vector search similar docs --vector 0.12,0.34,0.56 --k 10
quicbaas vector upsert docs doc-123 --vector 0.12,0.34,0.56 --metadata doc_id=123
quicbaas vector batch-upsert docs --file vectors.json

# Cluster management
quicbaas cluster status
quicbaas node add node-4 203.0.113.10:9443
```

## Encoding

REST and MCP answer JSON, gRPC answers Protocol Buffers. There is no content
negotiation: REST ignores `Accept`, and gRPC ignores the `x-quicbaas-codec`
metadata key.

## Authentication & Authorization

A caller is identified by a bearer token or by its client certificate. There
are no API keys.

### Bearer tokens

```bash
curl --cacert ca-chain.crt -H "Authorization: Bearer $TOKEN" \
  https://localhost:8443/api/v1/kv/user/123
```

```go
// gRPC metadata
ctx = metadata.AppendToOutgoingContext(ctx, "authorization", "Bearer "+token)
```

### mTLS

```go
cert, err := tls.LoadX509KeyPair("client.crt", "client.key")
creds := credentials.NewTLS(&tls.Config{
    Certificates: []tls.Certificate{cert},
    RootCAs:      clusterCAs,
    MinVersion:   tls.VersionTLS13,
})
conn, err := grpc.NewClient("localhost:9443", grpc.WithTransportCredentials(creds))
```

## Rate Limiting

The REST API rate-limits each source IP by default: 1000 requests per second,
with a burst of the same size. Over the limit, a request gets 429.

```yaml
server:
  rest:
    rate_limit: 1000   # omitted or 0 = default; -1 disables
```

The limiter keys on the client address that `server.trusted_proxies`
resolves. Core routes and the module routes the unified API server serves
share one limiter, so each client has one budget across the REST surface.
REST over HTTP/3 reaches the same routes and the same limiter; gRPC, MCP and
Unix have no request limiter.
The OAuth2 client-authentication endpoints keep a stricter limiter
of their own. See
[Rate Limiting Middleware](../security-hardening/api.md#rate-limiting)
for the full behavior and how the default was measured.

## Error Handling

Every transport carries the same lower-case error codes from `pkg/errors`
(`not_found`, `invalid_input`, `unavailable`, `rate_limited`, ...). The full
table, with HTTP status and retryability, is in
[Error Handling](api.md#error-handling).

### REST Responses

`RespondError` (`pkg/api/rest/response.go`) writes a flat object; there is no
nested envelope:

```json
{
  "error": "unavailable: the request could not be completed",
  "code": "unavailable",
  "timestamp": "2026-10-12T12:00:00Z",
  "request_id": "…",
  "retryable": true
}
```

`code` is present for server-side classes and `rate_limited`. The client-error
classes (400, 401, 403, 404, 408, 409) from the core service-error mapping
carry no `code`. The QUIC transport carries REST over HTTP/3 and gets the same
body.

### gRPC Status

`toProtoError` (`pkg/api/grpc/helpers.go`) maps the code to a gRPC status
(`not_found` to `NOT_FOUND`, `invalid_input` to `INVALID_ARGUMENT`, ...) and
sets the message to `op: code: message`, for example
`entity.get: not_found: user/1`. The Unix transport is gRPC over a local
socket and returns the same status.

## Metrics & Monitoring

There is no metric family shared by all protocols. REST and gRPC each have
their own:

| Metric | Labels |
|--------|--------|
| `quicbaas_http_requests_total` | `method`, `path`, `status` |
| `quicbaas_http_request_duration_seconds` (histogram) | `method`, `path` |
| `quicbaas_http_requests_in_flight` | |
| `quicbaas_grpc_interceptor_requests_total` | `method`, `status` |
| `quicbaas_grpc_interceptor_request_duration_seconds` (histogram) | `method` |
| `quicbaas_grpc_interceptor_active_streams` | |

### Example Queries

```promql
# REST request rate
sum(rate(quicbaas_http_requests_total[5m]))

# gRPC P99 latency by method
histogram_quantile(0.99,
  sum by (method, le) (rate(quicbaas_grpc_interceptor_request_duration_seconds_bucket[5m]))
)

# REST server-error rate
sum(rate(quicbaas_http_requests_total{status=~"5.."}[5m]))
```

## Best Practices

### Choosing an API

| Use Case | Recommended API | Reason |
|----------|----------------|--------|
| Service-to-service | gRPC | Typed schema, streaming |
| Web applications | REST | Universal compatibility |
| Mobile apps | REST | HTTP/3 is REST on the REST port, served by go-qrdb (see [QUIC](#quic-sdk-client-only)) |
| AI agents | MCP | Native tool interface |
| DevOps | CLI | Human-friendly, scriptable |

### Performance Optimization

1. **Use batching** - Reduce round trips with batch operations
2. **Reuse connections** - Keep one client per server rather than one per request

## References

### Implementation
- **gRPC Server** - `pkg/api/grpc/server.go`
- **REST Server** - `pkg/api/rest/server.go`
- **QUIC client transport** - `sdk/go/transport/quic/transport.go` (HTTP/3 is served by go-qrdb's REST server)
- **MCP Server** - `pkg/api/mcp/server.go`
- **CLI** - `cmd/quicbaas/main.go`

### Service Facade
- **Service Interface** - `pkg/service/service.go`
- **Vector Service** - `pkg/service/vector_service.go`
- **Ollama Service** - `pkg/service/ollama_service.go`
- **RAG context builder** - `pkg/rag/context/builder.go`

### Documentation
- [api.md](api.md): the operations on every transport
- [engineering.md](engineering.md): the servers' internals
- [../../api/openapi/README.md](../../api/openapi/README.md): the generated OpenAPI document

---

## Multi-Protocol Parity

The transports share one service layer, and the SDK gives every transport the
same client interface. Coverage is not total: some operations exist on some
transports only (ACME, for example, is REST and embedded), and the SDK answers
an operation its transport lacks with a typed error. The integration tests
under `test/integration/cli/` run commands over several transports with the
`RunForAllTransports` harness.

### Transports

| Transport | Default port | Wire | Auth | Streaming |
|-----------|--------------|------|------|-----------|
| REST      | `8443` (TLS, `server.rest.port`) | HTTP/1.1 or HTTP/2 + JSON | OAuth2 / mTLS | server-sent events, NDJSON |
| gRPC      | `9443` (TLS, `h2` ALPN, `server.grpc.port`) | Protocol Buffers | OAuth2 / mTLS | bidi streams |
| QUIC      | REST port, UDP (TLS 1.3, `h3` ALPN; served by go-qrdb's REST server, see [QUIC](#quic-sdk-client-only)) | HTTP/3 + JSON (REST dialect) | as REST (same router) | not verified over HTTP/3 |
| MCP       | `11443` (TLS, `server.mcp.port`) | JSON-RPC over Streamable HTTP (`/mcp`) | OAuth2 / mTLS | — |
| Unix      | `~/quicbaas.sock` (`server.unix.socket`) | gRPC over a Unix domain socket, TLS 1.3 | as gRPC | bidi streams |

The `embedded` transport runs the server in the client's own process, so calls
are direct Go function calls. The CLI (`--transport embedded`) and the desktop
binary can use it.

### Selecting a transport

Auto-detection from `--address`:

| Address | Transport |
|---------|-----------|
| `https://host:port` or `http://host:port` | REST |
| `host:port` (no scheme) | gRPC over TLS |
| `quic://host:port` | QUIC |
| `mcp://host:port` | MCP |
| `/abs/path` (starts with `/`) or `name.sock` | Unix socket |

`quic://` and `mcp://` only name the transport: the client dials
`host:port`. With no `--address`, the CLI dials the default Unix socket.
The rule is `detectTransport` in `cmd/quicbaas/transport_select.go`.

Override with `--transport <name>`.

### Coverage tests

Tests in `test/integration/cli/*_test.go` run one body per enabled transport:

```go
RunForAllTransports(t, "Inference", func(t *testing.T, runner *TestRunner) {
    // same body for each enabled transport
})
```

Tests live in `test/integration/cli/*_test.go`. gRPC, REST and MCP are always enabled. QUIC and Unix run only with
`QUICBAAS_QUIC_ENABLED=true` and `QUICBAAS_UNIX_ENABLED=true`. A test that a
transport cannot pass runs through `RunForTransports`, which takes the
transports to leave out.

### Adding a new method

1. Add it to the domain interface in the relevant `pkg/<service>` package.
2. Add the proto RPC and the gRPC handler. The Unix socket serves the same
   gRPC services.
3. Add the REST route and handler. HTTP/3 serves the same routes.
4. Add the MCP tool.
5. Implement the SDK client side for each transport. In the TypeScript SDK,
   `grpc_web.ts` and `quic.ts` refuse every verb today (see
   [Browser transports](#browser-transports-typescript-sdk)).
6. Add a `RunForAllTransports` test that exercises the method.

Transport handlers delegate to the domain method and hold no business logic.

### TLS / mTLS

Every listener runs over TLS 1.3, the Unix socket included. By default the
server certificate comes from the daemon's embedded CA; the CLI finds the CA
chain at `<data-dir>/certs/ca-chain.crt`. mTLS is used when the client presents
a certificate (`--tls-cert` / `--tls-key`).

The Unix socket file has mode 0660, so the owner and the group can open it. A
caller still authenticates as on gRPC over TCP.

### See also

- [API reference](api.md)
- [MCP server](../mcp-server/api.md)
- [Fleet quick start](../agent-fleet/user.md#quick-start)


---

## QuicBaaS API Documentation

### Available APIs

| Protocol | Use Case | Transport |
|----------|----------|-----------|
| gRPC | Service-to-service communication | Protocol Buffers over HTTP/2, TCP or Unix socket |
| REST | Web applications, HTTP clients | JSON over HTTP/1.1 or HTTP/2 |
| QUIC | High-latency networks | REST over HTTP/3 on the REST port |
| MCP | AI agents, LLM integration | JSON-RPC over HTTP; stdio through `quicbaas mcp serve --stdio` |
| Unix | Local CLI | gRPC over a Unix domain socket, TLS 1.3 |
| Embedded | CLI, desktop app | direct Go calls in one process |

### Default transports

The gRPC, REST, MCP and Unix listeners are all enabled by default. TCP
listeners bind `127.0.0.1`. The socket is `~/quicbaas.sock`
(`server.unix.socket`), or `./quicbaas.sock` when there is no home directory.
The CLI dials the Unix socket unless `--address` or `--transport` says
otherwise.

### When to Use Each API

- **gRPC over the Unix socket**: a client on the same host. No port to manage,
  and file permissions limit who can open the socket.
- **gRPC over TCP**: remote services that want a typed schema and streaming.
- **REST**: browsers, curl and standard HTTP tooling, with an OpenAPI document.
- **QUIC**: REST clients on high-latency or lossy networks. Streams do not
  block each other, and TLS 1.3 is built in.
- **MCP**: AI agents that call tools, including vector search and retrieval.

### Common Features

#### Authentication

Bearer token or client certificate, on every transport; see
[Authentication & Authorization](#authentication--authorization).

```bash
curl --cert client.crt --key client.key --cacert ca-chain.crt \
  https://localhost:8443/api/v1/cluster/status
```

#### Consistency Levels

A key-value request can name a consistency level: `linearizable` (the
default), `strong` or `eventual`.

#### Error Codes

Consistent error codes across all protocols:

| Code | HTTP | gRPC | MCP | Meaning |
|------|------|------|-----|---------|
| `not_found` | 404 | `NOT_FOUND` | -32004 | Entity does not exist |
| `already_exists` | 409 | `ALREADY_EXISTS` | -32013 | Entity already exists |
| `conflict` | 409 | `ALREADY_EXISTS` | -32005 | Version or state conflict |
| `invalid_input` | 400 | `INVALID_ARGUMENT` | -32012 | Invalid request parameters |
| `unauthorized` | 401 | `UNAUTHENTICATED` | -32001 | Authentication required |
| `forbidden` | 403 | `PERMISSION_DENIED` | -32003 | Authorization failed |
| `precondition_failed` | 412 | `FAILED_PRECONDITION` | -32009 | Required state not met |
| `unavailable` | 503 | `UNAVAILABLE` | -32006 | Service temporarily unavailable, barrier sealed, or server still composing |
| `internal` | 500 | `INTERNAL` | -32603 | Internal server error |

Over MCP a refused tool call is a tool result with `isError` set. Its
`structuredContent` is `{"code": N}`, where N is the MCP code above. The server
maps the service error's code in one place (`pkg/api/mcp/tool_error.go`); the
SDK MCP transport decodes it into the same `sdk/go/errors` code the other
transports return. A tool error with no code, or an error the server cannot
classify, is `INTERNAL`.

The text content follows the REST disclosure rule, decided in one place
(`errors.DescribesRequest` in `pkg/errors`). An error that describes the
request (not found, invalid input, permission, authentication, conflict,
already exists, timeout) keeps its message. Any other coded error describes the
server: the caller gets `the request could not be completed` and the cause is
logged server-side. The sealed-window and server-composing refusals keep their
fixed text.

### Architecture

All API protocols share a common service facade (`service.QuicBaaS` interface):

```
┌──────────────────────────────────────────┐
│          API Protocol Layer              │
│  ┌──────┐ ┌──────┐ ┌──────┐ ┌──────┐    │
│  │ gRPC │ │ QUIC │ │ REST │ │ MCP  │    │
│  └───┬──┘ └───┬──┘ └───┬──┘ └───┬──┘    │
└──────┼────────┼────────┼────────┼────────┘
       └────────┴────────┴────────┘
                │
      ┌─────────────────────┐
      │  service.QuicBaaS   │
      │  • KV Operations    │
      │  • Transactions     │
      │  • Vector Search    │
      │  • Cluster Mgmt     │
      │  • Time-Series      │
      │  • Auth/RBAC        │
      └─────────────────────┘
```

---

## QuicBaaS Architecture

QuicBaaS embeds a go-qrdb node. go-qrdb owns the listeners, the Raft consensus,
the state machines, the key-value storage and the vector index; this repository
adds its services, handlers and modules to that node.

### Core Architecture

```
+-------------------------------------------------------------------------+
|                          Client Layer                                    |
|     gRPC Client | REST Client | QUIC Client | MCP Client | CLI          |
+--------------------------------------+--------------------------------------+
                                       |
+--------------------------------------+--------------------------------------+
|                       API Protocol Layer                                 |
|     gRPC Server | REST Server | QUIC Server | MCP Server | CLI          |
+--------------------------------------+--------------------------------------+
                                       |
+--------------------------------------+--------------------------------------+
|                        Service Facade Layer                              |
|   KVService | VectorService | TransactionService | ClusterService       |
+--------------------------------------+--------------------------------------+
                                       |
+--------------------------------------+--------------------------------------+
|                      Business Logic Layer                                |
|                                                                          |
|  +-------------------+  +--------------------+  +--------------------+   |
|  |   Router          |  |  Multi-Raft        |  |  State Machines    |   |
|  |  - Sharding       |->|  - Shard 1         |->|  - KV FSM          |   |
|  |  - Load Balance   |  |  - Shard 2         |  |  - Vector FSM      |   |
|  |  - Consistency    |  |  - Shard N         |  |  - TS FSM          |   |
|  +-------------------+  +--------------------+  +--------------------+   |
|                                                        |                 |
|                                                        v                 |
|  +-------------------------------------------------------------------+   |
|  |              Raft Consensus (QuicRaft)                          |   |
|  |  - Leader Election  - Log Replication  - Snapshots                |   |
|  +-------------------------------------------------------------------+   |
+--------------------------------------+--------------------------------------+
                                       |
+--------------------------------------+--------------------------------------+
|                         Storage Layer                                    |
|                                                                          |
|  +------------------+  +------------------+  +------------------+         |
|  |   PebbleDB       |  |  HNSW Index      |  |  Index Manager   |         |
|  |  - LSM-tree      |  |  - Vector ANN    |  |  - Secondary     |         |
|  |  - WAL           |  |  - Namespaces    |  |  - Metadata      |         |
|  |  - Snapshots     |  |  - Persistence   |  |  - Time-series   |         |
|  +------------------+  +------------------+  +------------------+         |
+--------------------------------------------------------------------------+
```

### Core Components

- **API layer** (`pkg/api`): the gRPC, REST and MCP handlers. See [api.md](api.md).
- **Service facade** (`pkg/service`): the interface every handler calls.
- **Consensus**: go-qrdb, multi-group Raft on QuicRaft. Keys map to shards, and
  each shard is a Raft group that stays available while a majority of its
  replicas is up.
- **Storage**: go-qrdb, on PebbleDB (an LSM-tree with a write-ahead log).
- **Vector index**: go-qrdb, HNSW approximate nearest-neighbour search by
  namespace.
- **Security**: TLS 1.3 on every listener, bearer-token and mTLS
  authentication, KMS and audit logging. See
  [Security](../security-hardening/user.md).

### Technology Stack

| Component | Technology | Purpose |
|-----------|-----------|---------|
| Consensus | [QuicRaft](https://github.com/jeremyhahn/go-quicraft) | Multi-group Raft |
| Storage | [PebbleDB](https://github.com/cockroachdb/pebble) | LSM-tree database |
| RPC | [gRPC](https://grpc.io/) | High-performance RPC |
| CLI | [Cobra](https://github.com/spf13/cobra) | Command framework |
| Config | [Viper](https://github.com/spf13/viper) | Configuration |
| Logging | [log/slog](https://pkg.go.dev/log/slog) | Structured logging (stdlib) |
| Metrics | [Prometheus](https://prometheus.io/) | Monitoring |

### Documentation Index

- [API reference](api.md)
- [Vector database](../vector/user.md)
- [Security](../security-hardening/user.md)
- [Multi-Tenant Service Isolation](../multi-tenancy/engineering.md)

### References

- [Raft Consensus Paper](https://raft.github.io/raft.pdf) - Consensus algorithm
- [LSM-tree Paper](https://www.cs.umb.edu/~poneil/lsmtree.pdf) - Storage structure
- [HNSW Paper](https://arxiv.org/abs/1603.09320) - Vector indexing
- [QuicRaft Documentation](https://github.com/jeremyhahn/go-quicraft)
- [PebbleDB Documentation](https://github.com/cockroachdb/pebble)

## Browser transports (TypeScript SDK)

A browser cannot speak native gRPC or raw QUIC. The TypeScript SDK has a class
for each, and neither is built:

- **gRPC-Web.** `sdk/typescript/src/grpc_web.ts` refuses every verb with
  `GrpcWebNotImplementedError`, and the server does not serve gRPC-Web. The
  decided design (c2) puts the server side in go-qrdb's unified REST server,
  behind the same interceptor chain as native gRPC, with
  `@connectrpc/connect-web` as the client. The options not chosen are (a) a
  translating handler in front of a grpc-go server, (b) connect-go handlers and
  (c1) an external proxy. Still open: the TypeScript generator and its
  toolchain, and the browser's credential.
- **QUIC.** `sdk/typescript/src/quic.ts` refuses every verb with
  `QuicNotImplementedError`, a `TransportNotSupportedError`. The decided design
  is WebTransport over HTTP/3; the server does not accept WebTransport sessions
  yet.
