/**
 * Data > Time-Series — Playwright E2E spec against a real daemon.
 *
 * Flows (serial):
 *   1. The view renders its title, the "Write Point" button and the "Query"
 *      button (or the gated state when time-series storage is off).
 *   2. Querying with an empty metric shows "Metric name is required." in the
 *      query card.
 *   3. The Write data point dialog rejects an empty metric, an empty value
 *      and tags that are not a JSON object.
 *   4. Writing a point (value 42.5, tags {"e2e":"<ts>"}) shows
 *      "Data point written.", closes the dialog and lists the metric (or the
 *      server's refusal in the dialog). The refusal counts only when the
 *      daemon answered POST /api/v1/timeseries/write 501 "timeseries support
 *      not compiled - build with -tags timeseries" or 500 "timeseries service
 *      not available" and the dialog shows that message (fixtures/refusal.ts); success needs a 2xx.
 *   5. The query card, with Start/End five minutes either side of the write,
 *      is re-run (bounded, 15 s) until the results show the 42.5 point with
 *      its e2e tag; "No data points found" fails. Each query must answer
 *      2xx. An unmatched search shows "No points match the search.".
 *   6. A query for a metric that was never written answers 2xx and shows
 *      "No data points found for the given criteria.".
 *   7. Delete asks for confirmation, shows the deleted toast and removes the row.
 *
 * Verified selectors (src/views/data/TimeSeriesView.svelte):
 *   - PageHeader title "Time-Series" (203); header button "Write Point" (205-213).
 *   - Subsystem off: .alert.alert-info role="alert"
 *     "Time series storage is not enabled on this node." (217-226) and
 *     "Subsystem disabled." (243).
 *   - Metric rows div[role="button"] (254-263); row buttons aria-label
 *     "Query <metric>" (265-272) and "Delete series <metric>" (273-280).
 *   - Query card: metric placeholder "cpu.usage" (295-300), error
 *     .alert.alert-error (321-323), button "Query" (325-337).
 *   - Results heading 'Results for "<metric>"' with "<n> points" (346-349);
 *     DataTable searchLabel "Search points", noMatchText
 *     "No points match the search." (350-358); value cell (362).
 *   - dialog[aria-label="Delete series confirmation"] (375), "Delete" (383-386).
 *   - dialog[aria-label="Write data point dialog"] (395): metric placeholder
 *     "cpu.usage" (405-410), Value placeholder "42.5" (424-430), Tags
 *     placeholder 'e.g. {"host":"web-01"}' (435-440), error .alert.alert-error
 *     (399-401), "Write" (445-448). The timestamp is left blank (now, 164).
 *   - Toasts: "Data point written." (168), 'Series "<metric>" deleted.' (191).
 *
 * REST (sdk/typescript/src/rest.ts):
 *   - GET    /api/v1/timeseries/metrics                (probe; 1736-1739)
 *   - POST   /api/v1/timeseries/query                  (start_time/end_time, RFC 3339; 1715-1733)
 *   - DELETE /api/v1/timeseries/series with body {"metric": <metric>} (afterAll cleanup; 1742-1746)
 */
import { test, expect, type Page, type Response } from '@playwright/test';
import { serverBase, authFetch } from './fixtures/_http.ts';
import { cleanupSeriesIfWritten } from './fixtures/timeseries_cleanup.ts';
import { respondsTo, expectDaemonRefusal, expectDaemonSuccess, TIMESERIES_UNAVAILABLE } from './fixtures/refusal.ts';

test.use({ ignoreHTTPSErrors: true });

// ---------------------------------------------------------------------------
// Navigation helpers
// ---------------------------------------------------------------------------

async function gotoTimeSeries(page: Page): Promise<void> {
  await page.goto('./', { waitUntil: 'networkidle' });
  await page.evaluate((h) => { window.location.hash = h; }, '#/timeseries');
  await page.waitForLoadState('networkidle');
  await expect(page.locator('.loading.loading-spinner')).toHaveCount(0, { timeout: 10_000 });
}

// ---------------------------------------------------------------------------
// Shared test state
// ---------------------------------------------------------------------------

const TS = Date.now();
const METRIC = `e2e_ts_${TS}`;
const TAGS = `{"e2e":"${TS}"}`;
const METRICS_URL = `${serverBase()}/api/v1/timeseries/metrics`;
const SERIES_URL = `${serverBase()}/api/v1/timeseries/series`;

// null = not probed yet; true = time-series storage is off.
let gated: boolean | null = null;
// true once the server refused the write; the dependent tests return early.
let refused = false;
// Epoch milliseconds of the write in test 4; test 5 queries a window around it.
let writtenAt = 0;
// Set just before test 4 clicks Write: only that click can create the series.
// While it stays false (every test gated, or test 4 never reached the click)
// the teardown skips the DELETE, which a daemon without time-series would
// answer 501.
let mayHaveWritten = false;
const UNWRITTEN_METRIC = `e2e-ts-unwritten-${TS}`;

