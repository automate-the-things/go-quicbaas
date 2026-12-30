# Embeddings — Architecture

> **Status: NORMATIVE** · Last verified: 2026-12-23

The design and the limits of the embedding provider layer.

## Design

Vector search and RAG need text in and a float vector out. Where the vector
comes from depends on the deployment: a model on the same host, a hosted API or
an accelerator on another host. This layer hides that difference behind one
interface and one manager, so a consumer has no backend client of its own.

- A `Provider` embeds text with one model. The model is part of the
  configuration, not of the call, because the caller has no reason to choose one.
- The `Manager` holds the providers by name and sends a call to the default.
  Code uses the manager, not a provider's constructor: the manager has the
  shared configuration and the cache.

| Provider | Backend | Done by |
|---|---|---|
| `ollama` | An Ollama server | go-qrdb |
| `lmstudio` | An LM Studio server | go-qrdb |
| `openai` | OpenAI's API | go-qrdb |
| `voyage` | Voyage AI's API | go-qrdb |
| `npu` | An OpenVINO sidecar on an Intel NPU | This repository, `pkg/embedding/npu.go` |

go-qrdb's providers take a batch and a model. The `Provider` here takes one text
and no model. `pkg/embedding/bridge.go` converts between the two. go-qrdb's
providers are described [there](https://github.com/automate-the-things/go-qrdb/blob/main/docs/embeddings/architecture.md).

The `npu` provider calls a sidecar over HTTP, because the device may be on
another host and the daemon must not link a vendor's runtime. See
[the NPU provider](engineering.md#npu-embedding-provider).

## Data flow

```
REST, gRPC, MCP or embedded call
  -> embedding service: checks the request and the provider's status
  -> one text, no provider named: the manager's cache, then the default provider
  -> a batch, a provider named, the default changed, or `cache_bypass` set: that
     provider or the default, without the cache
  -> an HTTP request to the backend; a large batch may need more than one
```

The cache is in memory. Its loss costs time, not data. Each entry belongs to one
tenant: the key is the tenant's ID, with its length in front, followed by the
text, so no text of one tenant, the system tenant's included, gives another
tenant's key, and one tenant's entry never answers another tenant. The provider
is sent the caller's text, never the key. A provider that was not registered
through `RegisterProvider` cannot be sent the text in place of the key, so it is
called without the cache. The cache cannot be cleared:
`ClearCache` is refused as not supported and removes no entry. Vectors are stored
by [the vector feature](../vector/architecture.md), not here.

## Two embedding services

| SDK accessor | Service |
|---|---|
| `AI().Embedding()` | This one: provider list, default provider, cache figures |
| `AI().QRDBEmbedding()` | go-qrdb's: model and provider in each call |

Both use the same provider configuration, and neither wraps the other. New code
uses `AI().QRDBEmbedding()` unless it needs provider management. go-qrdb's
service takes a model in each call; an empty model means the configured one. The
NPU provider refuses any model except the configured one.

## Trust boundaries

- **Text leaves the site** when `openai` or `voyage` is used. This is a choice
  about where data may be, not about speed.
- **API keys** are literal values in the server's configuration. The file must
  be readable by the server's user only.
- **A disabled provider is refused, never replaced.** Vectors of another model
  would spoil an index without any error.

## What this feature does not do

- It does not store or index vectors.
- It does not split documents; [RAG](../rag/architecture.md) does.
- It does not run a model in the daemon. Each provider is a client.
