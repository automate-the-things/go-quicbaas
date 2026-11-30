/**
 * dashboard_layout.spec.ts
 *
 * Verifies the two-dashboard layout introduced by the OVERVIEW / SOFTWARE FACTORY
 * dashboard split:
 *
 *   #/            → System Dashboard: "System Status" heading
 *   #/dashboard   → System Dashboard: "System Status" heading
 *   #/orchestration → Software Factory dashboard: "Software Factory" heading
 *                     with Active Jobs / Agents / Sessions / Pending Tasks cards
 *
 * To run (requires a running quicbaasd at QUICBAAS_UI_URL):
 *   cd frontend && npx playwright test test/e2e/dashboard_layout.spec.ts
 */

import { test, expect } from '@playwright/test';
import { FACTORY_STORAGE_STATE } from './fixtures/auth.ts';

test.use({ ignoreHTTPSErrors: true });

test.describe('Dashboard layout split', () => {
  test.beforeEach(async ({ page }) => {
    await page.goto('/ui/', { waitUntil: 'networkidle' });
    await expect(page.locator('body')).not.toBeEmpty();
  });

  test('root route (#/) renders System Dashboard with "System Status" heading', async ({ page }) => {
    await page.goto('/ui/#/', { waitUntil: 'networkidle' });
    const heading = page.locator('h1', { hasText: 'System Status' });
    await expect(heading).toBeVisible();
  });

  test('#/dashboard renders System Dashboard with "System Status" heading', async ({ page }) => {
    await page.goto('/ui/#/dashboard', { waitUntil: 'networkidle' });
    const heading = page.locator('h1', { hasText: 'System Status' });
    await expect(heading).toBeVisible();
  });

  test('OVERVIEW sidebar "Overview" navigates to #/dashboard (system-wide)', async ({ page }) => {
    // The OVERVIEW item is now labelled "Overview" so each of the three
    // dashboard entries is uniquely addressable in the sidebar.
    const btn = page.locator('aside nav button', { hasText: 'Overview' }).first();
    await btn.click();

    await expect(page).toHaveURL(/#\/dashboard/);
    const heading = page.locator('h1', { hasText: 'System Status' });
    await expect(heading).toBeVisible();
  });

  test('System Dashboard shows Service Health section', async ({ page }) => {
    await page.goto('/ui/#/dashboard', { waitUntil: 'networkidle' });
    await expect(page.locator('text=Service Health')).toBeVisible();
  });

  test('System Dashboard shows Connection section', async ({ page }) => {
    await page.goto('/ui/#/dashboard', { waitUntil: 'networkidle' });
    // Scope to main content area to avoid matching the "Connection" sidebar button.
    await expect(page.locator('main').getByText('Connection').first()).toBeVisible();
  });

  // The orchestration dashboard reads tenant-only orchestrator, fleet and
  // scheduler data, refused to the system admin: these tests run as the
  // factory tenant's admin. The system-dashboard tests above stay on the
  // system admin.
  test.describe('Software Factory dashboard', () => {
    test.use({ storageState: FACTORY_STORAGE_STATE });

    test('#/orchestration renders the Software Factory dashboard with stat cards', async ({ page }) => {
      await page.goto('/ui/#/orchestration', { waitUntil: 'networkidle' });

      // Main heading: the page is titled "Dashboard"; "Software Factory" is
      // its breadcrumb parent.
      const heading = page.locator('h1', { hasText: 'Dashboard' });
      await expect(heading).toBeVisible();
      await expect(page.locator('.breadcrumbs li', { hasText: 'Software Factory' })).toBeVisible();

      // Stat card labels — scoped to .stat-title to avoid sidebar/breadcrumb matches.
      await expect(page.locator('.stat-title', { hasText: 'Active Jobs' })).toBeVisible();
      await expect(page.locator('.stat-title', { hasText: 'Fleet nodes' })).toBeVisible();
      await expect(page.locator('.stat-title', { hasText: 'Sessions' })).toBeVisible();
      await expect(page.locator('.stat-title', { hasText: 'Pending Tasks' })).toBeVisible();
    });

    test('SOFTWARE FACTORY sidebar "Dashboard" navigates to #/orchestration', async ({ page }) => {
      // The SOFTWARE FACTORY item is labelled "Dashboard"; it is the only
      // sidebar entry with that text (OVERVIEW > Overview, CLUSTER > Cluster).
      const btn = page.locator('aside nav button', { hasText: 'Dashboard' }).first();
      await btn.click();

      await expect(page).toHaveURL(/#\/orchestration/);
      const heading = page.locator('h1', { hasText: 'Dashboard' });
      await expect(heading).toBeVisible();
      await expect(page.locator('.breadcrumbs li', { hasText: 'Software Factory' })).toBeVisible();
    });
  });
});
