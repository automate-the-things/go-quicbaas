// Copyright (c) 2025 Jeremy Hahn
// Copyright (c) 2025 Automate The Things, LLC
//
// Tests for the BarrierClient REST surface (Phase 8 unification).
//
// The QuicBaaS daemon mounts the barrier endpoints under /api/v1/barrier;
// these tests stub global fetch and verify routing, request bodies, and
// response shapes for each method.

import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest';
import { RestBarrierClient, RestClient } from '../src/rest';
import { QuicBarrierClient } from '../src/quic';
import { GrpcWebBarrierClient, GrpcWebNotImplementedError } from '../src/grpc_web';
import { APIError, BarrierShareRequiresTLSError, McpError, SOPINRequiresTLSError, TransportNotSupportedError } from '../src/errors';
import { createBarrierClient } from '../src/factory';
import { McpBarrierClient, McpClient } from '../src/mcp';
import { jsonReply, scriptServer, toolCalls, toolText } from './mcp_server';

// ---------------------------------------------------------------------------
// Test helpers
// ---------------------------------------------------------------------------

function jsonResponse(body: unknown, status = 200): Response {
  return new Response(JSON.stringify(body), {
    status,
    headers: { 'Content-Type': 'application/json' },
  });
}

function noContentResponse(): Response {
  return new Response(null, { status: 204 });
}

function errorResponse(status: number, message = 'error'): Response {
  return new Response(JSON.stringify({ error: message }), {
    status,
    headers: { 'Content-Type': 'application/json' },
  });
}

// ---------------------------------------------------------------------------
// Setup
// ---------------------------------------------------------------------------

const originalFetch = globalThis.fetch;
let fetchMock: ReturnType<typeof vi.fn>;

beforeEach(() => {
  fetchMock = vi.fn();
  globalThis.fetch = fetchMock as unknown as typeof fetch;
});

afterEach(() => {
  globalThis.fetch = originalFetch;
});

// =============================================================================
// status — simple GET, returns BarrierStatusResponse
// =============================================================================

describe('RestBarrierClient.status', () => {
  it('returns the barrier status when the daemon is sealed', async () => {
    fetchMock.mockResolvedValue(
      jsonResponse({
        sealed: true,
        strategy: 'shamir',
        hardware_backed: false,
      }),
    );

    const client = new RestClient('http://localhost');
    const status = await client.barrier.status();

    expect(status.sealed).toBe(true);
    expect(status.strategy).toBe('shamir');
    expect(status.hardware_backed).toBe(false);

    const [url, init] = fetchMock.mock.calls[0];
    expect(url).toBe('http://localhost/api/v1/barrier/status');
    // GET requests don't carry an explicit method.
    expect(init.method).toBeUndefined();
  });

  it('returns the barrier status with initialized_at when unsealed', async () => {
    fetchMock.mockResolvedValue(
      jsonResponse({
        sealed: false,
        strategy: 'passphrase',
        hardware_backed: true,
        initialized_at: '2026-04-30T12:00:00Z',
      }),
    );

    const client = new RestClient('http://localhost');
    const status = await client.barrier.status();

    expect(status.sealed).toBe(false);
    expect(status.hardware_backed).toBe(true);
    expect(status.initialized_at).toBe('2026-04-30T12:00:00Z');
  });

  it('throws APIError on 503 sealed-window response', async () => {
    fetchMock.mockResolvedValue(errorResponse(503, 'barrier sealed'));

    const client = new RestClient('http://localhost');
    await expect(client.barrier.status()).rejects.toBeInstanceOf(APIError);
  });
});

// =============================================================================
// initialize / unseal / seal — passphrase strategy
// =============================================================================

