/**
 * attention_view.spec.ts
 *
 * Operational tests for Orchestrator > Needs you (#/attention) against a real
 * daemon. Two parked tasks are seeded through REST; nothing is mocked.
 *
 * Tests (run serially; state builds across tests):
 *  The probe runs in beforeAll, before anything is seeded: it reads
 *  GET /api/v1/orchestrator/attention and then the task list
 *  (GET /api/v1/orchestrator/tasks). If either answers 503 nothing is seeded.
 *  1. Probe + render — both probe reads answer 2xx and the page shows the
 *     "Needs you" title, the refresh button, both filters and the count. A
 *     503 from either (inbox not wired, or orchestrator not running) asserts
 *     the header and the count and records a `gated` annotation; every later
 *     test returns after the same assertion.
 *  2. Cards — each seeded subject has a card with the "Needs info" badge and an
 *     age line; the empty state does not show.
 *  3. Kind filter — the parked-task kind keeps both cards.
 *  4. View task — card A's "View task" routes to #/tasks/<id A> and the Task
 *     detail subtitle is the subject; then back to #/attention.
 *  5. Answer error state — "Post answer" is disabled while the text is blank.
 *  6. Answer — posting an answer readmits task A: its card leaves the list and
 *     REST reports a status other than "blocked".
 *  7. Close as done — card B's close_as_done action removes card B.
 *  8. Refresh — after a refresh neither subject is listed.
 *
 * Verified selectors (cmd/quicbaas/frontend/src/views/orchestrator/AttentionView.svelte):
 *  - Title:            PageHeader h1 "Needs you"                       (line 105)
 *  - Refresh:          data-testid="attention-refresh"                 (line 107)
 *  - Filters:          data-testid="attention-filter-project" / "-kind" (lines 115, 121; option value = kind, 124)
 *  - Count:            data-testid="attention-count" "N item(s)"       (line 127)
 *  - Empty states:     "Nothing matches this filter" (137), "Nothing needs you right now" (143)
 *  - Card:             data-testid="attention-card"                    (line 149)
 *  - Subject:          h3 {item.subject}                               (line 164)
 *  - Age:              data-testid="attention-age"                     (line 169)
 *  - Answer text:      data-testid="attention-answer-text"             (line 202)
 *  - Answer submit:    data-testid="attention-answer-submit", disabled while blank (lines 207-209)
 *  - Primary action:   data-testid="attention-primary-action" ("Answer") (line 224)
 *  - Other actions:    data-testid="attention-action-<action>"         (line 234)
 *  - View task:        button "View task" → #/tasks/<id>               (lines 241-243)
 *  - Labels:           src/lib/attention.ts: parked_task (82), "Needs info" (95), "Answer" (134)
 *  - Task detail:      TaskDetailView.svelte PageHeader h1 "Task", subtitle = subject (236)
 *
 * REST endpoints:
 *  GET    /api/v1/orchestrator/attention?tenant_id=<factory tenant>   → {items: [...]}
 *  POST   /api/v1/orchestrator/tasks                         (park: needs_info → status blocked)
 *  GET    /api/v1/orchestrator/tasks/{id}?tenant_id=<factory tenant>   → task
 *  DELETE /api/v1/orchestrator/tasks/{id}?tenant_id=<factory tenant>
 *
 * The seeded tasks have no forge issue, so answering or closing them posts
 * nothing to a forge; they use team "e2e" and no auto-spawn, so no job runs.
 */

import { test, expect, type Page, type Locator } from '@playwright/test';
import { serverBase, factoryAuthFetch } from './fixtures/_http.ts';
import { FACTORY_STORAGE_STATE, factoryTenantID } from './fixtures/auth.ts';

test.use({ ignoreHTTPSErrors: true, storageState: FACTORY_STORAGE_STATE });

// ---------------------------------------------------------------------------
// Navigation helper
// ---------------------------------------------------------------------------

async function gotoAttention(page: Page, hash = '#/attention'): Promise<void> {
  await page.goto('./', { waitUntil: 'networkidle' });
  await page.evaluate((h) => { window.location.hash = h; }, hash);
  await page.waitForLoadState('networkidle');
  await expect(page.locator('.loading.loading-spinner')).toHaveCount(0, { timeout: 10_000 });
}

// ---------------------------------------------------------------------------
// Shared test state
// ---------------------------------------------------------------------------

