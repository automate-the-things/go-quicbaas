<!--
  Copyright (c) 2025 Jeremy Hahn
  Copyright (c) 2025 Automate The Things, LLC

  This file is part of go-quicbaas.

  go-quicbaas is dual-licensed:

  1. GNU Affero General Public License v3.0 (AGPL-3.0)
     See LICENSE file or visit https://www.gnu.org/licenses/agpl-3.0.html

  2. Commercial License
     Contact licensing@automatethethings.com for commercial licensing options.
-->

<!--
  ClusterDashboard shows the consensus mode, node identity and shard health
  from go-qrdb's GET /status on this node. When every shard has this node as
  its only member it surfaces the standalone badge so operators know the node
  is running in single-node mode rather than in a degraded cluster.
-->
<script lang="ts">
  import PageHeader from '../../components/core/PageHeader.svelte';
  import DataTable from '../../components/core/DataTable.svelte';
  import type { Column } from '../../lib/dataTable.ts';
  import StatCard from '../../components/core/StatCard.svelte';
  import { getSDKClient } from '../../stores/sdkClient.ts';
  import { Server, Network, HardDrive, CheckCircle, AlertTriangle } from 'lucide-svelte';
  import type { ClusterShard, ClusterStatusResponse } from '@quicbaas/sdk';

  const SHARD_COLUMNS: Column<ClusterShard>[] = [
    { key: 'shard_id', label: 'Shard', sortable: true },
    { key: 'leader_id', label: 'Leader', sortable: true },
    { key: 'nodes', label: 'Members', sortable: false },
    { key: 'health', label: 'Health', sortable: true },
  ];

  // ---------------------------------------------------------------------------
  // State
  // ---------------------------------------------------------------------------

  let status: ClusterStatusResponse | null = $state(null);
  let loading = $state(false);
  let error: string | null = $state(null);

  // ---------------------------------------------------------------------------
  // Data loading
  // ---------------------------------------------------------------------------

  async function loadStatus(): Promise<void> {
    loading = true;
    error = null;
    try {
      // Use the authenticated SDK cluster client so the bearer token is
      // attached (a raw fetch omitted it and 401'd under default-deny authz).
      const client = await getSDKClient();
      status = await client.cluster.status();
    } catch (e) {
      error = e instanceof Error ? e.message : 'Failed to load cluster status';
    } finally {
      loading = false;
    }
  }

  $effect(() => { void loadStatus(); });

  // ---------------------------------------------------------------------------
  // Derived display helpers
  // ---------------------------------------------------------------------------

  /** memberCount is the number of members a shard reports. */
  function memberCount(shard: ClusterShard): number {
    return Object.keys(shard.nodes ?? {}).length;
  }

  /** nodeCount is the number of distinct member addresses across shards. */
  function nodeCount(s: ClusterStatusResponse): number {
    const addrs = new Set<string>();
    for (const shard of s.shards ?? []) {
      for (const addr of Object.values(shard.nodes ?? {})) addrs.add(addr);
    }
    return addrs.size;
  }

  function clusterMode(s: ClusterStatusResponse): string {
    return nodeCount(s) > 1 ? 'raft' : 'standalone';
  }

  function healthy(s: ClusterStatusResponse): boolean {
    return (s.shards ?? []).every((shard) => shard.health === 'healthy');
  }
</script>

<div class="p-6 space-y-6">
  <PageHeader title="Cluster" subtitle="Consensus mode, node identity, and shard topology" icon={Server} />

  {#if error}
    <div class="alert alert-error text-sm flex items-center justify-between" role="alert">
      <span>{error}</span>
      <button class="btn btn-xs btn-ghost" onclick={() => { void loadStatus(); }}>Retry</button>
    </div>
  {/if}

  {#if loading}
    <div class="flex justify-center py-8">
      <span class="loading loading-spinner loading-md"></span>
    </div>
  {:else if status}
    <!-- Mode badge -->
    <div class="flex items-center gap-3 mb-2">
      {#if clusterMode(status) === 'standalone'}
        <span class="badge badge-info badge-sm">standalone</span>
        <span class="text-sm text-base-content/60">Single-node mode — no Raft peers configured.</span>
      {:else}
        <span class="badge badge-success badge-sm">raft</span>
        <span class="text-sm text-base-content/60">Multi-node Raft consensus active.</span>
      {/if}
      {#if healthy(status)}
        <CheckCircle class="h-4 w-4 text-success" aria-label="Cluster healthy" />
      {:else}
        <AlertTriangle class="h-4 w-4 text-warning" aria-label="Cluster not fully healthy" />
      {/if}
    </div>

    <!-- Stat cards -->
    <div class="grid grid-cols-1 sm:grid-cols-3 gap-4">
      <StatCard
        label="Mode"
        value={clusterMode(status)}
        icon={Server}
      />
      <StatCard
        label="Node ID"
        value={status.node_id === '' ? '—' : status.node_id}
        icon={Network}
        variant="primary"
      />
      <StatCard
        label="Shards"
        value={String(status.shard_count)}
        icon={HardDrive}
      />
    </div>

    <!-- Detail table -->
    {#if clusterMode(status) === 'raft'}
      <DataTable
        columns={SHARD_COLUMNS}
        rows={(status.shards ?? [])}
        rowKey={(shard: ClusterShard) => shard.shard_id}
        ariaLabel="Raft shards"
        emptyTitle="No shards reported."
      >
        {#snippet row(shard: ClusterShard)}
          <tr class="hover">
            <td class="font-mono text-xs">{shard.shard_id}</td>
            <td class="font-mono text-xs">{shard.leader_id === 0 ? '—' : shard.leader_id}</td>
            <td class="font-mono text-xs">{memberCount(shard)}</td>
            <td>
              <span class="badge badge-xs" class:badge-success={shard.health === 'healthy'} class:badge-warning={shard.health !== 'healthy'}>
                {shard.health}
              </span>
            </td>
          </tr>
        {/snippet}
      </DataTable>
    {:else}
      <div class="card bg-base-200 shadow-sm">
        <div class="card-body py-4 gap-2">
          <p class="text-sm text-base-content/60">
            This node is running in <strong>standalone mode</strong>. Raft clustering is supported
            but no peer nodes have been joined. To form a multi-node cluster, add members through
            go-qrdb's <code class="font-mono text-xs">POST /membership/add</code> or configure
            peer addresses in the daemon configuration file.
          </p>
          <p class="text-sm text-base-content/40">
            Node count: {nodeCount(status)} &nbsp;&bull;&nbsp;
            Shards: {status.shard_count}
          </p>
        </div>
      </div>
    {/if}
  {:else if !loading && !error}
    <div class="text-center py-10 text-base-content/30 text-sm">No cluster status available.</div>
  {/if}
</div>
