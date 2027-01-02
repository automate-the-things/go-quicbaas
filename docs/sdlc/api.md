# SDLC — API

> **Status: NORMATIVE** · Last verified: 2026-12-23
> Every transport the SDLC module and its attention inbox are served on:
> REST, gRPC/Unix, MCP, QUIC, the embedded transport and the Go and
> TypeScript SDKs. The CLI is [cli.md](cli.md); the design is
> [architecture.md](architecture.md). Conflicts with this document are defects.

## The SDLC module

The module's own surface is grouped by what it acts on: a project's binding
(read, bind, unbind), its onboarding (provision, conformance), its forge
(open work, file an issue, list collaborators, adopt an issue), a pull
request's reviewer override (read, set, clear), a task's delivery, the
build's forge adapters, the host's worker image (status, refresh) and the
webhook. Tasks, Jobs and Sessions are the orchestrator's on every transport;
readmitting a blocked task is `orchestrator:task_readmit`. The table under
[REST](#rest) is the authoritative list.

### Transports
Every transport serves the same verbs with the same permissions. Each row
names the test that holds the transport to the verbs the Go SDK declares
(`sdlc.Client`, `sdk/go/client/sdlc/client.go`).
`TestSDLCTransportParity_RoundTrip` (`pkg/apimodule/module_sdlc_parity_test.go`)
also drives one round trip through the real server on REST, gRPC, Unix, MCP
and the embedded transport and requires the same answer from each.

| transport | how it reaches the module | parity test |
|---|---|---|
| REST | `/api/v1/sdlc/...` on the REST router ([REST](#rest)) | `sdk/go/transport/rest/sdlc_parity_test.go` `TestSDLCRESTHandler_CarriesEveryVerb` |
| gRPC | `quicbaas.sdlc.v1.SDLCService` ([gRPC / Unix](#grpc--unix)) | `sdk/go/transport/grpc/sdlc_parity_test.go` `TestSDLCGRPCHandler_CarriesEveryVerb` |
| Unix | the gRPC service over a Unix domain socket, delegated verbatim | `sdk/go/transport/unix/transport_sdlc_parity_test.go` `TestUnixSDLCParity` |
| QUIC | the REST router over HTTP/3 | `sdk/go/transport/quic/transport_sdlc_parity_test.go` `TestQUICSDLCParity` |
| MCP | the `sdlc_*` tools ([MCP](#mcp)) | `sdk/go/transport/mcp/sdlc_parity_test.go` `TestSDLCMCPHandler_CarriesEveryVerb` |
| embedded | in-process calls on the node's service facade | `sdk/go/transport/embedded/sdlc_parity_test.go` `TestSDLCEmbeddedHandlers_CarryEveryVerb` |
| Go SDK | `client.SDLC()` on any of the transports above ([Go SDK](#go-sdk)) | the six transport rows above, and `pkg/apimodule/module_sdlc_parity_test.go` `TestSDLCTransportParity_RoundTrip` |
| CLI | `quicbaas sdlc`, through the Go SDK ([cli.md](cli.md)) | none |

### Permissions

| permission | roles | verbs |
|---|---|---|
| `sdlc:read` | admin, operator | read a binding, read a delivery, list the forges, **read a project's onboarding conformance**, read a project's open work, read a pull request's reviewer |
| `sdlc:bind` | admin | attach or replace a binding, **provision (onboard) its repository**, set or clear a pull request's reviewer override |
| `sdlc:unbind` | admin | detach a binding |
| `sdlc:issue_create` | admin, operator | file an issue on the bound repository; every filing is audited |
| `orchestrator:task_create` | the engine's | adopt an issue no task holds — it creates a task, so it is task creation's permission |
| `worker_images:read` | admin, operator — **cross-tenant** | read the worker image refresh's status and last pass |
| `worker_images:refresh` | admin — **cross-tenant** | queue a worker image refresh pass |

The two `worker_images:*` permissions are cross-tenant:
the refresh rebinds images in EVERY tenant's bindings, so only a system-tenant
identity exercises them. See [the worker image refresh](../agent-fleet/engineering.md#the-worker-image-refresh).

Onboarding sits under `sdlc:bind` and conformance under `sdlc:read`: an
operator auditing a fleet must be able to ASK what state a repository is in
without being able to change it.

### REST

QUIC serves the REST routes over HTTP/3, and Unix serves the gRPC methods.
The Go SDK method works on every transport, the embedded one included. Paths
are relative to `/api/v1/sdlc`; gRPC methods belong to
`quicbaas.sdlc.v1.SDLCService`.

| capability | REST, QUIC | gRPC, Unix | MCP | embedded, Go SDK | permission |
|---|---|---|---|---|---|
| read a binding | `GET /projects/{projectID}/binding` | `GetBinding` | `quicbaas_sdlc_v1_SDLCService_GetBinding` | `Binding` | `sdlc:read` |
| bind a project | `PUT /projects/{projectID}/binding` | `BindProject` | `quicbaas_sdlc_v1_SDLCService_BindProject` | `Bind` | `sdlc:bind` |
| unbind a project | `DELETE /projects/{projectID}/binding` | `UnbindProject` | `quicbaas_sdlc_v1_SDLCService_UnbindProject` | `Unbind` | `sdlc:unbind` |
| provision a bound repository | `POST /projects/{projectID}/onboarding` | `Onboard` | `quicbaas_sdlc_v1_SDLCService_Onboard` | `Onboard` | `sdlc:bind` |
| read conformance | `GET /projects/{projectID}/conformance` | `GetConformance` | `quicbaas_sdlc_v1_SDLCService_GetConformance` | `Conformance` | `sdlc:read` |
| onboard a new repository | `POST /repos/{repo}/onboarding` | `OnboardRepo` | `quicbaas_sdlc_v1_SDLCService_OnboardRepo` | `OnboardRepo` | `sdlc:bind` |
| adopt an issue | `POST /projects/{projectID}/adopt` (201) | `AdoptIssue` | `quicbaas_sdlc_v1_SDLCService_AdoptIssue` | `AdoptIssue` | `orchestrator:task_create` |
| read open work | `GET /projects/{projectID}/open-work` | `GetOpenWork` | `quicbaas_sdlc_v1_SDLCService_GetOpenWork` | `OpenWork` | `sdlc:read` |
| read a pull request's reviewer | `GET /projects/{projectID}/pulls/{number}/reviewer` | `GetReviewerSelection` | `quicbaas_sdlc_v1_SDLCService_GetReviewerSelection` | `Reviewer` | `sdlc:read` |
| override the reviewer | `PUT /projects/{projectID}/pulls/{number}/reviewer` | `SetReviewerOverride` | `quicbaas_sdlc_v1_SDLCService_SetReviewerOverride` | `SetReviewer` | `sdlc:bind` |
| clear the override | `DELETE /projects/{projectID}/pulls/{number}/reviewer` | `ClearReviewerOverride` | `quicbaas_sdlc_v1_SDLCService_ClearReviewerOverride` | `ClearReviewer` | `sdlc:bind` |
| file an issue | `POST /projects/{projectID}/issues` (201) | `FileIssue` | `quicbaas_sdlc_v1_SDLCService_FileIssue` | `FileIssue` | `sdlc:issue_create` |
| list collaborators | `GET /projects/{projectID}/collaborators` | `ListCollaborators` | `quicbaas_sdlc_v1_SDLCService_ListCollaborators` | `Collaborators` | `sdlc:read` |
| read a delivery | `GET /tasks/{taskID}/delivery` | `GetDelivery` | `quicbaas_sdlc_v1_SDLCService_GetDelivery` | `Delivery` | `sdlc:read` |
| list the forges | `GET /forges` | `ListForges` | `quicbaas_sdlc_v1_SDLCService_ListForges` | `ListForges` | `sdlc:read` |
| read the worker image status | `GET /worker-image` | `GetWorkerImageStatus` | `quicbaas_sdlc_v1_SDLCService_GetWorkerImageStatus` | `WorkerImageStatus` | `worker_images:read` |
| refresh the worker image | `POST /worker-image/refresh` (202; 409 while a pass runs or is queued) | `RefreshWorkerImage` | `quicbaas_sdlc_v1_SDLCService_RefreshWorkerImage` | `RefreshWorkerImage` | `worker_images:refresh` |
| receive a forge webhook | `POST /webhook/{projectID}` (202) | MISSING | MISSING | MISSING | public: the forge's signature over the body |

The [attention inbox](#attention-inbox) has its own table.

A delivery's event, delivery id and signature are read from the headers of
the forge the project is BOUND to — `X-Gitea-Event`, `X-Gitea-Delivery`,
`X-Gitea-Signature` for Gitea; `X-GitHub-Event`, `X-GitHub-Delivery`,
`X-Hub-Signature-256` (`sha256=<hex>`) for GitHub; `X-Gitlab-Event`,
`X-Gitlab-Event-UUID`, `X-Gitlab-Token` (the shared secret itself, compared
in constant time) for GitLab — never guessed from which
headers are present. Another forge's headers leave the delivery unsigned, a
`400`.

Tenancy is the caller's own; `?tenant_id=` may only name the bound tenant
(an unbound admin caller must name one). The PUT body is the
`ProjectBinding` JSON; `project_id` may be omitted and must otherwise match
the path. Every `forge:` field is described in [the project binding](engineering.md#the-project-binding);
`ssh_host_key` is required when the project's repository URL is an ssh one.

A bind switches the project's autonomy on. `?paused=true` binds without doing
so, and never switches it off; the flag belongs to the request and is not
stored on the binding. It parses as a boolean, and any other value is a `400`
that binds nothing. gRPC carries it as `BindProjectRequest.paused` (field 3),
MCP as the boolean argument `paused` of
`quicbaas_sdlc_v1_SDLCService_BindProject`, and the SDKs as
`BindRequest.Paused` (Go) and `bind(..., paused?)` (TypeScript).

```json
{
  "forge": {
    "type": "gitea", "base_url": "https://git.example.com/api/v1",
    "owner": "example", "repo": "example-app",
    "trigger_label": "task:ready",
    "labels": {"in_progress": "factory:in-progress", "in_review": "factory:in-review",
               "merged": "factory:merged", "blocked": "factory:blocked",
               "needs_info": "factory:needs-info", "escalated": "factory:escalated"},
    "token_secret_ref": "sdlc/forge/example-app/token",
    "webhook_secret_ref": "sdlc/webhook/example-app",
    "ssh_host_key": "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAA..."
  },
  "strategy": "github-flow",
  "worker": {"pool_id": "coders"},
  "triage": {"agent_id": "triage-small"},
  "verification": ["make build", "make test", "make lint"],
  "modules": {"rewrite_prefix": "https://github.com/example/"},
  "review": {"required_approvals": 1, "require_independent_reviewer": true,
             "require_green_checks": true, "reviewers": {"codex": "openai"}},
  "max_review_rounds": 3,
  "open_pr_cap": 3,
  "ranking": {"default_priority": 0},
  "onboarding": {"protected_branch": "main",
                 "required_status_contexts": ["CI / CI Gate (pull_request)", "quicbaas/review"]}
}
```

The `onboarding` block is optional and every field of it defaults; see
[onboarding](architecture.md#onboarding-a-repository).
The `modules` block is optional: set `rewrite_prefix` when the project
depends on private Go modules the forge hosts under its owner; see
[private modules](engineering.md#modulesrewrite_prefix--private-go-modules-resolve-at-the-forge).
`worker` and `triage` are [Agent references](../software-factory/engineering.md#agents): `{"agent_id": ...}`
or `{"pool_id": ...}`. The runtime, model, image and reasoning effort live on
the Agent, not the binding. `triage` is optional. When it is absent, the
node's `sdlc.triage_agent` is used, and failing that the worker.

`reviewer` is the project's default reviewer profile and `reviewers` its
alternates. Each alternate needs a `name`, an `agent_id` (an Agent with the
`review` role), and its own `login` and `token_secret_ref`. Seat order is the
failover chain; `counts_toward_merge` is unset (advisory) unless
stated. A bind replaces the whole record, so every client must write back
`reviewers` exactly as it read them. See
[Reviewer profiles](engineering.md#reviewer-profiles--a-default-alternates-and-whose-verdict-counts).

```json
"reviewer":  {"agent_id": "codex-reviewer", "login": "codex", "token_secret_ref": "sdlc/reviewer/example-app/token"},
"reviewers": [{"name": "qwen", "agent_id": "qwen-reviewer",
               "login": "qwen-reviewer", "token_secret_ref": "sdlc/reviewer/example-app/qwen-token"}]
```

`clustering` is the throughput policy. It is **on by default**, so it is
switched by `disabled`; `max_size` of zero takes the default (4 issues per
task). A bind replaces the whole record, so a client that read
`"disabled": true` must write it back. See
[Clustering](engineering.md#clustering--related-ready-issues-become-one-task).

```json
"clustering": {"disabled": false, "max_size": 4}
```

`open_pr_cap` is **required**: the most non-draft open pull requests the
repository may hold. It has no default, and a bind without a positive
value is refused with `400` on `open_pr_cap`. See
[the open-PR cap](architecture.md#the-open-pr-cap).

The binding also takes `worker_prompt_append`, `triage_prompt_append`,
`triage_may_close`, `discovery`, `readiness`, `rulers`, `profile`,
`telemetry`, `managed_settings`, `security_scan`,
`review.checks_settle_window`, and per reviewer `status_context`, `endpoint`,
`host_affinity` and `prompt_append`; [the project binding](engineering.md#the-project-binding)
describes them. `epoch`, `write_token`, `provisioned_webhook_url`, `created_at`
and `updated_at` are the module's own.

A bind replaces the whole record. `telemetry`, `managed_settings` and
`security_scan` are carried over REST, gRPC, MCP, the embedded transport and
the CLI's binding file alike, so a binding read over one and bound over
another keeps them.

`hooks` holds the settings of the project's worker hooks. It is optional and
so is every field of it:

| Field | What it is |
|---|---|
| `format` | The project's format commands, in order |
| `lint` | The project's lint commands, in order |
| `bug_labels` | The forge labels that mark an issue as a bug |
| `test_paths` | The paths of the repository that hold its tests |

```json
"hooks": {"format": ["make fmt"], "lint": ["make lint"],
          "bug_labels": ["bug"], "test_paths": ["test/"]}
```

A blank entry of `format` or `lint` is refused with `400` on that entry, for
example `hooks.lint[0]`. A bind replaces the whole record, so a bind without
`hooks` clears them. A binding under the `ai-native` profile that leaves any of
the four unset still binds, and its conformance report carries one
`hooks_unset` finding that names each unset setting.

The daemon enforces the settings on every attempt, after the worker's turn and
before review. An unset field runs nothing.

- `format` runs first, in a throwaway worktree of the work. The work is sent
  back when a command fails or changes a file. Nothing the commands change is
  committed.
- `lint` runs next, where the `verification` commands run. The work is sent
  back when a command fails.
- `bug_labels` are matched on the task's own issue, read from the forge,
  without regard to case. The labels of other issues in a cluster do not count.
- `test_paths` are locked when that issue carries one of the `bug_labels`: work
  that changes, deletes or renames away a file the base branch holds there is
  sent back, and a new test file passes. An entry ending in `/` covers
  everything under it; any other entry is one exact path. There are no
  wildcards. With `bug_labels` or `test_paths` unset, no test is locked.

Every `format` and `lint` command must be in the operator's allowlist,
`orchestration.verification_commands`. A bind is not refused for one that is
missing, but the task is parked before a worker starts.

#### Autonomy tiers

`autonomy` is how far the pipeline takes a delivery without a person. It is
optional, and no tier lets the pipeline do more than a binding without one:

| Tier | What happens |
|---|---|
| empty | The reviewed work merges |
| `review` | The pipeline stops at the reviewed pull request; a person merges it |
| `merge` | The same as empty, named |
| `production` | The reviewed work merges, then the job waits for an authorization of the merged commit |

Any other value is refused with `400` on `autonomy`. A bind replaces the whole
record, so a bind without `autonomy` clears the tier. `review` and `production`
always open a pull request, also for work that `trunk-based` would push
directly. The project's `autonomous` switch still turns the pipeline on and
off.

Under `production` the runner posts one request on the issue after the merge.
A ruler answers with a comment that has this line on its own, with the full
commit id from the request:

```
authorize production <commit>
```

The rulers are the repository owner, the node's `sdlc.rulers` and the binding's
`rulers`. A comment by another login, for another commit, or posted before the
request authorizes nothing. The wait holds no worker, survives a restart, and
goes on when the comments cannot be read. The authorization is recorded on the
delivery and audited; no deployment runs. If the binding drops the tier during
the wait, the job ends with no authorization recorded.

#### `/api/v1/sdlc/projects/{projectID}/pulls/{number}/reviewer`

Chooses which reviewer profile reviews one pull request. `GET` reads the
selection, `PUT {"profile": "qwen"}` records an operator override, and
`DELETE` clears it. All three answer the selection that now holds:

```json
{"project_id": "example-app", "pull_request": 42, "profile": "qwen",
 "overridden": true, "counts_toward_merge": false,
 "status_context": "quicbaas/review/qwen", "updated_at": "2030-01-01T00:00:00Z"}
```

`PUT` and `DELETE` also carry `redispatched`, true when the change started a
new review. A profile the binding does not carry is a `400`, and so is a project that
binds no reviewer. An unbound project is a `404`.

#### `POST /api/v1/sdlc/projects/{projectID}/issues`

Files an issue on the bound repository through the binding's own forge
token. Body:

```json
{"title": "Split: the codec half", "body": "…", "labels": ["task:ready"], "parent": 1075}
```

`title` is required (one line, at most 255 characters); `labels` must already
exist on the repository and are refused by name otherwise; `parent` must be an
existing issue and is written as a `Parent: #N` line, which the forge shows on
the parent as a cross-reference (it is not a `Blocked by:` dependency). Answers
`201` with the issue as stored (`number`, `title`, `body`, `state`, `labels`,
`author`, `url`). Every attempt is audited as `sdlc:issue_create`, refusals
included; a node with no audit sink answers `503` rather than file unaudited.
The create is sent once and never retried: an unanswered create is reported,
not repeated.

#### `GET /api/v1/sdlc/projects/{projectID}/collaborators`

The accounts that may rule on the bound repository — its owner first, then
every collaborator, sorted — as `{"users": [{"login": "acme", "full_name": ""}],
"count": 1}`. The binding editor's ruler picker reads it.

#### `POST /api/v1/sdlc/projects/{projectID}/adopt`

Hands an issue no task holds back to the factory: one whose task completed
while its pull request is still open, or one triage holds with no task at
all. The attention inbox and `task_readmit` act only on a *blocked* task;
this is the path for everything else. Body:

```json
{"issue": 209, "pull_request": 210, "ruling": "finish the coverage half only"}
```

`issue` is required. `pull_request`, when set, must be open and is the pull
request the task resumes: its head branch becomes the delivery's branch, so
the attempt does not cut a rival one. `ruling`, when set, is appended to the
task's contract and posted on the issue. Answers `201`:

```json
{"task_id": "…", "issue": 209, "pull_request": 210,
 "branch": "issue/209-…", "superseded": "…"}
```

`superseded` names the finished task that held the issue before, if any. A
closed issue, a pull request that is not open, or one with no head branch is
`409` (`ErrAdoptionRefused`); an issue a live task already holds is `409`
(`ErrTaskSourceAlreadyAdopted`). When the task was created but a forge write
after it did not land, the answer is `502` (`ErrAdoptionIncomplete`) naming
the task, which runs regardless.

#### `POST /api/v1/sdlc/projects/{projectID}/onboarding`

Provisions the bound repository's forge configuration — the webhook that
delivers to this node and the label vocabulary the binding declares — and
answers what it did plus the conformance that follows. Idempotent: a
repository already in the desired state is left alone, and one whose webhook
was deleted by hand gets it back. Existing labels are never renamed,
recoloured or removed.

`PUT .../binding` already does this, so the verb exists for two other cases:
repairing drift a conformance report named, and re-running a fleet loop
without re-sending every binding.

```json
{"project_id": "example-app", "repo": "example/example-app",
 "webhook_url": "https://factory.example.com/api/v1/sdlc/webhook/example-app",
 "webhook_ensured": true, "labels_created": ["factory:in-review"],
 "conformance": {"conformant": true, "checks": [{"name": "webhook", "status": "pass", "findings": 0}]}}
```

#### `POST /api/v1/sdlc/repos/{repo}/onboarding`

Onboards a new forge repository the way an existing bound project — the
template, `like` — was onboarded: its project is created from the template's
(signing key `agent-<repo>-signing`, scope `service`), and it is bound with the
template's binding with every reference to the template's repository swapped
for `{repo}`. The body names the template and, optionally, the new binding's
`max_concurrency` (`0` keeps the template's), `paused` (bind without
switching autonomy on) and `preflight` (switch autonomy on only after the
verification commands pass; see below). `repo` may be omitted from the body
and must otherwise match the path.

```json
{"like": "example-app", "max_concurrency": 2, "paused": true, "preflight": true}
```

Every step checks before it acts, so a second run finds everything in place
and answers every step `unchanged`. A step is `created`, `unchanged` or
`finding`; a finding carries the remedy, and a step that depends on an earlier
finding is itself a finding (`blocked: …`) whose remedy is to rerun. In order:

| step | acts | finding when |
|---|---|---|
| `signing_key` | never — key material is not imported | the SSH key `agent-<repo>-signing` is absent |
| `forge_token` | never — tokens are not created | `sdlc/forge/<repo>/token` is absent or empty and the node has no `sdlc.forge.token_commands` entry for the forge type, or that entry's grants do not cover the repository |
| `webhook_secret` | creates `sdlc/webhook/<repo>`, a random HMAC secret, in the tenant keyspace; `unchanged` when the template is poll-only | — |
| `project` | creates the project from the template | the signing key or forge token is missing |
| `binding` | binds the template's binding, retargeted; the required status contexts always include `CI / CI Gate (pull_request)` and `quicbaas/review` | the project or forge token is missing, or the operator's allowlist refuses a verification command |
| `forge` | provisions the webhook and labels, as `onboarding` above | the project is not bound |
| `protection` | never — protection is set on the forge | `CI / CI Gate (pull_request)` or `quicbaas/review` is not required |
| `workflows` | never — nothing is committed | an orchestration workflow is still in the repository |
| `preflight` | only with `preflight`: runs the verification commands, then switches autonomy on | a command fails, the guard refuses one, or no verdict was reached |

```json
{"tenant_id": "acme", "project_id": "…", "repo": "example/example-lib",
 "steps": [{"step": "signing_key", "outcome": "unchanged"},
           {"step": "forge_token", "outcome": "unchanged"},
           {"step": "webhook_secret", "outcome": "created"},
           {"step": "project", "outcome": "created"},
           {"step": "binding", "outcome": "created"},
           {"step": "forge", "outcome": "created"},
           {"step": "protection", "outcome": "finding",
            "detail": "the protection on main does not require quicbaas/review",
            "remedy": "require quicbaas/review on the forge's protection rule for main"},
           {"step": "workflows", "outcome": "unchanged"}],
 "conformance": {"conformant": false, "checks": [{"name": "protection", "status": "fail", "findings": 1}]}}
```

**`preflight`.** The project binds paused, then the binding's
`verification` commands run once as a `preflight` job: on the default branch,
in the bound worker's container image, with no agent turn and nothing run on
the daemon. Each command passes the same `container_command` guard as
delivery verification. The call returns when the job ends.

- **Green** — every command passed: autonomy is switched on (`created`,
  `…; autonomy on`), unless `paused` was also set (`unchanged`,
  `…; paused as asked`).
- **Red** — a `finding`; autonomy stays off. The detail names each failing
  command with its exit code and failing lines, e.g.
  `command=make test exit_code=2` followed by `x_test.go:9: want 1, got 2`.
- **Refused** — a command the operator's allowlist does not carry is a
  `finding` naming it, and nothing runs. On a first onboarding the same
  refusal is a `binding` finding, since the binding cannot be stored.
- **No verdict** — no job engine, or a job that could not start or be
  followed, is a `finding`; autonomy stays off.
- **Nothing to gate** — no verification commands: `unchanged`, with that
  reason, and the bind switches autonomy on as without `preflight`.
- **Already autonomous** — `unchanged`; no job runs, and the preflight never
  switches autonomy off.

Without `preflight` the step is not reported. gRPC carries it as
`OnboardRepoRequest.preflight` (field 6), MCP as the boolean argument
`preflight` of `quicbaas_sdlc_v1_SDLCService_OnboardRepo`, and the Go SDK as `RepoOnboardRequest.Preflight`.

A report with findings is still a `200`: the report is the answer. A missing
`like`, a `repo` that differs from the path, or one that is the template's own
repository is a `400`; a template that does not exist or is not bound is a
`404`.

#### `GET /api/v1/sdlc/projects/{projectID}/conformance`

Answers "is this project correctly onboarded, and if not, what is wrong".
**Read-only** — repair is the POST above, so no GET mutates a repository.

A non-conformant project is still a `200`: the report IS the answer, and a
status code cannot carry which of several things went wrong. A project that
has no binding is also a report (`binding_invalid`), so a dashboard can render it as a row; a
project that does not exist at all is a `404`.

```json
{"project_id": "example-app", "repo": "example/example-app",
 "conformant": false,
 "webhook_url": "https://factory.example.com/api/v1/sdlc/webhook/example-app",
 "checks": [{"name": "binding", "status": "pass", "findings": 0},
            {"name": "webhook", "status": "fail", "findings": 1},
            {"name": "labels", "status": "pass", "findings": 0},
            {"name": "workflows", "status": "fail", "findings": 1},
            {"name": "protection", "status": "fail", "findings": 1}],
 "findings": [
   {"class": "webhook_missing", "check": "webhook",
    "subject": "https://factory.example.com/api/v1/sdlc/webhook/example-app",
    "detail": "the repository has no delivery to …", "remedy": "onboard the project to provision it"},
   {"class": "stale_workflow", "check": "workflows",
    "subject": ".github/workflows/automerge.yml",
    "detail": "… a second orchestrator competing with quicbaas for the same pull requests",
    "remedy": "delete the file from the repository's default branch"},
   {"class": "protection_context_missing", "check": "protection", "subject": "quicbaas/review",
    "detail": "the protection on main does not require quicbaas/review, so a change can land past it",
    "remedy": "require quicbaas/review on the forge's protection rule for main"}],
 "checked_at": "2030-01-01T00:00:00Z"}
```

Every finding carries a `remedy`, because the repairs differ: a missing
webhook is an `Onboard` call, a stale workflow is a commit, a missing
protection context is a setting only a repository administrator may change. The
classes are listed in [architecture.md](architecture.md#what-conformance-checks).

#### `GET /api/v1/sdlc/projects/{projectID}/open-work`

What the factory has in flight on a bound project's forge, read from the
forge through the binding's token: the open pull requests that token's
account (the project's agent) opened, each with its CI state (`success`,
`failure`, `pending`, `none`, by the merge gate's definition of green) and
review state (`approved`, `changes_requested`, `awaiting_review`, from each
reviewer's operative verdict on the current head); and the open issues
carrying a label the module writes for the binding (its display labels, its
trigger label) or `task:blocked`. **Read-only.**

Whole or nothing: a pull request whose checks or reviews cannot be read fails
the request rather than being reported in an unknown state. An unbound
project is a `404`: it has no forge to read.

```json
{"project_id": "example-lib", "repo": "example/example-lib", "agent": "agent-example-lib",
 "pull_requests": [{"number": 210, "title": "…", "head_ref": "issue/209-…", "head_sha": "6a0be839…",
                    "ci_state": "success", "review_state": "approved",
                    "created": "2030-01-01T00:00:00Z", "age_seconds": 259200}],
 "issues": [{"number": 141, "title": "coverage gate", "labels": ["factory:escalated"],
             "created": "2030-01-01T00:00:00Z", "age_seconds": 259200}],
 "read_at": "2030-01-04T00:00:00Z"}
```

#### `GET /api/v1/sdlc/forges`

The forge adapters this build actually carries, so a selector can show an
unavailable platform disabled with the reason rather than hide it: a project
may only bind to a forge some adapter serves.

```json
{"forges": ["gitea", "github", "gitlab"], "count": 3}
```

Build capability, not tenant data, so no tenant is derived and the request
carries no field on any transport. A node without the module running answers
`503` / `Unavailable`, which is distinct from a `200` listing nothing.

#### `POST /api/v1/sdlc/webhook/{projectID}`

An accepted delivery answers `202 {"accepted":true,"nudged":true}`. The answer
carries `parked` when the project is parked, and `ignored` when the binding's
discovery mode does not admit deliveries. Refusals:

| status | when |
|---|---|
| `400` | the body cannot be read or parsed, names another repository, or carries no signature |
| `401` | the project is unknown, its secret is missing, or the signature is wrong: one answer for all three |
| `405`, `413` | not a `POST`; a body over the size limit |
| `501`, `502` | no adapter for the forge; an upstream failure |
| `503` | the module is disabled on this node, so the forge retries |

### gRPC / Unix

`quicbaas.sdlc.v1.SDLCService` (`api/proto/sdlc.proto`): `BindProject`,
`UnbindProject`, `GetBinding`, `GetDelivery`, `ListForges`, `Onboard`,
`OnboardRepo`, `GetConformance`, `GetOpenWork`, `GetReviewerSelection`, `SetReviewerOverride`,
`ClearReviewerOverride`, `GetWorkerImageStatus`, `RefreshWorkerImage`,
`FileIssue` (`sdlc:issue_create`), `ListCollaborators`, `AdoptIssue`
(`orchestrator:task_create`), each carrying its permission as
`option (qrdb.v1.permission)`. The Unix transport delegates to
gRPC verbatim. A node with the module disabled answers `Unavailable`.

### MCP

The tools are the MCP column of [the table](#rest), under the same permissions.

### Go SDK

`sdk/go/client/sdlc`, reached as `client.SDLC()`, on every transport
(`embedded`, `unix`, `grpc`, `quic`, `rest`, `mcp`; each declares
`SDLCCapableTransport` at compile time):

```go
bound, err := client.SDLC().Bind(ctx, &sdlc.BindRequest{TenantID: tenant, ProjectID: projectID, Binding: binding})
binding, err := client.SDLC().Binding(ctx, tenant, projectID)
delivery, err := client.SDLC().Delivery(ctx, tenant, taskID)
err = client.SDLC().Unbind(ctx, tenant, projectID)
forges, err := client.SDLC().ListForges(ctx)
report, err := client.SDLC().Onboard(ctx, tenant, projectID)
onboarded, err := client.SDLC().OnboardRepo(ctx, &sdlc.RepoOnboardRequest{TenantID: tenant, Repo: "example-lib", Like: projectID, Paused: true})
conformance, err := client.SDLC().Conformance(ctx, tenant, projectID)
work, err := client.SDLC().OpenWork(ctx, tenant, projectID)
selection, err := client.SDLC().Reviewer(ctx, tenant, projectID, 42)
selection, err = client.SDLC().SetReviewer(ctx, &sdlc.SetReviewerRequest{TenantID: tenant, ProjectID: projectID, PullRequest: 42, Profile: "qwen"})
selection, err = client.SDLC().ClearReviewer(ctx, tenant, projectID, 42)
issue, err := client.SDLC().FileIssue(ctx, &sdlc.FileIssueRequest{TenantID: tenant, ProjectID: projectID, Title: "Follow-up", Labels: []string{"task:ready"}, Parent: 42})
users, err := client.SDLC().Collaborators(ctx, tenant, projectID)
adoption, err := client.SDLC().AdoptIssue(ctx, &sdlc.AdoptIssueRequest{TenantID: tenant, ProjectID: projectID, Issue: 209, PullRequest: 210})
status, err := client.SDLC().WorkerImageStatus(ctx)   // host verb: no tenant
status, err = client.SDLC().RefreshWorkerImage(ctx)   // queues a pass, returns at once
```

### TypeScript SDK

`client.sdlc.bind(tenantId, projectId, binding, paused?)`, `.binding(tenantId,
projectId)`, `.delivery(tenantId, taskId)`, `.unbind(tenantId, projectId)`,
`.onboard(tenantId, projectId)`, `.conformance(tenantId, projectId)`,
`.openWork(tenantId, projectId)`,
`.reviewer(tenantId, projectId, pr)`, `.setReviewer(tenantId, projectId, pr,
profile)`, `.clearReviewer(tenantId, projectId, pr)`, `.fileIssue(tenantId,
projectId, {title, body, labels, parent})`, `.collaborators(tenantId, projectId)`,
`.adoptIssue(tenantId, projectId, {issue, pull_request, ruling})`, `.forges()`
(`sdk/typescript/src/sdlc.ts`; REST and MCP transports — see
[TypeScript transports](../orchestration/api.md#typescript-transports-projects-sdlc-accounts)).

The worker image verbs are on the orchestrator client, where the desktop app's
Wails binding reaches them: `client.orchestrator.getWorkerImageStatus()` and
`client.orchestrator.refreshWorkerImage()` (REST and Wails; the other browser
transports refuse). The web UI's Fleet page renders them as the *Worker
image* panel.

### CLI

`quicbaas sdlc` — every verb and flag is in [cli.md](cli.md).

### Task artifacts

`Reviewable` and `Complete` publish artifacts on the Task, so the generic UI
shows the pull request without a module client: `pull_request` (kind `url`,
`ref.path` = the PR URL, metadata `number`, `state`, `branch`, `attempt`),
`head` (kind `commit`, `ref.sha`, `ref.branch`) and, once a reviewer has
spoken, `reviews` (inline JSON, one entry per round). Each name ends in
`@a<attempt>`, so a later attempt does not replace an earlier one's.

## Attention inbox

The "Needs You" inbox: every blocked task, plus environmental alerts, in one
paged and faceted listing — see
[user.md](user.md#unblocking-the-factory-the-attention-inbox) for the
operator-facing walkthrough. Served by `sdlc.AttentionService`
(`pkg/sdlc/attention_service.go`), which reads through the same task
service and forge credentials every other SDLC verb does.

`GET /api/v1/orchestrator/attention` — natural order `status_changed_at`
(**oldest first**, the opposite default of every other timestamped listing
here: the item that has waited longest is what an operator wants to see
first). `sort`: `id`, `kind`, `project_id`, `subject`, `status_changed_at`.
`q` searches id, subject, project name, issue ref, question, recommendation,
message. Filters: `project_id`, `kind` (`parked_task`, `agent_offline`,
`account_error`, `barrier_sealed`, `project_idle`). Facets: `project_id`,
`kind`.

```json
{
  "items": [{
    "id": "90394657c977f059938a426f7cc785c8",
    "kind": "parked_task",
    "project_id": "cc9c12ee-…", "project_name": "example-app",
    "subject": "a container-backed spawn cannot mount the workspace",
    "issue_ref": "example/example-app#7",
    "issue_url": "https://git.example.com/example/example-app/issues/7",
    "block_kind": "blocked", "condition": "owner_ruling",
    "question": "…", "recommendation": "…", "truncated": false, "ruling_posted": false,
    "status_changed_at": 1893456000000000000, "attempts": 2,
    "actions": ["approve_recommendation", "answer", "readmit", "close_as_done", "note"]
  }],
  "total": 4, "limit": 25, "offset": 0,
  "facets": { "kind": { "parked_task": 3, "agent_offline": 1 }, "project_id": { "…": 3 } }
}
```

`Question` and `Recommendation` are `sdlc.ExtractAsk`'s reading of the
worker's own words out of `BlockedReason`: it prefers an explicit `## What I
need from you` / `Recommendation` / `Pick one` section and falls back to the
reply's last paragraph. `Truncated` is true when the underlying reply was
capped before it was stored (`AgentTurn.Capped()`), so `Recommendation` may
end mid-sentence. An environmental alert (`agent_offline`, `account_error`,
`barrier_sealed`, `project_idle`) carries `message` and `severity` instead,
and `actions` is always empty — it is observed, not resolved through the task
lifecycle. `project_idle:<project-id>` (severity `warning`) names an
autonomous, unparked project with parked tasks and none pending, claimed or
in progress.

`ruling_posted` is true on a parked task whose issue carries a comment by an
authorized ruler (the repository owner, the binding's `rulers`, or the node's
`sdlc.rulers` for the tenant)
newer than the park — the same test the automatic readmission applies (see
[user.md](user.md#answering-on-the-issue-automatic-readmission)). It is read
for the returned page only, and an unreadable forge leaves it `false` rather
than failing the listing.

`POST /api/v1/orchestrator/attention/{taskID}/resolve` — body `{"action":
"…", "answer": "…"}`, `action` one of `approve_recommendation`, `answer`,
`allow_another_round`, `close_as_done`, `readmit`, `note`. An item lists the
actions it takes: `approve_recommendation` only with a recommendation, and
`allow_another_round` only on an `escalated` park. `note` is
accepted on any live task (`pending`, `claimed`, `in_progress`, `blocked`);
every other action only on a `blocked` one. Anything else is refused with
`TaskInvalidStateError` (409) and posts nothing. Posts the ruling
as a comment on the task's forge issue under the bot identity `Owner ruling
(via QuicBaaS)`, THEN moves the task: `note` (which, like `answer`, requires
`answer` text) leaves it where it is; every readmitting action first hands the
issue back to the factory — trigger label on, park labels (`needs_info`,
`escalated`, `blocked`, `task:blocked`) off — then readmits the task;
`close_as_done` takes the park labels off the forge issue (posting the
optional `answer` as its evidence), closes it and completes the task instead,
without readmitting it, through `AgentService.CloseBlockedTask` — the task
store's only `blocked → completed` edge (`CompleteTask` still refuses a
blocked task). `allow_another_round` also raises the task's
review-round budget by one (`Task.ReviewRoundBonus`, bounded by
`orchestration.MaxReviewRoundBonus`) before readmitting; its optional
`answer` scopes the granted round and is posted in the same ruling comment,
ahead of the grant. Returns the
resolved `AttentionItem`. `409` when the task is no longer blocked (another
caller already resolved it); `404` when the task does not exist.

| capability | REST, QUIC | gRPC, Unix | MCP | embedded, Go SDK | permission |
|---|---|---|---|---|---|
| list the inbox | `GET /api/v1/orchestrator/attention` | `SDLCService/ListAttention` | `quicbaas_orchestrator_attention_list` | `AttentionList` | `orchestrator:status`; on MCP `orchestrator:task_list` |
| resolve one item | `POST /api/v1/orchestrator/attention/{taskID}/resolve` | `SDLCService/ResolveAttention` | `quicbaas_orchestrator_attention_resolve` | `AttentionResolve` | `orchestrator:task_readmit` |

### Transports

The gRPC methods are on `SDLCService` because
the SDLC module serves the inbox. The gRPC list
carries the same paging fields and envelope, facets included; resolve records
the verified principal as the ruling's actor, never a request field.

### Go SDK

`sdk/go/client/orchestrator`, reached as `client.Orchestrator()`:

```go
page, err := client.Orchestrator().AttentionList(ctx, &orchestrator.AttentionListRequest{TenantID: tenant})
item, err := client.Orchestrator().AttentionResolve(ctx, &orchestrator.AttentionResolveRequest{
    TenantID: tenant, TaskID: taskID, Action: "approve_recommendation",
})
```

### TypeScript SDK

`client.orchestrator.listAttention(tenantID, page?)` /
`.resolveAttention(req)` (`sdk/typescript/src/interfaces.ts`; implemented on
the `rest`, `mcp` and `wails` transports; the others refuse). The desktop binding
(`OrchestratorBinding.AttentionList`) returns the full paged envelope
(`items`/`total`/`facets`).
