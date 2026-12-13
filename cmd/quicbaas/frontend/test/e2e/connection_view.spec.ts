/**
 * Settings > Connection, using the authenticated browser and real daemon
 * from the chromium-no-backend project's setup.
 */
import { test, expect } from '@playwright/test';

test('opens Connection from the sidebar and validates a daemon address', async ({ page }) => {
  await page.goto('/ui/');
  const connection = page.locator('aside nav').getByRole('button', { name: 'Connection', exact: true });
  await connection.click();
  await expect(connection).toHaveAttribute('aria-current', 'page');
  await expect(page.getByRole('heading', { name: 'Connection', exact: true })).toBeVisible();

  const { origin } = new URL(page.url());
  const address = page.getByRole('textbox', { name: 'Daemon address' });
  await expect(page.getByTestId('connection-address')).toHaveText(origin);
  await expect(page.getByTestId('connection-transport')).toHaveText('rest');
  await expect(address).toHaveValue(origin);

  await address.fill('https://daemon.example/api/v1');
  await page.getByRole('button', { name: 'Apply' }).click();
  await expect(page.getByRole('alert')).toContainText('HTTP or HTTPS origin');
  await expect(page).toHaveURL(`${origin}/ui/#/connection`);
});

test('opens the destination daemon UI with a fresh origin', async ({ page }) => {
  await page.goto('/ui/#/connection');
  const destination = new URL(page.url());
  const isLoopback = ['localhost', '127.0.0.1'].includes(destination.hostname);
  destination.hostname = isLoopback
    ? (destination.hostname === 'localhost' ? '127.0.0.1' : 'localhost')
    : 'quicbaas-connection-test.invalid';

  await page.getByRole('textbox', { name: 'Daemon address' }).fill(destination.origin);
  destination.hash = '';
  const navigation = page.waitForRequest(request =>
    request.isNavigationRequest() && request.url() === destination.href,
  );
  await page.getByRole('button', { name: 'Apply' }).click({ noWaitAfter: true });
  const request = await navigation;
  expect((await request.allHeaders()).authorization).toBeUndefined();
  if (isLoopback) {
    await expect(page).toHaveURL(`${destination.origin}/ui/#/login`);
  }
});
