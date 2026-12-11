/**
 * Copyright (c) 2026 QuicBaaS contributors.
 *
 * Wire-body tests for RestTimeSeriesClient. The JSON literals asserted here are
 * also sent byte-for-byte to the shipped Go handlers by
 * TestTimeSeries_TSSDKWireBodies in pkg/api/rest/timeseries_handlers_test.go;
 * keep the two in step.
 */
import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest';
import { RestClient } from '../src/rest.js';

function jsonResponse(body: unknown, status = 200): Response {
  return new Response(JSON.stringify(body), {
    status,
    headers: { 'Content-Type': 'application/json' },
  });
}

type Call = [RequestInfo | URL, RequestInit | undefined];

function install(body: unknown) {
  const fetchMock = vi.fn(async () => jsonResponse(body));
  globalThis.fetch = fetchMock as unknown as typeof globalThis.fetch;
  return fetchMock;
}

function call(fetchMock: ReturnType<typeof vi.fn>, i = 0): { url: string; init: RequestInit } {
  const [url, init] = fetchMock.mock.calls[i] as unknown as Call;
  return { url: String(url), init: init ?? {} };
}

describe('RestTimeSeriesClient', () => {
  let originalFetch: typeof globalThis.fetch;

  beforeEach(() => {
    originalFetch = globalThis.fetch;
  });

  afterEach(() => {
    globalThis.fetch = originalFetch;
  });

  it('query posts start_time/end_time and only the defined fields', async () => {
    const fetchMock = install({ metric: 'cpu.usage', points: [] });
    const client = new RestClient('https://example');
    await client.timeseries.query({
      metric: 'cpu.usage',
      start_time: '2026-01-01T00:00:00.000Z',
      end_time: '2026-01-01T01:00:00.000Z',
      tags: { host: 'a' },
      aggregation: 'avg',
      interval_seconds: 60,
      limit: 100,
      percentile: undefined,
    });
    expect(fetchMock).toHaveBeenCalledTimes(1);
    const { url, init } = call(fetchMock);
    expect(url).toBe('https://example/api/v1/timeseries/query');
    expect(init.method).toBe('POST');
    const body = JSON.parse(String(init.body));
    expect(body).toEqual({
      metric: 'cpu.usage',
      start_time: '2026-01-01T00:00:00.000Z',
      end_time: '2026-01-01T01:00:00.000Z',
      tags: { host: 'a' },
      aggregation: 'avg',
      interval_seconds: 60,
      limit: 100,
    });
    expect(body).not.toHaveProperty('start');
    expect(body).not.toHaveProperty('end');
    expect(body).not.toHaveProperty('percentile');
  });

  it('query forwards percentile with the percentile aggregation', async () => {
    const fetchMock = install({ metric: 'cpu.usage', points: [] });
    const client = new RestClient('https://example');
    await client.timeseries.query({
      metric: 'cpu.usage',
      start_time: '2026-01-01T00:00:00.000Z',
      end_time: '2026-01-01T01:00:00.000Z',
      aggregation: 'percentile',
      percentile: 95,
    });

    const { url, init } = call(fetchMock);
    expect(url).toBe('https://example/api/v1/timeseries/query');
    expect(init.method).toBe('POST');
    // Same literal as sdkPercentileQueryBody in pkg/api/rest/timeseries_handlers_test.go.
    expect(String(init.body)).toBe(
      '{"metric":"cpu.usage","start_time":"2026-01-01T00:00:00.000Z","end_time":"2026-01-01T01:00:00.000Z","aggregation":"percentile","percentile":95}',
    );
    expect(JSON.parse(String(init.body))).toEqual({
      metric: 'cpu.usage',
      start_time: '2026-01-01T00:00:00.000Z',
      end_time: '2026-01-01T01:00:00.000Z',
      aggregation: 'percentile',
      percentile: 95,
    });
  });

  it('query derives count from points and passes aggregates through', async () => {
    const points = [
      { metric: 'cpu.usage', timestamp: '2026-01-01T00:00:00Z', value: 1, tags: {} },
      { metric: 'cpu.usage', timestamp: '2026-01-01T00:01:00Z', value: 2, tags: {} },
    ];
    const grouped = [{ tags: { host: 'a' }, aggregated_value: 1.5 }];
    install({
      metric: 'cpu.usage',
      points,
      aggregated_value: 1.5,
      grouped_results: grouped,
      timestamp: '2026-01-01T01:00:00Z',
    });
    const client = new RestClient('https://example');
    const res = await client.timeseries.query({
      metric: 'cpu.usage',
      start_time: '2026-01-01T00:00:00.000Z',
      end_time: '2026-01-01T01:00:00.000Z',
    });
    expect(res.count).toBe(res.points.length);
    expect(res.count).toBe(2);
    expect(res.aggregated_value).toBe(1.5);
    expect(res.grouped_results).toEqual(grouped);
  });

  it('query with no points yields an empty list and count 0', async () => {
    install({ metric: 'cpu.usage' });
    const client = new RestClient('https://example');
    const res = await client.timeseries.query({
      metric: 'cpu.usage',
      start_time: '2026-01-01T00:00:00.000Z',
      end_time: '2026-01-01T01:00:00.000Z',
    });
    expect(res.points).toEqual([]);
    expect(res.count).toBe(0);
  });

  it('deleteSeries sends DELETE with a JSON body and no query string', async () => {
    const fetchMock = install({ deleted: true });
    const client = new RestClient('https://example');
    await client.timeseries.deleteSeries('cpu.usage');
    const { url, init } = call(fetchMock);
    expect(url.endsWith('/api/v1/timeseries/series')).toBe(true);
    expect(url).not.toContain('?');
    expect(init.method).toBe('DELETE');
    expect(JSON.parse(String(init.body))).toEqual({ metric: 'cpu.usage' });
  });

  it('deleteSeries carries tags and range when given', async () => {
    const fetchMock = install({ deleted: true });
    const client = new RestClient('https://example');
    await client.timeseries.deleteSeries('cpu.usage', {
      tags: { host: 'a' },
      start_time: '2026-01-01T00:00:00.000Z',
    });
    expect(JSON.parse(String(call(fetchMock).init.body))).toEqual({
      metric: 'cpu.usage',
      tags: { host: 'a' },
      start_time: '2026-01-01T00:00:00.000Z',
    });
  });

  it('setRetention PUTs the wrapped policy body', async () => {
    const fetchMock = install({ metric: 'cpu.usage', updated: true });
    const client = new RestClient('https://example');
    await client.timeseries.setRetention('cpu.usage', { duration_seconds: 86400 });
    const { url, init } = call(fetchMock);
    expect(init.method).toBe('PUT');
    expect(url.endsWith('/api/v1/timeseries/retention/cpu.usage')).toBe(true);
    expect(JSON.parse(String(init.body))).toEqual({ policy: { duration_seconds: 86400 } });
  });

  it('getRetention returns the policy object', async () => {
    const policy = { duration_seconds: 604800, resolution_seconds: 60, aggregation: 'avg' };
    const fetchMock = install({ metric: 'cpu.usage', policy, timestamp: '2026-01-01T00:00:00Z' });
    const client = new RestClient('https://example');
    const got = await client.timeseries.getRetention('cpu.usage');
    const { url, init } = call(fetchMock);
    expect(init.method ?? 'GET').toBe('GET');
    expect(url.endsWith('/api/v1/timeseries/retention/cpu.usage')).toBe(true);
    expect(got).toEqual(policy);
  });

  it('getRetention returns null when no policy is set', async () => {
    install({ metric: 'cpu.usage', policy: null });
    const client = new RestClient('https://example');
    expect(await client.timeseries.getRetention('cpu.usage')).toBeNull();
  });
});
