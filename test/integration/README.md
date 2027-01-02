# Integration Tests

End-to-end integration tests for QuicBaaS. Many run against a 3-node cluster in
Docker; others start their own server or daemon.

## Test Categories

| Directory | Description |
|-----------|-------------|
| `agent/` | Agent orchestration (needs Ollama) |
| `agents/` | Orchestration with real agents (needs Docker and provider credentials) |
| `api/` | gRPC and REST API (`api/grpc/`, `api/rest/`) |
| `auth/` | Authorization seam used by every protocol |
| `authzfake/` | Shared test double for the authorization suites, no tests |
| `backup/` | Backup and restore |
| `batch/` | Batch processing |
| `cache/` | Cache, with the Redis L2 cache |
| `certfixture/` | Issues the TLS and PIV material of the suite |
| `cli/` | CLI binary, on every transport |
| `cluster/` | Raft cluster operation, failure and membership |
| `containerruntime/` | In-process container runtime |
| `containers/` | Agent container images, no tests |
| `dataplane/` | The principal the suites use to read and write entities |
| `docker/` | SoftHSM and swtpm images, no tests |
| `durability/` | Entities survive a daemon restart |
| `embedded/` | Embedded, in-process server |
| `fleet_enrollment/` | Fleet node enrollment and dispatch |
| `fleet_runtime/` | Fleet node daemon |
| `helpers/` | Shared test utilities |
| `iac-contract/` | Read-back of every kind an infrastructure-as-code provider manages |
| `iam/` | Identity and access management |
| `init/` | `quicbaasd init`, start and verify, see [its README](init/README.md) |
| `kms/` | Key management, see [its README](kms/README.md) |
| `kubernetes_build_tag/` | The default build links no Kubernetes client |
| `lifecycle/` | Server start and shutdown release their resources |
| `login/` | Unified login ceremony |
| `mcp/` | Model Context Protocol |
| `messaging/` | Messaging |
| `multiprotocol/` | CLI against one daemon that the package starts, OCI registry |
| `node-package/` | First start of the node package |
| `observability/` | Metrics and tracing |
| `openapi-generated/` | The OpenAPI document each node serves |
| `orchestration/` | Orchestrator, end to end (needs Ollama) |
| `orchestration_gpu/` | Orchestration on a GPU |
| `orchestrator/` | Orchestration in an embedded server |
| `parameter_store/` | Parameter store |
| `placement/` | Workload placement and scheduler jobs |
| `plugin_ingress/` | Host listener for plugins |
| `plugin_namespace/` | Guards for reserved plugin names |
| `project/` | Project service |
| `raft/` | Raft consensus |
| `rag/` | RAG (needs Ollama) |
| `routing/` | Request routing |
| `scheduler/` | Job scheduler |
| `seal/` | Barrier seals in the cloud and in hardware, see [its README](seal/README.md) |
| `secrets/` | Secrets, see [the multi-protocol page](secrets/MULTIPROTOCOL_TESTS.md) |
| `secrets-resolver/` | Secret resolution |
| `server/` | Server lifecycle |
| `services/` | Service plane |
| `session_attach/` | Session events over SSE |
| `signalbridge/` | Signal Bridge, see [its README](signalbridge/README.md) |
| `standalone/` | Standalone server on one node |
| `state-backend/` | OpenTofu HTTP state backend |
| `storage/` | Object storage (`storage/object/`) |
| `tenantbarrier/` | Per-tenant barrier, on a node with the seal enabled |
| `timeseries/` | Time series |
| `transactions/` | Transactions |
| `transport/` | Embedded transport dispatches every SDK method |
| `vector/` | Vector search |
| `workerimage/` | Worker image |

## Running Tests

### Run All Integration Tests

```bash
make integration-test
```

### Run Specific Package Tests

```bash
# Pattern: make integration-test-<package>
make integration-test-kms
make integration-test-secrets
make integration-test-scheduler
make integration-test-cache
make integration-test-vector
make integration-test-rag
make integration-test-timeseries
make integration-test-backup
```

