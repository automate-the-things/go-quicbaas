# Messaging — Engineering

> **Status: NORMATIVE** · Last verified: 2026-12-23
> Using messaging from Go and changing the feature. Feature folder: `docs/messaging/`.

## The Go SDK

Connect as [the Go SDK guide](../go-sdk/user.md) shows, then use the messaging
client. Its types are in `sdk/go/client/messaging`.

```go
msgs := client.Async().Messaging()

if _, err := msgs.CreateChannel(ctx, &messaging.CreateChannelRequest{
	Name:    "orders",
	MaxSubs: 500,
}); err != nil {
	return err
}

err := msgs.Publish(ctx, &messaging.PublishRequest{
	Channel: "orders",
	Payload: []byte(`{"id":"1042","status":"paid"}`),
})
```

The client can subscribe, but it has no method that receives messages. To
receive, call `StreamNotifications` with the generated gRPC client in
`api/proto`.

### Working With Deltas

`DeltaApplier` applies a received delta to your copy of the entity and returns
the new value:

```go
applier := messaging.NewDeltaApplier[Order]()
order, err := applier.Apply(order, delta)
```

`DeltaBuilder` builds a delta by hand:

```go
delta := messaging.NewDeltaBuilder().
	WithEntityID("1042").
	WithVersion(3, 4).
	Set("status", "shipped").
	Increment("attempts", 1).
	Build()
```

## Inside the Server

`messaging.NewPushService(log, storage, opts...)` builds the service. The options
are `WithServiceBufferSize`, `WithMaxSubscriptions`, `WithDedup`,
`WithDedupWindow` and `WithDefaultCodec`. Without a storage there is no
deduplication; the server passes none. `WithMaxSubscriptions` is stored but
nothing enforces it; the limit that counts is a channel's `max_subscribers`.

| To change | Look in |
|-----------|---------|
| Start and stop, and the watch bridge | `pkg/server/lifecycle.go` |
| Channels and delivery | `pkg/messaging/hub.go` |
| The service interface and its rules | `pkg/messaging/service.go` |
| Deltas | `pkg/messaging/delta.go` |
| Errors and their checks, such as `IsChannelNotFound` | `pkg/messaging/errors.go` |
| REST | `pkg/api/rest/handlers_messaging.go` |
| gRPC and the Unix socket | `api/proto/messaging.proto`, `pkg/api/grpc/server_messaging.go` |
| MCP | `pkg/api/mcp/messaging_tools.go` |
| Commands | `cmd/quicbaas/msg.go` |

Errors are `*errors.QBError` values from `pkg/errors`. Test for a cause with the
`Is…` functions, not with the message text.

## Other SDKs

The JavaScript client (`sdk/javascript/src/clients/messaging.js`) can create,
list, read and delete channels and read the service counters. Its publish,
subscribe, watch and duplicate-counter methods call paths that the server does
not have. The TypeScript SDK declares the messaging types and paths in
`sdk/typescript/src/messaging_sdk.ts`.

## Related

[architecture.md](architecture.md) · [api.md](api.md) · [user.md](user.md)
