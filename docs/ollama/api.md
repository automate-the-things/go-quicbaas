# Ollama — API

> **Status: NORMATIVE** · Last verified: 2026-12-23

The calls that reach the Ollama server which the QuicBaaS server is configured for.

## Transport matrix

`MISSING` means that the transport has no such operation.

| Capability | REST | gRPC and Unix socket | MCP tool | Embedded key | Permission |
|---|---|---|---|---|---|
| Embed one text | `POST /api/v1/ollama/embed` | `Embed`, `EmbedWithModel` | `quicbaas_ollama_embed` | `quicbaas.Ollama/Embed`, `quicbaas.Ollama/EmbedWithModel` | `ollama:embed` |
| Embed many texts | `POST /api/v1/ollama/embed/batch` | `EmbedBatch` | `quicbaas_ollama_embed_batch` | `quicbaas.Ollama/EmbedBatch` | `ollama:embed` |
| Check Ollama | `GET /api/v1/ollama/health` | `Health` | `quicbaas_ollama_health` | `quicbaas.Ollama/Health` | `ollama:health` |
| Yes or no: is Ollama available | `MISSING` | `MISSING` | `MISSING`; the SDK uses `quicbaas_ollama_health` | `quicbaas.Ollama/IsAvailable` | `ollama:health` |
| List models | `GET /api/v1/ollama/models` | `ListModels` | `quicbaas_ollama_model_list` | `quicbaas.Ollama/ListModels` | `ollama:model_list` |
| Read one model | `GET /api/v1/ollama/models/{model}` | `GetModelInfo` | `quicbaas_ollama_model_info` | `quicbaas.Ollama/GetModelInfo` | `ollama:model_info` |

- The gRPC service is `quicbaas.ollama.v1.OllamaService`. The Unix socket
  carries gRPC. The server registers the service only when Ollama is configured.
- The Go SDK has these calls over MCP and embedded only, and `EmbedWithModel` over
  embedded only: MCP has no tool for it, so use `Embed` with a model. Over REST, QUIC, gRPC
  and the Unix socket they are `MISSING` in the SDK; call the REST route or the
  gRPC service.

## Requests and answers

| Call | Body | Answer |
|---|---|---|
| Embed one text | `text` (required), `model` | `embedding`, `model`, `dimensions`, `processing_time` |
| Embed many texts | `texts` (required, not empty), `model` | `embeddings`, `model`, `dimensions`, `count`, `processing_time` |
| Check Ollama | none | `available`, `version`, `base_url`, `last_checked`, `error` |
| List models | none | `models` with `name`, `size`, `digest`, `modified_at`; `count` |
| Read one model | none | `model`; `details` with `license`, `format`, `family`, `parameter_size`, `quantization_level` |

The gRPC fields `name_prefix` of `ListModels` and `full_check` of `Health` have no
effect.

Without `model` the server uses `ollama.default_embedding_model`. In the MCP
batch tool, `texts` is a string that holds a JSON array.

```bash
curl -X POST https://kms.example.com/api/v1/ollama/embed \
  -H "Authorization: Bearer $TOKEN" -H "Content-Type: application/json" \
  -d '{"text": "Hello, world", "model": "nomic-embed-text"}'
```

## REST errors

| Case | Answer |
|---|---|
| The body is not JSON, `text` is missing, or `texts` is empty | `400` |
| Ollama is not configured | `503`; the health route answers `200` with `available: false` and an `error` |
