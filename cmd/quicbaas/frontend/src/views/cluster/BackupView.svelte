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
  BackupView creates a full backup of the embedded node's live keyspace,
  lists every backup from /api/v1/backups with its ID and type, verifies and
  deletes them, and marks backups that captured no shards. Restore writes
  a backup over the live keyspace after a confirm dialog.
-->
<script lang="ts">
  import PageHeader from '../../components/core/PageHeader.svelte';
  import DataTable from '../../components/core/DataTable.svelte';
  import type { Column } from '../../lib/dataTable.ts';
  import { getSDKClient } from '../../stores/sdkClient.ts';
  import { showToast } from '../../stores/toast.svelte.ts';
  import { backupOps } from '../../stores/backupOps.svelte.ts';
  import { HardDrive } from 'lucide-svelte';
  import { formatDateTime } from '../../lib/time.ts';
  import type { BackupInfo, VerifyBackupResponse } from '@quicbaas/sdk';
  import type { Component } from 'svelte';

  /** The lucide-svelte icon typed as the component PageHeader takes. */
  const ICON = HardDrive as unknown as Component<{ class?: string }>;

  /** Shown when the connection's SDK client has no backups client. */
  const UNAVAILABLE = 'Backups are not available over this connection';

  const COLUMNS: Column<BackupInfo>[] = [
    { key: 'backup_id', label: 'Backup ID', sortable: true, searchable: true },
    { key: 'name', label: 'Type', sortable: true, searchable: true },
    { key: 'timestamp', label: 'Created', sortable: true },
    { key: 'size', label: 'Size', sortable: true },
    { key: 'status', label: 'Status', sortable: true, searchable: true },
    { key: 'shards', label: 'Shards', value: (b) => b.shards?.length ?? 0 },
    { key: 'actions', label: 'Actions', srLabel: true },
  ];

  // ---------------------------------------------------------------------------
  // State
  // ---------------------------------------------------------------------------

  let backups: BackupInfo[] = $state([]);
  let loading = $state(false);
  let error: string | null = $state(null);
  // Generation of the newest list request; plain, not reactive.
  let listGen = 0;

  /** PAGE is the server's default list limit. */
  const PAGE = 100;

  /** totalCount is the number of backups the server stores. */
  let totalCount = $state(0);


  /** verifyResults holds the last verify outcome per backup id. */
  let verifyResults: Record<string, VerifyBackupResponse> = $state({});
  /**
   * busy holds every backup id a verify or delete is running on. Each action
   * removes only its own id, so actions on other rows do not clear it.
   */
  let busy: Record<string, true> = $state({});

  function setBusy(id: string, on: boolean): void {
    const next = { ...busy };
    if (on) next[id] = true; else delete next[id];
    busy = next;
  }
  /** restoreTarget is the backup the confirm dialog asks about, or null. */
  let restoreTarget: BackupInfo | null = $state(null);
  // A running create (backupOps.creating) and a running restore
  // (backupOps.restoringId) live in the backupOps store, not here, so that
  // they survive navigating away from this view and back.

  // ---------------------------------------------------------------------------
  // Data loading and actions
  // ---------------------------------------------------------------------------

  /**
   * failureText is the text a failed call shows. An APIError's message is the
   * body's error field or the status text, and a non-JSON error body over
   * HTTP/2 (which carries no status text) leaves it empty: the fallback, with
   * the status when there is one, keeps such a failure visible rather than
   * reading as success.
   */
  function failureText(e: unknown, fallback: string): string {
    if (e instanceof Error && e.message.trim() !== '') return e.message;
    const status = typeof e === 'object' && e !== null ? (e as { status?: unknown }).status : undefined;
    return typeof status === 'number' ? `${fallback} (HTTP ${status})` : fallback;
  }

  async function loadBackups(): Promise<void> {
    // Only the newest list request writes the view's state: an older one
    // that finishes later must not replace a newer result or its error.
    const gen = ++listGen;
    loading = true;
    error = null;
    try {
      const client = await getSDKClient();
      if (gen !== listGen) return;
      if (!client.backups) { backups = []; error = UNAVAILABLE; return; }
      // The server has no offset and applies the limit before it drops
      // unreadable records, so a short first page does not mean the list is
      // complete. Ask again with limit set to total_count whenever it exceeds
      // the first limit.
      let resp = await client.backups.list({ limit: PAGE });
      if (gen !== listGen) return;
      if (resp.total_count > PAGE) {
        resp = await client.backups.list({ limit: resp.total_count });
        if (gen !== listGen) return;
      }
      backups = resp.backups ?? [];
      totalCount = resp.total_count ?? backups.length;
    } catch (e) {
      if (gen === listGen) error = failureText(e, 'Failed to load backups');
    } finally {
      if (gen === listGen) loading = false;
    }
  }

  // Reading listVersion makes every mounted view list again when a create
  // finishes, even one that a since-destroyed view started.
  $effect(() => { void backupOps.listVersion; void loadBackups(); });

  async function createBackup(): Promise<void> {
    if (backupOps.creating || backupOps.restoringId !== null) return;
    backupOps.creating = true;
    try {
      const client = await getSDKClient();
      if (!client.backups) { showToast('error', UNAVAILABLE); return; }
      const r = await client.backups.create();
      showToast('success', `Backup "${r.backup_id}" created`);
      backupOps.listVersion += 1;
    } catch (e) {
      showToast('error', failureText(e, 'Failed to create backup'));
    } finally {
      backupOps.creating = false;
    }
  }

  async function verifyBackup(b: BackupInfo): Promise<void> {
    setBusy(b.backup_id, true);
    try {
      const client = await getSDKClient();
      if (!client.backups) { showToast('error', UNAVAILABLE); return; }
      const resp = await client.backups.verify(b.backup_id);
      verifyResults = { ...verifyResults, [b.backup_id]: resp };
    } catch (e) {
      showToast('error', failureText(e, 'Failed to verify backup'));
    } finally {
      setBusy(b.backup_id, false);
    }
  }

  async function deleteBackup(b: BackupInfo): Promise<void> {
    const label = b.backup_id;
    if (!window.confirm(`Delete backup "${label}"? This cannot be undone.`)) return;
    setBusy(b.backup_id, true);
    try {
      const client = await getSDKClient();
      if (!client.backups) { showToast('error', UNAVAILABLE); return; }
      await client.backups.delete(b.backup_id);
      showToast('success', `Backup "${label}" deleted`);
      await loadBackups();
    } catch (e) {
      showToast('error', failureText(e, 'Failed to delete backup'));
    } finally {
      setBusy(b.backup_id, false);
    }
  }

  /**
   * confirmRestore restores the backup the confirm dialog asked about into
   * the live keyspace. The list is not reloaded: a restore does not change it.
   * It sends nothing while a create or another restore runs, because a backup
   * taken during a restore could capture partly restored data.
   */
  async function confirmRestore(): Promise<void> {
    const b = restoreTarget;
    if (!b) return;
    if (backupOps.creating || backupOps.restoringId !== null) return;
    restoreTarget = null;
    backupOps.restoringId = b.backup_id;
    try {
      const client = await getSDKClient();
      if (!client.backups) { showToast('error', UNAVAILABLE); return; }
      await client.backups.restore(b.backup_id);
      showToast('success', `Backup "${b.backup_id}" restored into the live data`);
    } catch (e) {
      showToast('error', failureText(e, 'Failed to restore backup'));
    } finally {
      backupOps.restoringId = null;
    }
  }

  // ---------------------------------------------------------------------------
  // Display helpers
  // ---------------------------------------------------------------------------

  function formatSize(bytes: number): string {
    const units = ['B', 'KiB', 'MiB', 'GiB'];
    let v = bytes;
    let i = 0;
    while (v >= 1024 && i < units.length - 1) {
      v /= 1024;
      i++;
    }
    return i === 0 ? `${v} ${units[i]}` : `${v.toFixed(1)} ${units[i]}`;
  }

  function statusClass(status: string): string {
    switch (status) {
      case 'completed':
      case 'complete':
      case 'success':
        return 'badge-success';
      case 'failed':
      case 'error':
        return 'badge-error';
      default:
        return 'badge-warning';
    }
  }
