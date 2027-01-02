/**
 * ClusterClient Tests
 *
 * The client reaches go-qrdb's membership routes (/status, /peers,
 * /admin/topology, /membership/*, /admin/shards) on the node.
 */

import { ClusterClient, ShardHealth } from '../../src/clients/cluster.js';
import { ServerError, ValidationError } from '../../src/errors/index.js';

describe('ClusterClient', () => {
  let client;
  let mockTransport;

  beforeEach(() => {
    mockTransport = {
      get: jest.fn(),
      post: jest.fn(),
      put: jest.fn(),
      patch: jest.fn(),
      delete: jest.fn(),
    };
    client = new ClusterClient(mockTransport);
  });

  describe('constructor', () => {
    it('should create client with valid transport', () => {
      const c = new ClusterClient(mockTransport);
      expect(c).toBeInstanceOf(ClusterClient);
    });

    it('should throw ValidationError when transport is missing', () => {
      expect(() => new ClusterClient()).toThrow(ValidationError);
      expect(() => new ClusterClient(null)).toThrow(ValidationError);
      expect(() => new ClusterClient(undefined)).toThrow(ValidationError);
    });
  });

  describe('clusterStatus', () => {
    it('should GET /status and parse the node status', async () => {
      mockTransport.get.mockResolvedValueOnce({
        node_id: 'node-1',
        raft_address: '192.0.2.1:7000',
        is_leader: true,
        leader_id: 1,
        shard_count: 1,
        is_draining: false,
        shards: [
          {
            shard_id: 1,
            replica_id: 1,
            leader_id: 1,
            term: 4,
            is_leader: true,
            is_observer: false,
            is_witness: false,
            health: 'healthy',
            nodes: { 2: '192.0.2.2:7000', 1: '192.0.2.1:7000' },
          },
        ],
      });

      const result = await client.clusterStatus();

      expect(mockTransport.get).toHaveBeenCalledWith('/status');
      expect(result.nodeId).toBe('node-1');
      expect(result.raftAddress).toBe('192.0.2.1:7000');
      expect(result.isLeader).toBe(true);
      expect(result.leaderId).toBe(1);
      expect(result.shardCount).toBe(1);
      expect(result.isDraining).toBe(false);
      expect(result.shards[0]).toEqual({
        shardId: 1,
        replicaId: 1,
        leaderId: 1,
        term: 4,
        isLeader: true,
        isObserver: false,
        isWitness: false,
        health: ShardHealth.HEALTHY,
        members: [
          { replicaId: 1, address: '192.0.2.1:7000' },
          { replicaId: 2, address: '192.0.2.2:7000' },
        ],
      });
    });

    it('should default a null response and null shards', async () => {
      mockTransport.get.mockResolvedValueOnce(null);
      const empty = await client.clusterStatus();
      expect(empty).toEqual({
        nodeId: '',
        raftAddress: '',
        isLeader: false,
        leaderId: 0,
        shardCount: 0,
        isDraining: false,
        shards: [],
      });

      mockTransport.get.mockResolvedValueOnce({ node_id: 'n', shards: null });
      expect((await client.clusterStatus()).shards).toEqual([]);
    });

    it('should map an unknown health to UNKNOWN', async () => {
      mockTransport.get.mockResolvedValueOnce({
        shards: [{ shard_id: 1, health: 'exploded', nodes: null }],
      });

      const result = await client.clusterStatus();

      expect(result.shards[0].health).toBe(ShardHealth.UNKNOWN);
      expect(result.shards[0].members).toEqual([]);
    });

    it('should not call the removed QuicBaaS cluster status route', async () => {
      mockTransport.get.mockResolvedValueOnce({});
      await client.clusterStatus();
      expect(mockTransport.get).not.toHaveBeenCalledWith('/api/v1/cluster/status');
    });
  });

  describe('getPeers', () => {
    it('should GET /peers and parse members per shard', async () => {
      mockTransport.get.mockResolvedValueOnce({
        shards: [
          {
            shard_id: 1,
            leader_id: 2,
            peers: [
              { replica_id: 1, address: '192.0.2.1:7000', is_leader: false },
              { replica_id: 2, address: '192.0.2.2:7000', is_leader: true },
            ],
          },
          { shard_id: 2, leader_id: 0, peers: null },
        ],
      });

      const result = await client.getPeers();

      expect(mockTransport.get).toHaveBeenCalledWith('/peers');
      expect(result.shards[0].peers[1]).toEqual({
        replicaId: 2,
        address: '192.0.2.2:7000',
        isLeader: true,
      });
      expect(result.shards[1]).toEqual({ shardId: 2, leaderId: 0, peers: [] });
    });
  });

  describe('getTopology', () => {
    it('should GET /admin/topology and parse the shards', async () => {
      mockTransport.get.mockResolvedValueOnce({
        node_id: 'node-1',
        raft_address: '192.0.2.1:7000',
        shard_count: 1,
        shards: [
          { shard_id: 1, replica_id: 1, is_leader: false, leader_id: 3, nodes: { 3: '192.0.2.3:7000' } },
        ],
      });

      const result = await client.getTopology();

      expect(mockTransport.get).toHaveBeenCalledWith('/admin/topology');
      expect(result.shards[0]).toEqual({
        shardId: 1,
        replicaId: 1,
        isLeader: false,
        leaderId: 3,
        members: [{ replicaId: 3, address: '192.0.2.3:7000' }],
      });
    });
  });

  describe('getLeader', () => {
    const peers = {
      shards: [
        {
          shard_id: 1,
          leader_id: 2,
          peers: [
            { replica_id: 1, address: '192.0.2.1:7000', is_leader: false },
            { replica_id: 2, address: '192.0.2.2:7000', is_leader: true },
          ],
        },
        { shard_id: 3, leader_id: 0, peers: [] },
      ],
    };

    it('should read the leader of a shard from /peers', async () => {
      mockTransport.get.mockResolvedValueOnce(peers);

      const result = await client.getLeader(1);

      expect(mockTransport.get).toHaveBeenCalledWith('/peers');
      expect(result).toEqual({ shardId: 1, leaderId: 2, leaderAddress: '192.0.2.2:7000' });
    });

    it('should report no leader for a leaderless or unhosted shard', async () => {
      mockTransport.get.mockResolvedValueOnce(peers);
      expect(await client.getLeader(3)).toEqual({ shardId: 3, leaderId: 0, leaderAddress: '' });

      mockTransport.get.mockResolvedValueOnce(peers);
      expect(await client.getLeader(9)).toEqual({ shardId: 9, leaderId: 0, leaderAddress: '' });
    });

    it('should throw ValidationError for an invalid shardId', async () => {
      await expect(client.getLeader()).rejects.toThrow(ValidationError);
      await expect(client.getLeader(-1)).rejects.toThrow(ValidationError);
      await expect(client.getLeader(1.5)).rejects.toThrow(ValidationError);
      await expect(client.getLeader('1')).rejects.toThrow(ValidationError);
      expect(mockTransport.get).not.toHaveBeenCalled();
    });
  });

  describe('addNode', () => {
    it('should add node to shard successfully', async () => {
      mockTransport.post.mockResolvedValueOnce({ status: 'ok' });

      await client.addNode(1, 4, '192.0.2.4:5000');

      expect(mockTransport.post).toHaveBeenCalledWith('/membership/add', {
        shard_id: 1,
        replica_id: 4,
        address: '192.0.2.4:5000',
      });
    });

    it('should send the member identity when given', async () => {
      mockTransport.post.mockResolvedValueOnce({ status: 'ok' });

      await client.addNode(1, 4, '192.0.2.4:5000', 'spiffe://example.org/node/4');

      expect(mockTransport.post).toHaveBeenCalledWith('/membership/add', {
        shard_id: 1,
        replica_id: 4,
        address: '192.0.2.4:5000',
        identity: 'spiffe://example.org/node/4',
      });
    });

    it('should throw ValidationError when identity is empty', async () => {
      await expect(client.addNode(1, 4, '192.0.2.4:5000', '')).rejects.toThrow(ValidationError);
    });

    it('should throw ValidationError when shardId is missing', async () => {
      await expect(client.addNode(undefined, 4, '192.0.2.4:5000')).rejects.toThrow(ValidationError);
    });

    it('should throw ValidationError when shardId is negative', async () => {
      await expect(client.addNode(-1, 4, '192.0.2.4:5000')).rejects.toThrow(ValidationError);
    });

    it('should throw ValidationError when nodeId is missing', async () => {
      await expect(client.addNode(1, undefined, '192.0.2.4:5000')).rejects.toThrow(ValidationError);
    });

    it('should throw ValidationError when nodeId is not positive', async () => {
      await expect(client.addNode(1, 0, '192.0.2.4:5000')).rejects.toThrow(ValidationError);
      await expect(client.addNode(1, -1, '192.0.2.4:5000')).rejects.toThrow(ValidationError);
    });

    it('should throw ValidationError when address is missing', async () => {
      await expect(client.addNode(1, 4, undefined)).rejects.toThrow(ValidationError);
      await expect(client.addNode(1, 4, '')).rejects.toThrow(ValidationError);
      await expect(client.addNode(1, 4, null)).rejects.toThrow(ValidationError);
    });

    it('should throw ValidationError when address is not in host:port format', async () => {
      await expect(client.addNode(1, 4, 'invalid')).rejects.toThrow(ValidationError);
      await expect(client.addNode(1, 4, '192.0.2.4')).rejects.toThrow(ValidationError);
    });

    it('should throw ValidationError when address has empty host', async () => {
      await expect(client.addNode(1, 4, ':5000')).rejects.toThrow(ValidationError);
    });

    it('should throw ValidationError when address port is invalid', async () => {
      await expect(client.addNode(1, 4, '192.0.2.4:0')).rejects.toThrow(ValidationError);
      await expect(client.addNode(1, 4, '192.0.2.4:70000')).rejects.toThrow(ValidationError);
      await expect(client.addNode(1, 4, '192.0.2.4:abc')).rejects.toThrow(ValidationError);
    });

    it('should throw ValidationError when address has multiple colons', async () => {
      await expect(client.addNode(1, 4, '192.0.2.4:5000:extra')).rejects.toThrow(ValidationError);
    });
  });

  describe('removeNode', () => {
    it('should remove node from shard successfully', async () => {
      mockTransport.post.mockResolvedValueOnce({ status: 'ok' });

      await client.removeNode(1, 4);

      expect(mockTransport.post).toHaveBeenCalledWith('/membership/remove', {
        shard_id: 1,
        replica_id: 4,
      });
      expect(mockTransport.delete).not.toHaveBeenCalled();
    });

    it('should throw ValidationError when shardId is missing', async () => {
      await expect(client.removeNode(undefined, 4)).rejects.toThrow(ValidationError);
    });

    it('should throw ValidationError when shardId is negative', async () => {
      await expect(client.removeNode(-1, 4)).rejects.toThrow(ValidationError);
    });

    it('should throw ValidationError when nodeId is missing', async () => {
      await expect(client.removeNode(1, undefined)).rejects.toThrow(ValidationError);
    });

    it('should throw ValidationError when nodeId is not positive', async () => {
      await expect(client.removeNode(1, 0)).rejects.toThrow(ValidationError);
      await expect(client.removeNode(1, -1)).rejects.toThrow(ValidationError);
    });
  });

  describe('membership replies', () => {
    const calls = [
      ['addNode', () => client.addNode(1, 4, '192.0.2.4:5000')],
      ['removeNode', () => client.removeNode(1, 4)],
    ];

    it.each(calls)('%s should resolve when the reply says ok', async (_name, call) => {
      mockTransport.post.mockResolvedValueOnce({ status: 'ok' });
      await expect(call()).resolves.toBeUndefined();
    });

    it.each(calls)('%s should throw ServerError for any other status', async (name, call) => {
      mockTransport.post.mockResolvedValueOnce({ status: 'pending' });
      const pending = await call().catch((err) => err);
      expect(pending).toBeInstanceOf(ServerError);
      expect(pending.message).toContain(name);
      expect(pending.message).toContain('status pending');

      mockTransport.post.mockResolvedValueOnce({ status: 'error', message: 'not the leader' });
      await expect(call()).rejects.toThrow('not the leader');

      mockTransport.post.mockResolvedValueOnce({ error: 'shard is not hosted' });
      await expect(call()).rejects.toThrow('shard is not hosted');
    });

    it.each(calls)('%s should throw ServerError for a missing reply', async (_name, call) => {
      for (const reply of [null, undefined, {}]) {
        mockTransport.post.mockResolvedValueOnce(reply);
        await expect(call()).rejects.toThrow(ServerError);
      }
    });
  });

  describe('ids above 2^53 - 1', () => {
    const unsafeId = '9007199254740993'; // 2^53 + 1

    it('should refuse a member id it cannot represent, and name it', async () => {
      const shards = [{ shard_id: 1, replica_id: 1, leader_id: 1, nodes: { [unsafeId]: '192.0.2.1:7000' } }];

      mockTransport.get.mockResolvedValueOnce({ shards });
      const status = await client.clusterStatus().catch((err) => err);
      expect(status).toBeInstanceOf(ServerError);
      expect(status.message).toContain(unsafeId);

      mockTransport.get.mockResolvedValueOnce({ shards });
      await expect(client.getTopology()).rejects.toThrow(unsafeId);
    });

    it('should keep the largest exact member id', async () => {
      const id = Number.MAX_SAFE_INTEGER;
      mockTransport.get.mockResolvedValueOnce({ shards: [{ shard_id: 1, nodes: { [id]: '192.0.2.1:7000' } }] });
      const result = await client.getTopology();
      expect(result.shards[0].members).toEqual([{ replicaId: id, address: '192.0.2.1:7000' }]);
    });

    it('should refuse a numeric id the JSON parser already rounded', async () => {
      const fields = ['shard_id', 'replica_id', 'leader_id'];
      for (const field of fields) {
        mockTransport.get.mockResolvedValueOnce(JSON.parse(`{"shards":[{"${field}":${unsafeId}}]}`));
        await expect(client.getTopology()).rejects.toThrow(field);
      }
      mockTransport.get.mockResolvedValueOnce(JSON.parse(`{"shards":[{"peers":[{"replica_id":${unsafeId}}]}]}`));
      await expect(client.getPeers()).rejects.toThrow('replica_id');
      mockTransport.get.mockResolvedValueOnce(JSON.parse(`{"leader_id":${unsafeId}}`));
      await expect(client.clusterStatus()).rejects.toThrow('leader_id');
    });

    it('should not send an id it cannot represent', async () => {
      const id = Number(unsafeId);
      await expect(client.addNode(1, id, '192.0.2.4:5000')).rejects.toThrow(ValidationError);
      await expect(client.removeNode(1, id)).rejects.toThrow(ValidationError);
      await expect(client.removeNode(id, 1)).rejects.toThrow(String(id));
      expect(mockTransport.post).not.toHaveBeenCalled();
    });
  });

  describe('createShard', () => {
    it('should create shard with valid replicas', async () => {
      const replicas = [
        { nodeId: 1, address: '192.0.2.1:5000' },
        { nodeId: 2, address: '192.0.2.2:5000' },
        { nodeId: 3, address: '192.0.2.3:5000' },
      ];
      mockTransport.post.mockResolvedValueOnce({ status: 'ok' });

      const result = await client.createShard(2, replicas, { replicaId: 2 });

      expect(mockTransport.post).toHaveBeenCalledWith('/admin/shards', {
        shard_id: 2,
        replica_id: 2,
        members: {
          1: '192.0.2.1:5000',
          2: '192.0.2.2:5000',
          3: '192.0.2.3:5000',
        },
        join: false,
      });
      expect(result.shardId).toBe(2);
      expect(result.created).toBe(true);
    });

    it('should throw ValidationError when shardId is missing', async () => {
      const replicas = [{ nodeId: 1, address: '192.0.2.1:5000' }];
      await expect(client.createShard(undefined, replicas)).rejects.toThrow(ValidationError);
    });

    it('should throw ValidationError when shardId is negative', async () => {
      const replicas = [{ nodeId: 1, address: '192.0.2.1:5000' }];
      await expect(client.createShard(-1, replicas)).rejects.toThrow(ValidationError);
    });

    it('should throw ValidationError when replicas is empty', async () => {
      await expect(client.createShard(1, [])).rejects.toThrow(ValidationError);
    });

    it('should throw ValidationError when replicas is not an array', async () => {
      await expect(client.createShard(1, 'invalid')).rejects.toThrow(ValidationError);
      await expect(client.createShard(1, null)).rejects.toThrow(ValidationError);
      await expect(client.createShard(1, undefined)).rejects.toThrow(ValidationError);
    });

    it('should throw ValidationError when replica is not an object', async () => {
      await expect(client.createShard(1, ['invalid'])).rejects.toThrow(ValidationError);
      await expect(client.createShard(1, [null])).rejects.toThrow(ValidationError);
    });

    it('should throw ValidationError when replica nodeId is invalid', async () => {
      await expect(client.createShard(1, [{ nodeId: 0, address: '192.0.2.1:5000' }])).rejects.toThrow(ValidationError);
      await expect(client.createShard(1, [{ nodeId: -1, address: '192.0.2.1:5000' }])).rejects.toThrow(ValidationError);
      await expect(client.createShard(1, [{ address: '192.0.2.1:5000' }])).rejects.toThrow(ValidationError);
    });

    it('should throw ValidationError when replica address is missing', async () => {
      await expect(client.createShard(1, [{ nodeId: 1 }])).rejects.toThrow(ValidationError);
      await expect(client.createShard(1, [{ nodeId: 1, address: '' }])).rejects.toThrow(ValidationError);
    });

    it('should throw ValidationError when replica address is invalid format', async () => {
      await expect(client.createShard(1, [{ nodeId: 1, address: 'invalid' }])).rejects.toThrow(ValidationError);
    });

    it('should throw ValidationError when duplicate nodeId in replicas', async () => {
      const replicas = [
        { nodeId: 1, address: '192.0.2.1:5000' },
        { nodeId: 1, address: '192.0.2.2:5000' },
      ];
      await expect(client.createShard(1, replicas)).rejects.toThrow(ValidationError);
    });

    it('should throw ValidationError when duplicate address in replicas', async () => {
      const replicas = [
        { nodeId: 1, address: '192.0.2.1:5000' },
        { nodeId: 2, address: '192.0.2.1:5000' },
      ];
      await expect(client.createShard(1, replicas)).rejects.toThrow(ValidationError);
    });

    it('should throw ValidationError when replicaId is missing or not a replica', async () => {
      const replicas = [{ nodeId: 1, address: '192.0.2.1:5000' }];
      await expect(client.createShard(1, replicas)).rejects.toThrow(ValidationError);
      await expect(client.createShard(1, replicas, { replicaId: 2 })).rejects.toThrow(ValidationError);
      expect(mockTransport.post).not.toHaveBeenCalled();
    });

    it('should throw ServerError when the reply is missing', async () => {
      const replicas = [{ nodeId: 1, address: '192.0.2.1:5000' }];
      mockTransport.post.mockResolvedValueOnce(null);

      await expect(client.createShard(1, replicas, { replicaId: 1 })).rejects.toThrow(ServerError);
    });

    it('should throw ServerError when the reply does not say ok', async () => {
      const replicas = [{ nodeId: 1, address: '192.0.2.1:5000' }];
      mockTransport.post.mockResolvedValueOnce({ status: 'error', error: 'shard already exists' });

      await expect(client.createShard(1, replicas, { replicaId: 1 }))
        .rejects.toThrow('createShard did not report success: shard already exists');
    });
  });

  describe('ShardHealth', () => {
    it('should export go-quicraft health values', () => {
      expect(ShardHealth.HEALTHY).toBe('healthy');
      expect(ShardHealth.NO_LEADER).toBe('no-leader');
      expect(ShardHealth.SNAPSHOTTING).toBe('snapshotting');
      expect(Object.isFrozen(ShardHealth)).toBe(true);
    });
  });
});
