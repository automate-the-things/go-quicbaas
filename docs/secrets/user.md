# Secrets — User Guide

> **Status: NORMATIVE** · Last verified: 2026-12-27
> Storing and reading secrets, in the order you do it.

QuicBaaS stores secrets encrypted under the server's seal, keeps every version unless
`secrets.versioning.max_versions` sets a limit, and scopes each secret to the
tenant that wrote it: two tenants can use the same path and get separate
secrets.

## Prerequisites

- A running QuicBaaS server. The secrets engine is always on, but it
  refuses to store or read a secret until the server has a configured seal:
  `seal.enabled: true` and a `seal.strategy` other than `none` (see
  [engineering.md](engineering.md)).
- The `quicbaas` command. By default it talks to the server's Unix socket at
  `$HOME/quicbaas.sock`; use `--address` (or `QUICBAAS_CLIENT_ADDRESS`) and
  `--transport` to reach it another way.
- A session from `quicbaas auth login`, for a user who holds the permissions for the task:
  `secrets:write` to store and change, `secrets:read` to read and watch,
  `secrets:list` to list, `secrets:delete` to delete. Dynamic secrets use the
  `dynamic_secrets:*` permissions listed in [api.md](api.md#dynamic-secrets).

## First run

```bash
quicbaas secrets put database/prod --data username=admin --data password=s3cret
quicbaas secrets get database/prod
quicbaas secrets get-prefix database/
```

`get` prints the latest version; add `--output json` for the full record.
`quicbaas secrets list` prints the paths of all your secrets, up to `--limit`.

## Common tasks

### Store a file or a single value

```bash
quicbaas secrets put tls/ca --from-file ca.pem
quicbaas secrets put providers/token --from-stdin     # prompts without echo
```

### Read an older version and roll back

```bash
quicbaas secrets versions database/prod
quicbaas secrets get database/prod --version 2
quicbaas secrets rollback database/prod --version 2
```

A rollback writes the old data as a new version. It removes no version unless
`secrets.versioning.max_versions` is set; then the oldest versions beyond that
limit are pruned.

### Change a value

```bash
quicbaas secrets rotate database/prod --data password=n3w
```

### Turn a secret off and on

```bash
quicbaas secrets disable database/prod
quicbaas secrets enable database/prod
```

### Delete

```bash
quicbaas secrets delete database/prod               # soft delete
quicbaas secrets delete database/prod --permanent   # cannot be recovered
quicbaas secrets destroy database/prod              # the same as --permanent
```

### Read or watch everything under a prefix

```bash
quicbaas secrets get-prefix apps/myapp/
quicbaas secrets watch apps/ --timeout 60s
```

### Write secrets to files for an application

```bash
quicbaas secrets fetch apps/myapp/ --output-dir /secrets --format env
```

`--format file` (the default) writes one file per key with mode `0600`.

### Choose an algorithm

You do not need to: the seal encrypts every stored secret. The API accepts an
algorithm name per secret and records it, but it does not change how the value
is stored; see [api.md](api.md#encryption-options).

### Get a short-lived credential

```bash
quicbaas dynamic-secrets role create app-token --generator-type credential \
  --default-ttl 1h --max-ttl 24h
quicbaas dynamic-secrets generate app-token --output json
```

See [dynamic-secrets.md](dynamic-secrets.md) for how leases expire, renew and
are revoked.

## Troubleshooting

| Symptom | Cause and fix |
|---|---|
| `put` refuses the command | Give exactly one of `--data`, `--from-stdin` or `--from-file`, with a non-empty value. |
| "secrets require a configured seal" (REST `412`) | The server has no seal. Set `seal.enabled: true` and a `seal.strategy` other than `none`, and restart it. |
| Reading a secret answers `403` although you hold `secrets:read` | The secret is disabled; run `quicbaas secrets enable <path>`. |
| `rotate` asks for a flag | `--data` is required. |
| `403` or a cross-tenant error | The token lacks the permission, or `--tenant` / `X-Tenant-ID` names another tenant. You can only act in your own tenant. |
| `get-prefix`, `watch`, `fetch` or `destroy` refused with `--transport rest` | REST through the CLI does not offer these; use the default transport or `grpc`. |
| `watch` refused with `--transport mcp` | Use the default transport or `grpc`. |
| Secret not found | Paths are per tenant; check `--tenant` and the exact path with `list`. |
| `generate` shows `<redacted …>` | Add `--reveal`, or use `--output json`. |
| A dynamic-secrets request answers `503` | Dynamic secrets are not configured on this server. |

## See also

- [cli.md](cli.md): every verb and flag
- [api.md](api.md): REST, gRPC, MCP and SDK
- [architecture.md](architecture.md): how secrets are encrypted and stored
- [engineering.md](engineering.md): configuration
