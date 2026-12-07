/**
 * TimeSeriesView.test.ts
 *
 * Verifies that TimeSeriesView renders the metric list, shows the write
 * dialog, and issues queries with correct arguments.
 */

import { describe, it, expect, vi, beforeEach } from 'vitest';
import { render, screen, fireEvent, waitFor } from '@testing-library/svelte';
import { APIError, TransportNotSupportedError } from '@quicbaas/sdk';
import { capabilities } from '../src/stores/capabilities.svelte.ts';

// ---------------------------------------------------------------------------
// Mock data
// ---------------------------------------------------------------------------

const mockMetrics = ['cpu.usage', 'mem.bytes', 'disk.io'];

const mockPoints = [
  { metric: 'cpu.usage', timestamp: '2025-01-01T00:00:00Z', value: 42.1, tags: { host: 'web-01' } },
  { metric: 'cpu.usage', timestamp: '2025-01-01T00:01:00Z', value: 43.5, tags: { host: 'web-01' } },
];

// ---------------------------------------------------------------------------
// Mocks
// ---------------------------------------------------------------------------

vi.mock('../src/stores/sdkClient.ts', () => ({
  getSDKClient: vi.fn().mockResolvedValue({
    timeseries: {
      listMetrics:  vi.fn().mockResolvedValue([]),
      write:        vi.fn().mockResolvedValue(undefined),
      query:        vi.fn().mockResolvedValue({ points: [], count: 0 }),
      deleteSeries: vi.fn().mockResolvedValue(undefined),
      getRetention: vi.fn().mockResolvedValue(null),
      setRetention: vi.fn().mockResolvedValue(undefined),
    },
  }),
}));

vi.mock('../src/stores/toast.svelte.ts', () => ({
  showToast: vi.fn(),
}));

// ECharts needs a real canvas; mock the tree-shaken modules the chart uses.
vi.mock('echarts/core', () => ({
  use: vi.fn(),
  init: vi.fn(() => ({
    setOption: vi.fn(),
    resize: vi.fn(),
    dispose: vi.fn(),
  })),
}));
vi.mock('echarts/charts', () => ({ LineChart: {} }));
// jsdom has no ResizeObserver; the chart observes its container.
vi.stubGlobal(
  'ResizeObserver',
  class {
    observe(): void {}
    unobserve(): void {}
    disconnect(): void {}
  },
);
vi.mock('echarts/renderers', () => ({ CanvasRenderer: {} }));
vi.mock('echarts/components', () => ({
  TooltipComponent: {},
  LegendComponent: {},
  GridComponent: {},
}));

import TimeSeriesView from '../src/views/data/TimeSeriesView.svelte';
import { pointsToCSV } from '../src/lib/timeseries.ts';
import { getSDKClient } from '../src/stores/sdkClient.ts';

// ---------------------------------------------------------------------------
// Tests
// ---------------------------------------------------------------------------

type TSMock = Record<
  'listMetrics' | 'write' | 'query' | 'deleteSeries' | 'getRetention' | 'setRetention',
  ReturnType<typeof vi.fn>
>;
let ts: TSMock;

const RFC3339_UTC = /^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(\.\d{3})?Z$/;

async function clickQuery(): Promise<Record<string, unknown>> {
  await waitFor(() => screen.getByText('cpu.usage'));
  await fireEvent.input(screen.getByPlaceholderText('cpu.usage'), { target: { value: 'cpu.usage' } });
  await fireEvent.click(screen.getByRole('button', { name: /^Query$/i }));
  await waitFor(() => expect(ts.query).toHaveBeenCalledTimes(1));
  return ts.query.mock.calls[0][0] as Record<string, unknown>;
}

function spanMs(req: Record<string, unknown>): number {
  return Date.parse(String(req.end_time)) - Date.parse(String(req.start_time));
}

