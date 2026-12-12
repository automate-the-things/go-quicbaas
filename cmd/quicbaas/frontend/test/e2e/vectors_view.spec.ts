/**
 * Data > Vectors — Playwright E2E spec against a real daemon.
 *
 * Flows (serial):
 *   1. The view renders its title, the "New Namespace" button and the
 *      "Similarity Search" panel (or the gated state when the vector
 *      subsystem is off).
 *   2. Running a search with no namespace selected shows
 *      "Select a namespace first." in the search card.
 *   3. The Create namespace dialog rejects an empty name and a zero dimension.
 *   4. Creating a namespace (dim 4, euclidean) closes the dialog, shows the
 *      created toast and lists a card with "dim 4" and "euclidean" (or the
 *      server's refusal in the dialog). The refusal counts only when the
 *      daemon answered POST /api/v1/vector/namespaces 503 "vector service not
 *      available" and the dialog shows that message (fixtures/refusal.ts); success needs a 2xx.
 *   5. Clicking the card selects it into the search panel's Namespace select.
 *   6. Searching with an empty query shows "Enter a search query."; a real
 *      query must reach the daemon: a 2xx answer with n results shows
 *      "Results (n)" (or "No results." when n is 0) and no error; a 503 "vector
 *      service not available" answer counts only when the search card shows its error message
 *      (fixtures/refusal.ts).
 *   7. Delete asks for confirmation, shows the deleted toast and removes the card.
 *
 * Verified selectors (src/views/data/VectorsView.svelte):
 *   - PageHeader title "Vectors" (182); header button "New Namespace" (184-192).
 *   - Subsystem off: .alert.alert-info role="alert"
 *     "Vector database is not enabled on this node." (196-203).
 *   - Namespace cards div.card[role="button"] (224-235) with
 *     "<n> vectors · dim <d> · <metric>" (236-240); delete button aria-label
 *     "Delete namespace <name>" (243-250).
 *   - Search panel heading "Similarity Search" (262); Namespace <select> (268);
 *     query input placeholder "Enter search text…" (278-283); error
 *     .alert.alert-error in the card (297-299); button aria-label
 *     "Run similarity search" (301-307); "Results (<n>)" (317); "No results." (334).
 *   - dialog[aria-label="Delete namespace confirmation"] (345), "Delete" (353-356).
 *   - dialog[aria-label="Create namespace dialog"] (365): name placeholder
 *     "my-collection" (375-380), Dimension input[type=number] (384-391),
 *     Distance Metric <select> (396), error .alert.alert-error (369-371),
 *     "Create" (405-408).
 *   - Toasts: 'Namespace "<name>" created.' (111), 'Namespace "<name>" deleted.' (134).
 *
 * REST (sdk/typescript/src/rest.ts):
 *   - GET    /api/v1/vector/namespaces          (probe; 1598-1620)
 *   - DELETE /api/v1/vector/namespaces/{name}   (afterAll cleanup; 1638-1642)
 *   - POST   /api/v1/vector/namespaces/{name}/search/similar (test 6; 1645-1654)
 */
import { test, expect, type Page } from '@playwright/test';
import { serverBase, authFetch } from './fixtures/_http.ts';
import { respondsTo, expectDaemonRefusal, expectDaemonSuccess, VECTOR_UNAVAILABLE } from './fixtures/refusal.ts';

test.use({ ignoreHTTPSErrors: true });

// ---------------------------------------------------------------------------
// Navigation helpers
// ---------------------------------------------------------------------------

async function gotoVectors(page: Page): Promise<void> {
  await page.goto('./', { waitUntil: 'networkidle' });
  await page.evaluate((h) => { window.location.hash = h; }, '#/vectors');
  await page.waitForLoadState('networkidle');
  await expect(page.locator('.loading.loading-spinner')).toHaveCount(0, { timeout: 10_000 });
}

// ---------------------------------------------------------------------------
// Shared test state
// ---------------------------------------------------------------------------

const TS = Date.now();
const NAME = `e2e-vec-${TS}`;
const QUERY = `e2e query ${TS}`;
const NAMESPACES_URL = `${serverBase()}/api/v1/vector/namespaces`;

