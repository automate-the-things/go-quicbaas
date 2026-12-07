/**
 * accounts_view.spec.ts
 *
 * Operational tests for Orchestrator > Accounts (#/accounts) against a real
 * daemon. Seeding and cleanup go through the REST API; nothing is mocked.
 *
 * Tests (run serially; state builds across tests):
 *  1. Probe + render — GET /api/v1/agent-accounts answers 2xx and the page shows
 *     the "Accounts" title, "Refresh accounts" and "Create account" buttons.
 *     A 503 (accounts subsystem unavailable) asserts the "Failed to load
 *     accounts:" alert instead and records a `gated` annotation.
 *  2. Create dialog errors — empty display name gives "Display name is
 *     required."; static_token with no token gives "Access token is required
 *     for the Static Token policy."
 *  3. Create — two claude / static_token accounts with a fixed placeholder
 *     token, both in a project the spec creates in beforeAll (so no
 *     tenant-wide default is ever touched). Success: the dialog closes and
 *     each card shows status "active"; the first account of the new project
 *     scope becomes its default (badge shown, its Set default disabled) and
 *     the second does not. Refusal (no credential store): the dialog's error
 *     is non-empty, a `refused` annotation is recorded and the row tests
 *     return early. A refusal counts only when the daemon answered the
 *     POST /api/v1/agent-accounts 503 "account service unavailable" and the
 *     dialog shows that message (fixtures/refusal.ts); a created account needs a 2xx answer.
 *  4. Search — the name narrows the count to "1 of N accounts"; an unknown
 *     name shows the no-match panel.
 *  5. Set default — switches the project default to the second account and
 *     back; the "default" badge follows it.
 *  6. Usage — "View usage" opens the "Account usage" dialog; "Close" closes it.
 *  7. Revoke — the status badge becomes "revoked" and Revoke is disabled.
 *  8. Delete — the confirm dialog's "Delete" removes the card.
 *
 * Verified selectors (cmd/quicbaas/frontend/src/views/orchestrator/AccountsView.svelte):
 *  - Title:             PageHeader h1 "Accounts"                      (line 956)
 *  - Refresh button:    aria-label="Refresh accounts"                 (line 965)
 *  - Create button:     aria-label="Create account"                   (line 973)
 *  - Load error:        .alert.alert-error "Failed to load accounts:" (lines 154, 981-985)
 *  - Search input:      data-testid="accounts-search"                 (line 1009)
 *  - Count:             data-testid="accounts-count" "N of M accounts" (lines 1018-1019)
 *  - No match:          data-testid="accounts-no-match"               (line 1025)
 *  - Card:              .card                                         (line 1033)
 *  - Status badge:      .badge {status}                               (line 1039)
 *  - Default badge:     .badge.badge-primary "default"                (lines 1041-1046)
 *  - Row buttons:       "Set {name} as default" (1071), "View usage for {name}" (1096),
 *                       "Revoke {name}" (1105), "Delete {name}" (1113)
 *  - Create dialog:     <dialog aria-label="Create account">          (line 473)
 *  - Dialog fields:     #acct-provider, #acct-display-name, #acct-project
 *                       ("" = Tenant-wide, else project id, 505-517),
 *                       #acct-refresh-policy,
 *                       #acct-access-token (static_token only, 548-560)
 *  - Dialog error:      p.text-error                                  (line 662)
 *  - Delete dialog:     aria-label="Confirm delete account" + "Delete" (lines 851, 869-877)
 *  - Usage dialog:      aria-label="Account usage" + "Close"          (lines 892, 934)
 *
 * REST endpoints:
 *  GET    /api/v1/agent-accounts?tenant_id=<factory tenant>        → {accounts: [...]}
 *  DELETE /api/v1/agent-accounts/{id}?tenant_id=<factory tenant>
 *  POST   /api/v1/projects {tenant_id: <factory tenant>, name}       → 201 {project: {id}}
 *  DELETE /api/v1/projects/{id}?tenant_id=<factory tenant>
 *
 * Cleanup (afterAll) deletes both accounts, then the project.
 *
 * The access token is a fixed placeholder string, never a real credential.
 */

import { test, expect, type Page, type Locator } from '@playwright/test';
import { serverBase, factoryAuthFetch } from './fixtures/_http.ts';
import { FACTORY_STORAGE_STATE, factoryTenantID } from './fixtures/auth.ts';
import { respondsTo, expectDaemonRefusal, expectDaemonSuccess, ACCOUNTS_UNAVAILABLE } from './fixtures/refusal.ts';

