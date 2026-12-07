/**
 * messaging_view.spec.ts
 *
 * Operational tests for Async > Messaging (#/messaging) against a real daemon.
 * The channel is created through the view's own dialog; nothing is mocked.
 * afterAll removes the channel through REST.
 *
 * Tests (run serially):
 *  1. Probe + renders — GET /api/v1/messaging/channels answers 2xx; the view
 *     shows the "Messaging" title, "Refresh channels" and "Create Channel". A
 *     503 (messaging unavailable) asserts "Failed to load channels:" and
 *     records a `gated` annotation; every later test returns after the same
 *     assertion.
 *  2. Error state — "Create" with an empty name shows "Channel name is required.".
 *  3. Create — name, buffer size 16, not persistent; the row shows the name and
 *     the persistent badge "no". A "Failed to create channel:" refusal is
 *     asserted in the dialog and annotated `refused`; the row tests return.
 *  4. Search — "Search channels" narrows to the row; an unmatched string shows
 *     "No channels match the search.".
 *  5. Publish error state — an empty payload shows "Payload is required.".
 *  6. Publish — the toast `Published to "<name>".` and the "Recently Published"
 *     card list the channel and payload; a "Publish failed:" refusal is
 *     asserted in the dialog and annotated `refused`.
 *     Both refusals count only when the daemon answered the request the
 *     click sent (POST /api/v1/messaging/channels, POST
 *     /api/v1/messaging/publish/{channel}) 501 "messaging notification
 *     service is not configured" and the dialog shows that message
 *     (fixtures/refusal.ts); success needs a 2xx answer.
 *  7. Delete — the confirmation dialog, then the row is gone.
 *
 * Verified selectors (cmd/quicbaas/frontend/src/views/async/MessagingView.svelte):
 *  - Title:              PageHeader "Messaging"                          (line 208)
 *  - Header buttons:     aria-label "Refresh channels" (214), "Create Channel" (222)
 *  - Load error:         .alert.alert-error "Failed to load channels: ..." (238-241)
 *  - Table:              searchLabel "Search channels", noMatchText
 *                        "No channels match the search."                 (255-256)
 *  - Row:                name (270), persistent badge "yes"/"no"         (274-278)
 *  - Row buttons:        "Publish to <name>" (287), "Delete channel <name>" (295)
 *  - Recently Published: card heading (312), channel and payload         (317-318)
 *  - Delete confirm:     role=dialog "Delete channel confirmation", "Delete" (331-341)
 *  - Create dialog:      role=dialog "Create Channel" (351); placeholder "e.g. orders"
 *                        (366); number input (373-379); checkbox (383-384);
 *                        error .alert.alert-error (387-388); submit aria-label "Create" (398)
 *  - Create errors:      "Channel name is required." (97), "Failed to create channel: ..." (114)
 *  - Publish dialog:     role=dialog "Publish Message" (413); payload <textarea>
 *                        (427-432); error .alert.alert-error (435-436); submit "Publish" (446)
 *  - Publish errors:     "Payload is required." (175), "Publish failed: ..." (199)
 *  - Toasts:             `Published to "<name>".` (194), `Channel "<name>" deleted.` (132)
 *
 * REST endpoints:
 *  GET    /api/v1/messaging/channels          (probe)
 *  DELETE /api/v1/messaging/channels/{name}   (cleanup)
 */

import { test, expect, type Page } from '@playwright/test';
import { serverBase, factoryAuthFetch } from './fixtures/_http.ts';
import { FACTORY_STORAGE_STATE } from './fixtures/auth.ts';
import { respondsTo, expectDaemonRefusal, expectDaemonSuccess, MESSAGING_UNAVAILABLE } from './fixtures/refusal.ts';

test.use({ ignoreHTTPSErrors: true, storageState: FACTORY_STORAGE_STATE });

// ---------------------------------------------------------------------------
// Navigation helpers
// ---------------------------------------------------------------------------

