# Ollama — User Guide

> **Status: NORMATIVE** · Last verified: 2026-12-23

Ollama runs language models on your own computers. QuicBaaS uses it to embed
texts and [RAG](../rag/user.md) queries, and it can show which models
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
   curl https://kms.example.com/api/v1/ollama/health \
     -H "Authorization: Bearer $TOKEN"
   ```

   `"available": true` means that the server reaches Ollama.

Texts go to the address in `base_url`, and Ollama has no login. Use a host and a
network that you trust.

## Common tasks

Send each request with a bearer token, as above. [The API page](api.md) lists the
fields.

| Task | Request |
|---|---|
| See the models | `GET /api/v1/ollama/models` |
| Read one model | `GET /api/v1/ollama/models/nomic-embed-text` |
| Embed a text | `POST /api/v1/ollama/embed` with `{"text": "Hello, world"}` |
| Embed some texts | `POST /api/v1/ollama/embed/batch` with `{"texts": ["one", "two"]}` |

The `quicbaas ollama` commands do the same, but a server with default settings
refuses them; see [the CLI page](cli.md).

To pull or delete models, use Ollama itself.

## Troubleshooting

| What you see | Do this |
|---|---|
| A `quicbaas ollama` command says `authentication required` | Use the REST route; see [the CLI page](cli.md) |
| Ollama is not configured | Set `ollama.enabled: true`, look for a warning about Ollama in the server's log, and restart |
| `"available": false` with an address in `base_url` | Start Ollama and check `base_url` from the server's host |
| The model is not found | Pull it on the Ollama host |
| A large batch runs out of time | Send fewer texts. The REST API stops a request after 25 seconds, also when `ollama.timeout` is higher |
