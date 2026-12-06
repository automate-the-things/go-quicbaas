// Copyright (c) 2025 Jeremy Hahn
// Copyright (c) 2025 Automate The Things, LLC
//
// This file is part of go-quicbaas.
//
// Tests that the time-series query reaches the daemon under the wire names
// its handler decodes: start_time and end_time.

import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest';
import { RestClient } from '../src/rest';

function makeResponse(body: unknown, status = 200): Response {
  return new Response(JSON.stringify(body), {
    status,
    headers: { 'Content-Type': 'application/json' },
  });
}

const originalFetch = globalThis.fetch;
let fetchMock: ReturnType<typeof vi.fn>;

beforeEach(() => {
  fetchMock = vi.fn();
  globalThis.fetch = fetchMock as unknown as typeof fetch;
});

afterEach(() => {
  globalThis.fetch = originalFetch;
});

describe('RestTimeSeriesClient.query', () => {
  it('RestTimeSeriesClient.query sends start_time and end_time', async () => {
    fetchMock.mockResolvedValue(
      makeResponse({
        metric: 'm',
        points: [{ metric: 'm', timestamp: '2026-01-01T00:30:00Z', value: 1.5 }],
        timestamp: '2026-01-01T01:00:00Z',
      }),
    );

    const client = new RestClient('http://localhost');
    const result = await client.timeseries.query({
      metric: 'm',
      start: '2026-01-01T00:00:00.000Z',
      end: '2026-01-01T01:00:00.000Z',
      tags: { h: 'a' },
      limit: 5,
    });

    const [url, init] = fetchMock.mock.calls[0];
    expect(String(url)).toMatch(/\/api\/v1\/timeseries\/query$/);
    expect((init as RequestInit).method).toBe('POST');
    expect(JSON.parse((init as RequestInit).body as string)).toEqual({
      metric: 'm',
      start_time: '2026-01-01T00:00:00.000Z',
      end_time: '2026-01-01T01:00:00.000Z',
      tags: { h: 'a' },
      limit: 5,
    });
    expect(result.points).toHaveLength(1);
    expect(result.count).toBe(1);
  });

  it('leaves out start_time and end_time when no window is given', async () => {
    fetchMock.mockResolvedValue(makeResponse({ metric: 'm', points: [] }));

    const client = new RestClient('http://localhost');
    const result = await client.timeseries.query({ metric: 'm' });

    const [, init] = fetchMock.mock.calls[0];
    const body = JSON.parse((init as RequestInit).body as string);
    expect(body).not.toHaveProperty('start_time');
    expect(body).not.toHaveProperty('end_time');
    expect(body.metric).toBe('m');
    expect(result.count).toBe(0);
  });
});
