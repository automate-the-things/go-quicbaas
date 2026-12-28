// Copyright (c) 2026 Jeremy Hahn
// Copyright (c) 2026 Automate The Things, LLC
//
// This file is part of go-quicbaas.
//
// Tests for RestClusterClient: the membership methods over go-qrdb's own
// routes and the migration methods; each asserts the URL, HTTP method and
// body sent.

import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest';
import { APIError, QuicBaaSError } from '../src/errors';
import { RestClient } from '../src/rest';

const originalFetch = globalThis.fetch;
let fetchMock: ReturnType<typeof vi.fn>;

beforeEach(() => {
  fetchMock = vi.fn();
  globalThis.fetch = fetchMock as unknown as typeof fetch;
});

afterEach(() => {
  globalThis.fetch = originalFetch;
});

function jsonResponse(status: number, body: unknown) {
  const text = JSON.stringify(body);
  return {
    ok: status >= 200 && status < 300,
    status,
    statusText: status === 403 ? 'Forbidden' : 'OK',
    json: async () => JSON.parse(text),
    text: async () => text,
  };
}

function lastCall(): { url: string; method: string; body: unknown } {
  const [url, init] = fetchMock.mock.calls[fetchMock.mock.calls.length - 1] as [
    string,
    { method?: string; body?: string },
  ];
  return { url, method: init.method ?? 'GET', body: init.body };
}

const base = 'http://localhost';
const now = '2026-11-12T00:00:00Z';

