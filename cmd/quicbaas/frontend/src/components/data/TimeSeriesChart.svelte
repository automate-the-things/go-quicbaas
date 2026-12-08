<!--
  TimeSeriesChart renders a time-series query result as an ECharts line
  chart: one series for plain points, or one series per grouped result
  (named by its tags as k=v,...). The x axis is time.
-->
<script lang="ts">
  import * as echarts from 'echarts/core';
  import { LineChart } from 'echarts/charts';
  import { CanvasRenderer } from 'echarts/renderers';
  import { GridComponent, TooltipComponent, LegendComponent } from 'echarts/components';
  import type { TSGroupedResult, TSPoint } from '@quicbaas/sdk';

  echarts.use([LineChart, CanvasRenderer, GridComponent, TooltipComponent, LegendComponent]);

  let {
    metric = '',
    points = [],
    groupedResults = [],
  }: {
    metric?: string;
    points?: TSPoint[];
    groupedResults?: TSGroupedResult[];
  } = $props();

  let chartEl: HTMLDivElement | undefined = $state();
  let chart: echarts.ECharts | null = null;

  function tagsLabel(tags: Record<string, string> | undefined): string {
    const entries = Object.entries(tags ?? {});
    return entries.length ? entries.map(([k, v]) => `${k}=${v}`).join(',') : '(all)';
  }

  function toData(pts: TSPoint[] | undefined): [number, number][] {
    return (pts ?? [])
      .map((p): [number, number] => [Date.parse(p.timestamp), p.value])
      .filter(([t]) => !Number.isNaN(t))
      .sort((a, b) => a[0] - b[0]);
  }

  function buildOption(): echarts.EChartsCoreOption {
    const series =
      groupedResults.length > 0
        ? groupedResults.map((g) => ({
            type: 'line',
            name: tagsLabel(g.tags),
            showSymbol: false,
            data: toData(g.points),
          }))
        : [{ type: 'line', name: metric, showSymbol: false, data: toData(points) }];
    return {
      backgroundColor: 'transparent',
      tooltip: { trigger: 'axis' },
      legend: { show: series.length > 1, top: 0, textStyle: { color: 'oklch(0.70 0.01 80)' } },
      grid: { left: 48, right: 16, top: series.length > 1 ? 32 : 16, bottom: 32 },
      xAxis: { type: 'time' },
      yAxis: { type: 'value', scale: true },
      series,
    };
  }

  $effect(() => {
    if (!chartEl) return;

    chart = echarts.init(chartEl, 'dark', { renderer: 'canvas' });
    chart.setOption(buildOption());

    const resizeObserver = new ResizeObserver(() => chart?.resize());
    resizeObserver.observe(chartEl);

    return () => {
      resizeObserver.disconnect();
      chart?.dispose();
      chart = null;
    };
  });

  $effect(() => {
    chart?.setOption(buildOption(), true);
  });
</script>

<div data-testid="ts-chart" class="w-full mb-6">
  <div bind:this={chartEl} class="w-full h-64"></div>
</div>
