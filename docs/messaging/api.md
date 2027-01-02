# Messaging — API

> **Status: NORMATIVE** · Last verified: 2026-12-23
> The messaging operations on every transport. Feature folder: `docs/messaging/`.

REST paths start with `/api/v1/messaging`. The gRPC service is
`quicbaas.messaging.v1.MessagingService`. The Unix socket serves the same gRPC
methods. QUIC is `MISSING` for every row, because the server has no QUIC
listener: see [the multi-protocol API](../multiprotocol-api/architecture.md).

| Capability | REST | gRPC and Unix socket | MCP | SDK (`Async().Messaging()`) | Permission |
|------------|------|----------------------|-----|------------------------------|------------|
| Create a channel | `POST /channels` | `CreateChannel` | `quicbaas_messaging_v1_MessagingService_CreateChannel` | `CreateChannel` | `messaging:channel_create` |
| List channels | `GET /channels` | `ListChannels` | `quicbaas_messaging_v1_MessagingService_ListChannels` | `ListChannels` | `messaging:channel_list` |
| Read a channel | `GET /channels/{name}` | `GetChannel` | `quicbaas_messaging_v1_MessagingService_GetChannel` | `GetChannel` | `messaging:channel_read` |
| Delete a channel | `DELETE /channels/{name}` | `DeleteChannel` | `quicbaas_messaging_v1_MessagingService_DeleteChannel` | `DeleteChannel` | `messaging:channel_delete` |
| Publish | `POST /publish/{channel}` | `Publish` | `quicbaas_messaging_v1_MessagingService_Publish` | `Publish` | `messaging:publish` |
| Publish a delta | `POST /publish-delta/{channel}` | `PublishDelta` | `quicbaas_messaging_v1_MessagingService_PublishDelta` | `PublishDelta` | `messaging:publish` |
| Subscribe | `POST /subscribe` | `Subscribe` | `quicbaas_messaging_v1_MessagingService_Subscribe` | `Subscribe` | `messaging:subscribe` |
| Unsubscribe | `DELETE /subscribe/{id}` | `Unsubscribe` | `quicbaas_messaging_v1_MessagingService_Unsubscribe` | `Unsubscribe` | `messaging:unsubscribe` |
| Watch a key prefix | `POST /watch` | `WatchChannel` | `quicbaas_messaging_v1_MessagingService_WatchChannel` | `WatchChannel` | `messaging:watch` |
| Receive messages | `MISSING` | `StreamNotifications` | `MISSING` | `MISSING` | `messaging:watch` |
| Service counters | `GET /stats` | `GetStats` | `quicbaas_messaging_v1_MessagingService_GetStats` | `GetStats` | `messaging:stats` |
| Channel counters | `GET /stats/{channel}` | `GetChannelStats` | `quicbaas_messaging_v1_MessagingService_GetChannelStats` | `GetChannelStats` | `messaging:stats` |
| Duplicate counters | `GET /dedup/stats/{channel}` | `GetDedupStats` | `quicbaas_messaging_v1_MessagingService_GetDedupStats` | `GetDedupStats` | `messaging:stats` |

The SDK column covers the embedded transport too.

## REST Bodies

### Channels

`POST /channels` takes:

| Field | Type | Meaning |
|-------|------|---------|
| `name` | string | Required. 1 to 256 characters: letters, digits, `_ - . / : *` |
| `max_subscribers` | number | Refuse more subscribers than this |
| `buffer_size` | number | Stored and returned |
| `codec`, `persistent`, `max_history`, `ttl_seconds` | | Stored; no effect |

It answers `201`:

```json
{
  "channel": {
    "name": "orders",
    "codec": "json",
    "created_at": 1768473000,
    "subscribers": 0,
    "persistent": false,
    "max_history": 0,
    "buffer_size": 256,
    "ttl_seconds": 0
  },
  "timestamp": 1768473000
}
```

`GET /channels` takes the query parameter `name_prefix`.

### Publish

`POST /publish/{channel}` takes `payload` (required), `message_id`, `dedup_key`,
`codec` and `metadata`. `POST /publish-delta/{channel}` takes `old` and `new` in
place of `payload`; both are required. Publishing answers:

```json
{
  "channel": "orders",
  "published": true,
  "message_id": "order-1042",
  "timestamp": 1768473000
}
```

The channel must exist. The server does not detect duplicates, so `is_duplicate`
is never true, and a false value is left out of the answer.

REST and MCP compare the two states field by field. Over gRPC the two states are
compared as bytes, so the subscriber gets one change that holds the whole new
state, or no change when the bytes are equal. The `delta` field of the gRPC
answer is never filled.

### Subscribe and Watch

`POST /subscribe` takes `channel` (required), `session_id`, `buffer_size`,
`delta_mode`, `include_old_values`, `dedup_metadata`, `dedup_skip_duplicates`,
`event_types` and `key_prefix`. It creates the channel when it does not exist.
Only `buffer_size` changes delivery. It answers `201`:

```json
{
  "subscription": {
    "id": "<subscription id>",
    "channel": "orders",
    "client_id": "session-7",
    "created_at": 1768473000
  },
  "timestamp": 1768473001
}
```

`POST /watch` takes `key_prefix` (required), `session_id`, `buffer_size` and
`filter` with `event_types` (`PUT`, `DELETE`) and `key_prefix`. It answers `201`
with the subscription and `channel_name`, which is `watch:` and the prefix. The
server publishes no key changes to that channel today.

## Receiving

Call `StreamNotifications` with `subscription_id`. The server sends
`MessagingNotification` messages until the client leaves. The stream does not end
when the subscription ends; it stays open and sends nothing more:

| Field | Meaning |
|-------|---------|
| `message` | `id`, `type`, `channel`, `payload`, `timestamp`, `metadata`; `source` and `dedup` are always empty |
| `subscription_id` | The subscription |
| `sequence_number` | Counts from 1 for each stream |

`start_sequence`, `include_history` and `history_limit` are ignored. When a
subscription has two streams, each message goes to only one of them.

## Counters

`GetStats` fills only the number of channels and of subscriptions; the other
fields are 0. The channel counters fill the name, the subscribers and the
published messages; the messages in history are 0. Duplicate counters are 0 over
gRPC, and REST answers `400`, because the server does not detect duplicates.

## Errors

| Cause | gRPC code |
|-------|-----------|
| The channel or the subscription does not exist | `NotFound` |
| The channel exists already | `AlreadyExists` |
| The channel name is not valid | `InvalidArgument` |
| The service is not running | `Unavailable` |
| The server's queue is full, or the channel has `max_subscribers` subscribers | `ResourceExhausted` |

REST answers `501` when messaging is off.
