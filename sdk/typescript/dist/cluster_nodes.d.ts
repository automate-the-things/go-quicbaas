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
/** ClusterNodesClient replaces cluster nodes. */
export interface ClusterNodesClient {
    /** replaceNode replaces a node with another. PUT /api/v1/cluster/nodes/{nodeId}/replace */
    replaceNode(nodeId: number, req: ReplaceNodeRequest): Promise<ReplaceNodeResponse>;
}
//# sourceMappingURL=cluster_nodes.d.ts.map