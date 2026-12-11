// Copyright (c) 2025 Jeremy Hahn
// Copyright (c) 2025 Automate The Things, LLC
//
// This file is part of go-quicbaas.
//
// Tests for RestCryptoClient.sign: the RSA-PSS padding fields reach the
// POST body of /api/v1/crypto/sign/{name}, and are absent when not set.

import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest';
import { RestClient } from '../src/rest.js';

// makeFetch replies to the sign call; padding and pssSaltLength are the
// confirmation fields of the reply (omitted when undefined, as a server that
// predates them does).
function makeFetch(
  timestamp: number | string = 0,
  padding?: string,
  pssSaltLength?: number,
): ReturnType<typeof vi.fn> {
  return vi.fn(async () =>
    new Response(
      JSON.stringify({
        key_id: 'k1',
        key_version: 1,
        signature: 'c2ln',
        hash_algorithm: 'SHA256',
        timestamp,
        padding,
        pss_salt_length: pssSaltLength,
      }),
      {
        status: 200,
        headers: { 'content-type': 'application/json' },
      },
    ),
  );
}

function sentBody(fetchMock: ReturnType<typeof vi.fn>): Record<string, unknown> {
  expect(fetchMock).toHaveBeenCalledTimes(1);
  const [url, init] = fetchMock.mock.calls[0] as [string, RequestInit];
  expect(String(url)).toContain('/api/v1/crypto/sign/k1');
  expect(init.method).toBe('POST');
  return JSON.parse(String(init.body)) as Record<string, unknown>;
}

describe('RestCryptoClient.sign', () => {
  let originalFetch: typeof globalThis.fetch;

  beforeEach(() => {
    originalFetch = globalThis.fetch;
  });

  afterEach(() => {
    globalThis.fetch = originalFetch;
  });

  it('sends the RSA-PSS padding fields', async () => {
    const fetchMock = makeFetch(0, 'PSS', 32);
    globalThis.fetch = fetchMock as unknown as typeof globalThis.fetch;
    const client = new RestClient('https://example');

    await client.crypto.sign({
      key_name: 'k1',
      message: 'bWVzc2FnZQ==',
      hash_algorithm: 'SHA256',
      padding: 'PSS',
      pss_salt_length: 32,
      mgf1_hash: 'SHA256',
    });

    const body = sentBody(fetchMock);
    expect(body.padding).toBe('PSS');
    expect(body.pss_salt_length).toBe(32);
    expect(body.mgf1_hash).toBe('SHA256');
  });

  it('returns a PSS reply that confirms PSS and the salt', async () => {
    globalThis.fetch = makeFetch(0, 'PSS', 32) as unknown as typeof globalThis.fetch;
    const client = new RestClient('https://example');

    const resp = await client.crypto.sign({
      key_name: 'k1',
      message: 'bWVzc2FnZQ==',
      padding: 'PSS',
      pss_salt_length: 32,
    });

    expect(resp.signature).toBe('c2ln');
    expect(resp.padding).toBe('PSS');
    expect(resp.pss_salt_length).toBe(32);
  });

  it('accepts a confirmed PSS reply with the default salt', async () => {
    globalThis.fetch = makeFetch(0, 'PSS', 0) as unknown as typeof globalThis.fetch;
    const client = new RestClient('https://example');

    const resp = await client.crypto.sign({ key_name: 'k1', message: 'bWVzc2FnZQ==', padding: 'PSS' });

    expect(resp.padding).toBe('PSS');
  });

  it('refuses a legacy reply (no padding) for a PSS request', async () => {
    globalThis.fetch = makeFetch() as unknown as typeof globalThis.fetch;
    const client = new RestClient('https://example');

    await expect(
      client.crypto.sign({ key_name: 'k1', message: 'bWVzc2FnZQ==', padding: 'PSS', pss_salt_length: 32 }),
    ).rejects.toThrow('server did not confirm RSA-PSS');
  });

  it('refuses a PKCS#1 v1.5 reply for a PSS request', async () => {
    globalThis.fetch = makeFetch(0, 'PKCS1V15', 0) as unknown as typeof globalThis.fetch;
    const client = new RestClient('https://example');

    await expect(
      client.crypto.sign({ key_name: 'k1', message: 'bWVzc2FnZQ==', padding: 'PSS' }),
    ).rejects.toThrow('server did not confirm RSA-PSS');
  });

  it('refuses a PSS reply with another salt', async () => {
    globalThis.fetch = makeFetch(0, 'PSS', 20) as unknown as typeof globalThis.fetch;
    const client = new RestClient('https://example');

    await expect(
      client.crypto.sign({ key_name: 'k1', message: 'bWVzc2FnZQ==', padding: 'PSS', pss_salt_length: 32 }),
    ).rejects.toThrow('server did not confirm RSA-PSS');
  });

  it('accepts a legacy reply for a non-PSS request', async () => {
    globalThis.fetch = makeFetch() as unknown as typeof globalThis.fetch;
    const client = new RestClient('https://example');

    const resp = await client.crypto.sign({ key_name: 'k1', message: 'bWVzc2FnZQ==', padding: 'PKCS1V15' });

    expect(resp.signature).toBe('c2ln');
    expect(resp.padding).toBeUndefined();
  });

  it('omits padding when it is not set', async () => {
    const fetchMock = makeFetch();
    globalThis.fetch = fetchMock as unknown as typeof globalThis.fetch;
    const client = new RestClient('https://example');

    await client.crypto.sign({ key_name: 'k1', message: 'bWVzc2FnZQ==' });

    const body = sentBody(fetchMock);
    expect('padding' in body).toBe(false);
    expect('pss_salt_length' in body).toBe(false);
    expect('mgf1_hash' in body).toBe(false);
  });

  it('reads the RFC 3339 timestamp the REST API sends', async () => {
    globalThis.fetch = makeFetch('2026-12-04T13:20:00Z') as unknown as typeof globalThis.fetch;
    const client = new RestClient('https://example');

    const resp = await client.crypto.sign({ key_name: 'k1', message: 'bWVzc2FnZQ==' });

    expect(resp.timestamp).toBe('2026-12-04T13:20:00.000Z');
  });

  it('still reads a Unix-seconds timestamp', async () => {
    globalThis.fetch = makeFetch(1700000000) as unknown as typeof globalThis.fetch;
    const client = new RestClient('https://example');

    const resp = await client.crypto.sign({ key_name: 'k1', message: 'bWVzc2FnZQ==' });

    expect(resp.timestamp).toBe('2023-11-14T22:13:20.000Z');
  });

  it('returns an empty timestamp for an unparseable string', async () => {
    globalThis.fetch = makeFetch('not a time') as unknown as typeof globalThis.fetch;
    const client = new RestClient('https://example');

    const resp = await client.crypto.sign({ key_name: 'k1', message: 'bWVzc2FnZQ==' });

    expect(resp.timestamp).toBe('');
  });
});