### Run with go test (inside Docker)

These commands need the endpoints and certificates of the test-runner container.

```bash
# All tests, with the build tags of the image
go test -v -tags "integration $TEST_BUILD_TAGS" ./test/integration/...

# Specific package
go test -v -tags 'integration quic' ./test/integration/kms/...

# Specific test
go test -v -tags 'integration quic' -run TestKMSKeyGeneration ./test/integration/kms/...

# Specific protocol
go test -v -tags integration -run TestSecretsMultiProtocol/REST ./test/integration/secrets/
go test -v -tags integration -run TestSecretsMultiProtocol/gRPC ./test/integration/secrets/
```

### SDK Integration Tests

```bash
# Go SDK
make integration-test-sdk-go
make integration-test-sdk-go-scheduler

# JavaScript SDK
make integration-test-sdk-js
make integration-test-sdk-js-scheduler
```

## Docker Setup

Tests run in Docker containers using `docker-compose.integration.yml`.

### Start Cluster Manually

`make integration-images` builds the images. Set `QUICBAAS_INTEGRATION_IMAGE` to
the node image and `IT_TEST_IMAGE` to the test-runner image, which also issues
the certificates. The nodes start sealed: secrets work after an unseal.

```bash
cd test/integration
docker compose -f docker-compose.integration.yml up -d test-node1 test-node2 test-node3
```

### View Logs

```bash
docker compose -f docker-compose.integration.yml logs -f test-node1
```

### Cleanup

```bash
docker compose -f docker-compose.integration.yml down -v
```

### Monitor the Standalone Stack

`docker-compose.standalone.yml` runs one node with Prometheus and Grafana. The
node serves its metrics to an authenticated caller only, so Prometheus needs an
OAuth client. Run these commands from the repository root once per new stack.
Set `QUICBAAS_DEV_IMAGE` to an image built from `test/integration/Dockerfile.dev`.

Start the node, wait until it is healthy, and log in as its first administrator:

```bash
export COMPOSE_FILE=test/integration/docker-compose.standalone.yml
docker compose up -d --wait quicbaas-standalone
docker compose exec -T quicbaas-standalone quicbaas auth login --method mtls --transport rest --address localhost:8080 --data-dir /data --client-cert /data/admin/admin.crt --tls-cert /data/admin/admin.crt --tls-key /data/admin/admin.key
```

Create the client. The node shows the secret once; the commands keep it and the
CA chain in a volume that only Prometheus mounts, never in the repository:

```bash
client=$(docker compose exec -T quicbaas-standalone quicbaas oauth2 client create --tenant system --name prometheus --grant-type client_credentials --transport rest --address localhost:8080 --data-dir /data --output json)
jq -j .client_secret <<<"$client" | docker compose run --rm --no-deps -T -u root --entrypoint sh prometheus -c 'umask 077; cat > /etc/prometheus/quicbaas/client-secret; chown nobody /etc/prometheus/quicbaas/client-secret'
docker compose exec -T quicbaas-standalone cat /data/certs/ca-chain.crt | docker compose run --rm --no-deps -T -u root --entrypoint sh prometheus -c 'cat > /etc/prometheus/quicbaas/ca-chain.crt'
```

Set the client id, which is not a secret, and start the rest of the stack. Do not commit the id:

```bash
sed -i "s/<client-id>/$(jq -r .client_id <<<"$client")/" deployments/prometheus/prometheus-standalone.yml
docker compose up -d --force-recreate prometheus grafana
```

`up{job="quicbaas"}` is then 1 in Prometheus; `docker compose port prometheus 9090`
prints its address.

### Cluster Architecture

- **test-node1**, **test-node2**, **test-node3**: the cluster
- **test-selfreg**: a separate daemon with self-service registration enabled and no unseal
- **test-node4**, **test-node5**: extra nodes behind a compose profile, for membership tests
- **certs-init**: issues the TLS and PIV certificates of the run
- **floci**, **fake-gcs-server**, **azurite**, **minio**: storage and cloud emulators
- **ollama**, **ollama-setup**: models for the embedding and RAG tests

