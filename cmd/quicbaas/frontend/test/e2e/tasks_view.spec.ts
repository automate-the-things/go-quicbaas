/**
 * tasks_view.spec.ts
 *
 * Operational tests for Orchestrator > Tasks (#/tasks, the list) against a
 * real daemon. The task is created through the view's own dialog; nothing is
 * mocked. afterAll removes every task with the test subject through REST.
 *
 * Tests (run serially):
 *  1. Probe + renders — GET /api/v1/orchestrator/tasks answers 2xx; the view
 *     shows the "Tasks" title, "Create new task" and both layout buttons. A
 *     503 (orchestrator unavailable) asserts the DataTable load alert and
 *     records a `gated` annotation; every later test returns after the same
 *     assertion.
 *  2. Error state — "Create Task" with an empty subject shows
 *     "Subject is required." inside the "Create task" dialog.
 *  3. Create — subject, team and description; the dialog closes and the toast
 *     `Task "<subject>" created` shows. A "Failed to create task:" refusal is
 *     asserted in the dialog and annotated `refused`; the row tests return.
 *  4. Search — "Search tasks" narrows to the row; an unmatched string shows
 *     "No tasks match the current filter.".
 *  5. Claim — "Task claimed" and the Complete button appears, or
 *     "Claim failed:" (annotated `refused`).
 *     Both refusals count only when the daemon answered the request the
 *     click sent (POST /api/v1/orchestrator/tasks, POST
 *     /api/v1/orchestrator/tasks/{id}/claim) 503 "orchestrator service not
 *     available" and the view shows that message (fixtures/refusal.ts); success needs a 2xx answer.
 *  6. Complete — "Task marked complete".
 *  7. Kanban — the card shows under "Kanban layout"; back to "Table layout".
 *  8. Open — clicking the row routes to #/tasks/<id> with the "Task" heading.
 *
 * Verified selectors (cmd/quicbaas/frontend/src/views/orchestrator/TasksView.svelte):
 *  - Title / subtitle:   PageHeader "Tasks", "N tasks"                 (line 336)
 *  - Header buttons:     aria-label "Create new task" (348), "Table layout" (358),
 *                        "Kanban layout" (366)
 *  - Table search:       searchLabel "Search tasks"                    (line 392)
 *  - No match:           "No tasks match the current filter."          (line 261)
 *  - Rows:               role=button aria-label "Open task <subject>"  (line 417)
 *  - Row actions:        "Claim task <subject>" (525), "Complete task <subject>" (540)
 *  - Toasts:             "Task claimed" (301), "Claim failed: ..." (305),
 *                        "Task marked complete" (321), "Complete failed: ..." (325)
 *  - Kanban cards:       role=button aria-label "Open task <subject>"  (594-601)
 * CreateTaskDialog.svelte (src/components/orchestrator):
 *  - Dialog:             <dialog aria-label="Create task">             (114-118)
 *  - Inputs:             #ct-subject (135), #ct-team (150), #ct-desc (165)
 *  - Error:              .alert.alert-error in the dialog              (284-287)
 *                        "Subject is required." (76), "Failed to create task: ..." (105)
 *  - Submit:             "Create Task" (auto-spawn off)                (line 307)
 *  - Success toast:      Task "<subject>" created                      (line 99)
 * Shared DataTable.svelte (src/components/core): search data-testid
 *  "data-table-search" (546-548), load error role=alert (564), no-match
 *  data-testid "data-table-no-match" (643-644).
 *
 * REST endpoints:
 *  GET    /api/v1/orchestrator/tasks?tenant_id=<factory tenant>        (probe, cleanup lookup)
 *  DELETE /api/v1/orchestrator/tasks/{id}?tenant_id=<factory tenant>    (cleanup)
 *
 * Decompose is never clicked (it may dispatch work); auto-spawn stays off.
 */

import { test, expect, type Page } from '@playwright/test';
import { serverBase, factoryAuthFetch } from './fixtures/_http.ts';
import { FACTORY_STORAGE_STATE, factoryTenantID } from './fixtures/auth.ts';
import { respondsTo, expectDaemonRefusal, expectDaemonSuccess, ORCHESTRATOR_UNAVAILABLE } from './fixtures/refusal.ts';

test.use({ ignoreHTTPSErrors: true, storageState: FACTORY_STORAGE_STATE });

// ---------------------------------------------------------------------------
// Navigation helpers
// ---------------------------------------------------------------------------

