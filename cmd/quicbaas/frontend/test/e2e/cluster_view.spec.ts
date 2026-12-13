/**
 * Cluster view (#/cluster) — reads go-qrdb's node status against a real daemon
 * and checks that the dashboard shows what the server reports. Read-only.
 *
 * Flows (serial):
 *   (a) renders: h1 "Cluster", the spinner is gone, no load error.
 *   (b) mode: the mode badge and the "Mode" stat equal the mode derived from
 *       the status body (at most one distinct member address → standalone,
 *       else raft), with its sentence.
 *   (c) identity: "Node ID" and "Shards" stats match the body; the health
 *       icon's aria-label matches every shard reporting `healthy`.
 *   (d) detail: raft → "Raft shards" table has one row per shard; standalone →
 *       "standalone mode" and "Node count: <n>", n = distinct member addresses.
 *   (e) reload: after a page reload the same mode and Node ID render.
 *
 * Selectors (src/views/cluster/ClusterDashboard.svelte):
 *   - h1 "Cluster" (PageHeader)
 *   - load error .alert.alert-error role=alert with "Retry"; spinner
 *   - span.badge "standalone" + "Single-node mode — no Raft peers configured.",
 *     or "raft" + "Multi-node Raft consensus active."
 *   - svg[aria-label="Cluster healthy"] / svg[aria-label="Cluster not fully healthy"]
 *   - StatCards div.stat (.stat-title/.stat-value): "Mode", "Node ID" ('—' when empty), "Shards"
 *   - table[aria-label="Raft shards"]
 *   - "standalone mode" and "Node count: <n>"
 *
 * REST endpoint: go-qrdb's GET /status (RestClusterClient.status) — the probe
 * and the expected values.
 *
 * Gated state: a 503 from the probe makes the spec assert the role=alert
 * error with its "Retry" button and annotate 'gated'; later tests return
 * early after the same assertion. Any other non-2xx fails the spec.
 *
 * No flow here sends an inference request or starts a job.
 */

import { test, expect, type Locator, type Page } from '@playwright/test';
import { serverBase, authFetch } from './fixtures/_http.ts';

test.use({ ignoreHTTPSErrors: true });

// ---------------------------------------------------------------------------
// Helpers
// ---------------------------------------------------------------------------

async function gotoCluster(page: Page): Promise<void> {
  await page.goto('./', { waitUntil: 'networkidle' });
  await page.evaluate((h) => { window.location.hash = h; }, '#/cluster');
  await page.waitForLoadState('networkidle');
  await expect(page.locator('.loading.loading-spinner')).toHaveCount(0, { timeout: 10_000 });
}

interface ClusterStatus {
  node_id: string;
  raft_address?: string;
  shard_count: number;
  shards?: Array<{ shard_id: number; leader_id: number; nodes?: Record<string, string>; health: string }> | null;
}

const STATUS_URL = `${serverBase()}/status`;

// null = not probed yet; true = the status endpoint answered 503.
let gated: boolean | null = null;
let status: ClusterStatus | null = null;

async function probeStatus(): Promise<boolean> {
  if (gated !== null) return gated;
  const resp = await authFetch(STATUS_URL);
  if (resp.status === 503) {
    gated = true;
  } else if (resp.ok) {
    gated = false;
    status = (await resp.json()) as ClusterStatus;
  } else {
    const body = await resp.text().catch(() => '');
    throw new Error(`GET /status answered ${resp.status}: ${body}`);
  }
  return gated;
}

async function assertGatedState(page: Page): Promise<void> {
  const alert = page.locator('.alert.alert-error[role="alert"]');
  await expect(alert).toBeVisible();
  await expect(alert.getByRole('button', { name: 'Retry' })).toBeVisible();
}

/** Navigates and returns true (after asserting the gated state) when gated. */
async function openOrEarlyReturn(page: Page): Promise<boolean> {
  const isGated = await probeStatus();
  await gotoCluster(page);
  if (isGated) {
    await assertGatedState(page);
    return true;
  }
  return false;
}

/** nodeCount is the number of distinct member addresses across shards. */
function nodeCount(s: ClusterStatus): number {
  const addrs = new Set<string>();
  for (const shard of s.shards ?? []) {
    for (const addr of Object.values(shard.nodes ?? {})) addrs.add(addr);
  }
  return addrs.size;
}

