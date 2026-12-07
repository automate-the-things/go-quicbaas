/**
 * scheduler_view.spec.ts
 *
 * Operational tests for Async > Scheduler (#/scheduler) against a real daemon.
 * The job is created through the view's own dialog; nothing is mocked.
 * afterAll removes every job with the test name through REST.
 *
 * Tests (run serially):
 *  1. Probe + renders — GET /api/v1/scheduler/jobs answers 2xx; the view shows
 *     the "Scheduler" title, "Refresh jobs" and "Create Job". A 503 (scheduler
 *     unavailable) asserts "Failed to load jobs:" and records a `gated`
 *     annotation; every later test returns after the same assertion.
 *  2. Error states in the "Create Job" dialog, in order: empty name, empty
 *     handler, cron without a schedule, payload that is not JSON.
 *  3. Create — a cron job; the dialog closes and the row shows a non-empty
 *     status badge. A "Failed to create job:" refusal is asserted in the
 *     dialog and annotated `refused`; the row tests return. The refusal
 *     counts only when the daemon answered POST /api/v1/scheduler/jobs
 *     500 "scheduler service not available" and the dialog shows that
 *     message (fixtures/refusal.ts);
 *     success needs a 2xx answer.
 *  4. Search — "Search scheduled jobs" narrows to the row; an unmatched string
 *     shows "No jobs match the search.".
 *  5. Pause / Resume — the toasts and the button's name flip.
 *  6. Run now — `Job "<name>" triggered.` or "Trigger failed:" (the handler is
 *     a test name, so both are valid; the outcome is annotated).
 *  7. Delete — the confirmation dialog, the deleted toast, the row is gone.
 *
 * Verified selectors (cmd/quicbaas/frontend/src/views/async/SchedulerView.svelte):
 *  - Title:              PageHeader "Scheduler"                         (line 287)
 *  - Header buttons:     aria-label "Refresh jobs" (293), "Create Job" (301)
 *  - Load error:         .alert.alert-error "Failed to load jobs: ..."  (316-320)
 *  - Table:              searchLabel "Search scheduled jobs", noMatchText
 *                        "No jobs match the search."                    (331-334)
 *  - Row:                name (348), type badge (350), status .badge.badge-sm (355)
 *  - Row buttons:        "Run job <name> now" (371), "Pause job <name>" /
 *                        "Resume job <name>" (380), "Delete job <name>" (400)
 *  - Delete confirm:     role=dialog "Delete job confirmation", "Delete" (418-428)
 *  - Create dialog:      role=dialog "Create Job" (479); placeholders
 *                        "e.g. nightly-cleanup" (494), "0 0 * * *" (517),
 *                        "e.g. cleanup.run" (528); type <select> (501); payload
 *                        <textarea> (537-542); error .alert.alert-error (545-546);
 *                        submit aria-label "Create" (556)
 *  - Errors:             "Job name is required." (101), "Handler is required." (105),
 *                        "Cron schedule is required for cron jobs." (109),
 *                        "Payload must be valid JSON." (118), "Failed to create job: ..." (139)
 *  - Toasts:             created (134), paused/resumed (202-205),
 *                        triggered / "Trigger failed: ..." (180-184), deleted (158)
 *
 * REST endpoints:
 *  GET    /api/v1/scheduler/jobs        (probe, cleanup lookup)
 *  DELETE /api/v1/scheduler/jobs/{id}   (cleanup)
 *
 * The cron schedule is "0 0 1 1 *" (once a year) and the job is paused, run
 * once and deleted within the spec.
 */

import { test, expect, type Page } from '@playwright/test';
import { serverBase, factoryAuthFetch } from './fixtures/_http.ts';
import { FACTORY_STORAGE_STATE } from './fixtures/auth.ts';
import { respondsTo, expectDaemonRefusal, expectDaemonSuccess, SCHEDULER_UNAVAILABLE } from './fixtures/refusal.ts';

test.use({ ignoreHTTPSErrors: true, storageState: FACTORY_STORAGE_STATE });

// ---------------------------------------------------------------------------
// Navigation helpers
// ---------------------------------------------------------------------------

async function gotoScheduler(page: Page): Promise<void> {
  await page.goto('./', { waitUntil: 'networkidle' });
  await page.evaluate((h) => { window.location.hash = h; }, '#/scheduler');
  await page.waitForLoadState('networkidle');
  await expect(page.locator('.loading.loading-spinner')).toHaveCount(0, { timeout: 10_000 });
}

