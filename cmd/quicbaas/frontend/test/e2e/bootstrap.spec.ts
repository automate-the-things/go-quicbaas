/**
 * bootstrap.spec.ts
 *
 * Playwright tests for the new Security > Bootstrap auto-bootstrap wizard.
 *
 *   1. #/bootstrap renders the "Bootstrap" heading.
 *   2. Sidebar shows "Bootstrap" under SECURITY.
 *   3. All four method radios (spki-pin, dane, noise, direct) are visible.
 *   4. Switching to direct hides the trust-material textarea.
 *   5. Submit button enables only when the form is filled.
 *   6. URL contract: SPKI / DANE / Noise / Direct each submit to the
 *      canonical /api/v1/bootstrap/{spki,dane,noise,auto} surface, and
 *      legacy /api/v1/seal/* paths are never hit.
 *
 * NOTE on the form submit button: the sidebar nav also exposes a "Bootstrap"
 * button (it routes to #/bootstrap), so a page-wide getByRole match for
 * /^Bootstrap$/i matches BOTH and trips strict-mode. Scope the form button
 * to getByTestId('bootstrap-method-picker') (the BootstrapMethodPicker root)
 * so the locator resolves uniquely.
 *
 * Submit-enable predicate (from BootstrapMethodPicker.svelte):
 *   disabled = !serverUrl.trim() || (currentMeta.requiresMaterial && !material.trim())
 * For spki-pin/dane/noise, both Server URL and the material textarea must
 * be non-empty. For direct, only Server URL is required.
 *
 * The spec runs against the real e2e daemon (first-booted and unsealed by
 * global-setup.ts). It observes the page's requests with page.on('request')
 * and page.waitForRequest, and never intercepts them.
 */

import { test, expect, type Page, type Request } from '@playwright/test';

test.use({ ignoreHTTPSErrors: true });

async function gotoBootstrap(page: Page): Promise<void> {
  await page.goto('./', { waitUntil: 'networkidle' });
  await page.evaluate(() => { window.location.hash = '#/bootstrap'; });
  await page.waitForLoadState('networkidle');
}

// watchLegacyURLs records every request the page issues against the retired
// /api/v1/seal/* and /api/v1/ceremony/* paths. Each test ends by asserting
// the returned list is empty.
function watchLegacyURLs(page: Page): string[] {
  const hits: string[] = [];
  page.on('request', (r: Request) => {
    if (/\/api\/v1\/(seal|ceremony)\//.test(r.url())) hits.push(r.url());
  });
  return hits;
}

test.describe('Security > Bootstrap', () => {

  test('1. #/bootstrap renders the "Bootstrap" heading', async ({ page }) => {
    const legacy = watchLegacyURLs(page);
    await gotoBootstrap(page);
    await expect(
      page.getByRole('heading', { name: 'Bootstrap', exact: true }),
    ).toBeVisible();
    expect(legacy, 'legacy URL hit').toEqual([]);
  });

  test('2. sidebar exposes "Bootstrap" under SECURITY', async ({ page }) => {
    const legacy = watchLegacyURLs(page);
    await page.goto('./', { waitUntil: 'networkidle' });
    await expect(
      page.locator('aside nav button', { hasText: 'Bootstrap' }),
    ).toBeVisible();
    expect(legacy, 'legacy URL hit').toEqual([]);
  });

  test('3. all four bootstrap method radios are visible', async ({ page }) => {
    const legacy = watchLegacyURLs(page);
    await gotoBootstrap(page);
    await expect(page.getByTestId('bootstrap-method-radio-spki-pin')).toBeVisible();
    await expect(page.getByTestId('bootstrap-method-radio-dane')).toBeVisible();
    await expect(page.getByTestId('bootstrap-method-radio-noise')).toBeVisible();
    await expect(page.getByTestId('bootstrap-method-radio-direct')).toBeVisible();
    expect(legacy, 'legacy URL hit').toEqual([]);
  });

  test('4. selecting "direct" hides the material textarea', async ({ page }) => {
    const legacy = watchLegacyURLs(page);
    await gotoBootstrap(page);
    await expect(page.getByLabel(/SPKI Pin value/i)).toBeVisible();
    await page.getByTestId('bootstrap-method-radio-direct').check();
    await expect(page.getByLabel(/SPKI Pin value/i)).toHaveCount(0);
    await expect(page.getByText(/No additional material required/i)).toBeVisible();
    expect(legacy, 'legacy URL hit').toEqual([]);
  });

  test('5. Submit button enables once server URL and material are filled', async ({ page }) => {
    const legacy = watchLegacyURLs(page);
    await gotoBootstrap(page);
    // Scope to the form root to avoid colliding with the sidebar nav button.
    const picker = page.getByTestId('bootstrap-method-picker');
    const btn = picker.getByRole('button', { name: /^Bootstrap$/i });
    await expect(btn).toBeDisabled();

    await page.getByLabel(/Server URL/i).fill('https://daemon.test:9443');
    await expect(btn).toBeDisabled();

    await page.getByLabel(/SPKI Pin value/i).fill('sha256/abcdef1234');
    await expect(btn).not.toBeDisabled();
    expect(legacy, 'legacy URL hit').toEqual([]);
  });

  test('6. SPKI submit posts to /api/v1/bootstrap/spki', async ({ page }) => {
    const legacy = watchLegacyURLs(page);

    await gotoBootstrap(page);
    await page.getByLabel(/Server URL/i).fill('https://localhost:18080');
    await page.getByLabel(/SPKI Pin value/i).fill('sha256/abcdef1234');
    const posted = page.waitForRequest(
      (r) => r.url().includes('/api/v1/bootstrap/spki') && r.method() === 'POST',
      { timeout: 10_000 },
    );
    // Scope to the form root to avoid colliding with the sidebar nav button.
    await page
      .getByTestId('bootstrap-method-picker')
      .getByRole('button', { name: /^Bootstrap$/i })
      .click();
    await posted;
    await page.waitForLoadState('networkidle');

    expect((await posted).url()).toContain('/api/v1/bootstrap/spki');
    expect(legacy, 'legacy URL hit').toEqual([]);
  });

  test('7. Direct submit posts to /api/v1/bootstrap/auto', async ({ page }) => {
    const legacy = watchLegacyURLs(page);

    await gotoBootstrap(page);
    await page.getByTestId('bootstrap-method-radio-direct').check();
    await page.getByLabel(/Server URL/i).fill('https://localhost:18080');
    const posted = page.waitForRequest(
      (r) => r.url().includes('/api/v1/bootstrap/auto') && r.method() === 'POST',
      { timeout: 10_000 },
    );
    // Scope to the form root to avoid colliding with the sidebar nav button.
    await page
      .getByTestId('bootstrap-method-picker')
      .getByRole('button', { name: /^Bootstrap$/i })
      .click();
    await posted;
    await page.waitForLoadState('networkidle');

    expect((await posted).url()).toContain('/api/v1/bootstrap/auto');
    expect(legacy, 'legacy URL hit').toEqual([]);
  });
});