async function gotoMessaging(page: Page): Promise<void> {
  await page.goto('./', { waitUntil: 'networkidle' });
  await page.evaluate((h) => { window.location.hash = h; }, '#/messaging');
  await page.waitForLoadState('networkidle');
  await expect(page.locator('.loading.loading-spinner')).toHaveCount(0, { timeout: 10_000 });
}

// ---------------------------------------------------------------------------
// Shared test state
// ---------------------------------------------------------------------------

const TS = Date.now();
const NAME = `e2e-chan-${TS}`;
const PAYLOAD = `{"e2e":"${TS}"}`;
const CHANNELS_URL = `${serverBase()}/api/v1/messaging/channels`;

// null = not probed yet; true = messaging answered 503.
let gated: boolean | null = null;
// true once the server refused the create; the row tests return early.
let refused = false;

async function probeChannels(): Promise<boolean> {
  if (gated !== null) return gated;
  const resp = await factoryAuthFetch(CHANNELS_URL);
  if (resp.status === 503) {
    gated = true;
  } else if (resp.ok) {
    gated = false;
  } else {
    const body = await resp.text().catch(() => '');
    throw new Error(`GET messaging/channels answered ${resp.status}: ${body}`);
  }
  return gated;
}

async function assertGatedState(page: Page): Promise<void> {
  await gotoMessaging(page);
  await expect(page.locator('.alert.alert-error', { hasText: 'Failed to load channels:' })).toBeVisible();
}

function channelRow(page: Page) {
  return page.locator('tr').filter({ hasText: NAME });
}

async function openCreateDialog(page: Page) {
  await page.getByRole('button', { name: 'Create Channel', exact: true }).first().click();
  const dialog = page.getByRole('dialog', { name: 'Create Channel' });
  await expect(dialog).toBeVisible();
  return dialog;
}

async function openPublishDialog(page: Page) {
  await page.getByRole('button', { name: `Publish to ${NAME}`, exact: true }).click();
  const dialog = page.getByRole('dialog', { name: 'Publish Message' });
  await expect(dialog).toBeVisible();
  return dialog;
}

async function deleteChannel(): Promise<void> {
  try {
    const resp = await factoryAuthFetch(`${CHANNELS_URL}/${encodeURIComponent(NAME)}`, { method: 'DELETE' });
    if (!resp.ok && resp.status !== 404) {
      console.warn(`afterAll: delete channel ${NAME} answered ${resp.status}`);
    }
  } catch (err) {
    console.warn(`afterAll: delete channel ${NAME} failed: ${String(err)}`);
  }
}

// ---------------------------------------------------------------------------
// Tests
// ---------------------------------------------------------------------------

