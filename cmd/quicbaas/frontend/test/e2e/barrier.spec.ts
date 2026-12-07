/**
 * barrier.spec.ts
 *
 * Playwright tests for the renamed Security > Barrier surface.
 *
 *   1. #/barrier renders the "Barrier" heading.
 *   2. The legacy hash #/seal still resolves to the Barrier view (back-compat).
 *   3. Sidebar shows a "Barrier" item under SECURITY (no longer "Seal").
 *   4. Strategy badge is visible alongside the page card.
 *   5. URL contract: the page hits /api/v1/barrier/* and never /api/v1/seal/*.
 *   6. The view shows the daemon's real (unsealed) state and no unseal form.
 *   7. CTA buttons do not paint with the old brand red.
 *
 * The spec runs against the real e2e daemon (first-booted and unsealed by
 * global-setup.ts). It observes the page's requests with page.on('request')
 * and never intercepts them. Strategy-specific UI that needs a sealed daemon
 * (shamir init/unseal, software password submit) is exercised by the unit
 * tests in BarrierView.test.ts, because the shared e2e daemon is unsealed.
 */

import { test, expect, type Page, type Request } from '@playwright/test';
import { serverBase, factoryAuthFetch } from './fixtures/_http.ts';
import { FACTORY_STORAGE_STATE } from './fixtures/auth.ts';
import { INSTALL_TO_RGB, computedRgb } from './fixtures/css_color.ts';

test.use({ ignoreHTTPSErrors: true, storageState: FACTORY_STORAGE_STATE });

async function gotoBarrier(page: Page, hash: string): Promise<void> {
  await page.goto('./', { waitUntil: 'networkidle' });
  await page.evaluate((h: string) => { window.location.hash = h; }, hash);
  await page.waitForLoadState('networkidle');
}

