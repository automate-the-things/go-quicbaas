/**
 * dek_view.spec.ts
 *
 * Operational tests for Security > Data Encryption Keys (#/dek) against a real
 * daemon. The DEK is created through the view and removed through it; afterAll
 * force-deletes it through REST in case a test failed midway.
 *
 * Tests (run serially; state builds across tests):
 *  1. Page renders: "Data Encryption Keys (DEKs)" heading, "Create DEK" and
 *     "Refresh" buttons; the list endpoint is probed (gated state on 503).
 *  2. Create: the Create DEK dialog with a unique path and the default
 *     algorithm creates the DEK; the row appears with version 1.
 *  3. Details: "View details for <path>" opens "DEK details" showing the path.
 *  4. Rotate: "Rotate <path>" then "Rotate" makes the row's version cell 2.
 *  5. Delete: "Delete <path>", tick "Force delete", "Delete" removes the row.
 *  6. Error state: Create with an empty path shows the create dialog's
 *     role="alert" ("Path is required.", line 137).
 *
 * Verified selectors (cmd/quicbaas/frontend/src/views/security/DEKView.svelte):
 *  - Title:              PageHeader title="Data Encryption Keys (DEKs)"    (line 421)
 *  - Refresh:            aria-label="Refresh"                              (line 423)
 *  - Create DEK:         aria-label="Create DEK"                           (line 427)
 *  - List error:         role="alert"                                      (line 455)
 *  - Empty state:        "No DEKs found"                                   (line 479)
 *  - Path cell:          td.font-mono.text-xs (first column)               (line 488)
 *  - Version cell:       third td                                          (line 493)
 *  - Row buttons:        "View details for {path}" (499), "Rotate {path}" (504),
 *                        "Delete {path}" (531)
 *  - Create dialog:      role="dialog" aria-label="Create DEK dialog"      (line 547)
 *  - Create error:       role="alert" in the create dialog                 (line 551)
 *  - Create inputs:      #dek-create-path (556), #dek-create-algo (560),
 *                        #dek-create-desc (568); submit "Create" (588)
 *  - Details dialog:     role="dialog" aria-label="DEK details"            (line 600)
 *  - Details close:      "Close"                                           (line 630)
 *  - Rotate dialog:      role="dialog" aria-label="Rotate DEK dialog"      (line 641)
 *  - Rotate confirm:     "Rotate"                                          (line 658)
 *  - Delete dialog:      role="dialog" aria-label="Delete DEK confirmation" (line 708)
 *  - Force checkbox:     "Force delete"                                    (line 719)
 *  - Delete confirm:     "Delete" (btn-error)                              (line 725)
 *
 * REST endpoints:
 *  GET    /api/v1/kms/deks                      (probe)
 *  DELETE /api/v1/kms/deks/{encoded path}       body {"force":true} (afterAll cleanup)
 *
 * GATING: a 503 from the list probe means the DEK subsystem is unavailable in
 * this daemon profile; each test then records a "gated" annotation and asserts
 * the view's list role="alert" error instead of driving the flows.
 */

import { test, expect, type Page } from '@playwright/test';
import { serverBase, authFetch } from './fixtures/_http.ts';

test.use({ ignoreHTTPSErrors: true });

// ---------------------------------------------------------------------------
// Navigation helper
// ---------------------------------------------------------------------------

async function gotoDEK(page: Page, hash = '#/dek'): Promise<void> {
  await page.goto('./', { waitUntil: 'networkidle' });
  await page.evaluate((h) => { window.location.hash = h; }, hash);
  await page.waitForLoadState('networkidle');
  await expect(page.locator('.loading.loading-spinner')).toHaveCount(0, { timeout: 10_000 });
}

// ---------------------------------------------------------------------------
// Shared test state
// ---------------------------------------------------------------------------

const DEK_PATH = `e2e-dek-${Date.now()}`;

let gated = false;
let gatedReason = '';

function dekRow(page: Page) {
  return page.locator('table tbody tr').filter({
    has: page.getByRole('button', { name: `View details for ${DEK_PATH}`, exact: true }),
  });
}

async function assertGated(page: Page): Promise<void> {
  test.info().annotations.push({ type: 'gated', description: gatedReason });
  await gotoDEK(page);
  await expect(page.getByRole('alert').first()).toBeVisible({ timeout: 10_000 });
}

// ---------------------------------------------------------------------------
// Tests
// ---------------------------------------------------------------------------

