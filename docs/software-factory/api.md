# Software Factory — API

> **Status: NORMATIVE** · Last verified: 2026-12-23

This page lists the calls for Agents and pools, for prompt sets and for
finding agentic projects, on every transport, and the reference checks a save
makes. Projects, pooled accounts and the SDLC module have their own pages:
[projects](../projects/api.md), [accounts](../accounts/api.md),
[sdlc](../sdlc/api.md).

The orchestration engine's own surface (jobs, sessions, backends, the
list-paging contract, the MCP tool reference) is in
[../orchestration/api.md](../orchestration/api.md); the fleet's is in
[../agent-fleet/api.md](../agent-fleet/api.md).

## Transports

- **Unix** carries the gRPC calls over a Unix domain socket.
- **QUIC** is the SDK's REST client over HTTP/3, on the REST port
  ([multiprotocol API](../multiprotocol-api/architecture.md)).
- **Embedded** calls the node's services in process.
- `MISSING` marks a transport that does not carry the call.

## Reference fields are checked on save

A field that names another object the platform controls is checked for
existence by the service layer when it is saved, so every transport refuses a
dangling reference the same way. Stored data is not re-checked on read, and an
update checks only the references it changes.

| Save | Field | Must name |
|---|---|---|
| SDLC bind | `forge.token_secret_ref`, `forge.webhook_secret_ref` | a secret in the tenant |
| SDLC bind | `reviewer.token_secret_ref`, `reviewers[i].token_secret_ref` | a secret in the tenant |
| Project create / update | `git_signing_key_{name,scope,owner}`, `git_ssh_key_{name,scope,owner}` | an SSH key in the KMS; scope defaults to `user`, owner to the tenant |
| Project create / update | `default_workflow` | a workflow registered in the tenant |
| Project create / update | `host_affinity` | a fleet node in the tenant, by agent ID, name or host |
| Project create | `git_credential_secret_ref` | a secret in the tenant |
| Job start | `workflow_name` | a workflow registered in the tenant (a resumed job is not re-checked) |
| Agent register | `tenant_id` | a tenant IAM knows; the system tenant always exists. Nodes without IAM skip this check |

A check fails in one of two ways, and they are never confused:

| Error | Meaning | REST | gRPC | Code |
|---|---|---|---|---|
| `ReferenceNotFoundError` | the store answered and the object is not there | 400 | `InvalidArgument` | `reference_not_found` |
| `ReferenceUnavailableError` | the store could not answer (sealed barrier, no store attached, I/O failure) | 503, retryable | `Unavailable` | `reference_unavailable` |

The message names the field, the kind and the value, e.g.
`forge.token_secret_ref: secret "sdlc/forge/api/token" does not exist`. MCP
returns the same message as the tool error.

## Agents and pools

The tenant's catalog ([Agents](engineering.md#agents)). The Go SDK is
`Client.Agents()` (`sdk/go/client/agents`), the TypeScript SDK `client.agents`,
and the gRPC service `quicbaas.agents.v1.AgentCatalogService`. On REST
`?tenant_id=` targets a tenant. A reference is written `agent:<id>` or
`pool:<id>`; a bare ID is an Agent.

| Go SDK | REST, QUIC | gRPC, Unix | MCP | Embedded | Permission |
|---|---|---|---|---|---|
| `ListAgents` | `GET /api/v1/agents` | `ListAgents` | `quicbaas_agents_v1_AgentCatalogService_ListAgents` | yes | `agents:read` |
| `GetAgent` | `GET /api/v1/agents/{id}` | `GetAgent` | `quicbaas_agents_v1_AgentCatalogService_GetAgent` | yes | `agents:read` |
| `CreateAgent` | `POST /api/v1/agents` | `CreateAgent` | `quicbaas_agents_v1_AgentCatalogService_CreateAgent` | yes | `agents:write` |
| `UpdateAgent` | `PUT /api/v1/agents/{id}` | `UpdateAgent` | `quicbaas_agents_v1_AgentCatalogService_UpdateAgent` | yes | `agents:write` |
| `DeleteAgent` | `DELETE /api/v1/agents/{id}` | `DeleteAgent` | `quicbaas_agents_v1_AgentCatalogService_DeleteAgent` | yes | `agents:write` |
| `AgentUsedBy` | `GET /api/v1/agents/{id}/used-by` | `AgentUsedBy` | `quicbaas_agents_v1_AgentCatalogService_AgentUsedBy` | yes | `agents:read` |
| `ListPools` | `GET /api/v1/agent-pools` | `ListAgentPools` | `quicbaas_agents_v1_AgentCatalogService_ListAgentPools` | yes | `agents:read` |
| `GetPool` | `GET /api/v1/agent-pools/{id}` | `GetAgentPool` | `quicbaas_agents_v1_AgentCatalogService_GetAgentPool` | yes | `agents:read` |
| `CreatePool` | `POST /api/v1/agent-pools` | `CreateAgentPool` | `quicbaas_agents_v1_AgentCatalogService_CreateAgentPool` | yes | `agents:write` |
| `UpdatePool` | `PUT /api/v1/agent-pools/{id}` | `UpdateAgentPool` | `quicbaas_agents_v1_AgentCatalogService_UpdateAgentPool` | yes | `agents:write` |
| `DeletePool` | `DELETE /api/v1/agent-pools/{id}` | `DeleteAgentPool` | `quicbaas_agents_v1_AgentCatalogService_DeleteAgentPool` | yes | `agents:write` |
| `PoolUsedBy` | `GET /api/v1/agent-pools/{id}/used-by` | `AgentPoolUsedBy` | `quicbaas_agents_v1_AgentCatalogService_AgentPoolUsedBy` | yes | `agents:read` |

