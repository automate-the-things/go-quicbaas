/**
 * Orchestrator > Live Events — Playwright E2E spec against a real daemon.
 *
 * The view shows the client's in-memory job event stream. The app seeds that
 * stream from the `events` audit lines of the job records it loads on start-up
 * (orchestrator store setJobs → seedEventsFromJobs), so this spec gives it a
 * real job to load. Projects and jobs are tenant-only, and the server refuses
 * them to the system tenant (403), so the page and every REST call run as the
 * e2e-factory principal (FACTORY_STORAGE_STATE, factoryAuthFetch) and
 * <tenant> below is that principal's tenant (factoryTenantID()):
 *
 *  POST   /api/v1/projects {tenant_id: <tenant>, name}          → 201 {project: {id}}
 *  POST   /api/v1/orchestrator/jobs {tenant_id, description,
 *         project_id, max_iterations}                           → 201 {job_id}
 *  GET    /api/v1/orchestrator/jobs/{id}?tenant_id=<tenant>      → the job, polled
 *         until its `events` hold two event types
 *  DELETE /api/v1/orchestrator/jobs/{id}?tenant_id=<tenant>      (cancel)
 *  GET    /api/v1/orchestrator/jobs/{id}?tenant_id=<tenant>      → polled until
 *         the cancelled job reaches a terminal state (completed or failed),
 *         then its audit lines are recorded
 *  DELETE /api/v1/projects/{id}?tenant_id=<tenant>               (afterAll)
 *
 * Flows:
 *   1. The view renders its title, the "Event type" select at "all", the
 *      Auto-scroll toggle and the "Clear events" button.
 *   2. Clicking Auto-scroll flips the toggle and clicking it again restores it.
 *   3. The stream shows "<n> events" with n > 0 and lists the seeded job's
 *      audit lines (type badge and details).
 *   4. Selecting one event type shows only rows of that type and
 *      "(filtered from <m>)"; "all" restores the full stream.
 *   5. "Clear events" empties a non-empty stream: the empty state shows and the
 *      Event type select offers only "all".
 *   6. The #/live-events alias renders the same view.
 *
 * Verified selectors (src/views/orchestrator/EventStreamView.svelte):
 *   - PageHeader title "Live Events" (33).
 *   - <select aria-label="Event type"> (35-39); first option "all" (17-23).
 *   - label "Auto-scroll" holding input[type=checkbox].toggle (40-43).
 *   - button[title="Clear events"] (44-46).
 *   - EmptyState "No events captured — events stream live as jobs run." (53-57);
 *     "<n> events" and "(filtered from <m>)" when non-empty (59-62).
 *   - EventLog rows (components/orchestrator/EventLog.svelte 44-51): the first
 *     .status-badge holds the event type, the last span the details.
 *   - Aliases: #/live-events (router.svelte.ts 221).
 */
import { test, expect, type Page, type Locator } from '@playwright/test';
import { serverBase, factoryAuthFetch } from './fixtures/_http.ts';
import { FACTORY_STORAGE_STATE, factoryTenantID } from './fixtures/auth.ts';

test.use({ ignoreHTTPSErrors: true, storageState: FACTORY_STORAGE_STATE });

// ---------------------------------------------------------------------------
// Seeded data
// ---------------------------------------------------------------------------

const TS = Date.now();
const PROJECT_NAME = `e2e-events-${TS}`;
const JOB_DESCRIPTION = `e2e live events job ${TS}`;

interface AuditLine {
  type?: string;
  details?: string;
  timestamp?: number;
}

interface JobRecord {
  job_id?: string;
  state?: string;
  events?: AuditLine[] | null;
}

let projectID = '';
let jobID = '';
/** The seeded job's audit lines the view can show (non-empty type, numeric timestamp). */
let seededEvents: Array<{ type: string; details: string }> = [];
/** The distinct event types among seededEvents, sorted. */
let seededTypes: string[] = [];

function jobURL(id: string): string {
  return `${serverBase()}/api/v1/orchestrator/jobs/${encodeURIComponent(id)}?tenant_id=${factoryTenantID()}`;
}

async function readJob(id: string): Promise<JobRecord> {
  const resp = await factoryAuthFetch(jobURL(id));
  const text = await resp.text();
  expect(resp.status, `GET /api/v1/orchestrator/jobs/${id}: ${text}`).toBe(200);
  const body = JSON.parse(text) as JobRecord | { job?: JobRecord };
  return 'job' in body && body.job ? body.job : (body as JobRecord);
}

function viewableLines(job: JobRecord): Array<{ type: string; details: string }> {
  const out: Array<{ type: string; details: string }> = [];
  for (const line of job.events ?? []) {
    if (typeof line?.type !== 'string' || line.type === '') continue;
    if (typeof line.timestamp !== 'number' || !Number.isFinite(line.timestamp)) continue;
    out.push({ type: line.type, details: line.details ?? '' });
  }
  return out;
}