// Agent accounts and projects are tenant-only: the system tenant is refused
// them (403), so the spec acts as the factory tenant's admin global-setup
// provisions, in that tenant.
test.use({ ignoreHTTPSErrors: true, storageState: FACTORY_STORAGE_STATE });

// ---------------------------------------------------------------------------
// Navigation helper
// ---------------------------------------------------------------------------

async function gotoAccounts(page: Page, hash = '#/accounts'): Promise<void> {
  await page.goto('./', { waitUntil: 'networkidle' });
  await page.evaluate((h) => { window.location.hash = h; }, hash);
  await page.waitForLoadState('networkidle');
  await expect(page.locator('.loading.loading-spinner')).toHaveCount(0, { timeout: 10_000 });
}

// ---------------------------------------------------------------------------
// Shared test state
// ---------------------------------------------------------------------------

const TS = Date.now();
const ACCOUNT_NAME = `e2e-acct-${TS}`;
const PLACEHOLDER_TOKEN = 'e2e-placeholder-not-a-credential';
const listURL = (): string =>
  `${serverBase()}/api/v1/agent-accounts?tenant_id=${encodeURIComponent(factoryTenantID())}`;
// The second account; it must not contain ACCOUNT_NAME, so test 4's search
// still matches exactly one card.
const ALT_NAME = `e2e-acct-alt-${TS}`;
// The project both accounts live in: its default scope is the spec's own.
const PROJECT_NAME = `e2e-acct-proj-${TS}`;
let projectID = '';

const VALIDATION_MESSAGES = [
  'Display name is required.',
  'Access token is required for the Static Token policy.',
];

// null = not probed yet; true = the accounts subsystem answered 503.
let gated: boolean | null = null;
// Set when the server refused to create the account.
let refused = false;

async function probeAccounts(): Promise<boolean> {
  if (gated !== null) return gated;
  const resp = await factoryAuthFetch(listURL());
  if (resp.status === 503) {
    gated = true;
  } else if (resp.ok) {
    gated = false;
  } else {
    const body = await resp.text().catch(() => '');
    throw new Error(`GET agent-accounts answered ${resp.status}: ${body}`);
  }
  return gated;
}

async function assertGatedState(page: Page): Promise<void> {
  await gotoAccounts(page);
  await expect(
    page.locator('.alert.alert-error').filter({ hasText: 'Failed to load accounts:' }),
  ).toBeVisible();
}

function accountCard(page: Page, name = ACCOUNT_NAME): Locator {
  return page.locator('.card').filter({
    has: page.getByRole('button', { name: `Delete ${name}`, exact: true }),
  });
}

function defaultBadge(card: Locator): Locator {
  return card.locator('.badge', { hasText: /^\s*default\s*$/ });
}

function createDialog(page: Page): Locator {
  return page.getByRole('dialog', { name: 'Create account' });
}

// Creates a claude / static_token account named `name` in the spec's
// project through the Create dialog. Returns 'created' when the dialog
// closes, or the daemon's refusal message shown in the dialog.
async function createInDialog(page: Page, name: string): Promise<'created' | string> {
  await page.getByRole('button', { name: 'Create account', exact: true }).click();
  const dialog = createDialog(page);
  await expect(dialog).toBeVisible();

  await dialog.locator('#acct-provider').selectOption('claude');
  await dialog.locator('#acct-display-name').fill(name);
  await dialog.locator('#acct-project').selectOption(projectID);
  await dialog.locator('#acct-refresh-policy').selectOption('static_token');
  await dialog.locator('#acct-access-token').fill(PLACEHOLDER_TOKEN);
  const answer = page.waitForResponse(respondsTo('POST', '/api/v1/agent-accounts'));
  await dialog.getByRole('button', { name: 'Create', exact: true }).click();
  const resp = await answer;

  const errorLine = dialog.locator('p.text-error');
  let outcome = 'pending';
  await expect.poll(async () => {
    if (!(await dialog.isVisible())) { outcome = 'created'; return outcome; }
    const text = ((await errorLine.textContent().catch(() => '')) ?? '').trim();
    if (text !== '' && !VALIDATION_MESSAGES.includes(text)) { outcome = 'refused'; return outcome; }
    return 'pending';
  }, { timeout: 15_000 }).not.toBe('pending');

  if (outcome === 'created') {
    expectDaemonSuccess(resp);
    return 'created';
  }
  // A refusal counts only when the daemon answered the create 503 "account
  // service unavailable" and the dialog shows that message (fixtures/refusal.ts).
  return expectDaemonRefusal(resp, errorLine, ACCOUNTS_UNAVAILABLE);
}

