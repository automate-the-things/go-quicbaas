export interface MessagingChannel {
    name: string;
    buffer_size: number;
    max_subscribers: number;
    persistent: boolean;
    ttl_seconds: number;
    subscribers: number;
    created_at: string;
    description?: string;
}
export interface ListChannelsRequest {
    limit?: number;
    cursor?: string;
    name_prefix?: string;
}
export interface ListChannelsResponse {
    channels: MessagingChannel[];
    next_cursor: string;
    has_more: boolean;
    total_count: number;
}
export interface CreateChannelRequest {
    name: string;
    buffer_size?: number;
    max_subscribers?: number;
    persistent?: boolean;
    ttl_seconds?: number;
    description?: string;
}
export interface CreateChannelResponse {
    channel: MessagingChannel;
}
export interface DeleteChannelResponse {
    name: string;
    deleted: boolean;
}
export interface PublishRequest {
    channel: string;
    payload: string;
    dedup_key?: string;
    metadata?: Record<string, string>;
}
export interface PublishResponse {
    channel: string;
    message_id: string;
    timestamp: string;
    is_duplicate: boolean;
}
export interface MessagingMessage {
    id: string;
    channel: string;
    payload: string;
    timestamp: string;
    metadata?: Record<string, string>;
}
export interface SubscribeRequest {
    channel: string;
    session_id?: string;
    delta_mode?: boolean;
    include_old_values?: boolean;
    dedup_metadata?: boolean;
    dedup_skip_duplicates?: boolean;
    buffer_size?: number;
    event_types?: ('PUT' | 'DELETE')[];
    key_prefix?: string;
}
export interface MessagingSubscription {
    id: string;
    channel: string;
    client_id: string;
    created_at: number;
}
export interface SubscribeResponse {
    subscription: MessagingSubscription;
    timestamp: number;
}
export interface UnsubscribeResponse {
    subscription_id: string;
    unsubscribed: boolean;
    timestamp: number;
}
export interface MessagingStats {
    total_channels: number;
    total_subscriptions: number;
    messages_published: number;
    messages_delivered: number;
    dedup_hits: number;
    dropped_messages: number;
    buffer_utilization: number;
    timestamp: number;
}
export interface MessagingChannelStats {
    name: string;
    subscribers: number;
    messages_published: number;
    timestamp: number;
}
export interface MessagingDedupEntry {
    count: number;
    first_seen: number;
    last_seen: number;
    message_id: string;
    payload_hash: string;
}
export interface MessagingDedupStats {
    channel: string;
    total_messages: number;
    total_duplicates: number;
    top_duplicates: MessagingDedupEntry[];
    timestamp: number;
}
export interface MessagingClient {
    listChannels(req?: ListChannelsRequest): Promise<ListChannelsResponse>;
    createChannel(req: CreateChannelRequest): Promise<CreateChannelResponse>;
    deleteChannel(name: string): Promise<DeleteChannelResponse>;
    publish(req: PublishRequest): Promise<PublishResponse>;
    subscribe(req: SubscribeRequest): Promise<SubscribeResponse>;
    unsubscribe(id: string): Promise<UnsubscribeResponse>;
    getStats(): Promise<MessagingStats>;
    getChannelStats(channel: string): Promise<MessagingChannelStats>;
    getDedupStats(channel: string): Promise<MessagingDedupStats>;
}
//# sourceMappingURL=messaging_sdk.d.ts.map