// localMinute formats a time as the `YYYY-MM-DDTHH:mm` value a
// datetime-local input takes, in the browser's (the runner's) local zone.
function localMinute(ms: number): string {
  const d = new Date(ms);
  const p = (n: number) => String(n).padStart(2, '0');
  return `${d.getFullYear()}-${p(d.getMonth() + 1)}-${p(d.getDate())}T${p(d.getHours())}:${p(d.getMinutes())}`;
}

// queryWindow fills the query card's metric, Start and End (a window of
// five minutes either side of `aroundMs`), clicks Query and returns the
// daemon's answer to the query request.
async function queryWindow(page: Page, metric: string, aroundMs: number): Promise<Response> {
  const card = queryCard(page);
  await card.getByPlaceholder('cpu.usage').fill(metric);
  const range = card.locator('input[type="datetime-local"]');
  await range.nth(0).fill(localMinute(aroundMs - 5 * 60_000));
  await range.nth(1).fill(localMinute(aroundMs + 5 * 60_000));
  const answer = page.waitForResponse(respondsTo('POST', '/api/v1/timeseries/query'));
  await card.getByRole('button', { name: 'Query', exact: true }).click();
  return await answer;
}

async function probeMetrics(): Promise<boolean> {
  if (gated !== null) return gated;
  const resp = await authFetch(METRICS_URL);
  if (resp.ok) {
    gated = false;
    return gated;
  }
  const body = await resp.text().catch(() => '');
  // Mirror the view's own gate (src/lib/capabilities.ts unavailableReason):
  // any 501 means the subsystem is off on this node (the server redacts the
  // 5xx body to "not_implemented: ..."), 408/500 only with the phrase.
  if (resp.status === 501 || resp.status === 503 ||
      ([408, 500].includes(resp.status) && /not (available|configured|compiled)/i.test(body))) {
    gated = true;
    return gated;
  }
  throw new Error(`GET timeseries/metrics answered ${resp.status}: ${body}`);
}

async function assertGatedState(page: Page): Promise<void> {
  await gotoTimeSeries(page);
  await expect(page.locator('.alert.alert-info', { hasText: 'Time series storage is not enabled on this node.' })).toBeVisible();
  await expect(page.getByText('Subsystem disabled.', { exact: true })).toBeVisible();
  await expect(page.getByRole('button', { name: 'Write Point', exact: true })).toBeDisabled();
}

function metricRow(page: Page) {
  return page.locator('div[role="button"]').filter({ hasText: METRIC });
}

function queryCard(page: Page) {
  return page.locator('.card').filter({ has: page.getByRole('button', { name: 'Query', exact: true }) });
}

async function openWriteDialog(page: Page) {
  await page.getByRole('button', { name: 'Write Point', exact: true }).click();
  const dialog = page.locator('dialog[aria-label="Write data point dialog"]');
  await expect(dialog).toBeVisible();
  return dialog;
}

async function cleanupSeries(): Promise<void> {
  await cleanupSeriesIfWritten(mayHaveWritten, SERIES_URL, METRIC, authFetch);
}

// ---------------------------------------------------------------------------
// Tests
// ---------------------------------------------------------------------------

