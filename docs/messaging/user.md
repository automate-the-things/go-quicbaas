# Messaging — User Guide

> **Status: NORMATIVE** · Last verified: 2026-12-23
> Turning messaging on, publishing and receiving. Feature folder: `docs/messaging/`.

Messaging sends messages to everyone who is subscribed to a named channel at that
moment. A message is not kept for later, and channels are lost when the server
restarts.

## Settings

Messaging is on by default.

```yaml
messaging:
  enabled: true
  buffer_size: 4096
```

| Key | Environment variable | Default | Meaning |
|-----|----------------------|---------|---------|
| `enabled` | `QUICBAAS_MESSAGING_ENABLED` | `true` | Run the messaging service |
| `buffer_size` | `QUICBAAS_MESSAGING_BUFFER_SIZE` | `4096` | Messages that may wait in the server |
| `dedup_enabled` | `QUICBAAS_MESSAGING_DEDUP_ENABLED` | `true` | No effect in the server |
| `dedup_window` | `QUICBAAS_MESSAGING_DEDUP_WINDOW` | `1m` | No effect in the server |
| `watch_bridge.enabled` | `QUICBAAS_MESSAGING_WATCH_BRIDGE_ENABLED` | `false` | Start the watch bridge; it delivers no events today |

The server does not detect duplicate messages. If a publisher can send the same
message twice, let the receiver recognise it by the message ID.

## Publish

```bash
quicbaas msg create-channel orders --max-subscribers 500
quicbaas msg publish orders --payload '{"id":"1042","status":"paid"}'
```

Or with REST:

```bash
curl -X POST https://kms.example.com:8443/api/v1/messaging/publish/orders \
  -H "Authorization: Bearer $TOKEN" \
  -d '{"payload":{"id":"1042","status":"paid"}}'
```

The channel must exist. A channel name has 1 to 256 characters: letters, digits
and `_ - . / : *`.

To send only what changed, give both states. The server compares them field by
field over REST and MCP; over gRPC it sends the whole new state as one change:

```bash
quicbaas msg publish-delta orders \
  --old '{"id":"1042","status":"paid"}' \
  --new '{"id":"1042","status":"shipped"}'
```

## Receive

Receiving needs two gRPC calls:

1. `Subscribe` with the channel name. It returns a subscription ID, and creates
   the channel when it does not exist.
2. `StreamNotifications` with that ID. The server sends each message on this
   stream.

Read the stream without long pauses. A subscriber that falls behind by more than
its buffer is disconnected, and must subscribe again. The server does not say so:
the stream stays open and brings no more messages.

REST, the MCP tools, the command line and the SDK can create a subscription but
cannot receive its messages. In a cluster, subscribe on the same server that the
messages are published to.

## Channels for AI Coding Tools

`quicbaas channel serve` is a different feature. It starts an MCP server on
standard input and output that answers the MCP handshake only: it sends no
events to the client yet. It does not use messaging channels.

## Problems

| What you see | Why |
|--------------|-----|
| "messaging notification service is not configured" (501) | `messaging.enabled` is `false` |
| "channel not found" on publish | Create the channel, or subscribe to it first |
| The stream stays open but brings no more messages | The subscriber was too slow, the subscription was removed or the channel was deleted. Subscribe again |
| Persistence, time-to-live or filters change nothing | These options are accepted but have no effect: see [architecture.md](architecture.md#settings-without-an-effect) |

## Related

[cli.md](cli.md) · [api.md](api.md) · [engineering.md](engineering.md)
