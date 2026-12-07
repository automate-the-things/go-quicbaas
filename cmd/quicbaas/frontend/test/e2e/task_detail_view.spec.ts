/**
 * task_detail_view.spec.ts
 *
 * Operational tests for Orchestrator > Task detail (#/tasks/:id) against a
 * real daemon. A pending and a parked task are seeded through REST; nothing is
 * mocked.
 *
 * Tests (run serially):
 *  1. Probe + pending detail — GET /api/v1/orchestrator/tasks answers 2xx;
 *     #/tasks/<id> shows the "Task" title with the subject as subtitle, the
 *     "pending" status badge, the id, the empty jobs and pull-request panels,
 *     and the description under "Description". A 503 (orchestrator
 *     unavailable) asserts the not-found text or the load alert and records a
 *     `gated` annotation; every later test returns after the same assertion.
 *  2. Raw JSON — "Raw Task State (debug)" sets aria-expanded="true" and the
 *     panel holds the task id.
 *  3. Parked task — the "Waiting on a person" status box with the park message
 *     and the "blocked" status badge.
 *  4. Back — "Back to tasks" routes to #/tasks with no id segment.
 *  5. Not found (error state) — an unknown id shows "Task not found or not yet
 *     loaded." and "Back to Tasks", which routes to #/tasks.
 *
 * Verified selectors (cmd/quicbaas/frontend/src/views/orchestrator/TaskDetailView.svelte):
 *  - Load error:          .alert.alert-error role="alert"             (line 209)
 *  - Not found:           "Task not found or not yet loaded."         (line 214)
 *  - Not-found buttons:   "Back to Tasks" (219), aria-label "Reload task" (225)
 *  - Title / subtitle:    PageHeader h1 "Task", subtitle = subject    (line 236)
 *  - Header buttons:      aria-label "Back to tasks" (241), "Reload task" (250)
 *  - Status badge:        status text, "_" → " "                      (lines 266-270)
 *  - Task id:             mono span                                   (line 296)
 *  - Waiting box:         data-testid="waiting-on-person" role="status" (lines 300-304)
 *  - Jobs empty:          data-testid="jobs-empty"                    (line 456)
 *  - PRs empty:           data-testid="pull-requests-empty"           (line 495)
 *  - Description:         <details><summary>Description</summary>, description or
 *                         "No description recorded."                  (lines 521-527)
 *  - Raw JSON toggle:     "Raw Task State (debug)", aria-expanded, aria-controls (536-539)
 *  - Raw JSON panel:      #task-raw-json-panel                        (line 543)
 *
 * REST endpoints:
 *  GET    /api/v1/orchestrator/tasks?tenant_id=<factory tenant>        (probe)
 *  POST   /api/v1/orchestrator/tasks                          (seed; park: needs_info → blocked)
 *  DELETE /api/v1/orchestrator/tasks/{id}?tenant_id=<factory tenant>    (cleanup)
 *
 * Seeded tasks use team "e2e" and no auto-spawn, so no job is dispatched.
 */

import { test, expect, type Page } from '@playwright/test';
import { serverBase, factoryAuthFetch } from './fixtures/_http.ts';
import { FACTORY_STORAGE_STATE, factoryTenantID } from './fixtures/auth.ts';

test.use({ ignoreHTTPSErrors: true, storageState: FACTORY_STORAGE_STATE });

// ---------------------------------------------------------------------------
// Navigation helpers
// ---------------------------------------------------------------------------

async function gotoTaskDetail(page: Page, hash: string): Promise<void> {
  await page.goto('./', { waitUntil: 'networkidle' });
  await page.evaluate((h) => { window.location.hash = h; }, hash);
  await page.waitForLoadState('networkidle');
  await expect(page.locator('.loading.loading-spinner')).toHaveCount(0, { timeout: 10_000 });
}

// Opens a seeded task; a freshly created task may need one reload before the
// view's task list holds it.
async function openTask(page: Page, id: string): Promise<void> {
  await gotoTaskDetail(page, `#/tasks/${id}`);
  const notFound = page.getByText('Task not found or not yet loaded.');
  if (await notFound.isVisible()) {
    await page.getByRole('button', { name: 'Reload task' }).first().click();
    await page.waitForLoadState('networkidle');
  }
  await expect(page.getByRole('heading', { name: 'Task', exact: true })).toBeVisible();
}

// ---------------------------------------------------------------------------
// Shared test state
// ---------------------------------------------------------------------------

const TS = Date.now();
const SUBJECT = `e2e-task-${TS}`;
const DESCRIPTION = `e2e description ${TS}`;
const PARKED_SUBJECT = `e2e-task-parked-${TS}`;
const PARK_MESSAGE = 'e2e: waiting for a decision';
const TASKS_URL = `${serverBase()}/api/v1/orchestrator/tasks`;

let pendingID = '';
let parkedID = '';
// null = not probed yet; true = the orchestrator answered 503.
let gated: boolean | null = null;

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
  await gotoTaskDetail(page, `#/tasks/e2e-gated-${TS}`);
  await expect(
    page.getByText('Task not found or not yet loaded.').or(page.getByRole('alert')).first(),
  ).toBeVisible();
}

