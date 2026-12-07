/**
 * Inference view (#/inference) — validates the prompt and toggles every
 * control against a real daemon, without sending a request.
 *
 * Flows (serial):
 *   (a) renders: h1 "Inference", h2 "Target" and "Prompt"; with no backends,
 *       "No backends registered." and Send disabled; otherwise the backend
 *       select's enabled options match the server's non-session-only backends
 *       and every session-only option is disabled with " — session only".
 *   (b) model area: exactly one model outcome is shown; the model override
 *       input takes and clears a value.
 *   (c) host affinity: the "Any" select or "No fleet nodes found ..."; picking
 *       a host shows the strict checkbox, picking "Any" hides it.
 *   (d) system prompt: the toggle expands the panel, shows "set" while the
 *       system prompt is non-empty, and collapses it again.
 *   (e) stream: the streaming checkbox toggles off and back on.
 *   (f) prompt validation: an empty prompt is blocked by the browser
 *       (valueMissing); a whitespace prompt shows "Prompt is required.".
 *
 * Verified selectors (src/views/orchestrator/InferenceView.svelte):
 *   - h1 "Inference" (PageHeader, 403-407); h2 "Target" (414), "Prompt" (587)
 *   - backends load error role=alert "Failed to load backends: ..." (416-419)
 *   - "No backends registered." (422-434)
 *   - select#inference-backend, options "<name> (<type>)", session-only options
 *     disabled with " — session only" (100-110, 446-463)
 *   - select#inference-host (first option "Any", value '') or
 *     "No fleet nodes found for this backend." (474-498); #inference-host-strict (500-512)
 *   - model: "Loading models" skeleton (521-522); "Failed to load models:" (523-532),
 *     "No provider configured for this backend" (534-543), "No models reachable." (545-547),
 *     select#inference-model (550-560); #inference-model-override (566-574)
 *   - button[aria-controls="system-prompt-panel"] with aria-expanded and badge "set"
 *     (593-609); #system-prompt-panel / #inference-system-prompt (610-625)
 *   - textarea#inference-prompt (required, 635-646); p#prompt-error (245-248, 647-649)
 *   - #inference-stream "Enable streaming mode" (656-663)
 *   - Send "Send prompt to the selected backend" (683-696)
 *   - h2 "Response" (706-711); "Session History (" (788-794)
 *
 * REST endpoints (sdk/typescript/src/rest.ts):
 *   - GET /api/v1/orchestrator/backends (865-866) — the probe.
 *   - POST /api/v1/orchestrator/inference (1384-1399) — must never be called;
 *     every test counts such requests and asserts zero.
 *
 * Gated state: a 503 from the backends probe makes the spec assert the
 * "Failed to load backends:" alert and annotate 'gated'; later tests return
 * early after the same assertion. Any other non-2xx fails the spec.
 *
 * No flow here sends an inference request or starts a job.
 */

import { test, expect, type Locator, type Page, type Request } from '@playwright/test';
import { serverBase, factoryAuthFetch } from './fixtures/_http.ts';
import { FACTORY_STORAGE_STATE } from './fixtures/auth.ts';

test.use({ ignoreHTTPSErrors: true, storageState: FACTORY_STORAGE_STATE });

// ---------------------------------------------------------------------------
// Helpers
// ---------------------------------------------------------------------------

async function gotoInference(page: Page): Promise<void> {
  await page.goto('./', { waitUntil: 'networkidle' });
  await page.evaluate((h) => { window.location.hash = h; }, '#/inference');
  await page.waitForLoadState('networkidle');
  await expect(page.locator('.loading.loading-spinner')).toHaveCount(0, { timeout: 10_000 });
}

/** Counts every POST to the inference endpoint made by the page. */
function countInferencePosts(page: Page): { count: number } {
  const counter = { count: 0 };
  page.on('request', (req: Request) => {
    if (req.method() === 'POST' && req.url().includes('/api/v1/orchestrator/inference')) {
      counter.count += 1;
    }
  });
  return counter;
}

interface BackendInfo {
  name: string;
  type?: string;
  capabilities?: { kind?: string };
}

const SESSION_ONLY_NAMES = new Set(['claude', 'codex', 'opencode']);

function isSessionOnly(b: BackendInfo): boolean {
  return b.capabilities?.kind === 'agent' || SESSION_ONLY_NAMES.has(b.name);
}

const TS = Date.now();
const BACKENDS_URL = `${serverBase()}/api/v1/orchestrator/backends`;

// null = not probed yet; true = the backends endpoint answered 503.
let gated: boolean | null = null;
let backends: BackendInfo[] = [];

