/**
 * NodesView unit tests: the view lists the members go-qrdb's GET /peers
 * reports through cluster.peers(), one row per replica across shards, counts
 * and marks every shard leader, follows the signed-in session (clears and
 * reloads on a change, drops a late answer for a replaced session), claims no
 * health, version or uptime, shows an empty state for no members, and on a
 * failed load shows an error alert whose Retry button loads again. Also checks
 * the sidebar mapping and the router for #/nodes.
 */

import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest';
import { render, screen, waitFor, fireEvent } from '@testing-library/svelte';
import { flushSync, tick } from 'svelte';

vi.mock('../src/stores/sdkClient.ts', () => ({
  getSDKClient: vi.fn(),
}));

import NodesView from '../src/views/cluster/NodesView.svelte';
import { getSDKClient } from '../src/stores/sdkClient.ts';
import { navigate } from '../src/stores/navigation.svelte.ts';
import { routerStore } from '../src/stores/router.svelte.ts';
import { setAuthenticated, setUnauthenticated } from '../src/stores/auth.svelte.ts';

const mockPeers = vi.fn();

// What go-qrdb's GET /peers returns for a three-shard node: replica 1 leads
// shards 1 and 2, replica 2 leads none.
const PEERS = {
  shards: [
    {
      shard_id: 1,
      leader_id: 1,
      peers: [
        { replica_id: 2, address: '10.0.0.2:7000', is_leader: false },
        { replica_id: 1, address: '10.0.0.1:7000', is_leader: true },
      ],
    },
    {
      shard_id: 2,
      leader_id: 1,
      peers: [
        { replica_id: 1, address: '10.0.0.1:7000', is_leader: true },
        { replica_id: 2, address: '10.0.0.2:7000', is_leader: false },
      ],
    },
  ],
};

// Several replicas can lead a shard each.
const MULTI_LEADER_PEERS = {
  shards: [1, 2, 3].map((shard) => ({
    shard_id: shard,
    leader_id: shard === 2 ? 0 : shard,
    peers: [3, 2, 1].map((id) => ({
      replica_id: id,
      address: `10.0.0.${id}:7000`,
      is_leader: shard !== 2 && id === shard,
    })),
  })),
};

const OTHER_PEERS = {
  shards: [
    { shard_id: 1, leader_id: 9, peers: [{ replica_id: 9, address: '10.0.0.9:7000', is_leader: true }] },
  ],
};

/** sessionToken builds an unsigned JWT for a session of the given user. */
function sessionToken(uid: string): string {
  const b64url = (o: unknown): string =>
    btoa(JSON.stringify(o)).replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/, '');
  const claims = {
    sub: uid,
    uid,
    tenant_id: 'system',
    roles: ['admin'],
    sid: `sid_${uid}`,
    exp: Math.floor(Date.now() / 1000) + 3600,
  };
  return `${b64url({ alg: 'none' })}.${b64url(claims)}.sig`;
}

function deferred<T>(): { promise: Promise<T>; resolve: (v: T) => void } {
  let resolve!: (v: T) => void;
  const promise = new Promise<T>((r) => { resolve = r; });
  return { promise, resolve };
}

/** statCard returns the StatCard with the given label. */
function statCard(container: HTMLElement, label: string): Element | undefined {
  return Array.from(container.querySelectorAll('.stat'))
    .find((s) => s.querySelector('.stat-title')?.textContent === label);
}

/** stat returns the value shown on the StatCard with the given label. */
function stat(container: HTMLElement, label: string): string | null | undefined {
  return statCard(container, label)?.querySelector('.stat-title + div')?.textContent;
}

afterEach(() => {
  setUnauthenticated();
});

beforeEach(() => {
  vi.clearAllMocks();
  setAuthenticated({ access_token: sessionToken('usr_A') });
  // Reset, not only clear: a once-answer a test did not consume must not
  // leak into the next test.
  mockPeers.mockReset();
  mockPeers.mockResolvedValue(PEERS);
  vi.mocked(getSDKClient).mockResolvedValue({
    cluster: { peers: mockPeers },
  } as never);
});

