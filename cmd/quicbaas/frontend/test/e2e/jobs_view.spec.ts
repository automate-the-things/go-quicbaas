/**
 * Jobs view (#/jobs) — opens the Start Job dialog against a real daemon,
 * checks its defaults, its required-description error, and that Cancel and
 * Escape reset it, without ever starting a job.
 *
 * Flows (serial):
 *   (a) renders: h1 "Jobs", "Start new job", and the "Jobs" table or the
 *       empty state.
 *   (b) open: the dialog shows h3 "Start Job" and every field at its default.
 *   (c) required: submitting with an empty or whitespace description shows
 *       "Description is required." and the dialog stays open.
 *   (d) Cancel: filled fields are reset when the dialog is reopened.
 *   (e) Escape: closes the dialog and resets the description.
 *   (f) empty state: when the list is empty, "Start a job" opens the same
 *       dialog.
 *
 * Verified selectors:
 *   - JobsView.svelte: h1 "Jobs" (239); button aria-label "Start new job" (241-248);
 *     table aria-label "Jobs" (260); EmptyState "No jobs yet — Start Job is how you begin."
 *     with button "Start a job" (265-272); DataTable load error .alert.alert-error
 *     role=alert (DataTable.svelte 564)
 *   - StartJobDialog.svelte: dialog[aria-label="Start orchestration job"] (129-135),
 *     h3 "Start Job" (137), form novalidate (139-143), #sj-desc (157-163),
 *     select#sj-lead first option "Project default" value '' (187-192),
 *     #sj-iterations default 10 (201-208), #sj-poll default 2s (214-220),
 *     [data-testid="start-job-prompt-append"] (230-237), .alert.alert-error (240-244),
 *     "Description is required." (91-94), Cancel (247-254) and Escape (134) reset (75-88),
 *     submit "Start Job" (255-264)
 *
 * REST endpoints (sdk/typescript/src/rest.ts):
 *   - GET /api/v1/orchestrator/jobs?tenant_id=<factory tenant> (773) — the probe.
 *   - POST /api/v1/orchestrator/jobs (791-793) — must never be called; every
 *     test counts such requests and asserts zero.
 *
 * Gated state: a 503 from the probe makes the spec assert the table's load
 * error alert and annotate 'gated'; later tests return early after the same
 * assertion. Any other non-2xx fails the spec.
 *
 * No flow here sends an inference request or starts a job.
 */

import { test, expect, type Locator, type Page, type Request } from '@playwright/test';
import { serverBase, factoryAuthFetch } from './fixtures/_http.ts';
import { FACTORY_STORAGE_STATE, factoryTenantID } from './fixtures/auth.ts';

test.use({ ignoreHTTPSErrors: true, storageState: FACTORY_STORAGE_STATE });

// ---------------------------------------------------------------------------
// Helpers
// ---------------------------------------------------------------------------

async function gotoJobs(page: Page): Promise<void> {
  await page.goto('./', { waitUntil: 'networkidle' });
  await page.evaluate((h) => { window.location.hash = h; }, '#/jobs');
  await page.waitForLoadState('networkidle');
  await expect(page.locator('.loading.loading-spinner')).toHaveCount(0, { timeout: 10_000 });
}

/** Counts every POST to the start-job endpoint made by the page. */
function countJobPosts(page: Page): { count: number } {
  const counter = { count: 0 };
  page.on('request', (req: Request) => {
    if (req.method() !== 'POST') return;
    let path = '';
    try {
      path = new URL(req.url()).pathname;
    } catch {
      path = req.url();
    }
    if (path.endsWith('/api/v1/orchestrator/jobs')) counter.count += 1;
  });
  return counter;
}

const TS = Date.now();
// A function, not a constant: the factory token file exists only after
// global-setup, and `playwright test --list` loads the spec without it.
const jobsURL = (): string =>
  `${serverBase()}/api/v1/orchestrator/jobs?tenant_id=${factoryTenantID()}`;
const EMPTY_TITLE = 'No jobs yet — Start Job is how you begin.';

// null = not probed yet; true = the jobs list answered 503.
let gated: boolean | null = null;
// true once (a) saw the empty state instead of the table.
let listEmpty = false;

async function probeJobs(): Promise<boolean> {
  if (gated !== null) return gated;
  const resp = await factoryAuthFetch(jobsURL());
  if (resp.status === 503) {
    gated = true;
  } else if (resp.ok) {
    gated = false;
  } else {
    const body = await resp.text().catch(() => '');
    throw new Error(`GET orchestrator/jobs answered ${resp.status}: ${body}`);
  }
  return gated;
}

async function assertGatedState(page: Page): Promise<void> {
  await expect(page.locator('.alert.alert-error[role="alert"]').first()).toBeVisible();
}

/** Navigates and returns true (after asserting the gated state) when gated. */
async function openOrEarlyReturn(page: Page): Promise<boolean> {
  const isGated = await probeJobs();
  await gotoJobs(page);
  if (isGated) {
    await assertGatedState(page);
    return true;
  }
  return false;
}

function dialog(page: Page): Locator {
  return page.locator('dialog[aria-label="Start orchestration job"]');
}

async function openDialog(page: Page): Promise<Locator> {
  await page.getByRole('button', { name: 'Start new job' }).click();
  const d = dialog(page);
  await expect(d).toBeVisible();
  return d;
}

