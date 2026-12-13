/**
 * nodes_view.spec.ts
 *
 * Cluster > Nodes lists the cluster's members from go-qrdb's GET /peers.
 * The spec runs against the real e2e daemon: each test reads that endpoint
 * once with authFetch and checks that the view shows exactly what the daemon
 * reports (one row per replica across shards, the shard-leader badges and
 * the Total card). A 503 is the gated state (an alert with Retry) and no
 * peers is the "No nodes reported" state.
 *
 * A multi-node list cannot be produced on the single shared e2e daemon, so
 * the two-node rendering (a leader and a follower) is covered by the unit
 * test test/NodesView.test.ts. The first test opens #/nodes directly; the
 * second reaches the view through the sidebar's Nodes button.
 */

import { test, expect, type Page } from '@playwright/test';
import { serverBase, authFetch } from './fixtures/_http.ts';

test.use({ ignoreHTTPSErrors: true });

interface PeersBody {
  shards: Array<{
    shard_id: number;
    leader_id: number;
    peers: Array<{ replica_id: number; address: string; is_leader: boolean }> | null;
  }> | null;
}

/** Member is one replica folded across every shard /peers lists it in. */
interface Member {
  address: string;
  leads: boolean;
}

interface NodesRead {
  status: number;
  body: Member[] | null;
}

async function navigateTo(page: Page, hash: string): Promise<void> {
  await page.goto('/ui/', { waitUntil: 'networkidle' });
  await page.evaluate((h: string) => { window.location.hash = h; }, hash);
  await page.waitForLoadState('networkidle');
}

async function readNodes(): Promise<NodesRead> {
  const res = await authFetch(`${serverBase()}/peers`);
  if (res.ok) {
    const body = (await res.json()) as PeersBody;
    const members = new Map<string, Member>();
    for (const shard of body.shards ?? []) {
      for (const peer of shard.peers ?? []) {
        const key = `${peer.replica_id}@${peer.address}`;
        const m = members.get(key) ?? { address: peer.address, leads: false };
        m.leads = m.leads || peer.is_leader;
        members.set(key, m);
      }
    }
    return { status: res.status, body: Array.from(members.values()) };
  }
  if (res.status === 503) {
    return { status: 503, body: null };
  }
  throw new Error(`GET /peers answered ${res.status}: ${await res.text().catch(() => '')}`);
}

async function expectViewMatchesDaemon(page: Page, read: NodesRead): Promise<void> {
  await expect(page.locator('.loading.loading-spinner')).toHaveCount(0, { timeout: 10_000 });
  const table = page.getByRole('table', { name: 'Cluster nodes' });

  if (read.status === 503 || read.body === null) {
    const alert = page.getByRole('alert');
    await expect(alert).toBeVisible({ timeout: 8_000 });
    await expect(alert.getByRole('button', { name: 'Retry' })).toBeVisible();
    await expect(table).toHaveCount(0);
    test.info().annotations.push({ type: 'nodes-state', description: 'gated' });
    return;
  }

  const nodes = read.body;
  if (nodes.length === 0) {
    await expect(table.locator('tbody tr')).toHaveCount(1, { timeout: 8_000 });
    await expect(page.getByText('No nodes reported')).toBeVisible();
    test.info().annotations.push({ type: 'nodes-state', description: 'empty' });
    return;
  }

  const leaders = nodes.filter((n) => n.leads).length;
  await expect(table.locator('tbody tr')).toHaveCount(nodes.length, { timeout: 8_000 });
  await expect(table.locator('tbody td', { hasText: 'Shard leader' })).toHaveCount(leaders);
  for (const n of nodes) {
    await expect(table.locator('tbody td', { hasText: n.address }).first()).toBeVisible();
  }
  await expect(
    page
      .locator('.stat', { has: page.locator('.stat-title', { hasText: /^Total$/ }) })
      .locator('.stat-value'),
  ).toHaveText(String(nodes.length));
  await expect(table.getByRole('columnheader', { name: 'Health' })).toHaveCount(0);
  test.info().annotations.push({ type: 'nodes-state', description: `${nodes.length} node(s)` });
}

test.describe('Cluster > Nodes', () => {
  test('lists the nodes the daemon reports, with the shard leaders marked', async ({ page }) => {
    const read = await readNodes();

    await navigateTo(page, '#/nodes');

    await expect(page.getByRole('heading', { name: 'Nodes' })).toBeVisible({ timeout: 8_000 });
    await expectViewMatchesDaemon(page, read);
  });

  test('the Nodes sidebar item opens the Nodes view', async ({ page }) => {
    const read = await readNodes();
    await page.goto('/ui/', { waitUntil: 'networkidle' });
    const nodesBtn = page.locator('aside nav').getByRole('button', { name: 'Nodes', exact: true });
    await expect(nodesBtn).toBeVisible({ timeout: 8_000 });
    await expect(nodesBtn.locator('.badge', { hasText: 'soon' })).toHaveCount(0);
    await nodesBtn.click();
    await expect(page).toHaveURL(/#\/nodes/);
    await expect(page.getByRole('heading', { name: 'Nodes' })).toBeVisible({ timeout: 8_000 });
    await expectViewMatchesDaemon(page, read);
  });
});