</script>

<div class="p-6 space-y-6">
  <PageHeader title="Backup" subtitle="Snapshots of the cluster's shards" icon={ICON} />

  <div class="alert alert-info text-sm" role="note">
    A backup lists the shards it captured. A backup with 0 shards holds no shard data and cannot restore the cluster's data.
  </div>

  <section class="card bg-base-200 shadow-sm" aria-label="Create backup">
    <div class="card-body py-4 gap-3">
      <h2 class="font-medium">Create backup</h2>
      <p class="text-sm text-base-content/70">Takes a full backup of this node's data now.</p>
      <div>
        <button
          class="btn btn-primary btn-sm"
          type="button"
          disabled={backupOps.creating || loading || !!error || backupOps.restoringId !== null}
          onclick={() => { void createBackup(); }}
        >{#if backupOps.creating}<span class="loading loading-spinner loading-xs"></span>{/if}Create</button>
      </div>
    </div>
  </section>

  {#if error}
    <div class="alert alert-error text-sm flex items-center justify-between" role="alert">
      <span>{error}</span>
      <button class="btn btn-xs btn-ghost" onclick={() => { void loadBackups(); }}>Retry</button>
    </div>
  {/if}

  {#if loading}
    <div class="flex justify-center py-8">
      <span class="loading loading-spinner loading-md"></span>
    </div>
  {:else if !error}
    <p class="text-sm text-base-content/60">
      {#if backups.length === totalCount}
        {backups.length} backups
      {:else}
        {backups.length} of {totalCount} backups; {totalCount - backups.length} could not be read
      {/if}
    </p>
    <DataTable
      columns={COLUMNS}
      rows={backups}
      rowKey={(b: BackupInfo) => b.backup_id}
      ariaLabel="Backups"
      emptyTitle="No backups yet"
    >
      {#snippet row(b: BackupInfo)}
        <tr class="hover">
          <td class="font-mono text-xs">{b.backup_id}</td>
          <td>{b.name || 'full'}</td>
          <td class="text-sm">{formatDateTime(b.timestamp)}</td>
          <td class="font-mono text-xs">{formatSize(b.size)}</td>
          <td><span class="badge badge-sm {statusClass(b.status)}">{b.status}</span>{#if !b.shards || b.shards.length === 0}<span class="badge badge-sm badge-warning ml-1">no shard data</span>{/if}</td>
          <td class="font-mono text-xs">{b.shards?.length ?? 0}</td>
          <td>
            <div class="flex items-center gap-2">
              <button
                class="btn btn-xs btn-ghost"
                disabled={busy[b.backup_id] || backupOps.restoringId === b.backup_id}
                onclick={() => { void verifyBackup(b); }}
              >Verify</button>
              <button
                class="btn btn-xs btn-ghost text-warning"
                disabled={backupOps.creating || backupOps.restoringId !== null || busy[b.backup_id] || !b.shards || b.shards.length === 0}
                title={!b.shards || b.shards.length === 0 ? 'This backup holds no shard data to restore' : undefined}
                onclick={() => { restoreTarget = b; }}
              >{#if backupOps.restoringId === b.backup_id}<span class="loading loading-spinner loading-xs"></span>{/if}Restore</button>
              <button
                class="btn btn-xs btn-ghost text-error"
                disabled={busy[b.backup_id] || backupOps.restoringId === b.backup_id}
                onclick={() => { void deleteBackup(b); }}
              >Delete</button>
              {#if verifyResults[b.backup_id]}
                {@const r = verifyResults[b.backup_id]}
                {#if r?.valid}
                  <span class="badge badge-success badge-sm">Valid</span>
                {:else}
                  <span class="text-xs text-error">
                    {r?.issues && r.issues.length > 0 ? r.issues.join('; ') : 'Invalid'}
                  </span>
                {/if}
              {/if}
            </div>
          </td>
        </tr>
      {/snippet}
    </DataTable>
  {/if}

  {#if restoreTarget}
    <div class="modal modal-open" role="dialog" aria-modal="true" aria-label="Restore backup confirmation">
      <div class="modal-box max-w-md">
        <h3 class="text-base font-semibold mb-2">Restore this backup?</h3>
        <p class="text-sm text-base-content/70">
          Restore <span class="font-mono font-semibold">{restoreTarget.backup_id}</span> into the live data on this node? Every key in the backup is written over its current value; keys created since the backup was taken are kept. This cannot be undone.
        </p>
        <div class="modal-action">
          <button class="btn btn-ghost" onclick={() => { restoreTarget = null; }}>Cancel</button>
          <button class="btn btn-warning" disabled={backupOps.creating || backupOps.restoringId !== null} onclick={() => { void confirmRestore(); }}>Restore backup</button>
        </div>
      </div>
      <button type="button" class="modal-backdrop" tabindex="-1" aria-label="Close" onclick={() => { restoreTarget = null; }}></button>
    </div>
  {/if}
</div>
