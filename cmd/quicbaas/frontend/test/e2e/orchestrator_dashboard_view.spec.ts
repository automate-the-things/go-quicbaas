/**
 * E2E: the Software Factory dashboard (#/orchestration) against a real daemon.
 *
 * View: src/views/orchestrator/OrchestratorDashboard.svelte, mounted for route
 * `orchestration` (src/views/MainApp.svelte:948-951). It is read-only: it has no
 * buttons and sends no write. Every value comes from orchestratorStore, which
 * MainApp polls every 30 s once the session is authenticated; the store
 * swallows fetch errors, so a refused list shows as zero, not as an error.
 *
 * Flows:
 *   (a) renders: h1 "Dashboard" (:86), the four stat titles, the three card
 *       headings and the two links.
 *   (b) stat values: each card's value and description equal what the four
 *       REST lists give with the view's rules (:25-33, :90-116).
 *   (c) job states: "No jobs" (:127-130), or one breakdown row per state with
 *       jobs, in JOB_STATE_ORDER (:57-60) then the other states sorted (:65-73).
 *   (d) fleet status: "No fleet nodes registered" (:143-146), or exactly five
 *       rows running, idle, registered, offline, error, zeros included (:62, :76-82).
 *   (e) recent events: "No events yet" or 1 to 10 entry rows (:155-160).
 *   (f) links: "All jobs" -> #/jobs (h1 "Jobs"), "Fleet" -> #/fleet (h1 "Fleet").
 *   (g) reload: after a reload the four stat values still match the lists.
 *
 * Selectors:
 *   - StatCard (src/components/core/StatCard.svelte:31-43): `div.stat` with
 *     `.stat-title`, `.stat-value`, `.stat-desc`.
 *   - Breakdown lists (src/components/core/BreakdownBars.svelte:52-71):
 *     `ul[aria-label="Jobs by state"]`, `ul[aria-label="Fleet nodes by status"]`,
 *     rows `li[data-testid="breakdown-row"]`; first span the label, last the count.
 *   - EventLog (src/components/orchestrator/EventLog.svelte:39-56): entries are
 *     `div.border-b`; the empty state is "No events yet".
 *   - Links: `a[href="#/jobs"]` "All jobs" (:125), `a[href="#/fleet"]` "Fleet" (:141).
 *
 * REST reads (the e2e-factory tenant; the system tenant is refused these):
 *   GET /api/v1/orchestrator/jobs?tenant_id=<factory tenant>      ({jobs: [...]} or [...]; `state`)
 *   GET /api/v1/fleet?tenant_id=<factory tenant>                  ({nodes: [...]}; `status`)
 *   GET /api/v1/orchestrator/sessions?tenant_id=<factory tenant>  ({sessions: [...]}; `state` on REST)
 *   GET /api/v1/orchestrator/tasks?tenant_id=<factory tenant>     ({tasks: [...]} or [...]; `status`)
 * A 503 or 501 counts as an empty list and the resource is annotated `gated`.
 *
 * No flow here sends inference, starts a job, or creates a task or session; it only reads.
 * Every test counts non-GET requests to /api/v1/orchestrator/ and /api/v1/fleet and
 * asserts there were none.
 */
import { test, expect, type Locator, type Page } from '@playwright/test';
import { serverBase, factoryAuthFetch } from './fixtures/_http.ts';
import { FACTORY_STORAGE_STATE, factoryTenantID } from './fixtures/auth.ts';

test.use({ ignoreHTTPSErrors: true, storageState: FACTORY_STORAGE_STATE });

type Item = Record<string, unknown>;
interface Lists {
  jobs: Item[];
  nodes: Item[];
  sessions: Item[];
  tasks: Item[];
}
type Resource = keyof Lists;

// A function, not a constant: the factory token file exists only after
// global-setup, and `playwright test --list` loads the spec without it.
function resourcePath(resource: Resource): string {
  const tenant = encodeURIComponent(factoryTenantID());
  const paths: Record<Resource, string> = {
    jobs: `/api/v1/orchestrator/jobs?tenant_id=${tenant}`,
    nodes: `/api/v1/fleet?tenant_id=${tenant}`,
    sessions: `/api/v1/orchestrator/sessions?tenant_id=${tenant}`,
    tasks: `/api/v1/orchestrator/tasks?tenant_id=${tenant}`,
  };
  return paths[resource];
}