describe('RestClusterClient membership through go-qrdb routes', () => {
  it('status GETs /status and returns the node status', async () => {
    fetchMock.mockResolvedValue(
      jsonResponse(200, {
        node_id: 'node-1',
        raft_address: 'n1:7000',
        is_leader: true,
        leader_id: 1,
        shard_count: 1,
        is_draining: false,
        shards: [
          {
            shard_id: 1,
            replica_id: 1,
            leader_id: 1,
            term: 3,
            is_leader: true,
            is_observer: false,
            is_witness: false,
            nodes: { '1': 'n1:7000', '2': 'n2:7000' },
            health: 'healthy',
          },
        ],
      }),
    );
    const res = await new RestClient(base).cluster.status();
    expect(lastCall()).toEqual({ url: `${base}/status`, method: 'GET', body: undefined });
    expect(res.node_id).toBe('node-1');
    expect(res.shards[0].health).toBe('healthy');
    expect(Object.keys(res.shards[0].nodes)).toHaveLength(2);
  });

  it('status turns a null shards list into []', async () => {
    fetchMock.mockResolvedValue(
      jsonResponse(200, {
        node_id: 'node-1',
        raft_address: 'n1:7000',
        is_leader: false,
        leader_id: 0,
        shard_count: 0,
        is_draining: false,
        shards: null,
      }),
    );
    const res = await new RestClient(base).cluster.status();
    expect(res.shards).toEqual([]);
  });

  it('peers GETs /peers and turns null lists into []', async () => {
    fetchMock.mockResolvedValue(
      jsonResponse(200, {
        shards: [
          {
            shard_id: 1,
            leader_id: 2,
            peers: [
              { replica_id: 1, address: 'n1:7000', is_leader: false },
              { replica_id: 2, address: 'n2:7000', is_leader: true },
            ],
          },
          { shard_id: 2, leader_id: 0, peers: null },
        ],
      }),
    );
    const res = await new RestClient(base).cluster.peers();
    expect(lastCall()).toEqual({ url: `${base}/peers`, method: 'GET', body: undefined });
    expect(res.shards[0].peers.find((p) => p.is_leader)?.replica_id).toBe(2);
    expect(res.shards[1].peers).toEqual([]);
  });

  it('hands on an id above 2^53 exactly, as its decimal string', async () => {
    const id = '9007199254740993'; // 2^53 + 1
    const text = `{"shards":[{"shard_id":1,"leader_id":${id},"nodes":{"${id}":"n1:7000"},"peers":[{"replica_id":${id}}]}]}`;
    fetchMock.mockResolvedValue({ ok: true, status: 200, statusText: 'OK', text: async () => text });
    const peers = await new RestClient(base).cluster.peers();
    expect(peers.shards[0].leader_id).toBe(id);
    expect(peers.shards[0].peers[0].replica_id).toBe(id);
    const topology = await new RestClient(base).cluster.topology();
    expect(Object.keys(topology.shards[0].nodes)).toEqual([id]);
  });

  it('topology GETs /admin/topology', async () => {
    fetchMock.mockResolvedValue(
      jsonResponse(200, {
        node_id: 'node-1',
        raft_address: 'n1:7000',
        shard_count: 1,
        shards: [{ shard_id: 1, replica_id: 1, is_leader: true, leader_id: 1, nodes: { '1': 'n1:7000' } }],
      }),
    );
    const res = await new RestClient(base).cluster.topology();
    expect(lastCall()).toEqual({ url: `${base}/admin/topology`, method: 'GET', body: undefined });
    expect(res.shards[0].nodes['1']).toBe('n1:7000');
  });

  it('addMember POSTs the request to /membership/add', async () => {
    fetchMock.mockResolvedValue(jsonResponse(200, { status: 'ok' }));
    const req = { shard_id: 1, replica_id: 4, address: 'n4:7000', identity: 'spiffe://x/n4' };
    const res = await new RestClient(base).cluster.addMember(req);
    const call = lastCall();
    expect(call.url).toBe(`${base}/membership/add`);
    expect(call.method).toBe('POST');
    expect(JSON.parse(call.body as string)).toEqual(req);
    expect(res.status).toBe('ok');
  });

  it('removeMember POSTs the request to /membership/remove', async () => {
    fetchMock.mockResolvedValue(jsonResponse(200, { status: 'ok' }));
    const req = { shard_id: 1, replica_id: 4 };
    await new RestClient(base).cluster.removeMember(req);
    const call = lastCall();
    expect(call.url).toBe(`${base}/membership/remove`);
    expect(call.method).toBe('POST');
    expect(JSON.parse(call.body as string)).toEqual(req);
  });

  const changes: [string, () => Promise<unknown>][] = [
    [
      'addMember',
      () => new RestClient(base).cluster.addMember({ shard_id: 1, replica_id: 4, address: 'n4:7000' }),
    ],
    ['removeMember', () => new RestClient(base).cluster.removeMember({ shard_id: 1, replica_id: 4 })],
  ];

  it.each(changes)('%s resolves when the reply says ok', async (_name, call) => {
    fetchMock.mockResolvedValue(jsonResponse(200, { status: 'ok' }));
    await expect(call()).resolves.toEqual({ status: 'ok' });
  });

  it.each(changes)('%s throws a QuicBaaSError, not a 200 APIError, for any other status', async (name, call) => {
    fetchMock.mockResolvedValue(jsonResponse(200, { status: 'pending' }));
    const err = await call().catch((e: unknown) => e);
    expect(err).toBeInstanceOf(QuicBaaSError);
    expect(err).not.toBeInstanceOf(APIError);
    expect(err).not.toHaveProperty('status');
    expect((err as QuicBaaSError).message).toContain(`${name} did not happen`);
    expect((err as QuicBaaSError).message).toContain('status pending');

    fetchMock.mockResolvedValue(jsonResponse(200, { status: 'error', message: 'not the leader' }));
    await expect(call()).rejects.toThrow('not the leader');

    fetchMock.mockResolvedValue(jsonResponse(200, { error: 'shard is not hosted' }));
    await expect(call()).rejects.toThrow('shard is not hosted');
  });

  it.each(changes)('%s throws a QuicBaaSError, not a 200 APIError, for a missing reply', async (_name, call) => {
    for (const body of ['', 'null', '{}']) {
      fetchMock.mockResolvedValue({
        ok: true,
        status: 200,
        statusText: 'OK',
        json: async () => JSON.parse(body) as unknown,
        text: async () => body,
      });
      const err = await call().catch((e: unknown) => e);
      expect(err).toBeInstanceOf(QuicBaaSError);
      expect(err).not.toBeInstanceOf(APIError);
    }
  });

  const unsafe = 2 ** 53 + 2; // rounds already: 2^53 + 1 is not representable
  const unsafeChanges: [string, () => Promise<unknown>][] = [
    [
      'addMember shard_id',
      () => new RestClient(base).cluster.addMember({ shard_id: unsafe, replica_id: 4, address: 'n4:7000' }),
    ],
    [
      'addMember replica_id',
      () => new RestClient(base).cluster.addMember({ shard_id: 1, replica_id: unsafe, address: 'n4:7000' }),
    ],
    ['removeMember shard_id', () => new RestClient(base).cluster.removeMember({ shard_id: unsafe, replica_id: 4 })],
    ['removeMember replica_id', () => new RestClient(base).cluster.removeMember({ shard_id: 1, replica_id: unsafe })],
    ['removeMember fraction', () => new RestClient(base).cluster.removeMember({ shard_id: 1, replica_id: 1.5 })],
  ];

  it.each(unsafeChanges)('%s that is not a safe integer is refused before the request', async (_name, call) => {
    fetchMock.mockResolvedValue(jsonResponse(200, { status: 'ok' }));
    await expect(call()).rejects.toThrow('must be a safe integer');
    expect(fetchMock).not.toHaveBeenCalled();
  });

  it('status rejects with the status on a 403', async () => {
    fetchMock.mockResolvedValue(jsonResponse(403, { error: 'permission denied' }));
    await expect(new RestClient(base).cluster.status()).rejects.toMatchObject({ status: 403 });
  });
});