describe('RestBarrierClient passphrase strategy', () => {
  it('initialises the barrier with a passphrase', async () => {
    fetchMock.mockResolvedValue(noContentResponse());

    const client = new RestClient('http://localhost');
    await client.barrier.initialize({ secret: new TextEncoder().encode('topsecret') });

    const [url, init] = fetchMock.mock.calls[0];
    expect(url).toBe('http://localhost/api/v1/barrier/initialize');
    expect(init.method).toBe('POST');
    expect(JSON.parse(init.body as string)).toEqual({ secret: 'dG9wc2VjcmV0' });
  });

  it('unseals the barrier with a passphrase', async () => {
    fetchMock.mockResolvedValue(noContentResponse());

    const client = new RestClient('http://localhost');
    await client.barrier.unseal({ secret: new TextEncoder().encode('topsecret') });

    const [url, init] = fetchMock.mock.calls[0];
    expect(url).toBe('http://localhost/api/v1/barrier/unseal');
    expect(init.method).toBe('POST');
    expect(JSON.parse(init.body as string)).toEqual({ secret: 'dG9wc2VjcmV0' });
  });

  it('seals the barrier', async () => {
    fetchMock.mockResolvedValue(noContentResponse());

    const client = new RestClient('http://localhost');
    await client.barrier.seal();

    const [url, init] = fetchMock.mock.calls[0];
    expect(url).toBe('http://localhost/api/v1/barrier/seal');
    expect(init.method).toBe('POST');
    expect(JSON.parse(init.body as string)).toEqual({});
  });

  it('seal sends the SO PIN as so_pin over https', async () => {
    fetchMock.mockResolvedValue(noContentResponse());

    const client = new RestClient('https://node.example');
    await client.barrier.seal({ so_pin: 'so-pin-1234' });

    const [, init] = fetchMock.mock.calls[0];
    expect(JSON.parse(init.body as string)).toEqual({ so_pin: 'so-pin-1234' });
  });

  it('seal refuses to send an SO PIN over plaintext http, before any request', async () => {
    fetchMock.mockResolvedValue(noContentResponse());

    for (const base of ['http://node.example', 'http://localhost', 'http://127.0.0.1:8080']) {
      const client = new RestClient(base);
      const err = await client.barrier.seal({ so_pin: 'so-pin-1234' }).catch((e: unknown) => e);
      expect(err).toBeInstanceOf(SOPINRequiresTLSError);
      expect((err as SOPINRequiresTLSError).transport).toBe('rest');
      expect((err as Error).message).not.toContain('so-pin-1234');
    }
    expect(fetchMock).not.toHaveBeenCalled();
  });

  it('seal with an empty SO PIN still works over http', async () => {
    fetchMock.mockResolvedValue(noContentResponse());

    const client = new RestClient('http://localhost');
    await client.barrier.seal({ so_pin: '' });

    expect(fetchMock).toHaveBeenCalledTimes(1);
  });

  it('seal surfaces the server refusing a wrong SO PIN', async () => {
    fetchMock.mockResolvedValue(errorResponse(403, 'SO PIN invalid'));

    const client = new RestClient('https://node.example');
    await expect(client.barrier.seal({ so_pin: 'wrong' })).rejects.toBeInstanceOf(APIError);
  });
});

// =============================================================================
// enableEncryption — go-qrdb wire mount POST /v1/barrier/enable-encryption
// =============================================================================

describe('RestBarrierClient.enableEncryption', () => {
  it('posts the canonical request and returns the migration acknowledgement', async () => {
    fetchMock.mockResolvedValue(jsonResponse({ status: 'migration_started', scope: 'tenant' }));

    const client = new RestClient('http://localhost');
    const resp = await client.barrier.enableEncryption({
      tenant_id: 't1',
      strategy: 'passphrase',
      mechanism: 'inplace',
      availability: 'quiesced',
      passphrase: new TextEncoder().encode('topsecret'),
    });

    expect(resp).toEqual({ status: 'migration_started', scope: 'tenant' });
    const [url, init] = fetchMock.mock.calls[0];
    expect(url).toBe('http://localhost/v1/barrier/enable-encryption');
    expect(init.method).toBe('POST');
    expect(JSON.parse(init.body as string)).toEqual({
      tenant_id: 't1',
      strategy: 'passphrase',
      mechanism: 'inplace',
      availability: 'quiesced',
      passphrase: 'dG9wc2VjcmV0',
    });
  });

  it('sends no passphrase for a Shamir target', async () => {
    fetchMock.mockResolvedValue(jsonResponse({ status: 'migration_started', scope: 'system' }));

    const client = new RestClient('http://localhost');
    await client.barrier.enableEncryption({ strategy: 'shamir', shamir_threshold: 2, shamir_total: 3 });

    const [, init] = fetchMock.mock.calls[0];
    expect(JSON.parse(init.body as string)).toEqual({
      strategy: 'shamir',
      shamir_threshold: 2,
      shamir_total: 3,
    });
  });

  it('throws APIError when the server refuses the migration', async () => {
    fetchMock.mockResolvedValue(errorResponse(400, 'strategy is required'));

    const client = new RestClient('http://localhost');
    await expect(client.barrier.enableEncryption({ strategy: '' })).rejects.toBeInstanceOf(APIError);
  });

  it.each([
    ['grpc-web', { baseURL: 'http://localhost' }],
  ] as const)('is refused by the %s stub transport', async (transport, config) => {
    const barrier = await createBarrierClient(transport, config);
    await expect(barrier.enableEncryption({ strategy: 'shamir' })).rejects.toThrow(`${transport} transport`);
    expect(fetchMock).not.toHaveBeenCalled();
  });
});

