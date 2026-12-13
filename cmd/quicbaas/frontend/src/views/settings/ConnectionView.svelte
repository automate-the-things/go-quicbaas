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
  ConnectionView shows the transport and daemon address this UI's SDK client
  uses, and lets the user switch to another daemon. In a browser the address
  is the page's origin: the session this page holds was issued by that daemon
  and its bearer never goes to another origin, so switching loads the web UI
  the other daemon serves (which runs its own login). Only REST works in a
  browser today, so the other transports are listed but disabled. Under Wails
  the transport is 'wails' (in-process) and there is no address to change.
-->
<script lang="ts">
  import PageHeader from '../../components/core/PageHeader.svelte';
  import type { Component } from 'svelte';
  import { Settings } from 'lucide-svelte';
  import { connectionStore } from '../../stores/connection.svelte.ts';
  import { activeConnection } from '../../stores/sdkClient.ts';
  import { parseDaemonAddress, daemonUIURL } from '../../lib/daemonAddress.ts';

  interface Props {
    /** Loads the given URL; replaced in tests. */
    navigateTo?: (url: string) => void;
  }

  let { navigateTo = (url: string) => { window.location.assign(url); } }: Props = $props();

  const UNAVAILABLE = 'not available in the browser yet';
  const BROWSER_STUBS = ['grpc-web', 'quic', 'mcp'];
  // lucide-svelte's class component type does not match Svelte 5's Component.
  const HeaderIcon = Settings as unknown as Component<{ class?: string }>;

  const active = activeConnection();
  const isWails = active.transport === 'wails';

  let transport = $state(active.transport);
  let address = $state(active.address);
  let error = $state('');
  let notice = $state('');

  function onSwitch(e: SubmitEvent): void {
    e.preventDefault();
    error = '';
    notice = '';
    const parsed = parseDaemonAddress(address);
    if (!parsed.ok) {
      error = parsed.error;
      return;
    }
    if (parsed.origin === active.address) {
      notice = 'This UI is already connected to that daemon.';
      return;
    }
    navigateTo(daemonUIURL(parsed.origin));
  }

  function onReset(): void {
    address = active.address;
    transport = active.transport;
    error = '';
    notice = '';
  }
</script>

<div class="p-6 space-y-6">
  <PageHeader title="Connection" subtitle="Transport and daemon address used by this UI" icon={HeaderIcon} />

  <div class="card bg-base-200 shadow-sm" data-testid="connection-current">
    <div class="card-body py-4 gap-2">
      <h2 class="card-title text-base">Current</h2>
      <dl class="grid grid-cols-[max-content_1fr] gap-x-4 gap-y-1 text-sm">
        <dt class="text-base-content/60">Transport</dt>
        <dd class="font-mono" data-testid="connection-transport">{active.transport}</dd>
        <dt class="text-base-content/60">Address</dt>
        <dd class="font-mono break-all" data-testid="connection-address">{active.address || '—'}</dd>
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

  <form class="card bg-base-200 shadow-sm" data-testid="connection-form" onsubmit={onSwitch}>
    <div class="card-body py-4 gap-4">
      <h2 class="card-title text-base">Change</h2>
      <label class="form-control w-full max-w-lg">
        <span class="label-text mb-1">Transport</span>
        <select id="connection-transport" class="select select-bordered select-sm" bind:value={transport} disabled={isWails}>
          {#if isWails}
            <option value="wails">wails</option>
          {:else}
            <option value="rest">rest</option>
            {#each BROWSER_STUBS as t (t)}
              <option value={t} disabled>{t} ({UNAVAILABLE})</option>
            {/each}
          {/if}
        </select>
      </label>
      {#if !isWails}
        <label class="form-control w-full max-w-lg">
          <span class="label-text mb-1">Daemon address</span>
          <input
            id="connection-address"
            class="input input-bordered input-sm font-mono"
            type="text"
            autocomplete="url"
            placeholder="https://quicbaas.example:8443"
            bind:value={address}
            aria-invalid={error !== ''}
            aria-describedby="connection-note"
          />
        </label>
        {#if error}
          <p class="text-sm text-error" role="alert" data-testid="connection-error">{error}</p>
        {/if}
        {#if notice}
          <p class="text-sm text-info" role="status" data-testid="connection-notice">{notice}</p>
        {/if}
        <div class="flex gap-2">
          <button type="submit" class="btn btn-primary btn-sm">Switch</button>
          <button type="button" class="btn btn-ghost btn-sm" onclick={onReset}>Reset</button>
        </div>
        <p id="connection-note" class="text-xs text-base-content/60" data-testid="connection-note">
          Switching opens the web UI of the daemon at that address; you sign in there. This session stays with the daemon that issued it.
        </p>
      {:else}
        <p id="connection-note" class="text-xs text-base-content/60" data-testid="connection-note">The desktop app talks to its daemon in-process.</p>
      {/if}
    </div>
  </form>
</div>
