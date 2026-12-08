# MCP Server — API

> **Status: NORMATIVE** · Last verified: 2026-11-23
> The capability on every transport, with permissions. Feature folder: `docs/mcp-server/`.

Model Context Protocol (MCP) interface for AI agent integration.

## Overview

MCP lets AI assistants call QuicBaaS operations as tools, over JSON-RPC 2.0.

- **Streamable HTTP over TLS.** The tools are served by go-qrdb's unified MCP
  server, on the daemon's own MCP listener at `/mcp`. The listener starts only
  when `server.mcp.enabled` is `true`; it listens on `server.mcp.port`. The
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
- **Tools only.** The server registers tools. It registers no MCP resources
  and no prompts.

## Authorization

Every request carries an identity: a bearer token in
`Authorization: Bearer <token>`, or a verified mTLS client certificate.

Each `tools/call` is authorized against the tool's qrdb permission
(resource and action). The decision is default deny: a tool with no permission
mapping is refused, and so is a caller that lacks the mapped permission.

**Public tools.** Three tools are public by design and need no permission:

- `qrdb_health` — health check
- `quicbaas_liveness` — liveness probe
- `quicbaas_readiness` — readiness probe

> **Known gap.** The gate in front of the tools is go-qrdb's MCP server, and
> the pinned go-qrdb does not yet behave as the public set requires. With
> authentication on, it answers any request that carries no credential with
> `401` before `initialize`, so the public tools are not reachable
> anonymously. It also has no per-principal `tools/list` filter: an
> authenticated principal is shown every registered tool, and each call is
> still authorized per tool. See
> [what an assistant can and cannot see](user.md#what-an-assistant-can-and-cannot-see).

`quicbaas_login_begin` and `quicbaas_login_finish` are refused on MCP (see
[`engineering.md`](engineering.md#public-tools)); log in over REST or gRPC.

## Architecture

```
AI assistant (MCP host)
       |
       | stdio (quicbaas mcp serve --stdio)   or   Streamable HTTP over TLS
       |
go-qrdb unified MCP server  (/mcp on server.mcp.port)
       |
       | authorization per tool, then dispatch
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
    # bind_address: 10.0.0.5   # optional; must match the REST and gRPC bind host
```

To bind on an interface other than `server.host`, give every enabled listener
the same `bind_address`:

```yaml
server:
  rest:
    bind_address: 10.0.0.5
  grpc:
    bind_address: 10.0.0.5
  mcp:
    enabled: true
    port: 11443
    bind_address: 10.0.0.5
```

A session starts with `initialize`; the reply carries an `Mcp-Session-Id`
header that every later request in the session sends back.

```bash
curl -sS -i --cacert server-ca.crt --cert agent.crt --key agent.key \
  -H 'Content-Type: application/json' \
  -H 'Accept: application/json, text/event-stream' \
  -d '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2024-11-05","capabilities":{},"clientInfo":{"name":"curl","version":"0"}}}' \
  https://quicbaas.example.com:11443/mcp
```

A `404 page not found` means MCP is not served at that address; see
[troubleshooting a 404](cli.md#troubleshooting-a-404).

### stdio (CLI bridge)

```bash
quicbaas mcp serve --stdio --address quicbaas.example.com:11443
```

The bridge forwards `initialize`, `tools/list` and `tools/call` verbatim and
uses the CLI's stored credentials and TLS material. See
[connecting an assistant](user.md#connecting-an-assistant).

## JSON-RPC Protocol

### Request Format

```json
{
  "jsonrpc": "2.0",
  "id": 2,
  "method": "tools/call",
  "params": {
<<<<<<< HEAD
    "name": "quicbaas_kv_put",
    "arguments": {
      "entity_type": "user",
      "id": "123",
      "data": "eyJuYW1lIjoiSm9obiJ9"
    }
=======
    "name": "quicbaas_readiness",
    "arguments": {}
>>>>>>> origin/main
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
<<<<<<< HEAD
    "id": "123",
    "version": "1",
    "timestamp": 1700000000,
    "leader_id": "1"
  }
}
```

### Error Format

```json
{
  "jsonrpc": "2.0",
  "id": 1,
  "error": {
    "code": -32603,
    "message": "Internal error",
    "data": "entity not found"
=======
    "isError": true,
    "content": [{"type": "text", "text": "..."}],
    "structuredContent": {"code": -32003}
>>>>>>> origin/main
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

<<<<<<< HEAD
- `quicbaas_kv_put` - Store an entity through the KV service
- `quicbaas_kv_get` - Read an entity; a missing entity answers `"found": false`
- `quicbaas_kv_delete` - Delete an entity
- `quicbaas_list` - List entities with pagination
=======
### Health
>>>>>>> origin/main

- `qrdb_health` — go-qrdb node health (public)
- `quicbaas_liveness` — liveness probe (public)
- `quicbaas_readiness` — readiness probe (public)

### Data

- `qrdb_put`, `qrdb_get`, `qrdb_delete`, `qrdb_list` — go-qrdb's entity
  store, served by go-qrdb itself
- `quicbaas_kv_*` — key-value get, put, delete and list
- `quicbaas_batch_*` — atomic multi-put, multi-get and multi-delete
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
- `quicbaas_parameter_*` — parameter store
- `quicbaas_msg_*` — messaging channels, publish and subscribe

The put and delete tools (`qrdb_put` / `quicbaas_kv_put`, `qrdb_delete` / `quicbaas_kv_delete`) take an optional `expectedVersion`. When it is given, the write is applied only if the key's current version equals it; a key that does not exist has version 0, so `expectedVersion` 0 means create-only. On a mismatch the call fails with a resource-conflict tool error and nothing changes. When it is omitted, the write is unconditional. The get tool (`qrdb_get` / `quicbaas_kv_get`) returns the key's current version, read together with the value, so a caller can read a key and pass that version back as `expectedVersion`. A successful conditional put returns the new version, `expectedVersion` + 1.

### Cluster and operations

- `quicbaas_cluster_status` — cluster status
- `quicbaas_get_leader` — shard leader
- `quicbaas_add_node`, `quicbaas_remove_node`, `quicbaas_replace_node`,
  `quicbaas_upgrade_node` — shard membership and rolling upgrade
- `quicbaas_create_shard` — create a shard
- `quicbaas_rebalance_cluster`, `quicbaas_rebalance_status` — rebalance and
  its progress
- `quicbaas_migrate_data`, `quicbaas_migration_progress` — data migration and
  its progress
- `quicbaas_backup_*` — create, list, restore, verify and delete backups
- `quicbaas_fleet_*` — fleet nodes and placement declarations
- `quicbaas_scheduler_*` — scheduler nodes, jobs and placements
- `quicbaas_registry_*` — service registry: register, renew, resolve, watch

### Identity, sessions and access

- `quicbaas_logout` — end the caller's session
- `quicbaas_login_begin`, `quicbaas_login_finish` — registered, but refused on
  MCP (see [Authorization](#authorization))
- `quicbaas_introspecttoken` — token introspection
- `quicbaas_iam_*` — IAM: users, roles, policies, tenants, apps, sessions,
  federation, identities, impersonation, audit, GDPR, WebAuthn credentials
  and admin assignments
- `quicbaas_mfa_*` — MFA enrolment, challenges and backup codes
- `quicbaas_pep_*` — policy enforcement point checks
- `quicbaas_role_revoke` — revoke a role from a user
- `qrdb_role_*` — go-qrdb roles: create, delete, list, assign
- `qrdb_user_*` — go-qrdb user lookups and user authentication factors
- `qrdb_tenant_*` — tenant barrier, quotas and entitlements
- `qrdb_credential_*` — service credentials: submit, rotate, versions

### Barrier and ceremonies

- `qrdb_barrier_*` — barrier status, seal, unseal, Shamir shares, rekey and
  recovery, served by go-qrdb
- `qrdb_ceremony_*` — key ceremonies and officer enrolment
- `quicbaas_ceremony_list_officers` — list ceremony officers

### Keys, secrets and certificates

- `quicbaas_kms_*` — KMS keys, policies, rotation, safety and backends
- `quicbaas_dek_*` — data encryption keys and re-encryption
- `quicbaas_crypto_*` — encrypt, decrypt, sign, verify, hash, HMAC, random and
  data keys
- `quicbaas_secrets_*` — secrets store, versions, rotation and watch
- `quicbaas_dynamic_secrets_*` — dynamic secret roles and leases
- `quicbaas_ssh_*` — SSH keys, authorized keys and known hosts
- `quicbaas_certificate_*` — certificate issuance, signing, revocation and
  verification
- `quicbaas_trust_*` — trust store: AIA import, cross-signed roots, DANE
- `quicbaas_attestation_*` — attestation, endorsements and reference values
- `xkms_ca_*` — the embedded CA: bundle, certificate, sign CSR, issue,
  revoke, CRL and revocation check

The other xkms key, PIV, PIN and FIDO2 tools are go-xkms's own MCP surface,
served by go-xkms's module and documented there:
[Key Management — API](../../../go-xkms/docs/key-management/api.md).

### AI and orchestration

- `quicbaas_ollama_*` — Ollama health, models and embeddings
- `quicbaas_embedding_*` — embedding providers, generation and cache
- `quicbaas_rag_*` — RAG query, context building and indexing (see
  [RAG](../rag/api.md))
- `quicbaas_orchestrator_*` — orchestrator jobs, workflows, sessions, tasks,
  runners, backends and cost
- `quicbaas_task_*` — task artifacts
- `quicbaas_agents_*` — agent definitions
- `quicbaas_agent_account_*` — agent accounts and their sessions
- `quicbaas_agent_pools_*` — agent pools
- `prompt_get`, `prompt_put`, `prompt_list`, `prompt_history`, `prompt_diff`,
  `prompt_effective`, `prompt_reset`, `prompt_rollback` — the prompt store

### Projects and SDLC

- `project_create`, `project_get`, `project_get_by_name`, `project_list`,
  `project_update`, `project_delete`, `project_grant_fleet_node`,
  `project_revoke_fleet_node` — projects and their fleet nodes
- `sdlc_forges`, `sdlc_bind`, `sdlc_unbind`, `sdlc_binding`,
  `sdlc_onboard`, `sdlc_project_onboard` — forge bindings and onboarding
- `sdlc_issue_create`, `sdlc_adopt_issue`, `sdlc_open_work`,
  `sdlc_delivery`, `sdlc_conformance`, `sdlc_collaborators` — issues,
  work and delivery
- `sdlc_reviewer`, `sdlc_reviewer_set`, `sdlc_reviewer_clear` — the
  reviewer setting
- `quicbaas_sdlc_*` — the SDLC worker image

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

<<<<<<< HEAD
Request:
```json
{
  "jsonrpc": "2.0",
  "id": 2,
  "method": "tools/call",
  "params": {
    "name": "quicbaas_kv_put",
    "arguments": {
      "entity_type": "user",
      "id": "100",
      "shard_id": "0",
      "consistency": "2",
      "data": "eyJuYW1lIjoiSm9obiBEb2UiLCJlbWFpbCI6ImpvaG5AZXhhbXBsZS5jb20ifQ=="
    }
  }
}
```

The KV tools (`quicbaas_kv_put`, `quicbaas_kv_get`, `quicbaas_kv_delete`)
call the same KV service as REST and gRPC, so the service builds the
canonical key from the caller's tenant. Arguments:

| Argument | Type | Required | Description |
|----------|------|----------|-------------|
| `entity_type` | string | yes | Entity type |
| `id` | decimal string | yes | Entity ID (uint64) |
| `shard_id` | decimal string | no | Target shard; `0` (default) lets the service route |
| `consistency` | decimal string | no | `0` default, `1` eventual, `2` linearizable, `3` strong |
| `data` | base64 string | put only | Entity bytes, standard base64 |

Every uint64 in arguments and answers (`id`, `shard_id`, `version`,
`leader_id`) is a decimal string: a JSON number loses precision above 2^53.

Response:
```json
{
  "jsonrpc": "2.0",
  "id": 2,
  "result": {
    "id": "100",
    "version": "1",
    "timestamp": 1700000000,
    "leader_id": "1"
  }
}
```

### Retrieve Data

Request:
```json
{
  "jsonrpc": "2.0",
  "id": 3,
  "method": "tools/call",
  "params": {
    "name": "quicbaas_kv_get",
    "arguments": {
      "entity_type": "user",
      "id": "100"
    }
  }
}
```

Response:
```json
{
  "jsonrpc": "2.0",
  "id": 3,
  "result": {
    "id": "100",
    "found": true,
    "data": "eyJuYW1lIjoiSm9obiBEb2UiLCJlbWFpbCI6ImpvaG5AZXhhbXBsZS5jb20ifQ==",
    "version": "1",
    "timestamp": 1700000000
  }
}
```

A missing entity answers `"found": false` with no `data`; any other service
failure is a tool error, never a miss. `quicbaas_kv_delete` takes the same
arguments as `quicbaas_kv_get` and answers `{"deleted": true, "timestamp": ...}`.

### Read Cluster Status Resource

Request:
```json
{
  "jsonrpc": "2.0",
  "id": 4,
  "method": "resources/read",
  "params": {
    "uri": "quicbaas://cluster/status"
  }
}
```

Response:
```json
{
  "jsonrpc": "2.0",
  "id": 4,
  "result": {
    "contents": [
      {
        "uri": "quicbaas://cluster/status",
        "mimeType": "application/json",
        "text": "{\"clusterID\":\"quicbaas-cluster-1\",\"nodes\":[...]}"
      }
    ]
  }
}
```

### Batch Operations

Request:
```json
{
  "jsonrpc": "2.0",
  "id": 5,
  "method": "tools/call",
  "params": {
    "name": "quicbaas_batch_put",
    "arguments": {
      "operations": [
        {
          "entityType": "user",
          "id": 101,
          "data": "eyJuYW1lIjoiQWxpY2UifQ=="
        },
        {
          "entityType": "user",
          "id": 102,
          "data": "eyJuYW1lIjoiQm9iIn0="
        }
      ]
    }
  }
}
```

### Transaction

Request:
```json
{
  "jsonrpc": "2.0",
  "id": 6,
  "method": "tools/call",
  "params": {
    "name": "quicbaas_transaction",
    "arguments": {
      "compare": [
        {
          "entityType": "counter",
          "id": 1,
          "target": 0,
          "operator": 1,
          "version": 5
        }
      ],
      "success": [
        {
          "opType": 1,
          "entityType": "counter",
          "id": 1,
          "data": "eyJ2YWx1ZSI6IDZ9"
        }
      ],
      "failure": []
    }
  }
}
```

## AI Assistant Integration

### Claude Integration

Claude can interact with QuicBaaS through MCP:

**User:** "Create a new user with ID 100"

**Claude's Process:**
1. Encodes user data as base64 JSON
2. Calls `quicbaas_kv_put` tool
3. Returns confirmation

**User:** "What's the cluster status?"

**Claude's Process:**
1. Reads `quicbaas://cluster/status` resource
2. Parses JSON response
3. Formats for human readability

**Claude's Response:** "The cluster has 3 nodes (all healthy), 1 shard with leader on node 1, and total data size of 1.2 GB."

### Example Workflows

**Storing user data:**
```
User: Store a user named Alice with email alice@example.com
Claude: [Calls quicbaas_kv_put]
Claude: I've stored the user data successfully.
```

**Querying by index:**
```
User: Find the user with email john@example.com
Claude: [Calls quicbaas_query with email index]
Claude: Found user John Doe (ID: 100).
```

**Checking cluster health:**
```
User: Is the cluster healthy?
Claude: [Reads quicbaas://cluster/status]
Claude: Yes, all 3 nodes are healthy and operational.
=======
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
>>>>>>> origin/main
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
| -32006 | ServiceUnavailable | The backing service is not available (not wired, no leader, quorum lost, storage) |
| -32007 | RequestTimeout | Timeout or deadline exceeded |
| -32008 | ResourceExhausted | Quota or rate limit |
| -32009 | PreconditionFailed | A precondition does not hold |
| -32010 | OperationNotAllowed | The operation is not allowed in this state |
| -32011 | OperationCanceled | The call was canceled |
| -32012 | InvalidInput | Invalid or missing arguments, tenant or user context |
| -32013 | AlreadyExists | The target already exists |
| -32014 | Unimplemented | The operation is not implemented |

<<<<<<< HEAD
## Configuration

### Go Server

```go
package main

import (
    "github.com/jeremyhahn/go-quicbaas/pkg/api/mcp"
    "github.com/jeremyhahn/go-quicbaas/pkg/logger"
    "time"
)

func main() {
    log, _ := logger.New(logger.LogConfig{
        Level:  "info",
        Format: "json",
        Output: "stderr", // stderr for stdio transport
    })

    svc := initializeQuicBaaS(log)

    config := &mcp.Config{
        ServerName:            "QuicBaaS MCP Server",
        ServerVersion:         "1.0.0",
        Transport:             "stdio",
        RequestTimeout:        30 * time.Second,
        MaxConcurrentRequests: 100,
    }

    server := mcp.NewServer(svc, config, log)
    server.Start()
}
```

### Python Client

```python
import json
import requests

MCP_URL = "http://localhost:8888/mcp"

def mcp_call(method, params=None):
    payload = {
        "jsonrpc": "2.0",
        "id": 1,
        "method": method,
    }
    if params:
        payload["params"] = params

    response = requests.post(MCP_URL, json=payload)
    return response.json()

# Store data
result = mcp_call("tools/call", {
    "name": "quicbaas_kv_put",
    "arguments": {
        "entity_type": "user",
        "id": "100",
        "data": "eyJuYW1lIjoiSm9obiJ9"
    }
})
print(result)
```
=======
A request with no valid credential is refused with HTTP `401` before any
JSON-RPC processing (see [Authorization](#authorization)).
>>>>>>> origin/main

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