// null = not probed yet; true = the vector subsystem is off.
let gated: boolean | null = null;
// true once the server refused the create; the dependent tests return early.
let refused = false;

async function probeNamespaces(): Promise<boolean> {
  if (gated !== null) return gated;
  const resp = await authFetch(NAMESPACES_URL);
  if (resp.ok) {
    gated = false;
    return gated;
  }
  const body = await resp.text().catch(() => '');
  if (resp.status === 503 ||
      ([408, 500, 501].includes(resp.status) && /not (available|configured|compiled)/i.test(body))) {
    gated = true;
    return gated;
  }
  throw new Error(`GET vector/namespaces answered ${resp.status}: ${body}`);
}

async function assertGatedState(page: Page): Promise<void> {
  await gotoVectors(page);
  await expect(page.locator('.alert.alert-info', { hasText: 'Vector database is not enabled on this node.' })).toBeVisible();
  await expect(page.getByRole('button', { name: 'New Namespace', exact: true })).toBeDisabled();
}

function namespaceCard(page: Page) {
  return page.locator('div.card[role="button"]').filter({ hasText: NAME });
}

function searchCard(page: Page) {
  return page.locator('.card').filter({ has: page.getByRole('button', { name: 'Run similarity search', exact: true }) });
}

async function openCreateDialog(page: Page) {
  await page.getByRole('button', { name: 'New Namespace', exact: true }).click();
  const dialog = page.locator('dialog[aria-label="Create namespace dialog"]');
  await expect(dialog).toBeVisible();
  return dialog;
}

async function cleanupNamespace(): Promise<void> {
  try {
    const del = await authFetch(`${NAMESPACES_URL}/${encodeURIComponent(NAME)}`, { method: 'DELETE' });
    if (!del.ok && del.status !== 404) {
      console.warn(`afterAll: delete namespace ${NAME} answered ${del.status}`);
    }
  } catch (err) {
    console.warn(`afterAll: namespace cleanup failed: ${String(err)}`);
  }
}

// ---------------------------------------------------------------------------
// Tests
// ---------------------------------------------------------------------------

