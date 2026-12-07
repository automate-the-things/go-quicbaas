/**
 * backup_view.spec.ts
 *
 * Cluster > Backup (#/backup) against the real daemon: no request is stubbed.
 *
 * Flows (run serially; state builds across tests):
 *  1. The view renders: heading, the Backups table and an enabled Create.
 *  2. Create takes a full backup of the live keyspace: first a unique key
 *     (seedKey) is written through REST with the value "before"; then exactly
 *     one new backup id appears through REST, and its row shows "completed".
 *  3. Verify on that row shows "Valid" or the issues the server found.
 *  4. Restore on that row opens an in-page confirm dialog naming the backup;
 *     Cancel closes it without a request. The seeded key is then overwritten
 *     with "after" (a GET reads "after"), and "Restore backup" sends exactly
 *     one POST .../restore. A 200 shows the success toast and Restore turns
 *     back on, and a GET of the seeded key reads "before" again: the restore
 *     brought the backed-up data back. Any other answer fails the test.
 *  5. Delete on that row, after the confirm dialog, removes the row.
 *  6. The sidebar Backup entry is not marked soon.
 *
 * Gated daemon: when the daemon's config turns backup off, or no embedded node
 * runs, every /api/v1/backups handler answers 500 with a plain-text body
 * ("backup manager service not configured", "backup store unavailable"). The
 * beforeAll probe records that as `gated`; test 1 then asserts the view's error
 * alert with Retry and a disabled Create, and tests 2-5 return after the same
 * assertion. Any other probe failure fails the suite.
 *
 * Any other failure fails the suite: on a daemon with backup configured, create
 * must answer 201 and restore 200. Tests 3-5 need the backup test 2 made; in
 * serial mode Playwright skips them once test 2 fails.
 *
 * Selectors (cmd/quicbaas/frontend/src/views/cluster/BackupView.svelte):
 *  - Heading:     PageHeader title="Backup" (h1)                     (line 206)
 *  - Create:      role="button" name "Create"                        (lines 217-223)
 *  - List error:  div role="alert" with a Retry button               (lines 228-231)
 *  - Table:       DataTable ariaLabel="Backups"                      (line 250)
 *  - Search:      DataTable role="textbox" name "Search table", backup_id
 *                 searchable (components/core/DataTable.svelte searchLabel)
 *  - Row Verify:  role="button" name "Verify"                        (line 267)
 *  - Row Restore: role="button" name "Restore"                       (lines 268-273)
 *  - Restore:     div role="dialog" name "Restore backup confirmation" (line 297),
 *                 its "Cancel" (line 304) and "Restore backup" (line 305) buttons
 *  - Row Delete:  role="button" name "Delete", window.confirm first  (lines 136, 278)
 *  - Verify:      "Valid" badge, or the issues text                  (lines 282, 285)
 *  - Toasts:      ToastContainer div role="alert" .alert-error / .alert-success
 *
 * REST routes (pkg/api/rest/handlers_backup.go):
 *  GET    /api/v1/backups?limit=N          list, with total_count
 *  POST   /api/v1/backups                  create (empty body), 201
 *  POST   /api/v1/backups/{id}/verify      verify
 *  POST   /api/v1/backups/{id}/restore     restore (writes the live keyspace), 200
 *  DELETE /api/v1/backups/{id}             delete
 *
 * REST routes (pkg/api/rest/handlers_kv.go), for the seeded key:
 *  PUT    /api/v1/kv/default/{key}         body {"value": ...}, 2xx
 *  GET    /api/v1/kv/default/{key}         answers {"value": ...}
 *  DELETE /api/v1/kv/default/{key}         cleanup in afterAll; 404 tolerated
 */

import { test, expect, type Page } from '@playwright/test';
import { authFetch, serverBase } from './fixtures/_http.ts';

test.use({ ignoreHTTPSErrors: true });
test.describe.configure({ mode: 'serial' });

async function navigateTo(page: Page, hash: string): Promise<void> {
  await page.goto('/ui/', { waitUntil: 'networkidle' });
  await page.evaluate((h: string) => { window.location.hash = h; }, hash);
  await page.waitForLoadState('networkidle');
}

/** gated holds the probe's 500 body when the daemon has backup turned off. */
let gated: string | null = null;
/** createdId is the backup test 2 made, or null. */
let createdId: string | null = null;

const BACKUPS = (): string => `${serverBase()}/api/v1/backups`;

/** seedKey is the KV key test 2 writes before the backup and test 4 restores. */
const seedKey = `backup-e2e-${Date.now()}`;
const SEED_URL = (): string => `${serverBase()}/api/v1/kv/default/${encodeURIComponent(seedKey)}`;

