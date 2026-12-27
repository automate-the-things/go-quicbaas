# Ollama — CLI

> **Status: NORMATIVE** · Last verified: 2026-12-23

The `quicbaas ollama` commands. They accept only `--transport grpc` and refuse the
CLI's default transport, `unix`. For `--address`, `--tenant` and the other global
flags see [the multiprotocol CLI page](../multiprotocol-api/cli.md).

## Verbs

| Verb | Argument | Flags |
|---|---|---|
| `health` | none | `--full-check` |
| `models` (alias `list`) | none | `--prefix`, `--list` / `-l` |
| `model` | the model name | none |
| `embed` | the text | `--model` |
| `embed-batch` | none | `--texts` (required), `--model` |

`--texts` is a JSON array of strings. There is no `model info` verb: write `quicbaas ollama model NAME`.

## Flags of the group

| Flag | Default | Purpose |
|---|---|---|
| `--output` | `table` | `table`, `json` or `yaml` |
| `--tls` | `false` | Use TLS |
| `--tls-cert`, `--tls-key` | none | Client certificate and key files |
| `--tls-ca` | none | CA certificate file |
| `--max-retries` | `3` | Number of retries |
| `--retry-backoff` | `100ms` | First wait between retries |

## Examples

```bash
quicbaas ollama health --transport grpc --address kms.example.com:9443 --tls
quicbaas ollama models --prefix nomic --transport grpc --address kms.example.com:9443 --tls
quicbaas ollama model nomic-embed-text --transport grpc --address kms.example.com:9443 --tls
quicbaas ollama embed-batch --texts '["one", "two"]' --transport grpc --address kms.example.com:9443 --tls
quicbaas ollama embed "Hello, world" --output json --transport grpc --address kms.example.com:9443 --tls
```

The table output of `embed` shows the first five values of the vector. Use
`--output json` for all of them.