describe('TimeSeriesView', () => {
  beforeEach(() => {
    vi.clearAllMocks();
    ts = {
      listMetrics:  vi.fn().mockResolvedValue(mockMetrics),
      write:        vi.fn().mockResolvedValue(undefined),
      query:        vi.fn().mockResolvedValue({ points: mockPoints, count: mockPoints.length }),
      deleteSeries: vi.fn().mockResolvedValue(undefined),
      getRetention: vi.fn().mockResolvedValue(null),
      setRetention: vi.fn().mockResolvedValue(undefined),
    };
    vi.mocked(getSDKClient).mockResolvedValue({ timeseries: ts } as never);
  });

  it('renders the page heading "Time-Series"', async () => {
    render(TimeSeriesView);
    await waitFor(() => {
      expect(screen.getByText('Time-Series')).toBeInTheDocument();
    });
  });

  it('renders metric names from the list', async () => {
    render(TimeSeriesView);
    await waitFor(() => {
      expect(screen.getByText('cpu.usage')).toBeInTheDocument();
      expect(screen.getByText('mem.bytes')).toBeInTheDocument();
      expect(screen.getByText('disk.io')).toBeInTheDocument();
    });
  });

  it('shows "Write Point" button', async () => {
    render(TimeSeriesView);
    await waitFor(() => {
      expect(screen.getByRole('button', { name: /Write Point/i })).toBeInTheDocument();
    });
  });

  it('opens the write dialog when "Write Point" is clicked', async () => {
    render(TimeSeriesView);
    await waitFor(() => screen.getByRole('button', { name: /Write Point/i }));
    await fireEvent.click(screen.getByRole('button', { name: /Write Point/i }));
    expect(screen.getByText('Write Data Point')).toBeInTheDocument();
  });

  it('shows "Query" button in the query panel', async () => {
    render(TimeSeriesView);
    await waitFor(() => {
      expect(screen.getByRole('button', { name: /^Query$/i })).toBeInTheDocument();
    });
  });

  it('shows empty state when no metrics exist', async () => {
    vi.mocked(getSDKClient).mockResolvedValueOnce({
      timeseries: {
        listMetrics:  vi.fn().mockResolvedValueOnce([]),
        write:        vi.fn(),
        query:        vi.fn(),
        deleteSeries: vi.fn(),
      },
    } as never);
    render(TimeSeriesView);
    await waitFor(() => {
      expect(screen.getByText(/No metrics found/i)).toBeInTheDocument();
    });
  });

  it('shows error alert when listMetrics fails', async () => {
    vi.mocked(getSDKClient).mockResolvedValueOnce({
      timeseries: {
        listMetrics:  vi.fn().mockRejectedValueOnce(new Error('timeseries unavailable')),
        write:        vi.fn(),
        query:        vi.fn(),
        deleteSeries: vi.fn(),
      },
    } as never);
    render(TimeSeriesView);
    await waitFor(() => {
      expect(screen.getByText(/timeseries unavailable/i)).toBeInTheDocument();
    });
  });

  it('shows disabled state info alert when timeseries subsystem returns 503 not configured', async () => {
    vi.mocked(getSDKClient).mockResolvedValueOnce({
      timeseries: {
        listMetrics:  vi.fn().mockRejectedValueOnce(new APIError(503, 'timeseries storage service not configured')),
        write:        vi.fn(),
        query:        vi.fn(),
        deleteSeries: vi.fn(),
      },
    } as never);
    render(TimeSeriesView);
    await waitFor(() => {
      expect(screen.getByRole('alert')).toHaveTextContent(/QUICBAAS_TIMESERIES_ENABLED/i);
    });
  });

  it('shows disabled state info alert when timeseries subsystem returns 500 not available', async () => {
    vi.mocked(getSDKClient).mockResolvedValueOnce({
      timeseries: {
        listMetrics:  vi.fn().mockRejectedValueOnce(new APIError(500, 'timeseries service not available')),
        write:        vi.fn(),
        query:        vi.fn(),
        deleteSeries: vi.fn(),
      },
    } as never);
    render(TimeSeriesView);
    await waitFor(() => {
      expect(screen.getByRole('alert')).toHaveTextContent(/QUICBAAS_TIMESERIES_ENABLED/i);
    });
  });

  it('disables "Write Point" button when timeseries subsystem is not enabled (#69)', async () => {
    vi.mocked(getSDKClient).mockResolvedValueOnce({
      timeseries: {
        listMetrics:  vi.fn().mockRejectedValueOnce(new APIError(503, 'timeseries storage service not configured')),
        write:        vi.fn(),
        query:        vi.fn(),
        deleteSeries: vi.fn(),
      },
    } as never);
    render(TimeSeriesView);
    await waitFor(() => screen.getByRole('alert'));
    const writeBtn = screen.getByRole('button', { name: /Write Point/i });
    expect(writeBtn).toBeDisabled();
  });

  it('disables "Query" button when timeseries subsystem is not enabled (#69)', async () => {
    vi.mocked(getSDKClient).mockResolvedValueOnce({
      timeseries: {
        listMetrics:  vi.fn().mockRejectedValueOnce(new APIError(503, 'timeseries storage service not configured')),
        write:        vi.fn(),
        query:        vi.fn(),
        deleteSeries: vi.fn(),
      },
    } as never);
    render(TimeSeriesView);
    await waitFor(() => screen.getByRole('alert'));
    const queryBtn = screen.getByRole('button', { name: /^Query$/i });
    expect(queryBtn).toBeDisabled();
  });

  it('Query sends an RFC 3339 range of the last hour by default, without start/end keys', async () => {
    render(TimeSeriesView);
    const req = await clickQuery();
    expect(req.metric).toBe('cpu.usage');
    expect(req.start_time).toMatch(RFC3339_UTC);
    expect(req.end_time).toMatch(RFC3339_UTC);
    expect(spanMs(req)).toBe(3_600_000);
    expect(req).not.toHaveProperty('start');
    expect(req).not.toHaveProperty('end');
  });

  it('passes aggregation and interval_seconds when chosen', async () => {
    render(TimeSeriesView);
    await waitFor(() => screen.getByText('cpu.usage'));
    await fireEvent.change(screen.getByLabelText('Aggregation'), { target: { value: 'avg' } });
    await fireEvent.change(screen.getByLabelText('Interval'), { target: { value: '300' } });
    const req = await clickQuery();
    expect(req).toEqual(expect.objectContaining({ aggregation: 'avg', interval_seconds: 300 }));
  });

  it('the "24h" preset makes the range 24 hours', async () => {
    render(TimeSeriesView);
    await waitFor(() => screen.getByText('cpu.usage'));
    await fireEvent.click(screen.getByRole('button', { name: '24h' }));
    const req = await clickQuery();
    expect(spanMs(req)).toBe(86_400_000);
  });

  it('a tag filter host=web-01 passes tags', async () => {
    render(TimeSeriesView);
    await waitFor(() => screen.getByText('cpu.usage'));
    await fireEvent.input(screen.getByLabelText('Tag filter'), { target: { value: 'host=web-01' } });
    const req = await clickQuery();
    expect(req.tags).toEqual({ host: 'web-01' });
  });

  it('confirming delete of cpu.usage calls deleteSeries with the metric', async () => {
    render(TimeSeriesView);
    await waitFor(() => screen.getByText('cpu.usage'));
    await fireEvent.click(screen.getByRole('button', { name: 'Delete series cpu.usage' }));
    // The confirm <dialog> is shown by class, not the open attribute, so jsdom
    // treats its contents as hidden from the accessibility tree.
    await fireEvent.click(await screen.findByRole('button', { name: /^Delete$/, hidden: true }));
    await waitFor(() => expect(ts.deleteSeries).toHaveBeenCalledTimes(1));
    expect(ts.deleteSeries.mock.calls[0][0]).toBe('cpu.usage');
  });

  it('renders the ts-chart only after a query returns points', async () => {
    render(TimeSeriesView);
    await waitFor(() => screen.getByText('cpu.usage'));
    expect(screen.queryByTestId('ts-chart')).not.toBeInTheDocument();
    await clickQuery();
    await waitFor(() => expect(screen.getByTestId('ts-chart')).toBeInTheDocument());
  });

  it('pointsToCSV writes a header and one row per point', () => {
    const lines = pointsToCSV(mockPoints).split('\n');
    expect(lines).toHaveLength(3);
    expect(lines[0]).toBe('timestamp,metric,value,tags');
    expect(lines[1].startsWith('2025-01-01T00:00:00Z,cpu.usage,42.1,')).toBe(true);
    expect(lines[1]).toBe('2025-01-01T00:00:00Z,cpu.usage,42.1,host=web-01');
  });

  it('pointsToCSV quotes a tag value holding a comma or quote', () => {
    const csv = pointsToCSV([
      { metric: 'cpu.usage', timestamp: '2025-01-01T00:00:00Z', value: 1, tags: { zone: 'a,b' } },
      { metric: 'cpu.usage', timestamp: '2025-01-01T00:01:00Z', value: 2, tags: { note: 'say "hi"' } },
    ]);
    const lines = csv.split('\n');
    expect(lines[1]).toBe('2025-01-01T00:00:00Z,cpu.usage,1,"zone=a,b"');
    expect(lines[2]).toBe('2025-01-01T00:01:00Z,cpu.usage,2,"note=say ""hi"""');
  });

  it('Download CSV builds a text/csv Blob of the results', async () => {
    const createObjectURL = vi.fn(() => 'blob:ts');
    const revokeObjectURL = vi.fn();
    const origCreate = URL.createObjectURL;
    const origRevoke = URL.revokeObjectURL;
    URL.createObjectURL = createObjectURL as unknown as typeof URL.createObjectURL;
    URL.revokeObjectURL = revokeObjectURL as unknown as typeof URL.revokeObjectURL;
    const clickSpy = vi.spyOn(HTMLAnchorElement.prototype, 'click').mockImplementation(() => {});
    try {
      render(TimeSeriesView);
      await clickQuery();
      await fireEvent.click(await screen.findByRole('button', { name: /Download CSV/ }));
      expect(createObjectURL).toHaveBeenCalledTimes(1);
      const blob = (createObjectURL.mock.calls[0] as unknown[])[0] as Blob;
      expect(blob).toBeInstanceOf(Blob);
      expect(blob.type).toBe('text/csv');
      // jsdom's Blob has no text(); read it through FileReader.
      const text = await new Promise<string>((resolve, reject) => {
        const reader = new FileReader();
        reader.onload = () => resolve(String(reader.result));
        reader.onerror = () => reject(reader.error);
        reader.readAsText(blob);
      });
      expect(text.split('\n')).toHaveLength(3);
      expect(revokeObjectURL).toHaveBeenCalledWith('blob:ts');
    } finally {
      clickSpy.mockRestore();
      URL.createObjectURL = origCreate;
      URL.revokeObjectURL = origRevoke;
    }
  });

  it('selecting cpu.usage loads its retention policy and shows the duration', async () => {
    ts.getRetention.mockResolvedValue({ duration_seconds: 604800 });
    render(TimeSeriesView);
    await fireEvent.click(await screen.findByText('cpu.usage'));
    await waitFor(() => expect(ts.getRetention).toHaveBeenCalledWith('cpu.usage'));
    expect(await screen.findByText('7 days')).toBeInTheDocument();
    expect(screen.getByLabelText('Retention duration')).toHaveValue(7);
    expect(screen.getByLabelText('Retention duration unit')).toHaveValue('days');
  });

  it('shows "No policy set" when the metric has no retention policy', async () => {
    render(TimeSeriesView);
    await fireEvent.click(await screen.findByText('cpu.usage'));
    await waitFor(() => expect(ts.getRetention).toHaveBeenCalledWith('cpu.usage'));
    expect(await screen.findByText('No policy set')).toBeInTheDocument();
  });

  it('saving 30 days calls setRetention with duration_seconds 2592000', async () => {
    render(TimeSeriesView);
    await fireEvent.click(await screen.findByText('cpu.usage'));
    await screen.findByText('No policy set');
    await fireEvent.input(screen.getByLabelText('Retention duration'), { target: { value: '30' } });
    await fireEvent.change(screen.getByLabelText('Retention duration unit'), { target: { value: 'days' } });
    await fireEvent.click(screen.getByRole('button', { name: /^Save$/ }));
    await waitFor(() => expect(ts.setRetention).toHaveBeenCalledTimes(1));
    expect(ts.setRetention).toHaveBeenCalledWith(
      'cpu.usage',
      expect.objectContaining({ duration_seconds: 2592000 }),
    );
  });

  // #2576: the controls are gated through the capabilities store.

  beforeEach(() => {
    capabilities.reset();
  });

  it('describes "Write Point" and "Query" by the unavailable banner (#2576)', async () => {
    vi.mocked(getSDKClient).mockResolvedValueOnce({
      timeseries: {
        listMetrics:  vi.fn().mockRejectedValueOnce(new APIError(503, 'timeseries storage service not configured')),
        write:        vi.fn(),
        query:        vi.fn(),
        deleteSeries: vi.fn(),
      },
    } as never);
    render(TimeSeriesView);
    const alert = await screen.findByRole('alert');
    expect(alert.id).not.toBe('');
    expect(screen.getByRole('button', { name: /Write Point/i })).toHaveAttribute('aria-describedby', alert.id);
    expect(screen.getByRole('button', { name: /^Query$/i })).toHaveAttribute('aria-describedby', alert.id);
  });

  it('shows the transport reason and disables "Write Point" when the transport refuses timeseries (#2576)', async () => {
    vi.mocked(getSDKClient).mockResolvedValueOnce({
      timeseries: {
        listMetrics:  vi.fn().mockRejectedValueOnce(
          new TransportNotSupportedError('grpc-web', 'timeseries', 'no gRPC-Web service', 'listMetrics'),
        ),
        write:        vi.fn(),
        query:        vi.fn(),
        deleteSeries: vi.fn(),
      },
    } as never);
    render(TimeSeriesView);
    const alert = await screen.findByRole('alert');
    expect(alert.className).toContain('alert-info');
    expect(alert).toHaveTextContent('grpc-web');
    expect(alert).toHaveTextContent('no gRPC-Web service');
    expect(screen.getByRole('button', { name: /Write Point/i })).toBeDisabled();
  });
});