async function gotoTasks(page: Page, hash = '#/tasks'): Promise<void> {
  await page.goto('./', { waitUntil: 'networkidle' });
  await page.evaluate((h) => { window.location.hash = h; }, hash);
  await page.waitForLoadState('networkidle');
  await expect(page.locator('.loading.loading-spinner')).toHaveCount(0, { timeout: 10_000 });
}

// ---------------------------------------------------------------------------
// Shared test state
// ---------------------------------------------------------------------------

const TS = Date.now();
const SUBJECT = `e2e-tasks-${TS}`;
const DESCRIPTION = `e2e description ${TS}`;
const TASKS_URL = `${serverBase()}/api/v1/orchestrator/tasks`;

// null = not probed yet; true = the orchestrator answered 503.
let gated: boolean | null = null;
// true once the server refused the create; the row tests return early.
let refused = false;
// true once the claim was refused; the complete step returns early.
let claimRefused = false;

async function probeTasks(): Promise<boolean> {
  if (gated !== null) return gated;
  const resp = await factoryAuthFetch(`${TASKS_URL}?tenant_id=${factoryTenantID()}`);
  if (resp.status === 503) {
    gated = true;
  } else if (resp.ok) {
    gated = false;
  } else {
    const body = await resp.text().catch(() => '');
    throw new Error(`GET orchestrator/tasks answered ${resp.status}: ${body}`);
  }
  return gated;
}

async function assertGatedState(page: Page): Promise<void> {
  await gotoTasks(page);
  await expect(page.locator('.alert.alert-error[role="alert"]').first()).toBeVisible();
}

function row(page: Page) {
  return page.getByRole('button', { name: `Open task ${SUBJECT}`, exact: true });
}

async function cleanupTasks(): Promise<void> {
  try {
    const resp = await factoryAuthFetch(`${TASKS_URL}?tenant_id=${factoryTenantID()}`);
    if (!resp.ok) return;
    const body = (await resp.json()) as { tasks?: Array<{ id?: string; subject?: string }> } | Array<{ id?: string; subject?: string }>;
    const tasks = Array.isArray(body) ? body : (body.tasks ?? []);
    for (const t of tasks) {
      if (t.subject !== SUBJECT || !t.id) continue;
      const del = await factoryAuthFetch(
        `${TASKS_URL}/${encodeURIComponent(t.id)}?tenant_id=${factoryTenantID()}`,
        { method: 'DELETE' },
      );
      if (!del.ok && del.status !== 404) {
        console.warn(`afterAll: delete task ${t.id} answered ${del.status}`);
      }
    }
  } catch (err) {
    console.warn(`afterAll: task cleanup failed: ${String(err)}`);
  }
}

// ---------------------------------------------------------------------------
// Tests
// ---------------------------------------------------------------------------

