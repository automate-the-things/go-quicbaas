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
  CacheView shows the server's L1 cache (go-quicbaas#2371): its counters
  (GET /api/v1/cache/stats), its configuration (GET /api/v1/cache/config),
  a change of its size or TTL (PUT /api/v1/cache/config, only the fields
  that changed), and a clear of every entry after a confirm dialog
  (POST /api/v1/cache/clear). A transport that does not carry the cache
  family (the desktop's Wails bindings) refuses with
  TransportNotSupportedError, and the page says so.
-->
<script lang="ts">
  import PageHeader from '../../components/core/PageHeader.svelte';
  import { getSDKClient } from '../../stores/sdkClient.ts';
  import { showToast } from '../../stores/toast.svelte.ts';
  import { Gauge } from 'lucide-svelte';
  import { TransportNotSupportedError } from '@quicbaas/sdk';
  import type { CacheConfigResponse, CacheConfigUpdateRequest, CacheStatsResponse } from '@quicbaas/sdk';
  import { cacheConfigChanges, formatHitRate } from '../../lib/cache.ts';

  let stats = $state<CacheStatsResponse | null>(null);
  let config = $state<CacheConfigResponse | null>(null);
  let loading = $state(false);
  let loadError = $state('');
  let unavailable = $state<TransportNotSupportedError | null>(null);

  // The configuration form holds text so a cleared field reads as blank.
  let sizeText = $state('');
  let ttlText = $state('');
  let formError = $state('');
  let saving = $state(false);

  let confirmClear = $state(false);
  let clearing = $state(false);

  // Generation of the newest load; plain, not reactive.
  let loadGen = 0;

  function message(err: unknown): string {
    return err instanceof Error && err.message.trim() !== '' ? err.message : String(err);
  }

  function refused(err: unknown): boolean {
    if (err instanceof TransportNotSupportedError) {
      unavailable = err;
      return true;
    }
    return false;
  }

  function fillForm(c: CacheConfigResponse): void {
    sizeText = String(c.l1_size);
    ttlText = String(c.l1_ttl_seconds);
    formError = '';
  }

  async function load(): Promise<void> {
    const gen = ++loadGen;
    loading = true;
    loadError = '';
    try {
      const client = await getSDKClient();
      const [s, c] = await Promise.all([client.cache.stats(), client.cache.getConfig()]);
      if (gen !== loadGen) return;
      stats = s;
      config = c;
      fillForm(c);
      unavailable = null;
    } catch (err) {
      if (gen !== loadGen) return;
      if (!refused(err)) loadError = `Could not read the cache: ${message(err)}`;
    } finally {
      if (gen === loadGen) loading = false;
    }
  }

  $effect(() => { void load(); });

  /** changes is what Save would send, or the reason it cannot. */
  let changes = $derived.by((): { req: CacheConfigUpdateRequest } | { error: string } | null => {
    if (!config) return null;
    try {
      const req = cacheConfigChanges(config, sizeText, ttlText);
      return Object.keys(req).length === 0 ? null : { req };
    } catch (err) {
      return { error: message(err) };
    }
  });

  async function save(): Promise<void> {
    if (!changes) return;
    if ('error' in changes) {
      formError = changes.error;
      return;
    }
    saving = true;
    formError = '';
    try {
      const client = await getSDKClient();
      const resp = await client.cache.updateConfig(changes.req);
      showToast({ type: resp.success ? 'success' : 'info', message: resp.message });
      await load();
    } catch (err) {
      if (!refused(err)) formError = `Update failed: ${message(err)}`;
    } finally {
      saving = false;
    }
  }

  async function clearCache(): Promise<void> {
    clearing = true;
    try {
      const client = await getSDKClient();
      const resp = await client.cache.clear();
      confirmClear = false;
      showToast({ type: 'success', message: `Cleared ${resp.entries_cleared} cache entries.` });
      await load();
    } catch (err) {
      confirmClear = false;
      if (!refused(err)) showToast({ type: 'error', message: `Clear failed: ${message(err)}` });
    } finally {
      clearing = false;
    }
  }
</script>

<div class="p-6 space-y-6">
  <PageHeader title="Cache" subtitle="The server's in-memory (L1) cache" icon={Gauge}>
    {#snippet children()}
      {#if !unavailable}
        <button class="btn btn-ghost btn-sm" type="button" disabled={loading} onclick={() => { void load(); }}>Refresh</button>
        <button
          class="btn btn-warning btn-sm"
          type="button"
          disabled={loading || !stats}
          onclick={() => { confirmClear = true; }}
        >Clear cache</button>
      {/if}
    {/snippet}
  </PageHeader>

  {#if unavailable}
    <div class="alert alert-warning text-sm" role="status" aria-label="Cache unavailable">
      The {unavailable.transport} connection does not carry the cache: {unavailable.reason}
    </div>
  {:else}
    {#if loadError}
      <div class="alert alert-error text-sm flex items-center justify-between" role="alert">
        <span>{loadError}</span>
        <button class="btn btn-xs btn-ghost" type="button" onclick={() => { void load(); }}>Retry</button>
      </div>
    {/if}

    {#if loading && !stats}
      <div class="flex justify-center py-8">
        <span class="loading loading-spinner loading-md"></span>
      </div>
    {/if}

    {#if stats}
      <section class="card bg-base-200 shadow-sm" aria-label="Cache statistics">
        <div class="card-body py-4">
          <h2 class="font-medium">Statistics</h2>
          <dl class="grid grid-cols-2 md:grid-cols-5 gap-4 text-sm">
            <div><dt class="text-base-content/60">Entries</dt><dd class="font-mono" data-testid="cache-entries">{stats.l1_size} / {stats.l1_capacity}</dd></div>
            <div><dt class="text-base-content/60">Hits</dt><dd class="font-mono" data-testid="cache-hits">{stats.l1_hits}</dd></div>
            <div><dt class="text-base-content/60">Misses</dt><dd class="font-mono" data-testid="cache-misses">{stats.l1_misses}</dd></div>
            <div><dt class="text-base-content/60">Hit rate</dt><dd class="font-mono" data-testid="cache-hit-rate">{formatHitRate(stats.l1_hits, stats.l1_misses, stats.l1_hit_rate)}</dd></div>
            <div><dt class="text-base-content/60">Evictions</dt><dd class="font-mono" data-testid="cache-evictions">{stats.l1_evictions}</dd></div>
          </dl>
        </div>
      </section>
    {/if}

    {#if config}
      <form
        class="card bg-base-200 shadow-sm"
        aria-label="Cache configuration"
        onsubmit={(e) => { e.preventDefault(); void save(); }}
      >
        <div class="card-body py-4 gap-3">
          <h2 class="font-medium">Configuration</h2>
          {#if formError}
            <div class="alert alert-error text-sm" role="alert">{formError}</div>
          {/if}
          <div class="grid grid-cols-1 md:grid-cols-3 gap-4">
            <label class="form-control">
              <span class="label-text text-sm">L1 size (entries)</span>
              <input class="input input-bordered input-sm font-mono" type="text" inputmode="numeric" bind:value={sizeText} />
            </label>
            <label class="form-control">
              <span class="label-text text-sm">L1 TTL (seconds, 0 for none)</span>
              <input class="input input-bordered input-sm font-mono" type="text" inputmode="numeric" bind:value={ttlText} />
            </label>
            <div class="text-sm">
              <span class="text-base-content/60">Cleanup interval</span>
              <p class="font-mono mt-2" data-testid="cache-cleanup">{config.cleanup_interval_seconds} s</p>
            </div>
          </div>
          <div class="flex gap-2">
            <button class="btn btn-primary btn-sm" type="submit" disabled={saving || !changes}>
              {#if saving}<span class="loading loading-spinner loading-xs"></span>{/if}Save
            </button>
            <button
              class="btn btn-ghost btn-sm"
              type="button"
              disabled={saving || !changes}
              onclick={() => { if (config) fillForm(config); }}
            >Reset</button>
          </div>
        </div>
      </form>
    {/if}
  {/if}
</div>

{#if confirmClear}
  <dialog class="modal modal-open" aria-label="Clear cache confirmation">
    <div class="modal-box max-w-sm">
      <h3 class="text-base font-semibold mb-2">Clear the cache?</h3>
      <p class="text-sm text-base-content/70">
        Every entry is dropped from the server's L1 cache. Stored data is not changed; reads go to storage until the cache fills again.
      </p>
      <div class="modal-action">
        <button class="btn btn-ghost" type="button" disabled={clearing} onclick={() => { confirmClear = false; }}>Cancel</button>
        <button class="btn btn-warning" type="button" disabled={clearing} onclick={() => { void clearCache(); }}>
          {#if clearing}<span class="loading loading-spinner loading-xs"></span>{/if}Clear
        </button>
      </div>
    </div>
  </dialog>
{/if}