describe('RestClusterClient migrations', () => {
  it('startMigration POSTs the request to /api/v1/cluster/migrate/', async () => {
    fetchMock.mockResolvedValue(
      jsonResponse(202, {
        operation_id: 'm1',
        status: 'running',
        source_shard_id: 1,
        target_shard_id: 2,
        estimated_time: 0,
        timestamp: now,
      }),
    );
    const req = { source_shard_id: 1, target_shard_id: 2, entity_types: ['users'] };
    const res = await new RestClient(base).cluster.startMigration(req);
    const call = lastCall();
    expect(call.url).toBe(`${base}/api/v1/cluster/migrate/`);
    expect(call.method).toBe('POST');
    expect(JSON.parse(call.body as string)).toEqual(req);
    expect(res.operation_id).toBe('m1');
  });

  it('migrationStatus GETs the status with an encoded operation_id', async () => {
    fetchMock.mockResolvedValue(
      jsonResponse(200, {
        operation_id: 'm 1',
        status: 'running',
        keys_processed: 3,
        bytes_processed: 9,
        percent_complete: 50,
        elapsed_time: 10,
        timestamp: now,
      }),
    );
    const res = await new RestClient(base).cluster.migrationStatus('m 1/&x');
    expect(lastCall()).toEqual({
      url: `${base}/api/v1/cluster/migrate/status?operation_id=m%201%2F%26x`,
      method: 'GET',
      body: undefined,
    });
    expect(res.keys_processed).toBe(3);
  });

  it('cancelMigration DELETEs /api/v1/cluster/migrate/ with an encoded operation_id', async () => {
    fetchMock.mockResolvedValue(
      jsonResponse(200, { operation_id: 'm 1', cancelled: true, message: 'cancelled', timestamp: now }),
    );
    const res = await new RestClient(base).cluster.cancelMigration('m 1/&x');
    expect(lastCall()).toEqual({
      url: `${base}/api/v1/cluster/migrate/?operation_id=m%201%2F%26x`,
      method: 'DELETE',
      body: undefined,
    });
    expect(res.cancelled).toBe(true);
  });

  it('rejects with the status on a 403', async () => {
    fetchMock.mockResolvedValue(jsonResponse(403, { error: 'permission denied' }));
    await expect(new RestClient(base).cluster.cancelMigration('m1')).rejects.toMatchObject({
      status: 403,
    });
  });
});
