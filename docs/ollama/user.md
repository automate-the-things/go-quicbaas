# Ollama — User Guide

> **Status: NORMATIVE** · Last verified: 2026-12-23

Ollama runs language models on your own computers. QuicBaaS uses it to embed
texts and to answer [RAG](../rag/user.md) queries, and it can show which models
an Ollama server has.

## Prerequisites

- An Ollama server that the QuicBaaS server can reach. Install it from
  <https://ollama.com>.
- A QuicBaaS server built with RAG support. The default build has it.
- A login with `ollama:health`, `ollama:model_list`, `ollama:model_info` and
  `ollama:embed`, as you need them.

## First run

1. Pull an embedding model on the Ollama host:

   ```bash
   ollama pull nomic-embed-text
   ```

2. If Ollama runs on another host, set its address and restart the server. On the
   same host, port 11434, you need no address. A configuration file made by
   `quicbaasd init` turns Ollama off, so set `enabled` there.

   ```yaml
   ollama:
     enabled: true
     base_url: "http://ollama.example.com:11434"
     default_embedding_model: "nomic-embed-text"
   ```

3. Check it:

   ```bash
   quicbaas ollama health --transport grpc --address kms.example.com:9443 --tls
   ```

Texts go to the address in `base_url`, and Ollama has no login. Use a host and a
network that you trust.

## Common tasks

Add `--transport grpc --address <server> --tls` to each command.

| Task | Command |
|---|---|
| See the models | `quicbaas ollama models` |
| Read one model | `quicbaas ollama model nomic-embed-text` |
| Embed a text | `quicbaas ollama embed "Hello, world"` |
| Embed some texts | `quicbaas ollama embed-batch --texts '["one", "two"]'` |

To pull or delete models, use Ollama itself.

## Troubleshooting

| What you see | Do this |
|---|---|
| The transport is refused | Add `--transport grpc` and the server's gRPC address |
| Ollama is not configured | Set `ollama.enabled: true`, look for a warning about Ollama in the server's log, and restart |
| `Status: unavailable` | Start Ollama and check `base_url` from the server's host |
| The model is not found | Pull it on the Ollama host |
| A large batch runs out of time | Raise `ollama.timeout` on the server and `--timeout` on the command |
