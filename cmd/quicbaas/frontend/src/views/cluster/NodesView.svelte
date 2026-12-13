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
  NodesView lists the members of the Raft cluster from go-qrdb's GET /peers:
  one row per replica with its Raft address, the shards it belongs to and the
  shards it leads (several replicas can lead, one per shard). go-qrdb reports
  no liveness, version or uptime per peer, so none is shown. Read-only: no
  member is added or removed from here.
-->
<script lang="ts">
  import PageHeader from '../../components/core/PageHeader.svelte';
  import DataTable from '../../components/core/DataTable.svelte';
  import type { Column } from '../../lib/dataTable.ts';
  import StatCard from '../../components/core/StatCard.svelte';
  import { getSDKClient } from '../../stores/sdkClient.ts';
  import { authStore } from '../../stores/auth.svelte.ts';
  import { Network, Server, Crown } from 'lucide-svelte';
  import type { ClusterPeersResponse } from '@quicbaas/sdk';
  import type { Component } from 'svelte';

  /** ClusterMember is one replica as /peers reports it across every shard. */
  interface ClusterMember {
    replica_id: number;
    address: string;
    shards: number[];
    leads: number[];
  }

  const NODE_COLUMNS: Column<ClusterMember>[] = [
    { key: 'replica_id', label: 'Replica ID', sortable: true },
    { key: 'address', label: 'Raft address', sortable: true },
    { key: 'shards', label: 'Shards', sortable: false },
    { key: 'leads', label: 'Role', sortable: false },
  ];

  const UNAVAILABLE = 'Cluster nodes are not available over this connection';

  // PageHeader takes a Svelte 5 Component; lucide-svelte's icon classes do not
  // match that signature in the type checker, though they render the same.
  const HEADER_ICON = Network as unknown as Component<{ class?: string }>;

  let result = $state<ClusterPeersResponse | null>(null);
  let loading = $state(false);
  let error = $state<string | null>(null);

  async function load(forSession: string): Promise<void> {
    loading = true;
    error = null;
    try {
      const client = await getSDKClient();
      if (forSession !== authStore.sessionKey) return;
      if (!client.cluster) { result = null; error = UNAVAILABLE; return; }
      const resp = await client.cluster.peers();
      // An answer for a session that has since been replaced belongs to the
      // principal who asked for it, not to whoever is signed in now.
      if (forSession !== authStore.sessionKey) return;
      result = resp;
    } catch (e) {
      if (forSession !== authStore.sessionKey) return;
      error = e instanceof Error ? e.message : 'Failed to load cluster nodes';
    } finally {
      if (forSession === authStore.sessionKey) loading = false;
    }
  }

  $effect(() => {
    // Read synchronously so the effect re-runs when the session changes, and
    // clear first so a new principal never sees the previous one's nodes.
    const forSession = authStore.sessionKey;
    result = null;
    error = null;
    void load(forSession);
  });

  /** members folds the per-shard peer lists into one entry per replica. */
  function members(resp: ClusterPeersResponse | null): ClusterMember[] {
    const byKey = new Map<string, ClusterMember>();
    for (const shard of resp?.shards ?? []) {
      for (const peer of shard.peers ?? []) {
        const key = `${peer.replica_id}@${peer.address}`;
        let m = byKey.get(key);
        if (!m) {
          m = { replica_id: peer.replica_id, address: peer.address, shards: [], leads: [] };
          byKey.set(key, m);
        }
        m.shards.push(shard.shard_id);
        if (peer.is_leader) m.leads.push(shard.shard_id);
      }
    }
    const list = Array.from(byKey.values());
    for (const m of list) {
      m.shards.sort((a, b) => a - b);
      m.leads.sort((a, b) => a - b);
    }
    return list.sort((a, b) => a.replica_id - b.replica_id || a.address.localeCompare(b.address));
  }

  const nodes = $derived(members(result));
  const leaderIDs = $derived(nodes.filter((n) => n.leads.length > 0).map((n) => n.replica_id));
</script>

<div class="p-6 space-y-6">
  <PageHeader title="Nodes" subtitle="Raft cluster membership and which replicas lead a shard, as go-qrdb reports its peers." icon={HEADER_ICON} />

  {#if error}
    <div class="alert alert-error text-sm flex items-center justify-between" role="alert">
      <span>{error}</span>
      <button class="btn btn-xs btn-ghost" onclick={() => { void load(authStore.sessionKey); }}>Retry</button>
    </div>
  {/if}

  {#if loading}
    <div class="flex justify-center py-8">
      <span class="loading loading-spinner loading-md"></span>
    </div>
  {:else if result}
    <div class="grid grid-cols-1 sm:grid-cols-2 gap-4">
      <StatCard label="Total" value={String(nodes.length)} icon={Server} />
      <StatCard label="Shard leaders" value={String(leaderIDs.length)} description={leaderIDs.length > 0 ? `Replicas ${leaderIDs.join(', ')}` : 'No shard leader reported'} icon={Crown} />
    </div>

    <DataTable
      columns={NODE_COLUMNS}
      rows={nodes}
      rowKey={(node: ClusterMember) => `${node.replica_id}@${node.address}`}
      ariaLabel="Cluster nodes"
      emptyTitle="No nodes reported"
    >
      {#snippet row(node: ClusterMember)}
        <tr class="hover">
          <td class="font-mono text-xs">{node.replica_id}</td>
          <td class="font-mono text-xs">{node.address}</td>
          <td class="font-mono text-xs">{node.shards.join(', ')}</td>
          <td>
            {#if node.leads.length > 0}
              <span class="badge badge-primary badge-xs" title={`Leads shard ${node.leads.join(', ')}`}>Shard leader</span>
            {:else}
              <span class="text-xs text-base-content/60">Follower</span>
            {/if}
          </td>
        </tr>
      {/snippet}
    </DataTable>
  {/if}
</div>