Inside the network a cluster node listens on 8080 (REST over TLS, and HTTP/3 on
UDP), 50051 (gRPC), 4433/udp and 8888 (MCP). Docker picks the host ports: read
one with `docker compose -f docker-compose.integration.yml port test-node1 8080`.

## Environment Variables

Set by `docker-compose.integration.yml` for the test runner, among others:

```bash
# REST endpoints
QUICBAAS_NODE1_URL=https://test-node1:8080
QUICBAAS_NODE2_URL=https://test-node2:8080
QUICBAAS_NODE3_URL=https://test-node3:8080

# gRPC endpoints
QUICBAAS_NODE1_GRPC=test-node1:50051
QUICBAAS_NODE2_GRPC=test-node2:50051
QUICBAAS_NODE3_GRPC=test-node3:50051

# QUIC endpoints (HTTP/3 on the REST port, UDP)
QUICBAAS_NODE1_QUIC=test-node1:8080
QUICBAAS_NODE2_QUIC=test-node2:8080
QUICBAAS_NODE3_QUIC=test-node3:8080

# MCP endpoints
QUICBAAS_NODE1_MCP=https://test-node1:8888/mcp
QUICBAAS_MCP_ENDPOINT=https://test-node1:8888/mcp

# Unix socket endpoints
QUICBAAS_NODE1_UNIX=/var/run/quicbaas/node1.sock

# Test configuration
QUICBAAS_TEST_MODE=integration
QUICBAAS_HEALTH_TIMEOUT=180
QUICBAAS_TEST_TIMEOUT=30m

# Embedding service
OLLAMA_URL=http://ollama:11434
```

## Multi-Protocol Test Pattern

QuicBaaS has 6 protocols:
- **Embedded** - Direct in-process SDK access
- **REST** - HTTP/JSON API
- **gRPC** - Protocol Buffers over HTTP/2
- **QUIC** - HTTP/3 over QUIC
- **Unix Socket** - gRPC over Unix domain sockets
- **MCP** - Model Context Protocol (JSON-RPC 2.0 tool interface)

### Protocols per Directory

The `multiprotocol_test.go` files run these protocols. The CLI tests in `cli/`
also run commands over QUIC and MCP.

| Directory | REST | gRPC | Unix | QUIC |
|-----------|------|------|------|------|
| auth, iam | yes | yes | yes | yes |
| backup, batch, cache, cluster, kms, messaging, parameter_store, scheduler, secrets, secrets-resolver, timeseries, transactions, vector | yes | yes | yes | no |
| orchestration | yes | yes | no | no |

`cluster/multiprotocol_test.go` compiles only with the build tags `rest`, `grpc`
and `quic`. `make integration-test` does not set `grpc`, so it leaves that file
out.

All but `orchestration` add **Embedded** only when `helpers.IsEmbeddedAvailable()`
is true: `QUICBAAS_EMBEDDED_ENABLED` is `true` and the package registered a
service. No compose file here sets that variable, so Embedded does not run.
The packages `embedded/` and `standalone/` test in-process servers.

### Protocol Interface Pattern

Some multiprotocol tests define an interface abstracting protocol differences:

```go
type featureProtocol interface {
    Setup(t *testing.T, ctx context.Context) error
    Teardown(t *testing.T) error
    // Feature-specific methods
    DoOperation(ctx context.Context, req *Request) (*Response, error)
    Name() string
}
```

### Test Execution Pattern

```go
func TestFeatureMultiProtocol(t *testing.T) {
    ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
    defer cancel()

    protocols := getAllProtocols()

    for _, protocol := range protocols {
        t.Run(protocol.Name(), func(t *testing.T) {
            err := protocol.Setup(t, ctx)
            require.NoError(t, err)
            defer protocol.Teardown(t)

            // Run tests against this protocol
            t.Run("Operation", func(t *testing.T) {
                result, err := protocol.DoOperation(ctx, req)
                require.NoError(t, err)
                // assertions...
            })
        })
    }
}
```

