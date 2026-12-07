/**
 * crypto_view.spec.ts
 *
 * Operational tests for Security > Crypto Console (#/crypto) against a real
 * daemon. A KMS key is seeded through REST in beforeAll and deleted in
 * afterAll; no request is mocked.
 *
 * Tests (run serially):
 *  1. Page renders: "Crypto Console" heading and the Encrypt, Decrypt, Sign,
 *     Verify, Hash and Random Bytes card headings.
 *  2. Hash: "abc" with SHA256 gives the known digest
 *     ungWv48Bz+pBQUDeXa4iI7ADYaOWF3qctBD/YfIAFa0=.
 *  3. Random: 32 bytes gives base64 that decodes to 32 bytes.
 *  4. Encrypt then decrypt: the seeded key encrypts a unique plaintext; the
 *     ciphertext pasted into the Decrypt card with the same key decrypts back
 *     to the original plaintext.
 *  5. Error state: Encrypt with an empty key name shows the encrypt card's
 *     role="alert" ("Key name is required.", line 92).
 *
 * Verified selectors (cmd/quicbaas/frontend/src/views/security/CryptoView.svelte):
 *  - Title:              PageHeader title="Crypto Console"                 (line 266)
 *  - Card headings:      h3 Encrypt (271), Decrypt (293), Sign (315),
 *                        Verify (340), Hash (362), Random Bytes (386)
 *  - Encrypt key:        RefPicker combobox aria-label="Encrypt key name"  (line 273)
 *  - Plaintext:          textarea aria-label="Plaintext"                   (line 274)
 *  - Encrypt error:      role="alert"                                      (line 276)
 *  - Ciphertext result:  <pre> under "Ciphertext (base64, vN)"             (line 283)
 *  - Encrypt button:     "Encrypt"                                         (line 287)
 *  - Decrypt key:        RefPicker combobox aria-label="Decrypt key name"  (line 295)
 *  - Ciphertext input:   textarea aria-label="Ciphertext"                  (line 296)
 *  - Decrypt error:      role="alert"                                      (line 298)
 *  - Plaintext result:   <pre> under "Plaintext (vN)"                      (line 305)
 *  - Decrypt button:     "Decrypt"                                         (line 309)
 *  - Hash data:          textarea aria-label="Data to hash"                (line 364)
 *  - Hash algorithm:     select aria-label="Hash algorithm", HASH_ALGORITHMS
 *                        option "SHA256" (lines 37-46, 365)
 *  - Hash result:        <pre> under "Hash (base64)"                       (line 376)
 *  - Random bytes:       input aria-label="Number of random bytes"         (line 388)
 *  - Random result:      <pre> under "Random bytes (base64)"               (line 397)
 *  - Random button:      "Generate"                                        (line 401)
 *  - RefPicker (src/components/core/RefPicker.svelte): input role="combobox"
 *    with the aria-label (lines 351-356); options role="option" in a
 *    role="listbox" (444, 478). Typed text is the bound value (onInput, 181).
 *
 * REST endpoints:
 *  GET    /api/v1/kms/keys?limit=1   (probe)
 *  POST   /api/v1/kms/keys           (seed the encrypt/decrypt key)
 *  DELETE /api/v1/kms/keys/{name}    (cleanup via deleteKMSKey)
 *
 * GATING: a 503 from the KMS probe means the KMS subsystem is unavailable in
 * this daemon profile; no key is seeded, each test records a "gated"
 * annotation and asserts that Encrypt shows the encrypt card's role="alert".
 * The same gate applies when the KMS probe passes but POST /api/v1/crypto/hash
 * answers 501: this daemon profile has no crypto service (KMS disabled, so no
 * crypto manager is attached), and every crypto operation card answers with
 * its alert.
 */

import { test, expect, type Page } from '@playwright/test';
import { serverBase, authFetch } from './fixtures/_http.ts';
import { deleteKMSKey } from './fixtures/security_seed.ts';

test.use({ ignoreHTTPSErrors: true });

// ---------------------------------------------------------------------------
// Navigation helper
// ---------------------------------------------------------------------------

async function gotoCrypto(page: Page, hash = '#/crypto'): Promise<void> {
  await page.goto('./', { waitUntil: 'networkidle' });
  await page.evaluate((h) => { window.location.hash = h; }, hash);
  await page.waitForLoadState('networkidle');
  await expect(page.locator('.loading.loading-spinner')).toHaveCount(0, { timeout: 10_000 });
}

function card(page: Page, heading: string) {
  return page.locator('.card').filter({
    has: page.getByRole('heading', { name: heading, exact: true }),
  });
}

/** Fill a RefPicker combobox with a key name and settle on that value. */
async function pickKey(page: Page, label: string, name: string): Promise<void> {
  const combo = page.getByRole('combobox', { name: label });
  await combo.fill(name);
  const option = page.getByRole('option').filter({ hasText: name }).first();
  try {
    await option.waitFor({ state: 'visible', timeout: 5_000 });
    await option.click();
  } catch {
    // No option lists the key: the typed text is already the bound value;
    // Tab closes the listbox so it does not cover the next control.
    await combo.press('Tab');
  }
}

// ---------------------------------------------------------------------------
// Shared test state
// ---------------------------------------------------------------------------

const TS = Date.now();
const KEY_NAME = `e2e-crypto-${TS}`;
const PLAINTEXT = `e2e-crypto-${TS}`;

let gated = false;
let gatedReason = '';

async function assertGated(page: Page): Promise<void> {
  test.info().annotations.push({ type: 'gated', description: gatedReason });
  await gotoCrypto(page);
  await page.getByRole('combobox', { name: 'Encrypt key name' }).fill(KEY_NAME);
  await card(page, 'Encrypt').getByRole('button', { name: /^Encrypt$/ }).click();
  await expect(card(page, 'Encrypt').getByRole('alert')).toBeVisible({ timeout: 10_000 });
}

