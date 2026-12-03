// Copyright (c) 2025 Jeremy Hahn
// Copyright (c) 2025 Automate The Things, LLC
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
// Messaging domain types
// ---------------------------------------------------------------------------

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

// ---------------------------------------------------------------------------
// MessagingClient interface
// ---------------------------------------------------------------------------

// MessagingClient exposes channel and message operations.
// Maps to /api/v1/messaging/* REST endpoints.
// SubscribeRequest is the body of POST /api/v1/messaging/subscribe.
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

// MessagingSubscription describes a subscription created over REST.
export interface MessagingSubscription {
  id: string;
  channel: string;
  client_id: string;
  // created_at is unix seconds.
  created_at: number;
}

// SubscribeResponse is returned by subscribe.
export interface SubscribeResponse {
  subscription: MessagingSubscription;
  timestamp: number;
}

// UnsubscribeResponse is returned by unsubscribe.
export interface UnsubscribeResponse {
  subscription_id: string;
  unsubscribed: boolean;
  timestamp: number;
}

// MessagingStats holds service-wide messaging statistics.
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

// MessagingChannelStats holds statistics for one channel.
export interface MessagingChannelStats {
  name: string;
  subscribers: number;
  messages_published: number;
  timestamp: number;
}

// MessagingDedupEntry is one entry of the top-duplicates list.
export interface MessagingDedupEntry {
  count: number;
  // first_seen and last_seen are unix seconds.
  first_seen: number;
  last_seen: number;
  message_id: string;
  payload_hash: string;
}

// MessagingDedupStats holds deduplication statistics for one channel.
export interface MessagingDedupStats {
  channel: string;
  total_messages: number;
  total_duplicates: number;
  top_duplicates: MessagingDedupEntry[];
  timestamp: number;
}

export interface MessagingClient {
  // listChannels returns all notification channels.
  // GET /api/v1/messaging/channels
  listChannels(req?: ListChannelsRequest): Promise<ListChannelsResponse>;

  // createChannel creates a new notification channel.
  // POST /api/v1/messaging/channels
  createChannel(req: CreateChannelRequest): Promise<CreateChannelResponse>;

  // deleteChannel removes a channel and disconnects all subscribers.
  // DELETE /api/v1/messaging/channels/:name
  deleteChannel(name: string): Promise<DeleteChannelResponse>;

  // publish sends a message to a channel.
  // POST /api/v1/messaging/publish/:channel
  publish(req: PublishRequest): Promise<PublishResponse>;

  // subscribe creates a subscription on a channel.
  // POST /api/v1/messaging/subscribe
  subscribe(req: SubscribeRequest): Promise<SubscribeResponse>;

  // unsubscribe removes a subscription.
  // DELETE /api/v1/messaging/subscribe/:id
  unsubscribe(id: string): Promise<UnsubscribeResponse>;

  // getStats returns service-wide messaging statistics.
  // GET /api/v1/messaging/stats
  getStats(): Promise<MessagingStats>;

  // getChannelStats returns statistics for one channel.
  // GET /api/v1/messaging/stats/:channel
  getChannelStats(channel: string): Promise<MessagingChannelStats>;

  // getDedupStats returns deduplication statistics for one channel.
  // GET /api/v1/messaging/dedup/stats/:channel
  getDedupStats(channel: string): Promise<MessagingDedupStats>;
}
