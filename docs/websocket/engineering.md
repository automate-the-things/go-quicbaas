# WebSocket — Engineering

> **Status: NORMATIVE** · Last verified: 2026-12-27
> Subprotocol behavior, limits and tests. Feature folder: `docs/websocket/`.

No listener mounts the package; see [architecture.md](architecture.md). A build
tag compiles a handler into the package but does not make the daemon serve it.

## Handlers

| Subprotocol | Build tag | Protocol versions |
|---|---|---|
| `echo` | none | — |
| `mqtt` | `quicbaas_mqtt` | 3.1, 3.1.1, 5.0 |
| `amqp` | `quicbaas_amqp` | 0-9-1 |
| `stomp` | `quicbaas_stomp` | 1.0, 1.1, 1.2 |

`echo` writes each message back unchanged and uses no hub. The other three
each take a `PubSubHub`; a handler built with a nil hub gets its own
`InMemoryPubSubHub`. `pubsub` is not a subprotocol name.

## PubSubHub

The interface has `Subscribe`, `Unsubscribe`, `Publish`, `RegisterClient` and
`UnregisterClient`. `InMemoryPubSubHub` is the only implementation: its state is
in the memory of one process and is not connected to QuicBaaS messaging
channels.

- `+` matches one topic level; `#` matches the remaining levels.
- Delivery QoS is the lower of the publish and subscription QoS.
- Retained messages are stored but not sent to a new subscriber.

In all three handlers the delivery buffer of a connection holds 100 messages; a
message that finds it full is dropped.

## MQTT

QoS 0, 1 and 2, wildcards and the retain flag are parsed. An unacknowledged
message is not sent again.

## AMQP

Connection, Channel, Exchange, Queue, Basic and Tx methods are handled. Limits:

- A method without a handler ends the connection. `Channel.Close-Ok` is one, so
  a client that answers the server's `Channel.Close` is disconnected.
- `Basic.Publish` ignores the exchange and the content body: an empty message
  goes to the routing key.
- Exchanges and bindings are stored but not used for routing: a consumer gets
  the messages whose routing key is its queue name.
- Nothing is stored in a queue, so `Basic.Get` always answers `Get-Empty`.
- `Connection.Close` ends the connection without a `Close-Ok`.
- After `Tx.Select`, `Tx.Commit` and `Tx.Rollback` only answer Ok; nothing is
  queued. Without it they answer `Channel.Close` with code 406.
- `Basic.Reject` ignores `requeue`; `Basic.Recover` redelivers nothing.

## STOMP

Client commands: `CONNECT`/`STOMP`, `SEND`, `SUBSCRIBE`, `UNSUBSCRIBE`,
`ACK`, `NACK`, `BEGIN`, `COMMIT`, `ABORT`, `DISCONNECT`. Server frames:
`CONNECTED`, `MESSAGE`, `RECEIPT`, `ERROR`.

- Without `accept-version` the connection is STOMP 1.0. Version 1.2 requires
  `host`.
- A `SEND` in a transaction is held until `COMMIT`; `ABORT` drops it.
- With the in-memory hub, `COMMIT` does not return when the transaction holds a
  `SEND` to a destination the same connection is subscribed to.
- A destination is matched literally: a subscription with a wildcard receives
  nothing sent to a topic it covers.
- In `client` mode an `ACK` clears every pending message of the subscription;
  in `client-individual` mode, or inside a transaction, it clears one.
  `NACK` does the same and does not requeue.

## Errors

| Subprotocol | Errors |
|---|---|
| MQTT | `ErrMQTTDisconnect`, `ErrMQTTProtocolError` |
| AMQP | `ErrAMQPDisconnect`, `ErrAMQPProtocolError`, `ErrAMQPChannelError`, `ErrAMQPConnectionError` |
| STOMP | `ErrSTOMPDisconnect`, `ErrSTOMPProtocolError`, `STOMPMissingHeaderError`, `STOMPInvalidEscapeError`, `STOMPInvalidTransactionError` |

`ErrAMQPChannelError` and `ErrAMQPConnectionError` are defined but not returned.

The server's own typed errors are in `pkg/api/websocket/errors.go`.

## FIPS 140-only mode

RFC 6455 derives `Sec-WebSocket-Accept` with SHA-1, which the Go Cryptographic
Module refuses under `GODEBUG=fips140=only`. `NewServer` checks
`crypto/fips140.Enforced()` and returns an error that wraps
`WebSocketUnavailableInFIPSOnlyModeError`.

## Tests

Unit tests sit beside the code in `pkg/api/websocket` and
`pkg/api/websocket/subprotocol`; the stubs are covered by `stubs_test.go`,
which compiles only when none of the three build tags is set.