test.describe.serial('Async > Messaging — create, publish to and delete a channel', () => {

  test.afterAll(async () => {
    await deleteChannel();
  });

  test('1. The Messaging view renders its title and header buttons (or the gated state)', async ({ page }) => {
    if (await probeChannels()) {
      await assertGatedState(page);
      test.info().annotations.push({
        type: 'gated',
        description: 'GET /api/v1/messaging/channels answered 503: messaging is unavailable; the view shows "Failed to load channels:".',
      });
      return;
    }
    await gotoMessaging(page);
    await expect(page.getByRole('heading', { name: 'Messaging', exact: true })).toBeVisible();
    await expect(page.getByRole('button', { name: 'Refresh channels', exact: true })).toBeVisible();
    await expect(page.getByRole('button', { name: 'Create Channel', exact: true }).first()).toBeVisible();
  });

  test('2. Create with an empty name shows Channel name is required.', async ({ page }) => {
    if (await probeChannels()) { await assertGatedState(page); return; }
    await gotoMessaging(page);
    const dialog = await openCreateDialog(page);
    await dialog.getByPlaceholder('e.g. orders').fill('');
    await dialog.getByRole('button', { name: 'Create', exact: true }).click();
    await expect(dialog.locator('.alert.alert-error')).toContainText('Channel name is required.');
  });

  test('3. Creating a channel lists it as not persistent (or shows the refusal)', async ({ page }) => {
    if (await probeChannels()) { await assertGatedState(page); return; }
    await gotoMessaging(page);
    const dialog = await openCreateDialog(page);
    await dialog.getByPlaceholder('e.g. orders').fill(NAME);
    await dialog.locator('input[type="number"]').fill('16');
    await dialog.locator('input[type="checkbox"]').uncheck();
    const answer = page.waitForResponse(respondsTo('POST', '/api/v1/messaging/channels'));
    await dialog.getByRole('button', { name: 'Create', exact: true }).click();
    const resp = await answer;

    const failure = dialog.locator('.alert.alert-error', { hasText: 'Failed to create channel:' });
    await expect(failure.or(page.getByText(`Channel "${NAME}" created.`)).first()).toBeVisible();
    if (await failure.isVisible()) {
      const message = await expectDaemonRefusal(resp, failure, MESSAGING_UNAVAILABLE);
      refused = true;
      test.info().annotations.push({
        type: 'refused',
        description: `The server refused the create: ${message}`,
      });
      return;
    }
    expectDaemonSuccess(resp);
    await expect(dialog).toBeHidden();
    const row = channelRow(page);
    await expect(row).toBeVisible();
    await expect(row.getByText('no', { exact: true })).toBeVisible();
  });

  test('4. Search narrows to the channel and an unmatched string shows the no-match text', async ({ page }) => {
    if (await probeChannels()) { await assertGatedState(page); return; }
    if (refused) return;
    await gotoMessaging(page);
    const search = page.getByTestId('data-table-search');
    await search.fill(NAME);
    await expect(channelRow(page)).toBeVisible();
    await search.fill(`no-such-channel-${TS}`);
    await expect(page.getByTestId('data-table-no-match')).toContainText('No channels match the search.');
    await search.fill('');
  });

  test('5. Publish with an empty payload shows Payload is required.', async ({ page }) => {
    if (await probeChannels()) { await assertGatedState(page); return; }
    if (refused) return;
    await gotoMessaging(page);
    const dialog = await openPublishDialog(page);
    await dialog.locator('textarea').fill('');
    await dialog.getByRole('button', { name: 'Publish', exact: true }).click();
    await expect(dialog.locator('.alert.alert-error')).toContainText('Payload is required.');
  });

  test('6. Publishing shows the toast and the Recently Published card (or the refusal)', async ({ page }) => {
    if (await probeChannels()) { await assertGatedState(page); return; }
    if (refused) return;
    await gotoMessaging(page);
    const dialog = await openPublishDialog(page);
    await dialog.locator('textarea').fill(PAYLOAD);
    const answer = page.waitForResponse(respondsTo('POST', `/api/v1/messaging/publish/${encodeURIComponent(NAME)}`));
    await dialog.getByRole('button', { name: 'Publish', exact: true }).click();
    const resp = await answer;

    const published = page.getByText(`Published to "${NAME}".`);
    const failure = dialog.locator('.alert.alert-error', { hasText: 'Publish failed:' });
    await expect(published.or(failure).first()).toBeVisible();
    if (await failure.isVisible()) {
      const message = await expectDaemonRefusal(resp, failure, MESSAGING_UNAVAILABLE);
      test.info().annotations.push({
        type: 'refused',
        description: `The server refused the publish: ${message}`,
      });
      return;
    }
    expectDaemonSuccess(resp);
    await expect(dialog).toBeHidden();
    const card = page.locator('.card').filter({ has: page.getByRole('heading', { name: 'Recently Published' }) });
    await expect(card).toBeVisible();
    await expect(card).toContainText(NAME);
    await expect(card).toContainText(PAYLOAD);
  });

  test('7. Delete asks for confirmation and removes the row', async ({ page }) => {
    if (await probeChannels()) { await assertGatedState(page); return; }
    if (refused) return;
    await gotoMessaging(page);
    await page.getByRole('button', { name: `Delete channel ${NAME}`, exact: true }).click();
    const confirm = page.getByRole('dialog', { name: 'Delete channel confirmation' });
    await expect(confirm).toBeVisible();
    await confirm.getByRole('button', { name: 'Delete', exact: true }).click();
    await expect(page.getByText(`Channel "${NAME}" deleted.`)).toBeVisible();
    await expect(channelRow(page)).toHaveCount(0);
  });
});