Refusals map the same way on every transport:

| refusal | REST | gRPC |
|---|---|---|
| invalid request or role mismatch | 400 | InvalidArgument |
| not found | 404 | NotFound |
| already exists | 409 | AlreadyExists |
| in use | 409 | FailedPrecondition |
| forbidden | 403 | PermissionDenied |
| catalog unavailable | 503 | Unavailable |
| pool exhausted, a named Agent's spend window spent, or no fleet capacity | 503 | ResourceExhausted |

## Prompt sets

A tenant's overrides of the embedded prompts; see
[Prompt sets](engineering.md#prompt-sets).
Each verb addresses a prompt with `tenant_id` (defaults to the caller's own;
naming another is `403` / PermissionDenied), `scope` (`tenant`, `project` or
`system`; `system` is read-only) and `project_id`. On REST they are query
parameters. gRPC is `quicbaas.prompt.v1.PromptService`, which Unix serves too.
The Go SDK is `Client.Prompts()` (`sdk/go/client/prompt`, service
`quicbaas.Prompts`) and the TypeScript SDK has a REST and an MCP client. The CLI is
`quicbaas prompts`; its flags are in [cli.md](cli.md#quicbaas-prompts).

| Verb | REST, QUIC | gRPC, Unix | MCP | Go SDK, embedded | CLI | Permission |
|---|---|---|---|---|---|---|
| List | `GET /api/v1/prompts/{set}` | `ListPrompts` | `quicbaas_prompt_v1_PromptService_ListPrompts` | `List` | `list <set>` | `prompts:read` |
| Get (`?version=N`) | `GET /api/v1/prompts/{set}/{name}` | `GetPrompt` | `quicbaas_prompt_v1_PromptService_GetPrompt` | `Get` | `get <set> <name>` | `prompts:read` |
| Effective | `GET /api/v1/prompts/{set}/{name}/effective` | `GetEffectivePrompt` | `quicbaas_prompt_v1_PromptService_GetEffectivePrompt` | `Effective` | `effective <set> <name>` | `prompts:read` |
| Diff | `GET /api/v1/prompts/{set}/{name}/diff` | `DiffPrompt` | `quicbaas_prompt_v1_PromptService_DiffPrompt` | `Diff` | `diff <set> <name>` | `prompts:read` |
| History | `GET /api/v1/prompts/{set}/{name}/history` | `GetPromptHistory` | `quicbaas_prompt_v1_PromptService_GetPromptHistory` | `History` | `history <set> <name>` | `prompts:history` |
| Put | `PUT /api/v1/prompts/{set}/{name}` | `PutPrompt` | `quicbaas_prompt_v1_PromptService_PutPrompt` | `Put` | `put <set> <name> -f FILE` | `prompts:write` |
| Rollback | `POST /api/v1/prompts/{set}/{name}/rollback` | `RollbackPrompt` | `quicbaas_prompt_v1_PromptService_RollbackPrompt` | `Rollback` | `rollback <set> <name> --version N` | `prompts:write` |
| Reset | `DELETE /api/v1/prompts/{set}/{name}` | `ResetPrompt` | `quicbaas_prompt_v1_PromptService_ResetPrompt` | `Reset` | `reset <set> <name>` | `prompts:write` |

Put takes `content`, `note` (required) and `expected_version` (0 when
nothing is overridden at that scope). Rollback takes `to_version`, `note` and
`expected_version`. Both are JSON bodies on REST. Reset takes `note` and
`expected_version`, which are query parameters on REST. Get answers not-found
when nothing is overridden at that scope. Effective always answers, with
the resolution chain and the `origin` layer. History lists identifiers,
hashes, authors and notes. Its bodies are read with Get and a version.

| refusal | REST | gRPC | MCP |
|---|---|---|---|
| missing marker (the body names it), unknown set or name, write at `system` | 400 | InvalidArgument | invalid input |
| not found | 404 | NotFound | resource not found |
| `expected_version` stale | 409 | Aborted | resource conflict |
| no prompt store mounted, or the store unreachable | 503 | Unavailable | service unavailable |

The SDK keeps each class: `errors.IsInvalidInput`, `IsNotFound`, `IsConflict`
and `IsUnavailable` answer on every transport.

## Agentic projects

Finding directories set up for coding agents
([user guide](user.md#discover-and-register-agentic-projects)):

| Call | REST, QUIC | gRPC, Unix | MCP | Go SDK, embedded | Permission |
|---|---|---|---|---|---|
| Discover | `POST /api/v1/orchestrator/discover` | MISSING | `quicbaas_orchestrator_discover` | MISSING | `orchestrator:discover` |
| Register | MISSING | MISSING | `quicbaas_orchestrator_register` | MISSING | `orchestrator:agent_register` |

## The SDLC module

The SDLC module's surface and the attention inbox are in
[../sdlc/api.md](../sdlc/api.md).

## Agent Tools and MCP reference

The `quicbaas_orchestrator_*` agent tools, the RAG and cache tools, the MCP
naming convention and the observability metrics are in
[../orchestration/api.md](../orchestration/api.md).
