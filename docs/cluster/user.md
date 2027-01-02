# Cluster — User Guide

> **Status: NORMATIVE** · Last verified: 2026-12-23
> Task-oriented usage, in the order tasks are done. Feature folder: `docs/cluster/`.

A cluster keeps every write on a majority of its nodes, so it goes on working
when a minority fails.

## Before you start

- Choose an odd number of nodes. A cluster of N nodes survives the loss of
  `(N-1)/2`: three nodes survive one loss, five survive two.
- Each node needs a stable host name, its own data directory, and a Raft port
  (default `63000`) the other nodes can reach.
- Each node needs a certificate, a key and a CA file for node-to-node traffic.

## Start a cluster

1. Get the identity of every node from its certificate:

   ```bash
   qrdbd node-identity --cert node2.crt
   ```

2. Write the `raft` section on each node. Only `node_id`, `raft_address`, the
   certificate files and the identities of the other nodes differ:

   ```yaml
   raft:
     node_id: 1
     deployment_id: 42
     raft_address: "node1.example.com:63000"
     join_addresses:
       - "1=node1.example.com:63000"
       - "2=node2.example.com:63000"
       - "3=node3.example.com:63000"
     member_identities:
       - "2=spki:<sha256-hex>"
       - "3=spki:<sha256-hex>"
     tls_cert_file: /etc/quicbaas/raft/node.crt
     tls_key_file: /etc/quicbaas/raft/node.key
     tls_ca_file: /etc/quicbaas/raft/ca.crt
   ```

3. Start every node:

   ```bash
   quicbaasd node --config /etc/quicbaas/config.yaml
   ```

4. Check the members and the leader:

   ```bash
   quicbaas cluster status --address node1.example.com:9443
   ```

List the peers in `join_addresses`. A node without that list starts alone, also
when `--discovery` is given.

For one development node, run `quicbaasd cluster`.

## Settings

### Discovery type

A cluster node takes its discovery type from the `--discovery` flag, then from
`discovery.type` in the configuration, then the default, `multicast`.

### Raft TLS paths

`raft.tls_ca_file`, `raft.tls_cert_file` and `raft.tls_key_file` belong
together. With all three set, a cluster node uses them for the Raft transport.
With none set, it provisions its own material. With only one or two set, the
node does not start, and the error names the keys that are missing.

### Raft log settings

| Key | Unit | Default |
|-----|------|---------|
| `raft.snapshot_entries` | log entries between two automatic snapshots | 10000 |
| `raft.compaction_overhead` | log entries kept after a snapshot, from which a follower that is behind catches up | 5000 |
| `raft.max_in_mem_log_size` | bytes of log one shard may hold in memory | 67108864 (64 MiB) |

### Keys without effect

The node has no setting for the keys below. A cluster node with one of them set
to something other than its default does not start, and the error names every
such key; remove them from the configuration.

- Timing: `raft.election_rtt`, `raft.heartbeat_rtt`, `raft.rtt_millisecond`,
  `raft.request_timeout`, `raft.bootstrap_timeout`, `raft.leader_wait_timeout`,
  `raft.join_timeout`
- Queues and bandwidth: `raft.max_send_queue_size`,
  `raft.max_receive_queue_size`, `raft.max_snapshot_send_bps`,
  `raft.max_snapshot_recv_bps`
- Writes: `raft.write_mode`, `raft.batch_max_size`,
  `raft.batch_flush_interval`, `raft.notify_commit`
- Others: `raft.mutual_tls` (a multi-node Raft transport always uses mutual
  TLS), `raft.enable_metrics`, `raft.min_nodes`
- Discovery: `discovery.namespace`, `discovery.label_selector`,
  `discovery.update_interval`, `discovery.kube_config`,
  `discovery.consul_token`, `discovery.dns_interval`
- Multicast discovery: `discovery.multicast.group` (default `239.255.77.77`),
  `discovery.multicast.port` (63777), `discovery.multicast.interface`,
  `discovery.multicast.broadcast_interval` (2s), `discovery.multicast.peer_ttl`
  (10s)

`raft.enable_bootstrap` has no effect either, but is accepted with any value.

## Add a node

Tell the running cluster about the node, once for each shard, then start the new
node with `raft.join: true`. `$TOKEN` holds your bearer token.

```bash
curl -X POST https://kms.example.com:8443/api/v1/cluster/nodes/ \
  -H "Authorization: Bearer $TOKEN" -H "Content-Type: application/json" \
  -d '{"shard_id":1,"node_id":4,"address":"node4.example.com:63000","identity":"spki:<sha256-hex>"}'
```

`quicbaas node add 4 node4.example.com:63000` adds the node to every shard, but
sends no identity: use it only for a node whose identity, or whose host's
identity, the cluster has already committed.

## Remove a node

Remove the node from every shard it is a member of:

```bash
quicbaas node remove 4
```

Over REST, send one call for each shard:

```bash
curl -X DELETE "https://kms.example.com:8443/api/v1/cluster/nodes/4?shard_id=1" \
  -H "Authorization: Bearer $TOKEN"
```

Do not remove nodes until fewer than a majority are left.

## Replace a failed node

This adds the new node and removes the old one on every shard the old one held:

```bash
curl -X PUT https://kms.example.com:8443/api/v1/cluster/nodes/2/replace \
  -H "Authorization: Bearer $TOKEN" -H "Content-Type: application/json" \
  -d '{"replacement_node_id":5,"replacement_address":"node5.example.com:63000","replacement_identity":"spki:<sha256-hex>"}'
```

## Not available yet

`quicbaas node replace` does not reach a server.
Rebalance calls are accepted and do no work. Data migration and node upgrade
calls answer not implemented, and `quicbaas upgrade` exits non-zero. To upgrade a
node, replace its binary or image and restart it.
See [cli.md](cli.md) and [api.md](api.md).

## Troubleshooting

| Symptom | Check |
|---|---|
| The node runs alone | `raft.join_addresses` entries have the form `<node ID>=<host:port>`. |
| The node refuses to start and names the Raft address | `raft.raft_address` has a host that other nodes can dial. |
| Nodes do not connect | The same `raft.deployment_id` and CA on every node, and the right identity for each peer. |
| Writes fail | A majority of the nodes is running and can reach each other. |
| Remove is refused | `shard_id` is in the request and is not zero. |