// ---------------------------------------------------------------------------
// Shared test state
// ---------------------------------------------------------------------------

const TS = Date.now();
const NAME = `e2e-sched-${TS}`;
const HANDLER = `e2e.handler.${TS}`;
const SCHEDULE = '0 0 1 1 *';
const JOBS_URL = `${serverBase()}/api/v1/scheduler/jobs`;

// null = not probed yet; true = the scheduler answered 503.
let gated: boolean | null = null;
// true once the server refused the create; the row tests return early.
let refused = false;

async function probeJobs(): Promise<boolean> {
  if (gated !== null) return gated;
  const resp = await factoryAuthFetch(JOBS_URL);
  if (resp.status === 503) {
    gated = true;
  } else if (resp.ok) {
    gated = false;
  } else {
    const body = await resp.text().catch(() => '');
    throw new Error(`GET scheduler/jobs answered ${resp.status}: ${body}`);
  }
  return gated;
}

async function assertGatedState(page: Page): Promise<void> {
  await gotoScheduler(page);
  await expect(page.locator('.alert.alert-error', { hasText: 'Failed to load jobs:' })).toBeVisible();
}

function jobRow(page: Page) {
  return page.locator('tr').filter({ hasText: NAME });
}

async function openCreateDialog(page: Page) {
  await page.getByRole('button', { name: 'Create Job', exact: true }).first().click();
  const dialog = page.getByRole('dialog', { name: 'Create Job' });
  await expect(dialog).toBeVisible();
  return dialog;
}

async function cleanupJobs(): Promise<void> {
  try {
    const resp = await factoryAuthFetch(JOBS_URL);
    if (!resp.ok) return;
    const body = (await resp.json()) as { jobs?: Array<{ id?: number | string; name?: string }> };
    for (const j of body.jobs ?? []) {
      if (j.name !== NAME || j.id === undefined) continue;
      const del = await factoryAuthFetch(`${JOBS_URL}/${encodeURIComponent(String(j.id))}`, { method: 'DELETE' });
      if (!del.ok && del.status !== 404) {
        console.warn(`afterAll: delete job ${String(j.id)} answered ${del.status}`);
      }
    }
  } catch (err) {
    console.warn(`afterAll: job cleanup failed: ${String(err)}`);
  }
}

// ---------------------------------------------------------------------------
// Tests
// ---------------------------------------------------------------------------

