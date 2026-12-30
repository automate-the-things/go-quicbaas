# Go SDK — CLI

> **Status: NORMATIVE** · Last verified: 2026-12-23

The Go SDK has no CLI of its own. The `quicbaas` command is a consumer of the
SDK: `createSDKClient` in `cmd/quicbaas/client.go` builds an SDK client from
the root flags, and the command groups make their calls through it.

- **The connection flags are SDK client settings.** The root flags
  `--transport`, `--address`, `--tls`, `--tls-ca`, `--tls-cert`, `--tls-key`,
  `--timeout` and `--tenant` map onto the SDK's functional
  options, which fill `transport.Config`. [engineering.md](engineering.md) says what each setting
  does.

  | Flag | Default |
  |------|---------|
  | `--transport` | `unix` (one of `grpc`, `rest`, `quic`, `unix`, `mcp`, `embedded`) |
  | `--address` | `$HOME/quicbaas.sock` (a Unix socket path, a URL or `host:port`) |
  | `--timeout` | `30s` |
  | `--tls` | `false` |
  | `--tls-ca`, `--tls-cert`, `--tls-key` | empty; the CA is looked up in the data directory when not set |
  | `--tenant` | the system tenant |

- **Without `--transport` the address picks the transport.** `http://` and
  `https://` select REST, `quic://` QUIC and `mcp://` MCP; a path or a `.sock`
  file selects the Unix socket; any other `host:port` selects gRPC.
- **`--transport embedded` runs the stack in-process.** There is no server and
  no socket; the same SDK uses a different `transport.Transport`
  implementation.
- **A transport error at the command line is an SDK error.** The retry
  policy and the error types come from the SDK (`sdk/go`), not from the
  command.

The full flag reference is
[`../multiprotocol-api/cli.md`](../multiprotocol-api/cli.md). A feature
with commands of its own lists them in its own `cli.md`.
