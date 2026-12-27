# KMS integration tests

These tests run the KMS operations against a running cluster over gRPC, REST,
the Unix socket and the CLI.

## Files

Every Go file in this directory has the build constraint `integration && quic`.

| File | Content |
|---|---|
| `main_test.go` | `TestMain`, availability, health and key lifecycle |
| `helpers.go` | Endpoints, the REST client, test data and cleanup |
| `helpers_safety.go` | REST client methods for export, unwrap and key safety |
| `auth.go` | The principals and bearers the clients use |
| `multiprotocol_test.go` | `TestKMSMultiProtocol` |
| `kms_integration_test.go` | Keys, encryption, data keys, import, metadata, errors, concurrency and cluster consistency |
| `grpc_test.go` | Key and encryption operations over gRPC |
| `rest_test.go` | Key and encryption operations over REST |
| `multibackend_test.go` | Backend status, routing and capabilities |
| `safety_integration_test.go` | Export, unwrap and key safety over gRPC and REST |
| `cli_test.go` | The `quicbaas kms` commands |
| `cli_session_test.go` | Failures of the CLI test setup itself |

## What the multi-protocol test covers

`TestKMSMultiProtocol` runs the same checks on each transport: generate, get,
list, rotate, delete, encrypt and decrypt, versions, status, concurrent use,
errors, the symmetric algorithms and rotation per algorithm.

| Transport | Client |
|---|---|
| REST | HTTPS requests |
| gRPC | The gRPC client of `pkg/api/grpc`, over TLS |
| Unix socket | The same gRPC client over the socket of node 1 |

With `QUICBAAS_EMBEDDED_ENABLED` set to `true` and the in-process server of
`TestMain` up, an Embedded subtest is added. Its client has no implementation:
the setup returns an error and the subtest fails. `make integration-test-kms`
does not set the variable.

The suite has no MCP test.

## Running the tests

`make integration-test-kms` starts the cluster in Docker and runs the suite.

To run a part of it against a cluster that is already up, set the variables
below and use `go test`:

```bash
go test -v -tags 'integration quic' -run TestKMSMultiProtocol ./test/integration/kms/
go test -v -tags 'integration quic' -run TestGRPC ./test/integration/kms/
go test -v -tags 'integration quic' -run TestREST ./test/integration/kms/
go test -v -tags 'integration quic' -run TestCLIKMS ./test/integration/kms/
```

## Environment variables

| Variable | Default |
|---|---|
| `QUICBAAS_NODE1_GRPC`, then `QUICBAAS_NODE1` | `localhost:50051` |
| `QUICBAAS_NODE2_GRPC`, then `QUICBAAS_NODE2` | `localhost:50052` |
| `QUICBAAS_NODE3_GRPC`, then `QUICBAAS_NODE3` | `localhost:50053` |
| `QUICBAAS_NODE1_URL` | `https://test-node1:8080` |
| `QUICBAAS_NODE2_URL` | `https://test-node2:8080` |
| `QUICBAAS_NODE3_URL` | `https://test-node3:8080` |
| `QUICBAAS_NODE1_UNIX` | `/var/run/quicbaas/node1.sock` |
| `QUICBAAS_BINARY` | None: the CLI tests look in fixed places, then in `PATH`. A value that is not an executable file fails them |

## Adding an operation

1. Add the operation to the `kmsProtocol` interface.
2. Implement it in each protocol client.
3. Add a test function and call it from `testKMSProtocol`.

## Related pages

- [KMS](../../../docs/kms/)
- [Multiprotocol API](../../../docs/multiprotocol-api/)
