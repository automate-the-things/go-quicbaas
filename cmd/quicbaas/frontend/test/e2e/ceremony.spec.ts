/**
 * ceremony.spec.ts
 *
 * Playwright tests for the new Security > Ceremony surface.
 *
 *   1. #/ceremony renders the "Ceremony" heading.
 *   2. Sidebar shows "Ceremony" under SECURITY.
 *   3. Officer list, Claim Certificate, Claim Share, and Enroll Officer
 *      cards are all rendered.
 *   4. The Kind selector exposes both cert and pubkey.
 *   5. URL contract: page hits /api/v1/init/* and never /api/v1/ceremony/*.
 *   6. Enroll-external-officer form submits to /api/v1/init/enroll-external-officer.
 *   7. Listing officers never renders a 404 banner.
 *
 * The spec runs against the real e2e daemon (first-booted and unsealed by
 * global-setup.ts). It reads the daemon's own answers with authFetch and
 * observes the page's requests with page.on('request') and
 * page.waitForRequest; it never intercepts them.
 */

import { test, expect, type Page, type Request } from '@playwright/test';
import { serverBase, authFetch } from './fixtures/_http.ts';

test.use({ ignoreHTTPSErrors: true });

async function gotoCeremony(page: Page): Promise<void> {
  await page.goto('./', { waitUntil: 'networkidle' });
  await page.evaluate(() => { window.location.hash = '#/ceremony'; });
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

test.describe('Security > Ceremony', () => {

  test('1. #/ceremony renders the "Ceremony" heading', async ({ page }) => {
    const legacy = watchLegacyURLs(page);
    await gotoCeremony(page);
    await expect(
      page.getByRole('heading', { name: 'Ceremony', exact: true }),
    ).toBeVisible();
    expect(legacy, 'legacy URL hit').toEqual([]);
  });

  test('2. sidebar exposes "Ceremony" under SECURITY', async ({ page }) => {
    const legacy = watchLegacyURLs(page);
    await page.goto('./', { waitUntil: 'networkidle' });
    await expect(
      page.locator('aside nav button', { hasText: 'Ceremony' }),
    ).toBeVisible();
    expect(legacy, 'legacy URL hit').toEqual([]);
  });

  test('3. officer list (or service-unavailable empty state), claim challenge, claim share, and enroll forms are all visible', async ({ page }) => {
    const legacy = watchLegacyURLs(page);
    // Ask the daemon first, so the UI check below matches its real answer.
    const res = await authFetch(`${serverBase()}/api/v1/init/officers`);
    const resText = await res.text();
    await gotoCeremony(page);
    // The Pending Officers card renders ONE of two surfaces depending on
    // whether the daemon's ceremony facade is wired:
    //   * `ceremony-officer-list` when /api/v1/init/officers returns 200
    //   * `ceremony-service-unavailable` (informational empty state) when
    //     the facade is unwired and returns the 503 typed envelope
    // Either one is acceptable here — the regression is that neither
    // appears (or that a destructive red banner replaces the empty state).
    const officerList = page.getByTestId('ceremony-officer-list');
    const serviceUnavailable = page.getByTestId('ceremony-service-unavailable');
    await expect(officerList.or(serviceUnavailable)).toBeVisible();
    // The surface shown is the one the daemon's answer calls for.
    if (res.status === 200) {
      await expect(officerList).toBeVisible();
    } else if (res.status === 503 || res.status === 404) {
      // 404: this node does not serve the ceremony plane (go-quicbaas#405).
      await expect(serviceUnavailable).toBeVisible();
    } else {
      throw new Error(`GET /api/v1/init/officers: unexpected ${res.status} ${resText}`);
    }
    await expect(page.getByTestId('ceremony-claim-challenge')).toBeVisible();
    await expect(page.getByTestId('ceremony-claim-share')).toBeVisible();
    await expect(page.getByTestId('ceremony-enroll-form')).toBeVisible();
    expect(legacy, 'legacy URL hit').toEqual([]);
  });

  test('4. Kind selector exposes cert and pubkey', async ({ page }) => {
    const legacy = watchLegacyURLs(page);
    await gotoCeremony(page);
    const kindSelect = page.getByLabel(/^Kind$/);
    await expect(kindSelect).toBeVisible();
    const options = await kindSelect.locator('option').allTextContents();
    expect(options).toEqual(expect.arrayContaining(['cert', 'pubkey']));
    expect(legacy, 'legacy URL hit').toEqual([]);
  });

  test('5. URL contract: page hits /api/v1/init/officers and never /api/v1/ceremony/*', async ({ page }) => {
    const seenURLs: string[] = [];
    page.on('request', (req: Request) => { seenURLs.push(req.url()); });
    const legacy = watchLegacyURLs(page);

    await gotoCeremony(page);

    // The view's $effect-driven reload() runs after mount, which can race
    // past waitForLoadState('networkidle'). Poll seenURLs until an
    // /api/v1/init/* fetch is observed instead of relying on render timing.
    await expect
      .poll(() => seenURLs.some((u) => u.includes('/api/v1/init/')), {
        timeout: 5000,
      })
      .toBeTruthy();

    const hitLegacyCeremony = seenURLs.some((u) => u.includes('/api/v1/ceremony/'));
    expect(hitLegacyCeremony).toBeFalsy();
    expect(legacy, 'legacy URL hit').toEqual([]);
  });

  /**
   * Regression: GET /api/v1/init/officers used to return 404, which the
   * Pending Officers card surfaced as a red "404 Not Found" alert. The
   * handler is now wired; either it returns `{"officers": []}` (empty
   * roster) when the ceremony facade is up, or the canonical 503 typed
   * envelope when the facade is unwired. Both shapes are acceptable;
   * the regression is specifically the 404 + "Not Found" banner.
   *
   * In the chrome-test environment the daemon boots un-initialized so
   * the ceremony facade is unwired and we expect the 503 envelope —
   * that's still the typed-error path, not a 404.
   */
  test('7. listing officers never renders a 404 banner (404 was the regression)', async ({ page }) => {
    const legacy = watchLegacyURLs(page);
    // A node that does not serve the ceremony plane answers 404 (the unified
    // server leaves /api/v1/init/* to its owning module, go-quicbaas#405);
    // that, like the typed 503, must render the informational unavailable
    // state, never the 404 as an error.
    const res = await authFetch(`${serverBase()}/api/v1/init/officers`);
    expect([200, 404, 503], `GET /api/v1/init/officers: ${res.status}`).toContain(res.status);
    await gotoCeremony(page);
    if (res.status !== 200) {
      await expect(page.getByTestId('ceremony-service-unavailable')).toBeVisible();
      await expect(page.locator('.alert.alert-error')).toHaveCount(0);
    }

    // The Pending Officers heading lives at the top of the first card. Find
    // that card by anchoring on the heading.
    const heading = page.getByRole('heading', { name: 'Pending Officers' });
    await expect(heading).toBeVisible();

    const officersCard = page
      .locator('.card', { has: heading });
    await expect(officersCard).toBeVisible();

    // The regression was specifically a "404" status surfacing in the
    // alert envelope. The typed 503 / empty-state shapes are both
    // acceptable; only the 404 string inside the officers card is a
    // failure.
    await expect(officersCard).not.toContainText(/\b404\b/);
    // And no "Not Found" text from a chi default-404 envelope either.
    await expect(officersCard).not.toContainText(/Not Found/i);
    expect(legacy, 'legacy URL hit').toEqual([]);
  });

  test('6. enroll-external-officer form submits to /api/v1/init/enroll-external-officer', async ({ page }) => {
    const legacy = watchLegacyURLs(page);

    await gotoCeremony(page);
    await page.waitForLoadState('networkidle');

    const form = page.getByTestId('ceremony-enroll-form');
    await expect(form).toBeVisible();
    await form.getByLabel(/Username/i).fill('e2e-officer');
    await form.getByLabel(/Auth factor/i).fill('mtls');
    await form
      .getByLabel(/^Material \(/i)
      .fill('-----BEGIN CERTIFICATE-----\nE2E\n-----END CERTIFICATE-----');
    const posted = page.waitForRequest(
      (r) => r.url().includes('/api/v1/init/enroll-external-officer') && r.method() === 'POST',
      { timeout: 10_000 },
    );
    await form.getByRole('button', { name: /Enroll Officer/i }).click();
    const request = await posted;
    await page.waitForLoadState('networkidle');

    expect(request.url()).toContain('/api/v1/init/enroll-external-officer');
    test.info().annotations.push({
      type: 'enroll-status',
      description: String((await request.response())?.status()),
    });
    expect(legacy, 'legacy URL hit').toEqual([]);
  });
});
