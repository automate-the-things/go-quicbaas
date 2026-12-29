# WebSocket — Architecture

> **Status: NORMATIVE** · Last verified: 2026-12-27
> Design, component boundaries and data flow. Feature folder: `docs/websocket/`.

## State

`pkg/api/websocket` is a library package. Only its own `subprotocol` package
imports it, no listener mounts `Server.HandleHTTP`, and there is no WebSocket
route. A running `quicbaasd` accepts no WebSocket connection. This page
describes the package.

## Components

| Component | File | Responsibility |
|---|---|---|
| `Server` | `pkg/api/websocket/server.go` | Upgrade, subprotocol negotiation, broadcast |
| `SessionManager` | `session_manager.go` | Sessions in 256 shards, each with its own lock |
| `Session`, `ServerConfig`, `SubprotocolHandler`, `Authenticator` | `types.go` | Types and interfaces |
| Typed errors | `errors.go` | Error types with `New…` constructors, and `Is…` helpers for most of them |
| Subprotocol handlers | `subprotocol/` | `echo`, `mqtt`, `amqp`, `stomp`; `PubSubHub` |

The WebSocket implementation is `github.com/coder/websocket`.

## Connection flow

1. `HandleHTTP` answers 503 when the server is closed.
2. It reads the client's `Sec-WebSocket-Protocol` list and selects the first
   entry that has a registered handler. A list with no match answers 400
   `no supported subprotocol`. A request without a list is accepted.
3. It accepts the upgrade, applies `MaxMessageSize` as the read limit, and adds
   a session with a UUID to the `SessionManager`.
4. The handler runs for the life of the connection. A connection without a
   subprotocol gets the built-in default handler, which echoes each message.
5. When the handler returns, the session is closed and removed.

**The `Authenticator` is not called.** `NewServer` stores it, and a nil value
becomes `NoopAuthenticator`, but `HandleHTTP` does not consult it and
`Session.UserID` stays empty.

## Sessions

The shard of a session is the FNV-1a hash of its ID. `Add`, `Remove`, `Get`
take one shard lock; `Count` is an atomic read; `GetByUserID`,
`GetBySubprotocol`, `GetSubscribersForChannel` and `CloseAll` visit every
shard.

`BroadcastToChannel` writes to each open session subscribed to the channel, one
after the other, each bounded by `WriteTimeout`. A failed write is logged and
the broadcast continues.

## Configuration

`ServerConfig` is a Go struct. No YAML key or environment variable sets it.

| Field | `DefaultServerConfig()` | Used for |
|---|---|---|
| `WriteTimeout` | 10 s | Each broadcast write |
| `MaxMessageSize` | 1 MiB | Read limit of a connection |
| `CompressionMode` | disabled | Upgrade option |
| `ReadTimeout` | 30 s | Defined, not applied |
| `PingInterval` | 25 s | Defined, not applied |

## Build tags

`echo` is always compiled. `mqtt`, `amqp` and `stomp` need
`quicbaas_mqtt`, `quicbaas_amqp` and `quicbaas_stomp`. Without its tag, a
handler's `HandleConnection` returns `ErrMQTTNotCompiled`,
`ErrAMQPNotCompiled` or `ErrSTOMPNotCompiled`.

## Related

- [engineering.md](engineering.md) — subprotocol behavior and limits
- [Messaging](../messaging/architecture.md) — channels on the served transports