// ---------------------------------------------------------------------------
// Navigation helpers
// ---------------------------------------------------------------------------

async function gotoEvents(page: Page, hash = '#/events'): Promise<void> {
  // The app loads the tenant's job records on start-up; networkidle waits for
  // that load, so the stream is seeded from them before the view is read.
  await page.goto('./', { waitUntil: 'networkidle' });
  await page.evaluate((h) => { window.location.hash = h; }, hash);
  await page.waitForLoadState('networkidle');
  await expect(page.locator('.loading.loading-spinner')).toHaveCount(0, { timeout: 10_000 });
}

const EMPTY_TEXT = 'No events captured — events stream live as jobs run.';

function autoScroll(page: Page) {
  return page.locator('label', { hasText: 'Auto-scroll' }).locator('input[type="checkbox"].toggle');
}

function typeSelect(page: Page): Locator {
  return page.getByLabel('Event type', { exact: true });
}

/** The "<n> events" counter above the log. */
function counter(page: Page): Locator {
  return page.locator('.card-body').getByText(/^\d+ events/);
}

function eventRows(page: Page): Locator {
  return page.locator('.card-body .overflow-y-auto > div');
}

/** A regexp matching exactly `text` (a type name may hold regexp metacharacters). */
function exactly(text: string): RegExp {
  return new RegExp(`^\\s*${text.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')}\\s*$`);
}

async function countShown(page: Page): Promise<number> {
  const text = (await counter(page).textContent()) ?? '';
  return Number(/^(\d+) events/.exec(text.trim())?.[1] ?? NaN);
}

// ---------------------------------------------------------------------------
// Tests
// ---------------------------------------------------------------------------

