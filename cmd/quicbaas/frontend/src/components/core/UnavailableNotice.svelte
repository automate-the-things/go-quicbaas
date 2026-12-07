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
  UnavailableNotice: the visible reason a feature's controls are disabled.
  Renders nothing while the feature is available. Controls point at it with
  aria-describedby={id}.
-->
<script lang="ts">
  import { FEATURES, type Feature } from '../../lib/capabilities.ts';
  import { capabilities } from '../../stores/capabilities.svelte.ts';

  let { feature, id }: { feature: Feature; id: string } = $props();

  const reason = $derived(capabilities.unavailable(feature));
  const info = $derived(FEATURES[feature]);
</script>

{#if reason?.kind === 'server'}
  <div {id} class="alert alert-info text-sm mb-4" role="alert">
    <span>
      {info.label} is not enabled on this node. Start the daemon with
      <code class="font-mono">{info.env}</code>
      or set <code class="font-mono">{info.configKey}</code>
      in the config file.
    </span>
  </div>
{:else if reason?.kind === 'transport'}
  <div {id} class="alert alert-info text-sm mb-4" role="alert">
    <span>{info.label} is not available over the {reason.transport} transport: {reason.detail}</span>
  </div>
{/if}
