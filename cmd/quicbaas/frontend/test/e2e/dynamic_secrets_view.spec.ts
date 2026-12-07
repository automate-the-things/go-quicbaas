/**
 * dynamic_secrets_view.spec.ts
 *
 * Operational tests for Security > Dynamic Secrets (#/dynamic-secrets) against
 * a real daemon. The role is created through the view; afterAll deletes it
 * through REST (404 swallowed) in case a test failed midway.
 *
 * Tests (run serially; state builds across tests):
 *  1. Page renders: "Dynamic Secrets" heading, "Create role" and "Refresh"
 *     buttons, the Roles section and the Active Leases section ("No active
 *     leases" or the leases table); the roles endpoint is probed (gated on 503).
 *  2. Create role: name e2e-role-<ts>, generator "postgres", TTLs 1h / 24h.
 *     The spec asserts whichever outcome the server gives:
 *       - accepted: the dialog closes, the row appears, and "Delete role
 *         <name>" then "Delete" removes it;
 *       - refused: the dialog shows its role="alert" (line 494) with a
 *         non-empty message, and a "generator-not-registered" annotation
 *         records it (the E2E daemon registers no credential generator).
 *     "Generate credential" is not driven: it needs a registered generator
 *     backed by a database.
 *  3. Error state: Create with an empty name shows the dialog alert
 *     ("Role name is required.", line 171) and sends no request.
 *
 * Verified selectors (cmd/quicbaas/frontend/src/views/security/DynamicSecretsView.svelte):
 *  - Title:              PageHeader title="Dynamic Secrets"                (line 320)
 *  - Refresh:            aria-label="Refresh"                              (line 322)
 *  - Create role:        aria-label="Create role"                          (line 326)
 *  - Roles section:      h2 "Roles"                                        (line 338)
 *  - Roles error:        role="alert"                                      (line 352)
 *  - Roles empty:        "No roles found"                                  (line 376)
 *  - Role name cell:     td.font-mono.text-xs (first column)               (line 385)
 *  - Row buttons:        "Generate credential for {name}" (395),
 *                        "Delete role {name}" (404)
 *  - Leases section:     h2 "Active Leases" (421); table "Active leases" (440);
 *                        empty "No active leases" (446)
 *  - Create dialog:      role="dialog" aria-label="Create role dialog"     (line 490)
 *  - Create error:       role="alert" in the create dialog                 (line 494)
 *  - Inputs:             #role-name (499), #role-generator (503),
 *                        #role-default-ttl (508), #role-max-ttl (512),
 *                        #role-config (517); submit "Create" (523)
 *  - Delete dialog:      role="dialog" aria-label="Delete role confirmation" (line 535)
 *  - Delete confirm:     "Delete"                                          (line 545)
 *
 * REST endpoints:
 *  GET    /api/v1/secrets/dynamic/roles          (probe)
 *  DELETE /api/v1/secrets/dynamic/roles/{name}   (afterAll cleanup)
 *
 * GATING: a 503 from the roles probe means the dynamic secrets subsystem is
 * unavailable in this daemon profile; each test then records a "gated"
 * annotation and asserts the view's roles role="alert" error instead.
 */

import { test, expect, type Page } from '@playwright/test';
import { serverBase, factoryAuthFetch } from './fixtures/_http.ts';
import { FACTORY_STORAGE_STATE } from './fixtures/auth.ts';

test.use({ ignoreHTTPSErrors: true, storageState: FACTORY_STORAGE_STATE });

// ---------------------------------------------------------------------------
// Navigation helper
// ---------------------------------------------------------------------------

async function gotoDynamicSecrets(page: Page, hash = '#/dynamic-secrets'): Promise<void> {
  await page.goto('./', { waitUntil: 'networkidle' });
  await page.evaluate((h) => { window.location.hash = h; }, hash);
  await page.waitForLoadState('networkidle');
  await expect(page.locator('.loading.loading-spinner')).toHaveCount(0, { timeout: 10_000 });
}

// ---------------------------------------------------------------------------
// Shared test state
// ---------------------------------------------------------------------------

const ROLE_NAME = `e2e-role-${Date.now()}`;
const ROLES_URL = () => `${serverBase()}/api/v1/secrets/dynamic/roles`;

let gated = false;
let gatedReason = '';

async function assertGated(page: Page): Promise<void> {
  test.info().annotations.push({ type: 'gated', description: gatedReason });
  await gotoDynamicSecrets(page);
  await expect(page.getByRole('alert').first()).toBeVisible({ timeout: 10_000 });
}

function roleRow(page: Page) {
  return page.locator('table tbody tr').filter({
    has: page.locator('td.font-mono.text-xs', { hasText: ROLE_NAME }),
  });
}

// ---------------------------------------------------------------------------
// Tests
// ---------------------------------------------------------------------------

