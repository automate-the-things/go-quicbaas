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
  MessagingView lists notification channels, supports creating new channels,
  publishing messages per channel, and shows recently published messages
  via per-session in-memory log (no SSE wiring needed for the smoke target).
-->
<script lang="ts">
  import PageHeader from '../../components/core/PageHeader.svelte';
  import DataTable from '../../components/core/DataTable.svelte';
  import type { Column } from '../../lib/dataTable.ts';
  import { getSDKClient } from '../../stores/sdkClient.ts';
  import { showToast } from '../../stores/toast.svelte.ts';
  import type {
    MessagingChannel,
    MessagingStats,
    MessagingChannelStats,
    MessagingDedupStats,
    MessagingSubscription,
    SubscribeRequest,
  } from '@quicbaas/sdk';
  import { Megaphone, Plus, Send, RefreshCw, Trash2, X, Eye } from 'lucide-svelte';
  import EmptyState from '../../components/core/EmptyState.svelte';
  import { formatDateTime, formatTimeOnly } from '../../lib/time.ts';

  // ---------------------------------------------------------------------------
  // Channel list state
  // ---------------------------------------------------------------------------

  let channels = $state<MessagingChannel[]>([]);

  const CHANNEL_COLUMNS: Column<MessagingChannel>[] = [
    { key: 'name', label: 'Name', sortable: true, searchable: true },
    { key: 'subscribers', label: 'Subscribers', sortable: true },
    { key: 'buffer_size', label: 'Buffer', sortable: true },
    { key: 'persistent', label: 'Persistent', sortable: true },
    { key: 'created_at', label: 'Created', sortable: true },
    { key: 'actions', label: 'Actions', headerClass: 'text-right', srLabel: true },
  ];
  let loading = $state(false);
  let loadError = $state('');

  // Service-wide stats; a failure here never hides the channel list.
  let stats = $state<MessagingStats | null>(null);
  let statsUnavailable = $state(false);

  async function fetchChannels(): Promise<void> {
    loading = true;
    loadError = '';
    try {
      const client = await getSDKClient();
      const [channelsResult, statsResult] = await Promise.allSettled([
        client.messaging.listChannels({ limit: 100 }),
        client.messaging.getStats(),
      ]);
      if (statsResult.status === 'fulfilled') {
        stats = statsResult.value;
        statsUnavailable = false;
      } else {
        stats = null;
        statsUnavailable = true;
      }
      if (channelsResult.status === 'rejected') throw channelsResult.reason;
      const raw = channelsResult.value.channels ?? [];
      const seen = new Set<string>();
      channels = raw.filter((ch) => {
        if (seen.has(ch.name)) return false;
        seen.add(ch.name);
        return true;
      });
    } catch (err: unknown) {
      const msg = err instanceof Error ? err.message : String(err);
      loadError = `Failed to load channels: ${msg}`;
    } finally {
      loading = false;
    }
  }

  $effect(() => { void fetchChannels(); });

  // ---------------------------------------------------------------------------
  // Create channel dialog
  // ---------------------------------------------------------------------------

  let showCreateDialog = $state(false);
  let createName = $state('');
  let createBufferSize = $state(256);
  let createPersistent = $state(false);
  let createError = $state('');
  let creating = $state(false);

  function openCreateDialog(): void {
    showCreateDialog = true;
    createName = '';
    createBufferSize = 256;
    createPersistent = false;
    createError = '';
  }

  function closeCreateDialog(): void {
    showCreateDialog = false;
  }

  async function handleCreate(): Promise<void> {
    if (!createName.trim()) {
      createError = 'Channel name is required.';
      return;
    }
    creating = true;
    createError = '';
    try {
      const client = await getSDKClient();
      await client.messaging.createChannel({
        name: createName.trim(),
        buffer_size: createBufferSize,
        persistent: createPersistent,
      });
      showToast({ type: 'success', message: `Channel "${createName}" created.` });
      closeCreateDialog();
      await fetchChannels();
    } catch (err: unknown) {
      const msg = err instanceof Error ? err.message : String(err);
      createError = `Failed to create channel: ${msg}`;
    } finally {
      creating = false;
    }
  }

  // ---------------------------------------------------------------------------
  // Delete channel (confirm modal)
  // ---------------------------------------------------------------------------

  let channelToDelete = $state<MessagingChannel | null>(null);
  let deletingChannel = $state(false);

  async function confirmDeleteChannel(): Promise<void> {
    if (!channelToDelete) return;
    deletingChannel = true;
    try {
      const client = await getSDKClient();
      await client.messaging.deleteChannel(channelToDelete.name);
      showToast({ type: 'success', message: `Channel "${channelToDelete.name}" deleted.` });
      channelToDelete = null;
      await fetchChannels();
    } catch (err: unknown) {
      const msg = err instanceof Error ? err.message : String(err);
      showToast({ type: 'error', message: `Delete failed: ${msg}` });
    } finally {
      deletingChannel = false;
    }
  }

  // ---------------------------------------------------------------------------
  // Channel stats modal (channel stats + dedup stats)
  // ---------------------------------------------------------------------------

  let statsChannel = $state<string | null>(null);
  let channelStats = $state<MessagingChannelStats | null>(null);
  let channelStatsError = $state('');
  let dedupStats = $state<MessagingDedupStats | null>(null);
  let dedupDisabled = $state(false);
  let dedupError = $state('');
  let loadingChannelStats = $state(false);

  function errorStatus(err: unknown): number | undefined {
    return (err as { status?: number } | null)?.status;
  }

  function errorMessage(err: unknown): string {
    return err instanceof Error ? err.message : String(err);
  }

  async function openChannelStats(name: string): Promise<void> {
    statsChannel = name;
    channelStats = null;
    channelStatsError = '';
    dedupStats = null;
    dedupDisabled = false;
    dedupError = '';
    loadingChannelStats = true;
    try {
      const client = await getSDKClient();
      const [chResult, dedupResult] = await Promise.allSettled([
        client.messaging.getChannelStats(name),
        client.messaging.getDedupStats(name),
      ]);
      if (statsChannel !== name) return;
      if (chResult.status === 'fulfilled') {
        channelStats = chResult.value;
      } else {
        channelStatsError = `Failed to load channel stats: ${errorMessage(chResult.reason)}`;
      }
      if (dedupResult.status === 'fulfilled') {
        dedupStats = dedupResult.value;
      } else {
        const status = errorStatus(dedupResult.reason);
        if (status === 400 || status === 501) {
          dedupDisabled = true;
        } else {
          dedupError = `Failed to load dedup stats: ${errorMessage(dedupResult.reason)}`;
        }
      }
    } catch (err: unknown) {
      channelStatsError = `Failed to load channel stats: ${errorMessage(err)}`;
    } finally {
      loadingChannelStats = false;
    }
  }

  function closeChannelStats(): void {
    statsChannel = null;
  }

  function formatUnixSeconds(sec: number): string {
    return sec ? formatDateTime(new Date(sec * 1000).toISOString()) : '—';
  }

  // ---------------------------------------------------------------------------
  // Subscribe form and in-session subscriptions
  // ---------------------------------------------------------------------------

  let subscribeChannel = $state('');
  let subscribeKeyPrefix = $state('');
  let subscribePut = $state(false);
  let subscribeDelete = $state(false);
  let subscribeDelta = $state(false);
  let subscribing = $state(false);
  let subscribeError = $state('');
  // Subscriptions created in this UI session only (not persisted).
  let subscriptions = $state<MessagingSubscription[]>([]);

  async function handleSubscribe(): Promise<void> {
    if (!subscribeChannel || subscribing) return;
    subscribing = true;
    subscribeError = '';
    const req: SubscribeRequest = { channel: subscribeChannel };
    const prefix = subscribeKeyPrefix.trim();
    if (prefix) req.key_prefix = prefix;
    const eventTypes: ('PUT' | 'DELETE')[] = [];
    if (subscribePut) eventTypes.push('PUT');
    if (subscribeDelete) eventTypes.push('DELETE');
    if (eventTypes.length > 0) req.event_types = eventTypes;
    if (subscribeDelta) req.delta_mode = true;
    try {
      const client = await getSDKClient();
      const resp = await client.messaging.subscribe(req);
      subscriptions = [resp.subscription, ...subscriptions];
      showToast({ type: 'success', message: `Subscribed to "${req.channel}".` });
    } catch (err: unknown) {
      subscribeError = `Subscribe failed: ${errorMessage(err)}`;
    } finally {
      subscribing = false;
    }
  }

  let subscriptionToRemove = $state<MessagingSubscription | null>(null);
  let unsubscribing = $state(false);

  async function confirmUnsubscribe(): Promise<void> {
    if (!subscriptionToRemove) return;
    const id = subscriptionToRemove.id;
    unsubscribing = true;
    try {
      const client = await getSDKClient();
      await client.messaging.unsubscribe(id);
      subscriptions = subscriptions.filter((s) => s.id !== id);
      showToast({ type: 'success', message: `Subscription ${id} removed.` });
      subscriptionToRemove = null;
    } catch (err: unknown) {
      showToast({ type: 'error', message: `Unsubscribe failed: ${errorMessage(err)}` });
    } finally {
      unsubscribing = false;
    }
  }

  // ---------------------------------------------------------------------------
  // Publish message dialog
  // ---------------------------------------------------------------------------

  interface SentMessage {
    channel: string;
    id: string;
    timestamp: string;
    payload: string;
  }

  let showPublishDialog = $state(false);
  let publishChannel = $state('');
  let publishPayload = $state('');
  let publishError = $state('');
  let publishing = $state(false);
  let sentMessages = $state<SentMessage[]>([]);

  function openPublishDialog(channelName: string): void {
    publishChannel = channelName;
    publishPayload = '';
    publishError = '';
    showPublishDialog = true;
  }

  function closePublishDialog(): void {
    showPublishDialog = false;
  }

  async function handlePublish(): Promise<void> {
    if (!publishPayload.trim()) {
      publishError = 'Payload is required.';
      return;
    }
    publishing = true;
    publishError = '';
    try {
      const client = await getSDKClient();
      const resp = await client.messaging.publish({
        channel: publishChannel,
        payload: publishPayload.trim(),
      });
      sentMessages = [
        {
          channel: publishChannel,
          id: resp.message_id,
          timestamp: resp.timestamp,
          payload: publishPayload.trim(),
        },
        ...sentMessages,
      ].slice(0, 50);
      showToast({ type: 'success', message: `Published to "${publishChannel}".` });
      closePublishDialog();
    } catch (err: unknown) {
      const msg = err instanceof Error ? err.message : String(err);
      publishError = `Publish failed: ${msg}`;
    } finally {
      publishing = false;
    }
  }
