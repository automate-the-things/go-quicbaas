/**
 * Orchestrator > Cost Tracking — Playwright E2E spec against a real daemon (read-only).
 *
 * Flows (serial):
 *   1. The view renders its title, the "Spend scope" breadcrumb with the
 *      current "Tenant" crumb and the "Spend range" select at "all" (or the
 *      gated state when the deployment records no provider consumption).
 *   2. The report loads: the Spend section shows the list-price, billed and
 *      energy figures, and the breakdown card shows "No spend recorded" or
 *      child rows.
 *   3. Each range (24h, 7d, 30d, then all) re-reads the report without an error:
 *      each range's GET /orchestrator/cost answers 200 and carries a `from`
 *      that is now minus the range's window; the "all" request has no `from`.
 *   4. The #/cost-tracking alias renders the same view.
 *
 * Nothing is written: the limit editors (edit-tenant-limits,
 * edit-agent-limits) and the child drill-down are not touched.
 *
 * Verified selectors (src/views/orchestrator/CostView.svelte):
 *   - PageHeader title "Cost Tracking" (264-268).
 *   - nav[aria-label="Spend scope"] (272); the last crumb carries
 *     aria-current="location" and is disabled (274-283).
 *   - Range select aria-label "Spend range", data-testid "spend-range"
 *     (313-323); options from src/lib/cost.ts 368-373: all, 24h, 7d, 30d.
 *   - Load error div[role="alert"].alert-error (327-330), text from
 *     spendErrorMessage (src/lib/cost.ts 601-615).
 *   - "Loading spend…" (334).
 *   - section[aria-label="Spend"] (343) with data-testid scope-cost (346),
 *     scope-billed (351), scope-energy (364).
 *   - Breakdown card heading "By <level>" or "Breakdown" (505-507), EmptyState
 *     "No spend recorded" (513-516) or child rows (518-525).
 *   - Aliases: #/cost-tracking (router.svelte.ts 226).
 *
 * REST (sdk/typescript/src/rest.ts):
 *   - GET /api/v1/orchestrator/cost?tenant_id=system (probe; 1232, 1250-1265)
 */
import { test, expect, type Page } from '@playwright/test';
import { SYSTEM_TENANT_ID, serverBase, authFetch } from './fixtures/_http.ts';

test.use({ ignoreHTTPSErrors: true });

// ---------------------------------------------------------------------------
// Navigation helpers
// ---------------------------------------------------------------------------

async function gotoCost(page: Page, hash = '#/cost'): Promise<void> {
  await page.goto('./', { waitUntil: 'networkidle' });
  await page.evaluate((h) => { window.location.hash = h; }, hash);
  await page.waitForLoadState('networkidle');
  await expect(page.locator('.loading.loading-spinner')).toHaveCount(0, { timeout: 10_000 });
}

// ---------------------------------------------------------------------------
// Shared test state
// ---------------------------------------------------------------------------

const COST_URL = `${serverBase()}/api/v1/orchestrator/cost?tenant_id=${encodeURIComponent(SYSTEM_TENANT_ID)}`;
const GATED_TEXT = 'This deployment is not recording provider consumption, so spend cannot be reported.';
// The `from` window each range asks for (src/lib/cost.ts spendRangeFrom).
const WINDOW_MS: Record<string, number> = {
  '24h': 86_400_000,
  '7d': 7 * 86_400_000,
  '30d': 30 * 86_400_000,
};

// null = not probed yet; true = the cost endpoint answered 503.
let gated: boolean | null = null;

async function probeCost(): Promise<boolean> {
  if (gated !== null) return gated;
  const resp = await authFetch(COST_URL);
  if (resp.status === 503) {
    gated = true;
  } else if (resp.ok) {
    gated = false;
  } else {
    const body = await resp.text().catch(() => '');
    throw new Error(`GET orchestrator/cost answered ${resp.status}: ${body}`);
  }
  return gated;
}

function loadError(page: Page) {
  return page.locator('div[role="alert"].alert-error');
}

async function assertGatedState(page: Page): Promise<void> {
  await gotoCost(page);
  await expect(loadError(page)).toContainText(GATED_TEXT);
}

async function expectReportLoaded(page: Page): Promise<void> {
  await expect(page.getByText('Loading spend…', { exact: true })).toHaveCount(0, { timeout: 15_000 });
  await expect(loadError(page)).toHaveCount(0);
  const spend = page.locator('section[aria-label="Spend"]');
  await expect(spend).toBeVisible();
  for (const id of ['scope-cost', 'scope-billed', 'scope-energy']) {
    await expect(spend.getByTestId(id)).toHaveText(/\S/);
  }
}

