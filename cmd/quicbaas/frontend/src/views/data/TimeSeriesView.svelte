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
  TimeSeriesView lists known metrics, allows querying a metric over a time
  range (presets, tag filter, aggregation, interval), and provides a write
  dialog for new data points.
  Mirrors the `quicbaas timeseries write/query` CLI surface.
-->
<script lang="ts">
  import PageHeader from '../../components/core/PageHeader.svelte';
  import DataTable from '../../components/core/DataTable.svelte';
  import type { Column } from '../../lib/dataTable.ts';
  import { showToast } from '../../stores/toast.svelte.ts';
  import { getSDKClient } from '../../stores/sdkClient.ts';
  import TimeSeriesChart from '../../components/data/TimeSeriesChart.svelte';
  import { untrack } from 'svelte';
  import type { TSGroupedResult, TSPoint, TSQueryRequest, TSRetentionPolicy } from '@quicbaas/sdk';
  import { localInputToRFC3339, parseTagFilter, pointsToCSV, toLocalInput } from '../../lib/timeseries.ts';
  import { APIError } from '@quicbaas/sdk';
  import { Plus, Search, BarChart2, Trash2, LineChart, Download } from 'lucide-svelte';

  // ---------------------------------------------------------------------------
  // Metrics list
  // ---------------------------------------------------------------------------

  let metrics = $state<string[]>([]);
  let metricsLoading = $state(false);
  let metricsError = $state('');
  let subsystemDisabled = $state(false);

  function isDisabledError(err: unknown): boolean {
    if (err instanceof APIError && (err.status === 408 || err.status === 503 || err.status === 500 || err.status === 501)) {
      const msg = err.message.toLowerCase();
      return msg.includes('not available') || msg.includes('not configured') || msg.includes('not compiled');
    }
    return false;
  }

  async function fetchMetrics(): Promise<void> {
    metricsLoading = true;
    metricsError = '';
    subsystemDisabled = false;
    try {
      const client = await getSDKClient();
      // Deduplicate metric names: {#each metrics as m (m)} uses the string
      // itself as the key, so server-side duplicates would fire each_key_duplicate.
      metrics = [...new Set(await client.timeseries.listMetrics())];
    } catch (err: unknown) {
      if (isDisabledError(err)) {
        subsystemDisabled = true;
      } else {
        metricsError = err instanceof Error ? err.message : String(err);
      }
    } finally {
      metricsLoading = false;
    }
  }

  $effect(() => { void fetchMetrics(); });

  // ---------------------------------------------------------------------------
  // Query panel
  // ---------------------------------------------------------------------------

  const HOUR_MS = 3_600_000;

  // Range presets: start = now - preset, end = now.
  const RANGE_PRESETS: { label: string; ms: number }[] = [
    { label: '1h', ms: HOUR_MS },
    { label: '24h', ms: 24 * HOUR_MS },
    { label: '7d', ms: 7 * 24 * HOUR_MS },
  ];

  const AGGREGATIONS = ['avg', 'sum', 'min', 'max', 'count', 'percentile'];

  const INTERVALS: { label: string; seconds: number }[] = [
    { label: '1m', seconds: 60 },
    { label: '5m', seconds: 300 },
    { label: '1h', seconds: 3600 },
    { label: '1d', seconds: 86400 },
  ];

  function rangeEndingNow(ms: number): { start: string; end: string } {
    const now = new Date();
    return { start: toLocalInput(new Date(now.getTime() - ms)), end: toLocalInput(now) };
  }

  // The range defaults to the last hour.
  const initialRange = rangeEndingNow(HOUR_MS);

  let queryMetric = $state('');
  let queryStart = $state(initialRange.start);
  let queryEnd = $state(initialRange.end);
  let queryTags = $state('');
  let queryAggregation = $state('');
  let queryPercentile = $state(95);
  let queryInterval = $state(0);
  let queryResults = $state<TSPoint[]>([]);
  let queryAggregatedValue = $state<number | null>(null);
  let queryGrouped = $state<TSGroupedResult[]>([]);
  // The metric and start of the last answered query, for the CSV file name.
  let resultMetric = $state('');
  let resultStart = $state('');

  function downloadCSV(): void {
    const csv = pointsToCSV(queryResults);
    const blob = new Blob([csv], { type: 'text/csv' });
    const url = URL.createObjectURL(blob);
    const a = document.createElement('a');
    a.href = url;
    a.download = `${resultMetric}-${resultStart.replace(/:/g, '-')}.csv`;
    document.body.appendChild(a);
    a.click();
    a.remove();
    URL.revokeObjectURL(url);
  }

  function applyPreset(ms: number): void {
    const r = rangeEndingNow(ms);
    queryStart = r.start;
    queryEnd = r.end;
  }

  // No rowKey: two points of one metric may share a timestamp, so the row's
  // position in the answer is its only identity — which is what the table
  // falls back to when a view declares none.
  const POINT_COLUMNS: Column<TSPoint>[] = [
    { key: 'timestamp', label: 'Timestamp', sortable: true, searchable: true },
    { key: 'value', label: 'Value', sortable: true },
    { key: 'tags', label: 'Tags', searchable: true, value: (pt) => (pt.tags ? JSON.stringify(pt.tags) : '') },
  ];
  let querying = $state(false);
  let queryError = $state('');

  async function handleQuery(): Promise<void> {
    if (!queryMetric.trim()) {
      queryError = 'Metric name is required.';
      return;
    }
    let req: TSQueryRequest;
    try {
      req = {
        metric: queryMetric.trim(),
        start_time: localInputToRFC3339(queryStart),
        end_time: localInputToRFC3339(queryEnd),
      };
      const tags = parseTagFilter(queryTags);
      if (Object.keys(tags).length > 0) req.tags = tags;
    } catch (err: unknown) {
      queryError = err instanceof Error ? err.message : String(err);
      return;
    }
    if (queryAggregation) {
      req.aggregation = queryAggregation;
      if (queryAggregation === 'percentile') {
        const p = Number(queryPercentile);
        if (!Number.isFinite(p) || p < 0 || p > 100) {
          queryError = 'Percentile must be between 0 and 100.';
          return;
        }
        req.percentile = p;
      }
    }
    if (queryInterval > 0) req.interval_seconds = Number(queryInterval);

    querying = true;
    queryError = '';
    queryResults = [];
    queryAggregatedValue = null;
    queryGrouped = [];
    try {
      const client = await getSDKClient();
      const resp = await client.timeseries.query(req);
      queryResults = resp.points;
      queryGrouped = resp.grouped_results ?? [];
      resultMetric = req.metric;
      resultStart = req.start_time;
      if (resp.points.length === 0 && queryGrouped.length === 0) {
        if (typeof resp.aggregated_value === 'number') {
          queryAggregatedValue = resp.aggregated_value;
        } else {
          queryError = 'No data points found for the given criteria.';
        }
      }
    } catch (err: unknown) {
      queryError = err instanceof Error ? err.message : String(err);
    } finally {
      querying = false;
    }
  }

  // ---------------------------------------------------------------------------
  // Retention panel (per selected metric)
  // ---------------------------------------------------------------------------

  const UNIT_SECONDS = { hours: 3600, days: 86400 } as const;
  type DurationUnit = keyof typeof UNIT_SECONDS;
  const RETENTION_AGGREGATIONS = ['avg', 'sum', 'min', 'max', 'count'];

  let retentionMetric = $state('');
  let retentionPolicy = $state<TSRetentionPolicy | null>(null);
  let retentionLoading = $state(false);
  let retentionError = $state('');
  let retentionSaving = $state(false);
  let retDuration = $state<number | null>(null);
  let retUnit = $state<DurationUnit>('days');
  let retResolution = $state<number | null>(null);
  let retAggregation = $state('');

  function splitDuration(seconds: number): { value: number; unit: DurationUnit } {
    if (seconds % UNIT_SECONDS.days === 0) return { value: seconds / UNIT_SECONDS.days, unit: 'days' };
    return { value: seconds / UNIT_SECONDS.hours, unit: 'hours' };
  }

  function formatDuration(seconds: number): string {
    const { value, unit } = splitDuration(seconds);
    return `${value} ${value === 1 ? unit.slice(0, -1) : unit}`;
  }

  function fillRetentionForm(p: TSRetentionPolicy | null): void {
    if (p) {
      const d = splitDuration(p.duration_seconds);
      retDuration = d.value;
      retUnit = d.unit;
      retResolution = p.resolution_seconds ?? null;
      retAggregation = p.aggregation ?? '';
    } else {
      retDuration = null;
      retUnit = 'days';
      retResolution = null;
      retAggregation = '';
    }
  }

  async function loadRetention(metric: string): Promise<void> {
    retentionMetric = metric;
    retentionLoading = true;
    retentionError = '';
    retentionPolicy = null;
    fillRetentionForm(null);
    try {
      const client = await getSDKClient();
      const p = await client.timeseries.getRetention(metric);
      if (retentionMetric !== metric) return; // a newer selection won
      retentionPolicy = p;
      fillRetentionForm(p);
    } catch (err: unknown) {
      if (retentionMetric === metric) retentionError = err instanceof Error ? err.message : String(err);
    } finally {
      if (retentionMetric === metric) retentionLoading = false;
    }
  }

  // Load the policy when the query metric names a known metric (picked from
  // the list or typed in full).
  $effect(() => {
    const m = queryMetric.trim();
    const known = metrics.includes(m);
    const disabled = subsystemDisabled;
    untrack(() => {
      if (disabled || !known) {
        retentionMetric = '';
        return;
      }
      if (m !== retentionMetric) void loadRetention(m);
    });
  });

  async function saveRetention(): Promise<void> {
    const metric = retentionMetric;
    const n = Number(retDuration);
    if (!metric) return;
    if (retDuration === null || !Number.isFinite(n) || n <= 0) {
      retentionError = 'Duration must be a positive number.';
      return;
    }
    const policy: TSRetentionPolicy = { duration_seconds: Math.round(n * UNIT_SECONDS[retUnit]) };
    if (retResolution !== null && String(retResolution) !== '') {
      const r = Number(retResolution);
      if (!Number.isInteger(r) || r <= 0) {
        retentionError = 'Resolution must be a positive whole number of seconds.';
        return;
      }
      policy.resolution_seconds = r;
    }
    if (retAggregation) policy.aggregation = retAggregation;

    retentionSaving = true;
    retentionError = '';
    try {
      const client = await getSDKClient();
      await client.timeseries.setRetention(metric, policy);
      retentionPolicy = policy;
      showToast({ message: `Retention for "${metric}" saved.`, type: 'success' });
    } catch (err: unknown) {
      showToast({ message: err instanceof Error ? err.message : String(err), type: 'error' });
    } finally {
      retentionSaving = false;
    }
  }

  // ---------------------------------------------------------------------------
  // Write dialog
  // ---------------------------------------------------------------------------

  let showWriteDialog = $state(false);
  let writeMetric = $state('');
  let writeTimestamp = $state('');
  let writeValue = $state('');
  let writeTags = $state('');
  let writeError = $state('');
  let writing = $state(false);

  function openWriteDialog(): void {
    writeMetric = '';
    writeTimestamp = new Date().toISOString();
    writeValue = '';
    writeTags = '';
    writeError = '';
    showWriteDialog = true;
  }

  async function handleWrite(): Promise<void> {
    if (!writeMetric.trim()) {
      writeError = 'Metric name is required.';
      return;
    }
    const val = parseFloat(writeValue);
    if (Number.isNaN(val)) {
      writeError = 'Value must be a number.';
      return;
    }

    let tags: Record<string, string> = {};
    if (writeTags.trim()) {
      try {
        tags = JSON.parse(writeTags) as Record<string, string>;
      } catch {
        writeError = 'Tags must be valid JSON object, e.g. {"host":"web-01"}';
        return;
      }
    }

    writing = true;
    writeError = '';
    try {
      const client = await getSDKClient();
      await client.timeseries.write({
        metric: writeMetric.trim(),
        timestamp: writeTimestamp || new Date().toISOString(),
        value: val,
        tags,
      });
      showToast({ message: 'Data point written.', type: 'success' });
      showWriteDialog = false;
      await fetchMetrics();
    } catch (err: unknown) {
      writeError = err instanceof Error ? err.message : String(err);
    } finally {
      writing = false;
    }
  }

  // ---------------------------------------------------------------------------
  // Delete series (confirm modal)
  // ---------------------------------------------------------------------------

  let metricToDelete = $state<string | null>(null);
  let deletingSeries = $state(false);

  async function confirmDeleteSeries(): Promise<void> {
    if (!metricToDelete) return;
    deletingSeries = true;
    try {
      const client = await getSDKClient();
      await client.timeseries.deleteSeries(metricToDelete);
      showToast({ message: `Series "${metricToDelete}" deleted.`, type: 'success' });
      metricToDelete = null;
      await fetchMetrics();
    } catch (err: unknown) {
      showToast({ message: err instanceof Error ? err.message : String(err), type: 'error' });
    } finally {
      deletingSeries = false;
    }
  }