function recordRefusal(message: string): void {
  expect(message.length).toBeGreaterThan(0);
  refused = true;
  test.info().annotations.push({
    type: 'refused',
    description: `The daemon refused to create the account (credential store unavailable): ${message}`,
  });
}

// ---------------------------------------------------------------------------
// Tests
// ---------------------------------------------------------------------------

test.describe.serial('Orchestrator > Accounts — create, narrow, revoke, delete', () => {

  test.beforeAll(async () => {
    if (await probeAccounts()) return;
    const resp = await factoryAuthFetch(`${serverBase()}/api/v1/projects`, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ tenant_id: factoryTenantID(), name: PROJECT_NAME }),
    });
    const text = await resp.text();
    expect(resp.status, `POST /api/v1/projects: ${text}`).toBe(201);
    const body = JSON.parse(text) as { project?: { id?: string } };
    projectID = body.project?.id ?? '';
    expect(projectID).toBeTruthy();
  });

  test.afterAll(async () => {
    try {
      const resp = await factoryAuthFetch(listURL());
      if (resp.ok) {
        const body = (await resp.json()) as { accounts?: Array<{ id: string; display_name?: string }> };
        for (const acct of body.accounts ?? []) {
          if (acct.display_name !== ACCOUNT_NAME && acct.display_name !== ALT_NAME) continue;
          const del = await factoryAuthFetch(
            `${serverBase()}/api/v1/agent-accounts/${encodeURIComponent(acct.id)}?tenant_id=${factoryTenantID()}`,
            { method: 'DELETE' },
          );
          if (!del.ok && del.status !== 404) {
            console.warn(`afterAll: delete account ${acct.id} answered ${del.status}`);
          }
        }
      }
    } catch (err) {
      console.warn(`afterAll: account cleanup failed: ${String(err)}`);
    }
    if (projectID === '') return;
    try {
      const del = await factoryAuthFetch(
        `${serverBase()}/api/v1/projects/${encodeURIComponent(projectID)}?tenant_id=${factoryTenantID()}`,
        { method: 'DELETE' },
      );
      if (!del.ok && del.status !== 404) {
        console.warn(`afterAll: delete project ${projectID} answered ${del.status}`);
      }
    } catch (err) {
      console.warn(`afterAll: project cleanup failed: ${String(err)}`);
    }
  });

  test('1. Accounts page renders title, Refresh and Create buttons (or the gated load alert)', async ({ page }) => {
    if (await probeAccounts()) {
      await assertGatedState(page);
      test.info().annotations.push({
        type: 'gated',
        description: 'GET /api/v1/agent-accounts answered 503: the accounts subsystem is unavailable; the view shows its load alert.',
      });
      return;
    }
    await gotoAccounts(page);
    await expect(page.getByRole('heading', { name: 'Accounts', exact: true })).toBeVisible();
    await expect(page.getByRole('button', { name: 'Refresh accounts', exact: true })).toBeVisible();
    await expect(page.getByRole('button', { name: 'Create account', exact: true })).toBeVisible();
  });

  test('2. Create dialog rejects an empty name and a static token policy without a token', async ({ page }) => {
    if (await probeAccounts()) { await assertGatedState(page); return; }
    await gotoAccounts(page);

    await page.getByRole('button', { name: 'Create account', exact: true }).click();
    const dialog = createDialog(page);
    await expect(dialog).toBeVisible();

    await dialog.getByRole('button', { name: 'Create', exact: true }).click();
    await expect(dialog.locator('p.text-error')).toHaveText('Display name is required.');

    await dialog.locator('#acct-refresh-policy').selectOption('static_token');
    await dialog.locator('#acct-display-name').fill(ACCOUNT_NAME);
    await expect(dialog.locator('#acct-access-token')).toBeVisible();
    await dialog.locator('#acct-access-token').fill('');
    await dialog.getByRole('button', { name: 'Create', exact: true }).click();
    await expect(dialog.locator('p.text-error')).toHaveText(
      'Access token is required for the Static Token policy.',
    );

    await dialog.getByRole('button', { name: 'Cancel', exact: true }).click();
    await expect(dialog).toBeHidden();
  });

  test('3. Create two static-token accounts in the spec project: both active, the first is its default, or the refusal is shown', async ({ page }) => {
    if (await probeAccounts()) { await assertGatedState(page); return; }
    await gotoAccounts(page);

    const first = await createInDialog(page, ACCOUNT_NAME);
    if (first !== 'created') { recordRefusal(first); return; }

    const card = accountCard(page);
    await expect(card).toBeVisible();
    await expect(card.getByText(ACCOUNT_NAME, { exact: true })).toBeVisible();
    await expect(card.locator('.badge', { hasText: /^\s*active\s*$/ })).toBeVisible();
    // The first account of an empty project scope becomes that scope's default.
    await expect(defaultBadge(card)).toBeVisible();
    await expect(
      page.getByRole('button', { name: `Set ${ACCOUNT_NAME} as default`, exact: true }),
    ).toBeDisabled();

    const second = await createInDialog(page, ALT_NAME);
    if (second !== 'created') { recordRefusal(second); return; }

    const alt = accountCard(page, ALT_NAME);
    await expect(alt).toBeVisible();
    await expect(alt.locator('.badge', { hasText: /^\s*active\s*$/ })).toBeVisible();
    // A second account does not displace the scope's default.
    await expect(defaultBadge(alt)).toHaveCount(0);
    await expect(defaultBadge(card)).toBeVisible();
  });

  test('4. Search narrows the list to the account and shows no-match for an unknown name', async ({ page }) => {
    if (await probeAccounts()) { await assertGatedState(page); return; }
    if (refused) return;
    await gotoAccounts(page);

    const search = page.getByTestId('accounts-search');
    await search.fill(ACCOUNT_NAME);
    await expect(page.getByTestId('accounts-count')).toHaveText(/^\s*1 of \d+ accounts\s*$/);
    await expect(accountCard(page)).toBeVisible();

    await search.fill(`no-such-account-${TS}`);
    await expect(page.getByTestId('accounts-no-match')).toBeVisible();

    await search.fill('');
    await expect(page.getByTestId('accounts-no-match')).toBeHidden();
    await expect(accountCard(page)).toBeVisible();
  });

  test('5. Set default moves the project default from one account to the other', async ({ page }) => {
    if (await probeAccounts()) { await assertGatedState(page); return; }
    if (refused) return;
    await gotoAccounts(page);

    // Both accounts live in the spec's project, so no tenant-wide default moves.
    const card = accountCard(page);
    const alt = accountCard(page, ALT_NAME);
    const setFirst = page.getByRole('button', { name: `Set ${ACCOUNT_NAME} as default`, exact: true });
    const setAlt = page.getByRole('button', { name: `Set ${ALT_NAME} as default`, exact: true });

    await setAlt.click();
    await expect(defaultBadge(alt)).toBeVisible();
    await expect(defaultBadge(card)).toHaveCount(0);
    await expect(setFirst).toBeEnabled();

    await setFirst.click();
    await expect(defaultBadge(card)).toBeVisible();
    await expect(defaultBadge(alt)).toHaveCount(0);
  });

  test('6. View usage opens the Account usage dialog and Close closes it', async ({ page }) => {
    if (await probeAccounts()) { await assertGatedState(page); return; }
    if (refused) return;
    await gotoAccounts(page);

    await page.getByRole('button', { name: `View usage for ${ACCOUNT_NAME}`, exact: true }).click();
    const usage = page.getByRole('dialog', { name: 'Account usage' });
    await expect(usage).toBeVisible();
    await usage.getByRole('button', { name: 'Close', exact: true }).click();
    await expect(usage).toBeHidden();
  });

  test('7. Revoke marks the account revoked and disables Revoke', async ({ page }) => {
    if (await probeAccounts()) { await assertGatedState(page); return; }
    if (refused) return;
    await gotoAccounts(page);

    const revoke = page.getByRole('button', { name: `Revoke ${ACCOUNT_NAME}`, exact: true });
    await revoke.click();
    await expect(accountCard(page).locator('.badge', { hasText: /^\s*revoked\s*$/ })).toBeVisible();
    await expect(revoke).toBeDisabled();
  });

  test('8. Delete through the confirm dialog removes the card', async ({ page }) => {
    if (await probeAccounts()) { await assertGatedState(page); return; }
    if (refused) return;
    await gotoAccounts(page);

    await page.getByRole('button', { name: `Delete ${ACCOUNT_NAME}`, exact: true }).click();
    const confirm = page.getByRole('dialog', { name: 'Confirm delete account' });
    await expect(confirm).toBeVisible();
    await confirm.getByRole('button', { name: 'Delete', exact: true }).click();
    await expect(confirm).toBeHidden();
    await expect(accountCard(page)).toHaveCount(0);
  });
});
