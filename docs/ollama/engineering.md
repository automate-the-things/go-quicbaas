# Ollama — Engineering

> **Status: NORMATIVE** · Last verified: 2026-12-23

Packages, configuration, behaviour, errors and tests of the Ollama client.

## Packages and build tags

`pkg/ollama` holds the client (`client.go`), embeddings, chat, models, health and
errors. It needs the build tag `rag`; without it `stub.go` takes its place.
`pkg/service/ollama_service.go` is the service.

## Configuration

| Key | Variable | Default | Meaning |
|---|---|---|---|
| `ollama.enabled` | `QUICBAAS_OLLAMA_ENABLED` | `true` | Whether the server creates the service |
| `ollama.base_url` | `QUICBAAS_OLLAMA_BASE_URL` | `http://localhost:11434` | Address of Ollama, `http` or `https` |
| `ollama.default_embedding_model` | `QUICBAAS_OLLAMA_DEFAULT_EMBEDDING_MODEL` | `nomic-embed-text` | Model of a call that names none |
| `ollama.timeout` | `QUICBAAS_OLLAMA_TIMEOUT` (see below) | `120s` | Limit of one HTTP request |
| `ollama.max_retries` | `QUICBAAS_OLLAMA_MAX_RETRIES` (see below) | `3` | Retries after the first attempt |
| `ollama.retry_backoff` | `QUICBAAS_OLLAMA_RETRY_BACKOFF` (see below) | `1s` | First wait; it doubles each time |
| `ollama.health_check_interval` | `QUICBAAS_OLLAMA_HEALTH_CHECK_INTERVAL` (see below) | `30s` | Has no effect |

- `quicbaasd` reads the variables of `timeout`, `max_retries`, `retry_backoff`
  and `health_check_interval` only when the configuration file has the same key.
  The first three variables of the table work without a file.
- The orchestrator's and the fleet node's chat clients do not use `timeout`,
  `max_retries` and `retry_backoff`. They wait up to 10 minutes and retry twice.
- The file that `quicbaasd init` writes, and the embedded configuration, set
  `enabled` to `false`.
- A zero value gives the default. `max_retries: 0` therefore means 3 retries.
- An invalid value does not stop the server. It logs a warning and runs without
  Ollama.
- `base_url` is also the address of the default embedding provider when RAG is
  not configured. The embedded fleet node has its own key,
  `server.embedded_fleet_node.ollama_url`, and RAG has `rag.embedding.api_url`.

## Behaviour

- **Retries.** Only for a refused or unreachable connection and for the
  answers 500, 502, 503 and 504. A cancelled call is not tried again.
- **Batches.** Up to three texts go one after another; more go five at a time. If
  one text fails, the whole batch fails.
- **Health.** Each health call asks Ollama. `IsAvailable()` of the service returns
  the result of the last one. No check runs in the background.
- **Connections.** At most 10 idle connections, 10 per host, closed after 90
  seconds without use.

## Errors

| Error | When |
|---|---|
| `ErrOllamaNotConfigured`, `ErrOllamaDisabled` | The service has no configuration, or `enabled` is `false` |
| `ErrInvalidRequest` | The service got no request, or a request for a model without a name |
| `ErrInvalidInput` | A text or model name is missing, or Ollama answered 400 |
| `ErrModelNotFound` | Ollama does not have the model |
| `ErrOllamaUnavailable` | Ollama cannot be reached, or answered 500, 502, 503 or 504 |
| `ErrRequestFailed`, `ErrInvalidResponse` | Ollama refused, or its answer cannot be read |
| `ErrEmptyResponse` | Ollama's answer has no embedding or no chat message |
| `ErrTimeout` | The call ran out of time |
| `ErrContextCanceled` | The call ended during the wait before a retry |
| `ErrModelNotLoaded` | Never: it is exported, but the client does not return it |

The client wraps them in types with details: `OllamaHTTPError`,
`OllamaUnavailableAtError`, `OllamaRetryExhaustedError`, `OllamaEmbedIndexError`,
`OllamaSentinelCauseError` and `OllamaSentinelMessageError`.

## Tests

| Target | Runs |
|---|---|
| `make test-ollama` | Nothing of the client or the MCP handlers: it sets no build tags, so those tests are left out. Use the next target for the client |
| `make test-ollama-coverage` | The client's tests with a coverage report |
| `make integration-test-ollama-cpu` | The integration suite with Ollama in a local CPU container |
| `make integration-test-ollama-gpu GPU_HOST=<host>` | The integration suite with Ollama on a GPU host |
