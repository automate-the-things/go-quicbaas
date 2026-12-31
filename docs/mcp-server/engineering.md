# MCP Server — Engineering

> **Status: NORMATIVE** · Last verified: 2026-12-23
> Implementation contract for the MCP surface. Feature folder:
> `docs/mcp-server/`.

## Registering a tool

Server side, in `pkg/api/mcp/`:

```go
func (r *ToolRegistry) registerSchedulerTools() {
	r.addTool(ToolDefinition{
		Name:        "quicbaas_scheduler_create_job",
		Description: "Create a new scheduled job with scheduling parameters, handlers, and optional payload",
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"name": map[string]interface{}{
					"type":        "string",
					"description": "Human-readable job name",
				},
				// ...
			},
		},
	})
}
```

This is the shape of `registerSchedulerTools` in
`pkg/api/mcp/scheduler_tools.go`. All three fields matter:

- **`Name`** must match what `ToolName` in `sdk/go/transport/mcp` emits for
  the service and method the SDK dispatches. Otherwise the call reaches a tool
  that is not registered. Characters outside `[A-Za-z0-9_-]` are replaced by
  `_` when the tool is registered on go-qrdb's server.
- **`Description`** is read by a model and decides whether the tool is chosen
  correctly. It is not a code comment.
- **`InputSchema`** is JSON Schema. Write `enum` constraints:
  `"owner_type": {"enum": ["system","tenant","delegated"]}` stops a model
  inventing a fourth value.

A new tool also needs a permission in `pkg/api/mcp/authz_qrdb.go`. A tool
without one is denied on every call, and must be listed with its reason in
`pkg/api/mcp/authz_qrdb_unmapped.go`: `TestMCPPermissions_EveryToolMappedOrPublic`
fails on a tool that is neither mapped, public nor listed there.

## Build tags

| Tag set | What is built |
|---------|---------------|
| `mcp` | The registry and its tools |
| `mcp && rag` | Adds the five `quicbaas_rag_*` tools |
| `mcp && !rag` | Stubs that register no RAG tools |
| `!mcp` | A stub package with no tools |

## What QuicBaaS registers

`pkg/apimodule` `RegisterMCP` registers every tool `ModuleTools()` returns on
go-qrdb's MCP server, with the permissions from `MCPToolPermissions()`.
`ModuleTools()` leaves out:

- `qrdbNativeDuplicateTools`: tools go-qrdb already serves under the same
  name;
- `xkms.*` tools other than `xkms.ca.*`: go-xkms's module serves those.

That is 491 tools in a default build and 496 with the `rag` tag.

## Tool naming: the rule and its exceptions

`ToolName(service, method)` resolves in this order:

1. A method that already starts with `quicbaas_` or `qrdb_` is the tool name.
   The CLI uses this path when it passes a full name.
2. **IAM**: `mapIAMToolName`, falling back to
   `quicbaas_iam_<subsystem>_<snake_case_method>`.
3. **Orchestrator**: `orchestratorMethodTools`.
4. **Accounts**: `accountMethodTools`.
5. **SSH**: `sshToolName`.
6. **Dynamic secrets**: `dynamicSecretsToolName`.
7. **PIV**: `pivToolName`, giving `xkms.piv.*` names.
8. **FIDO2**: `fido2ToolName`, giving `xkms_fido2_*` names.
9. **Projects**: `projectToolName`.
10. **SDLC**: `sdlcToolName`.
11. **Agents**: `agentsToolName`.
12. **Parameter store**: `parameterStoreVerbs`.
13. **Ollama**: `ollamaVerbs`.
14. **Health**: `healthVerbs`.
15. **Cache**: `cacheVerbs`.
16. **Prompts**: `promptVerbs`.
17. **Policy documents**: `policyDocumentVerbs`.
18. **Crypto**: `cryptoVerbs`.
19. **Object transfer**: `objectTransferVerbs`.
20. **Secrets** `ListVersions`: `secretVersionsTool`.
21. Otherwise a rule per service:
    - KV `Put`, `Get`, `Delete`, `List` become `quicbaas_kv_<verb>`; `Scan`
      becomes `qrdb_scan`; any other KV method becomes
      `quicbaas_<lowercased_method>`, with no underscores added.
    - Batch methods become `quicbaas_batch_<snake_case_method>`.
    - Health `Check` becomes `qrdb_health`; `Liveness` and `Readiness`
      become `quicbaas_liveness` and `quicbaas_readiness`; any other becomes
      `quicbaas_health_<snake_case_method>`.
    - Cluster, KMS and Auth sessions look the method up in a table of their
      own (`clusterToolMap`, `kmsToolMap`, `authSessionTools`).
    - RBAC methods become `qrdb_role_*` names, except the revoke, which is
      `quicbaas_role_revoke`.
    - Seal, DEK, Secrets, Crypto, Backup, Cache, Vector, Timeseries,
      Operations, Certificate, Messaging, ObjectStorage, ObjectStorageAdmin,
      Scheduler and Embedding each have a case of their own in `ToolName`.
    - A service with no case becomes
      `quicbaas_<service>_<snake_case_method>`.

PIV and FIDO2 tools are served by go-xkms's module, not by QuicBaaS.

**Adding a method to a subsystem with a lookup table means adding a row to
that table.** The fallback produces a name nothing registered.

## IAM session tools are self-service

Six tools in `pkg/api/mcp/tools_iam_session.go` act only on the
authenticated caller's own sessions. An administrator ending another user's
sessions uses an IAM users verb, not a session tool.