async function probeBackends(): Promise<boolean> {
  if (gated !== null) return gated;
  const resp = await factoryAuthFetch(BACKENDS_URL);
  if (resp.status === 503) {
    gated = true;
  } else if (resp.ok) {
    gated = false;
    const body = (await resp.json()) as { backends?: BackendInfo[] };
    backends = body.backends ?? [];
  } else {
    const body = await resp.text().catch(() => '');
    throw new Error(`GET orchestrator/backends answered ${resp.status}: ${body}`);
  }
  return gated;
}

async function assertGatedState(page: Page): Promise<void> {
  await expect(page.getByRole('alert').filter({ hasText: 'Failed to load backends:' })).toBeVisible();
}

async function assertNoBackendsState(page: Page): Promise<void> {
  await expect(page.getByText('No backends registered.')).toBeVisible();
  await expect(page.getByRole('button', { name: 'Send prompt to the selected backend' })).toBeDisabled();
}

/**
 * Navigates to the view and returns true when the remaining assertions of a
 * test that needs a backend must be skipped (gated or no backends), after
 * asserting the state the view shows instead.
 */
async function openOrEarlyReturn(page: Page): Promise<boolean> {
  const isGated = await probeBackends();
  await gotoInference(page);
  if (isGated) {
    await assertGatedState(page);
    return true;
  }
  if (backends.length === 0) {
    await assertNoBackendsState(page);
    return true;
  }
  return false;
}

// ---------------------------------------------------------------------------
// Tests
// ---------------------------------------------------------------------------

