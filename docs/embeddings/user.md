# Embeddings — User Guide

> **Status: NORMATIVE** · Last verified: 2026-12-23

An embedding is a list of numbers that stands for the meaning of a text. Use it
to search by meaning, or to feed [RAG](../rag/user.md).

## Prerequisites

- A server built with vector support. The default build has it.
- One provider that the server can reach:

| Provider | Runs | API key |
|---|---|---|
| `ollama` | On your own host | No |
| `lmstudio` | On your own host | No |
| `npu` | On your own host, on an Intel NPU | Optional token |
| `openai` | At OpenAI | Yes |
| `voyage` | At Voyage AI | Yes |

- A login with the permissions `embedding:embed` and `embedding:list_models`.
  To change providers you need `shared_state:manage`, which only the system
  tenant's Security Officer holds.

With `openai` or `voyage`, your texts leave your site.

## First run

Without any setting, the server uses Ollama on its own host at port 11434 with
the model `nomic-embed-text`.

```bash
ollama pull nomic-embed-text
quicbaas embedding generate "Hello, world"
```

To choose another provider, turn on RAG and set it there:

```yaml
rag:
  enabled: true
  embedding:
    provider: openai
    api_key: "<your key>"
    model: text-embedding-3-small
    dimensions: 1536
```

This is enough for embeddings. The server logs a warning that the RAG
configuration is incomplete; that has no effect on embeddings.

The key stands in the file in plain text, so let only the server's user read it.

## Common tasks

| Task | Command |
|---|---|
| Embed many texts | `quicbaas embedding batch '["one", "two"]'` |
| Use another provider once | `quicbaas embedding generate "Hello" --provider voyage` |
| See the providers | `quicbaas embedding providers` |
| Change the default until the next restart | `quicbaas embedding provider set-default voyage` |

Do not mix the vectors of two models in one index. They cannot be compared, even
when they have the same length.

To use an NPU, see [the NPU provider](engineering.md#npu-embedding-provider).

## Troubleshooting

| What you see | Do this |
|---|---|
| The provider is not found | Name it in the server's configuration and restart the server |
| The provider is unavailable | Start it, check its address, and check that it was not turned off |
| The model is not found | Pull or load the model at the provider |
| The rate limit is exceeded | Send fewer texts, or wait |
| All embedding calls fail | Read the server's log for the line that says why embedding support is disabled |
