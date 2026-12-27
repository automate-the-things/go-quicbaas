# Vector — CLI

> **Status: NORMATIVE** · Last verified: 2026-12-23
> The `quicbaas vector` command. Its short name is `vec`.

The command uses the global connection flags of
[the CLI](../multiprotocol-api/cli.md), such as `--transport` and `--address`. The default
transport is the local Unix socket. `admin export` and `admin import` work over
gRPC and the Unix socket only. A namespace name is an argument, not a flag. No
command asks for confirmation. Some flags have no effect on some transports; see
[Transport differences](#transport-differences).

## Namespaces

| Command | Flags (default) |
|---|---|
| `namespace create <name>` | `--dimension` (required), `--index-config key=value`, `--metadata key=value` |
| `namespace list` | `--prefix`, `--limit` (100) |
| `namespace info <name>` | none |
| `namespace delete <name>` | none |

`namespace create` has no flag for the metric; the namespace uses L2 distance,
or cosine distance when it is created with `--transport mcp`.

## Vectors

| Command | Flags (default) |
|---|---|
| `upsert <namespace> <vector-id>` | `--vector "0.1,0.2"` (required), `--metadata key=value` |
| `batch-upsert <namespace>` | `--file` (required): a JSON array of objects with `id`, `vector` and `metadata` |
| `get <namespace> <vector-id>` | `--include-vector` (true), `--include-metadata` (true) |
| `list <namespace>` | `--limit` (100), `--page-token`, `--include-vectors` (false), `--include-metadata` (true) |
| `update-metadata <namespace> <vector-id>` | `--metadata key=value`, `--metadata-json`, `--merge` (true), `--replace` (false) |
| `delete <namespace> <vector-id>` | none |
| `batch-delete <namespace> [vector-id...]` | `--file`: one ID per line, used in place of the arguments |

## Search

| Command | Flags besides the common ones |
|---|---|
| `search similar <namespace>` | `--vector` (required), `--ef-search` (100), `--min-score` (0) |
| `search by-id <namespace> <vector-id>` | `--ef-search` (100), `--min-score` (0) |
| `search hybrid <namespace>` | `--vector` (required), `--filter key=value`, `--filter-op`, `--rerank`, `--ef-search` (100), `--min-score` (0) |
| `search by-metadata <namespace>` | `--filter key=value` (required), `--filter-op` (AND), `--limit` (100), `--offset` (0) |

All have `--include-vectors` (false) and `--include-metadata` (true). The first
three have `--k` (10), the number of results. The server ignores
`--ef-search`, `--filter-op` and `--rerank`: every filter must match, and
results are not reranked. `--min-score` is the largest distance to return.

## Index

| Command | Flags (default) |
|---|---|
| `index stats <namespace>` | none |
| `index rebuild <namespace>` | `--async`, `--index-config key=value` with `m`, `ef_construction` or `ef_search` |
| `index progress <operation-id>` | `--namespace` |

## Administration

| Command | Flags (default) |
|---|---|
| `admin export <namespace>` | `--output`, `-o` (standard output), `--format` (json), `--compression` none or gzip, `--batch-size` (1000) |
| `admin import <namespace>` | `--input`, `-i` (required), `--format` (json), `--overwrite` (false) |
| `admin compact <namespace>` | `--async`, `--timeout` (5m) |
| `admin progress` | `--operation-id`, `--namespace`, `-n` |

`admin import` reads the file that `admin export` writes without compression. It
has no flag for a gzip file: decompress the file first. Keep `--batch-size` at
1000 or less: with more, the export stops after the first 1000 vectors and
reports no error.

## Transport differences

| Transport | Difference |
|---|---|
| REST, QUIC | `list` returns the first 100 vectors without their numbers, whatever `--limit`, `--page-token` and `--include-vectors` say |
| REST, QUIC | `namespace list` ignores `--prefix` |
| REST, QUIC | `update-metadata` always replaces all metadata, also with `--merge` |
| MCP | `search hybrid`, `search by-metadata`, `admin compact` and `admin progress` fail |
| MCP | IDs are stored in another form: a vector written over MCP is not found by its ID over another transport, and the reverse |
