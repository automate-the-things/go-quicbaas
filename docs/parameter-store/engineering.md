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
| TypeScript SDK | `sdk/typescript/src/parameters.ts`, `sdk/typescript/src/rest.ts` |
| JavaScript SDK | `sdk/javascript/src/clients/parameterStore.js` |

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
- `overwrite: false` is a conditional create that go-qrdb decides: of any number
  of concurrent callers, on any node, one stores its value and the others get
  `ErrAlreadyExists`. An expired parameter that is still stored counts as a
  value.
- A batch set checks every entry before it writes the first. It stops at
  the first failure and keeps what it wrote. It takes one `kms_key_id` for the
  whole batch and always overwrites.
- Each entry of a batch set is a conditional create, and a second write only
  when the path has a value. The create decides `created`; no read does.
- A failed write of a batch set is reported as not stored only when its error
  proves that (`provesNotStored`). Every other error, a deadline or a lost
  connection for example, is reported as not confirmed.
- `audit_enabled` and `kms_key_id` are stored and returned. A `kms_key_id` also sets
  `is_encrypted`; the value is not encrypted with the key.

## Errors

| Case | Code |
|---|---|
| Path or value breaks a rule | `ErrInvalidInput` |
| Parameter absent or expired | `ErrNotFound` |
| Path has a value and `overwrite` is false | `ErrAlreadyExists` |
| Storage failed on a read, a write, a delete or a list | `ErrInternal` |
| The record of the path cannot be decoded | `ErrInternal` |

A storage failure is never reported as a missing parameter or as an empty list.
A list or search whose scan fails returns the error. Two cases leave a parameter
out of the answer instead:

- A record that the scan cannot decode is left out, and a warning is logged.
- With values, a parameter of the page whose value cannot be read is left out,
  and nothing is logged.

A batch get and a batch delete report a failure per path, a storage failure
included.

## Configuration

None. The service has no configuration keys and no environment variables.

## Metrics

| Metric | Labels |
|---|---|
| `quicbaas_parameters_set_total`, `_get_total`, `_deleted_total`, `_listed_total` | |
| `quicbaas_parameters_bytes_written_total`, `_bytes_read_total` | |
| `quicbaas_parameters_encrypted_ops_total`: operations on parameters with a `kms_key_id` | |
| `quicbaas_parameters_expired_total`: always 0 | |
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
| REST and gRPC, build tag `integration`, in Docker | `test/integration/parameter_store` | `make integration-test-parameter_store` |