| Tool | Arguments | Permission | Tenant-scoped |
|------|-----------|------------|---------------|
| `quicbaas_iam_session_get` | `session_id` | none; authenticated caller | no |
| `quicbaas_iam_session_list` | `user_id`, `tenant_id` (optional) | none; authenticated caller | yes |
| `quicbaas_iam_session_revoke` | `session_id` | none; authenticated caller | no |
| `quicbaas_iam_session_revoke_all` | `user_id`, `tenant_id` (optional) | none; authenticated caller | yes |
| `quicbaas_iam_session_revoke_others` | `keep_session_id`; `user_id`, `tenant_id` (optional) | none; authenticated caller | yes |
| `quicbaas_iam_session_touch` | `session_id` | `users:update` | no |

- `user_id` and `tenant_id` default to the caller. A value naming another user
  or tenant is refused as forbidden, as is a call with no authenticated
  caller.
- `_get`, `_revoke` and `_touch` refuse a session owned by another user or
  tenant. `_revoke_others` requires that the caller owns `keep_session_id`.
- Results are `iam.SessionView`; no token hash leaves the server.

The SDK routes `Auth` `GetSession`, `ListSessions`, `RevokeSession` and
`RevokeAllSessions` to these tools through `authSessionTools`
(`sdk/go/transport/mcp/auth_handler.go`) and decodes the views with
`service.NewAuthSession`. The revoke verbs return nil.

## Public tools

`publicTools` (`pkg/api/mcp/authz.go`) holds three names:

```
qrdb_health           quicbaas_liveness     quicbaas_readiness
```

`quicbaas_liveness` and `quicbaas_readiness` are registered as identity-gated:
an authenticated caller may call them without a permission. `qrdb_health` is
in `qrdbNativeDuplicateTools`, so QuicBaaS does not register it; go-qrdb
serves it and asks for `admin:health`. Adding a name grants a capability to
every authenticated caller; it is a security change.

`quicbaas_login_begin` and `quicbaas_login_finish` are declared dead in
`authz_qrdb_unmapped.go`, so MCP refuses them:

- `quicbaas_login_begin`: every call allocates a login attempt in go-qrdb's
  SDK that only `quicbaas_login_finish` removes. The SDK neither expires nor
  caps abandoned attempts, so a callable `quicbaas_login_begin` would let a
  caller grow the daemon's memory without bound.
- `quicbaas_login_finish`: it needs the caller's verified mTLS leaf
  certificate, and go-qrdb's MCP server does not pass it to handlers. Never
  substitute `PeerCertificates[0]` or a verifier built here.

The SDK's `isPublicTool` (`sdk/go/transport/mcp/transport.go`) skips
`ensureAuthenticated` for the three names above and for
`quicbaas_login_begin`, `quicbaas_login_finish` and `quicbaas_login`.
Every other tool runs `ensureAuthenticated` first.

Tests that hold the set:

- `TestPublicTools_MatchDocumentedSet` (`authz_public_test.go`) pins it to the
  list above.
- `TestMCPPermissions_PublicToolsExist` (`authz_qrdb_coverage_test.go`) fails
  on an entry that names no registered tool.
- `TestLoginBegin_StaysDeclaredDead` (`authz_public_test.go`) keeps
  `quicbaas_login_begin` out of the set.

## Tool errors

`ToolErrorResult` (`pkg/api/mcp/tool_error.go`) maps a handler error to a
`tools/call` result with `isError: true` and `structuredContent.code`. The
codes are listed in [api.md](api.md#tool-error-codes). An error with no
closer class gets `-32603`.

## Transport mechanics (SDK)

- **Streamable HTTP**, set up by `streamableHTTPOptions`. Headers are read per
  request through `WithHTTPHeaderFunc(t.dynamicHeaders)`, so a token acquired
  during the session applies to later requests.
- **Session**: `ensureInitialized` opens the MCP session on first use.
- **Retry**: `requestWithRetry` retries errors that `errors.IsRetryable`
  accepts, up to `MaxRetries` (default 3), waiting 100 ms and doubling up to
  `MaxRetryBackoff`. It stops on a non-retryable error or when the context
  ends.
- **Secrets**: `GetData` on secrets is refused before any request is sent.

## Sealed window

`SetSealedWindowGate` (`pkg/api/mcp/sealed_window.go`) admits only tools on
`sealedwindow.MCPAllowlist` while the barrier is sealed. The allowlist is
shared with REST, gRPC and QUIC. Any other `tools/call` fails with a
`SealedWindowError` (code `-32006`). `initialize`, `tools/list` and `ping` are
not gated.

The gate runs in `InvokeTool`, after go-qrdb has authenticated the request
and authorized the tool. An allowlisted tool therefore still needs a
credential and its permission while the barrier is sealed. go-qrdb's own
tools do not pass through `InvokeTool`; go-qrdb gates them with its own
allowlist (`SealedWindowAllowlist` in its `pkg/api/mcp`).

## Test strategy

- **Every name the SDK can emit is registered.** `ToolName` is exported so
  `sdk_toolname_contract_test.go` can assert this. Keep it.
- **api.md lists the served tools.**
  `TestAPIDoc_ToolInventoryMatchesServedSurface`
  (`pkg/api/mcp/docs_api_inventory_test.go`) reads the `## Available Tools`
  section of [api.md](api.md#available-tools). It fails on a listed name that
  is not served, a `prefix_*` family that matches nothing, a served tool that
  no entry covers, and a public tool not named exactly.
- **Schemas**: a tool whose `InputSchema` does not accept the arguments its
  handler needs fails only at call time.
- **Parity**: a capability reachable over REST and MCP must behave the same
  on both.

## Observability

An MCP caller is often an agent principal. The audit trail is where the
sequence of its actions can be rebuilt; see
[`../audit-logging/`](../audit-logging/user.md).