// =============================================================================
// Shamir strategy — initialize, unseal, list, delete, verify
// =============================================================================

describe('RestBarrierClient credential bytes', () => {
  it('base64-encodes a credential that is not valid UTF-8', async () => {
    fetchMock.mockResolvedValue(noContentResponse());

    const client = new RestClient('http://localhost');
    await client.barrier.unseal({ secret: new Uint8Array([0x00, 0xff, 0xfe, 0x80]) });

    const [, init] = fetchMock.mock.calls[0];
    expect(JSON.parse(init.body as string)).toEqual({ secret: 'AP/+gA==' });
  });

  it('base64-encodes the tenant init passphrase and leaves the other fields alone', async () => {
    fetchMock.mockResolvedValue(noContentResponse());

    const client = new RestClient('http://localhost');
    await client.tenantBarrier.tenantBarrierInit('t1', {
      strategy: 'passphrase',
      passphrase: new TextEncoder().encode('topsecret'),
    });

    const [url, init] = fetchMock.mock.calls[0];
    expect(url).toBe('http://localhost/api/v1/tenants/t1/barrier/init');
    expect(JSON.parse(init.body as string)).toEqual({
      strategy: 'passphrase',
      passphrase: 'dG9wc2VjcmV0',
    });
  });

  it('omits the tenant init passphrase when none is given', async () => {
    fetchMock.mockResolvedValue(noContentResponse());

    const client = new RestClient('http://localhost');
    await client.tenantBarrier.tenantBarrierInit('t1', { strategy: 'none' });

    const [, init] = fetchMock.mock.calls[0];
    expect(JSON.parse(init.body as string)).toEqual({ strategy: 'none' });
  });

  it('base64-encodes the tenant unseal key', async () => {
    fetchMock.mockResolvedValue(noContentResponse());

    const client = new RestClient('http://localhost');
    await client.tenantBarrier.tenantBarrierUnseal('t1', new Uint8Array([0x00, 0xff, 0xfe, 0x80]));

    const [url, init] = fetchMock.mock.calls[0];
    expect(url).toBe('http://localhost/api/v1/tenants/t1/barrier/unseal');
    expect(JSON.parse(init.body as string)).toEqual({ key: 'AP/+gA==' });
  });
});

describe('RestBarrierClient Shamir strategy', () => {
  it('offers no system init-shamir verb (#1830)', () => {
    const client = new RestClient('http://localhost');
    expect((client.barrier as unknown as Record<string, unknown>).initializeShamir).toBeUndefined();
    expect(fetchMock).not.toHaveBeenCalled();
  });

  it('offers none of the removed share, rekey, recover and root-token verbs (#2833)', () => {
    const client = new RestClient('http://localhost');
    const barrier = client.barrier as unknown as Record<string, unknown>;
    for (const verb of ['unsealWithShare', 'unsealWithShares', 'rekey', 'recoverWithKeys', 'generateRootToken']) {
      expect(barrier[verb], verb).toBeUndefined();
    }
    expect(fetchMock).not.toHaveBeenCalled();
  });
});

// =============================================================================
// Holder quorum
// =============================================================================

