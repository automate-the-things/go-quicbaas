# WebSocket — API

> **Status: NORMATIVE** · Last verified: 2026-12-27
> The WebSocket surface of this repository. Feature folder: `docs/websocket/`.

**No transport serves WebSocket.** `pkg/api/websocket` compiles, but no listener
mounts it. The table lists the constructor and the methods of `Server`.

| Capability | Go form | REST, gRPC, QUIC, MCP, Unix, embedded |
|---|---|---|
| Construct | `NewServer(config, auth, log) (*Server, error)` | `MISSING` |
| Upgrade a connection | `Server.HandleHTTP` | `MISSING` |
| Register and list subprotocols | `RegisterSubprotocol`, `GetSubprotocols` | `MISSING` |
| Broadcast to a channel | `BroadcastToChannel` | `MISSING` |
| Inspect sessions | `GetSession`, `GetSessionCount`, `GetSessionStats` | `MISSING` |
| Shut down | `Close`, `IsClosed` | `MISSING` |

No permission guards these methods, and the `Authenticator` given to
`NewServer` is stored but not called.

## Subprotocols

| Subprotocol | Build tag | Without the tag |
|---|---|---|
| `echo` | none | — |
| `mqtt` | `quicbaas_mqtt` | `HandleConnection` returns `ErrMQTTNotCompiled` |
| `amqp` | `quicbaas_amqp` | `HandleConnection` returns `ErrAMQPNotCompiled` |
| `stomp` | `quicbaas_stomp` | `HandleConnection` returns `ErrSTOMPNotCompiled` |

## Refusals

| Condition | Result |
|---|---|
| No requested subprotocol is registered | HTTP 400 `no supported subprotocol` |
| Server closed | HTTP 503 `server closed` |
| FIPS 140-only mode | `NewServer` returns an error that wraps `WebSocketUnavailableInFIPSOnlyModeError` |