const TS = Date.now();
const SUBJECT_A = `e2e-attn-a-${TS}`;
const SUBJECT_B = `e2e-attn-b-${TS}`;
const PARK_MESSAGE = 'e2e: which branch should this use?';
const TASKS_URL = `${serverBase()}/api/v1/orchestrator/tasks`;
// A function, not a constant: the factory token file exists only after
// global-setup, and `playwright test --list` loads the spec without it.
const attentionURL = (): string =>
  `${serverBase()}/api/v1/orchestrator/attention?tenant_id=${factoryTenantID()}`;

let taskA = '';
let taskB = '';
// null = not probed yet; true = the attention inbox or the orchestrator's
// task API answered 503.
let gated: boolean | null = null;

function taskURL(id: string): string {
  return `${TASKS_URL}/${encodeURIComponent(id)}?tenant_id=${factoryTenantID()}`;
}

async function seedParkedTask(subject: string): Promise<string> {
  const resp = await factoryAuthFetch(TASKS_URL, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({
      tenant_id: factoryTenantID(),
      team_name: 'e2e',
      subject,
      park: { kind: 'needs_info', message: PARK_MESSAGE },
    }),
  });
  const text = await resp.text();
  expect(resp.status, `POST orchestrator/tasks for ${subject}: ${text}`).toBe(201);
  const body = JSON.parse(text) as { id?: string };
  expect(body.id, `created task has an id: ${text}`).toBeTruthy();
  return body.id as string;
}

async function deleteTask(id: string): Promise<void> {
  if (!id) return;
  try {
    const resp = await factoryAuthFetch(taskURL(id), { method: 'DELETE' });
    if (!resp.ok && resp.status !== 404) {
      console.warn(`afterAll: delete task ${id} answered ${resp.status}`);
    }
  } catch (err) {
    console.warn(`afterAll: delete task ${id} failed: ${String(err)}`);
  }
}

async function probeAttention(): Promise<boolean> {
  if (gated !== null) return gated;
  const resp = await factoryAuthFetch(attentionURL());
  if (resp.status === 503) {
    gated = true;
    return gated;
  }
  if (!resp.ok) {
    const body = await resp.text().catch(() => '');
    throw new Error(`GET orchestrator/attention answered ${resp.status}: ${body}`);
  }
  // The parked tasks are seeded through the orchestrator's task API, which
  // answers 503 on its own when the orchestrator service is not running.
  const tasks = await factoryAuthFetch(`${TASKS_URL}?tenant_id=${factoryTenantID()}`);
  if (tasks.status === 503) {
    gated = true;
  } else if (tasks.ok) {
    gated = false;
  } else {
    const body = await tasks.text().catch(() => '');
    throw new Error(`GET orchestrator/tasks answered ${tasks.status}: ${body}`);
  }
  return gated;
}

async function assertGatedState(page: Page): Promise<void> {
  await gotoAttention(page);
  await expect(page.getByRole('heading', { name: 'Needs you', exact: true })).toBeVisible();
  await expect(page.getByTestId('attention-count')).toBeVisible();
}

function card(page: Page, subject: string): Locator {
  return page.getByTestId('attention-card').filter({
    has: page.getByRole('heading', { name: subject, exact: true }),
  });
}

// ---------------------------------------------------------------------------
// Tests
// ---------------------------------------------------------------------------

