# Secrets — CLI

> **Status: NORMATIVE** · Last verified: 2026-12-27
> The `quicbaas secrets` and `quicbaas dynamic-secrets` commands, their flags
> and the transports each one works on.

## Global flags

Every command inherits these root flags (`cmd/quicbaas/main.go`).

| Flag | Default | Meaning |
|---|---|---|
| `--config` | `$HOME/.quicbaas.yaml` | Config file |
| `--transport` | `unix` | `grpc`, `rest`, `quic`, `unix`, `mcp` or `embedded` |
| `--address` | `$HOME/quicbaas.sock`, or `QUICBAAS_CLIENT_ADDRESS` | Server address or socket path |
| `--timeout` | `30s` | Request timeout |
| `--tenant` | the caller's own tenant | Tenant to act in |
| `--tls`, `--tls-ca`, `--tls-cert`, `--tls-key` | off | Client TLS |
| `--log-level` | `info` | Log level |
| `--log-file` | stderr | Log file |
| `--data-dir` | `./data` | Data directory |
| `--fips` | off | FIPS mode |
| `--tracing-enabled` | off | Trace the command |
| `--tracing-exporter`, `--otlp-endpoint`, `--tracing-service-name` | see `--help` | Where traces go |

The bearer token is the session token that `quicbaas auth login` stores. The
CLI does not read a token from `QUICBAAS_TOKEN`.

