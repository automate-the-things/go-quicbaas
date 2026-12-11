// RestTimeSeriesClient.query: client.timeseries.query over POST /api/v1/timeseries/query.
//
// The server's TSQueryRequest names the range start_time and end_time; the
// SDK's TSQueryRequest uses the same names and sends them as given.

import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest';
import { RestClient } from '../src/rest.js';
import type { TSQueryRequest } from '../src/interfaces.js';

function makeFetch(body: unknown, status = 200) {
  return vi.fn(async (_url: string, _init?: RequestInit) =>
    new Response(JSON.stringify(body), {
      status,
      headers: { 'content-type': 'application/json' },
    }),
  );
}

function call(fetchMock: ReturnType<typeof makeFetch>, i = 0): { url: string; init: RequestInit } {
  const [url, init] = fetchMock.mock.calls[i] as [string, RequestInit];
  return { url: String(url), init: init ?? {} };
}

describe('RestTimeSeriesClient.query', () => {
  let originalFetch: typeof globalThis.fetch;

  beforeEach(() => {
    originalFetch = globalThis.fetch;
  });

  afterEach(() => {
    globalThis.fetch = originalFetch;
  });

  function client(fetchMock: ReturnType<typeof makeFetch>) {
    globalThis.fetch = fetchMock as unknown as typeof globalThis.fetch;
    return new RestClient('https://example').timeseries;
  }

  it('sends start_time and end_time on the wire', async () => {
    const f = makeFetch({ points: [], count: 0 });
    const resp = await client(f).query({
      metric: 'cpu',
      start_time: '2026-01-01T00:00:00Z',
      end_time: '2026-01-02T00:00:00Z',
      tags: { host: 'a' },
      limit: 5,
    });
    const { url, init } = call(f);
    expect(url.endsWith('/api/v1/timeseries/query')).toBe(true);
    expect(init.method).toBe('POST');
    expect(JSON.parse(String(init.body))).toEqual({
      metric: 'cpu',
      start_time: '2026-01-01T00:00:00Z',
      end_time: '2026-01-02T00:00:00Z',
      tags: { host: 'a' },
      limit: 5,
    });
    expect(resp).toEqual({ points: [], count: 0 });
  });

  it('sends only the metric when no range, tags or limit is given', async () => {
    const f = makeFetch({ points: [], count: 0 });
    await client(f).query({ metric: 'cpu' } as TSQueryRequest);
    const { url, init } = call(f);
    expect(url.endsWith('/api/v1/timeseries/query')).toBe(true);
    expect(init.method).toBe('POST');
    expect(JSON.parse(String(init.body))).toEqual({ metric: 'cpu' });
  });
});
