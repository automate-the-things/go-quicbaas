# Parameter Store — Engineering

> **Status: NORMATIVE** · Last verified: 2026-12-23
> Implementation contract: rules, storage, metrics and tests.

## Code

| Part | Where |
|---|---|
| Service | `pkg/service/parameter_store.go`, `NewParameterStoreService` |
| Storage | `pkg/service/kv_parameter_manager.go` |
| REST | `pkg/api/rest/handlers_parameters.go` |
| gRPC | `pkg/api/grpc/server_parameters.go`, `api/proto/parameter_store.proto` |
| MCP | `pkg/api/mcp/parameters_tools.go` |
| Go SDK | `sdk/go/client/parameterstore` |
| TypeScript SDK | `sdk/typescript/src/parameters.ts` |

## Rules

| Input | Rule |
|---|---|
| Path on a write | Starts with `/`, does not end with `/`, contains no `//` |
| Path on a read | Not empty |
| Value | Not empty |
| Type | `string` when empty; any other text is accepted |
| Tags, path length, value size | No limit of their own |

- A write replaces the whole record, metadata included: `created_at` and
  `created_by` are set again on every write.
- `overwrite: false` reads and then writes. It is not a lock: two callers that
  write the same new path at the same moment can both succeed.
- A batch set stops at the first failure and keeps what it wrote. It reports
  every parameter as created, takes one `kms_key_id` for the whole batch and
  always overwrites.
- `audit_enabled` and `kms_key_id` are stored and returned.

## Errors

| Case | Code |
|---|---|
| Path or value breaks a rule | `ErrInvalidInput` |
| Parameter absent or expired | `ErrNotFound` |
| Path has a value and `overwrite` is false | `ErrAlreadyExists` |
| Storage failed on a write | `ErrInternal` |

A storage failure while reading one parameter is reported as not found, and one
while listing as an empty list. Check the server log before treating either as
proof that a parameter is absent.

## Configuration

None. The service has no configuration keys and no environment variables.

## Metrics

| Metric | Labels |
|---|---|
| `quicbaas_parameters_set_total`, `_get_total`, `_deleted_total`, `_listed_total` | |
| `quicbaas_parameters_bytes_written_total`, `_bytes_read_total` | |
| `quicbaas_parameters_operation_duration_seconds` | `operation` |
| `quicbaas_parameters_operation_errors_total` | `operation`, `error_type` |

`operation` is `get`, `set`, `delete`, `batch_get`, `batch_set`,
`batch_delete`, `list` or `search`. `error_type` is `invalid_input` or
`storage`.

## Tests

| Scope | Where | Command |
|---|---|---|
| Service | `pkg/service` | `make test-unit GO_TEST_PKGS="./pkg/service/..."` |
| REST and MCP | `pkg/api/rest`, `pkg/api/mcp` | `make test-unit GO_TEST_PKGS="./pkg/api/rest/... ./pkg/api/mcp/..."` |
| gRPC, build tag `integration` | `test/integration/parameter_store` | `make integration-test-parameter_store` |