test.describe.serial('Data > Vectors — create, select, search and delete a namespace', () => {

  test.afterAll(async () => {
    await cleanupNamespace();
  });

  test('1. The Vectors view renders its title, New Namespace and the search panel (or the gated state)', async ({ page }) => {
    if (await probeNamespaces()) {
      await assertGatedState(page);
      test.info().annotations.push({
        type: 'gated',
        description: 'GET /api/v1/vector/namespaces says the vector subsystem is off; the view shows "Vector database is not enabled on this node." and disables New Namespace.',
      });
      return;
    }
    await gotoVectors(page);
    await expect(page.getByRole('heading', { name: 'Vectors', exact: true })).toBeVisible();
    await expect(page.getByRole('button', { name: 'New Namespace', exact: true })).toBeEnabled();
    await expect(page.getByRole('heading', { name: 'Similarity Search', exact: true })).toBeVisible();
  });

  test('2. Searching with no namespace selected shows "Select a namespace first."', async ({ page }) => {
    if (await probeNamespaces()) { await assertGatedState(page); return; }
    await gotoVectors(page);
    const card = searchCard(page);
    await expect(card.locator('select')).toHaveValue('');
    await card.getByRole('button', { name: 'Run similarity search', exact: true }).click();
    await expect(card.locator('.alert.alert-error')).toHaveText('Select a namespace first.');
  });

  test('3. The Create namespace dialog rejects an empty name and a zero dimension', async ({ page }) => {
    if (await probeNamespaces()) { await assertGatedState(page); return; }
    await gotoVectors(page);
    const dialog = await openCreateDialog(page);
    const error = dialog.locator('.alert.alert-error');
    const submit = dialog.getByRole('button', { name: 'Create', exact: true });

    await dialog.getByPlaceholder('my-collection').fill('');
    await submit.click();
    await expect(error).toHaveText('Namespace name is required.');

    await dialog.getByPlaceholder('my-collection').fill(NAME);
    await dialog.locator('input[type="number"]').fill('0');
    await submit.click();
    await expect(error).toHaveText('Dimension must be at least 1.');
  });

  test('4. Creating a namespace closes the dialog and lists its dimension and metric (or the refusal)', async ({ page }) => {
    if (await probeNamespaces()) { await assertGatedState(page); return; }
    await gotoVectors(page);
    const dialog = await openCreateDialog(page);
    await dialog.getByPlaceholder('my-collection').fill(NAME);
    await dialog.locator('input[type="number"]').fill('4');
    await dialog.locator('select').selectOption('euclidean');
    const answer = page.waitForResponse(respondsTo('POST', '/api/v1/vector/namespaces'));
    await dialog.getByRole('button', { name: 'Create', exact: true }).click();
    const resp = await answer;

    const failure = dialog.locator('.alert.alert-error');
    const created = page.getByText(`Namespace "${NAME}" created.`, { exact: true });
    await expect(failure.or(created).first()).toBeVisible();
    if (await failure.isVisible()) {
      const message = await expectDaemonRefusal(resp, failure, VECTOR_UNAVAILABLE);
      refused = true;
      test.info().annotations.push({
        type: 'refused',
        description: `The server refused the create: ${message}`,
      });
      return;
    }
    expectDaemonSuccess(resp);
    await expect(dialog).toBeHidden();
    const card = namespaceCard(page);
    await expect(card).toBeVisible();
    await expect(card).toContainText('dim 4');
    await expect(card).toContainText('euclidean');
  });

  test('5. Clicking the namespace card selects it in the search panel', async ({ page }) => {
    if (await probeNamespaces()) { await assertGatedState(page); return; }
    if (refused) return;
    await gotoVectors(page);
    await namespaceCard(page).click();
    await expect(searchCard(page).locator('select')).toHaveValue(NAME);
  });

  test('6. Search rejects an empty query and a real query shows one outcome', async ({ page }) => {
    if (await probeNamespaces()) { await assertGatedState(page); return; }
    if (refused) return;
    await gotoVectors(page);
    const card = searchCard(page);
    await card.locator('select').selectOption(NAME);
    const run = card.getByRole('button', { name: 'Run similarity search', exact: true });
    const error = card.locator('.alert.alert-error');

    await card.getByPlaceholder('Enter search text…').fill('');
    await run.click();
    await expect(error).toHaveText('Enter a search query.');

    await card.getByPlaceholder('Enter search text…').fill(QUERY);
    const noResults = card.getByText('No results.', { exact: true });
    const results = card.locator('.divider', { hasText: 'Results (' });
    // Arm the wait before the click: only the daemon's answer to the search
    // request counts, not the empty-query alert or "No results." left on screen.
    const answer = page.waitForResponse(
      respondsTo('POST', `/api/v1/vector/namespaces/${encodeURIComponent(NAME)}/search/similar`),
    );
    await run.click();
    const resp = await answer;
    await expect(card.locator('.loading.loading-spinner')).toHaveCount(0);

    let outcome: string;
    if (!resp.ok()) {
      outcome = `The search was refused: ${await expectDaemonRefusal(resp, error, VECTOR_UNAVAILABLE)}`;
    } else {
      expectDaemonSuccess(resp);
      await expect(error).toHaveCount(0);
      const body = (await resp.json()) as { results?: unknown[] };
      const n = body.results?.length ?? 0;
      if (n > 0) {
        await expect(results).toHaveText(`Results (${n})`);
        await expect(noResults).toHaveCount(0);
        outcome = `The search answered: Results (${n})`;
      } else {
        await expect(noResults).toBeVisible();
        await expect(results).toHaveCount(0);
        outcome = 'The search answered "No results."';
      }
    }
    test.info().annotations.push({ type: 'search', description: outcome });
  });

  test('7. Delete asks for confirmation, shows the deleted toast and removes the card', async ({ page }) => {
    if (await probeNamespaces()) { await assertGatedState(page); return; }
    if (refused) return;
    await gotoVectors(page);
    await page.getByRole('button', { name: `Delete namespace ${NAME}`, exact: true }).click();
    const confirm = page.locator('dialog[aria-label="Delete namespace confirmation"]');
    await expect(confirm).toBeVisible();
    await confirm.getByRole('button', { name: 'Delete', exact: true }).click();
    await expect(page.getByText(`Namespace "${NAME}" deleted.`, { exact: true })).toBeVisible();
    await expect(namespaceCard(page)).toHaveCount(0);
  });
});
