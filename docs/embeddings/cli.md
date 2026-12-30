# Embeddings — CLI

> **Status: NORMATIVE** · Last verified: 2026-12-23

The `quicbaas embedding` commands. `embed` and `emb` are aliases. They work over
every SDK transport; for `--address`, `--transport` and the other global flags
see [the multiprotocol CLI page](../multiprotocol-api/cli.md).

## Verbs

| Verb | Argument | Flags |
|---|---|---|
| `generate` | the text | `--provider`, `--metadata`, `--input-type`, `--source`, `--language`, `--cache-bypass` |
| `batch` | a JSON array, or `@file` | `--provider`, `--cache-bypass` |
| `providers` | none | `--include-unavailable` |
| `provider info` | the provider name | none |
| `provider set-default` | the provider name | none |
| `cache stats` | none | none |
| `cache clear` | none | `--provider` |

- `--provider` names a provider that the server has registered: `ollama`,
  `lmstudio`, `openai`, `voyage` or `npu`.
- `--metadata` is a JSON object. `--input-type` is `document`, `query` or `code`.
- `batch` takes an array of strings, or of objects with `id` and `text`. Plain
  strings get the IDs `item-0`, `item-1` and so on.
- `providers` leaves out a provider that is turned off. With
  `--include-unavailable` it is listed with the status `unavailable`.
  `provider info` always shows it, with the last error `disabled`.
- `--cache-bypass` sends the request to the provider. The cache is neither read
  nor written.
- `cache clear` is not supported yet. It fails with a "not supported" error (HTTP
  501, gRPC `Unimplemented`) and removes no entry, with or without `--provider`.
  An entry leaves the cache when it expires or when the cache is full.

## Flags of the group

| Flag | Default | Purpose |
|---|---|---|
| `--output` | `table` | `table`, `json`, `yaml` or `raw` |
| `--tls` | `false` | Use TLS |
| `--tls-cert`, `--tls-key` | none | Client certificate and key files |
| `--tls-ca` | none | CA certificate file |
| `--max-retries` | `3` | Number of retries |
| `--retry-backoff` | `100ms` | First wait between retries |

## Examples

```bash
quicbaas embedding generate "Hello, world" --provider ollama
quicbaas embedding generate "search query" --input-type query
quicbaas embedding batch '["text1", "text2"]'
quicbaas embedding batch '[{"id":"doc1","text":"Hello"}]' --output json
quicbaas embedding batch @texts.json
quicbaas embedding providers --include-unavailable
quicbaas embedding provider info voyage
quicbaas embedding provider set-default voyage
quicbaas embedding cache stats --output json
```