test.describe('Orchestrator > Live Events — filter, auto-scroll and clear the event stream', () => {
  test.describe.configure({ mode: 'serial' });

  test.beforeAll(async () => {
    test.setTimeout(90_000);

    const proj = await factoryAuthFetch(`${serverBase()}/api/v1/projects`, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ tenant_id: factoryTenantID(), name: PROJECT_NAME }),
    });
    const projText = await proj.text();
    expect(proj.status, `POST /api/v1/projects: ${projText}`).toBe(201);
    projectID = (JSON.parse(projText) as { project?: { id?: string } }).project?.id ?? '';
    expect(projectID).toBeTruthy();

    const start = await factoryAuthFetch(`${serverBase()}/api/v1/orchestrator/jobs`, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({
        tenant_id: factoryTenantID(),
        description: JOB_DESCRIPTION,
        project_id: projectID,
        max_iterations: 1,
      }),
    });
    const startText = await start.text();
    expect(start.status, `POST /api/v1/orchestrator/jobs: ${startText}`).toBe(201);
    jobID = (JSON.parse(startText) as { job_id?: string }).job_id ?? '';
    expect(jobID).toBeTruthy();

    // The job's run writes its audit lines as it goes; wait until they hold
    // two event types, so the type filter (test 4) has something to narrow.
    await expect
      .poll(async () => new Set(viewableLines(await readJob(jobID)).map((e) => e.type)).size, {
        message: `job ${jobID} wrote fewer than two event types`,
        timeout: 30_000,
      })
      .toBeGreaterThanOrEqual(2);

    // Cancel it so it stops where it is, wait for a terminal state, then
    // record what it left behind.
    const cancel = await factoryAuthFetch(jobURL(jobID), { method: 'DELETE' });
    if (!cancel.ok && cancel.status !== 404 && cancel.status !== 409) {
      test.info().annotations.push({
        type: 'cleanup',
        description: `DELETE job ${jobID} answered ${cancel.status}: ${await cancel.text()}`,
      });
    }
    // Wait for the cancel to land (CancelJob persists `failed`), so the trail
    // recorded below is the one the app loads.
    await expect
      .poll(async () => String((await readJob(jobID)).state ?? '').toLowerCase(), {
        message: `job ${jobID} did not reach a terminal state after the cancel`,
        timeout: 20_000,
      })
      .toMatch(/^(completed|failed)$/);
    seededEvents = viewableLines(await readJob(jobID));
    seededTypes = Array.from(new Set(seededEvents.map((e) => e.type))).sort();
    test.info().annotations.push({
      type: 'seeded',
      description: `job ${jobID}: ${seededEvents.length} audit lines of types ${seededTypes.join(', ')}`,
    });
  });

  test.afterAll(async () => {
    if (jobID) {
      try {
        const job = await readJob(jobID);
        const done = ['completed', 'failed', 'cancelled', 'canceled', 'escalated'];
        if (!done.includes(String(job.state ?? '').toLowerCase())) {
          const del = await factoryAuthFetch(jobURL(jobID), { method: 'DELETE' });
          if (!del.ok && del.status !== 404 && del.status !== 409) {
            test.info().annotations.push({
              type: 'cleanup',
              description: `DELETE job ${jobID} answered ${del.status}: ${await del.text()}`,
            });
          }
        }
      } catch (err) {
        test.info().annotations.push({ type: 'cleanup', description: `job ${jobID}: ${String(err)}` });
      }
    }
    if (projectID) {
      try {
        const del = await factoryAuthFetch(
          `${serverBase()}/api/v1/projects/${encodeURIComponent(projectID)}?tenant_id=${factoryTenantID()}`,
          { method: 'DELETE' },
        );
        if (!del.ok && del.status !== 404) {
          test.info().annotations.push({
            type: 'cleanup',
            description: `DELETE project ${projectID} answered ${del.status}: ${await del.text()}`,
          });
        }
      } catch (err) {
        test.info().annotations.push({ type: 'cleanup', description: `project ${projectID}: ${String(err)}` });
      }
    }
  });

  test('1. The Live Events view renders its title, type filter, Auto-scroll and Clear events', async ({ page }) => {
    await gotoEvents(page);
    await expect(page.getByRole('heading', { name: 'Live Events', exact: true })).toBeVisible();
    await expect(typeSelect(page)).toHaveValue('all');
    await expect(autoScroll(page)).toBeVisible();
    await expect(page.locator('button[title="Clear events"]')).toBeVisible();
  });

  test('2. Auto-scroll flips when clicked and flips back when clicked again', async ({ page }) => {
    await gotoEvents(page);
    const toggle = autoScroll(page);
    const initial = await toggle.isChecked();
    await toggle.click();
    await expect(toggle).toBeChecked({ checked: !initial });
    await toggle.click();
    await expect(toggle).toBeChecked({ checked: initial });
  });

  test('3. The stream counts its events and lists the seeded job\'s audit lines', async ({ page }) => {
    expect(seededEvents.length, 'the seeded job wrote audit lines').toBeGreaterThan(0);
    await gotoEvents(page);
    await expect(counter(page)).toBeVisible({ timeout: 15_000 });
    expect(await countShown(page)).toBeGreaterThan(0);
    await expect(page.getByText(EMPTY_TEXT, { exact: true })).toHaveCount(0);

    // The job_started line names the job, so a row carries the seeded job's id.
    await expect(eventRows(page).filter({ hasText: jobID }).first()).toBeVisible();
    for (const event of seededEvents) {
      const row = eventRows(page)
        .filter({ has: page.locator('.status-badge', { hasText: exactly(event.type) }) })
        .filter({ hasText: event.details });
      await expect(row.first(), `row ${event.type}: ${event.details}`).toBeVisible();
    }
    // Every seeded type is offered by the filter.
    const options = typeSelect(page).locator('option');
    for (const type of seededTypes) {
      await expect(options.filter({ hasText: exactly(type) })).toHaveCount(1);
    }
  });

  test('4. Selecting an event type shows only that type and the unfiltered total', async ({ page }) => {
    expect(seededTypes.length, `the seeded job wrote two event types (${seededTypes.join(', ')})`).toBeGreaterThanOrEqual(2);
    await gotoEvents(page);
    await expect(counter(page)).toBeVisible({ timeout: 15_000 });
    const total = await countShown(page);

    const chosen = seededTypes[0];
    await typeSelect(page).selectOption(chosen);
    await expect(counter(page)).toHaveText(new RegExp(`^\\d+ events\\s*\\(filtered from ${total}\\)$`));
    const shown = await countShown(page);
    expect(shown).toBeGreaterThan(0);
    expect(shown).toBeLessThan(total);

    const rows = eventRows(page);
    await expect(rows).toHaveCount(shown);
    for (let i = 0; i < shown; i++) {
      await expect(rows.nth(i).locator('.status-badge').first()).toHaveText(chosen);
    }
    const otherDetails = seededEvents.find((e) => e.type !== chosen)?.details ?? '';
    if (otherDetails !== '') {
      await expect(rows.filter({ hasText: otherDetails })).toHaveCount(0);
    }

    await typeSelect(page).selectOption('all');
    await expect(counter(page)).toHaveText(new RegExp(`^${total} events\\s*$`));
  });

  test('5. Clear events empties a non-empty stream and leaves only the "all" type', async ({ page }) => {
    await gotoEvents(page);
    await expect(counter(page)).toBeVisible({ timeout: 15_000 });
    expect(await countShown(page)).toBeGreaterThan(0);
    expect(await typeSelect(page).locator('option').count()).toBeGreaterThan(1);

    await page.locator('button[title="Clear events"]').click();
    await expect(page.getByText(EMPTY_TEXT, { exact: true })).toBeVisible();
    await expect(counter(page)).toHaveCount(0);
    const options = typeSelect(page).locator('option');
    await expect(options).toHaveText(['all']);
  });

  test('6. The #/live-events alias renders the Live Events view', async ({ page }) => {
    await gotoEvents(page, '#/live-events');
    await expect(page.getByRole('heading', { name: 'Live Events', exact: true })).toBeVisible();
    await expect(typeSelect(page)).toBeVisible();
  });
});
