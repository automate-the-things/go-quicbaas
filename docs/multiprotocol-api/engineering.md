# Multiprotocol API — Engineering

> **Status: NORMATIVE** · Last verified: 2026-12-27
> Implementation contract: exported surface, invariants, errors, configuration, tests. Feature folder: `docs/multiprotocol-api/`.

The service facade (`service.QuicBaaS`, `pkg/service`) is the one Go interface the API transports call. It keeps the business logic out of the transports.

## Architecture

QuicBaaS delegates the core database primitives (KV, batch, transaction, query, time series, vector) to [go-qrdb](https://github.com/jeremyhahn/go-qrdb) through the qrdb SDK client. QuicBaaS adds the higher-level concerns: multi-tenancy, IAM, KMS, secrets, backup, cache, object storage, and application-specific services.

```
┌─────────────────────────────────────────────────────────┐
│                     API Transports                      │
│  gRPC │ REST (HTTP/1.1, HTTP/2, HTTP/3) │ MCP │ Unix    │
│  authentication, authorization, transport metrics       │
└────────────────────┬────────────────────────────────────┘
                     │
┌────────────────────▼────────────────────────────────────┐
│               service.QuicBaaS (facade)                 │
│  validation, tenant key prefixes, typed errors,         │
│  service metrics                                        │
└────────────────────┬────────────────────────────────────┘
                     │
┌────────────────────▼────────────────────────────────────┐
│                   qrdb SDK client                       │
└────────────────────┬────────────────────────────────────┘
                     │
┌────────────────────▼────────────────────────────────────┐
│              go-qrdb (Raft, storage engines)            │
└─────────────────────────────────────────────────────────┘
```

The CLI is a client of these transports. QUIC has no listener of its own; see [architecture.md](architecture.md#quic-sdk-client-only).

### qrdb SDK Delegation

The facade gets its client from the provider that `WithQRDBClient` injects:

```go
client, err := svc.qrdbForShard(shardID)
if err != nil { return err }

err = client.KV().Put(ctx, string(key), value)
```

The server injects `ShardedClient` (`pkg/server/sharded_client.go`). It holds the node's one SDK client and returns it for every shard ID; go-qrdb routes a key to its shard. A shard ID of 0 is read as 1.

The KV, batch, transaction and query services build their keys with the keyspace resolver, from the tenant in the context, the entity type and the ID.

## Service Interface

`QuicBaaS` (`pkg/service/service.go`) embeds twelve sub-service interfaces:

| Interface | Methods |
|-----------|---------|
| `KVService` | `Put`, `Get`, `Delete`, `List`, `Watch`, `ListEntityTypes` |
| `BatchService` | `BatchPut`, `BatchGet`, `BatchDelete`, `BatchExecute` |
| `TransactionService` | `Transaction` |
| `QueryService` | `Query`, `ScanIndex` |
| `BackupService` | `CreateBackup`, `ListBackups`, `RestoreBackup`, `DeleteBackup`, `VerifyBackup` |
| `AuthService` | `Login`, `Logout`, `RefreshToken`, `ValidateToken`, `IntrospectToken` |
| `RBACService` | `CreateAuthRole`, `DeleteAuthRole`, `ListAuthRoles`, `AssignRole`, `RevokeRole` |
| `CacheService` | `GetCacheStats`, `ClearCache`, `GetCacheConfig`, `UpdateCacheConfig` |
| `HealthService` | `Health`, `Liveness`, `Readiness` |
| `TimeSeriesService` | `Aggregate`, `TimeSeriesQuery`, `WritePoint`, `WriteBatch`, `TSQuery`, `DeleteSeries`, `GetRetentionPolicy`, `SetRetentionPolicy`, `ListMetrics` |
| `OperationsService` | `MigrateData`, `GetMigrationProgress`, `ReplaceNode`, `UpgradeNode`, `GetUpgradeStatus` |

There is no cluster service. Membership and rebalancing are go-qrdb's, reached through the Go SDK's `ClusterMgmt().QRDBCluster()`; see [cluster/api.md](../cluster/api.md). `ReplaceNode` is refused as not implemented.

Every other service has an accessor method, for example `Vector()`, `KMSManager()`, `Secrets()`, `Crypto()`, `Certificate()`, `Scheduler()`, `ObjectStorageService()`, `ParameterStoreService()`, `Agent()` and `SDLC()`. Many accessors return `nil` when the service is not configured, so a caller checks the result before it uses it.

## Cross-Cutting Concerns

### Authentication and Authorization

The transports authenticate and authorize a request before they call the facade. On gRPC this is the interceptor chain of `startGRPCServer` (`pkg/server/lifecycle.go`) with `UnaryAuthorizationInterceptor` and `StreamAuthorizationInterceptor` (`pkg/api/grpc/authz_interceptor.go`). [Authentication & Authorization](architecture.md#authentication--authorization) describes the credentials each transport accepts.

### Metrics Collection

The KV, batch, transaction, query and time-series read methods record these metrics when `ServiceConfig.EnableMetrics` is set:

| Metric | Type | Labels |
|--------|------|--------|
| `quicbaas_service_requests_total` | counter | `operation`, `status` |
| `quicbaas_service_request_duration_seconds` | histogram | `operation` |
| `quicbaas_service_active_requests` | gauge | none |
| `quicbaas_service_consistency_level_total` | counter | `level` |
| `quicbaas_service_errors_total` | counter | `error_type` |

Other services register metrics under names of their own. The transports have separate metrics; see [Metrics & Monitoring](architecture.md#metrics--monitoring).

### Error Translation

The facade returns `errors.QBError` (`pkg/errors`), an alias of go-qrdb's error type with a code, the operation and the wrapped error. Each transport maps the code:

- **gRPC** - `errorCodeToGRPCCode` in `pkg/api/grpc/errors.go`; a code without an entry becomes `Internal`
- **REST** - `ToHTTPStatus` in `pkg/service/errors.go`, written by `RespondError` in `pkg/api/rest/response.go`

[Error Handling](api.md#error-handling) has the table of codes.

## Implementation

`quicBaaS` in `pkg/service/quicbaas.go` implements the interface. It is not exported and holds one struct per sub-service (`kvService`, `batchService` and so on).

### Service Builder Pattern

`NewServiceBuilder` returns the `ServiceBuilder` interface. The server uses it in `pkg/server/lifecycle.go`:

```go
svc, err := service.NewServiceBuilder().
    WithConfig(cfg).
    WithLogger(log).
    WithRaftNode(raftNode).
    WithQRDBClient(shardedClient).
    Build()
```

Many `With*` methods take an `interface{}`. `Build` checks the types and returns an error for a value of the wrong type. It also returns an error when there is neither a Raft node nor a qrdb client provider.

### Streaming with Channels

`List`, `Watch`, `Query`, `ScanIndex` and `TimeSeriesQuery` send their results on a channel that the caller passes in, and close the channel when they return (`Watch` closes it when the watch ends). The transport reads the channel and writes each item to its own stream.

## Design Decisions

| Decision | Rationale |
|----------|-----------|
| Interface composition | Type safety, testability, extensibility |
| Context-based metadata | Standard Go pattern, works with tracing |
| Channel-based streaming | Backpressure, memory efficiency, cancellation |
| Builder pattern | Flexible configuration, validation |
| Separate sub-services | Separation of concerns, maintainability |
| Auth middleware | Consistent enforcement across all operations |
| Service-level metrics | Unified observability across all transports |
| Error translation layer | Consistent error handling and status codes |

## Testing Strategy

- **Unit tests** are next to the code in `pkg/service`. They build the facade with fake backends.
- **Transport tests** use a mock of the whole facade: `NewMockQuicBaaS` in `pkg/testutil/mocks.go` or in `pkg/service/mocks/mock_quicbaas.go`.
- **Integration tests** are in `test/integration` and carry the `integration` tag. `make integration-test` runs them in Docker. The CLI tests run each command on every transport that supports it.
- **Benchmarks** run with `make benchmark`; more are in `test/benchmark` and `test/performance`.

## References

### Implementation
- **Service Interface** - `pkg/service/service.go`
- **Service Facade** - `pkg/service/quicbaas.go`
- **Vector Service** - `pkg/service/vector.go`
- **qrdb Client Provider** - `pkg/server/sharded_client.go`

### API Integration
- **gRPC Server** - `pkg/api/grpc/server.go`
- **REST Server** - `pkg/api/rest/server.go`
- **QUIC client transport** - `sdk/go/transport/quic/transport.go` (no server; see [architecture.md](architecture.md#quic-sdk-client-only))
- **MCP Server** - `pkg/api/mcp/server.go`

---

## Binary Protocol

QuicBaaS has no binary write protocol of its own on the wire. Every transport carries its normal request (protobuf on gRPC, JSON on REST), the facade passes the operation to the qrdb SDK client, and go-qrdb encodes the Raft command.

`pkg/api/rest/encoding.go` holds three encoders, `encodePutBinary`, `encodeDeleteBinary` and `encodeBatchBinary`. No request handler calls them. Their format, with big-endian lengths, is:

| Operation | Format |
|-----------|--------|
| PUT | `[0x01][keyLen:2][key][valueLen:4][value]` |
| DELETE | `[0x02][keyLen:2][key]` |
| BATCH | `[0x03][op1][op2]...[opN]` |

There is no protocol negotiation: the gRPC server ignores the `x-quicbaas-protocol` metadata key. [Encoding](architecture.md#encoding) describes what each transport sends.

---

## Build Tags Reference

QuicBaaS uses Go build tags to choose the features of a binary. The Makefile sets them from its `WITH_*` variables. `make -s print-BUILD_TAGS` prints the resulting list. "ON" and "OFF" below are the Makefile defaults; a plain `go build` sets no tag.

### Quick Reference

| Tag | Default | Description |
|-----|---------|-------------|
| `raft` | ON | Distributed consensus and clustering |
| `timeseries` | ON | Time series metrics storage (paired with qrdb's `qrdb_ts` engine tag) |
| `vector` | ON | Vector database (HNSW indexing; paired with qrdb's `qrdb_vector` engine tag) |
| `rag` | ON | Retrieval Augmented Generation (requires vector; paired with `qrdb_vector`) |
| `rest` | ON | REST/HTTP API server |
| `quic` | ON | QUIC protocol support |
| `mcp` | ON | Model Context Protocol (AI agent tools) |
| `unix` | platform | Set by the Go toolchain on Unix systems, not by the Makefile; the Unix socket handlers in `pkg/api/unix` need it |
| `otel` | OFF | OpenTelemetry tracing |
| `l2_redis` | OFF | Redis L2 cache backend |
| `quicbaas_mqtt` | ON | MQTT 3.1.1 and 5.0 over WebSocket |
| `quicbaas_amqp` | ON | AMQP 0-9-1 over WebSocket |
| `quicbaas_stomp` | ON | STOMP 1.2 over WebSocket |
| `quicbaas_signal` | OFF | Signal bridge (`pkg/signal`, `quicbaas signalbridge`) and, in `quicbaasd`, the first responder's Signal channel (`signal_recipients`); the Makefile sets it only in the test tag list |
| `kubernetes` | OFF | CRI endpoint and Kubernetes adapters (`pkg/kubernetes`); `GO_BUILD_TAGS=kubernetes` adds it |
| `quicbaas_plugin_host` | OFF | Plugin host (`pkg/pluginhost`); the Makefile sets it only in the test tag list |
| `gpu` | OFF | Leaves out the stub that refuses GPU vector indexes; also gates the GPU agent tests |
| `desktop`, `webkit2_41` | client only | Desktop GUI in the client binary, on WebKitGTK 4.1; `make build-cli` always sets both (requires CGO) |
| `production` | client only | Leaves out the mock helpers of `pkg/secrets`; `make build-cli` always sets it |
| `qrdb_ts` | ON | go-qrdb's time series engine (paired with `timeseries`) |
| `qrdb_vector` | ON | go-qrdb's vector engine (paired with `vector` and `rag`) |
| `local` | always | Local filesystem storage backend |
| `hashicorpmetrics` | always | Uses `hashicorp/go-metrics` instead of `armon/go-metrics` |
| `gms_pure_go` | always | Pure-Go regular expressions in the embedded SQL engine; the daemon, built without CGO, does not compile without it |
| `containers_image_openpgp` | agent only | Agent container runtime: OpenPGP signature checks in Go instead of gpgme |
| `exclude_graphdriver_btrfs` | agent only | Agent container runtime: no btrfs graph driver |

FIPS 140-3 mode is not a build tag. `make build-fips` sets `GOFIPS140=latest`
and adds no tag to the Makefile's `BUILD_TAGS`.

#### KMS Backend Tags

| Tag | Default | Description |
|-----|---------|-------------|
| `awskms` | OFF | AWS KMS integration |
| `gcpkms` | OFF | GCP Cloud KMS integration |
| `azurekv` | OFF | Azure Key Vault integration |
| `vault` | OFF | HashiCorp Vault integration |
| `pkcs11` | OFF | PKCS#11 HSM support (requires CGO) |
| `quantum` | OFF | Set by `WITH_QUANTUM=1`; no Go file of the daemon build tests it, so it changes nothing |

#### Codec Tags

The codecs are in the go-codec dependency. In this repository only `codec_json` occurs in a build constraint.

| Tag | Default | Description |
|-----|---------|-------------|
| `codec_json` | ON | JSON codec support |
| `codec_yaml` | ON | YAML codec support |
| `codec_toml` | ON | TOML codec support |
| `codec_msgpack` | ON | MessagePack codec support |
| `codec_bson` | ON | BSON codec support |
| `codec_cbor` | ON | CBOR codec support |
| `codec_protobuf` | ON | Protobuf codec support |

#### Object Storage Tags

| Tag | Default | Description |
|-----|---------|-------------|
| `awss3` | OFF | AWS S3 object storage |
| `gcpstorage` | OFF | GCP Cloud Storage |
| `azureblob` | OFF | Azure Blob Storage |
| `minio` | OFF | MinIO object storage |
| `glacier` | OFF | AWS Glacier archive target (not a backup store) |
| `azurearchive` | OFF | Azure Archive target (not a backup store) |

#### Test Tags

| Tag | Description |
|-----|-------------|
| `integration` | Integration tests (run in Docker) |
| `benchmark` | Performance benchmark tests |
| `agents` | Agent orchestration end-to-end tests (with `integration`) |
| `canary` | Memory-scrubbing check of the password field (Linux) |
| `coverage` | `quicbaasd` writes its coverage profile to `GOCOVERDIR` |
| `deployment_proof` | Three-node deployment test (with `integration`) |
| `docker_host` | Tests of the Docker helpers; they need the Docker CLI |
| `fleet_runtime` | Fleet agent runtime tests (with `integration`) |
| `grpc` | Two cluster tests need it (with `integration`, `rest` and `quic`); it does not gate the gRPC server |
| `ollama` | Tests that use an Ollama server (with `integration`) |
| `openvino_live` | Tests against a live OpenVINO server |
| `scheduler_proof` | Leader-only scheduler tests on three nodes (with `integration`) |
| `swtpm` | TPM tests of `pkg/server` against an swtpm emulator |
| `tpm2` | TPM2 seal round trip against an swtpm emulator (with `integration`) |
| `tpm_simulator` | TPM tests with the in-process simulator (requires CGO) |

### IAM Is Always Compiled

QuicBaaS is the central identity broker for the stack. The IAM subsystem
(ABAC, multi-tenant identity, OIDC/OAuth2, federation, GDPR, audit) is always
compiled into every binary; there is no `iam` build tag and a no-IAM artifact
is not supported. The IAM CLI surface (`quicbaas iam tenant|user|group|role|
app|policy|mfa|webauthn|session|pep|audit|admin|gdpr|invite|provider|identity`) is always
available.

### Excluded Commands by Tag

#### Without `timeseries` tag (7 commands excluded)

- `quicbaas timeseries write` - Write single data point
- `quicbaas timeseries write-batch` - Write batch data points
- `quicbaas timeseries query` - Query time series data
- `quicbaas timeseries delete` - Delete time series data
- `quicbaas timeseries get-retention` - Get retention policy
- `quicbaas timeseries set-retention` - Set retention policy
- `quicbaas timeseries list-metrics` - List available metrics

### Build Examples

#### Using Makefile (Recommended)

```bash
# Default build: daemon, client and git signing helper
make build

# Build without specific features
make build WITH_TIMESERIES=0       # Exclude time series
make build WITH_VECTOR=0 WITH_RAG=0  # Exclude vector/RAG

# Pre-configured build profiles
make build-minimal   # Core + gRPC only
make build-embedded  # Same flags as build-minimal
make build-standard  # Cluster; no vector, RAG or MCP
make build-cluster   # All features, no cloud KMS
make build-enterprise  # All features + cloud KMS
make build-full      # build-enterprise + PKCS#11, quantum tag, Redis L2

# FIPS 140-3 compliant build
make build-fips
```

#### Using go build directly

The Makefile resolves the tag list, so take it from there:

```bash
# The daemon, with the default tags
CGO_ENABLED=0 go build -tags "$(make -s print-BUILD_TAGS)" ./cmd/quicbaasd

# The client without the desktop GUI
CGO_ENABLED=0 go build -tags "$(make -s print-BUILD_TAGS)" ./cmd/quicbaas

# Without time series, with cloud KMS backends
CGO_ENABLED=0 go build -tags "$(make -s print-BUILD_TAGS WITH_TIMESERIES=0 WITH_AWS_KMS=1 WITH_GCP_KMS=1 WITH_AZURE_KV=1)" ./cmd/quicbaasd

# With FIPS mode
CGO_ENABLED=0 GOFIPS140=latest go build -tags "$(make -s print-BUILD_TAGS)" ./cmd/quicbaasd
```

### Build Profiles Matrix

| Profile | raft | ts | vector | rag | rest | quic | mcp | Cloud KMS |
|---------|------|----|--------|-----|------|------|-----|-----------|
| `minimal` | - | - | - | - | - | - | - | - |
| `embedded` | - | - | - | - | - | - | - | - |
| `standard` | Y | Y | - | - | Y | Y | - | - |
| `cluster` | Y | Y | Y | Y | Y | Y | Y | - |
| `enterprise` | Y | Y | Y | Y | Y | Y | Y | Y |
| `full` | Y | Y | Y | Y | Y | Y | Y | Y + HSM |

Legend: Y = included, - = excluded, ts = timeseries. IAM, gRPC, the codecs and
the MQTT, AMQP and STOMP subprotocols are in every profile. The cloud umbrellas
of `enterprise` and `full` also turn on the provider's object storage tags, and
both profiles include Vault.

### Makefile Variables

Control features via environment or make arguments:

| Variable | Default | Description |
|----------|---------|-------------|
| `WITH_RAFT` | 1 | Include Raft clustering |
| `WITH_TIMESERIES` | 1 | Include time series |
| `WITH_VECTOR` | 1 | Include vector database |
| `WITH_RAG` | 1 | Include RAG (requires VECTOR) |
| `WITH_REST` | 1 | Include REST API |
| `WITH_QUIC` | 1 | Include QUIC protocol |
| `WITH_MCP` | 1 | Include MCP protocol |
| `WITH_MQTT` | 1 | Include MQTT over WebSocket |
| `WITH_AMQP` | 1 | Include AMQP over WebSocket |
| `WITH_STOMP` | 1 | Include STOMP over WebSocket |
| `WITH_L2_REDIS` | 0 | Include Redis L2 cache |
| `WITH_AWS` | unset | 1 = AWS KMS, S3 and Glacier on; 0 = all off |
| `WITH_GCP` | unset | 1 = GCP KMS and Storage on; 0 = all off |
| `WITH_AZURE` | unset | 1 = Azure Key Vault, Blob and Archive on; 0 = all off |
| `WITH_VAULT` | 0 | Include HashiCorp Vault |
| `WITH_PKCS11` | 0 | Include PKCS#11 (CGO) |
| `WITH_QUANTUM` | 0 | Set the `quantum` tag |
| `WITH_AWS_KMS`, `WITH_GCP_KMS`, `WITH_AZURE_KV` | 0 | One cloud KMS backend each |
| `WITH_AWS_S3`, `WITH_GCP_STORAGE`, `WITH_AZURE_BLOB`, `WITH_MINIO` | 0 | One object storage backend each |
| `WITH_GLACIER`, `WITH_AZURE_ARCHIVE` | 0 | One archive target each |
| `WITH_GUI` | 0 | Add `desktop webkit2_41` to the tags of every binary |
| `GO_BUILD_TAGS` | empty | Further tags, for example `kubernetes` |

`WITH_AWS`, `WITH_GCP` and `WITH_AZURE` override the variables of the single services.

#### Codec Variables

| Variable | Default | Description |
|----------|---------|-------------|
| `WITH_CODEC_JSON` | 1 | JSON codec |
| `WITH_CODEC_YAML` | 1 | YAML codec |
| `WITH_CODEC_TOML` | 1 | TOML codec |
| `WITH_CODEC_MSGPACK` | 1 | MessagePack codec |
| `WITH_CODEC_BSON` | 1 | BSON codec |
| `WITH_CODEC_CBOR` | 1 | CBOR codec |
| `WITH_CODEC_PROTOBUF` | 1 | Protobuf codec |

### File Organization

Build tags use conditional compilation with stub files:

```
cmd/quicbaas/
  timeseries.go           # //go:build timeseries
  timeseries_stub.go      # //go:build !timeseries
  tracing.go              # //go:build otel
  tracing_no_otel.go      # //go:build !otel
```

The time series stub keeps the `quicbaas timeseries` command; it prints that the
feature is not in this build. IAM has no stub: it is always compiled, so `quicbaas iam ...` is
always present.

### Dependencies

Some build tags have dependencies:

| Tag | Requires |
|-----|----------|
| `rag` | `vector` |
| `pkcs11` | CGO_ENABLED=1 |
| `desktop` | CGO_ENABLED=1, GTK 3 and WebKitGTK 4.1 |

The cloud KMS tags need no credentials to build; the backends need them at run
time. The Makefile checks one dependency and stops when it is not met:

```makefile
ifeq ($(WITH_RAG),1)
  ifneq ($(WITH_VECTOR),1)
    $(error WITH_RAG=1 requires WITH_VECTOR=1)
  endif
endif
```

### Testing with Build Tags

Run tests for specific features:

```bash
# Run IAM tests only (no special tag needed; IAM is always compiled)
go test ./pkg/iam/... ./cmd/quicbaas/... -run IAM

# Run timeseries tests
go test -tags=timeseries ./cmd/quicbaas/... -run TimeSeries

# Run integration tests (requires Docker)
make integration-test

# Run the benchmarks of ./pkg, ./cmd and ./internal
# (BENCHTIME sets the time per benchmark; the default is 100ms)
make benchmark
```

## Interop claims audit

Conformance and compatibility sentences on the HTTP/3, OIDC/OAuth2, gRPC and
MCP surfaces (go-quicbaas#203). A claim is either enforced by a test that
drives the server with an independent client, or its sentence was narrowed to
what is true. The OIDC/OAuth2 leg is `pkg/api/rest/oidc_interop_test.go`: it
serves the REST router on a loopback listener and drives it with
`golang.org/x/oauth2` and `lestrrat-go/jwx/v2`. The MCP leg is
`pkg/api/mcp/interop_official_client_test.go`: it serves the module tool
surface (`apimodule.RegisterMCP` on an mcp-go server built with go-qrdb's
options) over streamable HTTP on a loopback listener and drives it with the
official MCP Go SDK, `github.com/modelcontextprotocol/go-sdk`. It does not
cover stdio or go-qrdb's mTLS and authorization middleware. The gRPC leg is
`pkg/api/grpc/interop_connect_test.go`: it serves the gRPC facade behind the
interceptor chain `startGRPCServer` composes, authorization included, over TLS
on a loopback listener, and drives it with `connectrpc.com/connect` in gRPC
mode, which implements the wire protocol on `net/http` and shares no code with
grpc-go. The node's network listener is go-qrdb's unified server, which the leg
does not start. The HTTP/3 leg is `pkg/api/rest/http3_interop_test.go`: it
serves the REST router over quic-go's `http3.Server` (TLS 1.3, ALPN `h3`) on a
loopback listener and drives it with quic-go's `http3.Transport`. Like the gRPC
leg, it does not start go-qrdb's listener.

`make interop-test` runs the four legs on their own, and
`make interop-test-<leg>` runs one (`oidc`, `http3`, `grpc`, `mcp`). The leg
table is `scripts/interop-legs.sh`. Each leg runs its baseline test alone
first (OIDC discovery, HTTP/3 discovery, gRPC health, MCP initialize), and
then every test of the leg. A leg fails when a test fails, and also when its
pattern runs no passing test, so a renamed test cannot turn the leg into a
vacuous pass. Each failure prints an `INTEROP-FINDING <leg> <step>` line. A
failure is a finding, not a flake. `test/buildgates/interop_legs_test.go`
fails when one of the four surfaces has no leg, when a baseline does not
select exactly one test, or when a leg selects no operation beyond its
baseline.

| Claim | File | Enforced by / narrowed |
|---|---|---|
| Discovery document carries issuer, endpoints and S256 | `docs/oauth2-oidc/api.md` | `TestOIDCInterop_*` (shared discovery baseline) |
| Authorization endpoint redirects with code and state | `docs/oauth2-oidc/api.md` | `TestOIDCInterop_AuthorizeRedirectsWithCodeAndState` |
| PKCE is mandatory (S256) | `docs/oauth2-oidc/api.md`, `docs/oauth2-oidc/user.md` | `TestOIDCInterop_WrongPKCEVerifierIsRefused` |
| Code exchange returns a verifiable ID token (iss, aud, exp, signature, nonce) | `docs/oauth2-oidc/api.md` | `TestOIDCInterop_AuthorizationCodeWithPKCE` |
| ID token signature is bound to the served JWKS | `docs/oauth2-oidc/api.md` | `TestOIDCInterop_ForeignKeySignatureFailsVerification` |
| Client credentials grant (RFC 6749 §4.4) | `docs/go-sdk/api.md`, `docs/go-sdk/engineering.md` | `TestOIDCInterop_ClientCredentialsAndIntrospection` |
| Token introspection (RFC 7662) | `docs/oauth2-oidc/engineering.md`, `docs/go-sdk/api.md` | `TestOIDCInterop_ClientCredentialsAndIntrospection` |
| Browser authorization-code flow completes | `docs/oauth2-oidc/api.md`, `docs/oauth2-oidc/user.md` | Narrowed: `/oauth2/authorize` does not authenticate the user, so its codes fail exchange |
| "Full authorization server" | `README.md` | Narrowed to the grants that work |
| MCP authorization spec / OAuth 2.1 with PKCE | `docs/oauth2-oidc/api.md`, `docs/mcp-server/api.md` | Narrowed: token endpoint only until the authorize gap closes |
| RFC 8705, 9449, 8707, 7591, 9728 | `docs/oauth2-oidc/api.md` (RFC References) | Narrowed: no external client exercises them yet |
| An independent MCP client completes initialize, tools/list and tools/call over streamable HTTP | `README.md`, `docs/mcp-server/api.md` | `TestOfficialClient_Initialize`, `TestOfficialClient_ListTools`, `TestOfficialClient_CallTool`, `TestOfficialClient_CallUnknownTool` |
| MCP works with Claude, Codex, Gemini, Claude Desktop | `README.md`, `docs/mcp-server/api.md` | Narrowed: only mark3labs/mcp-go and the official MCP Go SDK have been run against the server, and stdio only with mark3labs/mcp-go |
| gRPC over TLS with `h2`, standard status codes | `docs/multiprotocol-api/architecture.md`, `docs/multiprotocol-api/api.md` | `TestGRPCInterop_BaselineHealth` (TLS 1.3, `h2`), `TestGRPCInterop_AuthenticatedGet`, `TestGRPCInterop_RefusedCallsCarryStandardStatus` and `TestGRPCInterop_WatchStreamRefusedWithoutToken` (Unauthenticated, PermissionDenied), `TestGRPCInterop_UnknownMethodIsUnimplemented`, `TestGRPCInterop_WatchStreamEndsWithOKTrailer` |
| REST over HTTP/3 (TLS 1.3, `h3`); clients without `h3` are refused | `docs/multiprotocol-api/architecture.md` | `TestHTTP3Interop_DiscoveryIsServedOverHTTP3`, `TestHTTP3Interop_ClientCredentialsAndIntrospection`, `TestHTTP3Interop_ALPNNegotiation` |
| QUIC transport served on `:10443`, with performance figures | `docs/multiprotocol-api/architecture.md` | Narrowed: HTTP/3 is go-qrdb's REST server on the REST port (quicbaas mounts its router there through `pkg/server/lifecycle_rest.go`), not a QUIC listener of its own on `:10443`; no figures have been measured |