/** putSeed writes value under seedKey through REST and asserts a 2xx. */
async function putSeed(value: string): Promise<void> {
  const resp = await authFetch(SEED_URL(), {
    method: 'PUT',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ value }),
  });
  const body = resp.ok ? '' : await resp.text();
  expect(resp.status, `PUT /api/v1/kv/default/${seedKey}: ${body}`).toBeGreaterThanOrEqual(200);
  expect(resp.status, `PUT /api/v1/kv/default/${seedKey}: ${body}`).toBeLessThan(300);
}

/** getSeed reads the value stored under seedKey through REST. */
async function getSeed(): Promise<unknown> {
  const resp = await authFetch(SEED_URL());
  const body = resp.ok ? '' : await resp.text();
  expect(resp.status, `GET /api/v1/kv/default/${seedKey}: ${body}`).toBe(200);
  return ((await resp.json()) as { value: unknown }).value;
}

/** listIds returns every backup id the daemon stores, through REST. */
async function listIds(): Promise<string[]> {
  const first = await authFetch(`${BACKUPS()}?limit=1`);
  expect(first.ok, `GET /api/v1/backups?limit=1: ${first.status}`).toBe(true);
  const { total_count } = (await first.json()) as { total_count: number };
  const limit = Math.max(total_count, 1);
  const resp = await authFetch(`${BACKUPS()}?limit=${limit}`);
  expect(resp.ok, `GET /api/v1/backups?limit=${limit}: ${resp.status}`).toBe(true);
  const body = (await resp.json()) as { backups: { backup_id: string }[] | null };
  return (body.backups ?? []).map((b) => b.backup_id);
}

async function gotoBackup(page: Page): Promise<void> {
  await navigateTo(page, '#/backup');
  await expect(page.getByRole('heading', { name: 'Backup', level: 1 })).toBeVisible();
}

const createButton = (page: Page) => page.getByRole('button', { name: 'Create', exact: true });

/** expectGated asserts the view's gated state: error alert with Retry, Create off. */
async function expectGated(page: Page): Promise<void> {
  const alert = page.locator('div[role="alert"]', { has: page.getByRole('button', { name: 'Retry' }) });
  await expect(alert).toBeVisible();
  // The daemon's 500 body is plain text, so the alert names the failure and
  // its status, or the server's own words when they reach the page.
  await expect(alert).toContainText(/Failed to load backups \(HTTP 500\)|not configured|backup store unavailable/);
  await expect(createButton(page)).toBeDisabled();
}

const backupRow = (page: Page, id: string) => page.getByRole('row').filter({ hasText: id });

// findRow searches the table for id, so the row is found whichever page the
// server's ordering puts it on. The search is debounced; callers rely on
// Playwright's auto-wait on the returned row.
async function findRow(page: Page, id: string) {
  await page.getByRole('textbox', { name: 'Search table' }).fill(id);
  return backupRow(page, id);
}