On a server without a configured seal, every verb that reads or writes a secret
fails with "secrets require a configured seal" ([api.md](api.md#errors)).
`delete`, `destroy` and `versions` still work.

## quicbaas secrets

`secrets` adds `--output` (`table`, `json` or `yaml`; default `table`).

| Verb | Flags | Does |
|---|---|---|
| `put <path>` | `--data KEY=VALUE` (repeatable), `--from-stdin`, `--from-file <file>`, `--ttl <duration>` | Stores a new version. Give exactly one of `--data`, `--from-stdin` or `--from-file`; an empty value is refused. `--data` pairs are stored as one JSON object; the other two store the raw bytes. `--from-stdin` reads one hidden line from a terminal. After the `--ttl` the secret is no longer returned; its record stays until it is deleted. |
| `get <path>` | `--version <n>` (0 = latest) | Prints a secret |
| `get-prefix <prefix>` | `--include-data` (default true), `--limit` (default 100), `--cursor` | Prints the secrets under a prefix, up to the limit. `--cursor` continues after the page that returned it |
| `list` | `--prefix`, `--limit` (default 100), `--cursor` | Lists secret paths, up to the limit. `--cursor` continues after the page that returned it |
| `delete <path>` | `--permanent`, `--all-versions` | Deletes a secret; without `--permanent`, `rollback` can bring it back |
| `destroy <path>` | none | Deletes permanently |
| `versions <path>` | none | Lists versions |
| `rollback <path>` | `--version <n>` (required) | Makes an old version current as a new version |
| `rotate <path>` | `--data KEY=VALUE` (required, repeatable) | Stores new data as a new version |
| `enable <path>` | none | Sets the status to enabled |
| `disable <path>` | none | Sets the status to disabled |
| `watch <prefix>` | `--timeout <duration>` (0 = until Ctrl+C) | Prints changes under a prefix as they happen |
| `fetch <prefix>` | see below | Writes the secrets under a prefix to files |

`fetch` is meant for init containers and sidecars. It reads up to 1000
secrets.

| Flag | Default | Meaning |
|---|---|---|
| `--output-dir`, `-o` | `/secrets` | Directory to write to |
| `--format`, `-f` | `file` | `file` (one file per key), `env` (one `.env` file) or `json` (one JSON file) |
| `--keys` | all | Comma-separated keys to write |
| `--create-dirs` | `true` | Create the output directory |
| `--file-mode` | `0600` | File mode |
| `--dir-mode` | `0700` | Directory mode |
| `--flatten` | `false` | Write every key at the output directory root |
| `--strip-prefix` | `true` | Drop the prefix from the written paths |

The CLI has no verb for Ensure or for rotation policies; use the API
([api.md](api.md)).

`secrets` also declares `--tls`, `--cert`, `--key`, `--ca` and `--auth` (default
`token`). No verb reads them, and `--tls` hides the root `--tls` under
`secrets`. Use the root `--tls-ca`, `--tls-cert` and `--tls-key`.

### Transports for `secrets`

`secrets` picks the transport from `--transport` only; an `https://` or
`quic://` address does not change it.

| `--transport` | How the verbs reach the server | Verbs refused |
|---|---|---|
| `unix` (default), `grpc`, `embedded` | gRPC client at `--address` | none |
| `rest` | REST API through the SDK | `get-prefix`, `watch`, `fetch`, `destroy`, and `delete` with `--permanent` or `--all-versions` |
| `mcp` | MCP tool calls | `watch` |
| `quic` | REST over HTTP/3 | see the note below |

With `--transport quic`, `put`, `get`, `list`, `delete`, `destroy`, `enable` and
`disable` work. `versions`, `rollback`, `rotate`, `get-prefix`, `fetch` and
`watch` fail: they call paths the server does not serve.

With `--transport rest`, `list` returns every page: it ignores `--limit` and
refuses `--cursor`. With `--transport mcp`, `delete` ignores `--all-versions`;
use `--permanent`.

### Examples

```bash
quicbaas secrets put database/prod --data username=admin --data password=s3cret
quicbaas secrets put tls/ca --from-file ca.pem
quicbaas secrets get database/prod --output json
quicbaas secrets get database/prod --version 2
quicbaas secrets get-prefix database/ --include-data=false
quicbaas secrets rollback database/prod --version 2
quicbaas secrets watch apps/ --timeout 60s
quicbaas secrets fetch apps/myapp/ --output-dir /secrets --format env
```

## quicbaas dynamic-secrets

Alias `dynsec`. It adds `--output` (`table`, `json` or `yaml`; default
`table`). Every verb calls the SDK dynamic-secrets client on the active
transport, and needs the permission listed in
[api.md](api.md#dynamic-secrets). The lease rules are in
[dynamic-secrets.md](dynamic-secrets.md).

| Verb | Flags | Does |
|---|---|---|
| `role create <name>` | `--generator-type` (required), `--config key=value` (repeatable), `--default-ttl` (required), `--max-ttl` (required) | Creates a role |
| `role get <name>` | none | Prints a role |
| `role list` | `--prefix` | Lists roles |
| `role delete <name>` | none | Deletes a role |
| `generate <role>` | `--ttl` (0 = the role default), `--reveal` | Generates a credential and its lease |
| `lease renew <lease-id>` | `--increment` (0 = the server default) | Renews a lease |
| `lease revoke <lease-id>` | none | Revokes a lease |
| `lease list` | `--prefix` | Lists leases |

Table output of `generate` prints `<redacted — pass --reveal or use --output
json>` in place of each credential value unless `--reveal` is given. JSON and
YAML output always carry the values.

```bash
quicbaas dynamic-secrets role create app-token --generator-type credential \
  --default-ttl 1h --max-ttl 24h
quicbaas dynamic-secrets generate app-token --ttl 30m --output json
quicbaas dynamic-secrets lease renew <lease-id> --increment 1h
quicbaas dynamic-secrets lease revoke <lease-id>
```

### Errors

| Error | When |
|---|---|
| `DynamicSecretsArgRequiredError` | The name, role or lease-id argument is missing or blank |
| `DynamicSecretsFlagInvalidError` | A flag value is missing, negative or contradictory |
| `DynamicSecretsConfigFormatError` | A `--config` value is not `key=value` |

Server errors are listed in [api.md](api.md#errors).

## See also

- [api.md](api.md): every capability on every transport
- [user.md](user.md): tasks
