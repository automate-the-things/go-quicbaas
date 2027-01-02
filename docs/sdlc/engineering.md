# SDLC — Engineering

> **Status: NORMATIVE** · Last verified: 2026-12-23
> The SDLC module's exported surface, invariants, typed errors, the project
> binding, configuration, review and triage. The design is [architecture.md](architecture.md).
> Conflicts with this document are defects.

The engine's own contract is
[../software-factory/engineering.md](../software-factory/engineering.md). The
`sdlc` module adds one service, its own records and one set of typed errors
on top of it.

## Exported surface


| Symbol | File | What it is |
|---|---|---|
| `sdlc.ProjectBinding` | `pkg/sdlc/binding.go` | The project's autonomous-development configuration. See [the fields](#the-project-binding) |
| `sdlc.ForgeConfig` | `pkg/sdlc/binding.go` | The `forge:` half: type, API root, owner/repo, trigger label, label map, secret refs, pinned `SSHHostKey` |
| `sdlc.ReviewPolicy` / `sdlc.RankingPolicy` | `pkg/sdlc/binding.go` | The review gate, and the project's contribution to dependency ranking |
| `orchestration.AgentRef` | `pkg/orchestration` | The binding's `worker` and `triage` slots: an Agent or a pool, which carries the backend, the model and the image |
| `sdlc.ClusteringPolicy` / `sdlc.OnboardingConfig` | `triage_cluster.go`, `onboarding_config.go` | The binding's `clustering` and `onboarding` blocks |
| `sdlc.Delivery` | `pkg/sdlc/delivery.go` | What one attempt delivered: branch, base, target, head SHA, `DeliveryPullRequest`, `[]ReviewRecord`, `[]CheckRecord`, CI reruns and the last turn |
| `sdlc.IssueSource` | `pkg/sdlc/issue_source.go` | The `forge_issue` `TaskSource`; `NewIssueSource(bindings, forges, clusters, pageLimit)` |
| `sdlc.Hooks` | `pkg/sdlc/hooks.go` | The lifecycle moments; `NewHooks(HooksConfig)` |
| `sdlc.SurfacePolicy` | `pkg/sdlc/blocked.go` | Retry attempts, interval and post timeout for surfacing a park to the issue |
| `sdlc.UnblockCondition` / `sdlc.UnblockKind` | `pkg/sdlc/readmission.go` | The typed vocabulary a park is expressed in, and what a sweep can decide for itself |
| `sdlc.DependencyAnalyzer` / `sdlc.DependencyManifest` | `pkg/sdlc/analyzer.go` | Blast-radius ranking inputs; `NewStaticManifestSource` for a declared graph |
| `sdlc.WebhookRouteIndex` | `pkg/sdlc/webhook_index.go` | The system-plane index that routes an unauthenticated webhook to a tenant |
| `sdlc.AttentionService` | `pkg/sdlc/attention_service.go` | The attention inbox: parked tasks that need a person, and their resolution |
| `sdlc.IssueAdopter` | `pkg/sdlc/adopt.go` | Adopts an issue no task holds, optionally with its open pull request and an owner ruling |
| `service.SDLCService` | `pkg/service/sdlc_service.go`, `sdlc_operator.go`, `sdlc_worker_image.go`, `sdlc_onboard_repo.go` | `Bind`, `Unbind`, `Binding`, `GetBinding`, `ListBindings`, `Onboard`, `OnboardRepo`, `Conformance`, `OpenWork`, `ReviewerSelection`, `SetReviewerOverride`, `ClearReviewerOverride`, `Delivery`, `AdoptIssue`, `Attention`, `FileIssue`, `Collaborators`, `WorkerImageStatus`, `RefreshWorkerImage`, `NudgeProject`, `ForgeFor`, `ForgeToken`, `WebhookSecret` |

## Invariants

- **`Bind` turns the project autonomous** (`enableAutonomy`) and registers no
  workflow: an `sdlc` job has no workflow, and `default_workflow` belongs to
  the lead-driven `workflow` runner.
- **The binding stores secret *references*, never secret values.** `Bind`
  proves each reference resolves in the tenant's secret store
  (`checkSecrets`, and `checkReviewerSecrets` for each review seat) before the
  record is written.
- **A binding is refused for a project the pipeline could not deliver**
  (`checkProject`): no signing policy, an invalid one, or a repository host
  outside `sdlc.repo_hosts`.
- **Tenancy is the caller's own.** The tenant bound to the request by the
  authenticator wins; a `tenant_id` query naming another tenant is refused
  rather than honoured (`sdlcTenant`, `pkg/api/rest/handlers_sdlc.go`, and its
  gRPC twin in `pkg/api/grpc/server_sdlc.go`).

## Error semantics and the status mapping

`respondSDLCError` (`pkg/api/rest/handlers_sdlc.go`) and its gRPC twin
`convertSDLCError` (`pkg/api/grpc/server_sdlc.go`) are the two mappings; Unix
inherits the gRPC one verbatim and QUIC the REST one. Both first answer the
service layer's reference errors: `ReferenceNotFoundError` is `400` /
`InvalidArgument` and `ReferenceUnavailableError` is `503`, naming the field
the operator has to fix.

