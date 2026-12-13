/**
 * connection_view.spec.ts
 *
 * Settings > Connection (#2581): the view shows the REST transport and the
 * page origin (the daemon serving the UI) and lets the user switch daemons.
 * An invalid address shows why, the page's own address is a no-op, and a
 * valid other address loads that daemon's web UI. The sidebar entry is no
 * longer marked "soon".
 *
 * Runs in the chromium-no-backend project (daemon at QUICBAAS_UI_URL).
 */

import { test, expect, type Page } from '@playwright/test';

test.use({ ignoreHTTPSErrors: true });

async function navigateTo(page: Page, hash: string): Promise<void> {
  await page.goto('/ui/', { waitUntil: 'networkidle' });
  await page.evaluate((h: string) => { window.location.hash = h; }, hash);
  await page.waitForLoadState('networkidle');
}

test.describe('Connection view', () => {
  test('shows the current transport and the page origin', async ({ page }) => {
    await navigateTo(page, '#/connection');
    await expect(page.getByRole('heading', { name: 'Connection' })).toBeVisible({ timeout: 8_000 });

    const origin = await page.evaluate(() => window.location.origin);
    await expect(page.getByTestId('connection-address')).toHaveText(origin);
    await expect(page.getByTestId('connection-transport')).toHaveText('rest');
  });

  test('an invalid address shows why and stays on the page', async ({ page }) => {
    await navigateTo(page, '#/connection');
    const input = page.locator('#connection-address');
    await expect(input).toBeVisible({ timeout: 8_000 });
    const before = page.url();
    await input.fill('ftp://elsewhere.example');
    await page.getByRole('button', { name: 'Switch' }).click();
    await expect(page.getByTestId('connection-error')).toContainText('Only http and https');
    expect(page.url()).toBe(before);
  });

  test('the page origin is a no-op and Reset restores the field', async ({ page }) => {
    await navigateTo(page, '#/connection');
    const input = page.locator('#connection-address');
    const origin = await page.evaluate(() => window.location.origin);
    await expect(input).toHaveValue(origin, { timeout: 8_000 });
    await page.getByRole('button', { name: 'Switch' }).click();
    await expect(page.getByTestId('connection-notice')).toContainText('already connected');
    await input.fill('https://typo');
    await page.getByRole('button', { name: 'Reset' }).click();
    await expect(input).toHaveValue(origin);
  });

  test('switching to another address loads that daemon\'s web UI', async ({ page }) => {
    await navigateTo(page, '#/connection');
    const input = page.locator('#connection-address');
    await expect(input).toBeVisible({ timeout: 8_000 });
    // The same daemon under another spelling of its host is a different
    // origin: the switch must land on that origin's /ui/ Connection view,
    // never send this page's session there. A trailing dot names the same
    // host for DNS; localhost and 127.0.0.1 name each other.
    const origin = new URL(await page.evaluate(() => window.location.origin));
    const otherHost =
      origin.hostname === 'localhost' ? '127.0.0.1'
        : origin.hostname === '127.0.0.1' ? 'localhost'
          : `${origin.hostname}.`;
    const target = `${origin.protocol}//${otherHost}${origin.port ? `:${origin.port}` : ''}`;
    await input.fill(target);
    await page.getByRole('button', { name: 'Switch' }).click();
    await page.waitForURL(`${target}/ui/#/connection`, { timeout: 15_000 });
    expect(new URL(page.url()).origin).toBe(target);
  });

  test('the Connection sidebar item has no "soon" badge', async ({ page }) => {
    await page.goto('/ui/', { waitUntil: 'networkidle' });
    const btn = page.locator('aside nav button', { hasText: 'Connection' }).first();
    await expect(btn.locator('.badge', { hasText: 'soon' })).toHaveCount(0);
  });
});
