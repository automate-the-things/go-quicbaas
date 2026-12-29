# Data Services — CLI

> **Status: NORMATIVE** · Last verified: 2026-12-23
> Every verb and flag, with runnable examples. Feature folder: `docs/data-services/`.

Two command groups work on QuicBaaS entities: `quicbaas data` (put, get,
delete, list, query) and `quicbaas txn` (compare-and-swap transactions).
The CLI has no `database` command group: no verb creates, lists or drops a
tenant database. Database management is go-qrdb's; see go-qrdb's
[Databases CLI](https://github.com/automate-the-things/go-qrdb/blob/main/docs/databases/cli.md).

## Global flags

These are flags of the root command and apply to every verb.

| Flag | Default | Meaning |
|---|---|---|
| `--address` | `$HOME/quicbaas.sock` | Server address: a Unix socket path or `host:port`. Also `QUICBAAS_CLIENT_ADDRESS` or the config key `client.address`. |
| `--transport` | `unix` | `grpc`, `rest`, `quic`, `unix`, `mcp` or `embedded` |
| `--timeout` | `30s` | Command timeout |
| `--tenant` | the system tenant | Tenant ID for multi-tenant operations |
| `--tls` | `false` | Enable TLS |
| `--tls-ca` | `<data-dir>/certs/ca-chain.crt` when it exists | TLS CA certificate file |
| `--tls-cert`, `--tls-key` | — | Client certificate and key, for mTLS |
| `--config` | `$HOME/.quicbaas.yaml` | Config file |
| `--data-dir` | `./data` | Data directory |
| `--log-level`, `--log-file`, `--fips` | `info`, stderr, `false` | Logging and FIPS mode |

## `quicbaas data`

Flags of every `data` verb:

| Flag | Default | Meaning |
|---|---|---|
| `--output` | `table` | `json`, `yaml`, `table` or `raw` |
| `--consistency` | `linearizable` | `strong`, `linearizable`, `eventual` or `local` (`local` and `stale` are read as `eventual`) |
| `--max-retries` | `3` | Accepted, but no `data` verb uses it |
| `--retry-backoff` | `100ms` | Accepted, but no `data` verb uses it |

A `<key>` that is a decimal number is the entity ID. Any other key is
hashed (FNV-1a) to a numeric ID, so `get` must be given the same key
string `put` was given.

### `data put <type> <key> [value]`

Stores a value. With no `value` argument, the value is read from stdin.
`--json` checks that the value is valid JSON before it is sent.

```bash
quicbaas data put user 123 '{"name":"John Doe","email":"john@example.com"}'
quicbaas data put user 123 --json < user.json
quicbaas data put user 123 '{"name":"John"}' --consistency strong
```

### `data get <type> <key>`

```bash
quicbaas data get user 123
quicbaas data get user 123 --output json
quicbaas data get user 123 --output raw > user.json
```

### `data delete <type> <key>`

Asks for confirmation first. `-y`, `--yes` skips the prompt.

```bash
quicbaas data delete user 123
quicbaas data delete user 123 --yes
```

### `data list <type>`

| Flag | Default | Meaning |
|---|---|---|
| `--limit` | `100` | Maximum items to return |
| `--cursor` | — | Cursor from the previous page |

```bash
quicbaas data list user --limit 50
quicbaas data list user --cursor "<cursor from the previous page>"
```

### `data query <type>`

Finds entities whose stored JSON has a top-level field equal to a value.
It reads every entity of the type; no index has to exist.

| Flag | Default | Meaning |
|---|---|---|
| `--index` | — | Name of the JSON field (required) |
| `--value` | — | Value to match (required) |
| `--limit` | `100` | Must be given as `0`: the query service serves no paging, and every transport refuses another value |

```bash
quicbaas data query user --index email --value "john@example.com" --limit 0
```

`data query` uses the Query service, which the `rest`, `quic` and `mcp`
transports do not reach (see [API](api.md#quicbaasquery-sdk-package-sdkgoclientquery)).
Use the default `unix` transport, `grpc` or `embedded`.

## `quicbaas txn`

Builds a compare-and-swap transaction and sends it as one REST request.

| Flag | Default | Meaning |
|---|---|---|
| `--rest` | `https://localhost:8443` | REST address (URL or `host:port`). Also `QUICBAAS_CLIENT_TRANSACTION_REST` or the config key `client.transaction_rest`. |
| `--tls` | `false` | Use `https` when `--rest` has no scheme. In this group it takes the place of the global `--tls`. |

| Verb | Arguments | Effect |
|---|---|---|
| `compare` | `<entity-type> <id> <target> <operator> [value]` | Adds a condition. `target` is `version`, `value` or `exists`; `operator` is `equal`, `not_equal`, `greater`, `less`, `greater_equal` or `less_equal`. A `version` value is an integer, a `value` value is JSON; `exists` takes no value. `id` must be a number. |
| `success` | `<operation> <entity-type> <id> [data]` | Adds an operation run when every condition holds. `operation` is `put` (JSON `data` required), `delete` or `get`. |
| `failure` | `<operation> <entity-type> <id> [data]` | Adds an operation run when a condition fails. |
| `execute` | — | Sends the transaction to `POST <rest>/v1/transaction` and prints whether it succeeded. Refused when there is no success or failure operation. |
| `reset` | — | Clears the conditions and operations. |
| `show` | — | Prints the conditions and operations. |

The transaction is held in the memory of one `quicbaas` process, and each
shell command is a new process that starts with none. Running `txn compare`, `txn
success` and `txn execute` as separate shell commands therefore sends
nothing: `execute` finds no operations. `execute` also posts to
`/v1/transaction`, while the server serves the transaction route at
`POST /api/v1/transaction`, and it sends no bearer token. To run a
transaction, send `POST /api/v1/transaction` with the REST API. The SDK's
transaction client reaches the service only on the embedded transport (see
[API](api.md#quicbaastransaction-sdk-package-sdkgoclienttransaction)).
