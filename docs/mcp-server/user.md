# MCP Server — User Guide

> **Status: NORMATIVE** · Last verified: 2026-12-23
> Task-oriented guide to connecting an AI assistant to QuicBaaS over the Model
> Context Protocol. Feature folder: `docs/mcp-server/`.

MCP lets an AI assistant call QuicBaaS operations as tools. Each tool has a
name and an argument schema the assistant can read. A default build registers
491 QuicBaaS tools (496 with RAG); the server's own `qrdb_*` tools are served
alongside them.

## Prerequisites

- A server with the MCP listener on. It is on by default, on port `11443`:

  ```yaml
  server:
    mcp:
      enabled: true
      port: 11443
  ```

  The environment variables `QUICBAAS_SERVER_MCP_ENABLED` and
  `QUICBAAS_SERVER_MCP_PORT` override these two keys. The development
  profile turns the listener off.
- TLS. The MCP listener serves HTTPS only.
- A credential: the CLI's stored platform token, or an mTLS client
  certificate. Log in over REST or gRPC; MCP refuses the login tools. See
  [`../oauth2-oidc/user.md`](../oauth2-oidc/user.md).

## First run

```bash
# List every registered tool with its argument schema.
quicbaas mcp tools --address quicbaas.example.com:11443

# Call one.
quicbaas mcp call quicbaas_readiness --address quicbaas.example.com:11443
quicbaas mcp call quicbaas_scheduler_v1_SchedulerService_ListJobs --address quicbaas.example.com:11443
```

`--args` takes a JSON object shaped by the tool's `inputSchema`, which
`quicbaas mcp tools` prints. Read it there rather than guessing.

## Common tasks

### Connect an assistant

An MCP host (Claude Code, Claude Desktop, opencode) spawns
`quicbaas mcp serve --stdio`, which relays its messages to the server:

```bash
claude mcp add quicbaas -s user -- \
  quicbaas mcp serve --stdio --address quicbaas.example.com:11443 \
  --tls --tls-ca /path/to/server-ca.crt \
  --tls-cert /path/to/agent.crt --tls-key /path/to/agent.key
```

The bridge:

- forwards every request and notification to the server, so the host talks
  to the server directly;
- uses the same credentials and TLS flags as every other CLI command;
- reopens the session once if the server ends it;
- runs until stdin closes or the process is stopped.

See [`cli.md`](cli.md#quicbaas-mcp-serve) for the flags and a `.mcp.json`
example.

### Call a tool with arguments

```bash
quicbaas mcp call quicbaas_iam_user_get --address quicbaas.example.com:11443 \
  --args '{"tenant_id":"acme","user_id":"30001"}'
```

The result is printed as indented JSON. A failed call prints an error with a
code; the codes are listed in [api.md](api.md#tool-error-codes).

### Give an assistant narrow access

1. Create a dedicated identity with the narrowest role that covers the task.
2. Connect the assistant with that identity's credential.
3. Call a tool the role should not allow and confirm it is refused with
   `-32003`.

Every call is checked against the tool's permission, and a tool with no
permission is refused. The tool list is not filtered: the assistant sees
every tool name, including ones it may not call. Containment is the
permission check on each call.

Two tools need only an authenticated caller and no permission:
`quicbaas_liveness` and `quicbaas_readiness`. `qrdb_health` needs
`admin:health`. A request with no credential at all gets `401`.

### Keep a record of what an agent did

Turn on audit logging. For an autonomous agent, the audit trail is the record
of what it did. See [`../audit-logging/user.md`](../audit-logging/user.md).

## Troubleshooting

| Symptom | Likely cause |
|---|---|
| `404 page not found` | `--address` is the port of another HTTP listener, not the MCP port. See [troubleshooting a 404](cli.md#troubleshooting-a-404). |
| Connection refused | Nothing listens there: `server.mcp.enabled` is `false`, the port is wrong, or the node booted sealed and is not unsealed yet. |
| `the mcp commands need an MCP HTTP endpoint, but --address is the Unix socket ...` | Pass `--address host:port` of the MCP listener. |
| HTTP `401` before `initialize` | No credential, or the server does not accept it. Send a bearer token in `Authorization: Bearer`, or an mTLS client certificate. |
| A call fails with `-32003` | The caller lacks the tool's permission, or the call crosses tenants. |
| A call fails with `-32012` | The arguments do not match the tool's `inputSchema`, or tenant or user context is missing. |
| A call fails with `-32006` while the barrier is sealed | Only allowlisted tools answer while sealed. Unseal the barrier. |
| `quicbaas_login_begin` or `quicbaas_login_finish` is refused | MCP refuses them. Log in over REST or gRPC. |
| `--args must be a JSON object: ...` | `--args` is not a JSON object. |
| The bridge exits at once | stdin reached EOF. An MCP host must spawn it and hold the pipe open. |
| The daemon will not start and names a `bind_address` key | The REST, gRPC and MCP listeners must use the same bind host. Set the same `bind_address` on each. |

## What this feature does not do

- **It does not add capabilities.** Every tool fronts a feature documented on
  its own pages.
- **It does not mirror the REST surface.** Some routes have no tool.
- **It is not a second authorization engine.** Decisions come from the same
  policy decision point as every other transport.
- **It does not own go-xkms's key, PIV and FIDO2 tools.** go-xkms's module
  serves them and go-xkms documents them: see
  [Key Management — API](https://github.com/automate-the-things/go-xkms/blob/main/docs/key-management/api.md).
