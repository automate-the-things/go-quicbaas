# Codec — User Guide

> **Status: NORMATIVE** · Last verified: 2026-11-13
> Task-oriented usage, in the order tasks are done. Feature folder: `docs/codec/`.

There is nothing to set up. go-quicbaas stores data through its embedded
go-qrdb node, and the node's codec encodes it. There is no codec to choose,
configure or call.

## Choosing how a response is encoded

Pick the transport, not a codec:

| You want | Use |
|---|---|
| JSON over HTTP | REST or QUIC |
| Protocol Buffers | gRPC, or the Unix socket |
| JSON-RPC for an agent | MCP |
| No encoding at all | the embedded transport (in-process Go values) |

The embedded transport encodes nothing, so a round trip that depends on field
order, zero values or number precision can give another result there than over a
network transport. See
[the transport model](../multiprotocol-api/architecture.md).

## Rendering CLI output

`--output json` or `--output yaml` on a command selects how the CLI prints a
result. It does not change how anything is stored. There is no `codec` command:

```bash
quicbaas data get users user1 --output json
quicbaas iam user list --output yaml
```

## Messaging payloads

A messaging channel carries a `codec` label for its payloads (`json`,
`msgpack`, `protobuf`). That is a messaging setting; see `../messaging/`.

## Upgrading from a configuration with a `codec:` block

The `codec:` block (`default_format`, `enable_json`, `enable_msgpack`,
`enable_binary`) configured nothing and is gone. Delete it from your
configuration; go-quicbaas ignores the key.
