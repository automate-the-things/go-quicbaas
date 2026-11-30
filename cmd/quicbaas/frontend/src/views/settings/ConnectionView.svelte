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
  ConnectionView shows the transport and daemon address this UI uses: the
  page's own daemon over REST in a browser, and 'wails' under the desktop app.
  It is read-only.
-->
<script lang="ts">
  import PageHeader from '../../components/core/PageHeader.svelte';
  import type { Component } from 'svelte';
  import { Settings } from 'lucide-svelte';
  import { connectionStore } from '../../stores/connection.svelte.ts';
  import { activeConnection } from '../../stores/sdkClient.ts';

  // lucide-svelte's class component type does not match Svelte 5's Component.
  const HeaderIcon = Settings as unknown as Component<{ class?: string }>;

  const active = activeConnection();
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
</div>
