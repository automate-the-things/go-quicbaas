# Secrets integration tests

These tests run the secrets operations against a running cluster and check that
each transport gives the same result.

## Files

Every Go file in this directory has the build constraint `integration`.

| File | Content |
|---|---|
| `main_test.go` | `TestMain`: creates the KMS key `quicbaas-secrets-key` when it does not exist |
| `helpers.go` | REST endpoints, request helpers and cleanup |
| `multiprotocol_test.go` | `TestSecretsMultiProtocol` and `TestSecretsComprehensiveMultiProtocol` |
| `secrets_integration_test.go` | REST tests: CRUD, versions, rollback, rotation, metadata, errors |
| `isolation_test.go` | Tenant isolation, algorithms, key selection and access across transports |

## What the multi-protocol tests cover

`TestSecretsMultiProtocol` runs these operations on each transport: store, get,
list, delete, destroy, versions, rollback and rotate.

`TestSecretsComprehensiveMultiProtocol` runs store, get and list with their flag
combinations, then enable and disable, data persistence and tenant isolation.

| Transport | Client |
|---|---|
| REST | HTTPS requests with a tenant principal |
| gRPC | The gRPC client of `pkg/api/grpc`, over TLS |
| Unix socket | The same gRPC client over the socket of node 1, over TLS |
| Embedded | In-process, only when an embedded server is set up |

A transport that is not available fails the test. The embedded transport is the
exception: it is left out. The suite has no MCP test.

## Running the tests

`make integration-test-secrets` starts the cluster in Docker and runs the suite.

To run a part of it against a cluster that is already up, set the variables
below and use `go test`:

```bash
go test -v -tags integration -run TestSecretsMultiProtocol ./test/integration/secrets/
go test -v -tags integration -run TestSecretsMultiProtocol/REST ./test/integration/secrets/
```

## Environment variables

| Variable | Default |
|---|---|
| `QUICBAAS_NODE1_URL` | `https://test-node1:8080` |
| `QUICBAAS_NODE2_URL` | `https://test-node2:8080` |
| `QUICBAAS_NODE3_URL` | `https://test-node3:8080` |
| `QUICBAAS_NODE1_UNIX` | `/var/run/quicbaas/node1.sock` |

The gRPC addresses and the TLS trust come from the shared
[endpoint](../helpers/endpoints.go) and [HTTP client](../helpers/http_client.go)
helpers.

## Adding an operation

1. Add the operation to the `secretsProtocol` interface.
2. Implement it in each protocol client.
3. Add a test function and call it from `testSecretsProtocol`.

## Related pages

- [Secrets](../../../docs/secrets/)
- [Multiprotocol API](../../../docs/multiprotocol-api/)
- [gRPC secrets client](../../../pkg/api/grpc/client_secrets.go)