const STAT_LABELS = ['Active Jobs', 'Fleet nodes', 'Active Sessions', 'Pending Tasks'] as const;
type StatLabel = (typeof STAT_LABELS)[number];

const JOB_STATE_ORDER: readonly string[] = [
  'initializing', 'decomposing', 'scheduling', 'assigning', 'executing', 'validating',
  'reviewing', 're-delegating', 'completing', 'cleanup', 'escalating', 'completed', 'failed',
];
const FLEET_NODE_STATUSES: readonly string[] = ['running', 'idle', 'registered', 'offline', 'error'];

/** Resources whose list endpoint answered 501 or 503. */
const gated = new Set<string>();

async function readOne(resource: Resource): Promise<Item[]> {
  const url = `${serverBase()}${resourcePath(resource)}`;
  const res = await factoryAuthFetch(url);
  if (res.status === 503 || res.status === 501) {
    gated.add(resource);
    return [];
  }
  const text = await res.text();
  if (res.status < 200 || res.status >= 300) {
    throw new Error(`GET ${url} -> ${res.status}: ${text}`);
  }
  const body: unknown = text ? JSON.parse(text) : [];
  if (Array.isArray(body)) return body as Item[];
  const wrapped = (body as Record<string, unknown> | null)?.[resource];
  return Array.isArray(wrapped) ? (wrapped as Item[]) : [];
}

async function readAll(): Promise<Lists> {
  const [jobs, nodes, sessions, tasks] = await Promise.all([
    readOne('jobs'), readOne('nodes'), readOne('sessions'), readOne('tasks'),
  ]);
  return { jobs, nodes, sessions, tasks };
}

function expected(lists: Lists): Record<StatLabel, { value: string; desc: string }> {
  const activeJobs = lists.jobs.filter((j) => j['state'] !== 'completed' && j['state'] !== 'failed').length;
  const running = lists.nodes.filter((n) => n['status'] === 'running').length;
  const liveSessions = lists.sessions.filter((s) => {
    const life = s['status'] ?? s['state'];
    return typeof life === 'string' && life !== '' && life !== 'closed' && life !== 'error';
  }).length;
  const pending = lists.tasks.filter((t) => t['status'] === 'pending').length;
  return {
    'Active Jobs': { value: String(activeJobs), desc: `${lists.jobs.length} total` },
    'Fleet nodes': { value: String(lists.nodes.length), desc: `${running} running` },
    'Active Sessions': { value: String(liveSessions), desc: `${lists.sessions.length} total` },
    'Pending Tasks': { value: String(pending), desc: `${lists.tasks.length} total` },
  };
}

function jobStateRows(jobs: Item[]): [string, string][] {
  const counts = new Map<string, number>();
  for (const job of jobs) {
    const state = String(job['state']);
    counts.set(state, (counts.get(state) ?? 0) + 1);
  }
  const known = JOB_STATE_ORDER.filter((s) => counts.has(s));
  const unknown = [...counts.keys()].filter((s) => !JOB_STATE_ORDER.includes(s)).sort();
  return [...known, ...unknown].map((s) => [s, String(counts.get(s) ?? 0)]);
}

function fleetStatusRows(nodes: Item[]): [string, string][] {
  return FLEET_NODE_STATUSES.map((s) => [s, String(nodes.filter((n) => n['status'] === s).length)]);
}

async function gotoDashboard(page: Page): Promise<void> {
  await page.goto('./', { waitUntil: 'networkidle' });
  await page.evaluate((h) => { window.location.hash = h; }, '#/orchestration');
  await page.waitForLoadState('networkidle');
  await expect(page.locator('.loading.loading-spinner')).toHaveCount(0, { timeout: 10_000 });
  await expect(page.locator('.stat-title', { hasText: /^Active Jobs$/ })).toBeVisible({ timeout: 10_000 });
}

function card(page: Page, label: string): Locator {
  return page.locator('div.stat', { has: page.locator('.stat-title', { hasText: new RegExp(`^${label}$`) }) });
}

