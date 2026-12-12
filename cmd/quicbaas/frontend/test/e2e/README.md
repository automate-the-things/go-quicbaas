# Web UI end-to-end tests

These Playwright specs drive the web UI against a real `quicbaasd`. `playwright.config.ts` defines two projects: `chromium-no-backend` runs every spec except `session_lifecycle.spec.ts`, and `chromium-acp` runs `session_lifecycle.spec.ts` only, because it needs an ACP backend.

## Coverage matrix

One row per route name in `src/stores/router.svelte.ts` (`RouteName`). Alias paths that resolve to the same route name are listed in that route's "Hash paths" cell and have no row of their own. `test/e2eCoverageMatrix.test.ts` fails when a route name has no row, when a row names something that is not a route name, or when a row names a spec file that does not exist.

`test/e2eNoRouteMocks.test.ts` fails when a file under `test/e2e/` intercepts the server (Playwright route or fulfill calls); no file is exempt.

Flow words: render, list, create, edit, delete, detail, error (validation or failure state), gated (the capability-gated state), nav (links and navigation).

<!-- coverage-matrix:start -->
| Route | Hash paths | Flows covered | Not yet covered | Specs |
| --- | --- | --- | --- | --- |
| `login` | `#/login` | render, nav (Sign in link), passkey login | error (failed login) | `register.spec.ts`, `bootstrap_activate.spec.ts` |
| `register` | `#/register` | render, create (registration begin), error (form validation, Try again) | none | `register.spec.ts` |
| `dashboard` | `#/`, `#/dashboard` | render, nav | error | `dashboard_layout.spec.ts`, `dashboard.spec.ts`, `light_theme_contrast.spec.ts` |
| `orchestration` | `#/orchestration` | render, list (counts and breakdowns), nav (All jobs, Fleet) | error | `orchestrator_dashboard_view.spec.ts`, `dashboard_layout.spec.ts`, `dashboard.spec.ts`, `sidebar_nav.spec.ts` |
| `jobs` | `#/jobs` | render, list, error (Start Job dialog validation), nav (row to detail) | create (starting a job), delete | `jobs_view.spec.ts`, `job_detail.spec.ts`, `dashboard.spec.ts`, `sidebar_nav.spec.ts` |
| `job-detail` | `#/jobs/:id` | detail, error (unknown id), nav (breadcrumb) | edit, delete | `job_detail.spec.ts` |
| `fleet` | `#/fleet` | render, list, nav (card to detail) | create (register or deploy a node) | `fleet_actions.spec.ts`, `fleet_disable.spec.ts`, `sidebar_nav.spec.ts`, `tenant_selector_layering.spec.ts` |
| `fleet-node` | `#/fleet/:id` | detail, edit (disable, enable), delete (remove), nav (back) | error | `fleet_actions.spec.ts`, `fleet_disable.spec.ts` |
| `sessions` | `#/sessions` | render, list (empty state), create (spawn, ACP project only), error (Spawn dialog validation) | delete | `session_attach.spec.ts`, `session_lifecycle.spec.ts`, `sidebar_nav.spec.ts` |
| `session-detail` | `#/sessions/:id` | detail, edit (prompt), delete (close); ACP project only | error | `session_lifecycle.spec.ts` |
| `tasks` | `#/tasks`, `#/tasks/` | render, list, create, edit (claim, complete), error (validation), nav (row to detail) | delete | `tasks_view.spec.ts`, `auto_spawn_task.spec.ts`, `sidebar_nav.spec.ts` |
| `task-detail` | `#/tasks/:id` | detail (pending, parked), error (unknown id), gated, nav (back) | edit, delete | `task_detail_view.spec.ts`, `attention_view.spec.ts`, `tasks_view.spec.ts` |
| `workflows` | `#/workflows` | render, create (wizard), delete | edit, detail, error | `workflows.spec.ts`, `workflows_create.spec.ts`, `subsystem_gating.spec.ts` |
| `events` | `#/events`, `#/live-events` | render, list (type filter), delete (clear) | error | `events_view.spec.ts`, `dashboard.spec.ts`, `sidebar_nav.spec.ts` |
| `cost` | `#/cost`, `#/cost-tracking` | render, list (report, ranges), gated | error | `cost_view.spec.ts`, `dashboard.spec.ts` |
| `kv` | `#/kv` | render, list, create (put), detail, delete | edit, error | `kv_roundtrip.spec.ts`, `data_surfaces.spec.ts`, `tenant_selector_layering.spec.ts` |
| `parameters` | `#/parameters` | render, list, create, detail, edit, delete, error (validation) | gated, tag search, export, import | `parameters_view.spec.ts` |
| `vectors` | `#/vectors` | render, list, create, detail (select), delete, error (validation), gated | edit | `vectors_view.spec.ts`, `data_surfaces.spec.ts`, `subsystem_gating.spec.ts` |
| `timeseries` | `#/timeseries` | render, list (query), create (write point), delete, error (validation), gated | edit | `timeseries_view.spec.ts`, `data_surfaces.spec.ts`, `subsystem_gating.spec.ts` |
| `objects` | `#/objects` | render, list (prefix filter), create (upload), detail (download), delete, error | edit | `objects_view.spec.ts`, `data_surfaces.spec.ts`, `bug_regressions.spec.ts` |
| `rag` | `#/rag` | render, create (Ingest dialog opens) | list, create (ingest), delete, error | `ai_async_surfaces.spec.ts`, `renderer_freeze_reproducer.spec.ts` |
| `embeddings` | `#/embeddings` | render | create (generate), error | `ai_async_surfaces.spec.ts`, `renderer_freeze_reproducer.spec.ts` |
| `messaging` | `#/messaging` | render, list (search), create, edit (publish), delete, error (validation), gated | detail | `messaging_view.spec.ts`, `ai_async_surfaces.spec.ts` |
| `scheduler` | `#/scheduler` | render, list (search), create, edit (pause, resume, run now), delete, error (validation), gated | detail | `scheduler_view.spec.ts`, `ai_async_surfaces.spec.ts` |
| `iam` | `#/iam`, `#/iam/users`, `#/iam/tenants`, `#/iam/roles`, `#/iam/policies` | render, list (users, tenants, roles, policies), create (invite user), edit (assign role) | delete, error | `iam_rbac.spec.ts`, `bug_regressions.spec.ts`, `security_surfaces.spec.ts` |
| `my-sessions` | `#/my-sessions` | none | list, detail, delete | none |
| `attestation` | `#/attestation` | none | list, create, delete | none |
| `oauth-apps` | `#/oauth-apps` | none | list, create, edit, delete | none |
| `identity-providers` | `#/identity-providers` | none | list, create, edit, delete | none |
| `policy-tester` | `#/policy-tester` | none | detail | none |
| `impersonation` | `#/impersonation` | none | list, create, delete | none |
| `iam-audit` | `#/iam-audit` | none | list, detail, delete | none |
| `kms` | `#/kms` | render, list, create, delete | edit (rotate), error | `kms_roundtrip.spec.ts`, `security_surfaces.spec.ts`, `bug_regressions.spec.ts` |
| `xkms-keys` | `#/xkms-keys` | none | list, generate, detail, versions, rotate, delete, encrypt, decrypt, sign, verify, certificates, ca cert, ca bundle, issue, sign csr, revoke, seal capability, seal, unseal, piv slots, piv cert, piv store, piv delete, piv key, piv csr, fido2 add credential, fido2 register, fido2 authenticate | none |
| `secrets` | `#/secrets` | render, list (masked), create, detail (fetch), delete | edit, error | `secrets_roundtrip.spec.ts`, `security_surfaces.spec.ts` |
| `certificates` | `#/certificates` | render, list, create (issue), delete (revoke), error (validation) | detail | `certificates_view.spec.ts` |
| `trust` | `#/trust` | render, list (root pool), error (AIA validation), nav (bootstrap link) | create (AIA import) | `trust_view.spec.ts` |
| `crypto` | `#/crypto` | render, create (hash, random, encrypt, decrypt), error (validation) | none | `crypto_view.spec.ts` |
| `dek` | `#/dek` | render, list, create, detail, edit (rotate), delete, error (validation) | none | `dek_view.spec.ts` |
| `dynamic-secrets` | `#/dynamic-secrets` | render, create (role or refusal), delete (role), error (validation) | list (leases), edit | `dynamic_secrets_view.spec.ts` |
| `barrier` | `#/barrier`, `#/seal` | render, detail (status matched to the daemon's barrier status), nav (#/seal alias) | edit (unseal; the shared e2e daemon is already unsealed), error | `barrier.spec.ts`, `security_surfaces.spec.ts`, `tenant_barrier.spec.ts` |
| `tenant-barrier` | `#/tenant-barrier` | render, detail (status), create (init), nav | error | `tenant_barrier.spec.ts` |
| `ceremony` | `#/ceremony` | render, list (officers, matched to the daemon's answer), create (enroll request sent to the daemon) | error | `ceremony.spec.ts`, `security_surfaces.spec.ts` |
| `bootstrap` | `#/bootstrap` | render, create (submit request sent to the daemon), nav | error | `bootstrap.spec.ts`, `security_surfaces.spec.ts`, `trust_view.spec.ts` |
| `ssh-keys` | `#/ssh-keys`, `#/sshkeys` | render, list, create (generate), delete, detail (known hosts) | create (import), error | `ssh_generate.spec.ts`, `ssh_keys.spec.ts` |
| `inference` | `#/inference` | render, error (prompt validation); nothing is sent | create (run inference) | `inference_view.spec.ts`, `inference_no_provider.spec.ts` |
| `agents` | `#/agents` | none | list, create, edit, delete, used-by, pool list, pool create, pool edit, pool delete, pool used-by | none |
| `prompts` | `#/prompts` | none | list, detail, edit, history, diff, rollback, reset | none |
| `projects` | `#/projects` | render, create (dialog and validation) | create (saved project), edit, delete | `projects.spec.ts`, `ref_picker_ssh_key.spec.ts`, `ref_picker_secret_create.spec.ts` |
| `accounts` | `#/accounts` | render, list (search), create, edit (set default, revoke), detail (usage), delete, error (validation) | none | `accounts_view.spec.ts` |
| `attention` | `#/attention` | render, list (filter), edit (answer, close), error (validation), nav (to task) | none | `attention_view.spec.ts` |
| `cluster` | `#/cluster` | render, detail (mode, node, shards) | error | `cluster_view.spec.ts`, `bug_regressions.spec.ts`, `light_theme_contrast.spec.ts` |
| `nodes` | `#/nodes` | render, list (rows, shard leaders and Total matched to the daemon's GET /api/v1/cluster/nodes), nav | list with several members (the shared e2e daemon is a single node; covered by NodesView.test.ts) | `nodes_view.spec.ts` |
| `backup` | `#/backup` | render, list, create (full backup), detail (verify), edit (restore after the confirm dialog), delete, gated, nav (sidebar entry not marked soon) | error (a failed create or restore) | `backup_view.spec.ts` |
| `invite-activate` | `#/invite/:tenant/:token` | render, detail (invite metadata), create (passkey registration), error (invalid token) | none | `bootstrap_activate.spec.ts` |
| `connection` | `#/connection` | none | render (read-only transport and daemon address) | none |
| `not-found` | any unmapped path | an unmapped hash does not render the activation view | render (the not-found view itself) | `bootstrap_activate.spec.ts` |
<!-- coverage-matrix:end -->
