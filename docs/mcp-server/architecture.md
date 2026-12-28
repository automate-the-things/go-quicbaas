# MCP Server — Architecture

> **Status: NORMATIVE** · Last verified: 2026-12-23
> Design and boundaries of the Model Context Protocol surface. Feature folder:
> `docs/mcp-server/`.

## The problem

An AI assistant that calls a backend needs a tool list it can enumerate,
argument schemas it can fill, and authorization that is not an admin token.
MCP is the protocol for that. This feature puts QuicBaaS operations on it.

An assistant given a generic HTTP client and a bearer token has the whole API
and no schema, so every call it makes is a guess. MCP tools give it names and
schemas instead.

## The shape chosen

**One tool per capability, registered in a server-side registry, named from
explicit tables.**

The MCP server is go-qrdb's: a `mark3labs/mcp-go` Streamable HTTP server at
`/mcp` on `server.mcp.port`. QuicBaaS does not run its own MCP listener. It
registers tools on go-qrdb's server through its API module
(`pkg/apimodule`, `RegisterMCP`). See
[go-qrdb API server](https://github.com/automate-the-things/go-qrdb/blob/main/docs/api-server/architecture.md)
for the server itself.

`pkg/api/mcp/` holds the registry. Each tool is a `ToolDefinition` with a
`Name`, a `Description` and a JSON-Schema `InputSchema`. `ModuleTools()`
returns the tools QuicBaaS registers: 491 in a default build, 496 with the
`rag` build tag. It leaves out two groups:

- tools go-qrdb already serves under the same name (`qrdbNativeDuplicateTools`);
- `xkms.*` tools other than `xkms.ca.*`, which go-xkms's module serves.

Registered names are made MCP-safe: every character outside
`[A-Za-z0-9_-]` becomes `_`, so `xkms.ca.getBundle` is served as
`xkms_ca_getBundle`.

The SDK picks a tool name with `ToolName(service, method)` in
`sdk/go/transport/mcp`. It is not a pure derivation from service and method.
It first consults explicit tables (IAM, orchestrator, accounts, SSH, dynamic
secrets, PIV, FIDO2, projects, SDLC, agents, parameter store, Ollama, health,
cache, prompts, policy documents, crypto and object transfer), because those
tools are named after the operation, not the RPC. When the tables miss, it
applies a rule per service, and a service with no rule of its own gets
`quicbaas_<service>_<snake_case_method>`; see
[`engineering.md`](engineering.md#tool-naming-the-rule-and-its-exceptions). A server-side test checks that
every name the SDK can emit is registered.

### Alternatives rejected

- **Derive every tool name mechanically.** The derived names read backwards
  for resource-shaped operations, and RPC names would have to be chosen for
  how they render as tools.
- **Expose one generic `call_api` tool.** It gives the model no schema, which
  is the value of the protocol.
- **Proxy MCP to REST.** The tool set is not the route set. Some tools compose
  more than one call, and some routes should not be tools.

## Authorization

- **Authentication** is done by go-qrdb's shared authentication middleware,
  the same one REST, gRPC, QUIC and the Unix socket use. A caller presents a
  bearer token or a verified mTLS client certificate. The resolved identity is
  bound into every tool call's context.
- **There is an HTTP-layer gate.** With authentication on, a request that no
  authenticator accepts is answered `401` before the MCP server reads it, so
  not even `initialize` or `tools/list` reaches an anonymous caller.
- **Authorization is per tool and default deny.** `MCPToolPermissions()` gives
  go-qrdb's registry each tool's permission (`resource:action`, from
  `pkg/api/mcp/authz_qrdb.go`). A tool with no permission is refused. A
  permission reserved for the Security Officer is checked a second time, in
  `pkg/apimodule`, against the system Security Officer role.
- **Public tools.** QuicBaaS registers `quicbaas_liveness` and
  `quicbaas_readiness` as identity-gated, so any authenticated caller may call
  them with no permission check. `publicTools` in `pkg/api/mcp/authz.go` also
  names `qrdb_health`, but go-qrdb serves that tool, and its registration asks
  for `admin:health`.
- **Login is refused on MCP.** `quicbaas_login_begin` and
  `quicbaas_login_finish` have no permission, so they are denied. Log in over
  REST or gRPC.
- **`tools/list` is not filtered.** Every authenticated caller sees every
  registered tool. Each call is still authorized on its own.
- **The endpoint is session-based.** Every request other than `initialize`
  carries the `Mcp-Session-Id` the server issued, or it is answered `404`. This
  is protocol state, not authorization; see
  [`cli.md`](cli.md#troubleshooting-a-404).
- **Sealed barrier.** While the barrier is sealed, `tools/call` admits only
  tools on the sealed-window allowlist (`sealedwindow.MCPAllowlist`, shared
  with REST, gRPC and QUIC). Others fail with tool error `-32006`. The gate
  runs after authentication and authorization, so it admits nobody those two
  refuse. A node that boots sealed has no MCP listener until the unseal.

The SDK client skips its own login step for the names in `publicTools` and for
`quicbaas_login`, `quicbaas_login_begin` and `quicbaas_login_finish`.

## Component boundaries

- **`pkg/api/mcp/`** — the registry, tool definitions, permissions
  (`authz.go`, `authz_qrdb.go`), tool errors (`tool_error.go`) and the sealed
  window gate (`sealed_window.go`).
- **`pkg/apimodule/`** — registers the tools and their permissions on
  go-qrdb's MCP server.
- **`sdk/go/transport/mcp/`** — the client transport: `ToolName`, the
  per-subsystem request and response transformers, and the JSON-RPC calls.
- **`cmd/quicbaas/mcp.go`** — the CLI: `serve` (a stdio bridge), `tools` and
  `call`.
- **Every other feature** owns its own tools. The tool files live in
  `pkg/api/mcp/` for registration, but the capability is the feature's.

## Data flow

```
MCP client (assistant, or `quicbaas mcp call`)
  │  JSON-RPC over Streamable HTTP, TLS
  ▼
go-qrdb MCP server (/mcp)
  │  authentication (401 if none)
  ├─ tools/list ──► every registered tool
  ▼
tools/call
  │  per-tool permission (public tools: identity only)
  │  sealed-window check
  ▼
QuicBaaS handler ──► the same service layer REST and gRPC reach
```

MCP is one more door into one service layer, not a parallel implementation.
A capability that behaves differently over MCP than over REST is a defect.

## Trust boundaries

- **The public tool set** is `quicbaas_liveness` and `quicbaas_readiness`.
  Every addition is an access-control decision.
- **Tool descriptions and schemas are read by a model.** They are
  instructions to an agent. Treat their wording as part of the security
  surface.
- **The tool list is not a containment mechanism.** Every authenticated
  caller sees every tool name. Containment is the per-tool permission check.

## What this feature does not do

- **It does not define capabilities.** Every tool fronts something another
  feature owns.
- **It is not a second authorization engine.** Decisions come from the same
  PDP as every other transport ([`../authorization/`](../authorization/architecture.md)).
- **It does not expose the whole REST surface.** Some routes have no tool.
- **It registers no MCP resources and no prompts.**
