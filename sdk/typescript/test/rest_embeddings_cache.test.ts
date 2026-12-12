// Copyright (c) 2025 Jeremy Hahn
// Copyright (c) 2025 Automate The Things, LLC
//
// This file is part of go-quicbaas.
//
// Tests for the embedding cache and provider-details REST methods (#3016):
//   getCacheStats → GET    /api/v1/embedding/cache/stats
//   clearCache    → DELETE /api/v1/embedding/cache
//   getProvider   → GET    /api/v1/embedding/providers/{provider}

import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest';
import { RestClient } from '../src/rest';
import { APIError } from '../src/errors';

function makeResponse(body: unknown, status = 200): Response {
  return new Response(JSON.stringify(body), {
    status,
    headers: { 'Content-Type': 'application/json' },
  });
}

function makeErrorResponse(status: number, message = 'error'): Response {
  return new Response(JSON.stringify({ error: message }), { status });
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

describe('RestEmbeddingsClient.getCacheStats', () => {
  it('sends GET to /api/v1/embedding/cache/stats and returns the stats', async () => {
    const body = {
      enabled: true,
      size: 12450,
      capacity: 50000,
      hits: 873,
      misses: 127,
      hit_rate: 0.873,
      evictions: 4,
      memory_bytes: 1048576,
      compression_enabled: false,
      timestamp: '2026-12-03T00:00:00Z',
    };
    fetchMock.mockResolvedValue(makeResponse(body));

    const client = new RestClient('http://localhost');
    const result = await client.embeddings.getCacheStats();

    expect(result.size).toBe(12450);
    expect(result.hit_rate).toBe(0.873);
    expect(result.memory_bytes).toBe(1048576);

    const [url, init] = fetchMock.mock.calls[0];
    expect(url).toBe('http://localhost/api/v1/embedding/cache/stats');
    expect(init.method ?? 'GET').toBe('GET');
    expect(init.body).toBeUndefined();
  });

  it('throws APIError with status 503 when the embedding service is not configured', async () => {
    fetchMock.mockResolvedValue(makeErrorResponse(503, 'embedding service not configured'));
    const client = new RestClient('http://localhost');

    const err = await client.embeddings.getCacheStats().catch((e: unknown) => e);
    expect(err).toBeInstanceOf(APIError);
    expect((err as APIError).status).toBe(503);
  });
});

describe('RestEmbeddingsClient.clearCache', () => {
  it('sends DELETE to /api/v1/embedding/cache with the request body', async () => {
    const body = { entries_cleared: 42, timestamp: '2026-12-03T00:00:00Z' };
    fetchMock.mockResolvedValue(makeResponse(body));

    const client = new RestClient('http://localhost');
    const result = await client.embeddings.clearCache({ all: true });

    expect(result.entries_cleared).toBe(42);
    const [url, init] = fetchMock.mock.calls[0];
    expect(url).toBe('http://localhost/api/v1/embedding/cache');
    expect(init.method).toBe('DELETE');
    expect(init.body).toBe('{"all":true}');
  });

  it('sends an empty JSON object when no request is given', async () => {
    fetchMock.mockResolvedValue(makeResponse({ entries_cleared: 0, timestamp: 't' }));

    const client = new RestClient('http://localhost');
    await client.embeddings.clearCache();

    const [, init] = fetchMock.mock.calls[0];
    expect(init.method).toBe('DELETE');
    expect(init.body).toBe('{}');
  });
});

describe('RestEmbeddingsClient.getProvider', () => {
  it('sends GET to /api/v1/embedding/providers/{provider} and URL-encodes the name', async () => {
    const body = {
      name: 'my provider',
      type: 'openai',
      model: 'text-embedding-ada-002',
      dimensions: 1536,
      max_tokens: 8191,
      max_batch_size: 100,
      status: 'available',
      api_url: 'https://api.openai.com/v1',
      rate_limit_per_minute: 3000,
      is_default: false,
      success_count: 10,
      error_count: 1,
      timeout: '30s',
      avg_latency: '120ms',
      timestamp: '2026-12-03T00:00:00Z',
    };
    fetchMock.mockResolvedValue(makeResponse(body));

    const client = new RestClient('http://localhost');
    const result = await client.embeddings.getProvider('my provider');

    expect(result.timeout).toBe('30s');
    expect(result.avg_latency).toBe('120ms');
    const [url, init] = fetchMock.mock.calls[0];
    expect(url).toBe('http://localhost/api/v1/embedding/providers/my%20provider');
    expect(init.method ?? 'GET').toBe('GET');
  });
});