// watchLegacyURLs records every request the page issues against
// /api/v1/seal/*: that path is gone and must never be hit. Each test ends by
// asserting the returned list is empty.
function watchLegacyURLs(page: Page): string[] {
  const hits: string[] = [];
  page.on('request', (r: Request) => {
    if (/\/api\/v1\/seal\//.test(r.url())) hits.push(r.url());
  });
  return hits;
}

test.describe('Security > Barrier', () => {

  test('1. #/barrier renders the "Barrier" heading', async ({ page }) => {
    const legacy = watchLegacyURLs(page);
    await gotoBarrier(page, '#/barrier');
    await expect(
      page.getByRole('heading', { name: 'Barrier', exact: true }),
    ).toBeVisible();
    expect(legacy, 'legacy URL hit').toEqual([]);
  });

  test('2. legacy #/seal alias still routes to the Barrier surface', async ({ page }) => {
    const legacy = watchLegacyURLs(page);
    await gotoBarrier(page, '#/seal');
    await expect(
      page.getByRole('heading', { name: 'Barrier', exact: true }),
    ).toBeVisible();
    expect(legacy, 'legacy URL hit').toEqual([]);
  });

  test('3. sidebar exposes "Barrier" (not "Seal") under SECURITY', async ({ page }) => {
    const legacy = watchLegacyURLs(page);
    await page.goto('./', { waitUntil: 'networkidle' });
    // Exact match: a substring 'Barrier' also matches the "Tenant Barrier" item.
    const barrierBtn = page.locator('aside nav').getByRole('button', { name: 'Barrier', exact: true });
    await expect(barrierBtn).toBeVisible();
    const sealBtn = page.locator('aside nav button', { hasText: /^Seal$/ });
    await expect(sealBtn).toHaveCount(0);
    expect(legacy, 'legacy URL hit').toEqual([]);
  });

  test('4. status badge or strategy banner is visible after page load', async ({ page }) => {
    const legacy = watchLegacyURLs(page);
    await gotoBarrier(page, '#/barrier');
    const cardOrAlert = page.locator('.card, [role="alert"]');
    await expect(cardOrAlert.first()).toBeVisible({ timeout: 10_000 });
    expect(legacy, 'legacy URL hit').toEqual([]);
  });

  test('5. URL contract: page hits /api/v1/barrier/status and never /api/v1/seal/*', async ({ page }) => {
    const seenURLs: string[] = [];
    page.on('request', (req: Request) => { seenURLs.push(req.url()); });
    const legacy = watchLegacyURLs(page);

    await gotoBarrier(page, '#/barrier');

    // The view's $effect-driven reload() runs after mount, which can race
    // past waitForLoadState('networkidle'). Poll seenURLs until the status
    // fetch is observed instead of relying on render timing.
    await expect
      .poll(() => seenURLs.some((u) => u.includes('/api/v1/barrier/status')), {
        timeout: 5000,
      })
      .toBeTruthy();

    const hitLegacySeal = seenURLs.some((u) => u.includes('/api/v1/seal/'));
    expect(hitLegacySeal).toBeFalsy();
    expect(legacy, 'legacy URL hit').toEqual([]);
  });

  /**
   * Regression: every primary CTA across the app rendered with a coral/red
   * fill because `--color-primary` was set to the brand orange/red. Make
   * the page render and assert that the resolved background-color of a
   * btn-primary element lives outside the brand red/orange band.
   *
   * On a sealed daemon the Barrier view renders its own btn-primary. The
   * shared e2e daemon is unsealed, so the Barrier view usually has none; the
   * test then measures the Ceremony view's Claim Share button, which always
   * renders. The regression is the global `--color-primary`, which is the
   * same on every view. The measured view is recorded as an annotation.
   */
  test('7. CTA buttons (btn-primary) do not paint with a red/coral fill', async ({ page }) => {
    await page.addInitScript(INSTALL_TO_RGB);
    const legacy = watchLegacyURLs(page);
    await gotoBarrier(page, '#/barrier');

    let cta = page.locator('.btn-primary').first();
    let ctaView: 'barrier' | 'ceremony' = 'barrier';
    if ((await cta.count()) === 0) {
      await gotoBarrier(page, '#/ceremony');
      cta = page.getByTestId('ceremony-claim-share').locator('.btn-primary').first();
      ctaView = 'ceremony';
    }
    test.info().annotations.push({ type: 'cta-view', description: ctaView });
    await expect(cta).toBeVisible({ timeout: 5_000 });

    // Chromium reports the oklch-authored theme color as oklch()/color()
    // in getComputedStyle; computedRgb paints it on a canvas and reads sRGB
    // back, so the parse below always sees rgb(r, g, b). Assert the hue lives
    // outside the brand red band by checking that R is not dominant by a
    // large margin (which is what made the old brand red read as destructive).
    const bg = await computedRgb(cta, 'backgroundColor');
    const m = /rgba?\(\s*(\d+)\s*,\s*(\d+)\s*,\s*(\d+)/.exec(bg);
    expect(m, `unexpected backgroundColor format: ${bg}`).not.toBeNull();
    const r = parseInt(m![1] ?? '0', 10);
    const g = parseInt(m![2] ?? '0', 10);
    const b = parseInt(m![3] ?? '0', 10);
    // Brand red lived around rgb(220, 80, 50) — R ≫ G and R ≫ B.
    // The new primary lives in the blue band — R should NOT dominate.
    expect(r - Math.max(g, b)).toBeLessThan(60);
    expect(legacy, 'legacy URL hit').toEqual([]);
  });

  test("6. the barrier view shows the daemon's real (unsealed) state, with no unseal form", async ({ page }) => {
    const legacy = watchLegacyURLs(page);

    const res = await factoryAuthFetch(`${serverBase()}/api/v1/barrier/status`);
    const text = await res.text();

    await gotoBarrier(page, '#/barrier');

    if (res.status === 500 || res.status === 503) {
      // The barrier is not available on this daemon: the view says so.
      await expect(page.getByTestId('barrier-disabled-banner')).toBeVisible({ timeout: 10_000 });
      test.info().annotations.push({
        type: 'barrier-state',
        description: `status ${res.status} (barrier not available)`,
      });
    } else {
      expect(res.ok, `GET /api/v1/barrier/status: ${res.status} ${text}`).toBeTruthy();
      const body = JSON.parse(text) as { sealed?: unknown; strategy?: unknown; mode?: unknown };
      expect(Boolean(body.sealed), 'global-setup leaves the shared e2e daemon unsealed').toBe(false);

      await expect(
        page.locator(
          '[data-testid="barrier-strategy-software-unsealed"], [data-testid="barrier-strategy-shamir-unsealed"], [data-testid="barrier-auto-unseal-active"], [data-testid="barrier-strategy-disabled"]',
        ).first(),
      ).toBeVisible({ timeout: 10_000 });
      await expect(page.getByLabel(/Unseal password/i)).toHaveCount(0);
      await expect(page.getByTestId('barrier-strategy-software')).toHaveCount(0);
      await expect(page.getByTestId('barrier-strategy-shamir-unseal')).toHaveCount(0);

      test.info().annotations.push({
        type: 'barrier-state',
        description: `strategy=${String(body.strategy ?? body.mode)} sealed=${String(body.sealed)}`,
      });
    }
    expect(legacy, 'legacy URL hit').toEqual([]);
  });
});