// ---------------------------------------------------------------------------
// Tests
// ---------------------------------------------------------------------------

test.describe.serial('Security > Crypto Console — hash, random and encrypt/decrypt round-trip', () => {
  test.beforeAll(async () => {
    const probe = await authFetch(`${serverBase()}/api/v1/kms/keys?limit=1`);
    if (probe.status === 503) {
      gated = true;
      gatedReason = `GET /api/v1/kms/keys returned 503: ${await probe.text()}`;
      return;
    }
    expect(
      probe.ok,
      `GET /api/v1/kms/keys expected 2xx or 503, got ${probe.status}: ${await probe.text()}`,
    ).toBe(true);

    const hash = await authFetch(`${serverBase()}/api/v1/crypto/hash`, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ data: 'YWJj', algorithm: 'SHA256' }),
    });
    if (hash.status === 501) {
      gated = true;
      gatedReason = `POST /api/v1/crypto/hash returned 501: ${await hash.text()}`;
      return;
    }
    expect(
      hash.ok,
      `POST /api/v1/crypto/hash expected 2xx or 501, got ${hash.status}: ${await hash.text()}`,
    ).toBe(true);

    const resp = await authFetch(`${serverBase()}/api/v1/kms/keys`, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({
        name: KEY_NAME,
        key_attributes: { algorithm: 'AES-256-GCM', key_usage: ['encrypt', 'decrypt'] },
      }),
    });
    expect(
      resp.ok,
      `POST /api/v1/kms/keys expected 2xx, got ${resp.status}: ${await resp.text()}`,
    ).toBe(true);
  });

  test.afterAll(async () => {
    await deleteKMSKey(KEY_NAME);
  });

  test('1. Crypto Console renders heading and the six operation cards', async ({ page }) => {
    await gotoCrypto(page);
    await expect(page.getByRole('heading', { name: 'Crypto Console', exact: true })).toBeVisible();
    for (const heading of ['Encrypt', 'Decrypt', 'Sign', 'Verify', 'Hash', 'Random Bytes']) {
      await expect(page.getByRole('heading', { name: heading, exact: true })).toBeVisible();
    }
    if (gated) await assertGated(page);
  });

  test('2. Hash of "abc" with SHA256 is the known digest', async ({ page }) => {
    if (gated) { await assertGated(page); return; }
    await gotoCrypto(page);

    const hashCard = card(page, 'Hash');
    await hashCard.getByRole('textbox', { name: 'Data to hash' }).fill('abc');
    await hashCard.getByRole('combobox', { name: 'Hash algorithm' }).selectOption('SHA256');
    await hashCard.getByRole('button', { name: /^Hash$/ }).click();

    await expect(hashCard.getByRole('alert')).toHaveCount(0);
    await expect(hashCard.locator('pre')).toHaveText('ungWv48Bz+pBQUDeXa4iI7ADYaOWF3qctBD/YfIAFa0=', {
      timeout: 10_000,
    });
  });

  test('3. Random bytes returns base64 of the requested length', async ({ page }) => {
    if (gated) { await assertGated(page); return; }
    await gotoCrypto(page);

    const randomCard = card(page, 'Random Bytes');
    await randomCard.getByRole('spinbutton', { name: 'Number of random bytes' }).fill('32');
    await randomCard.getByRole('button', { name: /^Generate$/ }).click();

    const pre = randomCard.locator('pre');
    await expect(pre).toBeVisible({ timeout: 10_000 });
    const b64 = ((await pre.textContent()) ?? '').trim();
    expect(atob(b64).length, `random bytes "${b64}" must decode to 32 bytes`).toBe(32);
  });

  test('4. Encrypt then decrypt with the seeded key returns the original plaintext', async ({ page }) => {
    if (gated) { await assertGated(page); return; }
    await gotoCrypto(page);

    const encCard = card(page, 'Encrypt');
    await pickKey(page, 'Encrypt key name', KEY_NAME);
    await encCard.getByRole('textbox', { name: 'Plaintext', exact: true }).fill(PLAINTEXT);
    await encCard.getByRole('button', { name: /^Encrypt$/ }).click();

    await expect(encCard.getByRole('alert')).toHaveCount(0);
    await expect(encCard.getByText(/Ciphertext \(base64, v\d+\)/)).toBeVisible({ timeout: 10_000 });
    const ciphertext = ((await encCard.locator('pre').textContent()) ?? '').trim();
    expect(ciphertext.length, 'ciphertext must not be empty').toBeGreaterThan(0);
    expect(ciphertext).not.toContain(PLAINTEXT);

    const decCard = card(page, 'Decrypt');
    await pickKey(page, 'Decrypt key name', KEY_NAME);
    await decCard.getByRole('textbox', { name: 'Ciphertext', exact: true }).fill(ciphertext);
    await decCard.getByRole('button', { name: /^Decrypt$/ }).click();

    await expect(decCard.getByRole('alert')).toHaveCount(0);
    await expect(decCard.getByText(/Plaintext \(v\d+\)/)).toBeVisible({ timeout: 10_000 });
    await expect(decCard.locator('pre')).toHaveText(PLAINTEXT);
  });

  test('5. Encrypt with an empty key name shows the encrypt alert', async ({ page }) => {
    if (gated) { await assertGated(page); return; }
    await gotoCrypto(page);

    const encCard = card(page, 'Encrypt');
    await encCard.getByRole('textbox', { name: 'Plaintext', exact: true }).fill(PLAINTEXT);
    await encCard.getByRole('button', { name: /^Encrypt$/ }).click();
    await expect(encCard.getByRole('alert')).toHaveText('Key name is required.');
  });
});