</script>

<div class="flex h-full flex-col">
  <div class="p-6 pb-0">
    <PageHeader title="Messaging" subtitle="Notification channels and message publishing" icon={Megaphone}>
      {#snippet children()}
        <button
          class="btn btn-ghost btn-sm gap-2"
          onclick={fetchChannels}
          disabled={loading}
          aria-label="Refresh channels"
        >
          <RefreshCw class={`h-4 w-4${loading ? ' animate-spin' : ''}`} />
          Refresh
        </button>
        <button
          class="btn btn-primary btn-sm gap-2"
          onclick={openCreateDialog}
          aria-label="Create Channel"
        >
          <Plus class="h-4 w-4" />
          Create Channel
        </button>
      {/snippet}
    </PageHeader>
  </div>

  <div class="flex flex-1 flex-col gap-6 overflow-y-auto p-6">

    <!-- Service Stats Summary -->
    <section class="card bg-base-200 shadow-sm" aria-label="Messaging stats">
      <div class="card-body py-4">
        {#if stats}
          <div class="stats stats-vertical lg:stats-horizontal bg-base-100 shadow-sm">
            <div class="stat py-2">
              <div class="stat-title">Channels</div>
              <div class="stat-value text-lg">{stats.total_channels}</div>
            </div>
            <div class="stat py-2">
              <div class="stat-title">Subscriptions</div>
              <div class="stat-value text-lg">{stats.total_subscriptions}</div>
            </div>
            <div class="stat py-2">
              <div class="stat-title">Published</div>
              <div class="stat-value text-lg">{stats.messages_published}</div>
            </div>
            <div class="stat py-2">
              <div class="stat-title">Delivered</div>
              <div class="stat-value text-lg">{stats.messages_delivered}</div>
            </div>
            <div class="stat py-2">
              <div class="stat-title">Dedup hits</div>
              <div class="stat-value text-lg">{stats.dedup_hits}</div>
            </div>
            <div class="stat py-2">
              <div class="stat-title">Dropped</div>
              <div class="stat-value text-lg">{stats.dropped_messages}</div>
            </div>
            <div class="stat py-2">
              <div class="stat-title">Buffer utilization</div>
              <div class="stat-value text-lg">{`${((stats.buffer_utilization ?? 0) * 100).toFixed(1)}%`}</div>
            </div>
          </div>
        {:else if statsUnavailable}
          <p class="text-xs text-base-content/50">Stats unavailable</p>
        {/if}
      </div>
    </section>

    <!-- Channel Table -->
    <section class="card bg-base-200 shadow-sm">
      <div class="card-body">
        <h2 class="card-title text-base">Channels</h2>

        {#if loadError}
          <div class="alert alert-error text-sm flex items-center justify-between">
            <span>{loadError}</span>
            <button class="btn btn-xs btn-ghost" onclick={() => { void fetchChannels(); }}>Retry</button>
          </div>
        {:else if loading}
          <div class="flex justify-center py-8">
            <span class="loading loading-spinner loading-md"></span>
          </div>
        {:else}
          <DataTable
            columns={CHANNEL_COLUMNS}
            rows={channels}
            rowKey={(ch: MessagingChannel) => ch.name}
            urlKey="channels"
            ariaLabel="Channels"
            searchPlaceholder="Search channels..."
            searchLabel="Search channels"
            noMatchText="No channels match the search."
          >
            {#snippet empty()}
              <EmptyState
                icon={Megaphone}
                title="No channels yet — channels broadcast to subscribed daemons."
                description="Create a channel to start publishing messages to connected agents and services."
                actionLabel="Create Channel"
                onaction={openCreateDialog}
              />
            {/snippet}

            {#snippet row(ch: MessagingChannel)}
              <tr>
                <td class="font-mono text-xs font-semibold">{ch.name}</td>
                <td>{ch.subscribers}</td>
                <td>{ch.buffer_size}</td>
                <td>
                  {#if ch.persistent}
                    <span class="badge badge-success badge-xs">yes</span>
                  {:else}
                    <span class="badge badge-ghost badge-xs">no</span>
                  {/if}
                </td>
                <td class="text-xs text-base-content/50">
                  {formatDateTime(ch.created_at)}
                </td>
                <td class="text-right">
                  <button
                    class="btn btn-xs btn-ghost gap-1 mr-1"
                    onclick={() => { void openChannelStats(ch.name); }}
                    aria-label={`View stats for ${ch.name}`}
                    title={`View stats for ${ch.name}`}
                  >
                    <Eye class="h-3 w-3" />
                    Stats
                  </button>
                  <button
                    class="btn btn-xs btn-ghost gap-1"
                    onclick={() => openPublishDialog(ch.name)}
                    aria-label={`Publish to ${ch.name}`}
                  >
                    <Send class="h-3 w-3" />
                    Publish
                  </button>
                  <button
                    class="btn btn-xs btn-ghost text-error ml-1"
                    onclick={() => { channelToDelete = ch; }}
                    aria-label={`Delete channel ${ch.name}`}
                    title={`Delete channel ${ch.name}`}
                  >
                    <Trash2 class="h-3 w-3" />
                  </button>
                </td>
              </tr>
            {/snippet}
          </DataTable>
        {/if}
      </div>
    </section>

    <!-- Subscribe -->
    <section class="card bg-base-200 shadow-sm" aria-label="Subscribe">
      <div class="card-body">
        <h2 class="card-title text-base">Subscribe</h2>
        <div class="flex flex-wrap items-end gap-4">
          <label class="form-control w-56">
            <div class="label"><span class="label-text">Channel</span></div>
            <select
              class="select select-bordered select-sm w-full"
              aria-label="Subscribe channel"
              bind:value={subscribeChannel}
            >
              <option value="">Select a channel…</option>
              {#each channels as ch (ch.name)}
                <option value={ch.name}>{`${ch.name} (${ch.subscribers} subscribers)`}</option>
              {/each}
            </select>
          </label>
          <label class="form-control w-56">
            <div class="label"><span class="label-text">Key prefix (optional)</span></div>
            <input
              class="input input-bordered input-sm w-full"
              type="text"
              aria-label="Key prefix"
              placeholder="e.g. orders/"
              bind:value={subscribeKeyPrefix}
            />
          </label>
          <fieldset class="flex items-center gap-3">
            <legend class="label-text mb-1">Event types</legend>
            <label class="flex cursor-pointer items-center gap-1">
              <input type="checkbox" class="checkbox checkbox-sm" bind:checked={subscribePut} />
              <span class="label-text">PUT</span>
            </label>
            <label class="flex cursor-pointer items-center gap-1">
              <input type="checkbox" class="checkbox checkbox-sm" bind:checked={subscribeDelete} />
              <span class="label-text">DELETE</span>
            </label>
          </fieldset>
          <label class="flex cursor-pointer items-center gap-1">
            <input type="checkbox" class="checkbox checkbox-sm" bind:checked={subscribeDelta} />
            <span class="label-text">Delta mode</span>
          </label>
          <button
            class="btn btn-primary btn-sm gap-2"
            onclick={() => { void handleSubscribe(); }}
            disabled={!subscribeChannel || subscribing}
          >
            {#if subscribing}<span class="loading loading-spinner loading-xs"></span>{/if}
            Subscribe
          </button>
        </div>

        {#if subscribeError}
          <div class="alert alert-error text-sm mt-2">{subscribeError}</div>
        {/if}

        <h3 class="mt-4 text-sm font-semibold">Active Subscriptions</h3>
        {#if subscriptions.length > 0}
          <table class="table table-sm" aria-label="Active Subscriptions">
            <thead>
              <tr><th>ID</th><th>Channel</th><th>Client ID</th><th>Created</th><th class="text-right"><span class="sr-only">Actions</span></th></tr>
            </thead>
            <tbody>
              {#each subscriptions as sub (sub.id)}
                <tr>
                  <td class="font-mono text-xs">{sub.id}</td>
                  <td>{sub.channel}</td>
                  <td class="font-mono text-xs">{sub.client_id}</td>
                  <td class="text-xs text-base-content/50">{formatUnixSeconds(sub.created_at)}</td>
                  <td class="text-right">
                    <button
                      class="btn btn-xs btn-ghost text-error"
                      onclick={() => { subscriptionToRemove = sub; }}
                      aria-label={`Unsubscribe ${sub.id}`}
                    >
                      Unsubscribe
                    </button>
                  </td>
                </tr>
              {/each}
            </tbody>
          </table>
        {/if}
        <p class="text-xs text-base-content/50">
          Subscriptions created in this session. Messages are not streamed to the browser.
        </p>
      </div>
    </section>

    <!-- Recent Messages Log -->
    {#if sentMessages.length > 0}
      <section class="card bg-base-200 shadow-sm">
        <div class="card-body">
          <h2 class="card-title text-base">Recently Published</h2>
          <div class="space-y-2 max-h-64 overflow-y-auto">
            {#each sentMessages as msg (msg.id)}
              <div class="rounded bg-base-300 px-3 py-2 text-xs font-mono">
                <span class="text-base-content/40">{formatTimeOnly(msg.timestamp)}</span>
                <span class="mx-2 text-primary">{msg.channel}</span>
                <span class="text-base-content/80">{msg.payload.slice(0, 120)}</span>
              </div>
            {/each}
          </div>
        </div>
      </section>
    {/if}

  </div>
</div>

<!-- Delete Channel Confirm Dialog -->
{#if channelToDelete}
  <div class="modal modal-open" role="dialog" aria-modal="true" aria-label="Delete channel confirmation">
    <div class="modal-box max-w-sm">
      <h3 class="text-base font-semibold mb-2">Delete Channel?</h3>
      <p class="text-sm text-base-content/70">
        Delete <span class="font-mono font-semibold">{channelToDelete.name}</span>? All subscribers will be disconnected. This cannot be undone.
      </p>
      <div class="modal-action">
        <button class="btn btn-ghost" onclick={() => { channelToDelete = null; }}>Cancel</button>
        <button class="btn btn-error gap-2" onclick={confirmDeleteChannel} disabled={deletingChannel}>
          {#if deletingChannel}<span class="loading loading-spinner loading-xs"></span>{/if}
          Delete
        </button>
      </div>
    </div>
    <div class="modal-backdrop" role="presentation" onclick={() => { channelToDelete = null; }}></div>
  </div>
{/if}

<!-- Unsubscribe Confirm Dialog -->
{#if subscriptionToRemove}
  <div class="modal modal-open" role="dialog" aria-modal="true" aria-label="Unsubscribe confirmation">
    <div class="modal-box max-w-sm">
      <h3 class="text-base font-semibold mb-2">Unsubscribe?</h3>
      <p class="text-sm text-base-content/70">
        Remove subscription <span class="font-mono font-semibold">{subscriptionToRemove.id}</span> from channel <span class="font-mono">{subscriptionToRemove.channel}</span>?
      </p>
      <div class="modal-action">
        <button class="btn btn-ghost" onclick={() => { subscriptionToRemove = null; }}>Cancel</button>
        <button class="btn btn-error gap-2" onclick={confirmUnsubscribe} disabled={unsubscribing}>
          {#if unsubscribing}<span class="loading loading-spinner loading-xs"></span>{/if}
          Unsubscribe
        </button>
      </div>
    </div>
    <div class="modal-backdrop" onclick={() => { subscriptionToRemove = null; }}></div>
  </div>
{/if}

<!-- Channel Stats Dialog -->
{#if statsChannel}
  <div class="modal modal-open" role="dialog" aria-modal="true" aria-label="Channel stats">
    <div class="modal-box">
      <div class="mb-4 flex items-center justify-between">
        <h3 class="text-base font-semibold">
          Stats for <span class="font-mono text-primary">{statsChannel}</span>
        </h3>
        <button class="btn btn-ghost btn-square btn-sm" onclick={closeChannelStats} aria-label="Close">
          <X class="h-4 w-4" />
        </button>
      </div>

      {#if loadingChannelStats}
        <div class="flex justify-center py-6">
          <span class="loading loading-spinner loading-md"></span>
        </div>
      {:else}
        <div class="flex flex-col gap-4">
          {#if channelStatsError}
            <div class="alert alert-error text-sm">{channelStatsError}</div>
          {:else if channelStats}
            <dl class="grid grid-cols-2 gap-2 text-sm">
              <dt class="text-base-content/60">Subscribers</dt>
              <dd class="font-mono">{channelStats.subscribers}</dd>
              <dt class="text-base-content/60">Messages published</dt>
              <dd class="font-mono">{channelStats.messages_published}</dd>
            </dl>
          {/if}

          <div>
            <h4 class="mb-2 text-sm font-semibold">Deduplication</h4>
            {#if dedupDisabled}
              <p class="text-sm text-base-content/60">Dedup not enabled for this channel.</p>
            {:else if dedupError}
              <div class="alert alert-error text-sm">{dedupError}</div>
            {:else if dedupStats}
              <dl class="grid grid-cols-2 gap-2 text-sm">
                <dt class="text-base-content/60">Total messages</dt>
                <dd class="font-mono">{dedupStats.total_messages}</dd>
                <dt class="text-base-content/60">Total duplicates</dt>
                <dd class="font-mono">{dedupStats.total_duplicates}</dd>
              </dl>
              {#if dedupStats.top_duplicates.length > 0}
                <table class="table table-xs mt-2" aria-label="Top duplicates">
                  <thead>
                    <tr><th>Message ID</th><th>Count</th><th>Last seen</th></tr>
                  </thead>
                  <tbody>
                    {#each dedupStats.top_duplicates as dup (dup.message_id)}
                      <tr>
                        <td class="font-mono text-xs">{dup.message_id}</td>
                        <td>{dup.count}</td>
                        <td class="text-xs">{formatUnixSeconds(dup.last_seen)}</td>
                      </tr>
                    {/each}
                  </tbody>
                </table>
              {/if}
            {/if}
          </div>
        </div>
      {/if}

      <div class="modal-action">
        <button class="btn btn-ghost" onclick={closeChannelStats}>Close</button>
      </div>
    </div>
    <div class="modal-backdrop" onclick={closeChannelStats}></div>
  </div>
{/if}

<!-- Create Channel Dialog -->
{#if showCreateDialog}
  <div class="modal modal-open" role="dialog" aria-modal="true" aria-label="Create Channel">
    <div class="modal-box">
      <div class="mb-4 flex items-center justify-between">
        <h3 class="text-base font-semibold">Create Channel</h3>
        <button class="btn btn-ghost btn-square btn-sm" onclick={closeCreateDialog} aria-label="Close">
          <X class="h-4 w-4" />
        </button>
      </div>

      <div class="flex flex-col gap-4">
        <label class="form-control w-full">
          <div class="label"><span class="label-text">Channel Name</span></div>
          <input
            class="input input-bordered w-full"
            type="text"
            placeholder="e.g. orders"
            bind:value={createName}
          />
        </label>

        <label class="form-control w-full">
          <div class="label"><span class="label-text">Buffer Size</span></div>
          <input
            class="input input-bordered w-full"
            type="number"
            min="1"
            max="65536"
            bind:value={createBufferSize}
          />
        </label>

        <label class="flex cursor-pointer items-center gap-3">
          <input type="checkbox" class="checkbox checkbox-sm" bind:checked={createPersistent} />
          <span class="label-text">Persistent (retain messages)</span>
        </label>

        {#if createError}
          <div class="alert alert-error text-sm">{createError}</div>
        {/if}
      </div>

      <div class="modal-action">
        <button class="btn btn-ghost" onclick={closeCreateDialog}>Cancel</button>
        <button
          class="btn btn-primary gap-2"
          onclick={handleCreate}
          disabled={creating}
          aria-label="Create"
        >
          {#if creating}
            <span class="loading loading-spinner loading-xs"></span>
          {/if}
          Create
        </button>
      </div>
    </div>
    <div class="modal-backdrop" role="presentation" onclick={closeCreateDialog}></div>
  </div>
{/if}

<!-- Publish Message Dialog -->
{#if showPublishDialog}
  <div class="modal modal-open" role="dialog" aria-modal="true" aria-label="Publish Message">
    <div class="modal-box">
      <div class="mb-4 flex items-center justify-between">
        <h3 class="text-base font-semibold">
          Publish to <span class="font-mono text-primary">{publishChannel}</span>
        </h3>
        <button class="btn btn-ghost btn-square btn-sm" onclick={closePublishDialog} aria-label="Close">
          <X class="h-4 w-4" />
        </button>
      </div>

      <div class="flex flex-col gap-4">
        <label class="form-control w-full">
          <div class="label"><span class="label-text">Payload (JSON or plain text)</span></div>
          <textarea
            class="textarea textarea-bordered w-full font-mono text-xs"
            rows="6"
            placeholder='&#123;"event": "order.created", "id": "ord_001"&#125;'
            bind:value={publishPayload}
          ></textarea>
        </label>

        {#if publishError}
          <div class="alert alert-error text-sm">{publishError}</div>
        {/if}
      </div>

      <div class="modal-action">
        <button class="btn btn-ghost" onclick={closePublishDialog}>Cancel</button>
        <button
          class="btn btn-primary gap-2"
          onclick={handlePublish}
          disabled={publishing}
          aria-label="Publish"
        >
          {#if publishing}
            <span class="loading loading-spinner loading-xs"></span>
          {:else}
            <Send class="h-4 w-4" />
          {/if}
          Publish
        </button>
      </div>
    </div>
    <div class="modal-backdrop" role="presentation" onclick={closePublishDialog}></div>
  </div>
{/if}
