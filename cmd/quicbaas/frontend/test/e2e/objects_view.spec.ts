/**
 * objects_view.spec.ts
 *
 * Operational tests for Data > Objects (#/objects) against a real daemon. The
 * object is uploaded through the view's own dialog; nothing is mocked.
 * afterAll removes the object through REST.
 *
 * Tests (run serially):
 *  1. Probe + renders — GET /api/v1/objects answers 2xx; the view shows the
 *     "Objects" title, "Refresh" and an enabled "Upload". A 408/500/501/503
 *     (object storage unavailable) asserts the "Object storage is not enabled
 *     on this node." alert with a disabled "Upload", or "Failed to load
 *     objects:", and records a `gated` annotation; every later test returns
 *     after the same assertion.
 *  2. Upload error states — the dialog's "Upload" is disabled with no file;
 *     with a file chosen and the key cleared, "Object key is required.".
 *  3. Upload — key `e2e-obj-<ts>/hello.txt`; the uploaded toast and the row.
 *     A server error shown in the dialog is annotated `refused`; the row
 *     tests return.
 *  4. Prefix filter — the test prefix keeps the row; an unknown prefix shows
 *     `No objects with prefix "<prefix>"`.
 *  5. Download — the browser receives a download with a non-empty name.
 *  6. Delete — the confirmation dialog, the deleted toast, the row is gone.
 *
 * Verified selectors (cmd/quicbaas/frontend/src/views/data/ObjectsView.svelte):
 *  - Gating:             408/500/501/503 "not available/configured/compiled" (51-57)
 *  - Title:              PageHeader "Objects"                            (line 217)
 *  - Header buttons:     "Refresh" (219-222), "Upload" (223-231, disabled when off)
 *  - Subsystem off:      .alert.alert-info role=alert "Object storage is not
 *                        enabled on this node." (236-243), "Subsystem disabled." (263)
 *  - Load error:         .alert.alert-error role=alert "Failed to load objects: ..." (265-268)
 *  - Prefix filter:      placeholder "Filter by key prefix (e.g. uploads/)…" (249-255, onchange)
 *  - Table:              searchLabel "Search objects", noMatchText
 *                        "No objects match the search." (277-278); empty with
 *                        prefix `No objects with prefix "<prefix>"` (284)
 *  - Row:                key (300); "Download <key>" (311), "Copy URL for <key>" (319,
 *                        not clicked: clipboard permission), "Delete <key>" (327)
 *  - Delete confirm:     <dialog aria-label="Delete object confirmation">, "Delete" (342-353)
 *  - Upload dialog:      <dialog aria-label="Upload object dialog"> (362); key
 *                        placeholder "path/to/file.txt" (376); input[type=file]
 *                        (382-387); error .alert.alert-error (366-367): "Object key
 *                        is required." (121) or the server message (138); "Upload"
 *                        disabled until a file is chosen (402)
 *  - Toasts:             `Object "<key>" uploaded.` (134), `Object "<key>" deleted.` (178)
 *
 * REST endpoints:
 *  GET    /api/v1/objects          (probe)
 *  DELETE /api/v1/objects/{key}    (cleanup, key URL-encoded)
 */

import { test, expect, type Page, type Response } from '@playwright/test';

/**
 * refusalText is the error text the daemon sent with a refused upload: the
 * JSON body's `error` or `message`, else the status text. The SDK shows the
 * same text, so the dialog must contain it.
 */
async function refusalText(resp: Response): Promise<string> {
  try {
    const body = (await resp.json()) as { error?: string; message?: string };
    return body.error ?? body.message ?? resp.statusText();
  } catch {
    return resp.statusText();
  }
}
import { serverBase, factoryAuthFetch } from './fixtures/_http.ts';
import { FACTORY_STORAGE_STATE } from './fixtures/auth.ts';

test.use({ ignoreHTTPSErrors: true, storageState: FACTORY_STORAGE_STATE });

// ---------------------------------------------------------------------------
// Navigation helpers
// ---------------------------------------------------------------------------