test.describe.serial('Async > Scheduler — create, pause, run and delete a scheduled job', () => {

  test.afterAll(async () => {
    await cleanupJobs();
  });

  test('1. The Scheduler view renders its title and header buttons (or the gated state)', async ({ page }) => {
    if (await probeJobs()) {
      await assertGatedState(page);
      test.info().annotations.push({
        type: 'gated',
        description: 'GET /api/v1/scheduler/jobs answered 503: the scheduler is unavailable; the view shows "Failed to load jobs:".',
      });
      return;
    }
    await gotoScheduler(page);
    await expect(page.getByRole('heading', { name: 'Scheduler', exact: true })).toBeVisible();
    await expect(page.getByRole('button', { name: 'Refresh jobs', exact: true })).toBeVisible();
    await expect(page.getByRole('button', { name: 'Create Job', exact: true }).first()).toBeVisible();
  });

  test('2. The Create Job dialog rejects a missing name, handler, cron schedule and invalid JSON', async ({ page }) => {
    if (await probeJobs()) { await assertGatedState(page); return; }
    await gotoScheduler(page);
    const dialog = await openCreateDialog(page);
    const error = dialog.locator('.alert.alert-error');
    const submit = dialog.getByRole('button', { name: 'Create', exact: true });

    await submit.click();
    await expect(error).toContainText('Job name is required.');

    await dialog.getByPlaceholder('e.g. nightly-cleanup').fill(NAME);
    await submit.click();
    await expect(error).toContainText('Handler is required.');

    await dialog.getByPlaceholder('e.g. cleanup.run').fill(HANDLER);
    await dialog.locator('select').selectOption('recurring');
    await dialog.getByPlaceholder('0 0 * * *').fill('');
    await submit.click();
    await expect(error).toContainText('Cron schedule is required for cron jobs.');

    await dialog.getByPlaceholder('0 0 * * *').fill(SCHEDULE);
    await dialog.locator('textarea').fill('{not json');
    await submit.click();
    await expect(error).toContainText('Payload must be valid JSON.');
  });

  test('3. Creating a cron job closes the dialog and lists it with a status (or the refusal)', async ({ page }) => {
    if (await probeJobs()) { await assertGatedState(page); return; }
    await gotoScheduler(page);
    const dialog = await openCreateDialog(page);
    await dialog.getByPlaceholder('e.g. nightly-cleanup').fill(NAME);
    await dialog.locator('select').selectOption('recurring');
    await dialog.getByPlaceholder('0 0 * * *').fill(SCHEDULE);
    await dialog.getByPlaceholder('e.g. cleanup.run').fill(HANDLER);
    await dialog.locator('textarea').fill('');
    const answer = page.waitForResponse(respondsTo('POST', '/api/v1/scheduler/jobs'));
    await dialog.getByRole('button', { name: 'Create', exact: true }).click();
    const resp = await answer;

    const failure = dialog.locator('.alert.alert-error', { hasText: 'Failed to create job:' });
    await expect(failure.or(page.getByText(`Job "${NAME}" created.`)).first()).toBeVisible();
    if (await failure.isVisible()) {
      const message = await expectDaemonRefusal(resp, failure, SCHEDULER_UNAVAILABLE);
      refused = true;
      test.info().annotations.push({
        type: 'refused',
        description: `The server refused the create: ${message}`,
      });
      return;
    }
    expectDaemonSuccess(resp);
    await expect(dialog).toBeHidden();
    const row = jobRow(page);
    await expect(row).toBeVisible();
    const status = row.locator('.badge.badge-sm');
    await expect(status).toHaveText(/\S+/);
    test.info().annotations.push({ type: 'status', description: `The new job shows status "${await status.innerText()}".` });
  });

  test('4. Search narrows to the job and an unmatched string shows the no-match text', async ({ page }) => {
    if (await probeJobs()) { await assertGatedState(page); return; }
    if (refused) return;
    await gotoScheduler(page);
    const search = page.getByTestId('data-table-search');
    await search.fill(NAME);
    await expect(jobRow(page)).toBeVisible();
    await search.fill(`no-such-job-${TS}`);
    await expect(page.getByTestId('data-table-no-match')).toContainText('No jobs match the search.');
    await search.fill('');
  });

  test('5. Pause and Resume flip the job and show their toasts', async ({ page }) => {
    if (await probeJobs()) { await assertGatedState(page); return; }
    if (refused) return;
    await gotoScheduler(page);
    await page.getByRole('button', { name: `Pause job ${NAME}`, exact: true }).click();
    await expect(page.getByText(`Job "${NAME}" paused.`)).toBeVisible();
    const resume = page.getByRole('button', { name: `Resume job ${NAME}`, exact: true });
    await expect(resume).toBeVisible();

    await resume.click();
    await expect(page.getByText(`Job "${NAME}" resumed.`)).toBeVisible();
    await expect(page.getByRole('button', { name: `Pause job ${NAME}`, exact: true })).toBeVisible();
  });

  test('6. Run now triggers the job or shows the trigger failure', async ({ page }) => {
    if (await probeJobs()) { await assertGatedState(page); return; }
    if (refused) return;
    await gotoScheduler(page);
    await page.getByRole('button', { name: `Run job ${NAME} now`, exact: true }).click();
    const triggered = page.getByText(`Job "${NAME}" triggered.`);
    const failed = page.getByText(/^Trigger failed:/);
    await expect(triggered.or(failed).first()).toBeVisible();
    test.info().annotations.push({
      type: 'run-now',
      description: (await triggered.isVisible())
        ? 'The job was triggered.'
        : `The trigger was refused: ${await failed.first().innerText()}`,
    });
  });

  test('7. Delete asks for confirmation, shows the deleted toast and removes the row', async ({ page }) => {
    if (await probeJobs()) { await assertGatedState(page); return; }
    if (refused) return;
    await gotoScheduler(page);
    await page.getByRole('button', { name: `Delete job ${NAME}`, exact: true }).click();
    const confirm = page.getByRole('dialog', { name: 'Delete job confirmation' });
    await expect(confirm).toBeVisible();
    await confirm.getByRole('button', { name: 'Delete', exact: true }).click();
    await expect(page.getByText(`Job "${NAME}" deleted.`)).toBeVisible();
    await expect(jobRow(page)).toHaveCount(0);
  });
});
