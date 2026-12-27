# Ollama — Architecture

> **Status: NORMATIVE** · Last verified: 2026-12-23

A small typed HTTP client for an Ollama server, and the service that the
transports call. It gives embeddings, chat, the model list and a health check.

## Why a client of its own

- Ollama's model list, model details and version have no OpenAI-compatible
  equivalent, and operators need them.
- The orchestrator uses Ollama for chat, which has nothing to do with embeddings.
- A build without the `rag` tag leaves the client out.

## Boundaries

| Part | Role |
|---|---|
| `pkg/ollama` | The HTTP protocol, retries and typed errors |
| `pkg/service` (`NewOllamaService`) | The service behind every transport |
| `pkg/orchestration`, `pkg/server`, `cmd/quicbaas` | Use the client for the `ollama` inference backend of the orchestrator and of fleet nodes |
| `pkg/rag/ragservice` | Embeds a RAG query through the service; see [RAG](../rag/architecture.md) |
| `pkg/embedding` | Has its own Ollama provider and does not use this client; see [Embeddings](../embeddings/architecture.md) |

## Data flow

1. A transport checks the permission and calls the service.
2. The service puts in the default model if the call has none.
3. The client sends the HTTP request to `ollama.base_url`. When Ollama is
   unreachable, or answers 500, 502, 503 or 504, it waits and tries again. The
   wait doubles each time.
4. Any other error goes back at once as a typed error.

Nothing is stored. The models live in the Ollama installation.

## Trust boundaries

- `ollama.base_url` decides where texts and prompts go. With an `http` address on
  another host they travel in plain text.
- Ollama's API has no authentication, so the client sends none. Keep Ollama on the
  loopback interface or a private network.
- Texts and prompts are not redacted.

## What it does not do

- It does not pull, delete or change models.
- It does not cache answers.
- It does not choose between inference backends; the
  [orchestrator](../software-factory/architecture.md) does.
- It offers no chat call on any transport.
