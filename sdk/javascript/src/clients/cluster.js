/**
 * QuicBaaS JavaScript SDK - Cluster Client
 *
 * Reads and changes the node's Raft membership through go-qrdb's own REST
 * routes, which the QuicBaaS node serves on its REST listener (QuicBaaS has
 * no cluster service of its own):
 *
 * - GET  /status            node status and the shards it hosts (admin:status)
 * - GET  /peers             members and leader of every hosted shard (admin:peers)
 * - GET  /admin/topology    hosted shards and their members (admin:topology)
 * - POST /membership/add    add a replica to a shard (admin:add_member)
 * - POST /membership/remove remove a replica from a shard (admin:remove_member)
 * - POST /admin/shards      start a shard on the node (admin:start_shard)
 *
 * Responses keep go-qrdb's ids as numbers; a leader id of 0 means the shard
 * has no leader. An id above Number.MAX_SAFE_INTEGER has no exact number, so a
 * reply or a call that carries one throws instead of naming another member.
 *
 * @module @quicbaas/client/clients/cluster
 * @copyright 2025 Jeremy Hahn, Automate The Things, LLC
 * @license AGPL-3.0-or-later
 */

import { ServerError, ValidationError } from '../errors/index.js';
import { required, requiredString, nonEmptyArray } from '../utils/validation.js';

/**
 * Shard health as go-quicraft reports it.
 * @readonly
 * @enum {string}
 */
export const ShardHealth = Object.freeze({
  HEALTHY: 'healthy',
  NO_LEADER: 'no-leader',
  LAGGING: 'lagging',
  UNLOADED: 'unloaded',
  ERROR: 'error',
  RECOVERING: 'recovering',
  SNAPSHOTTING: 'snapshotting',
  /** The node reported a value this SDK does not know. */
  UNKNOWN: 'unknown',
});

/**
 * @typedef {Object} ShardMember
 * @property {number} replicaId - Replica id of the member
 * @property {string} address - Raft address of the member
 */

/**
 * @typedef {Object} ShardStatus
 * @property {number} shardId
 * @property {number} replicaId - This node's replica in the shard
 * @property {number} leaderId - Leader replica id, 0 when none
 * @property {number} term - Current Raft term
 * @property {boolean} isLeader - Whether this node leads the shard
 * @property {boolean} isObserver
 * @property {boolean} isWitness
 * @property {ShardHealth} health
 * @property {ShardMember[]} members - Members, ordered by replica id
 */

/**
 * @typedef {Object} ClusterStatusResponse
 * @property {string} nodeId - The node's host id
 * @property {string} raftAddress - The node's Raft address
 * @property {boolean} isLeader - Whether the node leads any shard
 * @property {number} leaderId - Leader replica of the primary shard, 0 when none
 * @property {number} shardCount
 * @property {boolean} isDraining
 * @property {ShardStatus[]} shards
 */

/**
 * @typedef {Object} ShardPeers
 * @property {number} shardId
 * @property {number} leaderId - Leader replica id, 0 when none
 * @property {Array<{replicaId: number, address: string, isLeader: boolean}>} peers
 */

/**
 * @typedef {Object} LeaderResponse
 * @property {number} shardId
 * @property {number} leaderId - Leader replica id, 0 when the shard has no leader
 *   or the node does not host it
 * @property {string} leaderAddress - Raft address of the leader, '' when none
 */

/**
 * Client for the node's Raft membership.
 *
 * @example
 * const transport = new HttpTransport('https://node.example:8443');
 * const clusterClient = new ClusterClient(transport);
 *
 * const status = await clusterClient.clusterStatus();
 * console.log('Shards:', status.shardCount);
 *
 * const leader = await clusterClient.getLeader(1);
 * console.log('Shard 1 leader:', leader.leaderId);
 */
class ClusterClient {
  /**
   * HTTP transport instance.
   * @type {import('../transport/http.js').HttpTransport}
   * @private
   */
  #transport;