async function gotoObjects(page: Page): Promise<void> {
  await page.goto('./', { waitUntil: 'networkidle' });
  await page.evaluate((h) => { window.location.hash = h; }, '#/objects');
  await page.waitForLoadState('networkidle');
  await expect(page.locator('.loading.loading-spinner')).toHaveCount(0, { timeout: 10_000 });
}

// ---------------------------------------------------------------------------
// Shared test state
// ---------------------------------------------------------------------------

const TS = Date.now();
const PREFIX = `e2e-obj-${TS}/`;
const KEY = `${PREFIX}hello.txt`;
const NO_PREFIX = `e2e-none-${TS}/`;
const FILE = { name: 'e2e.txt', mimeType: 'text/plain', buffer: Buffer.from(`e2e ${TS}`) };
const OBJECTS_URL = `${serverBase()}/api/v1/objects`;
const GATED_STATUSES = [408, 500, 501, 503];
const PREFIX_PLACEHOLDER = 'Filter by key prefix (e.g. uploads/)…';

// null = not probed yet; true = object storage is unavailable.
let gated: boolean | null = null;
let gatedStatus = 0;
// true once the server refused the upload; the row tests return early.
let refused = false;

async function probeObjects(): Promise<boolean> {
  if (gated !== null) return gated;
  const resp = await factoryAuthFetch(OBJECTS_URL);
  if (GATED_STATUSES.includes(resp.status)) {
    gated = true;
    gatedStatus = resp.status;
  } else if (resp.ok) {
    gated = false;
  } else {
    const body = await resp.text().catch(() => '');
    throw new Error(`GET objects answered ${resp.status}: ${body}`);
  }
  return gated;
}

async function assertGatedState(page: Page): Promise<void> {
  await gotoObjects(page);
  const disabled = page.locator('.alert.alert-info[role="alert"]', {
    hasText: 'Object storage is not enabled on this node.',
  });
  const failed = page.locator('.alert.alert-error[role="alert"]', { hasText: 'Failed to load objects:' });
  await expect(disabled.or(failed).first()).toBeVisible();
  if (await disabled.isVisible()) {
    await expect(page.getByRole('button', { name: 'Upload', exact: true }).first()).toBeDisabled();
  }
}

function objectRow(page: Page) {
  return page.locator('tr').filter({ hasText: KEY });
}

async function openUploadDialog(page: Page) {
  await page.getByRole('button', { name: 'Upload', exact: true }).first().click();
  const dialog = page.locator('dialog[aria-label="Upload object dialog"]');
  await expect(dialog).toBeVisible();
  return dialog;
}

async function deleteObject(): Promise<void> {
  try {
    const resp = await factoryAuthFetch(`${OBJECTS_URL}/${encodeURIComponent(KEY)}`, { method: 'DELETE' });
    if (!resp.ok && resp.status !== 404) {
      console.warn(`afterAll: delete object ${KEY} answered ${resp.status}`);
    }
  } catch (err) {
    console.warn(`afterAll: delete object ${KEY} failed: ${String(err)}`);
  }
}

// ---------------------------------------------------------------------------
// Tests
// ---------------------------------------------------------------------------