| Error | HTTP | gRPC |
|---|---|---|
| `sdlc.ErrNotFound`, an orchestration not-found error, `service.ProjectNotFoundError` | `404` | `NotFound` |
| `sdlc.BindInProgressError` (another bind, unbind or onboard holds the project's bind lease) | `409` | `FailedPrecondition` |
| `sdlc.ErrAlreadyExists`, `sdlc.ErrVersionConflict`, `sdlc.ErrWebhookRouteConflict`, `orchestration.ErrTaskSourceAlreadyAdopted` | `409` | `AlreadyExists` |
| `sdlc.ErrAdoptionRefused`, `orchestration.ErrTaskInvalidState` (an attention item another caller already resolved) | `409` | `FailedPrecondition` |
| `sdlc.ErrInvalidInput`, `sdlc.ForgeNotRegisteredError`, `sdlc.StrategyNotRegisteredError`, `orchestration.ErrWorkflowValidation`, `orchestration.ErrInvalidInput` | `400` | `InvalidArgument` |
| `sdlc.ErrReview` | `500` | `InvalidArgument` |
| `sdlc.ErrAdoptionIncomplete` — the task exists and runs; a forge write after it did not land | `502` | `Unavailable` |
| `rest.ErrSDLCTenantMismatch` — `tenant_id` is not the caller's own | `403` | `PermissionDenied` |
| `sdlc.ErrUnavailable`, `rest.ErrSDLCServiceUnavailable` — the module is not running on this node | `503` | `Unavailable` |
| anything else | `500` | `Internal` |

`sdlc.ProjectDeletingError` wraps `sdlc.ErrVersionConflict`, so it answers
`409` / `AlreadyExists`; `sdlc.BindWithdrawError` answers what its cause maps
to, so a store fault during the withdrawal is `500`.

**Fail-closed paths.** `NewForgeBackend` refuses a forge type this build
carries no adapter for rather than degrading; a webhook whose project,
secret or signature does not check answers the same `401 unauthenticated`
for all three, so the response distinguishes nothing an attacker could use;
a verification criterion with no containerized session is refused with
`VerificationNotContainerizedError` rather than run on the daemon; an
`ssh://` repository with no pinned host key is refused before the worker
spawns (`orchestration.SSHHostKeyError`).

## Persistence

The module's two main tenant-scoped records are the binding and the delivery.
Beside them it keeps issue clusters, per-pull-request reviewer overrides and
small bookkeeping records, plus one system-plane webhook route index.
Everything else a reader sees is the engine's Project, Task, Job and Session.

## The project binding

A **binding** attaches an orchestration Project to a forge repository and is
that project's autonomous-development configuration: which repository it
delivers to, which SDLC it follows, which agent writes the code, what verifies
the work, and how its pull requests are judged. It is `sdlc.ProjectBinding`
(`pkg/sdlc/binding.go`), stored per tenant.

- The full wire shape, and every transport it travels on, is in
  [api.md](api.md).
- Binding a live project step by step is in
  [user.md](user.md#bind-a-project-and-follow-one-issue).

| Field | What it is | Where it is documented |
|---|---|---|
| `project_id` | The orchestration Project the binding attaches to | — |
| `forge` | The repository and how the module reaches it | [below](#forge-fields) |
| `strategy` | The registered SDLC the project follows; resolved fail-closed | [The SDLC strategy](architecture.md#the-sdlc-strategy) |
| `worker` | The Agent or pool that writes the code; every Agent it resolves to declares the coding role | [Agents and pools](../software-factory/engineering.md#agents) |
| `worker_prompt_append` | Run-time prompt material after the worker's charter | below |
| `verification` | Shell commands that must pass before review, run in the worker's checkout | [Verification](architecture.md#verification-judges-the-merge-result-not-the-branch-tree) |
| `review`, `reviewer`, `reviewers` | The review gate, the default review seat and the alternate profiles | [Review](#review) |
| `modules` | How the worker reaches private Go modules | [below](#modulesrewrite_prefix--private-go-modules-resolve-at-the-forge) |
| `telemetry` | Where the project's agent sessions export OpenTelemetry metrics and events | [below](#telemetry--agent-sessions-export-opentelemetry) |
| `managed_settings` | Claude Code permission rules every agent session of the project is denied | [below](#managed_settings--what-agent-sessions-may-never-do) |
| `security_scan` | Whether the project's repository gets a weekly security scan issue, and its labels | [below](#security_scan--a-weekly-security-scan-issue) |
| `max_review_rounds` | Review rounds before escalation to a person; zero takes 3 | [Review](#review) |
| `ranking` | The project's contribution to task ordering | [Issue priority](architecture.md#issue-priority-blast-radius-shifted-by-priority-labels) |
| `triage`, `triage_prompt_append`, `triage_may_close` | The triage Agent (empty takes `sdlc.triage_agent`, then the worker), its prompt material, and whether it may close an already-done issue | [Triage](#triage) |
| `discovery` | `poll`, `webhook` or `both` (the default) | [Discovery modes](#discovery-modes--poll-webhook-both) |
| `readiness` | What an issue must satisfy before it becomes a Task | [Admission and readiness](../software-factory/architecture.md#admission-and-readiness) |
| `onboarding` | What provisioning writes to the forge and what conformance checks | [Onboarding a repository](architecture.md#onboarding-a-repository) |
| `clustering` | Whether triage adopts related ready issues as one task; on by default | [Clustering](#clustering--related-ready-issues-become-one-task) |
| `open_pr_cap` | Required, no default: the most non-draft open pull requests the repository may hold; a bind without a positive value is refused | [The open-PR cap](architecture.md#the-open-pr-cap) |
| `profile` | The profile the binding is held to: empty for the standard one, or `ai-native`, which refuses a binding that turns off any check the profile requires | [The launch gates](architecture.md#the-launch-gates) |
| `hooks` | The project's format and lint commands, bug labels and test paths; enforced before review | [api.md](api.md#the-sdlc-module) |
| `autonomy` | `review`, `merge` or `production`: how far a delivery goes without a person; empty merges | [api.md](api.md#autonomy-tiers) |
| `rulers` | Forge logins with owner-ruling authority for this project | below |

`provisioned_webhook_url`, `epoch`, `write_token`, `created_at` and
`updated_at` are set by the service; a value a caller sends is ignored.

The rest of this section documents the **forge half** of the record —
`forge:` — and, in detail, the one field of it that decides whether a worker
can check out at all over ssh.

`rulers:` (a list of forge logins) adds owner-ruling authority for this
project on top of the repository owner and the node's `sdlc.rulers`. Each is
validated at bind time: a malformed login is `400`, and a login that is neither
the owner nor a collaborator of the repository is refused with
`RulerNotCollaboratorError`. See
[user.md](user.md#answering-on-the-issue-automatic-readmission).

Each slot may carry run-time prompt material that is appended after its role's
charter, separated by a horizontal rule. `worker_prompt_append` applies to every
worker session and `triage_prompt_append` to every triage session. A review
seat's own `prompt_append` (on `reviewer` and on each of `reviewers[]`) applies
to every review that seat runs, so it follows the seat through a failover. The
charter itself is never replaced. Each block is bounded at 64 KiB, and an
oversized block is refused at bind time with `400` (`InvalidArgument`) naming
the field. The rules for composing these blocks are in
[Run-time prompt material](../software-factory/engineering.md#run-time-prompt-material).

### `forge:` fields

| Field | Required | What it is |
| --- | --- | --- |
| `type` | yes | The adapter: `gitea`, `github` or `gitlab`. Only an adapter this build carries is accepted; `GET /api/v1/sdlc/forges` lists them. |
| `base_url` | yes, except `github` (empty means `https://api.github.com`) | The forge's **API root**, version segment included (`/api/v1` for Gitea) — not the site origin. |
| `owner` / `repo` | yes | The repository on the forge. |
| `trigger_label` | yes | The label an OPEN issue must carry before the module adopts it as a Task. Compared exactly, case-sensitively. |
| `labels` | no | The module's label keys mapped to the forge labels that display them. Display output only. |
| `token_secret_ref` | yes | Names the tenant secret holding the forge API token. The value never enters this record. |
| `webhook_secret_ref` | when `discovery` is `webhook` | Names the tenant secret holding the webhook HMAC key. For Gitea and GitHub the key must be at least 14 bytes (112 bits, the NIST SP 800-131A HMAC floor that FIPS 140-only mode enforces); a shorter one is refused when the webhook is provisioned and every delivery under it fails verification. Without it no delivery verifies, so the project is discovered by the periodic passes alone; a `webhook` binding, which runs no triage or review sweep, is refused without it. |
| `ssh_host_key` | for an ssh checkout | The forge's own SSH **host public key**, pinned. See below. |

The binding also carries an `onboarding:` block, outside `forge:`, declaring
what provisioning writes to the forge and what conformance checks — see
[Onboarding a repository](architecture.md#onboarding-a-repository).

The token and webhook secrets are **references**. The values stay in the
tenant's secret store; the binding carries their names.

### `ssh_host_key` — the forge is pinned, never learned

A project whose `git.repo_url` is an `ssh://` (or `git@host:path`) remote is
cloned inside the worker container by a real OpenSSH client, and ssh will not
talk to a host it cannot recognise. The worker image ships **no**
`known_hosts` and the container's `$HOME` is fresh per attempt, so there is
nothing for ssh to recognise the forge from unless the operator says what the
forge is.

`ssh_host_key` is that statement. It holds **one OpenSSH public-key line** —
exactly what `ssh-keyscan` prints after the host field:

```
ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAA…
```

Get it, once, from the forge host itself:

```
ssh-keyscan -t ed25519 -p 2222 <forge-host> | awk '{print $2, $3}'
```

Paste the two fields (`<type> <base64>`, a trailing comment is allowed) into
the binding. Do **not** paste the whole `ssh-keyscan` line: the host pattern
in front of the key is derived from the project's repository URL, and a line
that still carries one is refused on bind with `forge.ssh_host_key`.

#### What the daemon does with it

Per attempt, before any container starts
(`pkg/orchestration/workspace_spec.go`):

1. The host pattern is derived from the project's repository URL — bare
   hostname on port 22, `[host]:port` otherwise; both the `ssh://` and the
   `git@host:path` spellings are recognised.
2. The pinned key is re-rendered from its parsed form and written as a
   single-entry `known_hosts` beside the workspace spec, mode `0400`, in the
   directory the container mounts **read-only** at
   `/run/quicbaas/workspace`.
3. The spawn carries

   ```
   GIT_SSH_COMMAND=ssh -o UserKnownHostsFile=/run/quicbaas/workspace/known_hosts -o StrictHostKeyChecking=yes
   ```

   so the worker's `git clone`, `git fetch` and `git push` verify the forge
   against that file and nothing else.

**`StrictHostKeyChecking=yes` is not a tunable and `accept-new` is never
used.** A worker holds a live socket to a KMS-backed signing agent for as long
as its attempt runs; trust-on-first-use would hand that socket to whatever
machine answered at the forge's address.

#### Refusals

| Situation | What happens |
| --- | --- |
| `ssh_host_key` is not one OpenSSH public-key line | Refused **on bind**, `forge.ssh_host_key`, so a typo surfaces while the operator is looking at it. |
| A whole `known_hosts` line, or several lines | Refused on bind; the message names the host pattern to drop. |
| Repository URL is `ssh://…` and no key is pinned | The attempt is refused **before the worker spawns**, with `orchestration.SSHHostKeyError` naming `forge.ssh_host_key`. No container is started. |
| Repository URL is `https://…` | No key is needed; the forge token authenticates the clone. A key pinned anyway is harmless and ignored. |
| The forge presents a key other than the pinned one | The clone fails inside the container with ssh's own `Host key verification failed`, and the attempt fails with the git output as evidence on the job. |

A **context repository on a different ssh host** is not covered: a binding
pins one forge, so only the project's own host gets an entry and a clone from
elsewhere fails host-key verification. Put context repositories on the forge
the project is bound to, or reach them over https.

#### The worker image's half

git has no built-in ssh transport and execs an `ssh` binary, so the worker
image (`deployments/agents/software-factory-worker/Dockerfile`) installs
`openssh-client`. No host key and no forge address is baked into the image.

### `modules.rewrite_prefix` — private Go modules resolve at the forge

A Go module is named by its import path (`github.com/<owner>/<repo>`); a
private one is fetched by git from wherever the code lives — here, the forge.
`go build` in a fresh container asks the public proxy for that path, is told
it does not exist, and the verification fails before one line of the change
compiles.

`modules.rewrite_prefix` names the import-path prefix whose modules the forge
hosts under the project's own owner, as an https URL with a trailing slash:

```json
"modules": {"rewrite_prefix": "https://github.com/example/"}
```

From it the runner puts four variables in the **worker's** container
environment, and nothing anywhere else:

| Variable | Value | Why |
| --- | --- | --- |
| `GOPRIVATE` | `github.com/example/*` | the proxy and the checksum database are bypassed for the owner's modules |
| `GIT_CONFIG_COUNT` | `1` | git reads the rewrite below without a config file being written |
| `GIT_CONFIG_KEY_0` | `url.ssh://git@forge.example.com:2022/example/.insteadOf` | the rewrite target: the project's own `git.repo_url` with the repository dropped — same scheme, user, host, port and owner |
| `GIT_CONFIG_VALUE_0` | `https://github.com/example/` | the prefix being rewritten |

Nothing secret travels in it: the rewrite is to the same ssh remote the project itself is cloned from, so the access key
already in the container's ssh-agent and the host key already pinned in its
`known_hosts` reach the sibling modules exactly as they reach the project.
`GOFLAGS`, `GONOSUMDB` and `GOINSECURE` are never set.

A prefix that is not `https://<host>/<owner>/` is refused at bind time. A
project whose `git.repo_url` carries no owner segment to derive the target
from is refused at spawn, before a worker is charged. An empty policy injects
nothing, so a project with no private modules gets the image's Go untouched.

### `telemetry` — agent sessions export OpenTelemetry

`telemetry.endpoint` names an OTLP collector; the project's worker, reviewer
and triage sessions then export their metrics and events to it. The agent
runtime does the exporting: Claude Code behind `CLAUDE_CODE_ENABLE_TELEMETRY`,
any OpenTelemetry SDK behind the standard `OTEL_*` variables. Nothing is
relayed through the daemon.

```json
"telemetry": {"endpoint": "https://otel.example.com:4318", "protocol": "http/protobuf"}
```

| Variable | Value |
| --- | --- |
| `CLAUDE_CODE_ENABLE_TELEMETRY` | `1` |
| `OTEL_METRICS_EXPORTER`, `OTEL_LOGS_EXPORTER` | `otlp` |
| `OTEL_EXPORTER_OTLP_PROTOCOL` | `protocol`: `grpc`, `http/protobuf` (the default) or `http/json` |
| `OTEL_EXPORTER_OTLP_ENDPOINT` | `endpoint` |
| `OTEL_RESOURCE_ATTRIBUTES` | `quicbaas.project_id`, `quicbaas.session_role` (`coding`, `review`, `triage`) and `quicbaas.tenant_id`, percent-encoded |
| `OTEL_LOG_USER_PROMPTS`, `OTEL_LOG_TOOL_DETAILS`, `OTEL_LOG_TOOL_CONTENT`, `OTEL_LOG_RAW_API_BODIES` | `0` |

Prompt text, tool input, tool output and API bodies stay out: the four
switches that would export them are stated as `0`, so a value the session
would inherit does not turn one on. The endpoint must be an https URL
with no credentials, query or fragment, because the spawn environment is
recorded with the session; a collector that needs authentication is reached
over the network (a private address, an mTLS sidecar). Preflight
sessions are never prompted and export nothing. An empty policy
sets nothing.

### `security_scan` — a weekly security scan issue

`security_scan.weekly` files one issue a week on the project's repository,
titled `Weekly security scan, YYYY-Www` for the ISO week (UTC):

```json
"security_scan": {"weekly": true, "labels": ["security"]}
```

The issue names the scanners to run (dependency vulnerabilities, static
analysis, committed secrets) and asks for each finding to be fixed or listed
with the reason it is not. The factory then handles it like any other issue.
`labels` are put on the issue and must already exist in the repository;
naming the forge's `trigger_label` hands the scan straight to a worker. A
binding with an empty or repeated label, or with labels but no `weekly`, is
refused. Off by default.

The pass runs on every node each `sdlc.security_scan_sweep_interval` (1h; more
than 24h is refused at start), over the projects of every tenant, the system
tenant included. One record per project, in the tenant's SDLC store and shared
by all nodes, decides whether a week is filed:

- **Claim.** A node claims the week in the record before it files. Only one
  node can hold the claim; the others do nothing.
- **Filed.** The node then writes the new issue's number into the record. The
  week counts as filed while the forge still has that issue, open or closed.
  If the issue was deleted, the scan is filed again. An issue that only has the
  same title does not count, because anybody may open one.
- **Takeover.** A node that stops between the claim and the number, or gets no
  answer from the forge, leaves its claim. After 10 minutes another pass takes
  over. The body of each scan issue ends with an HTML comment that names its
  claim. The pass looks for that comment in the issues updated since Monday
  00:00 UTC: it records the issue that has it, and files a new one only when
  none has.

When the forge cannot list its issues, or cannot say whether the recorded issue
exists, the pass files nothing, logs the failure and tries again next time.
Unbinding the project removes the record.

### `managed_settings` — what agent sessions may never do

`managed_settings.deny` lists Claude Code permission rules the project's
worker, reviewer and triage sessions are refused, whatever the repository or
the session's grant says:

```json
"managed_settings": {"deny": ["Read(./.env)", "Bash(curl *)", "WebFetch"]}
```

The engine renders them into a settings document,
`{"permissions":{"deny":[...]}}`, and hands it to the session as
`--settings`. Claude Code loads that above the checkout's own
`.claude/settings*.json` and the agent configuration directory's
`settings.json`, unions permission rules across them and lets a deny rule win
over an allow rule, so neither the repository under work nor anything the
agent edits can widen what the session may do. The list is deny only: it
narrows the grant the engine states per isolation and never widens it.

A rule is `Tool` or `Tool(specifier)`: a tool name (`Bash`, `Read`,
`WebFetch`, `mcp__server__tool`) and an optional non-empty specifier. A
project states at most 256 rules, each at most 1024 bytes and each once; a
binding with a malformed rule is refused. The rendered document is one
argument of the session's command, which Linux limits to 128 KiB, so a
binding whose rules render to more than 131071 bytes is refused on
`managed_settings.deny`. The size is that of the JSON, where `<`, `>` and `&`
take six bytes each and a quote or a backslash two. A binding stored with a
longer list is refused when a Claude Code session would start. Only the backends that run Claude
Code (`claude`, `claude-code`) are handed the document: another CLI does not
take `--settings` and would fail at exec, so a project relying on these
rules runs its seats on Claude Code. An empty policy adds nothing.

## Configuration

The module is configured under `sdlc:`. Everything generic about a job —
its attempt budget, lease, stage timeouts, idle thresholds, the poller's
cadence — is the engine's and lives under `orchestration:`.

```yaml
sdlc:
  enabled: true
  # Forge hosts a bound project's repository may live on (hostname or
  # host:port). Empty refuses every repository.
  repo_hosts: ["git.example.com"]   # the deployment's own forge host
  allow_local_repos: false          # file:// and bare paths; test rigs only
  # No verification list here: what the runner runs is the binding's own
  # `verification` list, admitted by orchestration.verification_commands
  # below. sdlc.verification_commands is a removed key and refuses startup.
  merge_attempts: 6                 # retries while the forge says not-ready; still not mergeable after = conflict
  issue_page_limit: 50              # issues per project sweep
  # Where the worker's container finds its checkouts: the project at
  # <checkout_root>/<project name> and each context repository beside it.
  # It is the path INSIDE the container — the daemon clones nothing — and it
  # is what the runner's clone commands name. Name it only if the worker image
  # lays its filesystem out differently.
  checkout_root: /workspace
  # Who, beyond each repository's owner and its binding's `rulers`, may rule
  # on a parked task by commenting on its issue. File-only. A tenant entry
  # replaces `default` for that tenant; unset `default` takes company-agent;
  # `default: []` names nobody. A malformed login refuses startup. Tenant IDs
  # are map keys, so viper lowercases them.
  rulers:
    default: [company-agent]
    tenants:
      example-tenant: [company-agent, release-lead]
  # The node's default triage Agent or pool, per tenant that defines it.
  # Empty falls back to each project's worker. See "Triage".
  triage_agent: {agent_id: triage-reader}
  # Backstop sweeps; each is ordinarily woken by a webhook or a queue event.
  triage_sweep_interval: 15m        # re-triage every bound project
  review_sweep_interval: 5m         # review green, unjudged pull requests
  unblock_sweep_interval: 10m       # readmit blocked tasks whose condition cleared
  security_scan_sweep_interval: 1h  # file the week's scan issue where a binding opts in; at most 24h
  worker_image:                     # the scheduled, gated refresh; see "The worker image"
    enabled: true
    repository: quicbaas-software-factory-worker
    registry: ""                    # empty = local mode; host[:port]/owner/name to push
    registry_username: ""           # these three together, or none
    registry_token_secret: ""       # a tenant secret name, never a file
    registry_token_tenant: ""
    npm_registry_url: https://registry.npmjs.org  # must be https; an http URL is refused
    refresh_interval: 24h
    pass_timeout: 1h
    smoke_backend: claude
    smoke_model: claude-opus-5-5
    smoke_host: ""
  first_responder:                  # pushes each new attention inbox item to operators
    enabled: false                  # env: QUICBAAS_SDLC_FIRST_RESPONDER_ENABLED
    interval: 1m                    # per-tenant sweep; at least 5s. env: ..._INTERVAL
    tenants:                        # file-only; one notifier per tenant
      - tenant_id: example-tenant   # each tenant needs Slack, Signal, or both
        slack_webhook_secret: notify/slack   # a tenant secret holding the https webhook URL
        signal_recipients:          # preferred: end-to-end encrypted, so it alone gets details.
                                    # Needs a quicbaasd built with -tags quicbaas_signal: any
                                    # other refuses to start the module while a tenant lists
                                    # recipients. Slack works in every build
          - aci: 00000000-0000-0000-0000-000000000000  # the recipient's Signal ACI: a UUID
                                    # with hyphens. Any other form, or a PNI, is refused
            subject: alice          # their QuicBaaS username or login email; sent only
                                    # while their stored roles grant sdlc:read in the tenant
                                    # and no attribute policy denies it to them. Each
                                    # recipient is retried alone until they have the item;
                                    # one the check refuses is asked again on each sweep
    signal:                         # the account Signal is sent from; needed with signal_recipients
      go_signal_url: https://signal.example.test   # https only
      state_path: /var/lib/quicbaas/first-responder-signal  # from `quicbaas signalbridge register`
      ca_file: ""                   # PEM trusted for go-signal; empty uses system roots
  inference:                        # the providers and model families; the factory names none
    providers:                      # at least one, or the module refuses to start
      - {id: ollama, local: true, reviewer_backend: opencode, display_name: Ollama}
    families:                       # see "Providers and families"
      - {name: anthropic, backends: [claude, claude-code], prefixes: ["anthropic/", "claude-"], refuses_review: true}
      - {name: openai, backends: [codex], prefixes: ["openai/", "gpt-"]}
      - {name: qwen, backends: [qwen], prefixes: ["qwen/", "qwen", "review-"]}
  surfacing:                        # the Blocked hook's post to the issue
    retry_attempts: 5
    retry_interval: 2m
    post_timeout: 30s
  label_reconcile:                  # the repair sweep; see "Reconciliation"
    interval: 5m                    # how often the forge is re-read
    forge_interval: 200ms           # minimum spacing between its forge calls
                                    # env: QUICBAAS_SDLC_LABEL_RECONCILE_INTERVAL
                                    #      QUICBAAS_SDLC_LABEL_RECONCILE_FORGE_INTERVAL
                                    # the module's own scalars are bound too, incl.
                                    # QUICBAAS_SDLC_ENABLED — an env-only
                                    # deployment must be able to switch it on.
                                    # repo_hosts is
                                    # file-only: viper will not decode an env
                                    # list into []string through Unmarshal.
  webhook:
    max_body: 1048576               # bytes; the signature check buffers the body
    # THIS NODE's externally reachable ORIGIN: scheme, host, optional path.
    # OPTIONAL and deliberately not defaulted. Without it the node is
    # poll-only: it takes no webhook deliveries, and onboarding refuses a
    # binding that names a webhook_secret_ref. When set,
    # onboarding provisions forge webhooks pointing at
    # <public_url>/api/v1/sdlc/webhook/<projectID>; a guessed origin would
    # provision every managed repository to deliver into the void and report
    # each one provisioned.
    #
    # A QUERY, A FRAGMENT AND USERINFO ARE REFUSED AT LOAD. The route above is
    # APPENDED to this value, so "https://factory.example.com?x=1" yields a
    # delivery URL whose path is "/" with the route buried in a query string —
    # and nothing notices: the hook is provisioned, read back, compared to the
    # same malformed string, and reported conformant while every delivery
    # misses the endpoint. A PATH is allowed, for a node behind a reverse
    # proxy: "https://factory.example.com/quicbaas" appends correctly.
    # env: QUICBAAS_SDLC_WEBHOOK_PUBLIC_URL
    public_url: https://factory.example.com
  forge:                            # every forge call; see "Forge transport"
    read_timeout: 30s               # one attempt at a read
    write_timeout: 1m               # a light write: label, comment, status
    heavy_write_timeout: 5m         # merging or opening a pull request
    read_attempts: 3                # attempts at an unanswered read or a
                                    # write proven safe to repeat
    retry_backoff: 1s               # first wait between attempts; doubles
                                    # env: QUICBAAS_SDLC_FORGE_* (e.g.
                                    #      QUICBAAS_SDLC_FORGE_HEAVY_WRITE_TIMEOUT)
    # token_commands:               # per forge type (github, gitea); optional
    #   github:
    #     argv: ["/usr/local/bin/token-helper", "--app", "factory"]
    #     refresh_before: 5m        # run again this long before expires_at
    #     timeout: 30s              # one run
    #     allowed_base_urls: ["https://api.github.com"]   # required
    #     grants:                   # required: at least one
    #       - tenant: acme
    #         base_url: https://api.github.com   # required; one of allowed_base_urls
    #         repositories: ["acme/web", "acme-tools/*"]  # owner/repo or owner/*
    #
    # A token command is node configuration only: no tenant, project or binding
    # can name one, and a binding of a listed forge type never reads its
    # token_secret_ref. The command runs only for a binding whose base URL is one
    # of allowed_base_urls; any other is refused before the command runs, so a
    # binding cannot send the node's credential to a host it chose. The token
    # is the node's own forge account and sdlc:bind is a tenant permission, so
    # the command also runs only for a binding whose tenant, base URL and
    # owner/repo a grant names (owner/repo matched case-insensitively, base
    # URLs compared normalized; "*/*" is not a grant). A grant's base_url is
    # required and must be one of allowed_base_urls, so acme/web granted on
    # api.github.com does not grant acme/web on a GHES instance. Any
    # other binding is refused with an invalid-input error, and onboarding
    # reports it as a finding. The grant is checked again on every forge
    # request, and a worker re-resolves the token before it pushes, so a token
    # that expires during a long session is replaced, not reused. A reviewer
    # with its own token_secret_ref keeps that identity. The command runs without a shell, with the daemon's
    # environment plus QUICBAAS_FORGE_TYPE, QUICBAAS_FORGE_BASE_URL and
    # QUICBAAS_FORGE_REPOSITORY ("owner/repo"), and must print a token limited
    # to that one repository (a GitHub App installation token minted for that
    # repository, for example), as one JSON object on stdout: {"token": "...",
    # "expires_at": "<RFC 3339>"}. The token is cached per forge base URL and
    # repository, and the command runs
    # again, once for all concurrent callers, at expires_at - refresh_before;
    # the token never reaches a log, an error or the command's argv.

orchestration:
  sweep_interval: 30s               # task-source poller cadence
  reap_lease_ttl: 90s               # dead-job detection
  # The ExecutionGuard allowlist: the operator decides, on the DAEMON, which
  # commands a criterion may run. An admitted sdlc verification command then
  # runs INSIDE the worker's container, in its checkout — never on the daemon
  # — so it needs the worker image's toolchain, not the daemon host's.
  verification_commands: ["make build", "make test", "make lint", "make security"]
  stage_timeouts: {prepare: 10m, reviewable: 10m, complete: 10m, cleanup: 2m, blocked: 1m}
  idle_thresholds: {reviewing: 24h}
  # Where the daemon binds each attempt's KMS-backed signing-agent socket.
  # Empty derives $XDG_RUNTIME_DIR/quicbaas/<instance>, or <storage.data_dir>/s
  # when there is no runtime directory. <instance> is per-DAEMON, so two
  # daemons of one user do not share a root. See "The signing socket's root".
  sockets_root: /run/user/1000/quicbaas/3f0a1c9d24b7
```

The `start`, `node` and `cluster` commands of `quicbaasd` take a flag for
each of the section's scalar keys. A key resolves flag > env > file >
defaults, and an unset flag never masks the file or the environment.

| Flag | Key | Environment |
|------|-----|-------------|
| `--sdlc-enabled` | `sdlc.enabled` | `QUICBAAS_SDLC_ENABLED` |
| `--sdlc-issue-page-limit` | `sdlc.issue_page_limit` | `QUICBAAS_SDLC_ISSUE_PAGE_LIMIT` |
| `--sdlc-checkout-root` | `sdlc.checkout_root` | `QUICBAAS_SDLC_CHECKOUT_ROOT` |
| `--sdlc-merge-attempts` | `sdlc.merge_attempts` | `QUICBAAS_SDLC_MERGE_ATTEMPTS` |
| `--sdlc-webhook-max-body` | `sdlc.webhook.max_body` | `QUICBAAS_SDLC_WEBHOOK_MAX_BODY` |
| `--sdlc-webhook-public-url` | `sdlc.webhook.public_url` | `QUICBAAS_SDLC_WEBHOOK_PUBLIC_URL` |

The list and map keys (`repo_hosts`, `rulers`, `triage_agent`,
`worker_image`, `surfacing`, `label_reconcile`, `forge`) have no flag: they
are file-only or env-only, as the comments in the YAML above say.

### The signing socket's root

The worker's commit is signed inside its container against an ephemeral
agent the daemon holds; what is mounted in is a unix socket, and the key
never leaves the KMS. **That socket is bound under
`orchestration.sockets_root`, not under the project's workspace.**

A unix socket address is a fixed-size kernel field — `sun_path` is 108
bytes, so 107 is the longest path that can be bound — and a managed
workspace is `<projects_root>/<tenant_id>/<project_id>/workspace`, whose tenant and project
alone spend most of that budget.

| | |
|---|---|
| key | `orchestration.sockets_root` (absolute path; refused otherwise) |
| default | `$XDG_RUNTIME_DIR/quicbaas/<instance>`, else `<storage.data_dir>/s` |
| `<instance>` | 12 hexadecimal characters, the leading bytes of the SHA-256 of the **absolute** `storage.data_dir` |
| longest usable root | 83 bytes — the root, plus a 12-character session directory, plus `/agent.sock` |
| created | at startup, mode `0700`, by the daemon |
| per attempt | `<sockets_root>/<12 hex characters>/agent.sock`, created `0700` by the agent and removed when the attempt ends |

The root's rules — the budget, the refusals and the startup sweep — are
`orchestration.EnsureSigningSocketRoot`, shared with a fleet node's relay root
(`quicbaas fleet serve --sockets-root`); the daemon adds only
its signing-root marker (`sdlc.EnsureSigningSocketRoot`).

Three properties are load-bearing:

- **It is checked at startup, not at the first delivery.** The arithmetic is
  fixed, so a root past the budget can never work. The daemon refuses to
  start with a `SigningSocketRootError` naming the root, the longest path it
  yields and the limit — instead of starting, looking configured, and
  failing every job at `initializing` with a listen error that names nothing.
  A root that cannot hold a socket safely — world-writable (which is what
  the OS temporary directory is), a symlink, not a directory — is refused
  the same way, with a `SigningSocketRootUnusableError`.
- **The mount policy admits it by construction.** There is no allowlist
  entry to remember: `orchestration.sandbox.allowed_mount_roots` is for the
  operator's own directories. The grant is the narrowest one that works —
  the socket file itself, one directory below the root, read-only, and
  actually a socket on disk. The root, the session directory, and anything
  beside or below the socket stay denied.
- **It is swept at startup.** An attempt that ends releases its agent, but a
  daemon *killed* between the agent's bind and its release cannot, and the
  root outlives the daemon — so without a sweep every hard kill costs the
  node one dead socket for ever. Preparing the root removes the session
  directories left behind and the daemon logs the count at INFO
  (`sdlc: sockets root <root> swept: <n> orphaned signing agent session(s)
  removed`). A sweep that cannot be completed — the root refusing to be
  enumerated, or an orphan refusing to be removed — is a
  `SigningSocketSweepError` and a startup failure, for the same reason an
  unusable root is.

  What is swept is only what the daemon mints: a directory named exactly 12
  hexadecimal characters, holding nothing but `agent.sock`, and that socket
  answering nobody. **Liveness is decided by the socket, not by the clock** —
  an agent's listener dies with the process that held it, so a socket that
  refuses a connection belongs to no running attempt. That also protects two
  daemons an operator points at one explicit `sockets_root`. Anything else under the root — a foreign name, a
  file, a symlink, a directory with other contents in it, a directory the
  daemon may not read — is left exactly where it is, and a root the refusals
  above reject is never swept at all.

#### The derived root is per-daemon, not per-user

`$XDG_RUNTIME_DIR` is a **per-user** directory. A root derived from it alone
would be shared by every `quicbaasd` the user runs, so the derived root
carries a per-daemon segment:

```
$XDG_RUNTIME_DIR/quicbaas/<instance>/<12 hex characters>/agent.sock
         per-user       per-daemon        per-attempt
```

- **`<instance>` is derived from the absolute `storage.data_dir`** — the one
  setting two instances on one host cannot share. There is no node identity
  to borrow: `raft.node_id` defaults to `1` for every standalone daemon, and
  the node name the orchestrator uses is deliberately stable across restarts
  and shared by every daemon on a host. It is the leading 12 hexadecimal
  characters of a SHA-256 digest, truncated so the segment stays fixed-width
  and inside the socket budget; it names a directory in the user's own
  private runtime directory and authorises nothing.
- **The path is resolved first**, so two daemons started from different
  working directories with the same relative `data_dir` are still different
  daemons. A working directory that cannot be read is a startup failure
  (`config.SocketsRootIdentityError`), not a shared root.
- **A daemon with no `storage.data_dir` derives no root at all.** It has
  nothing to be identified by, and the runner refuses the empty root by name
  rather than letting it share the user's.
- **The data-directory derivation takes no segment.** `<storage.data_dir>/s`
  is already inside the directory that distinguishes the daemons, and a
  segment there would spend socket budget for nothing.
- **An explicit `orchestration.sockets_root` is used exactly as written.** It
  names one deployment already; appending a segment would silently move the
  directory the operator provisioned.

### Removed keys

The following keys are refused **by name** at load (`config.RefuseRemovedKeys`
over the `config.RemovedKeys` map, failing with `RemovedKeyError`, which wraps
`ErrRemovedKey`), from the file and from the environment. Rename them by hand.
The same map also refuses the removed
`orchestration.lead_agent.*` tuple keys, documented with the engine.

| removed | where it went |
|---|---|
| `sdlc.triage_backend`, `sdlc.triage_model` | `sdlc.triage_agent.agent_id` or `.pool_id` — a tenant Agent or pool, which carries the backend and the model |
| `sdlc.verification_commands` | the binding's `verification` list, admitted by `orchestration.verification_commands` |
| `sdlc.worker_image.registry_token_file` | `sdlc.worker_image.registry_token_secret` and `registry_token_tenant`: the push token is a tenant secret, never a plaintext file |
| `sdlc.attempt_budget` | the engine's per-task budget (`Task.AttemptBudget`, default `orchestration.DefaultAttemptBudget`) |
| `sdlc.reap_lease_ttl` | `orchestration.reap_lease_ttl` |
| `sdlc.stage_timeouts` | `orchestration.stage_timeouts` |
| `sdlc.idle_thresholds` | `orchestration.idle_thresholds` |
| `sdlc.dispatch_cap` | the project's `quotas.max_concurrency` (live job leases per project) |
| `sdlc.run_timeout` | `orchestration.idle_thresholds` |
| `sdlc.sweep_interval` | `orchestration.sweep_interval` |
| `sdlc.mirror_lease_ttl` | nothing; adoption is the task store's guarded source index |
| `sdlc.queue_capacity`, `sdlc.delivery_memory` | nothing; a verified webhook nudges the poller, re-polling is idempotent |
| `sdlc.max_webhook_body` | `sdlc.webhook.max_body` |
| `sdlc.stage_event_flush_timeout` | nothing; job events are the engine's own stream |
| `sdlc.agent_config_dir` | `orchestration.agent_config_dir` — the ONE knob; the engine puts it on every session it spawns (`JobLifecyclePolicy.AgentConfigDir`) |
| `sdlc.worktree_root`, `sdlc.companions` | nothing; the daemon does no clone, copy or worktree. The worker's container clones the project and the project's `context_repos` itself — see [Autonomous projects](../orchestration/autonomy-and-dispatch.md#autonomous-projects--the-switch-the-dispatcher-and-the-workers-workspace) |

The binding's retired `merge_train` setting is not refused: a stored binding or
a client that still carries it is read without error, and the field is dropped
on the next write.

### The worker image

The worker's [Agent](../software-factory/engineering.md#agents) names the container image the job's one worker
session runs in. Naming one requires the sandbox for that project's workers.

This repository builds one, and the daemon keeps it current by itself — see
[the worker image refresh](../agent-fleet/engineering.md#the-worker-image-refresh):

```
make build-worker-image      # quicbaas-software-factory-worker:<VERSION>-cc<claude-code>-cx<codex>
make test-worker-image       # builds it, then runs the refresh gate's probes against it
make push-worker-image WORKER_IMAGE_REGISTRY=<host>/<owner>/software-factory-worker
```

```yaml
# the Agent the binding's worker names
id: claude-coder
roles: [coding]
backend: claude
model: claude-opus-5-5
image: quicbaas-software-factory-worker:<VERSION>-cc<claude-code>-cx<codex>
```

An Agent always has a model. The claude Agents the boot migration seeds get
`claude-opus-5-5` (`orchestration.DefaultClaudeModel`, the coding tier). The
worker image's Claude Code must be new enough to know the model. The agent CLI
versions are pinned in
`deployments/agents/software-factory-worker/versions.lock`.

The image (`deployments/agents/software-factory-worker/Dockerfile`, on Debian)
carries the agent CLIs (Claude Code, Codex, Gemini CLI and opencode), **git**,
**ssh-keygen** — git's `gpg.format=ssh` signing invokes it, so a commit cannot
be signed without it — **make**, a C toolchain, the **Go toolchain**, Node.js,
and language servers, and no secret of any kind. The forge
token arrives as a read-only file under `/run/quicbaas/workspace`; the signing
key never arrives, only a socket to an agent that holds it.

**It carries the verification toolchain too**, because the binding's
verification commands run inside this container: **golangci-lint**, **gosec**
and **govulncheck**, which is what a Go project's `make lint`, `make check`
(fmt vet lint gosec vuln) and `make security` are made of. Without them
`make lint` exits non-zero on a clean tree, so every review round fails.

The tool pins live in `pkg/version/toolchain.mk` — the repository's **only**
copy, which the Makefile includes and the daemon embeds, so its worker image
refresh builds with the same toolchain. The devcontainer images and
`sdk/go/Makefile` read the same file. The integration-test image
(`test/integration/Dockerfile`) does not: it pins its own Go version. A worker
linting with a version CI does not use produces a review verdict the merge then
contradicts.
`make test-worker-image` checks, among other things, that the toolchain
resolves on the login `PATH`, that a signed commit works and that a real lint
runs.

### CI stages in the devcontainer image

CI runs its stages in the project's own devcontainer image, built from
`build/docker/devcontainer/Dockerfile` at the commit under test. The `toolchain`
stage carries Go (`golang:<GO_VERSION>-trixie` by digest) and every pinned
tool: golangci-lint, gosec, govulncheck, actionlint, shellcheck and trivy. Each
pin, including the base image digest and the trivy and shellcheck SHA-256s,
comes from `pkg/version/toolchain.mk`, the same file the Makefile includes.

The `integration` stage is the integration stack's node image: `base` plus the
`quicbaasd` and `quicbaas` binaries, `test/integration/node-entrypoint.sh` and
the node config, with no source and no dev tools. The build-only
`integration-build` stage compiles the binaries from the source at the commit,
with the tags and flags `test/integration/Dockerfile.node` uses (`COVER=1` gives
a coverage-instrumented daemon). Its devcontainer compose service
(`build/docker/devcontainer/compose.yaml`) is hardened: a read-only filesystem
with a `/tmp` tmpfs, `network_mode: none`, every capability dropped,
`no-new-privileges`, and `memlock` and `core` ulimits.

The Makefile drives both images:

```
make docker-build                       # build the toolchain and integration images
make docker-run CMD='make build'        # build
make docker-run CMD='make test'         # unit tests
make docker-run CMD='make security'     # gosec, govulncheck, go mod verify, trivy fs
make docker-run CMD='make deps-check'   # latest-version check
make toolchain-image                    # print the toolchain image tag
```

`make vuln` fails on a reachable advisory unless `scripts/vuln-allowlist.txt`
lists its ID with a reason, and prints each allowed advisory with that reason.
An entry is only for an advisory with no fixed release, and an entry that
matches no reachable finding fails as stale, so it is removed once the fix
ships.

`make toolchain-image` prints a tag hashed from the Dockerfile, the pin file,
both modules' `go.mod`/`go.sum` and the JavaScript SDKs' npm package files. The integration image, which holds the source,
is tagged `integration-<commit>`, plus `-dirty-<hash>` of the uncommitted
changes when the tree is not clean, so any source change gives a new tag.
`make docker-run` builds the toolchain image
when that tag is missing, then runs `CMD` in the compose `toolchain` service as
the calling uid, with the source mounted at `/src`. The product image's own
targets are `make image-build`, `image-build-dev`, `image-build-fips`,
`image-run`, `image-run-fips`, `image-stop` and `image-push`.

The build mounts the empty `gomodauth` secret (see
[testing: private modules](../testing/engineering.md#private-modules-in-the-docker-test-builds)) and uses
`DEVCACHE_GOPROXY` when the caller sets it. Both images
run with `GOPROXY=off`.

`make integration-test` runs the integration stack
(`test/integration/docker-compose.integration.yml`) on the `integration` image.
It first builds the image with `make docker-build-integration-image`, then exports
the tag as `QUICBAAS_INTEGRATION_IMAGE` for compose. `make integration-bench`
and `make cluster-down-integration` export the tag too. What runs where:

- The node services (`test-node1` to `test-node5` and `test-selfreg`) run the
  `integration` image. Each node is read-only with a `/tmp` tmpfs, has every
  capability dropped, runs with `no-new-privileges`, and has the devcontainer's
  `memlock` and `core` ulimits. The nodes stay on the compose bridge network,
  because they talk to each other, and their data, log, socket and cert paths
  are writable named volumes. `test-node1` to `test-node5` add back
  `NET_ADMIN` and `NET_RAW` for multicast discovery. The nodes run as root: the per-run node keys are root-owned with
  mode 0600, and a process with no capabilities can read only the files it owns.
- The test driver (`integration-test`) and `certs-init` still build
  `test/integration/Dockerfile` and are not hardened. The driver passes the
  node image tag on to the compose calls it makes through the Docker socket.
- The other compose files (`cluster`, `seal`, `kms-*`, `test`) still build
  `test/integration/Dockerfile.node`.

`make integration-test-forge-gitea` and `make integration-test-forge-github`
run the live forge suites against a scratch repository, outside the
`integration-test` aggregate. The GitHub suite needs `GITHUB_ITEST_TOKEN`,
`GITHUB_ITEST_OWNER`, `GITHUB_ITEST_REPO` and `GITHUB_ITEST_REVIEWER_TOKEN` (a
second account, since GitHub refuses self-approval), plus an optional
`GITHUB_ITEST_BASE_URL`. Each suite fails, naming every unset variable, rather
than skipping.

`make deps-check` fails when a direct requirement of `go.mod` or
`sdk/go/go.mod` is behind its latest release and has no comment on its
`require` or `replace` line giving the reason; a release younger than 7 days is only reported. It is
the one stage that needs a module proxy at run time: it sets
`DEPS_CHECK_GOPROXY` (the fleet cache if `DEVCACHE_GOPROXY` is set, then the
public proxy).

**No new `//nolint`.** Fix the cause the linter reports instead of suppressing
it. `nolintlint` (`.golangci.yml`) requires every directive to name its linter,
give a `// reason`, and still suppress something, and `make check-nolint` (part
of `make lint`) fails on any directive not listed as `path:linter` in
`scripts/nolint-allowlist.txt`, or on an entry whose directive is gone. An
exception is added to the allowlist only with the reviewer's agreement in the
PR.

**Trivy is deliberately absent.** It is the fourth member of `make security`,
but it downloads a vulnerability database on every run: in a worker sandbox
whose network policy is the operator's to decide, it would fail for the
environment rather than for the diff. A binding whose verification needs it must
name an image that carries it.

**It is built for the uid that will run it.** The spawn runs a sandboxed
session as the daemon's own uid:gid. ssh-keygen calls `getpwuid` at start and exits without an entry, so an
image built for someone else's uid cannot sign anything. `make
build-worker-image` passes the building user's ids; building for a daemon that
runs as another user means overriding them:

```
make build-worker-image WORKER_IMAGE_UID=997 WORKER_IMAGE_GID=997
```

The image has **no meaningful entrypoint**, and does not need one: the spawn
clears it and runs the agent binary as the container's command, and the clone
is driven by the runner through the runtime's exec seam
(`pkg/sdlc/checkout.go`) rather than by anything in the image.

### The project side

The repository URL, default branch, commit author, commit signing key,
autonomy, the concurrency bound and the repositories the worker clones beside
the project (`context_repos`) are `Project` fields, set with
`quicbaas project create` / `update` (`--git-repo`, `--git-branch`,
`--git-signing` + `--git-signing-key`, `--autonomous`,
`--context-repo`, `--clear-context-repos`, `--max-concurrency`). Bind refuses a project without a signing policy or with a repository
outside `repo_hosts`. The repository half of that check is not only a bind-time
one: the forge access seam (`workspace.go`) repeats it every time a runner
opens a workspace, because the project record stays editable after the bind
and the allowlist can change under it. A refusal there is
`WorkspaceRepoRefusedError` — `ErrWorkspaceUnfit`, so the task is parked for
an operator with no attempt charged, naming the refused repository. It **turns the project autonomous** (`autonomous:
true`), and it neither reads nor sets `default_workflow` — that field belongs
to the lead-driven `workflow` runner, and an `sdlc` job has no workflow.

The daemon puts the `context_repos` list in the workspace spec it hands the container, and the runner clones
each entry beside the project checkout, inside that container. The spec's
shape and the checkout's obligations are in
[Autonomous projects](../orchestration/autonomy-and-dispatch.md#autonomous-projects--the-switch-the-dispatcher-and-the-workers-workspace).

## Review

A review Agent named by the project's binding reads a pull request, posts one
verdict bound to the head commit it judged, and writes a commit status that
branch protection can require. The merge gate that reads the verdict is
`pkg/sdlc/gate.go`.

### The shape

```
forge webhook or review sweep  →  ReviewDispatcher  →  StartJob{Runner: "review"}
                                                              │
                                                        ReviewRunner
    initializing ──► executing ──► completing ──► cleanup
    read the forge   one turn,     submit the     release the
    decide whether   one verdict   verdict, write reviewer
    a review is                    the status,
    needed, spawn                  record the gate
```

A delivery only says which project and which pull request or commit something
happened to. The head, whether the pull request is open or a draft, and whether
a verdict already stands are read from the forge inside the job, when it runs.

### When a review starts — after CI is green, never before

`ReviewDispatcher.TriggerReview` (`pkg/sdlc/review_dispatch.go`) starts no
review for a project that binds no reviewer, and none while the head's pipeline
is unfinished or red:

| Delivery | State of the checks | Review |
|---|---|---|
| pull request opened | nothing has run yet | no |
| `status`, `check_run`, `workflow_job` | a check still runs | no |
| the same | a check finished red | no |
| the same | every check finished green | one |

- **It is event-driven, not a wait.** No session, lease or job is held while CI
  runs. Each delivery asks again.
- **A pipeline event names a commit, not a pull request.** The dispatcher finds
  the pull request through `ForgeBackend.ListOpenPullRequests`. A commit that
  heads no open pull request starts nothing.
- **Green is defined once.** `ChecksGreenForReview` (`pkg/sdlc/gate.go`) is the
  merge gate's own check rule, so a review never starts on a head the gate
  would refuse for its checks.
- **A project that does not set `require_green_checks`** is reviewed on the
  pull request events, and a pipeline delivery starts nothing for it. A project
  that requires green checks but publishes none is never reviewed.
- **Duplicate deliveries give one verdict.** The job holds the pull request's
  lease, and its first step re-asserts a standing verdict instead of deriving a
  new one.

#### A reviewer with no usable account is held, not started

Before it starts a job, the dispatcher asks whether the selected seat's Agent
can draw a usable pooled account (`AgentService.AgentAccountAvailability`). For
a pool, one usable Agent is enough. When every account is errored, revoked or
over budget, no job is created.

An account that returns by itself is still usable: one at its session cap, or
on a limit hold. An Agent that draws on no pool, such as a local model, is
always usable.

The held pull request says why on its head: a `pending` status under the seat's
review context, written only when the reason changes and never over a verdict
the head already carries. The attention inbox says what to fix. The sweep asks
again on every pass, so review resumes by itself. An availability that cannot
be read is an error, never read as usable.

### The floor — a green pull request is reviewed with no delivery at all

`ReviewSweeper` (`pkg/sdlc/review_sweep.go`) finds the pull requests no
delivery announced. For each bound project it lists the open pull requests and
reads each head's commit statuses once:

| The head carries | The pass |
|---|---|
| a status under the reviewer's context, in any state | passes over it: a review was given, declined, held or is running |
| no such status, and every other check finished green | asks `ReviewTrigger.TriggerReview` for it |
| no such status, and a check pending or red | passes over it; the next pass asks again |

It is a second trigger, not a second review logic. A delivery and a pass that
race take the same lease (`ReviewLeaseSubject`), so one job runs. The sweep
runs once at boot, then every `sdlc.review_sweep_interval`.

### Discovery modes — `poll`, `webhook`, `both`

A binding's `discovery` selects which paths a project runs. Empty takes `both`.

| Mode | A verified delivery | The triage and review sweeps | The operator provides |
|---|---|---|---|
| `both` (default) | nudges the issue poller, wakes triage, readmits on a ruling, dispatches a review | run, and catch what a delivery missed | the forge API token; a webhook secret if deliveries are wanted |
| `poll` | nothing: answered `202` with `"ignored":"poll"`, so the forge does not retry | run | the forge API token |
| `webhook` | as for `both` | skip this project | the forge API token; `forge.webhook_secret_ref`; a node the forge can reach; the right to create the hook |

Use `poll` when the forge cannot reach the node. Use `webhook` only on a
delivery path you observe: a delivery can be lost, and nothing then finds the
finished change. A `webhook` binding without a webhook secret, and an unknown
mode, are refused at bind time.

An unsigned or misrouted delivery to a `poll` project is refused as in any
other mode. The mode does not govern the engine's issue poller: it sweeps every
bound project, `webhook` projects included.

### What the reviewer is told — CI already passed, review only

The reviewer charter is `pkg/sdlc/promptdefaults/sdlc/reviewer_charter.md`. It
says that CI has already run against this exact commit and passed, and that the
reviewer reads the diff: it does not run the build, the tests, the linters or
the scanners, and does not install a toolchain. Both statements are declared
markers (`ReviewerCIGreenMarker`, `ReviewerNoRerunMarker`), so an edited charter
that drops either is refused at registration. The first is true only for a
project that sets `require_green_checks`.

### Who reviews — project configuration, never a label

A review seat is a `ReviewerConfig` (`pkg/sdlc/review_config.go`). `reviewer`
is the project's default seat and `reviewers` its alternates.

| Field | What it is |
|---|---|
| `name` | The profile's name; empty on the default reads as `default` |
| `agent_id` | The review Agent. It must declare the review role; it supplies the backend, model, image and reasoning effort. An Agent, not a pool. Empty on the default means the project is not self-reviewed |
| `login` | The forge account the reviewer's token authenticates as |
| `token_secret_ref` | The reviewer's own forge token, not the worker's |
| `status_context` | Empty takes the role's default, [below](#reviewer-profiles--a-default-alternates-and-whose-verdict-counts) |
| `counts_toward_merge` | Unset: `true` on the default, `false` on an alternate |
| `endpoint` | The model server's root URL; required for an Agent on a local provider and refused for any other |
| `host_affinity` | The node the review must run on; strict |
| `prompt_append` | Prompt material after the reviewer's charter |

- **Only the binding and the operator's override select a reviewer.** A label
  is a display field anyone with access can change, so `ForgeEvent` carries no
  label field.
- **A project reviewed by people binds no reviewer.** A partly configured seat
  is refused at bind time: an Agent with no login posts verdicts nobody can
  attribute, and one with no token of its own posts them as the author.
- **The reviewer is a different principal from the worker.** A verdict posted
  with the author's token would be a change approving itself.
- **The reviewer signs nothing.** Its checkout gets the project's access key
  through a signing agent (`SigningScopeCheckout`), no commit signing key, and
  the agent is stopped before the reviewer is prompted. An https-only project
  gets no agent.
- **Seat order is the failover chain.** When a seat's Agent has no usable
  account, the review moves to the next seat that counts toward merge exactly
  when the current one does (`NextReviewerSeat`).

### Reviewer profiles — a default, alternates, and whose verdict counts

The default reviews every pull request. An alternate reviews one when an
operator chose it for that pull request, or by failover.

**Only a profile that counts toward merge can land a change or hold one back.**
An advisory profile's verdict is posted to the forge and shown in the delivery;
the gate ignores its verdict and its status.

| Profile | Status context | The gate |
|---|---|---|
| default, counting (the usual case) | `quicbaas/review` | counts its approval and its refusal |
| alternate, `counts_toward_merge: true` | `quicbaas/review` (must not set another) | counts its approval and its refusal |
| alternate, unset or `false` | `quicbaas/review/<name>` or its own | ignores its verdict and its status |
| default, `counts_toward_merge: false` | `quicbaas/review/<name>` or its own | ignores it; the required context stays `quicbaas/review` |

Branch protection therefore requires one name, however many reviewers there
are.

**Every profile is its own forge identity.** Bind refuses two profiles that
share a name, a login, a token secret or an advisory status context
(`DuplicateReviewerIdentityError`), and resolves every profile's token secret.
Logins compare case-insensitively.

**The independence rule applies to counting profiles.** With
`review.require_independent_reviewer`, a counting reviewer of the worker's own
model family is refused before a model is spent. A profile's family comes from
its Agent's backend and model; a `review.reviewers` entry that maps its login to
another family is refused at bind time. Such entries attribute the logins no
profile uses, such as a person or an external bot. An advisory profile is
exempt. A family with `refuses_review` never reviews.

**Providers and families are the node's configuration**, `sdlc.inference`.
Start-up checks it before anything else and installs it only as the module goes
live, so a start that fails later leaves a running factory's policy as it was. A
node that enables the module with no provider refuses to start it
(`sdlc.ErrNoInferenceProvider`); the module is the one place that makes this
refusal. The shipped default is in the [configuration](#configuration). A family
is decided by the backend first, then by the model reference's prefix, then by
its bare name's. A list set in the configuration file replaces the default list
whole: an entry inherits nothing from the shipped one at its index, and
`providers: []` is no provider.

A local provider's `reviewer_backend` must be one that routes a turn by its
model's provider (`opencode`); any other is refused at start-up. The spawns of
the local providers draw no pooled account.

**A seat's endpoint is honored or the spawn is refused.** Two seats are refused
with `sdlc.SeatEndpointMismatchError` (an `ErrReview`): one that pins an endpoint
whose Agent no longer reviews on a local provider, and one with no endpoint whose
Agent now does. Bind the seat again to clear it.

#### A reviewer on a local model — opencode on ollama

A seat whose Agent runs `backend: opencode` on an `ollama/` model reviews on
your own model server. The Agent supplies the runtime, model and image; the
seat carries the endpoint and the node:

```yaml
reviewers:
  - name: qwen
    agent_id: qwen-opencode-reviewer        # model: ollama/review-q8:latest
    endpoint: http://gpu-1.example.com:11434  # as the reviewer's CONTAINER reaches it
    host_affinity: gpu-1
    login: qwen-reviewer
    token_secret_ref: sdlc/reviewer/example-app/qwen-token
```

- **`endpoint` must be an http(s) root.** The runner gives opencode an inline
  configuration (`OPENCODE_CONFIG_CONTENT`) whose only provider is that
  endpoint, with every built-in agent pinned to the Agent's model and the `task`
  tool denied, so no other model can answer under the review model's name.
- **No account can undo that.** An account whose environment names a variable
  the spawn already sets is refused (`AccountEnvConflictError`).
- **No account is needed** (`orchestration.SpawnNeedsNoAccount`).
- **`host_affinity` is strict.** When the named node is offline the spawn is
  refused (`NoMatchingFleetNodeError`).
- **Each reviewer has its own checkout**, keyed by the pull request, the head,
  the profile and its login.

#### The per-pull-request override

The override is a record keyed by tenant, project and pull request that names
one profile. It is written only through the operator verbs below, under the
same `sdlc:bind` permission as the binding, and never read from a label, a
comment, a title or a webhook.

| Transport | Read | Set | Clear |
|---|---|---|---|
| REST, QUIC | `GET …/pulls/{n}/reviewer` | `PUT …/pulls/{n}/reviewer` `{"profile":"qwen"}` | `DELETE …/pulls/{n}/reviewer` |
| gRPC, Unix | `GetReviewerSelection` | `SetReviewerOverride` | `ClearReviewerOverride` |
| MCP | `quicbaas_sdlc_v1_SDLCService_GetReviewerSelection` | `quicbaas_sdlc_v1_SDLCService_SetReviewerOverride` | `quicbaas_sdlc_v1_SDLCService_ClearReviewerOverride` |
| Go SDK, embedded | `SDLC().Reviewer` | `SDLC().SetReviewer` | `SDLC().ClearReviewer` |
| TypeScript SDK | `sdlc.reviewer` | `sdlc.setReviewer` | `sdlc.clearReviewer` |
| CLI | `quicbaas sdlc reviewer <project> <pr>` | `… reviewer set <project> <pr> <profile>` | `… reviewer clear <project> <pr>` |

The REST paths are under `/api/v1/sdlc/projects/{projectID}`. Each verb answers
the selection that now holds: the profile, whether an operator chose it,
whether it counts toward merge, and its status context.

- **Switching reviewer cancels nothing.** Setting an override asks for a review
  by the chosen profile now. `redispatched: true` means one started;
  `redispatched: false` means a review is already running, and the chosen
  profile takes every later dispatch.
- **A profile removed after it was chosen is refused, never replaced by the
  default.** The sweep reports a `SelectReviewer` failure until the override is
  cleared.
- **An override applies only under the binding it was set for.** It records the
  binding's `epoch`, and unbinding deletes it.
- **"Already judged" depends on the chosen reviewer.** Any counting verdict on
  the head answers for a counting profile; only its own verdict answers for an
  advisory one.
- **Keep advisory logins out of the protected branch's approval whitelist.** An
  advisory profile posts real approvals and refusals, and the forge's own
  branch protection must not count them.

### The forge write surface

The review uses three methods of `ForgeBackend`. Call sites branch on
`Capabilities()`, never on the forge type.

| Method | Rules |
|---|---|
| `SubmitReview` | The verdict is `approve`, `request_changes` or `comment`, never a platform's own word. The head SHA and a body are required for each. A review that could not be produced is never submitted |
| `SetCommitStatus` | Written against a commit, not a pull request. The context passes through unchanged. A state the platform cannot express is an error, not a nearest match |
| `ListPullRequestFiles` | The whole list or an error (`ChangedFilesTruncatedError`). GitHub lists at most 3,000 files and GitLab may cut a large diff; both are refused. Gitea has no cap |

GitLab names who approved but not the commit. The adapter takes the time from
the approval's system note and binds it to the newest merge-request version
created before it. An approval that binds to no head is not counted.

#### Capabilities

| Flag | Gitea | GitHub | GitLab | What it decides |
|---|---|---|---|---|
| `SubmitReviews` | true | true | false: it records no request-changes verdict | Whether projects on this forge can be reviewed by an Agent. False refuses the runner |
| `CommitStatuses` | true | true | true | Whether the platform can enforce the verdict |

### How a verdict is read

The reviewer ends its reply with a declaration on the last line, and everything
above it is the findings:

```
SDLC-REVIEW: approve | request-changes | comment
```

The last line that carries a declaration counts. A reply with no declaration,
an unknown code, or no findings above it is not a verdict: the check goes red
and the job fails, so the engine's retry makes another attempt.

#### A reply that stated no verdict is asked once more for one

When the declaration is missing, the runner prompts the same session once more
(`MaxReviewReprompts`), in the same conversation. A Codex turn resumes its
thread (`ACPBackendConfig.ExecResumeArgs`). The prompt is audited as
`sdlc:review_reprompted`, does not count as a review round, and has a deadline
of one hour (`ReviewTurnTimeout`), after which the job fails with
`ReviewRepromptTimeoutError`. A second reply without a declaration is refused.

### What the review guarantees

| Property | Where it is enforced |
|---|---|
| A draft is not approved | `skipDecision`, `submit`, and `EvaluateReviewGate` (`GateBlockedPullRequestDraft`) |
| A comment is not a decision, and does not mark a head as judged | `standingVerdict` counts only approvals and refusals |
| A second trigger on an unchanged head re-asserts the standing verdict | `skipDecision` |
| The reviewer sees every changed file | `ListPullRequestFiles` and `ListReviews` page to the end |
| An empty verdict is refused | `ParseReviewVerdict`, `ReviewSubmission.Validate` |
| A later comment does not retract a refusal | `verdictSeverity` |
| A verdict counts only for the head it names | `ReviewRecord.AppliesTo` |

### `quicbaas/review` — the required check

The default status context is `quicbaas/review` (`DefaultReviewStatusContext`);
a seat's `status_context` overrides it. Require it in the repository's branch
protection to make the verdict binding on every route to the branch. The
verdict and the status come from one decision:

| Verdict | `quicbaas/review` |
|---|---|
| `approve` | `success` |
| `request_changes` | `failure` |
| `comment` | `pending`: it decided nothing |
| a review that could not be produced | `failure` |
| a verdict with no mapping | `failure` |

### Ordering, and what happens when a step fails

- **The review is posted first, the status second.** If the status is not
  written, the check stays pending and the next run re-asserts it. A status
  with no verdict behind it could merge a change nobody reviewed.
- **The pull request is re-read before anything is written.** The verdict still
  names the head the reviewer read; the gate discards it when that head is
  superseded.
- **Every exit releases the session**, including a cancellation or a panic.

### One pull request, one reviewer, one tree

#### The checkout is pinned to the captured head

The reviewer's workspace plan carries the commit, not only the branch
(`WorkspaceBranchPlan.Commit`). The clone resets onto it, reads `HEAD` back and
refuses anything else (`CheckoutHeadMismatchError`). A force-push that drops the
commit fails the checkout.

#### One review job per pull request at a time

Every review job of one pull request contends for the lease
`review:<projectID>:#<number>`, so a redelivered webhook starts no second
review.

#### A head that moves under the review is still reviewed

When the head moved, the runner reviews the new one with a fresh session and
checkout, up to `MaxReviewRounds`. When the rounds are used up it publishes a
`pending` status on the unjudged head and ends, and the next delivery starts a
new job.

#### A review does not spend the project's worker budget

A review lease is outside the project's `max_concurrency` in both directions.
Otherwise a pull request of a project with one slot would wait behind the next
worker.

### What the runner does not do

It does not merge. It evaluates the gate and records the result on the review
job.

### Configuring a project

```yaml
reviewer:
  agent_id: codex-reviewer            # an Agent with the review role
  login: agent-reviewer
  token_secret_ref: sdlc/reviewer/example-app/token
discovery: both                       # poll | webhook | both (default)
review:
  required_approvals: 1
  require_independent_reviewer: true  # the reviewer's family must differ from the worker's
  require_green_checks: true
  reviewers:
    outside-bot: openai               # the family of a login no profile uses
```

```bash
quicbaas sdlc reviewer set example-app 42 qwen   # the alternate reviews this pull request
quicbaas sdlc reviewer clear example-app 42      # back to the project default
```

- **A settled red pipeline is reported ahead of a missing approval**, which is
  what sends the change back to the worker. Checks that have not finished wait
  behind the approvals.
- **A skipped check** is finished and passed over: it neither blocks the gate
  nor counts as green. A head whose every check was skipped reads as "no check
  covers this head".

The sweeps' intervals are in the [configuration](#configuration):
`review_sweep_interval`, `triage_sweep_interval` and `unblock_sweep_interval`.

## Triage

Triage decides which open issues are ready to be worked and marks them. The
`sdlc` runner turns a marked issue into a merged pull request.

### The runner

| | |
|---|---|
| Name | `triage` (`sdlc.TriageRunnerName`) |
| Source | `pkg/sdlc/triage_runner.go` |
| Scope | one job per project, bound to no task and charging no attempt budget |
| States | `initializing → executing → cleanup` |
| Sessions | one, for however many issues it judges; none when there is nothing to judge |
| Agent | the binding's `triage`, else `sdlc.triage_agent`, else the project's worker |

The charter is `pkg/sdlc/prompts/triage.md`; `triage_prompt_append` adds a
project's own text after it. How a job runner works is in
[the job runners](../orchestration/job-runners.md).

### The verdicts

| Verdict | What it does |
|---|---|
| **ready** | applies the binding's trigger label and clears an earlier `needs_info`. No comment. Held until every candidate is judged, so related issues can share a task |
| **needs-info** | comments with what is missing, then applies the `needs_info` label |
| **not-actionable** | comments with the evidence. No label. An already-done issue may also be closed, below |

An issue is **ready** when it states a verifiable objective, fits one pull
request, has no unresolved dependency on another open issue, is not a duplicate,
is not already done, and the binding's verification commands apply to it. A
tracking checklist or an epic is always not-actionable.

#### When triage closes an issue

Only when all of these hold: the verdict is not-actionable, the reply carries
the line `SDLC-TRIAGE-CLOSE: already-done`, and the binding sets
`triage_may_close`. A duplicate keeps its comment and stays open.

### The verdict is read from structure, never from prose

The agent ends its reply with marker lines. The last one of each marker counts:

```
SDLC-TRIAGE-DUPLICATE: #25                          (a duplicate names its original)
SDLC-TRIAGE-QUESTION: Which overload is affected?   (needs-info asks at least one)
SDLC-TRIAGE: ready | needs-info | not-actionable | duplicate
```

Up to five questions are kept, each cut to 300 characters, and the comment
lists them for the author.

#### The safe direction is "not ready"

| Reply | Outcome | Disposition |
|---|---|---|
| `SDLC-TRIAGE: ready` | `ready` | **ready** |
| `SDLC-TRIAGE: needs-info` | `needs_info` | needs-info |
| `SDLC-TRIAGE: not-actionable` | `not_actionable` | not-actionable |
| duplicate with a reference | `duplicate` | not-actionable |
| duplicate with no reference, or an unknown code | `unreadable` | not-actionable |
| no declaration at all | `undeclared` | not-actionable |

#### A reply that is not a verdict is not posted

The runner sets a reply aside, audits it as `sdlc:triage_unusable` and writes
nothing on the forge when the reply is:

- `undeclared` or `unreadable`;
- any verdict other than `ready` with no text beside the marker lines;
- a `duplicate` naming the issue itself, or an issue the pass did not list as
  open;
- a `duplicate` whose two issues share no file path or backticked identifier;
- a `needs-info` with no question.

After two such replies for one issue and head the issue is skipped until the
head moves or somebody comments. The count is kept in process memory.

### What the agent is given

- **A checkout of the default branch**, to find work that is already done.
- **Repository facts.** Before each prompt the runner takes up to ten file
  paths and eight backticked identifiers from the issue and asks git which
  paths are tracked and where the identifiers appear (three matches each). A
  measurement that fails is audited as `sdlc:triage_facts_failed`.
- **The other open issues**, by number and title.

### Which issues are candidates

An open issue is judged when it carries neither the trigger label nor a
progress label of the module.

- **A held issue is never judged and never written to.** `task:blocked`, or the
  binding's own `blocked` or `escalated` label, is a hold only a person clears.
  The skip is audited as `sdlc:triage_skipped reason=held label=<label>`. The
  runner reads the issue again before its first write and drops the verdict
  when a hold has appeared. The task source refuses a held issue too.
- **Who spoke last decides whether to judge again.** Triage's comments carry a
  hidden tag:

  ```
  <!-- quicbaas-sdlc:triage head=<sha> verdict=<outcome> model=<model> prompt=<revision> -->
  ```

  No comment, or a newer comment by somebody else: judged. Triage's own comment
  is the newest: left alone. An edit of the body alone is not noticed.
- **A merge reopens a verdict**, because it was formed against an older head. A
  `needs-info` verdict is the exception: it asks a person, so a merge does not
  reopen it. A repeated verdict with the same headline is not posted again.

### Clustering — related ready issues become one task

Every pull request pays for a pipeline, a review and a merge. So related issues
that one pass finds ready become one task, one branch and one pull request that
closes all of them (`pkg/sdlc/triage_cluster.go`, `triage_cluster_apply.go`).

#### How related is decided — no model turn

The files an issue names, the files its identifiers appear in, and their
directories are its **footprint** (`TriageFootprint`). Two ready issues whose
footprints share a file or a directory are related. The repository root does not
count as a directory. An issue that names no code stays alone.

`PlanClusters` takes the issues in number order. Each joins the first group it
overlaps that has room, or starts its own. The lowest number is the **anchor**.

#### What a cluster is on the forge

| Issue | Gets |
| --- | --- |
| the anchor | a comment naming its members and the shared code, then the trigger label, last |
| each member | a comment naming the anchor, `needs_info` cleared, the `clustered` label when the binding maps one, never the trigger |

The cluster record (`IssueCluster`) is written first and the trigger last, so a
pass that dies half way leaves an anchor the next pass judges again.

#### What a cluster is to the rest of the factory

- **The issue source** adopts only the anchor. The task's description is the
  anchor's contract, then every open member's. Its metadata carries
  `cluster_issues`.
- **The delivery's** pull request closes every issue of the cluster, and each
  member gets the anchor's ending label.
- **Triage** does not judge a member while its anchor is open. When the anchor
  closed and the member did not, the cluster is dissolved.

#### Clustering configuration

```json
"clustering": {"disabled": false, "max_size": 4}
```

| Field | Default | Meaning |
| --- | --- | --- |
| `disabled` | `false` | `true` makes every ready issue its own task |
| `max_size` | `0` → 4 | issues per task, the anchor included, at most 10 |

Audit: `sdlc:triage_clustered` and `sdlc:triage_cluster_dissolved`.

### Bounding: one per project, and off the worker budget

Every triage job of a project contends for the lease `triage:<projectID>`, so
one runs at a time across restarts and nodes. The lease does not count against
the project's `max_concurrency`, so a project at its worker limit still
triages. Both come from the runner's `orchestration.JobLeasePolicy`.

### What wakes it

| Trigger | Wakes triage |
|---|---|
| `issue_opened`, `issue_edited`, `issue_labeled` deliveries | yes |
| `issue_closed`, pull request, review and check deliveries | no |
| the periodic sweep, at boot and then every `sdlc.triage_sweep_interval` | yes, every bound project whose `discovery` is not `webhook` |

A nudge that arrives while a job runs leaves one `sdlc_triage_rerun` record for
the project, and the running job lists the issues again before it ends, at most
3 extra times. A mark that cannot be written is `TriageRerunUnrecordedError`.

### Failure handling

A failure on one issue is audited as `sdlc:triage_failed` and the pass goes on.
A project whose job the engine refuses does not stop the sweep. Every verdict is
audited as `sdlc:triage_verdict`, with the outcome, the disposition, the number
of tool calls and the stop reason.

### Triage configuration

| Key | Default | Meaning |
|---|---|---|
| `sdlc.triage_agent` | empty | the node's default triage Agent or pool, for a tenant that defines it |
| `sdlc.triage_sweep_interval` | `15m` | how often the sweep visits every bound project |
| `sdlc.issue_page_limit` | `50` | also bounds one triage job's issue listing |

### How the checkout authenticates

An https remote uses the forge token from a mounted file. An ssh remote needs a
client key: triage asks for `SigningScopeCheckout`, which serves the project's
access key and no commit signing key, and the agent is stopped as soon as the
checkout is made. A project whose access key is also its signing key should set
a separate `git.ssh_key`. An https-only project gets no agent. A spawn with no
credential the remote would accept is refused before a container starts
(`orchestration.RequireCheckoutCredentials`).

**The session must be containerized.** Anybody who can open an issue writes the
text triage reads, so it is untrusted and never read on the daemon.

### Testing

```
make test-triage      # the triage tests
make test-sdlc        # the whole module
make coverage-triage  # per-file coverage of the triage sources
```
