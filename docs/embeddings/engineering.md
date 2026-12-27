# Embeddings — Engineering

> **Status: NORMATIVE** · Last verified: 2026-12-23

The Go interface, the server's configuration, the errors and the tests of the
embedding providers, and the NPU provider with its sidecar.

## Packages and build tags

| Path | Holds |
|---|---|
| `pkg/embedding` | `Provider`, `Manager`, the providers and their errors |
| `pkg/service` | The embedding service that every transport calls |
| `pkg/server/lifecycle_embedding.go` | Building the providers from the configuration |
| `sidecar/npu-embedding` | The Python sidecar of the NPU provider |

`pkg/embedding` needs both tags `vector` and `qrdb_vector`. Without them,
`stub.go` is built and every constructor returns `ErrVectorNotEnabled`.
`make build` sets them unless `WITH_VECTOR=0`.

## Go interface

```go
type Provider interface {
    Embed(ctx context.Context, text string) ([]float32, error)
    EmbedBatch(ctx context.Context, texts []string) ([][]float32, error)
    Dimensions() int
    MaxTokens() int
    Name() string
    Close() error
}
```

Code gets vectors from the `Manager`, which has `RegisterProvider`,
`GetProvider`, `Embed`, `EmbedBatch`, `Dimensions`, `GetStats` and `Close`.
`NewManager` takes a `Config`; `DefaultConfig` is the starting point. The
constructors `NewOllamaProvider`, `NewLMStudioProvider`, `NewOpenAIProvider` and
`NewVoyageProvider` wrap go-qrdb's providers. Their models, widths and batch
limits are in
[go-qrdb's page](https://github.com/automate-the-things/go-qrdb/blob/main/docs/embeddings/engineering.md).

`NewManager` accepts only `openai`, `ollama`, `lmstudio` and `voyage` as the
default. Any other provider is added with `RegisterProvider`.

## Server configuration

The server takes its default provider from one of two places:

| Condition | Source |
|---|---|
| `rag.enabled` is true and `rag.embedding.provider` is set | `rag.embedding.*` |
| Otherwise | `ollama` with the values of [`ollama.*`](../ollama/engineering.md) and width 768, also when `ollama.enabled` is false |

| Key under `rag.embedding` | Default | Notes |
|---|---|---|
| `provider` | none | `ollama`, `lmstudio`, `openai` or `voyage` |
| `api_url` | the provider's address, below | |
| `api_key` | none | A literal value |
| `model` | none | |
| `dimensions` | 768 | |
| `timeout` | 120 | Seconds, as a number |
| `additional` | none | More providers, with the same keys |

| Provider | Default address |
|---|---|
| `ollama` | `http://localhost:11434` |
| `lmstudio` | `http://localhost:1234` |
| `openai` | `https://api.openai.com` |
| `voyage` | `https://api.voyageai.com/v1/embeddings` |
| `npu` | none; an entry without `api_url` fails with `ErrNPUEndpointRequired` |

- These defaults are for embeddings only. RAG checks the same block more
  strictly; see [RAG's configuration](../rag/engineering.md#configuration).
- The cache (10000 entries, one hour, compressed), the batch size (128) and the
  retries (3, starting at 1000 ms) are fixed. Without a `rag.embedding` provider,
  the timeout and the retries are those of `ollama.*`.
- An `additional` entry is read only when `rag.enabled` is true. A failure to
  register one is logged and skipped.
- When the manager cannot be built, the server logs it and runs without
  embeddings. When only the default provider cannot be registered, the server
  logs it and serves the `additional` providers.
- `SetDefaultProvider` and the provider status live in memory: they are per
  server and are lost at a restart.

## Errors

| Error of `pkg/embedding` | Code for the caller |
|---|---|
| `ErrProviderNotFound` | `not_found` |
| `ErrInvalidInput` | `invalid_input` |
| `ErrProviderUnavailable` | `unavailable` |
| `ErrRateLimitExceeded` | `rate_limited` |
| `ErrTokenLimitExceeded` | `resource_exhausted` |
| any other | `internal` |

`ProviderDisabledError` matches `ErrProviderUnavailable`.

A call that uses the configured default provider also checks the tenant in the
request context: its ID has at most 128 letters, digits, hyphens and
underscores, and another value is refused.

## Metrics

All names start with `quicbaas_embeddings_`: `generated_total`,
`batch_generated_total`, `cache_hits_total`, `cache_misses_total`,
`operation_duration_seconds`, `operation_errors_total`, `provider_errors_total`
and `tokens_processed_total`. The two cache counters count single texts only, and
`tokens_processed_total` counts batches only.

## NPU embedding provider

The `npu` provider computes embeddings on an Intel NPU through an OpenVINO
sidecar, so this work does not compete for the CPU cores and the GPU. The Go
side is `pkg/embedding/npu.go`, the sidecar is `sidecar/npu-embedding/`.

### Read this first: it is not a speedup

An NPU of this class is about as fast as a CPU for this work. The reason to use
it is that the CPU cores and the GPU stay free. Ingest is a steady background
load, so moving it to an idle device pays even at equal speed. The measured
figures are in [the sidecar's README](../../sidecar/npu-embedding/README.md).

### Why a sidecar and not cgo

1. The NPU may be on another host than `quicbaasd`, so there is a network
   boundary anyway.
2. The daemon does not link a vendor's SDK.
3. With cgo, every host that compiles the daemon would need OpenVINO.
4. The other providers are also reached over HTTP at a configured address.

### Hardware and software baseline

- An Intel NPU at `/dev/accel/accel0`, owned by the group `render`.
- Intel's user-space NPU driver: `intel-driver-compiler-npu`,
  `intel-level-zero-npu`, `intel-fw-npu`, and the loader `libze1`.
- Python 3.11 or later, and OpenVINO from the sidecar's `device` extra.

### The two things that silently break this

#### `ZE_ENABLE_ALT_DRIVERS`

The level-zero loader does not find the NPU by itself. It needs

```
ZE_ENABLE_ALT_DRIVERS=/usr/lib/x86_64-linux-gnu/libze_intel_npu.so.1
```

Without it OpenVINO does not list the NPU, and the sidecar answers from the CPU
while it looks healthy. The shipped unit sets the variable. When it is unset and
the driver is at this path, the sidecar sets it itself; it never changes a value
that is set. When no driver is found it logs a warning. Set the variable in the
unit when the driver is at another path.

#### The `render` group

The service user needs `SupplementaryGroups=render`, or it cannot open the
device.

#### How to check

```sh
curl -s -H "Authorization: Bearer $TOKEN" localhost:8077/v1/health \
  | jq '{device, npu_available, fallback_shapes}'
```

The header is needed only when the sidecar has a token. `npu_available: false`
means that the CPU does the work. `fallback_shapes` lists each shape that was
compiled for another device than the preferred one: `device` alone cannot show
that the NPU took some shapes and refused others. The device is recorded when a
shape is compiled, so a fallback during the warm-up is visible too.

In Go, `NPUProvider.LastDevice()` gives the device of the last answer, and
`unknown` before the first one.

### The static-shape constraint, and why bucketing is free

The NPU needs fixed input shapes. The sidecar therefore keeps a small set of
compiled shapes and puts any input into them. A caller never sees a shape, a
bucket or a chunk.

This does not change the result. The embedding is the mean over the unmasked
positions only, so padding adds nothing to it, and attention does not cross the
rows of a batch, so filler rows do not change the real ones. Tests hold this:
`tests/test_pooling.py`,
`tests/test_service.py::test_embedding_is_identical_across_bucket_sets` and
`tests_device/test_openvino_engine.py::test_padding_invariance_through_the_real_runtime`.

#### Bucket set and compile cost

The set is batch {1, 8} by length {128, 256, 512}. The sidecar compiles all of
it at start, so that no request waits for a compile. A shape outside the set is
compiled when it is needed. Chunks are sorted by length bucket first and split
into batches second, so a short text is not padded to 512 because a long one is
in the same request.

#### 512 is the model's limit, not the NPU's

`all-MiniLM-L6-v2` takes at most 512 tokens on any device. The sidecar splits a
longer text into windows of 510 tokens, puts `[CLS]` and `[SEP]` around each,
and combines the vectors with a mean weighted by token count. `chunked` in the
answer says which inputs were split.

### Transparent CPU fallback

When the NPU refuses a shape, the engine compiles that shape for the CPU.

- The fallback is per shape, not per process.
- Only a refusal by every device is an error (`compile_failed`).
- The fallback is invisible unless you look at `device` in the `/v1/embed`
  answer, at `/v1/health` or at `LastDevice()`.

`NPU_EMBEDDING_NO_CPU_FALLBACK=1` makes a missing NPU a failure at start.

### Wire protocol

#### `POST /v1/embed`

```json
{ "texts": ["any length", "any batch size"], "model": "all-MiniLM-L6-v2" }
```

```json
{
  "embeddings": [[0.1, 0.2], [0.3, 0.4]],
  "model": "all-MiniLM-L6-v2",
  "dimensions": 384,
  "device": "NPU",
  "total_tokens": 24,
  "chunked": [false, false]
}
```

#### `GET /v1/health`

```json
{
  "status": "ok",
  "device": "NPU",
  "model": "all-MiniLM-L6-v2",
  "dimensions": 384,
  "max_tokens": 512,
  "compiled_buckets": [[1, 128], [1, 256], [1, 512], [8, 128], [8, 256], [8, 512]],
  "npu_available": true,
  "fallback_shapes": []
}
```

#### Error answers

```json
{ "error": { "code": "compile_failed", "message": "no available device could compile shape [8, 512]: NPU: ...; CPU: ..." } }
```

| Code | Status | Meaning |
|---|---|---|
| `empty_text` | 400 | A text was empty or only white space |
| `invalid_request` | 400 | `texts` is not a list of strings, when the service is called directly |
| `model_mismatch` | 400 | The request names a model that this sidecar does not serve |
| `unauthorized` | 401 | The bearer token is missing or wrong |
| `inference_failed` | 500 | A compiled shape failed at run time |
| `compile_failed` | 503 | Every device refused a shape |

Over HTTP, a malformed body or a wrong type gets FastAPI's own `422` answer,
which has no `error` object.

`insecure_bind`, `model_load_failed`, `tokenizer_load_failed`,
`openvino_unavailable` and `device_unavailable` stop the start. They are in the
sidecar's log, and the process exits with status 1.

### Deploying the sidecar

On the host that has the NPU:

```sh
python -m venv /opt/quicbaas/npu-embedding
/opt/quicbaas/npu-embedding/bin/pip install -e 'sidecar/npu-embedding[device]'
```

Export the model once:

```sh
optimum-cli export openvino \
  --model sentence-transformers/all-MiniLM-L6-v2 \
  /var/lib/quicbaas/ov-models/all-MiniLM-L6-v2
```

Install the unit, give it a token (below), and start it. It runs as the user
`quicbaas`.

```sh
sudo cp sidecar/npu-embedding/deploy/npu-embedding.service /etc/systemd/system/
sudo systemctl daemon-reload
sudo systemctl enable --now npu-embedding
```

#### Environment

| Variable | Default | Flag | Purpose |
|---|---|---|---|
| `NPU_EMBEDDING_MODEL_DIR` | `~/ov-models/all-MiniLM-L6-v2` | `--model-dir` | Model and tokenizer |
| `NPU_EMBEDDING_MODEL_NAME` | `all-MiniLM-L6-v2` | `--model-name` | Name given to callers |
| `NPU_EMBEDDING_HOST` | `0.0.0.0` | `--host` | Bind address |
| `NPU_EMBEDDING_PORT` | `8077` | `--port` | Port |
| `NPU_EMBEDDING_DEVICE` | `NPU` | `--device` | Preferred device |
| `NPU_EMBEDDING_NO_CPU_FALLBACK` | unset | `--no-cpu-fallback` | Do not start without the preferred device |
| `NPU_EMBEDDING_NO_WARMUP` | unset | `--no-warmup` | Do not compile the set at start |
| `NPU_EMBEDDING_TOKEN` | unset | | Require this bearer token |
| `NPU_EMBEDDING_ALLOW_INSECURE_BIND` | unset | | Accept a listener without a token |
| `ZE_ENABLE_ALT_DRIVERS` | found by the sidecar | | See above |

#### The sidecar refuses to start exposed without a token

Anyone who can reach an open embedding endpoint can use up the host's NPU and
CPU. So the sidecar does not start on a non-loopback address without a token.
The shipped unit binds `0.0.0.0` and sets no token, so it does not start until
you do one of these:

- Set `NPU_EMBEDDING_TOKEN`. Use an `EnvironmentFile` with mode `0600`.
- Bind `127.0.0.1` and reach it through a tunnel.
- Set `NPU_EMBEDDING_ALLOW_INSECURE_BIND=1`, only on a network you trust.

#### One sidecar serves exactly one model

The sidecar refuses a request for another model, and the Go provider refuses an
answer from another model. Two models of the same width give vectors that cannot
be compared, and mixing them has no visible symptom except bad search results.
Run one sidecar per model.

### Pointing a tenant at it

Keep an accepted provider as the default and add the NPU under `additional`:

```yaml
rag:
  enabled: true
  embedding:
    provider: ollama
    api_url: http://127.0.0.1:11434
    model: nomic-embed-text
    dimensions: 768
    timeout: 30
    additional:
      - provider: npu
        api_url: http://npu.example.com:8077
        api_key: "<the sidecar's token>"
        model: all-MiniLM-L6-v2
        dimensions: 384
        timeout: 30
```

Without the `additional` entry, `npu` is not registered and naming it gives
`not_found`. `model` and `dimensions` may be left out for `npu`: they default to
`all-MiniLM-L6-v2` and 384. For every other provider the width defaults to 768.
The provider refuses an answer whose width is not the configured one.

Then name it in a request, on any transport:

```json
{ "text": "embed me on the accelerator", "provider": "npu" }
```

or make it the default for requests that name none:

```
PUT /api/v1/embedding/providers/default      {"provider": "npu"}
```

A named provider is called without the cache, so its answers are always cache
misses. To take the NPU out of service:

```
PUT /api/v1/embedding/providers/npu/status   {"enabled": false}
```

A disabled provider is refused, never replaced by another one: a vector of
another model would spoil the index. It also cannot be made the default. When
the disabled provider is the configured default, requests that name none are
refused too.

A Go caller can take the token from a secret store:

```go
cfg := embedding.DefaultNPUConfig()
cfg.BaseURL = "http://npu.example.com:8077"
cfg.APIKeyRef = inference.SecretRef{
    Engine: "secrets",
    Path:   "tenants/acme/inference/npu",
    Key:    "token",
}
cfg.Secrets = resolver

provider, err := embedding.NewNPUProvider(ctx, cfg)
```

The defaults of `DefaultNPUConfig` are 384 dimensions, 512 tokens, a batch of 64
and 30 seconds. A provider from the server's configuration has a batch of 128,
and 120 seconds unless `timeout` is set.

#### Current limitation: `npu` cannot be named in configuration

Do not set `rag.embedding.provider: npu`. go-qrdb's manager does not accept
`npu` as its default, so the server logs an error that names this cause and runs
without embeddings. Only the configured default is limited: a registered `npu`
can be named in a request and set as the default at run time.

### What happens when the sidecar is unreachable

Construction does not connect, so the server starts with the sidecar down. Each
request then fails with a typed error:

| Condition | Error | `errors.Is` |
|---|---|---|
| Sidecar down, name not resolved, timeout | `*NPUUnavailableError` | `ErrNPUUnavailable` |
| Status other than 200 | `*NPUSidecarError` | `ErrNPUSidecar` |
| Body cannot be decoded | `*NPUMalformedResponseError` | `ErrNPUMalformedResponse` |
| Wrong number of vectors | `*NPUResultCountError` | `ErrNPUMalformedResponse` |
| Wrong width | `*NPUDimensionsMismatchError` | `ErrDimensionsMismatch` |
| Another model answered | `*NPUModelMismatchError` | `ErrNPUModelMismatch` |
| Empty text | `*NPUInvalidInputError` | `ErrInvalidInput` |
| Bad configuration | `*NPUConfigError` | `ErrNPUEndpointRequired` and others |
| Token not resolved | `*NPUSecretResolutionError` | `ErrNPUSecretResolution` |

- An unreachable sidecar and a 5xx also match `ErrProviderUnavailable`, and a
  429 matches `ErrRateLimitExceeded`. So a stopped sidecar is reported as
  `unavailable`, not as an internal error.
- `NPUUnavailableError` also unwraps to its cause, so
  `errors.Is(err, context.Canceled)` works.
- `EmbedBatch` with no texts returns an empty result without a request. An empty
  text is refused before any request.

### Not in scope: generative models on the NPU

A generating model grows its cache by one position per token, so its shapes
change at every step. That does not fit fixed shapes. Use
[Ollama](../ollama/user.md) or another inference backend for generation.

## Tests

| Target | Runs |
|---|---|
| `make test-embedding` | The Go tests, with the tags and the race detector |
| `make coverage-embedding` | The same, with a coverage report |
| `make bench-embedding` | The provider's own cost, without a device |
| `make test-npu-sidecar` | The sidecar's Python tests; no device needed |
| `make coverage-npu-sidecar` | The same, with coverage |
| `make test-npu-sidecar-device` | The sidecar with the real OpenVINO |
| `make clean-npu-sidecar` | Removes the sidecar's virtual environment |

The sidecar targets make their own virtual environment on first use. The device
suite is separate, so that it is never skipped without notice. It runs on
OpenVINO's CPU plugin; on the NPU host set `NPU_EMBEDDING_TEST_DEVICE=NPU` to
use the device.
