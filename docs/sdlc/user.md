# SDLC — User guide

> **Status: NORMATIVE** · Last verified: 2026-12-23
> Binding a project to a forge, following one issue to a merged pull request,
> and unblocking the factory from the attention inbox. Every verb is in
> [cli.md](cli.md); the design is [architecture.md](architecture.md).

The examples use placeholders: the project `example-app`, the tenant `acme`, the
forge `git.example.com` and the node `quicbaas.example.com`.

## Bind a project and follow one issue

The SDLC module turns a labelled forge issue into a branch, a pull request, a
review and a merge. Do these steps in this order on a live node.

1. **Register the project** (once), with its repository, default branch,
   commit identity, signing key, the repositories the worker reads beside it,
   and the number of issues that may run at once. Set no `default_workflow`: an
   `sdlc` job has none, and `bind` turns autonomy on for you.

   ```
   quicbaas project create --tenant acme --name example-app \
     --git-repo ssh://git@git.example.com/example/example-app.git \
     --git-branch main \
     --git-author-name factory-bot --git-author-email factory-bot@example.com \
     --git-signing --git-signing-key example-app-signing \
     --context-repo name=conventions,url=https://git.example.com/example/conventions,ref=main \
     --workspace-path /var/lib/quicbaas/projects/example-app \
     --max-concurrency 1
   ```

   - `--git-signing` is the switch and `--git-signing-key` is the key. Naming
     the key alone leaves signing off, and `bind` then refuses the project
     because its commits would be unsigned.
   - `--workspace-path` is the directory the worker's checkout is mounted from.
     Without one the first attempt is refused with `project <project-id> has no
     workspace for its worker's checkout`. Give an absolute directory under a
     root listed in `orchestration.sandbox.allowed_mount_roots`.
   - The context repositories are cloned by the worker's container, beside the
     project (`/workspace/conventions` next to `/workspace/example-app`), with
     the project's credentials. Register each by its `https://` URL, cloned with
     the forge token, or by an `ssh://` URL on the project's own ssh host, whose
     host key the binding pins. `bind` refuses an `http://` context repository
     and an ssh one on any other host, and names it. The same check runs each
     time a worker's workspace is opened; a repository that fails it then parks
     the task for an operator.
   - `--autonomous` sets the autonomy switch by hand for a project that is not
     going to be bound; see
     [Autonomous projects](../orchestration/autonomy-and-dispatch.md#autonomous-projects--the-switch-the-dispatcher-and-the-workers-workspace).

2. **Store the forge token and webhook secret** in the tenant's secrets
   (`quicbaas secrets put <path>`), then **bind**:

   ```
   quicbaas sdlc bind <project-id> --tenant acme --file example-app-binding.yaml
   ```

   ```yaml
   # example-app-binding.yaml
   forge:
     type: gitea                                # gitea | github | gitlab
     base_url: https://git.example.com/api/v1   # the API ROOT, version segment included
     owner: example
     repo: example-app
     trigger_label: task:ready
     labels: {in_progress: factory:in-progress, in_review: factory:in-review,
              merged: factory:merged, blocked: factory:blocked,
              needs_info: factory:needs-info, escalated: factory:escalated}
     token_secret_ref: sdlc/forge/example-app/token
     webhook_secret_ref: sdlc/webhook/example-app
     ssh_host_key: ssh-ed25519 AAAAC3Nza...
                                # the forge's OWN host key, from
                                # `ssh-keyscan -t ed25519 -p <port> <host>`
                                # with the leading host field dropped.
                                # Required when git.repo_url is ssh://
   strategy: github-flow               # github-flow | trunk-based | gitflow
   worker:
     agent_id: claude-coder            # an Agent of the tenant, or an agent pool
   verification: [make build, make test, make lint]
   review:
     required_approvals: 1
     require_independent_reviewer: true
     require_green_checks: true
     reviewers: {codex: openai}
   max_review_rounds: 3
   open_pr_cap: 3        # required, no default: non-draft open PRs allowed
   ```

   - The Agent named by `worker.agent_id` carries the backend, model and image.
     See [Agents](../software-factory/agents.md).
   - `base_url` is the forge's **API root**, not the site origin: `/api/v1` for
     Gitea, `/api/v4` for GitLab, `/api/v3` on a GitHub Enterprise Server. Only
     `github` may leave it empty, which means `https://api.github.com`. A site
     origin alone passes the bind and then every forge call answers 404.
   - `ssh_host_key` is what the worker's ssh verifies the forge against. See
     [engineering.md](engineering.md#ssh_host_key--the-forge-is-pinned-never-learned).

   Bind refuses a project whose repository host or signing policy the pipeline
   could not deliver, and a strategy or forge this build does not carry. Each
   refusal names what is available. Bind registers no workflow; the one thing it
   sets on the project is `autonomous: true`. To stage a project before it takes
   work, bind with `--paused`, which leaves autonomy as it is, then turn it on
   with `quicbaas project update <project-id> --autonomous`.

   **Bind also onboards the repository.** It creates, on the forge, the webhook
   that delivers to this node and each declared label the repository does not
   have. It commits nothing to the repository, it can be run again safely, and it
   never renames, recolours or removes an existing label. The webhook points at
   the node's `sdlc.webhook.public_url`.

   Check it, and repair it:

   ```
   quicbaas sdlc conformance <project-id> --tenant acme   # reports; exits non-zero when not conformant
   quicbaas sdlc onboard <project-id> --tenant acme       # repairs what provisioning can
   ```

   `conformance` changes nothing. It names each problem with its fix: a missing,
   disabled or misdirected webhook; a label the repository does not define; an
   orchestration workflow still committed to the repository; a protected branch
   that does not require the status contexts QuicBaaS writes. See
   [architecture.md](architecture.md#onboarding-a-repository).

   **The next repository is one command.** Once one project is bound the way
   you want, onboard another repository like it:

   ```
   quicbaas sdlc project onboard --repo example-lib --like <project-id> --paused --tenant acme
   ```

   It creates the project, the webhook secret and the binding from the
   template's, provisions the forge, and reports each step as `created`,
   `unchanged` or `finding`. It does not store the repository's forge token
   (`sdlc/forge/<repo>/token`) or import its SSH signing key
   (`agent-<repo>-signing`): each missing one is a finding with its remedy, and
   the steps after it wait. Put them in place and run the same command again;
   what already exists is left alone. It exits non-zero until no step is a
   finding, a branch protection gap included. See
   [api.md](api.md#post-apiv1sdlcreposrepoonboarding).

   To prove the repository builds before it takes work, add `--preflight`. The
   project binds paused, and the binding's verification commands run once on the
   default branch inside the worker image, with no agent turn. If every command
   passes, autonomy switches on. If one fails, autonomy stays off and the
   `preflight` finding shows each failing command and its failing lines; fix the
   default branch or the worker image and run the command again. A project with no
   verification commands is bound as usual. The command waits for the preflight to
   finish.

3. **Check the webhook** if the node has no `sdlc.webhook.public_url`: point the
   forge's webhook at `POST /api/v1/sdlc/webhook/<project-id>` with the same
   secret. The webhook only makes the factory faster; the poller also sweeps the
   issues every `orchestration.sweep_interval`.

4. **Label an issue** with the binding's trigger label (`task:ready`).

5. **Follow it**:

   ```
   quicbaas orchestrator task list --project <project-id>      # the task: source forge_issue owner/repo#n, runner sdlc, spawned_job_id
   quicbaas orchestrator job status <job-id>                    # initializing → executing → validating → reviewing → completing
   quicbaas orchestrator sessions                               # the worker's session
   quicbaas sdlc delivery <task-id>                             # branch, head, pull request, reviews, checks
   quicbaas sdlc conformance <project-id>                       # is the forge still configured for this node?
   ```

   The issue shows the display labels move (`in_progress` → `in_review` →
   `merged`); the pull request and head appear as the task's artifacts.

   A second labelled issue past `max_concurrency` becomes a task that stays
   `pending`, with `dispatch_reason` saying `project at capacity: 1 of 1
   concurrent jobs are running`. It starts on its own when the first job ends.

6. **When the task stops**, the issue gets one comment naming the outcome and
   the evidence, and its label moves off `in_progress`. The comment's
   `**Outcome:**` line says which ending it was. The endings an operator meets
   most are `escalated` (review did not converge), `needs_info`, `blocked` (an
   environment fault, or a condition the task waits on), `abandoned` (the node
   died with no attempts left) and `exhausted` (the budget is spent). The full
   table, with the endings a readmit can undo, is in
   [architecture.md](architecture.md#outcomes-every-way-a-task-stops-and-what-reaches-the-issue).

   A park also says **Unblocks when** and **Cleared by** (see
   [the block lifecycle](architecture.md#the-block-lifecycle)):

   - **Cleared by the owner / an operator** — answer on the issue, then
     `quicbaas orchestrator task readmit <task-id>`. The label is cleared, and
     the next attempt continues the branch and reads the discussion.
   - **Cleared by the Software Factory's own sweep** — nothing to do. The
     condition (`pipeline_green`, `forge_issue_state`) is checked on every sweep
     and the task returns to the queue on its own. The exception is a task whose
     attempt budget is spent: the comment says so, and it needs a fresh issue or
     a raised budget.

   An issue still carrying `in_progress` with no comment means the daemon could
   not reach the forge. Look in the daemon log for `was not surfaced`, or, for a
   park the run itself decided, `the park reason did not reach issue`.

   **When the worker changed nothing**, the job record says why. Every turn is on
   the job as an `sdlc:agent_turn` event that carries the reply:

   ```
   quicbaas orchestrator job status <job-id>    # sdlc:agent_turn — attempt, elapsed, tool_uses, outcome, the reply
   ```

   | outcome | what it means | what to do |
   |---|---|---|
   | `question` / `owner_ruling` | the worker declared a stop; the task is parked `needs_info` under an `owner_ruling` condition and its question is the issue comment | answer on the issue, then `task readmit` |
   | `environment` | the worker could not work in its container; the task is blocked under an `operator_repair` condition | fix the workspace, image or network, then `task readmit` |
   | `unreadable` | the worker declared a stop with a code this build does not know; the task is blocked as for `environment` | read the reply on the event; the charter and the binary do not match |
   | `silent` | the worker answered with no text; the prompt is asked again | if it repeats, look at the backend and the container |
   | `non_answer` | the reply did not address the prompt; the prompt is asked again | if it repeats, read the reply on the event |
   | `claimed_work` | the worker reported edits on a tree it did not touch; the attempt is charged as a failure of the work | read the reply; usually the worker worked outside the checkout |
   | `satisfied` | the change was already in the base; the task concludes | nothing |

   The sweep reports the parked ones and does not release them: the readmission
   is yours to make once you have answered.

   If the task is out of budget and the fix is elsewhere, such as a broken
   account, fix that and re-apply the trigger label to the issue. A task that
   spent its budget is finished, so the next sweep adopts a fresh task and records
   the spent one in `metadata.predecessor_task`.

   If the task should not have been adopted at all,
   `quicbaas orchestrator task delete <task-id>` removes it and releases the
   issue, so a later sweep can adopt it again. It is refused while a job holds a
   live lease on the task: cancel the job first.

7. **If the daemon dies mid-attempt**, no action is needed. A standalone node
   resumes its own interrupted job when it restarts, on the same branch. In a
   cluster the lease reaper (`orchestration.reap_lease_ttl`) concludes the dead
   node's job on a later sweep and requeues the task under its budget; the next
   attempt continues the pushed branch. The worker's checkout went away with its
   container, so there is nothing to clean up.

## Unblocking the factory: the attention inbox

The attention inbox lists, in one place, every task the factory has parked and
every fault in the factory's own operation, across all projects of a tenant.

```bash
# Every parked task and environmental alert of the tenant, paged and
# faceted by project and kind.
curl -s "https://quicbaas.example.com/api/v1/orchestrator/attention?tenant_id=<tenant>" \
  --cert agent.crt --key agent.key --cacert ca-chain.crt | jq .

# Apply a ruling: the comment is posted to the forge issue first, then the
# task moves.
curl -s -X POST \
  "https://quicbaas.example.com/api/v1/orchestrator/attention/<task-id>/resolve?tenant_id=<tenant>" \
  -d '{"action": "approve_recommendation"}' \
  --cert agent.crt --key agent.key --cacert ca-chain.crt
```

`action` is one of:

| action | what it does |
|---|---|
| `approve_recommendation` | posts the worker's own recommendation as the ruling, verbatim, and readmits the task |
| `answer` | posts the operator's own free text (`"answer": "…"`) as the ruling and readmits the task |
| `allow_another_round` | grants one more review round beyond the project's `max_review_rounds` for this task only, then readmits it; optional `"answer": "…"` scopes the round and is posted in the same ruling comment. A task takes at most five extra rounds; one stopped before its branch was cut has none to extend, so use `readmit` |
| `close_as_done` | takes the park labels off the forge issue, closes it and completes the task **without** readmitting it — no further work is needed. An optional `answer` is posted as the evidence |
| `readmit` | posts a minimal comment and readmits the task, for a condition already satisfied outside the forge |
| `note` | posts the operator's free text (`"answer": "…"`) and leaves the task where it is — a partial ruling, context, or a decision recorded on a parked project. It is the one action that also reaches a **live** task (pending, claimed or in progress): a scope change for queued or running work lands on the issue, and the worker re-reads the issue's discussion at its next dispatch |

Every action comments first and moves the task second.

Every action that readmits also **hands the issue back to the factory** before
the task moves: the trigger label goes on and every park label comes off — the
binding's `needs_info`, `escalated` and `blocked` labels and the portfolio hold
`task:blocked`. The readmitted task's first turn reads the issue again, so the
worker sees the ruling.

### Every waiting issue has a parked task

The inbox is built from parked tasks, so every issue that waits on a person has
one. An open issue that carries a park label and no trigger label is adopted as a
task that is already parked: its kind is `needs_info`, `escalated` or `blocked`
after its label, its condition is `owner_ruling`, and its question is triage's
last verdict. An issue whose task is still live adopts nothing; one whose task
ended gets a fresh parked task. A parked task uses no adoption slot, because it
runs nothing until someone rules.

`close_as_done` is the one path from `blocked` straight to `completed`. A
worker's own completion report for a task that is parked is refused.

### Answering on the issue: automatic readmission

You do not have to use the inbox or the API to unblock a task. A task parked
`needs_info` or `escalated`, or on an `owner_ruling` condition, is **readmitted
automatically when an authorized ruler comments on its issue** after the park:

- **Who rules:** the repository's owner account; the binding's `rulers`, each
  checked at bind time to be the owner or a collaborator; and the node's
  `sdlc.rulers` — `sdlc.rulers.tenants.<tenant>` when the tenant has an entry,
  else `sdlc.rulers.default`. When neither is set, the built-in default is the
  login `company-agent`; set `sdlc.rulers.default` to your own list, or to an
  empty list for none. A binding can only add rulers; a tenant entry replaces the
  node default for that tenant. Agents, workers, reviewers and the task's own bot
  do not rule, and neither does any comment that carries the factory's
  `<!-- quicbaas-sdlc:… -->` marker.
- **When:** at once, when the project's webhook delivers the comment. The unblock
  sweep reads the same comments every 10 minutes, so a missed delivery costs at
  most one sweep.
- **Audit:** each readmission records an `owner_ruling:<comment-id>` artifact on
  the task, naming the ruler, the comment and the issue. One comment readmits a
  task once. A task that parks again later waits for a new ruling.

### Environmental alerts

The listing also reports facts about the factory itself:

| kind | what it means | what to do |
|---|---|---|
| `agent_offline` | the engine has not heard from a fleet node | repair or remove the agent |
| `account_error` | the last refresh of a pooled provider credential failed | rotate the credential |
| `barrier_sealed` | your tenant's own storage barrier is initialized and sealed; a tenant under the system barrier is never reported | unseal the barrier |
| `project_idle` | an autonomous project has parked work and nothing pending or in progress | rule on the project's parked items |

These have no `resolve` action, because the fix is outside the inbox. The full
request and response shapes are in [api.md](api.md#attention-inbox).

### Adopting an issue no task holds

The inbox and `task readmit` act on a **blocked** task. An issue that no live
task holds — its task completed while its pull request was still open, or triage
holds it with no task at all — is handed back with **adopt**:

```bash
quicbaas sdlc adopt example-lib 141 --pull-request 194 --ruling "Land #194 as it stands."
```

Adoption creates the `forge_issue` task for the issue, takes every hold off the
issue (needs-info, escalated, blocked, the portfolio hold), puts the trigger label
on, and posts the ruling, which is also added to the task's contract. It replaces
a finished task that held the issue. It is refused with 409 while a live task
holds it: readmit that one instead.

**Name the pull request by number** to resume it: the task then works on the pull
request's own head branch and base. Without `--pull-request` the strategy plans a
branch as usual.

A forge write that fails after the task exists answers 502 naming the task, which
runs regardless. The other forms of the verb are in [api.md](api.md).
