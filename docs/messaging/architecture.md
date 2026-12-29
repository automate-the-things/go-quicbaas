# Messaging — Architecture

> **Status: NORMATIVE** · Last verified: 2026-12-23
> Design, component boundaries and data flow. Feature folder: `docs/messaging/`.

Messaging is publish and subscribe over named channels, held in the memory of
one server. It keeps no history and does not share anything between nodes.

## Components

```mermaid
graph TB
    API[REST, gRPC, MCP handlers] --> PS[PushService]
    PS --> DC[DeltaComputer]
    PS --> NH[NotificationHub]
    PS -.->|only with a storage| DD[DedupStore]
    NH --> CL[Client: one per subscription]
    CL --> SN[gRPC StreamNotifications]
    WM[watch.Manager] --> WB[WatchBridge]
    WB --> PS
```

| Component | File | Job |
|-----------|------|-----|
| `PushService` | `pkg/messaging/service.go` | Implements `messaging.Service`; the handlers call it |
| `NotificationHub` | `pkg/messaging/hub.go` | Holds channels and subscribers; hands out messages |
| `DeltaComputer` | `pkg/messaging/delta.go` | Compares two states of an entity |
| `DedupStore` | `pkg/messaging/dedup.go` | Remembers deduplication keys for a time window |
| `CodecResolver` | `pkg/messaging/codec.go` | JSON and MessagePack codecs; the service does not use it to publish |
| `WatchBridge` | `pkg/watchbridge/watch_bridge.go` | Publishes watch events to channels |

`pkg/messaging/client.go` also holds a `WebSocketClient`. No server code creates
one: messaging is not served over a WebSocket.

## The Hub

One goroutine owns the channel and subscriber maps. Every request reaches it
through a queue, so the maps need no lock.

- **Subscribing** to a channel that does not exist creates it. **Publishing** to
  a channel that does not exist is refused.
- A channel that has `max_subscribers` subscribers refuses the next one.
- **Slow subscribers are disconnected.** When a subscriber's buffer is full the
  hub removes the subscriber instead of waiting for it. The subscriber is not
  told: its stream stays open, sends what is already in the buffer and then
  nothing more. The subscription still counts until it is removed with
  `Unsubscribe`.
- When the hub's own queue is full, the request is refused with "resource
  exhausted".
- Deleting a channel drops its subscriptions. Their open streams stay open and
  silent too.

### Admission and Shutdown

The hub queues a request only for a running loop. A loop that ends stops taking
requests, answers the ones that wait with `ErrHubStopped`, and leaves nothing
for the next loop. An unregister that is refused still closes its client.

`Stop` cancels the service, stops the hub and waits for its loop to end. The
caller's context limits the wait only: after a timeout `Stop` still releases
every subscription, and `IsRunning()` is false. Without a deadline the wait is
at most five seconds. The service can be started again. The channels are gone
then: create them again, or subscribe to them.

## Publishing

```mermaid
sequenceDiagram
    participant P as Publisher
    participant PS as PushService
    participant NH as NotificationHub
    participant C as Subscriber buffer

    P->>PS: Publish(channel, payload)
    PS->>PS: check the channel, the message ID and the dedup key
    PS->>NH: broadcast
    PS-->>P: message ID, is_duplicate
    NH->>C: message, or disconnect when full
```

A successful publish means that the hub took the message. It does not mean that
a subscriber received it.

### Deltas

`PublishDelta` compares the old and the new state and publishes a
`DeltaPayload`: `entity_id`, `entity_type`, `version`, `prev_version`,
`timestamp` and `changes`. Each change has a `path`, an `op`, a `value` and an
`old_value`. The built-in comparison writes the operations `set` and `delete`.
`append` and `increment` appear only in a delta that a `Diffable` type or a
`DeltaBuilder` makes.

What the changes hold depends on how the states reach the service:

| Transport | Changes |
|-----------|---------|
| REST, MCP | One for each field that differs. A nested value whose type changed, for example from an object to a string, is one `set` with the whole new value |
| gRPC, Unix socket | The states are compared as bytes: one `set` with an empty `path` and the whole new state, or none |

For these transports `entity_id` is empty, and `version` and `prev_version` are 0.

A type can supply its own comparison through the `Diffable` interface: `Diff`,
`Apply` and `Version`. When the comparison fails, the service publishes the
whole new state instead.

### Deduplication

`DedupStore` needs a storage. The server starts the service without one, so
**the server does not detect duplicates**: `is_duplicate` is always false, even
with `dedup_enabled: true`.

A Go program that builds a `PushService` with a storage gets deduplication. Only
a key that the caller gives is checked. A second message with the same key inside
the window is not delivered, and its result says `IsDuplicate`.

## Settings Without an Effect

These are accepted, and some are returned, but nothing acts on them:

- on a channel: `persistent`, `ttl_seconds`, `max_history`
- on a subscription: `delta_mode`, `include_old_values`, `dedup_metadata`,
  `dedup_skip_duplicates`, and the event type and key prefix filters
- on a message: `codec`
- on a stream: `start_sequence`, `include_history`, `history_limit`

## The Watch Bridge

The bridge listens to the server's `watch.Manager` for the configured key
prefixes and publishes each event as JSON with `type`, `key`, `value`,
`revision`, `version` and `timestamp`.

**It delivers nothing in the server.** No server code reports a key change to
that `watch.Manager`, so the bridge starts and stays silent. The same holds for
`WatchChannel`, which only subscribes to the channel `watch:<prefix>`.

## Limits

- Channels, subscriptions and undelivered messages are lost at restart.
- Each node has its own hub. A message reaches only the subscribers of the node
  it was published to.

## Related

- [user.md](user.md), [cli.md](cli.md), [api.md](api.md),
  [engineering.md](engineering.md)
- [Multi-protocol API](../multiprotocol-api/architecture.md)