async function expectDefaults(d: Locator): Promise<void> {
  await expect(d.getByRole('heading', { level: 3, name: 'Start Job' })).toBeVisible();
  await expect(d.locator('#sj-desc')).toHaveValue('');
  const lead = d.locator('select#sj-lead');
  const firstLead = lead.locator('option').first();
  await expect(firstLead).toHaveText('Project default');
  await expect(firstLead).toHaveAttribute('value', '');
  await expect(lead).toHaveValue('');
  await expect(d.locator('#sj-iterations')).toHaveValue('10');
  await expect(d.locator('#sj-poll')).toHaveValue('2s');
  await expect(d.locator('[data-testid="start-job-prompt-append"]')).toHaveValue('');
}

function submit(d: Locator): Locator {
  return d.getByRole('button', { name: 'Start Job', exact: true });
}

// ---------------------------------------------------------------------------
// Tests
// ---------------------------------------------------------------------------

test.describe.serial('Orchestrator > Jobs — the Start Job dialog validates and resets without starting a job', () => {
  test('renders the Jobs heading, the Start new job button and the list or empty state', async ({ page }) => {
    const posts = countJobPosts(page);
    const isGated = await probeJobs();
    await gotoJobs(page);

    await expect(page.getByRole('heading', { level: 1, name: 'Jobs' })).toBeVisible();
    await expect(page.getByRole('button', { name: 'Start new job' })).toBeVisible();

    if (isGated) {
      await assertGatedState(page);
      test.info().annotations.push({
        type: 'gated',
        description: 'GET /api/v1/orchestrator/jobs answered 503: the list shows its load error alert.',
      });
      expect(posts.count).toBe(0);
      return;
    }

    const table = page.getByRole('table', { name: 'Jobs' });
    const empty = page.getByText(EMPTY_TITLE);
    await expect(table.or(empty).first()).toBeVisible();
    listEmpty = await empty.isVisible();
    test.info().annotations.push({
      type: 'list',
      description: listEmpty ? 'The jobs list is empty: the empty state is shown.' : 'The jobs table is shown.',
    });
    expect(posts.count).toBe(0);
  });

  test('Start new job opens the dialog with every field at its default', async ({ page }) => {
    const posts = countJobPosts(page);
    if (await openOrEarlyReturn(page)) {
      expect(posts.count).toBe(0);
      return;
    }

    const d = await openDialog(page);
    await expectDefaults(d);
    await expect(d.locator('.alert.alert-error')).toHaveCount(0);
    expect(posts.count).toBe(0);
  });

  test('submitting an empty or blank description shows "Description is required." and stays open', async ({ page }) => {
    const posts = countJobPosts(page);
    if (await openOrEarlyReturn(page)) {
      expect(posts.count).toBe(0);
      return;
    }

    const d = await openDialog(page);
    const error = d.locator('.alert.alert-error');

    await submit(d).click();
    await expect(error).toContainText('Description is required.');
    await expect(d).toBeVisible();

    await d.locator('#sj-desc').fill('   ');
    await submit(d).click();
    await expect(error).toContainText('Description is required.');
    await expect(d).toBeVisible();
    expect(posts.count).toBe(0);
  });

  test('Cancel closes the dialog and reopening shows every field reset', async ({ page }) => {
    const posts = countJobPosts(page);
    if (await openOrEarlyReturn(page)) {
      expect(posts.count).toBe(0);
      return;
    }

    let d = await openDialog(page);
    await d.locator('#sj-desc').fill(`e2e job ${TS}`);
    await d.locator('#sj-iterations').fill('3');
    await d.locator('#sj-poll').fill('5s');
    await d.locator('[data-testid="start-job-prompt-append"]').fill(`e2e append ${TS}`);
    await expect(d.locator('#sj-desc')).toHaveValue(`e2e job ${TS}`);

    await d.getByRole('button', { name: 'Cancel', exact: true }).click();
    await expect(dialog(page)).toHaveCount(0);

    d = await openDialog(page);
    await expectDefaults(d);
    await expect(d.locator('.alert.alert-error')).toHaveCount(0);
    await d.getByRole('button', { name: 'Cancel', exact: true }).click();
    await expect(dialog(page)).toHaveCount(0);
    expect(posts.count).toBe(0);
  });

  test('Escape closes the dialog and reopening shows an empty description', async ({ page }) => {
    const posts = countJobPosts(page);
    if (await openOrEarlyReturn(page)) {
      expect(posts.count).toBe(0);
      return;
    }

    let d = await openDialog(page);
    const desc = d.locator('#sj-desc');
    await desc.fill(`e2e job ${TS}`);
    await desc.focus();
    await desc.press('Escape');
    await expect(dialog(page)).toHaveCount(0);

    d = await openDialog(page);
    await expect(d.locator('#sj-desc')).toHaveValue('');
    await d.getByRole('button', { name: 'Cancel', exact: true }).click();
    await expect(dialog(page)).toHaveCount(0);
    expect(posts.count).toBe(0);
  });

  test('with an empty list, the empty state "Start a job" button opens the same dialog', async ({ page }) => {
    const posts = countJobPosts(page);
    if (await openOrEarlyReturn(page)) {
      expect(posts.count).toBe(0);
      return;
    }
    if (!listEmpty) {
      await expect(page.getByRole('table', { name: 'Jobs' })).toBeVisible();
      test.info().annotations.push({ type: 'list', description: 'The jobs list is not empty: no empty state to drive.' });
      expect(posts.count).toBe(0);
      return;
    }

    await expect(page.getByText(EMPTY_TITLE)).toBeVisible();
    await page.getByRole('button', { name: 'Start a job' }).click();
    const d = dialog(page);
    await expect(d).toBeVisible();
    await expectDefaults(d);
    await d.getByRole('button', { name: 'Cancel', exact: true }).click();
    await expect(dialog(page)).toHaveCount(0);
    expect(posts.count).toBe(0);
  });
});
