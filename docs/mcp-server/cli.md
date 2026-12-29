# MCP Server — CLI

> **Status: NORMATIVE** · Last verified: 2026-12-23
> Every verb and flag, with runnable examples. Feature folder: `docs/mcp-server/`.

Speak the **Model Context Protocol** to a QuicBaaS server from the CLI.

## The MCP endpoint

The daemon serves MCP over HTTPS at `/mcp` on its own listener,
`server.mcp.port` (default `11443`). It is a separate port from REST, gRPC
and QUIC, not a path on any of them. The listener starts when
`server.mcp.enabled` is `true`, which is the default:

```yaml
server:
  mcp:
    enabled: true
    port: 11443
```

Point `--address` at this host and port, never at the REST port and never at
the Unix socket. The REST port answers `404`; a node with
`server.mcp.enabled: false` has nothing listening on the MCP port, so the
connection is refused. See [troubleshooting a 404](#troubleshooting-a-404).

## Why a bridge

MCP hosts such as Claude Code, Claude Desktop and opencode do not dial HTTP.
They spawn a child process and speak JSON-RPC 2.0 over its stdin and stdout.
`quicbaas mcp serve --stdio` is that child process. It relays each JSON-RPC
message between the host's pipe and the server.

The bridge has no tool registry of its own. Tools, the sealed-window gate and
authorization all live in the daemon. The host negotiates directly with the
server and sees the server's real tools.

## Subcommands

| Command | Description |
|---------|-------------|
| `serve --stdio` | Bridge an MCP host's stdio pipe onto a QuicBaaS server |
| `tools` | Call `tools/list` and print the server's reply |
| `call <tool> [--args JSON]` | Call `tools/call` for one tool |

## Flags

| Flag | Applies to | Default | Meaning |
|------|------------|---------|---------|
| `--stdio` | `serve` | | Serve JSON-RPC over stdin and stdout; required |
| `--args` | `call` | no arguments | Tool arguments as a JSON object |
| `--address` | all | the CLI's Unix socket, which this group refuses | MCP endpoint, `host:port`; `QUICBAAS_CLIENT_ADDRESS` or `client.address` in the configuration file sets it too |
| `--transport` | all | `mcp` for this group | Transport; `grpc`, `rest`, `quic`, `unix`, `mcp` or `embedded` |
| `--timeout` | all | `30s` | Timeout for each request |
| `--tls` | all | `false` | No effect in this group: a `host:port` address is always dialled over HTTPS |
| `--tls-ca` | all | `certs/ca-chain.crt` in the data directory if it exists, else the system roots | CA certificate that signs the server certificate |
| `--tls-cert`, `--tls-key` | all | | Client certificate and key for mTLS |
| `--log-file` | all | stderr | Append logs to this file |

Every verb in this group speaks MCP, so the group selects the `mcp`
transport unless `--transport` is given. An explicit `--transport` wins; if
it cannot carry MCP, the command fails instead of switching protocols.

Authentication and TLS use the same material as every other CLI command: the
stored platform token plus `--tls-ca`, `--tls-cert` and `--tls-key`.

## quicbaas mcp serve

```bash
quicbaas mcp serve --stdio --address quicbaas.example.com:11443
```

Register it with Claude Code (user scope, mTLS):

```bash
claude mcp add quicbaas -s user -- \
  quicbaas mcp serve --stdio --address quicbaas.example.com:11443 \
  --tls --tls-ca /path/to/server-ca.crt \
  --tls-cert /path/to/agent.crt --tls-key /path/to/agent.key
```

Or with any MCP host in `.mcp.json`:

```json
{
  "mcpServers": {
    "quicbaas": {
      "command": "quicbaas",
      "args": ["mcp", "serve", "--stdio", "--address", "quicbaas.example.com:11443"]
    }
  }
}
```

Behaviour:

- Runs until stdin reaches EOF or the process gets `SIGINT` or `SIGTERM`.
- Requests are forwarded on one session. A transport failure becomes a
  JSON-RPC error (`-32603`) for that request only, so one bad call cannot
  desynchronize the stream.
- A request with no `method` gets `-32600` (`missing method`).
- Notifications (messages with a `method` and no `id`), including the host's
  `notifications/initialized`, are forwarded. They take no reply, so a
  notification the server rejects is reported on stderr.
- A message with neither `id` nor `method` is ignored, with a note on stderr.
- The host's `initialize` opens the session. If the server ends the session
  later, the bridge replays the host's last successful `initialize` and
  `notifications/initialized` once, then retries the request. If there is no
  `initialize` to replay, or the replay fails, the request gets the original
  error; the bridge never loops.
- Only JSON-RPC is written to stdout. Logs go to stderr, or to `--log-file`.

## quicbaas mcp tools / call

```bash
export QUICBAAS_CLIENT_ADDRESS=quicbaas.example.com:11443
quicbaas mcp tools
quicbaas mcp call quicbaas_readiness
quicbaas mcp call quicbaas_kv_get --args '{"entityType":"user","id":1}'
```

Each invocation opens its own MCP session: `initialize`, then
`notifications/initialized`, then the request. `--args` must be a JSON
object; anything else is refused before a request is sent
(`--args must be a JSON object: ...`). The result is printed as indented
JSON; a result that is not JSON is printed as it is.

## Errors

| Message | Cause |
|---------|-------|
| `MCP initialize failed: ...` | The session could not be opened; often the wrong port or MCP is off (see below) |
| `the mcp commands need an MCP HTTP endpoint, but --address is the Unix socket ...` | `--address` starts with `/` or ends in `.sock`; pass `--address host:port` |
| `--args must be a JSON object: ...` | `--args` is not a JSON object |
| `the mcp commands require the MCP transport, but --transport is ...` | `--transport` names a transport that cannot carry MCP |

## Troubleshooting a 404

A `404` has two causes:

- **MCP is not served at this address.** The port belongs to another HTTP
  listener, for example REST. Every request, including
  `initialize`, gets `404 page not found`. `tools` and `call` print it as
  `MCP initialize failed: ...`. The bridge returns it as the JSON-RPC error
  for the host's `initialize`.
- **No live session.** A request other than `initialize` without a valid
  `Mcp-Session-Id`. The CLI verbs and the bridge handle this themselves.

With `server.mcp.enabled: false` there is no `404`: nothing listens on the
MCP port and the connection is refused.

Tell the two causes apart by sending `initialize` directly:

```bash
curl -sS -i --cacert server-ca.crt --cert agent.crt --key agent.key \
  -H 'Content-Type: application/json' \
  -H 'Accept: application/json, text/event-stream' \
  -d '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2024-11-05","capabilities":{},"clientInfo":{"name":"curl","version":"0"}}}' \
  https://quicbaas.example.com:11443/mcp
```

A `200` with an `Mcp-Session-Id` header means the endpoint is correct. A
`404 page not found` means another listener answered: check the port against
`server.mcp.port`. A refused connection means no listener: check
`server.mcp.enabled`.

## Related

- `quicbaas channel serve` is a different stdio MCP process. It answers the MCP
  handshake only: it pushes no events and does not bridge to the server's
  tools. See [the channel command](../orchestration/architecture.md#the-channel-command).
- `--transport mcp` on any other command group sends that command's SDK call
  as an MCP tool call.