test.describe.serial('Security > DEKs — create/details/rotate/delete against a real daemon', () => {
  test.afterAll(async () => {
    try {
      const url = `${serverBase()}/api/v1/kms/deks/${encodeURIComponent(DEK_PATH)}`;
      const resp = await authFetch(url, {
        method: 'DELETE',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ force: true }),
      });
      if (!resp.ok && resp.status !== 404) {
        console.warn(`dek afterAll: DELETE ${url} returned ${resp.status}`);
      }
    } catch (e) {
      console.warn('dek afterAll cleanup failed (non-fatal):', e);
    }
  });

  test('1. DEK page renders heading, Create DEK and Refresh', async ({ page }) => {
    const probe = await authFetch(`${serverBase()}/api/v1/kms/deks`);
    if (probe.status === 503) {
      gated = true;
      gatedReason = `GET /api/v1/kms/deks returned 503: ${await probe.text()}`;
    } else {
      expect(
        probe.ok,
        `GET /api/v1/kms/deks expected 2xx or 503, got ${probe.status}: ${await probe.text()}`,
      ).toBe(true);
    }

    await gotoDEK(page);
    await expect(page.getByRole('heading', { name: 'Data Encryption Keys (DEKs)', exact: true })).toBeVisible();
    await expect(page.getByRole('button', { name: 'Create DEK', exact: true }).first()).toBeVisible();
    await expect(page.getByRole('button', { name: 'Refresh', exact: true })).toBeVisible();
    if (gated) await assertGated(page);
  });

  test('2. Create DEK dialog creates a DEK that appears in the list', async ({ page }) => {
    if (gated) { await assertGated(page); return; }
    await gotoDEK(page);

    await page.getByRole('button', { name: 'Create DEK', exact: true }).first().click();
    const dialog = page.getByRole('dialog', { name: 'Create DEK dialog' });
    await expect(dialog).toBeVisible();
    await dialog.locator('#dek-create-path').fill(DEK_PATH);
    await dialog.locator('#dek-create-desc').fill('e2e DEK view spec');

    const createResponse = page.waitForResponse(
      (resp) => resp.url().includes('/api/v1/kms/deks') && resp.request().method() === 'POST',
    );
    await dialog.getByRole('button', { name: /^Create$/ }).click();
    const resp = await createResponse;
    expect(resp.status(), `create DEK expected 2xx, got ${resp.status()}`).toBeLessThan(300);
    await expect(dialog).toHaveCount(0, { timeout: 5_000 });

    const row = dekRow(page);
    await expect(row, `Expected a row for DEK "${DEK_PATH}"`).toBeVisible({ timeout: 10_000 });
    await expect(row.locator('td').nth(2)).toHaveText('1');
  });

  test('3. View details opens the DEK details dialog showing the path', async ({ page }) => {
    if (gated) { await assertGated(page); return; }
    await gotoDEK(page);

    await expect(dekRow(page)).toBeVisible({ timeout: 10_000 });
    await page.getByRole('button', { name: `View details for ${DEK_PATH}`, exact: true }).click();
    const details = page.getByRole('dialog', { name: 'DEK details' });
    await expect(details).toBeVisible();
    await expect(details.getByText(DEK_PATH, { exact: true })).toBeVisible({ timeout: 10_000 });
    await expect(details.getByRole('alert')).toHaveCount(0);
    await details.getByRole('button', { name: 'Close' }).click();
    await expect(details).toHaveCount(0);
  });

  test('4. Rotate makes the DEK version 2', async ({ page }) => {
    if (gated) { await assertGated(page); return; }
    await gotoDEK(page);

    const row = dekRow(page);
    await expect(row).toBeVisible({ timeout: 10_000 });
    await page.getByRole('button', { name: `Rotate ${DEK_PATH}`, exact: true }).click();
    const dialog = page.getByRole('dialog', { name: 'Rotate DEK dialog' });
    await expect(dialog).toBeVisible();

    const rotateResponse = page.waitForResponse(
      (resp) => resp.url().includes('/api/v1/kms/deks') && resp.request().method() === 'POST',
    );
    await dialog.getByRole('button', { name: /^Rotate$/ }).click();
    const resp = await rotateResponse;
    expect(resp.status(), `rotate DEK expected 2xx, got ${resp.status()}`).toBeLessThan(300);
    await expect(dialog).toHaveCount(0, { timeout: 5_000 });

    await expect(row.locator('td').nth(2)).toHaveText('2', { timeout: 10_000 });
  });

  test('5. Force delete removes the DEK from the list', async ({ page }) => {
    if (gated) { await assertGated(page); return; }
    await gotoDEK(page);

    const row = dekRow(page);
    await expect(row).toBeVisible({ timeout: 10_000 });
    await page.getByRole('button', { name: `Delete ${DEK_PATH}`, exact: true }).click();
    const dialog = page.getByRole('dialog', { name: 'Delete DEK confirmation' });
    await expect(dialog).toBeVisible();
    await dialog.getByRole('checkbox', { name: 'Force delete' }).check();

    const deleteResponse = page.waitForResponse(
      (resp) => resp.url().includes('/api/v1/kms/deks') && resp.request().method() === 'DELETE',
    );
    await dialog.getByRole('button', { name: /^Delete$/ }).click();
    const resp = await deleteResponse;
    expect(resp.status(), `delete DEK expected 2xx, got ${resp.status()}`).toBeLessThan(300);
    await expect(dialog).toHaveCount(0, { timeout: 5_000 });

    await expect(row).toHaveCount(0, { timeout: 10_000 });
  });

  test('6. Create with an empty path shows the create dialog alert', async ({ page }) => {
    if (gated) { await assertGated(page); return; }
    await gotoDEK(page);

    await page.getByRole('button', { name: 'Create DEK', exact: true }).first().click();
    const dialog = page.getByRole('dialog', { name: 'Create DEK dialog' });
    await expect(dialog).toBeVisible();
    await dialog.locator('#dek-create-path').fill('');
    await dialog.getByRole('button', { name: /^Create$/ }).click();
    await expect(dialog.getByRole('alert')).toHaveText('Path is required.');
    await dialog.getByRole('button', { name: 'Cancel' }).click();
    await expect(dialog).toHaveCount(0);
  });
});
