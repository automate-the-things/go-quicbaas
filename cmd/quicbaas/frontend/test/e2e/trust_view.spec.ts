/**
 * trust_view.spec.ts
 *
 * Operational tests for Security > Trust (#/trust) against a real daemon.
 * The spec makes no server writes: the AIA flow is driven only to its
 * client-side validation error, and the root pool is read-only.
 *
 * Tests (run serially):
 *  1. Page renders: "Trust" heading, "Go to trust bootstrap wizard" and
 *     "Refresh root pool" buttons; the root pool endpoint is probed
 *     (gated state on 503).
 *  2. Root pool: the "Cross-Signed Root Pool" card loads with no error alert
 *     (gated: the card shows its role="alert" error instead); Refresh keeps it
 *     error-free.
 *  3. AIA error state: "Import Issuing CAs" with an empty #aia-chain shows the
 *     alert "Paste at least one PEM-encoded certificate." (line 90) and sends
 *     no request.
 *  4. Bootstrap wizard: the header button navigates to a hash ending #/bootstrap.
 *
 * Verified selectors (cmd/quicbaas/frontend/src/views/security/TrustView.svelte):
 *  - Title:              PageHeader title="Trust"                          (line 145)
 *  - Bootstrap button:   aria-label="Go to trust bootstrap wizard"         (line 147)
 *  - Root pool heading:  h3 "Cross-Signed Root Pool"                       (line 157)
 *  - Refresh root pool:  aria-label="Refresh root pool"                    (line 158)
 *  - Root pool error:    role="alert" in the root pool card                (line 164)
 *  - AIA textarea:       #aia-chain                                        (line 199)
 *  - AIA error:          role="alert"                                      (line 207)
 *  - AIA submit:         button "Import Issuing CAs"                       (line 214)
 *  - DANE inputs:        #dane-name (229), #dane-port (233); alerts 247/250
 *
 * REST endpoints:
 *  GET /api/v1/trust/cross-signed-roots   (probe)
 *
 * GATING: a 503 from the probe means the trust subsystem is unavailable in
 * this daemon profile; the root pool test then asserts the card's role="alert"
 * error and records a "gated" annotation.
 */

import { test, expect, type Page } from '@playwright/test';
import { serverBase, factoryAuthFetch } from './fixtures/_http.ts';
import { FACTORY_STORAGE_STATE } from './fixtures/auth.ts';

test.use({ ignoreHTTPSErrors: true, storageState: FACTORY_STORAGE_STATE });

// ---------------------------------------------------------------------------
// Navigation helper
// ---------------------------------------------------------------------------

async function gotoTrust(page: Page, hash = '#/trust'): Promise<void> {
  await page.goto('./', { waitUntil: 'networkidle' });
  await page.evaluate((h) => { window.location.hash = h; }, hash);
  await page.waitForLoadState('networkidle');
  await expect(page.locator('.loading.loading-spinner')).toHaveCount(0, { timeout: 10_000 });
}

function rootPoolCard(page: Page) {
  return page.locator('.card').filter({
    has: page.getByRole('heading', { name: 'Cross-Signed Root Pool' }),
  });
}

let gated = false;
let gatedReason = '';

// ---------------------------------------------------------------------------
// Tests
// ---------------------------------------------------------------------------

test.describe.serial('Security > Trust — root pool, AIA validation and bootstrap link', () => {
  test('1. Trust page renders heading and header controls', async ({ page }) => {
    const probe = await factoryAuthFetch(`${serverBase()}/api/v1/trust/cross-signed-roots`);
    if (probe.status === 503) {
      gated = true;
      gatedReason = `GET /api/v1/trust/cross-signed-roots returned 503: ${await probe.text()}`;
      test.info().annotations.push({ type: 'gated', description: gatedReason });
    } else {
      expect(
        probe.ok,
        `GET /api/v1/trust/cross-signed-roots expected 2xx or 503, got ${probe.status}: ${await probe.text()}`,
      ).toBe(true);
    }

    await gotoTrust(page);
    await expect(page.getByRole('heading', { name: 'Trust', exact: true })).toBeVisible();
    await expect(page.getByRole('button', { name: 'Go to trust bootstrap wizard' })).toBeVisible();
    await expect(page.getByRole('button', { name: 'Refresh root pool' })).toBeVisible();
  });

  test('2. Cross-signed root pool loads without an error alert', async ({ page }) => {
    await gotoTrust(page);
    const card = rootPoolCard(page);
    await expect(card).toBeVisible();

    if (gated) {
      test.info().annotations.push({ type: 'gated', description: gatedReason });
      await expect(card.getByRole('alert')).toBeVisible({ timeout: 10_000 });
      return;
    }

    await expect(card.getByRole('alert')).toHaveCount(0);
    await page.getByRole('button', { name: 'Refresh root pool' }).click();
    await expect(page.getByRole('button', { name: 'Refresh root pool' })).toBeEnabled({ timeout: 10_000 });
    await expect(card.getByRole('alert')).toHaveCount(0);
  });

  test('3. AIA import with an empty chain shows the PEM validation alert', async ({ page }) => {
    await gotoTrust(page);

    let aiaRequests = 0;
    page.on('request', (req) => {
      if (req.method() === 'POST' && req.url().includes('/api/v1/trust')) aiaRequests++;
    });

    await page.locator('#aia-chain').fill('');
    await page.getByRole('button', { name: 'Import Issuing CAs' }).click();

    const aiaCard = page.locator('.card').filter({ has: page.locator('#aia-chain') });
    await expect(aiaCard.getByRole('alert')).toHaveText('Paste at least one PEM-encoded certificate.');
    expect(aiaRequests, 'an empty chain must not send an AIA request').toBe(0);
  });

  test('4. Bootstrap wizard button navigates to #/bootstrap', async ({ page }) => {
    await gotoTrust(page);
    await page.getByRole('button', { name: 'Go to trust bootstrap wizard' }).click();
    await expect.poll(() => page.evaluate(() => window.location.hash)).toMatch(/#\/bootstrap$/);
  });
});