async function seedTask(fields: Record<string, unknown>): Promise<string> {
  const resp = await factoryAuthFetch(TASKS_URL, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ tenant_id: factoryTenantID(), team_name: 'e2e', ...fields }),
  });
  const text = await resp.text();
  expect(resp.status, `POST orchestrator/tasks for ${String(fields.subject)}: ${text}`).toBe(201);
  const body = JSON.parse(text) as { id?: string };
  expect(body.id, `created task has an id: ${text}`).toBeTruthy();
  return body.id as string;
}

async function deleteTask(id: string): Promise<void> {
  if (!id) return;
  try {
    const resp = await factoryAuthFetch(
      `${TASKS_URL}/${encodeURIComponent(id)}?tenant_id=${factoryTenantID()}`,
      { method: 'DELETE' },
    );
    if (!resp.ok && resp.status !== 404) {
      console.warn(`afterAll: delete task ${id} answered ${resp.status}`);
    }
  } catch (err) {
    console.warn(`afterAll: delete task ${id} failed: ${String(err)}`);
  }
}

// ---------------------------------------------------------------------------
// Tests
// ---------------------------------------------------------------------------

test.describe.serial('Orchestrator > Task detail — pending, parked and missing tasks', () => {

  test.beforeAll(async () => {
    if (await probeTasks()) return;
    pendingID = await seedTask({ subject: SUBJECT, description: DESCRIPTION });
    parkedID = await seedTask({
      subject: PARKED_SUBJECT,
      park: { kind: 'needs_info', message: PARK_MESSAGE },
    });
  });

  test.afterAll(async () => {
    await deleteTask(pendingID);
    await deleteTask(parkedID);
  });

  test('1. A pending task shows its subject, status, id, empty panels and description (or the gated state)', async ({ page }) => {
    if (await probeTasks()) {
      await assertGatedState(page);
      test.info().annotations.push({
        type: 'gated',
        description: 'GET /api/v1/orchestrator/tasks answered 503: the orchestrator is unavailable; the view shows its not-found or load-error state.',
      });
      return;
    }
    await openTask(page, pendingID);

    const title = page.getByRole('heading', { name: 'Task', exact: true });
    await expect(title.locator('xpath=following-sibling::p[1]')).toHaveText(SUBJECT);
    await expect(page.getByText('pending', { exact: true }).first()).toBeVisible();
    await expect(page.getByText(pendingID, { exact: true }).first()).toBeVisible();
    await expect(page.getByTestId('jobs-empty')).toBeVisible();
    await expect(page.getByTestId('pull-requests-empty')).toBeVisible();

    await page.locator('summary', { hasText: 'Description' }).click();
    await expect(page.locator('details pre', { hasText: DESCRIPTION })).toBeVisible();
  });

  test('2. Raw Task State expands and holds the task id', async ({ page }) => {
    if (await probeTasks()) { await assertGatedState(page); return; }
    await openTask(page, pendingID);

    const toggle = page.locator('[aria-controls="task-raw-json-panel"]');
    await expect(toggle).toHaveText(/Raw Task State \(debug\)/);
    await toggle.click();
    await expect(toggle).toHaveAttribute('aria-expanded', 'true');
    await expect(page.locator('#task-raw-json-panel')).toContainText(pendingID);
  });

  test('3. A parked task shows Waiting on a person with the park message and the blocked status', async ({ page }) => {
    if (await probeTasks()) { await assertGatedState(page); return; }
    await openTask(page, parkedID);

    const waiting = page.getByTestId('waiting-on-person');
    await expect(waiting).toBeVisible();
    await expect(waiting).toHaveAttribute('role', 'status');
    await expect(waiting).toContainText('Waiting on a person');
    await expect(waiting).toContainText(PARK_MESSAGE);
    await expect(page.getByText('blocked', { exact: true }).first()).toBeVisible();
  });

  test('4. Back to tasks routes to the task list', async ({ page }) => {
    if (await probeTasks()) { await assertGatedState(page); return; }
    await openTask(page, pendingID);

    await page.getByRole('button', { name: 'Back to tasks', exact: true }).click();
    await expect.poll(() => page.evaluate(() => window.location.hash)).toMatch(/^#\/tasks\/?(\?.*)?$/);
  });

  test('5. An unknown task id shows the not-found state and Back to Tasks returns to the list', async ({ page }) => {
    if (await probeTasks()) { await assertGatedState(page); return; }
    await gotoTaskDetail(page, `#/tasks/e2e-missing-${TS}`);

    await expect(page.getByText('Task not found or not yet loaded.')).toBeVisible();
    const back = page.getByRole('button', { name: 'Back to Tasks', exact: true });
    await expect(back).toBeVisible();
    await back.click();
    await expect.poll(() => page.evaluate(() => window.location.hash)).toMatch(/^#\/tasks\/?(\?.*)?$/);
  });
});