  /**
   * Create a new ClusterClient.
   * @param {import('../transport/http.js').HttpTransport} transport - HTTP transport instance
   * @throws {ValidationError} If transport is not provided
   */
  constructor(transport) {
    required(transport, 'transport');
    this.#transport = transport;
  }

  /**
   * Get the node's status and the shards it hosts. Maps to GET /status.
   *
   * @returns {Promise<ClusterStatusResponse>} Node status
   */
  async clusterStatus() {
    const response = await this.#transport.get('/status');
    return {
      nodeId: response?.node_id ?? '',
      raftAddress: response?.raft_address ?? '',
      isLeader: Boolean(response?.is_leader),
      leaderId: this.#parseId(response?.leader_id, 'leader_id'),
      shardCount: response?.shard_count ?? 0,
      isDraining: Boolean(response?.is_draining),
      shards: (response?.shards ?? []).map((shard) => ({
        shardId: this.#parseId(shard.shard_id, 'shard_id'),
        replicaId: this.#parseId(shard.replica_id, 'replica_id'),
        leaderId: this.#parseId(shard.leader_id, 'leader_id'),
        term: shard.term ?? 0,
        isLeader: Boolean(shard.is_leader),
        isObserver: Boolean(shard.is_observer),
        isWitness: Boolean(shard.is_witness),
        health: this.#parseHealth(shard.health),
        members: this.#parseMembers(shard.nodes),
      })),
    };
  }

  /**
   * Get the members and leader of every shard the node hosts.
   * Maps to GET /peers.
   *
   * @returns {Promise<{shards: ShardPeers[]}>} Members per shard
   */
  async getPeers() {
    const response = await this.#transport.get('/peers');
    return {
      shards: (response?.shards ?? []).map((shard) => ({
        shardId: this.#parseId(shard.shard_id, 'shard_id'),
        leaderId: this.#parseId(shard.leader_id, 'leader_id'),
        peers: (shard.peers ?? []).map((peer) => ({
          replicaId: this.#parseId(peer.replica_id, 'replica_id'),
          address: peer.address ?? '',
          isLeader: Boolean(peer.is_leader),
        })),
      })),
    };
  }

  /**
   * Get the shards the node hosts with their members.
   * Maps to GET /admin/topology.
   *
   * @returns {Promise<{nodeId: string, raftAddress: string, shardCount: number,
   *   shards: Array<{shardId: number, replicaId: number, isLeader: boolean,
   *   leaderId: number, members: ShardMember[]}>}>} Topology
   */
  async getTopology() {
    const response = await this.#transport.get('/admin/topology');
    return {
      nodeId: response?.node_id ?? '',
      raftAddress: response?.raft_address ?? '',
      shardCount: response?.shard_count ?? 0,
      shards: (response?.shards ?? []).map((shard) => ({
        shardId: this.#parseId(shard.shard_id, 'shard_id'),
        replicaId: this.#parseId(shard.replica_id, 'replica_id'),
        isLeader: Boolean(shard.is_leader),
        leaderId: this.#parseId(shard.leader_id, 'leader_id'),
        members: this.#parseMembers(shard.nodes),
      })),
    };
  }

  /**
   * Get the leader of one shard, read from GET /peers.
   *
   * @param {number} shardId - The shard to query
   * @returns {Promise<LeaderResponse>} The shard's leader
   * @throws {ValidationError} If shardId is invalid
   */
  async getLeader(shardId) {
    this.#validateShardId(shardId, 'shardId');

    const { shards } = await this.getPeers();
    const shard = shards.find((s) => s.shardId === shardId);
    if (!shard || shard.leaderId === 0) {
      return { shardId, leaderId: 0, leaderAddress: '' };
    }
    const leader = shard.peers.find((p) => p.replicaId === shard.leaderId);
    return {
      shardId,
      leaderId: shard.leaderId,
      leaderAddress: leader?.address ?? '',
    };
  }

