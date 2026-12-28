# Software Factory — Engineering

> **Status: NORMATIVE** · Last verified: 2026-12-23

This page is the contract for Agents and pools and for the prompt sets, and it
holds the factory's requirements.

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
with no default either, the binding is logged and left for an operator. The
tenant also gets a `claude-lead` Agent. A free-text `default_lead_agent` is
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
(`sdk/go/transport/*/prompt_handler.go`, `embedded/handlers_prompt.go`);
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

## Requirements

These are requirements on a factory that runs with no person and no agent
session attached. **They are not a description of what is built**: what the
code does today is in the pages the **Design** columns link. "The operator" is
the person or agent who answers for the deployment, and "the coordinator" the
agent that runs the work across projects.

### Efficiency

| ID | Requirement |
|---|---|
| SF-EFF-01 | The factory runs continuously. No step depends on a person or an agent session being attached. |
| SF-EFF-02 | The factory idles at near-zero token cost. With no event that needs judgement, it makes no model call. |
| SF-EFF-03 | The factory wakes an agent only for a step marked **(agent)** in the inventory below. Every other step is QuicBaaS code. |
| SF-EFF-04 | The factory spends hardware before tokens. Measurement, polling, scheduling, rule checks and git mechanics run as deterministic code on CPU, never as a model turn. |
| SF-EFF-05 | The factory gives every agent wake the smallest context that decides its question: the records the wake names, snapshots rather than transcripts, and log excerpts within a budget ([task worker contract](#task-worker-contract)). |

### Layering

| ID | Requirement |
|---|---|
| SF-LAY-01 | The factory is a QuicBaaS service on the single embedded qrdb node, with nothing of its own beside it. |
| SF-LAY-02 | The factory keeps all of its state in qrdb, through the qrdb SDK: queues, claims, lane records, placements, reservations, account usage, trains, the operator queue and reports. It has no separate store, no state files and no lock files. |
| SF-LAY-03 | The factory installs nothing on a host: no watcher, timer, cron job or script. Its schedules are timers inside the service. Work on a build host runs in a container that the fleet node daemon starts ([agent-fleet architecture](../agent-fleet/architecture.md)). |
| SF-LAY-04 | Verification and git run inside the worker container, never on the daemon ([the scope fence](architecture.md#the-scope-fence)). |

### Step inventory

Every step of delivering an issue, and when it runs. A step marked **(agent)**
needs a model turn; every other step is code. Where a row here only names a
step, the requirement that covers it states the rule.

Every cap and threshold is configuration in qrdb, so changing one changes a
value and not code.

| ID | Step | When |
|---|---|---|
| | **Intake & triage** | |
| SF-IT-01 | List the open issues, which are the inbound queue, that no lane or factory label has claimed | every status loop |
| SF-IT-02 | Check issue hygiene | every status loop |
| SF-IT-03 | Decide whether an issue is actionable: it has an objective and a verification, fits one lane, and traces to a SPEC row or to operator words relayed by the coordinator **(agent)** | per candidate issue |
| SF-IT-04 | Order the ready queue | every status loop |
| SF-IT-05 | Claim the issue; label it when it needs a security review | per lane |
| SF-IT-06 | Split an issue that is too large for one lane (more than about 300 turns) into slices, and file them **(agent)** | occasional |
| SF-IT-07 | Write the lane brief from the template | per lane |
| | **Lane lifecycle** | |
| SF-LN-01 | Choose the route (backend, model, effort) from the model-usage table, using the issue's labels and size | per lane |
| SF-LN-02 | Launch the lane | per lane |
| SF-LN-03 | Refill a free slot | per lane end |
| SF-LN-04 | Classify each lane as running, done, limited or stalled (stalled means no log event for 15 minutes and no background task). Record the end reason: idle grace of 20 s, the 6-hour cap, a limit, or a crash | every health check |
| SF-LN-05 | Kill and resume a lane that has been stuck for 10 minutes | on stall |
| SF-LN-06 | Resume a crashed lane | on crash |
| SF-LN-07 | Read a failing lane's ledger and decide whether to resume it, re-slice it or abandon it **(agent)** | on repeated failure |
| SF-LN-08 | Compact the session at its threshold (coordinator 70 %, lane 80 %), writing the ledger first | per session |
| SF-LN-09 | Write the code for the slice, run its tests and make signed commits **(agent)** | per lane |
| SF-LN-10 | Clean up a merged lane: remove its container and clone, prune the host, and clean the project when it is finished | per merge |
| | **Placement & capacity** | |
| SF-PL-01 | Measure each build host | per placement |
| SF-PL-02 | Pick the host. Committed CPU is the larger of busy CPU and 2 cores per running lane, plus the lanes still starting and the holds. Headroom is 80 % of the cores minus committed. A host is eligible when its headroom covers the lane's CPUs (default 6); its available memory, less this lane's and the starting lanes' memory (default 14 GiB each), stays at or above 10 % of total; memory pressure (full, 10 s) is at most 5 % and CPU pressure at most 15 %; its running and starting lanes are below its lane cap; and its device and project gates admit the lane. Load average and swap-in are not gates; the operator can add per-host 1- and 15-minute load caps. Policy: lowest committed share of cores (the default, host order breaking ties), a fixed order, or most headroom. Verifies are placed the same way | per placement |
| SF-PL-03 | Serialize placement per host. Hold a slot for 180 s and keep a reservation for 300 s | per placement |
| SF-PL-04 | Queue a lane that no host can take | on refusal |
| SF-PL-05 | Refuse an unfit host | on incident |
| SF-PL-06 | Prepare a new host with the module cache and repository mirror | per new host |
| SF-PL-07 | Trim the shared build cache | per lane end |
| | **Verification & gates** | |
| SF-VG-01 | Fetch the finished lane's branch from the worker | per lane end |
| SF-VG-02 | Check provenance, and that the clone is clean | per lane |
| SF-VG-03 | Check that the branch merges cleanly into main (merge-tree) | per lane |
| SF-VG-04 | Run the gates | per lane |
| SF-VG-05 | Detect a diff that needs a security review | per lane |
| SF-VG-06 | Diagnose a failed gate and write the fix **(agent)** | per failure |
| | **Epic PRs** | |
| SF-TR-01 | Open one PR per epic, under the open-PR cap | per epic |
| SF-TR-02 | Arm auto-merge and the merge queue on the PR, and never merge. Security review runs on the PR; nothing is refused before the push. Three failed review rounds escalate to the tenant's agent, never the operator | per PR |
| SF-TR-03 | Build the train: a merge-tree precheck (any conflict refuses the whole train), signed no-fast-forward merges, and a backup ref | per train |
| SF-TR-04 | Land a lane that conflicts with its train or with main, using a fix lane on the train **(agent)** | per conflict |
| SF-TR-05 | Open the PR | per train |
| SF-TR-06 | Arm native auto-merge on qualifying PRs | every status loop |
| SF-TR-07 | Update a behind or conflicting branch | on conflict |
| | **Review** | |
| SF-RV-01 | Request a review | per PR head |
| SF-RV-02 | Review the diff and return APPROVED or REQUEST_CHANGES **(agent)** | per PR head |
| SF-RV-03 | Track every REQUEST_CHANGES | per verdict |
| SF-RV-04 | Judge each finding, then accept it as a fix or answer it with a written rebuttal **(agent)** | per verdict |
| SF-RV-05 | Re-request a stale approval | per push |
| SF-RV-06 | Escalate a review deadlock to the project's Tenant Agent | on deadlock |
| SF-RV-07 | Refuse self-approval | per PR |
| | **CI** | |
| SF-CI-01 | Wait for the required check on every train head | every health check |
| SF-CI-02 | Tell a queue from a failure | per pending run |
| SF-CI-03 | Classify a red run | per red run |
| SF-CI-04 | Diagnose a code failure and answer the red PR within 1 hour, with a fix commit or a written cause **(agent)** | per red run |
| SF-CI-05 | Dispatch the batch suites on main | per merge |
| SF-CI-06 | File the batch findings | per finding |
| | **Merge & release** | |
| SF-MR-01 | Check the merge preconditions, and that the forge accepts the branch | per merge pass |
| SF-MR-02 | Arm auto-merge and the merge queue, pinned to the head commit | per merge pass |
| SF-MR-03 | Fast-forward the local main after each merge | per merge |
| SF-MR-04 | Order PRs into the merge queue | per merge pass |
| SF-MR-05 | Run the stranded-work detector (the merge commit tree equals the branch tip tree), then delete the branch | per merge |
| SF-MR-06 | Confirm that the closed issues closed, and release the claim | per merge |
| SF-MR-07 | Tag a release on a green main on the forge, then run the post-tag consumer check | per release |
| | **Accounts & tokens** | |
| SF-AC-01 | Record each account's 5-hour and 7-day usage and reset times | per launch and per limit event |
| SF-AC-02 | Select the account for a launch from the pool of five Claude accounts; the Codex login is outside the pool and this rule. Eligible: not excluded, not held by a limit, 5-hour usage at most 70 %, 7-day usage at most 90 %. Room: fewer than 5 lanes on the account across every project, and remaining weekly headroom of 5 % per lane including the new one. Accounts with room rank first; with none, an eligible account without room still takes the lane. Rank: lowest 5-hour usage, then earliest weekly reset (a never-used account first, an unknown reset last), then fewest live lanes, least recorded usage, and name. None eligible: no launch, and report the earliest time an account comes back | per launch |
| SF-AC-03 | Class each lane light, moderate or heavy by turns, cost and peak context (weights 0.3, 0.5 and 1). Start at most 1 heavy lane per account per 30 minutes, and mix weights on one account | per launch |
| SF-AC-04 | Classify a limit hit, in this order: a rejected rate-limit event, then the error category, then a 429, then the text. Mark the lane limited | per limit event |
| SF-AC-05 | Rotate a limited lane, or wait for the earliest reset | per limit event |
| | **Health & monitoring** | |
| SF-HM-01 | Run the health check | every 10 minutes |
| SF-HM-02 | Run the coordinator tick | every 30 minutes |
| SF-HM-03 | Collect every project's fleet state into one view | every status loop |
| SF-HM-04 | Keep the lane events in a rotating log | continuous |
| SF-HM-05 | Detect a stuck PR: none landing this hour, red with no answer, or a review overdue | every status loop |
| SF-HM-06 | Detect a failing host (full disk, memory exhaustion, or a host that stops answering) and stop placing on it | on incident |
| | **Messaging & reporting** | |
| SF-MS-01 | Run the status loop: wake, gather, decide, report | every 55 minutes |
| SF-MS-02 | Write the status line | every status loop |
| SF-MS-03 | Roll the status lines up into the operator's report files | every status loop |
| SF-MS-04 | Deliver an order to a session | per order |
| SF-MS-05 | Interpret an order and change the plan. The newest order wins, except over the credential, history, architecture and spend rules **(agent)** | per order |
| SF-MS-06 | Write the operator-facing digest of the fleet's state **(agent)** | per reporting cycle |
| | **Docs & agreement** | |
| SF-DA-01 | Run the SPEC/ROADMAP agreement check. The set of features in the SPEC Features table equals the set in the ROADMAP. Each ROADMAP line has the form `- **f** — outcome — link — status`. Each line sits in the section its SPEC status maps to. A mismatch is fixed in the open docs PR that finds it or in one follow-up docs PR; no issue is filed for it | every PM cycle |
| SF-DA-02 | Report every docs PR | per docs PR |
| SF-DA-03 | Check that each lane traces to a SPEC row or to relayed operator words, and that its brief names the row | per lane |
| SF-DA-04 | Write and update the feature documentation for a slice **(agent)** | per feature slice |
| SF-DA-05 | Check the publication rules | per docs PR |
| SF-DA-06 | Check a cross-project seam | per seam |
| | **Operator queue** | |
| SF-OQ-01 | Write an operator question: its options, and the reversible choice taken while it waits **(agent)** | per decision |
| SF-OQ-02 | Keep the operator queue | per decision |
| SF-OQ-03 | Apply an operator answer that picks one of the listed options | per answer |
| | **Retention** | |
| SF-RT-01 | Retain the lane's transcript before the lane is cleaned up | per lane clean |
| SF-RT-02 | Push the backup refs and verify them before a branch is deleted | per train |
| SF-RT-03 | Rotate and age out the fleet logs and per-gate logs by size, count, age and free space | continuous |
| SF-RT-04 | Prune ended containers, clones and volumes from each host | per lane clean |
| SF-RT-05 | Keep each lane's ledger and end reason with its record | per lane |

### Deterministic requirements

Each is a requirement on QuicBaaS code. **Design** links the existing design where
there is one.

| ID | Requirement | Covers | Design |
|---|---|---|---|
| SF-D-01 | The factory reads the open issues of every bound project from the forge, by webhook or poll, and records each one in qrdb with its labels, milestone, priority and claim. | SF-IT-01 | [sdlc](../sdlc/engineering.md#which-issues-are-candidates) |
| SF-D-02 | The factory reports every open issue that is not labelled, milestoned and `task:ready`. It never closes an issue itself. | SF-IT-02 | [sdlc](../sdlc/engineering.md#when-triage-closes-an-issue) |
| SF-D-03 | The factory orders the ready queue by rule: release-blocker and release-candidate issues first, then priority label and milestone. An unmilestoned `priority:low` issue waits while a stuck PR or a due milestone has work. | SF-IT-04 | [sdlc](../sdlc/architecture.md) |
| SF-D-04 | The factory claims an issue with `task:in-progress` before any worker starts, and skips an issue that is already claimed. | SF-IT-05 | [autonomy](../orchestration/engineering.md#the-claim-takes-the-task-off-the-queue) |
| SF-D-05 | The factory renders the lane brief from the issue and the triage verdict, with no model turn: Objective, Context, Scope, Done when, Route and SPEC row. | SF-IT-07, SF-DA-03 | [prompt sets](#prompt-sets) |
| SF-D-06 | The factory refuses to brief an issue that names neither a SPEC row nor relayed operator words, and puts the issue on the operator queue. | SF-DA-03, SF-OQ-02 | |
| SF-D-07 | The factory picks a lane's backend, model and effort from a routing table keyed on the issue's labels and size class. | SF-LN-01 | [agents](#agents) |
| SF-D-08 | The factory launches a lane as one container holding an isolated clone, one agent session and one per-lane code-intelligence server. The lane's container never pushes. | SF-LN-02 | [autonomy](../orchestration/engineering.md#autonomous-projects) |
| SF-D-09 | The factory starts the next ready issue within five minutes of a lane ending, while ready issues and capacity exist, and keeps at least three issues in flight. | SF-LN-03 | [architecture](architecture.md#admission) |
| SF-D-10 | The factory classifies each lane as running, done, limited or stalled from its event log, and records the end reason: idle grace, session cap, limit or crash. | SF-LN-04 | [accounts](../accounts/architecture.md#the-reaper-and-the-stall-detector) |
| SF-D-11 | The factory restarts a stalled lane, and resumes a crashed lane from its fetched branch and ledger. It does neither by waking an agent. | SF-LN-05, SF-LN-06 | [accounts](../accounts/architecture.md#recovery) |
| SF-D-12 | The factory rolls a session at its context threshold once the ledger is written, and resumes the work from the ledger. | SF-LN-08 | [sdlc](../sdlc/architecture.md#a-full-context-rolls-the-session-not-the-attempt) |
| SF-D-13 | The factory deletes a lane's branch, container, clone and volumes only after three things: the stranded-work detector passes, the backup refs are verified, and the lane's records are retained. | SF-LN-10, SF-MR-05, SF-RT-02, SF-RT-04 | |
| SF-D-14 | Before each placement, the factory measures every build host: busy CPU with running lanes and CI jobs inside it, memory and CPU pressure, available and total memory, the lanes running and starting from every project, container disk use, and the 1- and 15-minute load. | SF-PL-01 | [architecture](architecture.md#fleet-capacity-two-sources-one-answer) |
| SF-D-15 | The factory places a lane or a verify only on a host that passes the gates of SF-PL-02, plus any per-host load caps configured, and that is prepared, under its disk ceiling and not excluded. It chooses among eligible hosts by the configured policy: lowest committed share of cores by default, or a fixed order, or most headroom. | SF-PL-02, SF-PL-05 | [architecture](architecture.md#fleet-capacity-two-sources-one-answer) |
| SF-D-16 | The factory serializes placement per host, so two concurrent decisions never both take the last capacity on one host. A placed lane counts against the host's lane cap, committed CPU and memory from the moment it is placed until its own load shows in the host's measurements. The factory holds a placed slot until the lane reports in, and expires the reservation after its lease. | SF-PL-03 | [accounts](../accounts/architecture.md#reservations) |
| SF-D-17 | The factory parks a lane that no host can take, and readmits it when a host measurement changes. | SF-PL-04 | [architecture](architecture.md#parking-not-waiting) |
| SF-D-18 | The factory prepares a new host only after the operator's approval is recorded, and only by starting a container through the fleet node daemon. | SF-PL-06 | [fleet](../agent-fleet/architecture.md) |
| SF-D-19 | When a lane or verify ends, the factory trims the project's shared build cache to three quarters of its ceiling, sparing entries used in the last 120 minutes. | SF-PL-07 | [architecture](architecture.md#workspace-storage-tiers) |
| SF-D-20 | The factory verifies a finished lane in the toolchain image on a build host. The checks are signatures against the key the forge publishes, the agent identity as author, no tool-attribution trailers, a clean merge into main, and the gates: lint, vet across build tags, build, race tests, coverage as CI measures it, coded sentinels and the feature integration targets. It keeps one log per gate. | SF-VG-01, SF-VG-02, SF-VG-03, SF-VG-04 | [sdlc](../sdlc/architecture.md#verification-judges-the-merge-result-not-the-branch-tree) |
| SF-D-21 | The factory puts the `code-review` label on a change that touches a security-review path or tags a release, and on no other change. | SF-IT-05, SF-VG-05 | [sdlc](../sdlc/engineering.md#review) |
| SF-D-22 | The factory lands every verified lane of an epic on the epic's one PR from `issue/<n>-<slug>`, opening the PR once and rewriting its body after; it creates no `train/` branch. A member PR found beside its epic PR is folded into the epic branch and closed with a pointer to the epic PR. | SF-TR-01 | [sdlc](../sdlc/architecture.md#the-epic-pull-request) |
| SF-D-23 | The factory keeps at most the repository's own cap of non-draft PRs open; drafts never count, and a cap of zero or less is refused and holds every PR draft (fail closed). A PR past the cap stays draft, and verified work waits in its branch. | SF-TR-01 | [sdlc](../sdlc/architecture.md#the-open-pr-cap) |
| SF-D-24 | The factory merges one branch into another (a member PR's branch into its epic branch) signed and no-fast-forward, never by a rewrite; a conflict refuses the merge and writes nothing. It refuses to open the epic PR unless a backup ref holds the head. | SF-TR-03, SF-RT-02 | [sdlc](../sdlc/architecture.md#building) |
| SF-D-25 | The factory opens the epic PR with the Closes lines, the docs files changed and the open questions in its body. It labels the PR `task:ready`, inherits `code-review` from its issues, keeps it draft until it is labelled, and never force-pushes. | SF-TR-05 | [sdlc](../sdlc/architecture.md#the-epic-pull-request) |
| SF-D-26 | On every pass, the factory arms native auto-merge on qualifying PRs and holds `code-review` PRs until they are approved. | SF-TR-06 | [sdlc](../sdlc/architecture.md#landing) |
| SF-D-27 | The factory updates a behind or conflicting branch by merging main into it, never by rebase. It wakes an agent only when that merge conflicts. | SF-TR-07 | [sdlc](../sdlc/architecture.md#restart) |
| SF-D-28 | The factory requests a review when the preconditions hold: the label, the base merged in, the claim held and CI green on the head. It re-requests review after any push that makes an approval stale. It never lets the author identity approve. | SF-RV-01, SF-RV-05, SF-RV-07 | [sdlc](../sdlc/engineering.md#review) |
| SF-D-29 | The factory tracks every REQUEST_CHANGES. It wakes the review-response worker at once, marks the PR as a defect when it is unanswered at 24 hours, and hands the PR to the project's Tenant Agent after 3 rounds. | SF-RV-03, SF-RV-06 | [sdlc](../sdlc/engineering.md#review) |
| SF-D-30 | The factory follows the required check on every train head. It treats a long pending run as a queue (no re-push, re-run or cancel) and a cancelled run as no verdict. | SF-CI-01, SF-CI-02 | [sdlc](../sdlc/architecture.md#the-verdicts) |
| SF-D-31 | The factory classifies a red run by signature. It re-runs only the failed jobs of a known infrastructure failure, within the re-run budget. For a code failure it wakes a fix worker in time to answer within 1 hour. | SF-CI-03 | [sdlc](../sdlc/architecture.md#the-re-run-budget) |
| SF-D-32 | The factory dispatches the batch suites on main after each merge. It files one issue per distinct real finding, deduplicated against the open issues by test and signature. | SF-CI-05, SF-CI-06 | |
| SF-D-33 | The factory arms auto-merge and the merge queue on a PR only when it is open, its required check is green on the head, its approval is current on a `code-review` PR, and no REQUEST_CHANGES stands. The merge queue merges; the factory never merges. PRs enter the queue critical-path rows first, then by PR number. | SF-MR-01, SF-MR-02, SF-MR-04 | [sdlc](../sdlc/architecture.md#landing) |
| SF-D-34 | After each merge, the factory fast-forwards its mirror of main, confirms the closed issues and releases the claim. | SF-MR-03, SF-MR-06 | [sdlc](../sdlc/architecture.md#outcomes-every-way-a-task-stops-and-what-reaches-the-issue) |
| SF-D-35 | The factory tags a release on a green main when the release gate is met, then runs the post-tag consumer check. | SF-MR-07 | |
| SF-D-36 | The factory keeps each account's 5-hour and 7-day usage and reset times in qrdb. | SF-AC-01 | [accounts](../accounts/architecture.md#the-consumption-ledger) |
| SF-D-37 | The factory selects the account for a launch by the eligibility, room and ranking rules and the lane weights of SF-AC-02 and SF-AC-03. | SF-AC-02, SF-AC-03 | [accounts](../accounts/architecture.md#selection) |
| SF-D-38 | The factory classifies a limit hit in the order of SF-AC-04 and marks the lane limited. It then rotates the lane onto an eligible account, or holds it until the earliest reset and reports that time. | SF-AC-04, SF-AC-05 | [accounts](../accounts/architecture.md#rotating-a-session-onto-another-account), [sdlc](../sdlc/architecture.md#a-refused-account-rolls-the-session-onto-another-account) |
| SF-D-39 | The factory runs the health pass every 10 minutes as code: lanes, hosts, runners, CI on every train, and main. The timed status loop and the coordinator tick become events on the same pass. A pass wakes an agent only when a rule fires that names an agent step. | SF-HM-01, SF-HM-02, SF-MS-01 | |
| SF-D-40 | The factory keeps one fleet snapshot per project in qrdb (lanes, hosts, trains, PRs, accounts). Every report and every agent wake reads the snapshot, never a transcript. | SF-HM-03 | |
| SF-D-41 | The factory streams lane events into a log with size rotation, a keep count, an age limit and a free-space floor. | SF-HM-04, SF-RT-03 | |
| SF-D-42 | The factory detects a stuck PR and a failing host. It reports the PR, and stops placing on the host until the host passes the next measurement. | SF-HM-05, SF-HM-06 | [fleet](../agent-fleet/architecture.md#liveness-heartbeat-and-recovery) |
| SF-D-43 | On every pass the factory writes the status line from the snapshot (lanes from live containers, trains as N/3, open PRs, the PR landing this hour and its blocker, open questions) and appends it to the project's report in qrdb. | SF-MS-02, SF-MS-03 | |
| SF-D-44 | The factory delivers an order as a typed message on the recipient's queue in qrdb and records when it is read. It never types into a terminal. | SF-MS-04 | |
| SF-D-45 | The factory runs the SPEC/ROADMAP agreement check of SF-DA-01 on every change to either file, and refuses a change that breaks agreement. It files no issue for a mismatch. | SF-DA-01 | |
| SF-D-46 | The factory reports every PR that changes SPEC, ROADMAP or `docs/` to the coordinator, at open and at merge, with its number, head and the rows or files changed. | SF-DA-02 | |
| SF-D-47 | The factory refuses a PR that adds an internal host name, address or home path to a feature folder, or a feature doc without its status banner. | SF-DA-05 | |
| SF-D-48 | The factory refuses to file an issue about a cross-project feature until a row with the same name exists in both projects' SPECs. | SF-DA-06 | |
| SF-D-49 | The factory keeps the operator queue in qrdb. Each question is numbered and holds its options, the reversible choice in force, its relay path and its answer. The factory keeps working on the reversible choice. When an answer picks a listed option, it applies the answer with no model turn. | SF-OQ-02, SF-OQ-03 | |
| SF-D-50 | Before a lane is cleaned, the factory retains the lane's transcript, ledger, end reason and gate logs with the lane record. It ages them out by policy. | SF-RT-01, SF-RT-03, SF-RT-05 | [architecture](architecture.md#workspace-storage-tiers) |

### Task worker contract

Each agent step is a requirement on the task worker the factory wakes. SF-A-01 to
SF-A-05 hold for every wake.

| ID | Requirement | Design |
|---|---|---|
| SF-A-01 | Every wake is a task with a typed input record and a typed output record. The factory reads the result from structure, never from prose. An output that is not a valid record is asked for once more, and after that the task is parked. | [sdlc](../sdlc/engineering.md#the-verdict-is-read-from-structure-never-from-prose), [sdlc](../sdlc/engineering.md#a-reply-that-stated-no-verdict-is-asked-once-more-for-one) |
| SF-A-02 | A wake's input is the smallest context that decides its question: the records its row names, the fleet snapshot rather than transcripts, and log excerpts within the log budget. The worker's tools are cut down to what its output needs. | [sdlc](../sdlc/architecture.md#two-log-budgets) |
| SF-A-03 | Every wake runs under its role's spend window and its turn cap. A wake that reaches either ends with its outcome recorded and is not re-run automatically. | [spend limits](#spend-limits), [sdlc](../sdlc/architecture.md#why-budget_exhausted-cannot-be-readmitted) |
| SF-A-04 | No timer wakes an agent. Every wake is recorded with the event that triggered it. | [sdlc](../sdlc/engineering.md#what-wakes-it) |
| SF-A-05 | No agent's instructions ask it to do deterministic work. The factory does that work, and the prompt does not mention it. | [prompt sets](#prompt-sets) |

| ID | Worker | Woken when | Input context | Output | Budget or cap | Covers |
|---|---|---|---|---|---|---|
| SF-A-06 | Triage | A candidate issue is new, or has changed since its last verdict | The issue's title, body, labels and milestone; the SPEC row it names; the IDs of its cluster | `ready`, `not ready` with the missing fields, or `split` with child slices (objective, scope, done when, SPEC row) | Triage bounding: one per project, off the worker budget ([sdlc](../sdlc/engineering.md#bounding-one-per-project-and-off-the-worker-budget)) | SF-IT-03, SF-IT-06 |
| SF-A-07 | Coding | A ready, claimed issue has a host and an account | The rendered brief, the checked-out branch, and the ledger on a resume | Signed commits on the branch, the ledger and the turn outcome. No push and no PR | One slice per session; more than about 300 turns means split; the 6-hour session cap; the role's spend window | SF-LN-09, SF-DA-04 |
| SF-A-08 | Fix | A failed gate, or a CI code-failure verdict | The failing gate's or job's log excerpt within the log budget, the diff and the brief | Fix commits on the same branch or train, or a written cause | The role's spend window. A red PR is answered within 1 hour | SF-VG-06, SF-CI-04 |
| SF-A-09 | Review | The review preconditions hold on a new head | The diff against base, the changed-file list, the issue's done-when, and the conventions that no lint rule checks | APPROVED, or REQUEST_CHANGES with inline findings | One review job per PR at a time; the reviewer seat's spend window; the independence rule ([failover](#failover)) | SF-RV-02 |
| SF-A-10 | Review response | A REQUEST_CHANGES verdict | The findings, the lines they cite and the brief | For each finding: accept (it becomes a fix task) or a rebuttal | 3 rounds; answered within 2 hours | SF-RV-04 |
| SF-A-11 | Conflict resolution | Merging main into a branch, or a lane into a train, conflicts | The conflicting hunks with both sides, and both lanes' briefs | A merge commit that resolves the conflict, or a re-slice verdict | The role's spend window | SF-TR-04 |
| SF-A-12 | Lane recovery | The restart and resume rules of SF-D-11 are used up for a lane | The lane's ledger, its end reasons and its gate results | `resume`, `re-slice` or `abandon`, with a reason | The role's spend window | SF-LN-07 |
| SF-A-13 | Order intake | An order arrives that is not a structured command | The order text, the rules it may not override, and the snapshot | A structured change (configuration, queue or hold) or an operator question | The role's spend window | SF-MS-05 |
| SF-A-14 | Operator question | A rule puts a decision on the operator queue | The triggering record, the rule and the known options | The question text, the options and the reversible choice | The role's spend window | SF-OQ-01 |
| SF-A-15 | Operator digest | The reporting cycle the coordinator sets | The change in the snapshot since the last digest, and the open operator questions | The digest text | The role's spend window | SF-MS-06 |