describe('RestBarrierClient holder quorum', () => {
  const base = 'https://node.example';
  const submission = {
    domain: 'unseal',
    op: 'unseal',
    username: 'officer-1',
    challenge_id: 'challenge-1',
    factor: 'piv',
    response: new Uint8Array([0x01, 0xff, 0x80]),
    share: new Uint8Array([0x00, 0xfe, 0xff]),
  } as const;
  const wireSubmission = { ...submission, response: 'Af+A', share: 'AP7/' };
  const progress = { domain: 'unseal', op: 'unseal', required: 3, submitted: 1, complete: false };

  it('begin posts the given fields and returns the challenge', async () => {
    const challenge = {
      challenge_id: 'challenge-1',
      domain: 'unseal',
      op: 'unseal',
      username: 'officer-1',
      factor: 'piv',
      nonce: 'AP7/',
      method_data: { slot: '9a' },
      expires_at: '2026-04-30T12:00:00Z',
    };
    fetchMock.mockResolvedValue(jsonResponse(challenge));

    const client = new RestClient(base);
    const got = await client.barrier.quorumBegin({ domain: 'unseal', op: 'unseal', username: 'officer-1' });

    expect(got).toEqual(challenge);
    expect(fetchMock).toHaveBeenCalledTimes(1);
    const [url, init] = fetchMock.mock.calls[0];
    expect(url).toBe('https://node.example/v1/barrier/quorum/begin');
    expect(init.method).toBe('POST');
    expect(JSON.parse(init.body as string)).toEqual({ domain: 'unseal', op: 'unseal', username: 'officer-1' });
  });

  it('begin sends the factor when one is named', async () => {
    fetchMock.mockResolvedValue(jsonResponse({}));
    const req = { domain: 'recovery', op: 'recover', username: 'officer-1', factor: 'piv' } as const;

    await new RestClient(base).barrier.quorumBegin(req);

    const [, init] = fetchMock.mock.calls[0];
    expect(JSON.parse(init.body as string)).toEqual(req);
  });

  it('submit posts the response and the share as base64', async () => {
    fetchMock.mockResolvedValue(jsonResponse(progress));

    const outcome = await new RestClient(base).barrier.quorumSubmit(submission);

    expect(outcome).toEqual(progress);
    expect(fetchMock).toHaveBeenCalledTimes(1);
    const [url, init] = fetchMock.mock.calls[0];
    expect(url).toBe('https://node.example/v1/barrier/quorum/submit');
    expect(init.method).toBe('POST');
    expect(JSON.parse(init.body as string)).toEqual(wireSubmission);
  });

  it('submit sends the response metadata when given', async () => {
    fetchMock.mockResolvedValue(jsonResponse(progress));

    await new RestClient(base).barrier.quorumSubmit({ ...submission, response_metadata: { alg: 'ES256' } });

    const [, init] = fetchMock.mock.calls[0];
    expect(JSON.parse(init.body as string)).toEqual({ ...wireSubmission, response_metadata: { alg: 'ES256' } });
  });

  it('a completed root-token round returns the token and its time', async () => {
    fetchMock.mockResolvedValue(
      jsonResponse({
        domain: 'unseal',
        op: 'root-token',
        required: 2,
        submitted: 2,
        complete: true,
        root_token: 'root-deadbeef',
        root_token_created_at: '2026-04-30T12:00:00Z',
      }),
    );

    const outcome = await new RestClient(base).barrier.quorumSubmit({ ...submission, op: 'root-token' });

    expect(outcome.complete).toBe(true);
    expect(outcome.root_token).toBe('root-deadbeef');
    expect(outcome.root_token_created_at).toBe('2026-04-30T12:00:00Z');
  });

  it('a completed rekey round returns the counts of the new split', async () => {
    fetchMock.mockResolvedValue(
      jsonResponse({
        domain: 'unseal',
        op: 'rekey',
        required: 2,
        submitted: 2,
        complete: true,
        threshold: 3,
        total_shares: 5,
        share_count: 4,
      }),
    );

    const outcome = await new RestClient(base).barrier.quorumSubmit({ ...submission, op: 'rekey' });

    expect(outcome.threshold).toBe(3);
    expect(outcome.total_shares).toBe(5);
    expect(outcome.share_count).toBe(4);
  });

  it('submit refuses to send a share over plaintext http, before any request', async () => {
    fetchMock.mockResolvedValue(jsonResponse(progress));
    const share = new TextEncoder().encode('share-secret-1');

    for (const plain of ['http://node.example', 'http://localhost', 'http://127.0.0.1:8080']) {
      const err = await new RestClient(plain).barrier.quorumSubmit({ ...submission, share }).catch((e: unknown) => e);
      expect(err).toBeInstanceOf(BarrierShareRequiresTLSError);
      expect((err as BarrierShareRequiresTLSError).transport).toBe('rest');
      expect((err as Error).message).not.toContain('share-secret-1');
      expect((err as Error).message).not.toContain(btoa('share-secret-1'));
    }
    expect(fetchMock).not.toHaveBeenCalled();
  });

  it('the QUIC and gRPC-Web clients refuse both calls', async () => {
    const begin = { domain: 'unseal', op: 'unseal', username: 'officer-1' } as const;

    await expect(new QuicBarrierClient().quorumBegin(begin)).rejects.toBeInstanceOf(TransportNotSupportedError);
    await expect(new QuicBarrierClient().quorumSubmit(submission)).rejects.toBeInstanceOf(TransportNotSupportedError);
    await expect(new GrpcWebBarrierClient().quorumBegin(begin)).rejects.toBeInstanceOf(GrpcWebNotImplementedError);
    await expect(new GrpcWebBarrierClient().quorumSubmit(submission)).rejects.toBeInstanceOf(GrpcWebNotImplementedError);
    expect(fetchMock).not.toHaveBeenCalled();
  });
});

