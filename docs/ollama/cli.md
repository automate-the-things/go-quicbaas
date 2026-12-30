# Ollama — CLI

> **Status: NORMATIVE** · Last verified: 2026-12-23

The `quicbaas ollama` commands. They accept only `--transport grpc` and refuse the
CLI's default transport, `unix`. For `--address` and the other global flags see
[the multiprotocol CLI page](../multiprotocol-api/cli.md).

These commands send neither the stored login nor `--tenant`. A server with
`security.require_authz: true`, which is the default, therefore refuses each of
them with `authentication required for gRPC method`. With such a server use
[the REST routes or the MCP tools](api.md).

## Verbs

| Verb | Argument | Flags |
|---|---|---|
| `health` | none | `--full-check` |
| `models` (alias `list`) | none | `--prefix`, `--list` / `-l` |
| `model` | the model name | none |
| `embed` | the text | `--model` |
| `embed-batch` | none | `--texts` (required), `--model` |

`--prefix` and `--full-check` have no effect: the server does not read them.
`--texts` is a JSON array of strings. There is no `model info` verb: write `quicbaas ollama model NAME`.

## Flags of the group

| Flag | Default | Purpose |
|---|---|---|
| `--output` | `table` | `table`, `json` or `yaml` |
| `--tls` | `false` | Use TLS; required, with `--tls-ca` or with a client certificate and key |
| `--tls-cert`, `--tls-key` | none | Client certificate and key files |
| `--tls-ca` | none | CA certificate file |
| `--max-retries` | `3` | Number of retries |
| `--retry-backoff` | `100ms` | First wait between retries |

## Examples

```bash
quicbaas ollama health --transport grpc --address kms.example.com:9443 --tls --tls-ca ca.pem
quicbaas ollama models --transport grpc --address kms.example.com:9443 --tls --tls-ca ca.pem
quicbaas ollama model nomic-embed-text --transport grpc --address kms.example.com:9443 --tls --tls-ca ca.pem
quicbaas ollama embed-batch --texts '["one", "two"]' --transport grpc --address kms.example.com:9443 --tls --tls-ca ca.pem
quicbaas ollama embed "Hello, world" --output json --transport grpc --address kms.example.com:9443 --tls --tls-ca ca.pem
```

The table output shows the first five values of the vector for `embed`, and the
first three of each vector for `embed-batch`. Use `--output json` for all of them.