describe('NodesView', () => {
  it('renders the page heading with icon', async () => {
    const { container } = render(NodesView);
    await waitFor(() => {
      const h1 = container.querySelector('h1');
      expect(h1).not.toBeNull();
      expect(h1!.textContent).toContain('Nodes');
      expect(container.querySelector('header.page-header svg')).not.toBeNull();
    });
  });

  it('renders one row per replica with the Leader badge on the leader', async () => {
    const { container } = render(NodesView);
    await waitFor(() => {
      expect(container.querySelectorAll('tbody tr')).toHaveLength(2);
    });
    const rows = container.querySelectorAll('tbody tr');
    expect(rows[0].textContent).toContain('10.0.0.1:7000');
    expect(rows[0].textContent).toContain('1, 2');
    expect(rows[0].textContent).toContain('Shard leader');
    expect(rows[1].textContent).toContain('10.0.0.2:7000');
    expect(rows[1].textContent).toContain('Follower');
    expect(rows[1].textContent).not.toContain('Leader');
    expect(mockPeers).toHaveBeenCalledTimes(1);
  });

  it('claims no health, version or uptime', async () => {
    const { container } = render(NodesView);
    await waitFor(() => {
      expect(container.querySelectorAll('tbody tr')).toHaveLength(2);
    });
    expect(container.textContent).not.toContain('healthy');
    expect(container.textContent).not.toContain('Healthy');
    expect(screen.queryByRole('columnheader', { name: /^Health/ })).toBeNull();
    expect(screen.queryByRole('columnheader', { name: /^Version/ })).toBeNull();
    expect(screen.queryByRole('columnheader', { name: /^Uptime/ })).toBeNull();
    expect(stat(container, 'Total')).toBe('2');
    expect(stat(container, 'Shard leaders')).toBe('1');
  });

  it('counts and lists every shard leader', async () => {
    mockPeers.mockResolvedValue(MULTI_LEADER_PEERS);
    const { container } = render(NodesView);
    await waitFor(() => {
      expect(container.querySelectorAll('tbody tr')).toHaveLength(3);
    });
    expect(stat(container, 'Shard leaders')).toBe('2');
    expect(statCard(container, 'Shard leaders')?.querySelector('.stat-desc')?.textContent).toBe('Replicas 1, 3');
    const leaderRows = Array.from(container.querySelectorAll('tbody tr'))
      .filter((r) => r.textContent!.includes('Shard leader'));
    expect(leaderRows).toHaveLength(2);
  });

  it('clears the previous session\'s nodes and reloads when the session changes', async () => {
    const { container } = render(NodesView);
    await waitFor(() => {
      expect(container.querySelectorAll('tbody tr')).toHaveLength(2);
    });
    expect(container.textContent).toContain('10.0.0.1:7000');
    mockPeers.mockRejectedValueOnce(new Error('forbidden'));
    setAuthenticated({ access_token: sessionToken('usr_B') });
    flushSync();
    await waitFor(() => expect(mockPeers).toHaveBeenCalledTimes(2));
    await waitFor(() => {
      expect(screen.getByRole('alert').textContent).toContain('forbidden');
    });
    expect(container.textContent).not.toContain('10.0.0.1:7000');
    expect(container.querySelectorAll('tbody tr')).toHaveLength(0);
  });

  it('drops a response that arrives after its session was replaced', async () => {
    const first = deferred<typeof PEERS>();
    mockPeers.mockReturnValueOnce(first.promise).mockResolvedValueOnce(OTHER_PEERS);
    const { container } = render(NodesView);
    await waitFor(() => expect(mockPeers).toHaveBeenCalledTimes(1));
    setAuthenticated({ access_token: sessionToken('usr_B') });
    flushSync();
    await waitFor(() => {
      const rows = container.querySelectorAll('tbody tr');
      expect(rows).toHaveLength(1);
      expect(rows[0].textContent).toContain('10.0.0.9:7000');
    });
    first.resolve(PEERS);
    await first.promise;
    await tick();
    expect(container.querySelectorAll('tbody tr')).toHaveLength(1);
    expect(container.textContent).not.toContain('10.0.0.1:7000');
  });

  it('shows the empty state when no nodes are reported', async () => {
    mockPeers.mockResolvedValue({ shards: [] });
    render(NodesView);
    await waitFor(() => {
      expect(screen.getByText('No nodes reported')).toBeInTheDocument();
    });
  });

  it('shows an error alert whose Retry loads again', async () => {
    mockPeers.mockRejectedValueOnce(new Error('cluster unavailable'));
    render(NodesView);
    await waitFor(() => {
      expect(screen.getByRole('alert').textContent).toContain('cluster unavailable');
    });
    await fireEvent.click(screen.getByRole('button', { name: 'Retry' }));
    await waitFor(() => expect(mockPeers).toHaveBeenCalledTimes(2));
  });

  it('shows that cluster nodes are not available when the client has none', async () => {
    vi.mocked(getSDKClient).mockResolvedValue({ cluster: null } as never);
    render(NodesView);
    await waitFor(() =>
      expect(screen.getByRole('alert').textContent).toContain(
        'Cluster nodes are not available over this connection',
      ),
    );
    expect(mockPeers).not.toHaveBeenCalled();
  });
});

describe('Nodes routing', () => {
  it('navigate("nodes") routes to #/nodes', () => {
    window.location.hash = '#/dashboard';
    navigate('nodes');
    expect(window.location.hash).toBe('#/nodes');
  });

  it('the router maps #/nodes to the nodes route', async () => {
    window.location.hash = '#/dashboard';
    await waitFor(() => expect(routerStore.name).toBe('dashboard'));
    window.location.hash = '#/nodes';
    await waitFor(() => expect(routerStore.name).toBe('nodes'));
  });
});
