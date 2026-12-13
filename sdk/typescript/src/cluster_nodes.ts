// Copyright (c) 2026 Jeremy Hahn
// Copyright (c) 2026 Automate The Things, LLC
//
// This file is part of go-quicbaas.
//
// go-quicbaas is dual-licensed:
//
// 1. GNU Affero General Public License v3.0 (AGPL-3.0)
//    See LICENSE file or visit https://www.gnu.org/licenses/agpl-3.0.html
//
// 2. Commercial License
//    Contact licensing@automatethethings.com for commercial licensing options.

// ---------------------------------------------------------------------------
// Cluster node replacement.
//
// Mirrors PUT /api/v1/cluster/nodes/{nodeId}/replace (pkg/api/rest). Listing,
// adding and removing members are go-qrdb's own routes, reached through
// ClusterClient (client.cluster): peers(), addMember() and removeMember().
//
// Wire note: node and shard ids are numbers; timestamps are RFC 3339 strings.
// ---------------------------------------------------------------------------

/** ReplaceNodeRequest names the node that replaces an existing one. */
export interface ReplaceNodeRequest {
  replacement_node_id: number;
  replacement_address: string;
  replacement_identity?: string;
}

/** ReplaceNodeResponse confirms a node replacement and the shards it touched. */
export interface ReplaceNodeResponse {
  success: boolean;
  message: string;
  affected_shards: number[];
  timestamp: string;
}

// ---------------------------------------------------------------------------
// ClusterNodesClient interface
// ---------------------------------------------------------------------------

/** ClusterNodesClient replaces cluster nodes. */
export interface ClusterNodesClient {
  /** replaceNode replaces a node with another. PUT /api/v1/cluster/nodes/{nodeId}/replace */
  replaceNode(nodeId: number, req: ReplaceNodeRequest): Promise<ReplaceNodeResponse>;
}