test.describe('Cluster > Backup', () => {
  test.beforeAll(async () => {
    const resp = await authFetch(`${BACKUPS()}?limit=1`);
    if (resp.ok) return;
    const body = await resp.text();
    if (resp.status === 500 && /not configured|backup store unavailable/.test(body)) {
      gated = body.trim();
      return;
    }
    throw new Error(`GET /api/v1/backups?limit=1: ${resp.status} ${body}`);
  });

  test.afterAll(async () => {
    if (!gated) {
      const kv = await authFetch(SEED_URL(), { method: 'DELETE' });
      if (!kv.ok && kv.status !== 404) {
        console.warn(`cleanup DELETE kv ${seedKey}: ${kv.status} ${await kv.text()}`);
      }
    }
    if (!createdId) return;
    const resp = await authFetch(`${BACKUPS()}/${encodeURIComponent(createdId)}`, { method: 'DELETE' });
    if (!resp.ok && resp.status !== 404) {
      // A cleanup failure must not hide the tests' result; report it.
      console.warn(`cleanup DELETE ${createdId}: ${resp.status} ${await resp.text()}`);
    }
  });

  test('renders the Backup view', async ({ page }) => {
    await gotoBackup(page);
    if (gated) {
      test.info().annotations.push({ type: 'gated', description: gated });
      await expectGated(page);
      return;
    }
    await expect(page.locator('table[aria-label="Backups"]')).toBeVisible();
    await expect(createButton(page)).toBeEnabled();
  });

  test('creates a backup of the live keyspace', async ({ page }) => {
    await gotoBackup(page);
    if (gated) { await expectGated(page); return; }

    await putSeed('before');
    expect(await getSeed(), `GET ${seedKey} before the backup`).toBe('before');

    const before = await listIds();
    await expect(createButton(page)).toBeEnabled();

    const posted = page.waitForResponse(
      (r) => r.url().endsWith('/api/v1/backups') && r.request().method() === 'POST',
    );
    await createButton(page).click();
    const post = await posted;

    const body = post.ok() ? '' : await post.text();
    expect(post.status(), `POST /api/v1/backups: ${body}`).toBe(201);

    // The view lists again after a create; wait until Create is back on.
    await expect(createButton(page)).toBeEnabled({ timeout: 15_000 });

    const after = await listIds();
    const added = after.filter((id) => !before.includes(id));
    expect(added, `new backup ids: ${added.join(', ')}`).toHaveLength(1);
    createdId = added[0];

    const row = await findRow(page, createdId);
    await expect(row).toBeVisible();
    await expect(row).toContainText('completed');
  });

  test('verifies the new backup', async ({ page }) => {
    await gotoBackup(page);
    if (gated) { await expectGated(page); return; }
    expect(createdId, 'the create test made a backup').not.toBeNull();
    const id = createdId!;

    const row = await findRow(page, id);
    await expect(row).toBeVisible();
    await row.getByRole('button', { name: 'Verify' }).click();

    const valid = row.getByText('Valid', { exact: true });
    const issues = row.locator('span.text-error');
    await expect(valid.or(issues)).toBeVisible();
    const outcome = (await valid.count()) > 0 ? 'Valid' : `issues: ${await issues.textContent()}`;
    test.info().annotations.push({ type: 'verify', description: outcome });
  });

  test('restores the new backup after the confirm dialog', async ({ page }) => {
    await gotoBackup(page);
    if (gated) { await expectGated(page); return; }
    expect(createdId, 'the create test made a backup').not.toBeNull();
    const id = createdId!;

    const row = await findRow(page, id);
    await expect(row).toBeVisible();
    const restoreButton = row.getByRole('button', { name: 'Restore', exact: true });
    const dialog = page.getByRole('dialog', { name: 'Restore backup confirmation' });

    let restorePosts = 0;
    page.on('request', (r) => {
      if (r.method() === 'POST' && r.url().includes('/restore')) restorePosts++;
    });

    await restoreButton.click();
    await expect(dialog).toBeVisible();
    await expect(dialog).toContainText(id);
    await dialog.getByRole('button', { name: 'Cancel', exact: true }).click();
    await expect(dialog).toHaveCount(0);
    expect(restorePosts, 'restore POSTs after Cancel').toBe(0);

    // Change the seeded key after the backup, so the restore has to bring
    // the backed-up value back.
    await putSeed('after');
    expect(await getSeed(), `GET ${seedKey} before the restore`).toBe('after');

    await restoreButton.click();
    await expect(dialog).toBeVisible();
    const posted = page.waitForResponse(
      (r) => r.url().includes(`/api/v1/backups/${encodeURIComponent(id)}/restore`)
        && r.request().method() === 'POST',
      { timeout: 60_000 },
    );
    await dialog.getByRole('button', { name: 'Restore backup', exact: true }).click();
    const post = await posted;

    const body = post.ok() ? '' : await post.text();
    expect(post.status(), `POST .../restore: ${body}`).toBe(200);
    await expect(page.locator('div[role="alert"].alert-success', { hasText: id })).toBeVisible();
    expect(((await post.json()) as { status: string }).status).toBe('completed');
    await expect(restoreButton).toBeEnabled({ timeout: 60_000 });
    expect(await getSeed(), `GET ${seedKey} after the restore`).toBe('before');
    test.info().annotations.push({ type: 'restore', description: 'completed' });
    expect(restorePosts, 'restore POSTs in total').toBe(1);
  });

  test('deletes the new backup', async ({ page }) => {
    await gotoBackup(page);
    if (gated) { await expectGated(page); return; }
    expect(createdId, 'the create test made a backup').not.toBeNull();
    const id = createdId!;

    const row = await findRow(page, id);
    await expect(row).toBeVisible();
    page.once('dialog', (d) => { void d.accept(); });
    await row.getByRole('button', { name: 'Delete' }).click();
    await expect(row).toHaveCount(0, { timeout: 10_000 });
    const ids = await listIds();
    expect(ids).not.toContain(id);
    createdId = null;
  });

  test('the sidebar Backup entry is not marked soon', async ({ page }) => {
    await navigateTo(page, '#/dashboard');
    const entry = page.locator('button', { hasText: 'Backup' }).first();
    await expect(entry).toBeVisible();
    await expect(entry.locator('.badge', { hasText: 'soon' })).toHaveCount(0);
  });
});
