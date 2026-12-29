# Signal Bridge — Architecture

> **Status: NORMATIVE** · Last verified: 2026-12-27
> Design, component boundaries and data flow. Feature folder: `docs/signal-bridge/`.

Two separate parts use Signal. The `quicbaas signalbridge` command and
`pkg/signal` compile only with the `quicbaas_signal` build tag; the package
`pkg/signalbridge` has no build tag.

| Part | Package | Runs as |
|---|---|---|
| Orchestrator bot | `pkg/signalbridge`, `cmd/quicbaas/signalbridge.go` | `quicbaas signalbridge serve`, its own process |
| Signal service | `pkg/signal` | A Go library. The server does not construct it and no transport exposes it |

## Orchestrator bot

The bot is an ordinary client account on a go-signal server. It receives
encrypted messages, turns them into orchestrator calls and sends the session
events back as Signal messages.

```mermaid
graph LR
    O[Signal user] <--> G[go-signal server]
    G <--> B[signalbridge serve]
    B <--> Q[QuicBaaS orchestrator service]
```

| Component | File | Responsibility |
|---|---|---|
| `HTTPTransport` | `http_transport.go` | REST and WebSocket client of the go-signal server |
| `LibSignalAdapter` | `libsignal_adapter.go` | Encryption through go-libsignal; direct messages only |
| `SignalClient` | `client.go` | Login, receive, send with retries, pre-key rotation |
| `AuthBridge` | `auth_bridge.go` | Maps a sender to an operator and tenant |
| `IntentParser` | `intent_parser.go` | Parses chat commands |
| `SessionManager`, `FileStateStore` | `session_manager.go`, `state_store.go` | Conversations, attached sessions, delivery watermarks |
| `EventTranslator` | `event_translator.go` | Session events to Signal messages |
| `OrchestratorBot` | `bot.go` | Ties the parts together |

Inbound path: `HTTPTransport` relays only the message deliveries the server
sends to `/api/v1/message`. It decodes each one, a base64 encoded JSON envelope,
and passes on its type, sender, devices, content, timestamps and server GUID. A
body that is not a complete envelope (no type, or no valid server GUID) is logged
without its content and not delivered. `LibSignalAdapter` decrypts a pre-key
message and a message of an established session. The client acknowledges each
delivered envelope by its server GUID, also one it could not decrypt.

State is one file, `state.json` (mode 0600), in the state directory: the account
with its identity key pair and password, the conversations, and the last
delivered event sequence of each. After a restart the bot subscribes again to
each attached session, from the event after the highest sequence delivered to a
conversation of that session. `detach` keeps the sequence of the conversation,
and a later `attach` to another session starts after it too.

Signal ratchet sessions and the private halves of the pre-keys are in memory
only, so the keys that `register` uploads are not available to `serve`.

The bot does not reconnect. When the WebSocket closes it keeps running without
receiving messages, and a session event stream that fails is not opened again;
restart the process.

## Signal service library

One `SignalService` serves every tenant. For each call it:

1. reads the tenant ID bound to the context (`tenantctx.Lookup`);
2. finds the tenant's configuration in memory;
3. builds a tenant-scoped store with `NewTenantKVAdapter`, which prefixes every
   key with `{tenantID}/`;
4. creates go-signal's account, message and key managers on it, and a profile
   store that no service method uses.

The managers live for one call. The configuration map is loaded by `Start` and
guarded by a `sync.RWMutex`.

go-signal consumes a one-time pre-key with `DeleteIfPresent`. The adapter runs it
as a go-qrdb transaction that deletes the key only if it exists, so two callers
never get the same key. Without a transaction client `NewTenantKVAdapter` returns
`ErrNoTransactions`.

| Key | Content |
|---|---|
| `{tenantID}/signal/accounts/…` | Accounts, the phone number index and the PNI index |
| `{tenantID}/signal/messages/…` | Message envelopes |
| `{tenantID}/signal/keys/…` | Pre-key bundles |
| `signal/tenants/{tenantID}/config` | Tenant configuration, outside the tenant prefix |

`EventBridge` publishes to the messaging channels
`signal:messages:{accountUUID}` and `signal:accounts:{eventType}`. The service
does not call it; the embedding program does.