test.describe.serial('Orchestrator > Inference — controls and prompt validation without sending', () => {
  test('renders the target and prompt cards and lists the server backends', async ({ page }) => {
    const posts = countInferencePosts(page);
    const isGated = await probeBackends();
    await gotoInference(page);

    await expect(page.getByRole('heading', { level: 1, name: 'Inference' })).toBeVisible();
    await expect(page.getByRole('heading', { level: 2, name: 'Target' })).toBeVisible();
    await expect(page.getByRole('heading', { level: 2, name: 'Prompt' })).toBeVisible();

    if (isGated) {
      await assertGatedState(page);
      test.info().annotations.push({
        type: 'gated',
        description: 'GET /api/v1/orchestrator/backends answered 503: the view shows "Failed to load backends:".',
      });
      expect(posts.count).toBe(0);
      return;
    }

    if (backends.length === 0) {
      await assertNoBackendsState(page);
      test.info().annotations.push({
        type: 'no-backends',
        description: 'The server lists no backends: the view shows "No backends registered." and Send is disabled.',
      });
      expect(posts.count).toBe(0);
      return;
    }

    const select = page.locator('select#inference-backend');
    await expect(select).toBeVisible();

    const distinct = new Map<string, BackendInfo>();
    for (const b of backends) if (!distinct.has(b.name)) distinct.set(b.name, b);
    const expectedEnabled = [...distinct.values()].filter((b) => !isSessionOnly(b)).length;
    await expect(select.locator('option:not([disabled])')).toHaveCount(expectedEnabled);

    const disabledOptions = select.locator('option[disabled]');
    const expectedDisabled = distinct.size - expectedEnabled;
    await expect(disabledOptions).toHaveCount(expectedDisabled);
    for (let i = 0; i < expectedDisabled; i++) {
      await expect(disabledOptions.nth(i)).toHaveText(/ — session only\s*$/);
    }
    expect(posts.count).toBe(0);
  });

  test('shows exactly one model outcome and the model override takes and clears a value', async ({ page }) => {
    const posts = countInferencePosts(page);
    if (await openOrEarlyReturn(page)) {
      expect(posts.count).toBe(0);
      return;
    }

    await expect(page.getByLabel('Loading models')).toHaveCount(0, { timeout: 15_000 });

    const outcomes: Array<[string, Locator]> = [
      ['load-error', page.getByRole('alert').filter({ hasText: 'Failed to load models:' })],
      ['no-provider', page.getByRole('alert').filter({ hasText: 'No provider configured for this backend' })],
      ['none-reachable', page.getByText('No models reachable.')],
      ['select', page.locator('select#inference-model')],
    ];
    const visible: string[] = [];
    for (const [name, loc] of outcomes) {
      if (await loc.isVisible()) visible.push(name);
    }
    expect(visible, `model outcomes visible: ${visible.join(', ')}`).toHaveLength(1);
    test.info().annotations.push({ type: 'models', description: `The model area shows "${visible[0]}".` });

    const override = page.getByLabel('Model name override');
    const value = `e2e-override-${TS}`;
    await override.fill(value);
    await expect(override).toHaveValue(value);
    await override.fill('');
    await expect(override).toHaveValue('');
    expect(posts.count).toBe(0);
  });

  test('host affinity offers "Any" or reports no fleet nodes, and a host shows the strict checkbox', async ({ page }) => {
    const posts = countInferencePosts(page);
    if (await openOrEarlyReturn(page)) {
      expect(posts.count).toBe(0);
      return;
    }

    const hostSelect = page.locator('select#inference-host');
    const noNodes = page.getByText('No fleet nodes found for this backend.');
    await expect(hostSelect.or(noNodes).first()).toBeVisible({ timeout: 10_000 });

    if (await noNodes.isVisible()) {
      test.info().annotations.push({ type: 'host', description: 'No fleet nodes serve the selected backend.' });
      await expect(page.locator('#inference-host-strict')).toHaveCount(0);
      expect(posts.count).toBe(0);
      return;
    }

    test.info().annotations.push({ type: 'host', description: 'The host affinity select is shown.' });
    const first = hostSelect.locator('option').first();
    await expect(first).toHaveText('Any');
    await expect(first).toHaveAttribute('value', '');
    await expect(hostSelect).toHaveValue('');
    await expect(page.locator('#inference-host-strict')).toHaveCount(0);

    if ((await hostSelect.locator('option').count()) > 1) {
      const second = await hostSelect.locator('option').nth(1).getAttribute('value');
      await hostSelect.selectOption(second ?? '');
      await expect(page.locator('#inference-host-strict')).toBeVisible();
      await hostSelect.selectOption('');
      await expect(page.locator('#inference-host-strict')).toHaveCount(0);
    }
    expect(posts.count).toBe(0);
  });

  test('the system prompt toggle expands the panel and marks a non-empty system prompt as set', async ({ page }) => {
    const posts = countInferencePosts(page);
    if (await openOrEarlyReturn(page)) {
      expect(posts.count).toBe(0);
      return;
    }

    const toggle = page.locator('button[aria-controls="system-prompt-panel"]');
    await expect(toggle).toHaveAttribute('aria-expanded', 'false');
    await expect(page.locator('#system-prompt-panel')).toHaveCount(0);

    await toggle.click();
    await expect(toggle).toHaveAttribute('aria-expanded', 'true');
    const system = page.locator('#inference-system-prompt');
    await expect(system).toBeVisible();

    await system.fill(`e2e system ${TS}`);
    await expect(toggle).toContainText('set');
    await system.fill('');
    await expect(toggle).not.toContainText('set');

    await toggle.click();
    await expect(toggle).toHaveAttribute('aria-expanded', 'false');
    await expect(page.locator('#system-prompt-panel')).toHaveCount(0);
    expect(posts.count).toBe(0);
  });

  test('the streaming checkbox is on by default and toggles off and back on', async ({ page }) => {
    const posts = countInferencePosts(page);
    if (await openOrEarlyReturn(page)) {
      expect(posts.count).toBe(0);
      return;
    }

    const stream = page.getByLabel('Enable streaming mode');
    await expect(stream).toBeChecked();
    await stream.click();
    await expect(stream).not.toBeChecked();
    await stream.click();
    await expect(stream).toBeChecked();
    expect(posts.count).toBe(0);
  });

  test('an empty prompt is blocked by the browser and a blank prompt shows "Prompt is required."', async ({ page }) => {
    const posts = countInferencePosts(page);
    if (await openOrEarlyReturn(page)) {
      expect(posts.count).toBe(0);
      return;
    }

    const prompt = page.locator('#inference-prompt');
    const send = page.getByRole('button', { name: 'Send prompt to the selected backend' });
    await expect(prompt).toHaveValue('');

    await send.click();
    expect(await prompt.evaluate((el) => (el as HTMLTextAreaElement).validity.valueMissing)).toBe(true);
    await expect(page.locator('#prompt-error')).toHaveCount(0);
    await expect(page.getByRole('heading', { level: 2, name: 'Response' })).toHaveCount(0);

    await prompt.fill('   ');
    await send.click();
    await expect(page.locator('#prompt-error')).toHaveText('Prompt is required.');
    await expect(prompt).toHaveClass(/textarea-error/);
    await expect(page.getByRole('heading', { level: 2, name: 'Response' })).toHaveCount(0);
    await expect(page.getByText('Session History (')).toHaveCount(0);
    expect(posts.count).toBe(0);
  });
});
