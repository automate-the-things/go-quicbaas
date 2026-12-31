# RAG — CLI

> **Status: NORMATIVE** · Last verified: 2026-12-23

The `quicbaas rag` commands. They work over every SDK transport; for `--address`,
`--transport` and the other global flags see
[the multiprotocol CLI page](../multiprotocol-api/cli.md).

## `rag query <text>`

| Flag | Default | Purpose |
|---|---|---|
| `--namespace` | required | Vector namespace to search |
| `--top-k` | `10` | Number of hits to read |
| `--max-tokens` | `4000` | Limit of the context |
| `--min-score` | `0.7` | Lowest similarity; `0` keeps every hit |
| `--model` | the server's | Model that embeds the question |
| `--template` | `markdown` | `markdown`, `json`, `xml` or `plain` |
| `--include-citations` | `false` | Add the sources |

```bash
quicbaas rag query "How do I set up logging?" --namespace docs
quicbaas rag query "What is the schema?" --namespace docs --top-k 20 --min-score 0.4
quicbaas rag query "List the endpoints" --namespace docs --include-citations --output json
```

## `rag context`

| Flag | Default | Purpose |
|---|---|---|
| `--results` | required | JSON file with the results |
| `--max-tokens` | `4000` | Limit of the context |
| `--template` | `markdown` | As for `query` |
| `--truncation` | `smart` | `smart`, `hard` or `none` |
| `--include-citations` | `false` | Add the sources |

The values in `metadata` must be strings, also the line numbers:

```json
[
  {
    "content": "func Setup() { ... }",
    "score": 0.92,
    "metadata": {"file_path": "log/setup.go", "language": "go", "start_line": "10", "end_line": "25"}
  }
]
```

```bash
quicbaas rag context --results results.json --template plain --truncation hard
```

## Flags of the group

| Flag | Default | Purpose |
|---|---|---|
| `--output` | `table` | `table`, `json` or `yaml` |
| `--tls` | `false` | Use TLS |
| `--tls-cert`, `--tls-key` | none | Client certificate and key files |
| `--tls-ca` | none | CA certificate file |

The CLI has no verb that stores, lists or deletes RAG documents. Load the texts as
[vectors](../vector/cli.md).