test.describe.serial('Data > Objects — upload, filter, download and delete an object', () => {

  test.afterAll(async () => {
    await deleteObject();
  });

  test('1. The Objects view renders its title and header buttons (or the gated state)', async ({ page }) => {
    if (await probeObjects()) {
      await assertGatedState(page);
      test.info().annotations.push({
        type: 'gated',
        description: `GET /api/v1/objects answered ${gatedStatus}: object storage is unavailable; the view shows its disabled or load-error state.`,
      });
      return;
    }
    await gotoObjects(page);
    await expect(page.getByRole('heading', { name: 'Objects', exact: true })).toBeVisible();
    await expect(page.getByRole('button', { name: 'Refresh', exact: true })).toBeVisible();
    await expect(page.getByRole('button', { name: 'Upload', exact: true }).first()).toBeEnabled();
  });

  test('2. Upload is disabled without a file and a cleared key shows Object key is required.', async ({ page }) => {
    if (await probeObjects()) { await assertGatedState(page); return; }
    await gotoObjects(page);
    const dialog = await openUploadDialog(page);
    const submit = dialog.getByRole('button', { name: 'Upload', exact: true });
    await expect(submit).toBeDisabled();

    await dialog.locator('input[type="file"]').setInputFiles(FILE);
    await expect(submit).toBeEnabled();
    await dialog.getByPlaceholder('path/to/file.txt').fill('');
    await submit.click();
    await expect(dialog.locator('.alert.alert-error')).toContainText('Object key is required.');
  });

  test('3. Uploading an object shows the uploaded toast and lists the key (or the refusal)', async ({ page }) => {
    if (await probeObjects()) { await assertGatedState(page); return; }
    await gotoObjects(page);
    const dialog = await openUploadDialog(page);
    await dialog.locator('input[type="file"]').setInputFiles(FILE);
    await dialog.getByPlaceholder('path/to/file.txt').fill(KEY);
    // Observe the upload itself: an error is a refusal only when the daemon
    // answered the PUT with a failure. A client exception (no PUT sent) or an
    // error after a successful PUT fails the test.
    const put = page.waitForResponse(
      (r) => r.request().method() === 'PUT'
        && r.url().includes(`/api/v1/objects/${encodeURIComponent(KEY)}`),
      { timeout: 15_000 },
    ).catch(() => null);
    await dialog.getByRole('button', { name: 'Upload', exact: true }).click();

    const uploaded = page.getByText(`Object "${KEY}" uploaded.`);
    const failure = dialog.locator('.alert.alert-error');
    await expect(uploaded.or(failure).first()).toBeVisible();
    const resp = await put;
    expect(resp, 'the upload sent PUT /api/v1/objects/{key} to the daemon').not.toBeNull();
    if (await failure.isVisible()) {
      expect(
        resp!.ok(),
        `the daemon accepted the upload (${resp!.status()}) but the dialog shows: ${await failure.innerText()}`,
      ).toBe(false);
      await expect(failure).toContainText(await refusalText(resp!));
      refused = true;
      test.info().annotations.push({
        type: 'refused',
        description: `The server refused the upload: ${await failure.innerText()}`,
      });
      return;
    }
    expect(resp!.ok(), `PUT /api/v1/objects/{key}: ${resp!.status()}`).toBe(true);
    await expect(dialog).toBeHidden();
    await expect(objectRow(page)).toBeVisible();
  });

  test('4. The prefix filter keeps the object for its prefix and shows the empty state for another', async ({ page }) => {
    if (await probeObjects()) { await assertGatedState(page); return; }
    if (refused) return;
    await gotoObjects(page);
    const filter = page.getByPlaceholder(PREFIX_PLACEHOLDER);

    await filter.fill(PREFIX);
    await filter.press('Enter');
    await page.waitForLoadState('networkidle');
    await expect(objectRow(page)).toBeVisible();

    await filter.fill(NO_PREFIX);
    await filter.press('Enter');
    await page.waitForLoadState('networkidle');
    await expect(page.getByText(`No objects with prefix "${NO_PREFIX}"`)).toBeVisible();

    await filter.fill('');
    await filter.press('Enter');
    await page.waitForLoadState('networkidle');
    await expect(objectRow(page)).toBeVisible();
  });

  test('5. Download hands the browser a file with a name', async ({ page }) => {
    if (await probeObjects()) { await assertGatedState(page); return; }
    if (refused) return;
    await gotoObjects(page);
    const [download] = await Promise.all([
      page.waitForEvent('download'),
      page.getByRole('button', { name: `Download ${KEY}`, exact: true }).click(),
    ]);
    expect(download.suggestedFilename()).not.toBe('');
  });

  test('6. Delete asks for confirmation, shows the deleted toast and removes the row', async ({ page }) => {
    if (await probeObjects()) { await assertGatedState(page); return; }
    if (refused) return;
    await gotoObjects(page);
    await page.getByRole('button', { name: `Delete ${KEY}`, exact: true }).click();
    const confirm = page.locator('dialog[aria-label="Delete object confirmation"]');
    await expect(confirm).toBeVisible();
    await confirm.getByRole('button', { name: 'Delete', exact: true }).click();
    await expect(page.getByText(`Object "${KEY}" deleted.`)).toBeVisible();
    await expect(objectRow(page)).toHaveCount(0);
  });
});