test.describe.serial('Orchestrator > Needs you — parked tasks answered and closed', () => {

  test.beforeAll(async () => {
    if (await probeAttention()) return;
    taskA = await seedParkedTask(SUBJECT_A);
    taskB = await seedParkedTask(SUBJECT_B);
  });

  test.afterAll(async () => {
    await deleteTask(taskA);
    await deleteTask(taskB);
  });

  test('1. Needs you renders title, refresh, filters and count (or the gated state)', async ({ page }) => {
    if (await probeAttention()) {
      await assertGatedState(page);
      test.info().annotations.push({
        type: 'gated',
        description: 'GET /api/v1/orchestrator/attention or GET /api/v1/orchestrator/tasks answered 503: the attention inbox or the orchestrator is unavailable; nothing was seeded and the view shows its header and count only.',
      });
      return;
    }
    await gotoAttention(page);
    await expect(page.getByRole('heading', { name: 'Needs you', exact: true })).toBeVisible();
    await expect(page.getByTestId('attention-refresh')).toBeVisible();
    await expect(page.getByTestId('attention-filter-project')).toBeVisible();
    await expect(page.getByTestId('attention-filter-kind')).toBeVisible();
    await expect(page.getByTestId('attention-count')).toHaveText(/^\s*\d+ items?\s*$/);
  });

  test('2. Each parked task has a card with the Needs info badge and an age', async ({ page }) => {
    if (await probeAttention()) { await assertGatedState(page); return; }
    await gotoAttention(page);

    for (const subject of [SUBJECT_A, SUBJECT_B]) {
      const c = card(page, subject);
      await expect(c).toBeVisible();
      await expect(c.getByText('Needs info', { exact: true })).toBeVisible();
      await expect(c.getByTestId('attention-age')).toBeVisible();
    }
    await expect(page.getByText('Nothing needs you right now')).toHaveCount(0);
  });

  test('3. The parked-task kind filter keeps both cards', async ({ page }) => {
    if (await probeAttention()) { await assertGatedState(page); return; }
    await gotoAttention(page);

    await page.getByTestId('attention-filter-kind').selectOption('parked_task');
    await expect(card(page, SUBJECT_A)).toBeVisible();
    await expect(card(page, SUBJECT_B)).toBeVisible();
    await expect(page.getByText('Nothing matches this filter')).toHaveCount(0);
  });

  test('4. View task opens the task detail of card A', async ({ page }) => {
    if (await probeAttention()) { await assertGatedState(page); return; }
    await gotoAttention(page);

    await card(page, SUBJECT_A).getByRole('button', { name: 'View task', exact: true }).click();
    await expect.poll(
      async () => (await page.evaluate(() => window.location.hash)).endsWith(`#/tasks/${taskA}`),
    ).toBe(true);

    const notFound = page.getByText('Task not found or not yet loaded.');
    if (await notFound.isVisible()) {
      await page.getByRole('button', { name: 'Reload task' }).first().click();
    }
    const title = page.getByRole('heading', { name: 'Task', exact: true });
    await expect(title).toBeVisible();
    await expect(title.locator('xpath=following-sibling::p[1]')).toHaveText(SUBJECT_A);

    await gotoAttention(page);
    await expect(page.getByRole('heading', { name: 'Needs you', exact: true })).toBeVisible();
  });

  test('5. Post answer stays disabled while the answer is blank', async ({ page }) => {
    if (await probeAttention()) { await assertGatedState(page); return; }
    await gotoAttention(page);

    const a = card(page, SUBJECT_A);
    const primary = a.getByTestId('attention-primary-action');
    await expect(primary).toHaveText(/Answer/);
    await primary.click();

    await expect(a.getByTestId('attention-answer-text')).toBeVisible();
    await expect(a.getByTestId('attention-answer-submit')).toBeDisabled();
    await a.getByTestId('attention-answer-text').fill('   ');
    await expect(a.getByTestId('attention-answer-submit')).toBeDisabled();
  });

  test('6. Answering card A readmits the task and removes the card', async ({ page }) => {
    if (await probeAttention()) { await assertGatedState(page); return; }
    await gotoAttention(page);

    const a = card(page, SUBJECT_A);
    await a.getByTestId('attention-primary-action').click();
    await a.getByTestId('attention-answer-text').fill('e2e answer');
    const submit = a.getByTestId('attention-answer-submit');
    await expect(submit).toBeEnabled();
    await expect(submit).toHaveText(/Post answer/);
    await submit.click();

    await expect(card(page, SUBJECT_A)).toHaveCount(0, { timeout: 15_000 });

    await expect.poll(async () => {
      const resp = await factoryAuthFetch(taskURL(taskA));
      if (!resp.ok) return `HTTP ${resp.status}`;
      const t = (await resp.json()) as { status?: string };
      return t.status ?? '';
    }, { timeout: 15_000 }).not.toMatch(/^(blocked|HTTP \d+|)$/);
  });

  test('7. Close as done removes card B', async ({ page }) => {
    if (await probeAttention()) { await assertGatedState(page); return; }
    await gotoAttention(page);

    const b = card(page, SUBJECT_B);
    await expect(b).toBeVisible();
    await b.getByTestId('attention-action-close_as_done').click();
    await expect(card(page, SUBJECT_B)).toHaveCount(0, { timeout: 15_000 });
  });

  test('8. After a refresh neither seeded task is listed', async ({ page }) => {
    if (await probeAttention()) { await assertGatedState(page); return; }
    await gotoAttention(page);

    await page.getByTestId('attention-refresh').click();
    await expect(page.getByTestId('attention-refresh')).toBeEnabled();
    await expect(page.getByRole('heading', { name: SUBJECT_A, exact: true })).toHaveCount(0);
    await expect(page.getByRole('heading', { name: SUBJECT_B, exact: true })).toHaveCount(0);
  });
});
