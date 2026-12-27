# Software Factory — Engineering

> **Status: NORMATIVE** · Last verified: 2026-12-23

This page is the contract for Agents and pools and for the prompt sets. The
factory's requirements are in [requirements.md](requirements.md).

The orchestration engine's contract (backends, sessions, the attach event log,
jobs and amendments, workflows, inference) is in
[../orchestration/engineering.md](../orchestration/engineering.md), and the
fleet's is in [../agent-fleet/engineering.md](../agent-fleet/engineering.md).
This document covers the modules built on it.

## The SDLC module

The git-delivery module's exported surface, invariants, typed errors
and configuration are in
[../sdlc/engineering.md](../sdlc/engineering.md).

## Projects and pooled accounts

The Project record, its quota and permission matrix, and its service
invariants are [projects/engineering.md](../projects/engineering.md). The pooled-provider-account model,
its two-record split, selection strategies, limit holds, rotation and cost
attribution are [../accounts/architecture.md](../accounts/architecture.md).

## Agents

An **Agent** is a named, tenant-scoped definition of who works: a backend, a
model, the provider endpoint, a container image, a reasoning effort, an account
policy, a prompt, and the **roles** it serves. A **pool** is an ordered list of
Agents that a slot fails over along. They are not the fleet's daemons, which
serve backends ([agent fleet](../agent-fleet/user.md)).

A role slot holds a reference to an Agent or a pool, never a raw backend and
model:

| Slot | Field | Role required |
|---|---|---|
| a binding's worker | `worker: {agent_id \| pool_id}` (required) | `coding` |
| a binding's triage | `triage: {agent_id \| pool_id}` | `triage` |
| a review seat | `reviewer.agent_id`, `reviewers[].agent_id` | `review` |
| a project's default lead | `default_lead_agent: {agent_id \| pool_id}` | `lead` |
| a job's lead | `StartJobRequest.lead` | `lead` |
| the node's lead | `orchestration.lead_agent.{agent_id,pool_id}` | `lead` |
| the node's triage default | `sdlc.triage_agent.{agent_id,pool_id}` | `triage` |

Source: `pkg/orchestration/agent_catalog*.go`, `agent_directory.go`,
`agent_spawn.go`, `agent_migration.go`, `prompt_append.go`; `pkg/sdlc/agents.go`.

### The Agent

```yaml
id: codex-reviewer            # [a-z0-9][a-z0-9._-]{0,63}
name: Codex reviewer
roles: [review]               # coding | review | triage | lead | project_manager | general
backend: codex                # must be served by the fleet when saved
model: <model>                # required; checked against the backend's catalog
image: quicbaas-software-factory-worker:<tag>
reasoning_effort: medium      # minimal | low | medium | high | xhigh
provider: {name: local, base_url: http://llm:8000/v1, wire_api: responses}
account: {strategy: least_usage, accounts: [codex-1, codex-2]}
prompt: {system: "..."}       # optional; or charter_set / charter
spend: {windows: [{name: daily, size: 86400000000000, max_tokens: 5000000}]}
max_concurrent: 2             # jobs running on the Agent's backend
placement: {prefer: review, reserve: 1}   # and exclusive
```

It also takes `description`, `capabilities`, `mcp_scopes` and
`context_tokens`. `project_id` marks an Agent made for one project; only
project creation sets it.

The catalog refuses an Agent whose backend no node serves, a model outside the
backend's list, an update that drops a role a slot still needs, a pool with an
unknown member or one that lacks a role the pool is used for, and the deletion
of an Agent or pool still referenced (409, naming every user as `used-by`
does). References are checked when they are saved.

### The prompt

A spawn by Agent takes its system prompt from the first of these that exists:

1. the prompt the spawn names, such as an SDLC runner's charter or a workflow
   job's `charter_<role>` ([role charters](#role-charters));
2. the Agent's own `prompt`;
3. the built-in charter of the spawn's role: `coding`, `review` and `triage`
   have the SDLC worker, reviewer and triage charters; the other roles none;
4. the runtime's own default.

The SDLC runners and the workflow loop always name their charter, because it
decides what the runner parses back. An Agent's prompt never replaces it.

### Run-time prompt material

