# Credentials — CLI

> **Status: NORMATIVE** · Last verified: 2026-12-27
> Every verb and flag, with runnable examples. Feature folder: `docs/credentials/`.

`quicbaas credential` manages named credentials. Every verb calls
`Security().Credentials()` on the transport chosen with `--transport`, so each
verb works on REST, gRPC, QUIC, MCP, the Unix socket and the embedded
transport. The service behind it is go-qrdb's; see [api.md](api.md).

Certificates are issued with `quicbaas ca`, not with this command; see
[certificate-authority/cli.md](../certificate-authority/cli.md).

## Verbs

| Verb | SDK call | Purpose |
|------|----------|---------|
| `submit <name> --value <v>` | `CredentialSubmit` | Set a value, with no version history |
| `list [--output table\|json]` | `CredentialList` | List credential names; values are never shown |
| `rotate <name> --value <v> [--grace <dur>] [--output table\|json]` | `CredentialRotate` | Replace the value and keep the previous version for a grace period |
| `retrieve <name> [--version N]` | `CredentialRetrieveVersion` | Print the current value, or a version still in its grace period |
| `versions <name> [--output table\|json]` | `CredentialListVersions` | Show the current version and every version still in its grace period |
| `delete <name>` | `CredentialDelete` | Delete the credential |
| `gc <name>` | `CredentialGCExpired` | Remove the versions whose grace period has elapsed |

Store, plain retrieve and the active strategy (`CredentialStore`,
`CredentialRetrieve`, `CredentialStrategy`) have no verb; use the SDK or
another transport.

Every verb takes exactly one `<name>` argument except `list`.

## Connection flags

The root flags choose the server and the transport:

| Flag | Default | Description |
|------|---------|-------------|
| `--transport` | `unix` | `grpc`, `rest`, `quic`, `unix`, `mcp` or `embedded` |
| `--address` | the default Unix socket path | Unix socket path or `host:port` |
| `--timeout` | `30s` | Deadline of each call |
| `--tls`, `--tls-ca`, `--tls-cert`, `--tls-key` | off | TLS and client certificate |
| `--tenant` | the system tenant | Tenant of the call |

## submit

```bash
quicbaas credential submit my-key --value s3cr3t
```

| Flag | Default | Description |
|------|---------|-------------|
| `--value <string>` | none, required | Credential value |

Output: `credential "my-key" submitted`.

Under the `manual` strategy, submit releases any caller waiting to retrieve
the name, and a name that already has a value is refused. Under the
`barrier` strategy the value is stored through the barrier and replaces the
current one. Submit keeps no previous version; use `rotate` for that.

## list

```bash
quicbaas credential list
quicbaas credential list --output json
```

| Flag | Default | Description |
|------|---------|-------------|
| `--output <format>` | `table` | `table` or `json` |

Table output is one name per line, or `(no credentials)`. JSON output is
`{"names": [...]}`.

## rotate

```bash
quicbaas credential rotate my-key --value newSecret --grace 24h
```

| Flag | Default | Description |
|------|---------|-------------|
| `--value <string>` | none, required | New value |
| `--grace <duration>` | `0` | How long the previous version stays readable, as a Go duration (`30s`, `5m`, `24h`). `0` wipes it at once. Fractions of a second are dropped, so a value below `1s` counts as `0`. |
| `--output <format>` | `table` | `table` or `json` |

Table output:

```
rotated my-key: previous v1 -> new v2 (previous version retrievable until 2026-05-26T14:32:11Z)
```

The part in parentheses is left out when there is no grace period. Rotating
a name that does not exist yet creates version 1.

## retrieve

```bash
quicbaas credential retrieve my-key             # current value
quicbaas credential retrieve my-key --version 2 # version 2
```

| Flag | Default | Description |
|------|---------|-------------|
| `--version <uint>` | `0` | Version to read; `0` is the current version |

Output is the value alone, followed by a newline, so it can be piped.

## versions

```bash
quicbaas credential versions my-key
```

| Flag | Default | Description |
|------|---------|-------------|
| `--output <format>` | `table` | `table` or `json` |

Table output, metadata only:

```
VERSION    CURRENT   CREATED                   GRACE-UNTIL
2          yes       -                         -
1          no        2026-05-25T14:32:11Z      2026-05-26T14:32:11Z
```

The current version has no `CREATED` time. For an earlier version, `CREATED`
is the time of the rotation that replaced it.

An empty history prints `(no versions)`.

## delete

```bash
quicbaas credential delete my-key
```

Output: `credential "my-key" deleted`.

Under the `manual` strategy this removes the earlier versions too. Under the
`barrier` strategy it removes the current value only: a version still in its
grace period stays readable with `retrieve --version` until the grace period
ends, and a later `rotate` of the name continues the version numbers.

## gc

```bash
quicbaas credential gc my-key
```

Output: `reaped 2 expired version(s)`.

An expired version cannot be read even before `gc` removes it.

## Errors

| Error | When |
|-------|------|
| `CredentialNameRequiredError` | `<name>` is empty or only spaces |
| `CredentialValueRequiredError` | `submit` or `rotate` without `--value` |
| Not found | The name, or the version, does not exist or its grace period has elapsed |
| Already exists | `submit` of a name that already has a value, under the `manual` strategy |
| Invalid argument | A negative `--grace` |
| Unavailable | The node is sealed |
| Permission denied | The caller lacks the verb's `credentials:*` permission ([api.md](api.md)) |

## Examples

Rotate a database password and drain the old one:

```bash
NEW_PASSWORD=$(openssl rand -base64 24)
quicbaas credential rotate db-password --value "$NEW_PASSWORD" --grace 24h
# after every reader uses the new value
quicbaas credential gc db-password
```

Read a value into a shell variable:

```bash
DB_PASSWORD=$(quicbaas credential retrieve db-password)
```
