# Data Services — User Guide

> **Status: NORMATIVE** · Last verified: 2026-12-23
> Task-oriented usage, in the order tasks are done. Feature folder: `docs/data-services/`.

Data services store entities: a JSON value under an entity type and a
numeric ID, in the caller's tenant. QuicBaaS reaches them from the
`quicbaas` command line, the REST API, gRPC, QUIC, MCP, the Unix socket
and the embedded Go SDK. The storage, the databases and the entity DAO
belong to go-qrdb; see go-qrdb's
[Key-Value guide](https://github.com/automate-the-things/go-qrdb/blob/main/docs/key-value/user.md)
and [Databases guide](https://github.com/automate-the-things/go-qrdb/blob/main/docs/databases/user.md).

## Prerequisites

- A running QuicBaaS server.
- The `quicbaas` command. By default it connects to the Unix socket
  `$HOME/quicbaas.sock`; give another address with `--address` and a
  transport with `--transport`.
- A caller with the permissions for the task: `kv:put`, `kv:get` and
  `kv:delete` for single entities, `kv:list` to list a type (`kv:get` on
  REST, `kv:range` on MCP), `kv:range` for queries, `batch:execute` for batches and `transaction:execute` for
  transactions.

## First run

```bash
quicbaas data put user 123 '{"name":"John Doe","email":"john@example.com"}'
quicbaas data get user 123
quicbaas data list user
quicbaas data delete user 123 --yes
```

`user` is the entity type and `123` the entity ID.

## Common tasks

### Store a value from a file

```bash
quicbaas data put user 123 --json < user.json
```

`--json` checks that the value is valid JSON before it is sent.

### Read a value as plain JSON

```bash
quicbaas data get user 123 --output raw > user.json
```

`--output` is `table` (the default), `json`, `yaml` or `raw`.

### Page through a type

```bash
quicbaas data list user --limit 50
quicbaas data list user --limit 50 --cursor "<cursor from the previous page>"
```

### Find entities by a field

```bash
quicbaas data query user --index email --value "john@example.com" --limit 0
```

`--index` names a top-level field of the stored JSON. `--limit 0` is
needed: a query with a limit is refused, and the default is 100.

### Use another tenant or server

```bash
quicbaas --tenant acme --transport grpc --address <host:port> data get user 123
```

### Use the data services from Go

Build a client with the SDK's `NewClient(address, options...)`. Its
`QRDBData()` returns go-qrdb's KV, batch, transaction, MVCC, collection
and index clients on the client's transport. Its `DataStore()` returns
a key-value store; pass it to `NewDAO` to get a typed entity DAO. The
DAO is go-qrdb's. Every call and its permission is in the
[API reference](api.md).

## Troubleshooting

| Symptom | Cause and fix |
|---|---|
| `get` finds nothing after `put user alice ...` | A key that is not a number is hashed to a numeric ID. Read it back with the same key string, not with a number. |
| `data query` is refused because of its limit | Give `--limit 0`. |
| `data query` fails on `--transport rest`, `quic` or `mcp` | Those transports do not reach the query service. Use `unix` (the default), `grpc` or `embedded`. |
| `quicbaas txn execute` reports no operations | The transaction lives in the memory of one process, so steps run as separate shell commands are lost. Send `POST /api/v1/transaction` with the REST API. See the [CLI reference](cli.md#quicbaas-txn). |
| The CLI cannot connect | Check that the server is running and that `--address` and `--transport` match a listener it serves. Over TCP, give `--tls` and `--tls-ca` when the listener uses TLS. |
| A call is refused as not permitted | The caller lacks the permission listed under Prerequisites for the task. |

## Related

- [CLI reference](cli.md)
- [API reference](api.md)
- [Architecture](architecture.md)