// =============================================================================
// Recovery keys
// =============================================================================

describe('RestBarrierClient operator flows', () => {
  it('generates recovery keys', async () => {
    fetchMock.mockResolvedValue(
      jsonResponse({
        threshold: 2,
        total: 3,
        share_count: 3,
      }),
    );

    const client = new RestClient('http://localhost');
    const result = await client.barrier.generateRecoveryKeys({ threshold: 2, total: 3 });

    expect(result.share_count).toBe(3);
    expect(result).not.toHaveProperty('keys');
    expect(result.total).toBe(3);

    const [url] = fetchMock.mock.calls[0];
    expect(url).toBe('http://localhost/api/v1/barrier/recovery/generate');
  });

  it('generateRecoveryKeys sends the SO PIN in the body', async () => {
    fetchMock.mockResolvedValue(jsonResponse({ threshold: 2, total: 3, share_count: 3 }));

    const client = new RestClient('https://node.example');
    await client.barrier.generateRecoveryKeys({ threshold: 2, total: 3, so_pin: 'so-pin-1234' });

    const [url, init] = fetchMock.mock.calls[0];
    expect(url).toBe('https://node.example/api/v1/barrier/recovery/generate');
    expect(JSON.parse(init.body as string)).toEqual({ threshold: 2, total: 3, so_pin: 'so-pin-1234' });
  });

  it('deletes recovery keys', async () => {
    fetchMock.mockResolvedValue(noContentResponse());

    const client = new RestClient('http://localhost');
    await client.barrier.deleteRecoveryKeys();

    const [url, init] = fetchMock.mock.calls[0];
    expect(url).toBe('http://localhost/api/v1/barrier/recovery');
    expect(init.method).toBe('DELETE');
  });

  it('reports recovery key status', async () => {
    fetchMock.mockResolvedValue(jsonResponse({ has_keys: true }));

    const client = new RestClient('http://localhost');
    const status = await client.barrier.recoveryStatus();

    expect(status.has_keys).toBe(true);

    const [url] = fetchMock.mock.calls[0];
    expect(url).toBe('http://localhost/api/v1/barrier/recovery/status');
  });
});

// =============================================================================
// Auth header propagation
// =============================================================================