test.describe.serial('Orchestrator > Tasks — create, search, claim, complete and open a task', () => {

  test.afterAll(async () => {
    await cleanupTasks();
  });

  test('1. The Tasks view renders its title and header buttons (or the gated state)', async ({ page }) => {
    if (await probeTasks()) {
      await assertGatedState(page);
      test.info().annotations.push({
        type: 'gated',
        description: 'GET /api/v1/orchestrator/tasks answered 503: the orchestrator is unavailable; the view shows its load alert.',
      });
      return;
    }
    await gotoTasks(page);
    await expect(page.getByRole('heading', { name: 'Tasks', exact: true })).toBeVisible();
    await expect(page.getByRole('button', { name: 'Create new task', exact: true })).toBeVisible();
    await expect(page.getByRole('button', { name: 'Table layout', exact: true })).toBeVisible();
    await expect(page.getByRole('button', { name: 'Kanban layout', exact: true })).toBeVisible();
  });

  test('2. Create Task with an empty subject shows Subject is required.', async ({ page }) => {
    if (await probeTasks()) { await assertGatedState(page); return; }
    await gotoTasks(page);
    await page.getByRole('button', { name: 'Create new task', exact: true }).click();
    const dialog = page.getByRole('dialog', { name: 'Create task' });
    await expect(dialog).toBeVisible();
    await dialog.locator('#ct-subject').fill('');
    await dialog.getByRole('button', { name: 'Create Task', exact: true }).click();
    await expect(dialog.locator('.alert.alert-error')).toContainText('Subject is required.');
  });

  test('3. Creating a task closes the dialog and shows the created toast (or the refusal)', async ({ page }) => {
    if (await probeTasks()) { await assertGatedState(page); return; }
    await gotoTasks(page);
    await page.getByRole('button', { name: 'Create new task', exact: true }).click();
    const dialog = page.getByRole('dialog', { name: 'Create task' });
    await expect(dialog).toBeVisible();
    await dialog.locator('#ct-subject').fill(SUBJECT);
    await dialog.locator('#ct-team').fill('e2e');
    await dialog.locator('#ct-desc').fill(DESCRIPTION);
    const answer = page.waitForResponse(respondsTo('POST', '/api/v1/orchestrator/tasks'));
    await dialog.getByRole('button', { name: 'Create Task', exact: true }).click();
    const resp = await answer;

    const created = page.getByText(`Task "${SUBJECT}" created`);
    const failure = dialog.locator('.alert.alert-error', { hasText: 'Failed to create task:' });
    await expect(created.or(failure).first()).toBeVisible();
    if (await failure.isVisible()) {
      const message = await expectDaemonRefusal(resp, failure, ORCHESTRATOR_UNAVAILABLE);
      refused = true;
      test.info().annotations.push({
        type: 'refused',
        description: `The server refused the create: ${message}`,
      });
      return;
    }
    expectDaemonSuccess(resp);
    await expect(dialog).toBeHidden();
    await expect(created).toBeVisible();
  });

  test('4. Search narrows to the task and an unmatched string shows the no-match text', async ({ page }) => {
    if (await probeTasks()) { await assertGatedState(page); return; }
    if (refused) return;
    await gotoTasks(page);
    const search = page.getByTestId('data-table-search');
    await search.fill(SUBJECT);
    await expect(row(page)).toBeVisible();
    await search.fill(`no-such-task-${TS}`);
    await expect(page.getByTestId('data-table-no-match')).toContainText('No tasks match the current filter.');
    await search.fill('');
    await expect(page.getByTestId('data-table-no-match')).toHaveCount(0);
  });

  test('5. Claim marks the task claimed and offers Complete (or shows the refusal)', async ({ page }) => {
    if (await probeTasks()) { await assertGatedState(page); return; }
    if (refused) return;
    await gotoTasks(page);
    await page.getByTestId('data-table-search').fill(SUBJECT);
    const answer = page.waitForResponse(respondsTo('POST', /^\/api\/v1\/orchestrator\/tasks\/[^/]+\/claim$/));
    await page.getByRole('button', { name: `Claim task ${SUBJECT}`, exact: true }).click();
    const resp = await answer;

    const claimed = page.getByText('Task claimed', { exact: true });
    const failed = page.getByText(/^Claim failed:/);
    await expect(claimed.or(failed).first()).toBeVisible();
    if (await failed.isVisible()) {
      const message = await expectDaemonRefusal(resp, failed, ORCHESTRATOR_UNAVAILABLE);
      claimRefused = true;
      test.info().annotations.push({
        type: 'refused',
        description: `The server refused the claim: ${message}`,
      });
      return;
    }
    expectDaemonSuccess(resp);
    await expect(page.getByRole('button', { name: `Complete task ${SUBJECT}`, exact: true })).toBeVisible();
  });

  test('6. Complete marks the claimed task complete', async ({ page }) => {
    if (await probeTasks()) { await assertGatedState(page); return; }
    if (refused || claimRefused) return;
    await gotoTasks(page);
    await page.getByTestId('data-table-search').fill(SUBJECT);
    await page.getByRole('button', { name: `Complete task ${SUBJECT}`, exact: true }).click();
    await expect(page.getByText('Task marked complete', { exact: true })).toBeVisible();
  });

  test('7. The Kanban layout shows the task card and Table layout switches back', async ({ page }) => {
    if (await probeTasks()) { await assertGatedState(page); return; }
    if (refused) return;
    await gotoTasks(page);
    await page.getByRole('button', { name: 'Kanban layout', exact: true }).click();
    await expect(row(page)).toBeVisible();
    await page.getByRole('button', { name: 'Table layout', exact: true }).click();
    await expect(page.getByTestId('data-table-search')).toBeVisible();
  });

  test('8. Clicking the task row opens its detail view', async ({ page }) => {
    if (await probeTasks()) { await assertGatedState(page); return; }
    if (refused) return;
    await gotoTasks(page);
    await page.getByTestId('data-table-search').fill(SUBJECT);
    await row(page).click();
    await expect.poll(() => page.evaluate(() => window.location.hash)).toMatch(/^#\/tasks\/[^/?]+/);
    await expect(page.getByRole('heading', { name: 'Task', exact: true })).toBeVisible();
  });
});