test.describe.serial('Data > Time-Series — write, query and delete a series', () => {

  test.afterAll(async () => {
    await cleanupSeries();
  });

  test('1. The Time-Series view renders its title, Write Point and Query (or the gated state)', async ({ page }) => {
    if (await probeMetrics()) {
      await assertGatedState(page);
      test.info().annotations.push({
        type: 'gated',
        description: 'GET /api/v1/timeseries/metrics says time-series storage is off; the view shows "Time series storage is not enabled on this node." and disables Write Point.',
      });
      return;
    }
    await gotoTimeSeries(page);
    await expect(page.getByRole('heading', { name: 'Time-Series', exact: true })).toBeVisible();
    await expect(page.getByRole('button', { name: 'Write Point', exact: true })).toBeEnabled();
    await expect(page.getByRole('button', { name: 'Query', exact: true })).toBeVisible();
  });

  test('2. Querying with an empty metric shows "Metric name is required."', async ({ page }) => {
    if (await probeMetrics()) { await assertGatedState(page); return; }
    await gotoTimeSeries(page);
    const card = queryCard(page);
    await card.getByPlaceholder('cpu.usage').fill('');
    await card.getByRole('button', { name: 'Query', exact: true }).click();
    await expect(card.locator('.alert.alert-error')).toHaveText('Metric name is required.');
  });

  test('3. The Write data point dialog rejects an empty metric, an empty value and bad tags', async ({ page }) => {
    if (await probeMetrics()) { await assertGatedState(page); return; }
    await gotoTimeSeries(page);
    const dialog = await openWriteDialog(page);
    const error = dialog.locator('.alert.alert-error');
    const submit = dialog.getByRole('button', { name: 'Write', exact: true });

    await dialog.getByPlaceholder('cpu.usage').fill('');
    await submit.click();
    await expect(error).toHaveText('Metric name is required.');

    await dialog.getByPlaceholder('cpu.usage').fill(METRIC);
    await dialog.getByPlaceholder('42.5').fill('');
    await submit.click();
    await expect(error).toHaveText('Value must be a number.');

    await dialog.getByPlaceholder('42.5').fill('42.5');
    await dialog.getByPlaceholder('e.g. {"host":"web-01"}').fill('{bad');
    await submit.click();
    await expect(error).toHaveText('Tags must be valid JSON object, e.g. {"host":"web-01"}');
  });

  test('4. Writing a point shows the toast, closes the dialog and lists the metric (or the refusal)', async ({ page }) => {
    if (await probeMetrics()) { await assertGatedState(page); return; }
    await gotoTimeSeries(page);
    const dialog = await openWriteDialog(page);
    await dialog.getByPlaceholder('cpu.usage').fill(METRIC);
    await dialog.getByPlaceholder('42.5').fill('42.5');
    await dialog.getByPlaceholder('e.g. {"host":"web-01"}').fill(TAGS);
    const answer = page.waitForResponse(respondsTo('POST', '/api/v1/timeseries/write'));
    writtenAt = Date.now();
    mayHaveWritten = true;
    await dialog.getByRole('button', { name: 'Write', exact: true }).click();
    const resp = await answer;

    const failure = dialog.locator('.alert.alert-error');
    const written = page.getByText('Data point written.', { exact: true });
    await expect(failure.or(written).first()).toBeVisible();
    if (await failure.isVisible()) {
      const message = await expectDaemonRefusal(resp, failure, TIMESERIES_UNAVAILABLE);
      refused = true;
      test.info().annotations.push({
        type: 'refused',
        description: `The server refused the write: ${message}`,
      });
      return;
    }
    expectDaemonSuccess(resp);
    await expect(dialog).toBeHidden();
    await expect(metricRow(page)).toBeVisible();
  });

  test('5. Querying the metric over a window around the write shows the 42.5 point with its tag and the search no-match text', async ({ page }) => {
    if (await probeMetrics()) { await assertGatedState(page); return; }
    if (refused) return;
    expect(writtenAt, 'test 4 recorded the write time').toBeGreaterThan(0);
    await gotoTimeSeries(page);

    const heading = page.locator('h2', { hasText: `Results for "${METRIC}"` });
    const noData = queryCard(page).locator('.alert.alert-error', { hasText: 'No data points found for the given criteria.' });
    const point = page.locator('tr')
      .filter({ has: page.getByRole('cell', { name: '42.5', exact: true }) })
      .filter({ hasText: `"e2e":"${TS}"` });
    // The point may take a moment to become readable: re-run the query until
    // it shows, bounded. "No data" never satisfies the check.
    await expect(async () => {
      expectDaemonSuccess(await queryWindow(page, METRIC, writtenAt));
      await expect(heading).toBeVisible({ timeout: 3_000 });
      await expect(point.first()).toBeVisible({ timeout: 2_000 });
    }).toPass({ timeout: 15_000 });
    await expect(noData).toHaveCount(0);
    await expect(heading).toContainText('points');
    await expect(page.getByRole('cell', { name: '42.5', exact: true }).first()).toBeVisible();
    test.info().annotations.push({ type: 'query', description: `The query answered: ${await heading.innerText()}` });

    const search = page.getByTestId('data-table-search');
    await expect(search).toHaveAttribute('aria-label', 'Search points');
    await search.fill(`no-such-${TS}`);
    await expect(page.getByTestId('data-table-no-match')).toContainText('No points match the search.');
    await search.fill('');
    await expect(page.getByRole('cell', { name: '42.5', exact: true }).first()).toBeVisible();
  });

  test('6. Querying a metric that was never written shows "No data points found for the given criteria."', async ({ page }) => {
    if (await probeMetrics()) { await assertGatedState(page); return; }
    await gotoTimeSeries(page);
    expectDaemonSuccess(await queryWindow(page, UNWRITTEN_METRIC, Date.now()));
    await expect(queryCard(page).locator('.alert.alert-error'))
      .toHaveText('No data points found for the given criteria.');
    await expect(page.locator('h2', { hasText: `Results for "${UNWRITTEN_METRIC}"` })).toHaveCount(0);
  });

  test('7. Delete asks for confirmation, shows the deleted toast and removes the row', async ({ page }) => {
    if (await probeMetrics()) { await assertGatedState(page); return; }
    if (refused) return;
    await gotoTimeSeries(page);
    await page.getByRole('button', { name: `Delete series ${METRIC}`, exact: true }).click();
    const confirm = page.locator('dialog[aria-label="Delete series confirmation"]');
    await expect(confirm).toBeVisible();
    await confirm.getByRole('button', { name: 'Delete', exact: true }).click();
    await expect(page.getByText(`Series "${METRIC}" deleted.`, { exact: true })).toBeVisible();
    await expect(metricRow(page)).toHaveCount(0);
  });
});
