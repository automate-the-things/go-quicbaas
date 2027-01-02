# Embeddings — API

> **Status: NORMATIVE** · Last verified: 2026-12-23

The calls that turn text into vectors and manage the embedding providers.

## Transport matrix

`MISSING` means that the transport has no such operation.

| Capability | SDK method | REST | gRPC and Unix socket | MCP tool | Embedded key | Permission |
|---|---|---|---|---|---|---|
| Embed one text | `GenerateEmbedding` | `POST /api/v1/embedding/generate` | `EmbeddingGenerate` | `quicbaas_embedding_v1_EmbeddingService_EmbeddingGenerate` | `quicbaas.Embedding/GenerateEmbedding` | `embedding:embed` |
| Embed many texts | `BatchGenerateEmbeddings` | `POST /api/v1/embedding/batch` | `EmbeddingBatchGenerate` | `quicbaas_embedding_v1_EmbeddingService_EmbeddingBatchGenerate` | `quicbaas.Embedding/BatchGenerateEmbeddings` | `embedding:embed` |
| List providers | `ListProviders` | `GET /api/v1/embedding/providers` | `EmbeddingListProviders` | `quicbaas_embedding_v1_EmbeddingService_EmbeddingListProviders` | `quicbaas.Embedding/ListProviders` | `embedding:list_models` |
| Read one provider | `GetProviderInfo` | `GET /api/v1/embedding/providers/{provider}` | `EmbeddingGetProviderInfo` | `quicbaas_embedding_v1_EmbeddingService_EmbeddingGetProviderInfo` | `quicbaas.Embedding/GetProviderInfo` | `embedding:list_models` |
| Set the default provider | `SetDefaultProvider` | `PUT /api/v1/embedding/providers/default` | `EmbeddingSetDefaultProvider` | `quicbaas_embedding_v1_EmbeddingService_EmbeddingSetDefaultProvider` | `quicbaas.Embedding/SetDefaultProvider` | `shared_state:manage` |
| Turn a provider on or off | `MISSING` | `PUT /api/v1/embedding/providers/{name}/status` | `MISSING` | `MISSING` | `MISSING` | `shared_state:manage` |
| Read cache figures | `GetCacheStats` | `GET /api/v1/embedding/cache/stats` | `EmbeddingGetCacheStats` | `quicbaas_embedding_v1_EmbeddingService_EmbeddingGetCacheStats` | `quicbaas.Embedding/GetCacheStats` | `embedding:list_models` |
| Clear the cache (refused as not supported) | `ClearCache` | `DELETE /api/v1/embedding/cache` | `EmbeddingClearCache` | `quicbaas_embedding_v1_EmbeddingService_EmbeddingClearCache` | `quicbaas.Embedding/ClearCache` | `shared_state:manage` |

- Only the system tenant's Security Officer holds `shared_state:manage`: these
  operations change state that every tenant shares.
- The gRPC service is `quicbaas.embedding.v1.EmbeddingService`. The Unix
  socket carries gRPC.
- QUIC is the REST row over HTTP/3, on the REST port; see
  [the multiprotocol page](../multiprotocol-api/architecture.md).
- `ClearCache` is not supported yet, and no transport removes an entry. On the
  network transports (REST, QUIC, gRPC, the Unix socket and MCP), a caller
  without `shared_state:manage` is refused with permission denied; a caller
  with it gets a "not supported" error (HTTP 501, gRPC `Unimplemented`).
- The embedded transport checks no permission for `ClearCache`: every embedded
  caller gets the "not supported" error, with the code `Unimplemented`.
- The SDK method names `Search`, `Upsert`, `Delete` and `Get` have no REST
  route. The REST transport, and QUIC with it, refuses them with an
  unimplemented error and sends no request. Vector search is the vector
  service's.

## Requests and answers

`generate` takes `text` (required), `provider`, `input_type`, `source`,
`language`, `metadata` and `cache_bypass`:

```json
{ "text": "Hello", "provider": "ollama", "input_type": "document" }
```

It answers with `embedding`, `model`, `provider`, `dimensions`, `tokens`,
`cache_hit`, `processing_time` and `timestamp`.

`batch` takes `items`, `provider` and `cache_bypass`. Each item needs an `id`
and a `text`, and may have `input_type`, `source`, `language` and `metadata`.
It answers with `results`, `success_count`, `error_count`, `total_tokens`,
`processing_time` and `timestamp`. An item for which the provider gave no vector
has an `error` in its result; an error of the provider fails the whole batch.

`providers/default` takes `{"provider": "npu"}`. `providers/{name}/status`
takes `{"enabled": false}`.

Limits of the answers:

- `tokens` is an estimate from the length of the text.
- `model` is always `unknown`, and `provider` repeats the request: it is empty
  when the request names none.
- `cache_bypass` sends the request to the provider. The cache is neither read
  nor written.
- `input_type`, `source`, `language` and `metadata` do not change the vector.
- `cache_hit` is always false in a batch.
- A provider that is turned off has the status `unavailable` and the last error
  `disabled`. The provider list leaves it out unless the request sets
  `include_unavailable`; the read of one provider always answers. Turned on
  again, it is `available`.
- The cache figures always report 0 for capacity and evictions, and false for
  compression.

## go-qrdb's embedding service

The SDK also carries go-qrdb's own service as `AI().QRDBEmbedding()`, with
`Embed`, `BatchEmbed` and `ListEmbeddingModels`. See
[go-qrdb's API page](https://github.com/automate-the-things/go-qrdb/blob/main/docs/embeddings/api.md).