// ---------------------------------------------------------------------------
// Tests
// ---------------------------------------------------------------------------

test.describe.serial('Orchestrator > Cost Tracking — read the spend report across ranges', () => {

  test('1. The Cost Tracking view renders its title, scope breadcrumb and range (or the gated state)', async ({ page }) => {
    if (await probeCost()) {
      await assertGatedState(page);
      test.info().annotations.push({
        type: 'gated',
        description: `GET /api/v1/orchestrator/cost answered 503; the view shows "${GATED_TEXT}".`,
      });
      return;
    }
    await gotoCost(page);
    await expect(page.getByRole('heading', { name: 'Cost Tracking', exact: true })).toBeVisible();
    const crumb = page.locator('nav[aria-label="Spend scope"]').getByRole('button', { name: 'Tenant', exact: true });
    await expect(crumb).toBeVisible();
    await expect(crumb).toBeDisabled();
    await expect(crumb).toHaveAttribute('aria-current', 'location');
    await expect(page.getByTestId('spend-range')).toHaveValue('all');
    await expect(page.getByLabel('Spend range', { exact: true })).toBeVisible();
  });

  test('2. The report shows the spend figures and the breakdown', async ({ page }) => {
    if (await probeCost()) { await assertGatedState(page); return; }
    await gotoCost(page);
    await expectReportLoaded(page);

    // The drill-down card is the first card whose heading is "By <level>" or "Breakdown" (502-507).
    const breakdown = page.locator('.card')
      .filter({ has: page.locator('h3', { hasText: /^\s*(By \S+|Breakdown)\s*$/ }) })
      .first();
    await expect(breakdown).toBeVisible();
    const empty = breakdown.getByText('No spend recorded', { exact: true });
    const rows = breakdown.locator('.divide-y > button');
    const deepest = breakdown.getByText('This is the deepest level of the attribution chain', { exact: false });
    await expect(empty.or(rows.first()).or(deepest).first()).toBeVisible();

    let outcome: string;
    if (await empty.isVisible()) {
      outcome = 'The breakdown shows "No spend recorded".';
    } else if (await rows.count() > 0) {
      outcome = `The breakdown lists ${await rows.count()} child row(s).`;
    } else {
      outcome = 'The scope is the deepest level; the breakdown has no children.';
    }
    test.info().annotations.push({ type: 'breakdown', description: outcome });

    // The admin is a system-tenant account and cost settings are tenant-only
    // (the server answers 403 to the system tenant): the settings panel says
    // so, as a note rather than an error, and Save stays disabled.
    const settings = page.locator('section[data-testid="cost-settings"]');
    await expect(settings.getByTestId('cost-settings-per-tenant')).toBeVisible();
    await expect(settings.getByRole('button', { name: 'Save' })).toBeDisabled();
  });

  test('3. Each spend range re-reads the report without an error', async ({ page }) => {
    if (await probeCost()) { await assertGatedState(page); return; }
    await gotoCost(page);
    await expectReportLoaded(page);
    const range = page.getByTestId('spend-range');
    for (const value of ['24h', '7d', '30d', 'all']) {
      const resp = page.waitForResponse((r) => {
        const u = new URL(r.url());
        return u.pathname.endsWith('/orchestrator/cost')
          && r.request().method() === 'GET'
          && (value === 'all' ? !u.searchParams.has('from') : u.searchParams.has('from'));
      });
      await range.selectOption(value);
      const r = await resp;
      expect(r.status(), `GET orchestrator/cost for range ${value}`).toBe(200);
      if (value !== 'all') {
        const from = Date.parse(new URL(r.url()).searchParams.get('from') ?? '');
        expect(Number.isFinite(from), `range ${value} sends a parseable from`).toBe(true);
        expect(Math.abs((Date.now() - from) - WINDOW_MS[value]), `range ${value} from window`)
          .toBeLessThan(5 * 60_000);
      }
      await expect(range).toHaveValue(value);
      await expectReportLoaded(page);
    }
  });

  test('4. The #/cost-tracking alias renders the Cost Tracking view', async ({ page }) => {
    if (await probeCost()) { await assertGatedState(page); return; }
    await gotoCost(page, '#/cost-tracking');
    await expect(page.getByRole('heading', { name: 'Cost Tracking', exact: true })).toBeVisible();
    await expect(page.getByTestId('spend-range')).toBeVisible();
  });
});