async function stat(page: Page, label: string): Promise<string> {
  return (await card(page, label).locator('.stat-value').innerText()).trim();
}

async function desc(page: Page, label: string): Promise<string> {
  return (await card(page, label).locator('.stat-desc').innerText()).trim();
}

/** The dashboard card whose h3 is `title`. */
function section(page: Page, title: string): Locator {
  return page.locator('div.card', { has: page.getByRole('heading', { level: 3, name: title, exact: true }) });
}

async function rowPairs(list: Locator): Promise<[string, string][]> {
  return list.locator('li[data-testid="breakdown-row"]').evaluateAll((lis) =>
    lis.map((li) => {
      const spans = li.querySelectorAll('span');
      return [
        (spans[0]?.textContent ?? '').trim(),
        (spans[spans.length - 1]?.textContent ?? '').trim(),
      ] as [string, string];
    }));
}

/** Counts writes (any non-GET) to the orchestrator and fleet APIs from the page. */
function watchWrites(page: Page): () => number {
  let writes = 0;
  page.on('request', (req) => {
    const url = req.url();
    if (req.method() !== 'GET' && (url.includes('/api/v1/orchestrator/') || url.includes('/api/v1/fleet'))) {
      writes += 1;
    }
  });
  return () => writes;
}

async function assertStats(page: Page): Promise<void> {
  await expect(async () => {
    const want = expected(await readAll());
    for (const label of STAT_LABELS) {
      expect(await stat(page, label), `${label} value`).toBe(want[label].value);
      expect(await desc(page, label), `${label} description`).toBe(want[label].desc);
    }
  }).toPass({ timeout: 20_000 });
}

