/**
 * parameters_view.spec.ts
 *
 * Data > Parameters against a real daemon: the page renders, a parameter is
 * created through the dialog, listed under its prefix, read back decoded in
 * the detail modal, edited, refused when a number value is not a number, and
 * deleted (go-quicbaas#2371).
 *
 * Runs in the chromium-no-backend project (daemon at QUICBAAS_UI_URL).
 */

import { test, expect, type Page } from '@playwright/test';
import { deleteParameter } from './fixtures/security_seed.ts';

test.use({ ignoreHTTPSErrors: true });

const PREFIX = `/e2e-params-${Date.now()}`;
const PATH = `${PREFIX}/db/host`;
const VALUE = `db-${Date.now()}.internal`;
const EDITED = `${VALUE}-edited`;

async function gotoParameters(page: Page): Promise<void> {
  await page.goto('./', { waitUntil: 'networkidle' });
  await page.evaluate(() => { window.location.hash = '#/parameters'; });
  await page.waitForLoadState('networkidle');
  await expect(page.locator('.loading.loading-spinner')).toHaveCount(0, { timeout: 10_000 });
}

async function showPrefix(page: Page): Promise<void> {
  const input = page.getByLabel('Path prefix');
  await input.fill(PREFIX);
  await input.press('Tab');
  await expect(page.locator('.loading.loading-spinner')).toHaveCount(0, { timeout: 10_000 });
}

test.describe.serial('Data > Parameters — create/list/detail/edit/delete', () => {
  test.afterAll(async () => {
    await deleteParameter(PATH);
  });

  test('1. renders the heading, the prefix control and New Parameter', async ({ page }) => {
    await gotoParameters(page);
    await expect(page.getByRole('heading', { name: 'Parameters' })).toBeVisible();
    await expect(page.getByLabel('Path prefix')).toBeVisible();
    await expect(page.getByRole('button', { name: /New Parameter/ }).first()).toBeVisible();
  });

  test('2. a number parameter whose value is not a number is refused in the dialog', async ({ page }) => {
    await gotoParameters(page);
    await page.getByRole('button', { name: /New Parameter/ }).first().click();
    const dialog = page.getByRole('dialog', { name: 'Parameter dialog' });
    await dialog.getByLabel('Path').fill(`${PREFIX}/port`);
    await dialog.getByLabel('Type').selectOption('number');
    await dialog.getByLabel('Value').fill('not-a-number');
    await dialog.getByRole('button', { name: 'Save' }).click();
    await expect(dialog.getByText('A number value must be a number.')).toBeVisible();
  });

  test('3. creates a parameter and lists it under its prefix', async ({ page }) => {
    await gotoParameters(page);
    await page.getByRole('button', { name: /New Parameter/ }).first().click();
    const dialog = page.getByRole('dialog', { name: 'Parameter dialog' });
    await dialog.getByLabel('Path').fill(PATH);
    await dialog.getByLabel('Value').fill(VALUE);
    await dialog.getByLabel(/^Tags/).fill('suite=e2e');
    await dialog.getByRole('button', { name: 'Save' }).click();
    await expect(dialog).toHaveCount(0, { timeout: 10_000 });

    await showPrefix(page);
    await expect(page.getByRole('cell', { name: PATH })).toBeVisible();
  });

  test('4. the detail modal shows the decoded value', async ({ page }) => {
    await gotoParameters(page);
    await showPrefix(page);
    await page.getByRole('button', { name: `View ${PATH}` }).click();
    await expect(page.getByLabel('Parameter value')).toHaveText(VALUE);
  });

  test('5. edits the value', async ({ page }) => {
    await gotoParameters(page);
    await showPrefix(page);
    await page.getByRole('button', { name: `Edit ${PATH}` }).click();
    const dialog = page.getByRole('dialog', { name: 'Parameter dialog' });
    await expect(dialog.getByLabel('Value')).toHaveValue(VALUE);
    await dialog.getByLabel('Value').fill(EDITED);
    await dialog.getByRole('button', { name: 'Save' }).click();
    await expect(dialog).toHaveCount(0, { timeout: 10_000 });

    await page.getByRole('button', { name: `View ${PATH}` }).click();
    await expect(page.getByLabel('Parameter value')).toHaveText(EDITED);
  });

  test('6. deletes the parameter', async ({ page }) => {
    await gotoParameters(page);
    await showPrefix(page);
    await page.getByRole('button', { name: `Delete ${PATH}` }).click();
    await page
      .getByRole('dialog', { name: 'Delete parameter confirmation' })
      .getByRole('button', { name: 'Delete' })
      .click();
    await expect(page.getByRole('cell', { name: PATH })).toHaveCount(0, { timeout: 10_000 });
  });
});
