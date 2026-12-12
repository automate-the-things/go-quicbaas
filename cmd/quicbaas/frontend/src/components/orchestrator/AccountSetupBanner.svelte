<!--
  Copyright (c) 2026 Jeremy Hahn
  Copyright (c) 2026 Automate The Things, LLC

  This file is part of go-quicbaas.

  go-quicbaas is dual-licensed:

  1. GNU Affero General Public License v3.0 (AGPL-3.0)
     See LICENSE file or visit https://www.gnu.org/licenses/agpl-3.0.html

  2. Commercial License
     Contact licensing@automatethethings.com for commercial licensing options.
-->
<!--
  AccountSetupBanner is the first-login pointer of row provider-accounts: a
  new tenant gets one default account per frontier provider, each awaiting
  its first credential. While any account of the active tenant awaits one,
  every page but Accounts (which opens on the setup step itself) shows this
  banner, naming the accounts and linking to the step. A failed listing
  shows nothing: the pointer is a convenience, not a gate.
-->
<script lang="ts">
  import { getSDKClient } from '../../stores/sdkClient.ts';
  import { orchestratorStore } from '../../stores/orchestrator.svelte.ts';
  import { routerStore, navigateTo } from '../../stores/router.svelte.ts';
  import { KeyRound } from 'lucide-svelte';

  let awaiting = $state<string[]>([]);

  async function load(tenantID: string): Promise<void> {
    try {
      const client = await getSDKClient();
      const resp = await client.accounts.listAccounts({ tenant_id: tenantID });
      if (tenantID !== orchestratorStore.activeTenantID) return;
      awaiting = (resp.accounts ?? [])
        .filter((account) => account.status === 'awaiting_credential')
        .map((account) => account.display_name || account.id);
    } catch {
      if (tenantID === orchestratorStore.activeTenantID) awaiting = [];
    }
  }

  // Reload on a tenant switch, and on each route change: leaving the
  // Accounts page after setting a credential drops that account.
  $effect(() => {
    const tenantID = orchestratorStore.activeTenantID;
    void routerStore.name;
    if (!tenantID) {
      awaiting = [];
      return;
    }
    void load(tenantID);
  });
</script>

{#if awaiting.length > 0 && routerStore.name !== 'accounts'}
  <div class="px-4 pt-3" data-testid="account-setup-banner">
    <div class="alert alert-warning shadow-sm items-start">
      <KeyRound class="w-5 h-5 shrink-0" aria-hidden="true" />
      <div class="flex-1 min-w-0">
        <p class="font-semibold text-sm">Set up your provider accounts</p>
        <p class="text-sm opacity-90">
          {awaiting.length === 1 ? 'This account awaits' : 'These accounts await'} their first credential: {awaiting.join(', ')}
        </p>
      </div>
      <button type="button" class="btn btn-sm" onclick={() => navigateTo('/accounts')}>Set up accounts</button>
    </div>
  </div>
{/if}
