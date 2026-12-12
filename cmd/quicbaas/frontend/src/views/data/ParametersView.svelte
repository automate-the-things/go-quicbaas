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
  ParametersView is the console's page over the parameter store
  (/api/v1/parameters, go-quicbaas#2371). It lists the parameters under a
  path prefix without their values, finds them by tag, reads one with its
  decrypted value, creates, updates and deletes one, and works on a
  selection: export (batch get), import (batch set) and delete (batch
  delete). Values travel base64-encoded on the wire; the page encodes and
  decodes UTF-8 text, and shows a binary value as base64.

  A transport that does not carry the parameter store (Wails) refuses with
  TransportNotSupportedError; the page says so instead of an empty table.
-->
<script lang="ts">
  import PageHeader from '../../components/core/PageHeader.svelte';
  import EmptyState from '../../components/core/EmptyState.svelte';
  import DataTable from '../../components/core/DataTable.svelte';
  import type { Column } from '../../lib/dataTable.ts';
  import { showToast } from '../../stores/toast.svelte.ts';
  import { getSDKClient } from '../../stores/sdkClient.ts';
  import { downloadText } from '../../lib/download.ts';
  import { formatDateTime } from '../../lib/time.ts';
  import {
    decodeParameterValue,
    encodeParameterValue,
    formatTags,
    parseTags,
  } from '../../lib/parameters.ts';
  import { TransportNotSupportedError } from '@quicbaas/sdk';
  import type { ParameterBatchSetEntry, ParameterValue } from '@quicbaas/sdk';
  import { Plus, Trash2, Eye, Pencil, SlidersHorizontal, Download, Upload, Search } from 'lucide-svelte';

  const TYPES = ['string', 'number', 'json', 'binary'] as const;

  // ---------------------------------------------------------------------------
  // State
  // ---------------------------------------------------------------------------

  let prefix = $state('/');
  let recursive = $state(true);
  let tagQuery = $state('');
  /** searching is true while the table shows a tag search rather than the listing. */
  let searching = $state(false);

  let rows = $state<ParameterValue[]>([]);
  let nextCursor = $state('');
  let hasMore = $state(false);
  let loading = $state(false);
  let loadError = $state('');
  let unavailable = $state<TransportNotSupportedError | null>(null);

  let selected = $state<Set<string>>(new Set());

  // Set (create or edit) dialog
  let showSetDialog = $state(false);
  let editing = $state(false);
  let setPath = $state('');
  let setValue = $state('');
  let setType = $state<string>('string');
  let setDescription = $state('');
  let setTags = $state('');
  let setKmsKeyId = $state('');
  let setError = $state('');
  let saving = $state(false);

  // Detail modal
  let detail = $state<ParameterValue | null>(null);

  // Delete confirm (one path, or the selection when null with deleteSelection)
  let toDelete = $state<ParameterValue | null>(null);
  let deleteSelection = $state(false);
  let deleting = $state(false);

  // Import dialog
  let showImport = $state(false);
  let importText = $state('');
  let importError = $state('');
  let importing = $state(false);

  // ---------------------------------------------------------------------------
  // Errors
  // ---------------------------------------------------------------------------

  function message(err: unknown): string {
    return err instanceof Error ? err.message : String(err);
  }

  /** refused reports whether err is the transport refusing the family. */
  function refused(err: unknown): boolean {
    if (err instanceof TransportNotSupportedError) {
      unavailable = err;
      return true;
    }
    return false;
  }

  // ---------------------------------------------------------------------------
  // List and search
  // ---------------------------------------------------------------------------

  async function load(append = false): Promise<void> {
    loading = !append;
    loadError = '';
    try {
      const client = await getSDKClient();
      const cursor = append ? nextCursor : undefined;
      const resp = searching
        ? await client.parameters.searchByTags({
            tags: parseTags(tagQuery),
            prefix: prefix || undefined,
            cursor,
          })
        : await client.parameters.list({ prefix: prefix || undefined, recursive, cursor });
      unavailable = null;
      rows = append ? [...rows, ...resp.parameters] : resp.parameters;
      nextCursor = resp.next_cursor ?? '';
      hasMore = resp.has_more && nextCursor !== '';
      if (!append) selected = new Set();
    } catch (err: unknown) {
      if (!refused(err)) loadError = `Failed to load parameters: ${message(err)}`;
    } finally {
      loading = false;
    }
  }

  $effect(() => { void load(); });

  function runSearch(): void {
    if (Object.keys(parseTags(tagQuery)).length === 0) {
      loadError = 'Enter at least one tag as key=value.';
      return;
    }
    searching = true;
    void load();
  }

  function clearSearch(): void {
    searching = false;
    tagQuery = '';
    void load();
  }

  const TABLE_COLUMNS: Column<ParameterValue>[] = [
    { key: 'select', label: 'Select', headerClass: 'w-8', srLabel: true },
    { key: 'path', label: 'Path', sortable: true, searchable: true },
    { key: 'type', label: 'Type', sortable: true },
    { key: 'tags', label: 'Tags', searchable: true, value: (p) => formatTags(p.tags) },
    { key: 'updated_at', label: 'Updated', sortable: true },
    { key: 'actions', label: 'Actions', headerClass: 'w-24 text-right', srLabel: true },
  ];

  function toggleSelected(path: string): void {
    const next = new Set(selected);
    if (next.has(path)) next.delete(path);
    else next.add(path);
    selected = next;
  }

  // ---------------------------------------------------------------------------
  // Read one
  // ---------------------------------------------------------------------------

  async function openDetail(p: ParameterValue): Promise<void> {
    try {
      const client = await getSDKClient();
      const resp = await client.parameters.get(p.path);
      detail = resp.parameter;
    } catch (err: unknown) {
      if (!refused(err)) showToast({ type: 'error', message: `Read of ${p.path} failed: ${message(err)}` });
    }
  }

  // ---------------------------------------------------------------------------
  // Create and edit
  // ---------------------------------------------------------------------------

  function openCreate(): void {
    editing = false;
    setPath = prefix.endsWith('/') ? prefix : `${prefix}/`;
    setValue = '';
    setType = 'string';
    setDescription = '';
    setTags = '';
    setKmsKeyId = '';
    setError = '';
    showSetDialog = true;
  }

  async function openEdit(p: ParameterValue): Promise<void> {
    try {
      const client = await getSDKClient();
      const { parameter } = await client.parameters.get(p.path);
      editing = true;
      setPath = parameter.path;
      setValue = decodeParameterValue(parameter.value, parameter.type);
      setType = parameter.type || 'string';
      setDescription = parameter.description ?? '';
      setTags = formatTags(parameter.tags);
      setKmsKeyId = parameter.kms_key_id ?? '';
      setError = '';
      showSetDialog = true;
    } catch (err: unknown) {
      if (!refused(err)) showToast({ type: 'error', message: `Read of ${p.path} failed: ${message(err)}` });
    }
  }

  async function handleSet(): Promise<void> {
    const path = setPath.trim();
    if (path === '' || path === '/') {
      setError = 'Path is required.';
      return;
    }
    if (setValue === '') {
      setError = 'Value is required.';
      return;
    }
    let value: string;
    try {
      value = encodeParameterValue(setValue, setType);
    } catch (err: unknown) {
      setError = message(err);
      return;
    }
    saving = true;
    setError = '';
    try {
      const client = await getSDKClient();
      const resp = await client.parameters.set(path, {
        value,
        type: setType,
        description: setDescription.trim() || undefined,
        tags: parseTags(setTags),
        kms_key_id: setKmsKeyId.trim() || undefined,
        // A create must not replace a parameter someone else wrote at the path.
        overwrite: editing,
      });
      showToast({ type: 'success', message: `Parameter ${resp.path} ${resp.created ? 'created' : 'updated'}.` });
      showSetDialog = false;
      await load();
    } catch (err: unknown) {
      if (refused(err)) showSetDialog = false;
      else setError = message(err);
    } finally {
      saving = false;
    }
  }

  // ---------------------------------------------------------------------------
  // Delete
  // ---------------------------------------------------------------------------

  async function confirmDelete(): Promise<void> {
    deleting = true;
    try {
      const client = await getSDKClient();
      if (deleteSelection) {
        const resp = await client.parameters.deleteBatch([...selected]);
        const failed = resp.results.filter((r) => !r.deleted);
        if (failed.length > 0) {
          showToast({
            type: 'error',
            message: `Deleted ${resp.deleted_count}; not deleted: ${failed.map((r) => `${r.path} (${r.error ?? 'not found'})`).join(', ')}`,
          });
        } else {
          showToast({ type: 'success', message: `Deleted ${resp.deleted_count} parameters.` });
        }
      } else if (toDelete) {
        await client.parameters.delete(toDelete.path);
        showToast({ type: 'success', message: `Parameter ${toDelete.path} deleted.` });
      }
      toDelete = null;
      deleteSelection = false;
      await load();
    } catch (err: unknown) {
      if (!refused(err)) showToast({ type: 'error', message: `Delete failed: ${message(err)}` });
    } finally {
      deleting = false;
    }
  }

  // ---------------------------------------------------------------------------
  // Export (batch get) and import (batch set)
  // ---------------------------------------------------------------------------

  async function exportSelected(): Promise<void> {
    try {
      const client = await getSDKClient();
      // Decrypted, so Import re-encrypts each value under its kms_key_id
      // rather than storing ciphertext as the value.
      const resp = await client.parameters.getBatch({ paths: [...selected], with_decryption: true });
      const entries: ParameterBatchSetEntry[] = resp.parameters.map((p) => ({
        path: p.path,
        value: p.value ?? '',
        type: p.type,
        description: p.description,
        kms_key_id: p.kms_key_id,
        tags: p.tags,
        audit_enabled: p.audit_enabled,
      }));
      downloadText('parameters.json', JSON.stringify({ parameters: entries }, null, 2), 'application/json');
      const missing = Object.keys(resp.errors ?? {});
      if (missing.length > 0) {
        showToast({ type: 'error', message: `Exported ${entries.length}; not read: ${missing.join(', ')}` });
      } else {
        showToast({ type: 'success', message: `Exported ${entries.length} parameters.` });
      }
    } catch (err: unknown) {
      if (!refused(err)) showToast({ type: 'error', message: `Export failed: ${message(err)}` });
    }
  }

  function openImport(): void {
    importText = '';
    importError = '';
    showImport = true;
  }

  async function handleImport(): Promise<void> {
    let entries: ParameterBatchSetEntry[];
    try {
      const parsed = JSON.parse(importText) as { parameters?: unknown };
      if (!Array.isArray(parsed.parameters)) throw new Error('missing "parameters" array');
      entries = parsed.parameters as ParameterBatchSetEntry[];
      if (entries.some((e) => typeof e?.path !== 'string' || typeof e?.value !== 'string')) {
        throw new Error('every entry needs a "path" and a base64 "value"');
      }
    } catch (err: unknown) {
      importError = `Not an export file: ${message(err)}`;
      return;
    }
    importing = true;
    importError = '';
    try {
      const client = await getSDKClient();
      const resp = await client.parameters.setBatch({ parameters: entries });
      const failed = resp.results.filter((r) => !r.success);
      if (failed.length > 0) {
        importError = `Not imported: ${failed.map((r) => `${r.path} (${r.error ?? 'refused'})`).join(', ')}`;
      } else {
        showToast({ type: 'success', message: `Imported ${resp.results.length} parameters.` });
        showImport = false;
      }
      await load();
    } catch (err: unknown) {
      if (refused(err)) showImport = false;
      else importError = message(err);
    } finally {
      importing = false;
    }
  }
</script>

<div class="p-6">
  <PageHeader title="Parameters" subtitle="Configuration values in the parameter store" icon={SlidersHorizontal}>
    {#snippet children()}
      {#if !unavailable}
        <button class="btn btn-ghost btn-sm" onclick={openImport}>
          <Upload class="h-4 w-4" />
          Import
        </button>
        <button class="btn btn-primary btn-sm" onclick={openCreate}>
          <Plus class="h-4 w-4" />
          New Parameter
        </button>
      {/if}
    {/snippet}
  </PageHeader>

  {#if unavailable}
    <div class="alert alert-info text-sm" role="status" aria-label="Parameters unavailable">
      <span>
        The parameter store is not available on the {unavailable.transport} transport: {unavailable.reason}.
        Connect over REST to browse and edit parameters.
      </span>
    </div>
  {:else}
    <div class="flex flex-wrap items-end gap-3 mb-4">
      <label class="flex items-center gap-2 text-sm text-base-content/60">
        Prefix:
        <input
          type="text"
          class="input input-bordered input-sm w-48 font-mono"
          bind:value={prefix}
          placeholder="/"
          aria-label="Path prefix"
          onchange={() => { void load(); }}
        />
      </label>
      <label class="flex items-center gap-2 text-sm text-base-content/60">
        <input
          type="checkbox"
          class="checkbox checkbox-sm"
          bind:checked={recursive}
          disabled={searching}
          onchange={() => { void load(); }}
        />
        Recursive
      </label>
      <label class="flex items-center gap-2 text-sm text-base-content/60">
        Tags:
        <input
          type="text"
          class="input input-bordered input-sm w-56 font-mono"
          bind:value={tagQuery}
          placeholder="env=prod, team=core"
          aria-label="Tag search"
        />
      </label>
      <button class="btn btn-sm" onclick={runSearch}>
        <Search class="h-4 w-4" />
        Search
      </button>
      {#if searching}
        <button class="btn btn-ghost btn-sm" onclick={clearSearch}>Clear search</button>
      {/if}
      {#if selected.size > 0}
        <span class="ml-auto text-sm text-base-content/60">{selected.size} selected</span>
        <button class="btn btn-ghost btn-sm" onclick={() => { void exportSelected(); }}>
          <Download class="h-4 w-4" />
          Export
        </button>
        <button class="btn btn-ghost btn-sm text-error" onclick={() => { deleteSelection = true; }}>
          <Trash2 class="h-4 w-4" />
          Delete selected
        </button>
      {/if}
    </div>

    {#if loadError}
      <div class="alert alert-error text-sm mb-4 flex items-center justify-between">
        <span>{loadError}</span>
        <button class="btn btn-xs btn-ghost" onclick={() => { void load(); }}>Retry</button>
      </div>
    {/if}

    {#if loading}
      <div class="flex justify-center py-12">
        <span class="loading loading-spinner loading-md"></span>
      </div>
    {:else}
      <DataTable
        columns={TABLE_COLUMNS}
        {rows}
        rowKey={(p: ParameterValue) => p.path}
        urlKey="parameters"
        ariaLabel="Parameters"
        searchPlaceholder="Filter by path or tag…"
        searchLabel="Filter parameters"
        noMatchText="No parameters match the filter."
      >
        {#snippet empty()}
          <EmptyState
            icon={SlidersHorizontal}
            title={searching ? 'No parameters carry these tags.' : `No parameters under ${prefix || '/'} — New Parameter is how you start.`}
            description="A parameter is a typed configuration value at a path, optionally encrypted under a KMS key."
            actionLabel="New Parameter"
            onaction={openCreate}
          />
        {/snippet}

        {#snippet row(p: ParameterValue)}
          <tr class="hover:bg-base-200/50">
            <td>
              <input
                type="checkbox"
                class="checkbox checkbox-xs"
                checked={selected.has(p.path)}
                onchange={() => toggleSelected(p.path)}
                aria-label={`Select ${p.path}`}
              />
            </td>
            <td class="font-mono text-xs">
              {p.path}
              {#if p.is_encrypted}<span class="badge badge-ghost badge-xs ml-1">encrypted</span>{/if}
            </td>
            <td class="text-xs">{p.type}</td>
            <td class="text-xs text-base-content/60 font-mono">{formatTags(p.tags)}</td>
            <td class="text-xs text-base-content/60">{formatDateTime(p.updated_at)}</td>
            <td class="text-right">
              <div class="flex justify-end gap-1">
                <button class="btn btn-ghost btn-xs" title={`View ${p.path}`} aria-label={`View ${p.path}`} onclick={() => { void openDetail(p); }}>
                  <Eye class="h-3 w-3" />
                </button>
                <button class="btn btn-ghost btn-xs" title={`Edit ${p.path}`} aria-label={`Edit ${p.path}`} onclick={() => { void openEdit(p); }}>
                  <Pencil class="h-3 w-3" />
                </button>
                <button class="btn btn-ghost btn-xs text-error" title={`Delete ${p.path}`} aria-label={`Delete ${p.path}`} onclick={() => { toDelete = p; }}>
                  <Trash2 class="h-3 w-3" />
                </button>
              </div>
            </td>
          </tr>
        {/snippet}
      </DataTable>

      {#if hasMore}
        <div class="flex justify-center mt-3">
          <button class="btn btn-ghost btn-sm" onclick={() => { void load(true); }}>Load more</button>
        </div>
      {/if}
    {/if}
  {/if}
</div>

<!-- Create / edit dialog -->
{#if showSetDialog}
  <dialog class="modal modal-open" aria-label="Parameter dialog">
    <div class="modal-box">
      <h3 class="text-base font-semibold mb-4">{editing ? 'Edit Parameter' : 'New Parameter'}</h3>
      {#if setError}
        <div class="alert alert-error text-sm mb-3">{setError}</div>
      {/if}
      <label class="form-control mb-3">
        <div class="label"><span class="label-text">Path</span></div>
        <input type="text" class="input input-bordered font-mono" bind:value={setPath} readonly={editing} placeholder="/app/db/host" />
      </label>
      <label class="form-control mb-3">
        <div class="label"><span class="label-text">Type</span></div>
        <select class="select select-bordered" bind:value={setType}>
          {#each TYPES as t (t)}<option value={t}>{t}</option>{/each}
        </select>
      </label>
      <label class="form-control mb-3">
        <div class="label"><span class="label-text">Value{setType === 'binary' ? ' (base64)' : ''}</span></div>
        <textarea class="textarea textarea-bordered font-mono text-sm h-24" bind:value={setValue}></textarea>
      </label>
      <label class="form-control mb-3">
        <div class="label"><span class="label-text">Description</span></div>
        <input type="text" class="input input-bordered" bind:value={setDescription} />
      </label>
      <label class="form-control mb-3">
        <div class="label"><span class="label-text">Tags (key=value, comma-separated)</span></div>
        <input type="text" class="input input-bordered font-mono" bind:value={setTags} placeholder="env=prod, team=core" />
      </label>
      <label class="form-control mb-4">
        <div class="label"><span class="label-text">KMS key ID (encrypts the value)</span></div>
        <input type="text" class="input input-bordered font-mono" bind:value={setKmsKeyId} />
      </label>
      <div class="modal-action">
        <button class="btn btn-ghost btn-sm" onclick={() => { showSetDialog = false; }}>Cancel</button>
        <button class="btn btn-primary btn-sm" onclick={() => { void handleSet(); }} disabled={saving}>
          {#if saving}<span class="loading loading-spinner loading-xs"></span>{/if}
          Save
        </button>
      </div>
    </div>
    <button class="modal-backdrop" onclick={() => { showSetDialog = false; }} aria-label="Close parameter dialog"></button>
  </dialog>
{/if}

<!-- Detail modal -->
{#if detail !== null}
  <dialog class="modal modal-open" aria-label="Parameter detail">
    <div class="modal-box max-w-2xl">
      <h3 class="text-base font-semibold mb-1">Parameter</h3>
      <p class="text-xs font-mono text-base-content/50 mb-4">{detail.path}</p>
      <pre class="bg-base-300 rounded-lg p-4 text-xs overflow-x-auto mb-3" aria-label="Parameter value">{decodeParameterValue(detail.value, detail.type)}</pre>
      <dl class="grid grid-cols-[auto_1fr] gap-x-4 gap-y-1 text-xs">
        <dt class="text-base-content/50">Type</dt><dd>{detail.type}</dd>
        {#if detail.description}<dt class="text-base-content/50">Description</dt><dd>{detail.description}</dd>{/if}
        <dt class="text-base-content/50">Tags</dt><dd class="font-mono">{formatTags(detail.tags) || '—'}</dd>
        <dt class="text-base-content/50">Encrypted</dt><dd>{detail.is_encrypted ? `yes (${detail.kms_key_id ?? 'default key'})` : 'no'}</dd>
        <dt class="text-base-content/50">Expires</dt><dd>{formatDateTime(detail.expires_at)}</dd>
        <dt class="text-base-content/50">Created</dt><dd>{formatDateTime(detail.created_at)}{detail.created_by ? ` by ${detail.created_by}` : ''}</dd>
        <dt class="text-base-content/50">Updated</dt><dd>{formatDateTime(detail.updated_at)}{detail.updated_by ? ` by ${detail.updated_by}` : ''}</dd>
      </dl>
      <div class="modal-action">
        <button class="btn btn-ghost btn-sm" onclick={() => { detail = null; }}>Close</button>
      </div>
    </div>
    <button class="modal-backdrop" onclick={() => { detail = null; }} aria-label="Close parameter detail"></button>
  </dialog>
{/if}

<!-- Delete confirm -->
{#if toDelete !== null || deleteSelection}
  <dialog class="modal modal-open" aria-label="Delete parameter confirmation">
    <div class="modal-box max-w-sm">
      <h3 class="text-base font-semibold mb-2">Delete {deleteSelection ? `${selected.size} parameters` : 'parameter'}?</h3>
      <p class="text-sm text-base-content/70">
        {#if deleteSelection}
          Delete the {selected.size} selected parameters? This cannot be undone.
        {:else if toDelete}
          Delete <span class="font-mono font-semibold">{toDelete.path}</span>? This cannot be undone.
        {/if}
      </p>
      <div class="modal-action">
        <button class="btn btn-ghost btn-sm" onclick={() => { toDelete = null; deleteSelection = false; }}>Cancel</button>
        <button class="btn btn-error btn-sm" onclick={() => { void confirmDelete(); }} disabled={deleting}>
          {#if deleting}<span class="loading loading-spinner loading-xs"></span>{/if}
          Delete
        </button>
      </div>
    </div>
    <button class="modal-backdrop" onclick={() => { toDelete = null; deleteSelection = false; }} aria-label="Close delete dialog"></button>
  </dialog>
{/if}

<!-- Import dialog -->
{#if showImport}
  <dialog class="modal modal-open" aria-label="Import parameters dialog">
    <div class="modal-box max-w-2xl">
      <h3 class="text-base font-semibold mb-2">Import Parameters</h3>
      <p class="text-xs text-base-content/60 mb-3">
        Paste a file written by Export. Each parameter is created or replaced at its path.
      </p>
      {#if importError}
        <div class="alert alert-error text-sm mb-3">{importError}</div>
      {/if}
      <textarea
        class="textarea textarea-bordered font-mono text-xs h-48 w-full"
        bind:value={importText}
        aria-label="Export file contents"
        placeholder={'{"parameters": [{"path": "/app/db/host", "value": "ZGIuaW50ZXJuYWw=", "type": "string"}]}'}
      ></textarea>
      <div class="modal-action">
        <button class="btn btn-ghost btn-sm" onclick={() => { showImport = false; }}>Cancel</button>
        <button class="btn btn-primary btn-sm" onclick={() => { void handleImport(); }} disabled={importing}>
          {#if importing}<span class="loading loading-spinner loading-xs"></span>{/if}
          Import
        </button>
      </div>
    </div>
    <button class="modal-backdrop" onclick={() => { showImport = false; }} aria-label="Close import dialog"></button>
  </dialog>
{/if}