</script>

<div class="p-6">
  <PageHeader title="Time-Series" subtitle="Write and query time-series metrics" icon={LineChart}>
    {#snippet children()}
      <button
        class="btn btn-primary btn-sm"
        onclick={openWriteDialog}
        disabled={subsystemDisabled}
        title={subsystemDisabled ? 'Time series subsystem is not enabled on this node' : undefined}
      >
        <Plus class="h-4 w-4" />
        Write Point
      </button>
    {/snippet}
  </PageHeader>

  {#if subsystemDisabled}
    <div class="alert alert-info text-sm mb-4" role="alert">
      <span>
        Time series storage is not enabled on this node. Start the daemon with
        <code class="font-mono">QUICBAAS_TIMESERIES_ENABLED=true</code>
        or set <code class="font-mono">timeseries.enabled: true</code>
        in the config file.
      </span>
    </div>
  {/if}

  <!-- Top layout: metric list + query panel -->
  <div class="flex gap-6 flex-wrap lg:flex-nowrap mb-6">

    <!-- Metrics list -->
    <div class="flex-1 min-w-0">
      <h2 class="text-sm font-semibold text-base-content/50 uppercase tracking-wider mb-3">
        Metrics
        {#if metrics.length > 0}
          <span class="badge badge-sm badge-ghost ml-1">{metrics.length}</span>
        {/if}
      </h2>

      {#if metricsLoading}
        <div class="flex justify-center py-8"><span class="loading loading-spinner loading-sm"></span></div>
      {:else if subsystemDisabled}
        <div class="text-center text-base-content/30 py-8 text-sm">Subsystem disabled.</div>
      {:else if metricsError}
        <div class="alert alert-error text-xs flex items-center justify-between">
          <span>{metricsError}</span>
          <button class="btn btn-xs btn-ghost" onclick={() => { void fetchMetrics(); }}>Retry</button>
        </div>
      {:else if metrics.length === 0}
        <div class="text-center text-base-content/30 py-8 text-sm">No metrics found.</div>
      {:else}
        <div class="space-y-1 max-h-64 overflow-y-auto">
          {#each metrics as m (m)}
            <div
              class="flex items-center justify-between gap-2 px-3 py-2 rounded hover:bg-base-200 cursor-pointer"
              class:bg-primary={queryMetric === m}
              class:text-primary-content={queryMetric === m}
              role="button"
              tabindex="0"
              onclick={() => { queryMetric = m; }}
              onkeydown={(e) => { if (e.key === 'Enter') queryMetric = m; }}
            >
              <span class="font-mono text-xs truncate">{m}</span>
              <div class="flex gap-1 shrink-0">
                <button
                  class="btn btn-ghost btn-xs"
                  onclick={(e) => { e.stopPropagation(); queryMetric = m; void handleQuery(); }}
                  aria-label={`Query ${m}`}
                  title="Query metric"
                >
                  <BarChart2 class="h-3 w-3" />
                </button>
                <button
                  class="btn btn-ghost btn-xs text-error"
                  onclick={(e) => { e.stopPropagation(); metricToDelete = m; }}
                  aria-label={`Delete series ${m}`}
                  title={`Delete series ${m}`}
                >
                  <Trash2 class="h-3 w-3" />
                </button>
              </div>
            </div>
          {/each}
        </div>
      {/if}
    </div>

    <!-- Query panel -->
    <div class="w-full lg:w-80 shrink-0">
      <h2 class="text-sm font-semibold text-base-content/50 uppercase tracking-wider mb-3">Query</h2>
      <div class="card bg-base-200">
        <div class="card-body gap-3">
          <label class="form-control">
            <div class="label py-1"><span class="label-text text-xs">Metric</span></div>
            <input
              type="text"
              class="input input-bordered input-sm font-mono"
              bind:value={queryMetric}
              placeholder="cpu.usage"
            />
          </label>

          <div class="flex gap-1" role="group" aria-label="Time range presets">
            {#each RANGE_PRESETS as p (p.label)}
              <button
                type="button"
                class="btn btn-xs btn-outline flex-1"
                onclick={() => applyPreset(p.ms)}
                title={`Last ${p.label}`}
              >{p.label}</button>
            {/each}
          </div>

          <label class="form-control">
            <div class="label py-1"><span class="label-text text-xs">Start (local time)</span></div>
            <input
              type="datetime-local"
              class="input input-bordered input-sm"
              aria-label="Start"
              bind:value={queryStart}
            />
          </label>

          <label class="form-control">
            <div class="label py-1"><span class="label-text text-xs">End (local time)</span></div>
            <input
              type="datetime-local"
              class="input input-bordered input-sm"
              aria-label="End"
              bind:value={queryEnd}
            />
          </label>

          <label class="form-control">
            <div class="label py-1"><span class="label-text text-xs">Tag filter</span></div>
            <input
              type="text"
              class="input input-bordered input-sm font-mono"
              aria-label="Tag filter"
              bind:value={queryTags}
              placeholder="host=web-01,region=eu"
            />
          </label>

          <div class="flex gap-2">
            <label class="form-control flex-1">
              <div class="label py-1"><span class="label-text text-xs">Aggregation</span></div>
              <select class="select select-bordered select-sm" aria-label="Aggregation" bind:value={queryAggregation}>
                <option value="">none</option>
                {#each AGGREGATIONS as a (a)}
                  <option value={a}>{a}</option>
                {/each}
              </select>
            </label>

            <label class="form-control flex-1">
              <div class="label py-1"><span class="label-text text-xs">Interval</span></div>
              <select class="select select-bordered select-sm" aria-label="Interval" bind:value={queryInterval}>
                <option value={0}>none</option>
                {#each INTERVALS as iv (iv.seconds)}
                  <option value={iv.seconds}>{iv.label}</option>
                {/each}
              </select>
            </label>
          </div>

          {#if queryAggregation === 'percentile'}
            <label class="form-control">
              <div class="label py-1"><span class="label-text text-xs">Percentile (0-100)</span></div>
              <input
                type="number"
                class="input input-bordered input-sm"
                aria-label="Percentile"
                min="0"
                max="100"
                step="any"
                bind:value={queryPercentile}
              />
            </label>
          {/if}

          {#if queryError}
            <div class="alert alert-error text-xs">{queryError}</div>
          {/if}

          <button
            class="btn btn-primary btn-sm w-full"
            onclick={() => { void handleQuery(); }}
            disabled={querying || subsystemDisabled}
            title={subsystemDisabled ? 'Time series subsystem is not enabled on this node' : undefined}
          >
            {#if querying}
              <span class="loading loading-spinner loading-xs"></span>
            {:else}
              <Search class="h-4 w-4" />
            {/if}
            Query
          </button>
        </div>
      </div>

      <h2 class="text-sm font-semibold text-base-content/50 uppercase tracking-wider mt-6 mb-3">Retention</h2>
      <div class="card bg-base-200" data-testid="ts-retention">
        <fieldset class="card-body gap-3" disabled={subsystemDisabled || !retentionMetric}>
          {#if !retentionMetric}
            <div class="text-xs text-base-content/50">Select a metric to see its retention policy.</div>
          {:else if retentionLoading}
            <div class="flex justify-center py-2"><span class="loading loading-spinner loading-sm"></span></div>
          {:else}
            <div class="text-xs">
              <span class="font-mono">{retentionMetric}</span>:
              {#if retentionPolicy}
                keep <span class="font-semibold">{formatDuration(retentionPolicy.duration_seconds)}</span>
                {#if retentionPolicy.resolution_seconds}, {retentionPolicy.resolution_seconds}s resolution{/if}
                {#if retentionPolicy.aggregation}, {retentionPolicy.aggregation}{/if}
              {:else}
                <span class="text-base-content/50">No policy set</span>
              {/if}
            </div>
          {/if}

          {#if retentionError}
            <div class="alert alert-error text-xs">{retentionError}</div>
          {/if}

          <div class="flex gap-2 items-end">
            <label class="form-control flex-1">
              <div class="label py-1"><span class="label-text text-xs">Duration</span></div>
              <input
                type="number"
                class="input input-bordered input-sm"
                aria-label="Retention duration"
                min="1"
                step="any"
                bind:value={retDuration}
              />
            </label>
            <select class="select select-bordered select-sm" aria-label="Retention duration unit" bind:value={retUnit}>
              <option value="hours">hours</option>
              <option value="days">days</option>
            </select>
          </div>

          <label class="form-control">
            <div class="label py-1"><span class="label-text text-xs">Resolution (seconds, optional)</span></div>
            <input
              type="number"
              class="input input-bordered input-sm"
              aria-label="Retention resolution"
              min="1"
              step="1"
              bind:value={retResolution}
            />
          </label>

          <label class="form-control">
            <div class="label py-1"><span class="label-text text-xs">Downsample aggregation</span></div>
            <select class="select select-bordered select-sm" aria-label="Retention aggregation" bind:value={retAggregation}>
              <option value="">none</option>
              {#each RETENTION_AGGREGATIONS as a (a)}
                <option value={a}>{a}</option>
              {/each}
            </select>
          </label>

          <button
            class="btn btn-secondary btn-sm w-full"
            onclick={() => { void saveRetention(); }}
            disabled={retentionSaving || retentionLoading || subsystemDisabled || !retentionMetric}
          >
            {#if retentionSaving}<span class="loading loading-spinner loading-xs"></span>{/if}
            Save
          </button>
        </fieldset>
      </div>
    </div>
  </div>

  {#if queryAggregatedValue !== null}
    <div class="stats bg-base-200 mb-6" data-testid="ts-aggregate">
      <div class="stat">
        <div class="stat-title">{queryAggregation || 'aggregate'} of "{queryMetric}"</div>
        <div class="stat-value font-mono text-2xl">{queryAggregatedValue}</div>
      </div>
    </div>
  {/if}

  {#if queryResults.length > 0 || queryGrouped.length > 0}
    <TimeSeriesChart metric={resultMetric} points={queryResults} groupedResults={queryGrouped} />
  {/if}

  <!-- Results table -->
  {#if queryResults.length > 0}
    <div>
      <div class="flex items-center justify-between gap-2 mb-3">
        <h2 class="text-sm font-semibold text-base-content/50 uppercase tracking-wider">
          Results for "{resultMetric}"
          <span class="badge badge-sm badge-ghost ml-1">{queryResults.length} points</span>
        </h2>
        <button class="btn btn-ghost btn-xs" onclick={downloadCSV}>
          <Download class="h-3 w-3" />
          Download CSV
        </button>
      </div>
      <DataTable
        columns={POINT_COLUMNS}
        rows={queryResults}
        urlKey="points"
        ariaLabel="Query results"
        searchPlaceholder="Search points..."
        searchLabel="Search points"
        noMatchText="No points match the search."
      >
        {#snippet row(pt: TSPoint)}
          <tr class="hover:bg-base-200/50">
            <td class="font-mono text-xs">{pt.timestamp}</td>
            <td class="font-mono text-xs">{pt.value}</td>
            <td class="text-xs text-base-content/50">
              {pt.tags ? JSON.stringify(pt.tags) : '—'}
            </td>
          </tr>
        {/snippet}
      </DataTable>
    </div>
  {/if}
</div>

<!-- Delete series confirm dialog -->
{#if metricToDelete}
  <dialog class="modal modal-open" aria-label="Delete series confirmation">
    <div class="modal-box max-w-sm">
      <h3 class="text-base font-semibold mb-2">Delete Series?</h3>
      <p class="text-sm text-base-content/70">
        Delete all data for metric <span class="font-mono font-semibold">{metricToDelete}</span>? This cannot be undone.
      </p>
      <div class="modal-action">
        <button class="btn btn-ghost" onclick={() => { metricToDelete = null; }}>Cancel</button>
        <button class="btn btn-error" onclick={() => { void confirmDeleteSeries(); }} disabled={deletingSeries}>
          {#if deletingSeries}<span class="loading loading-spinner loading-xs"></span>{/if}
          Delete
        </button>
      </div>
    </div>
    <button class="modal-backdrop" onclick={() => { metricToDelete = null; }} aria-label="Close delete dialog"></button>
  </dialog>
{/if}

<!-- Write dialog -->
{#if showWriteDialog}
  <dialog class="modal modal-open" aria-label="Write data point dialog">
    <div class="modal-box">
      <h3 class="text-base font-semibold mb-4">Write Data Point</h3>

      {#if writeError}
        <div class="alert alert-error text-sm mb-3">{writeError}</div>
      {/if}

      <label class="form-control mb-3">
        <div class="label"><span class="label-text">Metric Name</span></div>
        <input
          type="text"
          class="input input-bordered font-mono"
          bind:value={writeMetric}
          placeholder="cpu.usage"
        />
      </label>

      <label class="form-control mb-3">
        <div class="label"><span class="label-text">Timestamp (ISO 8601)</span></div>
        <input
          type="datetime-local"
          class="input input-bordered"
          bind:value={writeTimestamp}
        />
      </label>

      <label class="form-control mb-3">
        <div class="label"><span class="label-text">Value</span></div>
        <input
          type="number"
          class="input input-bordered"
          bind:value={writeValue}
          placeholder="42.5"
          step="any"
        />
      </label>

      <label class="form-control mb-4">
        <div class="label"><span class="label-text">Tags (JSON object, optional)</span></div>
        <input
          type="text"
          class="input input-bordered font-mono text-sm"
          bind:value={writeTags}
          placeholder={"e.g. {\"host\":\"web-01\"}"}
        />
      </label>

      <div class="modal-action">
        <button class="btn btn-ghost" onclick={() => { showWriteDialog = false; }}>Cancel</button>
        <button class="btn btn-primary" onclick={() => { void handleWrite(); }} disabled={writing}>
          {#if writing}<span class="loading loading-spinner loading-xs"></span>{/if}
          Write
        </button>
      </div>
    </div>
    <button class="modal-backdrop" onclick={() => { showWriteDialog = false; }} aria-label="Close dialog"></button>
  </dialog>
{/if}