  /**
   * Add a replica to a shard. Maps to POST /membership/add.
   *
   * @param {number} shardId - The shard to add the replica to
   * @param {number} nodeId - Replica id of the new member
   * @param {string} address - Raft address of the new member (host:port)
   * @param {string} [identity] - Member identity the operator vouches for
   * @returns {Promise<void>} Resolves when the member is added
   * @throws {ValidationError} If parameters are invalid
   * @throws {ServerError} If the reply does not report success
   */
  async addNode(shardId, nodeId, address, identity) {
    this.#validateShardId(shardId, 'shardId');
    this.#validateNodeId(nodeId, 'nodeId');
    requiredString(address, 'address');
    this.#validateAddress(address);

    const body = { shard_id: shardId, replica_id: nodeId, address };
    if (identity !== undefined) {
      requiredString(identity, 'identity');
      body.identity = identity;
    }
    this.#requireOk('addNode', await this.#transport.post('/membership/add', body));
  }

  /**
   * Remove a replica from a shard. Maps to POST /membership/remove.
   *
   * @param {number} shardId - The shard to remove the replica from
   * @param {number} nodeId - Replica id of the member to remove
   * @returns {Promise<void>} Resolves when the member is removed
   * @throws {ValidationError} If parameters are invalid
   * @throws {ServerError} If the reply does not report success
   */
  async removeNode(shardId, nodeId) {
    this.#validateShardId(shardId, 'shardId');
    this.#validateNodeId(nodeId, 'nodeId');

    const body = { shard_id: shardId, replica_id: nodeId };
    this.#requireOk('removeNode', await this.#transport.post('/membership/remove', body));
  }