`prompt_append` is content added after the resolved prompt:

| Where | Field | Reaches |
|---|---|---|
| a session spawn | `SpawnSessionRequest.prompt_append` | that session |
| a job | `StartJobRequest.prompt_append` | every session the job spawns |
| a task | `CreateTaskRequest.prompt_append` | every session of each attempt's job |
| a workflow role | `agents[].prompt_append` | every session of that role |
| an SDLC worker or triage | binding `worker_prompt_append`, `triage_prompt_append` | every such session |
| an SDLC review seat | `reviewer.prompt_append`, `reviewers[].prompt_append` | every review the seat runs |

`SpawnSession` puts the resolved prompt first, then the slot's material, then
the job's, separated by `\n\n---\n\n`; blank blocks are dropped. The total for
one spawn is at most **64 KiB**. More is refused with
`PromptAppendTooLargeError` (400, `InvalidArgument`), and a binding or workflow
whose own block is too large is refused when saved.

The session record keeps `system_prompt` and `prompt_append` apart, so a resume
or an account rotation composes the same prompt again. A job's trail records
each spawn's append size as `prompt:append`.

### Host worker shell commands

A Claude Code worker on the daemon host runs with `--permission-mode
acceptEdits`: it may edit files and run nothing but the commands configured:

```yaml
orchestration:
  agent_config_dir: /var/lib/quicbaas/agents/claude
  agent_shell_allow: [go, gofmt, make, "git status"]   # default: empty
  verification_commands: [make build, make test, make lint]
```

At boot the daemon writes `<agent_config_dir>/settings.json`. An
`agent_shell_allow` entry is a command prefix; a verification command is
allowed exactly. An empty entry, or one with a line break, is refused at load.
A file that differs is overwritten at the next boot with a warning, so edit the
configuration. With `agent_config_dir` unset nothing is written. Container
workers are not affected.

### Accounts