test.describe.serial('Security > Dynamic Secrets — roles and leases against a real daemon', () => {
  test.afterAll(async () => {
    try {
      const url = `${ROLES_URL()}/${encodeURIComponent(ROLE_NAME)}`;
      const resp = await factoryAuthFetch(url, { method: 'DELETE' });
      if (!resp.ok && resp.status !== 404) {
        console.warn(`dynamic secrets afterAll: DELETE ${url} returned ${resp.status}`);
      }
    } catch (e) {
      console.warn('dynamic secrets afterAll cleanup failed (non-fatal):', e);
    }
  });

  test('1. Dynamic Secrets page renders header controls, roles and leases sections', async ({ page }) => {
    const probe = await factoryAuthFetch(ROLES_URL());
    if (probe.status === 503) {
      gated = true;
      gatedReason = `GET /api/v1/secrets/dynamic/roles returned 503: ${await probe.text()}`;
    } else {
      expect(
        probe.ok,
        `GET /api/v1/secrets/dynamic/roles expected 2xx or 503, got ${probe.status}: ${await probe.text()}`,
      ).toBe(true);
    }

    await gotoDynamicSecrets(page);
    await expect(page.getByRole('heading', { name: 'Dynamic Secrets', exact: true })).toBeVisible();
    await expect(page.getByRole('button', { name: 'Create role', exact: true })).toBeVisible();
    await expect(page.getByRole('button', { name: 'Refresh', exact: true })).toBeVisible();
    await expect(page.getByRole('heading', { name: 'Roles', exact: true })).toBeVisible();
    await expect(page.getByRole('heading', { name: 'Active Leases', exact: true })).toBeVisible();
    if (gated) {
      await assertGated(page);
      return;
    }
    await expect(
      page.getByText('No active leases').or(page.getByRole('table', { name: 'Active leases' })).first(),
    ).toBeVisible({ timeout: 10_000 });
  });

  test('2. Create role is accepted and deletable, or refused with the dialog alert', async ({ page }) => {
    if (gated) { await assertGated(page); return; }
    await gotoDynamicSecrets(page);

    await page.getByRole('button', { name: 'Create role', exact: true }).click();
    const dialog = page.getByRole('dialog', { name: 'Create role dialog' });
    await expect(dialog).toBeVisible();
    await dialog.locator('#role-name').fill(ROLE_NAME);
    await dialog.locator('#role-generator').fill('postgres');
    await dialog.locator('#role-default-ttl').fill('1h');
    await dialog.locator('#role-max-ttl').fill('24h');

    const createResponse = page.waitForResponse(
      (resp) => resp.url().includes('/api/v1/secrets/dynamic/roles') && resp.request().method() === 'POST',
    );
    await dialog.getByRole('button', { name: /^Create$/ }).click();
    const resp = await createResponse;

    if (!resp.ok()) {
      // Refused (for example, no "postgres" generator registered in this profile).
      const alert = dialog.getByRole('alert');
      await expect(alert).toBeVisible({ timeout: 5_000 });
      const message = ((await alert.textContent()) ?? '').trim();
      expect(message.length, 'the refusal alert must carry a message').toBeGreaterThan(0);
      test.info().annotations.push({
        type: 'generator-not-registered',
        description: `create role answered ${resp.status()}: ${message}`,
      });
      await dialog.getByRole('button', { name: 'Cancel' }).click();
      await expect(dialog).toHaveCount(0);
      await expect(roleRow(page)).toHaveCount(0);
      return;
    }

    await expect(dialog).toHaveCount(0, { timeout: 5_000 });
    const row = roleRow(page);
    await expect(row, `Expected a row for role "${ROLE_NAME}"`).toBeVisible({ timeout: 10_000 });

    await page.getByRole('button', { name: `Delete role ${ROLE_NAME}`, exact: true }).click();
    const confirm = page.getByRole('dialog', { name: 'Delete role confirmation' });
    await expect(confirm).toBeVisible();
    const deleteResponse = page.waitForResponse(
      (r) => r.url().includes('/api/v1/secrets/dynamic/roles') && r.request().method() === 'DELETE',
    );
    await confirm.getByRole('button', { name: /^Delete$/ }).click();
    const del = await deleteResponse;
    expect(del.status(), `delete role expected 2xx, got ${del.status()}`).toBeLessThan(300);
    await expect(confirm).toHaveCount(0, { timeout: 5_000 });
    await expect(row).toHaveCount(0, { timeout: 10_000 });
  });

  test('3. Create role with an empty name shows the dialog alert and sends no request', async ({ page }) => {
    if (gated) { await assertGated(page); return; }
    await gotoDynamicSecrets(page);

    let createRequests = 0;
    page.on('request', (req) => {
      if (req.method() === 'POST' && req.url().includes('/api/v1/secrets/dynamic/roles')) createRequests++;
    });

    await page.getByRole('button', { name: 'Create role', exact: true }).click();
    const dialog = page.getByRole('dialog', { name: 'Create role dialog' });
    await expect(dialog).toBeVisible();
    await dialog.locator('#role-name').fill('');
    await dialog.locator('#role-generator').fill('postgres');
    await dialog.getByRole('button', { name: /^Create$/ }).click();

    await expect(dialog.getByRole('alert')).toHaveText('Role name is required.');
    expect(createRequests, 'an empty name must not send a create request').toBe(0);
    await dialog.getByRole('button', { name: 'Cancel' }).click();
    await expect(dialog).toHaveCount(0);
  });
});