  /**
   * Start a shard on the node with its initial members.
   * Maps to POST /admin/shards.
   *
   * @param {number} shardId - Id of the shard
   * @param {Array<{nodeId: number, address: string}>} replicas - Initial members
   * @param {Object} options
   * @param {number} options.replicaId - This node's replica id; one of the replicas
   * @returns {Promise<{shardId: number, created: boolean}>} Start result
   * @throws {ValidationError} If parameters are invalid
   * @throws {ServerError} If the reply does not report that the shard started
   */
  async createShard(shardId, replicas, options = {}) {
    this.#validateShardId(shardId, 'shardId');
    nonEmptyArray(replicas, 'replicas');
    this.#validateReplicas(replicas);
    this.#validateNodeId(options?.replicaId, 'options.replicaId');
    if (!replicas.some((replica) => replica.nodeId === options.replicaId)) {
      throw new ValidationError(
        'options.replicaId must be one of the replicas',
        'options.replicaId',
      );
    }

    const members = {};
    for (const replica of replicas) {
      members[replica.nodeId] = replica.address;
    }
    const reply = await this.#transport.post('/admin/shards', {
      shard_id: shardId,
      replica_id: options.replicaId,
      members,
      join: false,
    });
    // go-qrdb answers {"status":"ok"} once the shard has started; any other
    // reply means the shard may not be running.
    this.#requireOk('createShard', reply);

    return { shardId, created: true };
  }

  /**
   * Require a membership change's reply to report success.
   * @private
   * @param {string} call - Name of the call for the error message
   * @param {{status?: string, message?: string, error?: string}|null|undefined} reply - Raw reply
   * @throws {ServerError} If the reply is missing or its status is not ok
   */
  #requireOk(call, reply) {
    if (reply?.status === 'ok') {
      return;
    }
    const reason = reply?.message
      || reply?.error
      || (reply?.status ? `status ${reply.status}` : 'the reply has no status');
    throw new ServerError(`${call} did not report success: ${reason}`, null, reply ?? null);
  }

  /**
   * Parse an id of a reply; a missing one is 0.
   * @private
   * @param {number|string|null|undefined} raw - Raw id
   * @param {string} name - What the id is, for the error message
   * @returns {number} The exact id
   * @throws {ServerError} If the id is not a safe integer
   */
  #parseId(raw, name) {
    const id = Number(raw ?? 0);
    if (!Number.isSafeInteger(id)) {
      throw new ServerError(`the reply has a ${name} that is not a safe integer: ${raw}`, null);
    }
    return id;
  }

  /**
   * Parse go-quicraft's replica-id-to-address map into members.
   * @private
   * @param {Object<string, string>|null|undefined} nodes - Raw map
   * @returns {ShardMember[]} Members ordered by replica id
   */
  #parseMembers(nodes) {
    return Object.entries(nodes ?? {})
      .map(([id, address]) => ({ replicaId: this.#parseId(id, 'member id'), address: address ?? '' }))
      .sort((a, b) => a.replicaId - b.replicaId);
  }

  /**
   * Parse a shard health string.
   * @private
   * @param {string} health - Raw health
   * @returns {ShardHealth} Parsed health
   */
  #parseHealth(health) {
    if (typeof health === 'string' && Object.values(ShardHealth).includes(health)) {
      return health;
    }
    return ShardHealth.UNKNOWN;
  }

  /**
   * Validate shard ID parameter.
   * @private
   * @param {number} shardId - Shard ID to validate
   * @param {string} name - Parameter name for error message
   * @throws {ValidationError} If validation fails
   */
  #validateShardId(shardId, name) {
    required(shardId, name);
    if (!Number.isSafeInteger(shardId) || shardId < 0) {
      throw new ValidationError(`${name} must be a non-negative safe integer: ${shardId}`, name);
    }
  }

  /**
   * Validate node ID parameter.
   * @private
   * @param {number} nodeId - Node ID to validate
   * @param {string} name - Parameter name for error message
   * @throws {ValidationError} If validation fails
   */
  #validateNodeId(nodeId, name) {
    required(nodeId, name);
    if (!Number.isSafeInteger(nodeId) || nodeId <= 0) {
      throw new ValidationError(`${name} must be a positive safe integer: ${nodeId}`, name);
    }
  }

  /**
   * Validate network address format.
   * @private
   * @param {string} address - Address to validate
   * @throws {ValidationError} If validation fails
   */
  #validateAddress(address) {
    if (!address.includes(':')) {
      throw new ValidationError('address must be in host:port format', 'address');
    }

    const parts = address.split(':');
    if (parts.length !== 2) {
      throw new ValidationError('address must be in host:port format', 'address');
    }

    const [host, portStr] = parts;
    if (!host || host.trim() === '') {
      throw new ValidationError('address host cannot be empty', 'address');
    }

    const port = parseInt(portStr, 10);
    if (isNaN(port) || port < 1 || port > 65535) {
      throw new ValidationError('address port must be between 1 and 65535', 'address');
    }
  }

  /**
   * Validate replicas array.
   * @private
   * @param {Array<{nodeId: number, address: string}>} replicas - Replicas to validate
   * @throws {ValidationError} If validation fails
   */
  #validateReplicas(replicas) {
    const seenNodeIds = new Set();
    const seenAddresses = new Set();

    replicas.forEach((replica, index) => {
      if (!replica || typeof replica !== 'object') {
        throw new ValidationError(
          `replica at index ${index} must be an object`,
          `replicas[${index}]`,
        );
      }

      this.#validateNodeId(replica.nodeId, `replicas[${index}].nodeId`);

      if (!replica.address || typeof replica.address !== 'string' || replica.address.trim() === '') {
        throw new ValidationError(
          `replica at index ${index} requires an address`,
          `replicas[${index}].address`,
        );
      }

      this.#validateAddress(replica.address);

      if (seenNodeIds.has(replica.nodeId)) {
        throw new ValidationError(
          `duplicate nodeId ${replica.nodeId} in replicas`,
          `replicas[${index}].nodeId`,
        );
      }
      seenNodeIds.add(replica.nodeId);

      if (seenAddresses.has(replica.address)) {
        throw new ValidationError(
          `duplicate address ${replica.address} in replicas`,
          `replicas[${index}].address`,
        );
      }
      seenAddresses.add(replica.address);
    });
  }
}

export default ClusterClient;
export { ClusterClient };