## Adding New Tests

### 1. Create Test Directory

```bash
mkdir test/integration/myfeature
```

### 2. Create main_test.go

```go
//go:build integration

package myfeature

import (
    "os"
    "testing"
)

func TestMain(m *testing.M) {
    // Setup (if needed)
    code := m.Run()
    // Teardown (if needed)
    os.Exit(code)
}
```

### 3. Create Feature Tests

```go
//go:build integration

package myfeature

import (
    "context"
    "testing"
    "time"

    "github.com/stretchr/testify/require"
    "github.com/jeremyhahn/go-quicbaas/test/integration/helpers"
)

func TestMyFeature(t *testing.T) {
    ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
    defer cancel()

    endpoints := helpers.GetClusterEndpoints()
    // Test implementation...
}
```

### 4. Create Multi-Protocol Tests (if applicable)

```go
//go:build integration && quic

package myfeature

import (
    "context"
    "testing"
)

// Define protocol interface
type myProtocol interface {
    Setup(t *testing.T, ctx context.Context) error
    Teardown(t *testing.T) error
    MyOperation(ctx context.Context) error
    Name() string
}

// Implement for each protocol
type restProtocol struct { /* ... */ }
type grpcProtocol struct { /* ... */ }
type quicProtocol struct { /* ... */ }
type unixSocketProtocol struct { /* ... */ }
type mcpProtocol struct { /* ... */ }

func getAllProtocols() []myProtocol {
    return []myProtocol{
        &restProtocol{},
        &grpcProtocol{},
        &quicProtocol{},
        &unixSocketProtocol{},
        &mcpProtocol{},
    }
}

```

### 5. Add Makefile Target (automatic)

The Makefile automatically discovers packages via pattern matching:

```makefile
# Pattern: make integration-test-<package>
# Automatically runs: ./test/integration/<package>/...
```

## Test Conventions

The integration tests follow these rules:

1. **CLI packages**: Test E2E using the CLI binary across all protocols
2. **Non-CLI packages**: Test service layer API with positive, negative, and edge cases
3. **All tests**: Must include success and error handling tests
4. **Coverage**: Target 90%+ code coverage
5. **No mocks**: Use real services in Docker containers

## Helper Utilities

Located in `test/integration/helpers/`:

| File | Purpose |
|------|---------|
| `endpoints.go` | Environment variable helpers for endpoints |
| `cluster_builder.go` | Cluster setup utilities |
| `data_generator.go` | Test data generation |
| `docker.go` | Docker container management |
| `verification.go` | Response verification helpers |
| `test_helpers.go` | Common test utilities |

### Endpoint Helpers

```go
import "github.com/jeremyhahn/go-quicbaas/test/integration/helpers"

// Get endpoints
grpcEndpoints := helpers.GetClusterEndpoints()   // gRPC
restEndpoints := helpers.GetRESTEndpoints()      // REST
quicEndpoints := helpers.GetQUICEndpoints()      // QUIC
mcpEndpoints := helpers.GetMCPEndpoints()        // MCP
unixEndpoints := helpers.GetUnixSocketEndpoints() // Unix sockets
```

## Troubleshooting

### Connection Refused

1. Verify containers are running: `docker compose ps`
2. Check container logs: `docker compose logs test-node1`
3. Verify health checks passed before running tests

### Tests Skipped

- **Embedded**: Not run unless a service is registered, see [Protocols per Directory](#protocols-per-directory)
- **Ollama**: `make integration-test` leaves out the tests that need Ollama. Set `OLLAMA_CPU=1` or `GPU_HOST=<host>` to include them. A local NVIDIA GPU includes them too

### Timeouts

1. Increase context timeout in test
2. Check cluster health: `docker compose -f docker-compose.integration.yml exec test-node1 curl -ksf https://localhost:8080/api/v1/health/ready`
3. Verify no resource exhaustion

### Cluster Not Ready

Wait for health checks. The script runs inside the test-runner container:
```bash
./test/integration/health_check.sh
```
