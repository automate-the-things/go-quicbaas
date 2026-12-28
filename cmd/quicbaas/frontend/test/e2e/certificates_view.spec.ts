/**
 * certificates_view.spec.ts
 *
 * Operational tests for Security > Certificates (#/certificates) against a
 * real daemon. Seeding and cleanup go through the REST API; no request is
 * mocked.
 *
 * Tests (run serially; state builds across tests):
 *  1. Page renders: "Certificates" heading and the five header buttons; the
 *     list endpoint is probed (gated state on 503).
 *  2. Issue: the Issue dialog issues a certificate for a unique CN; the
 *     "Issued certificate" dialog shows a PEM certificate; Done closes it.
 *  3. List: the issued CN appears as a row in the certificates table.
 *  4. Revoke: the row's revoke button opens the confirmation; "Revoke" revokes
 *     the certificate and, since the list excludes revoked certificates by
 *     default (filterIncludeRevoked = false, line 129), the row leaves the list.
 *  5. Error state: submitting the Issue dialog with an empty CN shows the
 *     dialog's role="alert" ("Common name is required.", line 204) and sends
 *     no issue request.
 *
 * Verified selectors (cmd/quicbaas/frontend/src/views/security/CertificatesView.svelte):
 *  - Title:              PageHeader title="Certificates"                  (line 386)
 *  - Header buttons:     aria-label "Refresh" (388), "Download CA bundle" (392),
 *                        "Generate CRL" (396), "Sign CSR" (400),
 *                        "Issue certificate" (404)
 *  - CA info error:      role="alert"                                     (line 415)
 *  - List error:         role="alert"                                     (line 493)
 *  - Empty state:        "No certificates found"                          (line 517)
 *  - CN cell:            td.font-mono.text-xs (first column)              (line 526)
 *  - Revoke row button:  aria-label="Revoke certificate {common_name}"    (line 542)
 *  - Issue dialog:       role="dialog" aria-label="Issue certificate dialog" (line 559)
 *  - Issue error:        role="alert" inside the issue dialog             (line 564)
 *  - Inputs:             #issue-cn (570), #issue-org (575), #issue-dns (588)
 *  - Submit:             button text "Issue"                              (line 634)
 *  - Result dialog:      role="dialog" aria-label="Issued certificate"    (line 696)
 *  - Result close:       button "Done"                                    (line 730)
 *  - Revoke confirm:     role="dialog" aria-label="Revoke certificate confirmation" (line 767)
 *  - Confirm button:     button text "Revoke"                             (line 777)
 *
 * REST endpoints:
 *  GET  /api/v1/certificate/ca/list   (probe and afterAll lookup)
 *  POST /api/v1/certificate/revoke    body {"serial_number": "..."} (afterAll cleanup)
 *
 * GATING: a 503 from the list probe means the CA subsystem is unavailable in
 * this daemon profile; the spec then asserts the view's role="alert" error and
 * records a "gated" annotation instead of driving the flows.
 */

import { test, expect, type Page } from '@playwright/test';
import { serverBase, authFetch } from './fixtures/_http.ts';

test.use({ ignoreHTTPSErrors: true });

// ---------------------------------------------------------------------------
// Navigation helper
// ---------------------------------------------------------------------------

async function gotoCertificates(page: Page, hash = '#/certificates'): Promise<void> {
  await page.goto('./', { waitUntil: 'networkidle' });
  await page.evaluate((h) => { window.location.hash = h; }, hash);
  await page.waitForLoadState('networkidle');
  await expect(page.locator('.loading.loading-spinner')).toHaveCount(0, { timeout: 10_000 });
}

// ---------------------------------------------------------------------------
// Shared test state
// ---------------------------------------------------------------------------

const TEST_CN = `e2e-certificates-${Date.now()}.example.test`;
const LIST_URL = () => `${serverBase()}/api/v1/certificate/ca/list`;

let gated = false;
let gatedReason = '';

interface CertRow { common_name?: string; serial_number?: string }

async function assertGatedAlert(page: Page): Promise<void> {
  await gotoCertificates(page);
  await expect(page.getByRole('alert').first()).toBeVisible({ timeout: 10_000 });
}

function certRow(page: Page) {
  return page.locator('table tbody tr').filter({
    has: page.locator('td.font-mono.text-xs', { hasText: TEST_CN }),
  });
}

// ---------------------------------------------------------------------------
// Tests
// ---------------------------------------------------------------------------

