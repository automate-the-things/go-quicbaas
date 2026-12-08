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
  ConnectionView shows, read-only, the transport and daemon address this UI's
  SDK client uses. The UI always talks to the daemon that serves it, so the
  address is the page's origin. Only REST works in a browser today, so the
  other transports are listed but disabled. Under Wails the transport is
  'wails'.
-->
<script lang="ts">
  import PageHeader from '../../components/core/PageHeader.svelte';
  import type { Component } from 'svelte';
  import { Settings } from 'lucide-svelte';
  import { connectionStore } from '../../stores/connection.svelte.ts';
  import { activeConnection } from '../../stores/sdkClient.ts';

  const UNAVAILABLE = 'not available in the browser yet';
  const BROWSER_STUBS = ['grpc-web', 'quic', 'mcp'];
  // lucide-svelte's class component type does not match Svelte 5's Component.
  const HeaderIcon = Settings as unknown as Component<{ class?: string }>;

  const active = activeConnection();
  const isWails = active.transport === 'wails';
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

  <div class="card bg-base-200 shadow-sm">
    <div class="card-body py-4 gap-4">
      <label class="form-control w-full max-w-lg">
        <span class="label-text mb-1">Transport</span>
        <select id="connection-transport" class="select select-bordered select-sm" disabled>
          {#if isWails}
            <option value="wails" selected>wails</option>
          {:else}
            <option value="rest" selected>rest</option>
            {#each BROWSER_STUBS as t (t)}
              <option value={t} disabled>{t} ({UNAVAILABLE})</option>
            {/each}
          {/if}
        </select>
      </label>
      <p class="text-xs text-base-content/60" data-testid="connection-note">This UI talks to the daemon that serves it.</p>
    </div>
  </div>
</div>
