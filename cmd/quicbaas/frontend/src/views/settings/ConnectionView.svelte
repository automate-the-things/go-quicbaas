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

<script module lang="ts">
  // A connection attempt can outlive this view when the user changes routes.
  let pending = $state(false);
</script>

<script lang="ts">
  import PageHeader from '../../components/core/PageHeader.svelte';
  import type { Component } from 'svelte';
  import { Settings } from 'lucide-svelte';
  import { connectionStore, setConnected, setDisconnected } from '../../stores/connection.svelte.ts';
  import { activeConnection, getSDKClient } from '../../stores/sdkClient.ts';

  const UNAVAILABLE = 'not available in the browser yet';
  const BROWSER_STUBS = ['grpc-web', 'quic', 'mcp'];
  const DESKTOP_TRANSPORTS = ['grpc', 'rest', 'quic', 'unix', 'mcp'];
  // lucide-svelte's class component type does not match Svelte 5's Component.
  const HeaderIcon = Settings as unknown as Component<{ class?: string }>;

  const active = activeConnection();
  const isWails = active.transport === 'wails';
  const currentAddress = $derived(isWails ? connectionStore.address : active.address);
  const currentTransport = $derived(isWails && currentAddress ? connectionStore.transport : active.transport);

  let address = $state(isWails ? connectionStore.address : active.address);
  let transport = $state(isWails ? (connectionStore.address ? connectionStore.transport : 'grpc') : 'rest');
  let error = $state('');

  function browserOrigin(value: string): string {
    if (/^https?:\/\/[^/?#@\\\s]+\/?$/i.test(value)) {
      try {
        return new URL(value).origin;
      } catch {
        // Use the same message for malformed hosts and ports.
      }
    }
    throw new Error('Enter an HTTP or HTTPS origin, such as https://daemon.example:9443.');
  }

  async function apply(event: SubmitEvent): Promise<void> {
    event.preventDefault();
    if (pending) return;

    error = '';
    const target = address.trim();
    if (!isWails) {
      try {
        const origin = browserOrigin(target);
        if (origin !== active.address) {
          window.location.assign(new URL('/ui/#/connection', origin));
        } else {
          address = origin;
        }
      } catch (reason) {
        error = reason instanceof Error ? reason.message : 'Could not open that daemon.';
      }
      return;
    }

    if (!target) {
      error = 'Enter a daemon address.';
      return;
    }
    if (transport === 'grpc' && /^https?:\/\//i.test(target)) {
      error = 'Enter a host and port for gRPC, such as daemon.example:9443.';
      return;
    }

    pending = true;
    try {
      const client = await getSDKClient();
      await client.connection.connect(target, transport);
      setConnected(target, transport);
      address = target;
    } catch (reason) {
      setDisconnected();
      error = reason instanceof Error ? reason.message : 'Could not connect to the daemon.';
    } finally {
      pending = false;
    }
  }
</script>

<div class="p-6 space-y-6">
  <PageHeader title="Connection" subtitle="Transport and daemon address used by this UI" icon={HeaderIcon} />

  <div class="card bg-base-200 shadow-sm" data-testid="connection-current">
    <div class="card-body py-4 gap-2">
      <h2 class="card-title text-base">Current</h2>
      <dl class="grid grid-cols-[max-content_1fr] gap-x-4 gap-y-1 text-sm">
        <dt class="text-base-content/60">Transport</dt>
        <dd class="font-mono" data-testid="connection-transport">{currentTransport}</dd>
        <dt class="text-base-content/60">Address</dt>
        <dd class="font-mono break-all" data-testid="connection-address">{currentAddress || '—'}</dd>
        <dt class="text-base-content/60">Status</dt>
        <dd>
          {#if connectionStore.connected}
            <span class="badge badge-success badge-sm">connected</span>
          {:else}
            <span class="badge badge-error badge-sm">disconnected</span>
          {/if}
        </dd>
      </dl>
    </div>
  </div>

  <form class="card bg-base-200 shadow-sm" onsubmit={apply}>
    <div class="card-body py-4 gap-4">
      <label class="form-control w-full max-w-lg">
        <span class="label-text mb-1">Transport</span>
        <select class="select select-bordered select-sm" bind:value={transport} disabled={!isWails || pending}>
          {#if isWails}
            {#each DESKTOP_TRANSPORTS as option (option)}
              <option value={option}>{option}</option>
            {/each}
          {:else}
            <option value="rest">rest</option>
            {#each BROWSER_STUBS as option (option)}
              <option value={option} disabled>{option} ({UNAVAILABLE})</option>
            {/each}
          {/if}
        </select>
      </label>
      <label class="form-control w-full max-w-lg">
        <span class="label-text mb-1">Daemon address</span>
        <input
          class="input input-bordered input-sm"
          type="text"
          bind:value={address}
          disabled={pending}
          spellcheck={false}
          aria-describedby="connection-hint"
        />
      </label>
      <p id="connection-hint" class="text-xs text-base-content/70">
        {#if isWails}
          The desktop app uses Wails to connect with the selected daemon transport.
        {:else}
          REST is the available browser transport. Applying a new address opens that daemon’s web UI.
        {/if}
      </p>
      {#if error}
        <p class="text-sm text-error" role="alert">{error}</p>
      {/if}
      <div class="card-actions">
        <button type="submit" class="btn btn-primary btn-sm" disabled={pending}>
          {pending ? 'Connecting…' : 'Apply'}
        </button>
      </div>
    </div>
  </form>
</div>