function expectedMode(s: ClusterStatus): 'standalone' | 'raft' {
  return nodeCount(s) > 1 ? 'raft' : 'standalone';
}

function expectedNodeId(s: ClusterStatus): string {
  return s.node_id === '' ? '—' : s.node_id;
}

function statValue(page: Page, title: string): Locator {
  return page
    .locator('div.stat')
    .filter({ has: page.locator('.stat-title', { hasText: new RegExp(`^\\s*${title}\\s*$`) }) })
    .locator('.stat-value');
}

function modeBadge(page: Page): Locator {
  return page.locator('span.badge', { hasText: /^\s*(standalone|raft)\s*$/ });
}

// ---------------------------------------------------------------------------
// Tests
// ---------------------------------------------------------------------------

test.describe.serial('Cluster — the dashboard shows the server cluster status', () => {
  test('renders the Cluster heading without a load error', async ({ page }) => {
    const isGated = await probeStatus();
    await gotoCluster(page);
    await expect(page.getByRole('heading', { level: 1, name: 'Cluster' })).toBeVisible();

    if (isGated) {
      await assertGatedState(page);
      test.info().annotations.push({
        type: 'gated',
        description: 'GET /status answered 503: the view shows its error alert with "Retry".',
      });
      return;
    }

    await expect(page.locator('.loading.loading-spinner')).toHaveCount(0);
    await expect(page.locator('.alert.alert-error')).toHaveCount(0);
  });

  test('the mode badge and Mode stat match the mode the server reports', async ({ page }) => {
    if (await openOrEarlyReturn(page)) return;
    const s = status as ClusterStatus;
    const mode = expectedMode(s);

    await expect(modeBadge(page)).toHaveText(mode);
    await expect(statValue(page, 'Mode')).toHaveText(mode);
    if (mode === 'standalone') {
      await expect(page.getByText('Single-node mode — no Raft peers configured.')).toBeVisible();
    } else {
      await expect(page.getByText('Multi-node Raft consensus active.')).toBeVisible();
    }
  });

  test('the Node ID, Shards and health indicator match the server status', async ({ page }) => {
    if (await openOrEarlyReturn(page)) return;
    const s = status as ClusterStatus;

    await expect(statValue(page, 'Node ID')).toHaveText(expectedNodeId(s));
    await expect(statValue(page, 'Shards')).toHaveText(String(s.shard_count));
    const healthy = (s.shards ?? []).every((shard) => shard.health === 'healthy');
    const healthLabel = healthy ? 'Cluster healthy' : 'Cluster not fully healthy';
    await expect(page.locator(`[aria-label="${healthLabel}"]`)).toBeVisible();
  });

  test('the detail card lists the Raft shards or the standalone node count', async ({ page }) => {
    if (await openOrEarlyReturn(page)) return;
    const s = status as ClusterStatus;
    const mode = expectedMode(s);
    test.info().annotations.push({ type: 'mode', description: `The server reports ${mode} mode.` });

    if (mode === 'raft') {
      const table = page.getByRole('table', { name: 'Raft shards' });
      await expect(table).toBeVisible();
      await expect(table.locator('tbody tr')).toHaveCount(s.shards?.length ?? 0);
    } else {
      await expect(page.getByText('standalone mode').first()).toBeVisible();
      await expect(page.getByText(`Node count: ${nodeCount(s)}`)).toBeVisible();
    }
  });

  test('a reload renders the same mode and Node ID', async ({ page }) => {
    if (await openOrEarlyReturn(page)) return;
    const s = status as ClusterStatus;

    await page.reload({ waitUntil: 'networkidle' });
    await page.evaluate((h) => { window.location.hash = h; }, '#/cluster');
    await page.waitForLoadState('networkidle');
    await expect(page.locator('.loading.loading-spinner')).toHaveCount(0, { timeout: 10_000 });

    await expect(page.getByRole('heading', { level: 1, name: 'Cluster' })).toBeVisible();
    await expect(modeBadge(page)).toHaveText(expectedMode(s));
    await expect(statValue(page, 'Node ID')).toHaveText(expectedNodeId(s));
  });
});
