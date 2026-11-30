/**
 * connection_view.spec.ts
 *
 * Settings > Connection: the view shows the REST transport and the page
 * origin, and its sidebar entry has no "soon" badge.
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

  test('the Connection sidebar item has no "soon" badge', async ({ page }) => {
    await page.goto('/ui/', { waitUntil: 'networkidle' });
    const btn = page.locator('aside nav button', { hasText: 'Connection' }).first();
    await expect(btn.locator('.badge', { hasText: 'soon' })).toHaveCount(0);
  });
});