test.describe.serial('Security > Certificates — issue/list/revoke against a real daemon', () => {
  test.afterAll(async () => {
    // Revoke every certificate the spec issued; 404 and transport errors are swallowed.
    try {
      const resp = await authFetch(`${LIST_URL()}?common_name=${encodeURIComponent(TEST_CN)}`);
      if (!resp.ok) return;
      const body = (await resp.json()) as { certificates?: CertRow[] } | CertRow[];
      const rows = Array.isArray(body) ? body : (body.certificates ?? []);
      for (const row of rows) {
        if (row.common_name !== TEST_CN || !row.serial_number) continue;
        const r = await authFetch(`${serverBase()}/api/v1/certificate/revoke`, {
          method: 'POST',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({ serial_number: row.serial_number }),
        });
        if (!r.ok && r.status !== 404) {
          console.warn(`certificates afterAll: revoke ${row.serial_number} returned ${r.status}`);
        }
      }
    } catch (e) {
      console.warn('certificates afterAll cleanup failed (non-fatal):', e);
    }
  });

  test('1. Certificates page renders heading and the five header buttons', async ({ page }) => {
    const probe = await authFetch(LIST_URL());
    if (probe.status === 503) {
      gated = true;
      gatedReason = `GET /api/v1/certificate/ca/list returned 503: ${await probe.text()}`;
      test.info().annotations.push({ type: 'gated', description: gatedReason });
    } else {
      expect(
        probe.ok,
        `GET /api/v1/certificate/ca/list expected 2xx or 503, got ${probe.status}: ${await probe.text()}`,
      ).toBe(true);
    }

    await gotoCertificates(page);
    await expect(page.getByRole('heading', { name: 'Certificates', exact: true })).toBeVisible();
    for (const name of ['Refresh', 'Download CA bundle', 'Generate CRL', 'Sign CSR', 'Issue certificate']) {
      await expect(page.getByRole('button', { name, exact: true })).toBeVisible();
    }
    if (gated) {
      await expect(page.getByRole('alert').first()).toBeVisible({ timeout: 10_000 });
    }
  });

  test('2. Issue certificate dialog issues a certificate and shows its PEM', async ({ page }) => {
    if (gated) {
      test.info().annotations.push({ type: 'gated', description: gatedReason });
      await assertGatedAlert(page);
      return;
    }
    await gotoCertificates(page);

    await page.getByRole('button', { name: 'Issue certificate', exact: true }).click();
    const dialog = page.getByRole('dialog', { name: 'Issue certificate dialog' });
    await expect(dialog).toBeVisible();
    await dialog.locator('#issue-cn').fill(TEST_CN);
    await dialog.locator('#issue-dns').fill(TEST_CN);

    const issueResponse = page.waitForResponse(
      (resp) => resp.url().includes('/api/v1/certificate') && resp.request().method() === 'POST',
    );
    await dialog.getByRole('button', { name: /^Issue$/ }).click();
    const resp = await issueResponse;
    expect(resp.status(), `issue request expected 2xx, got ${resp.status()}`).toBeLessThan(300);

    const result = page.getByRole('dialog', { name: 'Issued certificate' });
    await expect(result).toBeVisible({ timeout: 10_000 });
    await expect(result.locator('pre').first()).toContainText('-----BEGIN CERTIFICATE-----');
    await result.getByRole('button', { name: 'Done' }).click();
    await expect(result).toHaveCount(0);
  });

  test('3. issued certificate appears as a row in the list', async ({ page }) => {
    if (gated) {
      test.info().annotations.push({ type: 'gated', description: gatedReason });
      await assertGatedAlert(page);
      return;
    }
    await gotoCertificates(page);

    const row = certRow(page);
    if ((await row.count()) === 0) {
      await page.getByRole('button', { name: 'Refresh', exact: true }).click();
    }
    await expect(row, `Expected a row for CN "${TEST_CN}"`).toBeVisible({ timeout: 10_000 });
  });

  test('4. Revoke removes the certificate from the active list', async ({ page }) => {
    if (gated) {
      test.info().annotations.push({ type: 'gated', description: gatedReason });
      await assertGatedAlert(page);
      return;
    }
    await gotoCertificates(page);

    const row = certRow(page);
    await expect(row).toBeVisible({ timeout: 10_000 });
    await row.getByRole('button', { name: `Revoke certificate ${TEST_CN}` }).click();

    const confirm = page.getByRole('dialog', { name: 'Revoke certificate confirmation' });
    await expect(confirm).toBeVisible();
    const revokeResponse = page.waitForResponse(
      (resp) => resp.url().includes('/revoke') && resp.request().method() === 'POST',
    );
    await confirm.getByRole('button', { name: /^Revoke$/ }).click();
    const resp = await revokeResponse;
    expect(resp.status(), `revoke request expected 2xx, got ${resp.status()}`).toBeLessThan(300);

    await expect(confirm).toHaveCount(0, { timeout: 5_000 });
    // The list excludes revoked certificates by default, so the row leaves it.
    await expect(row).toHaveCount(0, { timeout: 10_000 });
  });

  test('5. Issue with an empty common name shows the dialog alert and sends no request', async ({ page }) => {
    if (gated) {
      test.info().annotations.push({ type: 'gated', description: gatedReason });
      await assertGatedAlert(page);
      return;
    }
    await gotoCertificates(page);

    let issueRequests = 0;
    page.on('request', (req) => {
      if (req.method() === 'POST' && req.url().includes('/api/v1/certificate')) issueRequests++;
    });

    await page.getByRole('button', { name: 'Issue certificate', exact: true }).click();
    const dialog = page.getByRole('dialog', { name: 'Issue certificate dialog' });
    await expect(dialog).toBeVisible();
    await dialog.locator('#issue-cn').fill('');
    await dialog.getByRole('button', { name: /^Issue$/ }).click();

    await expect(dialog.getByRole('alert')).toHaveText('Common name is required.');
    expect(issueRequests, 'an empty CN must not send an issue request').toBe(0);
    await dialog.getByRole('button', { name: 'Cancel' }).click();
    await expect(dialog).toHaveCount(0);
  });
});
