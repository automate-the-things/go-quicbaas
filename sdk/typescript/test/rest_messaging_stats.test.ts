// Tests for RestMessagingClient subscribe, unsubscribe and stats calls
// (go-quicbaas#3017): URL, method and body of each call, and error mapping.

import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest';
import { RestClient } from '../src/rest';
import { APIError } from '../src/errors';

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

function lastCall(): { url: string; init: RequestInit } {
  const [url, init] = fetchMock.mock.calls[fetchMock.mock.calls.length - 1];
  return { url: String(url), init: (init ?? {}) as RequestInit };
}

describe('RestMessagingClient subscribe/unsubscribe/stats', () => {
  it('subscribe POSTs the request body to /api/v1/messaging/subscribe', async () => {
    const subscription = { id: 'sub-1', channel: 'orders', client_id: 'c1', created_at: 1777190253 };
    fetchMock.mockResolvedValue(makeResponse({ subscription, timestamp: 1 }, 201));
    const client = new RestClient('http://localhost');
    const req = { channel: 'orders', key_prefix: 'o/', event_types: ['PUT' as const], delta_mode: true };
    const result = await client.messaging.subscribe(req);
    const { url, init } = lastCall();
    expect(url).toBe('http://localhost/api/v1/messaging/subscribe');
    expect(init.method).toBe('POST');
    expect(JSON.parse(String(init.body))).toEqual(req);
    expect(result.subscription).toEqual(subscription);
  });

  it('unsubscribe DELETEs /api/v1/messaging/subscribe/{id} with the id encoded', async () => {
    fetchMock.mockResolvedValue(makeResponse({ subscription_id: 'a/b', unsubscribed: true, timestamp: 1 }));
    const client = new RestClient('http://localhost');
    const result = await client.messaging.unsubscribe('a/b');
    const { url, init } = lastCall();
    expect(url).toBe('http://localhost/api/v1/messaging/subscribe/a%2Fb');
    expect(init.method).toBe('DELETE');
    expect(result.unsubscribed).toBe(true);
  });

  it('getStats GETs /api/v1/messaging/stats', async () => {
    const stats = {
      total_channels: 2, total_subscriptions: 3, messages_published: 10, messages_delivered: 9,
      dedup_hits: 1, dropped_messages: 0, buffer_utilization: 0.25, timestamp: 1,
    };
    fetchMock.mockResolvedValue(makeResponse(stats));
    const client = new RestClient('http://localhost');
    const result = await client.messaging.getStats();
    const { url, init } = lastCall();
    expect(url).toBe('http://localhost/api/v1/messaging/stats');
    expect(init.method ?? 'GET').toBe('GET');
    expect(result).toEqual(stats);
  });

  it('getChannelStats GETs /api/v1/messaging/stats/{channel}', async () => {
    fetchMock.mockResolvedValue(makeResponse({ name: 'or ders', subscribers: 2, messages_published: 5, timestamp: 1 }));
    const client = new RestClient('http://localhost');
    const result = await client.messaging.getChannelStats('or ders');
    const { url, init } = lastCall();
    expect(url).toBe('http://localhost/api/v1/messaging/stats/or%20ders');
    expect(init.method ?? 'GET').toBe('GET');
    expect(result.subscribers).toBe(2);
  });

  it('getDedupStats GETs /api/v1/messaging/dedup/stats/{channel} and defaults top_duplicates', async () => {
    fetchMock.mockResolvedValue(makeResponse({ channel: 'orders', total_messages: 4, total_duplicates: 1, timestamp: 1 }));
    const client = new RestClient('http://localhost');
    const result = await client.messaging.getDedupStats('orders');
    const { url, init } = lastCall();
    expect(url).toBe('http://localhost/api/v1/messaging/dedup/stats/orders');
    expect(init.method ?? 'GET').toBe('GET');
    expect(result.total_duplicates).toBe(1);
    expect(result.top_duplicates).toEqual([]);
  });

  it('getDedupStats rejects with APIError status 400 when dedup is not enabled', async () => {
    fetchMock.mockResolvedValue(makeResponse({ error: 'deduplication is not enabled' }, 400));
    const client = new RestClient('http://localhost');
    const err = await client.messaging.getDedupStats('orders').catch((e: unknown) => e);
    expect(err).toBeInstanceOf(APIError);
    expect((err as APIError).status).toBe(400);
    expect((err as APIError).message).toBe('deduplication is not enabled');
  });
});
