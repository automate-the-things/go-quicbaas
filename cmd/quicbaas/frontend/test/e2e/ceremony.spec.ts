/**
 * Security > Ceremony E2E.
 *
 * Since go-qrdb v0.58.7 the ceremony page drives the holder quorum: begin a
 * per-holder challenge, then submit the factor response and the share. Both
 * go through the SDK BarrierClient (POST /api/v1/barrier/quorum/begin and
 * /api/v1/barrier/quorum/submit). The officer list, claim-cert, claim-share
 * and enroll-external-officer surfaces are gone, and so are their routes.
 *
 * The quorum routes are fulfilled by page.route so the specs do not depend
 * on the daemon's seal state; every removed or legacy route is guarded and
 * fails the spec if the page ever requests it.
 */

import { test, expect, type Page, type Request, type Route } from '@playwright/test';

test.use({ ignoreHTTPSErrors: true });

const removedRoutes = [
  '**/api/v1/ceremony/**',
  '**/api/v1/seal/**',
  '**/api/v1/init/officers',
  '**/api/v1/init/claim-cert',
  '**/api/v1/init/officer-share',
  '**/api/v1/init/enroll-external-officer',
  '**/api/v1/barrier/shamir/unseal-share',
];

const challenge = {
  challenge_id: 'e2e-ch-1',
  domain: 'unseal',
  op: 'unseal',
  username: 'e2e-holder',
  factor: 'webauthn',
  nonce: 'ZTJlLW5vbmNl',
  expires_at: '2099-01-01T00:00:00Z',
};

async function gotoCeremony(page: Page): Promise<void> {
  await page.goto('./', { waitUntil: 'networkidle' });
  await page.evaluate(() => { window.location.hash = '#/ceremony'; });
  await page.waitForLoadState('networkidle');
}

async function installRemovedRouteGuard(page: Page): Promise<string[]> {
  const hits: string[] = [];
  for (const pattern of removedRoutes) {
    await page.route(pattern, async (route: Route, request: Request) => {
      hits.push(request.url());
      await route.abort();
    });
  }
  return hits;
}

interface QuorumStub {
  begins: unknown[];
  submits: unknown[];
}

async function stubQuorum(
  page: Page,
  opts: { beginStatus?: number; submitStatus?: number; outcome?: Record<string, unknown> } = {},
): Promise<QuorumStub> {
  const stub: QuorumStub = { begins: [], submits: [] };
  await page.route('**/api/v1/barrier/quorum/begin', async (route) => {
    stub.begins.push(route.request().postDataJSON());
    if (opts.beginStatus && opts.beginStatus !== 200) {
      await route.fulfill({ status: opts.beginStatus, json: { error: 'factor not enrolled' } });
      return;
    }
    await route.fulfill({ status: 200, json: challenge });
  });
  await page.route('**/api/v1/barrier/quorum/submit', async (route) => {
    stub.submits.push(route.request().postDataJSON());
    if (opts.submitStatus && opts.submitStatus !== 200) {
      await route.fulfill({ status: opts.submitStatus, json: { error: 'factor response rejected' } });
      return;
    }
    await route.fulfill({
      status: 200,
      json: opts.outcome ?? { domain: 'unseal', op: 'unseal', required: 3, submitted: 1, complete: false },
    });
  });
  return stub;
}

async function begin(page: Page, username: string): Promise<void> {
  const form = page.getByTestId('ceremony-quorum-begin');
  await expect(form).toBeVisible();
  await form.getByLabel(/^Username$/i).fill(username);
  await form.getByLabel(/^Factor/i).fill('webauthn');
  await form.getByRole('button', { name: /Begin/i }).click();
}