test.describe.serial('Orchestrator > Software Factory dashboard — counts, breakdowns, events and links', () => {
  test('(a) renders the header, the four stat cards, the three cards and the two links', async ({ page }) => {
    const writes = watchWrites(page);
    await readAll();
    await gotoDashboard(page);

    await expect(page.getByRole('heading', { level: 1, name: 'Dashboard', exact: true })).toBeVisible();
    for (const label of STAT_LABELS) {
      await expect(page.locator('.stat-title', { hasText: new RegExp(`^${label}$`) })).toBeVisible();
    }
    for (const title of ['Job states', 'Fleet status', 'Recent events']) {
      await expect(page.getByRole('heading', { level: 3, name: title, exact: true })).toBeVisible();
    }
    await expect(page.getByRole('link', { name: 'All jobs', exact: true })).toHaveAttribute('href', '#/jobs');
    await expect(page.getByRole('link', { name: 'Fleet', exact: true })).toHaveAttribute('href', '#/fleet');

    if (gated.size > 0) {
      test.info().annotations.push({ type: 'gated', description: [...gated].sort().join(', ') });
    }
    expect(writes()).toBe(0);
  });

  test('(b) every stat value and description equals the daemon lists', async ({ page }) => {
    const writes = watchWrites(page);
    await gotoDashboard(page);
    await assertStats(page);

    if (gated.has('jobs')) {
      expect(await stat(page, 'Active Jobs')).toBe('0');
      expect(await desc(page, 'Active Jobs')).toBe('0 total');
    }
    if (gated.has('nodes')) {
      expect(await stat(page, 'Fleet nodes')).toBe('0');
      expect(await desc(page, 'Fleet nodes')).toBe('0 running');
    }
    if (gated.has('sessions')) {
      expect(await stat(page, 'Active Sessions')).toBe('0');
      expect(await desc(page, 'Active Sessions')).toBe('0 total');
    }
    if (gated.has('tasks')) {
      expect(await stat(page, 'Pending Tasks')).toBe('0');
      expect(await desc(page, 'Pending Tasks')).toBe('0 total');
    }
    expect(writes()).toBe(0);
  });

  test('(c) the Job states card groups the jobs by state in lifecycle order', async ({ page }) => {
    const writes = watchWrites(page);
    await gotoDashboard(page);
    const jobCard = section(page, 'Job states');
    const list = page.locator('ul[aria-label="Jobs by state"]');

    let pairs: [string, string][] = [];
    await expect(async () => {
      const { jobs } = await readAll();
      pairs = jobStateRows(jobs);
      if (pairs.length === 0) {
        await expect(jobCard.getByText('No jobs', { exact: true })).toBeVisible({ timeout: 1_000 });
        await expect(list).toHaveCount(0, { timeout: 1_000 });
      } else {
        expect(await rowPairs(list)).toEqual(pairs);
      }
    }).toPass({ timeout: 20_000 });

    test.info().annotations.push(pairs.length === 0
      ? { type: 'jobs', description: 'empty' }
      : { type: 'jobs', description: pairs.map(([s, n]) => `${s}=${n}`).join(', ') });
    expect(writes()).toBe(0);
  });

  test('(d) the Fleet status card shows the five statuses with each count', async ({ page }) => {
    const writes = watchWrites(page);
    await gotoDashboard(page);
    const fleetCard = section(page, 'Fleet status');
    const list = page.locator('ul[aria-label="Fleet nodes by status"]');

    let empty = false;
    await expect(async () => {
      const { nodes } = await readAll();
      empty = nodes.length === 0;
      if (empty) {
        await expect(fleetCard.getByText('No fleet nodes registered', { exact: true })).toBeVisible({ timeout: 1_000 });
        await expect(list).toHaveCount(0, { timeout: 1_000 });
      } else {
        const got = await rowPairs(list);
        expect(got.map(([label]) => label)).toEqual([...FLEET_NODE_STATUSES]);
        expect(got).toEqual(fleetStatusRows(nodes));
      }
    }).toPass({ timeout: 20_000 });

    test.info().annotations.push({ type: 'fleet', description: empty ? 'empty' : 'five status rows' });
    expect(writes()).toBe(0);
  });

  test('(e) the Recent events card shows the empty state or at most ten entries', async ({ page }) => {
    const writes = watchWrites(page);
    await gotoDashboard(page);
    const eventsCard = section(page, 'Recent events');
    await expect(eventsCard).toBeVisible();

    const entries = eventsCard.locator('div.border-b');
    const none = eventsCard.getByText('No events yet', { exact: true });
    if (await none.isVisible()) {
      await expect(entries).toHaveCount(0);
      test.info().annotations.push({ type: 'events', description: 'No events yet' });
    } else {
      const n = await entries.count();
      expect(n).toBeGreaterThanOrEqual(1);
      expect(n).toBeLessThanOrEqual(10);
      test.info().annotations.push({ type: 'events', description: `${n} entries` });
    }
    expect(writes()).toBe(0);
  });

  test('(f) the All jobs and Fleet links open the Jobs and Fleet views', async ({ page }) => {
    const writes = watchWrites(page);
    await gotoDashboard(page);

    await page.getByRole('link', { name: 'All jobs', exact: true }).click();
    await expect(page).toHaveURL(/#\/jobs/);
    await expect(page.getByRole('heading', { level: 1, name: 'Jobs', exact: true })).toBeVisible({ timeout: 10_000 });

    await gotoDashboard(page);
    await page.getByRole('link', { name: 'Fleet', exact: true }).click();
    await expect(page).toHaveURL(/#\/fleet/);
    await expect(page.getByRole('heading', { level: 1, name: 'Fleet', exact: true })).toBeVisible({ timeout: 10_000 });
    expect(writes()).toBe(0);
  });

  test('(g) after a reload the four stat values still equal the daemon lists', async ({ page }) => {
    const writes = watchWrites(page);
    await gotoDashboard(page);
    await page.reload({ waitUntil: 'networkidle' });
    await page.evaluate((h) => { window.location.hash = h; }, '#/orchestration');
    await page.waitForLoadState('networkidle');
    await expect(page.locator('.stat-title', { hasText: /^Active Jobs$/ })).toBeVisible({ timeout: 10_000 });

    await expect(async () => {
      const want = expected(await readAll());
      for (const label of STAT_LABELS) {
        expect(await stat(page, label), `${label} value`).toBe(want[label].value);
      }
    }).toPass({ timeout: 20_000 });
    expect(writes()).toBe(0);
  });
});