An Agent's `account` names a selection `strategy` (`static`, `least_usage`) and
the `accounts` to choose from, which also authorizes rotation between them
([selection](../accounts/architecture.md#selection)). For one spawn:

1. an explicit `account_id` pin wins and is never rotated;
2. otherwise the Agent's policy applies and replaces any `account_allow`;
3. otherwise the project's own accounts, then the tenant-wide ones, with the
   default strategy.

An Agent's list filters the project's pool and never widens it: an account
scoped to one project is never used for another. A save refuses an unregistered
strategy, an account the tenant does not hold, one of another provider than
the backend's, and any account on a backend that pools none.

### Spend limits

An Agent takes the same sliding windows as a project (`SpendLimits`), each
capping tokens (`max_tokens`), list-price dollars (`max_equivalent_micros`) or
both.

- They are measured over every turn of every session that ran as the Agent, in
  any project. Project, tenant and account limits still apply.
- They are checked at spawn. A pool passes an over-budget Agent to its next
  member; an Agent named alone is refused with `AgentSpendExhaustedError`
  (503, `ResourceExhausted`), which says when the window frees up.
- A task attempt refused this way (`agent_over_budget`) is not charged and is
  requeued until the window frees up.
- **Fail closed.** Limits that cannot be read refuse the spawn with
  `AgentSpendUndecidableError` (503, `Unavailable`) and do not fail over.

### Failover

A spawn by pool tries the members in order and moves on for one of these
reasons:

| Reason | When |
|---|---|
| `account_exhausted` | every account the Agent may use is at its limit |
| `account_expired` | the credential is expired or revoked |
| `rate_limited` | the provider answered 429 |
| `backend_unavailable` | no node serves the backend |
| `at_capacity` | the Agent is at `max_concurrent` |
| `held_for_role` | capacity is reserved for another role |
| `over_budget` | one of the Agent's spend windows is spent |

The response names the Agent that ran (`resolved_agent_id`) and those passed
(`failovers`); each switch is audited as `agent_failover`. When every member
refuses, the spawn fails with `AgentPoolExhaustedError` (503,
`ResourceExhausted`).

**Review seats** have their own forge identity, so the review runner fails over
between them: in binding order, counting seats only to counting seats and
advisory seats only to advisory seats, audited as `sdlc:review_seat_failover`.

**Independence.** With an independent reviewer required, a counting seat may
not share a model family with any Agent the worker reference can resolve to. A
family configured with `refuses_review` cannot review at all; the default
configuration sets it on `anthropic`. One pull request can be given another
seat ([override](../sdlc/engineering.md#the-per-pull-request-override)).

### Migration

Stored records that predate Agents are migrated at boot, for a sealed tenant
when its barrier is unsealed. Each distinct `{backend, model, image,
reasoning_effort}` in a tenant's bindings becomes one Agent `<backend>-<role>`,
with `-2`, `-3` on a clash. A tuple with no model takes the backend's default;
with no default either, the binding is logged and left for an operator. A
tenant with at least one migrated binding also gets a `claude-lead` Agent. A free-text `default_lead_agent` is
cleared and logged. The settings `sdlc.triage_backend`, `sdlc.triage_model` and
`orchestration.lead_agent.{backend,model,system_prompt}` are refused at load
with their replacement named.

## Prompt sets

Every instruction the Software Factory sends an agent is markdown embedded in
the binary. `pkg/orchestration/prompts` is the generic
package — `SetKind`, `PromptSpec`, `SetSpec`, a registry swapped as a whole
under `atomic.Pointer`, a validator, a `${name}` renderer and a content hash.
Two sets register from `init()`: `workflow`, owned by `pkg/orchestration` from
`promptdefaults/workflow/*.md`, and `sdlc`, owned by `pkg/sdlc` from
`promptdefaults/sdlc/*.md`. **The embedded files are the system tenant's
defaults.**

The invariants:

- **A body carries `${name}` holes and nothing else.** Every hole is declared;
  a required hole must stay; an optional one with no value renders as nothing.
  A substituted value is never scanned again. There are no conditionals and no
  loops, because `text/template` in human-edited markdown cannot be validated.
  Loops, plurals, fenced logs, redaction and JSON assembly stay in Go.
- **One validator, three call sites.** `Validate` refuses a blank body, an
  undeclared `${x}`, a missing required variable and a missing marker, each
  with a typed error that names the thing. It runs at registration — where a
  failure panics in `init()` like an unregisterable job runner — at
  `Store.Save`, and when a stored body is resolved for a job.
- **Markers come from the parser's constants.** The charter's markers are
  built from `TurnStopMarker` and every key of `stopCodeOutcomes`, so a stop
  code the runner dispatches on is a code the charter must teach. The reviewer
  charter's come from `ReviewVerdictMarker` and `reviewCodeVerdicts`, and it
  must also keep the two sentences that say CI passed and must not be re-run.
- **`Set.MustRender` panics**, and only assemblers with no error to return use
  it: the content is embedded and was validated against its own spec, so a
  failure is a defect the golden tests catch. Tenant-supplied content does not
  reach it unvalidated: the store refuses it at save and the resolver at
  launch.
- **Resolved once per job.** `launchJob` resolves a `PromptSetProvider`
  runner's set project → tenant → system → embedded, skipping records with
  `follow_parent=true`; the job renders from that `ResolvedSet` for its whole
  life and a resume resolves afresh. A failure refuses the launch with
  `prompts.ResolveError`. `JobStatus.Prompts` records a `VersionRef` per
  prompt and the `prompts:resolved` job audit event names every non-embedded
  answer. The SDLC issue source resolves once per poll and refuses the poll
  on failure.

### Scopes and resolution

| Scope | Record | Written by |
|---|---|---|
| `project` | one project's override | an edit |
| `tenant` | the tenant's copy | the seeder, then edits |
| `system` | the system tenant's record | the boot reconcile only |
| `embedded` | none: the build's file | the build |

`follow_parent=true` marks an unedited copy, and resolution reads through it.
An edit or a rollback clears it; a reset sets it again. Text rendered where no
job or tenant is in scope uses the embedded set: the ACP handshake,
session-resume priming, the catalog's role charters, workflow prompts inside an
SDLC job, the orphaned-label comment and the adoption contract.

**Persistence.** One `prompts.Record` per `(tenant, project | "", set, name)`
in the owning tenant's store via `qrdbsdk.TenantStoreResolver`; the system set
is the tenant-wide record under `qrdbsdk.SystemTenantID`. History is inline
and bounded by `MaxRevisions` (20). Every write is a compare-and-swap on
`Version`; a stale one is `VersionConflictError`. Writes are audited as
resource `prompt` (`create`, `update`, `rollback`, `reset`, `delete`) on the
orchestration store trail, identifiers only. Tenant creation seeds a copy of
each prompt with `follow_parent=true` and deletes its writes on rollback; the
boot reconcile (`pkg/server/prompt_reconcile.go`) moves the system set onto
the build's defaults first, then seeds what each tenant lacks, never touching
an edited record. Without an embedded qrdb node there is no store and every
job renders the embedded defaults.

### Files, service and clients

**Files.** A default file ends with exactly one newline, which is not part of the
prompt. `testdata/prompts/*.golden` in both packages pins what each assembler
renders. The triage charter is outside the sets: `pkg/sdlc/prompts/triage.md`,
embedded and read through `sdlc.TriageCharter()`, so it cannot be overridden.

**The service.** `service.PromptService` (`pkg/service/prompt_service.go`),
reached through `QuicBaaS.Prompts()` and nil when no store is mounted, is
the only path from a transport to the store. Its eight verbs — `List`,
`Get`, `Effective`, `Diff`, `History`, `Put`, `Rollback`, `Reset` — take a
`PromptAddress` (tenant, scope, project, set, name). `Put` takes the body,
a required note and `ExpectedVersion`; `Rollback` and `Reset` take the
version they expect. `system` scope is read-only. Every refusal is
classified by `ClassifyPromptError` into `PromptFaultInvalid`, `NotFound`,
`Conflict` or `Unavailable`, and each transport maps that class through one
table: REST `promptFaultStatus` (`pkg/api/rest/handlers_prompt.go`), gRPC
`promptFaultCode` (`pkg/api/grpc/server_prompt.go`), MCP `promptClasses`
(`pkg/api/mcp/prompt_tools.go`). Each transport binds the call to the
caller's tenant with `tenantctx.Target`. `ErrPromptsUnavailable` is the
unmounted refusal.

**The SDK and CLI.** `quicbaas.Prompts` (`sdk/go/client/prompt`), reached
through `Client.Prompts()`, carries the same eight verbs under the service
name `quicbaas.Prompts`. It refuses an empty set or name as InvalidInput
before any traffic, and a transport that does not declare
`prompt.PromptsCapableTransport` with `PromptTransportUnsupportedError`. Every
transport declares it: REST, gRPC, MCP and embedded carry their own handlers
(`sdk/go/transport/*/prompt_handler.go`,
`sdk/go/transport/embedded/handlers_prompt.go`);
QUIC inherits REST's over HTTP/3 and Unix delegates to gRPC.
`sdk/go/prompt_transport_matrix_test.go` pins all six. The embedded
transport codes errors with `ClassifyPromptError` too, and an unclassified
one is Internal. `quicbaas prompts` (`cmd/quicbaas/prompts.go`) is the CLI
over that client.
The TypeScript SDK has `RestPromptsClient` and `McpPromptsClient`.

### Permissions

`prompts:read` and `prompts:write` are `admin` and
`operator`; `prompts:history` adds `auditor`. All are `ScopeSelf` and outside
the Security Officer's duties (`pkg/permission`). The system set is written
only by the boot reconcile.

### Role charters

A workflow job starts each session with a charter of the `workflow` set,
rendered from the set the job resolved:

| Charter | Session | Keys the body must name |
|---|---|---|
| `charter_lead` | the lead | none |
| `charter_worker` | every worker, whatever its role is called | none |
| `charter_reviewer` | the reviewer | `"approved"`, `"feedback"`, `"new_work_items"` |
| `charter_validator` | an `agent` validator | `"passed"`, `"message"` |

A charter that cannot be rendered is a `CharterRenderError`, and the session is
not spawned: the lead falls back to stateless mode and the reviewer falls back to
the lead as reviewer, each with a warning, a worker's spawn fails, and a
validator reports a
`ValidatorExecutionError`. A role adds text with `agents[].prompt_append`; a
workflow file that sets `system_prompt` is refused with `RetiredFieldError`.