test.describe('Security > Ceremony', () => {

  test('1. #/ceremony renders the "Ceremony" heading', async ({ page }) => {
    await installRemovedRouteGuard(page);
    await gotoCeremony(page);
    await expect(
      page.getByRole('heading', { name: 'Ceremony', exact: true }),
    ).toBeVisible();
  });

  test('2. sidebar exposes "Ceremony" under SECURITY', async ({ page }) => {
    await installRemovedRouteGuard(page);
    await page.goto('./', { waitUntil: 'networkidle' });
    await expect(
      page.locator('aside nav button', { hasText: 'Ceremony' }),
    ).toBeVisible();
  });

  test('3. the quorum begin form is shown and the removed officer surfaces are not', async ({ page }) => {
    await installRemovedRouteGuard(page);
    await gotoCeremony(page);
    await expect(page.getByTestId('ceremony-quorum-begin')).toBeVisible();
    for (const id of ['ceremony-officer-list', 'ceremony-claim-challenge', 'ceremony-claim-share', 'ceremony-enroll-form']) {
      await expect(page.getByTestId(id)).toHaveCount(0);
    }
  });

  test('4. Operation selector exposes every quorum op of both key domains', async ({ page }) => {
    await installRemovedRouteGuard(page);
    await gotoCeremony(page);
    const select = page.getByLabel(/^Operation$/);
    await expect(select).toBeVisible();
    const options = await select.locator('option').allTextContents();
    expect(options).toEqual([
      'Unseal (unseal key)',
      'Seal (unseal key)',
      'Root token (unseal key)',
      'Rekey (unseal key)',
      'Rekey (recovery key)',
      'Recover (recovery key)',
    ]);
  });

  test('5. begin then submit go through /api/v1/barrier/quorum/* and never a removed route', async ({ page }) => {
    const hits = await installRemovedRouteGuard(page);
    const stub = await stubQuorum(page);
    await gotoCeremony(page);

    await begin(page, 'e2e-holder');
    const shown = page.getByTestId('ceremony-quorum-challenge');
    await expect(shown).toContainText('e2e-ch-1');
    expect(stub.begins).toEqual([{ domain: 'unseal', op: 'unseal', username: 'e2e-holder', factor: 'webauthn' }]);

    const submit = page.getByTestId('ceremony-quorum-submit');
    await submit.getByLabel(/Factor response/i).fill('cmVzcA==');
    await submit.getByLabel(/^Share/i).fill('c2hhcmU=');
    await submit.getByRole('button', { name: /Submit/i }).click();

    await expect(page.getByTestId('ceremony-quorum-outcome')).toContainText('unseal: 1/3');
    expect(stub.submits).toEqual([{
      domain: 'unseal',
      op: 'unseal',
      username: 'e2e-holder',
      challenge_id: 'e2e-ch-1',
      factor: 'webauthn',
      response: 'cmVzcA==',
      share: 'c2hhcmU=',
    }]);
    expect(hits).toEqual([]);
  });

  test('6. a refused begin shows the server error and no challenge', async ({ page }) => {
    const hits = await installRemovedRouteGuard(page);
    await stubQuorum(page, { beginStatus: 403 });
    await gotoCeremony(page);

    await begin(page, 'e2e-holder');
    await expect(page.getByTestId('ceremony-quorum-begin').getByRole('alert')).toContainText('403');
    await expect(page.getByTestId('ceremony-quorum-challenge')).toHaveCount(0);
    expect(hits).toEqual([]);
  });

  test('7. a refused submit shows the server error and keeps the challenge', async ({ page }) => {
    const hits = await installRemovedRouteGuard(page);
    await stubQuorum(page, { submitStatus: 401 });
    await gotoCeremony(page);

    await begin(page, 'e2e-holder');
    const submit = page.getByTestId('ceremony-quorum-submit');
    await submit.getByLabel(/^Share/i).fill('c2hhcmU=');
    await submit.getByRole('button', { name: /Submit/i }).click();

    await expect(submit.getByRole('alert')).toContainText('401');
    await expect(page.getByTestId('ceremony-quorum-outcome')).toHaveCount(0);
    expect(hits).toEqual([]);
  });
});
