# MCP Server — API

> **Status: NORMATIVE** · Last verified: 2026-12-23
> The capability on every transport, with permissions. Feature folder: `docs/mcp-server/`.

Model Context Protocol (MCP) interface for AI agent integration.

## Overview

MCP lets AI assistants call QuicBaaS operations as tools, over JSON-RPC 2.0.

- **Streamable HTTP over TLS.** The tools are served by go-qrdb's unified MCP
  server, on the daemon's own MCP listener at `/mcp`. The listener starts only
  when `server.mcp.enabled` is `true`; it listens on `server.mcp.port`. A
  node that boots with a sealed barrier starts it after the unseal. The
  embedded node binds its REST, gRPC and MCP listeners on one host: each
  enabled listener uses its `bind_address` or else `server.host`, and they
  must all resolve to the same host. If they do not, the daemon refuses to
  start (the error names the first disagreeing `bind_address` key). To move
  MCP to another interface, set the same `bind_address` on every enabled
  listener.
- **stdio only through the CLI bridge.** An MCP host that spawns a child
  process (Claude Desktop, Claude Code, opencode) runs
  `quicbaas mcp serve --stdio`, which relays each message to the HTTP
  listener. See [`cli.md`](cli.md).
- **Tools only.** QuicBaaS registers tools on go-qrdb's MCP server: 491
  tools in a default build, 496 when built with the `rag` tag. It registers
  no MCP resources and no prompts. go-qrdb also serves its own `qrdb_*`
  tools on the same endpoint; see
  [go-qrdb API server](https://github.com/automate-the-things/go-qrdb/blob/main/docs/api-server/architecture.md).

## Capabilities by transport

MCP is itself a transport. The other transports of each tool's operation are
documented on that feature's own API page.

| Capability | REST | gRPC | QUIC | MCP | Unix socket | Embedded SDK | Permission |
|------------|------|------|------|-----|-------------|--------------|------------|
| Open a session | MISSING | MISSING | MISSING | `initialize` at `/mcp` | MISSING | `mcp.New(cfg, opts...)`; the session opens on the first `Request` | Authenticated caller |
| List tools | MISSING | MISSING | MISSING | `tools/list` | MISSING | `Transport.CallRPC(ctx, "tools/list", nil)`, after an `initialize` | Authenticated caller |
| Call a tool | MISSING | MISSING | MISSING | `tools/call` | MISSING | `Transport.Request(ctx, service, method, req)`, or `Transport.CallRPC(ctx, "tools/call", params)` | The tool's permission; the two public probes need none |
| Relay stdio to the HTTP endpoint | MISSING | MISSING | MISSING | `quicbaas mcp serve --stdio` | MISSING | MISSING | As for each relayed request |
| Protected-resource metadata | `GET /.well-known/oauth-protected-resource` | MISSING | MISSING | MISSING | MISSING | MISSING | Public |

The SDK package is `github.com/jeremyhahn/go-quicbaas/sdk/go/transport/mcp`.
`mcp.ToolName(service, method)` gives the tool that `Request` calls.
`CallRPC` sends the method as written and does no handshake: send
`initialize` through it first.

## Authorization

Every request carries an identity: a bearer token in
`Authorization: Bearer <token>`, or a verified mTLS client certificate.

Each `tools/call` is authorized against the tool's qrdb permission
(resource and action). The decision is default deny: a tool with no permission
mapping is refused, and so is a caller that lacks the mapped permission. A
permission reserved for the Security Officer is refused to every other
caller, whatever their role grants.

**Public tools.** Two tools need no permission:

- `quicbaas_liveness` — liveness probe
- `quicbaas_readiness` — readiness probe

`qrdb_health` is served by go-qrdb and needs `admin:health`.

Public tools still need an authenticated caller. With authentication on,
go-qrdb's MCP server answers a request that carries no credential with
`401` before `initialize`. `tools/list` is not filtered per principal: an
authenticated caller is shown every registered tool, and each call is
authorized on its own. See
[what an assistant can and cannot see](user.md#give-an-assistant-narrow-access).

`quicbaas_login_begin` and `quicbaas_login_finish` are refused on MCP (see
[`engineering.md`](engineering.md#public-tools)); log in over REST or gRPC.

**Tools refused to everyone.** These tools are listed but have no permission
mapping, so every call gets `-32003`: the two login tools, the
`quicbaas_mfa_*` tools, `quicbaas_iam_federation_beginlogin`,
`quicbaas_iam_federation_handlecallback`,
`quicbaas_iam_federation_createprovider`,
`quicbaas_iam_federation_updateprovider`,
`quicbaas_iam_identity_linkidentity`,
`quicbaas_iam_identity_unlinkidentity`,
`quicbaas_iam_identity_listuseridentities`,
`quicbaas_iam_gdpr_deletion_process`, `quicbaas_iam_gdpr_export_generate`
and `quicbaas_iam_gdpr_export_request`.

**Sealed barrier.** While the barrier is sealed, an authorized `tools/call`
for a tool outside the sealed-window allowlist fails with tool error
`-32006`. The caller must still authenticate, and authorization runs first.
`initialize`, `tools/list` and `ping` are not gated. The allowlist comes from
the same table as the REST, gRPC and QUIC ones and holds barrier and ceremony
tools; `quicbaas_liveness` and `quicbaas_readiness` are not on it.

## Architecture

```
AI assistant (MCP host)
       |
       | stdio (quicbaas mcp serve --stdio)   or   Streamable HTTP over TLS
       |
go-qrdb unified MCP server  (/mcp on server.mcp.port)
       |
       | authentication, authorization per tool, then dispatch
       |
QuicBaaS tool handlers (pkg/api/mcp) and go-qrdb's own tools
```

## Transports

### HTTP (Streamable HTTP over TLS)

```yaml
server:
  mcp:
    enabled: true
    port: 11443
    # bind_address: 192.0.2.5   # optional; must match the REST and gRPC bind host
```

To bind on an interface other than `server.host`, give every enabled listener
the same `bind_address`:

```yaml
server:
  rest:
    bind_address: 192.0.2.5
  grpc:
    bind_address: 192.0.2.5
  mcp:
    enabled: true
    port: 11443
    bind_address: 192.0.2.5
```

The listener's settings:

| Key | Env | Default | Meaning |
|-----|-----|---------|---------|
| `server.mcp.enabled` | `QUICBAAS_SERVER_MCP_ENABLED` | `true` | Start the MCP listener |
| `server.mcp.port` | `QUICBAAS_SERVER_MCP_PORT` | `11443` | Listener port, 1 to 65535 |
| `server.mcp.bind_address` | | `server.host` | Listener host; must match the REST and gRPC bind host |
| `server.mcp.authorization.enabled` | | `true` | Serve `GET /.well-known/oauth-protected-resource` on the REST listener; `404` when `false` |
| `server.mcp.authorization.resource_uri` | | | `resource` in the metadata |
| `server.mcp.authorization.authorization_servers` | | the built-in IAM OIDC issuer | `authorization_servers` in the metadata |
| `server.mcp.authorization.resource_documentation` | | | `resource_documentation` in the metadata |

The metadata follows RFC 9728 and lists the scopes `openid`, `mcp:tools`,
`mcp:resources`, `mcp:admin`, `agent:runtime:spawn`, `agent:runtime:prompt`
and `agent:runtime:status`. The keys `server.mcp.authorization.require_https_redirects`
and `server.mcp.dynamic_registration.*` are accepted but have no effect.
The development profile and the embedded configuration turn the MCP
listener off.

A session starts with `initialize`; the reply carries an `Mcp-Session-Id`
header that every later request in the session sends back.

```bash
curl -sS -i --cacert server-ca.crt --cert agent.crt --key agent.key \
  -H 'Content-Type: application/json' \
  -H 'Accept: application/json, text/event-stream' \
  -d '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2024-11-05","capabilities":{},"clientInfo":{"name":"curl","version":"0"}}}' \
  https://quicbaas.example.com:11443/mcp
```

A `404 page not found` means an HTTP server answered there, but not the MCP
listener; see
[troubleshooting a 404](cli.md#troubleshooting-a-404).

### stdio (CLI bridge)

```bash
quicbaas mcp serve --stdio --address quicbaas.example.com:11443
```

The bridge forwards every request and notification verbatim and
uses the CLI's stored credentials and TLS material. See
[connecting an assistant](user.md#connect-an-assistant).

## JSON-RPC Protocol

### Request Format

```json
{
  "jsonrpc": "2.0",
  "id": 2,
  "method": "tools/call",
  "params": {
    "name": "quicbaas_readiness",
    "arguments": {}
  }
}
```

`arguments` is a JSON object whose shape is the tool's `inputSchema`, as
`tools/list` returns it (`quicbaas mcp tools` prints it).

### Tool Errors

A tool that fails returns a `tools/call` result with `isError: true`, a
message in its text content, and a numeric code in its structured content:

```json
{
  "jsonrpc": "2.0",
  "id": 2,
  "result": {
    "isError": true,
    "content": [{"type": "text", "text": "..."}],
    "structuredContent": {"code": -32003}
  }
}
```

## MCP Methods

| Method | Description |
|--------|-------------|
| `initialize` | Open an MCP session and exchange capabilities |
| `ping` | Liveness of the session |
| `tools/list` | List the registered tools |
| `tools/call` | Call one tool |

## Available Tools

The names below are the names a client calls. A name written `prefix_*` is a
family: every served tool whose name starts with that prefix. Each tool's
arguments are in its `inputSchema` from `tools/list`.

### Health

- `qrdb_health` — go-qrdb node health, served by go-qrdb (`admin:health`)
- `quicbaas_liveness` — liveness probe (public)
- `quicbaas_readiness` — readiness probe (public)

### Data

- `qrdb_put`, `qrdb_get`, `qrdb_delete`, `qrdb_list` — go-qrdb's own
  key-value store by string key, served by go-qrdb
- `quicbaas_kv_*` — entity get, put, delete and list
- `quicbaas_batch_*` — batch put, get, delete and execute
- `quicbaas_transaction` — atomic compare-and-swap transaction
- `quicbaas_query` — query through secondary indexes
- `quicbaas_scan_index` — full index scan
- `quicbaas_aggregate` — aggregate over entities
- `quicbaas_cache_*` — cache statistics, configuration and clearing
- `qrdb_ts_*` — time series write, query and retention, served by go-qrdb
- `qrdb_vector_*` — vector namespaces, upsert and similarity search, served
  by go-qrdb
- `quicbaas_vector_*` — vector search, statistics, health and administration
- `quicbaas_object_*` — object storage, backends, policies, quotas and
  administration

The KV tools (`quicbaas_kv_put`, `quicbaas_kv_get`, `quicbaas_kv_delete`,
`quicbaas_kv_list`) call the same KV service as REST and gRPC, so the service builds the
canonical key from the caller's tenant. Their arguments:

| Argument | Type | Required | Description |
|----------|------|----------|-------------|
| `entityType` | string | yes | Entity type |
| `id` | integer or decimal string | yes, except list | Entity ID (uint64); a decimal string carries an ID above 2^53 exactly |
| `shardID` | integer | no | Target shard; `0` (default) lets the service route |
| `timeout_ms` | integer | get only | Read timeout in milliseconds; `0` (default) uses the service default |
| `data` | base64 string | put only | Entity bytes, standard base64 |
| `expectedVersion` | integer or decimal string | put and delete only | Conditional write, described below |
| `pageSize` | integer | list only | Entries per page; default 100 |
| `pageToken` | string | list only | Token from the previous page |
| `tenant_id` | string | no | Tenant the call targets; any tenant but the caller's own is refused |

The tools take no consistency argument: a get reads at the service's
default consistency. `id` and `version` in answers are JSON numbers written
in full; a client that reads numbers as doubles loses precision above 2^53.
A missing entity is a resource-not-found tool error (code `-32004`), never
a result; any other service failure is a tool error with its own code.

`quicbaas_kv_put` and `quicbaas_kv_delete` take an optional `expectedVersion`. When it is given, the write is applied only if the key's current version equals it; a key that does not exist has version 0, so `expectedVersion` 0 means create-only. On a mismatch the call fails with a resource-conflict tool error and nothing changes. When it is omitted, the write is unconditional. `quicbaas_kv_get` returns the key's current version, read together with the value, so a caller can read a key and pass that version back as `expectedVersion`. A successful conditional put returns the new version, `expectedVersion` + 1.

go-qrdb's `qrdb_put`, `qrdb_get`, `qrdb_delete` and `qrdb_list` are different
tools: they take a string `key` (`prefix` for the list) and, for the put, a
base64 `value`. They have no `entityType`, `id` or `expectedVersion`.

### Cluster and operations

- `quicbaas_cluster_status` — cluster status
- `quicbaas_get_leader` — shard leader
- `quicbaas_add_node`, `quicbaas_remove_node` — shard membership
- `quicbaas_replace_node`, `quicbaas_upgrade_node` — not implemented; every
  valid call is refused
- `quicbaas_create_shard` — create a shard
- `quicbaas_rebalance_cluster`, `quicbaas_rebalance_status` — rebalance and
  its progress
- `quicbaas_migrate_data`, `quicbaas_migration_progress` — not implemented;
  every valid call is refused
- `quicbaas_backup_*` — create, list, restore, verify and delete backups
- `quicbaas_fleet_*` — fleet nodes and placement declarations
- `quicbaas_registry_watch` — service registry watch (long poll)

### Identity, sessions and access

- `quicbaas_logout` — end the caller's session
- `quicbaas_login_begin`, `quicbaas_login_finish` — registered, but refused on
  MCP (see [Authorization](#authorization))
- `quicbaas_introspecttoken` — token introspection
- `quicbaas_iam_*` — IAM: users, roles, policies, tenants, apps, sessions,
  federation, identities, impersonation, audit, GDPR, WebAuthn credentials
  and admin assignments
- `quicbaas_mfa_*` — MFA enrolment, challenges and backup codes; registered,
  but refused on MCP
- `quicbaas_pep_*` — policy enforcement point checks
- `quicbaas_role_revoke` — revoke a role from a user
- `qrdb_role_*` — go-qrdb roles: create, delete, list, assign
- `qrdb_user_*` — go-qrdb user lookups and user authentication factors
- `qrdb_tenant_*` — tenant barrier, quotas and entitlements
- `qrdb_credential_*` — service credentials: submit, rotate, versions

### Barrier and ceremonies

- `qrdb_barrier_*` — barrier status, seal, unseal, enable encryption and
  recovery keys
- `qrdb_ceremony_*` — key ceremonies and officer enrolment
- `quicbaas_ceremony_list_officers` — list ceremony officers

### Keys, secrets and certificates

- `quicbaas_kms_*` — KMS keys, policies, rotation, safety and backends
- `quicbaas_crypto_*` — encrypt, decrypt, sign, verify, hash, HMAC, random and
  data keys
- `quicbaas_secrets_*` — secrets store, versions, rotation and watch
- `quicbaas_certificate_*` — certificate issuance, signing, revocation and
  verification
- `quicbaas_trust_*` — trust store: AIA import, cross-signed roots, DANE
- `xkms_ca_*` — the embedded CA: bundle, certificate, sign CSR, issue,
  revoke, CRL and revocation check

The other xkms key, PIV, PIN and FIDO2 tools are go-xkms's own MCP surface,
served by go-xkms's module and documented there:
[Key Management — API](https://github.com/automate-the-things/go-xkms/blob/main/docs/key-management/api.md).

### AI and orchestration

- `quicbaas_ollama_*` — Ollama health, models and embeddings
- `quicbaas_rag_index_*` — RAG indexing (see
  [RAG](../rag/api.md))
- `quicbaas_orchestrator_*` — orchestrator jobs, workflows, sessions, tasks,
  runners, backends and cost
- `quicbaas_task_*` — task artifacts
- `quicbaas_policy_documents_*` — a tenant's signed policy documents (put, get)

## Derived Tools

The node also serves one tool for every unary gRPC method of the services its
module registers, derived by go-qrdb from the method. The tool's name is the
full method name with its leading `/` dropped and every `.` and `/` written
as `_` (`/quicbaas.account.v1.AccountService/GetAccount` is
`quicbaas_account_v1_AccountService_GetAccount`). Its arguments are the
request message in protobuf JSON form, its result is the response message in
the same form, and it is authorized by the method's declared permission, as
the method is on gRPC.

These services are reached over MCP only through their derived tools:

- `quicbaas.account.v1.AccountService` — agent accounts and their sessions
- `quicbaas.agents.v1.AgentCatalogService` — agent definitions and pools
- `quicbaas.attestation.v1.AttestationService` — attestation, endorsements and reference values
- `quicbaas.dynamicsecrets.v1.DynamicSecretsService` — dynamic secret roles and leases
- `quicbaas.embedding.v1.EmbeddingService` — embedding providers, generation and cache
- `quicbaas.messaging.v1.MessagingService` — messaging channels, publish and subscribe
- `quicbaas.objectstorage.v1.ObjectStorageAdmin` — object storage backends, garbage collection, repair and statistics
- `quicbaas.project.v1.ProjectService` — projects and their fleet node roles
- `quicbaas.rag.v1.RAGService` — RAG query and context building
- `quicbaas.sdlc.v1.SDLCService` — forge bindings, onboarding, issues, delivery, the reviewer setting and the SDLC worker image
- `quicbaas.scheduler.v1.SchedulerService` — scheduler jobs, remote runs, nodes and placements
- `quicbaas.ssh.v1.SSHService` — SSH keys, authorized keys and known hosts
- `quicbaas.registry.v1.RegistryService` — service registry: register, renew, deregister and resolve
- `quicbaas.services.v1.ServicesService` — the service plane: deploy, redeploy, undeploy, start, stop, resume and restart a tenant's signed services
- `quicbaas.parameterstore.v1.ParameterStore` — the parameter store
- `quicbaas.prompt.v1.PromptService` — the prompt store

## Examples

### Initialize

Request:
```json
{
  "jsonrpc": "2.0",
  "id": 1,
  "method": "initialize",
  "params": {
    "protocolVersion": "2024-11-05",
    "capabilities": {},
    "clientInfo": {"name": "example", "version": "0"}
  }
}
```

The reply's `capabilities` advertises `tools`.

### Readiness

```bash
curl -sS --cacert server-ca.crt --cert agent.crt --key agent.key \
  -H 'Content-Type: application/json' \
  -H 'Accept: application/json, text/event-stream' \
  -H "Mcp-Session-Id: $SESSION" \
  -d '{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"quicbaas_readiness","arguments":{}}}' \
  https://quicbaas.example.com:11443/mcp
```

Or through the CLI, which opens the session itself:

```bash
quicbaas mcp call quicbaas_readiness
```

## Error Codes

### Standard JSON-RPC Errors

| Code | Name | Description |
|------|------|-------------|
| -32700 | Parse Error | Invalid JSON |
| -32600 | Invalid Request | Invalid JSON-RPC format |
| -32601 | Method Not Found | Unknown method |
| -32602 | Invalid Params | Invalid parameters |
| -32603 | Internal Error | Server error; also the tool error code for a failure with no closer class |

### Tool Error Codes

A failed tool call carries one of these in `structuredContent.code`:

| Code | Name | Meaning |
|------|------|---------|
| -32001 | AuthenticationRequired | The call has no authenticated caller |
| -32003 | PermissionDenied | Forbidden, cross-tenant or system-keyspace access |
| -32004 | ResourceNotFound | The target does not exist |
| -32005 | ResourceConflict | Conflicting state |
| -32006 | ServiceUnavailable | The backing service is not available (not wired, no leader, quorum lost, storage, circuit open), or the barrier is sealed |
| -32007 | RequestTimeout | Timeout or deadline exceeded |
| -32008 | ResourceExhausted | Quota or rate limit |
| -32009 | PreconditionFailed | A precondition does not hold |
| -32010 | OperationNotAllowed | The operation is not allowed in this state |
| -32011 | OperationCanceled | The call was canceled |
| -32012 | InvalidInput | Invalid or missing arguments, tenant or user context |
| -32013 | AlreadyExists | The target already exists |
| -32014 | Unimplemented | The operation is not implemented |

A request with no valid credential is refused with HTTP `401` before any
JSON-RPC processing (see [Authorization](#authorization)).

## Security

- Bearer tokens or mTLS client certificates identify the caller; see
  [Authorization](#authorization).
- Every tool call is authorized per tool against its qrdb permission, default
  deny.
- The listener serves TLS only; use `https://` URLs.

## See Also

- [CLI](cli.md) — `quicbaas mcp serve --stdio`, `tools`, `call`
- [User guide](user.md) — connecting an assistant and what it can see
- [Engineering](engineering.md) — registering tools, public tools, transport
- [Architecture](../multiprotocol-api/architecture.md) — system design
- [Model Context Protocol Specification](https://modelcontextprotocol.io/)
