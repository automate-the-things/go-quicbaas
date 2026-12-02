/**
 * Orchestrator > Live Events — Playwright E2E spec against a real daemon.
 *
 * The view shows the client's in-memory job event stream; there is no REST
 * read behind it, so this spec seeds and cleans up nothing.
 *
 * Flows:
 *   1. The view renders its title, the "Event type" select at "all", the
 *      Auto-scroll toggle and the "Clear events" button.
 *   2. Clicking Auto-scroll flips the toggle and clicking it again restores it.
 *   3. "Clear events" empties the stream: the empty state shows and the
 *      Event type select offers only "all".
 *   4. The #/live-events alias renders the same view.
 *
 * Verified selectors (src/views/orchestrator/EventStreamView.svelte):
 *   - PageHeader title "Live Events" (33).
 *   - <select aria-label="Event type"> (35-39); first option "all" (17-23).
 *   - label "Auto-scroll" holding input[type=checkbox].toggle (40-43).
 *   - button[title="Clear events"] (44-46).
 *   - EmptyState "No events captured — events stream live as jobs run." (53-57);
 *     "<n> events" when non-empty (59-62).
 *   - Aliases: #/live-events (router.svelte.ts 221).
 */
import { test, expect, type Page } from '@playwright/test';

test.use({ ignoreHTTPSErrors: true });

// ---------------------------------------------------------------------------
// Navigation helpers
// ---------------------------------------------------------------------------

async function gotoEvents(page: Page, hash = '#/events'): Promise<void> {
  await page.goto('./', { waitUntil: 'networkidle' });
  await page.evaluate((h) => { window.location.hash = h; }, hash);
  await page.waitForLoadState('networkidle');
  await expect(page.locator('.loading.loading-spinner')).toHaveCount(0, { timeout: 10_000 });
}

const EMPTY_TEXT = 'No events captured — events stream live as jobs run.';

function autoScroll(page: Page) {
  return page.locator('label', { hasText: 'Auto-scroll' }).locator('input[type="checkbox"].toggle');
}

// ---------------------------------------------------------------------------
// Tests
// ---------------------------------------------------------------------------

test.describe('Orchestrator > Live Events — filter, auto-scroll and clear the event stream', () => {

  test('1. The Live Events view renders its title, type filter, Auto-scroll and Clear events', async ({ page }) => {
    await gotoEvents(page);
    await expect(page.getByRole('heading', { name: 'Live Events', exact: true })).toBeVisible();
    await expect(page.getByLabel('Event type', { exact: true })).toHaveValue('all');
    await expect(autoScroll(page)).toBeVisible();
    await expect(page.locator('button[title="Clear events"]')).toBeVisible();
  });

  test('2. Auto-scroll flips when clicked and flips back when clicked again', async ({ page }) => {
    await gotoEvents(page);
    const toggle = autoScroll(page);
    const initial = await toggle.isChecked();
    await toggle.click();
    await expect(toggle).toBeChecked({ checked: !initial });
    await toggle.click();
    await expect(toggle).toBeChecked({ checked: initial });
  });

  test('3. Clear events shows the empty state and leaves only the "all" type', async ({ page }) => {
    await gotoEvents(page);
    await page.locator('button[title="Clear events"]').click();
    await expect(page.getByText(EMPTY_TEXT, { exact: true })).toBeVisible();
    const options = page.getByLabel('Event type', { exact: true }).locator('option');
    await expect(options).toHaveText(['all']);
  });

  test('4. The #/live-events alias renders the Live Events view', async ({ page }) => {
    await gotoEvents(page, '#/live-events');
    await expect(page.getByRole('heading', { name: 'Live Events', exact: true })).toBeVisible();
    await expect(page.getByLabel('Event type', { exact: true })).toBeVisible();
  });
});