describe('RestBarrierClient auth headers', () => {
  it('attaches a bearer token when configured', async () => {
    fetchMock.mockResolvedValue(
      jsonResponse({ sealed: true, strategy: 'shamir', hardware_backed: false }),
    );

    const client = new RestClient('http://localhost', { token: 'abc123' });
    await client.barrier.status();

    const [, init] = fetchMock.mock.calls[0];
    const headers = init.headers as Record<string, string>;
    expect(headers['Authorization']).toBe('Bearer abc123');
  });

  it('attaches X-Tenant-ID when tenantID is configured', async () => {
    fetchMock.mockResolvedValue(
      jsonResponse({ sealed: false, strategy: 'shamir', hardware_backed: false }),
    );

    const client = new RestClient('http://localhost', { tenantID: 'tenant-x' });
    await client.barrier.status();

    const [, init] = fetchMock.mock.calls[0];
    const headers = init.headers as Record<string, string>;
    expect(headers['X-Tenant-ID']).toBe('tenant-x');
  });
});

// =============================================================================
// McpBarrierClient.seal forwards the SO PIN as the so_pin tool argument
// =============================================================================

describe('McpBarrierClient.seal', () => {
  const endpoint = 'http://node.example:8081/mcp';
  const tlsEndpoint = 'https://node.example:8081/mcp';

  it('calls qrdb_barrier_seal with the SO PIN over https', async () => {
    scriptServer(fetchMock, (msg) => jsonReply(toolText(msg.id as number, { status: 'sealed' })));

    await new McpClient(tlsEndpoint).barrier.seal({ so_pin: 'so-pin-1234' });

    const calls = toolCalls(fetchMock);
    expect(calls).toHaveLength(1);
    expect(calls[0].params?.name).toBe('qrdb_barrier_seal');
    expect(calls[0].params?.arguments).toEqual({ so_pin: 'so-pin-1234' });
  });

  it('sends no so_pin when none is given', async () => {
    scriptServer(fetchMock, (msg) => jsonReply(toolText(msg.id as number, { status: 'sealed' })));

    await new McpClient(endpoint).barrier.seal();

    expect(toolCalls(fetchMock)[0].params?.arguments).toEqual({});
  });

  it('sends no so_pin for an empty PIN over http', async () => {
    scriptServer(fetchMock, (msg) => jsonReply(toolText(msg.id as number, { status: 'sealed' })));

    await new McpClient(endpoint).barrier.seal({ so_pin: '' });

    expect(toolCalls(fetchMock)[0].params?.arguments).toEqual({});
  });

  it('refuses to send an SO PIN over plaintext http, before any request', async () => {
    scriptServer(fetchMock, (msg) => jsonReply(toolText(msg.id as number, { status: 'sealed' })));

    for (const url of [endpoint, 'http://localhost:8081/mcp']) {
      const err = await new McpClient(url).barrier.seal({ so_pin: 'so-pin-1234' }).catch((e: unknown) => e);
      expect(err).toBeInstanceOf(SOPINRequiresTLSError);
      expect((err as SOPINRequiresTLSError).transport).toBe('mcp');
    }
    expect(fetchMock).not.toHaveBeenCalled();
  });

  it('surfaces the server refusing a wrong SO PIN', async () => {
    scriptServer(fetchMock, (msg) =>
      jsonReply({ jsonrpc: '2.0', id: msg.id, result: { isError: true, content: [{ type: 'text', text: 'SO PIN invalid' }] } }),
    );

    await expect(new McpClient(tlsEndpoint).barrier.seal({ so_pin: 'wrong' })).rejects.toBeInstanceOf(McpError);
  });
});

// =============================================================================
// The never-served Shamir share verbs are gone from every transport (#1650 R6)
// =============================================================================

describe('BarrierClient share-management verbs', () => {
  const removed = ['listShares', 'deleteShare', 'deleteAllShares', 'verifyShare'];
  const clients = {
    rest: RestBarrierClient,
    mcp: McpBarrierClient,
    quic: QuicBarrierClient,
    grpc_web: GrpcWebBarrierClient,
  };

  for (const [transport, cls] of Object.entries(clients)) {
    it(`${transport} barrier client has none of the removed share verbs`, () => {
      for (const verb of removed) {
        expect(verb in cls.prototype, `${transport}: ${verb}`).toBe(false);
      }
    });
  }
});
